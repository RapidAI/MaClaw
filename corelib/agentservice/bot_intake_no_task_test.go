package agentservice

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A message whose decision never arrived is settled locally.
//
// This is the shape of the bug on hub3 (2026-12-12): the decision model
// missed twice for every message (8s + 5s), and every message fell back
// to the same line. The task list filled with 「确认」, 「继续」 and
// questions about the job that was already running.
//
// Nothing decided means the words are settled by the local tables. A
// greeting, a question about the running work and a bare confirmation
// start no task, and the person is told that plainly instead of being
// handed a receipt for a task nobody asked for.
func TestIntakeWithoutADecisionStartsNoTask(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"确认", "继续", "好的"} {
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
			BotID:   "bot_p",
			Content: content,
			Lang:    "zh-Hans",
		}, func(context.Context, string, string) (string, error) {
			return "", errors.New("provider is down")
		})
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if got.Kind == "new" {
			t.Fatalf("%q became a task: %+v", content, got)
		}
		if got.Kind != "reply" {
			t.Fatalf("%q became %+v, want a chat", content, got)
		}
		if got.Instruction != "" {
			t.Fatalf("%q kept an order: %q", content, got.Instruction)
		}
		if strings.TrimSpace(got.Ack) == "" {
			t.Fatalf("%q was answered with nothing: %+v", content, got)
		}
		if strings.Contains(got.Ack, "这就开始做") || strings.Contains(got.Ack, "收到") {
			t.Fatalf("%q was answered like a task receipt: %q", content, got.Ack)
		}
	}
}

// The other half of the same fallback: a request that names work is
// started, not dropped. On hub3 the decision timed out for four of every
// five messages, and a person who asked for a Flutter game with 3D got a
// canned line instead of the work.
func TestIntakeWithoutADecisionStartsTheWorkItNames(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"打开报表", "发个小红书", "需要flutter+3d的native 游戏"} {
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
			BotID:   "bot_p",
			Content: content,
			Lang:    "zh-Hans",
		}, func(context.Context, string, string) (string, error) {
			return "", errors.New("provider is down")
		})
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if got.Kind != "new" {
			t.Fatalf("%q was dropped instead of started: %+v", content, got)
		}
		if got.Instruction != content {
			t.Fatalf("%q lost its order: %q", content, got.Instruction)
		}
	}
}

// The person pressed the control that starts the work. Those words are the
// order, and the missing decision must not swallow them.
func TestIntakeWithoutADecisionKeepsAnExplicitExecute(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "打开报表",
		Lang:    "zh-Hans",
		Phase:   "execute",
	}, func(context.Context, string, string) (string, error) {
		return "", errors.New("provider is down")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.Instruction != "打开报表" {
		t.Fatalf("an explicit execute lost its order: %+v", got)
	}
}
