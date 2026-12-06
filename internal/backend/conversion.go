package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

// ConvertValues converts complete scalar macro definitions between their
// observed and desired representations without opening a database.
func (p *Provider) ConvertValues(ctx context.Context, request *protocol.ConvertValuesRequest) (*protocol.NormalizedValues, error) {
	description := p.negotiatedDescription(ctx)
	if err := provider.ValidateConversionRequest(description, request); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	result := &protocol.NormalizedValues{Complete: true}
	for _, source := range request.GetValues() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		definition, err := macroobject.DefinitionOf(source.GetValue(), request.GetFrom())
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		converted, err := macroobject.Capture(source.GetId(), request.GetTo(), source.GetValue().GetOwner(), definition)
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		converted.NormalizedOwner = proto.CloneOf(source.GetNormalizedOwner())
		result.Values = append(result.Values, converted)
	}
	if err := provider.ValidateConvertedValuesReply(description, request, result); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.Internal, err.Error())
	}
	return result, nil
}
