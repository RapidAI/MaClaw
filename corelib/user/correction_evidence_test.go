package user

import (
	"strings"
	"testing"
)

// 纠正这条路留下的证据必须是**用户原话 + 信号来源**，
// 而不是变更层自己合成的 "User explicitly set to: X"（§19.71）。
//
// 以前 `ApplyCorrection` 收下 evidence 却不用（雷区那条路用，非雷区不用），
// 画像里只剩一句自己合成的话：这条结论是从哪来的，看不出来。
func TestApplyCorrectionKeepsTheCallersEvidence(t *testing.T) {
	m := newTestModel(t)
	want := Evidence{
		Observation: "用户明确纠正: 以后用 Go",
		Source:      "correction",
	}
	if err := m.ApplyCorrection(DimensionPreferredLanguages, "Go", want); err != nil {
		t.Fatalf("ApplyCorrection: %v", err)
	}
	dim, ok := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !ok {
		t.Fatal("dimension snapshot missing")
	}
	found := false
	for _, ev := range dim.Evidence {
		if strings.Contains(ev.Observation, "User explicitly set to") {
			t.Fatalf("the synthetic evidence replaced the user's own words: %q", ev.Observation)
		}
		if ev.Observation == want.Observation && ev.Source == want.Source {
			found = true
		}
		if ev.Timestamp.IsZero() {
			t.Fatalf("the evidence carries no timestamp: %+v", ev)
		}
	}
	if !found {
		t.Fatalf("the caller's evidence did not land: %+v", dim.Evidence)
	}
}

// 回流里的直接纠正也要留下「信号来源是 feedback」——
// 采集来的纠正与回流来的纠正，画像里要分得清。
func TestRecordFeedbackDirectCorrectionKeepsTheFeedbackSource(t *testing.T) {
	m := newTestModel(t)
	if err := m.RecordFeedback(FeedbackDirectCorrection, DimensionPreferredLanguages, "Go"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Evidence) == 0 {
		t.Fatal("the correction left no evidence")
	}
	last := dim.Evidence[len(dim.Evidence)-1]
	if last.Source != "feedback" {
		t.Fatalf("evidence source = %q, want feedback", last.Source)
	}
	if strings.Contains(last.Observation, "User explicitly set to") {
		t.Fatalf("the synthetic evidence replaced the signal: %q", last.Observation)
	}
}

// 采集端那句「以后用 Go，别用 Python」要留下用户原话。
func TestCollectorCorrectionKeepsTheUserWords(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)
	c.Analyze("以后用 Go，别用 Python")
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	found := false
	for _, ev := range dim.Evidence {
		if ev.Source == "correction" && strings.Contains(ev.Observation, "用户明确纠正") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the user's own words are not in the evidence: %+v", dim.Evidence)
	}
}

// 没给证据的老调用方仍然要留下一条出处 —— 证据不能空着，
// 一条没有出处的结论比一条出处不对的结论更难查。
func TestCorrectDimensionWithoutEvidenceStillRecordsOne(t *testing.T) {
	m := newTestModel(t)
	if err := m.CorrectDimension(DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCommunicationStyle)
	if len(dim.Evidence) == 0 {
		t.Fatal("a user-confirmed value must carry evidence")
	}
	if strings.TrimSpace(dim.Evidence[0].Observation) == "" {
		t.Fatalf("the evidence has no observation: %+v", dim.Evidence[0])
	}
	if dim.Evidence[0].Timestamp.IsZero() {
		t.Fatalf("the evidence carries no timestamp: %+v", dim.Evidence[0])
	}
}
