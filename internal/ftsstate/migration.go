package ftsstate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"ptah.run/sqlsyntax/pgsyntax"

	"github.com/stokaro/ptah-duckdb-plugin/internal/sqltext"
)

const migrationMarker = "/* ptah:owned-fts */"

// MigrationStatement is one FTS lifecycle statement that a migration can
// execute together with its checkpoint.
type MigrationStatement struct {
	create        *Definition
	schema, table string
	rebuild       bool
}

// MigrationCreateSQL marks a create pragma so the migration runner records
// the definition and the generated catalog in the same transaction.
func (d Definition) MigrationCreateSQL() (string, error) {
	statement, err := d.CreateSQL()
	if err != nil {
		return "", err
	}
	return migrationMarker + " " + statement, nil
}

// MigrationRebuildSQL emits one replay unit. The runner implements overwrite
// by verifying ownership and replacing the index in the caller's transaction.
func (d Definition) MigrationRebuildSQL() (string, error) {
	statement, err := d.MigrationCreateSQL()
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(statement, ")") + ", overwrite = true)", nil
}

// MigrationDropSQL marks a drop pragma so the migration runner verifies
// ownership before removing the generated schema.
func (d Definition) MigrationDropSQL() (string, error) {
	statement, err := d.DropSQL()
	if err != nil {
		return "", err
	}
	return migrationMarker + " " + statement, nil
}

// ParseMigrationStatement checks a pragma that opts into managed FTS.
// Unmarked statements keep their normal SQL behavior.
func ParseMigrationStatement(text string, statement sqltext.Statement) (*MigrationStatement, error) {
	words := statement.Words
	if !isMigrationStatement(text, statement) {
		return nil, nil
	}
	switch words[1] {
	case "CREATE_FTS_INDEX":
		return parseMigrationCreate(statement)
	case "DROP_FTS_INDEX":
		if len(words) != 5 || words[2] != "(" || words[4] != ")" {
			return nil, fmt.Errorf("a DuckDB FTS drop needs one literal source table")
		}
		schema, table, err := sourceName(statement.SourceWords[3])
		if err != nil {
			return nil, err
		}
		return &MigrationStatement{schema: schema, table: table}, nil
	}
	return nil, fmt.Errorf("a DuckDB FTS migration only supports creating or dropping an owned index")
}

func parseMigrationCreate(statement sqltext.Statement) (*MigrationStatement, error) {
	words := statement.Words
	rebuild := len(words) >= 5 && slices.Equal(words[len(words)-5:], []string{",", "OVERWRITE", "=", "TRUE", ")"})
	if rebuild {
		before := len(words) - 5
		statement.Words = slices.Concat(words[:before], []string{")"})
		statement.SourceWords = slices.Concat(statement.SourceWords[:before], []string{")"})
	}
	definition, err := parseDeclaration(statement)
	if err != nil {
		return nil, err
	}
	return &MigrationStatement{create: &definition, rebuild: rebuild}, nil
}

func isMigrationStatement(text string, statement sqltext.Statement) bool {
	words := statement.Words
	if len(words) < 2 || words[0] != "PRAGMA" {
		return false
	}
	source := text[statement.Start:statement.End]
	tokens, err := pgsyntax.Scan(source, pgsyntax.Options{PlainContinuations: true})
	if err != nil {
		return false
	}
	for _, token := range tokens {
		switch token.Kind {
		case pgsyntax.BlockComment:
			if token.Text(source) == migrationMarker {
				return true
			}
		case pgsyntax.LineComment, pgsyntax.Whitespace:
		default:
			return false
		}
	}
	return false
}

// MigrationStatementOf reads one complete FTS lifecycle statement as sent
// back by the migration splitter. Batches that contain a marked FTS pragma are
// refused so each change can be applied and recorded within one transaction.
func MigrationStatementOf(text string) (*MigrationStatement, error) {
	if !strings.Contains(text, migrationMarker) {
		return nil, nil
	}
	statements, err := sqltext.Split(text)
	if err != nil {
		return nil, nil
	}
	if len(statements) == 1 {
		return ParseMigrationStatement(text, statements[0])
	}
	if slices.ContainsFunc(statements, func(statement sqltext.Statement) bool {
		return isMigrationStatement(text, statement)
	}) {
		return nil, fmt.Errorf("a DuckDB FTS migration unit needs exactly one statement")
	}
	return nil, nil
}

// Apply runs a checked FTS migration statement in the caller's transaction.
// A drop checks the complete persisted definition and generated layout
// before changing the catalog.
func (stmt *MigrationStatement) Apply(ctx context.Context, tx *sql.Tx, database string) error {
	if stmt.create != nil && !stmt.rebuild {
		return (Operation{After: stmt.create}).Apply(ctx, tx, database)
	}
	source := Definition{Schema: stmt.schema, Table: stmt.table}
	if stmt.rebuild {
		source = *stmt.create
	}
	owned, err := Read(ctx, tx, database, source.GeneratedSchema())
	if err != nil {
		return err
	}
	definition := owned.Definition
	if !sameSource(source, definition) {
		return fmt.Errorf("FTS schema %q belongs to a different source table", source.GeneratedSchema())
	}
	if stmt.rebuild {
		return (Operation{Before: &definition, After: stmt.create}).Apply(ctx, tx, database)
	}
	return dropOwned(ctx, tx, definition)
}

func sameSource(a, b Definition) bool {
	return asciiFold(a.Schema) == asciiFold(b.Schema) && asciiFold(a.Table) == asciiFold(b.Table)
}
