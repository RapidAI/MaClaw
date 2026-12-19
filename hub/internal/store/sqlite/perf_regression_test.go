package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func newPerfProviderAndStore(tb testing.TB) (*Provider, *store.Store) {
	tb.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(tb.TempDir(), "hub-perf.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		tb.Fatalf("new provider: %v", err)
	}
	tb.Cleanup(func() {
		_ = provider.Close()
	})
	if err := RunMigrations(provider.Write); err != nil {
		tb.Fatalf("run migrations: %v", err)
	}
	return provider, NewStore(provider)
}

func TestViewerTokensTokenHashIndexUsed(t *testing.T) {
	provider, _ := newPerfProviderAndStore(t)
	rows, err := provider.Read.Query(`EXPLAIN QUERY PLAN SELECT id, tenant_id, user_id, token_hash, expires_at, created_at, revoked_at FROM viewer_tokens WHERE token_hash = ?`, "hash-abc")
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()

	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "idx_viewer_tokens_token_hash") {
		t.Fatalf("expected query plan to use idx_viewer_tokens_token_hash, got:\n%s", joined)
	}
}

// TestHeartbeatLogTenantTimeIndexUsed pins the CPU-10 index: ranking duration
// scans filter machine_heartbeat_log by tenant_id and a heartbeat_at range.
// The planner must use a heartbeat index, never a full table scan.
func TestHeartbeatLogTenantTimeIndexUsed(t *testing.T) {
	provider, _ := newPerfProviderAndStore(t)
	rows, err := provider.Read.Query(`EXPLAIN QUERY PLAN
		SELECT user_id, heartbeat_at
		  FROM machine_heartbeat_log
		 WHERE tenant_id = ?
		   AND heartbeat_at >= ?
		   AND heartbeat_at < ?
		 ORDER BY user_id, heartbeat_at`, "tenant_default", "2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z")
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plans = append(plans, detail)
	}
	joined := strings.Join(plans, "\n")
	if !strings.Contains(joined, "idx_heartbeat_log_tenant_at") && !strings.Contains(joined, "idx_heartbeat_log_tenant_user_at") {
		t.Fatalf("expected query plan to use a heartbeat tenant index, got:\n%s", joined)
	}
	if strings.Contains(joined, "SCAN machine_heartbeat_log") {
		t.Fatalf("heartbeat duration range must not scan the table, got:\n%s", joined)
	}
}

// TestLLMUsageReportAggregateQueriesUseReportIndices pins the P2-5 report
// indices: the per-user aggregation scans only the requested tenant/scope/
// hour slice instead of every day bucket the tenant retains.
func TestLLMUsageReportAggregateQueriesUseReportIndices(t *testing.T) {
	provider, _ := newPerfProviderAndStore(t)
	cases := []struct {
		name  string
		query string
		index string
	}{
		{
			name: "entries",
			query: "EXPLAIN QUERY PLAN SELECT entity_key, SUM(total_tokens) FROM llm_usage_report_entries " +
				"WHERE tenant_id = ? AND scope = ? AND hour = ? AND entity_key = lower(trim(entity_key)) GROUP BY entity_key",
			index: "idx_llm_usage_report_entries_scope",
		},
		{
			name: "sources",
			query: "EXPLAIN QUERY PLAN SELECT entity_key, kind, source_key, SUM(value) FROM llm_usage_report_sources " +
				"WHERE tenant_id = ? AND scope = ? AND hour = ? GROUP BY entity_key, kind, source_key",
			index: "idx_llm_usage_report_sources_scope",
		},
		{
			name: "provider_multipliers",
			query: "EXPLAIN QUERY PLAN SELECT DISTINCT entity_key, provider_id FROM llm_usage_report_provider_multipliers " +
				"WHERE tenant_id = ? AND scope = ? AND hour = ?",
			index: "idx_llm_usage_report_provider_multipliers_key",
		},
		{
			name: "provider_pricing",
			query: "EXPLAIN QUERY PLAN SELECT DISTINCT entity_key, provider_id FROM llm_usage_report_provider_pricing " +
				"WHERE tenant_id = ? AND scope = ? AND hour = ?",
			index: "idx_llm_usage_report_provider_pricing_key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := provider.Read.Query(tc.query, "tenant_default", store.LLMUsageReportScopeUser, store.LLMUsageReportHourTotal)
			if err != nil {
				t.Fatalf("explain query plan: %v", err)
			}
			defer rows.Close()
			var details []string
			for rows.Next() {
				var id, parent, notused int
				var detail string
				if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
					t.Fatalf("scan plan: %v", err)
				}
				details = append(details, detail)
			}
			joined := strings.Join(details, "\n")
			if !strings.Contains(joined, tc.index) {
				t.Fatalf("expected query plan to use %s, got:\n%s", tc.index, joined)
			}
			if strings.Contains(joined, "SCAN llm_usage_report_") {
				t.Fatalf("report aggregate must not full-scan the table, got:\n%s", joined)
			}
		})
	}
}

func BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat(b *testing.B) {
	_, st := newPerfProviderAndStore(b)
	ctx := store.WithTenant(context.Background(), "tenant_bench")
	now := time.Now().UTC()
	user := &store.User{
		ID: "u_bench", TenantID: "tenant_bench", Email: "bench@example.com",
		SN: "SN-BENCH", Status: "active", EnrollmentStatus: "approved",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Users.Create(ctx, user); err != nil {
		b.Fatalf("create user: %v", err)
	}
	usage := store.UserTokenUsage{InputTokens: 50000, OutputTokens: 12000, CachedInputTokens: 8000, CacheWriteTokens: 1000}
	if err := st.Sessions.RecordUserTokenUsageSnapshot(ctx, user.TenantID, "gui:m-bench", user.ID, usage, now); err != nil {
		b.Fatalf("seed baseline: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.Sessions.RecordUserTokenUsageSnapshot(ctx, user.TenantID, "gui:m-bench", user.ID, usage, now.Add(time.Duration(i)*time.Second)); err != nil {
			b.Fatalf("idle heartbeat: %v", err)
		}
	}
}

func TestMutateLLMServiceRegistry_IncrementalDiffPreservesSeqs(t *testing.T) {
	provider, _ := newPerfProviderAndStore(t)
	repo := NewLLMServiceRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	tenantID := "tenant_inc"
	settingsKey := "llm_service_registry"
	now := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)

	seedGrants := []store.Grant{
		{
			ID: "g1", UserID: "u1", Email: "u1@example.com", CreditsTotal: 1000, CreditsUsed: 10,
			CreatedAt: now,
			UsageEvents: []store.CreditUsageEvent{
				{OccurredAt: now, CreditsUsed: 10},
			},
		},
		{
			ID: "g2", UserID: "u2", Email: "u2@example.com", CreditsTotal: 2000, CreditsUsed: 0,
			CreatedAt: now,
		},
	}
	if err := repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{
			Document: `{"service_groups":[]}`,
			Grants:   seedGrants,
			Reservations: []store.BillingReservation{
				{RequestID: "req-1", UserID: "u1", Email: "u1@example.com", ServiceGroupIDs: []string{"sg1"}, Credits: 5, Status: "pending", CreatedAt: now},
			},
		}, nil
	}); err != nil {
		t.Fatalf("seed mutate: %v", err)
	}

	var g1SeqBefore, g2SeqBefore int64
	if err := provider.Read.QueryRow(`SELECT seq FROM llm_service_grants WHERE tenant_id = ? AND grant_id = 'g1'`, tenantID).Scan(&g1SeqBefore); err != nil {
		t.Fatalf("read g1 seq: %v", err)
	}
	if err := provider.Read.QueryRow(`SELECT seq FROM llm_service_grants WHERE tenant_id = ? AND grant_id = 'g2'`, tenantID).Scan(&g2SeqBefore); err != nil {
		t.Fatalf("read g2 seq: %v", err)
	}

	// Mutate only g1 (in-place!) and settle req-1 -> ledger entry; g2 must stay untouched at its original seq.
	if err := repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		state.Grants[0].CreditsUsed = 25
		state.Grants[0].UsageEvents = append(state.Grants[0].UsageEvents, store.CreditUsageEvent{OccurredAt: now.Add(time.Minute), CreditsUsed: 15})
		return &store.LLMServiceRegistryUpdate{
			Document:     state.Document,
			Grants:       state.Grants,
			Reservations: nil,
			Ledger: []store.BillingLedgerEntry{
				{RequestID: "req-1", UserID: "u1", Email: "u1@example.com", DeductedCredits: 15, CreatedAt: now.Add(time.Minute)},
			},
		}, nil
	}); err != nil {
		t.Fatalf("settle mutate: %v", err)
	}

	var g1SeqAfter, g2SeqAfter int64
	if err := provider.Read.QueryRow(`SELECT seq FROM llm_service_grants WHERE tenant_id = ? AND grant_id = 'g1'`, tenantID).Scan(&g1SeqAfter); err != nil {
		t.Fatalf("read g1 seq after: %v", err)
	}
	if err := provider.Read.QueryRow(`SELECT seq FROM llm_service_grants WHERE tenant_id = ? AND grant_id = 'g2'`, tenantID).Scan(&g2SeqAfter); err != nil {
		t.Fatalf("read g2 seq after: %v", err)
	}
	if g1SeqAfter != g1SeqBefore || g2SeqAfter != g2SeqBefore {
		t.Fatalf("expected in-place update preserving seqs (%d,%d), got (%d,%d)", g1SeqBefore, g2SeqBefore, g1SeqAfter, g2SeqAfter)
	}

	loaded, err := repo.LoadLLMServiceRegistry(ctx, tenantID, settingsKey)
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}
	if len(loaded.Grants) != 2 || loaded.Grants[0].CreditsUsed != 25 || len(loaded.Grants[0].UsageEvents) != 2 {
		t.Fatalf("unexpected loaded grants: %+v", loaded.Grants)
	}
	if len(loaded.Reservations) != 0 || len(loaded.Ledger) != 1 || loaded.Ledger[0].RequestID != "req-1" {
		t.Fatalf("unexpected reservations=%d ledger=%+v", len(loaded.Reservations), loaded.Ledger)
	}
}

func BenchmarkMutateLLMServiceRegistry_300Grants(b *testing.B) {
	provider, _ := newPerfProviderAndStore(b)
	repo := NewLLMServiceRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	tenantID := "tenant_bill_bench"
	settingsKey := "llm_service_registry"
	now := time.Now().UTC()

	grants := make([]store.Grant, 300)
	for i := range grants {
		events := make([]store.CreditUsageEvent, 10)
		for j := range events {
			events[j] = store.CreditUsageEvent{OccurredAt: now.Add(time.Duration(j) * time.Minute), CreditsUsed: 1.5}
		}
		grants[i] = store.Grant{
			ID: fmt.Sprintf("grant-%03d", i), UserID: fmt.Sprintf("u-%03d", i),
			Email: fmt.Sprintf("u%03d@example.com", i), CreditsTotal: 10000, CreditsUsed: 15,
			CreatedAt: now, UsageEvents: events,
		}
	}
	if err := repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(_ *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{Document: `{"service_groups":[]}`, Grants: grants}, nil
	}); err != nil {
		b.Fatalf("seed 300 grants: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqID := fmt.Sprintf("req-%d", i)
		if err := repo.MutateLLMServiceRegistry(ctx, tenantID, settingsKey, func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
			state.Grants[0].CreditsUsed += 1.0
			return &store.LLMServiceRegistryUpdate{
				Document:     state.Document,
				Grants:       state.Grants,
				Reservations: state.Reservations,
				Ledger: []store.BillingLedgerEntry{
					{RequestID: reqID, UserID: "u-000", Email: "u000@example.com", DeductedCredits: 1.0, CreatedAt: now},
				},
			}, nil
		}); err != nil {
			b.Fatalf("mutate %d: %v", i, err)
		}
	}
}
