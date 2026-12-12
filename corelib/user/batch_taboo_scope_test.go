package user

// LLM 批量抽取这条路**不写雷区**（§19.87）。
//
// 雷区是**硬过滤**（那一类候选整类不发）+ **永不过期**（TTL=0）。批量抽取的
// 结果是一行 `dimension:value`，认不出它出自哪一句 —— 于是「立场成不成立」
// 判不了：一次性的吐槽（「这次别用 PDF」）会被它变成一条**永久**雷区。
//
// 雷区由那两条**确定性**的路写：关键词表（带一次性守卫）与纠正（带立场词）
// —— 它们按小句判，判得准。既有钉子 `TestOneOffComplaintNeverBecomesATaboo`
// 的注释写着「在任何一条路上」，而这条路上还没有守卫。

import (
	"path/filepath"
	"testing"
)

// newBatchTabooModel 起一个空的画像。
func newBatchTabooModel(t *testing.T) *Model {
	t.Helper()
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// TestTheBatchExtractionPathNeverWritesATaboo：模型提了雷区，也不落。
func TestTheBatchExtractionPathNeverWritesATaboo(t *testing.T) {
	m := newBatchTabooModel(t)
	collector := NewCollector(m)

	applied := collector.applyBatchResults("雷区与禁忌: 生成 PDF")
	if applied != 0 {
		t.Fatalf("批量抽取落下了 %d 条雷区 —— 这条路判不了立场", applied)
	}
	profile := m.GetProfile()
	if got := profile.Taboos.DisplayValue(); got != "" {
		t.Fatalf("批量抽取把雷区写进了画像: %q", got)
	}
}

// TestTheBatchExtractionPathStillWritesTheOtherDimensions：只挡雷区，其余照落。
func TestTheBatchExtractionPathStillWritesTheOtherDimensions(t *testing.T) {
	m := newBatchTabooModel(t)
	collector := NewCollector(m)

	applied := collector.applyBatchResults("沟通方式: 简短\n雷区与禁忌: 生成 PDF")
	if applied != 1 {
		t.Fatalf("applied = %d，want 1 —— 只该挡雷区那一维", applied)
	}
	profile := m.GetProfile()
	if got := profile.CommunicationStyle.DisplayValue(); got == "" {
		t.Fatal("批量抽取把别的维度也挡掉了")
	}
	if got := profile.Taboos.DisplayValue(); got != "" {
		t.Fatalf("批量抽取把雷区写进了画像: %q", got)
	}
}

// TestAOneOffComplaintStaysOutOfTheTabooEvenWhenTheBatchSaysSo：端到端 ——
// 一次性的吐槽进了批量队列，模型把它提成雷区，也不落。
func TestAOneOffComplaintStaysOutOfTheTabooEvenWhenTheBatchSaysSo(t *testing.T) {
	m := newBatchTabooModel(t)
	collector := NewCollector(m)

	// 「我不喜欢」是入队的模糊信号，「这次别用 PDF」是一次性吐槽。
	collector.Analyze("我不喜欢 PDF，这次别用 PDF")

	called := 0
	applied, err := collector.FlushBatch(func(string) (string, error) {
		called++
		return "雷区与禁忌: PDF", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("批量抽取没被调用（called=%d）—— 这条用例测不到东西", called)
	}
	if applied != 0 {
		t.Fatalf("批量抽取落下了 %d 条", applied)
	}
	profile := m.GetProfile()
	if got := profile.Taboos.DisplayValue(); got != "" {
		t.Fatalf("一次性的吐槽变成了雷区: %q", got)
	}
}
