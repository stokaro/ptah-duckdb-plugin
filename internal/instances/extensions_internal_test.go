package instances

// White-box testing required: the exported registry deliberately hides the
// connection initializer's exact LOAD and confinement sequence.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/duckdb/duckdb-go/v2"
	qt "github.com/frankban/quicktest"
	"google.golang.org/grpc/codes"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macrostate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestInitializeDatabase_LoadsArtifactsCapturesSchemaThenConfinesTheDatabase(t *testing.T) {
	c := testcheck.New(t)
	connection := &recordingConnection{}
	err := initializeDatabase(c.Context(), connection, []extensionpolicy.Artifact{
		{Name: extensionpolicy.FTS, Path: "/trusted/it's-fts.duckdb_extension"},
		{Name: extensionpolicy.VSS, Path: "/trusted/vss.duckdb_extension"},
	}, &macrostate.State{})
	c.Assert(err, qt.IsNil)
	c.Assert(connection.queries, qt.DeepEquals, []string{
		"SELECT count(*) FROM duckdb_functions() WHERE database_name = current_database() AND NOT internal AND function_type IN ('macro', 'table_macro')",
	})
	c.Assert(connection.statements, qt.DeepEquals, []string{
		"LOAD '/trusted/it''s-fts.duckdb_extension'",
		"LOAD '/trusted/vss.duckdb_extension'",
		"SET enable_external_access=false",
	})
}

func TestInitializeDatabase_ConfinesTheDatabaseAfterALoadFailure(t *testing.T) {
	c := testcheck.New(t)
	connection := &recordingConnection{failAt: 1}
	err := initializeDatabase(c.Context(), connection, []extensionpolicy.Artifact{
		{Name: extensionpolicy.FTS, Path: "/trusted/fts.duckdb_extension"},
		{Name: extensionpolicy.VSS, Path: "/trusted/vss.duckdb_extension"},
	}, &macrostate.State{})
	c.Assert(err, qt.ErrorMatches, `trusted DuckDB extension "fts" could not be loaded`)
	c.Assert(connection.statements, qt.DeepEquals, []string{
		"LOAD '/trusted/fts.duckdb_extension'",
		"SET enable_external_access=false",
	})
}

func TestExtensionLoadPath_UsesForwardSlashesOnWindows(t *testing.T) {
	c := testcheck.New(t)
	c.Assert(extensionLoadPath(`D:\a\_temp\fts.duckdb_extension`, "windows"), qt.Equals,
		`D:/a/_temp/fts.duckdb_extension`)
	c.Assert(extensionLoadPath(`/tmp/with\backslash/fts.duckdb_extension`, "linux"), qt.Equals,
		`/tmp/with\backslash/fts.duckdb_extension`)
}

func TestRegistry_RefusesAnIncompatibleTrustedExtensionBeforeOpeningASession(t *testing.T) {
	c := testcheck.New(t)
	path := filepath.Join(c.TempDir(), "fts.duckdb_extension")
	contents := []byte("not a DuckDB extension")
	c.Assert(os.WriteFile(path, contents, 0o600), qt.IsNil)
	digest := sha256.Sum256(contents)
	configuration, err := json.Marshal([]extensionpolicy.Declaration{{
		Name: extensionpolicy.FTS, Path: path, SHA256: hex.EncodeToString(digest[:]),
	}})
	c.Assert(err, qt.IsNil)
	policy, err := extensionpolicy.Parse(string(configuration))
	c.Assert(err, qt.IsNil)
	registry := NewRegistry(policy)
	_, err = registry.OpenMemory(c.Context(), "incompatible-extension")
	var refusal *Refusal
	c.Assert(err, qt.ErrorAs, &refusal)
	c.Assert(refusal.Code, qt.Equals, codes.FailedPrecondition)
	c.Assert(refusal.Reason, qt.Equals, `trusted DuckDB extension "fts" could not be loaded`)
	c.Assert(refusal.Reason, qt.Not(qt.Contains), path)
}

func TestRegistry_CapturesPersistentMacroDefaultsWithoutCopyingRows(t *testing.T) {
	c := testcheck.New(t)
	path := filepath.Join(c.TempDir(), "tenant.duckdb")
	createMacroDatabase(c, path)
	registry := NewRegistry(extensionpolicy.Policy{})
	handle, err := registry.OpenFile(c.Context(), path, ReadWrite)
	c.Assert(err, qt.IsNil)
	c.Cleanup(func() { _ = handle.Close() })
	source, found := handle.Macros().Lookup("analytics", "score")
	c.Assert(found, qt.IsTrue)
	c.Assert(source.Defaults, qt.DeepEquals, map[string]string{"weight": "2"})
	c.Assert(source.SQL, qt.Matches, `CREATE MACRO analytics\.score .*weight := 2.*`)
	var rows int
	c.Assert(handle.Conn().QueryRowContext(c.Context(), "SELECT count(*) FROM analytics.events").Scan(&rows), qt.IsNil)
	c.Assert(rows, qt.Equals, 2)
}

func createMacroDatabase(c *qt.C, path string) {
	c.Helper()
	connector, err := duckdb.NewConnector(path, nil)
	c.Assert(err, qt.IsNil)
	database := sql.OpenDB(connector)
	_, err = database.ExecContext(c.Context(), `
CREATE SCHEMA analytics;
CREATE TABLE analytics.events(id INTEGER);
INSERT INTO analytics.events VALUES (1), (2);
CREATE MACRO analytics.score(value, weight := 2) AS value * weight;
`)
	c.Assert(err, qt.IsNil)
	c.Assert(database.Close(), qt.IsNil)
}

type recordingConnection struct {
	statements []string
	queries    []string
	failAt     int
}

func (e *recordingConnection) ExecContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	e.statements = append(e.statements, statement)
	if e.failAt == len(e.statements) {
		return nil, errors.New("refused")
	}
	return driver.RowsAffected(0), nil
}

func (e *recordingConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	e.queries = append(e.queries, query)
	return &singleRow{values: []driver.Value{int64(0)}}, nil
}

type singleRow struct {
	read   bool
	values []driver.Value
}

func (*singleRow) Columns() []string { return []string{"count"} }
func (*singleRow) Close() error      { return nil }

func (r *singleRow) Next(values []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	copy(values, r.values)
	return nil
}
