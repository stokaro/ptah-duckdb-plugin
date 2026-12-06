package backend_test

import (
	"math"
	"slices"
	"testing"

	qt "github.com/frankban/quicktest"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestDecodeSource_DuckDBMacro(t *testing.T) {
	c := testcheck.New(t)
	ctx := provider.ContextWithHostFeatures(c.Context(), provider.TwoWayFeatures())
	description := provider.NegotiatedDescription(backend.Description(), provider.TwoWayFeatures())
	request := macroSourceRequest(description, "CREATE MACRO analytics.referrer(value, fallback := 'direct') AS coalesce(value, fallback)")

	reply, err := backend.New().DecodeSource(ctx, request)

	c.Assert(err, qt.IsNil)
	c.Assert(provider.ValidateDecodedSource(description, request, reply), qt.IsNil)
	value := reply.GetDocuments()[0].GetFragments()[0].GetValues()[0].GetValue().GetValue()
	c.Assert(value.GetOwner().GetSchema(), qt.Equals, "analytics")
	c.Assert(value.GetOwner().GetName(), qt.Equals, "referrer")
	definition, err := macroobject.DefinitionOf(value, protocol.ValueInput_DESIRED)
	c.Assert(err, qt.IsNil)
	c.Assert(definition.Parameters, qt.HasLen, 2)
	c.Assert(definition.Parameters[1].Default, qt.DeepEquals, new("'direct'"))
}

func TestDecodeSource_RefusesUnsupportedMacroForms(t *testing.T) {
	for _, test := range []struct {
		name, statement, reason string
	}{
		{"table macro", "CREATE MACRO rows(n) AS TABLE SELECT range AS value FROM range(n)", `schema "main" holds table macro "rows"`},
		{"overload", "CREATE MACRO pick (a) AS a, (a, b) AS a + b", `schema "main" holds overloaded macro "pick"`},
		{"extra statement", "CREATE MACRO x() AS 1; CREATE TABLE extra(id INTEGER)", "requires one persistent CREATE MACRO declaration"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := testcheck.New(t)
			ctx := provider.ContextWithHostFeatures(c.Context(), provider.TwoWayFeatures())
			request := macroSourceRequest(backend.Description(), test.statement)

			reply, err := backend.New().DecodeSource(ctx, request)

			c.Assert(err, qt.ErrorMatches, ".*"+test.reason+".*")
			c.Assert(reply, qt.IsNil)
		})
	}
}

func macroSourceRequest(description *protocol.Description, statement string) *protocol.DecodeSourceRequest {
	engine := description.GetEngines()[0]
	claim := engine.GetSqlSchema().GetStatements()[0]
	length := len(statement)
	if uint64(length) >= math.MaxUint32 {
		panic("test macro exceeds the source position range")
	}
	return &protocol.DecodeSourceRequest{Engine: engine.GetId(), TargetFeatures: slices.Clone(engine.GetFeatures()),
		Documents: []*protocol.SourceDocument{{Id: "schema", File: "schema.sql", ByteLength: uint64(length), Format: protocol.SourceDocument_SQL,
			Models: []*protocol.ValueModel{macroobject.DesiredModel()}, Fragments: []*protocol.SourceFragment{{
				Id: "macro", Selector: claim.GetSelector(), SqlStatement: proto.CloneOf(claim),
				Content: &protocol.SourceFragment_Sql{Sql: statement},
				Span: &protocol.SourceSpan{Start: &protocol.SourcePosition{Line: 1, Column: 1},
					End: &protocol.SourcePosition{ByteOffset: uint64(length), Line: 1, Column: uint32(uint64(length) + 1)}},
			}}}},
	}
}
