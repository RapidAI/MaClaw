package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// The first sentence after 继续 is the only proof the person has that the
// bot knows what it is continuing. The decision prompt is where that is
// asked for, and the facts it needs are already in the prompt it gets.
func TestIntakePromptAsksForTheWorkBeingContinued(t *testing.T) {
	system := botIntakeSystemFor(false)
	for _, want := range []string{
		"When kind is continue",
		"the ack must name that work",
		"the running task or the open commitment you matched",
		"Do not point at a position in a list",
		"do not summarize the request back",
		"Do not promise a later report",
		"say it in that persona's voice",
		// Several jobs running and the words do not say which one: the
		// model asks instead of picking, and 继续 never starts a job.
		"the ack asks which one they mean",
		"A bare 继续 with nothing running is kind reply",
		"Neither one is kind new",
	} {
		if !strings.Contains(system, want) {
			t.Fatalf("the intake prompt lacks %q:\n%s", want, system)
		}
	}
}

// A bare 继续 carries no order of its own. The running task and the earlier
// words are the only facts the model can name the work from, so they have
// to reach it.
func TestIntakeContinuePromptCarriesTheWorkToName(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "继续",
		Lang:    "zh-Hans",
		Earlier: []string{"用户: 把黄仁勋的演讲稿整理成带照片的简历", "助手: 我去整理。"},
		Running: []BotIntakeRun{{RunID: "run_a", Task: "整理黄仁勋的演讲稿，做成带照片的简历"}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, user string) (string, error) {
		for _, want := range []string{
			"整理黄仁勋的演讲稿，做成带照片的简历",
			"用户: 把黄仁勋的演讲稿整理成带照片的简历",
			"new message:\n继续",
		} {
			if !strings.Contains(user, want) {
				t.Fatalf("the prompt lacks %q:\n%s", want, user)
			}
		}
		return `{"kind":"continue","run":1,"ack":"简历还在整理，我把剩下的照片补上。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "continue" || got.RunID != "run_a" {
		t.Fatalf("continue = %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("a continue carried a work order: %q", got.Instruction)
	}
	if !strings.Contains(got.Ack, "简历") {
		t.Fatalf("the ack did not name the work: %q", got.Ack)
	}
}

// Several jobs are running and the words do not say which one. The model
// asks instead of picking one, and no job is started from a bare 继续.
func TestIntakeAsksWhichJobToContinue(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "继续",
		Lang:    "zh-Hans",
		Earlier: []string{"用户: 帮我把上周的订单报表整理一下"},
		Running: []BotIntakeRun{
			{RunID: "run_a", Task: "整理上周订单报表"},
			{RunID: "run_b", Task: "给供应商写催货邮件"},
		},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, user string) (string, error) {
		if !strings.Contains(user, "1. 整理上周订单报表") || !strings.Contains(user, "2. 给供应商写催货邮件") {
			t.Fatalf("the prompt lost the running jobs:\n%s", user)
		}
		return `{"kind":"ask","run":0,"commitment":"","instruction":"","ack":"订单报表和催货邮件都在跑，续哪件？","pace":"ask","phase":"execute"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "ask" || got.RunID != "" || got.CommitmentID != "" {
		t.Fatalf("ask = %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the question carried a work order: %q", got.Instruction)
	}
	if !strings.Contains(got.Ack, "续哪件") {
		t.Fatalf("the question was lost: %q", got.Ack)
	}
}
