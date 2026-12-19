package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestHASyncOpRepoRemoteBookkeepingBatch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-batch-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	versionsRepo := &haEntityVersionRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	now := time.Now().UTC()
	op1 := &store.HASyncOp{OpID: "op-rb-1", SourceNodeID: "hc-2", EntityType: "blocked_email", EntityID: "a@example.com", OpType: "upsert", EntityVersion: 1, OccurredAt: now, PayloadJSON: `{"email":"a@example.com"}`, PayloadHash: "hash-1"}
	op2 := &store.HASyncOp{OpID: "op-rb-2", SourceNodeID: "hc-2", EntityType: "blocked_email", EntityID: "b@example.com", OpType: "upsert", EntityVersion: 3, OccurredAt: now, PayloadJSON: `{"email":"b@example.com"}`, PayloadHash: "hash-2"}
	versions := []*store.HAEntityVersion{
		{EntityType: op1.EntityType, EntityID: op1.EntityID, Version: 1, UpdatedAt: now, UpdatedByNodeID: "hc-2"},
		{EntityType: op2.EntityType, EntityID: op2.EntityID, Version: 3, UpdatedAt: now, UpdatedByNodeID: "hc-2"},
	}
	applied := []*store.HAAppliedOp{
		{OpID: op1.OpID, SourceNodeID: "hc-2", EntityType: op1.EntityType, EntityID: op1.EntityID, AppliedAt: now},
		{OpID: op2.OpID, SourceNodeID: "hc-2", EntityType: op2.EntityType, EntityID: op2.EntityID, AppliedAt: now},
	}
	if err := repo.RecordRemoteBookkeeping(ctx, []*store.HASyncOp{op1, op2}, versions, applied); err != nil {
		t.Fatalf("RecordRemoteBookkeeping() error = %v", err)
	}
	// Re-recording must be idempotent (INSERT OR IGNORE / DO NOTHING).
	if err := repo.RecordRemoteBookkeeping(ctx, []*store.HASyncOp{op1, op2}, versions, applied); err != nil {
		t.Fatalf("RecordRemoteBookkeeping() second error = %v", err)
	}
	appliedSet, err := repo.AppliedOpIDs(ctx, []string{op1.OpID, op2.OpID, "op-missing"})
	if err != nil {
		t.Fatalf("AppliedOpIDs() error = %v", err)
	}
	if !appliedSet[op1.OpID] || !appliedSet[op2.OpID] || appliedSet["op-missing"] {
		t.Fatalf("AppliedOpIDs() = %+v", appliedSet)
	}
	loaded, err := repo.EntityVersions(ctx, []store.HAEntityKey{
		{EntityType: op1.EntityType, EntityID: op1.EntityID},
		{EntityType: op2.EntityType, EntityID: op2.EntityID},
		{EntityType: "news_article", EntityID: "missing"},
	})
	if err != nil {
		t.Fatalf("EntityVersions() error = %v", err)
	}
	if len(loaded) != 2 {
		t.Fatalf("EntityVersions() len = %d, want 2", len(loaded))
	}
	key2 := store.HAEntityKey{EntityType: op2.EntityType, EntityID: op2.EntityID}
	if got := loaded[key2]; got == nil || got.Version != 3 {
		t.Fatalf("loaded version for b = %+v, want 3", got)
	}
	ops, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(ops) != 2 {
		t.Fatalf("op log rows = %d, want 2", len(ops))
	}
	gotVersion, err := versionsRepo.Get(ctx, op1.EntityType, op1.EntityID)
	if err != nil {
		t.Fatalf("version Get() error = %v", err)
	}
	if gotVersion == nil || gotVersion.Version != 1 {
		t.Fatalf("version for a = %+v, want 1", gotVersion)
	}
}
