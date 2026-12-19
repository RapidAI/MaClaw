package sqlitex

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// CoalesceEntry holds the latest pending write for a given key.
type CoalesceEntry struct {
	Query string
	Args  []any
}

// WriteCoalescerConfig configures the coalescer behavior.
type WriteCoalescerConfig struct {
	FlushIntervalMS int // how often to flush (default 5000ms)
	MaxBatchSize    int // max statements per flush transaction (default 512)
	FlushTimeoutMS  int // per-transaction timeout (default 15000ms)
	MaxRetries      int // bounded requeue attempts per entry (default 3)
	Hooks           Hooks
}

type coalesceRecord struct {
	key      string
	entry    CoalesceEntry
	attempts int
}

// WriteCoalescer batches last-writer-wins updates into periodic bulk flushes.
//
// It is only for writes where the latest value wins (last_seen_at, status,
// preview text). Append-only data and money paths must not use it.
type WriteCoalescer struct {
	db            *sql.DB
	flushInterval time.Duration
	flushTimeout  time.Duration
	maxBatchSize  int
	maxRetries    int
	hooks         Hooks

	mu      sync.Mutex
	pending map[string]coalesceRecord // key -> latest write
	// closed is guarded by mu. Close sets it before stopping the flusher so a
	// concurrent Set can no longer slip an entry into pending after the final
	// flush has swapped the map (such an entry would never be flushed).
	closed bool

	flushed  atomic.Uint64
	dropped  atomic.Uint64
	requeued atomic.Uint64
	failures atomic.Uint64

	lastLogUnixNano atomic.Int64

	stop chan struct{}
	done chan struct{}
}

// NewWriteCoalescer creates and starts a write coalescer.
func NewWriteCoalescer(db *sql.DB, cfg WriteCoalescerConfig) *WriteCoalescer {
	interval := time.Duration(cfg.FlushIntervalMS) * time.Millisecond
	if interval <= 0 {
		interval = 5 * time.Second
	}
	flushTimeout := time.Duration(cfg.FlushTimeoutMS) * time.Millisecond
	if flushTimeout <= 0 {
		flushTimeout = defaultFlushTimeout
	}
	maxBatch := cfg.MaxBatchSize
	if maxBatch <= 0 {
		maxBatch = 512
	}
	maxRetries := cfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	wc := &WriteCoalescer{
		db:            db,
		flushInterval: interval,
		flushTimeout:  flushTimeout,
		maxBatchSize:  maxBatch,
		maxRetries:    maxRetries,
		hooks:         hooksOrNop(cfg.Hooks),
		pending:       make(map[string]coalesceRecord, 256),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	go wc.run()
	return wc
}

// Set submits a coalesced write. If a write for the same key is already
// pending, it is silently replaced — only the latest value is flushed.
// If called after Close(), the write is dropped and counted.
func (c *WriteCoalescer) Set(key string, query string, args ...any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.dropped.Add(1)
		return
	}
	copied := append([]any(nil), args...)
	c.pending[key] = coalesceRecord{key: key, entry: CoalesceEntry{Query: query, Args: copied}}
	c.mu.Unlock()
}

// Close stops the background flusher and synchronously flushes remaining
// pending entries with a fresh bounded context. Safe to call multiple times.
// An in-flight periodic flush is allowed to finish under its own timeout
// instead of being canceled: canceling it mid-transaction turns accepted
// entries into spurious failures, consumes their bounded retry budget, and
// can drop healthy entries while a poison batch is being isolated.
func (c *WriteCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		// Another caller is closing (or already closed); wait for the final
		// flush so every Close caller returns only after it is complete.
		<-c.done
		return
	}
	c.closed = true
	c.mu.Unlock()
	close(c.stop)
	<-c.done
}

// PendingCount returns the number of coalesced entries waiting to be flushed.
func (c *WriteCoalescer) PendingCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	return n
}

// Pending is an alias for PendingCount (see the sqlitex API draft).
func (c *WriteCoalescer) Pending() int { return c.PendingCount() }

func (c *WriteCoalescer) stats() (pending int, flushed, dropped, requeued uint64) {
	if c == nil {
		return 0, 0, 0, 0
	}
	return c.PendingCount(), c.flushed.Load(), c.dropped.Load(), c.requeued.Load()
}

func (c *WriteCoalescer) run() {
	defer close(c.done)
	ticker := time.NewTicker(c.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			ctx, cancel := context.WithTimeout(context.Background(), c.flushTimeout)
			c.flush(ctx)
			cancel()
			// No flusher runs after this point: entries a failed final flush
			// requeued must not stay pending forever. Count them as dropped so
			// the stats stay truthful and PendingCount is 0 after Close.
			c.dropStrandedPending()
			return
		case <-ticker.C:
			c.flush(context.Background())
		}
	}
}

func (c *WriteCoalescer) flush(parent context.Context) {
	if c == nil || c.db == nil {
		return
	}
	c.mu.Lock()
	if len(c.pending) == 0 {
		c.mu.Unlock()
		return
	}
	// Swap out the pending map so new writes don't block on the flush.
	batch := make([]coalesceRecord, 0, len(c.pending))
	for _, rec := range c.pending {
		batch = append(batch, rec)
	}
	c.pending = make(map[string]coalesceRecord, 256)
	c.mu.Unlock()

	// Execute pending writes in transactions capped at maxBatchSize to avoid
	// holding the write lock for too long.
	for i := 0; i < len(batch); i += c.maxBatchSize {
		end := i + c.maxBatchSize
		if end > len(batch) {
			end = len(batch)
		}
		c.flushBatch(parent, batch[i:end])
	}
}

func (c *WriteCoalescer) flushBatch(parent context.Context, records []coalesceRecord) {
	if len(records) == 0 {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, c.flushTimeout)
	defer cancel()
	start := time.Now()

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		c.failures.Add(1)
		c.requeue(records)
		if ctx.Err() == nil {
			c.logFailure(len(records), err)
		}
		c.hooks.OnFlush(WriteKindCoalesce, len(records), time.Since(start), err)
		return
	}

	failedIdx := -1
	var batchErr error
	for i, rec := range records {
		if _, err := tx.ExecContext(ctx, rec.entry.Query, rec.entry.Args...); err != nil {
			failedIdx = i
			batchErr = err
			break
		}
	}
	if failedIdx >= 0 {
		_ = tx.Rollback()
		c.failures.Add(1)
		if IsBusy(batchErr) || ctx.Err() != nil {
			// Transient lock pressure / cancellation: keep entries for the
			// next round (bounded) instead of silently dropping the batch.
			c.requeue(records)
			if ctx.Err() == nil {
				c.logFailure(len(records), batchErr)
			}
		} else {
			// Poison entry: isolate every entry in its own autocommit write so
			// the healthy updates still land and only the bad one is dropped.
			c.isolate(parent, records, batchErr)
		}
		c.hooks.OnFlush(WriteKindCoalesce, len(records), time.Since(start), batchErr)
		return
	}

	if err := tx.Commit(); err != nil {
		c.failures.Add(1)
		c.requeue(records)
		if ctx.Err() == nil {
			c.logFailure(len(records), err)
		}
		c.hooks.OnFlush(WriteKindCoalesce, len(records), time.Since(start), err)
		return
	}
	c.flushed.Add(uint64(len(records)))
	d := time.Since(start)
	c.hooks.OnFlush(WriteKindCoalesce, len(records), d, nil)
	c.hooks.OnWrite(WriteKindCoalesce, len(records), d, nil)
}

func (c *WriteCoalescer) isolate(parent context.Context, records []coalesceRecord, batchErr error) {
	firstErr := batchErr
	skipped := 0
	for _, rec := range records {
		ctx, cancel := context.WithTimeout(parent, c.flushTimeout)
		_, err := c.db.ExecContext(ctx, rec.entry.Query, rec.entry.Args...)
		cancel()
		if err != nil {
			skipped++
			c.dropped.Add(1)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		c.flushed.Add(1)
	}
	if skipped > 0 {
		c.logFailure(skipped, firstErr)
	}
}

// requeue puts records back into pending with a bounded retry count. A newer
// write already pending for the same key supersedes the failed attempt.
func (c *WriteCoalescer) requeue(records []coalesceRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rec := range records {
		rec.attempts++
		if rec.attempts > c.maxRetries {
			c.dropped.Add(1)
			continue
		}
		if _, ok := c.pending[rec.key]; ok {
			// A newer value arrived while this batch was in flight; the old
			// value is obsolete.
			c.dropped.Add(1)
			continue
		}
		c.pending[rec.key] = rec
		c.requeued.Add(1)
	}
}

func (c *WriteCoalescer) dropStrandedPending() {
	c.mu.Lock()
	n := len(c.pending)
	if n > 0 {
		c.pending = make(map[string]coalesceRecord, 256)
	}
	c.mu.Unlock()
	if n > 0 {
		c.dropped.Add(uint64(n))
	}
}

func (c *WriteCoalescer) logFailure(count int, err error) {
	now := time.Now().UnixNano()
	last := c.lastLogUnixNano.Load()
	if last != 0 && now-last < int64(time.Minute) {
		return
	}
	if c.lastLogUnixNano.CompareAndSwap(last, now) {
		log.Printf("[sqlitex][write-coalescer] %d entries failed: %v", count, err)
	}
}
