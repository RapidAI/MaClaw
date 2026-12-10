package user

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRecordFeedbackSkipOnlyAddsEvidence(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.RecordFeedback(FeedbackSuggestionSkipped, "", "报表工具类建议"); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	// 一条跳过不是结论：不改值、不定雷区。
	if profile.WorkPatterns.Value != "" {
		t.Fatalf("a skip changed the dimension value: %q", profile.WorkPatterns.Value)
	}
	if profile.Taboos.Value != "" || len(profile.Taboos.Values) != 0 {
		t.Fatalf("a skip became a taboo: %q", profile.Taboos.DisplayValue())
	}
	if len(profile.WorkPatterns.Evidence) != 1 {
		t.Fatalf("expected one evidence entry, got %d", len(profile.WorkPatterns.Evidence))
	}
	if profile.WorkPatterns.Confidence <= 0 {
		t.Fatalf("expected a confidence nudge, got %f", profile.WorkPatterns.Confidence)
	}
}

func TestRecordFeedbackAcceptedFeedsWorkPatterns(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, "", "报表工具类建议"); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if profile.WorkPatterns.DisplayValue() == "" {
		t.Fatal("an accepted suggestion did not reach the work patterns dimension")
	}
}

func TestRecordFeedbackDirectCorrectionIsUserConfirmed(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.RecordFeedback(FeedbackDirectCorrection, DimensionCommunicationStyle, "先给结论"); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if !profile.CommunicationStyle.UserConfirmed {
		t.Fatal("a direct correction is not user-confirmed")
	}
	if profile.CommunicationStyle.Value != "先给结论" {
		t.Fatalf("value = %q", profile.CommunicationStyle.Value)
	}

	// 用户确认过的维度不会被自动推断覆盖。
	ev := Evidence{Observation: "inferred", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension(DimensionCommunicationStyle, "简短", ev); err != nil {
		t.Fatal(err)
	}
	if got := m.GetProfile().CommunicationStyle.Value; got != "先给结论" {
		t.Fatalf("inference overwrote the correction: %q", got)
	}
}
