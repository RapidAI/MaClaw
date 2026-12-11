package user

import "testing"

// 回流信号落在**单值**维度上时，新旧两次的方向不同就是矛盾（§2.4 规矩三）：
// 要换值、要降置信度 —— 不能把新值静默丢掉，还让置信度往上走。
//
// 以前 RecordFeedback 的单值分支是 `else if dim.Value == ""`：第一次写下
// 之后，后面每一次回流的新值都被**静默丢掉**。画像说的还是那句老话，
// 置信度却比事实更自信。而「办事偏好」正是产品里唯一被回流信号写的
// 单值维度（接受/跳过建议 → 一句办事方式，§19.10）：用户接下过另一类
// 建议，画像里的办事方式却永远停在第一句。
func TestRecordFeedbackSwapsASingleValueTheNewSignalContradicts(t *testing.T) {
	m := newTestModel(t)

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "反复做的活交给定时任务"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionWorkPatterns)
	if got := dim.DisplayValue(); got != "反复做的活交给定时任务" {
		t.Fatalf("value = %q, want the first one", got)
	}
	first := dim.Confidence
	if first <= 0 {
		t.Fatalf("confidence = %f, want > 0", first)
	}

	// 方向变了：用户的办事方式不是刚才那一句。
	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "周报要带图表"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionWorkPatterns)
	if got := dim.DisplayValue(); got != "周报要带图表" {
		t.Fatalf("the contradicted value was kept: %q, want %q", got, "周报要带图表")
	}
	if dim.Confidence >= first {
		t.Fatalf("confidence = %f, want < %f —— 矛盾要降置信度", dim.Confidence, first)
	}
}

// 同方向的第二次回流是**加强**：值不变，置信度往上走。
//
// 这一条是上一条的护栏：矛盾要换值，同方向不能换 —— 两者判反了的话，
// 画像会跟着每一次回流横跳（§2.4 规矩三：矛盾才换值，补充不是矛盾）。
func TestRecordFeedbackKeepsASingleValueTheNewSignalAgreesWith(t *testing.T) {
	m := newTestModel(t)

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "反复做的活交给定时任务"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionWorkPatterns)
	first := dim.Confidence

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "反复做的活交给定时任务"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionWorkPatterns)
	if got := dim.DisplayValue(); got != "反复做的活交给定时任务" {
		t.Fatalf("value = %q, want it unchanged", got)
	}
	if dim.Confidence <= first {
		t.Fatalf("confidence = %f, want > %f", dim.Confidence, first)
	}
}

// 一条跳过不是结论：不改值、不定雷区，置信度照旧 +0.1（D15）。
//
// 这条是护栏：单值维度改成「矛盾就换值」之后，跳过不能跟着换 —— 跳过
// 连方向都不算（§10.4）。
func TestRecordFeedbackSkipLeavesTheSingleValueAlone(t *testing.T) {
	m := newTestModel(t)

	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionWorkPatterns, "先跑通"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionWorkPatterns)
	before := dim.Confidence

	if err := m.RecordFeedback(FeedbackSuggestionSkipped, DimensionWorkPatterns, "换一种"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionWorkPatterns)
	if got := dim.DisplayValue(); got != "先跑通" {
		t.Fatalf("a skip changed the value: %q", got)
	}
	if dim.Confidence <= before {
		t.Fatalf("confidence = %f, want > %f", dim.Confidence, before)
	}
}
