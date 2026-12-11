package user

import (
	"testing"
	"time"
)

// 回流信号落在多值维度上时，老画像那条取值不该被抹掉。
//
// 多值维度按「有效取值」算：老画像（从旧 JSON 导入的）只有 Value、Values
// 是空的 —— 合并与更新都按 Values 走的话，那份 Value 就被丢掉了。这个坑
// 在 UpdateDimension 与 MergeDimension 上都修过（dimensionValueSet），但
// 回流那条路（RecordFeedback）漏了：它直接拿 dim.Values 合并 —— 空表加
// 一个新值 = 只有新值，用户以前说的那条当场没了。
//
// 这一条对「交付偏好」尤其疼：回流信号（改产出 → deliverable_rewritten）
// 落在的正是多值维度。
func TestRecordFeedbackKeepsTheLegacyValueOnMultiDimension(t *testing.T) {
	m := newTestModel(t)
	legacy := Dimension{Value: "Markdown", Confidence: 0.7, UpdatedAt: time.Now()}
	if err := m.SetDimension(DimensionDeliveryPreferences, legacy); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	if err := m.RecordFeedback(FeedbackDeliverableRewritten, DimensionDeliveryPreferences, "Excel"); err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}

	dim, _ := m.DimensionSnapshot(DimensionDeliveryPreferences)
	values := dim.DisplayValue()
	if !containsValue(values, "Markdown") {
		t.Fatalf("values = %q, want it to keep %q —— 老画像那条取值被回流信号抹掉了", values, "Markdown")
	}
	if !containsValue(values, "Excel") {
		t.Fatalf("values = %q, want it to contain %q", values, "Excel")
	}
}

// containsValue 说一段拼接的取值里有没有这一条。
func containsValue(haystack string, needle string) bool {
	for _, part := range splitDisplayValues(haystack) {
		if part == needle {
			return true
		}
	}
	return false
}

// splitDisplayValues 把渲染出来的取值串拆开（多值维度用「、」连接）。
func splitDisplayValues(value string) []string {
	var out []string
	current := ""
	for _, r := range value {
		if r == '、' {
			out = append(out, current)
			current = ""
			continue
		}
		current += string(r)
	}
	out = append(out, current)
	return out
}
