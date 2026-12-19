package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// ErrWriteBatcherClosed is returned when a write is submitted after Close.
var ErrWriteBatcherClosed = errors.New("sqlite write batcher is closed")

const (
	defaultFlushTimeout    = 15 * time.Second
	maxBatchBusyRetries    = 3
	batchRetryBaseBackoff  = 50 * time.Millisecond
	batchRetryMaxBackoff   = 200 * time.Millisecond
	batcherStopFlushWindow = 10 * time.Second
)

// Stmt is one statement for WriteBatcher.ExecBatch.
type Stmt struct {
	Query string
	Args  []any
}

type writeBatchJob struct {
	ctx    context.Context
	kind   WriteKind
	query  string
	args   []any
	result chan error
}

// WriteBatcher groups concurrent writes into one SQLite transaction with
// per-job acknowledgements. It has three priority lanes: interactive jobs
// are drained before bulk and background jobs. Queue full applies
// backpressure to the caller (bounded by ctx).
type WriteBatcher struct {
	db            *sql.DB
	flushInterval time.Duration
	maxBatchSize  int
	flushTimeout  time.Duration
	hooks         Hooks

	interactive chan writeBatchJob
	bulk        chan writeBatchJob
	background  chan writeBatchJob
	queueCap    int

	flushed    atomic.Uint64
	statements atomic.Uint64
	failures   atomic.Uint64
	retries    atomic.Uint64

	stop chan struct{}
	done chan struct{}

	// closeMu gates enqueue against Close: Close sets closed before stopping
	// the run loop, so every accepted job is already in a lane when the loop
	// drains. Without it a job sent right after stop closed could land in a
	// lane nobody reads and its caller would block in wait until ctx ended.
	closeMu sync.RWMutex
	closed  bool
}

// NewWriteBatcher creates and starts a batcher using cfg. A zero or nil cfg
// falls back to the sanitized defaults (100ms / 128 / 4096 / 15s).
func NewWriteBatcher(db *sql.DB, cfg Config) *WriteBatcher {
	c := cfg.normalize()
	b := &WriteBatcher{
		db:            db,
		flushInterval: time.Duration(c.BatchFlushMS) * time.Millisecond,
		maxBatchSize:  c.BatchMaxSize,
		flushTimeout:  defaultFlushTimeout,
		hooks:         hooksOrNop(c.Hooks),
		interactive:   make(chan writeBatchJob, c.BatchQueueSize),
		bulk:          make(chan writeBatchJob, c.BatchQueueSize),
		background:    make(chan writeBatchJob, c.BatchQueueSize),
		queueCap:      c.BatchQueueSize * 3,
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	go b.run()
	return b
}

// ExecContext submits a write on the interactive lane (the default that
// existing callers expect).
func (b *WriteBatcher) ExecContext(ctx context.Context, query string, args ...any) error {
	return b.ExecContextKind(ctx, WriteKindInteractive, query, args...)
}

// ExecContextKind submits a write on the lane for kind.
func (b *WriteBatcher) ExecContextKind(ctx context.Context, kind WriteKind, query string, args ...any) error {
	job, err := b.makeJob(ctx, kind, query, args)
	if err != nil {
		return err
	}
	if err := b.enqueue(job); err != nil {
		return err
	}
	return b.wait(ctx, job)
}

// ExecBatch submits all statements together on the interactive lane and
// returns one result per statement. Statements share a flush transaction
// when they arrive within the same flush window; on a constraint failure
// each statement is isolated so only the offending one reports an error.
func (b *WriteBatcher) ExecBatch(ctx context.Context, stmts []Stmt) []error {
	if len(stmts) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([]error, len(stmts))
	type submitted struct {
		idx int
		job writeBatchJob
	}
	subs := make([]submitted, 0, len(stmts))
	for i, stmt := range stmts {
		job, err := b.makeJob(ctx, WriteKindInteractive, stmt.Query, stmt.Args)
		if err != nil {
			results[i] = err
			continue
		}
		if err := b.enqueue(job); err != nil {
			results[i] = err
			continue
		}
		subs = append(subs, submitted{idx: i, job: job})
	}
	for _, sub := range subs {
		results[sub.idx] = b.wait(ctx, sub.job)
	}
	return results
}

func (b *WriteBatcher) makeJob(ctx context.Context, kind WriteKind, query string, args []any) (writeBatchJob, error) {
	if b == nil {
		return writeBatchJob{}, ErrWriteBatcherClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if kind == "" {
		kind = WriteKindInteractive
	}
	return writeBatchJob{
		ctx:    ctx,
		kind:   kind,
		query:  query,
		args:   append([]any(nil), args...),
		result: make(chan error, 1),
	}, nil
}

func (b *WriteBatcher) enqueue(job writeBatchJob) error {
	if b == nil {
		return ErrWriteBatcherClosed
	}
	b.closeMu.RLock()
	if b.closed {
		b.closeMu.RUnlock()
		return ErrWriteBatcherClosed
	}
	defer b.closeMu.RUnlock()
	lane := b.lane(job.kind)
	select {
	case <-job.ctx.Done():
		return job.ctx.Err()
	case lane <- job:
		return nil
	}
}

func (b *WriteBatcher) lane(kind WriteKind) chan writeBatchJob {
	switch kind {
	case WriteKindBulk:
		return b.bulk
	case WriteKindBackground:
		return b.background
	default:
		return b.interactive
	}
}

func (b *WriteBatcher) wait(ctx context.Context, job writeBatchJob) error {
	select {
	case err := <-job.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting new writes and synchronously flushes queued jobs with
// a fresh bounded context. An in-flight flush is allowed to finish under its
// own timeout instead of being canceled: canceling it mid-transaction turns
// accepted writes into spurious SQLite interrupt errors.
func (b *WriteBatcher) Close() {
	if b == nil {
		return
	}
	b.closeMu.Lock()
	if b.closed {
		b.closeMu.Unlock()
		// Another caller is closing (or already closed); wait for the final
		// drain/flush so every Close caller returns only after it finishes.
		<-b.done
		return
	}
	b.closed = true
	b.closeMu.Unlock()
	close(b.stop)
	<-b.done
}

func (b *WriteBatcher) stats() (depth, capacity int, flushed, statements, failures, retries uint64) {
	if b == nil {
		return 0, 0, 0, 0, 0, 0
	}
	return len(b.interactive) + len(b.bulk) + len(b.background), b.queueCap,
		b.flushed.Load(), b.statements.Load(), b.failures.Load(), b.retries.Load()
}

func (b *WriteBatcher) run() {
	defer close(b.done)

	var (
		pending []writeBatchJob
		timer   *time.Timer
		timerC  <-chan time.Time
	)
	resetTimer := func() {
		if timer == nil {
			timer = time.NewTimer(b.flushInterval)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(b.flushInterval)
		}
		timerC = timer.C
	}
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerC = nil
	}
	flushPending := func(ctx context.Context) {
		if len(pending) == 0 {
			return
		}
		jobs := pending
		pending = nil
		stopTimer()
		results := b.flush(ctx, jobs)
		for i, job := range jobs {
			job.result <- results[i]
			close(job.result)
		}
	}
	addJob := func(job writeBatchJob, autoFlush bool) {
		// Drop jobs that were already canceled while waiting in the queue.
		if job.ctx.Err() != nil {
			job.result <- job.ctx.Err()
			close(job.result)
			return
		}
		pending = append(pending, job)
		if len(pending) == 1 {
			resetTimer()
		}
		if autoFlush && len(pending) >= b.maxBatchSize {
			flushPending(context.Background())
		}
	}
	drainLanes := func() {
		for {
			progressed := false
			select {
			case job := <-b.interactive:
				addJob(job, false)
				progressed = true
			default:
			}
			if !progressed {
				select {
				case job := <-b.bulk:
					addJob(job, false)
					progressed = true
				default:
				}
			}
			if !progressed {
				select {
				case job := <-b.background:
					addJob(job, false)
					progressed = true
				default:
				}
			}
			if !progressed {
				return
			}
		}
	}

	for {
		// Priority: drain the interactive lane before blocking on lower lanes.
		select {
		case job := <-b.interactive:
			addJob(job, true)
			continue
		default:
		}
		select {
		case <-b.stop:
			drainLanes()
			ctx, cancel := context.WithTimeout(context.Background(), batcherStopFlushWindow)
			flushPending(ctx)
			cancel()
			return
		case <-timerC:
			flushPending(context.Background())
		case job := <-b.interactive:
			addJob(job, true)
		case job := <-b.bulk:
			addJob(job, true)
		case job := <-b.background:
			addJob(job, true)
		}
	}
}

func (b *WriteBatcher) flush(parent context.Context, batch []writeBatchJob) []error {
	results := make([]error, len(batch))
	defer func() {
		if r := recover(); r != nil {
			err := fmt.Errorf("sqlite write batcher flush panic: %v", r)
			b.failures.Add(1)
			for i := range results {
				results[i] = err
			}
			log.Printf("[sqlitex][write-batcher] panic recovered: %v", r)
		}
	}()

	active := make([]int, 0, len(batch))
	for i, job := range batch {
		if err := job.ctx.Err(); err != nil {
			results[i] = err
			continue
		}
		active = append(active, i)
	}
	if len(active) == 0 {
		return results
	}

	start := time.Now()
	kind := batchKind(batch, active)
	b.statements.Add(uint64(len(active)))
	var lastErr error
	for attempt := 0; attempt <= maxBatchBusyRetries; attempt++ {
		if attempt > 0 {
			b.retries.Add(1)
			b.hooks.OnBusyRetry("batch", attempt, lastErr)
			delay := batchRetryBaseBackoff << (attempt - 1)
			if delay > batchRetryMaxBackoff {
				delay = batchRetryMaxBackoff
			}
			if err := sleepContext(parent, delay); err != nil {
				for _, i := range active {
					if results[i] == nil {
						results[i] = lastErr
					}
				}
				break
			}
			// Reset results from the failed busy attempt before retrying.
			for _, i := range active {
				if batch[i].ctx.Err() == nil {
					results[i] = nil
				} else {
					results[i] = batch[i].ctx.Err()
				}
			}
		}
		retryErr, done := b.flushAttempt(parent, batch, active, results)
		if done {
			lastErr = nil
			break
		}
		lastErr = retryErr
		if attempt == maxBatchBusyRetries {
			for _, i := range active {
				if results[i] == nil {
					results[i] = retryErr
				}
			}
		}
	}

	var firstErr error
	for _, i := range active {
		if results[i] != nil {
			firstErr = results[i]
			break
		}
	}
	if firstErr != nil {
		b.failures.Add(1)
	}
	b.flushed.Add(1)
	d := time.Since(start)
	b.hooks.OnFlush(kind, len(active), d, firstErr)
	b.hooks.OnWrite(kind, len(active), d, firstErr)
	return results
}

func batchKind(batch []writeBatchJob, active []int) WriteKind {
	best := WriteKindBackground
	for _, i := range active {
		switch batch[i].kind {
		case WriteKindInteractive:
			return WriteKindInteractive
		case WriteKindBulk:
			best = WriteKindBulk
		}
	}
	return best
}

// flushAttempt runs one transaction attempt. It returns (busyErr, false)
// when the attempt hit a busy/lock error and should be retried; done == true
// means results are final.
func (b *WriteBatcher) flushAttempt(parent context.Context, batch []writeBatchJob, active []int, results []error) (error, bool) {
	ctx, cancel := context.WithTimeout(parent, b.flushTimeout)
	defer cancel()

	tx, err := b.db.BeginTx(ctx, nil) // writer DSN carries _txlock=immediate
	if err != nil {
		if IsBusy(err) || ctx.Err() != nil {
			return err, false
		}
		for _, i := range active {
			results[i] = err
		}
		return nil, true
	}

	allOK := true
	var failErr error
	for _, i := range active {
		job := batch[i]
		if err := job.ctx.Err(); err != nil {
			results[i] = err
			continue
		}
		if _, err := tx.ExecContext(ctx, job.query, job.args...); err != nil {
			results[i] = err
			failErr = err
			allOK = false
			break
		}
	}

	if allOK {
		if err := tx.Commit(); err != nil {
			if IsBusy(err) || ctx.Err() != nil {
				return err, false
			}
			for _, i := range active {
				if results[i] == nil {
					results[i] = err
				}
			}
		}
		return nil, true
	}

	_ = tx.Rollback()
	if IsBusy(failErr) {
		return failErr, false
	}
	if !IsConstraint(failErr) {
		// Non-deterministic failure (timeout, database closed, I/O): do not
		// replay statements one by one against the same broken database.
		for _, i := range active {
			if results[i] == nil {
				results[i] = failErr
			}
		}
		return nil, true
	}
	// Constraint violation: isolate each job in its own autocommit write so
	// only the offending statement reports an error.
	for _, i := range active {
		if results[i] != nil {
			continue
		}
		job := batch[i]
		if err := job.ctx.Err(); err != nil {
			results[i] = err
			continue
		}
		if _, execErr := b.db.ExecContext(job.ctx, job.query, job.args...); execErr != nil {
			results[i] = execErr
		}
	}
	return nil, true
}
