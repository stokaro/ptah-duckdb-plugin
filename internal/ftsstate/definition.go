// Package ftsstate describes the source and materialized schema of one
// DuckDB full-text index. It keeps authored options because the extension
// does not store a recoverable copy of every option in its catalog.
package ftsstate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ddl"
)

// Definition is the source and fully specified options of one FTS index.
// The supported stopword sets are DuckDB's bundled English list and no list.
type Definition struct {
	Schema       string   `json:"schema"`
	Table        string   `json:"table"`
	Identifier   string   `json:"identifier"`
	Fields       []string `json:"fields"`
	Stemmer      string   `json:"stemmer"`
	Stopwords    string   `json:"stopwords"`
	Ignore       string   `json:"ignore"`
	StripAccents bool     `json:"strip_accents"`
	Lower        bool     `json:"lower"`
}

// GeneratedSchema is DuckDB's schema name for the materialized index.
func (d Definition) GeneratedSchema() string {
	return "fts_" + d.Schema + "_" + d.Table
}

// Validate checks the supported FTS input independently of catalog evidence.
func (d Definition) Validate() error {
	if !name(d.Schema) || !name(d.Table) || !name(d.Identifier) || len(d.Fields) == 0 {
		return fmt.Errorf("a DuckDB FTS index needs a schema, a source table, an identifier, and explicit text fields")
	}
	if !slices.Contains([]string{"porter", "none"}, d.Stemmer) || !slices.Contains([]string{"english", "none"}, d.Stopwords) {
		return fmt.Errorf("DuckDB FTS supports porter or no stemming and bundled English or no stopwords")
	}
	if strings.ContainsRune(d.Ignore, 0) {
		return fmt.Errorf("a DuckDB FTS ignore pattern cannot contain a NUL")
	}
	seen := make(map[string]bool)
	for _, field := range d.Fields {
		key := asciiFold(field)
		if !name(field) || seen[key] {
			return fmt.Errorf("DuckDB FTS text fields must be distinct explicit column names")
		}
		seen[key] = true
	}
	return nil
}

// CreateSQL builds an index using a known definition. The extension's
// overwrite option is intentionally absent. Rebuilds drop a verified owner
// inside the same transaction before creating its replacement.
func (d Definition) CreateSQL() (string, error) {
	if err := d.Validate(); err != nil {
		return "", err
	}
	arguments := []string{d.source(), ddl.Literal(d.Identifier)}
	for _, field := range d.Fields {
		arguments = append(arguments, ddl.Literal(field))
	}
	arguments = append(arguments, "stemmer = "+ddl.Literal(d.Stemmer), "stopwords = "+ddl.Literal(d.Stopwords),
		"ignore = "+ddl.Literal(d.Ignore), fmt.Sprintf("strip_accents = %t", d.StripAccents), fmt.Sprintf("lower = %t", d.Lower))
	return "PRAGMA create_fts_index(" + strings.Join(arguments, ", ") + ")", nil
}

// DropSQL drops the generated index of an already verified owner.
func (d Definition) DropSQL() (string, error) {
	if err := d.Validate(); err != nil {
		return "", err
	}
	return "PRAGMA drop_fts_index(" + d.source() + ")", nil
}

func name(value string) bool {
	return value != "" && value != "*" && !strings.ContainsRune(value, 0)
}

func (d Definition) source() string { return ddl.Literal(ddl.Qualified(d.Schema, d.Table)) }

func equalDefinitions(a, b Definition) bool {
	return a.Schema == b.Schema && a.Table == b.Table && a.Identifier == b.Identifier &&
		slices.Equal(a.Fields, b.Fields) && a.Stemmer == b.Stemmer && a.Stopwords == b.Stopwords &&
		a.Ignore == b.Ignore && a.StripAccents == b.StripAccents && a.Lower == b.Lower
}

func asciiFold(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}
