package backend

import (
	"ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
)

// Server joins the description with the services that implement it. Each
// service the description offers has an implementation, and runtime.Serve
// refuses a server where the two differ.
func Server() runtime.Server {
	return ServerWithExtensionPolicy(extensionpolicy.Policy{})
}

// ServerWithExtensionPolicy returns the provider server under policy.
func ServerWithExtensionPolicy(policy extensionpolicy.Policy) runtime.Server {
	duckdb := NewWithExtensionPolicy(policy)
	return runtime.Server{
		Description:     DescriptionWithExtensionPolicy(policy),
		Sessions:        duckdb,
		Inspector:       duckdb,
		Renderer:        duckdb,
		Executor:        duckdb,
		SQLAnalyzer:     duckdb,
		SourceDecoder:   duckdb,
		Declarations:    duckdb,
		ValueNormalizer: duckdb,
		ValueConverter:  duckdb,
		ModelComparer:   duckdb,
		ChangeReverser:  duckdb,
		CommonObjects:   duckdb,
		SchemaValidator: duckdb,
		TablePreparer:   duckdb,
		TableCreations:  duckdb,
		Columns:         duckdb,
		FeaturePlanner:  duckdb,
		Locks:           duckdb,
		Transactions:    duckdb,
		History:         duckdb,
		Metadata:        duckdb,
		MigrationSplits: duckdb,
		DevProvisioner:  duckdb,
		DevCleaner:      duckdb,
		ReplayGuard:     duckdb,
		CheckComparer:   duckdb,
		ViewComparer:    duckdb,
	}
}
