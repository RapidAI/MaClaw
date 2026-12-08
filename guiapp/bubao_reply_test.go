package guiapp

import (
	"strings"
	"testing"
)

// A reply that drops a fact is worse than the host's own wording, so the
// fact has to survive. A sentence that dropped one is asked for again —
// with the missing fact named — not thrown away whole.
func TestBubaoReplyGuardKeepsTheFacts(t *testing.T) {
	required := []string{"8:30", "brief.pdf"}
	good := "这项任务我排到 8:30 了，brief.pdf 也一起交给它当参考。"
	if got, missing := bubaoReplyClean(good, required); got != good || missing != "" {
		t.Fatalf("a reply that keeps every fact must survive: got %q, missing %q", got, missing)
	}
	for _, fact := range required {
		dropped := strings.Replace(good, fact, "", 1)
		got, problem := bubaoReplyClean(dropped, required)
		if got == "" || problem == "" {
			t.Fatalf("a reply that drops %q must be reported: got %q, problem %q", fact, got, problem)
		}
		if !strings.Contains(problem, fact) {
			t.Fatalf("the problem must name the missing fact: %q", problem)
		}
	}
}

func TestBubaoReplyGuardRejectsTheWrongVoice(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"retired term", "好，这个事项我安排好了。"},
		{"markdown fence", "```\n好，这个任务我安排好了。\n```"},
		{"markdown heading", "## 安排\n好，这个任务我安排好了。"},
		{"too long", "好，" + strings.Repeat("任务", 200)},
	}
	for _, tc := range cases {
		if got := sanitizeBubaoReply(tc.raw); got != "" {
			t.Fatalf("%s: the reply must be rejected: got %q", tc.name, got)
		}
	}
}

func TestBubaoReplyGuardKeepsTheTraditionalTerm(t *testing.T) {
	good := "好，這件事我交給一個任務去做。"
	if got := sanitizeBubaoReply(good); got != good {
		t.Fatalf("a traditional reply that keeps the term must survive: got %q", got)
	}
}

// The confirmation turn is the operator's to read. It never reaches a model.
func TestBubaoReplyRefusesTheConfirmationTurn(t *testing.T) {
	var app *App
	result := app.BubaoComposeReply(BubaoComposeReplyRequest{
		Goal:    "删除这项任务",
		Confirm: true,
	})
	if result.Reply != "" || result.Source != "" {
		t.Fatalf("a confirmation turn must not be composed: got %+v", result)
	}
	result = app.BubaoComposeReply(BubaoComposeReplyRequest{Goal: "安排周报"})
	if result.Reply != "" {
		t.Fatalf("a nil app must not answer: got %+v", result)
	}
}

func TestBubaoReplyFactSheetCarriesTheFacts(t *testing.T) {
	sheet := bubaoReplyFactSheet(BubaoComposeReplyRequest{
		Intent:   "schedule",
		TaskName: "整理周报",
		Schedule: "8:30",
		Files:    []string{"brief.pdf", "shot.png"},
		Resume:   []string{"「安排周报」现在是进行中"},
	}, "每天 8:30 整理周报")
	for _, want := range []string{
		"每天 8:30 整理周报",
		"整理周报",
		"8:30",
		"brief.pdf",
		"shot.png",
		"「安排周报」现在是进行中",
	} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("the fact sheet must carry %q: %s", want, sheet)
		}
	}
}

func TestBubaoReplySystemPromptKeepsTheProductTerm(t *testing.T) {
	prompt := bubaoReplySystemPrompt(BubaoComposeReplyRequest{
		Lang:     "zh-Hans",
		Required: []string{"「安排周报」现在是进行中"},
	})
	for _, want := range []string{"任务", "事项", "「安排周报」现在是进行中", "简体中文"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt must mention %q: %s", want, prompt)
		}
	}
	traditional := bubaoReplySystemPrompt(BubaoComposeReplyRequest{Lang: "zh-Hant"})
	if !strings.Contains(traditional, "繁體中文") || !strings.Contains(traditional, "任務") {
		t.Fatalf("the traditional prompt must ask for the traditional term: %s", traditional)
	}
}
