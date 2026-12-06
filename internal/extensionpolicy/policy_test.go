package extensionpolicy_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qt "github.com/frankban/quicktest"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestParse_HappyPath(t *testing.T) {
	c := testcheck.New(t)
	fts := artifact(c, "fts.duckdb_extension", "fts")
	vss := artifact(c, "vss.duckdb_extension", "vss")
	policy, err := extensionpolicy.Parse(policyJSON(c, vss, fts))
	c.Assert(err, qt.IsNil)
	c.Assert(policy.Enabled(extensionpolicy.FTS), qt.IsTrue)
	c.Assert(policy.Enabled(extensionpolicy.VSS), qt.IsTrue)
	c.Assert(policy.Identity(), qt.Matches, `[0-9a-f]{64}`)
	artifacts, err := policy.Artifacts()
	c.Assert(err, qt.IsNil)
	c.Assert(artifacts, qt.HasLen, 2)
	c.Assert(artifacts[0].Name, qt.Equals, extensionpolicy.FTS)
	c.Assert(artifacts[1].Name, qt.Equals, extensionpolicy.VSS)
}

func TestParse_EmptyKeepsTheDenyByDefaultPolicy(t *testing.T) {
	c := testcheck.New(t)
	policy, err := extensionpolicy.Parse("")
	c.Assert(err, qt.IsNil)
	c.Assert(policy.Empty(), qt.IsTrue)
	c.Assert(policy.Enabled(extensionpolicy.FTS), qt.IsFalse)
	c.Assert(policy.Identity(), qt.Equals, "")
}

func TestParse_FailurePath(t *testing.T) {
	c := testcheck.New(t)
	valid := artifact(c, "fts.duckdb_extension", "fts")
	tests := []struct {
		name string
		text func() string
		want string
	}{
		{"unknown field", func() string { return `[{"name":"fts","path":"/tmp/a.duckdb_extension","sha256":"00","setting":true}]` }, ".*unknown field.*"},
		{"null instead of an array", func() string { return `null` }, `.*must contain a JSON array`},
		{"unknown extension", func() string { return policyJSON(c, artifact(c, "spatial.duckdb_extension", "spatial")) }, `trusted DuckDB extension "spatial" is not allowed.*`},
		{"duplicate", func() string { return policyJSON(c, valid, valid) }, `trusted DuckDB extension "fts" is declared more than once`},
		{"relative path", func() string {
			return declarationJSON(c, extensionpolicy.Declaration{Name: extensionpolicy.FTS, Path: "fts.duckdb_extension", SHA256: valid.SHA256})
		}, `.*absolute artifact path`},
		{"compressed artifact", func() string { changed := valid; changed.Path += ".gz"; return declarationJSON(c, changed) }, `.*unpacked \.duckdb_extension artifact`},
		{"bad checksum", func() string { changed := valid; changed.SHA256 = "bad"; return declarationJSON(c, changed) }, `.*requires a SHA-256 checksum`},
		{"wrong checksum", func() string {
			changed := valid
			changed.SHA256 = strings.Repeat("0", 64)
			return declarationJSON(c, changed)
		}, `.*does not match its SHA-256 checksum`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := testcheck.New(t)
			policy, err := extensionpolicy.Parse(tc.text())
			c.Assert(err, qt.ErrorMatches, tc.want)
			c.Assert(policy.Empty(), qt.IsTrue)
		})
	}
}

func TestPolicy_RefusesAnArtifactChangedAfterStartup(t *testing.T) {
	c := testcheck.New(t)
	declared := artifact(c, "fts.duckdb_extension", "fts")
	policy, err := extensionpolicy.Parse(policyJSON(c, declared))
	c.Assert(err, qt.IsNil)
	c.Assert(os.WriteFile(declared.Path, []byte("changed"), 0o600), qt.IsNil)
	_, err = policy.Artifacts()
	c.Assert(err, qt.ErrorMatches, `trusted DuckDB extension "fts" artifact does not match its SHA-256 checksum`)
}

func artifact(c *qt.C, file, name string) extensionpolicy.Declaration {
	c.Helper()
	path := filepath.Join(c.TempDir(), file)
	content := []byte("extension-" + name)
	c.Assert(os.WriteFile(path, content, 0o600), qt.IsNil)
	digest := sha256.Sum256(content)
	return extensionpolicy.Declaration{Name: extensionpolicy.Name(name), Path: path, SHA256: hex.EncodeToString(digest[:])}
}

func policyJSON(c *qt.C, declarations ...extensionpolicy.Declaration) string {
	c.Helper()
	data, err := json.Marshal(declarations)
	c.Assert(err, qt.IsNil)
	return string(data)
}

func declarationJSON(c *qt.C, declaration extensionpolicy.Declaration) string {
	c.Helper()
	return policyJSON(c, declaration)
}
