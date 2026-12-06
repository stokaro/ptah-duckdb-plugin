// Package macrocompare compares complete DuckDB scalar macro definitions.
package macrocompare

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
)

type pair struct {
	subject          *protocol.ComparisonIdentity
	desired, current *protocol.ComparisonRecord
}

// Compare pairs desired and observed macros by DuckDB's normalized schema and
// name, then creates a complete change for each established difference.
func Compare(ctx context.Context, request *protocol.CompareModelsRequest) (*protocol.ComparedModels, error) {
	if request.GetComparisonId() != macroobject.ServiceID || len(request.GetKinds()) != 1 || request.GetKinds()[0] != macroobject.Kind {
		return nil, fmt.Errorf("unknown DuckDB macro comparison")
	}
	objects := make(map[string]*pair)
	for _, record := range request.GetDesired().GetRecords() {
		if err := addRecord(objects, record, protocol.ValueInput_DESIRED); err != nil {
			return nil, err
		}
	}
	for _, record := range request.GetCurrent().GetRecords() {
		if err := addRecord(objects, record, protocol.ValueInput_OBSERVED); err != nil {
			return nil, err
		}
	}
	keys := make([]string, 0, len(objects))
	for key := range objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := &protocol.ComparedModels{Complete: true, Desired: proto.CloneOf(request.GetDesired())}
	for index, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := objects[key]
		knownDesired := item.desired != nil || knownAbsent(request.GetDesired().GetCoverage(), item.subject)
		knownCurrent := item.current != nil || knownAbsent(request.GetCurrent().GetCoverage(), item.subject)
		if !knownDesired || !knownCurrent {
			result.Undecided = append(result.Undecided, &protocol.ComparisonUndecided{Kind: macroobject.Kind,
				Subject: proto.CloneOf(item.subject), Reason: "the macro's absence was not established"})
			continue
		}
		change, err := item.compare(index)
		if err != nil {
			return nil, err
		}
		if change != nil {
			result.Changes = append(result.Changes, change)
		}
	}
	return result, nil
}

func addRecord(objects map[string]*pair, record *protocol.ComparisonRecord, representation protocol.ValueInput_Representation) error {
	if record.GetKind() != macroobject.Kind || record.GetValue() == nil {
		return fmt.Errorf("a DuckDB macro comparison record is incomplete")
	}
	key := identityKey(record.GetSubject())
	item := objects[key]
	if item == nil {
		item = &pair{subject: proto.CloneOf(record.GetSubject())}
		objects[key] = item
	}
	if representation == protocol.ValueInput_DESIRED {
		if item.desired != nil {
			return fmt.Errorf("a DuckDB macro is declared more than once")
		}
		item.desired = record
		return nil
	}
	if item.current != nil {
		return fmt.Errorf("a DuckDB macro is observed more than once")
	}
	item.current = record
	return nil
}

func (item pair) compare(index int) (*protocol.ComparedChange, error) {
	before, err := definition(item.current, protocol.ValueInput_OBSERVED)
	if err != nil {
		return nil, err
	}
	after, err := definition(item.desired, protocol.ValueInput_DESIRED)
	if err != nil {
		return nil, err
	}
	if before != nil && after != nil {
		equal, err := macroobject.Equal(*before, *after)
		if err != nil || equal {
			return nil, err
		}
	}
	change, err := macroobject.CaptureChange(fmt.Sprintf("macro-%d", index), owner(item.subject), before, after)
	if err != nil {
		return nil, err
	}
	return &protocol.ComparedChange{Kind: macroobject.Kind, Subject: proto.CloneOf(item.subject), Value: change}, nil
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

func knownAbsent(coverage *protocol.ComparisonCoverage, subject *protocol.ComparisonIdentity) bool {
	for _, record := range coverage.GetSubjects() {
		if record.GetKind() == macroobject.Kind && provider.CompareIdentities(record.GetSubject(), subject) == 0 {
			return known(record.GetKnowledge())
		}
	}
	for _, record := range coverage.GetKinds() {
		if record.GetModel().GetKind() != macroobject.Kind || len(record.GetSources()) == 0 {
			continue
		}
		for _, source := range record.GetSources() {
			settled := known(source.GetOutside())
			for _, region := range source.GetRegions() {
				if contains(region.GetScope(), subject) && known(region.GetKnowledge()) {
					settled = true
				}
			}
			if !settled {
				return false
			}
		}
		return true
	}
	return false
}

func known(knowledge *protocol.ModelKnowledge) bool {
	return knowledge.GetState() == protocol.ModelKnowledge_COMPLETE || knowledge.GetState() == protocol.ModelKnowledge_ABSENT
}

func contains(scope *protocol.ComparisonNamespace, subject *protocol.ComparisonIdentity) bool {
	if scope == nil {
		return false
	}
	for _, pair := range [][2]*protocol.ComparisonPart{{scope.GetDatabase(), subject.GetDatabase()}, {scope.GetCatalog(), subject.GetCatalog()}, {scope.GetSchema(), subject.GetSchema()}} {
		if pair[0] != nil && part(pair[0]) != part(pair[1]) {
			return false
		}
	}
	return len(scope.GetPathPrefix()) == 0
}

func owner(subject *protocol.ComparisonIdentity) *protocol.Reference {
	return macroobject.Owner("", subject.GetSchema().GetSource(), subject.GetName().GetSource())
}

func identityKey(subject *protocol.ComparisonIdentity) string {
	return strings.Join([]string{subject.GetKind(), part(subject.GetSchema()), part(subject.GetName())}, "\x00")
}

func part(value *protocol.ComparisonPart) string {
	if value == nil {
		return ""
	}
	if value.GetNormalized() != "" {
		return value.GetNormalized()
	}
	return fold(value.GetSource())
}

func fold(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}
