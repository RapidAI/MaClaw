package guiapp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 阶段四 · 欢迎页的推荐卡片（§14.5）。
//
// 三层兜底：画像驱动 → 本机项目 → 固定表。固定表在前端，**一条不删**
// （D26）—— 它不需要画像、不需要模型、离线可用。后端只负责前两层；
// 前端拿不到东西时自己用那张表，任何时候都有卡片可点。

// bubaoProfileHighlightLimit 是一个类别给出的命中词上限。
//
// 命中词是给前端「找固定表里那几条」用的线索，不是画像内容 —— 一类的
// 关键词就那么几个，多了没用。
const bubaoProfileHighlightLimit = 8

// ProfileTaskSuggestion 是欢迎页上的一张卡片。
type ProfileTaskSuggestion struct {
	// ID 是这张卡的身份。
	ID string `json:"id"`
	// Kind 是卡片的来路：project（本机项目，画像驱动）。
	Kind string `json:"kind"`
	// Class 是建议类别（schedule / finish / closeout / visible-result /
	// recent-visible），点击卡片回流 suggestion_accepted 时传回后端映射为
	// 规范的办事方式短语，避免把具体项目标题直接写进 work_patterns。
	Class string `json:"class,omitempty"`
	// Category 是它属于哪一类（8 类之一；D28：不新增类别）。
	Category string `json:"category"`
	// Title 一句话说清要做什么；Detail 一句话说清为什么是现在。
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Prompt 是用户点下之后填进输入框的那句原话。
	Prompt string `json:"prompt"`
	// ProjectPath / ProjectName 是它落在哪个项目上。
	ProjectPath string `json:"project_path,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	// Source 是这一层：profile（画像驱动）/ project（本机项目驱动）。
	Source string `json:"source"`
}

// ProfileTaskSuggestionsResult 是整份推荐。
type ProfileTaskSuggestionsResult struct {
	// Suggestions 是画像或本机项目驱动的卡片。没有就空 —— 前端用固定表。
	Suggestions []ProfileTaskSuggestion `json:"suggestions"`
	// Categories 是那 8 类的顺序（按画像排；没有画像就是原顺序）。
	Categories []string `json:"categories"`
	// Excluded 是整类不发的那几类（雷区命中类名）。
	Excluded []string `json:"excluded"`
	// Blocked 是雷区取值：前端用它把固定表里命中雷区的卡片藏掉。
	Blocked []string `json:"blocked"`
	// Highlights 是按类别给出的命中词：画像里的哪条取值命中了这一类的
	// 哪个关键词。
	//
	// 前端拿它把固定表里命中的那几条排到这一类的前面（§14.6 的第一条候选
	// 来源：条目级别的提升 —— 以前只有类别顺序的提升，条目那一层一直没做）。
	Highlights map[string][]string `json:"highlights,omitempty"`
	// Source 是这一份来自哪一层：profile / project / empty。
	Source string `json:"source"`
	// Mode 是画像总开关当时的模式（off / shadow / on）。
	Mode string `json:"mode"`
}

// bubaoProfileTaskCategory 是欢迎页那 8 类里的一类（D28：仍用现有 8 类）。
//
// Keys 是「画像取值命中这一类」的关键词。顺序与前端那张表一致。
type bubaoProfileTaskCategory struct {
	ID    string
	Label string
	Keys  []string
}

var bubaoProfileTaskCategories = []bubaoProfileTaskCategory{
	{ID: "business", Label: "经营分析", Keys: []string{"经营", "商业", "竞品", "市场", "销售", "收入", "利润", "增长", "客户", "合同", "财报"}},
	{ID: "ops", Label: "运营排障", Keys: []string{"运维", "排障", "故障", "部署", "上线", "监控", "告警", "事故", "值班", "容量"}},
	{ID: "research", Label: "科研资料", Keys: []string{"科研资料", "文献", "论文", "研究", "实验", "课题", "综述"}},
	{ID: "grant", Label: "科研申报", Keys: []string{"科研申报", "申报", "基金", "立项", "标书", "优青", "杰青", "自然科学基金"}},
	{ID: "writing", Label: "写作/沟通", Keys: []string{"写作", "邮件", "沟通", "汇报", "周报", "纪要", "文案", "通知"}},
	{ID: "knowledge", Label: "知识文档", Keys: []string{"知识", "文档", "资料", "手册", "规范", "faq", "总结", "说明书"}},
	{ID: "workflow", Label: "自动化流程", Keys: []string{"自动化", "流程", "定时", "脚本", "工作流", "批量", "流水线"}},
	{ID: "data", Label: "数据表格", Keys: []string{"数据", "表格", "看板", "指标", "统计", "报表", "excel", "csv"}},
}

// bubaoProfileTaskCategoryIDs 是那 8 类的 id，顺序即前端的默认顺序。
func bubaoProfileTaskCategoryIDs() []string {
	out := make([]string, 0, len(bubaoProfileTaskCategories))
	for _, category := range bubaoProfileTaskCategories {
		out = append(out, category.ID)
	}
	return out
}

// ProfileTaskSuggestions 返回欢迎页的推荐卡片（§14.5）。
//
// 层 1 画像驱动：画像有内容时，类别按画像排序、雷区命中的卡片整条不发、
// 当前主线命中的本机项目上卡片。
// 层 2 本机项目驱动：画像在 Hub 上却读不到时，用本机最近还在动的项目。
// 层 3 固定表：前端那张表，后端这里什么都不返回 —— 前端自己用它。
//
// 总开关（§18.1）：off 与 shadow 下画像**不影响推荐**，返回空结果，
// 前端照旧用固定表。shadow 只是把「本该推哪几条」记进对照日志。
func (a *App) ProfileTaskSuggestions() (ProfileTaskSuggestionsResult, error) {
	result := ProfileTaskSuggestionsResult{
		Categories: bubaoProfileTaskCategoryIDs(),
		Mode:       user.ResolveProfileMode(),
		Source:     "empty",
	}
	if a == nil {
		return result, nil
	}
	if user.ResolveProfileMode() == user.ProfileModeShadow {
		a.bubaoProfileRecordShadowTaskSuggestions()
	}
	if !user.ProfileModeInjects() {
		return result, nil
	}
	// 本机画像的实况先落到诊断状态：层 2 的判断（「画像在 Hub 上却读不到」）
	// 靠 `ProfileExists`，doctor 的维度数与过期数也靠它。
	a.syncProfileState(desktopUserID)
	facts := bubaoProfileHumanFactsFromModel(a.userModelForOwner(desktopUserID))
	projects, truncation := bubaoProfileProjectsSource(a)
	profile := bubaoProfileWithScheduled(bubaoProfileFinish(projects, truncation, a.GetCurrentLanguage()), bubaoProfileScheduledSource(a))
	if !facts.empty() {
		// 层 1 · 画像驱动。
		result.Source = "profile"
		result.Blocked = facts.Taboos
		result.Excluded = bubaoProfileExcludedCategories(facts.Taboos)
		result.Categories = bubaoProfileTaskCategoryOrder(bubaoProfileCategoryScores(bubaoProfileTaskCategoryValues(facts)))
		// 条目级别的提升（§14.6 的第一条候选来源）：画像命中的那些固定表
		// 条目，在它自己那一类里排到前面。
		result.Highlights = bubaoProfileCategoryHighlights(bubaoProfileTaskCategoryValues(facts))
		fallbackCategory := bubaoProfileFirstVisibleCategory(result.Categories, result.Excluded)
		matchValues := bubaoProfileTaskMatchValues(facts)
		result.Suggestions = bubaoProfileTaskCards(profile, matchValues, fallbackCategory, result.Excluded, facts.Taboos, facts.tone(), a.GetCurrentLanguage())
		// 若画像已有明确的项目/领域/主线/工具匹配词（matchValues 非空），则
		// 保持在层 1（已给出按画像排好的类别与高亮），不再跌落到层 2 把毫不
		// 相干的本机项目硬塞进当前第一类（例如把游戏项目塞进「科研申报」）。
		// 仅当 matchValues 为空（例如画像只有协作节奏等非匹配维）时才允许
		// 借层 2 展示本机活跃项目。
		if len(result.Suggestions) > 0 || len(matchValues) > 0 {
			return result, nil
		}
	}
	// 层 2 · 本机项目驱动：画像在 Hub 上却读不到（同步状态说那边有，本地是空的）。
	if user.CurrentSyncState().ProfileExistsFor(desktopUserID) && len(projects) > 0 {
		// 雷区照旧是硬过滤：画像读得到雷区时，命中雷区的项目一样不出卡片。
		fallbackCategory := bubaoProfileFirstVisibleCategory(result.Categories, result.Excluded)
		if fallbackCategory != "" {
			cards := bubaoProfileTaskCardsForProjects(profile, profile.Projects, fallbackCategory, facts.Taboos, facts.tone(), a.GetCurrentLanguage())
			if len(cards) > 0 {
				result.Source = "project"
				result.Suggestions = cards
				return result, nil
			}
		}
	}
	return result, nil
}

// bubaoProfileTaskCategoryValues 是给那 8 类打分用的取值。
//
// **含回流信号**：接受/跳过建议落在「办事偏好」上，「最近接受过的同类活」
// 得能把对应的那一类顶上来（§14.6 的第三条候选来源、§14.4 的快捷任务一行）。
// 维度值是一句办事方式（「反复做的活交给定时任务」），它靠的是那 8 类
// 自己的关键词（「定时」→ 自动化流程）—— 没有对应就别硬凑。
func bubaoProfileTaskCategoryValues(facts bubaoProfileHumanFacts) []string {
	values := bubaoProfileTaskMatchValues(facts)
	return append(values, facts.WorkPatterns...)
}

// bubaoProfileTaskMatchValues 是给「哪个项目」匹配用的取值。
//
// **不含回流信号**：那一维记的是一句办事方式，不是项目名或标签，拿它去
// 匹配项目会乱套 —— 它该决定的是「推哪一类」，不是「推哪个项目」。
func bubaoProfileTaskMatchValues(facts bubaoProfileHumanFacts) []string {
	values := append(append([]string{}, facts.Goals...), facts.Domain...)
	values = append(values, facts.Tools...)
	return values
}

// bubaoProfileCategoryForValue 是这条取值属于哪一类。
//
// 卡片归到**它自己命中的那一类**，不是全局分数最高的那一类 —— 归错了类，
// 卡片就会出现在一个跟它内容对不上的标签页下。取值定不出类时用兜底的那
// 一类：卡片不能没有归处。
func bubaoProfileCategoryForValue(value string, fallback string) string {
	scores := bubaoProfileCategoryScores([]string{value})
	best := ""
	bestScore := 0
	for _, category := range bubaoProfileTaskCategories {
		if scores[category.ID] > bestScore {
			best, bestScore = category.ID, scores[category.ID]
		}
	}
	if best == "" {
		return fallback
	}
	return best
}

// bubaoProfileCategoryMatch 是「一条取值在某类里命中的那个关键词」。
type bubaoProfileCategoryMatch struct {
	// Key 是命中的关键词。
	Key string
	// Score 是这次命中的分量：关键词越长越具体，完全相等再加两分。
	Score int
}

// bubaoProfileCategoryMatches 给出每一类命中的那些关键词。
//
// 一类可以命中好几个：取值「自然科学基金申报」在「科研申报」那一类里
// 命中「基金」「申报」「自然科学基金」三个 —— 条目级别的提升要靠它们
// （「搭建科研申报书框架」里有「申报」，没有「自然科学基金」）。
//
// **分数只取最长的那个**：比的是证据有多硬，不是命中了几个词（§11.5 的
// 有界加分）。完全相等的那个关键词一定是最长的（它整条等于取值，别的
// 关键词只能是它的子串），所以「最长 + 完全相等加两分」照旧成立。
func bubaoProfileCategoryMatches(values []string) map[string][]bubaoProfileCategoryMatch {
	out := map[string][]bubaoProfileCategoryMatch{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		lowered := strings.ToLower(value)
		for _, category := range bubaoProfileTaskCategories {
			for _, key := range category.Keys {
				key = strings.ToLower(key)
				exact := lowered == key
				if !exact && !strings.Contains(lowered, key) {
					continue
				}
				score := len([]rune(key))
				if exact {
					score += 2
				}
				out[category.ID] = append(out[category.ID], bubaoProfileCategoryMatch{Key: key, Score: score})
			}
		}
	}
	return out
}

// bubaoProfileCategoryScores 给每一类打分。
//
// 命中的关键词越长越具体：「科研申报」命中「科研申报」（4 字）而不是
// 「科研」（2 字），所以科研申报类排在科研资料类前面。完全相等的再加两分。
func bubaoProfileCategoryScores(values []string) map[string]int {
	scores := map[string]int{}
	for id, matches := range bubaoProfileCategoryMatches(values) {
		best := 0
		for _, match := range matches {
			if match.Score > best {
				best = match.Score
			}
		}
		if best > 0 {
			scores[id] = best
		}
	}
	return scores
}

// bubaoProfileCategoryHighlights 是按类别给出的命中词。
//
// **跟类别打分同一把尺子**：给类别打分的那一组取值，也拿来算命中词 ——
// 否则会出现「排第一的类别里一条固定条目都没被提升」。
func bubaoProfileCategoryHighlights(values []string) map[string][]string {
	matches := bubaoProfileCategoryMatches(values)
	if len(matches) == 0 {
		return nil
	}
	out := map[string][]string{}
	for _, category := range bubaoProfileTaskCategories {
		items := matches[category.ID]
		if len(items) == 0 {
			continue
		}
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Score != items[j].Score {
				return items[i].Score > items[j].Score
			}
			return len([]rune(items[i].Key)) > len([]rune(items[j].Key))
		})
		seen := map[string]bool{}
		keys := make([]string, 0, len(items))
		for _, item := range items {
			if seen[item.Key] {
				continue
			}
			seen[item.Key] = true
			keys = append(keys, item.Key)
			if len(keys) >= bubaoProfileHighlightLimit {
				break
			}
		}
		if len(keys) > 0 {
			out[category.ID] = keys
		}
	}
	return out
}

// bubaoProfileTaskCategoryOrder 按分数给那 8 类排序。
//
// 分数一样时保持原来的顺序 —— 没有画像依据的类别不该被谁挤下去。
func bubaoProfileTaskCategoryOrder(scores map[string]int) []string {
	type scored struct {
		id    string
		score int
		index int
	}
	items := make([]scored, 0, len(bubaoProfileTaskCategories))
	for index, category := range bubaoProfileTaskCategories {
		items = append(items, scored{id: category.ID, score: scores[category.ID], index: index})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].index < items[j].index
	})
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.id)
	}
	return out
}

// bubaoProfileExcludedCategories 是整类不发的那几类。
//
// 雷区说的是一整类事（「别再给我搞科研申报」）时，那一类一条都不发。
//
// **跟类别打分同一把尺子**（bubaoProfileCategoryMatches 的那张关键词表）：
// 以前这里比的是类别 Label，于是雷区写「竞品分析」时整类发不出去 ——
// 「经营分析」那一类的 Label 是「经营分析」，雷区值里没有它；可同一类别的
// 关键词表里有「竞品」，打分那一路就是按关键词算的。两把尺子 → 雷区既没
// 把那一类藏起来，又在打分那一路把这一类顶到最前面（§14.4 的「整类不发」
// 与 §14.9 的验收都指着关键词）。
func bubaoProfileExcludedCategories(taboos []string) []string {
	var out []string
	matches := bubaoProfileCategoryMatches(taboos)
	for _, category := range bubaoProfileTaskCategories {
		if len(matches[category.ID]) > 0 {
			out = append(out, category.ID)
		}
	}
	return out
}

// bubaoProfileFirstVisibleCategory 返回第一个未被雷区排除的分类；若全部被排除则为空。
func bubaoProfileFirstVisibleCategory(categories []string, excluded []string) string {
	excludedSet := make(map[string]bool, len(excluded))
	for _, id := range excluded {
		excludedSet[id] = true
	}
	for _, id := range categories {
		if !excludedSet[id] {
			return id
		}
	}
	return ""
}

// bubaoProfileTaskCards 是画像命中的项目卡片。
//
// 顺序即画像的证据强度：当前主线在最前，其次是领域与工具。
// 命中已排除分类（excluded）的卡片整类不发（§14.4），也不会把卡片落到前端已隐藏的分类页签里。
//
// lang 是操作者的界面语言（空 = 中文）：卡片文案是给用户看的推荐文案。
// shadow 对照记录那条路传 "" —— 日志是内部诊断，维持中文稳定。
func bubaoProfileTaskCards(profile BubaoUserProfile, values []string, fallbackCategory string, excluded []string, taboos []string, tone bubaoProfileHumanTone, lang string) []ProfileTaskSuggestion {
	excludedSet := make(map[string]bool, len(excluded))
	for _, id := range excluded {
		excludedSet[id] = true
	}
	var out []ProfileTaskSuggestion
	seen := map[string]bool{}
	for _, value := range values {
		targetCategory := bubaoProfileCategoryForValue(value, fallbackCategory)
		if targetCategory == "" || excludedSet[targetCategory] {
			continue
		}
		for _, project := range bubaoProfileProjectsMatching(profile, value) {
			key := bubaoProfileProjectKey(project)
			if seen[key] {
				continue
			}
			seen[key] = true
			if bubaoProfileTaskProjectBlocked(project, taboos) {
				continue
			}
			out = append(out, bubaoProfileTaskCard(profile, project, targetCategory, value, tone, lang))
			if len(out) >= 3 {
				return out
			}
		}
	}
	return out
}

// bubaoProfileTaskCardsForProjects 把本机项目变成卡片（层 2）。
//
// 命中雷区的项目不出卡片：雷区是硬过滤（§11.5）。
func bubaoProfileTaskCardsForProjects(profile BubaoUserProfile, projects []BubaoProfileProject, category string, taboos []string, tone bubaoProfileHumanTone, lang string) []ProfileTaskSuggestion {
	var out []ProfileTaskSuggestion
	seen := map[string]bool{}
	for _, project := range projects {
		key := bubaoProfileProjectKey(project)
		if seen[key] {
			continue
		}
		seen[key] = true
		if bubaoProfileTaskProjectBlocked(project, taboos) {
			continue
		}
		card := bubaoProfileTaskCard(profile, project, category, "", tone, lang)
		card.Source = "project"
		out = append(out, card)
		if len(out) >= 3 {
			break
		}
	}
	return out
}

// bubaoProfileTaskCard 把一个项目变成一张卡片。
//
// 文案照规则那一套：每张卡片都点名项目，用户点下去才知道是在哪件事上。
// lang 是操作者的界面语言（空 = 中文）。
func bubaoProfileTaskCard(profile BubaoUserProfile, project BubaoProfileProject, category string, match string, tone bubaoProfileHumanTone, lang string) ProfileTaskSuggestion {
	class := bubaoProfileClassForProject(project, profile)
	suggestion := bubaoProfileRuleSuggestion(class, project, profile, tone, lang)
	detail := bubaoProfileClassLabel(class, lang)
	if match != "" {
		detail = fmt.Sprintf("%s · %s", detail, match)
	}
	return ProfileTaskSuggestion{
		ID:          "project-" + bubaoProfileProjectKey(project),
		Kind:        "project",
		Class:       class,
		Category:    category,
		Title:       suggestion.Title,
		Detail:      detail,
		Prompt:      suggestion.Prompt,
		ProjectPath: project.Path,
		ProjectName: project.Name,
		Source:      "profile",
	}
}

// bubaoProfileTaskProjectBlocked 说这个项目是不是碰到了雷区。
func bubaoProfileTaskProjectBlocked(project BubaoProfileProject, taboos []string) bool {
	for _, taboo := range taboos {
		taboo = strings.TrimSpace(taboo)
		if taboo == "" {
			continue
		}
		if bubaoProfileProjectHasValue(project, taboo) {
			return true
		}
	}
	return false
}

// bubaoProfileClassLabel 是那一类的短标签（欢迎页卡片上的一句话）。
// lang 是操作者的界面语言（空 = 中文）。
func bubaoProfileClassLabel(class string, lang string) string {
	switch class {
	case bubaoProfileClassSchedule:
		return bubaoProfileCardUI(lang, "The repeated kind — scheduling it saves the daily chore", "反复做的那一类，排成定时任务更省事", "反覆做的那一類，排成定時任務更省事")
	case bubaoProfileClassFinish:
		return bubaoProfileCardUI(lang, "Opened but not finished — wrapping up beats opening another", "开了还没收尾，收尾比再开一件省时间", "開了還沒收尾，收尾比再開一件省時間")
	case bubaoProfileClassCloseout:
		return bubaoProfileCardUI(lang, "Cold for too long — hand it off", "冷掉太久了，该交接掉", "冷掉太久了，該交接掉")
	case bubaoProfileClassVisibleResult:
		return bubaoProfileCardUI(lang, "Just this one project — give it a visible result first", "就这一个项目，先做出能看的结果", "就這一個專案，先做出能看的結果")
	case bubaoProfileClassRecentVisible:
		return bubaoProfileCardUI(lang, "The one still moving — give it a visible result first", "最近还在动的那个，先做出能看的结果", "最近還在動的那個，先做出能看的結果")
	default:
		return ""
	}
}

// bubaoProfileRecordShadowTaskSuggestions 记下「本该推哪几条」（§18.1）。
func (a *App) bubaoProfileRecordShadowTaskSuggestions() {
	if a == nil {
		return
	}
	facts := bubaoProfileHumanFactsFromModel(a.userModelForOwner(desktopUserID))
	if facts.empty() {
		return
	}
	projects, truncation := bubaoProfileProjectsSource(a)
	// 对照日志是内部诊断：画像文案维持中文（lang 空 = zh-Hans），不跟界面语言走。
	profile := bubaoProfileWithScheduled(bubaoProfileFinish(projects, truncation, ""), bubaoProfileScheduledSource(a))
	values := bubaoProfileTaskMatchValues(facts)
	scores := bubaoProfileCategoryScores(bubaoProfileTaskCategoryValues(facts))
	order := bubaoProfileTaskCategoryOrder(scores)
	highlights := bubaoProfileCategoryHighlights(bubaoProfileTaskCategoryValues(facts))
	var parts []string
	for index, category := range order {
		if scores[category] > 0 {
			parts = append(parts, fmt.Sprintf("%s 排到第 %d 位", category, index+1))
		}
		if keys := highlights[category]; len(keys) > 0 {
			parts = append(parts, fmt.Sprintf("%s 类命中「%s」，固定条目排前面", category, strings.Join(keys, "、")))
		}
	}
	excluded := bubaoProfileExcludedCategories(facts.Taboos)
	fallbackCategory := bubaoProfileFirstVisibleCategory(order, excluded)
	// 对照日志是内部诊断：卡片文案维持中文，不跟界面语言走。
	for _, card := range bubaoProfileTaskCards(profile, values, fallbackCategory, excluded, facts.Taboos, facts.tone(), "") {
		parts = append(parts, card.Title)
	}
	if len(excluded) > 0 {
		parts = append(parts, fmt.Sprintf("排除分类：%s", strings.Join(excluded, "、")))
	}
	if len(facts.Taboos) > 0 {
		parts = append(parts, fmt.Sprintf("雷区过滤：%s", strings.Join(facts.Taboos, "、")))
	}
	if len(parts) == 0 {
		return
	}
	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindTaskSuggestions,
		OwnerID: desktopUserID,
		Payload: strings.Join(parts, "；"),
	})
}
