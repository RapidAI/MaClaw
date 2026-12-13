package user

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// pendingObservation represents an ambiguous signal queued for batch LLM analysis.
type pendingObservation struct {
	Message   string
	Timestamp time.Time
}

// BatchObservation is one queued observation of the batch extraction queue.
//
// 导出是因为队列要落盘：落盘归 guiapp 层（corelib/user 不知道数据目录
// 在哪，持久化归 guiapp 层 —— 与 FlushBatch 里那条注释同一条规矩），
// 但落下来的那份得是**同一种东西**：读回来才知道是哪句话等着被抽，
// 而不是一堆看不懂的字符串。
type BatchObservation struct {
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// Collector analyzes user messages for profile signals.
//
// 一个 owner 一个 collector（§12.1）：updateCounts 与批量队列都按 owner 分开，
// A 的证据不会进 B 的档案。
type Collector struct {
	model      *Model
	batchQueue []pendingObservation
	// sessionValues 记每个维度本会话写过哪些**取值**（键是小写，大小写算
	// 同一个）。
	//
	// 预算按**取值个数**算，不按写入次数算（§19.3：一个多值维度每会话最多
	// 5 个取值）。以前这里记的是「写了几次」，于是「Go、Python、Go、Go、
	// Python」把 5 个额度用光 —— 用户只是把同一件事说了三遍，第 3 个语言
	// 却永远记不上（maxValuesPerSession 的注释自己写着 distinct values）。
	sessionValues map[string]map[string]bool
	mu            sync.Mutex
}

// NewCollector creates an evidence collector bound to a user model.
func NewCollector(model *Model) *Collector {
	return &Collector{
		model:         model,
		batchQueue:    nil,
		sessionValues: make(map[string]map[string]bool),
	}
}

// Pattern definitions for common signals.
var (
	// Programming language mentions
	languagePatterns = regexp.MustCompile(`(?i)\b(golang|go\s+(?:code|program|project|module)|python|javascript|typescript|rust|java|c\+\+|cpp|ruby|swift|kotlin|scala|haskell|elixir|clojure|php|perl|lua|dart|zig|ocaml|erlang|r\b|c#|csharp|objective-c|shell|bash)\b`)

	// Tool preferences
	toolPatterns = regexp.MustCompile(`(?i)\b(vim|neovim|nvim|emacs|vscode|vs\s*code|visual\s*studio\s*code|intellij|goland|pycharm|webstorm|sublime|atom|docker|kubernetes|k8s|terraform|ansible|git|github|gitlab|jenkins|circleci|webpack|vite|tmux|zsh|fish|iterm|warp|copilot)\b`)

	// Expertise indicators
	expertisePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(i'?m\s+a\s+)?(senior|staff|principal|lead|junior|beginner|intermediate|expert|experienced|novice)\s*(developer|engineer|programmer|dev)?\b`),
		regexp.MustCompile(`(?i)\b(years?\s+of\s+experience|been\s+(coding|programming|developing)\s+for)\b`),
		regexp.MustCompile(`(?i)\b(new\s+to\s+(programming|coding|development))\b`),
	}
)

// keywordRule is one Chinese keyword that points at one dimension.
//
// 关键词表是「快速信号」，主力仍然是 LLM 抽取（§2.5）。
// 命中就写一条证据，值取命中的关键词本身。
type keywordRule struct {
	dimension string
	keywords  []string
}

// chineseSignalRules 是中文关键词表。
//
// 雷区那一组只收「明确说过不要再」的强信号（别再 / 不要再 / 以后别 / 禁止）——
// 「这次别用 PDF」是一次性吐槽，不能当雷区（§17.1 的上线判据）。
var chineseSignalRules = []keywordRule{
	{
		dimension: DimensionCommunicationStyle,
		keywords:  []string{"简短", "简洁", "先给结论", "结论先行", "详细一点", "展开讲", "少说点", "别啰嗦", "中文回我", "英文回我", "先确认再动手"},
	},
	{
		dimension: DimensionWorkPatterns,
		keywords:  []string{"先跑通", "先跑起来", "先写文档", "先给计划", "别问我", "自己动手", "一步步来", "直接做", "先跑再补文档"},
	},
	{
		dimension: DimensionDeliveryPreferences,
		keywords:  []string{"PDF", "Excel", "Word", "PPT", "幻灯片", "Markdown", "放到桌面", "给我文件", "要源码"},
	},
	{
		dimension: DimensionDomainExpertise,
		keywords:  []string{"后端", "前端", "移动端", "嵌入式", "机器学习", "深度学习", "数据库", "运维", "测试", "架构", "算法", "数据分析"},
	},
	{
		dimension: DimensionTechnicalLevel,
		keywords:  []string{"资深", "资深工程师", "高级工程师", "专家", "中级", "初级", "入门", "新手", "小白", "大牛"},
	},
	{
		dimension: DimensionPreferredLanguages,
		keywords:  []string{"Go", "Golang", "Python", "Java", "Rust", "C++", "TypeScript", "JavaScript", "PHP", "Ruby", "Swift", "Kotlin", "Scala", "Shell", "Bash", "SQL", "Dart", "Zig", "Lua", "Elixir", "Haskell"},
	},
	{
		dimension: DimensionToolPreferences,
		keywords:  []string{"VS Code", "vscode", "Visual Studio Code", "IntelliJ", "IDEA", "GoLand", "PyCharm", "WebStorm", "Vim", "Neovim", "Emacs", "Sublime", "Docker", "Kubernetes", "Terraform", "Ansible", "Git", "GitHub", "npm", "pnpm", "yarn", "uv", "pip", "Poetry", "Gradle", "Maven", "tmux", "zsh", "fish", "PowerShell", "Copilot"},
	},
	{
		dimension: DimensionCurrentGoals,
		keywords:  []string{"这阵子", "最近在忙", "最近在", "目标是", "想把", "要把", "在推进", "主线上", "这阶段"},
	},
	{
		dimension: DimensionTaboos,
		keywords:  []string{"别再", "不要再", "以后别", "以后不要", "永远不要", "禁止", "别再问", "别再改", "别碰", "不许"},
	},
	{
		dimension: DimensionCollaborationRhythm,
		keywords:  []string{"上午", "早上", "下午", "晚上", "周末", "工作日", "下班后", "回慢点", "不着急", "尽快", "马上回"},
	},
}

// tabooKeywords is the keyword list of the taboo dimension.
//
// 雷区单独走（见 Analyze）：一次性吐槽不算雷区，判定要按小句看（§17.1）。
func tabooKeywords() []string {
	for _, rule := range chineseSignalRules {
		if rule.dimension == DimensionTaboos {
			return rule.keywords
		}
	}
	return nil
}

// softSignalDimensions are the dimensions whose keywords alone justify asking
// the LLM for a second opinion: they are the ones where a keyword hit is a
// weak signal, not a conclusion.
var softSignalDimensions = map[string]bool{
	DimensionCommunicationStyle:  true,
	DimensionWorkPatterns:        true,
	DimensionDeliveryPreferences: true,
	DimensionCurrentGoals:        true,
	DimensionTaboos:              true,
	DimensionCollaborationRhythm: true,
}

// maxBatchQueue is how many observations the batch queue may hold.
//
// 队列在内存里：抽取一直失败时（没配模型、额度用尽、模型超时），队列不能
// 无限涨 —— 满了就丢最老的那些（新的信号更要紧）。
const maxBatchQueue = 40

// maxValuesPerSession is how many distinct values one multi-value dimension
// may take in a single session.
const maxValuesPerSession = 5

// extractSignalObject pulls the object out of a signal phrase.
//
// 「以后别再生成 PDF 了」→「生成 PDF」；「目标是把登录做完」→「把登录做完」。
func extractSignalObject(msg string, keyword string) string {
	idx := strings.Index(msg, keyword)
	if idx < 0 {
		return keyword
	}
	rest := msg[idx+len(keyword):]
	if cut := strings.IndexAny(rest, "，。；;！!？?\n\t"); cut >= 0 {
		rest = rest[:cut]
	}
	rest = strings.TrimSpace(rest)
	for _, suffix := range []string{"了", "吧", "哦", "啊"} {
		rest = strings.TrimSuffix(rest, suffix)
	}
	if rest == "" {
		return keyword
	}
	runes := []rune(rest)
	if len(runes) > 24 {
		rest = string(runes[:24])
	}
	return rest
}

// canonicalToolNames maps a tool mention to one canonical spelling.
//
// 中文关键词表与英文正则给出的写法不一样（"Vim" vs "vim"），画像里存成同一个值
// 才不会出现「同一个人两个编辑器」这种鬼故事。
var canonicalToolNames = map[string]string{
	"vim":                "Vim",
	"nvim":               "Neovim",
	"neovim":             "Neovim",
	"emacs":              "Emacs",
	"sublime":            "Sublime",
	"atom":               "Atom",
	"vscode":             "VS Code",
	"vs code":            "VS Code",
	"visual studio code": "VS Code",
	"intellij":           "IntelliJ",
	"idea":               "IntelliJ",
	"goland":             "GoLand",
	"pycharm":            "PyCharm",
	"webstorm":           "WebStorm",
	"docker":             "Docker",
	"kubernetes":         "Kubernetes",
	"k8s":                "Kubernetes",
	"terraform":          "Terraform",
	"ansible":            "Ansible",
	"jenkins":            "Jenkins",
	"circleci":           "CircleCI",
	"git":                "Git",
	"github":             "GitHub",
	"gitlab":             "GitLab",
	"gradle":             "Gradle",
	"maven":              "Maven",
	"poetry":             "Poetry",
	"npm":                "npm",
	"pnpm":               "pnpm",
	"yarn":               "yarn",
	"uv":                 "uv",
	"pip":                "pip",
	"tmux":               "tmux",
	"zsh":                "zsh",
	"fish":               "fish",
	"powershell":         "PowerShell",
	"copilot":            "Copilot",
	"webpack":            "webpack",
	"vite":               "Vite",
	"iterm":              "iTerm",
	"warp":               "Warp",
}

// normalizeToolName maps a tool mention to its canonical spelling.
func normalizeToolName(match string) string {
	trimmed := strings.TrimSpace(match)
	if canonical, ok := canonicalToolNames[strings.ToLower(trimmed)]; ok {
		return canonical
	}
	return trimmed
}

// keywordMatches says a message contains the keyword.
//
// 中文关键词按子串匹配；带拉丁字母的关键词按词边界匹配 —— 否则 "Java" 会
// 命中 "JavaScript"，画像里就会凭空多出一条 "Java"。
func keywordMatches(msg string, keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return false
	}
	if hasASCIILetter(keyword) {
		return containsWord(msg, keyword)
	}
	return strings.Contains(msg, keyword)
}

// hasASCIILetter says the keyword contains a latin letter.
func hasASCIILetter(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

// isWordBoundaryChar says a byte ends a latin word.
func isWordBoundaryChar(b byte) bool {
	return !(b >= 'a' && b <= 'z') && !(b >= 'A' && b <= 'Z') && !(b >= '0' && b <= '9') && b != '_'
}

// containsWord says the message contains the word on word boundaries.
func containsWord(msg string, word string) bool {
	lowerMsg := strings.ToLower(msg)
	lowerWord := strings.ToLower(word)
	if lowerWord == "" {
		return false
	}
	offset := 0
	for offset <= len(lowerMsg)-len(lowerWord) {
		idx := strings.Index(lowerMsg[offset:], lowerWord)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerWord)
		leftOK := start == 0 || isWordBoundaryChar(lowerMsg[start-1])
		rightOK := end == len(lowerMsg) || isWordBoundaryChar(lowerMsg[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

// keywordHitIsNegated 说这个关键词的命中是不是被否定词否定的。
//
// 全部命中都被否定才算否定：「我不要 PDF，但给我 PDF」里后者不否定，
// 所以还是照记。
func keywordHitIsNegated(msg string, keyword string) bool {
	positions := keywordHitPositions(msg, keyword)
	if len(positions) == 0 {
		return false
	}
	for _, pos := range positions {
		if !hitNegatedAt(msg, pos) {
			return false
		}
	}
	return true
}

// hitNegatedAt 说 msg 里 pos 处这次命中是不是被否定词否定的。
//
// 判据是**同一个小句里、命中之前**有没有否定标记。宁可漏、不可错：
// 漏掉的只是这一条信号，写错的会在画像里留 180 天（§15.3）。
func hitNegatedAt(msg string, pos int) bool {
	head := clauseHeadAt(msg, pos)
	for _, marker := range negationMarkers {
		if strings.Contains(head, marker) {
			return true
		}
	}
	// 紧挨着的那个「不」与英文否定同样算否定 —— 与纠正路共用一把尺子（§19.65）。
	return negatedByTrailingBu(head) || negatedByEnglish(head)
}

// keywordHitPositions 给出关键词在消息里的所有命中位置（字节偏移）。
func keywordHitPositions(msg string, keyword string) []int {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil
	}
	var out []int
	if hasASCIILetter(keyword) {
		// 带拉丁字母的关键词按词边界匹配（同 containsWord）。
		lowerMsg := strings.ToLower(msg)
		lowerWord := strings.ToLower(keyword)
		offset := 0
		for offset <= len(lowerMsg)-len(lowerWord) {
			idx := strings.Index(lowerMsg[offset:], lowerWord)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(lowerWord)
			leftOK := start == 0 || isWordBoundaryChar(lowerMsg[start-1])
			rightOK := end == len(lowerMsg) || isWordBoundaryChar(lowerMsg[end])
			if leftOK && rightOK {
				out = append(out, start)
			}
			offset = start + 1
		}
		return out
	}
	offset := 0
	for {
		idx := strings.Index(msg[offset:], keyword)
		if idx < 0 {
			break
		}
		out = append(out, offset+idx)
		offset = offset + idx + 1
	}
	return out
}

// Analyze processes a user message for profile signals.
// For clear signals, it updates the model directly (respecting rate limits).
// For ambiguous signals, it queues them for batch LLM analysis.
//
// 返回值说画像有没有被改动 —— 改了就得落盘：用户亲口纠正的一句话不该
// 只活在内存里（§10.3 的「立即」是**立刻生效且留住**，不是重启就忘）。
func (c *Collector) Analyze(userMessage string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	msg := strings.TrimSpace(userMessage)
	if msg == "" {
		return false
	}
	changed := false

	// 明确纠正先落：它是结论级的信号 —— 立刻生效，不受冷却与会话上限约束。
	// 放在关键词推断前面，后面的推断盖不掉它（user_confirmed 的维度只补
	// 证据，不动结论）。
	for _, correction := range DetectCorrections(msg) {
		if c.model.ApplyCorrection(correction.Dimension, correction.Value, correctionEvidence(correction.Value)) == nil {
			changed = true
		}
	}

	// 解除：用户明说「那条不算数了」—— 撤掉的是他自己刚说的那条禁令
	//（§19.109）。认不出来的取值不撤：撤错一条用户明说的禁令，代价太大。
	for _, lift := range DetectLifts(msg) {
		if c.model.ApplyTabooLift(lift, liftEvidence(lift)) {
			changed = true
		}
	}

	// Chinese keywords first — 中文用户说的偏好，英文正则一个都认不出来。
	hitSoft := false
	// hitDimensions 记这一条消息已经命中过的维度：同一条消息里同一个信号
	// 只算一次，别让中文表和英文正则各记一遍。
	hitDimensions := map[string]bool{}
	for _, rule := range chineseSignalRules {
		if rule.dimension == DimensionTaboos {
			// 雷区单独走：一次性吐槽不算雷区，要按小句判（§17.1）。
			continue
		}
		multi := IsMultiDimension(rule.dimension)
		for _, keyword := range rule.keywords {
			if !keywordMatches(msg, keyword) {
				continue
			}
			// 否定句不产生**正面偏好结论**：用户说「我不要 PDF」，画像里
			// 不能是「交付偏好 = PDF」（§17.1 点名的第三类离谱项：画像与
			// 用户明说的话矛盾）。否定判定看的是**同一个小句里、命中之前**
			// 有没有否定标记 ——「我不要 PDF，用 Excel」里 PDF 被否定，
			// Excel 没有。
			if keywordHitIsNegated(msg, keyword) {
				continue
			}
			// 上下文门控：过滤一次性任务素材/客套问候（如「早上好」「帮我解析这个 PDF」
			// 「明天下午开会」「想把按钮改蓝」），避免把单轮内容误记为长期画像。
			if !keywordHasProfileContext(msg, rule.dimension, keyword) {
				continue
			}
			hitDimensions[rule.dimension] = true
			if softSignalDimensions[rule.dimension] {
				hitSoft = true
			}
			value := keyword
			if rule.dimension == DimensionPreferredLanguages {
				value = normalizeLangName(keyword)
			}
			if rule.dimension == DimensionToolPreferences {
				value = normalizeToolName(keyword)
			}
			if rule.dimension == DimensionCurrentGoals {
				// 主线要的是「对象」不是「触发词」：
				// 「目标是把登录做完」记的是「把登录做完」。
				value = extractSignalObject(msg, keyword)
			}
			if rule.dimension == DimensionTechnicalLevel {
				if level := classifyChineseExpertiseLevel(keyword); level != "" {
					value = level
				}
			}
			// 结论是抽出来的**对象**时，证据不能只写触发词 —— 画像里得看得出
			// 用户到底说了什么，§17.1 的逐条核对（切 on 前人工过一遍）才做得
			// 了。
			observation := fmt.Sprintf("中文关键词命中: %s", keyword)
			if value != keyword {
				observation = fmt.Sprintf("中文关键词命中: %s（观察到：%s）", keyword, value)
			}
			if c.tryUpdate(rule.dimension, value, Evidence{
				Observation: observation,
				Timestamp:   time.Now(),
				Source:      "pattern",
			}) {
				changed = true
			}
			if !multi {
				break
			}
		}
	}

	// 雷区单独走一遍：一次性吐槽不是雷区（§17.1），而且判定要**按小句**看 ——
	// 「这次做完了，下次别再生成 PDF」里的「这次」管不着后半句。
	for _, clause := range splitCorrectionClauses(msg) {
		// 「以后不用再禁 X 了」是**解除**，不是新的禁令（§19.109）：
		// 这一小句说的是「那条不算数了」，不是「别用 X」。
		if clauseIsUnban(clause) {
			continue
		}

		if oneOffScopePattern.MatchString(clause) {
			continue
		}
		for _, keyword := range tabooKeywords() {
			if !keywordMatches(clause, keyword) {
				continue
			}
			hitDimensions[DimensionTaboos] = true
			// 雷区要的是「对象」不是「触发词」：
			// 「以后别再生成 PDF」记的是「生成 PDF」，不是「别再」。
			// 证据也带上对象：光有「别再」这个触发词，画像里看不出用户说了
			// 什么，§17.1 的逐条核对在这一维上做不了。
			object := extractTabooObject(clause, keyword)
			// 一两个字的雷区不写 —— 与纠正路同一把尺子（纠正路早就认这条：
			//「一两个字多半是口气话」）。
			//
			// 雷区是**硬过滤**：匹配面是「候选文案里含这个词」，而「问」「做」
			// 这种字几乎出现在每一条候选里 —— 写进去等于把整张推荐表清空。
			// 用户说「以后别问了」时真正该记住的不是「问」这个字。
			if len([]rune(object)) < 2 {
				break
			}
			if c.tryUpdate(DimensionTaboos, object, Evidence{
				Observation: fmt.Sprintf("中文关键词命中: %s（观察到：%s）", keyword, object),
				Timestamp:   time.Now(),
				Source:      "pattern",
			}) {
				changed = true
			}
			break
		}
	}

	// Check for programming language mentions
	//
	// 否定句同样不产生正面偏好：「I don't use Python」不该写进偏好语言
	// （§17.1 第三类离谱项）。判的是**这次命中**所在小句。
	if matches := languagePatterns.FindAllStringIndex(msg, -1); len(matches) > 0 && !hitDimensions[DimensionPreferredLanguages] {
		start, end := matches[0][0], matches[0][1]
		if !hitNegatedAt(msg, start) {
			lang := normalizeLangName(msg[start:end])
			if c.tryUpdate(DimensionPreferredLanguages, lang, Evidence{
				Observation: fmt.Sprintf("Mentioned programming language: %s", lang),
				Timestamp:   time.Now(),
				Source:      "pattern",
			}) {
				changed = true
			}
		}
	}

	// Check for tool preferences
	if matches := toolPatterns.FindAllStringIndex(msg, -1); len(matches) > 0 && !hitDimensions[DimensionToolPreferences] {
		start, end := matches[0][0], matches[0][1]
		if !hitNegatedAt(msg, start) {
			tool := normalizeToolName(msg[start:end])
			if c.tryUpdate(DimensionToolPreferences, tool, Evidence{
				Observation: fmt.Sprintf("Mentioned tool preference: %s", tool),
				Timestamp:   time.Now(),
				Source:      "pattern",
			}) {
				changed = true
			}
		}
	}

	// Check for expertise indicators
	for _, pat := range expertisePatterns {
		if hitDimensions[DimensionTechnicalLevel] {
			break
		}
		if loc := pat.FindStringIndex(msg); loc != nil {
			if hitNegatedAt(msg, loc[0]) {
				continue
			}
			match := msg[loc[0]:loc[1]]
			level := classifyExpertiseLevel(match)
			if level != "" {
				if c.tryUpdate(DimensionTechnicalLevel, level, Evidence{
					Observation: fmt.Sprintf("Expertise indicator: %s", match),
					Timestamp:   time.Now(),
					Source:      "pattern",
				}) {
					changed = true
				}
			}
			break
		}
	}

	// Queue ambiguous observations for batch LLM analysis.
	// Messages that contain potential signals but don't match clear patterns
	// are queued for later batch processing.
	if hitSoft || hasAmbiguousSignals(msg) {
		c.batchQueue = append(c.batchQueue, pendingObservation{
			Message:   msg,
			Timestamp: time.Now(),
		})
		c.trimBatchQueueLocked()
	}
	return changed
}

// FlushBatch processes queued observations via LLM (called every 10 turns or session end).
//
// 返回值说**真正落进画像的有几条** —— 抽到了东西就得落盘、得上云，调用方靠
// 它决定要不要推一份到 Hub（抽了个空就推是白跑一趟 Hub）。
func (c *Collector) FlushBatch(summarize func(string) (string, error)) (int, error) {
	c.mu.Lock()
	if len(c.batchQueue) == 0 {
		c.mu.Unlock()
		return 0, nil
	}

	// Collect queued observations
	var sb strings.Builder
	for i, obs := range c.batchQueue {
		if i > 0 {
			sb.WriteString("\n---\n")
		}
		sb.WriteString(obs.Message)
	}
	queued := sb.String()

	// 把这一批从队列里取出来 —— 但**留着它**：抽取失败要放回去
	// （见 restoreBatchQueue）。
	pending := c.batchQueue
	c.batchQueue = nil
	c.mu.Unlock()

	if summarize == nil {
		c.restoreBatchQueue(pending)
		return 0, nil
	}

	// Call the summarize callback outside the lock
	result, err := summarize(queued)
	if err != nil {
		// 抽取失败不该把用户的话弄丢：放回队列，下一次 flush 再试
		// （§18.3：预算只降级质量，不降级可用性）。
		c.restoreBatchQueue(pending)
		return 0, fmt.Errorf("batch LLM analysis failed: %w", err)
	}

	// Parse and apply results, passing the newest observation timestamp in
	// this batch so utterances spoken *before* a user-initiated Reset/Remove
	// cannot resurrect the deleted dimension or value on a delayed flush.
	var batchNewestAt time.Time
	for _, obs := range pending {
		if obs.Timestamp.After(batchNewestAt) {
			batchNewestAt = obs.Timestamp
		}
	}
	applied := c.applyBatchResultsAt(result, batchNewestAt)
	// 落盘不在这里：corelib/user 不知道数据目录在哪，持久化归 guiapp 层
	// （与 shadow 对照记录同一条规矩）。
	return applied, nil
}

// restoreBatchQueue 把这一批放回队列。
//
// 抽取失败（模型没配、额度用尽、网络不通、超时）时，用户说过的话不该凭空
// 消失 —— 批量抽取是画像的主采集路径（§2.5），丢了它那些偏好就再也学不到，
// 除非用户再说一遍。
//
// 放回时这批更老，排在前面；抽取期间新来的观察接在后面。队列有上限
// （maxBatchQueue），一直失败也不会无限涨。
func (c *Collector) restoreBatchQueue(pending []pendingObservation) {
	if len(pending) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	merged := make([]pendingObservation, 0, len(pending)+len(c.batchQueue))
	merged = append(merged, pending...)
	merged = append(merged, c.batchQueue...)
	c.batchQueue = merged
	c.trimBatchQueueLocked()
}

// trimBatchQueueLocked 把队列裁到上限：满了丢最老的那些。
//
// 调用方要握着 c.mu。
func (c *Collector) trimBatchQueueLocked() {
	if len(c.batchQueue) <= maxBatchQueue {
		return
	}
	c.batchQueue = append([]pendingObservation(nil), c.batchQueue[len(c.batchQueue)-maxBatchQueue:]...)
}

// BatchQueueSnapshot 返回当前队列的一份拷贝。
//
// 队列要落盘（进程退出、换数据目录都不能把用户说过的话弄丢），落盘的事
// 由调用方做 —— corelib/user 不写盘（它不知道数据目录在哪）。
func (c *Collector) BatchQueueSnapshot() []BatchObservation {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.batchQueue) == 0 {
		return nil
	}
	out := make([]BatchObservation, 0, len(c.batchQueue))
	for _, observation := range c.batchQueue {
		out = append(out, BatchObservation{
			Message:   observation.Message,
			Timestamp: observation.Timestamp,
		})
	}
	return out
}

// RestoreBatchQueue 把落盘的那份放回队列。
//
// 恢复的这些**更老**，排在前面 —— 与 restoreBatchQueue 同一口径：磁盘上
// 那份是上一个进程留下的，比内存里新到的那些更早，先被抽。
//
// 空消息丢掉；没有时刻的补一个当前时刻（不然排序会乱）。
func (c *Collector) RestoreBatchQueue(observations []BatchObservation) {
	if c == nil || len(observations) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	restored := make([]pendingObservation, 0, len(observations))
	for _, observation := range observations {
		message := strings.TrimSpace(observation.Message)
		if message == "" {
			continue
		}
		timestamp := observation.Timestamp
		if timestamp.IsZero() {
			timestamp = time.Now()
		}
		restored = append(restored, pendingObservation{Message: message, Timestamp: timestamp})
	}
	if len(restored) == 0 {
		return
	}
	merged := make([]pendingObservation, 0, len(restored)+len(c.batchQueue))
	merged = append(merged, restored...)
	merged = append(merged, c.batchQueue...)
	c.batchQueue = merged
	c.trimBatchQueueLocked()
}

// ResetSession resets per-session rate limits.
//
// **批量队列留着**：那些是用户说过的话（偏好），不是会话状态 —— 会话结束
// 不该把它们扔掉。尤其是抽取失败的时候：那一批刚被放回队列
// （restoreBatchQueue），再被这里清掉，用户的话就白说了
// （§18.3：只降级质量，不降级可用性）。队列有上限（maxBatchQueue），
// 不会无限涨。
func (c *Collector) ResetSession() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.sessionValues = make(map[string]map[string]bool)
}

// tryUpdate attempts to update a dimension, respecting the session limit and
// the cooldown for stable dimensions.
//
// 返回值说维度有没有真的被改动 —— 调用方据此决定要不要落盘。
func (c *Collector) tryUpdate(dimension, value string, evidence Evidence) bool {
	canonical := CanonicalDimensionName(dimension)
	if canonical == "" {
		return false
	}
	// 归一（§19.44）：冷却与额度比的都是**存进去的那个值**。不归一的话，
	// LLM 路说「golang」而画像里存着「Go」，这一条会被当成新值：额度多算
	// 一份，单值维度还会被冷却挡掉（说的话进不了画像）。
	value = normalizeProfileValue(canonical, value)
	if value == "" {
		return false
	}
	if !c.sessionHasValue(canonical, value) && c.sessionValueCount(canonical) >= c.sessionLimit(canonical) {
		// Rate limited: this dimension already took enough **distinct values**
		// this session（重复说同一个值不算额度 —— §19.69）。
		return false
	}
	if c.cooldownBlocks(canonical, value) {
		return false
	}

	err := c.model.UpdateDimension(canonical, value, evidence)
	if err == nil {
		c.noteSessionValue(canonical, value)
		return true
	}
	return false
}

// noteSessionValue 记下这个维度本会话写过的一个取值。
func (c *Collector) noteSessionValue(dimension string, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	seen, ok := c.sessionValues[dimension]
	if !ok {
		seen = map[string]bool{}
		c.sessionValues[dimension] = seen
	}
	seen[strings.ToLower(value)] = true
}

// sessionHasValue 说这个值本会话是不是已经写过（重复说同一个值不算额度）。
func (c *Collector) sessionHasValue(dimension string, value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return false
	}
	return c.sessionValues[dimension][value]
}

// ClearBatchQueue 清空内存里积攒的待抽取队列（「清除画像」时一起清掉，
// 免得清空后下一轮批量抽取把旧话又写回来）。
func (c *Collector) ClearBatchQueue() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.batchQueue = nil
}

// sessionValueCount 说这个维度本会话写过几个**不同的取值**。
//
// 预算是「取值个数」，不是「写入次数」（§19.3：多值维度每会话最多 5 个
// 取值）。同一件事说三遍不该把额度吃光 —— 那样第 3 个语言永远记不上。
func (c *Collector) sessionValueCount(dimension string) int {
	return len(c.sessionValues[dimension])
}

// sessionLimit is how many updates one dimension may take per session.
func (c *Collector) sessionLimit(dimension string) int {
	if IsMultiDimension(dimension) {
		return maxValuesPerSession
	}
	return 1
}

// cooldownBlocks says the stable-dimension cooldown blocks this update.
//
// 稳定维度一天内不换结论（D12），但「同值加强」与「补充新取值」照常 ——
// 冷却挡的是横跳，不是挡积累。易变维度（当前主线、协作节奏）不走冷却。
func (c *Collector) cooldownBlocks(dimension string, value string) bool {
	if IsVolatileDimension(dimension) {
		return false
	}
	dim, ok := c.model.DimensionSnapshot(dimension)
	if !ok || dim.UserConfirmed || dim.UpdatedAt.IsZero() {
		return false
	}
	if time.Since(dim.UpdatedAt) >= StableDimensionCooldown {
		return false
	}
	if dimensionContainsValue(dim, value) {
		return false
	}
	meta, _ := DimensionMeta(dimension)
	if meta.Multi {
		if _, conflict := exclusiveConflict(dim.Values, value, meta.ExclusiveGroups); conflict {
			return true
		}
		return false
	}
	return true
}

// dimensionContainsValue says a dimension already carries this value.
func dimensionContainsValue(dim Dimension, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(dim.Value), value) {
		return true
	}
	for _, item := range dim.Values {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}

// applyBatchResults parses the LLM summarization result and applies updates.
// Expected format: one update per line as "dimension:value"
// applyBatchResults applies the extracted dimensions and reports how many
// actually landed in the profile.
func (c *Collector) applyBatchResults(result string) int {
	return c.applyBatchResultsAt(result, time.Time{})
}

func (c *Collector) applyBatchResultsAt(result string, batchNewestAt time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	applied := 0
	for _, line := range strings.Split(result, "\n") {
		dimension, value, ok := parseBatchUpdate(line)
		if !ok {
			continue
		}
		// 雷区**不收**这条路的产出（§19.87）：批量抽取的结果认不出它出自
		// 哪一句，所以「立场成不成立」判不了 —— 一次性的吐槽（「这次别用
		// PDF」）会被它变成一条**永不过期**的雷区（TTL=0），而雷区是硬过滤
		// （那一类候选整类不发）。
		//
		// 雷区由那两条**确定性**的路写：关键词表（带一次性守卫）与纠正
		// （带立场词）—— 它们按小句判，判得准。文档的口径也是「雷区只收
		// 「别再 / 不要再 / 以后别 / 禁止」这类明确信号」（§16 的口径表）。
		// 这条路提出来的雷区一律不落。
		if dimension == DimensionTaboos {
			continue
		}
		// 一行里的几个取值是**几条**取值（§19.72）：模型一句「偏好语言:
		// Go, Python」要落成两条。整串塞进去的话，画像里会有一条叫
		// 「Go, Python」的取值（之后再写「Python」就成两条，同一件事记了
		// 两遍），会话额度也少算一个（额度按取值个数算，§19.3）。
		//
		// 每条带自己的证据：证据写的是**这一条**取值，画像里逐条对得上
		// （§17.1 的逐条核对）。
		for _, part := range splitProfileValue(dimension, value) {
			if c.supersededByUserClear(dimension, part, batchNewestAt) {
				continue
			}
			if c.tryUpdate(dimension, part, Evidence{
				Observation: fmt.Sprintf("Batch LLM analysis: %s", part),
				Timestamp:   time.Now(),
				Source:      "llm",
			}) {
				applied++
			}
		}
	}
	return applied
}

// supersededByUserClear reports whether a batch-extracted candidate was spoken
// at or before the user explicitly cleared that dimension or removed that
// value, preventing stale queued turns from resurrecting deleted preferences.
func (c *Collector) supersededByUserClear(dimension, value string, batchNewestAt time.Time) bool {
	if c == nil || c.model == nil || batchNewestAt.IsZero() {
		return false
	}
	canonical := CanonicalDimensionName(dimension)
	if canonical == "" {
		return false
	}
	dim, ok := c.model.DimensionSnapshot(canonical)
	if !ok {
		return false
	}
	return dim.SupersededByClear(canonical, value, batchNewestAt)
}

// parseBatchUpdate parses one "dimension: value" line from the LLM output.
//
// 模型回的多半是中文标签（「沟通方式: 简短」），也经常带 Markdown 列表前缀、
// 加粗或括号里的英文别名（如 `- 沟通方式 (communication_style): 简短`、
// `**偏好语言**: Go`）。这里先做轻量清洗再查 CanonicalDimensionName，
// 避免模型照着提示词格式输出时整行被静默丢弃；认不出来的仍整条丢掉，不猜。
func parseBatchUpdate(line string) (string, string, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", "", false
	}
	separator := strings.IndexAny(line, ":：=")
	if separator <= 0 {
		return "", "", false
	}
	_, sepLen := utf8.DecodeRuneInString(line[separator:])
	if sepLen <= 0 {
		sepLen = 1
	}
	rawDim := cleanBatchDimensionToken(line[:separator])
	dimension := CanonicalDimensionName(rawDim)
	if dimension == "" {
		// 兼容 `沟通方式 (communication_style)` / `沟通方式（communication_style）`
		if idx := strings.IndexAny(rawDim, "(（"); idx > 0 {
			dimension = CanonicalDimensionName(strings.TrimSpace(rawDim[:idx]))
			if dimension == "" {
				inner := strings.TrimRight(strings.TrimSpace(rawDim[idx+1:]), ")）")
				dimension = CanonicalDimensionName(inner)
			}
		}
	}
	value := strings.TrimSpace(line[separator+sepLen:])
	value = strings.Trim(value, "*`")
	value = strings.TrimSpace(value)
	if dimension == "" || value == "" {
		return "", "", false
	}
	return dimension, value, true
}

func cleanBatchDimensionToken(raw string) string {
	s := strings.TrimSpace(raw)
	// Strip leading markdown bullets ("- ", "* ", "• ", "· ") or numbered list ("1. ", "2) ", "1、").
	for {
		trimmed := strings.TrimLeft(s, " \t")
		switch {
		case strings.HasPrefix(trimmed, "- "),
			strings.HasPrefix(trimmed, "* "),
			strings.HasPrefix(trimmed, "• "),
			strings.HasPrefix(trimmed, "· "):
			s = strings.TrimSpace(trimmed[strings.Index(trimmed, " ")+1:])
			continue
		case strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "*"):
			if len(trimmed) > 1 && trimmed[1] != '*' {
				s = strings.TrimSpace(trimmed[1:])
				continue
			}
		}
		// Numbered list prefix: digits followed by '.', ')', '、'
		i := 0
		for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
			i++
		}
		if i > 0 && i < len(trimmed) {
			rest := trimmed[i:]
			if strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, ")") {
				s = strings.TrimSpace(rest[1:])
				continue
			}
			if strings.HasPrefix(rest, "、") {
				s = strings.TrimSpace(strings.TrimPrefix(rest, "、"))
				continue
			}
		}
		break
	}
	s = strings.Trim(s, "*_`\"'「」【】")
	return strings.TrimSpace(s)
}

// keywordHasProfileContext filters out casual greetings, one-off file reads,
// and ephemeral time references that share a substring with chineseSignalRules
// but do not express a durable user preference.
func keywordHasProfileContext(msg string, dimension string, keyword string) bool {
	switch dimension {
	case DimensionCollaborationRhythm:
		return collaborationRhythmHasContext(msg, keyword)
	case DimensionDeliveryPreferences:
		return deliveryPreferenceHasContext(msg, keyword)
	case DimensionCurrentGoals:
		return currentGoalHasContext(msg, keyword)
	default:
		return true
	}
}

var (
	rhythmGreetingPhrases = []string{"早上好", "上午好", "下午好", "晚上好", "早安", "午安", "晚安"}
	rhythmHabitCues       = []string{
		"我一般", "我通常", "我习惯", "我平时", "每天", "一般都在", "通常在", "习惯在",
		"只在", "尽量", "以后", "每次", "平时", "通常", "习惯", "作息", "活跃",
		"在线", "有空", "休息", "工作", "上班", "下班", "忙", "发给我", "提醒我",
		"别在", "不要在", "不看", "回我", "回复", "联系", "同步", "汇报", "沟通",
	}
	deliveryBareFormats = map[string]bool{
		"PDF": true, "Excel": true, "Word": true, "PPT": true, "幻灯片": true, "Markdown": true,
	}
	deliveryOutputCues = []string{
		"生成", "导出", "输出", "做成", "整理成", "转成", "换成", "改成",
		"保存为", "存成", "另存为", "给我", "发我", "交付", "格式", "排版",
		"偏好", "喜欢", "习惯", "以后用", "以后都用", "要用", "还要", "要一份",
	}
	deliveryInputMarkers = []string{
		"解析", "读取", "读一下", "读这个", "打开", "分析", "总结", "翻译",
		"提取", "看看这个", "看下这个", "查看这个", "检查这个", "帮我看",
	}
	currentGoalHorizonCues = []string{
		"项目", "系统", "平台", "模块", "架构", "版本", "方案", "服务", "引擎",
		"迁移", "重构", "上线", "落地", "优化", "升级", "打通", "跑通", "做完", "完成",
		"推进", "迭代", "发布", "开发", "研究", "学习", "论文", "报告",
	}
)

func collaborationRhythmHasContext(msg string, keyword string) bool {
	// 客套问候（如「早上好」「晚上好，帮我写个脚本」）绝不是协作节奏偏好。
	for _, g := range rhythmGreetingPhrases {
		if strings.Contains(msg, g) && strings.Contains(g, keyword) {
			return false
		}
	}
	switch keyword {
	case "回慢点", "不着急":
		return true
	case "尽快", "马上回":
		for _, cue := range []string{"以后", "每次", "平时", "习惯", "希望", "一般", "通常", "响应", "回复"} {
			if strings.Contains(msg, cue) {
				return true
			}
		}
		return false
	default:
		// 时间段词（上午/早上/下午/晚上/周末/工作日/下班后）需要习惯/协作上下文，
		// 避免把「明天下午的航班」「今天上午开会」写入协作节奏。
		for _, cue := range rhythmHabitCues {
			if strings.Contains(msg, cue) {
				return true
			}
		}
		return false
	}
}

func deliveryPreferenceHasContext(msg string, keyword string) bool {
	if !deliveryBareFormats[keyword] {
		return true
	}
	// Find the clause containing the keyword so multi-clause sentences like
	// "我不要 PDF，用 Excel" or "把这个 PDF 转成 Markdown" judge each format
	// by its own role in the clause.
	lowerKey := strings.ToLower(keyword)
	for _, clause := range splitCorrectionClauses(msg) {
		lowerClause := strings.ToLower(clause)
		pos := strings.Index(lowerClause, lowerKey)
		if pos < 0 {
			continue
		}
		before := clause[:pos]
		after := clause[pos+len(keyword):]
		// If the format is the source object of a conversion ("把这个 PDF 转成文本"),
		// it's input material rather than a preferred output format.
		if strings.Contains(after, "转成") || strings.Contains(after, "换成") || strings.Contains(after, "提取") {
			continue
		}
		// Check if preceded by an input-reading verb without an output verb.
		hasInputVerb := false
		for _, in := range deliveryInputMarkers {
			if strings.Contains(before, in) {
				hasInputVerb = true
				break
			}
		}
		hasOutputCue := false
		for _, out := range deliveryOutputCues {
			if strings.Contains(before, out) || strings.Contains(after, out) {
				hasOutputCue = true
				break
			}
		}
		// Allow direct "用 <format>" ("我不要 PDF，用 Excel" / "用 Markdown")
		// without matching "你用这个 PDF 查一下资料" where "用" takes a demonstrative file.
		trimmedBefore := strings.TrimSpace(before)
		if !hasOutputCue && strings.HasSuffix(trimmedBefore, "用") {
			hasOutputCue = true
		}
		if hasOutputCue && !hasInputVerb {
			return true
		}
		if hasOutputCue && hasInputVerb {
			// E.g. "帮我分析完生成 PDF" -> output verb appears closer to keyword than input verb.
			lastOut := -1
			for _, out := range deliveryOutputCues {
				if idx := strings.LastIndex(before, out); idx > lastOut {
					lastOut = idx
				}
			}
			if strings.HasSuffix(trimmedBefore, "用") {
				if idx := strings.LastIndex(before, "用"); idx > lastOut {
					lastOut = idx
				}
			}
			lastIn := -1
			for _, in := range deliveryInputMarkers {
				if idx := strings.LastIndex(before, in); idx > lastIn {
					lastIn = idx
				}
			}
			if lastOut > lastIn {
				return true
			}
		}
	}
	return false
}

func currentGoalHasContext(msg string, keyword string) bool {
	if keyword != "想把" && keyword != "要把" {
		return true
	}
	// 「想把」「要把」在日常单轮小修里高频出现（如「想把按钮颜色改蓝」），
	// 仅在带有明确阶段性/项目级语境时写入「当前主线与目标」。
	for _, cue := range currentGoalHorizonCues {
		if strings.Contains(msg, cue) {
			return true
		}
	}
	return false
}

// normalizeLangName normalizes a language name match to a canonical form.
func normalizeLangName(match string) string {
	lower := strings.ToLower(strings.TrimSpace(match))
	switch {
	case lower == "go" || lower == "golang" || strings.HasPrefix(lower, "go "):
		return "Go"
	case lower == "sql":
		return "SQL"
	case lower == "javascript":
		return "JavaScript"
	case lower == "typescript":
		return "TypeScript"
	case lower == "python":
		return "Python"
	case lower == "rust":
		return "Rust"
	case lower == "java":
		return "Java"
	case lower == "c++" || lower == "cpp":
		return "C++"
	case lower == "ruby":
		return "Ruby"
	case lower == "swift":
		return "Swift"
	case lower == "kotlin":
		return "Kotlin"
	case lower == "scala":
		return "Scala"
	case lower == "haskell":
		return "Haskell"
	case lower == "elixir":
		return "Elixir"
	case lower == "clojure":
		return "Clojure"
	case lower == "php":
		return "PHP"
	case lower == "perl":
		return "Perl"
	case lower == "lua":
		return "Lua"
	case lower == "dart":
		return "Dart"
	case lower == "zig":
		return "Zig"
	case lower == "ocaml":
		return "OCaml"
	case lower == "erlang":
		return "Erlang"
	case lower == "c#" || lower == "csharp":
		return "C#"
	case lower == "objective-c":
		return "Objective-C"
	case lower == "shell" || lower == "bash":
		return "Shell"
	case lower == "r":
		return "R"
	default:
		return strings.TrimSpace(match)
	}
}

// classifyExpertiseLevel extracts an expertise level from a matched string.
func classifyExpertiseLevel(match string) string {
	lower := strings.ToLower(match)
	switch {
	case strings.Contains(lower, "senior") || strings.Contains(lower, "staff") || strings.Contains(lower, "principal") || strings.Contains(lower, "lead"):
		return "senior"
	case strings.Contains(lower, "expert") || strings.Contains(lower, "experienced"):
		return "expert"
	case strings.Contains(lower, "intermediate"):
		return "intermediate"
	case strings.Contains(lower, "junior") || strings.Contains(lower, "beginner") || strings.Contains(lower, "novice") || strings.Contains(lower, "new to"):
		return "beginner"
	default:
		return ""
	}
}

// classifyChineseExpertiseLevel maps a Chinese expertise keyword to a tier.
func classifyChineseExpertiseLevel(keyword string) string {
	switch keyword {
	case "资深", "资深工程师", "高级工程师", "专家", "大牛":
		return "senior"
	case "中级":
		return "intermediate"
	case "初级", "入门", "新手", "小白":
		return "beginner"
	default:
		return ""
	}
}

// hasAmbiguousSignals checks if a message contains potential profile signals
// that don't match the clear patterns but might be useful for batch LLM analysis.
func hasAmbiguousSignals(msg string) bool {
	lower := strings.ToLower(msg)

	// Signals that suggest communication style preferences
	ambiguousIndicators := []string{
		"i prefer",
		"i like to",
		"i usually",
		"i always",
		"i tend to",
		"my workflow",
		"my setup",
		"my stack",
		"i work on",
		"i work with",
		"my team",
		"our codebase",
		"in my experience",
		"i've been working",
		// 中文：这些句子多半带着偏好，但关键词表认不准，交给 LLM。
		"我喜欢",
		"我偏好",
		"我一般",
		"我通常",
		"我习惯",
		"我平时",
		"我的工作流",
		"我的习惯",
		"以后都",
		"以后我",
		"每次都",
		"我不喜欢",
		"我不太喜欢",
		"我希望",
		"我的项目",
		"我们团队",
	}

	for _, indicator := range ambiguousIndicators {
		if strings.Contains(lower, indicator) {
			return true
		}
	}
	return false
}
