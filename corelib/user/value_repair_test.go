package user

import (
	"path/filepath"
	"strings"
	"testing"
)

// 老画像里**整串塞进去的取值**要在载入时拆开（§19.75）。
//
// 「一条取值就是一条」（§19.72）之后新写入的都是分开的，但已经存进去的那些
// 没人回溯处理 —— 于是画像里那条「Go, Python」还在，之后再写「Python」就
// 变成两条（同一件事记了两遍），互斥档位也会被整串当成一档（§19.64）。
func TestLegacyCompositeValueIsSplitOnLoad(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(base)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	// 老画像的形状：多值维度只有一个 Value，值是整串。
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{Value: "Go, Python", Confidence: 0.6}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := NewModel(base)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	dim, ok := reopened.DimensionSnapshot(DimensionPreferredLanguages)
	if !ok {
		t.Fatal("the dimension is gone")
	}
	if len(dim.Values) != 2 || dim.Values[0] != "Go" || dim.Values[1] != "Python" {
		t.Fatalf("the composite value must be split into two, got %v", dim.Values)
	}
	if dim.Value != "Go" {
		t.Fatalf("the primary value must be the first one, got %q", dim.Value)
	}

	// 拆完要落盘：再开一次还是分开的（不然每次载入都要修一遍）。
	if err := reopened.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	third, err := NewModel(base)
	if err != nil {
		t.Fatalf("third open: %v", err)
	}
	defer third.Close()
	dim3, _ := third.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim3.Values) != 2 {
		t.Fatalf("the repair must be persisted, got %v", dim3.Values)
	}
}

// 单值维度不拆：那一条就是用户自己的话，拆开只取一半会把意思改窄（§19.72）。
func TestSingleValueDimensionIsNotSplit(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(base)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	if err := m.SetDimension(DimensionCommunicationStyle, Dimension{Value: "简短、直接", Confidence: 0.6}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := NewModel(base)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	dim, _ := reopened.DimensionSnapshot(DimensionCommunicationStyle)
	if dim.Value != "简短、直接" || len(dim.Values) != 0 {
		t.Fatalf("the user's own words must stay as they are, got %q / %v", dim.Value, dim.Values)
	}
}

// 拆开之后也要守维度级上限（§19.75）：一条老取值里塞了 20 个语言，
// 拆开也只能留 12 条。
func TestLegacyRepairRespectsTheCap(t *testing.T) {
	base := filepath.Join(t.TempDir(), "user_model.json")
	m, err := NewModel(base)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	many := strings.Join([]string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J", "K", "L", "M", "N", "O", "P", "Q", "R", "S", "T"}, ", ")
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{Value: many, Confidence: 0.6}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := m.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := NewModel(base)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	dim, _ := reopened.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != maxValuesPerDimension {
		t.Fatalf("the repair must respect the cap, got %d values", len(dim.Values))
	}
}
