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
