package guiapp

import (
	"strings"
	"testing"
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

// 单字项目名不能被任意含该字的定时任务误判成已覆盖。
func TestBubaoProfileScheduleCoveredIgnoresSingleRuneNames(t *testing.T) {
	project := BubaoProfileProject{Name: "甲", Path: "D:/t/a"}
	if bubaoProfileScheduleCovered(project, "甲", []string{"每天提醒甲类报表"}) {
		t.Fatal("a one-rune project name must not match by substring")
	}
}
