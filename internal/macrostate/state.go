package macrostate

import (
	"context"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// State is the source inventory of one open DuckDB instance.
type State struct {
	mu      sync.RWMutex
	sources map[string]Source
}

// Lookup returns the source DuckDB exported or the provider recorded for a
// persistent macro.
func (s *State) Lookup(schema, name string) (Source, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	source, found := s.sources[key(schema, name)]
	return source, found
}

// Apply records successful macro statements after their database transaction
// commits. Temporary macros never enter the persistent inventory.
func (s *State) Apply(changes []Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sources == nil {
		s.sources = make(map[string]Source)
	}
	for _, change := range changes {
		if change.Temporary {
			continue
		}
		name := key(change.Schema, change.Name)
		if change.Create == nil {
			delete(s.sources, name)
			continue
		}
		s.sources[name] = *change.Create
	}
}

// Snapshot captures persistent CREATE MACRO statements before the provider
// permanently disables external access. It first copies only catalog objects
// to an attached in-memory database, so EXPORT DATABASE writes no user rows.
func (s *State) Snapshot(ctx context.Context, connection interface {
	driver.ExecerContext
	driver.QueryerContext
}) error {
	present, err := hasPersistentMacros(ctx, connection)
	if err != nil || !present {
		return err
	}
	directory, err := os.MkdirTemp("", "ptah-duckdb-schema-")
	if err != nil {
		return fmt.Errorf("create schema snapshot directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(directory) }()
	database, err := scalar(ctx, connection, "SELECT current_database()")
	if err != nil {
		return err
	}
	snapshot := "__ptah_schema_snapshot"
	if strings.EqualFold(database, snapshot) {
		snapshot += "_"
	}
	statements := []string{
		`ATTACH ':memory:' AS "` + snapshot + `" (READ_WRITE)`,
		"COPY FROM DATABASE " + quote(database) + " TO " + quote(snapshot) + " (SCHEMA)",
		"USE " + quote(snapshot),
		"EXPORT DATABASE '" + strings.ReplaceAll(filepath.ToSlash(directory), "'", "''") + "'",
		"USE " + quote(database),
		"DETACH " + quote(snapshot),
	}
	for _, statement := range statements {
		if _, err := connection.ExecContext(ctx, statement, nil); err != nil {
			return fmt.Errorf("capture DuckDB macro source: %w", err)
		}
	}
	contents, err := os.ReadFile(filepath.Join(directory, "schema.sql"))
	if err != nil {
		return fmt.Errorf("read DuckDB schema snapshot: %w", err)
	}
	sources, err := Sources(string(contents))
	if err != nil {
		return fmt.Errorf("read DuckDB macro source: %w", err)
	}
	changes := make([]Change, 0, len(sources))
	for i := range sources {
		changes = append(changes, Change{Schema: sources[i].Schema, Name: sources[i].Name, Create: &sources[i]})
	}
	s.Apply(changes)
	return nil
}

func hasPersistentMacros(ctx context.Context, queryer driver.QueryerContext) (bool, error) {
	rows, err := queryer.QueryContext(ctx,
		"SELECT count(*) FROM duckdb_functions() WHERE database_name = current_database() AND NOT internal AND function_type IN ('macro', 'table_macro')", nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]driver.Value, 1)
	if err := rows.Next(values); err != nil {
		return false, err
	}
	count, ok := values[0].(int64)
	if !ok {
		return false, fmt.Errorf("DuckDB macro count scanned as %T", values[0])
	}
	return count > 0, nil
}

func scalar(ctx context.Context, queryer driver.QueryerContext, query string) (string, error) {
	rows, err := queryer.QueryContext(ctx, query, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	values := make([]driver.Value, 1)
	if err := rows.Next(values); err != nil {
		return "", err
	}
	value, ok := values[0].(string)
	if !ok || value == "" {
		return "", fmt.Errorf("DuckDB database name scanned as %T", values[0])
	}
	return value, nil
}

func quote(identifier string) string { return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"` }

func key(schema, name string) string { return fold(schema) + "\x00" + fold(name) }
