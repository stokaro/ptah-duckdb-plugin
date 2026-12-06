//go:build integration

package integration_test

import (
	"path/filepath"
	"strings"
	"testing"

	qt "github.com/frankban/quicktest"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

const chunkTable = "CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR);"

var declaredFTS = ftsstate.Definition{Schema: "main", Table: "chunk", Identifier: "id", Fields: []string{"body"},
	Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z]", StripAccents: true, Lower: true}

func TestHostManagesADeclarativeFTSIndex(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	c.Assert(provider.ValidateDescription(backend.DescriptionWithExtensionPolicy(policy), nil), qt.IsNil)
	path := seedFile(c, "declarative-search.duckdb", []string{chunkTable, "INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train')"})
	registry := instances.NewRegistry(policy)
	checkDeclarativeFTSLifecycle(c, &registry, path)
}

func checkDeclarativeFTSLifecycle(c *qt.C, registry *instances.Registry, path string) {
	c.Helper()
	if !hostNegotiates(c, provider.SQLStatementsFeature) {
		assertOldHostRefusesOwnedFTS(c, registry, path)
		return
	}

	desired := ftsSchema(c, chunkTable, declaredFTS)
	plan, err := planSchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Contains, "PRAGMA create_fts_index")
	output, err := applySchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	assertFTSSearch(c, registry, path, []int{1})
	assertFTSRoundTrip(c, path)

	addedTable := strings.Replace(chunkTable, "body VARCHAR", "body VARCHAR, label VARCHAR", 1)
	added := ftsSchema(c, addedTable, declaredFTS)
	plan, err = planSchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Equals, planned(`ALTER TABLE "main"."chunk" ADD COLUMN "label" VARCHAR;`))
	output, err = applySchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	assertFTSSearch(c, registry, path, []int{1})

	assertFTSRebuildAndRemoval(c, registry, path, addedTable)
}

func TestHostOrdersFTSAfterItsSource(t *testing.T) {
	c := testcheck.New(t)
	configuredFTSPolicy(c)
	assertFTSSourceOrder(c, filepath.Join(c.TempDir(), "first-index.duckdb"))
}

func assertFTSSourceOrder(c *qt.C, path string) {
	c.Helper()
	if !hostNegotiates(c, provider.SQLStatementsFeature) {
		c.Log("the old host refusal is covered by TestHostManagesADeclarativeFTSIndex")
		return
	}
	desired := ftsSchema(c, chunkTable, declaredFTS)
	plan, err := planSchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	assertStatementOrder(c, plan, `CREATE TABLE "main"."chunk"`, "PRAGMA create_fts_index")
	output, err := applySchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	assertFTSRoundTrip(c, path)

	invalid := declaredFTS
	invalid.Fields = []string{"missing"}
	plan, err = planSchema(c, path, ftsSchema(c, chunkTable, invalid))
	c.Assert(err, qt.IsNotNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Contains, `DuckDB FTS requires text column "missing" on its source table`)
}

func ftsSchema(c *qt.C, table string, definition ftsstate.Definition) string {
	c.Helper()
	declaration, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)
	return table + "\n" + declaration + ";"
}

func assertOldHostRefusesOwnedFTS(c *qt.C, registry *instances.Registry, path string) {
	c.Helper()
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	tx, err := handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	c.Assert((ftsstate.Operation{After: &declaredFTS}).Apply(c.Context(), tx, "declarative-search"), qt.IsNil)
	c.Assert(tx.Commit(), qt.IsNil)
	c.Assert(handle.Close(), qt.IsNil)
	output, err := hostCommand(c, "schema", "inspect", "--db-url", fileAddress(path), "--format", "sql")
	c.Assert(err, qt.IsNotNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Contains, `FTS schema "fts_main_chunk" needs a host that reads `+provider.SQLStatementsFeature)
}

func assertFTSSearch(c *qt.C, registry *instances.Registry, path string, ids []int) {
	c.Helper()
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadOnly)
	c.Assert(err, qt.IsNil)
	defer func() { _ = handle.Close() }()
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, ids)
}

func assertFTSRoundTrip(c *qt.C, path string) {
	c.Helper()
	sql, err := hostCommand(c, "schema", "inspect", "--db-url", fileAddress(path), "--format", "sql")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", sql))
	c.Assert(sql, qt.Contains, "PRAGMA create_fts_index")
	c.Assert(sql, qt.Not(qt.Contains), `"fts_main_chunk"`)
	plan, err := planSchema(c, path, sql)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Equals, synced)
}

func assertFTSRebuildAndRemoval(c *qt.C, registry *instances.Registry, path, table string) {
	c.Helper()
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle, "INSERT INTO chunk(id, body) VALUES (3, 'red bicycle')")
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})
	c.Assert(handle.Close(), qt.IsNil)

	changed := declaredFTS
	changed.Stemmer = "none"
	desired := ftsSchema(c, table, changed)
	up, down := generateMigration(c, path, desired)
	c.Assert(up, qt.Contains, "overwrite = true")
	c.Assert(up, qt.Contains, "stemmer = 'none'")
	c.Assert(down, qt.Contains, "overwrite = true")
	c.Assert(down, qt.Contains, "stemmer = 'porter'")
	output, err := applySchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	assertFTSSearch(c, registry, path, []int{1, 3})

	output, err = planSchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)
	output, err = applySchema(c, path, table)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(rows(c, path, "SELECT id FROM chunk ORDER BY id"), qt.DeepEquals, []string{"1", "2", "3"})
	c.Assert(rows(c, path, "SELECT schema_name FROM duckdb_schemas() WHERE schema_name = 'fts_main_chunk'"), qt.IsNil)
}
