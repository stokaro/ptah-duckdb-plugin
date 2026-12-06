package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macrocompare"
)

// CompareModels compares desired and observed scalar DuckDB macros offline.
func (p *Provider) CompareModels(ctx context.Context, request *protocol.CompareModelsRequest) (*protocol.ComparedModels, error) {
	description := p.negotiatedDescription(ctx)
	if err := provider.ValidateComparisonRequest(description, request); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	result, err := macrocompare.Compare(ctx, request)
	if err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	if err := provider.ValidateComparedModelsReply(description, request, result); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.Internal, err.Error())
	}
	return result, nil
}
