package backend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/catalog"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroplan"
	"github.com/stokaro/ptah-duckdb-plugin/internal/tableplan"
)

// PlanFeatures plans the tables the host creates, changes and drops; see
// tableplan. It reads no database: how DuckDB holds a declaration comes from
// the scratch database. A change DuckDB cannot make is a completed refusal
// that names the table, and a request the service cannot read is an error.
func (p *Provider) PlanFeatures(ctx context.Context, request *protocol.PlanFeaturesRequest) (*protocol.PlannedFeatures, error) {
	var result *protocol.PlannedFeatures
	var err error
	switch request.GetPlanningId() {
	case ftsmodel.ServiceID:
		result, err = ftsmodel.Plan(ctx, request)
	case macroobject.ServiceID:
		result, err = macroplan.Plan(ctx, request)
	default:
		declared := tableplan.Declared{Hold: func(table *protocol.DeclaredTable) (catalog.Table, error) { return p.hold(ctx, table) }}
		result, err = tableplan.Plan(ctx, request, declared)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	return result, nil
}
