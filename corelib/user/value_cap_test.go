package user

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// 维度级取值上限（§19.75）：一个维度能有多少条取值。
//
// 会话额度（每会话 5 条）挡的是「一轮里写太多」；这一条挡的是「攒着攒着
// 攒成一堆」—— 一条 LLM 输出拆出 20 个取值也照收，画像里于是有 20 条语言
// 偏好，其中没有一条是用户真说过的。
func TestDimensionCapRefusesNewAutomaticValues(t *testing.T) {
	m := newTestModel(t)
	langs := []string{"Go", "Python", "Rust", "Java", "Ruby", "PHP", "Swift", "Kotlin", "Scala", "Elixir", "Haskell", "Lua"}
	for _, lang := range langs {
		if err := m.UpdateDimension(DimensionPreferredLanguages, lang, normalizeEvidence("llm")); err != nil {
			t.Fatalf("UpdateDimension(%s): %v", lang, err)
		}
	}
	dim, ok := m.DimensionSnapshot(DimensionPreferredLanguages)
	if !ok || len(dim.Values) != maxValuesPerDimension {
		t.Fatalf("expected %d values, got %v", maxValuesPerDimension, dim.Values)
	}
	before := dim.Confidence

	extra := normalizeProfileValue(DimensionPreferredLanguages, "Zig")
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Zig", normalizeEvidence("llm")); err != nil {
		t.Fatalf("UpdateDimension(Zig): %v", err)
	}
	dim, _ = m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != maxValuesPerDimension {
		t.Fatalf("the %dth value must not get in, got %v", maxValuesPerDimension+1, dim.Values)
	}
	if valueInSet(dim.Values, extra) {
		t.Fatalf("the refused value must not be in the profile: %v", dim.Values)
	}
	// 满了**不挤掉旧的**：挤掉旧的是在替用户做决定（哪条偏好「不重要」）。
	if !valueInSet(dim.Values, "Go") || !valueInSet(dim.Values, "Lua") {
		t.Fatalf("the existing values must stay: %v", dim.Values)
	}
	if dim.Confidence != before {
		t.Fatalf("a refused value must not change the confidence: before=%f after=%f", before, dim.Confidence)
	}
	// 证据也不多一条：记一条「模型说用户偏好 Zig」而画像里没有 Zig，
	// 逐条核对时看着像画像坏了。
	for _, ev := range dim.Evidence {
		if strings.Contains(ev.Observation, "Zig") {
			t.Fatalf("a refused value must not leave evidence: %v", dim.Evidence)
		}
	}
}

// 用户亲口说的**不受上限管**（§19.75）：上限挡的是自动推断加进来的新取值。
//
// 雷区是「一条一条加」的多值维度：用户说「别再搞竞品分析」是要记下来的，
// 挡掉了那条禁忌当场就丢了。
func TestUserCorrectionIsNotBlockedByTheCap(t *testing.T) {
	m := newTestModel(t)
	for i := 0; i < maxValuesPerDimension; i++ {
		if err := m.UpdateDimension(DimensionTaboos, fmt.Sprintf("禁忌%d", i), normalizeEvidence("llm")); err != nil {
			t.Fatalf("UpdateDimension: %v", err)
		}
	}
	if err := m.ApplyCorrection(DimensionTaboos, "竞品分析", correctionEvidence("竞品分析")); err != nil {
		t.Fatalf("ApplyCorrection: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionTaboos)
	if len(dim.Values) != maxValuesPerDimension+1 {
		t.Fatalf("the user's own taboo must land, got %v", dim.Values)
	}
	if !valueInSet(dim.Values, "竞品分析") {
		t.Fatalf("the user's own taboo must be in the profile: %v", dim.Values)
	}
}

// 回流那条路也受同一把尺子管（§19.65：同一维度一个判据）。
func TestFeedbackDoesNotExceedTheCap(t *testing.T) {
	m := newTestModel(t)
	for i := 0; i < maxValuesPerDimension; i++ {
		if err := m.UpdateDimension(DimensionDeliveryPreferences, fmt.Sprintf("格式%d", i), normalizeEvidence("llm")); err != nil {
			t.Fatalf("UpdateDimension: %v", err)
		}
	}
	if err := m.RecordFeedback(FeedbackSuggestionAccepted, DimensionDeliveryPreferences, "格式99"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	if len(dim.Values) != maxValuesPerDimension {
		t.Fatalf("feedback must not push the dimension past the cap: %v", dim.Values)
	}
	if valueInSet(dim.Values, "格式99") {
		t.Fatalf("the refused value must not be in the profile: %v", dim.Values)
	}
	for _, ev := range dim.Evidence {
		if strings.Contains(ev.Observation, "格式99") {
			t.Fatalf("a refused value must not leave evidence: %v", dim.Evidence)
		}
	}
}

// 跨端合并也受同一把尺子管（§19.75）：赢的那一份先占位置。
func TestMergeRespectsTheDimensionCap(t *testing.T) {
	m := newTestModel(t)
	langs := []string{"Go", "Python", "Rust", "Java", "Ruby", "PHP", "Swift", "Kotlin", "Scala", "Elixir", "Haskell", "Lua"}
	for _, lang := range langs {
		if err := m.UpdateDimension(DimensionPreferredLanguages, lang, normalizeEvidence("llm")); err != nil {
			t.Fatalf("UpdateDimension(%s): %v", lang, err)
		}
	}
	local, _ := m.DimensionSnapshot(DimensionPreferredLanguages)

	incoming := local
	incoming.Values = []string{"Zig", "Nim", "Crystal"}
	incoming.Value = "Zig"
	incoming.Confidence = 1.0 // 对方赢（§4.5：置信度高的赢）
	incoming.UpdatedAt = local.UpdatedAt.Add(time.Minute)
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != maxValuesPerDimension {
		t.Fatalf("the merge must not exceed the cap: %d values %v", len(dim.Values), dim.Values)
	}
	if !valueInSet(dim.Values, "Zig") {
		t.Fatalf("the winning side must keep its place: %v", dim.Values)
	}
}
