package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestHASyncOpRepoListAfterSeqWithoutLimitReturnsAllRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-repo-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read, batch: newWriteBatcher(provider.Write, Config{BatchFlushMS: 1, BatchMaxSize: 1})}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		err := repo.Append(ctx, &store.HASyncOp{
			OpID:          "op-test-" + string(rune('a'+i)),
			SourceNodeID:  "hc-1",
			EntityType:    "news_article",
			EntityID:      "news-1",
			OpType:        "upsert",
			EntityVersion: int64(i + 1),
			OccurredAt:    time.Now().UTC().Add(time.Duration(i) * time.Second),
			PayloadJSON:   "{}",
			PayloadHash:   "hash",
		})
		if err != nil {
			t.Fatalf("Append() error = %v", err)
		}
	}
	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("len(ListAfterSeq(...,0)) = %d, want 3", len(items))
	}
}

func TestHASyncOpRepoHasEntityTypeOps(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-repo-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read, batch: newWriteBatcher(provider.Write, Config{BatchFlushMS: 1, BatchMaxSize: 1})}
	ctx := context.Background()
	if err := repo.Append(ctx, &store.HASyncOp{
		OpID:          "op-test",
		SourceNodeID:  "hc-1",
		EntityType:    "skillmarket_snapshot",
		EntityID:      "skillmarket",
		OpType:        "upsert",
		EntityVersion: 1,
		OccurredAt:    time.Now().UTC(),
		PayloadJSON:   "{}",
		PayloadHash:   "hash",
	}); err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	ok, err := repo.HasEntityTypeOps(ctx, []string{"missing", "skillmarket_snapshot"})
	if err != nil {
		t.Fatalf("HasEntityTypeOps() error = %v", err)
	}
	if !ok {
		t.Fatal("HasEntityTypeOps() = false, want true")
	}
	ok, err = repo.HasEntityTypeOps(ctx, []string{"missing"})
	if err != nil {
		t.Fatalf("HasEntityTypeOps() error = %v", err)
	}
	if ok {
		t.Fatal("HasEntityTypeOps() = true, want false")
	}
}

func TestHASyncOpRepoAppendRemoteIfMissingRecordsOnce(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-repo-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read, batch: newWriteBatcher(provider.Write, Config{BatchFlushMS: 1, BatchMaxSize: 1})}
	ctx := context.Background()
	op := &store.HASyncOp{
		Seq:           99,
		OpID:          "op-remote",
		SourceNodeID:  "hc-2",
		EntityType:    "news_article",
		EntityID:      "news-1",
		OpType:        "upsert",
		EntityVersion: 4,
		OccurredAt:    time.Now().UTC(),
		PayloadJSON:   "{}",
		PayloadHash:   "hash",
	}
	if err := repo.AppendRemoteIfMissing(ctx, op); err != nil {
		t.Fatalf("AppendRemoteIfMissing() error = %v", err)
	}
	if err := repo.AppendRemoteIfMissing(ctx, op); err != nil {
		t.Fatalf("AppendRemoteIfMissing() duplicate error = %v", err)
	}
	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items len = %d, want 1", len(items))
	}
	if items[0].OpID != op.OpID || items[0].SourceNodeID != op.SourceNodeID || items[0].Seq == op.Seq {
		t.Fatalf("stored op = %+v", items[0])
	}
	next := &store.HASyncOp{
		OpID:         "op-local",
		SourceNodeID: "hc-1",
		EntityType:   op.EntityType,
		EntityID:     op.EntityID,
		OpType:       "upsert",
		OccurredAt:   op.OccurredAt.Add(time.Second),
		PayloadJSON:  `{"id":"news-1","title":"updated"}`,
		PayloadHash:  "hash-local",
	}
	nextVersion, err := repo.AppendLocalWithVersion(ctx, next)
	if err != nil {
		t.Fatalf("AppendLocalWithVersion() error = %v", err)
	}
	if nextVersion != 1 {
		t.Fatalf("next local version = %d, want 1 without remote version advance", nextVersion)
	}
}

func TestHASyncOpRepoAppendLocalSkipsUnchangedRoutingPayload(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-dedupe-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	first := `{"id":"link-1","hub_id":"hub-1","tenant_id":"","email":"user@example.com","is_default":true,"created_at":"2026-05-28T00:00:00Z","updated_at":"2026-05-28T00:00:00Z"}`
	second := `{"id":"link-1","hub_id":"hub-1","tenant_id":"","email":"user@example.com","is_default":true,"created_at":"2026-05-28T00:00:00Z","updated_at":"2026-05-28T00:05:00Z"}`

	version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-link-1", SourceNodeID: "hc-1", EntityType: "hub_user_link", EntityID: "link-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: first, PayloadHash: "hash-1"})
	if err != nil || version != 1 {
		t.Fatalf("first AppendLocalWithVersion() version=%d err=%v, want version=1", version, err)
	}
	version, err = repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-link-2", SourceNodeID: "hc-1", EntityType: "hub_user_link", EntityID: "link-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: second, PayloadHash: "hash-2"})
	if err != nil || version != 0 {
		t.Fatalf("duplicate AppendLocalWithVersion() version=%d err=%v, want skipped version=0", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 1 || items[0].OpID != "op-link-1" {
		t.Fatalf("items = %+v, want one original op", items)
	}
	entityVersion, err := (&haEntityVersionRepo{db: provider.Write, readDB: provider.Read}).Get(ctx, "hub_user_link", "link-1")
	if err != nil {
		t.Fatalf("entity version Get() error = %v", err)
	}
	if entityVersion == nil || entityVersion.Version != 1 {
		t.Fatalf("entityVersion = %+v, want version 1", entityVersion)
	}
}

func TestHASyncOpRepoAppendLocalKeepsChangedRoutingPayload(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-dedupe-change-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	first := `{"id":"route-1","hub_id":"hub-1","tenant_id":"","domain":"example.com","enabled":true,"priority":100,"created_at":"2026-05-28T00:00:00Z","updated_at":"2026-05-28T00:00:00Z"}`
	second := `{"id":"route-1","hub_id":"hub-1","tenant_id":"","domain":"example.com","enabled":true,"priority":50,"created_at":"2026-05-28T00:00:00Z","updated_at":"2026-05-28T00:05:00Z"}`

	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-route-1", SourceNodeID: "hc-1", EntityType: "hub_domain_route", EntityID: "route-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: first, PayloadHash: "hash-1"}); err != nil || version != 1 {
		t.Fatalf("first AppendLocalWithVersion() version=%d err=%v, want version=1", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-route-2", SourceNodeID: "hc-1", EntityType: "hub_domain_route", EntityID: "route-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: second, PayloadHash: "hash-2"}); err != nil || version != 2 {
		t.Fatalf("changed AppendLocalWithVersion() version=%d err=%v, want version=2", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items len = %d, want 2", len(items))
	}
}

func TestHASyncOpRepoAppendLocalSkipsUnchangedLLMCardOrderPayload(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-card-order-dedupe-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	first := `{"order_no":"HC-1","product_id":"quarter_100k","email":"owner@example.com","amount":5150,"status":"pending","created_at":"2026-06-19T00:00:00Z","updated_at":"2026-06-19T00:00:00Z","hub_id":"hub-1","tenant_id":"tenant_default","card_type_id":"quarter_100k","service_group_id":"redeem","credits":520000,"period":"quarter"}`
	second := `{"order_no":"HC-1","product_id":"quarter_100k","email":"owner@example.com","amount":5150,"status":"pending","created_at":"2026-06-19T00:00:00Z","updated_at":"2026-06-19T00:05:00Z","hub_id":"hub-1","tenant_id":"tenant_default","card_type_id":"quarter_100k","service_group_id":"redeem","credits":520000,"period":"quarter"}`

	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-order-1", SourceNodeID: "hc-1", EntityType: "llm_card_order", EntityID: "HC-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: first, PayloadHash: "hash-1"}); err != nil || version != 1 {
		t.Fatalf("first AppendLocalWithVersion() version=%d err=%v, want version=1", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-order-2", SourceNodeID: "hc-1", EntityType: "llm_card_order", EntityID: "HC-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: second, PayloadHash: "hash-2"}); err != nil || version != 0 {
		t.Fatalf("unchanged AppendLocalWithVersion() version=%d err=%v, want skipped version=0", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 1 || items[0].OpID != "op-order-1" {
		t.Fatalf("items = %+v, want one original order op", items)
	}
}

func TestHASyncOpRepoAppendLocalKeepsChangedLLMCardOrderPayload(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-card-order-change-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	first := `{"order_no":"HC-1","product_id":"quarter_100k","email":"owner@example.com","amount":5150,"status":"pending","created_at":"2026-06-19T00:00:00Z","updated_at":"2026-06-19T00:00:00Z","hub_id":"hub-1","tenant_id":"tenant_default","card_type_id":"quarter_100k","service_group_id":"redeem","credits":520000,"period":"quarter"}`
	second := `{"order_no":"HC-1","product_id":"quarter_100k","email":"owner@example.com","amount":5150,"status":"activated","created_at":"2026-06-19T00:00:00Z","updated_at":"2026-06-19T00:05:00Z","hub_id":"hub-1","tenant_id":"tenant_default","card_type_id":"quarter_100k","service_group_id":"redeem","credits":520000,"period":"quarter"}`

	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-order-1", SourceNodeID: "hc-1", EntityType: "llm_card_order", EntityID: "HC-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: first, PayloadHash: "hash-1"}); err != nil || version != 1 {
		t.Fatalf("first AppendLocalWithVersion() version=%d err=%v, want version=1", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-order-2", SourceNodeID: "hc-1", EntityType: "llm_card_order", EntityID: "HC-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: second, PayloadHash: "hash-2"}); err != nil || version != 2 {
		t.Fatalf("changed AppendLocalWithVersion() version=%d err=%v, want version=2", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items len = %d, want 2", len(items))
	}
}

func TestHASyncOpRepoAppendLocalDoesNotSkipAfterDelete(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-recreate-after-delete-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	payload := `{"id":"news-1","title":"hello","content":"body","category":"notice","pinned":false,"created_at":"2026-05-29T00:00:00Z","updated_at":"2026-05-29T00:00:00Z"}`

	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-news-upsert-1", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: payload, PayloadHash: "hash-news"}); err != nil || version != 1 {
		t.Fatalf("first upsert version=%d err=%v, want version=1", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-news-delete", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "delete", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: `{"id":"news-1"}`, PayloadHash: "hash-delete"}); err != nil || version != 2 {
		t.Fatalf("delete version=%d err=%v, want version=2", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-news-upsert-2", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(2 * time.Minute), PayloadJSON: payload, PayloadHash: "hash-news"}); err != nil || version != 3 {
		t.Fatalf("recreate upsert version=%d err=%v, want version=3", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 3 || items[2].OpID != "op-news-upsert-2" {
		t.Fatalf("items = %+v, want recreate upsert after delete", items)
	}
}

func TestHASyncOpRepoAppendLocalSkipsUnchangedNewsUpsert(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-news-idempotent-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	payload := `{"id":"news-1","title":"hello","content":"body","category":"notice","pinned":false,"created_at":"2026-05-29T00:00:00Z","updated_at":"2026-05-29T00:00:00Z"}`

	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-news-1", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", OccurredAt: time.Now().UTC(), PayloadJSON: payload, PayloadHash: "hash-news"}); err != nil || version != 1 {
		t.Fatalf("first upsert version=%d err=%v, want version=1", version, err)
	}
	if version, err := repo.AppendLocalWithVersion(ctx, &store.HASyncOp{OpID: "op-news-2", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(time.Minute), PayloadJSON: payload, PayloadHash: "hash-news"}); err != nil || version != 0 {
		t.Fatalf("unchanged upsert version=%d err=%v, want skipped version=0", version, err)
	}
	if version, err := repo.AppendLocalWithVersionForced(ctx, &store.HASyncOp{OpID: "op-news-3", SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", OccurredAt: time.Now().UTC().Add(2 * time.Minute), PayloadJSON: payload, PayloadHash: "hash-news"}); err != nil || version != 2 {
		t.Fatalf("forced identical upsert version=%d err=%v, want version=2", version, err)
	}

	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 2 || items[0].OpID != "op-news-1" || items[1].OpID != "op-news-3" {
		t.Fatalf("items = %+v, want original + forced re-append", items)
	}
}

func TestHASyncOpRepoPruneHistoryKeepsLatestEntityOps(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-prune-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	old := time.Now().UTC().Add(-48 * time.Hour)
	recent := time.Now().UTC()
	for i, item := range []struct {
		entityID string
		at       time.Time
	}{
		{entityID: "news-1", at: old},
		{entityID: "news-1", at: old.Add(time.Minute)},
		{entityID: "news-2", at: old},
		{entityID: "news-2", at: recent},
	} {
		opID := "op-prune-" + string(rune('a'+i))
		if err := repo.Append(ctx, &store.HASyncOp{OpID: opID, SourceNodeID: "hc-1", EntityType: "news_article", EntityID: item.entityID, OpType: "upsert", EntityVersion: int64(i + 1), OccurredAt: item.at, PayloadJSON: "{}", PayloadHash: "hash"}); err != nil {
			t.Fatalf("Append() error = %v", err)
		}
		if err := repo.MarkApplied(ctx, &store.HAAppliedOp{OpID: opID, SourceNodeID: "hc-2", EntityType: "news_article", EntityID: item.entityID, AppliedAt: old}); err != nil {
			t.Fatalf("MarkApplied() error = %v", err)
		}
	}

	result, err := repo.PruneHistory(ctx, time.Now().UTC().Add(-24*time.Hour), 0, 2)
	if err != nil {
		t.Fatalf("PruneHistory() error = %v", err)
	}
	if result.DeletedOps != 2 || result.DeletedAppliedOps != 4 || result.RemainingOps != 2 {
		t.Fatalf("PruneHistory() result = %+v, want deleted_ops=2 deleted_applied_ops=4 remaining_ops=2", result)
	}
	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 2 || items[0].OpID != "op-prune-b" || items[1].OpID != "op-prune-d" {
		t.Fatalf("remaining ops = %+v", items)
	}
}

func TestHASyncOpRepoPruneHistoryCapsRetainedOps(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-prune-count-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 6; i++ {
		opID := "op-count-" + string(rune('a'+i))
		if err := repo.Append(ctx, &store.HASyncOp{OpID: opID, SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", EntityVersion: int64(i + 1), OccurredAt: base.Add(time.Duration(i) * time.Minute), PayloadJSON: "{}", PayloadHash: "hash"}); err != nil {
			t.Fatalf("Append() error = %v", err)
		}
	}

	result, err := repo.PruneHistory(ctx, time.Time{}, 3, 2)
	if err != nil {
		t.Fatalf("PruneHistory() error = %v", err)
	}
	if result.DeletedOps != 3 || result.RemainingOps != 3 || result.MaxSeq != 6 {
		t.Fatalf("PruneHistory() result = %+v, want deleted_ops=3 remaining_ops=3 max_seq=6", result)
	}
	items, err := repo.ListAfterSeq(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListAfterSeq() error = %v", err)
	}
	if len(items) != 3 || items[0].OpID != "op-count-d" || items[2].OpID != "op-count-f" {
		t.Fatalf("remaining ops = %+v", items)
	}
}

func TestHASyncOpRepoPruneHistoryCountsRemainingWhenOnlyAppliedRowsDeleted(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-prune-applied-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	old := time.Now().UTC().Add(-48 * time.Hour)
	opID := "op-applied-only"
	if err := repo.Append(ctx, &store.HASyncOp{OpID: opID, SourceNodeID: "hc-1", EntityType: "news_article", EntityID: "news-1", OpType: "upsert", EntityVersion: 1, OccurredAt: old, PayloadJSON: "{}", PayloadHash: "hash"}); err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if err := repo.MarkApplied(ctx, &store.HAAppliedOp{OpID: opID, SourceNodeID: "hc-2", EntityType: "news_article", EntityID: "news-1", AppliedAt: old}); err != nil {
		t.Fatalf("MarkApplied() error = %v", err)
	}

	result, err := repo.PruneHistory(ctx, time.Now().UTC().Add(-24*time.Hour), 0, 2)
	if err != nil {
		t.Fatalf("PruneHistory() error = %v", err)
	}
	if result.DeletedOps != 0 || result.DeletedAppliedOps != 1 || result.RemainingOps != 1 {
		t.Fatalf("PruneHistory() result = %+v, want deleted_ops=0 deleted_applied_ops=1 remaining_ops=1", result)
	}
}

func TestHASyncOpRepoAppendLocalPopulatesSeqAndMetaFetchQueries(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-meta-fetch-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	now := time.Now().UTC()

	op1 := &store.HASyncOp{
		OpID: "op-1", SourceNodeID: "hc-1", EntityType: "hub_instance", EntityID: "hub-1",
		OpType: "upsert", OccurredAt: now,
		PayloadJSON: `{"id":"hub-1","name":"alpha","last_seen_at":"2026-12-28T00:00:00Z","updated_at":"2026-12-28T00:00:00Z"}`,
		PayloadHash: "hash-1",
	}
	v1, err := repo.AppendLocalWithVersion(ctx, op1)
	if err != nil || v1 != 1 || op1.Seq <= 0 {
		t.Fatalf("first append v=%d seq=%d err=%v, want v=1 seq>0", v1, op1.Seq, err)
	}

	// Repeat heartbeat changing only last_seen_at/updated_at: must skip via
	// normalized memory cache without creating a new op.
	op1Dup := &store.HASyncOp{
		OpID: "op-1-dup", SourceNodeID: "hc-1", EntityType: "hub_instance", EntityID: "hub-1",
		OpType: "upsert", OccurredAt: now.Add(time.Minute),
		PayloadJSON: `{"id":"hub-1","name":"alpha","last_seen_at":"2026-12-28T00:05:00Z","updated_at":"2026-12-28T00:05:00Z"}`,
		PayloadHash: "hash-1-dup",
	}
	if vDup, err := repo.AppendLocalWithVersion(ctx, op1Dup); err != nil || vDup != 0 {
		t.Fatalf("noisy heartbeat dup v=%d err=%v, want skipped v=0", vDup, err)
	}

	op2 := &store.HASyncOp{
		OpID: "op-2", SourceNodeID: "hc-1", EntityType: "system_setting", EntityID: "s-1",
		OpType: "upsert", OccurredAt: now.Add(2 * time.Minute),
		PayloadJSON: `{"key":"s-1","value_json":"{\"ok\":true}"}`,
		PayloadHash: "hash-2",
	}
	v2, err := repo.AppendLocalWithVersion(ctx, op2)
	if err != nil || v2 != 1 || op2.Seq <= op1.Seq {
		t.Fatalf("second append v=%d seq=%d err=%v", v2, op2.Seq, err)
	}

	maxSeq, minSeq, err := repo.GetSeqBounds(ctx)
	if err != nil || maxSeq != op2.Seq || minSeq != op1.Seq {
		t.Fatalf("GetSeqBounds() = (%d, %d, %v), want (%d, %d)", maxSeq, minSeq, err, op2.Seq, op1.Seq)
	}
	// Pin SQLite query plan: GetSeqBounds must use O(log N) B-tree SEARCH, never a full table SCAN.
	planRows, err := provider.Read.QueryContext(ctx, "EXPLAIN QUERY PLAN "+haSyncOpsSeqBoundsQuery)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN GetSeqBounds: %v", err)
	}
	defer planRows.Close()
	searchCount := 0
	var planDetails []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		planDetails = append(planDetails, detail)
		if strings.HasPrefix(detail, "SCAN ha_sync_ops") {
			t.Fatalf("GetSeqBounds query plan regressed to full table scan: %v", planDetails)
		}
		if strings.HasPrefix(detail, "SEARCH ha_sync_ops") {
			searchCount++
		}
	}
	if searchCount != 2 {
		t.Fatalf("GetSeqBounds query plan SEARCH ha_sync_ops count = %d, want 2 (plan=%v)", searchCount, planDetails)
	}

	metas, err := repo.ListMetaAfterSeq(ctx, 0, 10)
	if err != nil || len(metas) != 2 {
		t.Fatalf("ListMetaAfterSeq() len=%d err=%v, want 2", len(metas), err)
	}
	if metas[0].PayloadJSON != "" || metas[1].PayloadJSON != "" {
		t.Fatalf("ListMetaAfterSeq() must not populate PayloadJSON, got %q / %q", metas[0].PayloadJSON, metas[1].PayloadJSON)
	}

	fetched, err := repo.ListBySeqs(ctx, []int64{op2.Seq, op2.Seq, 999999})
	if err != nil || len(fetched) != 1 || fetched[0].Seq != op2.Seq || fetched[0].PayloadJSON != op2.PayloadJSON {
		t.Fatalf("ListBySeqs() = %+v err=%v, want only op2 with full payload", fetched, err)
	}
}

func TestHASyncOpRepoRecordPeerAckThrottlesUnchangedWrites(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-ack-throttle-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()

	if err := repo.RecordPeerAck(ctx, "hc-2", 10, 3); err != nil {
		t.Fatalf("first RecordPeerAck: %v", err)
	}
	// Manually stamp an older acked_at in SQLite; a throttled repeat call
	// with the same seq/protocol must skip writing so the DB row stays intact.
	if _, err := provider.Write.ExecContext(ctx, `UPDATE ha_peer_acks SET acked_at = '2026-01-01T00:00:00Z' WHERE peer_node_id = 'hc-2'`); err != nil {
		t.Fatalf("update acked_at: %v", err)
	}
	if err := repo.RecordPeerAck(ctx, "hc-2", 10, 3); err != nil {
		t.Fatalf("throttled RecordPeerAck: %v", err)
	}
	var ackedAt string
	if err := provider.Read.QueryRowContext(ctx, `SELECT acked_at FROM ha_peer_acks WHERE peer_node_id = 'hc-2'`).Scan(&ackedAt); err != nil {
		t.Fatalf("read acked_at: %v", err)
	}
	if ackedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("acked_at = %q, want unchanged (throttled write)", ackedAt)
	}

	// Advancing ackSeq must bypass throttle and write immediately.
	if err := repo.RecordPeerAck(ctx, "hc-2", 11, 3); err != nil {
		t.Fatalf("advancing RecordPeerAck: %v", err)
	}
	var seq int64
	if err := provider.Read.QueryRowContext(ctx, `SELECT acked_seq, acked_at FROM ha_peer_acks WHERE peer_node_id = 'hc-2'`).Scan(&seq, &ackedAt); err != nil {
		t.Fatalf("read updated ack: %v", err)
	}
	if seq != 11 || ackedAt == "2026-01-01T00:00:00Z" {
		t.Fatalf("updated ack = (%d, %q), want (11, fresh timestamp)", seq, ackedAt)
	}
}

func TestGossipRepoListAllComments(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gossip-all-comments.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &gossipRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	now := time.Now().UTC()
	_ = repo.CreatePost(ctx, &store.GossipPost{ID: "p1", MachineID: "m1", Content: "a", CreatedAt: now})
	_ = repo.CreatePost(ctx, &store.GossipPost{ID: "p2", MachineID: "m1", Content: "b", CreatedAt: now})
	_ = repo.CreateComment(ctx, &store.GossipComment{ID: "c1", PostID: "p1", MachineID: "m1", Content: "c1", CreatedAt: now})
	_ = repo.CreateComment(ctx, &store.GossipComment{ID: "c2", PostID: "p2", MachineID: "m1", Content: "c2", CreatedAt: now.Add(time.Second)})

	comments, err := repo.ListAllComments(ctx)
	if err != nil {
		t.Fatalf("ListAllComments() error = %v", err)
	}
	if len(comments) != 2 || comments[0].ID != "c1" || comments[1].ID != "c2" {
		t.Fatalf("ListAllComments() = %+v, want [c1, c2]", comments)
	}
}

func TestHASyncOpRepoNonNoisyDedupeAndRemoteCacheInvalidation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ha-non-noisy-cache-test.db")
	provider, err := NewProvider(Config{DSN: dbPath, WAL: false})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer provider.Close()
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("RunMigrations() error = %v", err)
	}
	repo := &haSyncOpRepo{db: provider.Write, readDB: provider.Read}
	ctx := context.Background()
	now := time.Now().UTC()

	// Non-noisy system_setting dedupes on (op_type, payload_hash) without loading payload_json.
	op1 := &store.HASyncOp{
		OpID: "op-s1", SourceNodeID: "hc-1", EntityType: "system_setting", EntityID: "cfg-1",
		OpType: "upsert", OccurredAt: now, PayloadJSON: `{"k":"v1"}`, PayloadHash: "h-v1",
	}
	if v, err := repo.AppendLocalWithVersion(ctx, op1); err != nil || v != 1 {
		t.Fatalf("first append v=%d err=%v, want 1", v, err)
	}
	opDup := &store.HASyncOp{
		OpID: "op-s1-dup", SourceNodeID: "hc-1", EntityType: "system_setting", EntityID: "cfg-1",
		OpType: "upsert", OccurredAt: now.Add(time.Second), PayloadJSON: `{"k":"v1"}`, PayloadHash: "h-v1",
	}
	if v, err := repo.AppendLocalWithVersion(ctx, opDup); err != nil || v != 0 {
		t.Fatalf("duplicate non-noisy append v=%d err=%v, want skipped 0", v, err)
	}

	// Simulate a remote update changing the latest state for cfg-1 to h-v2.
	// AppendRemoteIfMissing must invalidate the local hash cache so writing h-v1
	// again locally is NOT mistakenly skipped as unchanged.
	remote := &store.HASyncOp{
		OpID: "op-s1-remote", SourceNodeID: "hc-2", EntityType: "system_setting", EntityID: "cfg-1",
		OpType: "upsert", EntityVersion: 2, OccurredAt: now.Add(2 * time.Second), PayloadJSON: `{"k":"v2"}`, PayloadHash: "h-v2",
	}
	if err := repo.AppendRemoteIfMissing(ctx, remote); err != nil {
		t.Fatalf("AppendRemoteIfMissing: %v", err)
	}
	opRevert := &store.HASyncOp{
		OpID: "op-s1-revert", SourceNodeID: "hc-1", EntityType: "system_setting", EntityID: "cfg-1",
		OpType: "upsert", OccurredAt: now.Add(3 * time.Second), PayloadJSON: `{"k":"v1"}`, PayloadHash: "h-v1",
	}
	if v, err := repo.AppendLocalWithVersion(ctx, opRevert); err != nil || v == 0 {
		t.Fatalf("revert append after remote update v=%d err=%v, want non-zero version", v, err)
	}

	// Sequence-ordered cache protection: a delayed cache update from an older
	// seq must NOT overwrite a newer invalidation tombstone.
	key := "system_setting:cfg-1"
	repo.invalidateEntityHashCache(key, 100)
	repo.updateEntityHashCache(key, 99, "upsert:h-stale", "")
	if repo.checkEntityHashCache(key, "upsert:h-stale", "") {
		t.Fatal("stale lower-seq update overwrote newer invalidation tombstone")
	}
}
