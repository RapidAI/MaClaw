package user

import (
	"path/filepath"
	"strings"
	"testing"
)

func correctionByDimension(corrections []Correction, dimension string) (Correction, bool) {
	for _, item := range corrections {
		if item.Dimension == dimension {
			return item, true
		}
	}
	return Correction{}, false
}

func TestDetectCorrectionsReadsExplicitChoices(t *testing.T) {
	cases := []struct {
		msg       string
		dimension string
		value     string
	}{
		{"以后用 Go", DimensionPreferredLanguages, "Go"},
		{"以后用 Python 写服务", DimensionPreferredLanguages, "Python"},
		{"改用 Rust", DimensionPreferredLanguages, "Rust"},
		{"以后一律用 VS Code", DimensionToolPreferences, "VS Code"},
		{"以后用 Excel 出报表", DimensionDeliveryPreferences, "Excel"},
	}
	for _, item := range cases {
		corrections := DetectCorrections(item.msg)
		got, ok := correctionByDimension(corrections, item.dimension)
		if !ok {
			t.Fatalf("%q produced no %s correction: %+v", item.msg, item.dimension, corrections)
		}
		if got.Value != item.value {
			t.Fatalf("%q → %s = %q, want %q", item.msg, item.dimension, got.Value, item.value)
		}
	}
}

func TestDetectCorrectionsReadsExplicitTaboos(t *testing.T) {
	cases := []struct {
		msg   string
		value string
	}{
		{"以后别再给我搞竞品分析", "给我搞竞品分析"},
		{"以后不要 PDF", "PDF"},
		{"以后不要用 Python", "Python"},
	}
	for _, item := range cases {
		corrections := DetectCorrections(item.msg)
		got, ok := correctionByDimension(corrections, DimensionTaboos)
		if !ok {
			t.Fatalf("%q produced no taboo: %+v", item.msg, corrections)
		}
		if got.Value != item.value {
			t.Fatalf("%q → taboo = %q, want %q", item.msg, got.Value, item.value)
		}
		// 「不要用 Python」不是「要用 Python」。
		if _, ok := correctionByDimension(corrections, DimensionPreferredLanguages); ok {
			t.Fatalf("%q turned a taboo into a preference: %+v", item.msg, corrections)
		}
	}
}

func TestDetectCorrectionsCarriesStandingScopeAcrossClauses(t *testing.T) {
	// 「以后」管着后面那半句：「以后用 Go，别用 Python」是两件事。
	corrections := DetectCorrections("以后用 Go，别用 Python")
	language, ok := correctionByDimension(corrections, DimensionPreferredLanguages)
	if !ok || language.Value != "Go" {
		t.Fatalf("preferred languages = %+v", corrections)
	}
	taboo, ok := correctionByDimension(corrections, DimensionTaboos)
	if !ok || taboo.Value != "Python" {
		t.Fatalf("taboos = %+v", corrections)
	}
}

func TestDetectCorrectionsReadsPreferenceAsWorkPattern(t *testing.T) {
	corrections := DetectCorrections("以后别问我")
	got, ok := correctionByDimension(corrections, DimensionWorkPatterns)
	if !ok {
		t.Fatalf("no work-pattern correction: %+v", corrections)
	}
	if got.Value != "别问我" {
		t.Fatalf("work pattern = %q", got.Value)
	}
}

func TestDetectCorrectionsIgnoresWeakSignals(t *testing.T) {
	// 只是提到，不是纠正 —— 不许钉死维度。
	for _, msg := range []string{
		"我喜欢用 Python",
		"这个项目用 Go 写的",
		"不要急",
		"今天天气不错",
		// 一次性的吐槽不是雷区（§17.1）。
		"这次别用 PDF",
	} {
		if corrections := DetectCorrections(msg); len(corrections) != 0 {
			t.Fatalf("%q produced corrections: %+v", msg, corrections)
		}
	}
}

func TestDetectCorrectionsReadsEnglishCorrections(t *testing.T) {
	corrections := DetectCorrections("From now on, use Go.")
	language, ok := correctionByDimension(corrections, DimensionPreferredLanguages)
	if !ok || language.Value != "Go" {
		t.Fatalf("preferred languages = %+v", corrections)
	}

	corrections = DetectCorrections("Never use Python.")
	taboo, ok := correctionByDimension(corrections, DimensionTaboos)
	if !ok || taboo.Value != "Python" {
		t.Fatalf("taboos = %+v", corrections)
	}

	// 立场与否定句落在两个小句上：「From now on, don't use PDF.」
	corrections = DetectCorrections("From now on, don't use PDF.")
	taboo, ok = correctionByDimension(corrections, DimensionTaboos)
	if !ok || taboo.Value != "PDF" {
		t.Fatalf("taboos = %+v", corrections)
	}
}

func TestDetectCorrectionsCapsLongObjects(t *testing.T) {
	long := strings.Repeat("很长的一句话", 12)
	corrections := DetectCorrections("以后别" + long)
	taboo, ok := correctionByDimension(corrections, DimensionTaboos)
	if !ok {
		t.Fatalf("no taboo: %+v", corrections)
	}
	// 一整句话进画像既没用，又把提示词撑满：截到 24 个字。
	if len([]rune(taboo.Value)) > 24 {
		t.Fatalf("taboo value is %d runes: %q", len([]rune(taboo.Value)), taboo.Value)
	}
}

func TestDetectCorrectionsIgnoresSingleCharacterFragments(t *testing.T) {
	// 「讲」命中「展开讲」只是巧合：不能因此把沟通方式钉死。
	if corrections := DetectCorrections("以后别讲"); len(corrections) != 0 {
		t.Fatalf("a single character pinned a dimension: %+v", corrections)
	}
}

func TestApplyCorrectionIsUserConfirmedAndImmediate(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// 先让这条维度有过一次推断更新：冷却不该挡住用户的明确纠正。
	ev := Evidence{Observation: "inferred", Source: "pattern"}
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Python", ev); err != nil {
		t.Fatal(err)
	}

	if err := m.ApplyCorrection(DimensionPreferredLanguages, "Go", correctionEvidence("Go")); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if profile.PreferredLanguages.Value != "Go" {
		t.Fatalf("value = %q, want Go", profile.PreferredLanguages.Value)
	}
	if !profile.PreferredLanguages.UserConfirmed {
		t.Fatal("an explicit correction is not user-confirmed")
	}
	// 用户说过的话压过模型推断。
	if err := m.UpdateDimension(DimensionPreferredLanguages, "Java", ev); err != nil {
		t.Fatal(err)
	}
	if got := m.GetProfile().PreferredLanguages.Value; got != "Go" {
		t.Fatalf("inference overwrote the correction: %q", got)
	}
}

func TestApplyCorrectionKeepsEarlierTaboos(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.ApplyCorrection(DimensionTaboos, "竞品分析", correctionEvidence("竞品分析")); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyCorrection(DimensionTaboos, "周报", correctionEvidence("周报")); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if len(profile.Taboos.Values) != 2 {
		t.Fatalf("taboos = %v, want two values", profile.Taboos.Values)
	}
	// 雷区永不过期（D18），但不能因此把整个维度钉死：用户还要能加新雷区。
	if profile.Taboos.UserConfirmed {
		t.Fatal("the taboo dimension was frozen")
	}
}

func TestCollectorAnalyzeAppliesCorrectionImmediately(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	c := NewCollector(m)

	c.Analyze("以后用 Go，别用 Python")

	profile := m.GetProfile()
	if profile.PreferredLanguages.Value != "Go" {
		t.Fatalf("preferred languages = %q, want Go", profile.PreferredLanguages.Value)
	}
	if !profile.PreferredLanguages.UserConfirmed {
		t.Fatal("the correction is not user-confirmed")
	}
	if len(profile.Taboos.Values) != 1 || profile.Taboos.Values[0] != "Python" {
		t.Fatalf("taboos = %v, want [Python]", profile.Taboos.Values)
	}
}

func TestDetectCorrectionsRespectsLatinWordBoundaryAndAliases(t *testing.T) {
	// 带拉丁字母的关键词须落在词边界上：Google Docs / WordPress / pipeline / GitLab / RustDesk
	// 不能误匹配成 Go / Word / pip / Git / Rust 并被永久锁定为 user_confirmed。
	for _, msg := range []string{
		"以后用 Google Docs 写文档",
		"以后用 WordPress 建站",
		"以后用 pipeline 跑部署",
		"以后用 GitLab 托管代码",
		"以后用 RustDesk 远控",
	} {
		if got := DetectCorrections(msg); len(got) != 0 {
			t.Errorf("DetectCorrections(%q) = %+v, want empty", msg, got)
		}
	}

	// 词表里的别名（vscode / Visual Studio Code / IDEA / golang）以及紧接中文或标点
	// 的词边界都应正确命中并落成归一值。
	cases := []struct {
		msg       string
		dimension string
		value     string
	}{
		{msg: "以后用 vscode 写代码", dimension: DimensionToolPreferences, value: "VS Code"},
		{msg: "以后用 Visual Studio Code", dimension: DimensionToolPreferences, value: "VS Code"},
		{msg: "以后用 IDEA 写服务", dimension: DimensionToolPreferences, value: "IntelliJ"},
		{msg: "以后用 golang 写后端", dimension: DimensionPreferredLanguages, value: "Go"},
		{msg: "以后用 Go写服务", dimension: DimensionPreferredLanguages, value: "Go"},
		{msg: "以后用 C++20 写引擎", dimension: DimensionPreferredLanguages, value: "C++"},
		{msg: "以后改用 Go！", dimension: DimensionPreferredLanguages, value: "Go"},
	}
	for _, tc := range cases {
		got := DetectCorrections(tc.msg)
		if len(got) != 1 || got[0].Dimension != tc.dimension || got[0].Value != tc.value {
			t.Errorf("DetectCorrections(%q) = %+v, want [{%s %s}]", tc.msg, got, tc.dimension, tc.value)
		}
	}
}
