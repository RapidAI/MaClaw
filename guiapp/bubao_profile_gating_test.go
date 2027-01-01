package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 这些用例钉住开机画像这一轮的决定：一类一条、冷掉相对最新、截断开场白、
// 手写标签先于簿记、事实摘要与模型次数、钟点跟前端常量。它们喂的是项目
// 事实，走的是已经交付的函数。

func TestBubaoProfileGatingOneSuggestionOfTheWinningClass(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	if bubaoProfileClassOf(profile) != bubaoProfileClassSchedule {
		t.Fatalf("class = %q, want schedule (active repeated work beats stale closeout)", bubaoProfileClassOf(profile))
	}
	suggestions := bubaoProfileSuggestionsFromRules(profile)
	if len(suggestions) < 2 || len(suggestions) > bubaoProfileMaxDefaultSuggestions {
		t.Fatalf("suggestions = %d, want 2..%d diverse suggestions", len(suggestions), bubaoProfileMaxDefaultSuggestions)
	}
	if suggestions[0].Class != bubaoProfileClassSchedule {
		t.Fatalf("first class = %q, want schedule", suggestions[0].Class)
	}
	if suggestions[0].ProjectName != "天气看板" {
		t.Fatalf("first project = %q, want 天气看板", suggestions[0].ProjectName)
	}
	if suggestions[0].Mode != "coding_dev" {
		t.Fatalf("mode = %q, want coding_dev", suggestions[0].Mode)
	}
	for _, s := range suggestions {
		if s.Class == bubaoProfileClassCloseout {
			t.Fatalf("active profile must not surface closeout filler: %+v", suggestions)
		}
	}

	// 只有所有项目都冷掉、没有活跃项目也没有真重复时，才默认推荐交接（closeout）。
	allStale := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "旧站点", Path: "D:/work/legacy", Artifacts: []string{"index.html"}, HasOutput: true, Stale: true, LastActivity: "2026-11-01T10:00:00Z"},
		{Name: "老工具", Path: "D:/work/oldtool", Artifacts: []string{"tool.bin"}, HasOutput: true, Stale: true, LastActivity: "2026-10-01T10:00:00Z"},
	}, "")
	if bubaoProfileClassOf(allStale) != bubaoProfileClassCloseout {
		t.Fatalf("all-stale class = %q, want closeout", bubaoProfileClassOf(allStale))
	}
	if !strings.Contains(allStale.Tendency, "收尾") && !strings.Contains(allStale.Tendency, "交接") {
		t.Fatalf("tendency = %q, want the closeout sentence", allStale.Tendency)
	}
}

func TestBubaoProfileGatingOtherClassRowsDropAndEmptyFilterUsesRules(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	raw := `{
		"greeting": "你手上有 3 个项目。",
		"suggestions": [
			{"title": "把「旧站点」交接掉", "why": "「旧站点」冷了很久", "prompt": "在「旧站点」里写一份交接。", "project_path": "D:/work/legacy", "class": "closeout"},
			{"title": "把「报表工具」收尾", "why": "「报表工具」还没做出东西", "prompt": "在「报表工具」里收尾。", "project_path": "D:/work/report", "class": "finish"},
			{"title": "把「天气看板」排成定时任务", "why": "go 这类活你反复在做", "prompt": "在「天气看板」里把重复的部分排成定时任务。", "project_path": "D:/work/weather", "class": "schedule"}
		]
	}`
	_, suggestions := parseBubaoProfileAnswer(raw, profile)
	if len(suggestions) != 2 || suggestions[0].ProjectPath != "D:/work/weather" || suggestions[1].ProjectPath != "D:/work/report" {
		t.Fatalf("kept %+v, want schedule on 天气看板 + finish on 报表工具 (dropping closeout)", suggestions)
	}
	// 模型漏掉了主类（schedule）：过滤必须返回空，由调用方退回规则兜底。
	otherOnly := `{
		"greeting": "你手上有 3 个项目。",
		"suggestions": [
			{"title": "把「旧站点」交接掉", "why": "「旧站点」冷了很久", "prompt": "在「旧站点」里写一份交接。", "project_path": "D:/work/legacy", "class": "closeout"}
		]
	}`
	_, filtered := parseBubaoProfileAnswer(otherOnly, profile)
	if len(filtered) != 0 {
		t.Fatalf("missing winning class must return empty, got: %+v", filtered)
	}
	rules := bubaoProfileSuggestionsFromRules(profile)
	if len(rules) == 0 || rules[0].Class != bubaoProfileClassSchedule {
		t.Fatalf("empty filter must fall back to schedule rule first, got %+v", rules)
	}
}

func TestBubaoProfileGatingEmptyClassLeavesNoCard(t *testing.T) {
	if len(bubaoProfileSuggestionsFromRules(bubaoProfileBuild(nil, ""))) != 0 {
		t.Fatal("an empty profile must not produce a suggestion")
	}
	profile := bubaoProfileBuild([]BubaoProfileProject{{
		Name: "甲", Path: "D:/a", HasOutput: true, Artifacts: []string{"a.pdf"},
	}}, "")
	// 指定了 closeout 场景，但项目本身并没有冷：这一类没有合格项目，不许改落到别的类。
	if _, ok := bubaoProfileProjectForClass(profile, bubaoProfileClassCloseout); ok {
		t.Fatal("a non-stale project must not be eligible for closeout")
	}
	rows := []BubaoProfileSuggestion{{
		Title: "把「甲」交接掉", Why: "「甲」很久没动", Prompt: "在「甲」里写交接。", ProjectPath: "D:/a", Class: bubaoProfileClassCloseout,
	}}
	if got := bubaoProfileFilterSuggestionsForClass(rows, profile, bubaoProfileClassCloseout, bubaoProfileHumanGuards{}); len(got) != 0 {
		t.Fatalf("a class with no eligible project must not fall through: %+v", got)
	}
}

// 真实场景回归：一次性已完结的旧任务（HasOutput=true, EntryCount=1）不应被标成
// 「冷了很久、需要交接」，也不能抢占重复活与活跃实质项目的推荐位。
func TestBubaoProfileCompletedOneOffTasksNeverHijackRecommendations(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/tasks/weather-1", Tags: []string{"manual_task", "task_user_created"}, LastActivity: "2027-01-01T17:18:20+08:00", EntryCount: 1, HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/tasks/weather-2", Tags: []string{"manual_task", "task_user_created"}, LastActivity: "2027-01-01T08:17:46Z", EntryCount: 1, HasOutput: true},
		{Name: "今天不是元旦节吗？", Path: "D:/tasks/chat-1", Tags: []string{"manual_task", "task_user_created"}, LastActivity: "2027-01-01T01:38:05Z", EntryCount: 1, HasOutput: true},
		{Name: "maclaw-llm-srv-rust推理引擎", Path: "D:/tasks/rust-llm", Tags: []string{"manual_task", "coding_dev"}, LastActivity: "2026-12-27T15:22:11Z", EntryCount: 1, HasOutput: true},
		{Name: "评估muse-glimmer-15可行性", Path: "D:/tasks/muse", Tags: []string{"manual_task", "task_user_created"}, LastActivity: "2026-12-19T10:18:11Z", EntryCount: 1, HasOutput: true, Stale: true},
		{Name: "部署DeepSeek 4.1 Flash", Path: "D:/tasks/ds", Tags: []string{"manual_task", "task_user_created"}, LastActivity: "2026-12-16T06:03:06Z", EntryCount: 1, HasOutput: true, Stale: true},
	}
	profile := bubaoProfileBuild(projects, "zh-Hans")
	if len(profile.Stalled) != 0 {
		t.Fatalf("completed 1-entry tasks should not be marked stalled: %v", profile.Stalled)
	}
	if bubaoProfileClassOf(profile) != bubaoProfileClassSchedule {
		t.Fatalf("class = %q, want schedule for repeated weather task", bubaoProfileClassOf(profile))
	}
	suggestions := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{}, "zh-Hans")
	if len(suggestions) < 2 {
		t.Fatalf("suggestions = %+v, want multiple meaningful suggestions", suggestions)
	}
	if suggestions[0].Class != bubaoProfileClassSchedule || suggestions[0].ProjectName != "北京天气，生成pdf" {
		t.Fatalf("first suggestion = %+v, want schedule on 北京天气，生成pdf", suggestions[0])
	}
	if suggestions[1].Class != bubaoProfileClassRecentVisible || suggestions[1].ProjectName != "maclaw-llm-srv-rust推理引擎" {
		t.Fatalf("second suggestion = %+v, want substantive active project maclaw-llm-srv-rust推理引擎", suggestions[1])
	}
	for _, s := range suggestions {
		if s.Class == bubaoProfileClassCloseout {
			t.Fatalf("must not recommend closeout on completed one-off tasks: %+v", s)
		}
		if strings.Contains(s.Title, "自己手动发起的小活儿") {
			t.Fatalf("suggestion title must not use bookkeeping label as topic: %+v", s)
		}
	}
	news := bubaoProfileRuleSuggestion(bubaoProfileClassNewsBrief, projects[3], profile, bubaoProfileHumanTone{}, "zh-Hans")
	if strings.Contains(news.Title, "自己手动发起的小活儿") || !strings.Contains(news.Title, "maclaw-llm-srv-rust推理引擎") {
		t.Fatalf("news-brief topic should fall back to project name instead of bookkeeping label: %+v", news)
	}
}

func TestBubaoProfileGatingDocumentExtUsesADocumentVerb(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "天气看板", Path: "D:/work/weather", Tags: []string{"go"}, Artifacts: []string{"weather.pdf"}, LastActivity: "2026-12-09T00:00:00Z", HasOutput: true},
		{Name: "报表工具", Path: "D:/work/report", Tags: []string{"go"}, Artifacts: []string{"report.pdf"}, LastActivity: "2026-12-08T00:00:00Z", HasOutput: true},
	}, "")
	// The verb assertion reads the zh-Hans copy; the no-lang convenience
	// wrapper renders the English fallback.
	suggestions := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{}, string(appLanguageZhHans))
	if len(suggestions) == 0 {
		t.Fatalf("suggestions = %+v, want at least one", suggestions)
	}
	if !strings.Contains(suggestions[0].Prompt, "整理手头的材料，补上缺的说明") {
		t.Fatalf("prompt = %q, want the document verb", suggestions[0].Prompt)
	}
	if suggestions[0].Mode != "coding_dev" {
		t.Fatalf("mode = %q, want coding_dev", suggestions[0].Mode)
	}
	code := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a", Tags: []string{"go"}, Artifacts: []string{"main.go"}, LastActivity: "2026-12-09T00:00:00Z"},
		{Name: "乙", Path: "D:/b", Tags: []string{"go"}, Artifacts: []string{"main.go"}, LastActivity: "2026-12-08T00:00:00Z"},
	}, "")
	codeSuggestions := bubaoProfileSuggestionsFromRulesWith(code, bubaoProfileHumanTone{}, string(appLanguageZhHans))
	if len(codeSuggestions) == 0 || !strings.Contains(codeSuggestions[0].Prompt, "跑通一次") {
		t.Fatalf("engineering prompt = %+v, want 跑通一次", codeSuggestions)
	}
	if strings.Contains(codeSuggestions[0].Prompt, "整理手头的材料") {
		t.Fatalf("engineering prompt used the document verb: %s", codeSuggestions[0].Prompt)
	}
}

func TestBubaoProfileGatingScheduleClockMatchesTheStewardFile(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate this test file")
	}
	path := filepath.Join(filepath.Dir(file), "frontend", "src", "components", "layout", "bubaoSteward.ts")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read steward clock: %v", err)
	}
	pattern := regexp.MustCompile(`STEWARD_DIGEST_DEFAULT_(HOUR|MINUTE)\s*=\s*(\d+)`)
	hour, minute := -1, -1
	for _, match := range pattern.FindAllStringSubmatch(string(raw), -1) {
		value, err := strconv.Atoi(match[2])
		if err != nil {
			t.Fatalf("clock %s: %v", match[0], err)
		}
		switch match[1] {
		case "HOUR":
			hour = value
		case "MINUTE":
			minute = value
		}
	}
	if hour < 0 || minute < 0 {
		t.Fatalf("steward file did not name both clock constants:\n%s", raw[len(raw)-400:])
	}
	gotHour, gotMinute := bubaoProfileScheduleClock()
	if gotHour != hour || gotMinute != minute {
		t.Fatalf("schedule clock = %d:%02d, file says %d:%02d", gotHour, gotMinute, hour, minute)
	}
	sentence := bubaoProfileScheduleSentence(nil, string(appLanguageZhHans))
	want := fmt.Sprintf("每天早上 %d:%02d，把我交待过的活汇总一次。", hour, minute)
	if sentence != want {
		t.Fatalf("sentence = %q, want %q", sentence, want)
	}
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "天气看板", Path: "D:/work/weather", Tags: []string{"go"}, HasOutput: true, LastActivity: "2026-12-09T00:00:00Z"},
		{Name: "报表工具", Path: "D:/work/report", Tags: []string{"go"}, HasOutput: true, LastActivity: "2026-12-08T00:00:00Z"},
	}, "")
	suggestions := bubaoProfileSuggestionsFromRulesWith(profile, bubaoProfileHumanTone{}, string(appLanguageZhHans))
	if len(suggestions) == 0 || !strings.Contains(suggestions[0].Prompt, sentence) {
		t.Fatalf("the schedule prompt must carry the steward sentence: %+v", suggestions)
	}
}

func TestBubaoProfileGatingFactSheetOmitsTheRawWorkflowType(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{{
		Name: "天气看板", Path: "D:/work/weather", Kind: "coding_dev",
	}}, "")
	facts := strings.Join(profile.Facts, "\n")
	if strings.Contains(facts, "coding_dev") {
		t.Fatalf("fact sheet still names the raw kind:\n%s", facts)
	}
	if !strings.Contains(facts, "写代码的活儿") {
		t.Fatalf("fact sheet must keep the human label:\n%s", facts)
	}
}

func TestBubaoProfileGatingRecencyBreaksALabelTie(t *testing.T) {
	tied := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "旧", Path: "D:/old", Tags: []string{"alpha"}, LastActivity: "2026-12-01T00:00:00Z"},
		{Name: "新", Path: "D:/new", Tags: []string{"beta"}, LastActivity: "2026-12-09T00:00:00Z"},
	}, "")
	if tied.Focus != "beta" {
		t.Fatalf("focus = %q, want the more recently active label beta", tied.Focus)
	}
	sameProject := bubaoProfileBuild([]BubaoProfileProject{{
		Name: "一", Path: "D:/a", Tags: []string{"zeta", "alpha"}, LastActivity: "2026-12-09T00:00:00Z",
	}}, "")
	if sameProject.Focus != "alpha" {
		t.Fatalf("focus = %q, want lexicographic alpha when both labels live on the same activity", sameProject.Focus)
	}
}

func TestBubaoProfileGatingRelativeStale(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	recent := []BubaoProfileProject{
		{Name: "今天", LastActivity: now.Format(time.RFC3339)},
		{Name: "八天前", LastActivity: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339)},
		{Name: "差一小时", LastActivity: now.Add(-(7*24*time.Hour - time.Hour)).Format(time.RFC3339)},
		{Name: "没时间"},
	}
	bubaoProfileMarkRelativeStale(recent, now)
	if recent[0].Stale || recent[2].Stale || recent[3].Stale || !recent[1].Stale {
		t.Fatalf("stale flags = %v %v %v %v, want only the 8-day row", recent[0].Stale, recent[1].Stale, recent[2].Stale, recent[3].Stale)
	}
	left := []BubaoProfileProject{
		{Name: "十天前", LastActivity: now.Add(-10 * 24 * time.Hour).Format(time.RFC3339), HasOutput: true},
		{Name: "更早", LastActivity: now.Add(-20 * 24 * time.Hour).Format(time.RFC3339), HasOutput: true},
	}
	bubaoProfileMarkRelativeStale(left, now)
	if left[0].Stale || left[1].Stale {
		t.Fatal("a set whose newest activity is already 10 days ago has nothing stale")
	}
}

func TestBubaoProfileGatingUnchangedDigestDoesNotCallTheModel(t *testing.T) {
	projects := testProfileProjects()
	key := bubaoProfileKey(projects, "")
	digest := bubaoProfileFactDigest(projects)
	later := append([]BubaoProfileProject(nil), projects...)
	later[0].LastActivity = "2026-12-09T10:00:04Z"
	if bubaoProfileFactDigest(later) != digest {
		t.Fatal("seconds on the same day must not change the fact digest")
	}
	changed := append([]BubaoProfileProject(nil), projects...)
	changed[0].HasOutput = false
	if bubaoProfileFactDigest(changed) == digest {
		t.Fatal("losing output must change the fact digest")
	}
	kindOnly := append([]BubaoProfileProject(nil), projects...)
	kindOnly[0].Kind = "product_design"
	kindOnly[0].Stale = true
	if bubaoProfileFactDigest(kindOnly) != digest {
		t.Fatal("the raw kind and the stale flag must stay out of the digest")
	}
	existing := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: digest,
		ModelCalls: 1,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			TextVersion: bubaoProfileTextVersion,
			Suggestions: []BubaoProfileSuggestion{{Title: "已有"}},
		},
	}
	decision := bubaoProfileDecideRefresh(existing, key, digest)
	if decision.Call || !decision.Reuse {
		t.Fatalf("unchanged digest = %+v, want reuse without a call", decision)
	}
}

func TestBubaoProfileGatingDigestIgnoresWindowOrder(t *testing.T) {
	first := BubaoProfileProject{
		Name: "甲", Path: "D:/a", LastActivity: "2026-12-09T01:00:00Z",
		HasOutput: true, Tags: []string{"周报"}, Artifacts: []string{"a.pdf"},
	}
	second := BubaoProfileProject{
		Name: "乙", Path: "D:/b", LastActivity: "2026-12-09T12:00:00Z",
	}
	if bubaoProfileFactDigest([]BubaoProfileProject{first, second}) != bubaoProfileFactDigest([]BubaoProfileProject{second, first}) {
		t.Fatal("the same facts in another window order must keep the digest")
	}
}

func TestBubaoProfileGatingFourthModelCallDoesNotHappen(t *testing.T) {
	key := "profile-2026-12-10-abcdef"
	existing := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: "old",
		ModelCalls: 3,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			TextVersion: bubaoProfileTextVersion,
			Suggestions: []BubaoProfileSuggestion{{Title: "已有"}},
		},
	}
	decision := bubaoProfileDecideRefresh(existing, key, "new")
	if decision.Call || !decision.KeepExisting {
		t.Fatalf("fourth call = %+v, want the existing card kept", decision)
	}
	if bubaoProfileNextModelCalls(3, "model", decision.ChargeCall) != 3 {
		t.Fatal("keeping the card must not charge another model call")
	}
	fresh := bubaoProfileDecideRefresh(nil, key, "new")
	if !fresh.Call || !fresh.ChargeCall {
		t.Fatalf("first card = %+v, want a charged call", fresh)
	}
	moved := bubaoProfileDecideRefresh(existing, "profile-2026-12-10-other", "new")
	if !moved.Call || !moved.ChargeCall || moved.KeepExisting {
		t.Fatalf("a new project key = %+v, want a charged call", moved)
	}
	if bubaoProfileCarriedModelCalls(existing, existing.Key) != 3 {
		t.Fatal("the same day keeps the count it already spent")
	}
	if bubaoProfileNextModelCalls(bubaoProfileCarriedModelCalls(existing, "profile-2026-12-10-other"), "model", moved.ChargeCall) != 1 {
		t.Fatal("a new project key starts the call count over")
	}
}

func TestBubaoProfileGatingANewDayStartsTheCallCountOver(t *testing.T) {
	yesterday := &bubaoProfileBriefingFile{
		Key:        "profile-2026-12-09-abcdef",
		FactDigest: "old",
		ModelCalls: bubaoProfileModelCallCap,
		Briefing: BubaoProfileBriefing{
			Key:         "profile-2026-12-09-abcdef",
			TextVersion: bubaoProfileTextVersion,
			Suggestions: []BubaoProfileSuggestion{{Title: "昨天"}},
		},
	}
	today := "profile-2026-12-10-abcdef"
	decision := bubaoProfileDecideRefresh(yesterday, today, "new")
	if !decision.Call || !decision.ChargeCall || decision.KeepExisting {
		t.Fatalf("new day = %+v, want a charged call", decision)
	}
	if bubaoProfileCarriedModelCalls(yesterday, today) != 0 {
		t.Fatal("a new day must not inherit yesterday's call count")
	}
	if bubaoProfileNextModelCalls(bubaoProfileCarriedModelCalls(yesterday, today), "model", decision.ChargeCall) != 1 {
		t.Fatal("the first model answer of a new day is call 1, not call 4")
	}
	yesterday.Briefing.TextVersion = "v4"
	rebuild := bubaoProfileDecideRefresh(yesterday, today, "new")
	if !rebuild.Call || rebuild.ChargeCall {
		t.Fatalf("new-day wording rebuild = %+v, want one uncharged call", rebuild)
	}
	if bubaoProfileNextModelCalls(bubaoProfileCarriedModelCalls(yesterday, today), "model", rebuild.ChargeCall) != 0 {
		t.Fatal("a new day's wording rebuild must not keep yesterday's spent count")
	}
	sameDay := bubaoProfileDecideRefresh(yesterday, yesterday.Key, "new")
	if !sameDay.Call || sameDay.ChargeCall {
		t.Fatalf("same-day wording rebuild = %+v, want one uncharged call", sameDay)
	}
	if bubaoProfileNextModelCalls(bubaoProfileCarriedModelCalls(yesterday, yesterday.Key), "model", sameDay.ChargeCall) != bubaoProfileModelCallCap {
		t.Fatal("the same day's wording rebuild still sees the count already spent")
	}
}

func TestBubaoProfileGatingVersionMismatchRebuildsOnceWithoutCharging(t *testing.T) {
	key := "profile-2026-12-10-abcdef"
	existing := &bubaoProfileBriefingFile{
		Key:        key,
		FactDigest: "old",
		ModelCalls: bubaoProfileModelCallCap,
		Briefing: BubaoProfileBriefing{
			Key:         key,
			TextVersion: "v4",
			Suggestions: []BubaoProfileSuggestion{{Title: "旧文案"}},
		},
	}
	decision := bubaoProfileDecideRefresh(existing, key, "new")
	if !decision.Call || decision.ChargeCall || decision.KeepExisting {
		t.Fatalf("version mismatch = %+v, want one uncharged rebuild", decision)
	}
	if bubaoProfileNextModelCalls(existing.ModelCalls, "model", decision.ChargeCall) != existing.ModelCalls {
		t.Fatal("the wording rebuild must not increment the call counter")
	}
	if bubaoProfileNextModelCalls(existing.ModelCalls, "rules", false) != existing.ModelCalls {
		t.Fatal("a rules fallback is not a model call")
	}
}

func TestBubaoProfileGatingGreetingTruncation(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	full := make([]ProjectSearchResult, bubaoProfileMaxProjects*2)
	for i := range full {
		full[i] = ProjectSearchResult{
			Name:         fmt.Sprintf("项目%d", i),
			ProjectPath:  fmt.Sprintf("D:/p/%d", i),
			LastActivity: "2026-12-09T00:00:00Z",
		}
	}
	full[0].Archived = true
	fullWindow := bubaoProfileWindow(full, now)
	if fullWindow.Truncation != bubaoProfileTruncationPageFull {
		t.Fatalf("truncation = %q, want page_full", fullWindow.Truncation)
	}
	fullProfile := bubaoProfileFinish(fullWindow.Projects, fullWindow.Truncation, "")
	fullGreeting := bubaoProfileGreeting(fullProfile, string(appLanguageZhHans))
	if !strings.Contains(fullGreeting, "最近这些") || strings.Contains(fullGreeting, "这台机器上有") || strings.Contains(fullGreeting, "最近看的") {
		t.Fatalf("page-full greeting = %q", fullGreeting)
	}
	if bubaoProfileGreetingCountMatches("这台机器上有 12 个项目", fullProfile, string(appLanguageZhHans)) {
		t.Fatal("a machine total must not pass a truncated greeting")
	}
	if !bubaoProfileGreetingCountMatches("最近这些项目我都看了。", fullProfile, string(appLanguageZhHans)) {
		t.Fatal("「最近这些」with no number must pass")
	}

	cappedRows := make([]ProjectSearchResult, bubaoProfileMaxProjects+1)
	for i := range cappedRows {
		cappedRows[i] = ProjectSearchResult{
			Name:        fmt.Sprintf("活%d", i),
			ProjectPath: fmt.Sprintf("D:/c/%d", i),
		}
	}
	cappedWindow := bubaoProfileWindow(cappedRows, now)
	if cappedWindow.Truncation != bubaoProfileTruncationCapped || len(cappedWindow.Projects) != bubaoProfileMaxProjects {
		t.Fatalf("capped window = %q len %d", cappedWindow.Truncation, len(cappedWindow.Projects))
	}
	cappedProfile := bubaoProfileFinish(cappedWindow.Projects, cappedWindow.Truncation, "")
	cappedGreeting := bubaoProfileGreeting(cappedProfile, string(appLanguageZhHans))
	wantCount := fmt.Sprintf("最近看的 %d 个", bubaoProfileMaxProjects)
	if !strings.Contains(cappedGreeting, wantCount) || strings.Contains(cappedGreeting, "这台机器上有") {
		t.Fatalf("capped greeting = %q", cappedGreeting)
	}
	if bubaoProfileGreetingCountMatches(fmt.Sprintf("这台机器上有 %d 个项目", bubaoProfileMaxProjects+1), cappedProfile, string(appLanguageZhHans)) {
		t.Fatal("capped greeting must reject a machine total")
	}
	if !bubaoProfileGreetingCountMatches(fmt.Sprintf("最近看的 %d 个项目。", bubaoProfileMaxProjects), cappedProfile, string(appLanguageZhHans)) {
		t.Fatal("capped greeting must accept the window length")
	}
	if bubaoProfileGreetingCountMatches(fmt.Sprintf("最近看的 %d 个项目。", bubaoProfileMaxProjects-1), cappedProfile, string(appLanguageZhHans)) {
		t.Fatal("capped greeting must reject a different count")
	}

	openRows := []ProjectSearchResult{
		{Name: "甲", ProjectPath: "D:/a", LastActivity: "2026-12-01T00:00:00Z"},
		{Name: "乙", ProjectPath: "D:/b", LastActivity: "2026-12-09T00:00:00Z"},
		{Name: "丙", ProjectPath: "D:/c"},
	}
	openWindow := bubaoProfileWindow(openRows, now)
	if openWindow.Truncation != bubaoProfileTruncationNone {
		t.Fatalf("truncation = %q, want none", openWindow.Truncation)
	}
	openProfile := bubaoProfileFinish(openWindow.Projects, openWindow.Truncation, "")
	openGreeting := bubaoProfileGreeting(openProfile, string(appLanguageZhHans))
	if !strings.Contains(openGreeting, "这台机器上有 3 个") || !strings.Contains(openGreeting, "乙") {
		t.Fatalf("open greeting = %q, want the machine count and the newest project", openGreeting)
	}
	if !bubaoProfileGreetingCountMatches("这台机器上有 3 个项目，外加 3 个项目的说明。", openProfile, string(appLanguageZhHans)) {
		t.Fatal("every project count must match when nothing was truncated")
	}
	if bubaoProfileGreetingCountMatches("这台机器上有 3 个项目，其实是 4 个项目。", openProfile, string(appLanguageZhHans)) {
		t.Fatal("a mismatched count anywhere in the greeting must fail")
	}
	one := bubaoProfileFinish([]BubaoProfileProject{{Name: "仅此", Path: "D:/only"}}, bubaoProfileTruncationNone, "")
	if !strings.Contains(bubaoProfileGreeting(one, string(appLanguageZhHans)), "这台机器上只有") {
		t.Fatalf("single greeting = %q", bubaoProfileGreeting(one, string(appLanguageZhHans)))
	}
	oneCut := bubaoProfileFinish([]BubaoProfileProject{{Name: "仅此", Path: "D:/only"}}, bubaoProfileTruncationPageFull, "")
	if strings.Contains(bubaoProfileGreeting(oneCut, string(appLanguageZhHans)), "这台机器上只有") {
		t.Fatalf("a truncated single project must not claim it is the only one: %q", bubaoProfileGreeting(oneCut, string(appLanguageZhHans)))
	}
}

func TestBubaoProfileGatingUserTagBeatsBookkeeping(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a", Tags: []string{"周报", "manual_task"}},
		{Name: "乙", Path: "D:/b", Tags: []string{"周报", "manual_task"}},
	}, "")
	if profile.Focus != "周报" {
		t.Fatalf("focus = %q, want the operator's own tag 周报", profile.Focus)
	}
	if len(profile.Threads) != 1 || profile.Threads[0] != "周报" {
		t.Fatalf("threads = %v, want [周报]", profile.Threads)
	}
}

func TestBubaoProfileGatingInternalUserTagFallsThroughToBookkeeping(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "甲", Path: "D:/a", Tags: []string{"coding_dev", "manual_task"}},
		{Name: "乙", Path: "D:/b", Tags: []string{"coding_dev"}},
	}, "")
	if profile.Focus != "写代码的活儿" {
		t.Fatalf("focus = %q, want the bookkeeping phrase for coding_dev", profile.Focus)
	}
	if strings.Contains(profile.Focus, "coding_dev") {
		t.Fatalf("focus leaked the internal marker: %q", profile.Focus)
	}
}

func TestBubaoProfileGatingExtensionsDoNotEnterThreads(t *testing.T) {
	profile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "周报甲", Path: "D:/a", Tags: []string{"go"}, Artifacts: []string{"a.pdf"}},
		{Name: "周报乙", Path: "D:/b", Tags: []string{"go"}, Artifacts: []string{"b.pdf"}},
	}, "")
	for _, thread := range profile.Threads {
		if thread == "pdf" || thread == "周报" || strings.Contains(thread, "周报") {
			t.Fatalf("threads = %v, shared names and extensions must stay out", profile.Threads)
		}
	}
	if len(profile.Threads) != 1 || profile.Threads[0] != "go" {
		t.Fatalf("threads = %v, want [go]", profile.Threads)
	}
}
