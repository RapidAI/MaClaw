package user

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStripLocalPathsFiltersValueUpdatedAtAndKeepsTombstones(t *testing.T) {
	now := time.Now()
	dim := Dimension{
		Value:  "Go",
		Values: []string{"Go", "别再改 D:/work/secret"},
		ValueUpdatedAt: map[string]time.Time{
			"Go":                 now,
			"别再改 D:/work/secret": now,
			"别再改/home/me/secret": now,
			"放到~/Desktop/secret": now,
		},
		Evidence: []Evidence{{Observation: "prefers Go", Timestamp: now, Source: "pattern"}},
	}
	cleaned, keep := StripLocalPaths(dim)
	if !keep {
		t.Fatal("expected clean dimension to be kept")
	}
	if len(cleaned.ValueUpdatedAt) != 1 {
		t.Fatalf("ValueUpdatedAt leaked local paths: %+v", cleaned.ValueUpdatedAt)
	}
	if _, ok := cleaned.ValueUpdatedAt["Go"]; !ok {
		t.Fatalf("clean key Go missing from ValueUpdatedAt: %+v", cleaned.ValueUpdatedAt)
	}

	// Only per-value tombstone remains (last value removed, no evidence) -> must still sync.
	tombOnly := Dimension{
		ValueClearedAt: map[string]time.Time{
			"Python":             now,
			"别再改 D:/work/secret": now,
		},
	}
	cleanedTomb, keepTomb := StripLocalPaths(tombOnly)
	if !keepTomb {
		t.Fatal("dimension with only ValueClearedAt tombstone must be kept for sync")
	}
	if len(cleanedTomb.ValueClearedAt) != 1 {
		t.Fatalf("ValueClearedAt leaked path key: %+v", cleanedTomb.ValueClearedAt)
	}
	if _, ok := cleanedTomb.ValueClearedAt["Python"]; !ok {
		t.Fatalf("expected Python tombstone to survive: %+v", cleanedTomb.ValueClearedAt)
	}
}

func TestResetDimensionAndIncomingClearDropValueUpdatedAt(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()

	ev := Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := m.ResetDimension(DimensionPreferredLanguages); err != nil {
		t.Fatal(err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.ValueUpdatedAt) != 0 {
		t.Fatalf("ResetDimension left stale ValueUpdatedAt: %+v", dim.ValueUpdatedAt)
	}

	// Incoming newer clear via MergeDimension must also drop ValueUpdatedAt & ValueClearedAt.
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Rust", ev); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	if err := m.MergeDimension(DimensionPreferredLanguages, Dimension{ClearedAt: &future, UpdatedAt: future}); err != nil {
		t.Fatal(err)
	}
	after, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(after.ValueUpdatedAt) != 0 || len(after.ValueClearedAt) != 0 {
		t.Fatalf("incoming clear left stale value maps: updated=%v cleared=%v", after.ValueUpdatedAt, after.ValueClearedAt)
	}
}

func TestEnglishLiftAndEnglishNegation(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后别用 Python 了")
	if got := tabooValues(t, m); len(got) != 1 {
		t.Fatalf("expected 1 taboo, got %v", got)
	}
	c.Analyze("you can use Python again")
	if got := tabooValues(t, m); len(got) != 0 {
		t.Fatalf("English lift failed to remove Python taboo: %v", got)
	}

	// English negations must not create positive preferences or expertise.
	m2, c2 := newNegationTestCollector(t)
	c2.Analyze("I don't use Python and never use Docker. I am not a senior developer.")
	p2 := m2.GetProfile()
	if got := p2.PreferredLanguages.DisplayValue(); got != "" {
		t.Fatalf("negated Python became preference: %q", got)
	}
	if got := p2.ToolPreferences.DisplayValue(); got != "" {
		t.Fatalf("negated Docker became tool preference: %q", got)
	}
	if got := p2.TechnicalLevel.DisplayValue(); got != "" {
		t.Fatalf("negated senior became technical level: %q", got)
	}

	// "not only" is affirmative, not a negation.
	m3, c3 := newNegationTestCollector(t)
	c3.Analyze("I use not only Python for scripting")
	p3 := m3.GetProfile()
	if got := p3.PreferredLanguages.DisplayValue(); !strings.Contains(got, "Python") {
		t.Fatalf("not only Python was wrongly treated as negated: %q", got)
	}
}

func TestClauseHeadAtHandlesRepeatedClauses(t *testing.T) {
	msg := "不要 Python，不要 Python"
	first := strings.Index(msg, "Python")
	second := strings.LastIndex(msg, "Python")
	if !hitNegatedAt(msg, first) || !hitNegatedAt(msg, second) {
		t.Fatalf("repeated clause lost negation: first=%v second=%v", hitNegatedAt(msg, first), hitNegatedAt(msg, second))
	}
}

func TestProfileDimensionCopiesValueClearedAtAndNormalizeRekeysTimes(t *testing.T) {
	now := time.Now()
	m := newTestModel(t)
	defer m.Close()

	// Deep copy check.
	p := Profile{
		Taboos: Dimension{
			ValueClearedAt: map[string]time.Time{"PDF": now},
		},
	}
	copied, ok := ProfileDimension(p, DimensionTaboos)
	if !ok {
		t.Fatal("ProfileDimension returned !ok")
	}
	copied.ValueClearedAt["Other"] = now
	if _, leaked := p.Taboos.ValueClearedAt["Other"]; leaked {
		t.Fatal("ProfileDimension shared ValueClearedAt map reference")
	}

	// Normalize rekeys ValueUpdatedAt & normalizes bare "go"/"sql".
	if got := normalizeLangName("go"); got != "Go" {
		t.Fatalf("normalizeLangName(go) = %q, want Go", got)
	}
	if got := normalizeLangName("sql"); got != "SQL" {
		t.Fatalf("normalizeLangName(sql) = %q, want SQL", got)
	}
	norm := normalizeDimensionValues(DimensionPreferredLanguages, Dimension{
		Value:          "golang",
		Values:         []string{"golang", "Go"},
		ValueUpdatedAt: map[string]time.Time{"golang": now},
	})
	if len(norm.Values) != 1 || norm.Values[0] != "Go" {
		t.Fatalf("normalized values = %v, want [Go]", norm.Values)
	}
	if _, ok := norm.ValueUpdatedAt["Go"]; !ok {
		t.Fatalf("ValueUpdatedAt was not rekeyed to Go: %+v", norm.ValueUpdatedAt)
	}
}

func TestSessionBudgetAllowsReinforcingExistingValueAtCap(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()
	c := NewCollector(m)
	ev := Evidence{Observation: "test", Timestamp: time.Now(), Source: "pattern"}

	for _, lang := range []string{"Go", "Python", "Rust", "Java", "C++"} {
		if !c.tryUpdate(DimensionPreferredLanguages, lang, ev) {
			t.Fatalf("failed to add %s", lang)
		}
	}
	// At cap (5), reinforcing an existing value must still succeed.
	if !c.tryUpdate(DimensionPreferredLanguages, "Go", ev) {
		t.Fatal("reinforcing already-recorded value Go was blocked at session cap")
	}
	// A 6th distinct value must still be blocked.
	if c.tryUpdate(DimensionPreferredLanguages, "SQL", ev) {
		t.Fatal("6th distinct value SQL should be blocked at session cap")
	}
}

func TestRecordFeedbackClearsStaleTombstone(t *testing.T) {
	m := newTestModel(t)
	defer m.Close()
	ev := Evidence{Observation: "test", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension(DimensionWorkPatterns, "先跑通", ev); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RemoveDimensionValue(DimensionWorkPatterns, "先跑通", ev); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "先跑通"); err != nil {
		t.Fatal(err)
	}
	dim, _ := m.DimensionSnapshot(DimensionWorkPatterns)
	if len(dim.ValueClearedAt) != 0 {
		t.Fatalf("RecordFeedback did not clear stale tombstone: %+v", dim.ValueClearedAt)
	}
}

func TestNewModelHandlesHashInDirectoryPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "user#1", "data")
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatalf("NewModel failed on path with #: %v", err)
	}
	defer m.Close()
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{Observation: "Go", Timestamp: time.Now(), Source: "pattern"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save failed on path with #: %v", err)
	}
}
