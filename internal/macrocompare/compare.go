// Package macrocompare compares complete DuckDB scalar macro definitions.
package macrocompare

import (
	"context"

	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/nativecompare"
)

// Compare pairs desired and observed scalar macros in the selected scope.
func Compare(ctx context.Context, request *protocol.CompareModelsRequest) (*protocol.ComparedModels, error) {
	model := nativecompare.Model{Kind: macroobject.Kind, Service: macroobject.ServiceID, Name: "macro", Change: compare}
	return model.Compare(ctx, request)
}

func compare(id string, subject *protocol.ComparisonIdentity, current, desired *protocol.ComparisonRecord) (*protocol.NormalizedValue, error) {
	before, err := definition(current, protocol.ValueInput_OBSERVED)
	if err != nil {
		return nil, err
	}
	after, err := definition(desired, protocol.ValueInput_DESIRED)
	if err != nil {
		return nil, err
	}
	if before != nil && after != nil {
		equal, err := macroobject.Equal(*before, *after)
		if err != nil || equal {
			return nil, err
		}
	}
	owner := macroobject.Owner("", subject.GetSchema().GetSource(), subject.GetName().GetSource())
	return macroobject.CaptureChange(id, owner, before, after)
}

func definition(record *protocol.ComparisonRecord, representation protocol.ValueInput_Representation) (*macroobject.Definition, error) {
	if record == nil {
		return nil, nil
	}
	value, err := macroobject.DefinitionOf(record.GetValue().GetValue(), representation)
	if err != nil {
		return nil, err
	}
	return &value, nil
}
