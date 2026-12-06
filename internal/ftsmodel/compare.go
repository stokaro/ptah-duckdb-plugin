package ftsmodel

import (
	"context"
	"slices"

	protocol "ptah.run/provider-sdk/protocol/experimental"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/nativecompare"
)

// Compare checks owned index definitions independently of the indexed rows.
func Compare(ctx context.Context, request *protocol.CompareModelsRequest) (*protocol.ComparedModels, error) {
	model := nativecompare.Model{Kind: Kind, Service: ServiceID, Name: "full-text index", Change: compare}
	return model.Compare(ctx, request)
}

func compare(id string, _ *protocol.ComparisonIdentity, current, desired *protocol.ComparisonRecord) (*protocol.NormalizedValue, error) {
	before, err := recordDefinition(current, protocol.ValueInput_OBSERVED)
	if err != nil {
		return nil, err
	}
	after, err := recordDefinition(desired, protocol.ValueInput_DESIRED)
	if err != nil {
		return nil, err
	}
	if before != nil && after != nil && definitionsEqual(*before, *after) {
		return nil, nil
	}
	return CaptureChange(id, protocol.ValueInput_CHANGE, Change{Before: before, After: after})
}

func recordDefinition(record *protocol.ComparisonRecord, representation protocol.ValueInput_Representation) (*ftsstate.Definition, error) {
	if record == nil {
		return nil, nil
	}
	definition, err := DefinitionOf(record.GetValue().GetValue(), representation)
	if err != nil {
		return nil, err
	}
	return &definition, nil
}

func definitionsEqual(a, b ftsstate.Definition) bool {
	return fold(a.Schema) == fold(b.Schema) && fold(a.Table) == fold(b.Table) && fold(a.Identifier) == fold(b.Identifier) &&
		slices.EqualFunc(a.Fields, b.Fields, func(a, b string) bool { return fold(a) == fold(b) }) &&
		a.Stemmer == b.Stemmer && a.Stopwords == b.Stopwords && a.Ignore == b.Ignore &&
		a.StripAccents == b.StripAccents && a.Lower == b.Lower
}
