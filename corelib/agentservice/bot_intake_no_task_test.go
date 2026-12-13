package agentservice

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// When the LLM classifier is unavailable, MaClawSrv must NOT guess intent from
// language-specific keyword tables and must NEVER start an unverified desktop
// task (even for short confirmations, foreign languages, or wire-default
// phase="execute"). Instead, undecided messages are held safely as an open
// spec without claiming a task has started.
func TestIntakeWithoutADecisionStartsNoTask(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"确认", "继续", "好的", "ok", "はい"} {
		desktopbot.ResetSpecMemory()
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
		if got.Kind != "ask" || !got.Spec {
			t.Fatalf("%q became %+v, want fail-safe ask/spec", content, got)
		}
		if strings.TrimSpace(got.Ack) == "" {
			t.Fatalf("%q was answered with nothing: %+v", content, got)
		}
		if strings.Contains(got.Ack, "这就开始做") || strings.Contains(got.Ack, "收到") {
			t.Fatalf("%q was answered like a task receipt: %q", content, got.Ack)
		}
	}
}

// Without a live classifier, worded requests are held safely as an open spec
// rather than matched via language-specific work-order keyword lists.
func TestIntakeWithoutADecisionHoldsWordedRequestsSafely(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	prevBudget, prevLate := BotIntakeBudget, BotIntakeFallbackBudget
	BotIntakeBudget = 60 * time.Millisecond
	BotIntakeFallbackBudget = 60 * time.Millisecond
	t.Cleanup(func() { BotIntakeBudget, BotIntakeFallbackBudget = prevBudget, prevLate })

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	for _, content := range []string{"打开报表", "发个小红书", "need a flutter 3d game", "レポートを開いて"} {
		desktopbot.ResetSpecMemory()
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
			t.Fatalf("%q started an unverified task while classifier was down: %+v", content, got)
		}
		if got.Kind != "ask" || !got.Spec || got.Instruction != content {
			t.Fatalf("%q was not held as an undecided spec: %+v", content, got)
		}
	}
}

// Wire-default phase="execute" is sent by clients on every ordinary message,
// so a missing decision still fails safe without launching an unverified task.
func TestIntakeWithoutADecisionFailsSafeEvenWithExecutePhase(t *testing.T) {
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
	if got.Kind == "new" {
		t.Fatalf("classifier outage with execute phase must not launch an unverified task: %+v", got)
	}
	if got.Kind != "ask" || !got.Spec || got.Instruction != "打开报表" {
		t.Fatalf("expected fail-safe spec hold, got %+v", got)
	}
}
