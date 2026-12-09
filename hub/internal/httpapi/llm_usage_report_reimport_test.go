package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A tenant that has rows but no legacy document must keep them. The import
// used to clear every row of the tenant when it found no document, so a
// tenant whose rows were written by a flush lost its whole history.
func TestLLMUsageReportImportKeepsTheStoredRowsWithoutALegacyDocument(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	seed := []store.LLMUsageReportRow{{
		Day:       "2026-01-01",
		Scope:     store.LLMUsageReportScopeUser,
		EntityKey: "a@example.com",
		Hour:      store.LLMUsageReportHourTotal,
		Counters:  store.LLMUsageCounters{InputTokens: 5, Requests: 1},
	}}
	if err := st.LLMUsageReports.ImportLLMUsageReport(ctx, store.DefaultTenantID, "", 0, seed); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := ensureLLMUsageReportsImported(ctx, system, st.LLMUsageReports, store.DefaultTenantID); err != nil {
		t.Fatalf("ensure imported: %v", err)
	}
	rows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Counters.InputTokens != 5 {
		t.Fatalf("rows = %+v, want the seeded row", rows)
	}
}

// A legacy document that lands after the tenant already has rows must be
// merged into them. The document and the stored rows describe the same usage
// stream and neither is a superset of the other, so the counters add up.
func TestLLMUsageReportImportMergesALateLegacyDocument(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	seed := []store.LLMUsageReportRow{{
		Day:       "2026-01-01",
		Scope:     store.LLMUsageReportScopeUser,
		EntityKey: "a@example.com",
		Hour:      store.LLMUsageReportHourTotal,
		Counters:  store.LLMUsageCounters{InputTokens: 99, TotalTokens: 99, Requests: 1},
	}}
	if err := st.LLMUsageReports.ImportLLMUsageReport(ctx, store.DefaultTenantID, "", 0, seed); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("store legacy document: %v", err)
	}
	if err := ensureLLMUsageReportsImported(ctx, system, st.LLMUsageReports, store.DefaultTenantID); err != nil {
		t.Fatalf("ensure imported: %v", err)
	}
	rows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	var merged *store.LLMUsageReportRow
	days := map[string]bool{}
	for i := range rows {
		days[rows[i].Day] = true
		if rows[i].Day == "2026-01-01" && rows[i].Hour == store.LLMUsageReportHourTotal && rows[i].Scope == store.LLMUsageReportScopeUser {
			merged = &rows[i]
		}
	}
	if merged == nil {
		t.Fatalf("the merged row is gone: %+v", rows)
	}
	// The stored 99 input tokens plus the legacy 10 must both be there.
	if merged.Counters.InputTokens != 109 {
		t.Fatalf("merged input tokens = %d, want 109", merged.Counters.InputTokens)
	}
	if merged.Counters.TotalTokens != 114 {
		t.Fatalf("merged total tokens = %d, want 114", merged.Counters.TotalTokens)
	}
	if !days["2026-01-02"] {
		t.Fatalf("the late legacy document was not imported: days = %+v", days)
	}
	// The legacy document is gone, so the flush does not re-parse it.
	legacyRaw, err := system.Get(ctx, llmUsageReportsKey)
	if err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if legacyRaw != "" {
		t.Fatalf("the legacy document survived the import: %d bytes", len(legacyRaw))
	}
}

// The hourly counters are padded to a full day, so most of them are zero.
// Storing them would multiply the rows of every entity by the number of
// hours. A missing hour must read back as zero.
func TestLLMUsageReportSkipsTheZeroHours(t *testing.T) {
	system, st := newUsageReportTestSystem(t)
	ctx := context.Background()
	legacy := usageReportLegacyFixture()
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	if err := st.System.Set(ctx, llmUsageReportsKey, string(raw)); err != nil {
		t.Fatalf("store legacy document: %v", err)
	}
	if _, err := loadLLMUsageReports(ctx, system); err != nil {
		t.Fatalf("load usage reports: %v", err)
	}
	rows, err := st.LLMUsageReports.LoadLLMUsageReportRows(ctx, store.DefaultTenantID, store.LLMUsageReportRowFilter{})
	if err != nil {
		t.Fatalf("load rows: %v", err)
	}
	hourly := 0
	for _, row := range rows {
		if row.Hour < 0 {
			continue
		}
		hourly++
		if llmUsageCountersIsZero(row.Counters) {
			t.Fatalf("a zero hour was stored: %+v", row)
		}
	}
	if hourly != 2 {
		t.Fatalf("hourly rows = %d, want 2", hourly)
	}
	// The document rebuilds to the same counters: a missing hour is zero.
	loaded, err := loadLLMUsageReports(ctx, system)
	if err != nil {
		t.Fatalf("load usage reports again: %v", err)
	}
	entry := loaded.Days["2026-01-01"].Users["a@example.com"]
	if entry == nil {
		t.Fatalf("the user entry is gone: %+v", loaded.Days["2026-01-01"])
	}
	if len(entry.Hours) != 24 {
		t.Fatalf("hours = %d, want 24", len(entry.Hours))
	}
	if entry.Hours[3].InputTokens != 10 || entry.Hours[4].InputTokens != 0 {
		t.Fatalf("hours = %+v", entry.Hours)
	}
}
