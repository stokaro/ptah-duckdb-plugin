package catalog

import (
	"context"
	"fmt"
	"slices"
)

// CheckFTSOwnership detects generated full-text schemas before a scope can
// omit them. Until there is an explicit ownership record, the name and
// generated catalog objects establish a candidate, but cannot recover the
// source identifier column or the origin of the stopword data.
func CheckFTSOwnership(ctx context.Context, db Querier, database string, scope []string) error {
	rows, err := db.QueryContext(ctx, `
		WITH generated AS (
			SELECT schema_name
			FROM duckdb_functions()
			WHERE database_name = $1 AND NOT internal
				AND starts_with(lower(schema_name), 'fts_')
				AND function_type = 'macro'
				AND function_name IN ('match_bm25', 'tokenize')
			GROUP BY schema_name
			HAVING count(DISTINCT function_name) = 2
			UNION
			SELECT schema_name
			FROM duckdb_tables()
			WHERE database_name = $1 AND NOT internal
				AND starts_with(lower(schema_name), 'fts_')
				AND table_name IN ('dict', 'docs', 'fields', 'stats', 'stopwords', 'terms')
			GROUP BY schema_name
			HAVING count(*) = 6
		)
		SELECT generated.schema_name, source.schema_name, source.table_name
		FROM generated
		LEFT JOIN duckdb_tables() AS source
			ON source.database_name = $1 AND NOT source.internal
			AND lower(generated.schema_name) = lower('fts_' || source.schema_name || '_' || source.table_name)
		ORDER BY generated.schema_name, source.schema_name, source.table_name
	`, database)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var generated string
		var schema, table *string
		if err := rows.Scan(&generated, &schema, &table); err != nil {
			return err
		}
		if schema != nil && slices.Contains(scope, *schema) {
			return unsupported("FTS schema %q for table %q.%q has no verified owner definition; its source identifier and stopword options cannot be recovered from the catalog",
				generated, *schema, *table)
		}
		if slices.Contains(scope, generated) {
			return unsupported("FTS schema %q has no verified owner definition; inspect it with its source table after establishing explicit FTS ownership", generated)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read DuckDB FTS schema candidates: %w", err)
	}
	return nil
}
