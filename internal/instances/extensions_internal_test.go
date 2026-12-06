package instances

// White-box testing required: the exported registry deliberately hides the
// connection initializer's exact LOAD and confinement sequence.

import (
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	qt "github.com/frankban/quicktest"
	"google.golang.org/grpc/codes"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestInitializeExtensions_LoadsOnlyTheArtifactsThenConfinesTheDatabase(t *testing.T) {
	c := testcheck.New(t)
	execer := &recordingExecer{}
	err := initializeExtensions(c.Context(), execer, []extensionpolicy.Artifact{
		{Name: extensionpolicy.FTS, Path: "/trusted/it's-fts.duckdb_extension"},
		{Name: extensionpolicy.VSS, Path: "/trusted/vss.duckdb_extension"},
	})
	c.Assert(err, qt.IsNil)
	c.Assert(execer.statements, qt.DeepEquals, []string{
		"LOAD '/trusted/it''s-fts.duckdb_extension'",
		"LOAD '/trusted/vss.duckdb_extension'",
		"SET enable_external_access=false",
	})
}

func TestInitializeExtensions_ConfinesTheDatabaseAfterALoadFailure(t *testing.T) {
	c := testcheck.New(t)
	execer := &recordingExecer{failAt: 1}
	err := initializeExtensions(c.Context(), execer, []extensionpolicy.Artifact{
		{Name: extensionpolicy.FTS, Path: "/trusted/fts.duckdb_extension"},
		{Name: extensionpolicy.VSS, Path: "/trusted/vss.duckdb_extension"},
	})
	c.Assert(err, qt.ErrorMatches, `trusted DuckDB extension "fts" could not be loaded`)
	c.Assert(execer.statements, qt.DeepEquals, []string{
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

type recordingExecer struct {
	statements []string
	failAt     int
}

func (e *recordingExecer) ExecContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	e.statements = append(e.statements, statement)
	if e.failAt == len(e.statements) {
		return nil, errors.New("refused")
	}
	return driver.RowsAffected(0), nil
}
