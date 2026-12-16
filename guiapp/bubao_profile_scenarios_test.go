package guiapp

import (
	"strings"
	"testing"
	"time"
)

// P1-5：开机推荐统一 —— 场景注册表、画像预筛、首选类不回退、兜底模板卡、
// 卡内切换缓存。旧五类的守门由 bubao_profile_gating_test.go 钉着。

func testProfileHasString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestBubaoProfileScenarioRegistryAndPromptWhitelist(t *testing.T) {
	ids := bubaoProfileScenarioIDs()
	want := []string{
		bubaoProfileClassSchedule,
		bubaoProfileClassFinish,
		bubaoProfileClassCloseout,
		bubaoProfileClassVisibleResult,
		bubaoProfileClassRecentVisible,
		bubaoProfileClassContentPiece,
		bubaoProfileClassNewsBrief,
	}
	if len(ids) != len(want) {
		t.Fatalf("scenario ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("scenario ids = %v, want %v", ids, want)
		}
		if !bubaoProfileScenarioValid(want[i]) {
			t.Fatalf("scenario %q must be valid", want[i])
		}
	}
	if bubaoProfileScenarioValid("nonsense") {
		t.Fatal("unknown scenario id must not be valid")
	}
	profile := bubaoProfileBuild(testProfileProjects(), "")
	for name, prompt := range map[string]string{
		"system": bubaoProfileSystemPrompt(profile, ""),
		"pool":   bubaoProfilePoolSystemPrompt(profile, []bubaoProfileCandidate{{Class: bubaoProfileClassSchedule}}, ""),
	} {
		for _, id := range want {
			if !strings.Contains(prompt, id) {
				t.Fatalf("%s prompt does not list scenario %q from the registry", name, id)
			}
		}
	}
}

func TestBubaoProfilePreferredClassSelectsAndNeverFallsThrough(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	if bubaoProfileClassOf(profile) != bubaoProfileClassSchedule {
		t.Fatalf("default class = %q, want schedule", bubaoProfileClassOf(profile))
	}
	finishProj, ok := bubaoProfileProjectForClass(profile, bubaoProfileClassFinish)
	if !ok || finishProj.Name != "报表工具" {
		t.Fatalf("finish project = %+v ok=%v, want 报表工具", finishProj, ok)
	}
	contentProj, ok := bubaoProfileProjectForClass(profile, bubaoProfileClassContentPiece)
	if !ok || contentProj.Name != "天气看板" {
		t.Fatalf("content-piece project = %+v ok=%v, want 天气看板", contentProj, ok)
	}
	content := bubaoProfileRuleSuggestion(bubaoProfileClassContentPiece, contentProj, profile, bubaoProfileHumanTone{}, "")
	if content.Class != bubaoProfileClassContentPiece || content.Origin != "profile" {
		t.Fatalf("content suggestion = %+v, want class content-piece with profile origin", content)
	}
	if !strings.Contains(content.Title, contentProj.Name) || !strings.Contains(content.Prompt, contentProj.Name) {
		t.Fatalf("content suggestion must name the project: %+v", content)
	}
	newsProj, ok := bubaoProfileProjectForClass(profile, bubaoProfileClassNewsBrief)
	if !ok {
		t.Fatal("news-brief must have an eligible project when projects exist")
	}
	news := bubaoProfileRuleSuggestion(bubaoProfileClassNewsBrief, newsProj, profile, bubaoProfileHumanTone{}, "")
	if news.Class != bubaoProfileClassNewsBrief || news.Mode != "chat" || news.Origin != "profile" {
		t.Fatalf("news suggestion = %+v, want chat mode and profile origin", news)
	}
	if !strings.Contains(news.Title, "go") {
		t.Fatalf("news suggestion title = %q, want the profile topic go", news.Title)
	}

	single := bubaoProfileBuild([]BubaoProfileProject{{Name: "甲", Path: "D:/a", HasOutput: true}}, "")
	if bubaoProfileClassOf(single) != bubaoProfileClassVisibleResult {
		t.Fatalf("single-project class = %q, want visible-result", bubaoProfileClassOf(single))
	}
	if _, ok := bubaoProfileProjectForClass(single, bubaoProfileClassSchedule); ok {
		t.Fatal("schedule must have no eligible project without a real repeat")
	}
	rows := []BubaoProfileSuggestion{{
		Title:  "把「甲」排成定时任务",
		Why:    "「甲」最近在动",
		Prompt: "在「甲」里把重复的活排成定时任务。",
		Class:  bubaoProfileClassSchedule,
	}}
	if got := bubaoProfileFilterSuggestionsForClass(rows, single, bubaoProfileClassSchedule, bubaoProfileHumanGuards{}); len(got) != 0 {
		t.Fatalf("preferred class without an eligible project fell through: %+v", got)
	}
}

func TestBubaoProfileApplicableScenariosPreScreen(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects(), "")
	got := bubaoProfileApplicableScenarios(profile)
	for _, want := range []string{
		bubaoProfileClassSchedule,
		bubaoProfileClassFinish,
		bubaoProfileClassCloseout,
		bubaoProfileClassContentPiece,
		bubaoProfileClassNewsBrief,
		bubaoProfileClassRecentVisible,
	} {
		if !testProfileHasString(got, want) {
			t.Fatalf("applicable scenarios = %v, missing %q", got, want)
		}
	}
	if testProfileHasString(got, bubaoProfileClassVisibleResult) {
		t.Fatalf("applicable scenarios = %v, visible-result should need a single project", got)
	}
	projects := []BubaoProfileProject{
		{Name: "北京天气，生成pdf", Path: "D:/t/1", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/2", HasOutput: true},
		{Name: "北京天气，生成pdf", Path: "D:/t/3", HasOutput: true},
	}
	repeated := bubaoProfileFinish(projects, bubaoProfileTruncationNone, "")
	if !testProfileHasString(bubaoProfileApplicableScenarios(repeated), bubaoProfileClassSchedule) {
		t.Fatal("uncovered repeat should offer the schedule scenario")
	}
	covered := bubaoProfileWithScheduled(repeated, []bubaoProfileScheduledTask{{
		Name:   "北京天气PDF",
		Action: "每天早上7:00，搜索北京当天天气预报，生成一份北京天气 PDF 报告，存放到项目目录 C:\\Users\\ma139\\.maclaw\\data\\tasks\\北京天气-生成pdf-1796861525225579500 下",
	}})
	if testProfileHasString(bubaoProfileApplicableScenarios(covered), bubaoProfileClassSchedule) {
		t.Fatal("a project already covered by a scheduled task must not offer the schedule scenario")
	}
}

func TestBubaoProfileFallbackCardIsGenericAndCached(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	oldSource := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(*App) ([]BubaoProfileProject, string) {
		return nil, bubaoProfileTruncationNone
	}
	defer func() { bubaoProfileProjectsSource = oldSource }()

	app := &App{}
	app.testHomeDir = t.TempDir()
	briefing, err := app.bubaoProfileBriefingNow()
	if err != nil {
		t.Fatalf("briefing: %v", err)
	}
	if briefing == nil || !briefing.Fallback || briefing.Source != "template" {
		t.Fatalf("briefing = %+v, want a fallback template card", briefing)
	}
	if len(briefing.Suggestions) < 2 || len(briefing.Suggestions) > 4 {
		t.Fatalf("fallback suggestions = %d, want 2-4 templates", len(briefing.Suggestions))
	}
	classes := map[string]bool{}
	for _, suggestion := range briefing.Suggestions {
		if suggestion.Origin != "fallback" {
			t.Fatalf("fallback suggestion origin = %q, want fallback", suggestion.Origin)
		}
		if suggestion.Why != "" || suggestion.ProjectPath != "" || suggestion.ProjectName != "" {
			t.Fatalf("fallback template must not fabricate a project or a why: %+v", suggestion)
		}
		if bubaoProfileLeaksInternals(suggestion.Title + " " + suggestion.Prompt) {
			t.Fatalf("fallback template leaks machine words: %+v", suggestion)
		}
		classes[suggestion.Class] = true
	}
	for _, want := range []string{bubaoProfileClassContentPiece, bubaoProfileClassNewsBrief, bubaoProfileClassSchedule} {
		if !classes[want] {
			t.Fatalf("fallback classes = %v, missing %q", classes, want)
		}
	}
	second, err := app.bubaoProfileBriefingNow()
	if err != nil || second == nil {
		t.Fatalf("second briefing = %+v err=%v", second, err)
	}
	if second.Key != briefing.Key || !second.Fallback {
		t.Fatalf("second briefing key = %q fallback=%v, want same cached fallback card", second.Key, second.Fallback)
	}
	if _, err := app.loadBubaoProfileBriefingFile(); err != nil {
		t.Fatalf("fallback card should be cached on disk: %v", err)
	}
}

func testSwitchApp(t *testing.T) (*App, BubaoProfileBriefing) {
	t.Helper()
	resetBubaoProfileBriefingForTests()
	app := &App{}
	app.testHomeDir = t.TempDir()
	projects := testProfileProjects()
	profile := bubaoProfileWithScheduled(bubaoProfileBuild(projects, ""), nil)
	active := bubaoProfileRuleSuggestion(bubaoProfileClassSchedule, projects[0], profile, bubaoProfileHumanTone{}, "")
	briefing := BubaoProfileBriefing{
		Key:          "profile-2026-12-10-switch",
		TextVersion:  bubaoProfileTextVersion,
		Day:          "2026-12-10",
		Profile:      profile,
		Greeting:     "这台机器上有 3 个项目。",
		Source:       "rules",
		GeneratedAt:  time.Now().Format(time.RFC3339),
		Suggestions:  []BubaoProfileSuggestion{active},
		ActiveClass:  bubaoProfileClassSchedule,
		Scenarios:    bubaoProfileApplicableScenarios(profile),
		Alternatives: map[string][]BubaoProfileSuggestion{bubaoProfileClassSchedule: {active}},
	}
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = &briefing
	bubaoProfileState.Unlock()
	return app, briefing
}

func TestBubaoProfileSwitchClassCachesAndKeepsCardIdentity(t *testing.T) {
	app, original := testSwitchApp(t)
	if err := app.saveBubaoProfileBriefingFile(&bubaoProfileBriefingFile{
		Key:         original.Key,
		GeneratedAt: original.GeneratedAt,
		Briefing:    original,
	}); err != nil {
		t.Fatalf("save file: %v", err)
	}
	switched, err := app.BubaoProfileSwitchClass(bubaoProfileClassFinish)
	if err != nil {
		t.Fatalf("switch finish: %v", err)
	}
	if switched.ActiveClass != bubaoProfileClassFinish {
		t.Fatalf("active class = %q, want finish", switched.ActiveClass)
	}
	if switched.Key != original.Key || switched.Day != original.Day {
		t.Fatalf("switch changed card identity: key=%q day=%q", switched.Key, switched.Day)
	}
	if len(switched.Suggestions) != 1 || switched.Suggestions[0].Class != bubaoProfileClassFinish {
		t.Fatalf("finish suggestions = %+v", switched.Suggestions)
	}
	if _, ok := switched.Alternatives[bubaoProfileClassFinish]; !ok {
		t.Fatal("finish must be cached in alternatives")
	}
	if _, ok := switched.Alternatives[bubaoProfileClassSchedule]; !ok {
		t.Fatal("previous scenario cache must be kept")
	}
	back, err := app.BubaoProfileSwitchClass(bubaoProfileClassSchedule)
	if err != nil {
		t.Fatalf("switch back: %v", err)
	}
	if back.ActiveClass != bubaoProfileClassSchedule || len(back.Suggestions) != 1 ||
		back.Suggestions[0].Title != original.Suggestions[0].Title {
		t.Fatalf("switch back = %+v, want the cached schedule row", back.Suggestions)
	}
	if _, err := app.BubaoProfileSwitchClass("nonsense"); err == nil {
		t.Fatal("an unknown class must be refused")
	}
	file, err := app.loadBubaoProfileBriefingFile()
	if err != nil || file == nil {
		t.Fatalf("load file: %v", err)
	}
	if file.Key != original.Key || file.Briefing.ActiveClass != bubaoProfileClassSchedule {
		t.Fatalf("saved briefing = %+v, want same key and active class", file.Briefing.ActiveClass)
	}
}

func TestBubaoProfileSwitchClassNoEligibleClassStaysEmpty(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	app := &App{}
	app.testHomeDir = t.TempDir()
	projects := []BubaoProfileProject{{Name: "甲", Path: "D:/a", HasOutput: true}}
	profile := bubaoProfileBuild(projects, "")
	current := bubaoProfileRuleSuggestion(bubaoProfileClassVisibleResult, projects[0], profile, bubaoProfileHumanTone{}, "")
	briefing := BubaoProfileBriefing{
		Key:          "profile-2026-12-10-empty",
		TextVersion:  bubaoProfileTextVersion,
		Day:          "2026-12-10",
		Profile:      profile,
		Greeting:     "这台机器上只有「甲」一个项目。",
		Source:       "rules",
		GeneratedAt:  time.Now().Format(time.RFC3339),
		Suggestions:  []BubaoProfileSuggestion{current},
		ActiveClass:  bubaoProfileClassVisibleResult,
		Scenarios:    bubaoProfileApplicableScenarios(profile),
		Alternatives: map[string][]BubaoProfileSuggestion{bubaoProfileClassVisibleResult: {current}},
	}
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = &briefing
	bubaoProfileState.Unlock()
	switched, err := app.BubaoProfileSwitchClass(bubaoProfileClassSchedule)
	if err != nil {
		t.Fatalf("switch schedule: %v", err)
	}
	if len(switched.Suggestions) != 0 {
		t.Fatalf("schedule without a repeat must stay empty, got %+v", switched.Suggestions)
	}
	if switched.ActiveClass != bubaoProfileClassSchedule || switched.Fallback {
		t.Fatalf("switched card = active %q fallback %v, want schedule with no fallback", switched.ActiveClass, switched.Fallback)
	}
	if cached, ok := switched.Alternatives[bubaoProfileClassSchedule]; !ok || len(cached) != 0 {
		t.Fatalf("empty scenario must be cached, got %+v ok=%v", cached, ok)
	}
}

func TestBubaoProfileSwitchClassDedupesAlreadyPicked(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	app := &App{}
	app.testHomeDir = t.TempDir()
	projects := []BubaoProfileProject{{
		Name: "甲", Path: "D:/a", HasOutput: true, Tags: []string{"go"}, LastActivity: "2026-12-09T10:00:00Z",
	}}
	profile := bubaoProfileBuild(projects, "")
	current := bubaoProfileRuleSuggestion(bubaoProfileClassVisibleResult, projects[0], profile, bubaoProfileHumanTone{}, "")
	briefing := BubaoProfileBriefing{
		Key:          "profile-2026-12-10-dedupe",
		TextVersion:  bubaoProfileTextVersion,
		Day:          "2026-12-10",
		Profile:      profile,
		Greeting:     "这台机器上只有「甲」一个项目。",
		Source:       "rules",
		GeneratedAt:  time.Now().Format(time.RFC3339),
		Suggestions:  []BubaoProfileSuggestion{current},
		ActiveClass:  bubaoProfileClassVisibleResult,
		Scenarios:    bubaoProfileApplicableScenarios(profile),
		Alternatives: map[string][]BubaoProfileSuggestion{bubaoProfileClassVisibleResult: {current}},
		Picked:       current.Title,
		PickedPaths:  []string{"d:/a"},
	}
	bubaoProfileState.Lock()
	bubaoProfileState.briefing = &briefing
	bubaoProfileState.Unlock()
	switched, err := app.BubaoProfileSwitchClass(bubaoProfileClassContentPiece)
	if err != nil {
		t.Fatalf("switch content-piece: %v", err)
	}
	if len(switched.Suggestions) != 0 {
		t.Fatalf("a suggestion on an already picked path must not reappear under another class: %+v", switched.Suggestions)
	}
	if _, ok := switched.Alternatives[bubaoProfileClassContentPiece]; !ok {
		t.Fatal("the deduped class should still be cached as empty")
	}
}
