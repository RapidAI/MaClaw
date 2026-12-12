package guiapp

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 阶段四 · 召回层（§11.4）。
//
// 召回是**便宜**的一步：不调模型，只把「可能值得做」的候选算出来。
//
//   - 机层：M8 那五类倾向，每一类都出候选 —— 不再只出一类（§11.4）。
//   - 人层：画像里的当前主线 / 领域 / 工具推出的方向。
//
// 雷区在**召回阶段**硬过滤：用户说过不要再碰的东西不是「排在最后」，
// 而是根本不出现（§11.5）。

const (
	// bubaoProfileCandidatePoolLimit 是候选池上限（D23：照 listwise 接口的约定）。
	bubaoProfileCandidatePoolLimit = 20
	// bubaoProfileMachinePerClass 是每一类机层候选的条数。
	//
	// 一条不够：模型常给同一类里的另一个项目写文案，池里没有它，那条文案
	// 会被丢掉，卡就退回规则兜底。三条足够覆盖「最近还在动的几个」。
	bubaoProfileMachinePerClass = 3
	// bubaoProfileHumanCandidateLimit 是人层候选的上限。
	bubaoProfileHumanCandidateLimit = 5
)

// 召回分（客观依据）。
//
// 分数是**召回顺序的依据**，不是最终顺序：最终顺序由排序器的有界加分决定
// （§11.5）。分数只表达「这条候选有多硬」——
//
//   - 机层判定的那一类：画像的形状直接指向它；
//   - 人层命中「当前主线」：用户自己说过这阵子在忙什么；
//   - 人层命中「领域/工具」：只是擅长，不一定是眼下在忙。
const (
	bubaoProfileScoreMachineWinner = 3.0
	bubaoProfileScoreMachine       = 2.0
	bubaoProfileScoreProfileFocus  = 3.0
	bubaoProfileScoreProfileDomain = 2.5
)

// bubaoProfileHumanFacts 是人层画像里跟「推荐什么活」有关的那几条。
type bubaoProfileHumanFacts struct {
	// Domain 是「领域与专长」的取值（domain_expertise + technical_level）。
	Domain []string
	// Tools 是「工具偏好」的取值（preferred_languages + tool_preferences）。
	Tools []string
	// Goals 是「当前主线与目标」的取值。
	Goals []string
	// Delivery 是「交付偏好」的取值。
	Delivery []string
	// WorkPatterns 是「办事偏好」的取值：回流信号落在这一维度上
	// （用户接下 / 跳过了哪一类建议）。
	WorkPatterns []string
	// Rhythm 是「协作节奏」的取值：作息、活跃时段。
	//
	// 它决定排期句的钟点（§9.3 路径二）—— 写死的「每天早上 8:30」
	// 会排在他根本不在的时候。
	Rhythm []string
	// Taboos 是「雷区与禁忌」的取值：命中它们的候选不进候选池。
	Taboos []string
	// Summary 是人层渲染（排序器的 query 用它，不另造一份）。
	Summary string
}

// bubaoProfileHumanTone 是人层影响 M8 **文案**的那两样。
//
// 这两样都只改措辞，不放松任何一道守门（§9.3 路径二）。
type bubaoProfileHumanTone struct {
	// WorkPatterns 是「办事偏好」的取值：决定用哪个动词。
	WorkPatterns []string
	// Rhythm 是「协作节奏」的取值：决定排期句的钟点。
	Rhythm []string
}

// bubaoProfileHumanFactsFromModel 读一份画像里跟推荐有关的部分。
//
// 过期维度不取：过期的画像是「三年前的偏好」，不该拿来推今天的活（§15.3）。
func bubaoProfileHumanFactsFromModel(model *user.Model) bubaoProfileHumanFacts {
	facts := bubaoProfileHumanFacts{}
	if model == nil {
		return facts
	}
	profile := model.GetProfile()
	facts.Domain = append(facts.Domain, bubaoProfileDimensionValues(profile, user.DimensionDomainExpertise)...)
	facts.Domain = append(facts.Domain, bubaoProfileDimensionValues(profile, user.DimensionTechnicalLevel)...)
	facts.Tools = append(facts.Tools, bubaoProfileDimensionValues(profile, user.DimensionPreferredLanguages)...)
	facts.Tools = append(facts.Tools, bubaoProfileDimensionValues(profile, user.DimensionToolPreferences)...)
	facts.Goals = bubaoProfileDimensionValues(profile, user.DimensionCurrentGoals)
	facts.Delivery = bubaoProfileDimensionValues(profile, user.DimensionDeliveryPreferences)
	facts.WorkPatterns = bubaoProfileDimensionValues(profile, user.DimensionWorkPatterns)
	facts.Rhythm = bubaoProfileDimensionValues(profile, user.DimensionCollaborationRhythm)
	facts.Taboos = bubaoProfileTabooKeywords(bubaoProfileDimensionValues(profile, user.DimensionTaboos))
	facts.Summary = model.FormatHumanLayer()
	return facts
}

// bubaoProfileTabooPoliteness 是雷区对象开头的客套话。
//
// 这些是**整块**的（「给我」「帮我」），剥掉不会切坏后面的词。
var bubaoProfileTabooPoliteness = []string{"帮我", "给我", "替我", "我要"}

// bubaoProfileTabooPointers 是指类的指示词。
//
// 「那种周报」指的是**那一类**，不是某一件 —— 剥掉它，剩下的就是那件事本身；
// 留着它，这个词在候选文案里**永远不会出现**（候选写的是「做一份周报」
// 「周报工具」），用户明说的长期禁令一条候选都挡不住（§11.5：雷区是硬
// 过滤，不是排在后面）。
//
// 指件指示词（「这个 / 那个 / 这些 / 那些」）**不剥**：那指的是某一件，剥掉
// 剩下的常常是个泛称 ——「这个项目」→「项目」会把整张推荐表清空。宁可漏、
// 不可错（§10.3）。
var bubaoProfileTabooPointers = []string{"那种", "这种", "这类", "此类"}

// bubaoProfileTabooVerbs 是雷区对象开头的动作词。
//
// **最多剥一个** —— 动作词常常是某个词的头：「说」+「明书」（说明书）、
// 「发」+「用户中心的改动」、「提」+「交需求」。剥第二个就会把词切坏，
// 切坏的词在候选文案里**永远不会出现** → 用户明说的长期禁令一条候选都
// 挡不住（§11.5），连整类过滤都会失效（「说明书」是「知识文档」那一类的
// 关键词，关键词被切坏 → 那一类照发）。
//
// 两字动作词在前：它们**本身就是一个词**，剥掉整段才不会切坏后面的东西
// （「整理文档」→「文档」，而不是「理文档」）。
var bubaoProfileTabooVerbs = []string{
	"生成", "整理", "改用", "建立", "发布", "产出", "编写", "输出", "完成", "处理",
	"执行", "操作", "准备", "解决", "增加", "改进", "发送", "提交", "撰写", "汇报",
	"搞", "做", "写", "出", "改", "加", "提", "整", "弄", "用", "说", "问", "发", "建",
}

// bubaoProfileTabooSuffixes 是雷区对象**结尾**常见的动作词。
//
// 「禁止用 Python 写」记成「用 Python 写」，折出来是「Python 写」—— 候选
// 文案写的是「用 Python 重构登录模块」「Python 服务」，「Python 写」一条都
// 匹配不上：用户的禁令照样落空。尾部那个动作词不是那件事的一部分，剥掉它。
var bubaoProfileTabooSuffixes = []string{
	"生成", "写", "做", "搞", "弄", "发", "出", "建", "提", "整", "加", "改", "用", "说", "问",
}

// bubaoProfileTabooKeyword 把一句雷区折成能当关键词用的那个词。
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
func bubaoProfileTabooKeyword(phrase string) string {
	keyword := strings.TrimSpace(phrase)
	if keyword == "" {
		return ""
	}
	// 剥到不再变为止：客套话与指类指示词能叠三层（「给我弄那种周报」），
	// 固定两轮剥不完 —— 剥不完就留下「那种周报」这种在候选文案里永远不会
	// 出现的词，用户的长期禁令一条候选都挡不住。
	verbs := 0
	for round := 0; round < bubaoProfileTabooStripRounds; round++ {
		trimmed, used := bubaoProfileStripTabooPrefix(keyword, verbs)
		verbs += used
		trimmed = bubaoProfileStripTabooSuffix(trimmed)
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

// bubaoProfileStripTabooPrefix 去掉对象开头的一个客套话 / 指类指示词 / 动作词。
//
// 第二个返回值是**剥掉了几个动作词**：动作词最多剥一个 —— 剥第二个就会把词
// 切坏（「发说明书」→「说明书」→「明书」）。
func bubaoProfileStripTabooPrefix(phrase string, verbs int) (string, int) {
	for _, prefix := range bubaoProfileTabooPoliteness {
		if trimmed, ok := bubaoProfileTrimTabooPrefix(phrase, prefix); ok {
			return trimmed, 0
		}
	}
	for _, prefix := range bubaoProfileTabooPointers {
		if trimmed, ok := bubaoProfileTrimTabooPrefix(phrase, prefix); ok {
			return trimmed, 0
		}
	}
	if verbs > 0 {
		return phrase, 0
	}
	for _, prefix := range bubaoProfileTabooVerbs {
		if trimmed, ok := bubaoProfileTrimTabooPrefix(phrase, prefix); ok {
			return trimmed, 1
		}
	}
	return phrase, 0
}

// bubaoProfileTrimTabooPrefix 剥掉一个前缀；剥完什么都不剩就当没剥。
func bubaoProfileTrimTabooPrefix(phrase string, prefix string) (string, bool) {
	if !strings.HasPrefix(phrase, prefix) {
		return phrase, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(phrase, prefix))
	if trimmed == "" {
		return phrase, false
	}
	return trimmed, true
}

// bubaoProfileStripTabooSuffix 去掉对象结尾的一个动作词。
//
// **只剥后面还剩一个拉丁词的时候**：中文里那个动作字常常是某个词的尾巴
// （「报告撰**写**」→「报告撰」），剥了就切坏了；拉丁词没这个问题
// （「Python **写**」→「Python」）。
//
// 这一条也顺带管住了「剥到只剩一个字」：中文词剥完不会还剩一个拉丁字母，
// 所以「写**作**」→「作」那种半截词压根剥不出来（「作」不是拉丁词）。
// 真剥到一个字母时，折词最后那道「剥过头就留原样」的兜底会把它退回去。
func bubaoProfileStripTabooSuffix(phrase string) string {
	for _, suffix := range bubaoProfileTabooSuffixes {
		if !strings.HasSuffix(phrase, suffix) {
			continue
		}
		trimmed := strings.TrimSpace(strings.TrimSuffix(phrase, suffix))
		if !bubaoProfileEndsWithLatinWord(trimmed) {
			continue
		}
		return trimmed
	}
	return phrase
}

// bubaoProfileEndsWithLatinWord 说这个取值是不是以一个拉丁词结尾。
//
// 「Python 写」剥掉尾部动作词后剩下「Python」—— 拉丁词，剥；「报告撰写」
// 剥掉之后剩下「报告撰」—— 最后一个字是中文，不剥。
func bubaoProfileEndsWithLatinWord(value string) bool {
	runes := []rune(strings.TrimSpace(value))
	for i := len(runes) - 1; i >= 0; i-- {
		if bubaoProfileWordRune(runes[i]) {
			return true
		}
		if !unicode.IsSpace(runes[i]) {
			return false
		}
	}
	return false
}

// bubaoProfileTabooStripRounds 是折词最多剥几轮。
//
// 六轮够把叠起来的功能词剥干净（「给我弄那种周报」要三层），又不会没完没
// 了 —— 每一轮要么剥掉一点，要么直接收工。
const bubaoProfileTabooStripRounds = 6

// bubaoProfileTabooKeywords 把一整组雷区折成关键词。
func bubaoProfileTabooKeywords(taboos []string) []string {
	out := make([]string, 0, len(taboos))
	for _, taboo := range taboos {
		keyword := bubaoProfileTabooKeyword(taboo)
		if keyword == "" {
			continue
		}
		out = append(out, keyword)
	}
	return out
}

// bubaoProfileDimensionValues 取一个维度当前的取值（多值维度取全部）。
//
// 过期维度取不到值：它的值还在库里，但已经不该影响今天的活。
func bubaoProfileDimensionValues(profile user.Profile, name string) []string {
	dim, ok := user.ProfileDimension(profile, name)
	if !ok {
		return nil
	}
	ttl := user.DimensionTTL(name)
	if ttl > 0 && dim.IsExpired(time.Now(), ttl) {
		return nil
	}
	// **同一把尺子**（§19.65）：取值级时效与条数上限都在这一把里 ——
	// 推荐面与提示词面必须一致：过了期的取值不该推今天的活（§15.3），
	// 一堆取值也不该把推荐撑爆（§19.77）。
	//
	// 这一处以前只按**维度级**过期过滤：同一条维里某一条取值过期了，它照样
	// 跟着进推荐 —— 用户半年前才说过的偏好，还在推今天的活。
	values := dim.PromptValues(time.Now(), ttl)
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// tone 是人层影响 M8 **文案**的那两样。
//
// 协作节奏只在这里 —— 它改的是措辞（钟点），不改「推荐什么活」，所以
// 不算进 empty()：画像里只有一条作息时，层 1 不该因此就启用（D30 的门槛
// 是「有内容才启用」，内容指的是能指路的那些维度）。
func (facts bubaoProfileHumanFacts) tone() bubaoProfileHumanTone {
	return bubaoProfileHumanTone{WorkPatterns: facts.WorkPatterns, Rhythm: facts.Rhythm}
}

// empty 说画像里有没有跟推荐有关的取值。
//
// Summary 不算：它只是渲染，回流出来的字符串不代表画像有内容。
func (facts bubaoProfileHumanFacts) empty() bool {
	return len(facts.Domain) == 0 && len(facts.Tools) == 0 && len(facts.Goals) == 0 &&
		len(facts.Delivery) == 0 && len(facts.Taboos) == 0 && len(facts.WorkPatterns) == 0
}

// bubaoProfileCandidate 是候选池里的一条。
type bubaoProfileCandidate struct {
	// Key 是这条候选的身份：类 + 项目。
	Key string
	// Class 是这一条属于哪一类（schedule / finish / closeout / ...）。
	Class string
	// Source 是来路：machine（机层）/ profile（人层）。
	Source string
	// ProjectPath 与 ProjectName 是这件事在哪个项目里做。
	ProjectPath string
	ProjectName string
	// Title / Why / Prompt 是规则写的那一份文案（模型写不出来时的兜底）。
	Title  string
	Why    string
	Prompt string
	// Score 是召回分（客观依据）。
	Score float64
	// Match 是它为什么被召回（人层命中的那条画像取值）。
	Match string
}

// bubaoProfileCandidateKey 是一条候选的身份。
func bubaoProfileCandidateKey(class string, project BubaoProfileProject) string {
	return class + "|" + bubaoProfileProjectKey(project)
}

// bubaoProfileCandidateKeyParts 拆开候选身份：类 + 项目。
//
// 项目键里可能有竖线（那是一条目录路径），所以只在第一个竖线处拆。
func bubaoProfileCandidateKeyParts(key string) (string, string) {
	class, project, ok := strings.Cut(key, "|")
	if !ok {
		return "", key
	}
	return class, project
}

// bubaoProfileRecallCandidates 算出候选池。
//
// 顺序即召回顺序：机层在前（按五类的既有优先级），人层在后。排序器拿到的
// 就是这个顺序，它的有界加分只能把它挪动有限的几位（§11.5）。
func bubaoProfileRecallCandidates(profile BubaoUserProfile, facts bubaoProfileHumanFacts) []bubaoProfileCandidate {
	candidates := bubaoProfileMachineCandidates(profile, facts.tone())
	candidates = append(candidates, bubaoProfileProfileCandidates(profile, facts)...)
	// 同一个 key 只能有一条：排序器的输入就是候选 id（§11.4）。
	candidates = bubaoProfileMergeDuplicateCandidates(candidates)
	// 雷区硬过滤：命中的候选根本不进池子，不是排在后面。
	candidates = bubaoProfileDropTabooCandidates(candidates, facts.Taboos)
	if len(candidates) > bubaoProfileCandidatePoolLimit {
		candidates = candidates[:bubaoProfileCandidatePoolLimit]
	}
	// 按召回分排：机层赢的那一类分最高（3.0），其余机层 2.0、人层主线 3.0、
	// 人层领域 2.5。
	//
	// 这一步是**排序失败时的兜底**（§11.6）：拿不到模型的顺序就用召回分 ——
	// 不排的话，池子的顺序是五类的固定优先级，第一条未必是赢的那一类，
	// 「只出赢的那一类」就悄悄变成了「出固定优先级里的第一类」。
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})
	return candidates
}

// bubaoProfileMergeDuplicateCandidates 把候选池里同一个 key 的两条并成一条。
//
// 人层候选与机层候选可能指向**同一件事**：项目 X 既落在机层的「收尾」
// 那一类里，又因为画像里的一条取值命中了 X 而进了人层 —— 两条候选的 key
// 一样。
//
// key 必须唯一：排序器的输入就是候选 id。同一个 id 出现两次，模型怎么排
// 都排不对 —— 输出两遍是「重复 id」，只输出一遍是「漏排」，两种都让整份
// 排序作废（§11.6）。那不是排序坏了，是排序根本没跑成，还白花一次模型
// 调用。
//
// 合并的取法：**位置**留在机层那条（召回顺序的底座，赢的那一类仍在最前）；
// **文案**取人层那条（它的依据指着画像，比机层那句「最近还在动」更贴用户）；
// **分数**取高的那一条（两个口径都在同一把尺子上：机层 3.0/2.0、人层
// 3.0/2.5）。
func bubaoProfileMergeDuplicateCandidates(candidates []bubaoProfileCandidate) []bubaoProfileCandidate {
	if len(candidates) < 2 {
		return candidates
	}
	index := make(map[string]int, len(candidates))
	out := make([]bubaoProfileCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		at, ok := index[candidate.Key]
		if !ok {
			index[candidate.Key] = len(out)
			out = append(out, candidate)
			continue
		}
		merged := out[at]
		if merged.Source != "profile" && candidate.Source == "profile" {
			merged.Why = candidate.Why
		}
		if merged.Match == "" && candidate.Match != "" {
			merged.Match = candidate.Match
		}
		if candidate.Score > merged.Score {
			merged.Score = candidate.Score
		}
		out[at] = merged
	}
	return out
}

// bubaoProfileMachineCandidates 是机层候选：五类各出候选。
//
// 五类的顺序照 bubaoProfileClassOf 的既有优先级 —— 那一类判定出来的
// （机层赢的那一类）召回分最高。
func bubaoProfileMachineCandidates(profile BubaoUserProfile, tone bubaoProfileHumanTone) []bubaoProfileCandidate {
	winner := bubaoProfileClassOf(profile)
	classes := []string{
		bubaoProfileClassSchedule,
		bubaoProfileClassFinish,
		bubaoProfileClassCloseout,
		bubaoProfileClassVisibleResult,
		bubaoProfileClassRecentVisible,
	}
	grouped := bubaoProfileGroupProjectsByClass(profile)
	var out []bubaoProfileCandidate
	for _, class := range classes {
		projects := grouped[class]
		if len(projects) > bubaoProfileMachinePerClass {
			projects = projects[:bubaoProfileMachinePerClass]
		}
		for _, project := range projects {
			suggestion := bubaoProfileRuleSuggestion(class, project, profile, tone)
			score := bubaoProfileScoreMachine
			if class == winner {
				score = bubaoProfileScoreMachineWinner
			}
			out = append(out, bubaoProfileCandidate{
				Key:         bubaoProfileCandidateKey(class, project),
				Class:       class,
				Source:      "machine",
				ProjectPath: project.Path,
				ProjectName: project.Name,
				Title:       suggestion.Title,
				Why:         suggestion.Why,
				Prompt:      suggestion.Prompt,
				Score:       score,
			})
		}
	}
	return out
}

// bubaoProfileGroupProjectsByClass 把项目分到五类里，**一个项目只进一类**
// （§11.4 的「去重、按项目归类」）。
//
// 以前是「每一类各自挑项目」（`bubaoProfileProjectInClass`）：那五类里
// `visible-result` 与 `recent-visible` 对**任何**项目都成立，于是同一个项目
// 在池子里出现两次（两个 id、两句文案）—— 排序器要为同一件事付两次 id，
// 池子 20 个名额里只有 12-14 个不同项目就是这么来的；而模型若把同一个项目
// 只写一次 → 长度对不上 → **整份排序作废**（§11.6）：排序这一层就等于没跑，
// 还白花一次模型调用。
//
// 归类用 `bubaoProfileClassForProject` —— 跟人层候选、与赢家那一类
// （`bubaoProfileClassOf`）是同一把尺子：机层与人层说的是同一件事，两条
// 候选才会并成一条（`bubaoProfileMergeDuplicateCandidates`）。
//
// **每一类仍然各出候选**（§11.4 的放宽）：五支都还在，只是同一个项目不再
// 同时落进两支。
func bubaoProfileGroupProjectsByClass(profile BubaoUserProfile) map[string][]BubaoProfileProject {
	out := make(map[string][]BubaoProfileProject, 5)
	for _, project := range profile.Projects {
		class := bubaoProfileClassForProject(project, profile)
		if class == "" {
			continue
		}
		out[class] = append(out[class], project)
	}
	for class, projects := range out {
		sort.SliceStable(projects, func(i, j int) bool {
			return bubaoProfileNewerThan(projects[i], projects[j])
		})
		out[class] = projects
	}
	return out
}

// bubaoProfileProfileCandidates 是人层候选：画像推出来的方向。
//
// 当前主线最强 —— 用户自己说过这阵子在忙什么；领域与工具次之 —— 那是
// 「擅长什么」，不一定是眼下在忙什么。
func bubaoProfileProfileCandidates(profile BubaoUserProfile, facts bubaoProfileHumanFacts) []bubaoProfileCandidate {
	if facts.empty() {
		return nil
	}
	var out []bubaoProfileCandidate
	seen := map[string]bool{}
	add := func(candidate bubaoProfileCandidate) bool {
		if seen[candidate.Key] {
			return true
		}
		seen[candidate.Key] = true
		out = append(out, candidate)
		return len(out) < bubaoProfileHumanCandidateLimit
	}
	for _, goal := range facts.Goals {
		for _, project := range bubaoProfileProjectsMatching(profile, goal) {
			candidate, ok := bubaoProfileProfileCandidate(profile, project, goal, true, facts.tone())
			if !ok {
				continue
			}
			if !add(candidate) {
				return out
			}
		}
	}
	values := append(append([]string{}, facts.Domain...), facts.Tools...)
	for _, value := range values {
		for _, project := range bubaoProfileProjectsMatching(profile, value) {
			candidate, ok := bubaoProfileProfileCandidate(profile, project, value, false, facts.tone())
			if !ok {
				continue
			}
			if !add(candidate) {
				return out
			}
		}
	}
	return out
}

// bubaoProfileProfileCandidate 把一条画像命中变成候选。
//
// 候选必须点名项目：M8 的守门要求每条建议都能落到用户自己的项目上。
func bubaoProfileProfileCandidate(profile BubaoUserProfile, project BubaoProfileProject, match string, focus bool, tone bubaoProfileHumanTone) (bubaoProfileCandidate, bool) {
	class := bubaoProfileClassForProject(project, profile)
	if class == "" {
		return bubaoProfileCandidate{}, false
	}
	suggestion := bubaoProfileRuleSuggestion(class, project, profile, tone)
	score := bubaoProfileScoreProfileDomain
	if focus {
		score = bubaoProfileScoreProfileFocus
	}
	why := fmt.Sprintf("你擅长%s —— 「%s」正好用得上", match, project.Name)
	if focus {
		why = fmt.Sprintf("这阵子在忙%s —— 「%s」正是这件", match, project.Name)
	}
	return bubaoProfileCandidate{
		Key:         bubaoProfileCandidateKey(class, project),
		Class:       class,
		Source:      "profile",
		ProjectPath: project.Path,
		ProjectName: project.Name,
		Title:       suggestion.Title,
		Why:         why,
		Prompt:      suggestion.Prompt,
		Score:       score,
		Match:       match,
	}, true
}

// bubaoProfileClassForProject 说这个项目属于哪一类。
//
// 顺序照五类本来的意思：反复做的那一类优先，其次是开了没收尾的、
// 冷掉的、剩下就一个的、还有项目的。
func bubaoProfileClassForProject(project BubaoProfileProject, profile BubaoUserProfile) string {
	if len(profile.Threads) > 0 && bubaoProfileProjectIsType(project, profile, profile.Threads[0]) {
		return bubaoProfileClassSchedule
	}
	if !(project.HasOutput || len(project.Artifacts) > 0) {
		return bubaoProfileClassFinish
	}
	if project.Stale {
		return bubaoProfileClassCloseout
	}
	if len(profile.Projects) == 1 {
		return bubaoProfileClassVisibleResult
	}
	return bubaoProfileClassRecentVisible
}

// bubaoProfileProjectsMatching 找出名字或标签命中这条画像取值的项目。
func bubaoProfileProjectsMatching(profile BubaoUserProfile, value string) []BubaoProfileProject {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	var out []BubaoProfileProject
	for _, project := range profile.Projects {
		if bubaoProfileProjectHasValue(project, value) {
			out = append(out, project)
		}
	}
	return out
}

// bubaoProfileProjectHasValue 说项目的名字或标签里有没有这条取值。
func bubaoProfileProjectHasValue(project BubaoProfileProject, value string) bool {
	if bubaoProfileTextHasValue(project.Name, value) {
		return true
	}
	for _, tag := range project.Tags {
		if bubaoProfileTextHasValue(tag, value) {
			return true
		}
	}
	return false
}

// bubaoProfileTextHasValue 说文本里有没有这条取值。
//
// 带拉丁字母的取值按**词边界**匹配：「Go」不该命中「Google」。
func bubaoProfileTextHasValue(text string, value string) bool {
	text = strings.TrimSpace(text)
	value = strings.TrimSpace(value)
	if text == "" || value == "" {
		return false
	}
	if !bubaoProfileASCIIWord(value) {
		return strings.Contains(strings.ToLower(text), strings.ToLower(value))
	}
	runes := []rune(strings.ToLower(text))
	target := []rune(strings.ToLower(value))
	for i := 0; i+len(target) <= len(runes); i++ {
		if string(runes[i:i+len(target)]) != string(target) {
			continue
		}
		if i > 0 && bubaoProfileWordRune(runes[i-1]) {
			continue
		}
		if i+len(target) < len(runes) && bubaoProfileWordRune(runes[i+len(target)]) {
			continue
		}
		return true
	}
	return false
}

// bubaoProfileASCIIWord 说这个取值是不是纯拉丁词。
func bubaoProfileASCIIWord(value string) bool {
	for _, r := range value {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// bubaoProfileWordRune 说这个字符是不是词内字符。
//
// **只认 ASCII 的字母、数字与下划线**：汉字、假名、西里尔字母都算**边界**。
//
// 这跟采集端 `corelib/user/evidence.go` 的 `isWordBoundaryChar` 是同一把
// 尺子。以前这里用的是 `unicode.IsLetter` —— 汉字也是 letter，于是**紧挨
// 汉字的拉丁取值永远匹配不上**：画像写着「VS Code」、项目叫「用VS Code重构
// 登录模块」→ 判成词内字符 → 匹配不上；雷区写着「Java」、候选文案写着
// 「用Java重构」→ 硬过滤漏放（§19.68）。
func bubaoProfileWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

// bubaoProfileDropTabooCandidates 把命中雷区的候选剔掉。
//
// 雷区是硬过滤：用户说过不要再碰 Y，Y 不该是「排在最后」，而是**不出现**
// （§11.5）。判定看候选的文案与项目名 —— 说的是同一件事就剔。
func bubaoProfileDropTabooCandidates(candidates []bubaoProfileCandidate, taboos []string) []bubaoProfileCandidate {
	if len(taboos) == 0 || len(candidates) == 0 {
		return candidates
	}
	out := make([]bubaoProfileCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if bubaoProfileCandidateHitsTaboo(candidate, taboos) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// bubaoProfileCandidateHitsTaboo 说候选是不是碰到了雷区。
func bubaoProfileCandidateHitsTaboo(candidate bubaoProfileCandidate, taboos []string) bool {
	haystack := strings.Join([]string{
		candidate.Title,
		candidate.Why,
		candidate.Prompt,
		candidate.ProjectName,
	}, " ")
	for _, taboo := range taboos {
		taboo = strings.TrimSpace(taboo)
		if taboo == "" {
			continue
		}
		if bubaoProfileTextHasValue(haystack, taboo) {
			return true
		}
	}
	return false
}
