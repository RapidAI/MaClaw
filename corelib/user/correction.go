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
	{pattern: regexp.MustCompile(`(?:别再|再也不|不再|不要|不用|别)\s*(.+)`), taboo: true},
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
//
// **中文那部分与折词那把尺子共用一份词表**（`taboo_object.go` 的
// `tabooObjectScopeWords`）：立场表认「每次」，尺子也得认「每次」—— 立场
// 不成立就整句不记，尺子不认就折出「每次都写测试」这种**永远匹配不到**的
// 死关键词（§11.5）。同一个包里两处写同一个规则，迟早会漂（§19.65）。
var standingScopePattern = regexp.MustCompile(`(?i)` +
	strings.Join(tabooObjectScopeWords, "|") +
	`|from now on|going forward|always`)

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
	//
	// 立场要成立（§17.1）：一次性的吐槽与否定句都不是立场纠正 ——
	// 「这次先别改用 Python 了」说的是相反的意思，把它写成「偏好语言 =
	// Python」是用户明说的话被读反（§10.3 的「宁可漏、不可错」）。
	//
	// 英文的标记与对象可能落在两个小句上（"From now on, use Go."），所以
	// 立场**按匹配点所在的那个小句**判，不按整句。
	for _, rule := range correctionRules {
		if rule.taboo {
			continue
		}
		loc := rule.pattern.FindStringSubmatchIndex(msg)
		if loc == nil || loc[2] < 0 {
			continue
		}
		object := cleanCorrectionObject(msg[loc[2]:loc[3]])
		if object == "" {
			continue
		}
		if !correctionStanceHolds(msg, loc[0]) {
			continue
		}
		dimension, value := resolveCorrectionValue(object, false)
		if dimension == "" {
			continue
		}
		out = appendUniqueCorrection(out, Correction{Dimension: dimension, Value: value})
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
		// 「以后不用再禁 Python 了」是**解除**，不是又一条禁令（§19.109）：
		// 这一小句说的是「那条不算数了」，不是「别用 Python」。
		if clauseIsUnban(clause) {
			continue
		}

		if oneOffScopePattern.MatchString(clause) {
			// 「这次别用 PDF」是一次性吐槽，不能当雷区（§17.1）。
			continue
		}
		for _, rule := range correctionRules {
			if !rule.taboo {
				continue
			}
			loc := rule.pattern.FindStringSubmatchIndex(clause)
			if loc == nil || loc[2] < 0 {
				continue
			}
			object := cleanCorrectionObject(clause[loc[2]:loc[3]])
			if object == "" {
				continue
			}
			if !standing && !absoluteScopePattern.MatchString(clause) {
				continue
			}
			// 否定句：对象认得出是哪条偏好就写那条（「别问我」→ 办事偏好），
			// 认不出就是雷区。
			if dimension, value := resolveCorrectionValue(object, true); dimension != "" {
				out = appendUniqueCorrection(out, Correction{Dimension: dimension, Value: value})
				continue
			}
			// 雷区对象：标记**前面**才是那件事时（「以后那种报告就别再给我弄
			// 了」），标记后面只剩「给我弄」这种碎片 —— 改取前面那件事，取
			// 不到就不写：碎片既挡不住任何候选，画像里还多一条用户没说过的话。
			// 与关键词路同一把尺子（§19.65）。
			if TabooObjectContent(object) == "" {
				head := tabooHeadObject(clause[:loc[0]])
				if head == "" {
					continue
				}
				object = head
			}
			if len([]rune(object)) < 2 {
				// 一两个字多半是口气话（「不要急」），不写。
				continue
			}
			out = appendUniqueCorrection(out, Correction{Dimension: DimensionTaboos, Value: object})
		}
	}
	return out
}

func appendUniqueCorrection(out []Correction, item Correction) []Correction {
	for _, existing := range out {
		if existing.Dimension == item.Dimension && strings.EqualFold(existing.Value, item.Value) {
			return out
		}
	}
	return append(out, item)
}

// unbanRules 是**明说解禁**的那几条。
//
// 它们同时是「这一小句不是新的禁令」的判据：「以后不用再禁 Python 了」
// 说的是「那条不算数了」，不是「别用 Python」—— 两边都当成禁令的话，画像
// 里会多一条「再禁 Python」这种用户没说过的话（§19.109）。
var unbanRules = []*regexp.Regexp{
	// 「以后不用再禁 Python 了」
	regexp.MustCompile(`(?:从今以后|以后|今后)?\s*(?:不用|不要|别|不再|甭)\s*(?:再)?\s*禁\s*(.+)`),
	// 「解禁 Python」
	regexp.MustCompile(`解禁\s*(.+)`),
	// 「取消 Python 的禁令」
	regexp.MustCompile(`取消\s*(.+?)\s*的?\s*(?:禁令|禁忌|限制|规矩)`),
	// 「Python 那条禁令不算了」
	regexp.MustCompile(`(.+?)\s*的?\s*(?:禁令|禁忌)\s*(?:不算|取消|作废|解除|不用了)`),
}

// clauseIsUnban 说这一小句是**解除**，不是一条新的禁令。
func clauseIsUnban(clause string) bool {
	for _, pattern := range unbanRules {
		if pattern.MatchString(clause) {
			return true
		}
	}
	return false
}

// liftRules 是「解除」的认法表。
//
// 只收**明说解除**的句子：用户得说「那条不算数了」或者「可以用了」——
// 关键词推断出来的偏好（「这个项目用 Python 写的」）不是解除，猜错一次就是
// 撤掉一条用户明说的禁令（§19.109）。
var liftRules = []*regexp.Regexp{
	// 「以后可以用 Python 了」
	regexp.MustCompile(`(?:从今以后|以后|今后)?\s*(?:就)?(?:可以|能)\s*(?:再)?(?:用|使用)?\s*(.+)`),
	// 「Python 可以用了」—— 那件事在标记**前面**。
	regexp.MustCompile(`(.+?)\s*(?:可以|能)(?:再)?(?:用|使用)?\s*了\s*$`),
	// 「以后不用再禁 Python 了」
	regexp.MustCompile(`(?:从今以后|以后|今后)?\s*(?:不用|不要|别|不再|甭)\s*(?:再)?\s*禁\s*(.+)`),
	// 「解禁 Python」
	regexp.MustCompile(`解禁\s*(.+)`),
	// 「取消 Python 的禁令」
	regexp.MustCompile(`取消\s*(.+?)\s*的?\s*(?:禁令|禁忌|限制|规矩)`),
	// 「Python 那条禁令不算了」
	regexp.MustCompile(`(.+?)\s*的?\s*(?:禁令|禁忌)\s*(?:不算|取消|作废|解除|不用了)`),
	// 英文：「you can use Python again」「stop banning Python」
	regexp.MustCompile(`(?i)(?:you|we|i)\s+can\s+(?:use\s+)?(.+?)\s+again\b`),
	regexp.MustCompile(`(?i)(?:stop|drop|lift|remove)\s+(?:the\s+)?(?:ban|bans|banning|prohibition|prohibiting)\s+(?:on\s+|against\s+)?(.+)`),
}

// DetectLifts 找出一条消息里明确的「解除」。
//
// 返回的是**候选**：那件事是不是画像里真有一条雷区，模型层才认得（要对着
// 画像里的取值比 —— §19.109）。
//
// 一次性吐槽不算解除（「这次先别用 PDF 了」说的是这一回，§17.1）。
func DetectLifts(msg string) []string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return nil
	}
	var out []string
	for _, clause := range splitCorrectionClauses(msg) {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		// 一次性的吐槽不是立场（§17.1），更不是解除。
		if oneOffScopePattern.MatchString(clause) {
			continue
		}
		for _, pattern := range liftRules {
			loc := pattern.FindStringSubmatchIndex(clause)
			if loc == nil || loc[2] < 0 {
				continue
			}
			object := cleanCorrectionObject(clause[loc[2]:loc[3]])
			if object == "" {
				continue
			}
			// 折词那把尺子（与雷区取值同一把，§19.65）：「提醒我」折成
			//「提醒」—— 解除说的与当初禁的是同一件事，才算解除。
			content := TabooObjectContent(object)
			if content == "" {
				continue
			}
			out = append(out, content)
			break
		}
	}
	return out
}

// liftEvidence 是解除留下的那一条证据。
func liftEvidence(value string) Evidence {
	return Evidence{
		Observation: fmt.Sprintf("用户解除雷区: %s", value),
		Timestamp:   time.Now(),
		Source:      "correction",
	}
}

// negationMarkers 是「不要 X」这类否定标记。
//
// 否定句不许产生**正面偏好结论**：用户说「我不要 PDF」，画像里不能是
// 「交付偏好 = PDF」—— 那正是 §17.1 点名的第三类离谱项（画像与用户明说的
// 话矛盾），而且交付偏好 180 天不过期，写进去就改不动了。
var negationMarkers = []string{
	"不要", "不用", "不再", "不喜欢", "不想要", "不想", "不需要", "没必要",
	"暂不要", "先不要", "暂时不", "先不",
	"别", "勿", "甭",
	// 硬禁止这三个字，系统**别处早就当禁止认**：雷区触发词表
	// （`evidence.go` 的 tabooKeywords）与绝对立场表
	// （`absoluteScopePattern`）都收着它们。唯独否定这一维没跟上 ——
	// 同一件事两把尺子（§19.65）。后果是用户明说「禁止用 Python 写」，
	// 画像里落下的却是「偏好语言 = Python」：画像与用户明说的话**同时**说
	// 两件相反的事（§17.1 点名的第三类离谱项），而且偏好语言 180 天过期，
	// 写进去当天还改不动。
	//
	// 只收这三个：它们不会出现在任何正面词里。「不得」不收 ——「不得不写
	// 测试」是**肯定**（不得不 = 必须）；「不可」不收 ——「不可逆」「不可
	// 限量」是别的意思（宁可漏、不可错，§10.3）。
	"禁止", "不许", "不准",
}

// negatedByTrailingBu 说命中之前**紧挨着**的那个「不」否定了这次命中。
//
// 固定短语表只覆盖了否定里最常见的一类（不要 / 不用 / 不再 / …）。中文里更
// 常见的一类是**动词前的「不」**：「不写」「不做」「不搞」「不改用」—— 它们
// 不在表里，于是用户明说的「以后不写 Python」被记成「偏好语言 = Python」：
// 画像与用户明说的话矛盾（§17.1 点名的第三类离谱项），而且那一维 180 天
// 过期，写进去当天还改不动。
//
// 判据：命中之前紧挨着的那个「不」（中间最多隔一个字）：
//
//   - 「以后都不写测试」→ 命中之前是「不写」→ 否定 ✓
//   - 「以后用 Go 写」→ 命中之前没有「不」→ 不否定 ✓
//   - 「不仅要用 PDF」→ 「不」离命中点隔了两个字 → 不否定 ✓（「不仅」是肯定）
//
// 宁可漏、不可错（§10.3）：认错一次就在画像里留一条**相反**的结论。
func negatedByTrailingBu(head string) bool {
	runes := []rune(strings.TrimSpace(head))
	if len(runes) == 0 {
		return false
	}
	if runes[len(runes)-1] == '不' {
		return true
	}
	return len(runes) >= 2 && runes[len(runes)-2] == '不'
}

// englishNegationPattern 认英文句子里的否定（如 "I don't use Python"、
// "never use Docker"、"I am not a senior developer"）。
//
// "not only" 是肯定（与中文「不仅」同一把尺子），先剥掉再判。
var (
	englishNotOnlyPattern  = regexp.MustCompile(`(?i)\bnot\s+only\b`)
	englishNegationPattern = regexp.MustCompile(`(?i)\b(?:don'?t|do\s+not|doesn'?t|does\s+not|didn'?t|did\s+not|won'?t|will\s+not|can'?t|cannot|never|no\s+longer|stop\s+using|avoid|not)\b`)
)

func negatedByEnglish(head string) bool {
	trimmed := strings.TrimSpace(head)
	if trimmed == "" {
		return false
	}
	cleaned := englishNotOnlyPattern.ReplaceAllString(trimmed, " ")
	return englishNegationPattern.MatchString(cleaned)
}

// correctionStanceHolds 说匹配点所在的那一小句算不算「往后的立场」。
//
// 两种情况不算：
//   - 一次性的吐槽（§17.1）：「这次先别改用 Python 了」说的是这一次的
//     意思，不是往后的偏好；
//   - 否定：「先别改用 Python」「不要改用 Python」—— 那是相反的意思。
//
// 判的是**匹配点所在的那个小句**：
//   - 「这次先别改用 Python 了」→ 整句都在否定里 → 不成立；
//   - 「不要用 Go，以后用 Python」→ 「以后用 Python」那半句没有否定 →
//     成立（前面那半句的否定管不到它）。
func correctionStanceHolds(msg string, start int) bool {
	// 一次性的吐槽不是立场（§17.1）—— 判的是**整个小句**：「这次先别改用
	// Python 了」里「这次」在匹配点之前，只看匹配点之后就漏掉了。
	if oneOffScopePattern.MatchString(clauseAt(msg, start)) {
		return false
	}
	head := clauseHeadAt(msg, start)
	for _, marker := range negationMarkers {
		if strings.Contains(head, marker) {
			return false
		}
	}
	// 紧挨着的那个「不」与英文否定同样算否定 —— 与关键词路共用一把尺子（§19.65）。
	if negatedByTrailingBu(head) || negatedByEnglish(head) {
		return false
	}
	return true
}

// clauseSpanAt 返回 msg 里 pos 所在的那一小句及其起止字节偏移。
func clauseSpanAt(msg string, pos int) (string, int, int) {
	if pos < 0 || pos > len(msg) {
		return "", -1, -1
	}
	best := 0
	for _, clause := range splitCorrectionClauses(msg) {
		idx := strings.Index(msg[best:], clause)
		if idx < 0 {
			break
		}
		start := best + idx
		end := start + len(clause)
		if pos >= start && pos <= end {
			return clause, start, end
		}
		best = end
	}
	return "", -1, -1
}

// clauseAt 取 msg 里 pos 所在的那一小句。
//
// 小句边界用 splitCorrectionClauses 那一套字符 —— 立场、否定、一次性都是
// 按小句判的，边界口径必须一致。
func clauseAt(msg string, pos int) string {
	clause, _, _ := clauseSpanAt(msg, pos)
	return clause
}

// clauseHeadAt 取 msg 里 pos 所在小句中、pos 之前的那一段。
func clauseHeadAt(msg string, pos int) string {
	clause, start, _ := clauseSpanAt(msg, pos)
	if clause == "" || start < 0 {
		return ""
	}
	head := pos - start
	if head < 0 || head > len(clause) {
		return ""
	}
	return clause[:head]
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
	if cut := strings.IndexAny(object, "，,。；;！!？?\n"); cut >= 0 {
		object = object[:cut]
	}
	object = strings.TrimSpace(object)
	object = cleanObjectText(object)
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
			// 原始别名（vscode / IDEA / Golang / Visual Studio Code）与归一值
			// （VS Code / IntelliJ / Go）都要能命中，最终写入归一值（§19.3）。
			matched := ""
			if correctionValueMatches(object, keyword, suffixOnly) {
				matched = keyword
			} else if candidate != keyword && correctionValueMatches(object, candidate, suffixOnly) {
				matched = candidate
			} else {
				continue
			}
			length := len([]rune(matched))
			if length > bestLength {
				bestDimension, bestValue, bestLength = rule.dimension, candidate, length
			}
		}
	}
	return bestDimension, bestValue
}

// correctionValueMatches 说对象跟这个关键词说的是一件事。
//
// 肯定句：关键词是对象的头（「Go 写服务」←「Go」）；带拉丁字母的关键词
// 须落在词边界上，避免「Google Docs」误锁定 Go、「WordPress」误锁定 Word、
// 「pipeline」误锁定 pip。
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
		if length < 2 || length >= len([]rune(keyword)) {
			return false
		}
		// 否定句的尾巴匹配，只认**本身带否定词**的关键词。
		//
		// 「以后别写文档」的对象是「写文档」，它正好是「先写文档」的尾巴 —
		// 照旧写法会判成「办事偏好 = 先写文档」，而且是 user_confirmed：
		// 用户明说的是相反的话，画像却把相反的那句钉死了（§10.3 的「宁可漏、
		// 不可错」）。正面偏好短语（「先跑通」「自己动手」「一步步来」）不该被
		// 否定句命中 —— 否定它们的是「雷区」，不是「另一条正面偏好」。
		if !negationPrefixedKeyword(keyword) {
			return false
		}
		return strings.HasSuffix(keyword, object)
	}
	// 大小写不敏感：「以后用 python」要能认成「Python」（§19.3：工具名与
	// 语言名归一，`vim` 与 `Vim` 是同一个值）。大小写一差就整条丢掉 ——
	// 用户明说的话粘不粘得住，取决于他打不打大写。
	lowerObject := strings.ToLower(object)
	lowerKeyword := strings.ToLower(keyword)
	if !strings.HasPrefix(lowerObject, lowerKeyword) {
		return false
	}
	if hasASCIILetter(lowerKeyword) &&
		!isWordBoundaryChar(lowerKeyword[len(lowerKeyword)-1]) &&
		len(lowerObject) > len(lowerKeyword) {
		return isWordBoundaryChar(lowerObject[len(lowerKeyword)])
	}
	return true
}

// negationPrefixedKeyword 说这个关键词本身带否定词。
//
// 否定句的对象是关键词的尾巴（「问我」←「别问我」），而尾巴匹配只对
// 「别问我」「别啰嗦」这类**本身就带否定词**的关键词成立 —— 那种词表项
// 说的就是「不要那样」。
func negationPrefixedKeyword(keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	for _, prefix := range []string{"别", "不要", "不用", "不许", "禁止", "勿", "甭"} {
		if strings.HasPrefix(keyword, prefix) {
			return true
		}
	}
	return false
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
		// 雷区是**多值**维度，一条一条加 —— 用户说「别再搞竞品分析」不该
		// 抹掉之前说过的另一条（§2.4 规矩二的例外）。
		//
		// 这一条走的是**用户亲口说的那条路**：取值级上限（§19.77）在**渲染面**，
		// 库里一条都不删，所以用户亲口说的禁忌不会被上限挡掉。
		return m.UpdateDimension(canonical, value, evidence)
	}
	// **同一条取值的正向纠正撤掉那条雷区**（§19.109）：画像同时说「禁用
	// Python」与「偏好 Python」是自相矛盾（§17.1 的第三类离谱项），而雷区
	// 是永不过期的硬过滤 —— 那条禁令挂着，用户等于没法用那个语言。
	//
	// 只认**同一个取值**：「以后都用 Go 了」不解除 Python 的禁令 —— 那是
	// 另一件事，不是改口。
	m.liftTabooForCorrection(canonical, value, liftEvidence(value))
	return m.CorrectDimensionWithEvidence(canonical, value, evidence)
}

// correctionEvidence is the evidence one correction leaves behind.
func correctionEvidence(value string) Evidence {
	return Evidence{
		Observation: fmt.Sprintf("用户明确纠正: %s", value),
		Timestamp:   time.Now(),
		Source:      "correction",
	}
}
