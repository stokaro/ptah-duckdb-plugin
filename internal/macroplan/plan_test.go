package macroplan_test

import (
	"context"
	"testing"

	qt "github.com/frankban/quicktest"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroplan"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestPlan_OrdersCreatesBeforeAndDropsAfterCommonSchemaWork(t *testing.T) {
	c := testcheck.New(t)
	definition := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "value"}}, Body: "value + 1"}
	create, err := macroobject.CaptureChange("create", macroobject.Owner("", "main", "created"), nil, &definition)
	c.Assert(err, qt.IsNil)
	drop, err := macroobject.CaptureChange("drop", macroobject.Owner("", "main", "dropped"), &definition, nil)
	c.Assert(err, qt.IsNil)
	created := subject("created")
	dropped := subject("dropped")
	common := &protocol.StepIdentity{Owner: "host", Name: "create-view"}
	result, err := macroplan.Plan(context.Background(), &protocol.PlanFeaturesRequest{
		PlanningId: macroobject.ServiceID,
		Changes: []*protocol.PlanningChange{
			{Subject: created, Value: create}, {Subject: dropped, Value: drop},
		},
		CommonSteps: []*protocol.CommonPlanningStep{
			{Id: &protocol.StepIdentity{Owner: "host", Name: "window-marker"}},
			{Id: common, CommonObject: &protocol.CommonObjectChange{Operation: &protocol.CommonObjectChange_CreateView{
				CreateView: &protocol.ViewCreation{View: &protocol.SQLView{Name: "view_using_macro"}},
			}}},
		},
	})
	c.Assert(err, qt.IsNil)
	c.Assert(result.GetComplete(), qt.IsTrue)
	c.Assert(result.GetChanges(), qt.HasLen, 2)
	c.Assert(result.GetContributions(), qt.HasLen, 1)
	steps := result.GetContributions()[0].GetSteps()
	c.Assert(steps, qt.HasLen, 2)
	c.Assert(steps[0].GetMetadata().GetEffects()[0].GetAction(), qt.Equals, protocol.PlanningEffect_CREATE)
	c.Assert(steps[1].GetMetadata().GetEffects()[0].GetAction(), qt.Equals, protocol.PlanningEffect_DROP)
	dependencies := result.GetContributions()[0].GetDependencies()
	c.Assert(dependencies, qt.HasLen, 2)
	c.Assert(proto.Equal(dependencies[0].GetBefore(), steps[0].GetId()), qt.IsTrue)
	c.Assert(proto.Equal(dependencies[0].GetAfter(), common), qt.IsTrue)
	c.Assert(proto.Equal(dependencies[1].GetBefore(), common), qt.IsTrue)
	c.Assert(proto.Equal(dependencies[1].GetAfter(), steps[1].GetId()), qt.IsTrue)
	createdOperation, err := macroobject.ChangeOf(steps[0].GetOperation().GetValue().GetValue(), protocol.ValueInput_OPERATION)
	c.Assert(err, qt.IsNil)
	c.Assert(createdOperation.After, qt.DeepEquals, &definition)
	c.Assert(result.GetChanges()[0].GetKind(), qt.Equals, macroobject.ChangeKind)
}

func TestPlan_ProducesAProtocolValidContribution(t *testing.T) {
	c := testcheck.New(t)
	description := backend.Description()
	engine := description.GetEngines()[0]
	definition := macroobject.Definition{Body: "1"}
	change, err := macroobject.CaptureChange("create", macroobject.Owner("", "main", "answer"), nil, &definition)
	c.Assert(err, qt.IsNil)
	request := &protocol.PlanFeaturesRequest{
		Engine: "duckdb", PlanningId: macroobject.ServiceID, TargetFeatures: engine.GetFeatures(),
		Identifiers: &protocol.ComparisonIdentifiers{Rules: proto.CloneOf(engine.GetIdentifiers()), DefaultSchema: engine.GetDefaultSchema()},
		Changes:     []*protocol.PlanningChange{{Subject: subject("answer"), Value: change}},
	}
	c.Assert(provider.ValidatePlanningRequest(description, request), qt.IsNil)
	result, err := macroplan.Plan(context.Background(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(provider.ValidatePlannedFeatures(description, request, result), qt.IsNil)
}

func subject(name string) *protocol.ComparisonIdentity {
	return &protocol.ComparisonIdentity{Kind: macroobject.Kind,
		Schema: &protocol.ComparisonPart{Source: "main", Normalized: "main"},
		Name:   &protocol.ComparisonPart{Source: name, Normalized: name}}
}
