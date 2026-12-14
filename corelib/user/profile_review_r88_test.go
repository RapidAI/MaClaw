package user

import (
	"path/filepath"
	"testing"
	"time"
)

func TestCollapseShadowRecordsSeparatesOwnersAndHandlesOutOfOrderTimezones(t *testing.T) {
	records := []ShadowRecord{
		{Kind: ShadowKindPromptProfile, OwnerID: "desktop-user", At: "2026-12-13T12:00:00+08:00", Payload: "偏好用 Go"},
		{Kind: ShadowKindPromptProfile, OwnerID: "desktop-user", At: "2026-12-13T03:00:00Z", Payload: "偏好用 Go"}, // 11:00+08 (earlier!)
		{Kind: ShadowKindPromptProfile, OwnerID: "telegram:42", At: "2026-12-13T05:00:00Z", Payload: "偏好用 Go"},  // 13:00+08 (other owner)
	}
	collapsed := CollapseShadowRecords(records)
	if len(collapsed) != 2 {
		t.Fatalf("expected 2 records (one per owner), got %d: %+v", len(collapsed), collapsed)
	}
	if collapsed[0].OwnerID != "desktop-user" || collapsed[0].Count != 2 {
		t.Fatalf("desktop-user record mismatch: %+v", collapsed[0])
	}
	if collapsed[0].FirstAt != "2026-12-13T03:00:00Z" {
		t.Fatalf("FirstAt = %q, want 2026-12-13T03:00:00Z (earlier instant)", collapsed[0].FirstAt)
	}
	if collapsed[0].At != "2026-12-13T12:00:00+08:00" {
		t.Fatalf("At = %q, want 2026-12-13T12:00:00+08:00 (later instant)", collapsed[0].At)
	}
	if collapsed[1].OwnerID != "telegram:42" || collapsed[1].Count != 1 {
		t.Fatalf("telegram:42 record mismatch: %+v", collapsed[1])
	}
}

func TestNormalizeRekeysValueClearedAt(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-time.Hour)

	// 1) MergeDimension / normalizeDimensionValues must rekey ValueClearedAt["golang"] -> "Go"
	// so a legacy tombstone clears canonical "Go".
	base := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner: %v", err)
	}
	defer m.Close()

	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Values:         []string{"Go", "Python"},
		Value:          "Go",
		Confidence:     0.8,
		UpdatedAt:      older,
		ValueUpdatedAt: map[string]time.Time{"Go": older, "Python": older},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	incoming := Dimension{
		Values:         []string{"Python"},
		Value:          "Python",
		Confidence:     0.8,
		UpdatedAt:      now,
		ValueUpdatedAt: map[string]time.Time{"Python": older},
		ValueClearedAt: map[string]time.Time{"golang": now},
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	got := m.GetProfile().PreferredLanguages
	for _, v := range got.Values {
		if v == "Go" {
			t.Fatalf("expected legacy tombstone 'golang' to clear 'Go', got values=%v cleared=%v", got.Values, got.ValueClearedAt)
		}
	}
	if _, ok := got.ValueClearedAt["Go"]; !ok {
		t.Fatalf("expected ValueClearedAt to be rekeyed to 'Go', got %v", got.ValueClearedAt)
	}

	// 2) migrateLegacyNormalization must also rekey ValueClearedAt even when Values is empty.
	legacy := Profile{
		PreferredLanguages: Dimension{
			ValueClearedAt: map[string]time.Time{"golang": now},
		},
	}
	if !migrateLegacyNormalization(&legacy) {
		t.Fatal("expected migrateLegacyNormalization to report changed for ValueClearedAt-only legacy alias")
	}
	if _, ok := legacy.PreferredLanguages.ValueClearedAt["Go"]; !ok {
		t.Fatalf("expected legacy ValueClearedAt rekeyed to 'Go', got %v", legacy.PreferredLanguages.ValueClearedAt)
	}
}

func TestMergeProfileIntoPropagatesPerValueTombstone(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	older := now.Add(-time.Hour)
	base := filepath.Join(t.TempDir(), "user_model.json")

	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatalf("NewModelForOwner(desktop): %v", err)
	}
	defer desktop.Close()
	if err := desktop.SetDimension(DimensionTaboos, Dimension{
		Values:         []string{"生成 PDF"},
		Value:          "生成 PDF",
		Confidence:     0.9,
		UpdatedAt:      older,
		ValueUpdatedAt: map[string]time.Time{"生成 PDF": older},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	taskProfile := Profile{
		Taboos: Dimension{
			UpdatedAt:      now,
			ValueClearedAt: map[string]time.Time{"生成 PDF": now},
		},
	}
	merged, err := desktop.MergeProfileInto(taskProfile)
	if err != nil {
		t.Fatalf("MergeProfileInto: %v", err)
	}
	if merged == 0 {
		t.Fatal("expected tombstone-only dimension to be merged")
	}
	p := desktop.GetProfile()
	if got := p.Taboos.DisplayValue(); got != "" {
		t.Fatalf("expected lifted taboo to clear desktop taboo, got %q", got)
	}
}
