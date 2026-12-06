package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

// ConvertValues converts complete native definitions between their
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
		converted, err := convertNativeObject(source, request)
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

func convertNativeObject(source *protocol.NormalizedValue, request *protocol.ConvertValuesRequest) (*protocol.NormalizedValue, error) {
	value := source.GetValue()
	if value.GetKind() == ftsmodel.Kind {
		definition, err := ftsmodel.DefinitionOf(value, request.GetFrom())
		if err != nil {
			return nil, err
		}
		return ftsmodel.Capture(source.GetId(), request.GetTo(), value.GetOwner().GetDatabase(), definition)
	}
	definition, err := macroobject.DefinitionOf(value, request.GetFrom())
	if err != nil {
		return nil, err
	}
	return macroobject.Capture(source.GetId(), request.GetTo(), value.GetOwner(), definition)
}
