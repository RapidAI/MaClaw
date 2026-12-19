package llmservice

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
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
	billingWriteBatchMax    = 64
	billingWriteQueueSize   = 4096
	billingWriteFlushWindow = 3 * time.Millisecond
)

// billingBatchItem is one queued row (usage or attempt) in a billing flush.
type billingBatchItem struct {
	usage   *TenantUsageRecord
	attempt *ProxyBillingAttempt
}

// billingBatchResult carries the per-item result; only attempt items use
// inserted (whether the deduplicated attempt row was newly inserted).
type billingBatchResult struct {
	inserted bool
}

// BillingWriteBatcher coalesces the usage row and billing-attempt row written
// at the end of each proxied request into one transaction per flush. Callers
// still wait for their own future before returning, so the stream trailer is
// never written ahead of the durable attempt (the recovery contract) and a
// synchronous failure still surfaces to the caller.
//
// It is a thin adapter over sqlitex.DomainBatcher, which owns the queue,
// flush window, per-caller acknowledgement, bounded flush timeout, panic
// isolation and serialization of concurrent flushes. The money-path writer
// call itself is unchanged: one WriteBillingBatch transaction per flush.
type BillingWriteBatcher struct {
	writer BillingBatchWriter
	core   *sqlitex.DomainBatcher[billingBatchItem, billingBatchResult]
}

// NewBillingWriteBatcher returns a batcher backed by writer. A nil writer
// yields a batcher whose submits fail closed with an error rather than
// pretending the row was persisted.
func NewBillingWriteBatcher(writer BillingBatchWriter) *BillingWriteBatcher {
	batcher := &BillingWriteBatcher{writer: writer}
	batcher.core = sqlitex.NewDomainBatcher(batcher.runBatch, billingWriteBatchMax, billingWriteFlushWindow, billingWriteQueueSize)
	return batcher
}

// runBatch is the DomainBatcher callback: it maps the coalesced items onto
// the unchanged BillingBatchWriter contract and fans the returned inserted
// flags back to the attempt items that produced them.
func (b *BillingWriteBatcher) runBatch(ctx context.Context, items []billingBatchItem) (results []billingBatchResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			results = nil
			err = fmt.Errorf("%w: %v", errBillingBatchWriterPanicked, recovered)
		}
	}()
	if b == nil || b.writer == nil {
		return nil, errBillingBatchWriterMissing
	}
	usages := make([]*TenantUsageRecord, 0, len(items))
	attempts := make([]ProxyBillingAttempt, 0, len(items))
	attemptPositions := make([]int, 0, len(items))
	for i, item := range items {
		if item.usage != nil {
			usages = append(usages, item.usage)
		}
		if item.attempt != nil {
			attempts = append(attempts, *item.attempt)
			attemptPositions = append(attemptPositions, i)
		}
	}
	inserted, err := b.writer.WriteBillingBatch(ctx, usages, attempts)
	if err != nil {
		return nil, err
	}
	if len(inserted) != len(attempts) {
		return nil, errBillingBatchResultMismatch
	}
	results = make([]billingBatchResult, len(items))
	for k, pos := range attemptPositions {
		results[pos].inserted = inserted[k]
	}
	return results, nil
}

func (b *BillingWriteBatcher) writeUsage(record *TenantUsageRecord) error {
	if b == nil || b.core == nil {
		return errBillingBatchWriterMissing
	}
	_, err := b.core.Submit(billingBatchItem{usage: record})
	return err
}

func (b *BillingWriteBatcher) writeAttempt(attempt ProxyBillingAttempt) (bool, error) {
	if b == nil || b.core == nil {
		return false, errBillingBatchWriterMissing
	}
	copied := attempt
	result, err := b.core.Submit(billingBatchItem{attempt: &copied})
	return result.inserted, err
}
