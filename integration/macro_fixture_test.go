//go:build integration

package integration_test

import (
	"strings"

	qt "github.com/frankban/quicktest"
)

const scalarMacroSchema = `
CREATE TABLE items (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    sku VARCHAR,
    quantity INTEGER,
    raw_label VARCHAR
);

CREATE MACRO sku_prefix(code) AS regexp_extract(code, '^([a-z]+)-', 1);
CREATE MACRO size_band(count) AS (
    CASE
        WHEN count < 10 THEN 'small'
        ELSE 'large'
    END
);
CREATE OR REPLACE MACRO display_label(label) AS ifnull(label, 'untitled');
CREATE MACRO short_code(code, width := 3) AS left(code, width);
`

const scalarMacroRow = `INSERT INTO items(sku, quantity, raw_label) VALUES ('sample-42', 5, NULL)`

const scalarMacroQuery = `SELECT sku_prefix(sku), size_band(quantity), display_label(raw_label), short_code('abcdef') FROM items`

func addItemNotesColumn(c *qt.C, schema string) string {
	c.Helper()
	changed := strings.Replace(schema, "    raw_label VARCHAR\n", "    raw_label VARCHAR,\n    notes VARCHAR\n", 1)
	c.Assert(changed, qt.Not(qt.Equals), schema)
	return changed
}

func changeDisplayLabelMacro(c *qt.C, schema string) string {
	c.Helper()
	changed := strings.Replace(schema, "ifnull(label, 'untitled')", "ifnull(label, 'missing')", 1)
	c.Assert(changed, qt.Not(qt.Equals), schema)
	return changed
}

func scalarMacroNames(c *qt.C, path string) []string {
	c.Helper()
	return rows(c, path, `SELECT function_name FROM duckdb_functions()
WHERE database_name = current_database() AND schema_name = 'main'
  AND function_type = 'macro' AND NOT internal ORDER BY function_name`)
}
