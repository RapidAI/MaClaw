package agentservice

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A question about work that is already running asks for no new work, so
// it is answered with the state of that work and never starts a run.
//
// 2026-12-12: on hub3 the intake decision timed out for every message
// (srv 8s + late 5s, both exhausted), so the question came back as a new
// task with the person's own words as the order. Their question about the
// job they were waiting for started a second job.
func TestIntakeStatusQuestionNeverBecomesATask(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"已经改完了？", "好了吗", "进度怎么样了", "还在跑吗"} {
		var calls atomic.Int32
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
			BotID:   "bot_p",
			Content: content,
			Lang:    "zh-Hans",
			Running: []BotIntakeRun{{RunID: "run_a", Task: "把 Linux 桌面这轮修改做完"}},
		}, func(context.Context, string, string) (string, error) {
			calls.Add(1)
			return "", errors.New("provider is down")
		})
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if got.Kind != "status" {
			t.Fatalf("the status question %q became %+v", content, got)
		}
		if got.Pace != "status" {
			t.Fatalf("the status question %q carried the pace %q", content, got.Pace)
		}
		if got.Instruction != content {
			t.Fatalf("the status question %q lost its words: %q", content, got.Instruction)
		}
	}
}

// The status question is settled before the decision model is asked: the
// check is local and exact, so it costs nothing and cannot time out.
func TestIntakeStatusQuestionIsDecidedWithoutTheModel(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "已经改完了？",
		Lang:    "zh-Hans",
		Running: []BotIntakeRun{{RunID: "run_a", Task: "把 Linux 桌面这轮修改做完"}},
	}, func(context.Context, string, string) (string, error) {
		calls.Add(1)
		return `{"kind":"new","instruction":"已经改完了？","ack":"好的"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatalf("the status question asked the decision model %d times", calls.Load())
	}
	if got.Kind != "status" {
		t.Fatalf("the status question became %+v", got)
	}
}

// A question that carries work is work: it must still reach the decision
// model, because only the model can tell a question from an order that
// happens to end in a question mark.
func TestIntakeKeepsAWorkOrderThatLooksLikeAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	var calls atomic.Int32
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "顺便把进度条做了",
		Lang:    "zh-Hans",
	}, func(context.Context, string, string) (string, error) {
		calls.Add(1)
		return `{"kind":"new","instruction":"顺便把进度条做了","ack":"好。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("the work order asked the decision model %d times", calls.Load())
	}
	if got.Kind != "new" {
		t.Fatalf("the work order became %+v", got)
	}
	if strings.TrimSpace(got.Ack) == "" {
		t.Fatalf("the work order was answered with nothing: %+v", got)
	}
}
