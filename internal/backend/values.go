package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/tableop"
)

// NormalizeValues normalizes the table operations the provider planned, the
// only values it declares; every other value is refused.
func (*Provider) NormalizeValues(ctx context.Context, request *protocol.NormalizeValuesRequest) (*protocol.NormalizedValues, error) {
	result := &protocol.NormalizedValues{Complete: true}
	for _, input := range request.GetValues() {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		var normalized *protocol.NormalizedValue
		var err error
		switch input.GetValue().GetKind() {
		case tableop.Kind:
			normalized, err = tableop.Normalize(input)
		case macroobject.Kind, macroobject.ChangeKind, macroobject.OperationKind:
			normalized, err = macroobject.Normalize(input)
		case ftsmodel.Kind, ftsmodel.ChangeKind, ftsmodel.OperationKind:
			normalized, err = ftsmodel.Normalize(input)
		default:
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, "the provider does not own this value model")
		}
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		result.Values = append(result.Values, normalized)
	}
	return result, nil
}
