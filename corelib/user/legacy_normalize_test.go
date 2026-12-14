package user

import (
	"path/filepath"
	"testing"
	"time"
)

// 存量取值的归一（§19.77）的钉子。
//
// §19.44 那把归一尺子只管**新写入**的那些：升级前存着的「高级」「golang」
// 没人追溯过 —— 同一件事在画像里有两种写法：互斥档位判起来两边不算同一档，
// 语言的别名（「golang」与「Go」）也变成两条记录。
//
// 这一轮的判据：
//
//   - 归一用**同一把尺子**（§19.44 的 normalizeProfileValue）；
//   - **单值维度与多值维度都算**（存量多值维度同样从没被归一过）；
//   - **不刷新时间戳与置信度**：迁移不是新证据（§15.3）；
//   - **时刻表跟着改名**（§19.76）：取值改名了，时刻要跟着走；
//   - 落在**写**那条路上，只读诊断那条路不迁移（§19.61）。

// TestLegacySingleValueDimensionsGetNormalized：存量单值维度按同一把尺子归一。
func TestLegacySingleValueDimensionsGetNormalized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionTechnicalLevel, Dimension{
		Value:      "高级",
		Confidence: 0.8,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionTechnicalLevel)
	if dim.Value != "senior" {
		t.Fatalf("value = %q, want %q —— 存量单值维度没被归一", dim.Value, "senior")
	}
}

// TestLegacyMultiValueDimensionsGetNormalized：存量多值维度也按同一把尺子归一。
func TestLegacyMultiValueDimensionsGetNormalized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "golang",
		Values:     []string{"golang"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if dim.Value != "Go" {
		t.Fatalf("value = %q, want %q —— 存量多值维度没被归一", dim.Value, "Go")
	}
}

// TestTheLegacyNormalizationMergesTheDuplicates：归一后两条并成一条 —
// 「golang」与「Go」是同一件事，画像里只该有一条。
func TestTheLegacyNormalizationMergesTheDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:      "golang",
		Values:     []string{"golang", "Go"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 1 || dim.Values[0] != "Go" {
		t.Fatalf("values = %v, want just Go —— 归一后两条并成一条", dim.Values)
	}
}

// TestTheLegacyNormalizationKeepsTheValueTimestamp：取值改名了，时刻跟着走
// —— 否则那条取值在新名字下没有时刻（回落维度级），「三年前说的那条」在
// 改名那一刻又变成「刚说的」。
func TestTheLegacyNormalizationKeepsTheValueTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	at := time.Now().Add(-100 * 24 * time.Hour)
	writeLegacyDimension(t, path, DimensionPreferredLanguages, Dimension{
		Value:          "golang",
		Values:         []string{"golang"},
		Confidence:     0.6,
		UpdatedAt:      at,
		ValueUpdatedAt: map[string]time.Time{"golang": at},
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	got, ok := dim.ValueUpdatedAt["Go"]
	if !ok || got.IsZero() {
		t.Fatalf("value timestamps = %v, want Go to carry the renamed value's timestamp", dim.ValueUpdatedAt)
	}
	if !got.Equal(at) {
		t.Fatalf("Go timestamp = %v, want %v —— 时刻要跟着改名一起走", got, at)
	}
}

// TestTheLegacyNormalizationKeepsConfidenceAndTimestamp：迁移不是新证据 ——
// 置信度与时间戳一个字都不动。
func TestTheLegacyNormalizationKeepsConfidenceAndTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	updated := time.Now().Add(-50 * 24 * time.Hour)
	writeLegacyDimension(t, path, DimensionTechnicalLevel, Dimension{
		Value:      "高级",
		Confidence: 0.8,
		UpdatedAt:  updated,
	})

	m, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer m.Close()

	dim, _ := m.DimensionSnapshot(DimensionTechnicalLevel)
	if dim.Confidence != 0.8 {
		t.Fatalf("confidence = %v, want 0.8 —— 迁移不是新证据", dim.Confidence)
	}
	if !dim.UpdatedAt.Equal(updated) {
		t.Fatalf("updated_at = %v, want %v —— 迁移不能给老取值续命", dim.UpdatedAt, updated)
	}
}

// TestTheLegacyNormalizationIsIdempotent：归一一次之后不再归一（不然每次
// 启动都白白重写一遍）。
func TestTheLegacyNormalizationIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user_model.json")
	writeLegacyDimension(t, path, DimensionTechnicalLevel, Dimension{
		Value:      "高级",
		Confidence: 0.8,
		UpdatedAt:  time.Now(),
	})

	first, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	firstDim, _ := first.DimensionSnapshot(DimensionTechnicalLevel)
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := NewModel(path)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	defer second.Close()
	secondDim, _ := second.DimensionSnapshot(DimensionTechnicalLevel)

	if firstDim.Value != secondDim.Value || firstDim.Confidence != secondDim.Confidence {
		t.Fatalf("first = %q/%v, second = %q/%v —— 归一不幂等",
			firstDim.Value, firstDim.Confidence, secondDim.Value, secondDim.Confidence)
	}
	stored := readStoredDimension(t, path, DimensionTechnicalLevel)
	if stored.Value != "senior" {
		t.Fatalf("stored value = %q, want %q —— 归一没有落盘", stored.Value, "senior")
	}
}
