package sqlite

import (
	"context"
	"database/sql"

	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

// Config, Provider, the writer batcher and coalescer are shared with
// hubcenter in corelib/sqlitex. The aliases keep the store package's public
// surface unchanged.
type Config = sqlitex.Config
type Provider = sqlitex.Provider
type writeBatcher = sqlitex.WriteBatcher
type WriteCoalescer = sqlitex.WriteCoalescer
type WriteCoalescerConfig = sqlitex.WriteCoalescerConfig
type CoalesceEntry = sqlitex.CoalesceEntry

// ErrWriteBatcherClosed is returned after the batcher is closed.
var ErrWriteBatcherClosed = sqlitex.ErrWriteBatcherClosed

// NewProvider opens the shared SQLite provider.
func NewProvider(cfg Config) (*Provider, error) { return sqlitex.NewProvider(cfg) }

func newWriteBatcher(db *sql.DB, cfg Config) *writeBatcher {
	return sqlitex.NewWriteBatcher(db, cfg)
}

// NewWriteCoalescer creates the shared write coalescer.
func NewWriteCoalescer(db *sql.DB, cfg WriteCoalescerConfig) *WriteCoalescer {
	return sqlitex.NewWriteCoalescer(db, cfg)
}

// IsBusy reports whether err is a SQLite busy/locked error.
func IsBusy(err error) bool { return sqlitex.IsBusy(err) }

// RetryBusy retries a single autocommit statement on busy errors.
func RetryBusy(ctx context.Context, fn func() error) error { return sqlitex.RetryBusy(ctx, fn) }

// WithImmediateTx runs fn in a write transaction with busy retry.
func WithImmediateTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	return sqlitex.WithImmediateTx(ctx, db, fn)
}

// ExecImmediate runs one write statement in an immediate transaction.
func ExecImmediate(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error) {
	return sqlitex.ExecImmediate(ctx, db, query, args...)
}
