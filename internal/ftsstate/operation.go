package ftsstate

import (
	"context"
	"database/sql"
	"fmt"
)

// Operation changes the materialized index of one source table. Creation has
// no Before, removal has no After, and rebuilding states both definitions.
type Operation struct {
	Before *Definition
	After  *Definition
}

// Apply runs a typed FTS operation in a caller-owned DuckDB transaction. The
// caller rolls back on any error. A removal first verifies ownership and
// catalog layout. A creation verifies the source before it executes a pragma.
func (op Operation) Apply(ctx context.Context, tx *sql.Tx, database string) error {
	if op.Before == nil && op.After == nil {
		return fmt.Errorf("a DuckDB FTS operation needs a before or after definition")
	}
	if op.After != nil {
		if err := op.After.Validate(); err != nil {
			return err
		}
		if err := sourceShape(ctx, tx, database, *op.After); err != nil {
			return err
		}
	}
	if op.Before != nil {
		if err := op.drop(ctx, tx, database); err != nil {
			return err
		}
	}
	if op.After == nil {
		return nil
	}
	return createOwned(ctx, tx, database, *op.After)
}

func (op Operation) drop(ctx context.Context, tx *sql.Tx, database string) error {
	before := *op.Before
	owned, err := Read(ctx, tx, database, before.GeneratedSchema())
	if err != nil {
		return err
	}
	if !equalDefinitions(owned.Definition, before) {
		return fmt.Errorf("FTS schema %q differs from the planned definition", before.GeneratedSchema())
	}
	if after := op.After; after != nil && !sameSource(before, *after) {
		return fmt.Errorf("a DuckDB FTS rebuild keeps the same source table")
	}
	return dropOwned(ctx, tx, before)
}

func dropOwned(ctx context.Context, tx *sql.Tx, before Definition) error {
	statement, err := before.DropSQL()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("DuckDB refused to drop FTS schema %q", before.GeneratedSchema())
	}
	return nil
}

func createOwned(ctx context.Context, tx *sql.Tx, database string, definition Definition) error {
	var occupied bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM duckdb_schemas()
		WHERE database_name = $1 AND lower(schema_name) = lower($2))`, database, definition.GeneratedSchema()).Scan(&occupied)
	if err != nil {
		return err
	}
	if occupied {
		return fmt.Errorf("FTS schema %q already exists", definition.GeneratedSchema())
	}
	create, err := definition.CreateSQL()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, create); err != nil {
		return fmt.Errorf("DuckDB refused to create FTS schema %q", definition.GeneratedSchema())
	}
	marker, err := Record(ctx, tx, database, definition)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, marker)
	return err
}
