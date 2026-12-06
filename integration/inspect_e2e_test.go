//go:build integration

package integration_test

import (
	"context"
	"slices"
	"testing"
	"time"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"
	providerruntime "ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macroobject"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

// startReader starts the provider for a host that lists features.
func startReader(c *qt.C, features []string) *providerruntime.Client {
	return startReaderWithEnvironment(c, features, nil)
}

func startReaderWithEnvironment(c *qt.C, features, environment []string) *providerruntime.Client {
	c.Helper()
	binary, digest := providerBinary(c)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, err := providerruntime.Start(ctx, providerruntime.Options{
		Executable: binary, SHA256: digest, ProviderID: backend.ProviderID, HostFeatures: features, Environment: environment, StartupTimeout: 60 * time.Second,
	})
	c.Assert(err, qt.IsNil)
	c.Cleanup(client.Close)
	return client
}

// The executable's read passes the checks the SDK's client runs on every
// snapshot, and two reads of an unchanged database are one.
func TestProviderInspectsADatabaseFile(t *testing.T) {
	c := testcheck.New(t)
	path := seedFile(c, "rich.duckdb", richSchema)
	client := startReader(c, readerFeatures())
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)+"?access_mode=read_only"))
	c.Assert(err, qt.IsNil)
	first, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId()})
	c.Assert(err, qt.IsNil)
	second, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId(), Schemas: []string{"main"}})
	c.Assert(err, qt.IsNil)
	c.Assert(first.GetTables(), qt.HasLen, 2)
	c.Assert(first.GetCommonObjects().GetViews(), qt.HasLen, 1)
	c.Assert(first.GetCommonObjects().GetSequences(), qt.HasLen, 1)
	c.Assert(first.GetCommonObjects().GetComments(), qt.HasLen, 5)
	c.Assert(second.GetTables(), qt.HasLen, 2)
	c.Assert(second.GetScopeBindings(), qt.HasLen, 1)
	c.Assert(client.CloseSession(c.Context(), session.GetId()), qt.IsNil)
}

// The packaged provider reads persistent scalar-macro forms without
// invoking their bodies. Normalization proves the snapshot carries complete
// provider-owned values, and the query after close proves the file remains
// executable when reopened outside the provider.
func TestProviderInspectsScalarMacros(t *testing.T) {
	c := testcheck.New(t)
	path := seedFile(c, "items.duckdb", []string{scalarMacroSchema, scalarMacroRow})
	client := startReader(c, provider.TwoWayFeatures())
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)+"?access_mode=read_only"))
	c.Assert(err, qt.IsNil)
	request := &protocol.InspectRequest{SessionId: session.GetId()}
	snapshot, err := client.Inspect(c.Context(), request)
	c.Assert(err, qt.IsNil)
	c.Assert(snapshot.GetComplete(), qt.IsTrue)
	c.Assert(snapshot.GetNativeObjects(), qt.HasLen, 4)
	inputs, err := provider.InspectionValues(client.Description(), request, snapshot)
	c.Assert(err, qt.IsNil)
	normalized, err := client.NormalizeValues(c.Context(), inputs)
	c.Assert(err, qt.IsNil)
	c.Assert(normalized.GetValues(), qt.HasLen, 4)
	var names []string
	for _, value := range normalized.GetValues() {
		definition, err := macroobject.DefinitionOf(value.GetValue(), protocol.ValueInput_OBSERVED)
		c.Assert(err, qt.IsNil)
		c.Assert(definition.Body, qt.Not(qt.Equals), "")
		names = append(names, value.GetValue().GetOwner().GetName())
	}
	slices.Sort(names)
	c.Assert(names, qt.DeepEquals, []string{"display_label", "short_code", "size_band", "sku_prefix"})
	c.Assert(client.CloseSession(c.Context(), session.GetId()), qt.IsNil)
	c.Assert(rows(c, path, scalarMacroQuery), qt.DeepEquals, []string{"sample|small|untitled|abc"})
}

// An unsupported executable macro form reaches the host with the provider's
// reason and no partial snapshot.
func TestProviderRefusesARead(t *testing.T) {
	c := testcheck.New(t)
	path := seedFile(c, "macro.duckdb", []string{"CREATE MACRO rows(n) AS TABLE SELECT range AS value FROM range(n)"})
	client := startReader(c, readerFeatures())
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)))
	c.Assert(err, qt.IsNil)
	snapshot, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId()})
	c.Assert(err, qt.ErrorMatches, `provider inspect failed \(FailedPrecondition\): schema "main" holds table macro "rows", which the provider does not read`)
	c.Assert(snapshot, qt.IsNil)
}
