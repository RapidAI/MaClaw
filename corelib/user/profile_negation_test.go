package user

// 「不 + 动词」这条否定，关键词路与纠正路都要认（§17.1 的第三类离谱项：
// 画像与用户明说的话矛盾）。
//
// 固定短语表（不要 / 不用 / 不再 / …）只覆盖了否定里最常见的一类。用户明说的
// 「以后不写 Python」「以后都不写测试」「不改用 Go」照旧写法会把**相反**的那句
// 钉进画像：偏好语言 = Python、领域与专长 = 测试 —— 而那两维 180 天过期，
// 写进去当天还改不动。

import (
	"path/filepath"
	"strings"
	"testing"
)

// profileAllValues 把一份画像里所有维度的取值拼成一段，便于查「有没有混进去」。
func profileAllValues(profile Profile) string {
	var sb strings.Builder
	for _, name := range DimensionNames {
		dim, ok := ProfileDimension(profile, name)
		if !ok {
			continue
		}
		sb.WriteString(name)
		sb.WriteString("=")
		sb.WriteString(dim.DisplayValue())
		sb.WriteString("\n")
	}
	return sb.String()
}

// newNegationTestCollector 给一条消息建一个干净的采集器。
func newNegationTestCollector(t *testing.T) (*Model, *Collector) {
	t.Helper()
	m, err := NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, NewCollector(m)
}

// 关键词路：否定一个取值，不该写成**正面偏好**。
func TestAVerbNegationIsNotAPositivePreference(t *testing.T) {
	cases := []struct {
		msg   string
		value string
	}{
		{"以后不写 Python 了", "Python"},
		{"以后都不写测试", "测试"},
		{"我不写 Go", "Go"},
		{"以后不写 Rust", "Rust"},
	}
	for _, tc := range cases {
		m, c := newNegationTestCollector(t)
		c.Analyze(tc.msg)
		values := profileAllValues(m.GetProfile())
		if strings.Contains(values, tc.value) {
			t.Fatalf("%q: a negated value became a preference: %s", tc.msg, values)
		}
	}
}

// 纠正路：同一把尺子。「不改用 Python」明说的是相反的话。
func TestANegatedCorrectionIsNotAPositiveCorrection(t *testing.T) {
	for _, msg := range []string{"不改用 Python 了", "不改成 Go"} {
		corrections := DetectCorrections(msg)
		if got, ok := correctionByDimension(corrections, DimensionPreferredLanguages); ok {
			t.Fatalf("%q: a negated correction became a preference: %+v", msg, got)
		}
	}
}

// 「不仅」是肯定，不是否定 —— 通用否定那条尺子不能把它一起吞掉。
func TestANotOnlyPhraseIsNotTreatedAsANegation(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("不仅要用 PDF，还要 Word")

	profile := m.GetProfile()
	values := profile.DeliveryPreferences.DisplayValue()
	if !strings.Contains(values, "PDF") {
		t.Fatalf("「不仅」被当成了否定，PDF 记不下来: %q", values)
	}
}

// 正面的话照旧记下来（通用否定那条尺子不能反过来把好事也挡掉）。
func TestAPositiveChoiceStillReachesTheProfile(t *testing.T) {
	m, c := newNegationTestCollector(t)
	c.Analyze("以后用 Go 写")

	profile := m.GetProfile()
	if got := profile.PreferredLanguages.DisplayValue(); !strings.Contains(got, "Go") {
		t.Fatalf("a positive choice was dropped: %q", got)
	}
}

// 一两个字的雷区不写 —— 关键词路与纠正路共用这把尺子。
//
// 雷区是**硬过滤**：匹配面是「候选文案里含这个词」。「问」「做」这种字几乎
// 出现在每一条候选里（「做一份可汇报的竞品分析」），写进去等于把整张推荐表
// 清空 —— 而用户说「以后别问了」时真正该记住的不是「问」这个字。
func TestTheKeywordPathRefusesASingleRuneTaboo(t *testing.T) {
	for _, msg := range []string{"以后别问了", "以后别做"} {
		m, c := newNegationTestCollector(t)
		c.Analyze(msg)
		profile := m.GetProfile()
		if got := profile.Taboos.DisplayValue(); strings.TrimSpace(got) != "" {
			t.Fatalf("%q: a single-rune taboo reached the profile: %q", msg, got)
		}
	}
}

// 「禁止」这类**硬否定**，画像不许把它读成**正面偏好**。
//
// 用户明说「禁止用 Python 写」：画像里落下的却是「偏好语言 = Python」——
// 画像与用户明说的话**同时**说两件相反的事（§17.1 的第三类离谱项），而且
// 偏好语言 180 天过期，写进去当天还改不动。
//
// 根因是「禁止 / 不许 / 不准」这三个字**别处早就当禁止认**了（雷区触发词表
// `evidence.go` 的 tabooKeywords、绝对立场表 `absoluteScopePattern`），唯独
// 否定这一维没跟上 —— 同一件事两把尺子（§19.65）。
func TestAProhibitionIsNotAPositivePreference(t *testing.T) {
	cases := []struct {
		msg       string
		dimension string
	}{
		{"禁止用 Python 写", DimensionPreferredLanguages},
		{"不许用 Docker", DimensionToolPreferences},
		{"不准发 PDF 给我", DimensionDeliveryPreferences},
	}
	for _, tc := range cases {
		m, c := newNegationTestCollector(t)
		c.Analyze(tc.msg)
		dim, ok := ProfileDimension(m.GetProfile(), tc.dimension)
		if !ok {
			continue
		}
		if got := strings.TrimSpace(dim.DisplayValue()); got != "" {
			t.Fatalf("%q: 禁用的东西被记成了偏好：%s = %q", tc.msg, tc.dimension, got)
		}
	}
}

// 否定挡住了正面偏好，**雷区那条不能跟着一起丢** —— 用户明说的「不要再 X」
// 就是雷区（§17.1 的一类离谱项是反过来：把吐槽当雷区）。
func TestAProhibitionStillLandsInTheTaboo(t *testing.T) {
	for _, msg := range []string{"禁止用 Python 写", "不许用 Docker"} {
		m, c := newNegationTestCollector(t)
		c.Analyze(msg)
		profile := m.GetProfile()
		if got := strings.TrimSpace(profile.Taboos.DisplayValue()); got == "" {
			t.Fatalf("%q: 明说的禁止没进雷区", msg)
		}
	}
}
