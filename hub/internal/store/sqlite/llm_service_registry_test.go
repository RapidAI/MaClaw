package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// newLLMServiceRegistryTestRepo returns a service-registry repository backed
// by a fresh SQLite database.
func newLLMServiceRegistryTestRepo(t *testing.T) (store.LLMServiceRegistryRepository, *Provider) {
	t.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "service-registry.db"),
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
	return NewLLMServiceRegistryRepository(provider.Write, provider.Read), provider
}

func registryTestGrant(id string) store.Grant {
	return store.Grant{
		ID:             id,
		UserID:         "u-" + id,
		Email:          id + "@example.com",
		ServiceGroupID: "paid",
		Source:         "card",
		StartsAt:       time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ExpiresAt:      time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC),
		CreatedAt:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		CreditsTotal:   100,
		CreditsUsed:    7,
		PeriodLimits:   store.CreditPeriodLimits{FiveHour: 5, Daily: 10, Weekly: 20, Monthly: 40},
		PeriodUsage: store.CreditPeriodUsage{
			FiveHour: store.GrantUsageWindow{WindowStart: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC), CreditsUsed: 1},
			Daily:    store.GrantUsageWindow{WindowStart: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), CreditsUsed: 2},
		},
		UsageEvents: []store.CreditUsageEvent{
			{OccurredAt: time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC), CreditsUsed: 1.5},
			{OccurredAt: time.Date(2026, 1, 2, 4, 5, 0, 0, time.UTC), CreditsUsed: 2.5},
		},
	}
}

func registryTestReservation(requestID string) store.BillingReservation {
	return store.BillingReservation{
		RequestID:            requestID,
		UserID:               "u-1",
		Email:                "a@example.com",
		ServiceGroupIDs:      []string{"paid", "extra"},
		Credits:              3,
		ProviderID:           "p1",
		ProviderMultiplier:   0.5,
		BillingGroupMultiplier: 2,
		SentAt:               time.Date(2026, 1, 2, 3, 6, 0, 0, time.UTC),
		ExpiresAt:            time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC),
		CreatedAt:            time.Date(2026, 1, 2, 3, 5, 30, 0, time.UTC),
		Status:               "usage_unresolved",
	}
}

func registryTestLedgerEntry(requestID string) store.BillingLedgerEntry {
	return store.BillingLedgerEntry{
		RequestID:              requestID,
		UserID:                 "u-1",
		Email:                  "a@example.com",
		ProviderID:             "p1",
		ServiceGroupIDs:        []string{"paid"},
		InputTokens:            100,
		OutputTokens:           20,
		CachedInputTokens:      5,
		CacheWriteTokens:       2,
		RequestedCredits:       4,
		DeductedCredits:        3,
		RequestedMicrocredits:  4000,
		DeductedMicrocredits:   3000,
		ProviderMultiplier:     0.5,
		BillingGroupMultiplier: 2,
		PricingSource:          "provider",
		NormalInputCredits:     1,
		CacheReadCredits:       0.5,
		CacheWriteCredits:      0.25,
		OutputCredits:          1.25,
		NormalInputCostRMB:     0.1,
		CacheReadCostRMB:       0.02,
		CacheWriteCostRMB:      0.01,
		OutputCostRMB:          0.05,
		CreatedAt:              time.Date(2026, 1, 2, 3, 7, 0, 0, time.UTC),
	}
}

// A grant, a reservation and a ledger entry must come back exactly as they
// were written.
func TestLLMServiceRegistryRowsRoundTripThroughTheTables(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	grant := registryTestGrant("g1")
	reservation := registryTestReservation("req-1")
	entry := registryTestLedgerEntry("req-1")
	document := `{"model_service_groups":[{"id":"paid","name":"Paid"}]}`

	err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{
			Document:     document,
			Grants:       []store.Grant{grant},
			Reservations: []store.BillingReservation{reservation},
			Ledger:       []store.BillingLedgerEntry{entry},
		}, nil
	})
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}

	state, err := repo.LoadLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if state.Document != document {
		t.Fatalf("document = %q, want %q", state.Document, document)
	}
	if len(state.Grants) != 1 {
		t.Fatalf("grants = %d, want 1", len(state.Grants))
	}
	got := state.Grants[0]
	if got.ID != grant.ID || got.CreditsUsed != grant.CreditsUsed || got.CreditsTotal != grant.CreditsTotal {
		t.Fatalf("grant = %+v", got)
	}
	if !got.StartsAt.Equal(grant.StartsAt) || !got.ExpiresAt.Equal(grant.ExpiresAt) || !got.CreatedAt.Equal(grant.CreatedAt) {
		t.Fatalf("grant times = %v / %v / %v", got.StartsAt, got.ExpiresAt, got.CreatedAt)
	}
	if got.PeriodLimits != grant.PeriodLimits {
		t.Fatalf("period limits = %+v", got.PeriodLimits)
	}
	if !got.PeriodUsage.FiveHour.WindowStart.Equal(grant.PeriodUsage.FiveHour.WindowStart) || got.PeriodUsage.Daily.CreditsUsed != 2 {
		t.Fatalf("period usage = %+v", got.PeriodUsage)
	}
	if len(got.UsageEvents) != 2 || !got.UsageEvents[1].OccurredAt.Equal(grant.UsageEvents[1].OccurredAt) || got.UsageEvents[0].CreditsUsed != 1.5 {
		t.Fatalf("usage events = %+v", got.UsageEvents)
	}
	if len(state.Reservations) != 1 {
		t.Fatalf("reservations = %d, want 1", len(state.Reservations))
	}
	gotRes := state.Reservations[0]
	if gotRes.RequestID != reservation.RequestID || gotRes.Status != reservation.Status || gotRes.Credits != reservation.Credits {
		t.Fatalf("reservation = %+v", gotRes)
	}
	if len(gotRes.ServiceGroupIDs) != 2 || gotRes.ServiceGroupIDs[1] != "extra" {
		t.Fatalf("reservation groups = %+v", gotRes.ServiceGroupIDs)
	}
	if !gotRes.SentAt.Equal(reservation.SentAt) || !gotRes.ExpiresAt.Equal(reservation.ExpiresAt) {
		t.Fatalf("reservation times = %v / %v", gotRes.SentAt, gotRes.ExpiresAt)
	}
	if len(state.Ledger) != 1 {
		t.Fatalf("ledger = %d, want 1", len(state.Ledger))
	}
	gotEntry := state.Ledger[0]
	if gotEntry.RequestID != entry.RequestID || gotEntry.DeductedCredits != entry.DeductedCredits {
		t.Fatalf("ledger entry = %+v", gotEntry)
	}
	if gotEntry.PricingSource != entry.PricingSource || gotEntry.DeductedMicrocredits != entry.DeductedMicrocredits {
		t.Fatalf("ledger entry = %+v", gotEntry)
	}
	if !gotEntry.CreatedAt.Equal(entry.CreatedAt) {
		t.Fatalf("ledger created at = %v, want %v", gotEntry.CreatedAt, entry.CreatedAt)
	}
}

// A legacy document that still carries the rows must be imported into the
// tables and rewritten without them.
func TestLLMServiceRegistryImportsTheLegacyDocument(t *testing.T) {
	repo, provider := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	grant := registryTestGrant("legacy")
	entry := registryTestLedgerEntry("legacy-req")
	legacy := map[string]any{
		"model_service_groups": []map[string]any{{"id": "paid", "name": "Paid"}},
		"grants":                []store.Grant{grant},
		"billing_ledger":        []store.BillingLedgerEntry{entry},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if _, err := provider.Write.ExecContext(ctx, "INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json", "llm_service_registry", string(data), time.Now().Format(time.RFC3339)); err != nil {
		t.Fatalf("store legacy document: %v", err)
	}

	state, err := repo.LoadLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(state.Grants) != 1 || state.Grants[0].ID != "legacy" {
		t.Fatalf("grants = %+v", state.Grants)
	}
	if len(state.Ledger) != 1 || state.Ledger[0].RequestID != "legacy-req" {
		t.Fatalf("ledger = %+v", state.Ledger)
	}
	if strings.Contains(state.Document, "legacy-req") || strings.Contains(state.Document, "grants") {
		t.Fatalf("document still carries the rows: %s", state.Document)
	}
	if !strings.Contains(state.Document, "paid") {
		t.Fatalf("document lost the configuration: %s", state.Document)
	}
	// The import must not run twice.
	state2, err := repo.LoadLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("load again: %v", err)
	}
	if len(state2.Grants) != 1 || len(state2.Ledger) != 1 {
		t.Fatalf("second load duplicated rows: grants=%d ledger=%d", len(state2.Grants), len(state2.Ledger))
	}
	var marker int
	if err := provider.Read.QueryRowContext(ctx, "SELECT COUNT(*) FROM llm_service_registry_imports WHERE tenant_id = ? AND settings_key = ?", "tenant_default", "llm_service_registry").Scan(&marker); err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if marker != 1 {
		t.Fatalf("import markers = %d, want 1", marker)
	}
}

// The settlement ledger is append-only: an entry that is already stored keeps
// its facts, so a replayed settlement never rewrites history.
func TestLLMServiceRegistryLedgerIsAppendOnly(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	entry := registryTestLedgerEntry("req-1")
	if err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{Ledger: []store.BillingLedgerEntry{entry}}, nil
	}); err != nil {
		t.Fatalf("first mutate: %v", err)
	}
	changed := entry
	changed.DeductedCredits = 999
	changed.CreatedAt = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{Ledger: []store.BillingLedgerEntry{changed}}, nil
	}); err != nil {
		t.Fatalf("second mutate: %v", err)
	}
	state, err := repo.LoadLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(state.Ledger) != 1 {
		t.Fatalf("ledger = %d entries, want 1", len(state.Ledger))
	}
	if state.Ledger[0].DeductedCredits != entry.DeductedCredits {
		t.Fatalf("stored entry was rewritten: %+v", state.Ledger[0])
	}
}

// A failed mutation must leave the stored state untouched.
func TestLLMServiceRegistryFailedMutationKeepsTheStoredState(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	grant := registryTestGrant("g1")
	if err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{Document: "{}", Grants: []store.Grant{grant}}, nil
	}); err != nil {
		t.Fatalf("first mutate: %v", err)
	}
	boom := errors.New("boom")
	if err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return nil, boom
	}); err == nil {
		t.Fatal("expected the failed mutation to return its error")
	}
	state, err := repo.LoadLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(state.Grants) != 1 || state.Grants[0].ID != "g1" {
		t.Fatalf("grants = %+v", state.Grants)
	}
}

// The read-only load must skip the settlement ledger, and the single entry
// lookup must still find a settled request.
func TestLLMServiceRegistryConfigLoadSkipsTheLedger(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	grant := registryTestGrant("g1")
	entry := registryTestLedgerEntry("req-1")
	if err := repo.MutateLLMServiceRegistry(ctx, "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{Grants: []store.Grant{grant}, Ledger: []store.BillingLedgerEntry{entry}}, nil
	}); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	state, err := repo.LoadLLMServiceRegistryConfig(ctx, "tenant_default", "llm_service_registry")
	if err != nil {
		t.Fatalf("config load: %v", err)
	}
	if len(state.Ledger) != 0 {
		t.Fatalf("the config load must not read the ledger: %+v", state.Ledger)
	}
	if len(state.Grants) != 1 {
		t.Fatalf("grants = %+v", state.Grants)
	}
	found, ok, err := repo.LoadLLMBillingLedgerEntry(ctx, "tenant_default", "req-1")
	if err != nil {
		t.Fatalf("entry lookup: %v", err)
	}
	if !ok || found.RequestID != "req-1" || found.DeductedCredits != entry.DeductedCredits {
		t.Fatalf("entry = %+v ok = %v", found, ok)
	}
	if _, ok, err := repo.LoadLLMBillingLedgerEntry(ctx, "tenant_default", "req-2"); err != nil || ok {
		t.Fatalf("unknown request reported as settled: ok=%v err=%v", ok, err)
	}
}

// Two tenants must never see each other's rows.
func TestLLMServiceRegistryKeepsTenantsApart(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	ctx := context.Background()
	for _, tenant := range []string{"tenant_default", "bfs"} {
		tenantID := tenant
		grant := registryTestGrant(tenantID)
		if err := repo.MutateLLMServiceRegistry(ctx, tenantID, tenantRegistryKeyForTest(tenantID), func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
			return &store.LLMServiceRegistryUpdate{Grants: []store.Grant{grant}}, nil
		}); err != nil {
			t.Fatalf("mutate %s: %v", tenantID, err)
		}
	}
	for _, tenant := range []string{"tenant_default", "bfs"} {
		tenantID := tenant
		state, err := repo.LoadLLMServiceRegistry(ctx, tenantID, tenantRegistryKeyForTest(tenantID))
		if err != nil {
			t.Fatalf("load %s: %v", tenantID, err)
		}
		if len(state.Grants) != 1 || state.Grants[0].ID != tenantID {
			t.Fatalf("tenant %s grants = %+v", tenantID, state.Grants)
		}
	}
}

func tenantRegistryKeyForTest(tenantID string) string {
	if tenantID == "tenant_default" {
		return "llm_service_registry"
	}
	return "tenant:" + tenantID + ":llm_service_registry"
}
