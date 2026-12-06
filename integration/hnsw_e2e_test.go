//go:build integration

package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	qt "github.com/frankban/quicktest"
	protocol "ptah.run/provider-sdk/protocol/experimental"
	"ptah.run/provider-sdk/provider"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/instances"
	"github.com/stokaro/ptah-duckdb-plugin/internal/testcheck"
)

const hnswTable = "CREATE TABLE chunk_embedding(id INTEGER PRIMARY KEY, embedding FLOAT[3]);"
const hnswIndex = "CREATE INDEX vector_search_chunk_index ON chunk_embedding USING HNSW (embedding) WITH (metric = 'cosine', ef_construction = 128, m = 16);"
const hnswRows = "INSERT INTO chunk_embedding VALUES (1, [1, 0, 0]), (2, [0, 1, 0]);"

func TestProviderInspectsPersistentHNSW(t *testing.T) {
	c := testcheck.New(t)
	text, policy := configuredVSSPolicy(c)
	path := filepath.Join(c.TempDir(), "vectors.duckdb")
	registry := instances.NewRegistry(policy)
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle, hnswTable, hnswRows, hnswIndex, "CHECKPOINT")
	c.Assert(handle.Close(), qt.IsNil)
	client := startProviderWithFeatures(c, []string{extensionpolicy.EnvironmentVariable + "=" + text}, provider.TwoWayFeatures())
	session, err := client.Open(c.Context(), openRequest(fileAddress(path)+"?access_mode=read_only"))
	c.Assert(err, qt.IsNil)
	snapshot, err := client.Inspect(c.Context(), &protocol.InspectRequest{SessionId: session.GetId()})
	c.Assert(err, qt.IsNil)
	c.Assert(snapshot.GetComplete(), qt.IsTrue)
	c.Assert(snapshot.GetTables(), qt.HasLen, 1)
	indexes := snapshot.GetTables()[0].GetIndexes()
	c.Assert(indexes, qt.HasLen, 1)
	index := indexes[0]
	c.Assert(index.GetName(), qt.Equals, "vector_search_chunk_index")
	c.Assert(index.GetMethod(), qt.Equals, "HNSW")
	c.Assert(index.GetColumns(), qt.DeepEquals, []string{"embedding"})
	c.Assert(index.GetStorageParameters(), qt.DeepEquals, map[string]string{"ef_construction": "128", "m": "16", "metric": "'cosine'"})
	c.Assert(client.CloseSession(c.Context(), session.GetId()), qt.IsNil)
	assertVectorQuery(c, &registry, path)
}

func TestHostManagesAStoredHNSWIndex(t *testing.T) {
	c := testcheck.New(t)
	_, policy := configuredVSSPolicy(c)
	path := filepath.Join(c.TempDir(), "vectors.duckdb")
	schema := hnswTable + "\n" + hnswIndex
	checkHostHNSW(c, policy, path, schema)
}

func checkHostHNSW(c *qt.C, policy extensionpolicy.Policy, path, schema string) {
	c.Helper()
	// Ptah v0.39.0 predates the shared reader fix for FLOAT[3]. Check
	// the named refusal on that released host, and run the complete
	// lifecycle on master and later releases.
	if os.Getenv("PTAH_HOST_TEST_REF") == "v0.39.0" {
		output, err := planSchema(c, path, schema)
		c.Assert(err, qt.IsNotNil, qt.Commentf("%s", output))
		c.Assert(output, qt.Contains, "unsupported column attribute: 3")
		return
	}
	output, err := applySchema(c, path, schema)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	registry := instances.NewRegistry(policy)
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadWrite)
	c.Assert(err, qt.IsNil)
	run(c, handle, hnswRows, "CHECKPOINT")
	c.Assert(handle.Close(), qt.IsNil)
	output, err = planSchema(c, path, schema)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)
	assertHNSWInspectionRoundTrip(c, path)

	added := strings.Replace(schema, "FLOAT[3]);", "FLOAT[3], label VARCHAR);", 1)
	output, err = planSchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, planned(`ALTER TABLE "main"."chunk_embedding" ADD COLUMN "label" VARCHAR;`))
	output, err = applySchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	assertVectorQuery(c, &registry, path)

	resized := strings.Replace(added, "FLOAT[3]", "FLOAT[4]", 1)
	output, err = planSchema(c, path, resized)
	c.Assert(err, qt.IsNotNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Contains, `whose vector type changes`)

	output, err = planSchema(c, path, added)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	c.Assert(output, qt.Equals, synced)
	checkHNSWRebuild(c, path, added)
	assertVectorQuery(c, &registry, path)
}

func checkHNSWRebuild(c *qt.C, path, original string) {
	c.Helper()
	changed := strings.Replace(original, "ef_construction = 128", "ef_construction = 256", 1)
	plan, err := planSchema(c, path, changed)
	if !hostComparesIndexStorage(c) {
		c.Assert(err, qt.IsNotNil, qt.Commentf("%s", plan))
		c.Assert(plan, qt.Contains, `HNSW index "vector_search_chunk_index" changes persistent options`)
		return
	}
	c.Log("the host negotiated comparison of persistent index settings")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	drop := strings.Index(plan, `DROP INDEX "main"."vector_search_chunk_index"`)
	create := strings.Index(plan, `CREATE INDEX "vector_search_chunk_index"`)
	c.Assert(drop >= 0 && create > drop, qt.IsTrue, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Contains, "ef_construction = 256")
	output, err := applySchema(c, path, changed)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))

	equivalent := strings.Replace(changed, "m = 16", "M = 016", 1)
	plan, err = planSchema(c, path, equivalent)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Equals, synced)
	c.Log("the rebuilt HNSW index converged after reopening")
}

func hostComparesIndexStorage(c *qt.C) bool {
	c.Helper()
	output, err := hostCommand(c, "providers", "check", "--json")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", output))
	var report struct {
		Provider struct {
			Features []string `json:"features"`
		} `json:"provider"`
	}
	c.Assert(json.Unmarshal([]byte(output), &report), qt.IsNil)
	return slices.Contains(report.Provider.Features, provider.IndexStorageParametersFeature)
}

func assertHNSWInspectionRoundTrip(c *qt.C, path string) {
	c.Helper()
	extracted, err := hostCommand(c, "schema", "inspect", "--db-url", fileAddress(path), "--format", "sql")
	c.Assert(err, qt.IsNil, qt.Commentf("%s", extracted))
	c.Assert(extracted, qt.Contains, "USING HNSW")
	c.Assert(extracted, qt.Contains, "ef_construction = 128")
	c.Assert(extracted, qt.Contains, "cosine")
	plan, err := planSchema(c, path, extracted)
	c.Assert(err, qt.IsNil, qt.Commentf("%s", plan))
	c.Assert(plan, qt.Equals, synced)
}

func configuredVSSPolicy(c *qt.C) (string, extensionpolicy.Policy) {
	c.Helper()
	text, policy := configuredExtensionPolicy(c)
	if !policy.Enabled(extensionpolicy.VSS) {
		c.Skip("VSS is not configured")
	}
	return text, policy
}

func assertVectorQuery(c *qt.C, registry *instances.Registry, path string) {
	c.Helper()
	handle, err := registry.OpenFile(c.Context(), path, instances.ReadOnly)
	c.Assert(err, qt.IsNil)
	defer func() { c.Assert(handle.Close(), qt.IsNil) }()
	var id int
	var embedding string
	err = handle.Conn().QueryRowContext(c.Context(), `SELECT id, embedding::VARCHAR FROM chunk_embedding
ORDER BY array_cosine_distance(embedding, [1,0,0]::FLOAT[3]) LIMIT 1`).Scan(&id, &embedding)
	c.Assert(err, qt.IsNil)
	c.Assert(id, qt.Equals, 1)
	c.Assert(embedding, qt.Equals, "[1.0, 0.0, 0.0]")
	err = handle.Conn().QueryRowContext(c.Context(), "SELECT embedding::VARCHAR FROM chunk_embedding WHERE id = 2").Scan(&embedding)
	c.Assert(err, qt.IsNil)
	c.Assert(embedding, qt.Equals, "[0.0, 1.0, 0.0]")
}
