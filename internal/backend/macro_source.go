package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/catalog"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ddl"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsmodel"
	"github.com/stokaro/ptah-duckdb-plugin/internal/ftsstate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macrostate"
	"github.com/stokaro/ptah-duckdb-plugin/internal/sqltext"
)

func macroStatements() []*protocol.SQLStatementClaim {
	return []*protocol.SQLStatementClaim{
		{Words: []string{"CREATE", "MACRO"}, Selector: "create-macro", Models: []string{macroobject.Kind}},
		{Words: []string{"CREATE", "OR", "REPLACE", "MACRO"}, Selector: "replace-macro", Models: []string{macroobject.Kind}},
	}
}

// DecodeSource captures scalar macros and managed full-text indexes.
func (p *Provider) DecodeSource(ctx context.Context, request *protocol.DecodeSourceRequest) (*protocol.DecodedSource, error) {
	description := p.negotiatedDescription(ctx)
	if err := provider.ValidateSourceRequest(description, request); err != nil {
		return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
	}
	result := &protocol.DecodedSource{Complete: true}
	for _, source := range request.GetDocuments() {
		document, err := decodeDocument(ctx, source)
		if err != nil {
			return nil, providerruntime.ErrorWithReason(codes.InvalidArgument, err.Error())
		}
		result.Documents = append(result.Documents, document)
	}
	return result, nil
}

func decodeDocument(ctx context.Context, source *protocol.SourceDocument) (*protocol.DecodedSourceDocument, error) {
	if source.GetFormat() != protocol.SourceDocument_SQL {
		return nil, fmt.Errorf("DuckDB native objects require a SQL schema declaration")
	}
	registry := instances.Registry{}
	handle, err := registry.OpenMemory(ctx, "macro-declarations")
	if err != nil {
		return nil, fmt.Errorf("DuckDB could not open a scratch catalog for macro declarations")
	}
	defer func() { _ = handle.Close() }()

	document := &protocol.DecodedSourceDocument{Id: source.GetId(), Coverage: &protocol.ModelCoverage{Representation: protocol.ValueInput_DESIRED}}
	for _, model := range source.GetModels() {
		document.Coverage.Kinds = append(document.Coverage.Kinds, &protocol.ModelKindCoverage{
			Model: proto.CloneOf(model), Knowledge: &protocol.ModelKnowledge{State: protocol.ModelKnowledge_COMPLETE}})
	}
	for i, fragment := range source.GetFragments() {
		captured, err := decodeNativeDeclaration(ctx, handle, fragment, "declaration-"+strconv.Itoa(i))
		if err != nil {
			return nil, err
		}
		document.Fragments = append(document.Fragments, &protocol.DecodedSourceFragment{Id: fragment.GetId(),
			Values: []*protocol.SourceModelValue{{Placement: protocol.SourceModelValue_NATIVE_OBJECT, Value: captured,
				Source: &protocol.SourceTrace{DocumentId: source.GetId(), FragmentId: fragment.GetId(), Root: protocol.SourceTrace_CONTENT}}}})
		document.Coverage.Subjects = append(document.Coverage.Subjects, &protocol.ModelSubjectCoverage{Kind: captured.GetValue().GetKind(),
			Subject: proto.CloneOf(captured.GetValue().GetOwner()), NormalizedSubject: proto.CloneOf(captured.GetNormalizedOwner()),
			Knowledge: &protocol.ModelKnowledge{State: protocol.ModelKnowledge_COMPLETE}})
	}
	return document, nil
}

func decodeNativeDeclaration(ctx context.Context, handle *instances.Handle, fragment *protocol.SourceFragment, id string) (*protocol.NormalizedValue, error) {
	if fragment.GetSelector() == ftsmodel.Claim {
		definition, err := ftsstate.ParseDeclaration(fragment.GetSql())
		if err != nil {
			return nil, err
		}
		return ftsmodel.Capture(id, protocol.ValueInput_DESIRED, "", definition)
	}
	return decodeMacro(ctx, handle, fragment, id)
}

func decodeMacro(ctx context.Context, handle *instances.Handle, fragment *protocol.SourceFragment, id string) (*protocol.NormalizedValue, error) {
	statements, err := sqltext.Split(fragment.GetSql())
	if err != nil || len(statements) != 1 {
		return nil, fmt.Errorf("DuckDB requires one persistent CREATE MACRO declaration")
	}
	changes, err := macrostate.Changes(fragment.GetSql(), defaultSchema)
	if err != nil || fragment.GetSqlStatement() == nil || len(changes) != 1 || changes[0].Create == nil || changes[0].Temporary {
		return nil, fmt.Errorf("DuckDB requires one persistent CREATE MACRO declaration")
	}
	change := changes[0]
	if _, found := handle.Macros().Lookup(change.Schema, change.Name); found {
		return nil, fmt.Errorf("DuckDB macro %q.%q is declared more than once", change.Schema, change.Name)
	}
	if change.Schema != defaultSchema {
		if _, err := handle.Conn().ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+ddl.Quote(change.Schema)); err != nil {
			return nil, fmt.Errorf("DuckDB refused the schema of macro %q.%q", change.Schema, change.Name)
		}
	}
	if _, err := handle.Conn().ExecContext(ctx, change.Create.SQL); err != nil {
		return nil, fmt.Errorf("DuckDB refused the definition of macro %q.%q", change.Schema, change.Name)
	}
	handle.Macros().Apply(changes)
	read, err := catalog.Read(ctx, handle.Conn(), "memory", change.Schema, handle.Macros())
	if unsupported, found := errors.AsType[*catalog.Unsupported](err); found {
		return nil, unsupported
	}
	if err != nil {
		return nil, fmt.Errorf("DuckDB could not read the definition of macro %q.%q", change.Schema, change.Name)
	}
	i := slices.IndexFunc(read.Macros, func(macro catalog.Macro) bool { return foldASCII(macro.Name) == foldASCII(change.Name) })
	if i < 0 {
		return nil, fmt.Errorf("DuckDB did not store macro %q.%q", change.Schema, change.Name)
	}
	macro := read.Macros[i]
	definition := macroobject.Definition{Body: macro.Body, Parameters: make([]macroobject.Parameter, len(macro.Parameters))}
	for j, parameter := range macro.Parameters {
		definition.Parameters[j] = macroobject.Parameter{Name: parameter.Name, Type: parameter.Type, Default: parameter.Default}
	}
	return macroobject.Capture(id, protocol.ValueInput_DESIRED, macroobject.Owner("", change.Schema, macro.Name), definition)
}
