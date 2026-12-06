// Package instances owns the DuckDB databases the provider process has open.
//
// DuckDB is embedded: a database is an instance inside this process, and a
// database file may be open in one process for writing, or in several for
// reading, never both (https://duckdb.org/docs/current/connect/concurrency).
// The host opens several sessions on one address during a command, so the
// registry keeps one instance per file and hands every session of that file a
// connection of its own to it. The instance closes, and DuckDB releases the
// file's lock, when the last session on it closes. An in-memory database
// lives until the process ends, so the sessions of one command see each
// other's changes, and a new process starts with an empty one.
//
// By default every instance opens with the settings Settings lists: no
// extension is installed or loaded except those linked into the binary, and
// SQL cannot reach files, the network or other databases. An explicit process
// policy may load checksum-bound local FTS or VSS artifacts before a session
// can use the instance; SQL still starts with external access disabled. A
// refusal is a *Refusal, whose reason the package wrote and which never quotes
// a path or the driver's text.
package instances

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/duckdb/duckdb-go/v2"
	"google.golang.org/grpc/codes"

	"github.com/stokaro/ptah-duckdb-plugin/internal/extensionpolicy"
	"github.com/stokaro/ptah-duckdb-plugin/internal/macrostate"
)

// Refusal is an open the registry refuses. Code is the gRPC code the
// provider answers with, and Reason the sentence it gives, which quotes no
// path and no text of the driver.
type Refusal struct {
	Code   codes.Code
	Reason string
}

func (r *Refusal) Error() string { return r.Reason }

func refuse(code codes.Code, reason string) *Refusal { return &Refusal{Code: code, Reason: reason} }

// Registry holds the instances of one provider process. The zero value is
// ready to use, and a Registry must not be copied after first use.
type Registry struct {
	mu     sync.Mutex
	files  []*instance
	memory map[string]*instance
	policy extensionpolicy.Policy
}

// NewRegistry returns an empty registry under one process-wide extension
// policy. The zero Registry keeps the deny-by-default policy.
func NewRegistry(policy extensionpolicy.Policy) Registry { return Registry{policy: policy} }

// instance is one open DuckDB database.
type instance struct {
	db     *sql.DB
	access Access
	// macros keeps the CREATE MACRO source DuckDB's SQL catalog cannot
	// expose completely, notably parameter defaults.
	macros *macrostate.State
	// key names the database for the locks of the process's sessions.
	key string
	// path is the canonical path of a file instance, and file what Stat
	// reported for it once it existed; both are empty for an in-memory one.
	path string
	file os.FileInfo
	// sessions counts the open handles of a file instance.
	sessions int
}

// Handle is one session's connection to an instance. Close it once.
type Handle struct {
	registry *Registry
	instance *instance
	conn     *sql.Conn
	once     sync.Once
}

// Conn is the session's connection. DuckDB runs one statement at a time on a
// connection, so the caller serializes its use.
func (h *Handle) Conn() *sql.Conn { return h.conn }

// NewConn takes another connection of the session's database, for a
// transaction that must not run on the session's own connection. The caller
// closes it.
func (h *Handle) NewConn(ctx context.Context) (*sql.Conn, error) { return h.instance.db.Conn(ctx) }

// Key names the database the handle reaches: the same key for every session
// of one file or one in-memory database of this process.
func (h *Handle) Key() string { return h.instance.key }

// Access is the access mode the instance was opened in.
func (h *Handle) Access() Access { return h.instance.access }

// Macros returns the persistent macro source inventory of the database.
func (h *Handle) Macros() *macrostate.State { return h.instance.macros }

// Close returns the connection and closes the instance when it was the last
// session of a file. Closing twice is harmless.
func (h *Handle) Close() error {
	var err error
	h.once.Do(func() { err = h.registry.release(h) })
	return err
}

// OpenFile opens the database file at path, an absolute path, for one
// session. A file that does not exist is created unless access is ReadOnly.
func (r *Registry) OpenFile(ctx context.Context, path string, access Access) (*Handle, error) {
	if !filepath.IsAbs(path) {
		return nil, refuse(codes.InvalidArgument, "the provider opens a database file by its absolute path only")
	}
	// The driver's limits on a path come first, so a path Windows would
	// refuse to stat, such as one with a question mark, is refused by name
	// everywhere.
	_, err := DSN(path, access)
	if err != nil {
		return nil, err
	}
	existing, err := statFile(path, access)
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalPath(path, existing)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// An instance this process holds comes before the file's header: on
	// Windows, DuckDB's lock keeps every other handle from reading the file,
	// this process's own included.
	if open := r.findFile(canonical, existing); open != nil {
		if open.access != access {
			return nil, refuse(codes.FailedPrecondition, modeConflict(open.access))
		}
		return r.attach(ctx, open)
	}
	if existing != nil {
		if err := checkHeader(path); err != nil {
			return nil, err
		}
	}
	connector, macros, err := r.connector(ctx, path, access)
	if err != nil {
		return nil, err
	}
	opened := &instance{db: sql.OpenDB(connector), access: access, macros: macros, path: canonical, key: "file:" + canonical}
	if opened.file, err = os.Stat(path); err != nil {
		_ = opened.db.Close()
		return nil, refuse(codes.Unavailable, "the database file is not there after DuckDB opened it")
	}
	handle, err := r.attach(ctx, opened)
	if err != nil {
		_ = opened.db.Close()
		return nil, err
	}
	r.files = append(r.files, opened)
	return handle, nil
}

// OpenMemory opens the in-memory database called name for one session,
// creating it on first use. It lives until the process ends.
func (r *Registry) OpenMemory(ctx context.Context, name string) (*Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if open := r.memory[name]; open != nil {
		return r.attach(ctx, open)
	}
	connector, macros, err := r.connector(ctx, memoryPath, ReadWrite)
	if err != nil {
		return nil, err
	}
	opened := &instance{db: sql.OpenDB(connector), macros: macros, key: "memory:" + name}
	handle, err := r.attach(ctx, opened)
	if err != nil {
		_ = opened.db.Close()
		return nil, err
	}
	if r.memory == nil {
		r.memory = make(map[string]*instance)
	}
	r.memory[name] = opened
	return handle, nil
}

// connector opens one DuckDB instance. Its first connection loads any trusted
// artifacts, captures persistent macro definitions, and disables external
// access before the connector is returned to a session.
func (r *Registry) connector(ctx context.Context, path string, access Access) (*duckdb.Connector, *macrostate.State, error) {
	artifacts, err := r.policy.Artifacts()
	if err != nil {
		return nil, nil, refuse(codes.FailedPrecondition, err.Error())
	}
	dsn, err := extensionDSN(path, access)
	if err != nil {
		return nil, nil, err
	}
	macros := &macrostate.State{}
	var once sync.Once
	var initializeErr error
	connector, err := duckdb.NewConnector(dsn, func(execer driver.ExecerContext) error {
		once.Do(func() { initializeErr = initializeDatabase(ctx, execer, artifacts, macros) })
		if initializeErr != nil {
			return initializeErr
		}
		if r.policy.Enabled(extensionpolicy.VSS) {
			// DuckDB applies this option to a connection. Transactions
			// take a second connection from the same instance.
			if _, err := execer.ExecContext(context.WithoutCancel(ctx), "SET hnsw_enable_experimental_persistence=true", nil); err != nil {
				return &extensionInitializationError{reason: "DuckDB VSS index persistence could not be enabled"}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, classifyOpen(err, access)
	}
	return connector, macros, nil
}

func initializeDatabase(ctx context.Context, execer driver.ExecerContext, artifacts []extensionpolicy.Artifact, macros *macrostate.State) error {
	for _, artifact := range artifacts {
		path := extensionLoadPath(artifact.Path, runtime.GOOS)
		statement := "LOAD '" + strings.ReplaceAll(path, "'", "''") + "'"
		if _, err := execer.ExecContext(ctx, statement, nil); err != nil {
			confineAfterFailure(ctx, execer)
			return &extensionInitializationError{reason: fmt.Sprintf("trusted DuckDB extension %q could not be loaded", artifact.Name)}
		}
	}
	connection, ok := execer.(interface {
		driver.ExecerContext
		driver.QueryerContext
	})
	if !ok {
		confineAfterFailure(ctx, execer)
		return &extensionInitializationError{reason: "DuckDB schema metadata could not be captured"}
	}
	if err := macros.Snapshot(ctx, connection); err != nil {
		confineAfterFailure(ctx, execer)
		return &extensionInitializationError{reason: "DuckDB schema metadata could not be captured"}
	}
	if _, err := execer.ExecContext(ctx, "SET enable_external_access=false", nil); err != nil {
		return &extensionInitializationError{reason: "DuckDB external access could not be disabled after loading trusted extensions"}
	}
	return nil
}

func confineAfterFailure(ctx context.Context, execer driver.ExecerContext) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = execer.ExecContext(cleanup, "SET enable_external_access=false", nil)
}

// extensionLoadPath returns a path DuckDB can read as a SQL string literal.
// filepath.EvalSymlinks returns native backslash-separated paths on Windows,
// but DuckDB's LOAD statement reads forward slashes without treating a path
// component as a backslash escape.
func extensionLoadPath(path, goos string) string {
	if goos == "windows" {
		return strings.ReplaceAll(path, `\`, "/")
	}
	return path
}

// extensionInitializationError identifies a trusted artifact that DuckDB
// refused, or a database instance that could not be confined after loading.
// attach turns it into a stable refusal without exposing driver text or a
// local artifact path.
type extensionInitializationError struct{ reason string }

func (e *extensionInitializationError) Error() string { return e.reason }

// attach takes a connection of open for a new session. The caller holds mu.
func (r *Registry) attach(ctx context.Context, open *instance) (*Handle, error) {
	conn, err := open.db.Conn(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if initialization, ok := errors.AsType[*extensionInitializationError](err); ok {
			return nil, refuse(codes.FailedPrecondition, initialization.Error())
		}
		return nil, refuse(codes.Unavailable, "DuckDB did not give the session a connection")
	}
	open.sessions++
	return &Handle{registry: r, instance: open, conn: conn}, nil
}

// release returns a handle's connection and closes a file instance nobody
// uses any more.
func (r *Registry) release(h *Handle) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := h.conn.Close()
	h.instance.sessions--
	if h.instance.path == "" || h.instance.sessions > 0 {
		return err
	}
	for i, open := range r.files {
		if open == h.instance {
			r.files = append(r.files[:i], r.files[i+1:]...)
			break
		}
	}
	return errors.Join(err, h.instance.db.Close())
}

// findFile returns the open instance of the file at canonical, or of the
// same file under another name, such as a hard link or a spelling a
// case-insensitive filesystem folds. The caller holds mu.
func (r *Registry) findFile(canonical string, existing os.FileInfo) *instance {
	for _, open := range r.files {
		if open.path == canonical || (existing != nil && os.SameFile(open.file, existing)) {
			return open
		}
	}
	return nil
}

// modeConflict is the reason a session cannot open a file another session of
// this process has open in the other access mode.
func modeConflict(held Access) string {
	if held == ReadOnly {
		return "another session of this provider has the database file open read-only; DuckDB opens one file in one access mode per process"
	}
	return "another session of this provider has the database file open read-write; DuckDB opens one file in one access mode per process"
}

// canonicalPath names the file at path the same way whichever symbolic link
// reached it. A file that does not exist yet is named through its directory.
func canonicalPath(path string, existing os.FileInfo) (string, error) {
	target := path
	if existing == nil {
		target = filepath.Dir(path)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", refuse(codes.Unavailable, "the provider could not resolve the path of the database file")
	}
	if existing == nil {
		resolved = filepath.Join(resolved, filepath.Base(path))
	}
	return resolved, nil
}
