package sqlite

import (
	"context"
	"database/sql"

	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

// Config, Provider, the writer batcher and coalescer are shared with hub in
// corelib/sqlitex. The aliases keep the store package's public surface
// unchanged; hubcenter additionally wires the coalescer for last-value
// heartbeat/status columns.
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

// WithImmediateTx runs fn in a write transaction with busy retry.
func WithImmediateTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	return sqlitex.WithImmediateTx(ctx, db, fn)
}

// ExecImmediate runs one write statement in an immediate transaction.
func ExecImmediate(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error) {
	return sqlitex.ExecImmediate(ctx, db, query, args...)
}

// rollbackRawTx ends a raw BEGIN issued on a pooled *sql.Conn. It is kept as
// a package helper because the store repos use it on error paths where the
// request context may already be canceled.
func rollbackRawTx(conn interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}) {
	_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
}
