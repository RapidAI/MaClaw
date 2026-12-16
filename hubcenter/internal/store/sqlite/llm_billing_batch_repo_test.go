package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
)

func TestWriteBillingBatchCommitsUsagesAndAttemptsTogether(t *testing.T) {
	provider, err := NewProvider(Config{DSN: filepath.Join(t.TempDir(), "billing-batch.db"), WAL: false})
	if err != nil {
		t.Fatalf("open provider: %v", err)
	}
	defer provider.Close()
	if err := EnsureLLMTables(provider.Write); err != nil {
		t.Fatalf("ensure tables: %v", err)
	}
	ctx := context.Background()
	repo := NewLLMBillingBatchRepo(provider, "node-1")
	now := time.Now().UTC()
	usages := []*llmservice.TenantUsageRecord{
		{HubID: "hub1", TenantID: "tenant1", RequestID: "req-1", Model: "m", ProviderID: "p", InputTokens: 3, OutputTokens: 2, Credits: 1.5, CreatedAt: now},
		nil,
		{HubID: "hub2", TenantID: "tenant2", RequestID: "req-2", Model: "m", ProviderID: "p", InputTokens: 4, OutputTokens: 1, Credits: 2, CreatedAt: now},
	}
	snapshot := llmpool.TokenPricingSnapshot{ProviderID: "p", UpstreamModel: "up"}
	attempts := []llmservice.ProxyBillingAttempt{
		{HubID: "hub1", TenantID: "tenant1", RequestID: "req-1", StatusCode: 200, ProviderID: "p", PricingSnapshot: snapshot, CompletedAt: now},
		{HubID: "hub1", TenantID: "tenant1", RequestID: "req-1", StatusCode: 200, ProviderID: "p", PricingSnapshot: snapshot, CompletedAt: now},
		{HubID: "hub2", TenantID: "tenant2", RequestID: "req-2", StatusCode: 200, ProviderID: "p", PricingSnapshot: snapshot, CompletedAt: now},
	}
	inserted, err := repo.WriteBillingBatch(ctx, usages, attempts)
	if err != nil {
		t.Fatalf("WriteBillingBatch: %v", err)
	}
	if len(inserted) != len(attempts) {
		t.Fatalf("inserted flags = %d, want %d", len(inserted), len(attempts))
	}
	wantInserted := []bool{true, false, true}
	for i := range wantInserted {
		if inserted[i] != wantInserted[i] {
			t.Fatalf("inserted[%d] = %v, want %v", i, inserted[i], wantInserted[i])
		}
	}
	var usageCount int
	if err := provider.Read.QueryRowContext(ctx, "SELECT COUNT(*) FROM llm_usage_records WHERE origin_node_id = 'node-1'").Scan(&usageCount); err != nil {
		t.Fatalf("count usages: %v", err)
	}
	if usageCount != 2 {
		t.Fatalf("usage rows = %d, want 2", usageCount)
	}
	var attemptCount int
	if err := provider.Read.QueryRowContext(ctx, "SELECT COUNT(*) FROM llm_proxy_billing_attempts").Scan(&attemptCount); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attemptCount != 2 {
		t.Fatalf("attempt rows = %d, want 2", attemptCount)
	}
}

func TestWriteBillingBatchIsAtomicOnError(t *testing.T) {
	provider, err := NewProvider(Config{DSN: filepath.Join(t.TempDir(), "billing-batch-atomic.db"), WAL: false})
	if err != nil {
		t.Fatalf("open provider: %v", err)
	}
	defer provider.Close()
	if err := EnsureLLMTables(provider.Write); err != nil {
		t.Fatalf("ensure tables: %v", err)
	}
	ctx := context.Background()
	repo := NewLLMBillingBatchRepo(provider, "")
	now := time.Now().UTC()
	usages := []*llmservice.TenantUsageRecord{
		{HubID: "hub1", TenantID: "tenant1", RequestID: "req-ok", Model: "m", ProviderID: "p", CreatedAt: now},
	}
	// An attempt with a zero completed_at fails validation after the usage row
	// was inserted; the transaction must roll the usage row back.
	attempts := []llmservice.ProxyBillingAttempt{
		{HubID: "hub1", TenantID: "tenant1", RequestID: "req-bad", StatusCode: 200, ProviderID: "p"},
	}
	if _, err := repo.WriteBillingBatch(ctx, usages, attempts); err == nil {
		t.Fatal("expected error for zero completed_at")
	}
	var usageCount int
	if err := provider.Read.QueryRowContext(ctx, "SELECT COUNT(*) FROM llm_usage_records").Scan(&usageCount); err != nil {
		t.Fatalf("count usages: %v", err)
	}
	if usageCount != 0 {
		t.Fatalf("usage rows = %d, want 0 after rollback", usageCount)
	}
}
