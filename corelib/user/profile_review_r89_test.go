package user

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFlushBatchDoesNotResurrectClearedDimensionOrRemovedValue(t *testing.T) {
	model, err := NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	t.Cleanup(func() { _ = model.Close() })

	c := NewCollector(model)
	now := time.Now()
	older := now.Add(-5 * time.Minute)
	newer := now.Add(5 * time.Minute)

	// Seed preferred_languages with Go and Python, then remove Python and reset communication_style.
	if err := model.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{Observation: "seed", Timestamp: older, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateDimension(DimensionPreferredLanguages, "Python", Evidence{Observation: "seed", Timestamp: older, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if err := model.ApplyCorrection(DimensionCommunicationStyle, "简洁直接", Evidence{Observation: "seed", Timestamp: older, Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if err := model.ResetDimension(DimensionCommunicationStyle); err != nil {
		t.Fatal(err)
	}
	if _, err := model.RemoveDimensionValue(DimensionPreferredLanguages, "Python", Evidence{Observation: "remove", Timestamp: now, Source: "settings"}); err != nil {
		t.Fatal(err)
	}

	// Queue an older observation spoken BEFORE the user cleared/removed those entries.
	c.RestoreBatchQueue([]BatchObservation{{Message: "我平时写 Python，说话简短点", Timestamp: older}})
	applied, err := c.FlushBatch(func(string) (string, error) {
		return "communication_style: 简洁直接\npreferred_languages: Python, Rust", nil
	})
	if err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}
	// Only Rust (untombstoned) should be applied; communication_style and Python must NOT resurrect.
	if applied != 1 {
		t.Fatalf("FlushBatch applied = %d, want 1 (only Rust)", applied)
	}
	p := model.GetProfile()
	if strings.TrimSpace(p.CommunicationStyle.DisplayValue()) != "" {
		t.Fatalf("cleared communication_style resurrected: %q", p.CommunicationStyle.DisplayValue())
	}
	langs := p.PreferredLanguages.DisplayValue()
	if !strings.Contains(langs, "Go") {
		t.Fatalf("existing Go should stay intact: %q", langs)
	}
	if strings.Contains(langs, "Python") {
		t.Fatalf("removed Python resurrected: %q", langs)
	}
	if !strings.Contains(langs, "Rust") {
		t.Fatalf("new value Rust was dropped: %q", langs)
	}

	// A genuinely NEW observation spoken AFTER the clear must still be learned.
	c.RestoreBatchQueue([]BatchObservation{{Message: "以后请直接给结论", Timestamp: newer}})
	applied, err = c.FlushBatch(func(string) (string, error) {
		return "communication_style: 先给结论", nil
	})
	if err != nil {
		t.Fatalf("FlushBatch newer: %v", err)
	}
	if applied != 1 {
		t.Fatalf("newer observation after clear should apply, got %d", applied)
	}
	p2 := model.GetProfile()
	if got := p2.CommunicationStyle.DisplayValue(); !strings.Contains(got, "先给结论") {
		t.Fatalf("expected communication_style updated after clear, got %q", got)
	}
}

func TestRemovingLastConfirmedMultiValueUnlocksFutureLearning(t *testing.T) {
	model, err := NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	t.Cleanup(func() { _ = model.Close() })

	now := time.Now()
	if err := model.ApplyCorrection(DimensionPreferredLanguages, "Python", Evidence{Observation: "seed", Timestamp: now.Add(-time.Minute), Source: "user"}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.RemoveDimensionValue(DimensionPreferredLanguages, "Python", Evidence{Observation: "remove", Timestamp: now, Source: "settings"}); err != nil {
		t.Fatal(err)
	}
	snap, ok := model.DimensionSnapshot(DimensionPreferredLanguages)
	if !ok {
		t.Fatal("missing preferred_languages snapshot")
	}
	if snap.UserConfirmed || snap.Confidence != 0 {
		t.Fatalf("emptied multi-value dimension stayed locked: user_confirmed=%v confidence=%v", snap.UserConfirmed, snap.Confidence)
	}
	if err := model.UpdateDimension(DimensionPreferredLanguages, "Rust", Evidence{Observation: "later", Timestamp: now.Add(time.Minute), Source: "pattern"}); err != nil {
		t.Fatal(err)
	}
	p := model.GetProfile()
	if got := p.PreferredLanguages.DisplayValue(); got != "Rust" {
		t.Fatalf("expected Rust learned after last confirmed value removed, got %q", got)
	}
}

func TestParseProfileSyncDocumentNormalizesAndHonorsTombstones(t *testing.T) {
	now := time.Now().UTC()
	earlier := now.Add(-10 * time.Minute)
	raw := []byte(`{
		"scope": "desktop-user",
		"dimensions": {
			"preferred_languages": {
				"values": ["golang", "python"],
				"confidence": 0.9,
				"user_confirmed": true,
				"updated_at": "` + earlier.Format(time.RFC3339) + `",
				"value_updated_at": {
					"golang": "` + earlier.Format(time.RFC3339) + `",
					"python": "` + earlier.Format(time.RFC3339) + `"
				},
				"value_cleared_at": {
					"python": "` + now.Format(time.RFC3339) + `"
				}
			},
			"communication_style": {
				"value": "旧风格",
				"confidence": 0.8,
				"updated_at": "` + earlier.Format(time.RFC3339) + `",
				"cleared_at": "` + now.Format(time.RFC3339) + `"
			}
		}
	}`)

	p, err := ParseProfileSyncDocument(raw)
	if err != nil {
		t.Fatalf("ParseProfileSyncDocument: %v", err)
	}
	if got := p.CommunicationStyle.DisplayValue(); got != "" {
		t.Fatalf("cleared dimension leaked through ParseProfileSyncDocument: %q", got)
	}
	langs := p.PreferredLanguages.DisplayValue()
	if langs != "Go" {
		t.Fatalf("expected normalized Go with tombstoned Python stripped, got %q", langs)
	}
	prompt := FormatProfileForPrompt(p)
	if !strings.Contains(prompt, "Go") || strings.Contains(prompt, "Python") || strings.Contains(prompt, "旧风格") {
		t.Fatalf("unexpected formatted prompt: %q", prompt)
	}
}

func TestStripLocalPathsClearsGhostConfirmedStateWhenAllValuesStripped(t *testing.T) {
	now := time.Now()
	dim := Dimension{
		Value:          "重构 D:/work/secret",
		Values:         []string{"重构 D:/work/secret"},
		Confidence:     1.0,
		UserConfirmed:  true,
		ValueUpdatedAt: map[string]time.Time{"重构 D:/work/secret": now},
		Evidence: []Evidence{
			{Observation: "用户明确纠正: 重构项目", Timestamp: now, Source: "correction"},
		},
	}
	cleaned, keep := StripLocalPaths(dim)
	if !keep {
		t.Fatal("expected clean evidence to keep dimension for sync compatibility")
	}
	if cleaned.DisplayValue() != "" {
		t.Fatalf("expected path value stripped, got %q", cleaned.DisplayValue())
	}
	if cleaned.UserConfirmed || cleaned.Confidence != 0 || len(cleaned.ValueUpdatedAt) != 0 {
		t.Fatalf("ghost confirmed metadata survived after stripping all values: %+v", cleaned)
	}
}

func TestMultiValueCaseVariantRefreshesValueUpdatedAtAcrossWritePaths(t *testing.T) {
	oldAt := time.Now().Add(-170 * 24 * time.Hour)
	newAt := time.Now().Add(-time.Minute)

	// 1) UpdateDimension: lowercase "pdf" must refresh existing "PDF" ValueUpdatedAt.
	m1 := newTestModel(t)
	if err := m1.SetDimension(DimensionDeliveryPreferences, Dimension{
		Value:          "PDF",
		Values:         []string{"PDF"},
		Confidence:     0.6,
		UpdatedAt:      oldAt,
		ValueUpdatedAt: map[string]time.Time{"PDF": oldAt},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m1.UpdateDimension(DimensionDeliveryPreferences, "pdf", Evidence{
		Observation: "user asked for pdf",
		Timestamp:   time.Now(),
		Source:      "llm",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim1, _ := m1.DimensionSnapshot(DimensionDeliveryPreferences)
	if got := dim1.ValueUpdatedAt["PDF"]; !got.After(oldAt) {
		t.Fatalf("UpdateDimension(pdf) did not refresh PDF ValueUpdatedAt: %v (old=%v)", got, oldAt)
	}

	// 2) RecordFeedback: lowercase "pdf" must refresh existing "PDF" ValueUpdatedAt.
	m2 := newTestModel(t)
	if err := m2.SetDimension(DimensionDeliveryPreferences, Dimension{
		Value:          "PDF",
		Values:         []string{"PDF"},
		Confidence:     0.6,
		UpdatedAt:      oldAt,
		ValueUpdatedAt: map[string]time.Time{"PDF": oldAt},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m2.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "pdf"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim2, _ := m2.DimensionSnapshot(DimensionDeliveryPreferences)
	if got := dim2.ValueUpdatedAt["PDF"]; !got.After(oldAt) {
		t.Fatalf("RecordFeedback(pdf) did not refresh PDF ValueUpdatedAt: %v (old=%v)", got, oldAt)
	}

	// 3) MergeDimension: remote lowercase "pdf" (or unstamped UpdatedAt) must refresh "PDF"
	// without falsely extending an unrelated unstamped old local value.
	m3 := newTestModel(t)
	if err := m3.SetDimension(DimensionDeliveryPreferences, Dimension{
		Value:          "PDF",
		Values:         []string{"PDF", "Word"},
		Confidence:     0.6,
		UpdatedAt:      oldAt,
		ValueUpdatedAt: map[string]time.Time{"PDF": oldAt},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	remote := Dimension{
		Value:          "pdf",
		Values:         []string{"pdf"},
		Confidence:     0.7,
		UpdatedAt:      newAt,
		ValueUpdatedAt: map[string]time.Time{"pdf": newAt},
	}
	if err := m3.MergeDimension(DimensionDeliveryPreferences, remote); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim3, _ := m3.DimensionSnapshot(DimensionDeliveryPreferences)
	if got := dim3.ValueUpdatedAt["PDF"]; !got.Equal(newAt) {
		t.Fatalf("MergeDimension(pdf) did not refresh PDF ValueUpdatedAt: got %v, want %v", got, newAt)
	}
	if got := dim3.ValueUpdatedAt["Word"]; !got.Equal(oldAt) {
		t.Fatalf("MergeDimension falsely extended unstamped local Word ValueUpdatedAt: got %v, want %v", got, oldAt)
	}
}
