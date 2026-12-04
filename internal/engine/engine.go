package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-tab/lqs/internal/config"

	_ "github.com/duckdb/duckdb-go/v2"
)

var (
	identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	extensionPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Engine executes isolated DuckDB queries with a bounded concurrency queue.
type Engine struct {
	cfg      config.Config
	slots    chan struct{}
	queueMu  sync.Mutex
	waiting  int
	maxQueue int
}

// New creates a DuckDB engine. Each query gets its own in-memory DuckDB instance,
// so one query cannot leak attachments or settings into another query.
func New(cfg config.Config) *Engine {
	return &Engine{
		cfg:      cfg,
		slots:    make(chan struct{}, cfg.MaxConcurrent),
		maxQueue: cfg.MaxQueue,
	}
}

// Version returns the embedded DuckDB version.
func (e *Engine) Version(ctx context.Context) (string, error) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		return "", err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var version string
	if err := db.QueryRowContext(ctx, "SELECT version()").Scan(&version); err != nil {
		return "", err
	}
	return version, nil
}

// Query executes one read-only SQL statement after attaching the requested sources.
func (e *Engine) Query(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	if strings.TrimSpace(req.SQL) == "" {
		return nil, errors.New("sql is required")
	}
	if !e.cfg.AllowWriteSQL && !IsReadOnlySQL(req.SQL) {
		return nil, ErrUnsafeSQL
	}

	timeout := e.cfg.QueryTimeout
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := e.acquire(ctx); err != nil {
		return nil, err
	}
	defer e.release()

	startedAt := time.Now()
	result, err := e.execute(ctx, req)
	if result != nil {
		result.DurationMS = time.Since(startedAt).Milliseconds()
	}
	return result, err
}

func (e *Engine) acquire(ctx context.Context) error {
	e.queueMu.Lock()
	if e.waiting >= e.maxQueue {
		e.queueMu.Unlock()
		return ErrBusy
	}
	e.waiting++
	e.queueMu.Unlock()

	defer func() {
		e.queueMu.Lock()
		e.waiting--
		e.queueMu.Unlock()
	}()

	select {
	case e.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) release() {
	<-e.slots
}

func (e *Engine) execute(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := e.applySettings(ctx, db); err != nil {
		return nil, err
	}

	extensions, err := requiredExtensions(req)
	if err != nil {
		return nil, err
	}
	for _, extension := range extensions {
		if err := e.ensureExtension(ctx, db, extension); err != nil {
			return nil, err
		}
	}

	for _, attachment := range req.Attachments {
		statements, err := e.attachmentStatements(attachment)
		if err != nil {
			return nil, err
		}
		for _, statement := range statements {
			if _, err := db.ExecContext(ctx, statement); err != nil {
				return nil, fmt.Errorf("attach %s failed: %w", attachment.Alias, err)
			}
		}
	}

	rows, err := db.QueryContext(ctx, req.SQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRows(rows, e.maxRows(req.MaxRows))
}

// ensureExtension loads a pre-installed extension. Downloading at runtime is
// opt-in only, so a production worker never reaches out to DuckDB's repository
// just because a query touched a new attachment type.
func (e *Engine) ensureExtension(ctx context.Context, db *sql.DB, extension string) error {
	if e.cfg.ExtensionDir != "" {
		if _, err := db.ExecContext(ctx, "LOAD "+extension); err != nil {
			return fmt.Errorf("load extension %s from %s failed: %w (run `make fetch-extensions` to refresh local files)", extension, e.cfg.ExtensionDir, err)
		}
		return nil
	}
	if !e.cfg.AllowOnlineExtensions {
		return fmt.Errorf("extension %s is not available offline: no local extension directory found; run `make fetch-extensions` or set DUCKDB_EXTENSION_DIR (set DUCKDB_ALLOW_ONLINE_EXTENSIONS=true only when online install is intended)", extension)
	}

	var installErr error
	if _, err := db.ExecContext(ctx, "INSTALL "+extension); err != nil {
		installErr = err
	}
	if _, err := db.ExecContext(ctx, "LOAD "+extension); err != nil {
		if installErr != nil {
			return fmt.Errorf("extension %s unavailable: online install failed (%v) and load failed: %w", extension, installErr, err)
		}
		return fmt.Errorf("load extension %s failed: %w", extension, err)
	}
	return nil
}

func (e *Engine) applySettings(ctx context.Context, db *sql.DB) error {
	settings := []string{
		fmt.Sprintf("SET threads = %d", e.cfg.Threads),
		"SET memory_limit = " + quoteString(e.cfg.MemoryLimit),
		// Never download or auto-load extensions implicitly; ensureExtension is the only entry point.
		"SET autoinstall_known_extensions = false",
		"SET autoload_known_extensions = false",
	}
	if e.cfg.TempDir != "" {
		settings = append(settings, "SET temp_directory = "+quoteString(e.cfg.TempDir))
	}
	if e.cfg.ExtensionDir != "" {
		settings = append(settings, "SET extension_directory = "+quoteString(e.cfg.ExtensionDir))
	}
	for _, statement := range settings {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("duckdb setting failed: %w", err)
		}
	}
	return nil
}

func (e *Engine) maxRows(requestMax int) int {
	if requestMax > 0 && requestMax < e.cfg.MaxRows {
		return requestMax
	}
	return e.cfg.MaxRows
}
