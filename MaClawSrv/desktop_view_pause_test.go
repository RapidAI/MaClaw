package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func withPauseStub(t *testing.T, states []map[string]any) *int {
	t.Helper()
	calls := 0
	old, oldIv, oldMax := desktopRemoteCtl, desktopPauseIntervals, desktopPauseMax
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if op, _ := request["op"].(string); op != desktop.CtlBotState {
			return map[string]any{"ok": true}, nil
		}
		i := calls
		calls++
		if i >= len(states) {
			i = len(states) - 1
		}
		return states[i], nil
	}
	desktopPauseIntervals = []time.Duration{time.Millisecond}
	t.Cleanup(func() { desktopRemoteCtl, desktopPauseIntervals, desktopPauseMax = old, oldIv, oldMax })
	return &calls
}

func TestDesktopWaitForPersonPausesAndResumes(t *testing.T) {
	calls := withPauseStub(t, []map[string]any{{"lease": "human"}, {"lease": "human"}, {"lease": "bot"}})
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	note, err := desktopWaitForPerson(context.Background(), scope)
	if err != nil || note != desktopResumeNote || *calls != 3 {
		t.Fatalf("note=%q err=%v calls=%d", note, err, *calls)
	}
	if !strings.Contains(note, "先截图") {
		t.Fatal("resume must ask for a fresh screenshot")
	}
}

func TestDesktopWaitForPersonKeepsWorkingWhileOnlyViewing(t *testing.T) {
	calls := withPauseStub(t, []map[string]any{{"viewer": true, "lease": "bot"}})
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	if note, err := desktopWaitForPerson(context.Background(), scope); err != nil || note != "" || *calls != 1 {
		t.Fatalf("view-only must not pause: note=%q err=%v calls=%d", note, err, *calls)
	}
}

func TestDesktopWaitForPersonRunsWhenNobodyIsThere(t *testing.T) {
	withPauseStub(t, []map[string]any{{"lease": "bot"}})
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	if note, err := desktopWaitForPerson(context.Background(), scope); err != nil || note != "" {
		t.Fatalf("note=%q err=%v", note, err)
	}
	// shared bots are not paused
	if note, err := desktopWaitForPerson(context.Background(), agentruntime.Scope{TenantID: "t", UserID: "alice"}); err != nil || note != "" {
		t.Fatalf("shared note=%q err=%v", note, err)
	}
}

func TestDesktopWaitForPersonCapKeepsTheRunGoing(t *testing.T) {
	withPauseStub(t, []map[string]any{{"takeover": true, "yield": true}})
	desktopPauseMax = 5 * time.Millisecond
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	note, err := desktopWaitForPerson(context.Background(), scope)
	if err != nil || !strings.Contains(note, "不要结束任务") {
		t.Fatalf("note=%q err=%v", note, err)
	}
}

// A step paused for a person who still holds the display when the hard step
// timeout expires is not a hung/slow page: no unstick, no timeout error, and
// the model gets the person-hold note instead (run_e93 repeated false
// "desktop is slow" timeouts and wrote avoid lessons for script/navigate).
func TestPersonHoldHardTimeoutIsNotAPageTimeout(t *testing.T) {
	t.Setenv(desktopStepTimeoutEnv, "0.05")
	withPauseStub(t, []map[string]any{{"lease": "human"}})
	desktopPauseIntervals = []time.Duration{time.Hour}
	desktopPauseMax = 2 * time.Hour
	oldOp, oldUn := operateDesktopFunc, desktopUnstickFunc
	t.Cleanup(func() { operateDesktopFunc, desktopUnstickFunc = oldOp, oldUn })
	unstickCalls := 0
	desktopUnstickFunc = func(context.Context, agentruntime.Scope, string) (map[string]any, error) {
		unstickCalls++
		return map[string]any{"unstick": map[string]any{"done": true}}, nil
	}
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1"), RunID: "run_person_hold_timeout"}
	t.Cleanup(func() { desktopClearReasonCode(scope.RunID) })
	operateDesktopFunc = func(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
		if note, err := desktopWaitForPerson(ctx, scope); err != nil || note != "" {
			return note, err
		}
		return "ran", nil
	}
	out, err := operateDesktopWithTimeout(context.Background(), scope, map[string]any{"action": "script"})
	if err != nil {
		t.Fatalf("person hold reported as an error: %v", err)
	}
	if !strings.Contains(out, "上一个动作没有执行") || !strings.Contains(out, "已等待") {
		t.Fatalf("want person-hold note, got %q", out)
	}
	if unstickCalls != 0 {
		t.Fatalf("unstick ran for a person hold: %d", unstickCalls)
	}
	if code, _ := desktopReasonCodeOf(scope.RunID); code != desktopReasonPersonBusy {
		t.Fatalf("reason code=%q, want %q", code, desktopReasonPersonBusy)
	}
}

func TestDesktopWaitForPersonStopsOnCancel(t *testing.T) {
	withPauseStub(t, []map[string]any{{"lease": "human"}})
	desktopPauseIntervals = []time.Duration{time.Hour}
	desktopPauseMax = 10 * time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	scope := agentruntime.Scope{TenantID: "t", UserID: desktop.BotDesktopUser("alice", "bot_1")}
	if _, err := desktopWaitForPerson(ctx, scope); err == nil {
		t.Fatal("canceled run kept waiting")
	}
}
