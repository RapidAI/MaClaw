package httpapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

// usageReportTestSystem is a settings scope that can reach the usage-report
// tables, exactly like the application wiring does.
type usageReportTestSystem struct {
	store.SystemSettingsRepository
	reports store.LLMUsageReportRepository
}

func (s *usageReportTestSystem) LLMUsageReportRepository() store.LLMUsageReportRepository {
	return s.reports
}

// newUsageReportTestSystem returns a settings scope backed by a fresh SQLite
// database together with the store it reads and writes.
func newUsageReportTestSystem(t *testing.T) (*usageReportTestSystem, *store.Store) {
	t.Helper()
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               filepath.Join(t.TempDir(), "usage-report-httpapi.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  2,
		MaxReadIdleConns:  1,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	st := sqlite.NewStore(provider)
	return &usageReportTestSystem{SystemSettingsRepository: st.System, reports: st.LLMUsageReports}, st
}

// usageReportLegacyFixture builds a two-day document with one legacy-only RMB
// total, which is the shape the parser normalizes on load.
func usageReportLegacyFixture() *llmUsageReportsStore {
	doc := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{}}
	day := doc.ensureDay("2026-01-01")
	entry := day.ensureUser("a@example.com")
	entry.Totals = llmUsageCounters{
		InputTokens: 10, OutputTokens: 5, TotalTokens: 15,
		InputCostRMB: 0.5, TotalCostRMB: 0.5,
		CacheUsageSources: map[string]int64{"provider_reported": 3},
		ProviderMultipliers: []llmUsageProviderMultiplier{
			{ProviderID: "agnes", Multiplier: 1, MultiplierSource: "provider"},
		},
	}
	entry.Hours[3] = llmUsageCounters{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}
	day.Totals = llmUsageCounters{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, InputCostRMB: 0.5, TotalCostRMB: 0.5}

	day = doc.ensureDay("2026-01-02")
	entry = day.ensureUser("a@example.com")
	entry.Totals = llmUsageCounters{InputTokens: 7, OutputTokens: 3, TotalTokens: 10, InputCostRMB: 0.25, TotalCostRMB: 0.25}
	entry.Hours[4] = llmUsageCounters{InputTokens: 7, OutputTokens: 3, TotalTokens: 10}
	day.Totals = llmUsageCounters{InputTokens: 7, OutputTokens: 3, TotalTokens: 10, InputCostRMB: 0.25, TotalCostRMB: 0.25}
	return doc
}

// The legacy JSON document must be imported into the tables, and the settings
// row must be gone afterwards so the multi-megabyte blob is not kept around.
func TestLLMUsageReportsMigrateTheLegacyDocumentIntoTheTables(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}

	loaded, err := loadLLMUsageReports(ctx, system)
	if err != nil {
		t.Fatalf("load usage reports: %v", err)
	}
	if len(loaded.Days) != 2 {
		t.Fatalf("days = %d, want 2", len(loaded.Days))
	}
	entry := loaded.Days["2026-01-01"].Users["a@example.com"]
	if entry == nil || entry.Totals.InputTokens != 10 || entry.Totals.OutputTokens != 5 {
		t.Fatalf("imported entry = %+v", entry)
	}
	if entry.Totals.TotalCostRMB != 0.5 || entry.Totals.LegacyTotalCostRMB != 0 {
		t.Fatalf("imported legacy RMB total = %+v", entry.Totals)
	}
	if entry.Totals.CacheUsageSources["provider_reported"] != 3 {
		t.Fatalf("imported cache usage sources = %+v", entry.Totals.CacheUsageSources)
	}
	if len(entry.Totals.ProviderMultipliers) != 1 {
		t.Fatalf("imported provider multipliers = %+v", entry.Totals.ProviderMultipliers)
	}
	if entry.Hours[3].InputTokens != 10 {
		t.Fatalf("imported hourly bucket = %+v", entry.Hours[3])
	}
	// The legacy row must be gone: the reports now live in the tables.
	leftover, err := st.System.Get(ctx, llmUsageReportsKey)
	if err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if leftover != "" {
		t.Fatalf("the legacy settings row survived the migration: %d bytes", len(leftover))
	}
	// A second load must not import the document again.
	again, err := loadLLMUsageReports(ctx, system)
	if err != nil {
		t.Fatalf("second load: %v", err)
	}
	if len(again.Days) != 2 {
		t.Fatalf("days after the second load = %d, want 2", len(again.Days))
	}
}

// A flush may only rewrite the days the pending batch carries.
func TestLLMUsageReportsFlushOnlyRewritesTheTouchedDays(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if _, err := loadLLMUsageReports(ctx, system); err != nil {
		t.Fatalf("load usage reports: %v", err)
	}
	before, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{Days: []string{"2026-01-01"}})
	if err != nil {
		t.Fatalf("load untouched day: %v", err)
	}

	pending := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{}}
	day := pending.ensureDay("2026-01-02")
	entry := day.ensureUser("a@example.com")
	entry.Totals = llmUsageCounters{InputTokens: 4, TotalTokens: 4}
	entry.Hours[9] = llmUsageCounters{InputTokens: 4, TotalTokens: 4}
	if err := flushLLMUsageReports(ctx, system, pending); err != nil {
		t.Fatalf("flush: %v", err)
	}

	after, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{Days: []string{"2026-01-01"}})
	if err != nil {
		t.Fatalf("reload untouched day: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("untouched day row count = %d, want %d", len(after), len(before))
	}
	for i := range before {
		if before[i].Counters.InputTokens != after[i].Counters.InputTokens {
			t.Fatalf("untouched day changed: %+v -> %+v", before[i].Counters, after[i].Counters)
		}
	}
	merged, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{Days: []string{"2026-01-02"}, Scope: store.LLMUsageReportScopeUser})
	if err != nil {
		t.Fatalf("load merged day: %v", err)
	}
	var total int64
	for _, row := range merged {
		if row.Hour == store.LLMUsageReportHourTotal {
			total = row.Counters.InputTokens
		}
	}
	if total != 11 {
		t.Fatalf("merged day total = %d, want 11", total)
	}
	// The flush must never write the legacy document back.
	leftover, err := st.System.Get(ctx, llmUsageReportsKey)
	if err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if leftover != "" {
		t.Fatalf("the flush wrote the legacy document back: %d bytes", len(leftover))
	}
}

// The per-user view served from the tables must agree with the document walk
// it replaces.
func TestLLMUsageUserTotalsFromTheTablesMatchTheDocumentWalk(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	parsed, err := parseLLMUsageReportsRaw(string(raw))
	if err != nil {
		t.Fatalf("parse legacy document: %v", err)
	}
	want := llmUsageUserTotalsOf(parsed)
	got, err := llmUsageUserTotalsFromTables(ctx, system, system.reports, store.DefaultTenantID)
	if err != nil {
		t.Fatalf("user totals from tables: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("totals = %+v, want %+v", got, want)
	}
	for email, wantCounters := range want {
		gotCounters, ok := got[email]
		if !ok {
			t.Fatalf("email %q missing from the table totals", email)
		}
		if gotCounters.InputTokens != wantCounters.InputTokens ||
			gotCounters.OutputTokens != wantCounters.OutputTokens ||
			gotCounters.TotalTokens != wantCounters.TotalTokens ||
			gotCounters.Requests != wantCounters.Requests ||
			gotCounters.TotalCostRMB != wantCounters.TotalCostRMB ||
			gotCounters.LegacyTotalCostRMB != wantCounters.LegacyTotalCostRMB {
			t.Fatalf("email %q: tables=%+v walk=%+v", email, gotCounters, wantCounters)
		}
		if gotCounters.CacheUsageSources["provider_reported"] != wantCounters.CacheUsageSources["provider_reported"] {
			t.Fatalf("email %q: cache usage sources tables=%+v walk=%+v", email, gotCounters.CacheUsageSources, wantCounters.CacheUsageSources)
		}
		if len(gotCounters.ProviderMultipliers) != len(wantCounters.ProviderMultipliers) {
			t.Fatalf("email %q: provider multipliers tables=%+v walk=%+v", email, gotCounters.ProviderMultipliers, wantCounters.ProviderMultipliers)
		}
	}
}

// A tenant scope must use the tenant id of the billing ledger and the
// tenant-prefixed legacy settings key.
func TestLLMUsageReportScopeResolvesTheTenantAndTheLegacyKey(t *testing.T) {
	system, _ := newUsageReportTestSystem(t)
	tenantID, settingsKey := llmUsageReportScope(system)
	if tenantID != store.DefaultTenantID || settingsKey != llmUsageReportsKey {
		t.Fatalf("default scope = %q/%q", tenantID, settingsKey)
	}
	scoped := tenantScopedSystemSettings{tenantID: "bfs", base: system}
	tenantID, settingsKey = llmUsageReportScope(scoped)
	if tenantID != "bfs" || settingsKey != "tenant:bfs:"+llmUsageReportsKey {
		t.Fatalf("tenant scope = %q/%q", tenantID, settingsKey)
	}
	if llmUsageReportRepository(scoped) == nil {
		t.Fatal("the tenant scope must reach the usage-report repository")
	}
}

// Two tenants must keep separate usage reports.
func TestLLMUsageReportsAreIsolatedPerTenant(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy document: %v", err)
	}
	if err := st.System.Set(ctx, "tenant:bfs:"+llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("seed tenant row: %v", err)
	}
	scoped := tenantScopedSystemSettings{tenantID: "bfs", base: system}
	loaded, err := loadLLMUsageReports(ctx, scoped)
	if err != nil {
		t.Fatalf("load tenant usage reports: %v", err)
	}
	if len(loaded.Days) != 2 {
		t.Fatalf("tenant days = %d, want 2", len(loaded.Days))
	}
	defaultRows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load default rows: %v", err)
	}
	if len(defaultRows) != 0 {
		t.Fatalf("the default tenant must not see the rows of another tenant: %+v", defaultRows)
	}
	tenantRows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, "bfs", store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load tenant rows: %v", err)
	}
	if len(tenantRows) == 0 {
		t.Fatal("the tenant rows are missing")
	}
}

// The report handler must only load the days of the requested period.
func TestLLMUsageReportHandlerLoadsOnlyTheRequestedPeriod(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	doc := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{}}
	for _, day := range []string{"2026-01-01", "2026-01-02", "2026-02-01"} {
		entry := doc.ensureDay(day).ensureUser("a@example.com")
		entry.Totals = llmUsageCounters{InputTokens: 5, TotalTokens: 5, Requests: 1}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	loaded, err := loadLLMUsageReportsFiltered(ctx, system, llmUsageReportPeriodFilter("daily", "2026-01-02", "2026-01"))
	if err != nil {
		t.Fatalf("load filtered reports: %v", err)
	}
	if len(loaded.Days) != 1 {
		t.Fatalf("days = %d, want 1", len(loaded.Days))
	}
	if _, ok := loaded.Days["2026-01-02"]; !ok {
		t.Fatalf("the requested day is missing: %+v", loaded.Days)
	}
	monthly, err := loadLLMUsageReportsFiltered(ctx, system, llmUsageReportPeriodFilter("monthly", "2026-01-02", "2026-01"))
	if err != nil {
		t.Fatalf("load monthly reports: %v", err)
	}
	if len(monthly.Days) != 2 {
		t.Fatalf("monthly days = %d, want 2", len(monthly.Days))
	}
}

// The flush must keep working when the accumulator carries a whole day of
// hourly buckets.
func TestLLMUsageReportsFlushKeepsTheHourlyBuckets(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	reportedAt := time.Date(2026, 3, 4, 8, 30, 0, 0, time.UTC)
	pending := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{}}
	pending.addUsage(reportedAt, "a@example.com", nil, corelib.TokenUsageStat{
		InputTokens: 100, OutputTokens: 50, TotalTokens: 150, Requests: 1,
	}, 2, "provider-a")
	if err := flushLLMUsageReports(ctx, system, pending); err != nil {
		t.Fatalf("flush: %v", err)
	}
	rows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{Days: []string{"2026-03-04"}})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	var dayTotal, hourTotal int64
	for _, row := range rows {
		if row.Scope != store.LLMUsageReportScopeUser {
			continue
		}
		if row.Hour == store.LLMUsageReportHourTotal {
			dayTotal = row.Counters.InputTokens
			continue
		}
		hourTotal += row.Counters.InputTokens
	}
	if dayTotal != 100 || hourTotal != 100 {
		t.Fatalf("day total = %d, hour total = %d, want 100/100", dayTotal, hourTotal)
	}
}
