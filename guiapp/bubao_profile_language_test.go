package guiapp

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
)

// 卡片文案的多语言：界面语言不是中文时，卡上的推荐不该再是中文
// （2026-12-16 的截图事故：英文界面摆着三条中文模板）。
//
// 规矩分三半：zh-Hans（含空 lang）逐字维持今天的句子 —— 既有测试钉的就是
// 它；en/mn 用英文；zh-Hant 用繁体。专名（项目名）任何语言都保留原文。

// hasCJK 说这段文本里有没有汉字（英文断言用：文案里不该再冒出汉字）。
// 专名除外 —— 项目名是保留原文的，断言前先剔除。
func hasCJKExcept(text string, properNames ...string) bool {
	for _, name := range properNames {
		if name == "" {
			continue
		}
		text = strings.ReplaceAll(text, name, "")
	}
	return hasCJK(text)
}

func hasCJK(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func TestBubaoProfileFallbackTemplatesFollowTheUILanguage(t *testing.T) {
	en := bubaoProfileFallbackTemplates("en")
	if len(en) != 3 {
		t.Fatalf("fallback templates = %d, want 3", len(en))
	}
	for _, template := range en {
		if template.Title == "" || template.Prompt == "" {
			t.Fatalf("fallback template must carry title and prompt: %+v", template)
		}
		if hasCJK(template.Title + template.Prompt) {
			t.Fatalf("en fallback template still carries Chinese: %+v", template)
		}
	}
	if en[0].Title != "Write an announcement for external release" {
		t.Fatalf("en content-piece title = %q", en[0].Title)
	}
	if en[2].Class != bubaoProfileClassSchedule || en[2].Title != "Turn a repeated chore into a scheduled task" {
		t.Fatalf("en schedule template = %+v", en[2])
	}

	// zh-Hant 是繁体（「發布」不是「发布」）。
	hant := bubaoProfileFallbackTemplates("zh-Hant")
	if hant[0].Title != "寫一篇對外發布稿" {
		t.Fatalf("zh-Hant content-piece title = %q", hant[0].Title)
	}

	// zh-Hans 与空 lang 逐字维持今天的句子：既有行为一条不变。
	for _, lang := range []string{"", "zh-Hans"} {
		hans := bubaoProfileFallbackTemplates(lang)
		if hans[0].Title != "写一篇对外发布稿" || hans[0].Prompt != "用我手头的素材写一篇对外发布稿，先列提纲给我看。" {
			t.Fatalf("zh-Hans(%q) content-piece = %+v, want today's wording verbatim", lang, hans[0])
		}
		if hans[2].Title != "把一件重复的活排成定时任务" {
			t.Fatalf("zh-Hans(%q) schedule title = %q", lang, hans[2].Title)
		}
	}
}

func TestBubaoProfileKeyCarriesTheLanguage(t *testing.T) {
	empty := bubaoProfileKey(nil, "")
	en := bubaoProfileKey(nil, "en")
	if empty == en {
		t.Fatalf("key must differ per language: %q", empty)
	}
	if !strings.HasPrefix(en, "profile-"+bubaoProfileToday()+"-en-") {
		t.Fatalf("en key = %q, want profile-<today>-en-<hash>", en)
	}
	// 日期解析不破：key 后面多一段，bubaoProfileKeyDay 照样读出今天。
	if day := bubaoProfileKeyDay(en); day != bubaoProfileToday() {
		t.Fatalf("key day = %q, want %q", day, bubaoProfileToday())
	}
}

func TestBubaoProfileSystemPromptCarriesTheOutputLanguage(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects())
	enGuide := bubaoProfileOutputLanguageGuide("en")
	if !strings.Contains(enGuide, "English") || !strings.Contains(enGuide, "保留原文") {
		t.Fatalf("en output-language guide = %q, want English + keep proper names", enGuide)
	}
	if bubaoProfileOutputLanguageGuide("mn") != enGuide {
		t.Fatal("mn shares the English guide: the mn dictionary covers chrome, not model text")
	}
	if !strings.Contains(bubaoProfileOutputLanguageGuide("zh-Hant"), "繁体中文") {
		t.Fatal("zh-Hant guide must ask for Traditional Chinese")
	}
	if !strings.Contains(bubaoProfileOutputLanguageGuide(""), "和事实一样的语言写") {
		t.Fatal("empty lang must keep today's facts-language rule verbatim")
	}
	system := bubaoProfileSystemPrompt(profile, "en")
	if !strings.Contains(system, enGuide) {
		t.Fatal("en system prompt must carry the output-language guide")
	}
	pool := bubaoProfilePoolSystemPrompt(profile, []bubaoProfileCandidate{{Class: bubaoProfileClassSchedule}}, "en")
	if !strings.Contains(pool, enGuide) {
		t.Fatal("en pool prompt must carry the output-language guide")
	}
}

func TestBubaoProfileRuleSuggestionFollowsTheUILanguage(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects())
	project, ok := bubaoProfileProjectForClass(profile, bubaoProfileClassFinish)
	if !ok {
		t.Fatal("fixture must offer a finish project")
	}
	en := bubaoProfileRuleSuggestion(bubaoProfileClassFinish, project, profile, bubaoProfileHumanTone{}, "en")
	// 专名（项目名）保留原文，其余不应再有汉字。
	if hasCJKExcept(en.Title+en.Why+en.Prompt, project.Name) {
		t.Fatalf("en finish suggestion still carries Chinese outside proper names: %+v", en)
	}
	// 专名保留：项目名（原文）必须点名 —— 守门靠它认接地。
	if !strings.Contains(en.Title, project.Name) || !strings.Contains(en.Prompt, project.Name) {
		t.Fatalf("en suggestion must name the project verbatim: %+v", en)
	}
	hant := bubaoProfileRuleSuggestion(bubaoProfileClassFinish, project, profile, bubaoProfileHumanTone{}, "zh-Hant")
	if hant.Title != "把「报表工具」收尾：跑通一次，把結果交出來" {
		t.Fatalf("zh-Hant finish title = %q", hant.Title)
	}
	// zh-Hans 与空 lang 逐字维持今天的句子。
	for _, lang := range []string{"", "zh-Hans"} {
		hans := bubaoProfileRuleSuggestion(bubaoProfileClassFinish, project, profile, bubaoProfileHumanTone{}, lang)
		if hans.Title != "把「报表工具」收尾：跑通一次，把结果交出来" || hans.Prompt != "在「报表工具」这个项目里，跑通一次。" {
			t.Fatalf("zh-Hans(%q) finish = %+v, want today's wording verbatim", lang, hans)
		}
	}
}

func TestBubaoProfileGreetingFollowsTheUILanguage(t *testing.T) {
	profile := bubaoProfileBuild(testProfileProjects())
	en := bubaoProfileGreeting(profile, "en")
	// 专名（项目名）保留原文，其余不应再有汉字。
	names := make([]string, 0, len(profile.Projects))
	for _, project := range profile.Projects {
		names = append(names, project.Name)
	}
	if hasCJKExcept(en, names...) {
		t.Fatalf("en greeting still carries Chinese outside proper names: %q", en)
	}
	if !strings.Contains(en, "picked a few things worth continuing") {
		t.Fatalf("en greeting = %q, want the continue-a-work sentence", en)
	}
	if got := bubaoProfileGreeting(profile, ""); !strings.HasSuffix(got, "。我从里面挑了几件能接着做的事。") || !strings.Contains(got, "个项目") {
		t.Fatalf("zh-Hans greeting = %q, want today's wording verbatim", got)
	}
	// 数字校验跟语言走：英文开场白的 "N projects" 认得出来——数字对得上才放行。
	if !bubaoProfileGreetingCountMatches(en, profile, "en") {
		t.Fatalf("en greeting %q must pass the count gate in en", en)
	}
	wrongCount := "This machine has 5 projects. I picked a few things worth continuing from them."
	if bubaoProfileGreetingCountMatches(wrongCount, profile, "en") {
		t.Fatalf("en gate must catch a wrong count: %q", wrongCount)
	}
}

func TestBubaoProfileClassLabelFollowsTheUILanguage(t *testing.T) {
	if bubaoProfileClassLabel(bubaoProfileClassSchedule, "en") != "The repeated kind — scheduling it saves the daily chore" {
		t.Fatalf("en schedule label = %q", bubaoProfileClassLabel(bubaoProfileClassSchedule, "en"))
	}
	if bubaoProfileClassLabel(bubaoProfileClassSchedule, "") != "反复做的那一类，排成定时任务更省事" {
		t.Fatal("empty lang keeps today's zh-Hans label verbatim")
	}
}

// 兜底卡落盘复用按 key 走，key 带语言：换语言当天重做这张卡，不把旧
// 语言的卡再摆出来（英文界面读中文模板就是 2026-12-16 的截图事故）。
func TestBubaoProfileFallbackCardIsRemadeWhenTheLanguageChanges(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	oldSource := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(*App) ([]BubaoProfileProject, string) {
		return nil, bubaoProfileTruncationNone
	}
	defer func() { bubaoProfileProjectsSource = oldSource }()

	app := &App{}
	app.testHomeDir = t.TempDir()
	app.CurrentLanguage = "zh-Hans"
	briefing, err := app.bubaoProfileBriefingNow()
	if err != nil {
		t.Fatalf("briefing: %v", err)
	}
	if !strings.Contains(briefing.Key, "-zh-Hans-") {
		t.Fatalf("fallback key = %q, want the language segment", briefing.Key)
	}
	if briefing.Suggestions[0].Title != "写一篇对外发布稿" {
		t.Fatalf("zh fallback title = %q, want today's template", briefing.Suggestions[0].Title)
	}

	app.CurrentLanguage = "en"
	remade, err := app.bubaoProfileBriefingNow()
	if err != nil {
		t.Fatalf("briefing after language change: %v", err)
	}
	if remade.Key == briefing.Key {
		t.Fatalf("fallback key = %q, want a new key in the new language", remade.Key)
	}
	if !strings.Contains(remade.Key, "-en-") || remade.Suggestions[0].Title != "Write an announcement for external release" {
		t.Fatalf("fallback after language change = key %q title %q, want an English card", remade.Key, remade.Suggestions[0].Title)
	}
}

// 会话中切语言，手上的那张卡要当场重做（refreshBubaoProfileBriefingAsync
// 的状态重置就是钩子的效果；ctx 为空时它只重置、不起 goroutine，正好
// 能确定性地断言）。首次应用（previous 为空）与同语言重设不重置。
func TestSetLanguageRefreshesTheProfileCardOnlyWhenTheLanguageChanges(t *testing.T) {
	resetBubaoProfileBriefingForTests()
	t.Cleanup(resetBubaoProfileBriefingForTests)

	app := &App{testHomeDir: t.TempDir()}
	seed := func() {
		briefing := BubaoProfileBriefing{Key: "profile-2026-12-16-seed", Fallback: true}
		bubaoProfileState.Lock()
		bubaoProfileState.briefing = &briefing
		bubaoProfileState.Unlock()
	}
	hasCard := func() bool {
		bubaoProfileState.Lock()
		defer bubaoProfileState.Unlock()
		return bubaoProfileState.briefing != nil
	}

	// 首次应用：previous 为空，不算「换语言」—— 启动路径自己会建卡，
	// 这里抢跑会趁项目索引没加载好把兜底卡落盘。
	seed()
	app.SetLanguage("zh-Hans")
	if !hasCard() {
		t.Fatal("first language application must not reset the card (startup path owns it)")
	}

	// 真的换了语言：卡重做 —— 手上那张旧语言的卡被撤下。
	seed()
	app.SetLanguage("en")
	if hasCard() {
		t.Fatal("a real language change must reset the card for a remake")
	}

	// 同一个语言再设一遍：卡照旧（刷新是零模型调用的缓存命中，不该重置）。
	seed()
	app.SetLanguage("en")
	if !hasCard() {
		t.Fatal("setting the same language must not reset the card")
	}
}

func TestBubaoProfileScheduleSentenceFollowsTheUILanguage(t *testing.T) {
	hour, minute := bubaoProfileScheduleClock()
	en := bubaoProfileScheduleSentence(nil, "en")
	if want := "Every morning"; !strings.HasPrefix(en, want) {
		t.Fatalf("en schedule sentence = %q, want prefix %q", en, want)
	}
	if !strings.Contains(en, "summarize the work I have handed over.") {
		t.Fatalf("en schedule sentence = %q", en)
	}
	// 时钟点跟前端常量是同一对数字：语言只换措辞，不换数字。
	if !strings.Contains(en, fmt.Sprintf("%d:%02d", hour, minute)) {
		t.Fatalf("en schedule sentence = %q, want clock %02d:%02d", en, hour, minute)
	}
	night := bubaoProfileScheduleSentence([]string{"晚上"}, "en")
	if !strings.HasPrefix(night, "Every evening") {
		t.Fatalf("en evening sentence = %q, want the evening slot", night)
	}
	if got := bubaoProfileScheduleSentence(nil, ""); !strings.HasPrefix(got, "每天早上") {
		t.Fatalf("zh-Hans sentence = %q, want today's prefix", got)
	}
}
