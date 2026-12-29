package sqlitex

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
)

// Provider owns the shared writer/reader pools plus the batcher, coalescer
// and WAL checkpointer. Close order: checkpointer, coalescer (final flush),
// batcher (final flush), then the pools.
type Provider struct {
	Write *sql.DB
	Read  *sql.DB
	// Report is an optional dedicated read-only pool for report/export
	// queries (nil unless ReportReadOpenConns is configured).
	Report   *sql.DB
	Batch    *WriteBatcher
	Coalesce *WriteCoalescer
	Hooks    Hooks

	// IncrementalVacuumPages is the configured per-call page release limit
	// (0 disables). Exposed because repositories that prune history run their
	// own bounded incremental_vacuum after a delete batch.
	IncrementalVacuumPages int
	// IncrementalAutoVacuum reports whether auto_vacuum=incremental is active.
	IncrementalAutoVacuum bool

	cfg    Config
	ckpt   *checkpointer
	closed atomic.Bool

	busyRetries  atomic.Uint64
	busyFailures atomic.Uint64
}

// NewProvider opens the writer and reader pools, applies database pragmas
// (auto_vacuum before WAL), and starts the batcher, coalescer and
// checkpointer.
func NewProvider(cfg Config) (*Provider, error) {
	cfg = cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := ensureParentDir(cfg.DSN); err != nil {
		return nil, err
	}
	existing := connectionPragmaSet(dsnQuery(cfg.DSN))
	pragmas := connectionPragmas(cfg, existing)
	bestEffort := bestEffortPragmas(cfg, existing)

	// The writer pool uses BEGIN IMMEDIATE for every BeginTx: one writer
	// connection already serializes writers, and taking the write lock up
	// front avoids SQLITE_BUSY_SNAPSHOT on lock upgrade.
	writeDSN := withImmediateTxLock(cfg.DSN)
	writeDB := openSQLiteDB(writeDSN, pragmas, bestEffort, cfg.MaxWriteOpenConns, cfg.MaxWriteIdleConns)
	if err := applyDatabasePragmas(writeDB, cfg); err != nil {
		_ = writeDB.Close()
		return nil, err
	}
	readDB := openSQLiteDB(cfg.DSN, pragmas, bestEffort, cfg.MaxReadOpenConns, cfg.MaxReadIdleConns)
	var reportDB *sql.DB
	if cfg.ReportReadOpenConns > 0 {
		// query_only is per connection, so append it to the connector pragmas
		// (not a one-off Exec) to make every pooled report connection reject
		// writes while still serving consistent reads.
		reportPragmas := append(append([]string(nil), pragmas...), "PRAGMA query_only = ON;")
		reportDB = openSQLiteDB(cfg.DSN, reportPragmas, bestEffort, cfg.ReportReadOpenConns, cfg.ReportReadIdleConns)
	}

	hooks := hooksOrNop(cfg.Hooks)
	cfg.Hooks = hooks
	p := &Provider{
		Write:                  writeDB,
		Read:                   readDB,
		Report:                 reportDB,
		Hooks:                  hooks,
		IncrementalVacuumPages: cfg.IncrementalVacuumPages,
		IncrementalAutoVacuum:  cfg.incrementalVacuumEnabled(),
		cfg:                    cfg,
	}
	p.Batch = NewWriteBatcher(writeDB, cfg)
	p.Coalesce = NewWriteCoalescer(writeDB, WriteCoalescerConfig{
		FlushIntervalMS: cfg.CoalesceFlushMS,
		MaxBatchSize:    cfg.CoalesceMaxBatch,
		FlushTimeoutMS:  int(defaultFlushTimeout / 1e6),
		Hooks:           hooks,
	})
	if cfg.WAL && !cfg.DisableCheckpointer {
		p.ckpt = newCheckpointer(readDB, cfg, hooks)
		p.ckpt.write = writeDB
		p.ckpt.start()
	}
	return p, nil
}

// Close stops background workers and closes both pools. Safe to call twice.
func (p *Provider) Close() error {
	if p == nil {
		return nil
	}
	if !p.closed.CompareAndSwap(false, true) {
		return nil
	}
	if p.ckpt != nil {
		p.ckpt.close()
	}
	if p.Coalesce != nil {
		p.Coalesce.Close()
	}
	if p.Batch != nil {
		p.Batch.Close()
	}
	if p.Report != nil {
		_ = p.Report.Close()
	}
	if p.Read != nil {
		_ = p.Read.Close()
	}
	if p.Write != nil {
		_ = p.Write.Close()
	}
	return nil
}

// WithImmediateTx runs fn in an immediate write transaction with busy retry
// (3 attempts, 50-200ms jittered backoff). fn must be safe to rerun.
func (p *Provider) WithImmediateTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return withImmediateTx(ctx, p.Write, DefaultTxOptions, p.Hooks, &p.busyRetries, &p.busyFailures, "immediate_tx", fn)
}

// ExecImmediate runs one write statement inside Provider.WithImmediateTx.
func (p *Provider) ExecImmediate(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var res sql.Result
	err := p.WithImmediateTx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		res = r
		return nil
	})
	return res, err
}

// Stats returns a point-in-time snapshot of pool, batch, coalescer, busy
// retry and checkpoint counters.
func (p *Provider) Stats() Stats {
	var s Stats
	if p == nil {
		return s
	}
	if p.Write != nil {
		s.WriteDB = p.Write.Stats()
	}
	if p.Read != nil {
		s.ReadDB = p.Read.Stats()
	}
	if p.Batch != nil {
		depth, capacity, flushed, statements, failures, retries := p.Batch.stats()
		s.BatchQueueDepth = depth
		s.BatchQueueCap = capacity
		s.BatchFlushed = flushed
		s.BatchStatements = statements
		s.BatchFailures = failures
		s.BatchRetries = retries
	}
	if p.Coalesce != nil {
		pending, flushed, dropped, requeued := p.Coalesce.stats()
		s.CoalescePending = pending
		s.CoalesceFlushed = int(flushed)
		s.CoalesceDropped = dropped
		s.CoalesceRequeued = requeued
	}
	s.BusyRetries = p.busyRetries.Load()
	s.BusyFailures = p.busyFailures.Load()
	if p.ckpt != nil {
		s.CheckpointTotal = p.ckpt.total.Load()
		s.CheckpointLastMS = p.ckpt.lastMS.Load()
	}
	return s
}

// FormatStats renders a compact one-line summary for diagnostics.
func (s Stats) FormatStats() string {
	return fmt.Sprintf("write{open:%d idle:%d wait:%d} read{open:%d idle:%d wait:%d} batch{q:%d/%d flushed:%d stmts:%d fail:%d retry:%d} coalesce{pending:%d flushed:%d dropped:%d requeued:%d} busy{retries:%d failures:%d} ckpt{total:%d last_ms:%d}",
		s.WriteDB.OpenConnections, s.WriteDB.Idle, s.WriteDB.WaitCount,
		s.ReadDB.OpenConnections, s.ReadDB.Idle, s.ReadDB.WaitCount,
		s.BatchQueueDepth, s.BatchQueueCap, s.BatchFlushed, s.BatchStatements, s.BatchFailures, s.BatchRetries,
		s.CoalescePending, s.CoalesceFlushed, s.CoalesceDropped, s.CoalesceRequeued,
		s.BusyRetries, s.BusyFailures, s.CheckpointTotal, s.CheckpointLastMS)
}
