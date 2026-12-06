//go:build integration

package integration_test

import (
	"strings"
	"testing"

	qt "github.com/frankban/quicktest"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestHostManagesScalarMacros(t *testing.T) {
	c := testcheck.New(t)
	path := seedFile(c, "items.duckdb", []string{scalarMacroSchema, scalarMacroRow})
	checkScalarMacroPlanning(c, path)
}

func TestHostOrdersMacroDependencies(t *testing.T) {
	c := testcheck.New(t)
	base := "CREATE TABLE items(id INTEGER PRIMARY KEY);"
	path := seedFile(c, "dependent-macros.duckdb", []string{base})
	assertHostMacroDependencies(c, path, base)
}

func assertHostMacroDependencies(c *qt.C, path, base string) {
	c.Helper()
	if !hostNegotiates(c, provider.SQLStatementsFeature) {
		c.Log("this host uses the old SQL grammar; the compatibility refusal is covered by TestHostManagesScalarMacros")
		return
	}
	desired := base + `
		CREATE MACRO z_helper(x) AS (x + 1);
		CREATE MACRO a_caller(x) AS z_helper(x);
		CREATE VIEW v AS SELECT a_caller(41) AS result;
	`
	plan, err := planSchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	assertStatementOrder(c, plan, `CREATE MACRO "main"."z_helper"`, `CREATE MACRO "main"."a_caller"`, `CREATE VIEW "main"."v"`)
	output, err := applySchema(c, path, desired)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(rows(c, path, "SELECT result FROM v"), qt.DeepEquals, []string{"42"})

	plan, err = planSchema(c, path, base)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	assertStatementOrder(c, plan, `DROP VIEW "main"."v"`, `DROP MACRO "main"."a_caller"`, `DROP MACRO "main"."z_helper"`)
	output, err = applySchema(c, path, base)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(scalarMacroNames(c, path), qt.HasLen, 0)
}

func assertStatementOrder(c *qt.C, plan string, statements ...string) {
	c.Helper()
	offset := -1
	for _, statement := range statements {
		next := strings.Index(plan, statement)
		c.Assert(next > offset, qt.IsTrue, qt.Commentf("expected %q in order in %s", statement, plan))
		offset = next
	}
}

func checkScalarMacroPlanning(c *qt.C, path string) {
	c.Helper()
	if !hostNegotiates(c, provider.SQLStatementsFeature) {
		assertOlderHostRefusesMacros(c, path)
		return
	}
	names := scalarMacroNames(c, path)
	c.Assert(names, qt.DeepEquals, []string{"display_label", "short_code", "size_band", "sku_prefix"})

	output, err := planSchema(c, path, scalarMacroSchema)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)
	inspected, err := hostCommand(c, "schema", "inspect", "--db-url", fileAddress(path), "--format", "sql")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", inspected))
	c.Assert(inspected, qt.Contains, `CREATE MACRO "main"."sku_prefix"`)
	output, err = planSchema(c, path, inspected)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)

	added := addItemNotesColumn(c, scalarMacroSchema)
	up, _ := generateMigration(c, path, added)
	c.Assert(up, qt.Contains, `ALTER TABLE "main"."items" ADD COLUMN "notes" VARCHAR;`)
	c.Assert(up, qt.Not(qt.Contains), "MACRO")
	output, err = applySchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(scalarMacroNames(c, path), qt.DeepEquals, names)
	c.Assert(rows(c, path, "SELECT display_label(raw_label), notes FROM items"), qt.DeepEquals, []string{"untitled|NULL"})

	changed := changeDisplayLabelMacro(c, added)
	up, down := generateMigration(c, path, changed)
	c.Assert(up, qt.Contains, `CREATE OR REPLACE MACRO "main"."display_label"`)
	c.Assert(up, qt.Contains, "'missing'")
	c.Assert(down, qt.Contains, `CREATE OR REPLACE MACRO "main"."display_label"`)
	c.Assert(down, qt.Contains, "'untitled'")
	output, err = planSchema(c, path, changed)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Contains, `CREATE OR REPLACE MACRO "main"."display_label"`)
	output, err = applySchema(c, path, changed)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	output, err = planSchema(c, path, changed)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)
	c.Assert(scalarMacroNames(c, path), qt.DeepEquals, names)
	c.Assert(rows(c, path, scalarMacroQuery), qt.DeepEquals, []string{"sample|small|missing|abc"})
}

func assertOlderHostRefusesMacros(c *qt.C, path string) {
	c.Helper()
	output, err := hostCommand(c, "schema", "inspect", "--db-url", fileAddress(path))
	c.Assert(err, qt.IsNotNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Contains, "needs a host that reads "+provider.SQLStatementsFeature)
}
