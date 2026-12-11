package user

// 纠正与关键词这条识别链上的四条真缺陷：画像把用户明说的话**读反**了。

import (
	"strings"
	"testing"
)

// 否定一个正面偏好，不该写成「另一条正面偏好」。
//
// 「以后别写文档了」的对象是「写文档」，它正好是「先写文档」的尾巴 ——
// 照旧写法会判成「办事偏好 = 先写文档」，而且是 user_confirmed：用户明说的
// 是相反的话，画像却把相反的那句**钉死**了（§10.3 的「宁可漏、不可错」）。
// 同一句话关键词路又正确地记成雷区 —— 一条消息在画像里留下互相矛盾的两半。
func TestNegatedWorkPatternDoesNotBecomeAPositivePreference(t *testing.T) {
	corrections := DetectCorrections("以后别写文档了")

	if got, ok := correctionByDimension(corrections, DimensionWorkPatterns); ok {
		t.Fatalf("a negated work pattern became a preference: %+v", got)
	}
	taboo, ok := correctionByDimension(corrections, DimensionTaboos)
	if !ok {
		t.Fatalf("no taboo: %+v", corrections)
	}
	if taboo.Value != "写文档" {
		t.Fatalf("taboo = %q, want %q", taboo.Value, "写文档")
	}
}

// 否定一个正面偏好，也不该写成「另一条正面偏好」（另一维）。
func TestNegatedToolPreferenceDoesNotBecomeAPositivePreference(t *testing.T) {
	for _, msg := range []string{"以后别跑通", "以后别动手"} {
		corrections := DetectCorrections(msg)
		if got, ok := correctionByDimension(corrections, DimensionWorkPatterns); ok {
			t.Fatalf("%q turned a negation into a work pattern: %+v", msg, got)
		}
	}
}

// 一次性的吐槽不是立场纠正。
//
// 「这次先别改用 Python 了」说的是相反的意思 —— 照旧写法肯定分支只认
// 「改用」这个强标记，把它写成「偏好语言 = Python」且 user_confirmed：
// 用户明说的话被读反，而否定分支因为「这次」被正确跳过，连雷区都没有。
func TestOneOffNegationIsNotAStandingCorrection(t *testing.T) {
	corrections := DetectCorrections("这次先别改用 Python 了")
	if len(corrections) != 0 {
		t.Fatalf("a one-off complaint became a correction: %+v", corrections)
	}
}

// 小写也要认得。
//
// 「以后用 python」是最常见的写法。照旧写法拿原始 keyword 比前缀（大小写
// 敏感），这条纠正被**整条丢掉**：维度不变、user_confirmed 没置上、证据也
// 没留 —— 用户明说的话有没有粘性，取决于他打不打大写（§19.3：`vim` 与
// `Vim` 是同一个值）。
func TestCorrectionMatchesTheLanguageNameCaseInsensitively(t *testing.T) {
	corrections := DetectCorrections("以后用 python")
	language, ok := correctionByDimension(corrections, DimensionPreferredLanguages)
	if !ok {
		t.Fatalf("no language correction: %+v", corrections)
	}
	if language.Value != "Python" {
		t.Fatalf("preferred languages = %q, want %q", language.Value, "Python")
	}
}

// 工具名同理。
func TestCorrectionMatchesTheToolNameCaseInsensitively(t *testing.T) {
	corrections := DetectCorrections("以后用 vim")
	tool, ok := correctionByDimension(corrections, DimensionToolPreferences)
	if !ok {
		t.Fatalf("no tool correction: %+v", corrections)
	}
	if tool.Value != "Vim" {
		t.Fatalf("tool preferences = %q, want %q", tool.Value, "Vim")
	}
}

// 否定只管它那一小句：后面的立场不受影响。
func TestNegationDoesNotCancelALaterStandingClause(t *testing.T) {
	corrections := DetectCorrections("不要用 Go，以后用 Python")
	language, ok := correctionByDimension(corrections, DimensionPreferredLanguages)
	if !ok || language.Value != "Python" {
		t.Fatalf("preferred languages = %+v", corrections)
	}
}

// 否定句不产生正面偏好结论。
//
// 「我不要 PDF」照旧会命中交付偏好的关键词表，写进**结论**（多值维度取
// 并集、置信度 0.5 起）—— 而交付偏好 180 天不过期，写进去当天还改不动。
// 这正是 §17.1 点名的第三类离谱项：画像与用户明说的话矛盾。
func TestNegatedKeywordDoesNotBecomeAPositivePreference(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("我不要 PDF")

	profile := m.GetProfile()
	if got := profile.DeliveryPreferences.DisplayValue(); got != "" {
		t.Fatalf("a negated keyword became a preference: %q", got)
	}
}

// 否定只管它那一小句：逗号后面的另一个格式照记。
func TestNegationOnlyCoversItsOwnClause(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("我不要 PDF，用 Excel")

	profile := m.GetProfile()
	values := profile.DeliveryPreferences.DisplayValue()
	if strings.Contains(values, "PDF") {
		t.Fatalf("the negated format was recorded: %q", values)
	}
	if !strings.Contains(values, "Excel") {
		t.Fatalf("the affirmed format was dropped: %q", values)
	}
}

// 证据要带得上用户到底说了什么。
//
// 雷区这一维的**结论**是抽出来的对象（「生成 PDF」），证据却只写触发词
// （「别再」）—— 画像里看不出用户说了什么，§17.1 的逐条核对（切 on 前人工
// 过一遍）在这一维上做不了。
func TestTabooEvidenceCarriesTheObservedObject(t *testing.T) {
	m := newTestModel(t)
	c := NewCollector(m)

	c.Analyze("以后别再生成 PDF 了")

	profile := m.GetProfile()
	dim, ok := ProfileDimension(profile, DimensionTaboos)
	if !ok {
		t.Fatal("taboo dimension missing")
	}
	found := false
	for _, ev := range dim.Evidence {
		if ev.Source == "pattern" && strings.Contains(ev.Observation, "生成 PDF") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no evidence carries the observed object: %+v", dim.Evidence)
	}
}
