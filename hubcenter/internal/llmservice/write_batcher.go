package llmservice

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	errBillingBatchWriterMissing  = errors.New("llmservice: billing batch writer is not configured")
	errBillingBatchResultMismatch = errors.New("llmservice: billing batch writer returned mismatched results")
	errBillingBatchWriterPanicked = errors.New("llmservice: billing batch writer panicked")
)

// BillingBatchWriter writes one flushed batch of usage records and billing
// attempts in one transaction when the repository supports it.
type BillingBatchWriter interface {
	WriteBillingBatch(ctx context.Context, usages []*TenantUsageRecord, attempts []ProxyBillingAttempt) ([]bool, error)
}

const (
	billingWriteBatchMax     = 64
	billingWriteQueueSize    = 4096
	billingWriteFlushWindow  = 3 * time.Millisecond
	billingWriteFlushTimeout = 15 * time.Second
)

type billingWriteJob struct {
	usage   *TenantUsageRecord
	attempt *ProxyBillingAttempt
	done    chan billingWriteResult
}

type billingWriteResult struct {
	err      error
	inserted bool
}

// BillingWriteBatcher coalesces the usage row and billing-attempt row written
// at the end of each proxied request into one transaction per flush. Callers
// still wait for their own future before returning, so the stream trailer is
// never written ahead of the durable attempt (the recovery contract) and a
// synchronous failure still surfaces to the caller.
type BillingWriteBatcher struct {
	writer      BillingBatchWriter
	queue       chan *billingWriteJob
	maxBatch    int
	flushWindow time.Duration
	startOnce   sync.Once
	// writeMu serializes the writer across the worker goroutine and the
	// queue-full synchronous fallback, so a burst can never run two SQLite
	// write transactions against the same pool at once.
	writeMu sync.Mutex
}

// NewBillingWriteBatcher returns a batcher backed by writer. A nil writer
// yields a batcher whose submits fail closed with an error rather than
// pretending the row was persisted.
func NewBillingWriteBatcher(writer BillingBatchWriter) *BillingWriteBatcher {
	return &BillingWriteBatcher{
		writer:      writer,
		queue:       make(chan *billingWriteJob, billingWriteQueueSize),
		maxBatch:    billingWriteBatchMax,
		flushWindow: billingWriteFlushWindow,
	}
}

func (b *BillingWriteBatcher) start() {
	b.startOnce.Do(func() {
		go b.run()
	})
}

func (b *BillingWriteBatcher) run() {
	batch := make([]*billingWriteJob, 0, b.maxBatch)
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

func (b *BillingWriteBatcher) flush(batch []*billingWriteJob) {
	usages := make([]*TenantUsageRecord, 0, len(batch))
	attempts := make([]ProxyBillingAttempt, 0, len(batch))
	for _, job := range batch {
		if job == nil {
			continue
		}
		if job.usage != nil {
			usages = append(usages, job.usage)
		}
		if job.attempt != nil {
			attempts = append(attempts, *job.attempt)
		}
	}
	var (
		inserted []bool
		err      error
	)
	if b.writer == nil {
		err = errBillingBatchWriterMissing
	} else {
		b.writeMu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), billingWriteFlushTimeout)
		inserted, err = b.writeBatchSafely(ctx, usages, attempts)
		cancel()
		b.writeMu.Unlock()
		if err == nil && len(inserted) != len(attempts) {
			err = errBillingBatchResultMismatch
		}
	}
	attemptIndex := 0
	for _, job := range batch {
		if job == nil {
			continue
		}
		result := billingWriteResult{err: err}
		if job.attempt != nil && err == nil && attemptIndex < len(inserted) {
			result.inserted = inserted[attemptIndex]
			attemptIndex++
		}
		job.done <- result
	}
}

// writeBatchSafely isolates the batch writer so a panic cannot kill the
// batcher worker and strand every caller waiting on a future.
func (b *BillingWriteBatcher) writeBatchSafely(ctx context.Context, usages []*TenantUsageRecord, attempts []ProxyBillingAttempt) (inserted []bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			inserted = nil
			err = fmt.Errorf("%w: %v", errBillingBatchWriterPanicked, recovered)
		}
	}()
	return b.writer.WriteBillingBatch(ctx, usages, attempts)
}

// submit enqueues one job and waits for its write result. When the queue is
// full the job runs synchronously in its own batch instead of blocking the
// request goroutine on queue space.
func (b *BillingWriteBatcher) submit(job *billingWriteJob) billingWriteResult {
	if b == nil {
		return billingWriteResult{err: errBillingBatchWriterMissing}
	}
	b.start()
	select {
	case b.queue <- job:
		return <-job.done
	default:
		batch := []*billingWriteJob{job}
		b.flush(batch)
		return <-job.done
	}
}

func (b *BillingWriteBatcher) writeUsage(record *TenantUsageRecord) error {
	job := &billingWriteJob{usage: record, done: make(chan billingWriteResult, 1)}
	return b.submit(job).err
}

func (b *BillingWriteBatcher) writeAttempt(attempt ProxyBillingAttempt) (bool, error) {
	copied := attempt
	job := &billingWriteJob{attempt: &copied, done: make(chan billingWriteResult, 1)}
	result := b.submit(job)
	return result.inserted, result.err
}
