package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestFailureEventLogRepoCreateBatchInsertsAtomically(t *testing.T) {
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "hubcenter-batch-test.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	st := NewStore(provider)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	batchRepo, ok := st.FailureLogs.(interface {
		CreateBatch(ctx context.Context, logs []*store.FailureEventLog) error
	})
	if !ok {
		t.Fatal("failure log repository does not implement CreateBatch")
	}
	if err := batchRepo.CreateBatch(ctx, nil); err != nil {
		t.Fatalf("empty CreateBatch: %v", err)
	}
	logs := []*store.FailureEventLog{
		{ID: "fl_batch_1", TenantID: "", Category: "heartbeat", EventCode: "E1", CreatedAt: now},
		{ID: "fl_batch_2", TenantID: "tenant_acme", Category: "heartbeat", EventCode: "E2", CreatedAt: now.Add(time.Second)},
		nil,
		{ID: "fl_batch_3", TenantID: "tenant_default", Category: "heartbeat", EventCode: "E3", CreatedAt: now.Add(2 * time.Second)},
	}
	if err := batchRepo.CreateBatch(ctx, logs); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	items, total, err := st.FailureLogs.List(ctx, store.FailureEventLogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 3 || len(items) != 3 {
		t.Fatalf("total=%d len=%d, want 3 rows", total, len(items))
	}
	if err := batchRepo.CreateBatch(ctx, []*store.FailureEventLog{
		{ID: "fl_batch_4", Category: "heartbeat", EventCode: "E4", CreatedAt: now},
		{ID: "fl_batch_1", Category: "heartbeat", EventCode: "DUP", CreatedAt: now},
	}); err == nil {
		t.Fatal("duplicate id batch succeeded, want error")
	}
	_, total, err = st.FailureLogs.List(ctx, store.FailureEventLogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("List after failed batch: %v", err)
	}
	if total != 3 {
		t.Fatalf("total=%d after rolled-back batch, want 3", total)
	}
}
