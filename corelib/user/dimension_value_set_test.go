package user

import (
	"testing"
	"time"
)

// 老画像形态：多值维度只有 Value、Values 是空的（从旧 JSON 导入的）。
//
// 合并与更新都按 Values 走的话，那份 Value 就被丢掉了 —— 两个都是老画像的
// 机器一合并，那条维度直接变成空的：用户的「偏好 Go」当场消失，还没有
// 任何人说过话。
func TestMergeDimensionKeepsLegacyValueOnMultiDimension(t *testing.T) {
	m := newTestModel(t)
	legacy := Dimension{Value: "Go", Confidence: 0.7, UpdatedAt: time.Now()}
	if err := m.SetDimension(DimensionPreferredLanguages, legacy); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	incoming := Dimension{Value: "Go", Confidence: 0.7, UpdatedAt: time.Now()}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if dim.DisplayValue() != "Go" {
		t.Fatalf("value = %q, want %q: 老画像那条取值被合并抹空了", dim.DisplayValue(), "Go")
	}
	if len(dim.Values) != 1 || dim.Values[0] != "Go" {
		t.Fatalf("values = %v, want [Go]", dim.Values)
	}
}

// 同样的老画像形态：再来一条新偏好是**并集**，不是替换。
func TestUpdateDimensionKeepsLegacyValueOnMultiDimension(t *testing.T) {
	m := newTestModel(t)
	legacy := Dimension{Value: "Go", Confidence: 0.7, UpdatedAt: time.Now()}
	if err := m.SetDimension(DimensionPreferredLanguages, legacy); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Python", Evidence{
		Observation: "模型推断",
		Timestamp:   time.Now(),
		Source:      "llm",
	}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 2 {
		t.Fatalf("values = %v, want [Go Python]: 老画像那条取值被新证据挤掉了", dim.Values)
	}
}
