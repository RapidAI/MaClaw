package agentservice

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// The person answers a question the bot asked. The answer belongs to the
// run that asked: it is not a work order, and it never becomes a task of
// its own.
//
// 2026-12-12: on hub3 the bot asked the person to install the Android
// build tools, the person answered 「确认」, and that answer became a task
// named 「确认」 — six times over — while the work it answered waited for it.
func TestIntakeAnswerToAQuestionBelongsToThatRun(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "确认",
		Lang:    "zh-Hans",
		AskRun:  "run_a",
		Running: []BotIntakeRun{{RunID: "run_a", Task: "装 Android 编译组件并编出原生版"}},
	}, func(context.Context, string, string) (string, error) {
		return "", errors.New("provider is down")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "continue" {
		t.Fatalf("the answer became %+v, want the run it answers", got)
	}
	if got.RunID != "run_a" {
		t.Fatalf("the answer names the run %q", got.RunID)
	}
	if got.Instruction != "" {
		t.Fatalf("the answer carried a work order: %q", got.Instruction)
	}
	if got.Ack == "" {
		t.Fatalf("the answer was acknowledged with nothing: %+v", got)
	}
}

// The decision model may be down and the answer still reaches its run: the
// route is decided before the model is asked.
func TestIntakeAnswerToAQuestionNeedsNoModel(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	calls := 0
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "确认",
		Lang:    "zh-Hans",
		AskRun:  "run_a",
		Running: []BotIntakeRun{{RunID: "run_a", Task: "装 Android 编译组件并编出原生版"}},
	}, func(context.Context, string, string) (string, error) {
		calls++
		return `{"kind":"new","instruction":"确认","ack":"收到"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls > 1 {
		t.Fatalf("the answer asked the decision model %d times", calls)
	}
	if got.Kind != "continue" || got.RunID != "run_a" {
		t.Fatalf("the answer became %+v", got)
	}
}

// The run that asked is gone. The answer has nothing to continue, so it
// starts no task of its own: a bare 「确认」 is a chat line, not a job named
// 「确认」.
func TestIntakeAnswerToAFinishedRunIsNotAContinue(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "确认",
		Lang:    "zh-Hans",
		AskRun:  "run_gone",
		Running: []BotIntakeRun{{RunID: "run_a", Task: "装 Android 编译组件"}},
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"reply","run":0,"instruction":"","ack":"刚才那一项已经结束了，有其他事直接告诉我。","told":"刚才那一项已经结束了，有其他事直接告诉我。","pace":"reply"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind == "continue" {
		t.Fatalf("the answer to a finished run continued it: %+v", got)
	}
	if got.Kind == "new" {
		t.Fatalf("the answer to a finished run started a task: %+v", got)
	}
	if got.Instruction != "" {
		t.Fatalf("the answer kept an order: %q", got.Instruction)
	}
}
