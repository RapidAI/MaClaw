package sqlitex

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sync"
	"time"
)

// MaxIncrementalVacuumPages caps one incremental_vacuum call so releasing
// freed pages never holds the writer for long. It matches
// hubcenter/internal/dbmaint.MaxIncrementalVacuumPages.
const MaxIncrementalVacuumPages = 128

// AutoVacuumMode reads the persistent PRAGMA auto_vacuum value.
// 0 is NONE, 1 is FULL, 2 is INCREMENTAL.
func AutoVacuumMode(ctx context.Context, db *sql.DB) (int, error) {
	if db == nil {
		return 0, fmt.Errorf("nil sqlite database")
	}
	var mode int
	if err := db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return 0, err
	}
	return mode, nil
}

// FreelistCount reads PRAGMA freelist_count.
func FreelistCount(ctx context.Context, db *sql.DB) (int64, error) {
	if db == nil {
		return 0, fmt.Errorf("nil sqlite database")
	}
	var n int64
	if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func incrementalVacuumSQL(pages int) string {
	if pages > MaxIncrementalVacuumPages {
		pages = MaxIncrementalVacuumPages
	}
	return fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages)
}

// IncrementalVacuum releases up to pages freelist pages back to the OS.
// The pragma emits one row per moved page, and modernc.org/sqlite only
// performs the work while that row set is drained, so this uses Query.
// On a database that is not auto_vacuum=INCREMENTAL the pragma is a no-op.
// pages is clamped to MaxIncrementalVacuumPages.
func IncrementalVacuum(ctx context.Context, db *sql.DB, pages int) error {
	if db == nil || pages <= 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, incrementalVacuumSQL(pages))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// LogIncrementalVacuumFailureOnce logs the first incremental vacuum failure
// per process; a later prune batch or the checkpointer retries.
var incrementalVacuumLogOnce sync.Once

func LogIncrementalVacuumFailureOnce(pages int, err error) {
	incrementalVacuumLogOnce.Do(func() {
		log.Printf("[sqlitex] incremental_vacuum(%d) failed: %v", pages, err)
	})
}

// FileSizeSnapshot is a small diagnostic helper for maintenance logging.
type FileSizeSnapshot struct {
	Path       string
	Bytes      int64
	WALBytes   int64
	ModTime    time.Time
	Freelist   int64
	AutoVacuum int
}
