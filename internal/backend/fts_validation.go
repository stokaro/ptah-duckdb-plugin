package backend

import (
	"fmt"
	"slices"

	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/catalog"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
)

type ftsSource struct{ schema, table string }

func validateFTSDeclarations(request *protocol.ValidateSchemaRequest, tables map[ftsSource]catalog.Table) []*protocol.SchemaDiagnostic {
	generated := make(map[string]bool)
	for _, namespace := range request.GetNamespaces() {
		generated[foldASCII(namespace.GetName())] = true
	}
	var diagnostics []*protocol.SchemaDiagnostic
	for _, record := range request.GetFeatures().GetObjects().GetRecords() {
		if record.GetKind() != ftsmodel.Kind {
			continue
		}
		definition, err := ftsmodel.DefinitionOf(record.GetValue().GetValue(), protocol.ValueInput_DESIRED)
		if err == nil {
			err = validateFTSSource(definition, tables, generated)
		}
		if err != nil {
			subject := record.GetSubject()
			diagnostics = append(diagnostics, &protocol.SchemaDiagnostic{Code: protocol.SchemaDiagnostic_INVALID_SCHEMA,
				Kind: "full-text index", Object: subject.GetSchema().GetSource() + "." + subject.GetName().GetSource(), Message: err.Error()})
		}
	}
	return diagnostics
}

func validateFTSSource(definition ftsstate.Definition, tables map[ftsSource]catalog.Table, generated map[string]bool) error {
	name := foldASCII(definition.GeneratedSchema())
	if generated[name] {
		return fmt.Errorf("generated DuckDB FTS schema %q conflicts with a declared schema or another index", definition.GeneratedSchema())
	}
	generated[name] = true
	table, found := tables[ftsSource{schema: definition.Schema, table: definition.Table}]
	if !found {
		return fmt.Errorf("DuckDB FTS requires its source table %q.%q in the same schema declaration", definition.Schema, definition.Table)
	}
	if table.PrimaryKey == nil || !slices.Equal(table.PrimaryKey.Columns, []string{definition.Identifier}) {
		return fmt.Errorf("DuckDB FTS requires identifier %q as the source table's single primary key column", definition.Identifier)
	}
	for _, field := range definition.Fields {
		if !slices.ContainsFunc(table.Columns, func(column catalog.Column) bool { return column.Name == field && column.Type == "VARCHAR" }) {
			return fmt.Errorf("DuckDB FTS requires text column %q on its source table", field)
		}
	}
	return nil
}
