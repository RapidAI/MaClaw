package sqlite

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A legacy document that lands after the tenant was loaded once must still be
// imported. The next save rewrites the document without its rows, so a
// document that is skipped there is destroyed together with the balances,
// the holds and the settlement facts it carries.
func TestLLMServiceRegistryImportsALateLegacyDocument(t *testing.T) {
	repo, provider := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	tenantID := store.DefaultTenantID
	settingsKey := "llm_service_registry"

	// The tenant has no registry yet. This load used to write the import
	// marker and disable every later import.
	state, err := repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if len(state.Grants) != 0 {
		t.Fatalf("grants = %+v, want none", state.Grants)
	}

	grant := registryTestGrant("late-legacy-grant")
	legacy := map[string]any{"grants": []store.Grant{grant}}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if _, err := provider.Write.ExecContext(ctx, "INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json", settingsKey, string(data), time.Now().Format(time.RFC3339)); err != nil {
		t.Fatalf("store legacy document: %v", err)
	}

	state, err = repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	if err != nil {
		t.Fatalf("load after the late document: %v", err)
	}
	if len(state.Grants) != 1 || state.Grants[0].ID != "late-legacy-grant" {
		t.Fatalf("grants = %+v, want the late legacy grant", state.Grants)
	}
	if strings.Contains(state.Document, "late-legacy-grant") {
		t.Fatalf("document still carries the rows: %s", state.Document)
	}

	// The next write must not destroy the imported rows.
	err = repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(current *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{
			Document:     current.Document,
			Grants:       current.Grants,
			Reservations: current.Reservations,
			Ledger:       current.Ledger,
		}, nil
	})
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}
	after, err := repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	if err != nil {
		t.Fatalf("load after the write: %v", err)
	}
	if len(after.Grants) != 1 || after.Grants[0].ID != "late-legacy-grant" {
		t.Fatalf("grants after the write = %+v, want the imported grant", after.Grants)
	}
}

// A caller that only holds one database handle must not fail closed on a
// whole tenant: the write handle reads the same rows.
func TestLLMServiceRegistryRepositoryFallsBackToTheWriteHandle(t *testing.T) {
	_, provider := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	repo := NewLLMServiceRegistryRepository(provider.Write, nil)
	state, err := repo.LoadLLMServiceRegistry(ctx, store.DefaultTenantID, "llm_service_registry")
	if err != nil {
		t.Fatalf("load with a nil read handle: %v", err)
	}
	if len(state.Grants) != 0 {
		t.Fatalf("grants = %+v, want none", state.Grants)
	}
}

// The settlement-entry lookup compares the request id case-insensitively. The
// unique index on the raw request id cannot serve that, so the lookup needs
// the expression index: without it every miss scans the tenant's whole
// ledger window.
func TestLLMServiceRegistryLedgerLookupUsesTheExpressionIndex(t *testing.T) {
	_, provider := newLLMServiceRegistryTestRepo(t)
	rows, err := provider.Read.QueryContext(context.Background(),
		"EXPLAIN QUERY PLAN SELECT "+llmServiceLedgerReadColumns+" FROM llm_service_billing_ledger WHERE tenant_id = ? AND lower(request_id) = lower(?)",
		store.DefaultTenantID, "req-1")
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	plan := ""
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan += detail + "\n"
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	if !strings.Contains(plan, "idx_llm_service_billing_ledger_request_lower") {
		t.Fatalf("the ledger lookup does not use the expression index:\n%s", plan)
	}
}
