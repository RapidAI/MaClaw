package codingagent

import (
	"strings"
	"testing"
)

func TestBuildAdvisorUserPromptCarriesTheQuestionAndTheFacts(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement:    "修复保存崩溃",
		Plan:           "验收标准：保存不再崩溃",
		Changes:        "- save.go +12 -3",
		Verification:   "- go test ./... → 成功",
		Question:       "请核对需求是否都满足了",
		PreviousAdvice: "上一轮建议先复现",
	})
	for _, want := range []string{
		"修复保存崩溃",
		"保存不再崩溃",
		"save.go",
		"go test",
		"上一轮建议先复现",
		"请核对需求是否都满足了",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("advisor payload dropped %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(prompt, "原始需求") || !strings.Contains(prompt, "主模型的问题") {
		t.Fatalf("advisor payload lost its section shape:\n%s", prompt)
	}
}

// The tool schema offers the main model a context parameter, and the
// prompt section promises the advisor will see it. A promised parameter
// that the host drops makes the advisor judge on less than the model asked
// for.
func TestBuildAdvisorUserPromptCarriesTheModelSuppliedContext(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Question: "请核对需求是否都满足了",
		Context:  "go test ./... 失败：undefined: foo",
	})
	if !strings.Contains(prompt, "## 主模型补充的事实") {
		t.Fatalf("the payload lost the model-supplied context section:\n%s", prompt)
	}
	if !strings.Contains(prompt, "undefined: foo") {
		t.Fatalf("the payload dropped the model-supplied context:\n%s", prompt)
	}
	plain := BuildAdvisorUserPrompt(AdvisorRequest{Question: "核对一下"})
	if strings.Contains(plain, "## 主模型补充的事实") {
		t.Fatalf("an empty context must not leave an empty section behind:\n%s", plain)
	}
}

// The whole payload is bounded, not just every section. A consultation that
// quotes a log must not turn into a context dump, and a section that does
// not fit is marked instead of being cut silently.
func TestBuildAdvisorUserPromptKeepsTheWholePayloadInsideItsBudget(t *testing.T) {
	huge := strings.Repeat("事实", 4000)
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement:    huge,
		Plan:           huge,
		Changes:        huge,
		Verification:   huge,
		Context:        huge,
		PreviousAdvice: huge,
		Question:       "请核对这一轮的方向是否站得住",
	})
	if runes := len([]rune(prompt)); runes > AdvisorMaxPayloadRunes {
		t.Fatalf("advisor payload = %d runes, want <= %d", runes, AdvisorMaxPayloadRunes)
	}
	if !strings.Contains(prompt, "请核对这一轮的方向是否站得住") {
		t.Fatalf("the question must survive the payload budget:\n%s", prompt)
	}
	if !strings.Contains(prompt, advisorPayloadDroppedMarker) {
		t.Fatalf("a section that did not fit must be marked:\n%s", prompt)
	}

	// The cut order is fixed: the least important sections go first. The
	// previous advice and the per-file change list are the first to go; the
	// question, the requirement and the model's own context survive.
	ordered := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement:    "修复保存崩溃",
		Context:        "崩溃发生在并发写同一个文件时",
		Plan:           strings.Repeat("计划", 1500),
		Changes:        strings.Repeat("改动", 1500),
		Verification:   strings.Repeat("验证", 1500),
		PreviousAdvice: strings.Repeat("旧建议", 1500),
		Question:       "这个方向站得住吗",
	})
	if runes := len([]rune(ordered)); runes > AdvisorMaxPayloadRunes {
		t.Fatalf("ordered payload = %d runes, want <= %d", runes, AdvisorMaxPayloadRunes)
	}
	if strings.Contains(ordered, "旧建议") {
		t.Fatalf("the previous advice must be the first thing to go:\n%s", ordered)
	}
	for _, want := range []string{"修复保存崩溃", "崩溃发生在并发写同一个文件时", "这个方向站得住吗"} {
		if !strings.Contains(ordered, want) {
			t.Fatalf("the budget cut %q, which must survive:\n%s", want, ordered)
		}
	}

	// An ordinary consultation must not be trimmed at all: the budget is a
	// bound for the pathological case, not a routine tax.
	ordinary := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement:  "修复保存崩溃",
		Plan:         "验收标准：保存不再崩溃",
		Changes:      "- save.go +12 -3",
		Verification: "- go test ./... → 成功",
		Context:      "崩溃发生在并发写同一个文件时",
		Question:     "这个方向站得住吗",
	})
	if strings.Contains(ordinary, advisorPayloadDroppedMarker) {
		t.Fatalf("an ordinary payload must not be trimmed:\n%s", ordinary)
	}
	if strings.Contains(ordinary, "崩溃发生在并发写同一个文件时") {
		// kept: the model-supplied context must survive an ordinary payload
	} else {
		t.Fatalf("an ordinary payload lost the model-supplied context:\n%s", ordinary)
	}
}

func TestBuildAdvisorUserPromptExplainsTheSameModelPair(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{Question: "核对一下", SameModel: true})
	if !strings.Contains(prompt, "互补价值较弱") {
		t.Fatalf("a same-model advisor must be told so:\n%s", prompt)
	}
	plain := BuildAdvisorUserPrompt(AdvisorRequest{Question: "核对一下"})
	if strings.Contains(plain, "互补价值较弱") {
		t.Fatalf("a distinct advisor must not carry the same-model warning:\n%s", plain)
	}
}

func TestTruncateAdvisorAdviceCapsTheLength(t *testing.T) {
	if got := TruncateAdvisorAdvice("  一切顺利。  "); got != "一切顺利。" {
		t.Fatalf("short advice = %q", got)
	}
	long := strings.TrimSpace(strings.Repeat("word ", 400))
	got := TruncateAdvisorAdvice(long)
	if fields := len(strings.Fields(got)); fields != AdvisorMaxWords {
		t.Fatalf("advice kept %d words, want %d", fields, AdvisorMaxWords)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("a capped advice must show the cut: %q", got)
	}
	chinese := strings.Repeat("建", 900)
	gotChinese := TruncateAdvisorAdvice(chinese)
	if runes := len([]rune(gotChinese)); runes != AdvisorMaxWords*2+1 {
		t.Fatalf("chinese advice kept %d runes", runes)
	}
	english := strings.TrimSpace(strings.Repeat("word ", 200))
	if gotEnglish := TruncateAdvisorAdvice(english); gotEnglish != english {
		t.Fatalf("an advice inside 300 words must stay unchanged: %q", gotEnglish)
	}
}

// A Chinese answer that contains whitespace (a space or a numbered list) is
// still bounded: counting only whitespace-delimited words treated it as a
// couple of words and kept the whole raw answer in the tool result and ledger.
func TestTruncateAdvisorAdviceCapsMixedChineseWithWhitespace(t *testing.T) {
	mixed := strings.Repeat("建", 500) + " " + strings.Repeat("议", 500)
	got := TruncateAdvisorAdvice(mixed)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("a capped mixed advice must show the cut: %q", got)
	}
	if runes := len([]rune(got)); runes > AdvisorMaxWords*2+1 {
		t.Fatalf("mixed chinese advice kept %d runes, want <= %d", runes, AdvisorMaxWords*2+1)
	}
	bullets := "1) 需求核对：" + strings.Repeat("已满足", 400) + "\n2) 风险：" + strings.Repeat("需要验证", 300)
	gotBullets := TruncateAdvisorAdvice(bullets)
	if !strings.HasSuffix(gotBullets, "…") || len([]rune(gotBullets)) > AdvisorMaxWords*2+1 {
		t.Fatalf("bulleted chinese advice kept %d runes, want capped", len([]rune(gotBullets)))
	}
	englishWithChinese := "check: " + strings.Repeat("验证", 400)
	gotMixed := TruncateAdvisorAdvice(englishWithChinese)
	if !strings.HasSuffix(gotMixed, "…") || advisorAdviceCost(gotMixed) > AdvisorMaxWords*2 {
		t.Fatalf("mixed-language advice kept %d units, want capped at %d", advisorAdviceCost(gotMixed), AdvisorMaxWords*2)
	}
}

// The host's own material is not the user's message. The advisor contract
// says only the user's message counts as the requirement, so the host
// context travels in its own, marked section and never inside the
// requirement.
func TestBuildAdvisorUserPromptCarriesTheHostContextInItsOwnSection(t *testing.T) {
	prompt := BuildAdvisorUserPrompt(AdvisorRequest{
		Requirement: "修复保存崩溃",
		HostContext: "## Declared write-set\nsave.go\n[系统续接] 按步骤执行目标：先补测试",
		Question:    "请核对需求是否都满足了",
	})
	requireAt := strings.Index(prompt, "## 原始需求")
	contextAt := strings.Index(prompt, "## 宿主上下文")
	if requireAt < 0 || contextAt < 0 || requireAt > contextAt {
		t.Fatalf("the payload must carry the requirement before the host context:\n%s", prompt)
	}
	if !strings.Contains(prompt[contextAt:], "Declared write-set") {
		t.Fatalf("the payload dropped the host context:\n%s", prompt)
	}
	if strings.Contains(prompt[requireAt:contextAt], "Declared write-set") {
		t.Fatalf("the host context must not be quoted as the user's requirement:\n%s", prompt)
	}
	plain := BuildAdvisorUserPrompt(AdvisorRequest{Question: "核对一下"})
	if strings.Contains(plain, "## 宿主上下文") {
		t.Fatalf("an empty host context must not leave an empty section behind:\n%s", plain)
	}
}

// The contract tells the advisor which material is the requirement and which
// is host context. Without that line the advisor cannot tell a host-authored
// delegation brief from the user's own request.
func TestAdvisorSystemPromptSeparatesTheRequirementFromTheHostContext(t *testing.T) {
	prompt := AdvisorSystemPrompt()
	for _, want := range []string{"原始需求", "宿主上下文", "不是用户逐字原话"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the advisor contract dropped %q:\n%s", want, prompt)
		}
	}
}

// The advisor contract mirrors the reference advisor: the four trigger
// moments, the three-section answer, the scope discipline (no invented
// process) and the rule that only the user's own messages are requirements.
func TestAdvisorContractMatchesTheReferenceTriggersAndPrinciples(t *testing.T) {
	section := AdvisorToolPromptSection()
	for _, want := range []string{"动手前", "卡住时", "准备换方向时", "认为完成时"} {
		if !strings.Contains(section, want) {
			t.Fatalf("the trigger list dropped %q:\n%s", want, section)
		}
	}
	prompt := AdvisorSystemPrompt()
	for _, want := range []string{
		"需求核对",
		"风险与验证方法",
		"对之前建议的跟进",
		"用户没有提过的流程",
		"标为可疑",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the advisor contract dropped %q:\n%s", want, prompt)
		}
	}
}

func TestAdvisorSystemPromptForbidsAuthorityClaims(t *testing.T) {
	prompt := AdvisorSystemPrompt()
	for _, want := range []string{"看不到文件", "不能运行命令", "没有授权能力"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the advisor contract dropped %q:\n%s", want, prompt)
		}
	}
	section := AdvisorToolPromptSection()
	if !strings.Contains(section, AdvisorToolName) {
		t.Fatal("the prompt section must name the tool the model calls")
	}
	if !strings.Contains(section, "不是授权") {
		t.Fatalf("the prompt section must say the advice is not authorization:\n%s", section)
	}
}

// The reference advisor announces the consultation before making it: the
// main model says in one line what it wants checked and why it asks now, and
// that sentence stays in the conversation. The prompt must ask for it, or the
// user only sees a tool call and cannot tell that the second opinion was the
// main model's own decision.
func TestAdvisorPromptSectionAsksForTheOneLineAnnouncement(t *testing.T) {
	section := AdvisorToolPromptSection()
	for _, want := range []string{"用一句话", "为什么现在问", "留在对话里"} {
		if !strings.Contains(section, want) {
			t.Fatalf("the prompt section dropped %q:\n%s", want, section)
		}
	}
}
