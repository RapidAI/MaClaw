package guiapp

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 画像这一轮定下的那一类。倾向那句话和卡上那一条建议共用这一个决定，
// 不再各写各的。空串是「这一类没有合格项目 / 没有项目」，卡上就不摆建议。
const (
	bubaoProfileClassSchedule      = "schedule"
	bubaoProfileClassFinish        = "finish"
	bubaoProfileClassCloseout      = "closeout"
	bubaoProfileClassVisibleResult = "visible-result"
	bubaoProfileClassRecentVisible = "recent-visible"
	bubaoProfileClassContentPiece  = "content-piece"
	bubaoProfileClassNewsBrief     = "news-brief"
)

// 开场白怎么说项目数。空串与 none 同义：窗口没有被截断。
const (
	bubaoProfileTruncationNone     = "none"
	bubaoProfileTruncationPageFull = "page_full"
	bubaoProfileTruncationCapped   = "capped"
)

// bubaoProfileModelCallCap 是同一天、同一批项目、事实变了之后最多再问模型
// 几次。用完就留着现有的卡，不改走规则。文案版本对不上的那一次重做不占
// 这个名额。
const bubaoProfileModelCallCap = 3

// bubaoProfileMachineTotalPatternZh 认「这台机器上有 N 个」（繁体同形认：
// zh-Hant 的开场白是繁体的，守门认不出它的词形就拦不住整机总数的说法）。
// 「这台机器上只有」不是这句：单项目那句不该被截断守门误杀（上=只 ≠ 上有）。
var bubaoProfileMachineTotalPatternZh = regexp.MustCompile(`[这這]台[机機]器上有\s*\d+\s*[个個]`)

// bubaoProfileMachineTotalPatternEn 是同一句在英文开场白里的词形
// （"this machine has N projects"）。校验跟开场白的语言走。
var bubaoProfileMachineTotalPatternEn = regexp.MustCompile(`(?i)this machine has\s*\d+`)

// bubaoProfileMachineTotalPatternFor 按界面语言取整机总数的词形。
func bubaoProfileMachineTotalPatternFor(lang string) *regexp.Regexp {
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageEnglish, appLanguageMongolian:
		return bubaoProfileMachineTotalPatternEn
	default:
		return bubaoProfileMachineTotalPatternZh
	}
}

// bubaoProfileScheduleClockPattern 读前端每日汇总的默认钟点。
var bubaoProfileScheduleClockPattern = regexp.MustCompile(`STEWARD_DIGEST_DEFAULT_(HOUR|MINUTE)\s*=\s*(\d+)`)

// bubaoProfileSpent 是一张卡今天已经用过的部分。
//
// 目录名单是编号建议的身份（小写路径；没有路径时用名字退路）。自写另有
// 一次。旧卡只有整卡标题、没有目录名单时，整张作废（含自写）。
type bubaoProfileSpent struct {
	Picked   string
	Paths    map[string]bool
	FreeText bool
	Skipped  bool
	Legacy   bool
}

// bubaoProfileWindowResult 是搜索窗口收成画像项目之后的结果。
type bubaoProfileWindowResult struct {
	Projects   []BubaoProfileProject
	Truncation string
}

// bubaoProfileRefresh 说这一次要不要再问模型。
type bubaoProfileRefresh struct {
	// Reuse 是同一天、同一批项目、事实摘要和文案版本都没变：直接用现有的卡。
	Reuse bool
	// KeepExisting 是摘要变了，但这一天的模型次数已经用完：留着现有的卡。
	KeepExisting bool
	// Call 是要再做一张。
	Call bool
	// ChargeCall 为真时，模型真的答上来才把次数加一。版本对不上的那一次重做不加。
	ChargeCall bool
}

// bubaoProfileActivityTime 解析项目的最近活动。解析失败或零时间都不算活动。
func bubaoProfileActivityTime(value string) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil || at.IsZero() {
		return time.Time{}, false
	}
	return at, true
}

// bubaoProfileNewerThan 说 candidate 是不是比 current 更近。
//
// 能解析的时间胜过不能解析的；都有时间则更晚的赢；都不能解析就留着先看到
// 的那一个（返回 false）。
func bubaoProfileNewerThan(candidate, current BubaoProfileProject) bool {
	candidateAt, candidateOK := bubaoProfileActivityTime(candidate.LastActivity)
	currentAt, currentOK := bubaoProfileActivityTime(current.LastActivity)
	if candidateOK != currentOK {
		return candidateOK
	}
	if !candidateOK {
		return false
	}
	return candidateAt.After(currentAt)
}

// bubaoProfileMostRecent 在 keep 留下的项目里取最近还在动的那一个。
// keep 为空时每个项目都算。
func bubaoProfileMostRecent(projects []BubaoProfileProject, keep func(BubaoProfileProject) bool) (BubaoProfileProject, bool) {
	var best BubaoProfileProject
	found := false
	for _, project := range projects {
		if keep != nil && !keep(project) {
			continue
		}
		if !found || bubaoProfileNewerThan(project, best) {
			best = project
			found = true
		}
	}
	return best, found
}

// bubaoProfileProjectKey 是建议落在哪个目录上。没有路径时用名字退路，
// 和规则里认项目的那把钥匙是同一把。
func bubaoProfileProjectKey(project BubaoProfileProject) string {
	if path := strings.TrimSpace(project.Path); path != "" {
		return strings.ToLower(path)
	}
	return "name:" + project.Name
}

// bubaoProfileProjectIsStalled 说这个项目是不是真的「冷掉了、需要交接」。
//
// 只有 1 条记录且已经产出的单次任务（例如两周前做完的一次性评估/查询）是
// 「已经做完的一次性活儿」，不是「冷了很久没人管、需要交接」的搁置项目。
// EntryCount == 0（未记录条数的旧数据/测试夹具）或 EntryCount > 1（多轮
// 持续项目）或尚未产出（!HasOutput）仍按 Stale 正常判定。
func bubaoProfileProjectIsStalled(project BubaoProfileProject) bool {
	if !project.Stale {
		return false
	}
	if project.HasOutput && project.EntryCount == 1 {
		return false
	}
	return true
}

// bubaoProfileHasActiveProject 说项目列表里是否还有近期活跃（未冷掉）的项目。
func bubaoProfileHasActiveProject(projects []BubaoProfileProject) bool {
	for _, project := range projects {
		if !project.Stale {
			return true
		}
	}
	return false
}

// bubaoProfileProjectSubstantive 用纯结构化信号判断项目是否是实质性项目
// （有产出物、多轮记录、手写标签、或明确的工程/工作流类型），用于在同一活跃
// 层级里优先挑选真正的持续项目，而不是单轮闲聊/一次性小任务。
func bubaoProfileProjectSubstantive(project BubaoProfileProject) bool {
	if len(project.Artifacts) > 0 || project.EntryCount > 1 || strings.TrimSpace(project.Kind) != "" {
		return true
	}
	for _, tag := range project.Tags {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" {
			continue
		}
		if trimmed == "coding_dev" || trimmed == "remote_coding_dev" || !bubaoProfileIsInternalTag(trimmed) {
			return true
		}
	}
	return false
}

// bubaoProfileBestActiveProject 在 keep 留下的项目里挑最值得推进的那一个：
// 优先未冷掉的项目，其次优先实质性项目，同层级取最近活跃的。
func bubaoProfileBestActiveProject(projects []BubaoProfileProject, keep func(BubaoProfileProject) bool) (BubaoProfileProject, bool) {
	var best BubaoProfileProject
	found := false
	better := func(candidate, current BubaoProfileProject) bool {
		if candidate.Stale != current.Stale {
			return !candidate.Stale
		}
		candSub := bubaoProfileProjectSubstantive(candidate)
		currSub := bubaoProfileProjectSubstantive(current)
		if candSub != currSub {
			return candSub
		}
		return bubaoProfileNewerThan(candidate, current)
	}
	for _, project := range projects {
		if keep != nil && !keep(project) {
			continue
		}
		if !found || better(project, best) {
			best = project
			found = true
		}
	}
	return best, found
}

// bubaoProfileClassOf 是这份画像赢的那一类。
//
// 优先级以「眼下最有价值的下一步」为准，避免冷掉的旧项目反客为主：
// 1. 有开了没收尾的项目 → 先收尾（finish）；
// 2. 存在未被定时任务覆盖的真重复 → 排成定时任务省时间（schedule）；
// 3. 单项目 → 看产出（visible-result）；
// 4. 有近期活跃项目 → 推进当前活跃项目（recent-visible）；
// 5. 全部项目都冷掉时 → 才建议收尾交接（closeout）。
func bubaoProfileClassOf(profile BubaoUserProfile) string {
	started, shipped := bubaoProfileShippedCounts(profile.Projects)
	switch {
	case started > 0 && started > shipped:
		return bubaoProfileClassFinish
	case bubaoProfileHasScheduleRepeat(profile):
		return bubaoProfileClassSchedule
	case len(profile.Projects) == 1:
		return bubaoProfileClassVisibleResult
	case bubaoProfileHasActiveProject(profile.Projects):
		return bubaoProfileClassRecentVisible
	case len(profile.Stalled) > 0:
		return bubaoProfileClassCloseout
	case len(profile.Projects) > 0:
		return bubaoProfileClassRecentVisible
	default:
		return ""
	}
}

// bubaoProfileProjectInClass 说这个项目能不能承接这一类。
// 这一类没有合格项目时不要改落到别的类。
func bubaoProfileProjectInClass(project BubaoProfileProject, profile BubaoUserProfile, class string) bool {
	switch class {
	case bubaoProfileClassSchedule:
		repeat, ok := bubaoProfileScheduleRepeat(profile)
		return ok && bubaoProfileProjectInRepeat(project, repeat)
	case bubaoProfileClassFinish:
		return !(project.HasOutput || len(project.Artifacts) > 0)
	case bubaoProfileClassCloseout:
		return bubaoProfileProjectIsStalled(project)
	case bubaoProfileClassVisibleResult, bubaoProfileClassRecentVisible:
		return true
	case bubaoProfileClassContentPiece:
		return bubaoProfileProjectHasMaterial(project)
	case bubaoProfileClassNewsBrief:
		return true
	default:
		return false
	}
}

// bubaoProfileProjectForClass 取这一类里最值得推进的那个项目。
func bubaoProfileProjectForClass(profile BubaoUserProfile, class string) (BubaoProfileProject, bool) {
	return bubaoProfileProjectForClassExcluding(profile, class, nil)
}

// bubaoProfileProjectForClassExcluding 取这一类里最值得推进、且不在 exclude 中的项目。
func bubaoProfileProjectForClassExcluding(profile BubaoUserProfile, class string, exclude map[string]bool) (BubaoProfileProject, bool) {
	notExcluded := func(project BubaoProfileProject) bool {
		if len(exclude) == 0 {
			return true
		}
		return !exclude[bubaoProfileProjectKey(project)]
	}
	switch class {
	case bubaoProfileClassSchedule:
		repeat, ok := bubaoProfileScheduleRepeat(profile)
		if !ok {
			return BubaoProfileProject{}, false
		}
		return bubaoProfileMostRecent(repeat.Projects, notExcluded)
	case bubaoProfileClassFinish:
		return bubaoProfileMostRecent(profile.Projects, func(project BubaoProfileProject) bool {
			return notExcluded(project) && !(project.HasOutput || len(project.Artifacts) > 0)
		})
	case bubaoProfileClassCloseout:
		return bubaoProfileMostRecent(profile.Projects, func(project BubaoProfileProject) bool {
			return notExcluded(project) && bubaoProfileProjectIsStalled(project)
		})
	case bubaoProfileClassVisibleResult:
		return bubaoProfileMostRecent(profile.Projects, notExcluded)
	case bubaoProfileClassRecentVisible:
		return bubaoProfileBestActiveProject(profile.Projects, notExcluded)
	case bubaoProfileClassContentPiece:
		return bubaoProfileBestActiveProject(profile.Projects, func(project BubaoProfileProject) bool {
			return notExcluded(project) && bubaoProfileProjectHasMaterial(project)
		})
	case bubaoProfileClassNewsBrief:
		return bubaoProfileBestActiveProject(profile.Projects, notExcluded)
	default:
		return BubaoProfileProject{}, false
	}
}

// bubaoProfileProjectIsDocumentWork 说这个项目交出的文件是不是都是文档。
// 没有扩展名的名字不算一份文档；混进一个非文档扩展名就不是。
func bubaoProfileProjectIsDocumentWork(project BubaoProfileProject) bool {
	saw := false
	for _, artifact := range project.Artifacts {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(artifact), "."))
		if ext == "" {
			continue
		}
		if !bubaoProfileDocumentExts[ext] {
			return false
		}
		saw = true
	}
	return saw
}

// bubaoProfileHandVerb 是这一件交待怎么说。文档类产出用整理材料、补说明；
// 其余仍是跑通一次。任务模式不跟着改。
//
// 人层「办事偏好」能反过来（§10.5）：偏好「先跑通」时，**文档类项目**的建议
// 也改成「跑通一次」；偏好「先写清楚」时反过来。两句话都是现成的，不新造文案。
//
// lang 是操作者的界面语言（空 = 中文）：这句嵌进建议的 prompt 里，跟
// 卡片文案同一语言。
func bubaoProfileHandVerb(project BubaoProfileProject, workPatterns []string, lang string) string {
	// 先认「先跑通」这档：「先跑再补文档」里也有「文档」，认错档就反了。
	if bubaoProfilePrefersRunFirst(workPatterns) {
		return bubaoProfileCardUI(lang, "get it running once end-to-end", "跑通一次", "跑通一次")
	}
	if bubaoProfilePrefersWriteFirst(workPatterns) {
		return bubaoProfileCardUI(lang, "organize the material on hand and fill in the missing docs", "整理手头的材料，补上缺的说明", "整理手頭的材料，補上缺的說明")
	}
	if bubaoProfileProjectIsDocumentWork(project) {
		return bubaoProfileCardUI(lang, "organize the material on hand and fill in the missing docs", "整理手头的材料，补上缺的说明", "整理手頭的材料，補上缺的說明")
	}
	return bubaoProfileCardUI(lang, "get it running once end-to-end", "跑通一次", "跑通一次")
}

// bubaoProfilePrefersRunFirst 说「办事偏好」是不是偏向「先跑通」。
//
// 认的是画像里那几句现成的话（§2.5 的中文关键词表）：「先跑通」「先跑起来」
// 「先跑再补文档」「直接做」。
func bubaoProfilePrefersRunFirst(values []string) bool {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.Contains(value, "跑通") || strings.Contains(value, "跑起来") ||
			strings.Contains(value, "先跑") || strings.Contains(value, "直接做") {
			return true
		}
	}
	return false
}

// bubaoProfilePrefersWriteFirst 说「办事偏好」是不是偏向「先写清楚」。
//
// 认的是「先写文档」「先给计划」那几句，以及模型抽出来的同义说法。
func bubaoProfilePrefersWriteFirst(values []string) bool {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.Contains(value, "先写") || strings.Contains(value, "写清楚") ||
			strings.Contains(value, "写文档") || strings.Contains(value, "先给计划") {
			return true
		}
	}
	return false
}

// bubaoProfileScheduleClock 读前端每日汇总的默认钟点。读不到就用 8 点 30 分，
// 那是这份常量今天的值；句子本身仍以读到的数字为准。
func bubaoProfileScheduleClock() (hour int, minute int) {
	hour, minute = 8, 30
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return hour, minute
	}
	path := filepath.Join(filepath.Dir(file), "frontend", "src", "components", "layout", "bubaoSteward.ts")
	raw, err := os.ReadFile(path)
	if err != nil {
		return hour, minute
	}
	for _, match := range bubaoProfileScheduleClockPattern.FindAllStringSubmatch(string(raw), -1) {
		value, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		switch match[1] {
		case "HOUR":
			hour = value
		case "MINUTE":
			minute = value
		}
	}
	return hour, minute
}

// bubaoProfileScheduleSentence 是排期建议里那句钟点。
//
// 默认跟今天逐字一样：时、分与前端那两个常量是同一对数字。
//
// 人层「协作节奏」说清了他在什么时段接活时，钟点落进那个时段（§9.3 路径二）：
// 写死的「每天早上 8:30」会排在他根本不在的时候 —— 排期这件事最忌讳
// 排在人不在的钟点上。
//
// lang 是操作者的界面语言（空 = 中文）：时段说法跟卡片文案同一语言。
func bubaoProfileScheduleSentence(rhythm []string, lang string) string {
	hour, minute := bubaoProfileScheduleClock()
	slot, hasSlot := bubaoProfileRhythmSlotOf(rhythm)
	prefix := ""
	if hasSlot {
		hour = (hour + slot.hourShift) % 24
		if hour < 0 {
			hour += 24
		}
	}
	switch normalizeAppLanguageKind(bubaoProfileCardLang(lang)) {
	case appLanguageEnglish, appLanguageMongolian:
		prefix = "Every morning"
		if hasSlot {
			prefix = bubaoProfileRhythmSlotPrefixEn(slot)
		}
		return fmt.Sprintf("%s at %d:%02d, summarize the work I have handed over.", prefix, hour, minute)
	case appLanguageZhHant:
		prefix = "每天早上"
		if hasSlot {
			prefix = bubaoProfileRhythmSlotPrefixHant(slot)
		}
		return fmt.Sprintf("%s %d:%02d，把我交待過的活匯總一次。", prefix, hour, minute)
	default:
		prefix = "每天早上"
		if hasSlot {
			prefix = slot.prefix
		}
		return fmt.Sprintf("%s %d:%02d，把我交待过的活汇总一次。", prefix, hour, minute)
	}
}

// bubaoProfileRhythmSlotPrefixEn 是节奏档的英文时段说法（按档位自带的
// 中文时段词对应，不按钟点挪移数 —— 那是排期钟点的事，不是档位的身份）。
func bubaoProfileRhythmSlotPrefixEn(slot bubaoProfileRhythmSlot) string {
	switch slot.prefix {
	case "每个周末":
		return "Every weekend"
	case "每天晚上":
		return "Every evening"
	case "每天下午":
		return "Every afternoon"
	default:
		return "Every morning"
	}
}

// bubaoProfileRhythmSlotPrefixHant 是节奏档的繁体时段说法。
func bubaoProfileRhythmSlotPrefixHant(slot bubaoProfileRhythmSlot) string {
	switch slot.prefix {
	case "每个周末":
		return "每個週末"
	default:
		return slot.prefix
	}
}

// bubaoProfileRhythmSlot 是「协作节奏」对应的那一档钟点。
type bubaoProfileRhythmSlot struct {
	// prefix 是那句话里的时段说法：「每天早上」「每天下午」「每天晚上」「每个周末」。
	prefix string
	// hourShift 是钟点相对默认那一档挪几个小时（默认那一档是前端那个 8:30）。
	hourShift int
}

// bubaoProfileRhythmSlots 是协作节奏分档。
//
// 顺序即**具体程度**：周末最窄、晚上次之、下午再次、上午最宽 —— 认档时
// 取最具体的那一档，别让「上午」把「每个周末」盖掉。
//
// 关键词照维度表里协作节奏的互斥分组（上午 / 下午 / 晚上 / 周末）。
var bubaoProfileRhythmSlots = []struct {
	keywords  []string
	prefix    string
	hourShift int
}{
	{keywords: []string{"周末", "weekend"}, prefix: "每个周末", hourShift: 2},
	{keywords: []string{"晚上", "夜里", "夜间", "下班后", "evening", "night"}, prefix: "每天晚上", hourShift: 12},
	{keywords: []string{"下午", "afternoon"}, prefix: "每天下午", hourShift: 6},
	{keywords: []string{"上午", "早上", "早晨", "morning"}, prefix: "每天早上", hourShift: 0},
}

// bubaoProfileRhythmSlotOf 从协作节奏的取值里认出那一档时段。
//
// 认的是**包含**：画像里那句可能是「习惯晚上写东西」，不只是一个词。
// 认不出就返回 false —— 那就照旧用默认那一档，一个字都不改。
func bubaoProfileRhythmSlotOf(rhythm []string) (bubaoProfileRhythmSlot, bool) {
	best := -1
	for _, value := range rhythm {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		for index, slot := range bubaoProfileRhythmSlots {
			if best >= 0 && index > best {
				// 已经有更具体的那一档了：分档表按具体程度排，越靠前越具体，
				// 所以只有更靠前的（index 更小的）才准替换。
				continue
			}
			for _, keyword := range slot.keywords {
				if strings.Contains(value, keyword) {
					best = index
					break
				}
			}
		}
	}
	if best < 0 {
		return bubaoProfileRhythmSlot{}, false
	}
	slot := bubaoProfileRhythmSlots[best]
	return bubaoProfileRhythmSlot{prefix: slot.prefix, hourShift: slot.hourShift}, true
}

// bubaoProfileMarkRelativeStale 按「相对最新的那条活动」标冷掉。
//
// 最新一条本身已经早于现在超过 7 天，就一个都不冷（人已经离开了）。否则
// 比这条最新的早不少于 7 天的才冷。解析失败或空时间不冷。不要求已经有产出。
// 调用方传入 now，测试才能钉住那一天。
func bubaoProfileMarkRelativeStale(projects []BubaoProfileProject, now time.Time) {
	var newest time.Time
	haveNewest := false
	for _, project := range projects {
		at, ok := bubaoProfileActivityTime(project.LastActivity)
		if !ok {
			continue
		}
		if !haveNewest || at.After(newest) {
			newest = at
			haveNewest = true
		}
	}
	quiet := haveNewest && now.Sub(newest) > time.Duration(bubaoProfileStaleDays)*24*time.Hour
	for i := range projects {
		projects[i].Stale = false
		if !haveNewest || quiet {
			continue
		}
		at, ok := bubaoProfileActivityTime(projects[i].LastActivity)
		if !ok {
			continue
		}
		if newest.Sub(at) >= time.Duration(bubaoProfileStaleDays)*24*time.Hour {
			projects[i].Stale = true
		}
	}
}

// bubaoProfileProjectFromSearch 把搜索行收成画像认识的项目。归档的、
// 名字和目录都空的，都不收。
func bubaoProfileProjectFromSearch(row ProjectSearchResult) (BubaoProfileProject, bool) {
	if row.Archived {
		return BubaoProfileProject{}, false
	}
	path := strings.TrimSpace(row.ProjectPath)
	name := strings.TrimSpace(row.Name)
	if name == "" {
		name = strings.TrimSpace(row.WorkingDir)
	}
	if name == "" && path == "" {
		return BubaoProfileProject{}, false
	}
	return BubaoProfileProject{
		Name:         name,
		Path:         path,
		Kind:         strings.TrimSpace(row.WorkflowType),
		Tags:         bubaoProfileTags(row.Tags),
		Artifacts:    bubaoProfileArtifacts(row.RecentArtifacts),
		LastActivity: strings.TrimSpace(row.LastActivity),
		EntryCount:   row.EntryCount,
		HasOutput:    row.HasOutput,
	}, true
}

// bubaoProfileWindow 把一页搜索收成画像窗口，并标上截断原因。
//
// 搜索满一页（哪怕滤完归档后不足 12 个）说「最近这些」。页没满、但非归档
// 的项目超过窗口，说「最近看的 N 个」。两者都不是时不截断。冷掉在窗口
// 收完之后、相对这一窗里最新的活动来标。
func bubaoProfileWindow(rows []ProjectSearchResult, now time.Time) bubaoProfileWindowResult {
	pageFull := len(rows) >= bubaoProfileMaxProjects*2
	projects := make([]BubaoProfileProject, 0, bubaoProfileMaxProjects)
	leftover := false
	for _, row := range rows {
		project, ok := bubaoProfileProjectFromSearch(row)
		if !ok {
			continue
		}
		if len(projects) >= bubaoProfileMaxProjects {
			leftover = true
			break
		}
		projects = append(projects, project)
	}
	truncation := bubaoProfileTruncationNone
	if pageFull {
		truncation = bubaoProfileTruncationPageFull
	} else if leftover {
		truncation = bubaoProfileTruncationCapped
	}
	bubaoProfileMarkRelativeStale(projects, now)
	return bubaoProfileWindowResult{Projects: projects, Truncation: truncation}
}

// bubaoProfileNormalizeTruncation 把空串收成「没有截断」。
func bubaoProfileNormalizeTruncation(truncation string) string {
	if strings.TrimSpace(truncation) == "" {
		return bubaoProfileTruncationNone
	}
	return truncation
}

// bubaoProfileDropMachineTotalHabit 拿掉「这台机器上只有这一个项目」。
// 窗口被截断时这句话是假的：画像没看见整台机器。
//
// 习惯行跟着界面语言走，三种语言的词形都认 —— 这句话是**假的话**，
// 不是某种语言的句子，语言换了它照样得拿掉。
func bubaoProfileDropMachineTotalHabit(habits []string) []string {
	if len(habits) == 0 {
		return nil
	}
	out := make([]string, 0, len(habits))
	for _, habit := range habits {
		lowered := strings.ToLower(habit)
		zhTotal := strings.Contains(habit, "这台机器上只有") && strings.Contains(habit, "一个项目")
		hantTotal := strings.Contains(habit, "這台機器上只有") && strings.Contains(habit, "一個專案")
		enTotal := strings.Contains(lowered, "this machine has just one project")
		if zhTotal || hantTotal || enTotal {
			continue
		}
		out = append(out, habit)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// bubaoProfileFinish 在建完画像之后补上截断原因。被截断时拿掉整机那句习惯，
// 再重写事实表，模型才不会照着那句假总数说。
//
// lang 是操作者的界面语言（空 = 维持今天的中文）。
func bubaoProfileFinish(projects []BubaoProfileProject, truncation string, lang string) BubaoUserProfile {
	profile := bubaoProfileBuild(projects, lang)
	truncation = bubaoProfileNormalizeTruncation(truncation)
	profile.Truncation = truncation
	if truncation != bubaoProfileTruncationNone {
		profile.Habits = bubaoProfileDropMachineTotalHabit(profile.Habits)
		profile.Facts = bubaoProfileFactLines(profile)
	}
	return profile
}

// bubaoProfileFactDigest 是「这些事实变了没有」。
//
// 只收活动的日期（不是完整时刻）、有没有产出、标签和产出物。秒数变了不算
// 变；工作流类型原文和冷掉与否都不进摘要 —— 它们不是「这天的事实换了」。
// 行先按内容排序再哈希：最近列表按时刻排，时刻相同的次序来自 map 遍历，
// 同一天里只是换了先后，不能算事实变了。
func bubaoProfileFactDigest(projects []BubaoProfileProject) string {
	lines := make([]string, len(projects))
	for i, project := range projects {
		date := ""
		if at, ok := bubaoProfileActivityTime(project.LastActivity); ok {
			date = at.UTC().Format("2006-01-02")
		}
		lines[i] = fmt.Sprintf("%s\t%s\t%t\t%s\t%s\t%s",
			strings.ToLower(strings.TrimSpace(project.Path)),
			project.Name,
			project.HasOutput,
			date,
			strings.Join(project.Tags, ","),
			strings.Join(project.Artifacts, ","),
		)
	}
	sort.Strings(lines)
	hash := sha256.New()
	for _, line := range lines {
		fmt.Fprintf(hash, "%s\n", line)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// bubaoProfileDecideRefresh 决定这一次打开要不要再问模型。
//
// 文案版本对不上，先于次数上限：用完了也再重做一次，而且这一次不计次。
// 日期、摘要、版本都相同且卡上还有建议，就复用。同一天摘要变了、次数已满、
// 卡上还有建议，就留着现有的卡。换了项目（键变了）或第一张卡，问一次并计次。
func bubaoProfileDecideRefresh(existing *bubaoProfileBriefingFile, key string, digest string) bubaoProfileRefresh {
	if existing != nil && existing.Briefing.TextVersion != bubaoProfileTextVersion {
		return bubaoProfileRefresh{Call: true, ChargeCall: false}
	}
	if existing != nil && existing.Key == key && existing.FactDigest == digest && len(existing.Briefing.Suggestions) > 0 {
		return bubaoProfileRefresh{Reuse: true}
	}
	// 定时任务变了，旧卡上的排期建议可能已经指向被覆盖的活 —— 这条变化比
	// 当天的模型次数上限更要紧，必须重做一次（不占卡的名额，也不把计数顶过上限）。
	if existing != nil && existing.Key == key &&
		bubaoProfileScheduledDigest(existing.FactDigest) != bubaoProfileScheduledDigest(digest) {
		return bubaoProfileRefresh{Call: true, ChargeCall: false}
	}
	if existing != nil && existing.Key == key && existing.ModelCalls >= bubaoProfileModelCallCap && len(existing.Briefing.Suggestions) > 0 && existing.FactDigest != digest {
		return bubaoProfileRefresh{KeepExisting: true}
	}
	return bubaoProfileRefresh{Call: true, ChargeCall: true}
}

// bubaoProfileNextModelCalls 只在「模型答上来了，并且这一次该计次」时加一。
// 规则兜底、没有配置、版本对不上的那一次重做，都不占名额。
func bubaoProfileNextModelCalls(previous int, source string, charge bool) int {
	if source == "model" && charge {
		return previous + 1
	}
	return previous
}

// bubaoProfileModelCalls 是这一天花掉的模型调用次数。
//
// 生成的那一次照旧：模型答上来了、并且这一轮该计次，才算一次。排序的那
// 一次也算 —— 它真的调了模型（§11.5），不能白花。
func bubaoProfileModelCalls(previous int, source string, charge bool, rankingCalls int) int {
	calls := bubaoProfileNextModelCalls(previous, source, charge)
	if charge && rankingCalls > 0 {
		calls += rankingCalls
	}
	return calls
}

// bubaoProfileCarriedModelCalls 是这一天、这一批项目已经花掉的次数。
// 键里带着日期：换了一天，或换了一批项目，次数从零再数。同一天的文案重做
// 仍看见原来的次数，所以那一次不计次之后，后面的变化还受同一天的上限约束。
func bubaoProfileCarriedModelCalls(existing *bubaoProfileBriefingFile, key string) int {
	if existing == nil || existing.Key != key {
		return 0
	}
	return existing.ModelCalls
}

// bubaoProfileTagRecencyCmp 比较两个手写标签谁更近。
// 正数是 left 更新，负数是 right 更新，0 是分不开（留给字典序）。
func bubaoProfileTagRecencyCmp(left, right string, projects []BubaoProfileProject) int {
	leftAt, leftOK := bubaoProfileTagRecency(left, projects)
	rightAt, rightOK := bubaoProfileTagRecency(right, projects)
	if leftOK != rightOK {
		if leftOK {
			return 1
		}
		return -1
	}
	if !leftOK {
		return 0
	}
	if leftAt.After(rightAt) {
		return 1
	}
	if rightAt.After(leftAt) {
		return -1
	}
	return 0
}

// bubaoProfileTagRecency 是带这个手写标签的项目里，最近的那次活动。
func bubaoProfileTagRecency(tag string, projects []BubaoProfileProject) (time.Time, bool) {
	var best time.Time
	found := false
	for _, project := range projects {
		if !bubaoProfileProjectHasUserTag(project, tag) {
			continue
		}
		at, ok := bubaoProfileActivityTime(project.LastActivity)
		if !ok {
			continue
		}
		if !found || at.After(best) {
			best = at
			found = true
		}
	}
	return best, found
}

// bubaoProfileProjectHasUserTag 说项目是不是带着这个手写标签。
// 机器标记不算手写。
func bubaoProfileProjectHasUserTag(project BubaoProfileProject, tag string) bool {
	for _, item := range project.Tags {
		if strings.TrimSpace(item) == tag && !bubaoProfileIsInternalTag(item) {
			return true
		}
	}
	return false
}

// bubaoProfileLabelMoments 是每一类活最近还在动的时刻。没有可解析活动的
// 类不在表里。
func bubaoProfileLabelMoments(projects []BubaoProfileProject, types []bubaoProfileWorkType) map[string]time.Time {
	best := map[string]time.Time{}
	for index, project := range projects {
		if index >= len(types) || types[index].label == "" {
			continue
		}
		at, ok := bubaoProfileActivityTime(project.LastActivity)
		if !ok {
			continue
		}
		label := types[index].label
		if current, found := best[label]; !found || at.After(current) {
			best[label] = at
		}
	}
	return best
}

// bubaoProfileLabelBeats 说这个标签该不该取代当前的主线。
// 次数多的赢；次数相同，最近还在动的赢；活动也分不开，才按字典序。
func bubaoProfileLabelBeats(label string, count int, best string, bestCount int, moments map[string]time.Time) bool {
	if best == "" || count > bestCount {
		return count > 0 || best == ""
	}
	if count < bestCount {
		return false
	}
	left, leftOK := moments[label]
	right, rightOK := moments[best]
	if leftOK != rightOK {
		return leftOK
	}
	if leftOK && !left.Equal(right) {
		return left.After(right)
	}
	return label < best
}

// bubaoProfileHumanGuards 是人层画像对**守门层**的影响。
//
// 雷区是硬过滤（§10.5 / §11.5）：画像说了不要再碰 Y，Y 就不能出现在推荐里 ——
// 哪怕候选池空了、哪怕排序器没跑成。那道过滤原来只在**召回阶段**，而召回
// 的结果只管召回阶段：池子被清空时走的是旧事实表，排序没跑成时走的是旧
// 守门，两条路上都没有这道过滤 —— 用户说过「别再碰 Y」，卡上照样建议 Y。
//
// 「沟通方式 = 简短」只影响 Why 行的长度（§9.6），不放松任何一道既有守门。
type bubaoProfileHumanGuards struct {
	// Taboos 是雷区关键词（已折过：只剩能当关键词用的那个词）。
	Taboos []string
	// BriefWhy 说 Why 行要不要收短。
	BriefWhy bool
}

// bubaoProfileSuggestionHitsTaboo 说这条建议是不是碰到了雷区。
//
// 判据与召回阶段那道一致（§11.5）：项目本身命中（名字/标签）算，建议的
// 文案里命中也算 —— 用户说的是「不要再碰这件事」。
func bubaoProfileSuggestionHitsTaboo(suggestion BubaoProfileSuggestion, project BubaoProfileProject, taboos []string) bool {
	if len(taboos) == 0 {
		return false
	}
	if bubaoProfileTaskProjectBlocked(project, taboos) {
		return true
	}
	haystack := suggestion.Title + " " + suggestion.Why + " " + suggestion.Prompt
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

// bubaoProfileDropTabooSuggestions 把碰到雷区的建议剔掉。
//
// 规则兜底那条路上也要过这道：模型没答上来时退回规则建议，而规则建议
// 挑的是「赢的那一类里最近还在动的那个项目」—— 那正是用户说过「别再碰」
// 的那个项目时，卡上就会建议它（§11.5）。
func bubaoProfileDropTabooSuggestions(suggestions []BubaoProfileSuggestion, profile BubaoUserProfile, taboos []string) []BubaoProfileSuggestion {
	if len(taboos) == 0 || len(suggestions) == 0 {
		return suggestions
	}
	out := make([]BubaoProfileSuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		project, _ := bubaoProfileProjectFor(suggestion, profile)
		if bubaoProfileSuggestionHitsTaboo(suggestion, project, taboos) {
			continue
		}
		out = append(out, suggestion)
	}
	return out
}

// bubaoProfileApplyBriefWhy 给「说得短一点」的画像一句更短的依据（§9.6）。
//
// 只换依据那句话：标题、prompt 与点名的那件活一律不动 —— 守门那几道
// 一道都不许松。
func bubaoProfileApplyBriefWhy(suggestions []BubaoProfileSuggestion, brief bool, lang string) []BubaoProfileSuggestion {
	if !brief || len(suggestions) == 0 {
		return suggestions
	}
	out := make([]BubaoProfileSuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		if short := bubaoProfileBriefRuleWhy(suggestion, lang); short != "" {
			suggestion.Why = short
		}
		out = append(out, suggestion)
	}
	return out
}

// bubaoProfileBriefRuleWhy 是「说得短一点」时规则兜底那句短依据。
//
// 每句都点名项目 —— 依据不能没有（§17.1 的第四道守门）。
// lang 是操作者的界面语言（空 = 维持今天的中文）。
func bubaoProfileBriefRuleWhy(suggestion BubaoProfileSuggestion, lang string) string {
	name := strings.TrimSpace(suggestion.ProjectName)
	if name == "" {
		return ""
	}
	switch suggestion.Class {
	case bubaoProfileClassSchedule:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" is still an ongoing kind of work", name),
			fmt.Sprintf("「%s」这类活还在做", name),
			fmt.Sprintf("「%s」這類活還在做", name))
	case bubaoProfileClassFinish:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" has not been wrapped up yet", name),
			fmt.Sprintf("「%s」还没收尾", name),
			fmt.Sprintf("「%s」還沒收尾", name))
	case bubaoProfileClassCloseout:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" has not been touched in a long while", name),
			fmt.Sprintf("「%s」很久没人动了", name),
			fmt.Sprintf("「%s」很久沒人動了", name))
	case bubaoProfileClassContentPiece:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" already has material to work from", name),
			fmt.Sprintf("「%s」已经有素材了", name),
			fmt.Sprintf("「%s」已經有素材了", name))
	case bubaoProfileClassNewsBrief:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" is an ongoing line of work", name),
			fmt.Sprintf("「%s」一直在做", name),
			fmt.Sprintf("「%s」一直在做", name))
	default:
		return bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" is still moving", name),
			fmt.Sprintf("「%s」还在动", name),
			fmt.Sprintf("「%s」還在動", name))
	}
}

// bubaoProfileBriefWhyMaxRunes 是「要短一点」时 Why 行的上限。
//
// 平常那行是 120 字（bubaoProfileWhyMaxRunes）；画像说了要简短，就收到
// 一半 —— 「变短」是明写的，「短到多少」没写，取一个说得出口的数。
const bubaoProfileBriefWhyMaxRunes = 60

// bubaoProfileClipBriefWhy 把 Why 行剪短（§9.6：人层「沟通方式 = 简短」时
// M8 建议的 Why 行变短）。
//
// 剪完要**重新过一次接地检查**：剪到一半把「为什么是现在」剪没了依据，
// 那就宁可保持原样 —— 宁可不短，也不能没有依据。
func bubaoProfileClipBriefWhy(why string, project BubaoProfileProject, profile BubaoUserProfile, maxRunes int) string {
	why = strings.TrimSpace(why)
	if why == "" || maxRunes <= 0 {
		return why
	}
	runes := []rune(why)
	if len(runes) <= maxRunes {
		return why
	}
	trimmed := strings.TrimSpace(string(runes[:maxRunes]))
	if !bubaoProfileWhyGrounded(trimmed, project, profile) {
		return why
	}
	return trimmed
}

// bubaoProfileSchedulePushMarkers 是「把活排成自动重复跑」的措辞线索。
//
// 项目名先剥掉：项目可能就叫「定时任务管理器」，不能因为点名项目就判成排期
// 建议。不再单用一个「自动」或「定时」：那会把「自动补全/自动保存」「修复
// 定时提醒逻辑」这类合法交待误杀；只认带执行/周期语境的写法。也不再单用
// 「排成」——「把零散记录排成一张表」不是排期。
var bubaoProfileSchedulePushMarkers = []string{
	"定时任务", "定时执行", "定时运行", "定时跑", "定时生成", "定时发送", "定时推送",
	"定时汇总", "定时同步", "定时抓取", "设成定时", "做成定时", "改成定时",
	"转为定时", "变成定时", "排成定时", "排成任务", "排成计划",
	"定期执行", "定期运行", "定期跑", "定期生成", "定期发送", "定期推送",
	"定期汇总", "定期同步", "定期抓取", "设成定期", "做成定期", "改成定期",
	"排成定期",
	"排期", "周期任务", "周期性", "cron", "schedule",
	"每晚", "每早", "每隔", "按天", "按周", "按月", "每个月", "每个小时",
	"每小时", "每周", "每月", "每天", "每日",
	"每星期", "每个星期", "每礼拜", "每个礼拜", "每个工作日", "一周一次", "一月一次",
	"自动运行", "自动执行", "自动跑", "自动触发", "自动发送", "自动推送",
	"自动汇总", "自动提醒", "设为自动生成", "设置成自动生成", "设成自动生成",
	"改成自动生成", "变成自动生成",
}

// bubaoProfileScheduleDescriptivePhrases 不是「排成定时任务」的措辞，扫之前先剥掉：
// Closeout 倾向句自己写着「收尾的排期」；「每天的汇总脚本」「每天积累的日志」
// 说的是已有工作，不是要再排一个；「已经有定时任务」「不用再排」是在说明它
// 已经被覆盖，不是在推荐排期。
var bubaoProfileScheduleDescriptivePhrases = []string{
	"收尾的排期", "收尾排期",
	"已经排了定时任务", "已经排过定时任务", "已经有定时任务覆盖", "已有定时任务覆盖",
	"已经有定时任务", "已有定时任务",
	"不用再排成定时任务", "不必再排成定时任务", "不需要再排成定时任务",
	"不用再排定时任务", "不必再排定时任务", "不需要再排定时任务",
	"不用再排", "不必再排", "不需要再排",
	"每天的", "每日的", "每晚的", "每早的", "每周的", "每月的", "每个月的", "每小时的",
	"每天积累的", "每天收到的", "每天产生的", "每天记录的", "每天新增的", "每天发生的",
	"每天看到的", "每天遇到的",
	"每周收到的", "每周积累的", "每周产生的", "每周记录的", "每周新增的",
	"每月收到的", "每月积累的", "每月产生的", "每月记录的", "每月新增的",
}

// bubaoProfileSuggestionPushesSchedule 说这条建议是不是在把人往「排成定时任务」上带。
//
// 排期类不成立时（没有真重复，或那件活已经被本机定时任务覆盖），模型照着旧
// 习惯或习惯行写出的排期句不能靠换个 class 混上卡 —— 类对了，话也得跟着类走。
// Why 同样会展示在卡片上，所以也一起查；Why 里说明「已覆盖/不用再排」或
// Closeout 的「收尾的排期」会先被描述性短语剥掉，不会误杀。
func bubaoProfileSuggestionPushesSchedule(suggestion BubaoProfileSuggestion, projectName string) bool {
	title, prompt, why := suggestion.Title, suggestion.Prompt, suggestion.Why
	for _, strip := range []string{strings.TrimSpace(projectName), strings.TrimSpace(suggestion.ProjectName), strings.TrimSpace(suggestion.ProjectPath)} {
		if strip == "" {
			continue
		}
		title = strings.ReplaceAll(title, strip, "")
		prompt = strings.ReplaceAll(prompt, strip, "")
		why = strings.ReplaceAll(why, strip, "")
	}
	text := strings.ToLower(strings.TrimSpace(title + " " + prompt + " " + why))
	if text == "" {
		return false
	}
	for _, phrase := range bubaoProfileScheduleDescriptivePhrases {
		text = strings.ReplaceAll(text, phrase, " ")
	}
	for _, marker := range bubaoProfileSchedulePushMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// bubaoProfileFilterSuggestions 保留主类（赢的那一类）的第一条，并允许补充最多
// 2 条不同项目、不同活跃方向的高价值建议（总计不超过 3 条）。
//
// 主类必须至少有一条合格建议（否则返回空、由调用方退回规则兜底）；当主类不是
// closeout 时，不把 closeout（冷掉项目交接）作为补充塞进卡片。
// 雷区是硬过滤：命中雷区的建议这里就丢（§11.5）。
func bubaoProfileFilterSuggestions(suggestions []BubaoProfileSuggestion, profile BubaoUserProfile, guards bubaoProfileHumanGuards) []BubaoProfileSuggestion {
	winnerClass := bubaoProfileClassOf(profile)
	primary := bubaoProfileFilterSuggestionsForClass(suggestions, profile, winnerClass, guards)
	if len(primary) == 0 {
		return nil
	}
	if winnerClass == bubaoProfileClassCloseout {
		return primary
	}
	out := make([]BubaoProfileSuggestion, 0, bubaoProfileMaxDefaultSuggestions)
	out = append(out, primary[0])
	seenProject := map[string]bool{
		bubaoProfileProjectKey(BubaoProfileProject{Path: primary[0].ProjectPath, Name: primary[0].ProjectName}): true,
	}
	seenClass := map[string]bool{winnerClass: true}
	for _, suggestion := range suggestions {
		if len(out) >= bubaoProfileMaxDefaultSuggestions {
			break
		}
		named := strings.TrimSpace(suggestion.Class)
		if named == "" || named == winnerClass || named == bubaoProfileClassCloseout || seenClass[named] {
			continue
		}
		if !bubaoProfileScenarioValid(named) {
			continue
		}
		project, found := bubaoProfileProjectFor(suggestion, profile)
		if !found || !bubaoProfileProjectInClass(project, profile, named) {
			continue
		}
		projectKey := bubaoProfileProjectKey(project)
		if seenProject[projectKey] {
			continue
		}
		if bubaoProfileSuggestionHitsTaboo(suggestion, project, guards.Taboos) {
			continue
		}
		if named != bubaoProfileClassSchedule && bubaoProfileSuggestionPushesSchedule(suggestion, project.Name) {
			continue
		}
		suggestion.Class = named
		suggestion.Origin = "profile"
		suggestion.ProjectPath = project.Path
		suggestion.ProjectName = project.Name
		out = append(out, suggestion)
		seenProject[projectKey] = true
		seenClass[named] = true
	}
	return out
}

// bubaoProfileFilterSuggestionsForClass 按指定的场景过滤（用户切换场景时用）。
// 指定的场景没有合格项目就返回空，不改落到别的类。
func bubaoProfileFilterSuggestionsForClass(suggestions []BubaoProfileSuggestion, profile BubaoUserProfile, class string, guards bubaoProfileHumanGuards) []BubaoProfileSuggestion {
	class = strings.TrimSpace(class)
	if class == "" {
		return nil
	}
	winner, ok := bubaoProfileProjectForClass(profile, class)
	if !ok {
		return nil
	}
	winnerKey := bubaoProfileProjectKey(winner)
	var onWinner []BubaoProfileSuggestion
	var rest []BubaoProfileSuggestion
	for _, suggestion := range suggestions {
		named := strings.TrimSpace(suggestion.Class)
		if named != "" && named != class {
			continue
		}
		project, found := bubaoProfileProjectFor(suggestion, profile)
		if !found || !bubaoProfileProjectInClass(project, profile, class) {
			continue
		}
		if bubaoProfileSuggestionHitsTaboo(suggestion, project, guards.Taboos) {
			continue
		}
		if class != bubaoProfileClassSchedule && bubaoProfileSuggestionPushesSchedule(suggestion, project.Name) {
			continue
		}
		suggestion.Class = class
		suggestion.Origin = "profile"
		suggestion.ProjectPath = project.Path
		suggestion.ProjectName = project.Name
		if bubaoProfileProjectKey(project) == winnerKey {
			onWinner = append(onWinner, suggestion)
		} else {
			rest = append(rest, suggestion)
		}
	}
	if len(onWinner) > 0 {
		return onWinner[:1]
	}
	if len(rest) > 0 {
		return rest[:1]
	}
	return nil
}

// bubaoProfileRuleSuggestion 是这一类的那一条规则建议。
//
// tone 是人层影响措辞的那两样（办事偏好换动词、协作节奏换钟点）。
// lang 是操作者的界面语言（空 = 维持今天的中文）：这条建议的文案是卡片
// 文案，也出现在模型不可用时的兜底卡上 —— 生成时按界面语言出，别把
// 中文原文交给英文界面去展示。
func bubaoProfileRuleSuggestion(class string, project BubaoProfileProject, profile BubaoUserProfile, tone bubaoProfileHumanTone, lang string) BubaoProfileSuggestion {
	verb := bubaoProfileHandVerb(project, tone.WorkPatterns, lang)
	mode := "coding_dev"
	if scenario, ok := bubaoProfileScenarioFor(class); ok && scenario.DefaultMode != "" {
		mode = scenario.DefaultMode
	}
	suggestion := BubaoProfileSuggestion{
		ProjectPath: project.Path,
		ProjectName: project.Name,
		Mode:        mode,
		Class:       class,
		Origin:      "profile",
	}
	switch class {
	case bubaoProfileClassSchedule:
		repeat, _ := bubaoProfileScheduleRepeat(profile)
		suggestion.Title = bubaoProfileCardUI(lang,
			fmt.Sprintf("Schedule the repeated work in \"%s\" as a scheduled task", project.Name),
			fmt.Sprintf("把「%s」这类重复的活排成定时任务", project.Name),
			fmt.Sprintf("把「%s」這類重複的活排成定時任務", project.Name))
		suggestion.Why = bubaoProfileScheduleWhy(repeat, project, lang)
		// 前半段的分隔符跟着语言走（en 逗号后带空格，zh 不带），维持
		// zh-Hans 的逐字原状：在「X」这个项目里，跑通一次。每天早上 …
		suggestion.Prompt = bubaoProfileCardUI(lang,
			fmt.Sprintf("In the \"%s\" project, ", project.Name),
			fmt.Sprintf("在「%s」这个项目里，", project.Name),
			fmt.Sprintf("在「%s」這個專案裡，", project.Name)) +
			verb + bubaoProfileCardUI(lang, ".", "。", "。") + bubaoProfileScheduleSentence(tone.Rhythm, lang)
	case bubaoProfileClassFinish:
		suggestion.Title = bubaoProfileCardUI(lang,
			fmt.Sprintf("Wrap up \"%s\": get it running once and hand over the result", project.Name),
			fmt.Sprintf("把「%s」收尾：跑通一次，把结果交出来", project.Name),
			fmt.Sprintf("把「%s」收尾：跑通一次，把結果交出來", project.Name))
		suggestion.Why = bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" has not produced output yet — finishing it beats opening another", project.Name),
			fmt.Sprintf("「%s」开了还没做出东西 —— 先收尾比再开一件省时间", project.Name),
			fmt.Sprintf("「%s」開了還沒做出東西 —— 先收尾比再開一件省時間", project.Name))
		suggestion.Prompt = fmt.Sprintf("%s%s", bubaoProfileCardUI(lang,
			fmt.Sprintf("In the \"%s\" project, ", project.Name),
			fmt.Sprintf("在「%s」这个项目里，", project.Name),
			fmt.Sprintf("在「%s」這個專案裡，", project.Name)), verb) + bubaoProfileCardUI(lang, ".", "。", "。")
	case bubaoProfileClassCloseout:
		suggestion.Title = bubaoProfileCardUI(lang,
			fmt.Sprintf("Hand off \"%s\": it has gone cold", project.Name),
			fmt.Sprintf("把「%s」交接掉：它冷了太久了", project.Name),
			fmt.Sprintf("把「%s」交接掉：它冷了太久了", project.Name))
		suggestion.Why = bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" has not been touched in a long while — leave it any longer and you will start over from scratch", project.Name),
			fmt.Sprintf("「%s」很久没人动了，再不收就得从头看", project.Name),
			fmt.Sprintf("「%s」很久沒人動了，再不收就得從頭看", project.Name))
		suggestion.Prompt = fmt.Sprintf("%s%s%s", bubaoProfileCardUI(lang,
			fmt.Sprintf("In the \"%s\" project, ", project.Name),
			fmt.Sprintf("在「%s」这个项目里，", project.Name),
			fmt.Sprintf("在「%s」這個專案裡，", project.Name)), verb, bubaoProfileCardUI(lang, ", and write the current state up as a handoff note.", "，并把现在的状态写成一份交接说明。", "，並把現在的狀態寫成一份交接說明。"))
	case bubaoProfileClassContentPiece:
		suggestion.Title = bubaoProfileCardUI(lang,
			fmt.Sprintf("Draft an external announcement from \"%s\"", project.Name),
			fmt.Sprintf("用「%s」的素材出一版对外发布稿", project.Name),
			fmt.Sprintf("用「%s」的素材出一版對外發布稿", project.Name))
		suggestion.Why = bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" already has output and material — packaging one publishable version is the least work", project.Name),
			fmt.Sprintf("「%s」已经有产出和素材了，整理成能直接发出去的一版最省事", project.Name),
			fmt.Sprintf("「%s」已經有產出和素材了，整理成能直接發出去的一版最省事", project.Name))
		suggestion.Prompt = bubaoProfileCardUI(lang,
			fmt.Sprintf("In the \"%s\" project, organize the existing material into an external announcement and show me the outline first.", project.Name),
			fmt.Sprintf("在「%s」这个项目里，把现有素材整理成一篇对外发布稿，先列提纲给我看。", project.Name),
			fmt.Sprintf("在「%s」這個專案裡，把現有素材整理成一篇對外發布稿，先列提綱給我看。", project.Name))
	case bubaoProfileClassNewsBrief:
		topic := bubaoProfileNewsBriefTopic(project, profile)
		suggestion.Title = bubaoProfileCardUI(lang,
			fmt.Sprintf("Compile today's news brief on \"%s\"", topic),
			fmt.Sprintf("围绕「%s」整理一份今天的新闻简报", topic),
			fmt.Sprintf("圍繞「%s」整理一份今天的新聞簡報", topic))
		suggestion.Why = bubaoProfileCardUI(lang,
			fmt.Sprintf("\"%s\" is an ongoing line of work — a quick pass over the \"%s\" news fits right in", project.Name, topic),
			fmt.Sprintf("「%s」这一摊一直在做，顺手把「%s」相关的新闻过一遍", project.Name, topic),
			fmt.Sprintf("「%s」這一攤一直在做，順手把「%s」相關的新聞過一遍", project.Name, topic))
		suggestion.Prompt = bubaoProfileCardUI(lang,
			fmt.Sprintf("Compile today's news brief on \"%s\" with sources attached; archive the excerpts in the \"%s\" project.", topic, project.Name),
			fmt.Sprintf("围绕「%s」整理一份今天的新闻简报，附上来源；在「%s」这个项目里把摘录归档。", topic, project.Name),
			fmt.Sprintf("圍繞「%s」整理一份今天的新聞簡報，附上來源；在「%s」這個專案裡把摘錄歸檔。", topic, project.Name))
	default:
		if class == bubaoProfileClassRecentVisible && (project.HasOutput || len(project.Artifacts) > 0) {
			suggestion.Title = bubaoProfileCardUI(lang,
				fmt.Sprintf("Move \"%s\" to its next milestone", project.Name),
				fmt.Sprintf("继续推进「%s」的下一阶段产出", project.Name),
				fmt.Sprintf("繼續推進「%s」的下一階段產出", project.Name))
			suggestion.Why = bubaoProfileCardUI(lang,
				fmt.Sprintf("\"%s\" is actively moving — build on its current progress next", project.Name),
				fmt.Sprintf("「%s」是你最近还在推进的项目，顺着当前进度再往前推一步", project.Name),
				fmt.Sprintf("「%s」是你最近還在推進的專案，順著目前進度再往前推一步", project.Name))
		} else {
			suggestion.Title = bubaoProfileCardUI(lang,
				fmt.Sprintf("Make \"%s\" produce a visible result", project.Name),
				fmt.Sprintf("把「%s」做出一个能看的结果", project.Name),
				fmt.Sprintf("把「%s」做出一個能看的結果", project.Name))
			suggestion.Why = bubaoProfileCardUI(lang,
				fmt.Sprintf("\"%s\" is the one still moving — give it a visible result first", project.Name),
				fmt.Sprintf("「%s」是最近还在动的那一个，先把它做出能看的结果", project.Name),
				fmt.Sprintf("「%s」是最近還在動的那一個，先把它做出能看的結果", project.Name))
		}
		suggestion.Prompt = fmt.Sprintf("%s%s", bubaoProfileCardUI(lang,
			fmt.Sprintf("In the \"%s\" project, ", project.Name),
			fmt.Sprintf("在「%s」这个项目里，", project.Name),
			fmt.Sprintf("在「%s」這個專案裡，", project.Name)), verb) + bubaoProfileCardUI(lang, ".", "。", "。")
	}
	return suggestion
}

// bubaoProfileNewsBriefTopic 为新闻简报挑选具体主题：优先选用户手写的主题线索，
// 跳过内部簿记工作类型标签（避免出现「围绕『自己手动发起的小活儿』整理新闻简报」），
// 否则回落到具体项目名。
func bubaoProfileNewsBriefTopic(project BubaoProfileProject, profile BubaoUserProfile) string {
	for _, thread := range profile.Threads {
		trimmed := strings.TrimSpace(thread)
		if trimmed != "" && !bubaoProfileIsInternalWorkLabel(trimmed) {
			return trimmed
		}
	}
	if focus := strings.TrimSpace(profile.Focus); focus != "" && !bubaoProfileIsInternalWorkLabel(focus) {
		return focus
	}
	return strings.TrimSpace(project.Name)
}

// bubaoProfileMaxDefaultSuggestions 是默认卡片展示的建议上限（2-3 条不同角度）。
const bubaoProfileMaxDefaultSuggestions = 3

// bubaoProfileFilterSuggestionsByOrder 按排序结果保留最多 3 条高价值、不同项目的建议。
//
// 当结果里存在非 closeout 的活跃建议时，剔除 closeout（冷掉项目交接），
// 避免冷掉的旧任务挤占活跃项目的推荐位。没有排序结果（order 为空）时，
// 优先保留赢的那一类，并补充其余有价值的活跃方向（最多 3 条，不同项目）。
func bubaoProfileFilterSuggestionsByOrder(suggestions []BubaoProfileSuggestion, profile BubaoUserProfile, order []string, guards bubaoProfileHumanGuards) []BubaoProfileSuggestion {
	if len(order) == 0 {
		return bubaoProfileFilterSuggestions(suggestions, profile, guards)
	}
	type rankedCandidate struct {
		rank  int
		class string
	}
	byPair := map[string]rankedCandidate{}
	byProject := map[string]rankedCandidate{}
	for index, key := range order {
		class, project := bubaoProfileCandidateKeyParts(key)
		if project == "" {
			continue
		}
		item := rankedCandidate{rank: index, class: class}
		byPair[class+"|"+project] = item
		if best, ok := byProject[project]; !ok || item.rank < best.rank {
			byProject[project] = item
		}
	}
	type keptSuggestion struct {
		suggestion BubaoProfileSuggestion
		projectKey string
		rank       int
	}
	var kept []keptSuggestion
	for _, suggestion := range suggestions {
		project, found := bubaoProfileProjectFor(suggestion, profile)
		if !found {
			continue
		}
		if bubaoProfileSuggestionHitsTaboo(suggestion, project, guards.Taboos) {
			continue
		}
		projectKey := bubaoProfileProjectKey(project)
		named := strings.TrimSpace(suggestion.Class)
		item, ok := byProject[projectKey]
		if named != "" {
			if pair, pairOK := byPair[named+"|"+projectKey]; pairOK {
				item, ok = pair, true
			}
		}
		if !ok {
			// 池子外的项目：这一轮不出 —— 候选池说了算（§11.4）。
			continue
		}
		if item.class != bubaoProfileClassSchedule && bubaoProfileSuggestionPushesSchedule(suggestion, project.Name) {
			continue
		}
		suggestion.Class = item.class
		suggestion.Origin = "profile"
		suggestion.ProjectPath = project.Path
		suggestion.ProjectName = project.Name
		kept = append(kept, keptSuggestion{suggestion: suggestion, projectKey: projectKey, rank: item.rank})
	}
	if len(kept) == 0 {
		return nil
	}
	sort.SliceStable(kept, func(i, j int) bool {
		return kept[i].rank < kept[j].rank
	})
	hasActive := false
	for _, item := range kept {
		if item.suggestion.Class != bubaoProfileClassCloseout {
			hasActive = true
			break
		}
	}
	out := make([]BubaoProfileSuggestion, 0, bubaoProfileMaxDefaultSuggestions)
	seenProject := map[string]bool{}
	seenPair := map[string]bool{}
	for _, item := range kept {
		if hasActive && item.suggestion.Class == bubaoProfileClassCloseout {
			continue
		}
		pair := item.suggestion.Class + "|" + item.projectKey
		if seenPair[pair] || seenProject[item.projectKey] {
			continue
		}
		seenPair[pair] = true
		seenProject[item.projectKey] = true
		out = append(out, item.suggestion)
		if len(out) >= bubaoProfileMaxDefaultSuggestions {
			break
		}
	}
	return out
}
