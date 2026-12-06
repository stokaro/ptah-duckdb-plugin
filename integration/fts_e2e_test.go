//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

const createFTS = "PRAGMA create_fts_index('chunk', 'id', 'body', stopwords = 'none')"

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

	client := startReaderWithEnvironment(c, readerFeatures(), []string{extensionpolicy.EnvironmentVariable + "=" + text})
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)+"?access_mode=read_only"))
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = client.CloseSession(c.Context(), session.GetId()) })

	snapshot, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId(), Schemas: []string{"main"}})
	c.Assert(err, qt.ErrorMatches, `provider inspect failed \(FailedPrecondition\): FTS schema "fts_main_chunk" for table "main"\."chunk" has no verified owner definition;.*`)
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
