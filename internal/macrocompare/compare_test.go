package macrocompare_test

import (
	"context"
	"testing"

	qt "github.com/frankban/quicktest"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macrocompare"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

func TestCompare_PlansCreateChangeDropAndThenNoOp(t *testing.T) {
	c := testcheck.New(t)
	old := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "x"}}, Body: "x"}
	changed := macroobject.Definition{Parameters: []macroobject.Parameter{{Name: "x"}}, Body: "x + 1"}
	create := record(c, protocol.ValueInput_DESIRED, "create_me", changed)
	desiredChange := record(c, protocol.ValueInput_DESIRED, "change_me", changed)
	currentChange := record(c, protocol.ValueInput_OBSERVED, "change_me", old)
	drop := record(c, protocol.ValueInput_OBSERVED, "drop_me", old)
	request := comparison([]*protocol.ComparisonRecord{create, desiredChange}, []*protocol.ComparisonRecord{currentChange, drop})

	result, err := macrocompare.Compare(context.Background(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(result.GetChanges(), qt.HasLen, 3)
	var statements []string
	for _, change := range result.GetChanges() {
		c.Assert(change.GetKind(), qt.Equals, macroobject.Kind)
		c.Assert(change.GetValue().GetValue().GetKind(), qt.Equals, macroobject.ChangeKind)
		operation, err := macroobject.CaptureOperation("operation", change.GetValue())
		c.Assert(err, qt.IsNil)
		statement, err := macroobject.Statement(operation)
		c.Assert(err, qt.IsNil)
		statements = append(statements, statement)
	}
	c.Assert(statements, qt.DeepEquals, []string{
		`CREATE OR REPLACE MACRO "main"."change_me"("x") AS (x + 1)`,
		`CREATE MACRO "main"."create_me"("x") AS (x + 1)`,
		`DROP MACRO "main"."drop_me"`,
	})

	request.Current = proto.CloneOf(request.Desired)
	request.Current.Representation = protocol.ValueInput_OBSERVED
	request.Current.Coverage.Kinds[0].Model = macroobject.ObservedModel()
	for _, record := range request.Current.Records {
		definition, err := macroobject.DefinitionOf(record.GetValue().GetValue(), protocol.ValueInput_DESIRED)
		c.Assert(err, qt.IsNil)
		observed, err := macroobject.Capture(record.GetValue().GetId(), protocol.ValueInput_OBSERVED, record.GetValue().GetValue().GetOwner(), definition)
		c.Assert(err, qt.IsNil)
		record.Value = observed
	}
	result, err = macrocompare.Compare(context.Background(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(result.GetChanges(), qt.HasLen, 0)
}

func TestCompare_LeavesUnknownAbsenceUndecided(t *testing.T) {
	c := testcheck.New(t)
	desired := record(c, protocol.ValueInput_DESIRED, "m", macroobject.Definition{Body: "1"})
	request := comparison([]*protocol.ComparisonRecord{desired}, nil)
	request.Current.Coverage.Kinds[0].Sources[0].Outside = &protocol.ModelKnowledge{State: protocol.ModelKnowledge_UNINSPECTED, Reason: "not read"}
	result, err := macrocompare.Compare(context.Background(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(result.GetChanges(), qt.HasLen, 0)
	c.Assert(result.GetUndecided(), qt.HasLen, 1)
}

func comparison(desired, current []*protocol.ComparisonRecord) *protocol.CompareModelsRequest {
	complete := func(model *protocol.ValueModel) *protocol.ComparisonCoverage {
		return &protocol.ComparisonCoverage{Kinds: []*protocol.ComparisonKindCoverage{{Model: model,
			Sources: []*protocol.ComparisonKnowledgeSource{{Outside: &protocol.ModelKnowledge{State: protocol.ModelKnowledge_COMPLETE}}}}}}
	}
	return &protocol.CompareModelsRequest{ComparisonId: macroobject.ServiceID, Kinds: []string{macroobject.Kind},
		Desired: &protocol.ComparisonState{Representation: protocol.ValueInput_DESIRED, Records: desired, Coverage: complete(macroobject.DesiredModel())},
		Current: &protocol.ComparisonState{Representation: protocol.ValueInput_OBSERVED, Records: current, Coverage: complete(macroobject.ObservedModel())}}
}

func record(c *qt.C, representation protocol.ValueInput_Representation, name string, definition macroobject.Definition) *protocol.ComparisonRecord {
	c.Helper()
	value, err := macroobject.Capture(name, representation, macroobject.Owner("", "main", name), definition)
	c.Assert(err, qt.IsNil)
	return &protocol.ComparisonRecord{Kind: macroobject.Kind, Subject: &protocol.ComparisonIdentity{Kind: macroobject.Kind,
		Schema: &protocol.ComparisonPart{Source: "main", Normalized: "main"}, Name: &protocol.ComparisonPart{Source: name, Normalized: name}}, Value: value}
}
