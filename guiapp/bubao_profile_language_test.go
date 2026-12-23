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
	if en[2].Class != bubaoProfileClassFinish || en[2].Title != "Wrap up a current task into a clear next-step plan" {
		t.Fatalf("en finish template = %+v", en[2])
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
		if hans[2].Title != "把当前手头的工作梳理出下一步行动清单" {
			t.Fatalf("zh-Hans(%q) finish title = %q", lang, hans[2].Title)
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
	profile := bubaoProfileBuild(testProfileProjects(), "")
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
	profile := bubaoProfileBuild(testProfileProjects(), "")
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
	profile := bubaoProfileBuild(testProfileProjects(), "")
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

// 画像正文跟着界面语言走（v10；2026-12-17 的截图事故）：v9 之后的英文卡上
// 还摆着中文的类型标签、习惯行与倾向句。这里钉住三件事 ——
//   - en：类型标签 / 习惯 / 倾向 / 事实表全是英文（专名除外）；
//   - zh-Hans（含空 lang）：逐字维持今天的句子；
//   - 画像把自己的语言记在 Lang 上，重算（事实表重写）与接地比对认它。
func TestBubaoProfileCopyFollowsTheUILanguage(t *testing.T) {
	// 截图的那一幕：机器上只有一件手动发起的小活（manual_task 簿记标签），
	// 已经交出过一件产出 —— 那一类的倾向句是「做出能看的结果」。
	projects := []BubaoProfileProject{
		{Name: "Query weather info", Path: "D:/work/weather", Kind: "manual_task",
			LastActivity: "2026-12-17T09:00:00Z", EntryCount: 1, HasOutput: true},
	}
	en := bubaoProfileBuild(projects, "en")
	if en.Lang != "en" {
		t.Fatalf("profile lang = %q, want en", en.Lang)
	}
	if len(en.Habits) != 1 {
		t.Fatalf("en habits = %v, want the single-project line only", en.Habits)
	}
	if en.Habits[0] != "This machine has just one project, \"Query weather info\" — your work all sits here" {
		t.Fatalf("en single-project habit = %q", en.Habits[0])
	}
	if en.Tendency != "Your work is concentrated in one project — the useful next step is to turn it into a result you can actually look at." {
		t.Fatalf("en tendency = %q", en.Tendency)
	}
	if hasCJKExcept(strings.Join(en.Habits, "\n")+en.Tendency+strings.Join(en.Facts, "\n")+en.Focus, "Query weather info") {
		t.Fatalf("en profile copy still carries Chinese:\n%s\n%s\n%s", en.Focus, strings.Join(en.Habits, "\n"), strings.Join(en.Facts, "\n"))
	}
	// 类型标签：簿记人话跟语言走 —— 摘要那句「mostly …」说的是它。
	if en.Focus != "small tasks you started by hand" {
		t.Fatalf("en focus = %q, want the manual-task label", en.Focus)
	}
	// 事实表：英文事实里写的是英文标签，模型的 why 才接得回来。
	facts := strings.Join(en.Facts, "\n")
	for _, want := range []string{"project \"Query weather info\"", "type small tasks you started by hand", "the user's work habits:"} {
		if !strings.Contains(facts, want) {
			t.Fatalf("en facts missing %q:\n%s", want, facts)
		}
	}

	// zh-Hans 与空 lang 逐字维持今天的句子。
	for _, lang := range []string{"", "zh-Hans"} {
		hans := bubaoProfileBuild(projects, lang)
		if hans.Lang != "zh-Hans" {
			t.Fatalf("profile lang = %q, want zh-Hans", hans.Lang)
		}
		if hans.Focus != "自己手动发起的小活儿" {
			t.Fatalf("zh-Hans(%q) focus = %q, want today's label verbatim", lang, hans.Focus)
		}
		if got := hans.Habits[0]; got != "这台机器上只有「Query weather info」一个项目，你的活儿都压在这儿" {
			t.Fatalf("zh-Hans(%q) habit = %q, want today's wording verbatim", lang, got)
		}
		if hans.Tendency != "你的活儿集中在一个项目上 —— 眼下适合把它做出一个能看的结果。" {
			t.Fatalf("zh-Hans(%q) tendency = %q, want today's wording verbatim", lang, hans.Tendency)
		}
	}
	// zh-Hant 是繁体。
	hant := bubaoProfileBuild(projects, "zh-Hant")
	if hant.Habits[0] != "這台機器上只有「Query weather info」一個專案，你的活兒都壓在這裡" {
		t.Fatalf("zh-Hant habit = %q", hant.Habits[0])
	}
}

// 截断时拿掉的「整机只有这一个」是假话，跟语言无关：三种语言的习惯行
// 都得认得出来拿掉（英文卡不能因为过滤器只认中文就把假话留下）。
func TestBubaoProfileDropMachineTotalHabitMatchesEveryLanguage(t *testing.T) {
	habits := []string{
		"This machine has just one project, \"X\" — your work all sits here",
		"这台机器上只有「X」一个项目，你的活儿都压在这儿",
		"這台機器上只有「X」一個專案，你的活兒都壓在這裡",
		"Your output is all documents (pdf)",
	}
	got := bubaoProfileDropMachineTotalHabit(habits)
	if len(got) != 1 || got[0] != "Your output is all documents (pdf)" {
		t.Fatalf("machine-total habits survived the drop: %v", got)
	}
}

// 接地比对跟卡上的语言走：英文卡的 why 点名英文类名 / 母题要接得上，
// 且英文大小写变化（句首大写）不挡路。
func TestBubaoProfileWhyGroundedReadsTheCardLanguage(t *testing.T) {
	projects := []BubaoProfileProject{
		{Name: "Query weather info", Path: "D:/work/weather", Kind: "manual_task",
			LastActivity: "2026-12-17T09:00:00Z", EntryCount: 1, HasOutput: true},
	}
	profile := bubaoProfileBuild(projects, "en")
	project := profile.Projects[0]

	// 类名接地：模型把「small tasks you started by hand」转述成句首大写。
	why := "Small tasks you started by hand rarely produce a visible result yet"
	if !bubaoProfileWhyGrounded(why, project, profile) {
		t.Fatalf("why %q must ground via the en work-type label", why)
	}
	// 母题接地：母题先出现在画像自己的话里（tendency 的「one project」）。
	whyMotif := "Everything sits in one project, so a result there is the fastest win"
	if !bubaoProfileWhyGrounded(whyMotif, project, profile) {
		t.Fatalf("why %q must ground via the en motif", whyMotif)
	}
	// 中文 why 对英文画像：母题两头凑不齐，不算接地（语言不串）。
	if bubaoProfileWhyGrounded("这是一个项目，该做出结果", project, profile) {
		t.Fatal("a zh why must not ground against an en profile via motifs")
	}
	// 别的项目点名仍被拒：语言换了，这道守门不变。
	other := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "Query weather info", Path: "D:/work/weather", Kind: "manual_task"},
		{Name: "Report tool", Path: "D:/work/report", Kind: "manual_task"},
	}, "en")
	if bubaoProfileWhyGrounded("Report tool deserves this more", other.Projects[0], other) {
		t.Fatal("a why naming another project must stay ungrounded")
	}
}

// 簿记人话的「是不是机器话」判定认全部语言的写法：沉淀过滤不能因为
// 界面语言换了就把宿主写的标签当成用户自己的话。
func TestBubaoProfileInternalWorkLabelsAreRecognizedInEveryLanguage(t *testing.T) {
	labels := []string{
		"自己手动发起的小活儿", "自己手動發起的小活兒", "small tasks you started by hand",
		"写代码的活儿", "寫代碼的活兒", "coding work", "remote coding work",
	}
	for _, label := range labels {
		if !bubaoProfileIsInternalWorkLabel(label) {
			t.Fatalf("%q must be recognized as an internal work label", label)
		}
	}
	if bubaoProfileIsInternalWorkLabel("go") || bubaoProfileIsInternalWorkLabel("用户自己写的标签") {
		t.Fatal("a user-written tag must not read as an internal work label")
	}
	// 类型标签按语言解析：en 卡的 focus 是英文标签（摘要「mostly …」那句）。
	types := bubaoProfileWorkTypes([]BubaoProfileProject{
		{Name: "X", Path: "D:/x", Kind: "coding_dev"},
	}, "en")
	if types[0].label != "coding work" || types[0].key != "coding" {
		t.Fatalf("en coding type = %+v", types[0])
	}
	hant := bubaoProfileWorkTypes([]BubaoProfileProject{{Name: "X", Path: "D:/x", Kind: "coding_dev"}}, "zh-Hant")
	if hant[0].label != "寫代碼的活兒" {
		t.Fatalf("zh-Hant coding type = %+v", hant[0])
	}
	// 工作流名跟语言走。
	wf := bubaoProfileWorkflowTypeLabel(BubaoProfileProject{Kind: "paper_writing"}, "en")
	if wf != "paper writing work" {
		t.Fatalf("en workflow label = %q", wf)
	}
}

// 人层合卡跟界面语言走：机层那句按当前语言的开头认，人层那句按当前语言
// 写（沉淀值本身是数据键，恒为中文 —— 语言不进数据）。
func TestBubaoProfileHumanCardHabitsFollowTheUILanguage(t *testing.T) {
	machine := []string{
		"You keep repeating the same kind of work: coding work (in 2 projects)",
		"Only 1 of the 2 projects you opened produced anything",
		"Your output is all documents (docx)",
	}
	facts := bubaoProfileHumanFacts{
		WorkPatterns: []string{"反复做的同类活适合交出去"},
		Delivery:     []string{"产出清一色是文档"},
	}
	got := bubaoProfileHumanCardHabits(facts, machine, "en")
	if !profileHumanCardHas(got, "The same kind of work keeps repeating — that part is worth handing off") {
		t.Fatalf("en human work line missing: %v", got)
	}
	if !profileHumanCardHas(got, "Your output is all documents") {
		t.Fatalf("en human shape line missing: %v", got)
	}
	if profileHumanCardHas(got, "Your output is all documents (docx)") {
		t.Fatalf("en machine shape line survived: %v", got)
	}
	// 机层其余的行不动。
	if !profileHumanCardHas(got, "Only 1 of the 2 projects you opened produced anything") {
		t.Fatalf("unrelated machine line was touched: %v", got)
	}
	// zh-Hans（空 lang）逐字维持今天的句子。
	zhMachine := []string{
		"你反复在做同一类活：写代码的活儿",
		"你的产出清一色是文档（docx）",
	}
	zhFacts := bubaoProfileHumanFacts{
		WorkPatterns: []string{"反复做的同类活适合交出去"},
		Delivery:     []string{"产出清一色是文档"},
	}
	zhGot := bubaoProfileHumanCardHabits(zhFacts, zhMachine, "")
	if !profileHumanCardHas(zhGot, "反复做的同类活适合交出去") || !profileHumanCardHas(zhGot, "你的产出清一色是文档") {
		t.Fatalf("zh-Hans human card = %v, want today's wording verbatim", zhGot)
	}
}

// 排期倾向句跟界面语言走（倾向也是母题的来处，语言必须与卡一致）。
func TestBubaoProfileScheduleTendencyFollowsTheUILanguage(t *testing.T) {
	repeat := bubaoProfileRepeat{Label: "weekly report", SameName: true, Count: 3}
	en := bubaoProfileScheduleTendency(repeat, "en")
	if !strings.Contains(en, "repeated by hand (3 manual runs)") {
		t.Fatalf("en schedule tendency = %q", en)
	}
	if hasCJK(en) {
		t.Fatalf("en schedule tendency carries Chinese: %q", en)
	}
	hans := bubaoProfileScheduleTendency(repeat, "")
	if !strings.HasPrefix(hans, "有的活你在原样重复（同一件事手动做了 3 次）") {
		t.Fatalf("zh-Hans schedule tendency = %q, want today's wording verbatim", hans)
	}
	shared := bubaoProfileRepeat{Label: "coding work", SameName: false}
	if got := bubaoProfileScheduleTendency(shared, "en"); !strings.Contains(got, "You repeat the same kind of work (coding work)") {
		t.Fatalf("en shared tendency = %q", got)
	}
}
