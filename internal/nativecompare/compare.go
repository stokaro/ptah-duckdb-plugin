// Package nativecompare pairs scoped DuckDB native objects before comparison.
package nativecompare

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
)

type pair struct {
	subject          *protocol.ComparisonIdentity
	desired, current *protocol.ComparisonRecord
}

// Model identifies the owned model and compares one matching pair. A nil
// record denotes established absence, and a nil result denotes equality.
type Model struct {
	Kind, Service, Name string
	Change              func(id string, subject *protocol.ComparisonIdentity, current, desired *protocol.ComparisonRecord) (*protocol.NormalizedValue, error)
}

// Compare pairs desired and observed objects only within known coverage.
func (m Model) Compare(ctx context.Context, request *protocol.CompareModelsRequest) (*protocol.ComparedModels, error) {
	if request.GetComparisonId() != m.Service || len(request.GetKinds()) != 1 || request.GetKinds()[0] != m.Kind {
		return nil, fmt.Errorf("unknown DuckDB %s comparison", m.Name)
	}
	objects := make(map[string]*pair)
	for _, record := range request.GetDesired().GetRecords() {
		if err := m.addRecord(objects, record, protocol.ValueInput_DESIRED); err != nil {
			return nil, err
		}
	}
	for _, record := range request.GetCurrent().GetRecords() {
		if err := m.addRecord(objects, record, protocol.ValueInput_OBSERVED); err != nil {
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
			result.Undecided = append(result.Undecided, &protocol.ComparisonUndecided{Kind: m.Kind,
				Subject: proto.CloneOf(item.subject), Reason: fmt.Sprintf("the %s's absence was not established", m.Name)})
			continue
		}
		change, err := m.Change(fmt.Sprintf("%s-%d", m.Service, index), item.subject, item.current, item.desired)
		if err != nil {
			return nil, err
		}
		if change != nil {
			result.Changes = append(result.Changes, &protocol.ComparedChange{Kind: m.Kind, Subject: proto.CloneOf(item.subject), Value: change})
		}
	}
	return result, nil
}

func (m Model) addRecord(objects map[string]*pair, record *protocol.ComparisonRecord, representation protocol.ValueInput_Representation) error {
	if record.GetKind() != m.Kind || record.GetValue() == nil {
		return fmt.Errorf("a DuckDB %s comparison record is incomplete", m.Name)
	}
	key := identityKey(record.GetSubject())
	item := objects[key]
	if item == nil {
		item = &pair{subject: proto.CloneOf(record.GetSubject())}
		objects[key] = item
	}
	if representation == protocol.ValueInput_DESIRED {
		if item.desired != nil {
			return fmt.Errorf("a DuckDB %s is declared more than once", m.Name)
		}
		item.desired = record
		return nil
	}
	if item.current != nil {
		return fmt.Errorf("a DuckDB %s is observed more than once", m.Name)
	}
	item.current = record
	return nil
}

func knownAbsent(coverage *protocol.ComparisonCoverage, subject *protocol.ComparisonIdentity) bool {
	for _, record := range coverage.GetSubjects() {
		if record.GetKind() == subject.GetKind() && provider.CompareIdentities(record.GetSubject(), subject) == 0 {
			return known(record.GetKnowledge())
		}
	}
	for _, record := range coverage.GetKinds() {
		if record.GetModel().GetKind() != subject.GetKind() || len(record.GetSources()) == 0 {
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
