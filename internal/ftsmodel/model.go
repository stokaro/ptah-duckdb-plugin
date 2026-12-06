// Package ftsmodel carries a DuckDB full-text index as one native object.
// The materialized schema belongs to that object and is never compared as
// an independent namespace.
package ftsmodel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
	"ptah.run/provider-sdk/modeljson"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
)

const (
	ProviderID    = "github.com/stokaro/ptah-duckdb-plugin"
	Kind          = ProviderID + "/fts-index"
	ChangeKind    = ProviderID + "/fts-index-change"
	OperationKind = ProviderID + "/fts-index-operation"
	ServiceID     = "duckdb-fts-indexes"
	Claim         = "create-fts-index"
	schemaVersion = 1
)

// Change contains the complete definitions on either side of an operation.
// A nil Before creates the index and a nil After removes it.
type Change struct {
	Before *ftsstate.Definition `json:"before"`
	After  *ftsstate.Definition `json:"after"`
}

var contracts = map[protocol.ValueInput_Representation]*protocol.ValueModel{
	protocol.ValueInput_OBSERVED:  buildModel(Kind, protocol.ValueInput_OBSERVED),
	protocol.ValueInput_DESIRED:   buildModel(Kind, protocol.ValueInput_DESIRED),
	protocol.ValueInput_CHANGE:    buildModel(ChangeKind, protocol.ValueInput_CHANGE),
	protocol.ValueInput_OPERATION: buildModel(OperationKind, protocol.ValueInput_OPERATION),
}

// Model returns a fresh descriptor for one representation the provider owns.
func Model(representation protocol.ValueInput_Representation) *protocol.ValueModel {
	return proto.CloneOf(contracts[representation])
}

func buildModel(kind string, representation protocol.ValueInput_Representation) *protocol.ValueModel {
	definition := map[string]any{
		"kind": kind, "version": schemaVersion, "representation": representation.String(),
		"owner":      "The FTS index of one DuckDB source table. Its schema and name identify the source table.",
		"definition": []string{"schema", "table", "identifier", "fields in order", "stemmer", "stopwords", "ignore", "strip_accents", "lower"},
	}
	if kind != Kind {
		definition["payload"] = "The complete before and after definitions. One is null for creation or removal."
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		panic(err)
	}
	canonical, err := modeljson.Canonical(raw)
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(canonical)
	model := &protocol.ValueModel{Kind: kind, Representation: representation, SchemaVersion: schemaVersion, Encoding: "json",
		DefinitionJson: canonical, DefinitionSha256: hex.EncodeToString(digest[:]), CanonicalFormat: kind + "/json-v1"}
	if kind == Kind {
		model.DisplayName = "DuckDB full-text indexes"
	}
	if representation == protocol.ValueInput_DESIRED {
		model.SourceFormats = []protocol.SourceDocument_Format{protocol.SourceDocument_SQL}
	}
	return model
}

// Capture captures an observed or desired FTS definition. The owner name is
// the source table name because DuckDB permits one materialized index per table.
func Capture(id string, representation protocol.ValueInput_Representation, database string, definition ftsstate.Definition) (*protocol.NormalizedValue, error) {
	owner := &protocol.Reference{Engine: "duckdb", Database: database, Schema: definition.Schema, Name: definition.Table, Kind: Kind}
	var valueContext *protocol.DatabaseContext
	if database != "" {
		valueContext = &protocol.DatabaseContext{Database: database, SourceDatabase: database}
	}
	return capture(id, representation, owner, valueContext, definition)
}

// CaptureChange captures either a comparison result or its lowered operation.
func CaptureChange(id string, representation protocol.ValueInput_Representation, change Change) (*protocol.NormalizedValue, error) {
	definition := change.After
	if definition == nil {
		definition = change.Before
	}
	if definition == nil {
		return nil, fmt.Errorf("a DuckDB FTS change needs a before or after definition")
	}
	owner := &protocol.Reference{Engine: "duckdb", Schema: definition.Schema, Name: definition.Table, Kind: Kind}
	return capture(id, representation, owner, nil, change)
}

func capture(id string, representation protocol.ValueInput_Representation, owner *protocol.Reference, valueContext *protocol.DatabaseContext, payload any,
) (*protocol.NormalizedValue, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	model := contracts[representation]
	return Normalize(&protocol.ValueInput{Id: id, Representation: representation, Value: &protocol.Envelope{
		ProviderId: ProviderID, Kind: model.GetKind(), SchemaVersion: schemaVersion, Encoding: "json",
		DefinitionSha256: model.GetDefinitionSha256(), Owner: owner, Context: valueContext, Payload: encoded,
	}})
}

// Normalize validates the wire model and binds its definition to its owner.
func Normalize(input *protocol.ValueInput) (*protocol.NormalizedValue, error) {
	value := input.GetValue()
	representation := input.GetRepresentation()
	model := contracts[representation]
	if model == nil || value.GetKind() != model.GetKind() || value.GetProviderId() != ProviderID ||
		value.GetEncoding() != model.GetEncoding() || value.GetSchemaVersion() != model.GetSchemaVersion() ||
		value.GetDefinitionSha256() != model.GetDefinitionSha256() || len(value.GetRequiredFeatures()) != 0 {
		return nil, fmt.Errorf("a DuckDB FTS value does not match its negotiated model")
	}
	if err := validateOwner(value); err != nil {
		return nil, err
	}
	canonical, err := modeljson.Canonical(value.GetPayload())
	if err != nil {
		return nil, fmt.Errorf("invalid DuckDB FTS payload: %w", err)
	}
	normalized := proto.CloneOf(value)
	normalized.Payload = canonical
	result := &protocol.NormalizedValue{Id: input.GetId(), Value: normalized,
		NormalizedOwner: normalizedOwner(value.GetOwner()), CanonicalFormat: model.GetCanonicalFormat(), CanonicalProjection: bytes.Clone(canonical)}
	switch representation {
	case protocol.ValueInput_OBSERVED, protocol.ValueInput_DESIRED:
		if _, err := decodeDefinition(normalized); err != nil {
			return nil, err
		}
	case protocol.ValueInput_CHANGE, protocol.ValueInput_OPERATION:
		if value.GetOwner().GetDatabase() != "" || value.GetContext() != nil {
			return nil, fmt.Errorf("a DuckDB FTS change must name its source within the target database")
		}
		change, err := decodeChange(normalized)
		if err != nil {
			return nil, err
		}
		semantics := change.semantics()
		if representation == protocol.ValueInput_CHANGE {
			result.ChangeSemantics = semantics
		} else {
			result.OperationSemantics = &protocol.OperationSemantics{Impact: semantics.Impact, Reason: semantics.Reason,
				Access: semantics.Access, AccessReason: semantics.AccessReason}
		}
	}
	return result, nil
}

// DefinitionOf reads a verified observed or desired definition.
func DefinitionOf(input *protocol.Envelope, representation protocol.ValueInput_Representation) (ftsstate.Definition, error) {
	value, err := Normalize(&protocol.ValueInput{Representation: representation, Value: input})
	if err != nil {
		return ftsstate.Definition{}, err
	}
	return decodeDefinition(value.GetValue())
}

// ChangeOf reads a verified comparison result or operation.
func ChangeOf(input *protocol.Envelope, representation protocol.ValueInput_Representation) (Change, error) {
	value, err := Normalize(&protocol.ValueInput{Representation: representation, Value: input})
	if err != nil {
		return Change{}, err
	}
	return decodeChange(value.GetValue())
}

func decodeDefinition(value *protocol.Envelope) (ftsstate.Definition, error) {
	var definition ftsstate.Definition
	if err := decode(value.GetPayload(), &definition); err != nil {
		return ftsstate.Definition{}, err
	}
	return definition, validateDefinition(definition, value.GetOwner())
}

func decodeChange(value *protocol.Envelope) (Change, error) {
	var change Change
	if err := decode(value.GetPayload(), &change); err != nil {
		return Change{}, err
	}
	if change.Before == nil && change.After == nil {
		return Change{}, fmt.Errorf("a DuckDB FTS change needs a before or after definition")
	}
	for _, definition := range []*ftsstate.Definition{change.Before, change.After} {
		if definition != nil {
			if err := validateDefinition(*definition, value.GetOwner()); err != nil {
				return Change{}, err
			}
		}
	}
	return change, nil
}

func decode(payload []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid DuckDB FTS definition: %w", err)
	}
	// Require every option, including false booleans. A missing option could
	// otherwise be confused with the explicit zero value.
	encoded, err := json.Marshal(target)
	if err != nil {
		return err
	}
	canonical, err := modeljson.Canonical(encoded)
	if err != nil {
		return err
	}
	if !bytes.Equal(payload, canonical) {
		return fmt.Errorf("a DuckDB FTS value must state its complete definition")
	}
	return nil
}

func validateOwner(value *protocol.Envelope) error {
	owner := value.GetOwner()
	if owner.GetEngine() != "duckdb" || owner.GetKind() != Kind || owner.GetSchema() == "" || owner.GetName() == "" ||
		owner.GetCatalog() != "" || len(owner.GetPath()) != 0 || len(owner.GetOverload()) != 0 {
		return fmt.Errorf("a DuckDB FTS owner must name the source table of one index")
	}
	context := value.GetContext()
	if context == nil {
		return nil
	}
	if context.GetDatabase() != owner.GetDatabase() || context.GetSourceDatabase() != owner.GetDatabase() {
		return fmt.Errorf("a DuckDB FTS value belongs to a different database")
	}
	return provider.ValidateDatabaseContext(context)
}

func validateDefinition(definition ftsstate.Definition, owner *protocol.Reference) error {
	if err := definition.Validate(); err != nil {
		return err
	}
	if fold(definition.Schema) != fold(owner.GetSchema()) || fold(definition.Table) != fold(owner.GetName()) {
		return fmt.Errorf("a DuckDB FTS definition names a different source table from its owner")
	}
	return nil
}

func normalizedOwner(owner *protocol.Reference) *protocol.Reference {
	normalized := proto.CloneOf(owner)
	normalized.Schema = fold(owner.GetSchema())
	normalized.Name = fold(owner.GetName())
	return normalized
}

func fold(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, name)
}

func (c Change) semantics() *protocol.ChangeSemantics {
	result := &protocol.ChangeSemantics{ReplacesOwner: new(false), RemovesState: new(false),
		Access: protocol.ChangeSemantics_UNCHANGED, AccessReason: "Changing an FTS index does not grant or revoke access"}
	switch {
	case c.Before == nil:
		result.Impact, result.Reason = protocol.ChangeSemantics_ADDITIVE, "Builds a DuckDB full-text index from source rows"
	case c.After == nil:
		result.Impact, result.Reason, result.RemovesState = protocol.ChangeSemantics_DESTRUCTIVE, "Drops a DuckDB full-text index", new(true)
	default:
		result.Impact, result.Reason = protocol.ChangeSemantics_BEHAVIORAL, "Rebuilds a DuckDB full-text index from source rows"
	}
	return result
}
