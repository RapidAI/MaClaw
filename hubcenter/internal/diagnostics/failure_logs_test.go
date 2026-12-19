package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

type fakeFailureLogRepo struct {
	mu          sync.Mutex
	created     []*store.FailureEventLog
	batches     int
	failBatches int
}

func (f *fakeFailureLogRepo) Create(ctx context.Context, log *store.FailureEventLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, log)
	return nil
}

func (f *fakeFailureLogRepo) List(ctx context.Context, filter store.FailureEventLogFilter) ([]*store.FailureEventLog, int, error) {
	return nil, 0, nil
}

func (f *fakeFailureLogRepo) CreateBatch(ctx context.Context, logs []*store.FailureEventLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches++
	if f.failBatches > 0 {
		f.failBatches--
		return errors.New("db busy")
	}
	f.created = append(f.created, logs...)
	return nil
}

func (f *fakeFailureLogRepo) snapshot() ([]*store.FailureEventLog, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*store.FailureEventLog, len(f.created))
	copy(out, f.created)
	return out, f.batches
}

type createOnlyFailureLogRepo struct {
	mu      sync.Mutex
	created []*store.FailureEventLog
	failAt  int
	calls   int
}

func (f *createOnlyFailureLogRepo) Create(ctx context.Context, log *store.FailureEventLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failAt > 0 && f.calls == f.failAt {
		return errors.New("write failed")
	}
	f.created = append(f.created, log)
	return nil
}

func (f *createOnlyFailureLogRepo) List(ctx context.Context, filter store.FailureEventLogFilter) ([]*store.FailureEventLog, int, error) {
	return nil, 0, nil
}

func (f *createOnlyFailureLogRepo) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.created))
	for _, item := range f.created {
		out = append(out, item.ID)
	}
	return out
}

func TestFailureEventRecorderBatchesPendingEvents(t *testing.T) {
	repo := &fakeFailureLogRepo{}
	rec := NewFailureEventRecorder(repo)
	rec.window = time.Hour
	ctx := context.Background()
	const total = 40
	for i := 0; i < total; i++ {
		rec.Record(ctx, FailureEventInput{
			Category: "heartbeat", EventCode: "failed", Message: "m",
			EntityID: fmt.Sprintf("id-%d", i),
			Details:  map[string]any{"i": i},
		})
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	created, batches := repo.snapshot()
	if batches != 1 || len(created) != total {
		t.Fatalf("batches=%d created=%d, want 1 and %d", batches, len(created), total)
	}
	stats := rec.Stats()
	if stats["recorded"] != total || stats["flushed"] != total || stats["batches"] != 1 || stats["pending"] != 0 {
		t.Fatalf("stats = %v", stats)
	}
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFailureEventRecorderFlushesInChunks(t *testing.T) {
	repo := &fakeFailureLogRepo{}
	rec := NewFailureEventRecorder(repo)
	rec.window = time.Hour
	ctx := context.Background()
	defer func() { _ = rec.Close(ctx) }()
	const total = 300 // crosses failureEventBatchChunk
	for i := 0; i < total; i++ {
		rec.Record(ctx, FailureEventInput{Category: "heartbeat", EventCode: "failed", EntityID: fmt.Sprintf("id-%d", i)})
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	created, batches := repo.snapshot()
	if len(created) != total || batches != 2 {
		t.Fatalf("created=%d batches=%d, want %d and 2", len(created), batches, total)
	}
	seen := make(map[string]bool, total)
	for _, item := range created {
		if item.ID == "" || seen[item.ID] {
			t.Fatalf("duplicate or empty failure event id %q", item.ID)
		}
		seen[item.ID] = true
		if item.DetailsJSON != "{}" {
			t.Fatalf("DetailsJSON = %q, want {}", item.DetailsJSON)
		}
	}
}

func TestFailureEventRecorderTimerFlush(t *testing.T) {
	repo := &fakeFailureLogRepo{}
	rec := NewFailureEventRecorder(repo)
	rec.window = 10 * time.Millisecond
	ctx := context.Background()
	defer func() { _ = rec.Close(ctx) }()
	for i := 0; i < 3; i++ {
		rec.Record(ctx, FailureEventInput{Category: "heartbeat", EventCode: "failed", EntityID: fmt.Sprintf("id-%d", i)})
	}
	deadline := time.Now().Add(3 * time.Second)
	var created []*store.FailureEventLog
	for time.Now().Before(deadline) {
		created, _ = repo.snapshot()
		if len(created) >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(created) != 3 {
		t.Fatalf("timer flush wrote %d events, want 3", len(created))
	}
	if _, batches := repo.snapshot(); batches != 1 {
		t.Fatalf("batches = %d, want 1", batches)
	}
}

func TestFailureEventRecorderRetriesFailedBatch(t *testing.T) {
	repo := &fakeFailureLogRepo{failBatches: 1}
	rec := NewFailureEventRecorder(repo)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		rec.Record(ctx, FailureEventInput{Category: "registration", EventCode: "failed", EntityID: fmt.Sprintf("id-%d", i)})
	}
	if err := rec.Flush(ctx); err == nil {
		t.Fatal("first Flush = nil, want error")
	}
	if created, _ := repo.snapshot(); len(created) != 0 {
		t.Fatalf("failed batch wrote %d rows", len(created))
	}
	if stats := rec.Stats(); stats["failed_batches"] != 1 || stats["pending"] != 5 {
		t.Fatalf("stats after failure = %v", stats)
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatalf("retry Flush: %v", err)
	}
	created, batches := repo.snapshot()
	if len(created) != 5 || batches != 2 {
		t.Fatalf("created=%d batches=%d, want 5 and 2", len(created), batches)
	}
	if stats := rec.Stats(); stats["failed_batches"] != 1 || stats["flushed"] != 5 || stats["pending"] != 0 {
		t.Fatalf("stats after retry = %v", stats)
	}
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFailureEventRecorderFallsBackToPerRowCreate(t *testing.T) {
	repo := &createOnlyFailureLogRepo{failAt: 2}
	rec := NewFailureEventRecorder(repo)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		rec.Record(ctx, FailureEventInput{Category: "heartbeat", EventCode: "failed", EntityID: fmt.Sprintf("id-%d", i)})
	}
	if err := rec.Flush(ctx); err == nil {
		t.Fatal("first Flush = nil, want error from second row")
	}
	if ids := repo.ids(); len(ids) != 1 {
		t.Fatalf("after failure wrote %d rows, want 1", len(ids))
	}
	if stats := rec.Stats(); stats["pending"] != 3 {
		t.Fatalf("pending = %v, want 3", stats["pending"])
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatalf("retry Flush: %v", err)
	}
	ids := repo.ids()
	if len(ids) != 4 {
		t.Fatalf("wrote %d rows, want 4: %v", len(ids), ids)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate row id after fallback retry: %v", ids)
		}
		seen[id] = true
	}
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFailureEventRecorderRecordSyncAndClosedRecord(t *testing.T) {
	repo := &fakeFailureLogRepo{}
	rec := NewFailureEventRecorder(repo)
	ctx := context.Background()
	rec.RecordSync(ctx, FailureEventInput{Category: "user_referral", EventCode: "reward_failed"})
	created, batches := repo.snapshot()
	if len(created) != 1 || batches != 0 {
		t.Fatalf("RecordSync created=%d batches=%d, want 1 and 0", len(created), batches)
	}
	rec.Record(ctx, FailureEventInput{Category: "heartbeat", EventCode: "before_close"})
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	created, _ = repo.snapshot()
	if len(created) != 2 {
		t.Fatalf("Close wrote %d rows total, want 2", len(created))
	}
	// A record that arrives after Close falls back to a direct write.
	rec.Record(ctx, FailureEventInput{Category: "heartbeat", EventCode: "after_close"})
	created, _ = repo.snapshot()
	if len(created) != 3 {
		t.Fatalf("post-close Record wrote %d rows total, want 3", len(created))
	}
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
