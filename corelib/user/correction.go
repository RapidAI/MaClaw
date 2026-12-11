package user

// 阶段三 · 直接纠正（§10.4 的 direct_correction 信号、§10.3 的「立即」）。
//
// 用户亲口说的「以后用 Go」「以后别再搞竞品分析」是**结论**，不是线索：
// 立刻改对应维度，而且永不被自动推断覆盖（§2.4 规矩二）。
//
// 判定只认强标记，宁可漏、不可错 —— 认错一次就把一条维度钉死，代价太大。

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Correction 是一次明确纠正的结果。
type Correction struct {
	// Dimension 是被改的那条维度。
	Dimension string
	// Value 是用户说的那个东西：语言、工具、格式，或者不做的对象。
	Value string
}

// correctionRule 是一条纠正的认法。
type correctionRule struct {
	pattern *regexp.Regexp
	// taboo marks a negative correction (「以后别X」→ 雷区).
	taboo bool
}

// correctionRules 是纠正句的认法表。
//
// 肯定句认得严一点：必须带「以后 / 改用 / 一律用」这样的强标记，否则
// 「以后不要用 Python」会同时被判成「要用 Python」。
//
// 否定句的对象可以是任何东西（「别再搞竞品分析」），但**立场**由
// DetectCorrections 判：一次性的吐槽不算雷区（§17.1）。
var correctionRules = []correctionRule{
	{pattern: regexp.MustCompile(`(?:从今以后|以后|今后)\s*(?:都|一律|统一|全部)?\s*(?:改用|换成|用)\s*(.+)`)},
	{pattern: regexp.MustCompile(`(?:改用|换成)\s*(.+)`)},
	{pattern: regexp.MustCompile(`一律用\s*(.+)`)},
	{pattern: regexp.MustCompile(`(?:别再|再也不|不要|不用|别)\s*(.+)`), taboo: true},
	// 英文的同一套规矩：产品以中文为主，但英文用户也得被认出来。
	//
	// 英文的否定句**不带立场标记**：「From now on, don't use PDF.」里
	// "from now on" 与 "don't use" 落在两个小句上，立场由 DetectCorrections
	// 带着往下传 —— 标记与对象必须同句才成立，那是中文那条规则。
	{pattern: regexp.MustCompile(`(?i)(?:from now on|going forward|always)[,，]?\s+(?:use|write in|prefer)\s+(.+)`)},
	{pattern: regexp.MustCompile(`(?i)(?:never|stop)\s+(?:using|use|writing|write)\s+(.+)`), taboo: true},
	{pattern: regexp.MustCompile(`(?i)(?:don'?t|do not)\s+(?:use|writing|write)\s+(.+)`), taboo: true},
}

// standingScopePattern 是「站在往后的立场上」的词。
//
// 英文词要忽略大小写（「From now on」与「from now on」是一件事）。
var standingScopePattern = regexp.MustCompile(`(?i)从今以后|以后|今后|from now on|going forward|always`)

// absoluteScopePattern 是不需要「以后」也成立的说法（永远、一律、禁止）。
var absoluteScopePattern = regexp.MustCompile(`(?i)永远|再也不|一律|禁止|不许|never|stop`)

// oneOffScopePattern 是「就这一次」的说法：一次性的吐槽不是雷区（§17.1）。
var oneOffScopePattern = regexp.MustCompile(`这次|这回|这一次|就这|临时|眼下|先别`)

// DetectCorrections 找出一条消息里的明确纠正。
//
// 认不出来的取值不写 —— 猜一个维度不如不写（§18.3：预算只降级质量，
// 不降级可用性）。
//
// 否定句要**立场**才成立：「以后别再搞竞品分析」是雷区，「这次别用 PDF」
// 只是一句吐槽（§17.1）。立场从「以后 / 从今以后」这样的词起，一直带到
// 后面的小句 ——「以后用 Go，别用 Python」里后半句也是往后的。
func DetectCorrections(msg string) []Correction {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return nil
	}
	var out []Correction
	// 肯定句：标记与对象相邻，整句上找就行 —— 对象会在第一个标点处截断，
	// 所以「以后用 Go，别用 Python」取到的正是「Go」。
	for _, rule := range correctionRules {
		if rule.taboo {
			continue
		}
		match := rule.pattern.FindStringSubmatch(msg)
		if len(match) < 2 {
			continue
		}
		object := cleanCorrectionObject(match[1])
		if object == "" {
			continue
		}
		dimension, value := resolveCorrectionValue(object, false)
		if dimension == "" {
			continue
		}
		out = append(out, Correction{Dimension: dimension, Value: value})
	}
	// 否定句：立场与「就这一次」都要**按小句**看（§17.1）。
	standing := false
	for _, clause := range splitCorrectionClauses(msg) {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		if standingScopePattern.MatchString(clause) {
			standing = true
		}
		if oneOffScopePattern.MatchString(clause) {
			// 「这次别用 PDF」是一次性吐槽，不能当雷区（§17.1）。
			continue
		}
		for _, rule := range correctionRules {
			if !rule.taboo {
				continue
			}
			match := rule.pattern.FindStringSubmatch(clause)
			if len(match) < 2 {
				continue
			}
			object := cleanCorrectionObject(match[1])
			if object == "" {
				continue
			}
			if !standing && !absoluteScopePattern.MatchString(clause) {
				continue
			}
			// 否定句：对象认得出是哪条偏好就写那条（「别问我」→ 办事偏好），
			// 认不出就是雷区。
			if dimension, value := resolveCorrectionValue(object, true); dimension != "" {
				out = append(out, Correction{Dimension: dimension, Value: value})
				continue
			}
			if len([]rune(object)) < 2 {
				// 一两个字多半是口气话（「不要急」），不写。
				continue
			}
			out = append(out, Correction{Dimension: DimensionTaboos, Value: object})
		}
	}
	return out
}

// splitCorrectionClauses 把一句话拆成小句。
//
// 立场是按小句传的：「以后用 Go，别用 Python」两半是一件事；
// 「这次别用 PDF，以后再说」两半不是。
func splitCorrectionClauses(msg string) []string {
	fields := strings.FieldsFunc(msg, func(r rune) bool {
		switch r {
		case '，', ',', '。', '；', ';', '！', '!', '？', '?', '\n':
			return true
		}
		return false
	})
	return fields
}

// cleanCorrectionObject 把纠正句里的对象收拾干净：截到第一个标点，去掉
// 被标记吃剩的「用」，去掉句尾的语气词。
func cleanCorrectionObject(object string) string {
	object = strings.TrimSpace(object)
	if cut := strings.IndexAny(object, "，,。；;\n"); cut >= 0 {
		object = object[:cut]
	}
	object = strings.TrimSpace(object)
	if trimmed := strings.TrimSpace(strings.TrimPrefix(object, "用")); trimmed != object {
		object = trimmed
	}
	for _, suffix := range []string{"了", "吧", "哦", "啊"} {
		object = strings.TrimSuffix(object, suffix)
	}
	// 句末的标点不是对象的一部分（英文尤其明显：「Never use Python.」）。
	object = strings.TrimRight(strings.TrimSpace(object), ".!?,;：:")
	object = strings.TrimSpace(object)
	// 太长就不是「一个东西」了：一整句话进画像既没用，又把提示词撑满。
	// 24 个字跟 extractSignalObject 同一个口径。
	runes := []rune(object)
	if len(runes) > 24 {
		object = string(runes[:24])
	}
	return object
}

// resolveCorrectionValue 把纠正句里的对象落到一条维度上。
//
// 取值只从采集端已经认得的词表里找（中文关键词表）：纠正句不该认得
// 比采集端更少。认不出来就不写。
//
// suffixOnly 是否定句用的那一路：对象是关键词的尾巴（「问我」←「别问我」）。
func resolveCorrectionValue(object string, suffixOnly bool) (string, string) {
	object = strings.TrimSpace(object)
	if object == "" {
		return "", ""
	}
	bestDimension, bestValue, bestLength := "", "", 0
	for _, rule := range chineseSignalRules {
		switch rule.dimension {
		case DimensionPreferredLanguages, DimensionToolPreferences, DimensionDeliveryPreferences,
			DimensionCommunicationStyle, DimensionWorkPatterns:
		default:
			continue
		}
		for _, keyword := range rule.keywords {
			candidate := keyword
			switch rule.dimension {
			case DimensionPreferredLanguages:
				candidate = normalizeLangName(keyword)
			case DimensionToolPreferences:
				candidate = normalizeToolName(keyword)
			}
			if !correctionValueMatches(object, keyword, suffixOnly) {
				continue
			}
			length := len([]rune(candidate))
			if length > bestLength {
				bestDimension, bestValue, bestLength = rule.dimension, candidate, length
			}
		}
	}
	return bestDimension, bestValue
}

// correctionValueMatches 说对象跟这个关键词说的是一件事。
//
// 肯定句：关键词是对象的头（「Go 写服务」←「Go」）。
// 否定句：对象是关键词的尾（「问我」←「别问我」）—— 但不能整个相等：
// 「不要 PDF」里的「PDF」是**不**要，不是要。
func correctionValueMatches(object string, keyword string, suffixOnly bool) bool {
	object = strings.TrimSpace(object)
	keyword = strings.TrimSpace(keyword)
	if object == "" || keyword == "" {
		return false
	}
	if suffixOnly {
		// 至少两个字：单个字命中的是巧合（「讲」←「展开讲」），
		// 而认错一次就把一条维度钉死了。
		length := len([]rune(object))
		return length >= 2 && length < len([]rune(keyword)) && strings.HasSuffix(keyword, object)
	}
	return strings.HasPrefix(object, keyword)
}

// ApplyCorrection writes one explicit correction into the profile.
//
// 明确纠正是结论，不是线索：立刻生效，不受冷却与会话上限约束，而且
// 不被自动推断覆盖（§2.4 规矩二）。
//
// 雷区是唯一的例外：它是多值维度，一条一条加 —— 用户说「别再搞竞品分析」
// 不该抹掉之前说过的另一条。它的永不过期来自 TTL=0（D18），不靠
// user_confirmed 钉住整个维度（钉住了，用户以后就再也加不进新雷区）。
func (m *Model) ApplyCorrection(dimension string, value string, evidence Evidence) error {
	canonical := CanonicalDimensionName(dimension)
	if canonical == "" {
		return fmt.Errorf("correction needs a known dimension")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("dimension %s: empty value", canonical)
	}
	if canonical == DimensionTaboos {
		return m.UpdateDimension(canonical, value, evidence)
	}
	return m.CorrectDimension(canonical, value)
}

// correctionEvidence is the evidence one correction leaves behind.
func correctionEvidence(value string) Evidence {
	return Evidence{
		Observation: fmt.Sprintf("用户明确纠正: %s", value),
		Timestamp:   time.Now(),
		Source:      "correction",
	}
}
