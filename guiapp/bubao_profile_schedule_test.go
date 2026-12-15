package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 2026-12-16 的截图事故：簿记标签（manual_task / task_user_created 等）
// 不是「同一类活反复做」，不能因此把排期类永远顶在最前面。
func TestBubaoProfileScheduleIgnoresBookkeepingRepeats(t *testing.T) {
	bookkeeping := []string{"manual_task", "recent_task", "task_management", "task_user_created"}
	projects := []BubaoProfileProject{
		{Name: "中文打砖块 MCP 测试", Path: "D:/t/a", Tags: bookkeeping, HasOutput: true, Stale: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/b", Tags: bookkeeping, HasOutput: true},
		{Name: "部署DeepSeek 4.1 Flash", Path: "D:/t/c", Tags: bookkeeping, HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	if len(profile.Threads) == 0 {
		t.Fatal("setup: bookkeeping labels should still show up as display threads")
	}
	if bubaoProfileHasScheduleRepeat(profile) {
		t.Fatalf("bookkeeping labels are not repeated work: threads=%v", profile.Threads)
	}
	if got := bubaoProfileClassOf(profile); got == bubaoProfileClassSchedule {
		t.Fatal("class should not be schedule when the only repeats are bookkeeping labels")
	}
	if strings.Contains(profile.Tendency, "定时任务") {
		t.Fatalf("tendency still pushes a scheduled task: %q", profile.Tendency)
	}
}

// 同一件活手动做了几次本来就是排期的依据；但只要本机已有定时任务覆盖，
// 就不该再被推荐排第二份。
func TestBubaoProfileScheduleSkipsProjectsAlreadyCovered(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/1", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/2", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/3", HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	if !bubaoProfileHasScheduleRepeat(profile) {
		t.Fatal("same-name repeats with nothing scheduled should still be proposed for scheduling")
	}
	scheduled := []string{
		"北京天气PDF 每天早上7:00，搜索北京当天天气预报，生成一份北京天气 PDF 报告，存放到项目目录 C:\\Users\\ma139\\.maclaw\\data\\tasks\\北京天气-生成pdf-1796861525225579500 下",
	}
	covered := bubaoProfileWithScheduled(profile, scheduled)
	if bubaoProfileHasScheduleRepeat(covered) {
		t.Fatal("projects already covered by an existing scheduled task must not be proposed again")
	}
	if got := bubaoProfileClassOf(covered); got == bubaoProfileClassSchedule {
		t.Fatalf("class = %s, want a non-schedule class", got)
	}
	facts := strings.Join(covered.Facts, "\n")
	if !strings.Contains(facts, "已经排了定时任务") {
		t.Fatalf("facts should tell the model about existing scheduled tasks:\n%s", facts)
	}
}

// 用户自己写的标签（挂在多个项目上）仍算真重复；但已经被定时任务覆盖的项目
// 不留在那组里。
func TestBubaoProfileScheduleKeepsUserTagRepeatsAndDropsCoveredOnes(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "市场周报", Path: "D:/t/weekly", Tags: []string{"周报"}},
		{Name: "销售周报", Path: "D:/t/sales", Tags: []string{"周报"}},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	if !bubaoProfileHasScheduleRepeat(profile) {
		t.Fatalf("a user-authored tag shared by two projects is a real repeat: threads=%v", profile.Threads)
	}
	covered := bubaoProfileWithScheduled(profile, []string{"周报 每周一早上汇总上周进展"})
	for _, repeat := range bubaoProfileRepeats(covered) {
		if repeat.Label == "周报" {
			t.Fatalf("all 周报 projects are covered by the scheduled task: %+v", repeat)
		}
	}
}

// 召回池 / 欢迎页卡片用的 bubaoProfileClassForProject 必须和赢家判定同一把尺子：
// 只有簿记标签时，任何项目都不能被归到排期类，池子里不能出现排期候选。
func TestBubaoProfileScheduleRecallPoolHasNoScheduleWithoutRealRepeats(t *testing.T) {
	bookkeeping := []string{"manual_task", "recent_task", "task_management", "task_user_created"}
	projects := []BubaoProfileProject{
		{Name: "中文打砖块 MCP 测试", Path: "D:/t/a", Tags: bookkeeping, HasOutput: true, Stale: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/b", Tags: bookkeeping, HasOutput: true},
		{Name: "部署DeepSeek 4.1 Flash", Path: "D:/t/c", Tags: bookkeeping, HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	for _, project := range profile.Projects {
		if got := bubaoProfileClassForProject(project, profile); got == bubaoProfileClassSchedule {
			t.Fatalf("project %q classed schedule from bookkeeping labels", project.Name)
		}
	}
	for _, cand := range bubaoProfileRecallCandidates(profile, bubaoProfileHumanFacts{}) {
		if cand.Class == bubaoProfileClassSchedule {
			t.Fatalf("recall pool still offers a schedule candidate: %+v", cand)
		}
	}
}

// 已被本机定时任务覆盖的重复项目，召回池里也不能再出现排期候选。
func TestBubaoProfileScheduleCoveredProjectsLeaveNoCandidateInRecallPool(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/1", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/2", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/3", HasOutput: true},
	}
	scheduled := []string{"北京天气PDF 每天早上 7:00 生成一份北京天气 PDF 报告，保存到 北京天气-生成pdf 目录"}
	profile := bubaoProfileWithScheduled(bubaoProfileFinish(projects, bubaoProfileTruncationNone), scheduled)
	for _, cand := range bubaoProfileRecallCandidates(profile, bubaoProfileHumanFacts{}) {
		if cand.Class == bubaoProfileClassSchedule {
			t.Fatalf("covered projects still produce a schedule candidate: %+v", cand)
		}
	}
}

// 排期类不成立时，模型哪怕写了「排成定时任务」的文案也会被守门丢掉：
// 旧逻辑排序路径会把这种建议改标成别的 class 后照样放行。
func TestBubaoProfileScheduleWordingDroppedWhenScheduleClassDoesNotApply(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/b", HasOutput: true},
		{Name: "其他活", Path: "D:/t/c", HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	if bubaoProfileClassOf(profile) == bubaoProfileClassSchedule {
		t.Fatal("setup: this profile has no real repeat")
	}
	raw := `{
		"greeting": "你手上有 2 个项目。",
		"suggestions": [
			{"title": "把「北京天气，生成pdf」设成每天自动跑的定时任务", "why": "「北京天气，生成pdf」你已经手动做了三次", "prompt": "把「北京天气，生成pdf」设成每天自动跑的定时任务。", "project_path": "D:/t/b", "class": ""}
		]
	}`
	if _, got := parseBubaoProfileAnswer(raw, profile); len(got) != 0 {
		t.Fatalf("schedule wording slipped through the legacy gate: %+v", got)
	}
	key := bubaoProfileCandidateKey(bubaoProfileClassRecentVisible, projects[0])
	if _, got := parseBubaoProfileAnswerWithOrder(raw, profile, []string{key}, bubaoProfileHumanGuards{}); len(got) != 0 {
		t.Fatalf("schedule wording slipped through the ranked gate: %+v", got)
	}
}

// 当天模型次数用完后再新建 / 改动定时任务，卡也必须重做一次 —— 不能留着
// 那条推荐已经被覆盖的旧排期建议到当天结束。
func TestBubaoProfileScheduleChangeForcesCardRefreshEvenAfterModelCap(t *testing.T) {
	key := "profile-2026-12-16-abcdef"
	existing := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: "base+sched:old",
		ModelCalls: bubaoProfileModelCallCap,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			TextVersion: bubaoProfileTextVersion,
			Suggestions: []BubaoProfileSuggestion{{Title: "已有"}},
		},
	}
	decision := bubaoProfileDecideRefresh(existing, key, "base+sched:new")
	if !decision.Call || decision.KeepExisting || decision.ChargeCall {
		t.Fatalf("scheduled task change = %+v, want one uncharged rebuild", decision)
	}
	// 不是定时任务引起的摘要变化，仍遵守次数上限。
	plain := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: "old",
		ModelCalls: bubaoProfileModelCallCap,
		Briefing:   existing.Briefing,
	}
	if got := bubaoProfileDecideRefresh(plain, key, "new"); !got.KeepExisting || got.Call {
		t.Fatalf("plain digest change = %+v, want the existing card kept", got)
	}
}

// 欢迎页的画像推荐卡片走同一个分类函数：已被定时任务覆盖的重复项目，
// 出来的卡片也不能再是排期类 /「定时任务」标题。
func TestBubaoProfileScheduleTaskCardsDoNotProposeCoveredSchedule(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/1", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/2", HasOutput: true},
	}
	scheduled := []string{"北京天气PDF 每天早上7点查北京天气，生成PDF报告"}
	profile := bubaoProfileWithScheduled(bubaoProfileFinish(projects, bubaoProfileTruncationNone), scheduled)
	cards := bubaoProfileTaskCards(profile, []string{"北京天气"}, "workflow", nil, nil, bubaoProfileHumanTone{})
	if len(cards) == 0 {
		t.Fatal("setup: matching projects should produce welcome cards")
	}
	for _, card := range cards {
		if card.Class == bubaoProfileClassSchedule || strings.Contains(card.Title, "定时任务") {
			t.Fatalf("welcome card still proposes scheduling: %+v", card)
		}
	}
	open := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	openCards := bubaoProfileTaskCards(open, []string{"北京天气"}, "workflow", nil, nil, bubaoProfileHumanTone{})
	if len(openCards) == 0 || openCards[0].Class != bubaoProfileClassSchedule {
		t.Fatalf("setup: without a scheduled task the repeat should still be a schedule card: %+v", openCards)
	}
}

// 共享短标签 / 短 ASCII 项目名的覆盖判定要按词边界：标签 go 不能被 google 命中，
// 项目名 AI 不能被 email 命中，Go 不能被 django 命中。
func TestBubaoProfileScheduleCoveredUsesWordBoundaryForShortAscii(t *testing.T) {
	if bubaoProfileScheduleCovered(BubaoProfileProject{Name: "天气看板", Tags: []string{"go"}}, "go", []string{"google 每日新闻摘要 每天8点"}) {
		t.Fatal("tag go matched inside google")
	}
	if bubaoProfileScheduleCovered(BubaoProfileProject{Name: "AI", Path: "D:/t/ai"}, "AI", []string{"发送 email 日报 每天早上8点"}) {
		t.Fatal("project AI matched inside email")
	}
	if bubaoProfileScheduleCovered(BubaoProfileProject{Name: "Go", Path: "D:/t/go"}, "Go", []string{"django 部署检查 每天9点"}) {
		t.Fatal("project Go matched inside django")
	}
	if !bubaoProfileScheduleCovered(BubaoProfileProject{Name: "Go", Path: "D:/t/go"}, "Go", []string{"Go 每日构建 每天8点"}) {
		t.Fatal("a standalone Go task should still cover project Go")
	}
}

// 只与无关任务共享前缀（「自动生成」）不能把项目判成已覆盖；真实变体仍要命中。
func TestBubaoProfileScheduleCoveredRejectsSharedPrefixBigrams(t *testing.T) {
	project := BubaoProfileProject{Name: "自动生成周报", Path: "D:/t/weekly"}
	if bubaoProfileScheduleCovered(project, "自动生成周报", []string{"每天自动生成北京天气PDF"}) {
		t.Fatal("shared prefix 自动生成 covered an unrelated weekly report project")
	}
	weather := BubaoProfileProject{Name: "北京天气，生成pdf", Path: "D:/t/weather"}
	if !bubaoProfileScheduleCovered(weather, "北京天气，生成pdf", []string{"北京天气PDF 每天早上7点查北京天气，生成PDF报告"}) {
		t.Fatal("weather PDF variant should still be covered")
	}
}

// ASCII 符号保留在名字键里：C++ 与 C#、v1.0 与 v10 不能折成同一个名字。
func TestBubaoProfileScheduleNameKeyKeepsAsciiSymbolsDistinct(t *testing.T) {
	if bubaoProfileNameKey("C++ 学习") == bubaoProfileNameKey("C# 学习") {
		t.Fatal("C++ and C# must not collapse to the same key")
	}
	if bubaoProfileNameKey("v1.0 发布") == bubaoProfileNameKey("v10发布") {
		t.Fatal("v1.0 and v10 must not collapse to the same key")
	}
	projects := []BubaoProfileProject{
		{Name: "C++ 学习", Path: "D:/t/cpp", HasOutput: true},
		{Name: "C# 学习", Path: "D:/t/csharp", HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	if bubaoProfileHasScheduleRepeat(profile) {
		t.Fatalf("C++ 学习 and C# 学习 were treated as the same repeated task: %+v", bubaoProfileRepeats(profile))
	}
}

// 守门既要拦住「每天早上自动运行 / 每天定时生成」这类同义变体，又不能因为
// 项目名本身含「定时任务」或 Why 里有 Closeout 倾向的「排期」而误杀。
func TestBubaoProfileScheduleGuardCatchesVariantsAndSparesProjectNames(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/b", HasOutput: true},
		{Name: "其他活", Path: "D:/t/c", HasOutput: true},
	}
	profile := bubaoProfileFinish(projects, bubaoProfileTruncationNone)
	raw := `{
		"greeting": "你手上有 2 个项目。",
		"suggestions": [
			{"title": "把「北京天气，生成pdf」设成每天早上 8 点自动运行", "why": "「北京天气，生成pdf」你已经手动做了三次", "prompt": "在「北京天气，生成pdf」里每天定时生成报告。", "project_path": "D:/t/b", "class": ""}
		]
	}`
	key := bubaoProfileCandidateKey(bubaoProfileClassRecentVisible, projects[0])
	if _, got := parseBubaoProfileAnswerWithOrder(raw, profile, []string{key}, bubaoProfileHumanGuards{}); len(got) != 0 {
		t.Fatalf("schedule wording variant slipped through: %+v", got)
	}

	named := bubaoProfileFinish([]BubaoProfileProject{
		{Name: "定时任务管理器", Path: "D:/t/sched", HasOutput: true},
		{Name: "其他活", Path: "D:/t/other", HasOutput: true},
	}, bubaoProfileTruncationNone)
	okRaw := `{
		"greeting": "你手上有 2 个项目。",
		"suggestions": [
			{"title": "把「定时任务管理器」做出一个能看的结果", "why": "「定时任务管理器」冷了很久，眼下适合定一条收尾的排期", "prompt": "在「定时任务管理器」里整理手头的材料，补上缺的说明。", "project_path": "D:/t/sched", "class": ""}
		]
	}`
	okKey := bubaoProfileCandidateKey(bubaoProfileClassRecentVisible, named.Projects[0])
	_, kept := parseBubaoProfileAnswerWithOrder(okRaw, named, []string{okKey}, bubaoProfileHumanGuards{})
	if len(kept) != 1 {
		t.Fatalf("project named 定时任务管理器 or closeout why 排期 was wrongly dropped: %+v", kept)
	}
}

// 沉淀层不能再用簿记标签写「反复做的同类活适合交出去」；用户标签的真重复仍保留。
func TestBubaoProfileScheduleSedimentIgnoresBookkeepingThreads(t *testing.T) {
	bookkeeping := []string{"manual_task", "recent_task", "task_management", "task_user_created"}
	profile := bubaoProfileFinish([]BubaoProfileProject{
		{Name: "甲任务", Path: "D:/t/a", Tags: bookkeeping, HasOutput: true},
		{Name: "乙任务", Path: "D:/t/b", Tags: bookkeeping, HasOutput: true},
	}, bubaoProfileTruncationNone)
	for _, item := range bubaoProfileSedimentValues(profile) {
		if item.dimension == user.DimensionWorkPatterns && strings.Contains(item.value, "反复") {
			t.Fatalf("bookkeeping labels were sedimented as repeated work: %+v", item)
		}
	}
	repeated := bubaoProfileFinish([]BubaoProfileProject{
		{Name: "市场周报", Path: "D:/t/weekly", Tags: []string{"周报"}},
		{Name: "销售周报", Path: "D:/t/sales", Tags: []string{"周报"}},
	}, bubaoProfileTruncationNone)
	found := false
	for _, item := range bubaoProfileSedimentValues(repeated) {
		if item.dimension == user.DimensionWorkPatterns && item.value == "反复做的同类活适合交出去" {
			found = true
		}
	}
	if !found {
		t.Fatal("a genuine user-tag repeat should still sediment the repeated-work pattern")
	}
}

// 单字项目名不能被任意含该字的定时任务误判成已覆盖。
func TestBubaoProfileScheduleCoveredIgnoresSingleRuneNames(t *testing.T) {
	project := BubaoProfileProject{Name: "甲", Path: "D:/t/a"}
	if bubaoProfileScheduleCovered(project, "甲", []string{"每天提醒甲类报表"}) {
		t.Fatal("a one-rune project name must not match by substring")
	}
}
