package tableplan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/coltype"
	"github.com/stokaro/ptah-duckdb-plugin/internal/duckdbsql"
)

// HNSWChangeRefusal protects indexed vectors and checks option changes for
// hosts that cannot compare persisted index settings.
func HNSWChangeRefusal(table *protocol.TablePreparationInput, features []string) string {
	desired := table.GetDesired()
	for _, current := range table.GetCurrent().GetIndexes() {
		if current.GetMethod() != "HNSW" {
			continue
		}
		if reason := hnswVectorChange(table, current); reason != "" {
			return reason
		}
		if slices.Contains(features, provider.IndexStorageParametersFeature) {
			continue
		}
		declared := declaredIndex(desired, current.GetName())
		if IndexMethod(declared) != "HNSW" {
			continue
		}
		options, err := duckdbsql.HNSWOptions(declared.GetStorageParameters())
		if err != nil {
			return fmt.Sprintf("HNSW index %q: %v", declared.GetName(), err)
		}
		if !maps.Equal(current.GetStorageParameters(), options) {
			return fmt.Sprintf("HNSW index %q changes persistent options. Ptah cannot plan this rebuild. Drop the index and recreate it with the new options in a reviewed migration", declared.GetName())
		}
	}
	return ""
}

func hnswVectorChange(table *protocol.TablePreparationInput, index *protocol.ObservedIndex) string {
	columns := index.GetColumns()
	if len(columns) != 1 {
		return fmt.Sprintf("HNSW index %q does not report one vector column", index.GetName())
	}
	desired := table.GetDesired()
	column := declaredColumn(desired, columns[0])
	if column == nil {
		return ""
	}
	for _, current := range table.GetCurrent().GetColumns() {
		if foldASCII(current.GetName()) == foldASCII(columns[0]) &&
			!strings.EqualFold(current.GetDataType(), ColumnType(desired, column)) {
			return fmt.Sprintf("HNSW index %q uses column %q, whose vector type changes; populate new vectors in a reviewed data migration", index.GetName(), column.GetName())
		}
	}
	return ""
}

func hnswColumnRefusal(table *protocol.DeclaredTable, index *protocol.DeclaredIndex) string {
	keys := index.GetFields()
	if parts := index.GetParts(); len(parts) != 0 {
		keys = []string{parts[0].GetColumn()}
	}
	column := declaredColumn(table, keys[0])
	kind, err := coltype.Parse(strings.ToUpper(ColumnType(table, column)))
	if column == nil || column.GetGeneratedExpression() != "" ||
		err != nil || kind.Kind != coltype.Array || kind.Elem.Kind != coltype.Base || kind.Elem.Name != "FLOAT" {
		return "requires a stored FLOAT vector column with a fixed dimension"
	}
	return ""
}
