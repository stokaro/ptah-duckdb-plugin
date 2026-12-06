//go:build integration

package integration_test

import (
	"os"
	"strconv"
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

// TestTrustedExtensions_LoadConfiguredArtifacts is the live artifact check.
// CI and release qualification supply the same explicit policy a provider
// manifest supplies; an ordinary local run without artifacts skips it.
func TestTrustedExtensions_LoadConfiguredArtifacts(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredExtensionPolicy(c)
	registry := instances.NewRegistry(policy)
	handle := openMemory(c, &registry, "trusted-extensions")
	c.Assert(currentSettings(c, handle, instances.ReadWrite), qt.DeepEquals,
		instances.Settings(instances.ReadWrite))
	run(c, handle, "CREATE TABLE documents(id INTEGER, body VARCHAR, embedding FLOAT[3])", "INSERT INTO documents VALUES (1, 'hello duckdb', [1, 0, 0])")
	exerciseTrustedExtensions(c, policy, handle)
	_, err := handle.Conn().ExecContext(c.Context(), "SET enable_external_access=true")
	c.Assert(err, qt.IsNotNil)
	second, err := handle.NewConn(c.Context())
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = second.Close() })
	var rows int
	c.Assert(second.QueryRowContext(c.Context(), "SELECT count(*) FROM documents").Scan(&rows), qt.IsNil)
	c.Assert(rows, qt.Equals, 1)
}

func exerciseTrustedExtensions(c *qt.C, policy extensionpolicy.Policy, handle *instances.Handle) {
	c.Helper()
	if policy.Enabled(extensionpolicy.FTS) {
		run(c, handle, "PRAGMA create_fts_index('documents', 'id', 'body')")
		var score float64
		c.Assert(handle.Conn().QueryRowContext(c.Context(), "SELECT fts_main_documents.match_bm25(id, 'duckdb') FROM documents").Scan(&score), qt.IsNil)
		c.Assert(score > 0, qt.IsTrue)
	}
	if policy.Enabled(extensionpolicy.VSS) {
		run(c, handle, "CREATE INDEX documents_embedding ON documents USING HNSW (embedding)")
	}
}

// TestProviderLoadsTrustedExtensions crosses the authenticated subprocess
// boundary and therefore runs against the packaged binary when the release
// job supplies PTAH_DUCKDB_PROVIDER_BIN.
func TestProviderLoadsTrustedExtensions(t *testing.T) {
	c := testcheck.New(t)
	text, policy := configuredExtensionPolicy(c)
	client := startProviderWithEnvironment(c, []string{extensionpolicy.EnvironmentVariable + "=" + text})
	session, err := client.Open(c.Context(), openRequest("duckdb://:memory:"))
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = client.CloseSession(c.Context(), session.GetId()) })
	assertExtensionFeatures(c, policy, session.GetFeatures())
	units := trustedExtensionUnits(policy)
	executed, err := client.Execute(c.Context(), &protocol.ExecuteRequest{SessionId: session.GetId(), RequestId: "trusted extensions", Units: units})
	c.Assert(err, qt.IsNil)
	c.Assert(executed.GetOutcome(), qt.Equals, protocol.Execution_APPLIED)
	_, err = client.Execute(c.Context(), &protocol.ExecuteRequest{SessionId: session.GetId(), RequestId: "external access stays disabled",
		Units: []*protocol.Unit{{ChangeId: "external", Body: &protocol.Unit_Sql{Sql: "SET enable_external_access=true"}}}})
	c.Assert(err, qt.IsNotNil)
}

func configuredExtensionPolicy(c *qt.C) (string, extensionpolicy.Policy) {
	c.Helper()
	text := os.Getenv(extensionpolicy.EnvironmentVariable)
	if text == "" {
		c.Skip(extensionpolicy.EnvironmentVariable + " is not set")
	}
	policy, err := extensionpolicy.Parse(text)
	c.Assert(err, qt.IsNil)
	return text, policy
}

func assertExtensionFeatures(c *qt.C, policy extensionpolicy.Policy, features []string) {
	c.Helper()
	if policy.Enabled(extensionpolicy.FTS) {
		c.Assert(features, qt.Contains, "duckdb.extension.fts")
	}
	if policy.Enabled(extensionpolicy.VSS) {
		c.Assert(features, qt.Contains, "duckdb.extension.vss")
	}
	c.Assert(features, qt.Contains, "duckdb.extension-policy.sha256-"+policy.Identity())
}

func trustedExtensionUnits(policy extensionpolicy.Policy) []*protocol.Unit {
	statements := []string{"CREATE TABLE documents(id INTEGER, body VARCHAR, embedding FLOAT[3])", "INSERT INTO documents VALUES (1, 'hello duckdb', [1, 0, 0])"}
	if policy.Enabled(extensionpolicy.FTS) {
		statements = append(statements, "PRAGMA create_fts_index('documents', 'id', 'body')")
	}
	if policy.Enabled(extensionpolicy.VSS) {
		statements = append(statements, "CREATE INDEX documents_embedding ON documents USING HNSW (embedding)")
	}
	units := make([]*protocol.Unit, 0, len(statements))
	for i, statement := range statements {
		units = append(units, &protocol.Unit{ChangeId: strconv.Itoa(i), Body: &protocol.Unit_Sql{Sql: statement}})
	}
	return units
}
