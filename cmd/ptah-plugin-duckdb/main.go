// Command ptah-plugin-duckdb serves DuckDB through the experimental Ptah
// protocol. It embeds DuckDB through the official Go driver, which links the
// DuckDB library with cgo, and serves sessions on database files and
// in-memory databases, and reads their schemas.
package main

import (
	"fmt"
	"os"

	"ptah.run/provider-sdk/runtime"

	"github.com/stokaro/ptah-duckdb-plugin/internal/backend"
	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
)

func main() {
	policy, err := extensionpolicy.FromEnvironment()
	if err == nil {
		err = runtime.Serve(backend.ServerWithExtensionPolicy(policy))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
