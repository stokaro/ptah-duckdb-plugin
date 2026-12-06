//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"
	qt "github.com/frankban/quicktest"
	"golang.org/x/mod/semver"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
)

// hostVariable names the Ptah binary the host-driven tests run. The host job
// of the CI workflow builds Ptah at the commit it resolves and sets it; the
// tests skip without it, and that job fails on a skip.
const hostVariable = "PTAH_HOST_TEST_BIN"

// hostManifest returns the host binary and a provider manifest that selects
// this provider, by its digest, for the duckdb engine.
func hostManifest(c *qt.C) (host, manifest string) {
	c.Helper()
	host = os.Getenv(hostVariable)
	if host == "" {
		c.Skip(hostVariable + " names no host binary")
	}
	binary, digest := providerBinary(c)
	selected := map[string]any{
		"executable": binary, "sha256": digest, "provider_id": backend.ProviderID,
		"engines": []any{map[string]any{"id": "duckdb", "aliases": make([]string, 0)}},
	}
	if policy := os.Getenv(extensionpolicy.EnvironmentVariable); policy != "" {
		selected["environment"] = []string{extensionpolicy.EnvironmentVariable + "=" + policy}
	}
	configuration := map[string]any{"format_version": 2, "providers": []any{selected}}
	encoded, err := json.Marshal(configuration)
	c.Assert(err, qt.IsNil)
	manifest = filepath.Join(c.TempDir(), "providers.json")
	c.Assert(os.WriteFile(manifest, encoded, 0o600), qt.IsNil)
	return host, manifest
}

// viewQueriesSince is the provider-sdk version from which a host asks the
// provider whether a declared view's query and the held one are one query
// (contract 25.33): the commit of Ptah's master that added the call. Every
// later commit and release orders after its pseudo-version.
const viewQueriesSince = "v0.30.1-0.20261107163439-64dc845e91a2"

// providerSDKModules are the module paths a host binary links the provider SDK
// under: ptah.run/provider-sdk, or, for Ptah releases up to v0.25.0, the GitHub
// path that SDK releases up to v0.39.0 declare. The SDK kept one version
// sequence across both, so a version read under either compares with the other.
var providerSDKModules = []string{"ptah.run/provider-sdk", "github.com/stokaro/ptah/provider-sdk"}

// hostComparesViewQueries reports whether the host asks the provider whether
// two view queries are one, by the provider-sdk the host binary was built
// with. A host that predates the call compares view queries by its own fold
// of their texts.
func hostComparesViewQueries(c *qt.C) bool {
	c.Helper()
	host, _ := hostManifest(c)
	info, err := buildinfo.ReadFile(host)
	c.Assert(err, qt.IsNil)
	index := slices.IndexFunc(info.Deps, func(module *debug.Module) bool { return slices.Contains(providerSDKModules, module.Path) })
	c.Assert(index >= 0, qt.IsTrue, qt.Commentf("the host binary %s names no provider-sdk", host))
	sdk := info.Deps[index]
	// The module moved after the view comparison call landed. Its newer
	// path identifies that contract even in a local workspace build.
	return sdk.Path == "ptah.run/provider-sdk" || semver.Compare(sdk.Version, viewQueriesSince) >= 0
}

// hostCommand runs one command of the host with this provider selected for
// duckdb, and returns what it wrote to both streams and its error.
func hostCommand(c *qt.C, args ...string) (string, error) {
	c.Helper()
	host, manifest := hostManifest(c)
	ctx, cancel := context.WithTimeout(c.Context(), 5*time.Minute)
	defer cancel()
	output, err := testCommand(ctx, host, append(args, "--provider-config", manifest, "--provider-engine", "duckdb")...).CombinedOutput()
	return string(output), err
}

func hostNegotiates(c *qt.C, feature string) bool {
	c.Helper()
	output, err := hostCommand(c, "providers", "check", "--json")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	var report struct {
		Provider struct {
			Features []string `json:"features"`
		} `json:"provider"`
	}
	c.Assert(json.Unmarshal([]byte(output), &report), qt.IsNil)
	return slices.Contains(report.Provider.Features, feature)
}

// schemaFile writes a desired schema into a new SQL file and returns its
// path.
func schemaFile(c *qt.C, schema string) string {
	c.Helper()
	path := filepath.Join(c.TempDir(), "schema.sql")
	c.Assert(os.WriteFile(path, []byte(schema), 0o600), qt.IsNil)
	return path
}

// planSchema runs ptah schema apply --dry-run of schema against the database
// file at path.
func planSchema(c *qt.C, path, schema string) (string, error) {
	c.Helper()
	return hostCommand(c, "schema", "apply", "--db-url", fileAddress(path), "--schema-file", schemaFile(c, schema), "--dry-run")
}

// applySchema runs ptah schema apply of schema against the database file at
// path, approved in advance.
func applySchema(c *qt.C, path, schema string) (string, error) {
	c.Helper()
	return hostCommand(c, "schema", "apply", "--db-url", fileAddress(path), "--schema-file", schemaFile(c, schema), "--auto-approve")
}

// synced is what the host prints for a database that holds the declared
// schema.
const synced = "Schema is synced, no changes to be made.\n"

// planned is what the host prints for a dry run that plans statements.
func planned(statements ...string) string {
	return "Planned schema changes:\n" + strings.Join(statements, "\n") + "\n"
}

// rows reads a database file the host has closed, opening it read-only in
// the test process, and returns each row of query as its values joined by
// "|", NULL for a missing one.
func rows(c *qt.C, path, query string) []string {
	c.Helper()
	connector, err := duckdb.NewConnector(path+"?access_mode=read_only", nil)
	c.Assert(err, qt.IsNil)
	db := sql.OpenDB(connector)
	defer func() { c.Assert(db.Close(), qt.IsNil) }()
	result, err := db.QueryContext(c.Context(), query)
	c.Assert(err, qt.IsNil)
	defer func() { c.Assert(result.Close(), qt.IsNil) }()
	columns, err := result.Columns()
	c.Assert(err, qt.IsNil)
	var lines []string
	for result.Next() {
		values := make([]sql.NullString, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		c.Assert(result.Scan(targets...), qt.IsNil)
		parts := make([]string, len(values))
		for i, value := range values {
			parts[i] = nullText(value)
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	c.Assert(result.Err(), qt.IsNil)
	return lines
}

// nullText writes a scanned value, NULL when it is missing.
func nullText(value sql.NullString) string {
	if !value.Valid {
		return "NULL"
	}
	return value.String
}

// columnsOf lists the columns of the table name in main: name, type,
// whether it takes NULL, and default.
func columnsOf(c *qt.C, path, name string) []string {
	c.Helper()
	return rows(c, path, fmt.Sprintf(
		"SELECT column_name, data_type, is_nullable, column_default FROM duckdb_columns() WHERE schema_name = 'main' AND table_name = '%s' ORDER BY column_index",
		name))
}

// indexesOf lists the explicit indexes of the database: name and statement.
func indexesOf(c *qt.C, path string) []string {
	c.Helper()
	return rows(c, path, "SELECT index_name, sql FROM duckdb_indexes() ORDER BY index_name")
}

// tablesOf lists the tables of main.
func tablesOf(c *qt.C, path string) []string {
	c.Helper()
	return rows(c, path, "SELECT table_name FROM duckdb_tables() WHERE schema_name = 'main' ORDER BY table_name")
}

// writeFiles writes each body into a new directory under its name and returns
// the directory.
func writeFiles(c *qt.C, files map[string]string) string {
	c.Helper()
	dir := c.TempDir()
	for name, body := range files {
		c.Assert(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600), qt.IsNil)
	}
	return dir
}
