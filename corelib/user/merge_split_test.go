package user

import (
	"testing"
	"time"
)

// 跨端合并那条路的拆分（§19.75）。
//
// 合并也是一条写入口（§19.65「同一维度一个判据」）：对方推来的可能还是整串 ——
// 老客户端推的，或者云端存着升级前的那份。§19.72 的表里**漏了合并这一路**，正文
// 却写着「与采集、纠正、合并同一把尺子」—— 合并那条路以前只归一不拆分。

// TestMergeSplitsAnIncomingBlob 是主钉子：合并进来的整串要落成两条。
func TestMergeSplitsAnIncomingBlob(t *testing.T) {
	m := newTestModel(t)
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Go", Evidence{}); err != nil {
		t.Fatalf("UpdateDimension: %v", err)
	}
	incoming := Dimension{
		Value:      "Python, Rust",
		Values:     []string{"Python, Rust"},
		Confidence: 0.5,
		UpdatedAt:  time.Now(),
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	joined := ""
	for _, value := range dim.Values {
		joined += value + "|"
	}
	if joined != "Go|Python|Rust|" {
		t.Fatalf("values = %v, want Go / Python / Rust —— 合并进来的整串没被拆开", dim.Values)
	}
}

// TestMergeSplitsAnIncomingUserConfirmedBlob 覆盖「用户确认的那一份胜出」那条
// 分支：那一路是整份替换，整串会原样落进来。
func TestMergeSplitsAnIncomingUserConfirmedBlob(t *testing.T) {
	m := newTestModel(t)
	incoming := Dimension{
		Value:         "Go, Python",
		Values:        []string{"Go, Python"},
		Confidence:    1,
		UserConfirmed: true,
		UpdatedAt:     time.Now(),
	}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	if len(dim.Values) != 2 || dim.Values[0] != "Go" || dim.Values[1] != "Python" {
		t.Fatalf("values = %v, want [Go Python] —— 用户确认那一路的整串没被拆开", dim.Values)
	}
}

// TestMergeSplitsTheLocalBlobToo：本机那份也可能是整串（合并之前进来的）。
func TestMergeSplitsTheLocalBlobToo(t *testing.T) {
	m := newTestModel(t)
	// 用 SetDimension 造一条整串（绕开变更层，模拟老数据）。
	if err := m.SetDimension(DimensionPreferredLanguages, Dimension{
		Value:      "Go, Python",
		Values:     []string{"Go, Python"},
		Confidence: 0.6,
		UpdatedAt:  time.Now(),
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	incoming := Dimension{Value: "Rust", Values: []string{"Rust"}, Confidence: 0.5, UpdatedAt: time.Now()}
	if err := m.MergeDimension(DimensionPreferredLanguages, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionPreferredLanguages)
	joined := ""
	for _, value := range dim.Values {
		joined += value + "|"
	}
	if joined != "Go|Python|Rust|" {
		t.Fatalf("values = %v, want Go / Python / Rust —— 本机那份整串没被拆开", dim.Values)
	}
}

// TestMergeDoesNotSplitSingleValueDimensions：单值维度不拆（§19.72）。
func TestMergeDoesNotSplitSingleValueDimensions(t *testing.T) {
	m := newTestModel(t)
	incoming := Dimension{
		Value:      "简短, 先结论",
		Confidence: 0.5,
		UpdatedAt:  time.Now(),
	}
	if err := m.MergeDimension(DimensionCommunicationStyle, incoming); err != nil {
		t.Fatalf("MergeDimension: %v", err)
	}
	dim, _ := m.DimensionSnapshot(DimensionCommunicationStyle)
	if dim.Value != "简短, 先结论" {
		t.Fatalf("value = %q, want %q —— 单值维度不该被拆开", dim.Value, "简短, 先结论")
	}
}
