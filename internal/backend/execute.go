package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/duckdb/duckdb-go/v2"
	"google.golang.org/grpc/codes"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macrostate"
)

// Execute runs the units of one request in order and reports how many of them
// DuckDB applied. It never runs a request again because of its ID: when the
// reply is lost, the host reads the database to learn what happened.
//
// Without a transaction each unit commits as it runs. A statement DuckDB
// refuses applied nothing, and the units before it stay applied. In a
// transaction the units run in it and commit with it; a unit that fails there
// aborts the transaction, which then commits nothing.
func (p *Provider) Execute(ctx context.Context, request *protocol.ExecuteRequest) (*protocol.Execution, error) {
	current, err := p.lookup(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	units := request.GetUnits()
	statements, err := p.executionStatements(ctx, request)
	if err != nil {
		return nil, err
	}
	current.mu.Lock()
	defer current.mu.Unlock()
	var run sqlExecutor = current.handle.Conn()
	var record *transaction
	if id := request.GetTransactionId(); id != "" {
		if record, err = current.openTransaction(id); err != nil {
			return nil, err
		}
		run = record.tx
	}
	var applied uint32
	for _, statement := range statements {
		if err := ctx.Err(); err != nil {
			return stoppedAt(applied, fmt.Sprintf("the call ended before unit %d of %d ran", applied+1, len(units))), nil
		}
		changes, err := macroChanges(ctx, run, statement.sql)
		if err != nil {
			if record != nil {
				record.failed = true
			}
			return stoppedAt(applied, fmt.Sprintf("the provider could not preserve macro metadata for unit %d of %d", applied+1, len(units))), nil
		}
		if err := statement.apply(ctx, run, record, current.database); err != nil {
			if record != nil {
				record.failed = true
			}
			if ctx.Err() != nil {
				return &protocol.Execution{Outcome: protocol.Execution_UNKNOWN, AppliedCount: applied,
					Diagnostic: &protocol.ProviderDiagnostic{Reason: fmt.Sprintf("the call ended while unit %d of %d was running", applied+1, len(units))}}, nil
			}
			return stoppedAt(applied, fmt.Sprintf("DuckDB refused unit %d of %d with %s", applied+1, len(units), refusalKind(err))), nil
		}
		if record != nil {
			record.macroChanges = append(record.macroChanges, changes...)
		} else {
			current.handle.Macros().Apply(changes)
		}
		applied++
	}
	return &protocol.Execution{Outcome: protocol.Execution_APPLIED, AppliedCount: applied}, nil
}

type executionStatement struct {
	sql string
	fts *ftsstate.MigrationStatement
}

func (p *Provider) executionStatements(ctx context.Context, request *protocol.ExecuteRequest) ([]executionStatement, error) {
	statements := make([]executionStatement, 0, len(request.GetUnits()))
	for _, unit := range request.GetUnits() {
		statement, ok := unit.GetBody().(*protocol.Unit_Sql)
		if !ok {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, "the provider runs SQL units only")
		}
		fts, err := ftsstate.MigrationStatementOf(statement.Sql)
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		if fts != nil {
			if err := p.requireFTSTransaction(ctx, request.GetTransactionId()); err != nil {
				return nil, err
			}
		}
		statements = append(statements, executionStatement{sql: statement.Sql, fts: fts})
	}
	return statements, nil
}

func (p *Provider) requireFTSTransaction(ctx context.Context, transaction string) error {
	if !slices.Contains(p.negotiatedDescription(ctx).GetEngines()[0].GetFeatures(), ftsExtensionFeature) {
		return providerruntime.ErrorWithReason(codes.FailedPrecondition, "the migration needs the configured trusted DuckDB FTS extension")
	}
	if transaction == "" {
		return providerruntime.ErrorWithReason(codes.FailedPrecondition, "a DuckDB FTS change requires a migration transaction")
	}
	return nil
}

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (stmt executionStatement) apply(ctx context.Context, run sqlExecutor, record *transaction, database string) error {
	if stmt.fts != nil {
		return stmt.fts.Apply(ctx, record.tx, database)
	}
	_, err := run.ExecContext(ctx, stmt.sql)
	return err
}

func macroChanges(ctx context.Context, run interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, statement string) ([]macrostate.Change, error) {
	changes, err := macrostate.Changes(statement, "main")
	if err != nil || len(changes) == 0 {
		return changes, err
	}
	var schema string
	if err := run.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return nil, err
	}
	return macrostate.Changes(statement, schema)
}

// stoppedAt reports a batch that ran applied units and then stopped before
// the next one took effect: NOT_APPLIED when it applied none, PARTIAL when it
// applied some. The reason names the unit, never its text.
func stoppedAt(applied uint32, reason string) *protocol.Execution {
	outcome := protocol.Execution_PARTIAL
	if applied == 0 {
		outcome = protocol.Execution_NOT_APPLIED
	}
	return &protocol.Execution{Outcome: outcome, AppliedCount: applied, Diagnostic: &protocol.ProviderDiagnostic{Reason: reason}}
}

// refusalKind names the class of error DuckDB refused a statement with, in
// the provider's own words: a driver's message can quote the statement, a
// value or a path, and the host prints the reason.
func refusalKind(err error) string {
	refused, found := errors.AsType[*duckdb.Error](err)
	if !found {
		return "an error the driver reported"
	}
	switch refused.Type {
	case duckdb.ErrorTypeDependency:
		return "a dependency error: another object depends on what the unit changes"
	case duckdb.ErrorTypeConstraint:
		return "a constraint error: a row breaks a constraint"
	case duckdb.ErrorTypeCatalog:
		return "a catalog error: an object the unit names is missing, or exists already"
	case duckdb.ErrorTypeParser, duckdb.ErrorTypeSyntax:
		return "a parser error: DuckDB cannot parse the unit"
	case duckdb.ErrorTypeBinder:
		return "a binder error: the unit names a column, a type or a function DuckDB cannot resolve"
	case duckdb.ErrorTypeConversion, duckdb.ErrorTypeInvalidInput, duckdb.ErrorTypeOutOfRange, duckdb.ErrorTypeMismatchType:
		return "a conversion error: a value does not fit its type"
	case duckdb.ErrorTypeTransaction:
		return "a transaction conflict"
	case duckdb.ErrorTypeNotImplemented:
		return "a not-implemented error: DuckDB does not implement what the unit asks"
	case duckdb.ErrorTypeMissingExtension, duckdb.ErrorTypeAutoLoad:
		return "a missing-extension error: the provider loads no extension"
	case duckdb.ErrorTypeIO, duckdb.ErrorTypePermission:
		return "an I/O error"
	default:
		return "an error"
	}
}
