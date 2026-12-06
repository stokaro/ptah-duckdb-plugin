// Package extensionpolicy reads the operator's explicit trust decision for
// DuckDB extensions. The policy belongs to one provider process, so live,
// scratch and provisioned dev databases all open with the same extensions.
package extensionpolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// EnvironmentVariable is the one provider-manifest entry that configures
// trusted DuckDB extensions. Its value is a JSON array of Declaration values.
const EnvironmentVariable = "PTAH_DUCKDB_TRUSTED_EXTENSIONS"

const maxConfigurationBytes = 64 << 10

// Name is an extension this provider knows how to use safely.
type Name string

// The extensions accepted by the policy. No configuration can add another
// extension name or a DuckDB setting.
const (
	FTS Name = "fts"
	VSS Name = "vss"
)

// Declaration is one reviewed local extension artifact. Path must name an
// unpacked .duckdb_extension file and SHA256 binds the exact bytes.
type Declaration struct {
	Name   Name   `json:"name"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Artifact is a verified declaration in the form the database loader needs.
type Artifact struct {
	Name   Name
	Path   string
	SHA256 [sha256.Size]byte
}

// Policy is the immutable extension policy of one provider process. Its zero
// value trusts no loadable extension and preserves the provider's old policy.
type Policy struct{ artifacts []Artifact }

// FromEnvironment reads only EnvironmentVariable. Ptah starts executable
// providers with an explicit environment allowlist, so a value reaches this
// function only when the provider manifest names it.
func FromEnvironment() (Policy, error) {
	return Parse(os.Getenv(EnvironmentVariable))
}

// Parse validates a policy and verifies every artifact before the provider
// starts serving. Empty text means the deny-by-default policy.
func Parse(text string) (Policy, error) {
	if text == "" {
		return Policy{}, nil
	}
	if len(text) > maxConfigurationBytes {
		return Policy{}, fmt.Errorf("%s exceeds 64 KiB", EnvironmentVariable)
	}
	if !strings.HasPrefix(strings.TrimSpace(text), "[") {
		return Policy{}, fmt.Errorf("%s must contain a JSON array", EnvironmentVariable)
	}
	decoder := json.NewDecoder(bytes.NewBufferString(text))
	decoder.DisallowUnknownFields()
	var declarations []Declaration
	if err := decoder.Decode(&declarations); err != nil {
		return Policy{}, fmt.Errorf("parse %s: %w", EnvironmentVariable, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return Policy{}, fmt.Errorf("%s must contain one JSON array", EnvironmentVariable)
	}
	if len(declarations) > 2 {
		return Policy{}, fmt.Errorf("%s accepts only fts and vss", EnvironmentVariable)
	}
	policy := Policy{artifacts: make([]Artifact, 0, len(declarations))}
	seen := make(map[Name]bool, len(declarations))
	for _, declaration := range declarations {
		artifact, err := verifyDeclaration(declaration)
		if err != nil {
			return Policy{}, err
		}
		if seen[artifact.Name] {
			return Policy{}, fmt.Errorf("trusted DuckDB extension %q is declared more than once", artifact.Name)
		}
		seen[artifact.Name] = true
		policy.artifacts = append(policy.artifacts, artifact)
	}
	slices.SortFunc(policy.artifacts, func(a, b Artifact) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return policy, nil
}

// Enabled reports whether name is part of the explicit policy.
func (p Policy) Enabled(name Name) bool {
	return slices.ContainsFunc(p.artifacts, func(artifact Artifact) bool { return artifact.Name == name })
}

// Empty reports whether no loadable extension is trusted.
func (p Policy) Empty() bool { return len(p.artifacts) == 0 }

// Identity is the stable digest of the extension names and exact artifact
// bytes the policy authorizes. Artifact paths are deployment details, so the
// same bytes copied to another absolute path keep the same identity.
func (p Policy) Identity() string {
	if p.Empty() {
		return ""
	}
	hash := sha256.New()
	for _, artifact := range p.artifacts {
		_, _ = io.WriteString(hash, string(artifact.Name))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(artifact.SHA256[:])
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// Artifacts returns a copy in stable name order. It verifies the files again,
// so bytes changed after provider startup are refused before a database opens.
func (p Policy) Artifacts() ([]Artifact, error) {
	result := slices.Clone(p.artifacts)
	for _, artifact := range result {
		if err := verifyArtifact(artifact); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func verifyDeclaration(declaration Declaration) (Artifact, error) {
	if declaration.Name != FTS && declaration.Name != VSS {
		return Artifact{}, fmt.Errorf("trusted DuckDB extension %q is not allowed; use fts or vss", declaration.Name)
	}
	if !filepath.IsAbs(declaration.Path) {
		return Artifact{}, fmt.Errorf("trusted DuckDB extension %q requires an absolute artifact path", declaration.Name)
	}
	if !strings.HasSuffix(strings.ToLower(declaration.Path), ".duckdb_extension") {
		return Artifact{}, fmt.Errorf("trusted DuckDB extension %q requires an unpacked .duckdb_extension artifact", declaration.Name)
	}
	digest, err := hex.DecodeString(declaration.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return Artifact{}, fmt.Errorf("trusted DuckDB extension %q requires a SHA-256 checksum", declaration.Name)
	}
	resolved, err := filepath.EvalSymlinks(declaration.Path)
	if err != nil {
		return Artifact{}, fmt.Errorf("trusted DuckDB extension %q artifact is unavailable", declaration.Name)
	}
	artifact := Artifact{Name: declaration.Name, Path: resolved}
	copy(artifact.SHA256[:], digest)
	if err := verifyArtifact(artifact); err != nil {
		return Artifact{}, err
	}
	return artifact, nil
}

func verifyArtifact(artifact Artifact) error {
	file, err := os.Open(artifact.Path) // #nosec G304 -- the operator explicitly names and hashes this artifact.
	if err != nil {
		return fmt.Errorf("trusted DuckDB extension %q artifact is unavailable", artifact.Name)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("trusted DuckDB extension %q artifact is not a regular file", artifact.Name)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("trusted DuckDB extension %q artifact could not be read", artifact.Name)
	}
	if !bytes.Equal(hash.Sum(nil), artifact.SHA256[:]) {
		return fmt.Errorf("trusted DuckDB extension %q artifact does not match its SHA-256 checksum", artifact.Name)
	}
	return nil
}
