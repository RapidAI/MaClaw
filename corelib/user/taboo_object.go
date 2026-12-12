package user

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// 雷区对象的那把尺子（§19.65：同一维度只有一把尺子）。
//
// 这把尺子管的是「一句话里，用户禁的到底是哪件事」：
//
//   - 采集端（Analyze 的关键词路）用它判断「触发词后面还有没有那件事本身」，
//     以及那件事在触发词**之前**时怎么取；
//   - 消费端（推荐面把雷区折成关键词）用它把对象折成能当关键词用的那个词。
//
// 两边共用一份实现：采集端说「这里没有内容词」而消费端折出来还有，或者
// 反过来，画像里就会多出一条**用户其实没禁过**的永不过期硬过滤（§10.3：
// 宁可漏、不可错）。

// TabooObjectPoliteness 是雷区对象开头的客套话。
//
// 这些是**整块**的（「给我」「帮我」），剥掉不会切坏后面的词。
var TabooObjectPoliteness = []string{"帮我", "给我", "替我", "我要"}

// TabooObjectPointers 是指类的指示词。
//
// 「那种周报」指的是**那一类**，不是某一件 —— 剥掉它，剩下的就是那件事本身；
// 留着它，这个词在候选文案里**永远不会出现**（候选写的是「做一份周报」
// 「周报工具」），用户明说的长期禁令一条候选都挡不住（§11.5：雷区是硬
// 过滤，不是排在后面）。
//
// 指件指示词（「这个 / 那个 / 这些 / 那些」）**不剥**：那指的是某一件，剥掉
// 剩下的常常是个泛称 ——「这个项目」→「项目」会把整张推荐表清空。宁可漏、
// 不可错（§10.3）。
var TabooObjectPointers = []string{"那种", "这种", "这类", "此类"}

// TabooObjectVerbs 是雷区对象开头的动作词。
//
// **最多剥一个** —— 动作词常常是某个词的头：「说」+「明书」（说明书）、
// 「发」+「用户中心的改动」、「提」+「交需求」。剥第二个就会把词切坏，
// 切坏的词在候选文案里**永远不会出现** → 用户明说的长期禁令一条候选都
// 挡不住（§11.5），连整类过滤都会失效（「说明书」是「知识文档」那一类的
// 关键词，关键词被切坏 → 那一类照发）。
//
// 两字动作词在前：它们**本身就是一个词**，剥掉整段才不会切坏后面的东西
// （「整理文档」→「文档」，而不是「理文档」）。
var TabooObjectVerbs = []string{
	"生成", "整理", "改用", "建立", "发布", "产出", "编写", "输出", "完成", "处理",
	"执行", "操作", "准备", "解决", "增加", "改进", "发送", "提交", "撰写", "汇报",
	"搞", "做", "写", "出", "改", "加", "提", "整", "弄", "用", "说", "问", "发", "建",
}

// TabooObjectSuffixes 是雷区对象**结尾**常见的动作词。
//
// 「禁止用 Python 写」记成「用 Python 写」，折出来是「Python 写」—— 候选
// 文案写的是「用 Python 重构登录模块」「Python 服务」，「Python 写」一条都
// 匹配不上：用户的禁令照样落空。尾部那个动作词不是那件事的一部分，剥掉它。
var TabooObjectSuffixes = []string{
	"生成", "写", "做", "搞", "弄", "发", "出", "建", "提", "整", "加", "改", "用", "说", "问",
}

// TabooObjectTrailers 是**动作词后面**跟的助词与量词。
//
// 「发了那种报告」里的「了」是那个动作词的助词，「弄个竞品分析」里的「个」
// 是计数的量词 —— 都不是那件事的一部分，跟着动作词一起剥掉。
//
// **只在刚剥掉动作词之后剥**：这些字也可能是词的头（「个人总结」里的「个」、
// 「了解需求」里的「了」），跟在动作词后面才是跟着它的那一块。剥错了只是
// 折出来的词匹配不到（宁可漏），不会把不相干的候选挡下来。
var TabooObjectTrailers = []string{
	"了", "过", "着",
	"个", "份", "次", "篇", "套", "点", "些", "本", "张", "条", "台", "件", "项", "种", "批", "轮", "遍",
}

// tabooObjectStripRounds 是折词最多剥几轮。
//
// 六轮够把叠起来的功能词剥干净（「给我弄那种周报」要三层），又不会没完没
// 了 —— 每一轮要么剥掉一点，要么直接收工。
const tabooObjectStripRounds = 6

// TabooObjectKeyword 把一句雷区折成能当关键词用的那个词。
//
// 存的是对象（「给我搞竞品分析」），拿它去卡卡片标题（「做一份可汇报的
// 竞品分析」）时两边对不上 —— 用户要挡的是「竞品分析」这件事，不是「给我搞」
// 这个动作。去掉开头的客套话与动作词、结尾的动作词与指类指示词，剩下的
// 才是那个词。
//
// 折出来的词得**真的能挡住**那件事：「那种周报」这种词在候选文案里**永远
// 不会出现**（候选写的是「做一份周报」「周报工具」），留着它，用户明说的
// 长期禁令一条候选都挡不住（§11.5：雷区是硬过滤，不是排在后面）。
//
// **只影响匹配**：画像里存的还是原话（用户看到的是自己说的话）。
func TabooObjectKeyword(phrase string) string {
	keyword := strings.TrimSpace(phrase)
	if keyword == "" {
		return ""
	}
	verbs := 0
	for round := 0; round < tabooObjectStripRounds; round++ {
		// 末尾先剥：「提醒我」要是先剥「提」，「提醒」就被切成「醒」了。
		trimmed := tabooObjectStripTrailing(keyword)
		next, used := tabooObjectStripPrefix(trimmed, verbs)
		verbs += used
		trimmed = tabooObjectStripSuffix(next)
		if trimmed == keyword {
			break
		}
		keyword = trimmed
	}
	// 剥到只剩一两个字，多半剥过头了：宁可留原样。
	if len([]rune(keyword)) < 2 {
		return strings.TrimSpace(phrase)
	}
	return keyword
}

// TabooObjectContent 说这个短语里还有没有「那件事本身」。
//
// 剥掉开头的客套话、指类指示词与（最多一个）动作词之后，还剩两个字以上才算
// 有内容：「给我弄」没有（「给我」是客套、「弄」是动作），「那种周报」有
// （剥掉「那种」还剩「周报」）。
//
// 采集端用它判断「触发词后面还有没有那件事」，消费端用同一把尺子折关键词 ——
// 两边判得不一样，画像里就会多出一条用户没禁过的硬过滤（§19.65）。
func TabooObjectContent(phrase string) string {
	trimmed := strings.TrimSpace(phrase)
	if trimmed == "" {
		return ""
	}
	verbs := 0
	for round := 0; round < tabooObjectStripRounds; round++ {
		next := tabooObjectStripTrailing(trimmed)
		next, used := tabooObjectStripPrefix(next, verbs)
		verbs += used
		if next == trimmed {
			break
		}
		trimmed = next
	}
	if len([]rune(trimmed)) < 2 {
		return ""
	}
	return trimmed
}

// tabooObjectStripPrefix 去掉对象开头的一个立场词 / 客套话 / 指类指示词 / 动作词。
//
// 第二个返回值是**剥掉了几个动作词**：动作词最多剥一个 —— 剥第二个就会把词
// 切坏（「发说明书」→「说明书」→「明书」）。
func tabooObjectStripPrefix(phrase string, verbs int) (string, int) {
	// 立场词排在最前：它包着的是那件事（「每次都写测试」里那件事是「写测试」）。
	if trimmed := tabooObjectStripScope(phrase); trimmed != phrase {
		return trimmed, 0
	}
	for _, prefix := range TabooObjectPoliteness {
		if trimmed, ok := tabooObjectTrimPrefix(phrase, prefix); ok {
			return trimmed, 0
		}
	}
	for _, prefix := range TabooObjectPointers {
		if trimmed, ok := tabooObjectTrimPrefix(phrase, prefix); ok {
			return trimmed, 0
		}
	}
	if verbs > 0 {
		return phrase, 0
	}
	for _, prefix := range TabooObjectVerbs {
		if trimmed, ok := tabooObjectTrimPrefix(phrase, prefix); ok {
			trimmed = tabooObjectStripTrailer(trimmed)
			// 动作词后面那个「我」是那个动作的**受事**（「问**我**需求」），
			// 不是被禁的那件事 —— 留着它，折出来的词永远匹配不上。
			trimmed = tabooObjectStripPatient(trimmed)
			if tabooObjectTooShort(trimmed) {
				// 剥完只剩一个字：多半把词切坏了（「提醒」剥「提」→「醒」）。
				// 半截词在候选文案里永远不会出现，用户明说的禁令一条都挡不住
				// （§11.5）。宁可留着那个动作词。
				continue
			}
			return trimmed, 1
		}
	}
	return phrase, 0
}

// tabooObjectTrimPrefix 剥掉一个前缀；剥完什么都不剩就当没剥。
func tabooObjectTrimPrefix(phrase string, prefix string) (string, bool) {
	if !strings.HasPrefix(phrase, prefix) {
		return phrase, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(phrase, prefix))
	if trimmed == "" {
		return phrase, false
	}
	return trimmed, true
}

// tabooObjectTrimSuffix 剥掉一个后缀；剥完什么都不剩就当没剥。
func tabooObjectTrimSuffix(phrase string, suffix string) (string, bool) {
	if !strings.HasSuffix(phrase, suffix) {
		return phrase, false
	}
	trimmed := strings.TrimSpace(strings.TrimSuffix(phrase, suffix))
	if trimmed == "" {
		return phrase, false
	}
	return trimmed, true
}

// tabooObjectPronounWords 是「说话人自己」的那些词。
//
// 中文里「我」可以是那件事的一部分（「我方需求」），但更常见的是动作词的
// **受事**：「提醒我」「问我需求」「发邮件给我」—— 用户在说「别对我做这件
// 事」。
//
// 留着它，折出来的词（「醒我」「我需求」「邮件给我」）在候选文案里**永远
// 不会出现** → 用户明说的长期禁令一条候选都挡不住（§11.5：雷区是硬过滤）。
//
// 长词在前：「我们」不能被剥成「们」。
var tabooObjectPronounWords = []string{"我们", "我"}

// tabooObjectPronounKeepSuffixes 是剥掉代词之后不许出现的词尾。
//
// 「自」「己」—— 前面那个「我」是「自我」「自己」的一部分，不是受事。
var tabooObjectPronounKeepSuffixes = []string{"自", "己"}

// tabooObjectBreaksWord 说剥掉代词之后是不是把一个词拆了。
//
// 「自我」「我们自己」里的「我」是**词的一部分**：剥掉它剩下的是「分析自」
// 「自己」这种半截词，在候选文案里永远不会出现（§11.5）。
func tabooObjectBreaksWord(trimmed string) bool {
	for _, keep := range tabooObjectPronounKeepSuffixes {
		if strings.HasSuffix(trimmed, keep) {
			return true
		}
	}
	return false
}

// tabooObjectTooShort 说这个词是不是短得没法当关键词用。
//
// 两个字以下是半截词（「醒」「我」）—— 候选文案里**永远不会出现**，当关键词
// 等于没记（§11.5）。
func tabooObjectTooShort(phrase string) bool {
	return len([]rune(strings.TrimSpace(phrase))) < 2
}

// tabooObjectStripTrailing 剥掉对象**末尾**的客套话与说话人自己。
//
// 「发邮件给我」→「发邮件」、「提醒我」→「提醒」。
//
// **在剥动作词之前跑**：「提醒我」要是先剥「提」，「提醒」就被切成「醒」了。
//
// 剥到不足两个字就当没剥（「自我」不许剥成「自」）。
func tabooObjectStripTrailing(phrase string) string {
	for _, politeness := range TabooObjectPoliteness {
		if trimmed, ok := tabooObjectTrimSuffix(phrase, politeness); ok {
			return trimmed
		}
	}
	for _, pronoun := range tabooObjectPronounWords {
		if trimmed, ok := tabooObjectTrimSuffix(phrase, pronoun); ok {
			if tabooObjectBreaksWord(trimmed) {
				continue
			}
			return trimmed
		}
	}
	return phrase
}

// tabooObjectStripPatient 剥掉动作词后面紧跟的受事代词。
//
// 「问我需求」里那个「我」是「问」的受事（ask me），不是被禁的那件事；
// 「问我的需求」里还跟着个「的」—— 它是那个代词的一部分，一起走。
//
// 「我要需求」不动：那是客套话（「要」+「需求」），客套话那一路会剥干净。
func tabooObjectStripPatient(phrase string) string {
	for _, pronoun := range tabooObjectPronounWords {
		if !strings.HasPrefix(phrase, pronoun) {
			continue
		}
		for _, politeness := range TabooObjectPoliteness {
			if strings.HasPrefix(phrase, politeness) {
				return phrase
			}
		}
		trimmed := strings.TrimSpace(strings.TrimPrefix(phrase, pronoun))
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "的"))
		return trimmed
	}
	return phrase
}

// cleanObjectText 收拾干净「标记之后的那句话」。
//
// 收拾两件事：
//
//   - 剥掉开头的「用」——「别**用** Python」里那个「用」是标记吃剩的动词，
//     不是那件事的一部分；
//   - 去掉句末标点 ——「别用 Python.」里的句点也不是那件事的一部分。
//
// **两条写入口必须用同一把尺子**（§19.65）：关键词路（`evidence.go`）与纠正路
// （`correction.go`）取的是同一句话里的同一个对象 —— 两边各收拾一次，同一句
// 「以后别用 Python 了」就落成「用 Python」与「Python」两条：画像里同一条禁令
// 存了两遍（额度 §19.3），两路记下的也不是同一个结论。
func cleanObjectText(text string) string {
	trimmed := strings.TrimSpace(text)
	if rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "用")); rest != trimmed {
		trimmed = rest
	}
	// 句末的标点不是对象的一部分（英文尤其明显：「Never use Python.」）。
	trimmed = strings.TrimRight(trimmed, ".!?,;：:")
	return strings.TrimSpace(trimmed)
}

// tabooObjectStripScope 剥掉对象开头或结尾的一个立场词。
//
// 立场词夹在触发词与那件事中间时（中文「不要每次都写测试」、英文
// "don't write tests every time"），它不是那件事的一部分 —— 留着它，折出来
// 的词在候选文案里**永远匹配不到**（§11.5：用户明说的长期禁令一条候选都
// 挡不住，等于没记）。
//
// 一次只剥一个：剥完什么都不剩就当没剥（「以后」本身就是那件事的时候不该
// 剥成空）。
func tabooObjectStripScope(phrase string) string {
	for _, scope := range tabooObjectScopeWords {
		if trimmed, ok := tabooObjectTrimPrefix(phrase, scope); ok {
			return trimmed
		}
	}
	for _, scope := range tabooObjectScopeWords {
		if trimmed, ok := tabooObjectTrimSuffix(phrase, scope); ok {
			return trimmed
		}
	}
	return phrase
}

// tabooObjectStripTrailer 剥掉刚剥掉的动作词后面跟的助词与量词。
//
// 「发了那种报告」→「那种报告」、「弄个竞品分析」→「竞品分析」。
func tabooObjectStripTrailer(phrase string) string {
	// 数词 + 量词（「一份周报」里的「一份」）：量词跟在数词后面才是计数用的。
	if runes := []rune(phrase); len(runes) >= 3 && tabooObjectNumeralRune(runes[0]) {
		for _, trailer := range TabooObjectTrailers {
			if len([]rune(trailer)) != 1 || string(runes[1]) != trailer {
				continue
			}
			return strings.TrimSpace(string(runes[2:]))
		}
	}
	for _, trailer := range TabooObjectTrailers {
		if trimmed, ok := tabooObjectTrimPrefix(phrase, trailer); ok {
			return trimmed
		}
	}
	return phrase
}

// tabooObjectNumeralRune 说这个字是不是中文数词。
//
// 只认「一二两三四五六七八九十」与「几」「半」—— 它们后面跟量词时是计数
// 用的（「一份」「两个」），不当量词剥就会留下「一份周报」这种匹配不到的
// 词。
func tabooObjectNumeralRune(r rune) bool {
	switch r {
	case '一', '二', '两', '三', '四', '五', '六', '七', '八', '九', '十', '几', '半':
		return true
	}
	return false
}

// tabooObjectStripSuffix 去掉对象结尾的一个动作词。
//
// **只剥后面还剩一个拉丁词的时候**：中文里那个动作字常常是某个词的尾巴
// （「报告撰**写**」→「报告撰」），剥了就切坏了；拉丁词没这个问题
// （「Python **写**」→「Python」）。
//
// 这一条也顺带管住了「剥到只剩一个字」：中文词剥完不会还剩一个拉丁字母，
// 所以「写**作**」→「作」那种半截词压根剥不出来（「作」不是拉丁词）。
// 真剥到一个字母时，折词最后那道「剥过头就留原样」的兜底会把它退回去。
func tabooObjectStripSuffix(phrase string) string {
	for _, suffix := range TabooObjectSuffixes {
		if !strings.HasSuffix(phrase, suffix) {
			continue
		}
		trimmed := strings.TrimSpace(strings.TrimSuffix(phrase, suffix))
		if !tabooObjectEndsWithLatinWord(trimmed) {
			continue
		}
		return trimmed
	}
	return phrase
}

// tabooObjectEndsWithLatinWord 说这个取值是不是以一个拉丁词结尾。
//
// 「Python 写」剥掉尾部动作词后剩下「Python」—— 拉丁词，剥；「报告撰写」
// 剥掉之后剩下「报告撰」—— 最后一个字是中文，不剥。
func tabooObjectEndsWithLatinWord(value string) bool {
	runes := []rune(strings.TrimSpace(value))
	for i := len(runes) - 1; i >= 0; i-- {
		if tabooObjectWordRune(runes[i]) {
			return true
		}
		if !unicode.IsSpace(runes[i]) {
			return false
		}
	}
	return false
}

// tabooObjectWordRune 说这个字符是不是词内字符。
//
// **只认 ASCII 的字母、数字与下划线**：汉字、假名、西里尔字母都算**边界**。
//
// 直接用采集端那把尺子（`isWordBoundaryChar`），不另写一份：同一个包里两处写
// 同一个规则，迟早会漂（§19.65）。
func tabooObjectWordRune(r rune) bool {
	if r >= utf8.RuneSelf {
		return false
	}
	return !isWordBoundaryChar(byte(r))
}

// tabooObjectScopeWords 是「往后的立场」的那些词。
//
// 「以后」「永远」这类通常在触发词**前面**（「以后别再写测试」），而「每次都」
// 这类常常夹在触发词与那件事**中间**（「不要每次都写测试」）—— 触发词后面紧
// 跟着的那截**不总是**那件事本身。中文在前、英文在后（"don't write tests
// every time"），所以两头都要认。
//
// **立场表（`standingScopePattern`）用的是同一份词表** —— 立场表认「每次」，
// 这把尺子也得认「每次」：同一个包里两处写同一个规则，迟早会漂（§19.65）。
var tabooObjectScopeWords = []string{
	"从今以后", "今后以后", "以后", "今后", "永远", "再也", "真的", "千万", "绝对", "务必",
	"每次都", "每次", "every time",
}

// tabooHeadTailWords 是触发词前面那段**末尾**的连接词与语气词。
var tabooHeadTailWords = []string{"就", "也", "啊", "呀", "呢", "吧", "了", "的", "哦", "嘛"}

// extractTabooObject 取雷区对象。
//
// 触发词**后面**通常是用户说的那件事（「以后别再生成 PDF」→「生成 PDF」），
// 但用户也常把对象放在**前面**：「以后那种报告就别再给我弄了」—— 触发词
// 后面只有「给我弄」，那件事在前面。
//
// 后面没有内容词时改取前面那一段，但**只取指类名词短语**（那种 / 这种 /
// 这类 / 此类 开头）：猜错一次就是一条**永不过期的硬过滤**（§10.3 的「宁可
// 漏、不可错」）——「以后写代码就别再给我弄了」里前面那段是话题，不是被禁
// 的那件事。
func extractTabooObject(clause string, keyword string) string {
	tail := extractSignalObject(clause, keyword)
	// 与纠正路同一把尺子（§19.65）：同一句话里的同一个对象，两边不能收拾出
	// 两个字符串（「用 Python」与「Python」）—— 画像里那就会多一条重复的雷区。
	tail = cleanObjectText(tail)
	// 触发词**后面**什么都没说时，extractSignalObject 兜底返回的就是触发词
	// 本身（「以后别再」→「别再」）。那是**标记**不是那件事 —— 记下来是一条
	// 用户没说过的话（「别再」当雷区），还挡不住任何候选。
	if tail == keyword {
		tail = ""
	}
	if TabooObjectContent(tail) != "" {
		return strings.TrimSpace(tail)
	}
	// 触发词后面没有那件事 —— 看看它是不是放在**前面**（「以后那种报告就别再
	// 给我弄了」）。取不到就不写：记一条「给我弄」这种碎片既不挡任何候选，
	// 又占掉会话额度（§19.3），画像里还多一条用户没说过的话。
	return extractTabooHeadObject(clause, keyword)
}

// extractTabooHeadObject 取触发词**之前**的那件事。
//
// 只认「指类名词短语」：那一段以指示词开头（那种 / 这种 / 这类 / 此类），
// 说明用户**指着**某一类东西说「别再弄了」—— 那就是被禁的那件事。
//
// 前面是话题而不是对象时不取：「以后写代码就别再给我弄了」里前面那段没
// 有指示词，宁可漏（§10.3）。
func extractTabooHeadObject(clause string, keyword string) string {
	idx := strings.Index(clause, keyword)
	if idx <= 0 {
		return ""
	}
	return tabooHeadObject(clause[:idx])
}

// tabooHeadObject 从触发词**前面**那一段里取被禁的那件事。
//
// 纠正路与关键词路共用这一段逻辑（§19.65）：两条路都是「雷区」的写入口，
// 各取各的就会一条路记「那种报告」、另一条记「给我弄」。
func tabooHeadObject(head string) string {
	head = strings.TrimSpace(head)
	// 立场词与折词那把尺子共用一份词表（§19.65）。
	for {
		trimmed := tabooObjectStripScope(head)
		if trimmed == head {
			break
		}
		head = trimmed
	}
	for {
		trimmed := strings.TrimSpace(strings.TrimSuffix(head, tabooHeadTailWords[0]))
		for _, tail := range tabooHeadTailWords[1:] {
			trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, tail))
		}
		if trimmed == head {
			break
		}
		head = trimmed
	}
	if head == "" {
		return ""
	}
	for _, pointer := range TabooObjectPointers {
		if strings.HasPrefix(head, pointer) {
			return head
		}
	}
	return ""
}
