package llmservice

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type recordingBatchWriter struct {
	mu       sync.Mutex
	batches  [][2]int // usage count, attempt count
	attempts int
}

func (w *recordingBatchWriter) WriteBillingBatch(_ context.Context, usages []*TenantUsageRecord, attempts []ProxyBillingAttempt) ([]bool, error) {
	w.mu.Lock()
	w.batches = append(w.batches, [2]int{len(usages), len(attempts)})
	offset := w.attempts
	w.attempts += len(attempts)
	w.mu.Unlock()
	inserted := make([]bool, len(attempts))
	for i := range inserted {
		inserted[i] = (offset+i)%2 == 0
	}
	return inserted, nil
}

func TestBillingWriteBatcherCoalescesConcurrentWrites(t *testing.T) {
	writer := &recordingBatchWriter{}
	batcher := NewBillingWriteBatcher(writer)
	batcher.flushWindow = 100 * time.Millisecond

	const usageCount = 8
	const attemptCount = 6
	var wg sync.WaitGroup
	errs := make(chan error, usageCount+attemptCount)
	for i := 0; i < usageCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- batcher.writeUsage(&TenantUsageRecord{HubID: "h", TenantID: "t"})
		}()
	}
	for i := 0; i < attemptCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h", TenantID: "t"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if len(writer.batches) >= usageCount+attemptCount {
		t.Fatalf("batches = %v, expected coalescing", writer.batches)
	}
	totalUsage, totalAttempts, combined := 0, 0, 0
	for _, b := range writer.batches {
		totalUsage += b[0]
		totalAttempts += b[1]
		if b[0] > 0 && b[1] > 0 {
			combined++
		}
	}
	if totalUsage != usageCount || totalAttempts != attemptCount {
		t.Fatalf("wrote usage=%d attempts=%d, want %d/%d", totalUsage, totalAttempts, usageCount, attemptCount)
	}
	if combined == 0 {
		t.Fatalf("expected at least one combined usage+attempt batch, got %v", writer.batches)
	}
}

type panicBatchWriter struct {
	calls sync.Mutex
	n     int
}

func (w *panicBatchWriter) WriteBillingBatch(_ context.Context, _ []*TenantUsageRecord, _ []ProxyBillingAttempt) ([]bool, error) {
	w.calls.Lock()
	w.n++
	w.calls.Unlock()
	panic("boom")
}

type mismatchedBatchWriter struct{}

func (mismatchedBatchWriter) WriteBillingBatch(_ context.Context, _ []*TenantUsageRecord, attempts []ProxyBillingAttempt) ([]bool, error) {
	return nil, nil
}

func TestBillingWriteBatcherNilWriterFailsClosed(t *testing.T) {
	batcher := NewBillingWriteBatcher(nil)
	if err := batcher.writeUsage(&TenantUsageRecord{HubID: "h"}); !errors.Is(err, errBillingBatchWriterMissing) {
		t.Fatalf("nil writer writeUsage err = %v, want %v", err, errBillingBatchWriterMissing)
	}
	if inserted, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h"}); inserted || !errors.Is(err, errBillingBatchWriterMissing) {
		t.Fatalf("nil writer writeAttempt = %v, %v, want false/%v", inserted, err, errBillingBatchWriterMissing)
	}
	var nilBatcher *BillingWriteBatcher
	if err := nilBatcher.writeUsage(&TenantUsageRecord{HubID: "h"}); !errors.Is(err, errBillingBatchWriterMissing) {
		t.Fatalf("nil batcher err = %v, want %v", err, errBillingBatchWriterMissing)
	}
}

func TestBillingWriteBatcherReportsResultMismatch(t *testing.T) {
	batcher := NewBillingWriteBatcher(mismatchedBatchWriter{})
	if _, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h"}); !errors.Is(err, errBillingBatchResultMismatch) {
		t.Fatalf("mismatch err = %v, want %v", err, errBillingBatchResultMismatch)
	}
}

func TestBillingWriteBatcherSurvivesWriterPanic(t *testing.T) {
	writer := &panicBatchWriter{}
	batcher := NewBillingWriteBatcher(writer)
	batcher.maxBatch = 1
	for i := 0; i < 3; i++ {
		if _, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h"}); !errors.Is(err, errBillingBatchWriterPanicked) {
			t.Fatalf("call #%d err = %v, want %v", i, err, errBillingBatchWriterPanicked)
		}
	}
	if err := batcher.writeUsage(&TenantUsageRecord{HubID: "h"}); !errors.Is(err, errBillingBatchWriterPanicked) {
		t.Fatalf("usage err = %v, want %v", err, errBillingBatchWriterPanicked)
	}
	writer.calls.Lock()
	defer writer.calls.Unlock()
	if writer.n != 4 {
		t.Fatalf("writer calls = %d, want 4 (worker must keep running after panic)", writer.n)
	}
}

type overlapTrackingBatchWriter struct {
	mu        sync.Mutex
	active    int
	maxActive int
}

func (w *overlapTrackingBatchWriter) WriteBillingBatch(_ context.Context, _ []*TenantUsageRecord, attempts []ProxyBillingAttempt) ([]bool, error) {
	w.mu.Lock()
	w.active++
	if w.active > w.maxActive {
		w.maxActive = w.active
	}
	w.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	w.mu.Lock()
	w.active--
	w.mu.Unlock()
	return make([]bool, len(attempts)), nil
}

func TestBillingWriteBatcherSerializesConcurrentFlushes(t *testing.T) {
	writer := &overlapTrackingBatchWriter{}
	batcher := NewBillingWriteBatcher(writer)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			job := &billingWriteJob{attempt: &ProxyBillingAttempt{HubID: "h", TenantID: "t"}, done: make(chan billingWriteResult, 1)}
			batcher.flush([]*billingWriteJob{job})
			if result := <-job.done; result.err != nil {
				t.Errorf("flush error: %v", result.err)
			}
		}()
	}
	wg.Wait()
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.maxActive != 1 {
		t.Fatalf("concurrent writer calls = %d, want serialized (1)", writer.maxActive)
	}
}

func TestBillingWriteBatcherPropagatesInsertedFlags(t *testing.T) {
	writer := &recordingBatchWriter{}
	batcher := NewBillingWriteBatcher(writer)
	batcher.maxBatch = 1
	first, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h", TenantID: "t"})
	if err != nil || !first {
		t.Fatalf("first inserted = %v err=%v, want true", first, err)
	}
	second, err := batcher.writeAttempt(ProxyBillingAttempt{HubID: "h", TenantID: "t"})
	if err != nil || second {
		t.Fatalf("second inserted = %v err=%v, want false", second, err)
	}
}
