package macroobject_test

import (
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestMacroValues_PreserveParametersDefaultsAndBody(t *testing.T) {
	c := testcheck.New(t)
	weight := "coalesce ( NULL , 2 )"
	definition := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "value"}, {Name: "weight", Default: &weight}}, Body: "value * weight"}
	value, err := macroobject.Capture("m", protocol.ValueInput_DESIRED, macroobject.Owner("", "analytics", "score"), definition)
	c.Assert(err, qt.IsNil)
	c.Assert(value.GetCanonicalProjection(), qt.JSONEquals, map[string]any{
		"parameters": []any{map[string]any{"name": "value"}, map[string]any{"name": "weight", "default": weight}},
		"body":       "value * weight",
	})
	decoded, err := macroobject.DefinitionOf(value.GetValue(), protocol.ValueInput_DESIRED)
	c.Assert(err, qt.IsNil)
	c.Assert(decoded, qt.DeepEquals, definition)
}

func TestMacroOperation_RendersCreateReplaceAndDrop(t *testing.T) {
	c := testcheck.New(t)
	before := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "ua"}}, Body: "ua"}
	defaultValue := "'unknown'"
	after := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "ua", Default: &defaultValue}}, Body: "upper(ua)"}
	owner := macroobject.Owner("", "analytics", "browser")
	for _, test := range []struct {
		name          string
		before, after *macroobject.Definition
		want          string
	}{
		{"create", nil, &after, `CREATE MACRO "analytics"."browser"("ua" := 'unknown') AS (upper(ua))`},
		{"replace", &before, &after, `CREATE OR REPLACE MACRO "analytics"."browser"("ua" := 'unknown') AS (upper(ua))`},
		{"drop", &before, nil, `DROP MACRO "analytics"."browser"`},
	} {
		c.Run(test.name, func(c *qt.C) {
			change, err := macroobject.CaptureChange("change", owner, test.before, test.after)
			c.Assert(err, qt.IsNil)
			operation, err := macroobject.CaptureOperation("operation", change)
			c.Assert(err, qt.IsNil)
			statement, err := macroobject.Statement(operation)
			c.Assert(err, qt.IsNil)
			c.Assert(statement, qt.Equals, test.want)
		})
	}
}

func TestMacroValues_RefuseUnsupportedShapes(t *testing.T) {
	c := testcheck.New(t)
	value := func(definition macroobject.Definition) error {
		_, err := macroobject.Capture("m", protocol.ValueInput_DESIRED, macroobject.Owner("", "main", "m"), definition)
		return err
	}
	defaultValue := "2"
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{"empty body", value(macroobject.Definition{}), `a DuckDB scalar macro requires a body`},
		{"duplicate parameter", value(macroobject.Definition{Body: "1", Parameters: []macroobject.Parameter{{Name: "X"}, {Name: "x"}}}), `.*distinct nonempty parameter names`},
		{"required after default", value(macroobject.Definition{Body: "1", Parameters: []macroobject.Parameter{{Name: "x", Default: &defaultValue}, {Name: "y"}}}), `required macro parameter "y" follows.*`},
	} {
		c.Run(test.name, func(c *qt.C) { c.Assert(test.err, qt.ErrorMatches, test.want) })
	}
}
