package macrostate_test

import (
	"testing"

	qt "github.com/frankban/quicktest"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macrostate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestSources_ReadsDuckDBExportedMacroDefaults(t *testing.T) {
	c := testcheck.New(t)
	sources, err := macrostate.Sources(`
CREATE SCHEMA analytics;
CREATE TABLE analytics.rows(id BIGINT);
CREATE MACRO analytics."simple" (x) AS ((x + 1));
CREATE MACRO analytics.typed (x INTEGER, y := 2, z := coalesce(NULL, 3)) AS ((x + y + z));
CREATE MACRO analytics.overloaded (x INTEGER) AS (x), (x VARCHAR) AS (x);
CREATE MACRO analytics.tabular (x) AS TABLE (SELECT x);
`)
	c.Assert(err, qt.IsNil)
	c.Assert(sources, qt.DeepEquals, []macrostate.Source{
		{Schema: "analytics", Name: "simple", Defaults: make(map[string]string), SQL: `CREATE MACRO analytics."simple" (x) AS ((x + 1));`},
		{Schema: "analytics", Name: "typed", Defaults: map[string]string{"y": "2", "z": "coalesce ( NULL , 3 )"},
			SQL: `CREATE MACRO analytics.typed (x INTEGER, y := 2, z := coalesce(NULL, 3)) AS ((x + y + z));`},
		{Schema: "analytics", Name: "overloaded", Defaults: make(map[string]string),
			SQL: `CREATE MACRO analytics.overloaded (x INTEGER) AS (x), (x VARCHAR) AS (x);`},
		{Schema: "analytics", Name: "tabular", Defaults: make(map[string]string),
			SQL: `CREATE MACRO analytics.tabular (x) AS TABLE (SELECT x);`},
	})
}

func TestChanges_TracksPersistentMacroStatementsOnly(t *testing.T) {
	c := testcheck.New(t)
	changes, err := macrostate.Changes(`
CREATE OR REPLACE MACRO Name(a, b := 'x') AS a || b;
CREATE TEMPORARY FUNCTION ignored(a) AS a;
DROP MACRO IF EXISTS main.old_name;
DROP MACRO TABLE analytics.tabular;
CREATE TABLE unrelated(id INTEGER);
`, "Chosen")
	c.Assert(err, qt.IsNil)
	c.Assert(changes, qt.DeepEquals, []macrostate.Change{
		{Schema: "Chosen", Name: "Name", Create: &macrostate.Source{Schema: "Chosen", Name: "Name", Defaults: map[string]string{"b": "'x'"},
			SQL: "CREATE OR REPLACE MACRO Name(a, b := 'x') AS a || b;"}},
		{Schema: "Chosen", Name: "ignored", Temporary: true, Create: &macrostate.Source{Schema: "Chosen", Name: "ignored", Defaults: make(map[string]string),
			SQL: "CREATE TEMPORARY FUNCTION ignored(a) AS a;"}},
		{Schema: "main", Name: "old_name"},
		{Schema: "analytics", Name: "tabular"},
	})
}

func TestChanges_FailurePath(t *testing.T) {
	c := testcheck.New(t)
	changes, err := macrostate.Changes("CREATE MACRO analytics.bad AS 1;", "main")
	c.Assert(err, qt.ErrorMatches, `CREATE MACRO analytics.bad has no parameter list`)
	c.Assert(changes, qt.IsNil)
}
