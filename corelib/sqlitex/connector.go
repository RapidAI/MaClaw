package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sqlite3 "modernc.org/sqlite"
)

// pragmaConnector runs connection-scoped pragmas on every new connection.
// database/sql's DB.Exec only reaches one connection in the pool, so a later
// connection (or one replaced by ConnMaxLifetime) would otherwise keep the
// driver defaults.
type pragmaConnector struct {
	dsn        string
	drv        driver.Driver
	pragmas    []string
	bestEffort []string
	logOnce    *sync.Once
}

func (c pragmaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	raw, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	if err := execConnPragmas(ctx, raw, c.pragmas); err != nil {
		_ = raw.Close()
		return nil, err
	}
	if len(c.bestEffort) > 0 {
		if err := execConnPragmas(ctx, raw, c.bestEffort); err != nil {
			if c.logOnce != nil {
				c.logOnce.Do(func() {
					log.Printf("[sqlitex] best-effort pragma failed: %v", err)
				})
			}
		}
	}
	// Raw BEGIN on a *sql.Conn is invisible to database/sql. The pointer tracks
	// that transaction so a skipped ROLLBACK cannot be handed out again.
	return &txResetConn{Conn: raw}, nil
}

func (c pragmaConnector) Driver() driver.Driver { return c.drv }

func execConnPragmas(ctx context.Context, conn driver.Conn, pragmas []string) error {
	if len(pragmas) == 0 {
		return nil
	}
	if execer, ok := conn.(driver.ExecerContext); ok {
		for _, stmt := range pragmas {
			if _, err := execer.ExecContext(ctx, stmt, nil); err != nil {
				return fmt.Errorf("apply pragma %q: %w", stmt, err)
			}
		}
		return nil
	}
	queryer, ok := conn.(driver.QueryerContext)
	if !ok {
		return fmt.Errorf("sqlite connection cannot apply pragmas")
	}
	for _, stmt := range pragmas {
		rows, err := queryer.QueryContext(ctx, stmt, nil)
		if err != nil {
			return fmt.Errorf("apply pragma %q: %w", stmt, err)
		}
		_ = rows.Close()
	}
	return nil
}

func openSQLiteDB(dsn string, pragmas, bestEffort []string, maxOpen, maxIdle int) *sql.DB {
	connector := pragmaConnector{
		dsn:        dsn,
		drv:        &sqlite3.Driver{},
		pragmas:    pragmas,
		bestEffort: bestEffort,
		logOnce:    &sync.Once{},
	}
	db := sql.OpenDB(connector)
	if maxOpen > 0 {
		db.SetMaxOpenConns(maxOpen)
	}
	if maxIdle > 0 {
		db.SetMaxIdleConns(maxIdle)
	}
	db.SetConnMaxLifetime(30 * time.Minute)
	return db
}

// connectionPragmas returns the connection-scoped pragmas. A pragma already
// provided as a _pragma value in the DSN query is not injected again: the
// caller's explicit setting wins.
func connectionPragmas(cfg Config, existing map[string]bool) []string {
	stmts := make([]string, 0, 6)
	if !existing["foreign_keys"] {
		stmts = append(stmts, "PRAGMA foreign_keys = ON;")
	}
	if cfg.BusyTimeoutMS > 0 && !existing["busy_timeout"] {
		stmts = append(stmts, fmt.Sprintf("PRAGMA busy_timeout = %d;", cfg.BusyTimeoutMS))
	}
	if !existing["synchronous"] {
		stmts = append(stmts, "PRAGMA synchronous = NORMAL;")
	}
	if !existing["temp_store"] {
		stmts = append(stmts, "PRAGMA temp_store = MEMORY;")
	}
	if cfg.CacheSizeKB > 0 && !existing["cache_size"] {
		// cache_size is per connection. Applying it on every Connect fixes the
		// old single-connection Exec which left other pool members at default.
		stmts = append(stmts, fmt.Sprintf("PRAGMA cache_size = -%d;", cfg.CacheSizeKB))
	}
	// wal_autocheckpoint is per connection; journal_mode is database-level and
	// is set once on the writer in applyDatabasePragmas after auto_vacuum.
	if cfg.WAL && !existing["wal_autocheckpoint"] {
		stmts = append(stmts, "PRAGMA wal_autocheckpoint = 2000;")
	}
	return stmts
}

func bestEffortPragmas(cfg Config, existing map[string]bool) []string {
	if cfg.MmapSizeBytes > 0 && !existing["mmap_size"] {
		return []string{fmt.Sprintf("PRAGMA mmap_size = %d;", cfg.MmapSizeBytes)}
	}
	return nil
}

// dsnQuery is the part the sqlite driver parses as query parameters.
// A "?" at index 0 is not a query: modernc only splits when pos >= 1.
func dsnQuery(dsn string) string {
	pos := strings.IndexRune(dsn, '?')
	if pos < 1 {
		return ""
	}
	return dsn[pos+1:]
}

func connectionPragmaSet(query string) map[string]bool {
	set := make(map[string]bool)
	if query == "" {
		return set
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		lower := strings.ToLower(query)
		for _, name := range []string{"busy_timeout", "foreign_keys", "synchronous", "temp_store", "cache_size", "mmap_size", "wal_autocheckpoint"} {
			if strings.Contains(lower, name) {
				set[name] = true
			}
		}
		return set
	}
	for _, raw := range values["_pragma"] {
		if name := pragmaSettingName(raw); name != "" {
			set[name] = true
		}
	}
	return set
}

func pragmaSettingName(raw string) string {
	name := strings.TrimSpace(strings.ToLower(raw))
	if i := strings.IndexAny(name, "(= 	"); i >= 0 {
		name = name[:i]
	}
	return name
}

// withImmediateTxLock adds _txlock=immediate to the writer DSN so every
// database/sql BeginTx on the write pool starts a BEGIN IMMEDIATE
// transaction. The single-writer pool then takes the write lock up front
// instead of failing later with SQLITE_BUSY_SNAPSHOT on lock upgrade.
func withImmediateTxLock(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" || trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:") {
		return dsn
	}
	if query := dsnQuery(dsn); query != "" {
		if values, err := url.ParseQuery(query); err == nil && values.Get("_txlock") != "" {
			return dsn
		}
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "_txlock=immediate"
}

// applyDatabasePragmas sets the persistent database options on the writer.
//
// auto_vacuum is a persistent database-level setting. It takes effect
// immediately on an empty database; on an existing one it becomes active
// after the next VACUUM rebuild (sqlite.Vacuum / maintenance vacuum persists
// it).
//
// ORDER MATTERS: auto_vacuum must run before "PRAGMA journal_mode = WAL" —
// once the WAL mode change has touched the database header, SQLite treats
// the database as non-empty and silently rejects an auto_vacuum change
// (verified empirically against modernc.org/sqlite v1.46.1).
func applyDatabasePragmas(db *sql.DB, cfg Config) error {
	var stmts []string
	switch mode := strings.ToLower(strings.TrimSpace(cfg.AutoVacuum)); mode {
	case "incremental", "full", "none":
		stmts = append(stmts, fmt.Sprintf("PRAGMA auto_vacuum = %s;", mode))
	case "", "off":
		// Leave the persistent auto_vacuum setting untouched.
	}
	if cfg.WAL {
		stmts = append(stmts, "PRAGMA journal_mode = WAL;")
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("apply pragma %q: %w", stmt, err)
		}
	}
	return nil
}

func ensureParentDir(dsn string) error {
	if dsn == "" || dsn == ":memory:" {
		return nil
	}
	if strings.HasPrefix(dsn, "file:") {
		path := strings.TrimPrefix(dsn, "file:")
		if idx := strings.IndexRune(path, '?'); idx >= 0 {
			path = path[:idx]
		}
		if path == "" || strings.HasPrefix(path, ":memory:") {
			return nil
		}
		dsn = path
	}
	parent := filepath.Dir(dsn)
	if parent == "." || parent == "" {
		return nil
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create sqlite data dir: %w", err)
	}
	return nil
}
