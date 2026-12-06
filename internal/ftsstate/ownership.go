package ftsstate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ddl"
)

// OwnershipPrefix identifies the generated docs table's ownership record.
const OwnershipPrefix = "ptah.duckdb.fts/v1 "

// Queryer is the catalog reader of a connection or a transaction.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Ownership is the provider's recorded definition and the generated catalog
// layout of the index. It does not record freshness of the materialized rows.
type Ownership struct {
	Definition Definition `json:"definition"`
	Layout     string     `json:"layout"`
}

// Record reads the generated objects after creation and returns the comment
// statement that persists their ownership. Run it in the creation transaction
// so the index and its marker commit together.
func Record(ctx context.Context, db Queryer, database string, definition Definition) (string, error) {
	if err := definition.Validate(); err != nil {
		return "", err
	}
	if err := sourceShape(ctx, db, database, definition); err != nil {
		return "", err
	}
	generated := definition.GeneratedSchema()
	layout, err := generatedLayout(ctx, db, database, generated)
	if err != nil {
		return "", err
	}
	if err := recordedFields(ctx, db, generated, definition.Fields); err != nil {
		return "", err
	}
	serialized, err := json.Marshal(Ownership{Definition: definition, Layout: layout})
	if err != nil {
		return "", err
	}
	return "COMMENT ON TABLE " + ddl.Qualified(generated, "docs") + " IS " + ddl.Literal(OwnershipPrefix+string(serialized)), nil
}

// Read accepts a generated schema only when a persisted definition names its
// source and the actual generated layout matches the ownership marker.
func Read(ctx context.Context, db Queryer, database, schema string) (Ownership, error) {
	var comment sql.NullString
	err := db.QueryRowContext(ctx, `SELECT comment FROM duckdb_tables()
		WHERE database_name = $1 AND schema_name = $2 AND table_name = 'docs' AND NOT internal`, database, schema).Scan(&comment)
	if err != nil || !comment.Valid || !strings.HasPrefix(comment.String, OwnershipPrefix) {
		return Ownership{}, fmt.Errorf("FTS schema %q has no provider-owned index definition", schema)
	}
	serialized := strings.TrimPrefix(comment.String, OwnershipPrefix)
	var owner Ownership
	if err := json.Unmarshal([]byte(serialized), &owner); err != nil || owner.Definition.Validate() != nil ||
		asciiFold(owner.Definition.GeneratedSchema()) != asciiFold(schema) {
		return Ownership{}, fmt.Errorf("FTS schema %q has an invalid provider ownership record", schema)
	}
	canonical, err := json.Marshal(owner)
	if err != nil || string(canonical) != serialized {
		return Ownership{}, fmt.Errorf("FTS schema %q has an unsupported provider ownership record", schema)
	}
	layout, err := generatedLayout(ctx, db, database, schema)
	if err != nil {
		return Ownership{}, err
	}
	if owner.Layout != layout {
		return Ownership{}, fmt.Errorf("FTS schema %q has changed since the provider recorded its generated layout", schema)
	}
	if err := sourceShape(ctx, db, database, owner.Definition); err != nil {
		return Ownership{}, err
	}
	if err := recordedFields(ctx, db, schema, owner.Definition.Fields); err != nil {
		return Ownership{}, err
	}
	return owner, nil
}

func recordedFields(ctx context.Context, db Queryer, schema string, expected []string) error {
	rows, err := db.QueryContext(ctx, "SELECT field FROM "+ddl.Qualified(schema, "fields")+" ORDER BY fieldid")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var fields []string
	for rows.Next() {
		var field string
		if err := rows.Scan(&field); err != nil {
			return err
		}
		fields = append(fields, field)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !slices.Equal(fields, expected) {
		return fmt.Errorf("FTS schema %q indexes different fields than its recorded definition", schema)
	}
	return nil
}

func sourceShape(ctx context.Context, db Queryer, database string, definition Definition) error {
	var primary bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM duckdb_constraints() WHERE database_name = $1 AND schema_name = $2 AND table_name = $3
			AND constraint_type = 'PRIMARY KEY' AND constraint_column_names = [$4]
	)`, database, definition.Schema, definition.Table, definition.Identifier).Scan(&primary)
	if err != nil {
		return err
	}
	if !primary {
		return fmt.Errorf("FTS index for %q.%q needs its identifier %q as the single primary key column",
			definition.Schema, definition.Table, definition.Identifier)
	}
	rows, err := db.QueryContext(ctx, `SELECT column_name FROM duckdb_columns()
		WHERE database_name = $1 AND schema_name = $2 AND table_name = $3 AND data_type = 'VARCHAR'`,
		database, definition.Schema, definition.Table)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	textColumns := make(map[string]bool)
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		textColumns[column] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, field := range definition.Fields {
		if !textColumns[field] {
			return fmt.Errorf("FTS index for %q.%q needs text column %q", definition.Schema, definition.Table, field)
		}
	}
	return nil
}

type generatedObject struct {
	Kind, Name, Definition string
}

func generatedLayout(ctx context.Context, db Queryer, database, schema string) (string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT 'table', table_name, sql FROM duckdb_tables() WHERE database_name = $1 AND schema_name = $2 AND NOT internal
		UNION ALL SELECT function_type, function_name, parameters::VARCHAR || ' ' || macro_definition FROM duckdb_functions()
			WHERE database_name = $1 AND schema_name = $2 AND NOT internal
		UNION ALL SELECT 'view', view_name, '' FROM duckdb_views() WHERE database_name = $1 AND schema_name = $2 AND NOT internal
		UNION ALL SELECT 'sequence', sequence_name, '' FROM duckdb_sequences() WHERE database_name = $1 AND schema_name = $2
		UNION ALL SELECT 'type', type_name, '' FROM duckdb_types() WHERE database_name = $1 AND schema_name = $2 AND NOT internal
		UNION ALL SELECT 'index', index_name, '' FROM duckdb_indexes() WHERE database_name = $1 AND schema_name = $2
		ORDER BY 1, 2
	`, database, schema)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var objects []generatedObject
	var keys []string
	for rows.Next() {
		var object generatedObject
		var definition sql.NullString
		if err := rows.Scan(&object.Kind, &object.Name, &definition); err != nil {
			return "", err
		}
		object.Definition = definition.String
		objects = append(objects, object)
		keys = append(keys, object.Kind+" "+object.Name)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	expected := []string{"macro match_bm25", "macro tokenize", "table dict", "table docs", "table fields", "table stats", "table stopwords", "table terms"}
	if !slices.Equal(keys, expected) {
		return "", fmt.Errorf("FTS schema %q contains missing or unrelated catalog objects", schema)
	}
	encoded, err := json.Marshal(objects)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}
