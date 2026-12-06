// Package macroobject defines the provider-owned values used to carry DuckDB
// scalar macros through inspection, SQL declarations, comparison and planning.
package macroobject

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"ptah.run/provider-sdk/modeljson"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
)

const (
	// ProviderID owns every macro model.
	ProviderID = "github.com/stokaro/ptah-duckdb-plugin"
	// Kind is the observed and desired scalar-macro model.
	Kind = ProviderID + "/macro"
	// ChangeKind carries complete before and after definitions.
	ChangeKind = ProviderID + "/macro-change"
	// OperationKind is the executable form of a macro change.
	OperationKind = ProviderID + "/macro-operation"
	// ServiceID owns macro comparison and planning.
	ServiceID = "duckdb-macros"

	Engine          = "duckdb"
	schemaVersion   = 1
	encoding        = "json"
	canonicalSuffix = "/json-v1"
)

// Parameter is one scalar macro parameter in declaration order. Type is empty
// for DuckDB's untyped parameters. Default is nil when the parameter is
// required and otherwise holds the SQL expression following :=.
type Parameter struct {
	Name    string  `json:"name"`
	Type    string  `json:"type,omitempty"`
	Default *string `json:"default,omitempty"`
}

// Definition is the complete persistent scalar macro definition.
type Definition struct {
	Parameters []Parameter `json:"parameters"`
	Body       string      `json:"body"`
}

// Change is a complete pair. A nil Before is a creation, a nil After is a
// removal, and both present describe a replacement.
type Change struct {
	Before *Definition `json:"before"`
	After  *Definition `json:"after"`
}

var (
	observedModel  = buildObjectModel(protocol.ValueInput_OBSERVED)
	desiredModel   = buildObjectModel(protocol.ValueInput_DESIRED)
	changeModel    = buildChangeModel(protocol.ValueInput_CHANGE, ChangeKind)
	operationModel = buildChangeModel(protocol.ValueInput_OPERATION, OperationKind)
)

// Models returns fresh copies of the four models in wire order.
func Models() []*protocol.ValueModel {
	return []*protocol.ValueModel{ObservedModel(), DesiredModel(), ChangeModel(), OperationModel()}
}

func ObservedModel() *protocol.ValueModel  { return proto.CloneOf(observedModel) }
func DesiredModel() *protocol.ValueModel   { return proto.CloneOf(desiredModel) }
func ChangeModel() *protocol.ValueModel    { return proto.CloneOf(changeModel) }
func OperationModel() *protocol.ValueModel { return proto.CloneOf(operationModel) }

func buildObjectModel(representation protocol.ValueInput_Representation) *protocol.ValueModel {
	name := "observed"
	if representation == protocol.ValueInput_DESIRED {
		name = "desired"
	}
	definition := map[string]any{
		"kind": Kind, "representation": name, "schema_version": schemaVersion, "encoding": encoding,
		"owner": "a persistent DuckDB scalar macro: engine duckdb, this model kind, schema and name; an observed owner may also name its database",
		"payload": map[string]any{
			"required":             []string{"parameters", "body"},
			"additionalProperties": false,
			"parameters":           "ordered parameter names, optional DuckDB types and exact default SQL expressions",
			"body":                 "the scalar SQL expression DuckDB stores without invoking it",
		},
	}
	model := model(Kind, representation, definition)
	model.DisplayName = "DuckDB macros"
	if representation == protocol.ValueInput_DESIRED {
		model.SourceFormats = []protocol.SourceDocument_Format{protocol.SourceDocument_SQL}
	}
	return model
}

func buildChangeModel(representation protocol.ValueInput_Representation, kind string) *protocol.ValueModel {
	name := "change"
	if representation == protocol.ValueInput_OPERATION {
		name = "operation"
	}
	definition := map[string]any{
		"kind": kind, "representation": name, "schema_version": schemaVersion, "encoding": encoding,
		"owner": "the DuckDB scalar macro changed by the value",
		"payload": map[string]any{
			"required":             []string{"before", "after"},
			"additionalProperties": false,
			"before":               "the complete observed definition, or null for established absence",
			"after":                "the complete desired definition, or null for a removal",
		},
	}
	return model(kind, representation, definition)
}

func model(kind string, representation protocol.ValueInput_Representation, definition map[string]any) *protocol.ValueModel {
	raw, err := json.Marshal(definition)
	if err != nil {
		panic(err)
	}
	canonical, err := modeljson.Canonical(raw)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(canonical)
	return &protocol.ValueModel{Kind: kind, Representation: representation, SchemaVersion: schemaVersion, Encoding: encoding,
		DefinitionJson: canonical, DefinitionSha256: hex.EncodeToString(digest[:]), CanonicalFormat: kind + canonicalSuffix}
}

// Owner names a macro. database is empty for a declaration and the catalog
// name for an observation.
func Owner(database, schema, name string) *protocol.Reference {
	return &protocol.Reference{Engine: Engine, Database: database, Schema: schema, Kind: Kind, Name: name}
}

// Capture builds a normalized observed or desired macro.
func Capture(id string, representation protocol.ValueInput_Representation, owner *protocol.Reference, definition Definition) (*protocol.NormalizedValue, error) {
	payload, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	contract := objectModel(representation)
	if contract == nil {
		return nil, fmt.Errorf("a DuckDB macro must be observed or desired")
	}
	value := &protocol.Envelope{
		ProviderId: ProviderID, Kind: Kind, SchemaVersion: schemaVersion, Encoding: encoding, Owner: proto.CloneOf(owner),
		DefinitionSha256: contract.GetDefinitionSha256(), Payload: payload,
	}
	if database := owner.GetDatabase(); database != "" {
		value.Context = &protocol.DatabaseContext{Database: database, SourceDatabase: database}
	}
	return Normalize(&protocol.ValueInput{Id: id, Representation: representation, Value: value})
}

// CaptureChange builds a normalized complete macro change.
func CaptureChange(id string, owner *protocol.Reference, before, after *Definition) (*protocol.NormalizedValue, error) {
	return capturePair(id, protocol.ValueInput_CHANGE, owner, before, after)
}

// CaptureOperation lowers a normalized change to its executable value.
func CaptureOperation(id string, change *protocol.NormalizedValue) (*protocol.NormalizedValue, error) {
	normalized, err := Normalize(&protocol.ValueInput{Id: change.GetId(), Representation: protocol.ValueInput_CHANGE, Value: change.GetValue()})
	if err != nil || !proto.Equal(normalized, change) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("a DuckDB macro change changed after comparison")
	}
	pair, err := decodePair(change.GetValue().GetPayload())
	if err != nil {
		return nil, err
	}
	return capturePair(id, protocol.ValueInput_OPERATION, change.GetValue().GetOwner(), pair.Before, pair.After)
}

func capturePair(id string, representation protocol.ValueInput_Representation, owner *protocol.Reference, before, after *Definition) (*protocol.NormalizedValue, error) {
	payload, err := json.Marshal(Change{Before: before, After: after})
	if err != nil {
		return nil, err
	}
	contract := changeModel
	kind := ChangeKind
	if representation == protocol.ValueInput_OPERATION {
		contract, kind = operationModel, OperationKind
	}
	return Normalize(&protocol.ValueInput{Id: id, Representation: representation, Value: &protocol.Envelope{
		ProviderId: ProviderID, Kind: kind, SchemaVersion: schemaVersion, Encoding: encoding, Owner: proto.CloneOf(owner),
		DefinitionSha256: contract.GetDefinitionSha256(), Payload: payload,
	}})
}

// Normalize validates and canonicalizes any macro model value.
func Normalize(input *protocol.ValueInput) (*protocol.NormalizedValue, error) {
	value := input.GetValue()
	contract := contract(input.GetRepresentation(), value.GetKind())
	if contract == nil || value.GetProviderId() != ProviderID || value.GetSchemaVersion() != schemaVersion || value.GetEncoding() != encoding ||
		value.GetDefinitionSha256() != contract.GetDefinitionSha256() || len(value.GetRequiredFeatures()) != 0 {
		return nil, fmt.Errorf("a DuckDB macro value does not match its negotiated model")
	}
	if err := validateOwner(value.GetOwner()); err != nil {
		return nil, err
	}
	if err := validateContext(input.GetRepresentation(), value); err != nil {
		return nil, err
	}
	canonical, err := modeljson.Canonical(value.GetPayload())
	if err != nil {
		return nil, fmt.Errorf("a DuckDB macro value is not canonical JSON: %w", err)
	}
	normalized := proto.CloneOf(value)
	normalized.Payload = canonical
	result := &protocol.NormalizedValue{Id: input.GetId(), Value: normalized, NormalizedOwner: normalizedOwner(value.GetOwner()),
		CanonicalFormat: contract.GetCanonicalFormat(), CanonicalProjection: bytes.Clone(canonical)}
	switch input.GetRepresentation() {
	case protocol.ValueInput_OBSERVED, protocol.ValueInput_DESIRED:
		definition, err := decodeDefinition(canonical)
		if err != nil {
			return nil, err
		}
		if err := validateDefinition(definition); err != nil {
			return nil, err
		}
	case protocol.ValueInput_CHANGE, protocol.ValueInput_OPERATION:
		pair, err := decodePair(canonical)
		if err != nil {
			return nil, err
		}
		semantics, err := pair.semantics()
		if err != nil {
			return nil, err
		}
		if input.GetRepresentation() == protocol.ValueInput_CHANGE {
			result.ChangeSemantics = semantics
		} else {
			result.OperationSemantics = &protocol.OperationSemantics{Impact: semantics.Impact, Reason: semantics.Reason,
				Access: semantics.Access, AccessReason: semantics.AccessReason}
		}
	}
	return result, nil
}

func validateContext(representation protocol.ValueInput_Representation, value *protocol.Envelope) error {
	context := value.GetContext()
	if context == nil {
		return nil
	}
	database := value.GetOwner().GetDatabase()
	if (representation != protocol.ValueInput_OBSERVED && representation != protocol.ValueInput_DESIRED) ||
		context.GetDatabase() != database || context.GetSourceDatabase() != database {
		return fmt.Errorf("a DuckDB macro value belongs to a different database")
	}
	return provider.ValidateDatabaseContext(context)
}

// DefinitionOf returns a validated object definition.
func DefinitionOf(value *protocol.Envelope, representation protocol.ValueInput_Representation) (Definition, error) {
	normalized, err := Normalize(&protocol.ValueInput{Representation: representation, Value: value})
	if err != nil {
		return Definition{}, err
	}
	return decodeDefinition(normalized.GetValue().GetPayload())
}

// ChangeOf returns a validated change or operation pair.
func ChangeOf(value *protocol.Envelope, representation protocol.ValueInput_Representation) (Change, error) {
	normalized, err := Normalize(&protocol.ValueInput{Representation: representation, Value: value})
	if err != nil {
		return Change{}, err
	}
	return decodePair(normalized.GetValue().GetPayload())
}

func objectModel(representation protocol.ValueInput_Representation) *protocol.ValueModel {
	switch representation {
	case protocol.ValueInput_OBSERVED:
		return observedModel
	case protocol.ValueInput_DESIRED:
		return desiredModel
	default:
		return nil
	}
}

func contract(representation protocol.ValueInput_Representation, kind string) *protocol.ValueModel {
	switch {
	case kind == Kind:
		return objectModel(representation)
	case kind == ChangeKind && representation == protocol.ValueInput_CHANGE:
		return changeModel
	case kind == OperationKind && representation == protocol.ValueInput_OPERATION:
		return operationModel
	default:
		return nil
	}
}

func decodeDefinition(payload []byte) (Definition, error) {
	var definition Definition
	if err := decode(payload, &definition); err != nil {
		return Definition{}, fmt.Errorf("a DuckDB macro definition is invalid: %w", err)
	}
	return definition, nil
}

func decodePair(payload []byte) (Change, error) {
	var pair Change
	if err := decode(payload, &pair); err != nil {
		return Change{}, fmt.Errorf("a DuckDB macro change is invalid: %w", err)
	}
	if pair.Before == nil && pair.After == nil {
		return Change{}, fmt.Errorf("a DuckDB macro change has no before or after definition")
	}
	for _, definition := range []*Definition{pair.Before, pair.After} {
		if definition != nil {
			if err := validateDefinition(*definition); err != nil {
				return Change{}, err
			}
		}
	}
	return pair, nil
}

func decode(payload []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("data follows the value")
	}
	return nil
}

func validateDefinition(definition Definition) error {
	if strings.TrimSpace(definition.Body) == "" {
		return fmt.Errorf("a DuckDB scalar macro requires a body")
	}
	seen := make(map[string]bool, len(definition.Parameters))
	defaulted := false
	for _, parameter := range definition.Parameters {
		name := fold(parameter.Name)
		if strings.TrimSpace(parameter.Name) == "" || seen[name] {
			return fmt.Errorf("a DuckDB scalar macro requires distinct nonempty parameter names")
		}
		seen[name] = true
		if parameter.Default != nil {
			if strings.TrimSpace(*parameter.Default) == "" {
				return fmt.Errorf("macro parameter %q has an empty default expression", parameter.Name)
			}
			defaulted = true
		} else if defaulted {
			return fmt.Errorf("required macro parameter %q follows a defaulted parameter", parameter.Name)
		}
	}
	return nil
}

func validateOwner(owner *protocol.Reference) error {
	if owner.GetEngine() != Engine || owner.GetKind() != Kind || owner.GetSchema() == "" || owner.GetName() == "" || owner.GetCatalog() != "" ||
		len(owner.GetPath()) != 0 || len(owner.GetOverload()) != 0 {
		return fmt.Errorf("a DuckDB macro is named by its optional database, schema and name and nothing else")
	}
	return nil
}

func normalizedOwner(owner *protocol.Reference) *protocol.Reference {
	result := proto.CloneOf(owner)
	result.Schema = fold(result.Schema)
	result.Name = fold(result.Name)
	return result
}

func (c Change) semantics() (*protocol.ChangeSemantics, error) {
	result := &protocol.ChangeSemantics{ReplacesOwner: new(false), RemovesState: new(false), Access: protocol.ChangeSemantics_UNCHANGED,
		AccessReason: "Changing a DuckDB macro grants and revokes nothing"}
	switch {
	case c.Before == nil && c.After != nil:
		result.Impact, result.Reason = protocol.ChangeSemantics_ADDITIVE, "Creates a DuckDB scalar macro"
	case c.Before != nil && c.After == nil:
		result.Impact, result.Reason, result.RemovesState = protocol.ChangeSemantics_DESTRUCTIVE, "Drops a DuckDB scalar macro", new(true)
	case c.Before != nil && c.After != nil:
		if definitionsEqual(*c.Before, *c.After) {
			return nil, fmt.Errorf("a DuckDB macro change carries equal definitions")
		}
		result.Impact, result.Reason = protocol.ChangeSemantics_BEHAVIORAL, "Replaces a DuckDB scalar macro definition"
	default:
		return nil, fmt.Errorf("a DuckDB macro change has no definitions")
	}
	return result, nil
}

// Equal compares two definitions after validation.
func Equal(a, b Definition) (bool, error) {
	if err := validateDefinition(a); err != nil {
		return false, err
	}
	if err := validateDefinition(b); err != nil {
		return false, err
	}
	return definitionsEqual(a, b), nil
}

func definitionsEqual(a, b Definition) bool {
	return a.Body == b.Body && slices.EqualFunc(a.Parameters, b.Parameters, func(a, b Parameter) bool {
		return a.Name == b.Name && a.Type == b.Type && equalString(a.Default, b.Default)
	})
}

func equalString(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func fold(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}
