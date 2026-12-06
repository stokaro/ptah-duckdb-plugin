package backend_test

import (
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestDescription_Validates(t *testing.T) {
	c := testcheck.New(t)
	c.Assert(provider.ValidateDescription(backend.Description(), nil), qt.IsNil)
}

func TestDescription_DeclaresTheEngine(t *testing.T) {
	c := testcheck.New(t)
	description := backend.Description()
	c.Assert(description.GetProviderId(), qt.Equals, "github.com/stokaro/ptah-duckdb-plugin")
	c.Assert(description.GetSemanticIdentity(), qt.Equals, "duckdb-2")
	c.Assert(description.GetEngines(), qt.HasLen, 1)
	engine := description.GetEngines()[0]
	c.Assert(engine.GetId(), qt.Equals, "duckdb")
	c.Assert(engine.GetAliases(), qt.DeepEquals, make([]string, 0))
	c.Assert(engine.GetDefaultSchema(), qt.Equals, "main")
	c.Assert(engine.GetIdentifiers().GetTableNames(), qt.Equals, protocol.IdentifierRules_ASCII_CASE_INSENSITIVE)
	c.Assert(engine.GetIdentifiers().GetColumnNames(), qt.Equals, protocol.IdentifierRules_ASCII_CASE_INSENSITIVE)
	c.Assert(engine.GetIdentifiers().GetIndexNames(), qt.Equals, protocol.IdentifierRules_ASCII_CASE_INSENSITIVE)
	c.Assert(engine.GetIdentifiers().GetIndexNamespace(), qt.Equals, protocol.IdentifierRules_SCHEMA)
}

// The one release line is the linked DuckDB's, certified by the link; a host
// that does not read linked lines gets it as best effort, with the version.
func TestDescription_DeclaresTheLinkedReleaseLine(t *testing.T) {
	c := testcheck.New(t)
	lines := backend.Description().GetEngines()[0].GetReleaseLines()
	c.Assert(lines, qt.HasLen, 1)
	c.Assert(lines[0].GetLine(), qt.Equals, "2.0")
	c.Assert(lines[0].GetSupport(), qt.Equals, protocol.ReleaseLine_CERTIFIED)
	c.Assert(lines[0].GetLinked(), qt.Equals, "2.0.0")
	c.Assert(lines[0].GetImage(), qt.Equals, "")
	c.Assert(lines[0].GetNote(), qt.Equals, "The provider executable links this DuckDB, and every test of the provider runs it.")
	older := provider.NegotiatedDescription(backend.Description(), nil).GetEngines()[0].GetReleaseLines()
	c.Assert(older, qt.HasLen, 1)
	c.Assert(older[0].GetSupport(), qt.Equals, protocol.ReleaseLine_BEST_EFFORT)
	c.Assert(older[0].GetLinked(), qt.Equals, "")
	c.Assert(older[0].GetUnprobed(), qt.Equals, "the provider runs the engine it links, version 2.0.0, which this host reads no evidence of")
}

// The provider owns its tables' lifecycle and keeps the migrator's records,
// so it lists the read, the planning services, the execution, the history
// and the dev database services beside what a read carries, and it compares
// view queries and reports what a render leaves out.
func TestDescription_ListsTheFeatures(t *testing.T) {
	c := testcheck.New(t)
	description := backend.Description()
	want := []string{
		"security.vulnerability-scan-not-applicable", provider.InspectFeature, provider.RenderFeature, provider.ExecuteFeature, provider.AnalyzeSQLFeature,
		provider.DecodeSourceFeature, provider.SQLStatementsFeature, provider.SchemaDeclarationsFeature, provider.ValueContextFeature, provider.ErrorReasonsFeature,
		provider.ValidateSchemaFeature, provider.PrepareTablesFeature, provider.ProjectTableCreationsFeature, provider.ColumnsFeature,
		provider.PlanFeaturesFeature, provider.PlanningLifecycleFeature, provider.TableOwnershipFeature, provider.PrimaryKeyChangesFeature,
		provider.ConstraintChangesFeature, provider.CheckEquivalenceFeature, provider.PlanningPolicyFeature, provider.PlanningStatementStyleFeature,
		provider.LocksFeature, provider.TransactionsFeature, provider.HistoryFeature, provider.MetadataFeature, provider.MigrationSplitFeature,
		provider.DevDatabaseFeature, provider.DevCleanupFeature, provider.ReplayGuardFeature, provider.ObservedColumnsFeature,
		provider.ObservedPrimaryKeysFeature, provider.ObservedConstraintsFeature, provider.ObservedUniqueConstraintsFeature,
		provider.ObservedIndexesFeature, provider.ColumnCollationsFeature, provider.EnumColumnsFeature, provider.NormalizeValuesFeature,
		provider.ConvertValuesFeature, provider.CompareModelsFeature, provider.ScopeSelectionsFeature, provider.ReverseChangesFeature,
		provider.CommonObjectsFeature, provider.CommonNamespacesFeature, provider.ViewQueryEquivalenceFeature, "schema.sequence-start-is-next-value",
		provider.RenderOmissionsFeature, provider.LinkedReleaseLinesFeature,
	}
	c.Assert(description.GetFeatures(), qt.DeepEquals, want)
	c.Assert(description.GetEngines()[0].GetFeatures(), qt.DeepEquals, want)
	c.Assert(description.GetEngines()[0].GetCommonObjects().GetKinds(), qt.DeepEquals, []protocol.CommonObjectSupport_Kind{
		protocol.CommonObjectSupport_VIEW, protocol.CommonObjectSupport_SEQUENCE, protocol.CommonObjectSupport_COMMENT,
		protocol.CommonObjectSupport_SCHEMA,
	})
	c.Assert(description.GetEngines()[0].GetSqlSchema().GetMode(), qt.Equals, protocol.SQLSchemaDeclaration_FRAGMENTS)
	c.Assert(description.GetEngines()[0].GetSqlSchema().GetStatements(), qt.HasLen, 2)
}

// The planning service owns every table of the engine without a table
// setting model, plans them as table operations, and an enum column reaches
// it as DuckDB's ENUM type.
func TestDescription_DeclaresThePlanningService(t *testing.T) {
	c := testcheck.New(t)
	engine := backend.Description().GetEngines()[0]
	c.Assert(engine.GetPlanning(), qt.HasLen, 2)
	planning := engine.GetPlanning()[0]
	c.Assert(planning.GetId(), qt.Equals, "duckdb-tables")
	c.Assert(planning.GetOwnsTables(), qt.IsTrue)
	c.Assert(planning.GetParentKinds(), qt.HasLen, 0)
	c.Assert(planning.GetOperationKinds(), qt.DeepEquals, []string{"github.com/stokaro/ptah-duckdb-plugin/table-operation"})
	var models []string
	for _, model := range engine.GetValueModels() {
		models = append(models, model.GetKind()+" "+model.GetRepresentation().String())
	}
	c.Assert(models, qt.DeepEquals, []string{
		"github.com/stokaro/ptah-duckdb-plugin/table-operation OPERATION",
		macroobject.Kind + " OBSERVED", macroobject.Kind + " DESIRED",
		macroobject.ChangeKind + " CHANGE", macroobject.OperationKind + " OPERATION",
	})
	c.Assert(engine.GetPlanning()[1].GetId(), qt.Equals, macroobject.ServiceID)
	c.Assert(engine.GetPlanning()[1].GetChangeKinds(), qt.DeepEquals, []string{macroobject.ChangeKind})
	c.Assert(engine.GetPlanning()[1].GetOperationKinds(), qt.DeepEquals, []string{macroobject.OperationKind})
	c.Assert(engine.GetComparisons(), qt.HasLen, 1)
	c.Assert(engine.GetComparisons()[0].GetKinds(), qt.DeepEquals, []string{macroobject.Kind})
	c.Assert(engine.GetEnumColumns().GetForm(), qt.Equals, protocol.EnumColumns_VALUES_TYPE)
}

// The provider needs the first minor of contract 26. Features negotiate table
// ownership and the other compatible additions independently.
func TestDescription_NeedsContract26(t *testing.T) {
	c := testcheck.New(t)
	minimum := provider.MinimumContract(backend.Description())
	c.Assert(minimum.GetMajor(), qt.Equals, provider.Revision)
	c.Assert(minimum.GetMinor(), qt.Equals, uint32(0))
	c.Assert(minimum.GetMinor() <= provider.ContractMinor, qt.IsTrue)
}

func TestServer_Validates(t *testing.T) {
	c := testcheck.New(t)
	c.Assert(backend.Server().Validate(), qt.IsNil)
}

func TestServer_RefusesAServiceTheDescriptionDoesNotAdvertise(t *testing.T) {
	c := testcheck.New(t)
	server := backend.Server()
	server.Description.Features = append(server.Description.Features, provider.SeedsFeature)
	c.Assert(server.Validate(), qt.ErrorIs, provider.ErrProtocol)
}
