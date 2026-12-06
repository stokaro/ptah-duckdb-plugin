package backend

import (
	"context"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroplan"
)

// PlanDeclarations places native definitions in the SQL export's
// creation graph. This graph has no observed database state.
func (p *Provider) PlanDeclarations(ctx context.Context, request *protocol.PlanDeclarationsRequest) (*protocol.PlannedDeclarations, error) {
	description := p.negotiatedDescription(ctx)
	if err := provider.ValidateDeclarationsRequest(description, request); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	input := &protocol.PlanFeaturesRequest{PlanningId: request.GetDeclarationId(), CommonSteps: request.GetCommonSteps()}
	plan := macroplan.Plan
	if request.GetDeclarationId() == ftsmodel.ServiceID {
		plan = ftsmodel.Plan
	}
	for i, object := range request.GetObjects() {
		create, err := declarationChange("declare-native-"+strconv.Itoa(i), object.GetValue().GetValue())
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		input.Changes = append(input.Changes, &protocol.PlanningChange{Subject: proto.CloneOf(object.GetSubject()), Value: create})
	}
	planned, err := plan(ctx, input)
	if err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	result := &protocol.PlannedDeclarations{Complete: true, Contributions: planned.GetContributions()}
	for _, receipt := range planned.GetChanges() {
		result.Declarations = append(result.Declarations, &protocol.DeclarationReceipt{
			Subject: receipt.GetSubject(), Strategy: receipt.GetStrategy(), Steps: receipt.GetSteps(),
		})
	}
	return result, nil
}

func declarationChange(id string, value *protocol.Envelope) (*protocol.NormalizedValue, error) {
	if value.GetKind() == ftsmodel.Kind {
		definition, err := ftsmodel.DefinitionOf(value, protocol.ValueInput_DESIRED)
		if err != nil {
			return nil, err
		}
		return ftsmodel.CaptureChange(id, protocol.ValueInput_CHANGE, ftsmodel.Change{After: &definition})
	}
	definition, err := macroobject.DefinitionOf(value, protocol.ValueInput_DESIRED)
	if err != nil {
		return nil, err
	}
	owner := macroobject.Owner("", value.GetOwner().GetSchema(), value.GetOwner().GetName())
	return macroobject.CaptureChange(id, owner, nil, &definition)
}
