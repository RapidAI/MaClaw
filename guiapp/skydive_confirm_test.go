package guiapp

import (
	"sync/atomic"
	"testing"
	"time"
)

// A12: the takeover pointer threshold is preset by the execution tier, and an
// explicit MACLAW_SKYDIVE_TAKEOVER_MOVE always wins over the tier.
func TestSkydiveTakeoverModeThresholds(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MODE", "")
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MOVE", "")
	if got := skydiveTakeoverMovePx(); got != skydiveTakeoverDefaultMovePx {
		t.Fatalf("default threshold = %d, want %d", got, skydiveTakeoverDefaultMovePx)
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MODE", "autonomous")
	if got := skydiveTakeoverMovePx(); got != 16 {
		t.Fatalf("autonomous threshold = %d, want 16", got)
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MODE", "Sensitive")
	if got := skydiveTakeoverMovePx(); got != 5 {
		t.Fatalf("sensitive threshold = %d, want 5", got)
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MOVE", "42")
	if got := skydiveTakeoverMovePx(); got != 42 {
		t.Fatalf("explicit threshold = %d, want 42", got)
	}
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MODE", "unknown")
	t.Setenv("MACLAW_SKYDIVE_TAKEOVER_MOVE", "")
	if got := skydiveTakeoverMovePx(); got != skydiveTakeoverDefaultMovePx {
		t.Fatalf("unknown mode threshold = %d, want default", got)
	}
}

func TestSkydiveConfirmGateGrading(t *testing.T) {
	voice := &skydiveBeat{source: skydiveSourceVoice}
	if got := skydiveConfirmGate(voice, skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "rm -rf /tmp/x"}}); got != "deny" {
		t.Fatalf("destructive type gate = %q, want deny", got)
	}
	if got := skydiveConfirmGate(voice, skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "hello"}}); got != "" {
		t.Fatalf("benign type gate = %q, want empty", got)
	}
	if got := skydiveConfirmGate(voice, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); got != "confirm" {
		t.Fatalf("enter key gate = %q, want confirm", got)
	}
	if got := skydiveConfirmGate(voice, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "ctrl+c"}}); got != "" {
		t.Fatalf("ctrl+c gate = %q, want empty", got)
	}
	if got := skydiveConfirmGate(&skydiveBeat{source: skydiveSourceVoice, confirmed: true}, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); got != "" {
		t.Fatalf("confirmed beat gate = %q, want empty (no re-park)", got)
	}
	if got := skydiveConfirmGate(&skydiveBeat{source: skydiveSourcePartial}, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); got != "" {
		t.Fatalf("partial gate = %q, want empty", got)
	}
	if got := skydiveConfirmGate(voice, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}, Local: true}); got != "" {
		t.Fatalf("local gate = %q, want empty", got)
	}
	// Calculator / Word / Notepad allow bare Enter without interrupting,
	// while delete and modifier+Enter still require confirmation.
	for _, win := range []string{"计算器", "Calculator", "文档1 - Word", "无标题 - Notepad", "记事本"} {
		b := &skydiveBeat{source: skydiveSourceVoice, window: win}
		if got := skydiveConfirmGate(b, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); got != "" {
			t.Fatalf("bare enter in %q gate = %q, want empty", win, got)
		}
		if got := skydiveConfirmGate(b, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "ctrl+enter"}}); got != "confirm" {
			t.Fatalf("ctrl+enter in %q gate = %q, want confirm", win, got)
		}
		if got := skydiveConfirmGate(b, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "delete"}}); got != "confirm" {
			t.Fatalf("delete in %q gate = %q, want confirm", win, got)
		}
	}
	for _, blockedWin := range []string{"微信", "1Password", "Change Password - Chrome", "Keyword Search"} {
		b := &skydiveBeat{source: skydiveSourceVoice, window: blockedWin}
		if got := skydiveConfirmGate(b, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); got != "confirm" {
			t.Fatalf("enter in %q gate = %q, want confirm", blockedWin, got)
		}
	}
}

func TestSkydiveConfirmGateOff(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_CONFIRM", "off")
	if got := skydiveConfirmGate(&skydiveBeat{source: skydiveSourceVoice}, skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "rm -rf /"}}); got != "" {
		t.Fatalf("CONFIRM=off gate = %q, want empty", got)
	}
}

// A voice Enter key is parked, not dispatched; a confirm phrase releases
// it exactly once and the release does not re-park.
func TestSkydiveConfirmParksThenReleasesOnPhrase(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "pressed enter" }
	t.Cleanup(func() { skydiveToolDispatch = nil })

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); ok {
		t.Fatal("enter committed without confirmation")
	}
	if dispatched.Load() != 0 {
		t.Fatal("parked enter dispatched")
	}
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if !parked {
		t.Fatal("enter was not parked")
	}
	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("confirm phrase not consumed")
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched = %d, want 1 after confirm", dispatched.Load())
	}
	skydiveRT.mu.Lock()
	stillParked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if stillParked {
		t.Fatal("parked action re-parked after release")
	}
}

func TestSkydiveConfirmCancelPhraseDropsPark(t *testing.T) {
	skydiveV6Arm(t)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "pressed enter" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}); ok {
		t.Fatal("enter committed without confirmation")
	}
	if !skydiveHandleConfirmPhraseGo(nil, "算了") {
		t.Fatal("cancel phrase not consumed")
	}
	if dispatched.Load() != 0 {
		t.Fatal("cancelled action dispatched")
	}
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if parked {
		t.Fatal("cancelled park still present")
	}
}

func TestSkydiveConfirmPhraseWithoutParkFallsThrough(t *testing.T) {
	skydiveV6Arm(t)
	if skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("confirm phrase consumed with nothing parked")
	}
	if skydiveHandleConfirmPhraseGo(nil, "帮我打开记事本") {
		t.Fatal("ordinary speech consumed as confirm phrase")
	}
}

func TestSkydiveConfirmExpiredParkConsumesPhrase(t *testing.T) {
	skydiveV6Arm(t)
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	skydiveRT.mu.Lock()
	skydiveRT.pendingConfirm.expiresAt = skydiveNowFn().Add(-time.Second)
	skydiveRT.mu.Unlock()
	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("expired park phrase not consumed")
	}
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if parked {
		t.Fatal("expired park still present")
	}
}

// A confirm phrase during a pause must not consume the park: the commit
// gate would refuse the release anyway, so the action stays parked until
// the pause ends instead of being silently dropped.
func TestSkydiveConfirmPhraseDuringPauseKeepsPark(t *testing.T) {
	skydiveV6Arm(t)
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	skydiveRT.mu.Lock()
	skydiveRT.pausedUntil = skydiveNowFn().Add(time.Minute)
	skydiveRT.mu.Unlock()
	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("paused confirm phrase not consumed")
	}
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if !parked {
		t.Fatal("pause consumed the parked confirm")
	}
}

func TestSkydiveDisarmClearsPendingConfirm(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("disarm: %v", err)
	}
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	skydiveRT.mu.Unlock()
	if parked {
		t.Fatal("disarm left a parked confirm")
	}
}

// G1: parking a confirm publishes a pending_confirm status so the work
// card can show the action and count down; cancel bumps again and clears.
func TestSkydivePendingConfirmPublishesStatus(t *testing.T) {
	skydiveV6Arm(t)
	before := skydiveStatusSnapshot()
	seqBefore := skydiveStatusUint(before, "seq")
	if before["pending_confirm"] != nil {
		t.Fatal("status carried a pending confirm before parking")
	}
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	parked := skydiveStatusSnapshot()
	seqParked := skydiveStatusUint(parked, "seq")
	if seqParked <= seqBefore {
		t.Fatalf("park did not bump status seq: %d -> %d", seqBefore, seqParked)
	}
	pc, ok := parked["pending_confirm"].(map[string]any)
	if !ok || pc == nil {
		t.Fatal("parked status has no pending_confirm payload")
	}
	if pc["tool"] != "computer_key" || pc["summary"] != "按 enter 键" {
		t.Fatalf("pending_confirm payload = %#v", pc)
	}
	if _, ok := pc["expires_at"].(int64); !ok {
		t.Fatalf("pending_confirm missing expires_at: %#v", pc)
	}
	skydiveRT.mu.Lock()
	timerArmed := skydiveRT.pendingConfirm != nil && skydiveRT.pendingConfirm.timer != nil
	skydiveRT.mu.Unlock()
	if !timerArmed {
		t.Fatal("park did not arm the expiry sweeper timer")
	}
	if !skydiveHandleConfirmPhraseGo(nil, "算了") {
		t.Fatal("cancel phrase not consumed")
	}
	after := skydiveStatusSnapshot()
	seqAfter := skydiveStatusUint(after, "seq")
	if seqAfter <= seqParked {
		t.Fatalf("cancel did not bump status seq: %d -> %d", seqParked, seqAfter)
	}
	if after["pending_confirm"] != nil {
		t.Fatal("cancelled status still carries pending_confirm")
	}
}

// G1: a stale sweeper firing for a replaced entry must not clear the
// newer pending confirm.
func TestSkydivePendingConfirmExpireChecksPointer(t *testing.T) {
	skydiveV6Arm(t)
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "first")
	skydiveRT.mu.Lock()
	first := skydiveRT.pendingConfirm
	skydiveRT.mu.Unlock()
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "delete"}}, "second")
	skydivePendingConfirmExpire(first)
	skydiveRT.mu.Lock()
	current := skydiveRT.pendingConfirm
	skydiveRT.mu.Unlock()
	if current == nil || current.sig != "second" {
		t.Fatalf("stale expire cleared the newer pending confirm: %#v", current)
	}
}

// G1: the expiry sweeper itself clears and bumps when it fires for the
// current entry.
func TestSkydivePendingConfirmExpireClearsAndBumps(t *testing.T) {
	skydiveV6Arm(t)
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	skydiveRT.mu.Lock()
	current := skydiveRT.pendingConfirm
	seqBefore := skydiveRT.statusSeq
	skydiveRT.mu.Unlock()
	skydivePendingConfirmExpire(current)
	skydiveRT.mu.Lock()
	parked := skydiveRT.pendingConfirm != nil
	seqAfter := skydiveRT.statusSeq
	skydiveRT.mu.Unlock()
	if parked {
		t.Fatal("sweeper left the pending confirm")
	}
	if seqAfter <= seqBefore {
		t.Fatalf("sweeper did not bump status seq: %d -> %d", seqBefore, seqAfter)
	}
	if skydiveStatusSnapshot()["pending_confirm"] != nil {
		t.Fatal("status still carries pending_confirm after sweeper")
	}
}

func TestSkydivePendingConfirmSummary(t *testing.T) {
	if got := skydivePendingConfirmSummary(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "Delete"}}); got != "按 Delete 键" {
		t.Fatalf("key summary = %q", got)
	}
	if got := skydivePendingConfirmSummary(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{}}); got != "按键" {
		t.Fatalf("empty key summary = %q", got)
	}
	if got := skydivePendingConfirmSummary(skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "hi"}}); got != "输入文本" {
		t.Fatalf("type summary = %q", got)
	}
}

// N1: a parked confirmation must not release into a different foreground
// window that appeared during the 10s confirmation window.
func TestSkydiveConfirmRefusesWhenForegroundWindowChanged(t *testing.T) {
	skydiveV6Arm(t)
	prevRoot := skydiveForegroundRoot
	t.Cleanup(func() { skydiveForegroundRoot = prevRoot })
	var dispatched int
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched++; return "pressed enter" }
	t.Cleanup(func() { skydiveToolDispatch = nil })

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	beat.foregroundRoot = 1001
	beat.observedRect = skydiveRect{X: 10, Y: 20, W: 400, H: 300}
	skydiveParkPendingConfirmForBeat(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")

	// A popup or another window took focus before the operator said "确认".
	skydiveForegroundRoot = func() uintptr { return 2002 }
	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("confirm phrase was not consumed")
	}
	if dispatched != 0 {
		t.Fatalf("dispatched=%d, want 0 after foreground window changed", dispatched)
	}
	if skydiveStatusSnapshot()["pending_confirm"] != nil {
		t.Fatal("pending_confirm was not cleared after refusal")
	}
}

// N1: when the foreground window is unchanged, confirmation releases normally.
func TestSkydiveConfirmAllowsSameForegroundWindow(t *testing.T) {
	skydiveV6Arm(t)
	prevRoot := skydiveForegroundRoot
	prevState := skydiveWindowStateFn
	t.Cleanup(func() {
		skydiveForegroundRoot = prevRoot
		skydiveWindowStateFn = prevState
	})
	var dispatched int
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched++; return "pressed enter" }
	t.Cleanup(func() { skydiveToolDispatch = nil })

	skydiveForegroundRoot = func() uintptr { return 1001 }
	skydiveWindowStateFn = func(hwnd uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{X: 10, Y: 20, W: 400, H: 300}, true, false, true
	}
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	beat.foregroundRoot = 1001
	beat.observedRect = skydiveRect{X: 10, Y: 20, W: 400, H: 300}
	skydiveParkPendingConfirmForBeat(beat, skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")

	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("confirm phrase was not consumed")
	}
	if dispatched != 1 {
		t.Fatalf("dispatched=%d, want 1 when foreground window unchanged", dispatched)
	}
}

// N1: when observedRoot is unknown (0), confirmation remains non-blocking.
func TestSkydiveConfirmAllowsWhenObservedRootUnknown(t *testing.T) {
	skydiveV6Arm(t)
	prevRoot := skydiveForegroundRoot
	t.Cleanup(func() { skydiveForegroundRoot = prevRoot })
	var dispatched int
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched++; return "pressed enter" }
	t.Cleanup(func() { skydiveToolDispatch = nil })

	skydiveForegroundRoot = func() uintptr { return 2002 }
	skydiveParkPendingConfirm(skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}, "sig")
	if !skydiveHandleConfirmPhraseGo(nil, "确认") {
		t.Fatal("confirm phrase was not consumed")
	}
	if dispatched != 1 {
		t.Fatalf("dispatched=%d, want 1 when observed root unknown", dispatched)
	}
}
