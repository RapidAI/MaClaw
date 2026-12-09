package guiapp

import (
	"strings"
	"testing"
)

// 布宝的话不能是模板。2026-12-08 的截图里，同一件事说了两遍，句句一样：
// 「任务已经在您本机建好，会把北京的天气情况整理成一份PDF，我这边盯着它
// 跑完。」提示词不许再教出模板，守门不许让模板上屏。

// The prompt must not hand the model a sentence to copy. The old rule line
// ("任务会做什么，你这边会盯着") was exactly the sentence the model came
// back with.
func TestBubaoReplyPromptDoesNotTeachTheTemplate(t *testing.T) {
	prompt := bubaoReplySystemPrompt(BubaoComposeReplyRequest{Lang: "zh-Hans"})
	for _, banned := range []string{"任务会做什么", "你这边会盯着", "具体的事交给任务去做"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("the prompt must not hand the model a template: %q in %s", banned, prompt)
		}
	}
	for _, want := range []string{"已经安排好了", "别拿「这件事」", "不要用「您」", "用户交待的事"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt must mention %q: %s", want, prompt)
		}
	}
}

// The fact sheet is a note, not a form: it says what the operator asked for,
// so the model can talk about that instead of about "this thing".
func TestBubaoReplyFactSheetNamesTheWork(t *testing.T) {
	sheet := bubaoReplyFactSheet(BubaoComposeReplyRequest{
		Intent:   "create_task",
		TaskName: "北京天气，生成pdf",
	}, "北京天气，生成pdf")
	for _, want := range []string{"用户交待的事：", "这件事的名字：", "北京天气，生成pdf"} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("the fact sheet must carry %q: %s", want, sheet)
		}
	}
	for _, unwanted := range []string{"用户要做的事：", "任务名："} {
		if strings.Contains(sheet, unwanted) {
			t.Fatalf("the fact sheet must read like a note, not a form: %q in %s", unwanted, sheet)
		}
	}
}

func TestBubaoReplyProblemCatchesTheCannedSentences(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"stock opening", "已经安排好了，任务会每10分钟向你汇报一次状态。", "像模板，换一种完全不同的说法"},
		{"stock tail", "北京天气我让任务去查了，我这边会盯着它的执行情况。", "像模板，换一种完全不同的说法"},
		{"formal address", "任务已经在您本机建好了。", "称呼用了「您」，用「你」"},
	}
	for _, tc := range cases {
		if got := bubaoReplyProblem(tc.text, "zh-Hans", nil); got != tc.want {
			t.Fatalf("%s: problem = %q, want %q", tc.name, got, tc.want)
		}
	}
	plain := "北京的天气我让任务去查了，顺手出一份 PDF，跑完贴给你看。"
	if got := bubaoReplyProblem(plain, "zh-Hans", nil); got != "" {
		t.Fatalf("a plain sentence must pass: %q", got)
	}
}

// The product term is a voice rule, not a fact: a sentence that forgot the
// word can be asked for again instead of being thrown away.
func TestBubaoReplyProblemAsksForTheProductTerm(t *testing.T) {
	if got := bubaoReplyProblem("好，我记下了，等会儿就办。", "zh-Hans", nil); got != "没提到「任务」，把「任务」写进去" {
		t.Fatalf("a reply without the term must be reported: %q", got)
	}
	if got := bubaoReplyProblem("好，我記下了，等會兒就辦。", "zh-Hant", nil); got != "没提到「任務」，把「任務」写进去" {
		t.Fatalf("the traditional reply must be reported in its own term: %q", got)
	}
	if got := bubaoReplyProblem("这个任务我记下了，等会儿就办。", "zh-Hans", nil); got != "" {
		t.Fatalf("a reply with the term must pass: %q", got)
	}
	// English does not owe the Chinese word.
	if got := bubaoReplyProblem("Noted, I will get on it.", "en", nil); got != "" {
		t.Fatalf("the English locale must pass: %q", got)
	}
}

// 2026-12-10 的截图事故：模型改写后的一句还是模板 ——
// 「成都天气这个任务我这就去查，把眼下的气温和下雨情况摸清楚，查完直接回给你。」
// 它过了 12-08 的每一道守门：不在罐头短语表里、点了名、用的是「你」、
// 也不是刚说过的那句。毛病不在词，在句式：布宝把自己写成「要去干活的人」，
// 收尾是一句许诺，而不是结果会落在哪儿。
func TestBubaoReplyProblemCatchesThePromiseShape(t *testing.T) {
	const promise = "像在许诺将来再回报，换成说结果会落在哪儿"
	cases := []struct {
		name string
		text string
	}{
		{"the marked sentence", "成都天气这个任务我这就去查，把眼下的气温和下雨情况摸清楚，查完直接回给你。"},
		{"the sentence before it", "这就建个任务去查北京天气，结果一出来我就给您汇报。"},
		{"the same shape with 你", "这就建个任务去查北京天气，结果一出来我就跟你汇报。"},
		{"a promise split in two clauses", "等这个任务跑完，结果我告诉你。"},
	}
	for _, tc := range cases {
		if got := bubaoReplyProblem(tc.text, "zh-Hans", nil); got != promise {
			t.Fatalf("%s: problem = %q, want %q", tc.name, got, promise)
		}
	}
}

// 回报动作不止「告诉你」这一种说法：同步、回话、喊你、通知、跟你讲、回你
// —— 都是同一个骨架。漏一种说法就漏一句模板。
func TestBubaoReplyProblemCatchesEveryReportBackVerb(t *testing.T) {
	const promise = "像在许诺将来再回报，换成说结果会落在哪儿"
	for _, text := range []string{
		"这个任务跑完我跟你同步一声。",
		"这个任务跑完了给你回话。",
		"这个任务搞完了喊你一声。",
		"这个任务有结果了我通知你。",
		"这个任务好了我跟你讲。",
		"这个任务稍后回你。",
		"这个任务完成后我讲给你听。",
	} {
		if got := bubaoReplyProblem(text, "zh-Hans", nil); got != promise {
			t.Fatalf("a promise in another wording must be reported: %q -> %q", text, got)
		}
	}
}

// 已经发生过的事不是将来时：「这个任务已经跑完了，结果我发给你」说的是过去，
// 不是许诺将来再回报。
func TestBubaoReplyProblemLetsAPastFactThrough(t *testing.T) {
	for _, text := range []string{
		"这个任务已经跑完了，结果我发给你。",
		"任务已经建好了，每十分钟给你汇报一次状态。",
	} {
		if got := bubaoReplyProblem(text, "zh-Hans", nil); got != "" {
			t.Fatalf("a fact that already happened must pass: %q -> %q", text, got)
		}
	}
}

// 有落点的话不算许诺：说清结果会出现在哪儿，是回话，不是空话。
func TestBubaoReplyProblemLetsALandingThrough(t *testing.T) {
	for _, text := range []string{
		"北京的天气我让任务去查了，跑完把温度和降水贴在这儿给你看。",
		"北京天气我让任务去查了，查完告诉你结果放在哪儿。",
		"北京天气我让任务去查了，文件放在桌面，查完告诉你。",
	} {
		if got := bubaoReplyProblem(text, "zh-Hans", nil); got != "" {
			t.Fatalf("a sentence that names where the result lands must pass: %q -> %q", text, got)
		}
	}
	// 去掉落点，同一句就退回了许诺 —— 落点是这句话唯一的分界。
	if got := bubaoReplyProblem("北京天气我让任务去查了，查完告诉你。", "zh-Hans", nil); got == "" {
		t.Fatalf("without a landing the same sentence is a promise")
	}
}

// 用户自己写的话里带了许诺，事实优先于口气：任务名里就写着「查完告诉你」，
// 那三个字是用户自己的，守门不能逼着模型改写它 —— 否则这一轮永远过不去。
func TestBubaoReplyProblemLetsTheFactCarryThePromise(t *testing.T) {
	text := "任务已经在跑了，查完告诉你。"
	// 事实里没有这句许诺：它就是许诺。
	if got := bubaoReplyProblem(text, "zh-Hans", []string{"北京天气"}); got == "" {
		t.Fatalf("a promise outside the fact must be reported: %q", text)
	}
	// 事实里带着这句许诺：用户自己的字，放行。
	if got := bubaoReplyProblem(text, "zh-Hans", []string{"查完告诉你"}); got != "" {
		t.Fatalf("a fact the operator wrote must be allowed: %q", got)
	}
}

// 「这个任务每天会向你汇报一次用量」也是同一张表：12-08 那句「每10分钟向
// 你汇报一次状态」就是它。守门不把它拦死，只是让模型换一句。
func TestBubaoReplyProblemNudgesTheHabitualReportToo(t *testing.T) {
	if got := bubaoReplyProblem("这个任务每天会向你汇报一次用量。", "zh-Hans", nil); got == "" {
		t.Fatalf("a habitual report line must be reported")
	}
}

// 提示词不能教出许诺句式：它得说清结果落在哪儿，并点名禁用许诺的说法。
func TestBubaoReplyPromptBansThePromiseShape(t *testing.T) {
	prompt := bubaoReplySystemPrompt(BubaoComposeReplyRequest{Lang: "zh-Hans"})
	for _, want := range []string{"查完我告诉你", "落在哪儿"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt must mention %q: %s", want, prompt)
		}
	}
}

// The same sentence twice is a template, however well it is written.
func TestBubaoReplyProblemRemembersTheLastSentence(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	bubaoReplyRemember("北京的天气我让任务去查了，跑完贴给你看。")
	if got := bubaoReplyProblem("北京的天气我让任务去查了，跑完贴给你看。", "zh-Hans", nil); got != "和刚说过的话一模一样，换一种完全不同的说法" {
		t.Fatalf("the same sentence twice must be caught: %q", got)
	}
	// Only the punctuation differs: same sentence.
	if got := bubaoReplyProblem("北京的天气我让任务去查了，跑完贴给你看", "zh-Hans", nil); got != "和刚说过的话一模一样，换一种完全不同的说法" {
		t.Fatalf("a punctuation-only difference is the same sentence: %q", got)
	}
	if got := bubaoReplyProblem("北京天气那事我让任务去查了，明天给你看。", "zh-Hans", nil); got != "" {
		t.Fatalf("a different sentence must pass: %q", got)
	}
}

// A fact the operator wrote carries the operator's own wording, 「您」 included.
// The fact wins over the voice rule.
func TestBubaoReplyProblemLetsTheFactCarryTheFormalAddress(t *testing.T) {
	required := []string{"您要的那份周报"}
	text := "任务已经在您本机建好了，您要的那份周报也在做。"
	if got := bubaoReplyProblem(text, "zh-Hans", required); got == "称呼用了「您」，用「你」" {
		t.Fatalf("a required fact that carries 您 must be allowed: %q", got)
	}
}

// The operator named the task 「已安排的周报」: the phrase is in the fact, so
// the reply has to carry it and the canned-tail rule must step aside.
func TestBubaoReplyProblemLetsTheFactCarryACannedPhrase(t *testing.T) {
	required := []string{"已安排的周报"}
	text := "任务已经建好了，已安排的周报在做了。"
	if got := bubaoReplyProblem(text, "zh-Hans", required); got != "" {
		t.Fatalf("a required fact that carries a canned phrase must be allowed: %q", got)
	}
}

func TestBubaoReplyNudgeNamesTheProblem(t *testing.T) {
	nudge := bubaoReplyNudge("像模板，换一种完全不同的说法")
	for _, want := range []string{"像模板", "换一种完全不同的说法"} {
		if !strings.Contains(nudge, want) {
			t.Fatalf("the nudge must mention %q: %s", want, nudge)
		}
	}
}

// A template is not a reply: the model gets asked again, and the second
// sentence goes on screen.
func TestBubaoReplyComposeAsksAgainForATemplate(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	req := BubaoComposeReplyRequest{Intent: "create_task", Lang: "zh-Hans", Goal: "北京天气，生成pdf"}
	var nudges []string
	ask := func(nudge string) (string, error) {
		nudges = append(nudges, nudge)
		if nudge == "" {
			return "已经安排好了，任务会在本机跑完。", nil
		}
		return "北京的天气我让任务去查了，跑完贴给你看。", nil
	}
	reply, ok := bubaoReplyCompose(ask, req)
	if !ok {
		t.Fatalf("a good second sentence must be kept")
	}
	if reply != "北京的天气我让任务去查了，跑完贴给你看。" {
		t.Fatalf("reply = %q", reply)
	}
	if len(nudges) != 2 || nudges[1] == "" {
		t.Fatalf("the model must be asked again with a nudge: %v", nudges)
	}
}

// A sentence that forgot the word 任务 is asked for again: the whole
// sentence must not be thrown away for one missing word.
func TestBubaoReplyComposeAsksAgainForTheProductTerm(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	req := BubaoComposeReplyRequest{Intent: "create_task", Lang: "zh-Hans", Goal: "北京天气，生成pdf"}
	calls := 0
	ask := func(nudge string) (string, error) {
		calls++
		if nudge == "" {
			return "我这就去拉北京最新的天气，整成一份 PDF，做完告诉你文件放在哪儿。", nil
		}
		return "北京天气我让任务去查了，跑完把 PDF 贴给你。", nil
	}
	reply, ok := bubaoReplyCompose(ask, req)
	if !ok {
		t.Fatalf("the second sentence must be kept")
	}
	if reply != "北京天气我让任务去查了，跑完把 PDF 贴给你。" {
		t.Fatalf("reply = %q", reply)
	}
	if calls != 2 {
		t.Fatalf("the model must be asked again, got %d calls", calls)
	}
}

// The cadence came back paraphrased (每10分钟 → 每隔10分钟): the sentence is
// fine, the fact is not — so it is asked for again, and the retry says which
// fact to carry.
func TestBubaoReplyComposeAsksAgainForTheMissingFact(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	req := BubaoComposeReplyRequest{
		Intent:   "schedule",
		Lang:     "zh-Hans",
		Goal:     "每10分钟汇报一下任务状态。",
		Required: []string{"每10分钟"},
	}
	var nudges []string
	ask := func(nudge string) (string, error) {
		nudges = append(nudges, nudge)
		if nudge == "" {
			return "我这就建个定时任务，每隔10分钟把任务状态报给你。", nil
		}
		return "我这就建个定时任务，每10分钟把任务状态报给你。", nil
	}
	reply, ok := bubaoReplyCompose(ask, req)
	if !ok {
		t.Fatalf("the second sentence must be kept")
	}
	if !strings.Contains(reply, "每10分钟") {
		t.Fatalf("the fact must survive: %q", reply)
	}
	if len(nudges) != 2 || !strings.Contains(nudges[1], "每10分钟") {
		t.Fatalf("the nudge must name the missing fact: %v", nudges)
	}
}

// Two templates in a row: this turn keeps the host's own wording.
func TestBubaoReplyComposeGivesUpOnTwoTemplates(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	req := BubaoComposeReplyRequest{Intent: "create_task", Lang: "zh-Hans", Goal: "北京天气，生成pdf"}
	calls := 0
	ask := func(nudge string) (string, error) {
		calls++
		return "已经安排好了，任务会每10分钟向你汇报一次状态，我这边会盯着它的执行情况。", nil
	}
	if _, ok := bubaoReplyCompose(ask, req); ok {
		t.Fatalf("two templates must not go on screen")
	}
	if calls != 2 {
		t.Fatalf("the model must get exactly two chances, got %d", calls)
	}
}

// A good sentence costs one call.
func TestBubaoReplyComposeKeepsAGoodSentence(t *testing.T) {
	bubaoReplyMemory.lines = nil
	defer func() { bubaoReplyMemory.lines = nil }()

	req := BubaoComposeReplyRequest{Intent: "create_task", Lang: "zh-Hans", Goal: "北京天气，生成pdf"}
	calls := 0
	ask := func(nudge string) (string, error) {
		calls++
		return "北京的天气我让任务去查了，跑完贴给你看。", nil
	}
	reply, ok := bubaoReplyCompose(ask, req)
	if !ok || reply == "" {
		t.Fatalf("a good sentence must go on screen: %q %v", reply, ok)
	}
	if calls != 1 {
		t.Fatalf("a good sentence must not cost a second call, got %d", calls)
	}
}
