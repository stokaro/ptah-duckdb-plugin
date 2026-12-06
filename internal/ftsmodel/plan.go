package ftsmodel

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
)

// Plan writes one transactional step per owned FTS change. The source table
// must exist before a build and remain until a removal finishes.
func Plan(ctx context.Context, request *protocol.PlanFeaturesRequest) (*protocol.PlannedFeatures, error) {
	if request.GetPlanningId() != ServiceID {
		return nil, fmt.Errorf("unknown DuckDB FTS planning service")
	}
	result := &protocol.PlannedFeatures{Complete: true}
	contribution := &protocol.PlanningContribution{Owner: ProviderID}
	for i, change := range request.GetChanges() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		definitions, err := ChangeOf(change.GetValue().GetValue(), protocol.ValueInput_CHANGE)
		if err != nil {
			return nil, err
		}
		if err := checkGeneratedNamespace(definitions, request.GetCurrentCommon()); err != nil {
			return nil, err
		}
		id := &protocol.StepIdentity{Owner: ProviderID, Name: fmt.Sprintf("fts-index/%d", i)}
		operation, err := CaptureChange(id.GetName(), protocol.ValueInput_OPERATION, definitions)
		if err != nil {
			return nil, err
		}
		semantics := operation.GetOperationSemantics()
		subject := change.GetSubject()
		source := proto.CloneOf(subject)
		source.Kind = "table"
		contribution.Steps = append(contribution.Steps, &protocol.PlanningStep{
			Id: id,
			Metadata: &protocol.PlanningMetadata{
				Impact: semantics.GetImpact(), Reason: semantics.GetReason(), Transaction: protocol.PlanningMetadata_REQUIRED,
				Effects: []*protocol.PlanningEffect{{Subject: proto.CloneOf(subject), Action: action(definitions)},
					{Subject: source, Action: protocol.PlanningEffect_READ}},
			},
			Operation: &protocol.PlanningOperation{Role: protocol.NativeOperation_STATEMENT, Value: operation, Phase: protocol.PlanningOperation_LIFECYCLE},
		})
		contribution.Dependencies = append(contribution.Dependencies, dependencies(id, definitions, request.GetCommonSteps())...)
		result.Changes = append(result.Changes, &protocol.PlanningReceipt{Subject: proto.CloneOf(subject), Kind: ChangeKind,
			Strategy: semantics.GetReason(), Steps: []*protocol.StepIdentity{proto.CloneOf(id)}})
	}
	if len(contribution.GetSteps()) != 0 {
		result.Contributions = []*protocol.PlanningContribution{contribution}
	}
	return result, nil
}

func checkGeneratedNamespace(change Change, current *protocol.ObservedCommonObjects) error {
	if change.After == nil || change.Before != nil {
		return nil
	}
	name := change.After.GeneratedSchema()
	if slices.ContainsFunc(current.GetNamespaces(), func(namespace *protocol.ObservedNamespace) bool {
		return fold(namespace.GetIdentity().GetName()) == fold(name)
	}) {
		return fmt.Errorf("generated DuckDB FTS schema %q is already an independently managed namespace", name)
	}
	return nil
}

func action(change Change) protocol.PlanningEffect_Action {
	switch {
	case change.Before == nil:
		return protocol.PlanningEffect_CREATE
	case change.After == nil:
		return protocol.PlanningEffect_DROP
	default:
		return protocol.PlanningEffect_ALTER
	}
}

func dependencies(id *protocol.StepIdentity, change Change, common []*protocol.CommonPlanningStep) []*protocol.PlanningDependency {
	definition := change.After
	if definition == nil {
		definition = change.Before
	}
	var result []*protocol.PlanningDependency
	for _, step := range common {
		edge := dependency(id, change, step, *definition)
		if edge != nil {
			result = append(result, edge)
		}
	}
	return result
}

func dependency(id *protocol.StepIdentity, change Change, step *protocol.CommonPlanningStep, definition ftsstate.Definition) *protocol.PlanningDependency {
	var before, after *protocol.StepIdentity
	switch {
	case change.After == nil && step.GetCommonObject().GetDropView() != nil:
		before, after = step.GetId(), id
	case change.After != nil && step.GetCommonObject().GetCreateView() != nil:
		before, after = id, step.GetId()
	default:
		for _, effect := range step.GetMetadata().GetEffects() {
			if !tableEffect(effect, definition) {
				continue
			}
			switch {
			case change.After == nil && effect.GetAction() == protocol.PlanningEffect_DROP:
				before, after = id, step.GetId()
			case change.After != nil && (effect.GetAction() == protocol.PlanningEffect_CREATE || effect.GetAction() == protocol.PlanningEffect_ALTER):
				before, after = step.GetId(), id
			}
		}
	}
	if before == nil || after == nil {
		return nil
	}
	return &protocol.PlanningDependency{Before: proto.CloneOf(before), After: proto.CloneOf(after)}
}

func tableEffect(effect *protocol.PlanningEffect, definition ftsstate.Definition) bool {
	subject := effect.GetSubject()
	schema := subject.GetSchema().GetSource()
	if schema == "" {
		schema = "main"
	}
	return subject.GetKind() == "table" && fold(schema) == fold(definition.Schema) && fold(subject.GetName().GetSource()) == fold(definition.Table)
}

// Statement renders exactly one managed SQL unit per operation, including
// a rebuild so replay can checkpoint it only after the new index exists.
func Statement(operation *protocol.NormalizedValue) (string, error) {
	change, err := ChangeOf(operation.GetValue(), protocol.ValueInput_OPERATION)
	if err != nil {
		return "", err
	}
	switch {
	case change.Before == nil:
		return change.After.MigrationCreateSQL()
	case change.After == nil:
		return change.Before.MigrationDropSQL()
	default:
		return change.After.MigrationRebuildSQL()
	}
}
