package ftsstate_test

import (
	"testing"

	qt "github.com/frankban/quicktest"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestFTSDeclarationRoundTripsTheExplicitDefinition(t *testing.T) {
	c := testcheck.New(t)
	definition := ftsstate.Definition{Schema: "analytics", Table: "chunk.with-dot", Identifier: "id",
		Fields: []string{"text", "title"}, Stemmer: "porter", Stopwords: "none", Ignore: "[^a-z',]", StripAccents: true, Lower: false}
	create, err := definition.CreateSQL()
	c.Assert(err, qt.IsNil)

	decoded, err := ftsstate.ParseDeclaration(create)

	c.Assert(err, qt.IsNil)
	c.Assert(decoded, qt.DeepEquals, definition)
	c.Assert(decoded.GeneratedSchema(), qt.Equals, "fts_analytics_chunk.with-dot")
}

func TestFTSDeclarationRefusesUnmodeledArguments(t *testing.T) {
	const root = "PRAGMA create_fts_index('chunk', 'id', 'body'"
	for _, row := range []struct {
		name, sql, want string
	}{
		{"overwrite", root + ", overwrite = 1)", `.*unsupported FTS index option "overwrite"`},
		{"wildcard", "PRAGMA create_fts_index('chunk', 'id', '*', stemmer='porter', stopwords='none', ignore='x', strip_accents=true, lower=true)",
			".*text fields must be distinct explicit column names"},
		{"missing option", root + ")", ".*must state its stemmer option"},
		{"unrelated text", "PRAGMA enable_profiling", ".*needs one CREATE_FTS_INDEX pragma"},
		{"multiple statements", root + "); SET enable_external_access=true", ".*needs one CREATE_FTS_INDEX pragma"},
	} {
		t.Run(row.name, func(t *testing.T) {
			c := testcheck.New(t)

			_, err := ftsstate.ParseDeclaration(row.sql)

			c.Assert(err, qt.ErrorMatches, row.want)
		})
	}
}
