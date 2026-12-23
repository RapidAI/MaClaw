package guiapp

import (
	"fmt"
	"sort"
	"strings"
	"time"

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
	// 旧版本按簿记标签沉淀出来的「反复做的同类活适合交出去」不是可靠结论：
	// 在所有消费点统一滤掉（空画像判断、类别打分、排序 query、摘要 digest），
	// 不能只过滤卡片渲染那一份。
	facts.WorkPatterns = bubaoProfileDropStaleRepeatWorkPatterns(facts.WorkPatterns)
	facts.Summary = bubaoProfileDropStaleRepeatWorkSummary(model.FormatHumanLayer())
	return facts
}

// bubaoProfileTabooKeyword 把一句雷区折成能当关键词用的那个词。
//
// 尺子在 corelib/user（user.TabooObjectKeyword）：采集端也要用同一把尺子
// 判断「触发词后面还有没有那件事本身」—— 两边各折一套就会对不上，画像里
// 就会多出一条用户其实没禁过的硬过滤（§19.65）。
func bubaoProfileTabooKeyword(phrase string) string {
	return user.TabooObjectKeyword(phrase)
}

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
//
// lang 是操作者的界面语言（空 = 中文）：候选单的文案在模型不可用时会
// 原样摆上兜底卡，生成时按界面语言出。
func bubaoProfileRecallCandidates(profile BubaoUserProfile, facts bubaoProfileHumanFacts, lang string) []bubaoProfileCandidate {
	candidates := bubaoProfileMachineCandidates(profile, facts.tone(), lang)
	candidates = append(candidates, bubaoProfileProfileCandidates(profile, facts, lang)...)
	// 同一个 key 只能有一条：排序器的输入就是候选 id（§11.4）。
	candidates = bubaoProfileMergeDuplicateCandidates(candidates)
	// 雷区硬过滤：命中的候选根本不进池子，不是排在后面。
	candidates = bubaoProfileDropTabooCandidates(candidates, facts.Taboos)
	// 按召回分排：机层赢的那一类分最高（3.0），其余机层 2.0、人层主线 3.0、
	// 人层领域 2.5。必须先排再截断，否则池子超 20 条时尾部高分的人层候选
	// 会被误裁掉。
	//
	// 这一步同时也是**排序失败时的兜底**（§11.6）：拿不到模型的顺序就用召回分 ——
	// 不排的话，池子的顺序是固定优先级，第一条未必是赢的那一类。
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Score > candidates[j].Score
	})
	if len(candidates) > bubaoProfileCandidatePoolLimit {
		candidates = candidates[:bubaoProfileCandidatePoolLimit]
	}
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

// bubaoProfileMachineCandidates 是机层候选：把适用场景放进候选池。
//
// 优先按 bubaoProfileClassOf 给赢的那一类最高召回分，同时补充 content-piece
// 和 news-brief 候选，让排序器有机会结合用户画像推出更有价值的任务，而不
// 只是围绕「设成定时任务」打转。
func bubaoProfileMachineCandidates(profile BubaoUserProfile, tone bubaoProfileHumanTone, lang string) []bubaoProfileCandidate {
	winner := bubaoProfileClassOf(profile)
	classes := []string{
		bubaoProfileClassFinish,
		bubaoProfileClassCloseout,
		bubaoProfileClassContentPiece,
		bubaoProfileClassNewsBrief,
		bubaoProfileClassVisibleResult,
		bubaoProfileClassRecentVisible,
		bubaoProfileClassSchedule,
	}
	grouped := bubaoProfileGroupProjectsByClass(profile)
	var out []bubaoProfileCandidate
	for _, class := range classes {
		projects := grouped[class]
		if class == bubaoProfileClassContentPiece && len(projects) == 0 {
			for _, project := range profile.Projects {
				if bubaoProfileProjectHasMaterial(project) {
					projects = append(projects, project)
				}
			}
		} else if class == bubaoProfileClassNewsBrief && len(projects) == 0 && (profile.Focus != "" || len(profile.Threads) > 0) && len(profile.Projects) > 0 {
			projects = append(projects, profile.Projects[0])
		}
		if len(projects) > bubaoProfileMachinePerClass {
			projects = projects[:bubaoProfileMachinePerClass]
		}
		for _, project := range projects {
			suggestion := bubaoProfileRuleSuggestion(class, project, profile, tone, lang)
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
func bubaoProfileProfileCandidates(profile BubaoUserProfile, facts bubaoProfileHumanFacts, lang string) []bubaoProfileCandidate {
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
			candidate, ok := bubaoProfileProfileCandidate(profile, project, goal, true, facts.tone(), lang)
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
			candidate, ok := bubaoProfileProfileCandidate(profile, project, value, false, facts.tone(), lang)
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
func bubaoProfileProfileCandidate(profile BubaoUserProfile, project BubaoProfileProject, match string, focus bool, tone bubaoProfileHumanTone, lang string) (bubaoProfileCandidate, bool) {
	class := bubaoProfileClassForProject(project, profile)
	if class == "" {
		return bubaoProfileCandidate{}, false
	}
	suggestion := bubaoProfileRuleSuggestion(class, project, profile, tone, lang)
	score := bubaoProfileScoreProfileDomain
	if focus {
		score = bubaoProfileScoreProfileFocus
	}
	// lang 是操作者的界面语言（空 = 中文）：候选单的 why 在模型不可用时
	// 会原样摆上卡（规则兜底），生成时就按界面语言写。
	why := bubaoProfileCardUI(lang,
		fmt.Sprintf("You are good at %s — \"%s\" is where that applies", match, project.Name),
		fmt.Sprintf("你擅长%s —— 「%s」正好用得上", match, project.Name),
		fmt.Sprintf("你擅長%s —— 「%s」正好用得上", match, project.Name))
	if focus {
		why = bubaoProfileCardUI(lang,
			fmt.Sprintf("You have been busy with %s lately — \"%s\" is exactly that", match, project.Name),
			fmt.Sprintf("这阵子在忙%s —— 「%s」正是这件", match, project.Name),
			fmt.Sprintf("這陣子在忙%s —— 「%s」正是這件", match, project.Name))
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
// 先推进有实质产出的下一步，不把没做完或冷掉的项目一律推成定时任务：
// 没产出 → 收尾（finish）；冷掉了 → 交接（closeout）；已经做完、且确实
// 存在未覆盖的真重复 → 才归为排期（schedule）；否则单项目看产出、多项目
// 接着做。
func bubaoProfileClassForProject(project BubaoProfileProject, profile BubaoUserProfile) string {
	if !(project.HasOutput || len(project.Artifacts) > 0) {
		return bubaoProfileClassFinish
	}
	if project.Stale {
		return bubaoProfileClassCloseout
	}
	if repeat, ok := bubaoProfileScheduleRepeat(profile); ok && bubaoProfileProjectInRepeat(project, repeat) {
		return bubaoProfileClassSchedule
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
// 首尾为 ASCII 词字符的取值按**词边界**匹配（纯拉丁如「Go」、中英混排如
// 「Go 后端」「用 Go」均生效，避免命中「Google」「Django 后端」；而「C++」
// 末尾是符号，仍可命中「C++20」）。
func bubaoProfileTextHasValue(text string, value string) bool {
	text = strings.TrimSpace(text)
	value = strings.TrimSpace(value)
	if text == "" || value == "" {
		return false
	}
	target := []rune(strings.ToLower(value))
	needLeft := bubaoProfileWordRune(target[0])
	needRight := bubaoProfileWordRune(target[len(target)-1])
	if !needLeft && !needRight {
		return strings.Contains(strings.ToLower(text), string(target))
	}
	runes := []rune(strings.ToLower(text))
	for i := 0; i+len(target) <= len(runes); i++ {
		if string(runes[i:i+len(target)]) != string(target) {
			continue
		}
		if needLeft && i > 0 && bubaoProfileWordRune(runes[i-1]) {
			continue
		}
		if needRight && i+len(target) < len(runes) && bubaoProfileWordRune(runes[i+len(target)]) {
			continue
		}
		return true
	}
	return false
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
