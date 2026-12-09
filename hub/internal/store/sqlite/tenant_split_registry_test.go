package sqlite

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A new tenant starts with the configuration of the tenant it was split
// from. Its balances, holds and settlement facts must move with it.
func TestTenantSplitCopiesTheServiceRegistryRows(t *testing.T) {
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "tenant-split.db"),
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
	ctx := context.Background()
	now := time.Now().UTC()
	source := &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "pro", Name: "Pro"}},
		Grants:             []llmservice.Grant{{ID: "g1", Email: "a@example.com", ServiceGroupID: "pro", StartsAt: now}},
		BillingReservations: []llmservice.BillingReservation{{RequestID: "req-1", Credits: 2}},
		BillingLedger:       []llmservice.BillingLedgerEntry{{RequestID: "req-1", DeductedCredits: 2}},
	}
	data, err := json.Marshal(source)
	if err != nil {
		t.Fatalf("marshal source: %v", err)
	}
	if _, err := provider.Write.ExecContext(ctx, "INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?)", tenantRegistryKey(store.DefaultTenantID), string(data), now.Format(time.RFC3339)); err != nil {
		t.Fatalf("store source: %v", err)
	}
	tx, err := provider.Write.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	if _, err := copyLLMRegistryBase(ctx, tx, store.DefaultTenantID, "tenant_a"); err != nil {
		_ = tx.Rollback()
		t.Fatalf("copy registry base: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	grants, err := loadLLMServiceGrants(ctx, provider.Write, "tenant_a")
	if err != nil {
		t.Fatalf("load grants: %v", err)
	}
	if len(grants) != 1 || grants[0].ID != "g1" {
		t.Fatalf("target grants = %+v", grants)
	}
	repo := &llmServiceRegistryRepo{}
	reservations, err := repo.loadReservations(ctx, provider.Write, "tenant_a")
	if err != nil {
		t.Fatalf("load reservations: %v", err)
	}
	if len(reservations) != 1 || reservations[0].RequestID != "req-1" {
		t.Fatalf("target reservations = %+v", reservations)
	}
	ledger, err := repo.loadLedger(ctx, provider.Write, "tenant_a")
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	if len(ledger) != 1 || ledger[0].RequestID != "req-1" {
		t.Fatalf("target ledger = %+v", ledger)
	}
	// The source tenant keeps its own rows.
	sourceGrants, err := loadLLMServiceGrants(ctx, provider.Write, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("load source grants: %v", err)
	}
	if len(sourceGrants) != 1 {
		t.Fatalf("source grants = %+v", sourceGrants)
	}
}
