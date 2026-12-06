package backend

import (
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
)

func enableFTSModel(engine *protocol.Engine) {
	engine.SqlSchema.Statements = append(engine.SqlSchema.Statements, &protocol.SQLStatementClaim{
		Words: []string{"PRAGMA", "CREATE_FTS_INDEX"}, Selector: ftsmodel.Claim, Models: []string{ftsmodel.Kind},
	})
	for _, representation := range []protocol.ValueInput_Representation{
		protocol.ValueInput_OBSERVED, protocol.ValueInput_DESIRED, protocol.ValueInput_CHANGE, protocol.ValueInput_OPERATION,
	} {
		engine.ValueModels = append(engine.ValueModels, ftsmodel.Model(representation))
	}
	engine.ScopeSelections = append(engine.ScopeSelections, &protocol.ScopeSelection{
		Kind: ftsmodel.Kind, SelectorType: "fts_index", Naming: protocol.ScopeSelection_IN_SCHEMA,
	})
	engine.Comparisons = append(engine.Comparisons, &protocol.ModelComparison{
		Id: ftsmodel.ServiceID, Placement: protocol.ModelComparison_OBJECTS,
		Kinds: []string{ftsmodel.Kind}, ChangeKinds: []string{ftsmodel.ChangeKind},
	})
	engine.Planning = append(engine.Planning, &protocol.ModelPlanning{
		Id: ftsmodel.ServiceID, ChangeKinds: []string{ftsmodel.ChangeKind}, OperationKinds: []string{ftsmodel.OperationKind},
	})
	engine.Reversals = append(engine.Reversals, &protocol.ModelReversal{
		Id: ftsmodel.ServiceID, ChangeKinds: []string{ftsmodel.ChangeKind},
	})
	engine.Declarations = append(engine.Declarations, &protocol.ModelDeclarations{
		Id: ftsmodel.ServiceID, Kinds: []string{ftsmodel.Kind}, OperationKinds: []string{ftsmodel.OperationKind},
	})
}
