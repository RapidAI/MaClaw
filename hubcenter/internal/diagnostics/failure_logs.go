package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/lograte"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

const (
	// failureEventBatchWindow is how long a recorded event waits for company
	// before its batch is written. A lone failure stays visible within a
	// fraction of a second; a burst during an outage folds into one write.
	failureEventBatchWindow = 250 * time.Millisecond
	// failureEventRetryDelay spaces out a retry after a failed batch write
	// (for example a busy or briefly closed database).
	failureEventRetryDelay = 2 * time.Second
	// failureEventFlushTimeout bounds one flush when the caller has no deadline.
	failureEventFlushTimeout = 10 * time.Second
	// failureEventBatchChunk is the maximum number of rows per transaction.
	failureEventBatchChunk = 256
	// failureEventMaxPending bounds the in-memory queue. Events beyond the cap
	// are dropped and counted so a stalled database cannot grow memory forever.
	failureEventMaxPending = 4096
)

// FailureEventBatchCreator is the optional repository capability used to write
// a batch of failure events in one transaction. Repositories without it keep
// the per-row Create fallback.
type FailureEventBatchCreator interface {
	CreateBatch(ctx context.Context, logs []*store.FailureEventLog) error
}

// FailureEventRecorder buffers operational failure events and writes them in
// batches. Record never waits on SQLite: events are flushed by a short timer,
// by Flush, or by Close during graceful shutdown.
type FailureEventRecorder struct {
	repo store.FailureEventLogRepository

	mu      sync.Mutex
	pending []*store.FailureEventLog
	timer   *time.Timer
	closed  bool

	// flushMu serializes writes so a timer flush and an explicit Flush/Close
	// can never pick up the same event twice.
	flushMu sync.Mutex

	logLim *lograte.Limiter

	// window overrides failureEventBatchWindow in tests; zero uses the default.
	window time.Duration

	recorded      atomic.Uint64
	batches       atomic.Uint64
	flushed       atomic.Uint64
	failedBatches atomic.Uint64
	dropped       atomic.Uint64
}

var lastFailureEventID atomic.Int64

type FailureEventInput struct {
	TenantID  string
	Category  string
	EventCode string
	Message   string
	EntityID  string
	Email     string
	ClientIP  string
	Details   map[string]any
}

func NewFailureEventRecorder(repo store.FailureEventLogRepository) *FailureEventRecorder {
	return &FailureEventRecorder{repo: repo, logLim: lograte.NewLimiter(), window: failureEventBatchWindow}
}

func (r *FailureEventRecorder) batchWindow() time.Duration {
	if r.window > 0 {
		return r.window
	}
	return failureEventBatchWindow
}

// nextFailureEventID returns a strictly increasing id so events recorded in
// the same clock tick never collide inside a batch transaction.
func nextFailureEventID() int64 {
	now := time.Now().UnixNano()
	for {
		prev := lastFailureEventID.Load()
		next := now
		if next <= prev {
			next = prev + 1
		}
		if lastFailureEventID.CompareAndSwap(prev, next) {
			return next
		}
	}
}

func buildFailureEventLog(input FailureEventInput) *store.FailureEventLog {
	detailsJSON := "{}"
	if len(input.Details) > 0 {
		if data, err := json.Marshal(input.Details); err == nil {
			detailsJSON = string(data)
		}
	}
	return &store.FailureEventLog{
		ID:          fmt.Sprintf("fl_%d", nextFailureEventID()),
		TenantID:    strings.TrimSpace(input.TenantID),
		Category:    strings.TrimSpace(input.Category),
		EventCode:   strings.TrimSpace(input.EventCode),
		Message:     strings.TrimSpace(input.Message),
		EntityID:    strings.TrimSpace(input.EntityID),
		Email:       strings.TrimSpace(strings.ToLower(input.Email)),
		ClientIP:    strings.TrimSpace(input.ClientIP),
		DetailsJSON: detailsJSON,
		CreatedAt:   time.Now().UTC(),
	}
}

// Record buffers one diagnostic failure event. The caller never waits on
// SQLite; the batch timer (or Flush/Close) writes it shortly afterwards.
func (r *FailureEventRecorder) Record(ctx context.Context, input FailureEventInput) {
	if r == nil || r.repo == nil {
		return
	}
	entry := buildFailureEventLog(input)
	r.recorded.Add(1)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = r.repo.Create(ctx, entry)
		return
	}
	if len(r.pending) >= failureEventMaxPending {
		r.mu.Unlock()
		r.dropped.Add(1)
		if r.logLim.Allow("failure-event-overflow", time.Minute) {
			log.Printf("[diagnostics] failure event buffer full (%d pending); dropping new events", failureEventMaxPending)
		}
		return
	}
	r.pending = append(r.pending, entry)
	if r.timer == nil {
		r.timer = time.AfterFunc(r.batchWindow(), r.onFlushTimer)
	}
	r.mu.Unlock()
}

// RecordSync writes one diagnostic failure event immediately. Use it for
// one-off recorders built per call (for example a referral compensation
// failure) that are never flushed.
func (r *FailureEventRecorder) RecordSync(ctx context.Context, input FailureEventInput) {
	if r == nil || r.repo == nil {
		return
	}
	r.recorded.Add(1)
	_ = r.repo.Create(ctx, buildFailureEventLog(input))
}

func (r *FailureEventRecorder) onFlushTimer() {
	r.mu.Lock()
	r.timer = nil
	r.mu.Unlock()
	_ = r.Flush(context.Background())
	r.mu.Lock()
	if !r.closed && len(r.pending) > 0 && r.timer == nil {
		r.timer = time.AfterFunc(r.batchWindow(), r.onFlushTimer)
	}
	r.mu.Unlock()
}

// Flush writes every pending event in transactional batches. A failed batch is
// kept for a later retry; the returned error is the first failure observed.
// Flush is serialized with the timer flush and with Close.
func (r *FailureEventRecorder) Flush(ctx context.Context) error {
	if r == nil || r.repo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, failureEventFlushTimeout)
		defer cancel()
	}
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	var firstErr error
	for {
		if err := ctx.Err(); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return firstErr
		}
		batch := r.takePending(failureEventBatchChunk)
		if len(batch) == 0 {
			return firstErr
		}
		remainder, err := r.writeBatch(ctx, batch)
		if err != nil {
			r.failedBatches.Add(1)
			r.requeueFailed(remainder)
			if r.logLim.Allow("failure-event-flush", 30*time.Second) {
				log.Printf("[diagnostics] write %d failure events failed: %v (will retry)", len(batch), err)
			}
			if firstErr == nil {
				firstErr = err
			}
			return firstErr
		}
		r.batches.Add(1)
		r.flushed.Add(uint64(len(batch)))
	}
}

func (r *FailureEventRecorder) writeBatch(ctx context.Context, batch []*store.FailureEventLog) ([]*store.FailureEventLog, error) {
	if creator, ok := r.repo.(FailureEventBatchCreator); ok {
		if err := creator.CreateBatch(ctx, batch); err != nil {
			return batch, err
		}
		return nil, nil
	}
	for i, entry := range batch {
		if err := r.repo.Create(ctx, entry); err != nil {
			return batch[i:], err
		}
	}
	return nil, nil
}

func (r *FailureEventRecorder) takePending(limit int) []*store.FailureEventLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	n := len(r.pending)
	if limit > 0 && n > limit {
		n = limit
	}
	batch := make([]*store.FailureEventLog, n)
	copy(batch, r.pending[:n])
	if n == len(r.pending) {
		r.pending = nil
	} else {
		r.pending = append([]*store.FailureEventLog(nil), r.pending[n:]...)
	}
	return batch
}

func (r *FailureEventRecorder) requeueFailed(remainder []*store.FailureEventLog) {
	if len(remainder) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	combined := make([]*store.FailureEventLog, 0, len(remainder)+len(r.pending))
	combined = append(combined, remainder...)
	combined = append(combined, r.pending...)
	if len(combined) > failureEventMaxPending {
		drop := len(combined) - failureEventMaxPending
		r.dropped.Add(uint64(drop))
		combined = combined[drop:]
	}
	r.pending = combined
	if !r.closed && r.timer == nil {
		r.timer = time.AfterFunc(failureEventRetryDelay, r.onFlushTimer)
	}
}

// Close stops the batch timer, flushes pending events and makes later Record
// calls write synchronously.
func (r *FailureEventRecorder) Close(ctx context.Context) error {
	if r == nil || r.repo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()
	closeCtx, cancel := context.WithTimeout(ctx, failureEventFlushTimeout)
	defer cancel()
	return r.Flush(closeCtx)
}

// Stats reports recorder counters and the current queue depth.
func (r *FailureEventRecorder) Stats() map[string]uint64 {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	pending := uint64(len(r.pending))
	r.mu.Unlock()
	return map[string]uint64{
		"recorded":       r.recorded.Load(),
		"pending":        pending,
		"batches":        r.batches.Load(),
		"flushed":        r.flushed.Load(),
		"failed_batches": r.failedBatches.Load(),
		"dropped":        r.dropped.Load(),
	}
}
