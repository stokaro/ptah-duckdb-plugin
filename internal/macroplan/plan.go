// Package macroplan lowers DuckDB scalar-macro changes to executable
// operations. DuckDB binds calls when it creates a macro. Referenced macros
// precede their callers and both precede a dependent view. A removal follows
// common changes so a view can release its use of the macro first.
package macroplan

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

// Plan owns every macro change assigned to the DuckDB macro planning
// service. Each change becomes one standalone lifecycle statement and one
// receipt. The explicit edges make macro creation precede common table and
// view work, and make macro removal follow it.
func Plan(ctx context.Context, request *protocol.PlanFeaturesRequest) (*protocol.PlannedFeatures, error) {
	if request.GetPlanningId() != macroobject.ServiceID {
		return nil, fmt.Errorf("the request names another planning service")
	}
	result := &protocol.PlannedFeatures{Complete: true}
	contribution := &protocol.PlanningContribution{Owner: macroobject.ProviderID}
	group := make([]macroStep, 0, len(request.GetChanges()))
	for index, change := range request.GetChanges() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pair, err := macroobject.ChangeOf(change.GetValue().GetValue(), protocol.ValueInput_CHANGE)
		if err != nil {
			return nil, fmt.Errorf("macro change %d: %w", index, err)
		}
		id := &protocol.StepIdentity{Owner: macroobject.ProviderID,
			Name: fmt.Sprintf("macro/%04d/%s.%s", index, change.GetSubject().GetSchema().GetSource(), change.GetSubject().GetName().GetSource())}
		operation, err := macroobject.CaptureOperation(id.GetName(), change.GetValue())
		if err != nil {
			return nil, fmt.Errorf("macro change %d: %w", index, err)
		}
		action, strategy := actionAndStrategy(pair)
		semantics := operation.GetOperationSemantics()
		step := &protocol.PlanningStep{
			Id: id,
			Metadata: &protocol.PlanningMetadata{
				Impact: semantics.GetImpact(), Reason: semantics.GetReason(), Transaction: protocol.PlanningMetadata_ALLOWED,
				Effects: []*protocol.PlanningEffect{{Subject: proto.CloneOf(change.GetSubject()), Action: action}},
			},
			Operation: &protocol.PlanningOperation{Role: protocol.NativeOperation_STATEMENT, Value: operation, Phase: protocol.PlanningOperation_LIFECYCLE},
		}
		contribution.Steps = append(contribution.Steps, step)
		group = append(group, macroStep{id: id, schema: change.GetSubject().GetSchema().GetSource(),
			name: change.GetSubject().GetName().GetSource(), before: pair.Before, after: pair.After})
		result.Changes = append(result.Changes, &protocol.PlanningReceipt{Subject: proto.CloneOf(change.GetSubject()), Kind: macroobject.ChangeKind,
			Strategy: strategy, Steps: []*protocol.StepIdentity{proto.CloneOf(id)}})
		for _, common := range request.GetCommonSteps() {
			// The host also sends empty scheduling markers. Their edges
			// already bound the lifecycle window.
			if len(common.GetMetadata().GetEffects()) == 0 && common.GetCommonObject() == nil {
				continue
			}
			dependency := &protocol.PlanningDependency{Before: proto.CloneOf(id), After: proto.CloneOf(common.GetId())}
			// A new macro needs its namespace to exist. Removing the
			// namespace in turn requires dropping its macros first.
			createsSchema := common.GetCommonObject().GetCreateSchema() != nil
			dropsSchema := common.GetCommonObject().GetDropSchema() != nil
			if pair.After == nil && !dropsSchema || pair.After != nil && createsSchema {
				dependency.Before, dependency.After = dependency.After, dependency.Before
			}
			contribution.Dependencies = append(contribution.Dependencies, dependency)
		}
	}
	dependencies, err := macroDependencies(group)
	if err != nil {
		return nil, err
	}
	contribution.Dependencies = append(contribution.Dependencies, dependencies...)
	if len(contribution.GetSteps()) > 0 {
		result.Contributions = []*protocol.PlanningContribution{contribution}
	}
	return result, ctx.Err()
}

func actionAndStrategy(change macroobject.Change) (protocol.PlanningEffect_Action, string) {
	switch {
	case change.Before == nil:
		return protocol.PlanningEffect_CREATE, "Create the scalar macro before dependent schema objects"
	case change.After == nil:
		return protocol.PlanningEffect_DROP, "Drop the scalar macro after dependent schema objects"
	default:
		return protocol.PlanningEffect_ALTER, "Replace the scalar macro before dependent schema objects"
	}
}
