//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/catalog"
	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

const createFTS = "PRAGMA create_fts_index('chunk', 'id', 'body', stopwords = 'none')"

func TestFTSOwnershipSurvivesReopeningAndRefusesExtraObjects(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	path := filepath.Join(c.TempDir(), "marked-search.duckdb")
	registry := instances.NewRegistry(policy)
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle,
		"CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR)",
		"INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train')",
	)
	definition := ftsstate.Definition{Schema: "main", Table: "chunk", Identifier: "id", Fields: []string{"body"},
		Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z]", StripAccents: true, Lower: true}
	tx, err := handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	create, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)
	decoded, err := ftsstate.ParseDeclaration(create)
	c.Assert(err, qt.IsNil)
	c.Assert((ftsstate.Operation{After: &decoded}).Apply(c.Context(), tx, "marked-search"), qt.IsNil)
	c.Assert(tx.Commit(), qt.IsNil)
	c.Assert(handle.Close(), qt.IsNil)

	handle, err = registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	defer func() { _ = handle.Close() }()
	owned, err := ftsstate.Read(c.Context(), handle.Conn(), "marked-search", definition.GeneratedSchema())
	c.Assert(err, qt.IsNil)
	c.Assert(owned.Definition, qt.DeepEquals, definition)
	owners, err := catalog.ReadFTSOwnership(c.Context(), handle.Conn(), "marked-search", []string{"main"})
	c.Assert(err, qt.IsNil)
	c.Assert(owners, qt.DeepEquals, []ftsstate.Ownership{owned})
	_, err = catalog.ReadFTSOwnership(c.Context(), handle.Conn(), "marked-search", []string{definition.GeneratedSchema()})
	c.Assert(err, qt.ErrorMatches, `FTS schema "fts_main_chunk" belongs to table "main"\."chunk"; select its source schema`)
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})
	run(c, handle, "CREATE TABLE fts_main_chunk.application_state(id INTEGER)")
	_, err = ftsstate.Read(c.Context(), handle.Conn(), "marked-search", definition.GeneratedSchema())
	c.Assert(err, qt.ErrorMatches, `FTS schema "fts_main_chunk" contains missing or unrelated catalog objects`)
	_, err = catalog.ReadFTSOwnership(c.Context(), handle.Conn(), "marked-search", []string{"main"})
	c.Assert(err, qt.ErrorMatches, `FTS schema "fts_main_chunk" contains missing or unrelated catalog objects`)
	tx, err = handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	err = (ftsstate.Operation{Before: &definition}).Apply(c.Context(), tx, "marked-search")
	c.Assert(err, qt.ErrorMatches, `FTS schema "fts_main_chunk" contains missing or unrelated catalog objects`)
	c.Assert(tx.Rollback(), qt.IsNil)
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})
}

func TestFTSOwnedRebuildTracksTheNewDefinitionAndRows(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	registry := instances.NewRegistry(policy)
	handle := openMemory(c, &registry, "rebuild")
	run(c, handle, "CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR)",
		"INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train')")
	before := ftsstate.Definition{Schema: "main", Table: "chunk", Identifier: "id", Fields: []string{"body"},
		Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z]", StripAccents: true, Lower: true}
	tx, err := handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	c.Assert((ftsstate.Operation{After: &before}).Apply(c.Context(), tx, "memory"), qt.IsNil)
	c.Assert(tx.Commit(), qt.IsNil)
	run(c, handle, "INSERT INTO chunk VALUES (3, 'red bicycle')")
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})

	after := before
	after.Stemmer = "none"
	tx, err = handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	c.Assert((ftsstate.Operation{Before: &before, After: &after}).Apply(c.Context(), tx, "memory"), qt.IsNil)
	c.Assert(tx.Commit(), qt.IsNil)

	held, err := ftsstate.Read(c.Context(), handle.Conn(), "memory", before.GeneratedSchema())
	c.Assert(err, qt.IsNil)
	c.Assert(held.Definition, qt.DeepEquals, after)
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1, 3})
}

func TestFTSOwnershipLayoutIsIndependentOfIndexedRows(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	registry := instances.NewRegistry(policy)
	definition := ftsstate.Definition{Schema: "main", Table: "chunk", Identifier: "id", Fields: []string{"body"},
		Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z]", StripAccents: true, Lower: true}

	empty := ftsOwnershipMarker(c, &registry, definition, "empty")
	populated := ftsOwnershipMarker(c, &registry, definition, "populated", "INSERT INTO chunk VALUES (42, 'blue bicycle')")

	c.Assert(empty, qt.Equals, populated)
}

func ftsOwnershipMarker(c *qt.C, registry *instances.Registry, definition ftsstate.Definition, name string, seed ...string) string {
	c.Helper()
	handle := openMemory(c, registry, name)
	run(c, handle, "CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR)")
	run(c, handle, seed...)
	create, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)
	run(c, handle, create)
	marker, err := ftsstate.Record(c.Context(), handle.Conn(), "memory", definition)
	c.Assert(err, qt.IsNil)
	return marker
}

func TestProviderRefusesUnownedFTSInTheSourceSchemaScope(t *testing.T) {
	c := testcheck.New(t)
	text, policy := configuredFTSPolicy(c)
	path := filepath.Join(c.TempDir(), "search.duckdb")
	registry := instances.NewRegistry(policy)
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle,
		"CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR)",
		"INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train')",
		createFTS,
		"CREATE SCHEMA fts_application",
		"CREATE TABLE fts_application.settings(id INTEGER)",
		"CHECKPOINT",
	)
	c.Assert(handle.Close(), qt.IsNil)

	olderFeatures := slices.DeleteFunc(readerFeatures(), func(feature string) bool { return feature == provider.SQLStatementsFeature })
	for _, row := range []struct {
		name     string
		features []string
		refusal  string
	}{
		{"older host", olderFeatures, `FTS schema "fts_main_chunk" for table "main"\."chunk" has no verified owner definition;.*`},
		{"native reader", provider.TwoWayFeatures(), `FTS schema "fts_main_chunk" has no provider-owned index definition`},
	} {
		t.Run(row.name, func(t *testing.T) {
			checkUnownedFTSScope(testcheck.New(t), text, path, row.features, row.refusal)
		})
	}
}

func checkUnownedFTSScope(c *qt.C, policy, path string, features []string, refusal string) {
	c.Helper()
	client := startReaderWithEnvironment(c, features, []string{extensionpolicy.EnvironmentVariable + "=" + policy})
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)+"?access_mode=read_only"))
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = client.CloseSession(c.Context(), session.GetId()) })

	snapshot, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId(), Schemas: []string{"main"}})
	c.Assert(err, qt.ErrorMatches, `provider inspect failed \(FailedPrecondition\): `+refusal)
	c.Assert(snapshot, qt.IsNil)

	snapshot, err = client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId(), Schemas: []string{"fts_application"}})
	c.Assert(err, qt.IsNil)
	c.Assert(snapshot.GetComplete(), qt.IsTrue)
	c.Assert(snapshot.GetTables(), qt.HasLen, 1)
	c.Assert(snapshot.GetTables()[0].GetIdentity().GetName(), qt.Equals, "settings")
}

func TestFTSRebuildRollsBackWithItsTransaction(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	path := filepath.Join(c.TempDir(), "search.duckdb")
	registry := instances.NewRegistry(policy)
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle,
		"CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR)",
		"INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train')",
		createFTS,
		"INSERT INTO chunk VALUES (3, 'red bicycle')",
	)
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})

	tx, err := handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	rebuildFTS(c, tx)
	c.Assert(ftsMatches(c, tx), qt.DeepEquals, []int{1, 3})
	_, err = tx.ExecContext(c.Context(), "CREATE TABLE chunk(id INTEGER)")
	c.Assert(err, qt.IsNotNil)
	c.Assert(tx.Rollback(), qt.IsNil)
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1})

	tx, err = handle.Conn().BeginTx(c.Context(), nil)
	c.Assert(err, qt.IsNil)
	rebuildFTS(c, tx)
	c.Assert(tx.Commit(), qt.IsNil)
	run(c, handle, "CHECKPOINT")
	c.Assert(handle.Close(), qt.IsNil)

	handle, err = registry.OpenFile(c.Context(), path, instances.ReadOnly)
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = handle.Close() })
	c.Assert(ftsMatches(c, handle.Conn()), qt.DeepEquals, []int{1, 3})
}

func rebuildFTS(c *qt.C, tx *sql.Tx) {
	c.Helper()
	_, err := tx.ExecContext(c.Context(), "PRAGMA drop_fts_index('chunk')")
	c.Assert(err, qt.IsNil)
	_, err = tx.ExecContext(c.Context(), createFTS)
	c.Assert(err, qt.IsNil)
}

func ftsMatches(c *qt.C, reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) []int {
	c.Helper()
	rows, err := reader.QueryContext(c.Context(),
		"SELECT id FROM chunk WHERE fts_main_chunk.match_bm25(id, 'bicycle') IS NOT NULL ORDER BY id")
	c.Assert(err, qt.IsNil)
	defer func() { _ = rows.Close() }()
	var ids []int
	for rows.Next() {
		var id int
		c.Assert(rows.Scan(&id), qt.IsNil)
		ids = append(ids, id)
	}
	c.Assert(rows.Err(), qt.IsNil)
	return ids
}

func configuredFTSPolicy(c *qt.C) (string, extensionpolicy.Policy) {
	c.Helper()
	text, policy := configuredExtensionPolicy(c)
	if !policy.Enabled(extensionpolicy.FTS) {
		c.Skip("FTS is not configured")
	}
	return text, policy
}
