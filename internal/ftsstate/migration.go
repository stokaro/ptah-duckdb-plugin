package ftsstate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/stokaro/ptah-duckdb-plugin/internal/sqltext"
)

// MigrationStatement is one FTS lifecycle statement that a migration can
// execute together with its checkpoint.
type MigrationStatement struct {
	create        *Definition
	schema, table string
}

// ParseMigrationStatement checks the two PRAGMAs that change owned FTS
// indexes. It returns a nil statement for an unrelated SQL statement.
func ParseMigrationStatement(statement sqltext.Statement) (*MigrationStatement, error) {
	words := statement.Words
	if len(words) < 2 || words[0] != "PRAGMA" {
		return nil, nil
	}
	switch words[1] {
	case "CREATE_FTS_INDEX":
		definition, err := parseDeclaration(statement)
		if err != nil {
			return nil, err
		}
		return &MigrationStatement{create: &definition}, nil
	case "DROP_FTS_INDEX":
		if len(words) != 5 || words[2] != "(" || words[4] != ")" {
			return nil, fmt.Errorf("a DuckDB FTS drop needs one literal source table")
		}
		schema, table, err := sourceName(statement.SourceWords[3])
		if err != nil {
			return nil, err
		}
		return &MigrationStatement{schema: schema, table: table}, nil
	default:
		return nil, nil
	}
}

// MigrationStatementOf reads one complete FTS lifecycle statement as sent
// back by the migration splitter. Batches that contain an FTS pragma are
// refused so each change can be applied and recorded within one transaction.
func MigrationStatementOf(text string) (*MigrationStatement, error) {
	statements, err := sqltext.Split(text)
	if err != nil {
		return nil, nil
	}
	if len(statements) == 1 {
		return ParseMigrationStatement(statements[0])
	}
	if slices.ContainsFunc(statements, func(statement sqltext.Statement) bool {
		words := statement.Words
		return len(words) >= 2 && words[0] == "PRAGMA" && (words[1] == "CREATE_FTS_INDEX" || words[1] == "DROP_FTS_INDEX")
	}) {
		return nil, fmt.Errorf("a DuckDB FTS migration unit needs exactly one statement")
	}
	return nil, nil
}

// Apply runs a checked FTS migration statement in the caller's transaction.
// A drop checks the complete persisted definition and generated layout
// before changing the catalog.
func (stmt *MigrationStatement) Apply(ctx context.Context, tx *sql.Tx, database string) error {
	if stmt.create != nil {
		return (Operation{After: stmt.create}).Apply(ctx, tx, database)
	}
	source := Definition{Schema: stmt.schema, Table: stmt.table}
	owned, err := Read(ctx, tx, database, source.GeneratedSchema())
	if err != nil {
		return err
	}
	definition := owned.Definition
	if !sameSource(source, definition) {
		return fmt.Errorf("FTS schema %q belongs to a different source table", source.GeneratedSchema())
	}
	return dropOwned(ctx, tx, definition)
}

func sameSource(a, b Definition) bool {
	return asciiFold(a.Schema) == asciiFold(b.Schema) && asciiFold(a.Table) == asciiFold(b.Table)
}
