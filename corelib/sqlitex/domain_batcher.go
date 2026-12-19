package sqlitex

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrDomainBatcherResultMismatch is returned when a domain batch function
// reports success without returning one result per queued item.
var ErrDomainBatcherResultMismatch = errors.New("sqlitex: domain batch function returned mismatched results")

// DomainBatchFunc processes one flushed batch of domain items and returns
// one result per item, in the same order.
type DomainBatchFunc[T any, R any] func(ctx context.Context, items []T) ([]R, error)

type domainBatchJob[T any, R any] struct {
	item T
	done chan domainBatchResult[R]
}

type domainBatchResult[R any] struct {
	value R
	err   error
}

// DomainBatcher coalesces concurrent domain-level writes into one batched
// call when a flush window closes or the batch fills up. It carries the
// same durability contract as WriteBatcher: every caller waits for its own
// result, a flush has a bounded timeout, fn panics are isolated so the
// worker keeps running, and queue-full callers run synchronously under the
// same write mutex so two flushes can never overlap.
//
// It is the shared engine behind domain batchers (such as hubcenter's
// BillingWriteBatcher), which stay thin adapters over this type.
type DomainBatcher[T any, R any] struct {
	fn           DomainBatchFunc[T, R]
	queue        chan *domainBatchJob[T, R]
	maxBatch     int
	flushWindow  time.Duration
	flushTimeout time.Duration
	startOnce    sync.Once
	writeMu      sync.Mutex
}

// NewDomainBatcher creates a batcher using sensible defaults for
// non-positive arguments. SetMaxBatch / SetFlushWindow / SetFlushTimeout
// configure it before the first Submit.
func NewDomainBatcher[T any, R any](fn DomainBatchFunc[T, R], maxBatch int, flushWindow time.Duration, queueSize int) *DomainBatcher[T, R] {
	if maxBatch <= 0 {
		maxBatch = 64
	}
	if flushWindow <= 0 {
		flushWindow = 3 * time.Millisecond
	}
	if queueSize <= 0 {
		queueSize = 4096
	}
	return &DomainBatcher[T, R]{
		fn:           fn,
		queue:        make(chan *domainBatchJob[T, R], queueSize),
		maxBatch:     maxBatch,
		flushWindow:  flushWindow,
		flushTimeout: defaultFlushTimeout,
	}
}

// SetMaxBatch configures the largest batch collected before an early flush.
func (b *DomainBatcher[T, R]) SetMaxBatch(n int) {
	if b != nil && n > 0 {
		b.maxBatch = n
	}
}

// SetFlushWindow configures how long the first queued item waits for peers.
func (b *DomainBatcher[T, R]) SetFlushWindow(d time.Duration) {
	if b != nil && d > 0 {
		b.flushWindow = d
	}
}

// SetFlushTimeout configures the bounded context passed to one flush.
func (b *DomainBatcher[T, R]) SetFlushTimeout(d time.Duration) {
	if b != nil && d > 0 {
		b.flushTimeout = d
	}
}

// Submit enqueues one item and waits for its own result. When the queue is
// full the item is flushed synchronously instead of blocking the caller on
// queue space.
func (b *DomainBatcher[T, R]) Submit(item T) (R, error) {
	var zero R
	if b == nil {
		return zero, errors.New("sqlitex: domain batcher is nil")
	}
	b.startOnce.Do(func() {
		go b.run()
	})
	job := &domainBatchJob[T, R]{item: item, done: make(chan domainBatchResult[R], 1)}
	select {
	case b.queue <- job:
		res := <-job.done
		return res.value, res.err
	default:
		b.flush([]*domainBatchJob[T, R]{job})
		res := <-job.done
		return res.value, res.err
	}
}

func (b *DomainBatcher[T, R]) run() {
	batch := make([]*domainBatchJob[T, R], 0, b.maxBatch)
	for first := range b.queue {
		batch = append(batch[:0], first)
		timer := time.NewTimer(b.flushWindow)
	collect:
		for len(batch) < b.maxBatch {
			select {
			case job, ok := <-b.queue:
				if !ok {
					timer.Stop()
					b.flush(batch)
					return
				}
				batch = append(batch, job)
			case <-timer.C:
				break collect
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		b.flush(batch)
	}
}

func (b *DomainBatcher[T, R]) flush(batch []*domainBatchJob[T, R]) {
	items := make([]T, len(batch))
	for i, job := range batch {
		if job != nil {
			items[i] = job.item
		}
	}
	var (
		results []R
		err     error
	)
	if b.fn == nil {
		err = errors.New("sqlitex: domain batch function is not configured")
	} else {
		b.writeMu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), b.flushTimeout)
		results, err = callDomainBatchSafely(ctx, b.fn, items)
		cancel()
		b.writeMu.Unlock()
		if err == nil && len(results) != len(items) {
			err = ErrDomainBatcherResultMismatch
		}
	}
	for i, job := range batch {
		if job == nil {
			continue
		}
		result := domainBatchResult[R]{err: err}
		if err == nil && i < len(results) {
			result.value = results[i]
		}
		job.done <- result
	}
}

// callDomainBatchSafely isolates the batch function so one panic cannot
// kill the worker goroutine and strand every caller waiting on a result.
func callDomainBatchSafely[T any, R any](ctx context.Context, fn DomainBatchFunc[T, R], items []T) (results []R, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			results = nil
			err = fmt.Errorf("sqlitex: domain batch function panicked: %v", recovered)
		}
	}()
	return fn(ctx, items)
}
