package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/grpc/codes"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/catalog"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
)

func acceptsFTSModel(features []string) bool {
	return slices.Contains(features, ftsExtensionFeature) && slices.Contains(features, provider.SQLStatementsFeature) &&
		slices.Contains(features, provider.ValueContextFeature)
}

func inspectFTS(ctx context.Context, current *session, scope, features []string) ([]ftsstate.Ownership, error) {
	var indexes []ftsstate.Ownership
	var err error
	if acceptsFTSModel(features) {
		indexes, err = catalog.ReadFTSOwnership(ctx, current.handle.Conn(), current.database, scope)
	} else {
		if slices.Contains(features, ftsExtensionFeature) {
			verified, readErr := catalog.ReadFTSOwnership(ctx, current.handle.Conn(), current.database, scope)
			if readErr == nil && len(verified) > 0 {
				return nil, providerruntime.ErrorWithReason(codes.FailedPrecondition,
					fmt.Sprintf("FTS schema %q needs a host that reads %s and %s",
						verified[0].Definition.GeneratedSchema(), provider.SQLStatementsFeature, provider.ValueContextFeature))
			}
		}
		err = catalog.CheckFTSOwnership(ctx, current.handle.Conn(), current.database, scope)
	}
	if unsupported, found := errors.AsType[*catalog.Unsupported](err); found {
		return nil, providerruntime.ErrorWithReason(codes.FailedPrecondition, unsupported.Reason)
	}
	if err != nil {
		return nil, callFailed(ctx, "the provider could not read DuckDB FTS ownership")
	}
	return indexes, nil
}

func withoutGeneratedFTSSchemas(schemas []string, indexes []ftsstate.Ownership) []string {
	if len(indexes) == 0 {
		return schemas
	}
	return slices.DeleteFunc(slices.Clone(schemas), func(schema string) bool {
		return slices.ContainsFunc(indexes, func(index ftsstate.Ownership) bool {
			return foldASCII(schema) == foldASCII(index.Definition.GeneratedSchema())
		})
	})
}

func appendInspectedFTS(snapshot *protocol.Schema, request *protocol.InspectRequest, database string, scope []string, indexes []ftsstate.Ownership) error {
	if !slices.Contains(snapshot.GetTargetFeatures(), ftsExtensionFeature) {
		return nil
	}
	model := ftsmodel.Model(protocol.ValueInput_OBSERVED)
	snapshot.Coverage.Kinds = append(snapshot.Coverage.Kinds, inspectionModelCoverage(model, request, database, scope))
	for _, index := range indexes {
		captured, err := ftsmodel.Capture("", protocol.ValueInput_OBSERVED, database, index.Definition)
		if err != nil {
			return providerruntime.ErrorWithReason(codes.Internal, "the provider could not capture a DuckDB FTS index")
		}
		appendObservedObject(snapshot, captured)
	}
	return nil
}
