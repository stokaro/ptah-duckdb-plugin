//go:build integration

package integration_test

import (
	"path/filepath"
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/migrationunits"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestFTSMigrationReplayKeepsOwnershipInScope(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredFTSPolicy(c)
	p := backend.NewWithExtensionPolicy(policy)
	path := filepath.Join(c.TempDir(), "migration-search.duckdb")
	session := openSession(c, p, fileAddress(path))
	definition := ftsstate.Definition{Schema: "main", Table: "chunk", Identifier: "id", Fields: []string{"body"},
		Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z]", StripAccents: true, Lower: true}
	create, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)
	assertFTSMigrationGuards(c, p, create)

	runFTSMigration(c, p, session, "create", `
		CREATE SCHEMA fts_application;
		CREATE TABLE fts_application.settings(id INTEGER);
		CREATE TABLE chunk(id INTEGER PRIMARY KEY, body VARCHAR);
		INSERT INTO chunk VALUES (1, 'blue bicycle'), (2, 'yellow train');
	`+create)
	c.Assert(devObjects(c, p, session, "main"), qt.DeepEquals, []string{"fts index main.chunk", "table main.chunk"})

	drop, err := definition.DropSQL()
	c.Assert(err, qt.IsNil)
	assertFTSRollback(c, p, session, definition, drop)
	after := definition
	after.Stemmer = "none"
	rebuild, err := after.CreateSQL()
	c.Assert(err, qt.IsNil)
	runFTSMigration(c, p, session, "rebuild", "INSERT INTO chunk VALUES (3, 'red bicycle');"+drop+";"+rebuild)

	request := &protocol.CleanDevRequest{SessionId: session.GetId(), RequestId: "clean", Schemas: []string{"main"}}
	cleaned, err := p.CleanDevDatabase(c.Context(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(cleaned.GetOutcome(), qt.Equals, protocol.DevCleanup_CLEANED)
	c.Assert(devObjects(c, p, session), qt.DeepEquals, []string{"table fts_application.settings", "schema .fts_application"})
}

func assertFTSRollback(c *qt.C, p *backend.Provider, session *protocol.Session, definition ftsstate.Definition, drop string) {
	c.Helper()
	definition.Fields = []string{"missing"}
	recreate, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)
	executed := executeFTSMigration(c, p, session, "failed-rebuild", drop+";"+recreate)
	c.Assert(executed.GetOutcome(), qt.Equals, protocol.Execution_PARTIAL)
	c.Assert(executed.GetAppliedCount(), qt.Equals, uint32(1))
	c.Assert(finishFTSMigration(c, p, session, "failed-rebuild"), qt.Equals, protocol.TransactionResult_ROLLED_BACK)
	c.Assert(devObjects(c, p, session, "main"), qt.DeepEquals, []string{"fts index main.chunk", "table main.chunk"})
}

func assertFTSMigrationGuards(c *qt.C, p *backend.Provider, create string) {
	c.Helper()
	ctx := provider.ContextWithHostFeatures(c.Context(), provider.TwoWayFeatures())
	untrusted, err := backend.New().SplitMigration(ctx, &protocol.SplitMigrationRequest{Engine: "duckdb", Body: create})
	c.Assert(err, qt.IsNil)
	c.Assert(untrusted.GetRefusal().GetReason(), qt.Equals, migrationunits.FTSTrustReason)
	approved, err := p.GuardReplay(ctx, &protocol.GuardReplayRequest{
		Engine: "duckdb", Statements: []string{create, "PRAGMA enable_object_cache", createFTS},
	})
	c.Assert(err, qt.IsNil)
	c.Assert(approved.GetVerdicts(), qt.HasLen, 3)
	c.Assert(approved.GetVerdicts()[0].GetRefused(), qt.IsFalse)
	c.Assert(approved.GetVerdicts()[1].GetRefused(), qt.IsTrue)
	c.Assert(approved.GetVerdicts()[2].GetRefused(), qt.IsTrue)
}

func runFTSMigration(c *qt.C, p *backend.Provider, session *protocol.Session, id, body string) {
	c.Helper()
	executed := executeFTSMigration(c, p, session, id, body)
	c.Assert(executed.GetOutcome(), qt.Equals, protocol.Execution_APPLIED, qt.Commentf("%s", executed))
	c.Assert(finishFTSMigration(c, p, session, id), qt.Equals, protocol.TransactionResult_COMMITTED)
}

func executeFTSMigration(c *qt.C, p *backend.Provider, session *protocol.Session, id, body string) *protocol.Execution {
	c.Helper()
	ctx := provider.ContextWithHostFeatures(c.Context(), provider.TwoWayFeatures())
	split, err := p.SplitMigration(ctx, &protocol.SplitMigrationRequest{Engine: "duckdb", Body: body})
	c.Assert(err, qt.IsNil)
	c.Assert(split.GetRefusal(), qt.IsNil)
	units := make([]*protocol.Unit, 0, len(split.GetUnits()))
	for _, unit := range split.GetUnits() {
		units = append(units, &protocol.Unit{Body: &protocol.Unit_Sql{Sql: unit.GetSql()}})
	}
	_, err = p.BeginTransaction(c.Context(), &protocol.BeginTransactionRequest{SessionId: session.GetId(), TransactionId: id})
	c.Assert(err, qt.IsNil)
	executed, err := p.Execute(c.Context(), &protocol.ExecuteRequest{SessionId: session.GetId(), TransactionId: id, Units: units})
	c.Assert(err, qt.IsNil)
	return executed
}

func finishFTSMigration(c *qt.C, p *backend.Provider, session *protocol.Session, id string) protocol.TransactionResult_Outcome {
	c.Helper()
	finished, err := p.FinishTransaction(c.Context(), &protocol.FinishTransactionRequest{
		SessionId: session.GetId(), TransactionId: id, Action: protocol.FinishTransactionRequest_COMMIT,
	})
	c.Assert(err, qt.IsNil)
	return finished.GetOutcome()
}
