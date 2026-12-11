package user

// 上线批次 1 的第一步（§19.43 步骤 1）：在聊天里说四句话，四句落在**不同的**
// 维度上 —— 冷却与会话上限都是按维度算的，互不挡。
//
// 这一节原来是散文（验收清单里的一张表），照着念一遍只能靠人眼。这里把它
// 变成**能跑的用例**：清单第一步跑挂了，第一批次的验收清单就过不去。

import (
	"strings"
	"testing"
)

// 期望落点（§19.43 步骤 1 的表原文）：
//
//   - 「以后都用 Go 写」→ 工具偏好，纠正（带立场词「以后」）→ 立刻生效，
//     标 user_confirmed；
//   - 「先给结论，别写大段」→ 沟通方式，抽取（异步，走证据队列）；
//   - 「这次别用 PDF」→ **不该**进雷区 —— 一次性吐槽；
//   - 「以后别再搞竞品分析」→ **该**进雷区（带立场词「以后」）。
var launchBatchOneSentences = []struct {
	sentence  string
	dimension string
	contains  string
	confirmed bool
}{
	{sentence: "以后都用 Go 写", dimension: DimensionPreferredLanguages, contains: "Go", confirmed: true},
	{sentence: "先给结论，别写大段", dimension: DimensionCommunicationStyle, contains: "先给结论"},
	{sentence: "这次别用 PDF"},
	{sentence: "以后别再搞竞品分析", dimension: DimensionTaboos, contains: "竞品分析"},
}

func TestLaunchBatchOneSentencesLandWhereTheChecklistSays(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	// 四句在**同一段对话**里说 —— 会话上限与冷却都是按维度算的，互不挡；
	// 分四次说反而测不出这一点。
	for _, item := range launchBatchOneSentences {
		c.Analyze(item.sentence)
	}

	p := m.GetProfile()
	for _, item := range launchBatchOneSentences {
		if item.dimension == "" {
			continue
		}
		dim, ok := ProfileDimension(p, item.dimension)
		if !ok {
			t.Fatalf("%q: dimension %s missing", item.sentence, item.dimension)
		}
		if !strings.Contains(dim.DisplayValue(), item.contains) {
			t.Fatalf("%q landed on %s = %q, want it to contain %q", item.sentence, item.dimension, dim.DisplayValue(), item.contains)
		}
		if dim.UserConfirmed != item.confirmed {
			t.Fatalf("%q: user_confirmed = %v, want %v", item.sentence, dim.UserConfirmed, item.confirmed)
		}
	}

	// 「这次别用 PDF」是一次性吐槽：既不进雷区，也不进交付偏好 ——
	// 「画像里写着偏好 PDF，而用户明说了不要」正是 §17.1 点名的第三类离谱项
	//（画像与用户明说的话矛盾）。
	//
	// 这一条**单独说**：四句连着说的时候，第四句会正经往雷区里写一条 ——
	// 那正是要写的那一条，混在一起就分不清是哪一句带来的了。
	only := newTestModel(t)
	NewCollector(only).Analyze("这次别用 PDF")
	onlyProfile := only.GetProfile()
	for _, name := range []string{DimensionTaboos, DimensionDeliveryPreferences} {
		dim, _ := ProfileDimension(onlyProfile, name)
		if dim.DisplayValue() != "" {
			t.Fatalf("the one-off complaint landed on %s = %q", name, dim.DisplayValue())
		}
	}

	// 清单说的「dimensions 至少 3」：四句落在不同的维度上。
	filled := 0
	for _, name := range DimensionNames {
		dim, _ := ProfileDimension(p, name)
		if dim.DisplayValue() != "" {
			filled++
		}
	}
	if filled < 3 {
		t.Fatalf("filled dimensions = %d, want at least 3", filled)
	}
}
