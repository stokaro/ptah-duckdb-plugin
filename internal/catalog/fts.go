package catalog

import (
	"context"
	"fmt"
	"slices"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
)

type ftsCandidate struct {
	generated     string
	schema, table *string
}

// CheckFTSOwnership detects generated full-text schemas before a scope can
// omit them for a host that cannot represent a provider-owned FTS index.
func CheckFTSOwnership(ctx context.Context, db Querier, database string, scope []string) error {
	candidates, err := ftsCandidates(ctx, db, database, scope)
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		if candidate.schema != nil && slices.Contains(scope, *candidate.schema) {
			return unsupported("FTS schema %q for table %q.%q has no verified owner definition; its source identifier and stopword options cannot be recovered from the catalog",
				candidate.generated, *candidate.schema, *candidate.table)
		}
	}
	if len(candidates) != 0 {
		return unsupported("FTS schema %q has no verified owner definition; inspect it with its source table after establishing explicit FTS ownership", candidates[0].generated)
	}
	return nil
}

// ReadFTSOwnership verifies each materialized index whose source is in scope.
// Use its generated schema separately from the independently managed schemas.
// An incomplete, changed, or unowned index makes the whole read fail.
func ReadFTSOwnership(ctx context.Context, db ftsstate.Queryer, database string, scope []string) ([]ftsstate.Ownership, error) {
	candidates, err := ftsCandidates(ctx, db, database, scope)
	if err != nil {
		return nil, err
	}
	var owned []ftsstate.Ownership
	seen := make(map[string]bool)
	for _, candidate := range candidates {
		if seen[candidate.generated] {
			continue
		}
		seen[candidate.generated] = true
		owner, err := ftsstate.Read(ctx, db, database, candidate.generated)
		if err != nil {
			return nil, unsupported("%v", err)
		}
		if slices.Contains(scope, owner.Definition.Schema) {
			owned = append(owned, owner)
		} else if slices.Contains(scope, candidate.generated) {
			return nil, unsupported("FTS schema %q belongs to table %q.%q; select its source schema",
				candidate.generated, owner.Definition.Schema, owner.Definition.Table)
		}
	}
	return owned, nil
}

func ftsCandidates(ctx context.Context, db Querier, database string, scope []string) ([]ftsCandidate, error) {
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
			UNION
			SELECT schema_name
			FROM duckdb_tables()
			WHERE database_name = $1 AND NOT internal
			AND starts_with(lower(schema_name), 'fts_')
			AND table_name = 'docs' AND starts_with(comment, $2)
		)
		SELECT generated.schema_name, source.schema_name, source.table_name
		FROM generated
		LEFT JOIN duckdb_tables() AS source
			ON source.database_name = $1 AND NOT source.internal
			AND lower(generated.schema_name) = lower('fts_' || source.schema_name || '_' || source.table_name)
		ORDER BY generated.schema_name, source.schema_name, source.table_name
	`, database, ftsstate.OwnershipPrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var candidates []ftsCandidate
	for rows.Next() {
		var candidate ftsCandidate
		if err := rows.Scan(&candidate.generated, &candidate.schema, &candidate.table); err != nil {
			return nil, err
		}
		if candidate.schema != nil && slices.Contains(scope, *candidate.schema) || slices.Contains(scope, candidate.generated) {
			candidates = append(candidates, candidate)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read DuckDB FTS schema candidates: %w", err)
	}
	return candidates, nil
}
