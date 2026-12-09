package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// newLLMUsageReportTestRepo returns a usage-report repository backed by a
// fresh SQLite database.
func newLLMUsageReportTestRepo(t *testing.T) (store.LLMUsageReportRepository, *Provider) {
	t.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "usage-report.db"),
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
	return NewLLMUsageReportRepository(provider.Write, provider.Read), provider
}

func usageReportTestRow(day, scope, entity string, hour int, counters store.LLMUsageCounters) store.LLMUsageReportRow {
	return store.LLMUsageReportRow{Day: day, Scope: scope, EntityKey: entity, Hour: hour, Counters: counters}
}

// A row must come back exactly as it was written, including the counter maps
// and the provider fact sets that live in their own tables.
func TestLLMUsageReportRowsRoundTripThroughTheTables(t *testing.T) {
	repo, _ := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	counters := store.LLMUsageCounters{
		InputTokens:       10,
		OutputTokens:      5,
		TotalTokens:       15,
		CachedInputTokens: 2,
		CacheUsageSources: map[string]int64{"provider_reported": 3, "unavailable": 1},
		PricingSources:   map[string]int64{"provider": 4},
		InputCostRMB:     0.25,
		TotalCostRMB:     0.25,
		Credits:          1.5,
		Requests:         1,
		ProviderMultipliers: []store.LLMUsageProviderMultiplier{
			{ProviderID: "agnes", Multiplier: 1, MultiplierSource: "service_group"},
			{ProviderID: "agnes", Multiplier: 1, MultiplierSource: "provider"},
		},
		ProviderPricing: []store.LLMUsageProviderPricing{
			{ProviderID: "agnes", InputCreditsPer10K: 1, OutputCreditsPer10K: 2, InputRMBPer10K: 0.01, OutputRMBPer10K: 0.02},
		},
	}
	rows := []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeTotal, "", store.LLMUsageReportHourTotal, counters),
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, counters),
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", 3, counters),
	}
	if err := repo.ReplaceLLMUsageReportRows(ctx, store.DefaultTenantID, rows); err != nil {
		t.Fatalf("replace rows: %v", err)
	}
	got, err := repo.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	if len(got) != len(rows) {
		t.Fatalf("rows = %d, want %d", len(got), len(rows))
	}
	for _, row := range got {
		if row.Counters.InputTokens != counters.InputTokens || row.Counters.TotalTokens != counters.TotalTokens {
			t.Fatalf("scalar counters lost: %+v", row.Counters)
		}
		if row.Counters.CacheUsageSources["provider_reported"] != 3 || row.Counters.CacheUsageSources["unavailable"] != 1 {
			t.Fatalf("cache usage sources lost: %+v", row.Counters.CacheUsageSources)
		}
		if row.Counters.PricingSources["provider"] != 4 {
			t.Fatalf("pricing sources lost: %+v", row.Counters.PricingSources)
		}
		if len(row.Counters.ProviderMultipliers) != 2 {
			t.Fatalf("provider multipliers lost: %+v", row.Counters.ProviderMultipliers)
		}
		if len(row.Counters.ProviderPricing) != 1 {
			t.Fatalf("provider pricing lost: %+v", row.Counters.ProviderPricing)
		}
	}
}

// A merge may only touch the days it was given.
func TestLLMUsageReportMergeOnlyRewritesTheGivenDays(t *testing.T) {
	repo, _ := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	base := []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 1}),
		usageReportTestRow("2026-01-02", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 2}),
	}
	if err := repo.ReplaceLLMUsageReportRows(ctx, store.DefaultTenantID, base); err != nil {
		t.Fatalf("replace rows: %v", err)
	}
	err := repo.MergeLLMUsageReportDays(ctx, store.DefaultTenantID, []string{"2026-01-02"}, func(current []store.LLMUsageReportRow) ([]store.LLMUsageReportRow, error) {
		out := make([]store.LLMUsageReportRow, 0, len(current)+1)
		for _, row := range current {
			if row.Day == "2026-01-02" {
				row.Counters.InputTokens += 5
			}
			out = append(out, row)
		}
		return out, nil
	})
	if err != nil {
		t.Fatalf("merge days: %v", err)
	}
	got, err := repo.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	byDay := map[string]int64{}
	for _, row := range got {
		byDay[row.Day] = row.Counters.InputTokens
	}
	if byDay["2026-01-01"] != 1 {
		t.Fatalf("untouched day changed: %+v", byDay)
	}
	if byDay["2026-01-02"] != 7 {
		t.Fatalf("merged day = %d, want 7", byDay["2026-01-02"])
	}
}

// Two tenants must never see each other's rows.
func TestLLMUsageReportRowsAreIsolatedPerTenant(t *testing.T) {
	repo, _ := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	if err := repo.ReplaceLLMUsageReportRows(ctx, store.DefaultTenantID, []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 1}),
	}); err != nil {
		t.Fatalf("replace default rows: %v", err)
	}
	if err := repo.ReplaceLLMUsageReportRows(ctx, "bfs", []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "b@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 2}),
	}); err != nil {
		t.Fatalf("replace bfs rows: %v", err)
	}
	def, err := repo.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load default rows: %v", err)
	}
	if len(def) != 1 || def[0].EntityKey != "a@example.com" {
		t.Fatalf("default tenant rows = %+v", def)
	}
	bfs, err := repo.LoadLLMUsageReportRows(ctx, "bfs", store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load bfs rows: %v", err)
	}
	if len(bfs) != 1 || bfs[0].EntityKey != "b@example.com" {
		t.Fatalf("bfs tenant rows = %+v", bfs)
	}
}

// The per-user aggregate must equal the sum of the per-user day totals, and
// it must skip the addresses the document walk could never match.
func TestLLMUsageReportUserTotalsAggregateTheDayTotals(t *testing.T) {
	repo, _ := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	rows := []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{
			InputTokens: 10, TotalTokens: 10, Credits: 0.5, Requests: 1,
			CacheUsageSources: map[string]int64{"provider_reported": 3},
			ProviderMultipliers: []store.LLMUsageProviderMultiplier{{ProviderID: "agnes", Multiplier: 1, MultiplierSource: "provider"}},
		}),
		usageReportTestRow("2026-01-02", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{
			InputTokens: 7, TotalTokens: 7, Credits: 0.25, Requests: 1,
			CacheUsageSources: map[string]int64{"provider_reported": 2},
		}),
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "Mixed@Example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{
			InputTokens: 99, TotalTokens: 99,
		}),
		// The hourly rows must not be counted twice.
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", 3, store.LLMUsageCounters{
			InputTokens: 1000, TotalTokens: 1000,
		}),
	}
	if err := repo.ReplaceLLMUsageReportRows(ctx, store.DefaultTenantID, rows); err != nil {
		t.Fatalf("replace rows: %v", err)
	}
	totals, err := repo.AggregateLLMUsageUserTotals(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("aggregate user totals: %v", err)
	}
	got, ok := totals["a@example.com"]
	if !ok {
		t.Fatalf("a@example.com missing from the aggregate: %+v", totals)
	}
	if got.InputTokens != 17 || got.TotalTokens != 17 || got.Requests != 2 {
		t.Fatalf("aggregate = %+v, want 17 tokens over 2 requests", got)
	}
	if got.CacheUsageSources["provider_reported"] != 5 {
		t.Fatalf("aggregate cache usage sources = %+v, want 5", got.CacheUsageSources)
	}
	if len(got.ProviderMultipliers) != 1 {
		t.Fatalf("aggregate provider multipliers = %+v, want 1", got.ProviderMultipliers)
	}
	if _, ok := totals["Mixed@Example.com"]; ok {
		t.Fatal("an address that is not trimmed lower case must stay out of the aggregate")
	}
}

// The import is idempotent and removes the legacy settings row in the same
// transaction.
func TestLLMUsageReportImportIsIdempotentAndRemovesTheLegacyRow(t *testing.T) {
	repo, provider := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	if _, err := provider.Write.ExecContext(ctx,
		"INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?)",
		"llm_usage_reports_v1", "{}", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	imported, err := repo.LLMUsageReportImported(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("imported check: %v", err)
	}
	if imported {
		t.Fatal("a tenant that was never imported must not report as imported")
	}
	rows := []store.LLMUsageReportRow{
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 3}),
	}
	if err := repo.ImportLLMUsageReport(ctx, store.DefaultTenantID, "llm_usage_reports_v1", 2, rows); err != nil {
		t.Fatalf("import: %v", err)
	}
	imported, err = repo.LLMUsageReportImported(ctx, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("imported check: %v", err)
	}
	if !imported {
		t.Fatal("the import marker was not recorded")
	}
	var legacy string
	err = provider.Write.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key = ?", "llm_usage_reports_v1").Scan(&legacy)
	if err == nil {
		t.Fatalf("the legacy settings row survived the import: %q", legacy)
	}
	// A second import must not duplicate the rows.
	if err := repo.ImportLLMUsageReport(ctx, store.DefaultTenantID, "llm_usage_reports_v1", 2, rows); err != nil {
		t.Fatalf("second import: %v", err)
	}
	got, err := repo.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("rows = %d after a repeated import, want 1", len(got))
	}
}

// Days that fall out of the retention window are dropped whole.
func TestLLMUsageReportDeleteDaysBeforeDropsOnlyTheExpiredDays(t *testing.T) {
	repo, _ := newLLMUsageReportTestRepo(t)
	ctx := context.Background()
	rows := []store.LLMUsageReportRow{
		usageReportTestRow("2025-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 1}),
		usageReportTestRow("2026-01-01", store.LLMUsageReportScopeUser, "a@example.com", store.LLMUsageReportHourTotal, store.LLMUsageCounters{InputTokens: 2}),
	}
	if err := repo.ReplaceLLMUsageReportRows(ctx, store.DefaultTenantID, rows); err != nil {
		t.Fatalf("replace rows: %v", err)
	}
	removed, err := repo.DeleteLLMUsageReportDaysBefore(ctx, store.DefaultTenantID, "2026-01-01")
	if err != nil {
		t.Fatalf("delete days before: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	got, err := repo.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	if len(got) != 1 || got[0].Day != "2026-01-01" {
		t.Fatalf("rows after the prune = %+v", got)
	}
}
