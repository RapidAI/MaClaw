package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 布宝的用户画像与开局建议。
//
// 这些用例钉住的是三件事：画像读的是用户自己的项目、每一条建议都必须从
// 画像里长出来、模型不可用时规则兜底也照样点名项目。

func testProfileProjects() []BubaoProfileProject {
	return []BubaoProfileProject{
		{
			Name:         "天气看板",
			Path:         "D:/work/weather",
			Kind:         "coding_dev",
			Tags:         []string{"go", "docker"},
			Artifacts:    []string{"weather.pdf"},
			LastActivity: "2026-12-09T10:00:00Z",
			EntryCount:   42,
			HasOutput:    true,
		},
		{
			Name:       "报表工具",
			Path:       "D:/work/report",
			Kind:       "coding_dev",
			Tags:       []string{"go", "报表"},
			EntryCount: 7,
		},
		{
			Name:         "旧站点",
			Path:         "D:/work/legacy",
			Kind:         "coding_dev",
			Artifacts:    []string{"index.html"},
			LastActivity: "2026-11-01T10:00:00Z",
			HasOutput:    true,
			Stale:        true,
		},
	}
}

// 画像读的是用户自己的项目：名字、类型、标签、产出、活跃度都在事实里。
func TestBubaoProfileFactsReadTheOperatorsOwnProjects(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	if profile.ProjectCount != 3 {
		t.Fatalf("project count = %d, want 3", profile.ProjectCount)
	}
	// 主线说的是「这类活」：用户自己写的标签（go）比机器词好用。
	if profile.Focus != "go" {
		t.Fatalf("focus = %q, want go", profile.Focus)
	}
	facts := strings.Join(profile.Facts, "\n")
	for _, want := range []string{"天气看板", "报表工具", "旧站点", "go", "weather.pdf", "反复做的是"} {
		if !strings.Contains(facts, want) {
			t.Fatalf("facts are missing %q:\n%s", want, facts)
		}
	}
	if len(profile.Stalled) != 1 || profile.Stalled[0] != "旧站点" {
		t.Fatalf("stalled = %v, want [旧站点]", profile.Stalled)
	}
}

// 内部标签不算画像：fork 标记、source 指针都不是用户写下的东西。
func TestBubaoProfileTagsDropInternalMarkers(t *testing.T) {
	tags := bubaoProfileTags([]string{"go", "forked_task", "source:D:/x", "docker", ""})
	if len(tags) != 2 || tags[0] != "go" || tags[1] != "docker" {
		t.Fatalf("tags = %v, want [go docker]", tags)
	}
}

// 冷掉相对最新的那条活动，不要求已经有产出。
func TestBubaoProfileStaleNeedsBothOutputAndTime(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	projects := []BubaoProfileProject{
		{Name: "昨天", LastActivity: now.Add(-24 * time.Hour).Format(time.RFC3339)},
		{Name: "差一小时满七天", LastActivity: now.Add(-(7*24*time.Hour - time.Hour)).Format(time.RFC3339)},
		{Name: "八天前", LastActivity: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339)},
		{Name: "没有时间"},
	}
	bubaoProfileMarkRelativeStale(projects, now)
	if projects[0].Stale || projects[1].Stale {
		t.Fatalf("yesterday and six days 23 hours are not stale: %+v", projects[:2])
	}
	if !projects[2].Stale {
		t.Fatal("eight days behind the newest activity is stale even without output")
	}
	if projects[3].Stale {
		t.Fatal("a project with no timestamp is not stale")
	}
	left := []BubaoProfileProject{{
		Name:         "人都走了",
		LastActivity: now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
		HasOutput:    true,
	}}
	bubaoProfileMarkRelativeStale(left, now)
	if left[0].Stale {
		t.Fatal("when the newest activity is already older than 7 days, nothing is stale")
	}
}

// 建议必须点名画像里的项目：点不到名的那条不算数，直接丢掉。
func TestBubaoProfileSuggestionsMustNameAProjectOfTheProfile(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{
		"greeting": "你这三个项目我都看了。",
		"suggestions": [
			{"title": "把「天气看板」排成定时任务", "why": "「天气看板」这类活反复在做", "prompt": "在「天气看板」里把重复的部分排成定时任务。", "project_path": "D:/work/weather"},
			{"title": "做一次性能优化", "why": "通用建议", "prompt": "把整个代码库的性能优化一遍。"}
		]
	}`
	greeting, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 1 {
		t.Fatalf("suggestions = %d, want 1 (the ungrounded one must be dropped)", len(suggestions))
	}
	if suggestions[0].Title != "把「天气看板」排成定时任务" {
		t.Fatalf("kept the wrong suggestion: %+v", suggestions[0])
	}
	if suggestions[0].ProjectPath != "D:/work/weather" {
		t.Fatalf("project path = %q, want D:/work/weather", suggestions[0].ProjectPath)
	}
	if !strings.Contains(greeting, "三个项目") {
		t.Fatalf("greeting = %q, want it to count the projects", greeting)
	}
}

// 模型编的目录不能算数：路径对不上就按名字找，找不到就丢掉这条。
func TestBubaoProfileSuggestionPathMustBelongToTheProfile(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "看看你的项目。", "suggestions": [
		{"title": "给「天气看板」排成定时任务", "why": "「天气看板」这类活反复在做", "prompt": "在「天气看板」里把重复的部分排成定时任务。", "project_path": "D:/nowhere"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(suggestions))
	}
	if suggestions[0].ProjectPath != "D:/work/weather" {
		t.Fatalf("project path = %q, want the profile's own D:/work/weather", suggestions[0].ProjectPath)
	}
}

// 套话不算建议：写的是用户的项目，不是「根据您的项目情况」。
func TestBubaoProfileStockPhrasesAreDropped(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "根据您的项目情况，我有一些建议。", "suggestions": [
		{"title": "根据您的项目情况优化建议", "why": "根据您的项目", "prompt": "在「天气看板」里进一步探索。"}
	]}`
	greeting, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (a stock suggestion is not a suggestion)", len(suggestions))
	}
	if strings.Contains(greeting, "根据您的项目") {
		t.Fatalf("greeting = %q, want the host wording instead of the stock line", greeting)
	}
	if !strings.Contains(greeting, "天气看板") {
		t.Fatalf("greeting = %q, want it to name a project", greeting)
	}
}

// 建议是交待，不是问句：问句会被读成「问进度」。
func TestBubaoProfileQuestionShapedPromptsAreDropped(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "看看「天气看板」", "why": "最近在动", "prompt": "「天气看板」现在怎么样了？"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (a question is not a handout)", len(suggestions))
	}
}

// 工作习惯是画像的内核：画像要说出模式，倾向要说出方向。
func TestBubaoProfileHabitsReadThePatterns(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	habits := strings.Join(profile.Habits, " | ")
	// 同一类活反复出现。
	if !strings.Contains(habits, "反复在做同一类活") {
		t.Fatalf("habits are missing the repeated-work pattern: %s", habits)
	}
	// 开工比收尾多：三个开了头的项目，一个东西都没做出来。
	unfinished := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a", Kind: "coding_dev", Tags: []string{"go"}},
		{Name: "乙", Path: "D:/b", Kind: "coding_dev", Tags: []string{"go"}},
		{Name: "丙", Path: "D:/c", Kind: "coding_dev", Tags: []string{"go"}},
	}, "")
	unfinishedHabits := strings.Join(unfinished.Habits, " | ")
	if !strings.Contains(unfinishedHabits, "只有 0 个做出了东西") {
		t.Fatalf("habits are missing the started-vs-shipped pattern: %s", unfinishedHabits)
	}
	// 冷掉的项目没人管。
	if !strings.Contains(habits, "旧站点") {
		t.Fatalf("habits are missing the stale project: %s", habits)
	}
	// 倾向是从习惯推出来的，不是项目清单。
	if profile.Tendency == "" {
		t.Fatal("the profile must predict a tendency")
	}
	if !strings.Contains(profile.Tendency, "定时任务") && !strings.Contains(profile.Tendency, "收尾") {
		t.Fatalf("tendency = %q, want it to lean toward a concrete next step", profile.Tendency)
	}
	// 习惯与倾向都进事实清单：模型看得见的才谈得上依据。
	facts := strings.Join(profile.Facts, "\n")
	if !strings.Contains(facts, "用户的工作习惯") || !strings.Contains(facts, "看出的倾向") {
		t.Fatalf("facts must carry the habits and the tendency:\n%s", facts)
	}
}

// 提效待办：每一条都要是能省下以后时间的活，而且点名项目。
func TestBubaoProfileRulesProposeWorkSavingTodos(t *testing.T) {
	// 全部项目都已产出且没冷掉时，真重复的活才默认推荐排成定时任务。
	repeated := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "天气看板", Path: "D:/work/weather", Tags: []string{"go"}, HasOutput: true, LastActivity: "2026-12-09T10:00:00Z"},
		{Name: "报表工具", Path: "D:/work/report", Tags: []string{"go"}, HasOutput: true, LastActivity: "2026-12-08T10:00:00Z"},
	}, "")
	suggestions := bubaoProfileSuggestionsFromRules(repeated)
	if len(suggestions) == 0 {
		t.Fatal("the rules must propose at least one thing")
	}
	// 反复出现的那个主题要变成一条定时任务：这是最直接的一处提效。
	found := false
	for _, suggestion := range suggestions {
		if strings.Contains(suggestion.Title, "定时任务") {
			found = true
			if !strings.Contains(suggestion.Prompt, "8:30") {
				t.Fatalf("the scheduled suggestion must say when: %+v", suggestion)
			}
		}
	}
	if !found {
		t.Fatalf("no scheduled suggestion in %+v", suggestions)
	}
	for _, suggestion := range suggestions {
		if !bubaoProfileSuggestionGrounded(suggestion, repeated) {
			t.Fatalf("suggestion is not grounded in the profile: %+v", suggestion)
		}
		if suggestion.ProjectPath == "" {
			t.Fatalf("suggestion has no project to run in: %+v", suggestion)
		}
	}
}

// 空壳提效不算建议：听着像建议，其实没有对象。
func TestBubaoProfileEmptyEfficiencyShellsAreDropped(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "优化代码", "why": "提升效率", "prompt": "在「天气看板」里持续优化一下代码。"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (an empty shell is not a suggestion)", len(suggestions))
	}
}

// 没有模型也要有建议：规则兜底照样点名画像里的项目。
func TestBubaoProfileRulesFallbackStillNamesProjects(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	suggestions := bubaoProfileSuggestionsFromRules(profile)
	if len(suggestions) == 0 {
		t.Fatal("the rules must produce at least one suggestion")
	}
	for _, suggestion := range suggestions {
		if !bubaoProfileSuggestionGrounded(suggestion, profile) {
			t.Fatalf("suggestion is not grounded in the profile: %+v", suggestion)
		}
		if suggestion.Prompt == "" || suggestion.Title == "" {
			t.Fatalf("suggestion is empty: %+v", suggestion)
		}
		if suggestion.ProjectPath == "" {
			t.Fatalf("suggestion has no project to run in: %+v", suggestion)
		}
	}
}

// 机器的簿记标签不摆给用户：用户读到的是一串机器词，不是自己的活儿。
func TestBubaoProfileHidesInternalTagsFromTheOperator(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气", Path: "D:/work/weather", Tags: []string{"manual_task", "recent_task", "task_management", "task_user_created"}},
		{Name: "北京天气，生成pdf", Path: "D:/work/weather-pdf", Tags: []string{"manual_task", "recent_task", "task_management", "task_user_created"}},
		{Name: "中文打砖块 MCP 测试", Path: "D:/work/breakout", Tags: []string{"manual_task", "recent_task", "task_management", "task_user_created", "coding_dev"}},
	}
	profile := bubaoProfileBuild(projects, "")
	card := strings.Join(profile.Habits, "\n") + "\n" + strings.Join(profile.Facts, "\n") + "\n" + profile.Tendency
	for _, marker := range bubaoProfileInternalTags {
		if strings.Contains(card, marker) {
			t.Fatalf("the card shows the machine marker %q:\n%s", marker, card)
		}
	}
	if !strings.Contains(card, "自己手动发起的小活儿") {
		t.Fatalf("the card should say what kind of work it is:\n%s", card)
	}
	// 一个项目只归一类：三个簿记标签不数成三条。
	if len(profile.Threads) != 1 || profile.Threads[0] != "自己手动发起的小活儿" {
		t.Fatalf("threads = %v, want one human label", profile.Threads)
	}
}

// 依据说的是「这类活」也算数：模型写的是人话，接得上活儿。
func TestBubaoProfileWhyGroundsOnTheHumanKindOfWork(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气", Path: "D:/work/weather", Tags: []string{"manual_task", "task_management"}},
		{Name: "北京天气，生成pdf", Path: "D:/work/weather-pdf", Tags: []string{"manual_task", "task_management"}},
	}
	profile := bubaoProfileBuild(projects, "")
	weather := profile.Projects[0]
	if !bubaoProfileWhyGrounded("你反复在手动发起这样的小活儿，同一件事建了好几遍", weather, profile) {
		t.Fatal("a why that names this kind of work is a basis")
	}
}

// 建议里漏出机器词 = 那句话是从事实表里抄的，不摆给用户。
func TestBubaoProfileSuggestionLeakingInternalMarkersIsDropped(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "把「天气看板」排成定时任务", "why": "这些项目都是 manual_task，重复的那部分不用你天天做", "prompt": "在「天气看板」里把每次都要重做的那部分排成定时任务。", "project_path": "D:/work/weather"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (a sentence that leaks machine words is not a handout)", len(suggestions))
	}
}

// 文案变了就重做这张卡：用户该读到新的说法，而不是早上那句。
func TestBubaoProfileBriefingIsRemadeWhenTheWordingChanges(t *testing.T) {
	key := "profile-2026-12-10-abcdef"
	suggestions := []BubaoProfileSuggestion{{Title: "把「天气看板」跑通"}}
	stale := &bubaoProfileBriefingFile{Key: key, Briefing: BubaoProfileBriefing{Key: key, TextVersion: "v1", Suggestions: suggestions}}
	if bubaoProfileBriefingReusable(stale, key) {
		t.Fatal("a card written in another wording must not be reused")
	}
	fresh := &bubaoProfileBriefingFile{Key: key, Briefing: BubaoProfileBriefing{Key: key, TextVersion: bubaoProfileTextVersion, Suggestions: suggestions}}
	if !bubaoProfileBriefingReusable(fresh, key) {
		t.Fatal("a card written in the current wording must be reused")
	}
}

// 开场白里的项目数得数对：卡上不能自相矛盾（开场白说 11 个、摘要说 12 个）。
func TestBubaoProfileGreetingMustCountTheProjectsRight(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "你手上有 5 个项目。", "suggestions": [
		{"title": "把「天气看板」的部署说明补齐", "why": "「天气看板」最近在动", "prompt": "在「天气看板」里补一份部署说明。", "project_path": "D:/work/weather"}
	]}`
	greeting, _ := parseBubaoProfileAnswer(raw, profile)
	if !strings.Contains(greeting, "3 个项目") {
		t.Fatalf("greeting = %q, want the host line that counts right", greeting)
	}
	good := `{"greeting": "你手上有 3 个项目。", "suggestions": []}`
	kept, _ := parseBubaoProfileAnswer(good, profile)
	if !strings.Contains(kept, "3 个项目") {
		t.Fatalf("greeting = %q, want the model's own line when the count is right", kept)
	}
}

// 宿主开场白要点最近真的动过的那个：列表不是按最近活动排的。
func TestBubaoProfileGreetingNamesTheMostRecentProject(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "冷掉的", Path: "D:/cold", LastActivity: "2026-11-18T06:43:26Z", Stale: true},
		{Name: "刚动过", Path: "D:/fresh", LastActivity: "2026-12-09T20:28:00Z"},
	}, "")
	greeting := bubaoProfileGreeting(profile, "")
	if !strings.Contains(greeting, "刚动过") {
		t.Fatalf("greeting = %q, want the most recently touched project", greeting)
	}
}

// 事实表里不许有机器词：模型照抄机器词，那条建议会被守门丢掉。
func TestBubaoProfileFactsCarryNoMachineWords(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "天气看板", Path: "D:/work/weather", Kind: "coding_dev"},
	}, "")
	facts := strings.Join(profile.Facts, "\n")
	if strings.Contains(facts, "coding_dev") {
		t.Fatalf("the fact sheet hands the model a machine word:\n%s", facts)
	}
	if !strings.Contains(facts, "写代码的活儿") {
		t.Fatalf("the fact sheet must say what kind of work it is:\n%s", facts)
	}
}

// 活儿类型与标签是同一件事：coding_dev 当任务模式、当标签，都归「写代码」。
func TestBubaoProfileKindAndTagCountAsOneKindOfWork(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a", Kind: "coding_dev"},
		{Name: "乙", Path: "D:/b", Tags: []string{"coding_dev"}},
	}, "")
	if len(profile.Threads) != 1 || profile.Threads[0] != "写代码的活儿" {
		t.Fatalf("threads = %v, want one human label for both projects", profile.Threads)
	}
}

// 日期从 key 里读：老卡没有 day 字段也认得是哪一天。
func TestBubaoProfileKeyDayReadsTheDay(t *testing.T) {
	if got := bubaoProfileKeyDay("profile-2026-12-10-abcdef"); got != "2026-12-10" {
		t.Fatalf("day = %q, want 2026-12-10", got)
	}
	if got := bubaoProfileKeyDay("profile-nonsense"); got != "" {
		t.Fatalf("day = %q, want empty for a key that is not a card", got)
	}
}

// 没有活动数据就别声称「最近在动」：那句话是画像说的，得有依据。
func TestBubaoProfileGreetingClaimsNoRecencyWithoutData(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a"},
		{Name: "乙", Path: "D:/b"},
	}, "")
	if strings.Contains(bubaoProfileGreeting(profile, ""), "最近在动") {
		t.Fatalf("greeting = %q, want no recency claim without activity data", bubaoProfileGreeting(profile, ""))
	}
}

// 画像没有项目时就没有建议：宁可不说，也不编。
func TestBubaoProfileWithoutProjectsHasNoSuggestions(t *testing.T) {
	profile := bubaoProfileBuild(nil, "")
	if len(bubaoProfileSuggestionsFromRules(profile)) != 0 {
		t.Fatal("an empty profile must not produce suggestions")
	}
	if bubaoProfileGreeting(profile, "") != "" {
		t.Fatal("an empty profile has no greeting to say")
	}
}

// 同一天、同一批项目 = 同一张卡：一天里不该给用户换一套建议。
func TestBubaoProfileKeyIsStableForTheSameProjects(t *testing.T) {
	projects := testProfileProjects()
	first := bubaoProfileKey(projects, "")
	second := bubaoProfileKey(testProfileProjects(), "")
	if first != second {
		t.Fatalf("key changed for the same projects: %q vs %q", first, second)
	}
	changed := testProfileProjects()
	changed = append(changed, BubaoProfileProject{Name: "新项目", Path: "D:/work/new"})
	if bubaoProfileKey(changed, "") == first {
		t.Fatal("a new project must change the key")
	}
}

// 卡落了盘就要读得回来：重启之后还是同一张卡。
func TestBubaoProfileBriefingFileRoundTrips(t *testing.T) {
	app := &App{}
	app.testHomeDir = t.TempDir()
	briefing := BubaoProfileBriefing{
		Key:      "profile-2026-12-10-abcdef",
		Greeting: "这台机器上有 3 个项目。",
		Source:   "rules",
		Suggestions: []BubaoProfileSuggestion{{
			Title:       "把「天气看板」跑通",
			Why:         "它最近在动",
			Prompt:      "在「天气看板」里跑通并演示一遍。",
			ProjectPath: "D:/work/weather",
			ProjectName: "天气看板",
		}},
	}
	file := &bubaoProfileBriefingFile{Key: briefing.Key, GeneratedAt: time.Now().Format(time.RFC3339), Briefing: briefing}
	if err := app.saveBubaoProfileBriefingFile(file); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(app.GetDataDir(), "bubao_profile_briefing.json")); err != nil {
		t.Fatalf("the card file is not where it should be: %v", err)
	}
	loaded, err := app.loadBubaoProfileBriefingFile()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded == nil || loaded.Key != briefing.Key {
		t.Fatalf("loaded = %+v, want the card that was written", loaded)
	}
	if len(loaded.Briefing.Suggestions) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(loaded.Briefing.Suggestions))
	}
	if loaded.Briefing.Suggestions[0].ProjectName != "天气看板" {
		t.Fatalf("suggestion = %+v, want the project name to survive", loaded.Briefing.Suggestions[0])
	}
}

// 还没做出卡的时候，绑定给一张空卡，不报错。
func TestBubaoProfileBriefingIsEmptyBeforeItIsMade(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	app := &App{}
	app.testHomeDir = t.TempDir()
	briefing, err := app.BubaoProfileBriefing()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(briefing.Suggestions) != 0 {
		t.Fatalf("briefing = %+v, want an empty one", briefing)
	}
}

// 依据必须指着画像里真有的东西：卡上写给用户看的是「为什么是现在」。
func TestBubaoProfileWhyMustPointIntoTheProfile(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	weather := profile.Projects[0]
	if bubaoProfileWhyGrounded("", weather, profile) {
		t.Fatal("a missing why is not a basis")
	}
	if bubaoProfileWhyGrounded("因为你最近换了新电脑", weather, profile) {
		t.Fatal("a why the profile never said is not a basis")
	}
	if !bubaoProfileWhyGrounded("「天气看板」最近在动", weather, profile) {
		t.Fatal("a why that names the project is a basis")
	}
	if !bubaoProfileWhyGrounded("go 这类活你反复在做", weather, profile) {
		t.Fatal("a why that names a recurring subject of this project is a basis")
	}
	if !bubaoProfileWhyGrounded("冷了很久没人管", weather, profile) {
		t.Fatal("a why that leans on the profile's own habit wording is a basis")
	}
}

// 依据说的是别的项目 = 理由跟活儿对不上：用户点下去会发现「因为 A」却在
// B 里干活。那条丢掉。
func TestBubaoProfileWhyMustPointAtTheSameProject(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	weather := profile.Projects[0]
	if bubaoProfileWhyGrounded("「报表工具」最近在动", weather, profile) {
		t.Fatal("a why about another project is not a basis for this one")
	}
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "把「天气看板」的部署说明补齐", "why": "「报表工具」最近在动", "prompt": "在「天气看板」里补一份部署说明。", "project_path": "D:/work/weather"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (the basis talks about another project)", len(suggestions))
	}
}

// 依据顺带比了另一个项目不算跑偏：它得先说清这件活所在的那个项目。
func TestBubaoProfileWhyMayCompareWithAnotherProject(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	weather := profile.Projects[0]
	if !bubaoProfileWhyGrounded("和「报表工具」一样，「天气看板」也还没写说明", weather, profile) {
		t.Fatal("a why that names this project and compares is still a basis")
	}
}

// 名字套名字时认长的那个：认错了项目，活儿就开在别的目录里。
func TestBubaoProfileSuggestionPicksTheLongestMatchingProject(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "报表", Path: "D:/work/report", Kind: "coding_dev"},
		{Name: "报表工具", Path: "D:/work/report-tool", Kind: "coding_dev"},
	}, "")
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "给「报表工具」补个 README", "why": "「报表工具」已经做出东西了", "prompt": "在「报表工具」里整理一份 README。"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 1 {
		t.Fatalf("suggestions = %d, want 1", len(suggestions))
	}
	if suggestions[0].ProjectPath != "D:/work/report-tool" {
		t.Fatalf("project path = %q, want the longer name's project D:/work/report-tool", suggestions[0].ProjectPath)
	}
}

// 模型给的依据接不上画像：那条丢掉，宁可少一条也不摆一句编出来的理由。
func TestBubaoProfileSuggestionsWithoutAGroundedWhyAreDropped(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{"greeting": "我看了你的项目。", "suggestions": [
		{"title": "给「天气看板」补个 README", "why": "因为你换了新电脑", "prompt": "在「天气看板」里整理一份 README。", "project_path": "D:/work/weather"},
		{"title": "给「报表工具」补个 README", "why": "", "prompt": "在「报表工具」里整理一份 README。", "project_path": "D:/work/report"}
	]}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 0 {
		t.Fatalf("suggestions = %d, want 0 (a why the profile never said is not a basis)", len(suggestions))
	}
}

// 旧存档只有整卡标题、没有目录名单：整张作废，含自写。
func TestBubaoProfileBriefingRemembersThatItWasUsed(t *testing.T) {
	app := &App{}
	app.testHomeDir = t.TempDir()
	key := "profile-2026-12-10-abcdef"
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{{
			ID:   1,
			Role: "assistant",
			Text: "这台机器上有 3 个项目。",
			Briefing: &BubaoProfileBriefing{
				Key:    key,
				Picked: "把「天气看板」跑通",
			},
		}},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("save chat state: %v", err)
	}
	spent := app.bubaoProfileSpentState(key, "")
	if spent.Picked != "把「天气看板」跑通" || spent.Skipped {
		t.Fatalf("spent state = (%q, %v), want the picked title", spent.Picked, spent.Skipped)
	}
	if !spent.Legacy {
		t.Fatal("a picked title with no directory list is a whole-card pick")
	}
	briefing := &BubaoProfileBriefing{Key: key}
	if !app.bubaoProfileApplySpentState(briefing) {
		t.Fatal("the card must learn that it was already used")
	}
	if briefing.Picked != "把「天气看板」跑通" {
		t.Fatalf("briefing picked = %q, want the picked title", briefing.Picked)
	}
	if !briefing.PickedLegacy {
		t.Fatal("a title with no directory list must retire the whole card")
	}
	// 别的日子不受这张卡的影响。
	otherDay := &BubaoProfileBriefing{Key: "profile-2026-12-11-other"}
	if app.bubaoProfileApplySpentState(otherDay) {
		t.Fatal("another day's card must not inherit this one's state")
	}
	// 同一天的另一张卡要继承这份旧整卡：没有目录名单，整张作废，不是按目录锁。
	sameDay := &BubaoProfileBriefing{Key: "profile-2026-12-10-other"}
	if !app.bubaoProfileApplySpentState(sameDay) {
		t.Fatal("another card of the same day must inherit today's decision")
	}
	if !sameDay.PickedLegacy {
		t.Fatal("the same-day card must keep the whole-card latch")
	}
}

// 带目录名单的接下只锁那个目录。别的目录和还没写过的自写仍能接。
// 自写带了标题、但没有目录名单时，也不是旧的整卡。
func TestBubaoProfileBriefingLocksOnlyTheTakenDirectory(t *testing.T) {
	app := &App{}
	app.testHomeDir = t.TempDir()
	key := "profile-2026-12-10-paths"
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{{
			ID:   1,
			Role: "assistant",
			Text: "这台机器上有 3 个项目。",
			Briefing: &BubaoProfileBriefing{
				Key:         key,
				Picked:      "把「天气看板」跑通",
				PickedPaths: []string{"D:/Work/Weather"},
			},
		}},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("save chat state: %v", err)
	}
	spent := app.bubaoProfileSpentState(key, "2026-12-10")
	if spent.Legacy || spent.FreeText {
		t.Fatalf("a directory list must leave the card and the free-text shot open: %+v", spent)
	}
	if !spent.Paths["d:/work/weather"] {
		t.Fatalf("paths = %v, want the taken directory", spent.Paths)
	}
	if spent.Paths["d:/work/report"] {
		t.Fatal("another directory must stay open")
	}
	sameDay := &BubaoProfileBriefing{Key: "profile-2026-12-10-other"}
	if !app.bubaoProfileApplySpentState(sameDay) {
		t.Fatal("another card of the same day must inherit the directory list")
	}
	if sameDay.PickedLegacy || sameDay.FreeTextUsed {
		t.Fatalf("the inherited card retired the rest: legacy=%v free=%v", sameDay.PickedLegacy, sameDay.FreeTextUsed)
	}
	if len(sameDay.PickedPaths) != 1 || strings.ToLower(sameDay.PickedPaths[0]) != "d:/work/weather" {
		t.Fatalf("inherited paths = %v, want only the taken directory", sameDay.PickedPaths)
	}

	free := &App{}
	free.testHomeDir = t.TempDir()
	freeKey := "profile-2026-12-10-freetext"
	freeState := BubaoChatState{
		Messages: []BubaoChatMessageRow{{
			ID:   1,
			Role: "assistant",
			Text: "这台机器上有 3 个项目。",
			Briefing: &BubaoProfileBriefing{
				Key:          freeKey,
				Picked:       "我自己写的一句",
				FreeTextUsed: true,
			},
		}},
	}
	if err := free.SaveBubaoChatState(freeState); err != nil {
		t.Fatalf("save free-text card: %v", err)
	}
	freeSpent := free.bubaoProfileSpentState(freeKey, "2026-12-10")
	if freeSpent.Legacy {
		t.Fatal("a free-text shot with a title and no directory list is not a whole-card pick")
	}
	if !freeSpent.FreeText {
		t.Fatal("the free-text shot must be recorded")
	}
	if len(freeSpent.Paths) != 0 {
		t.Fatalf("free text must not invent a directory lock: %v", freeSpent.Paths)
	}
	card := &BubaoProfileBriefing{Key: "profile-2026-12-10-other"}
	if !free.bubaoProfileApplySpentState(card) {
		t.Fatal("the same day must inherit the free-text shot")
	}
	if card.PickedLegacy || !card.FreeTextUsed || len(card.PickedPaths) != 0 {
		t.Fatalf("inherited free-text card = legacy %v free %v paths %v", card.PickedLegacy, card.FreeTextUsed, card.PickedPaths)
	}
}

// 跳过只留在被跳过的那张卡。同一天项目变了，重做的那张不继承跳过：
// 别的目录和还没写过的自写仍能接。同一张卡（同一键）的跳过还在。
// 跳过的那张卡上已经接下的目录，仍按目录跟着走。
func TestBubaoProfileBriefingSkipStaysOnTheSkippedCard(t *testing.T) {
	app := &App{}
	app.testHomeDir = t.TempDir()
	morning := "profile-2026-12-10-morning"
	state := BubaoChatState{
		Messages: []BubaoChatMessageRow{{
			ID:   1,
			Role: "assistant",
			Text: "早上那张卡。",
			Briefing: &BubaoProfileBriefing{
				Key:     morning,
				Skipped: true,
			},
		}},
	}
	if err := app.SaveBubaoChatState(state); err != nil {
		t.Fatalf("save chat state: %v", err)
	}
	other := &BubaoProfileBriefing{Key: "profile-2026-12-10-other"}
	if app.bubaoProfileApplySpentState(other) {
		t.Fatal("a different card of the same day must not inherit a skip")
	}
	if other.Skipped || other.PickedLegacy || other.FreeTextUsed || len(other.PickedPaths) != 0 {
		t.Fatalf("the later card picked up the skip: skipped=%v legacy=%v free=%v paths=%v",
			other.Skipped, other.PickedLegacy, other.FreeTextUsed, other.PickedPaths)
	}
	same := &BubaoProfileBriefing{Key: morning}
	if !app.bubaoProfileApplySpentState(same) {
		t.Fatal("the skipped card itself must stay skipped")
	}
	if !same.Skipped {
		t.Fatal("the same card must keep the skip")
	}

	withPath := &App{}
	withPath.testHomeDir = t.TempDir()
	pathState := BubaoChatState{
		Messages: []BubaoChatMessageRow{{
			ID:   1,
			Role: "assistant",
			Text: "早上那张卡。",
			Briefing: &BubaoProfileBriefing{
				Key:         "profile-2026-12-10-skipped-path",
				Skipped:     true,
				PickedPaths: []string{"D:/Work/Weather"},
			},
		}},
	}
	if err := withPath.SaveBubaoChatState(pathState); err != nil {
		t.Fatalf("save skipped-path card: %v", err)
	}
	later := &BubaoProfileBriefing{Key: "profile-2026-12-10-other"}
	if !withPath.bubaoProfileApplySpentState(later) {
		t.Fatal("the taken directory still follows a same-day remake")
	}
	if later.Skipped || later.PickedLegacy || later.FreeTextUsed {
		t.Fatalf("the skip must not follow the directory: skipped=%v legacy=%v free=%v",
			later.Skipped, later.PickedLegacy, later.FreeTextUsed)
	}
	if len(later.PickedPaths) != 1 || strings.ToLower(later.PickedPaths[0]) != "d:/work/weather" {
		t.Fatalf("inherited paths = %v, want only the taken directory", later.PickedPaths)
	}
}
