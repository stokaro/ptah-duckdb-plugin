package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

// ReverseChanges swaps the definitions of an accepted native change.
// The forward state describes what remains after that change runs.
func (*Provider) ReverseChanges(ctx context.Context, request *protocol.ReverseChangesRequest) (*protocol.ReversedChanges, error) {
	reply := &protocol.ReversedChanges{Complete: true}
	for _, change := range request.GetChanges() {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		value := change.GetValue()
		if value.GetValue().GetKind() == ftsmodel.ChangeKind {
			reversed, err := reverseFTS(change)
			if err != nil {
				return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
			}
			reply.Changes = append(reply.Changes, reversed)
			continue
		}
		definitions, err := macroobject.ChangeOf(value.GetValue(), protocol.ValueInput_CHANGE)
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		owner := value.GetValue().GetOwner()
		reverse, err := macroobject.CaptureChange(value.GetId(), owner, definitions.After, definitions.Before)
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.Internal, err.Error())
		}
		forward := &protocol.ForwardState{Kind: macroobject.Kind, Placement: protocol.ForwardState_OBJECT}
		if definitions.After != nil {
			forward.Value, err = macroobject.Capture(value.GetId(), protocol.ValueInput_OBSERVED, owner, *definitions.After)
			if err != nil {
				return nil, providerruntime.ErrorWithReason(codes.Internal, err.Error())
			}
		}
		reply.Changes = append(reply.Changes, &protocol.ReversedChange{
			Subject: proto.CloneOf(change.GetSubject()), Value: reverse, ForwardState: []*protocol.ForwardState{forward},
			Strategy: "Restore the prior scalar macro definition or absence",
		})
	}
	return reply, nil
}

func reverseFTS(change *protocol.PlanningChange) (*protocol.ReversedChange, error) {
	value := change.GetValue()
	definitions, err := ftsmodel.ChangeOf(value.GetValue(), protocol.ValueInput_CHANGE)
	if err != nil {
		return nil, err
	}
	reverse, err := ftsmodel.CaptureChange(value.GetId(), protocol.ValueInput_CHANGE,
		ftsmodel.Change{Before: definitions.After, After: definitions.Before})
	if err != nil {
		return nil, err
	}
	forward := &protocol.ForwardState{Kind: ftsmodel.Kind, Placement: protocol.ForwardState_OBJECT}
	if definitions.After != nil {
		forward.Value, err = ftsmodel.Capture(value.GetId(), protocol.ValueInput_OBSERVED, "", *definitions.After)
		if err != nil {
			return nil, err
		}
	}
	return &protocol.ReversedChange{Subject: proto.CloneOf(change.GetSubject()), Value: reverse, ForwardState: []*protocol.ForwardState{forward},
		Strategy: "Restore the prior full-text index definition or absence"}, nil
}
