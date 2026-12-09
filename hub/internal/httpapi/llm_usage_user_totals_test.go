package httpapi

import (
	"context"
	"encoding/json"
	"testing"
)

// usageTotalsFixture builds a two-day document with one legacy-only RMB
// total, which is the shape the parser normalizes on load.
func usageTotalsFixture() *llmUsageReportsStore {
	return &llmUsageReportsStore{
		Version: llmUsageReportsVersion,
		Days: map[string]*llmUsageReportDay{
			"2026-01-01": {
				Users: map[string]*llmUsageReportEntry{
					"a@example.com": {Totals: llmUsageCounters{
						InputTokens: 10, OutputTokens: 5, TotalTokens: 15,
						InputCostRMB: 0.5, TotalCostRMB: 0.5,
					}},
					"b@example.com": {Totals: llmUsageCounters{
						InputTokens: 1, TotalTokens: 1,
					}},
					// The lookup key is always trimmed and lower-cased, so a
					// key that is not already in that form was never
					// reachable and must stay out of the totals.
					"Mixed@Example.com": {Totals: llmUsageCounters{
						InputTokens: 99, TotalTokens: 99,
					}},
				},
			},
			"2026-01-02": {
				Users: map[string]*llmUsageReportEntry{
					"a@example.com": {Totals: llmUsageCounters{
						InputTokens: 7, OutputTokens: 3, TotalTokens: 10,
						InputCostRMB: 0.25, TotalCostRMB: 0.25,
					}},
				},
			},
		},
	}
}

// llmUsageTotalsByWalkingDocument is the original per-user reduction: it
// walks the parsed document and sums the entry of the requested address.
func llmUsageTotalsByWalkingDocument(rep *llmUsageReportsStore, email string) llmUsageCounters {
	var totals llmUsageCounters
	if rep == nil {
		return totals
	}
	for _, day := range rep.Days {
		if day == nil || day.Users == nil {
			continue
		}
		if entry := day.Users[email]; entry != nil {
			addUsageCountersFromTotals(&totals, entry.Totals)
		}
	}
	return totals
}

// The per-user snapshot must agree with the document walk it replaces, for
// every address the walk could reach.
func TestLLMUsageUserTotalsMatchesTheDocumentWalk(t *testing.T) {
	fixture := usageTotalsFixture()
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseLLMUsageReportsRaw(string(raw))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	snapshot := llmUsageUserTotalsOf(parsed)
	for _, email := range []string{"a@example.com", "b@example.com", "mixed@example.com", "missing@example.com"} {
		want := llmUsageTotalsByWalkingDocument(parsed, email)
		got := snapshot[email]
		if got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens ||
			got.TotalTokens != want.TotalTokens || got.TotalCostRMB != want.TotalCostRMB ||
			got.LegacyTotalCostRMB != want.LegacyTotalCostRMB {
			t.Fatalf("email %q: snapshot=%+v walk=%+v", email, got, want)
		}
	}
	// A key that is not in trimmed lower case was never matched by the
	// walk, so it must not appear in the snapshot either.
	if _, ok := snapshot["mixed@example.com"]; ok {
		t.Fatal("a key that the document walk could never match must stay out of the snapshot")
	}
}

// After a flush published the snapshot, the service-account read must not
// read and parse the multi-MB row again.
func TestLLMUsageTotalsForUserUsesThePublishedSnapshotAfterAFlush(t *testing.T) {
	system := newTestLLMServiceSystemSettings()
	ctx := context.Background()
	dropLLMUsageUserTotals(llmRuntimeCacheKey(system))

	pending := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{
		"2026-01-02": {
			Users: map[string]*llmUsageReportEntry{
				"a@example.com": {Totals: llmUsageCounters{InputTokens: 7, OutputTokens: 3, TotalTokens: 10}},
			},
		},
	}}
	if err := flushLLMUsageReports(ctx, system, pending); err != nil {
		t.Fatalf("flush: %v", err)
	}
	system.ResetGetCounts()

	totals, err := llmUsageTotalsForUser(ctx, system, "a@example.com")
	if err != nil {
		t.Fatalf("totals: %v", err)
	}
	if totals.TotalTokens != 10 || totals.InputTokens != 7 {
		t.Fatalf("unexpected totals: %+v", totals)
	}
	if got := system.GetCount(llmUsageReportsKey); got != 0 {
		t.Fatalf("usage reports row read %d times after the flush published a snapshot, want 0", got)
	}
}

// A write that bypassed the flush path must drop the published snapshot, so
// the next read sees the replaced document instead of the old one.
func TestSaveLLMUsageReportsDropsThePublishedSnapshot(t *testing.T) {
	system := newTestLLMServiceSystemSettings()
	ctx := context.Background()
	key := llmRuntimeCacheKey(system)
	dropLLMUsageUserTotals(key)

	if err := saveLLMUsageReports(ctx, system, &llmUsageReportsStore{
		Version: llmUsageReportsVersion,
		Days: map[string]*llmUsageReportDay{
			"2026-01-02": {
				Users: map[string]*llmUsageReportEntry{
					"a@example.com": {Totals: llmUsageCounters{InputTokens: 4, TotalTokens: 4}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, ok := lookupLLMUsageUserTotals(key); ok {
		t.Fatal("saving the reports row must drop the published snapshot")
	}

	totals, err := llmUsageTotalsForUser(ctx, system, "a@example.com")
	if err != nil {
		t.Fatalf("totals: %v", err)
	}
	if totals.TotalTokens != 4 {
		t.Fatalf("unexpected totals after save: %+v", totals)
	}
}
