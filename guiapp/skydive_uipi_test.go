package guiapp

import (
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/taskengine"
)

func skydiveUIPIStubProbe(t *testing.T, allowed bool) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	orig := skydiveUIPIPrecheck
	skydiveUIPIPrecheck = func(px, py int, hasPoint bool) (bool, string) {
		calls.Add(1)
		if !allowed {
			return false, "target runs at higher integrity"
		}
		return true, ""
	}
	t.Cleanup(func() { skydiveUIPIPrecheck = orig })
	return &calls
}

func skydiveUIPILastDiag(t *testing.T) skydiveDiagEntry {
	t.Helper()
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if len(skydiveRT.diagRing) == 0 {
		t.Fatal("diag ring empty")
	}
	return skydiveRT.diagRing[len(skydiveRT.diagRing)-1]
}

func TestSkydiveUIPIPrecheckBlocksDispatch(t *testing.T) {
	skydiveV6Arm(t)
	probeCalls := skydiveUIPIStubProbe(t, false)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	_, ok, reason := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	if ok || dispatched.Load() != 0 || probeCalls.Load() != 1 {
		t.Fatalf("blocked commit: ok=%v dispatched=%d probe=%d, want false/0/1", ok, dispatched.Load(), probeCalls.Load())
	}
	if reason != skydiveReasonUIPIBlocked {
		t.Fatalf("reason=%q, want %q", reason, skydiveReasonUIPIBlocked)
	}
	last := skydiveUIPILastDiag(t)
	if last.Phase != "uipi_precheck" || last.Reason != skydiveReasonUIPIBlocked || last.Tool != "computer_click" {
		t.Fatalf("diag entry=%+v, want uipi_precheck/%s/computer_click", last, skydiveReasonUIPIBlocked)
	}
}

func TestSkydiveUIPIPrecheckAllowedDispatches(t *testing.T) {
	skydiveV6Arm(t)
	probeCalls := skydiveUIPIStubProbe(t, true)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	_, ok, reason := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	if !ok || reason != "" || dispatched.Load() != 1 || probeCalls.Load() != 1 {
		t.Fatalf("allowed commit: ok=%v reason=%q dispatched=%d probe=%d, want true/empty/1/1", ok, reason, dispatched.Load(), probeCalls.Load())
	}
}

func TestSkydiveUIPIPrecheckOffSkipsProbe(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_UIPI_PRECHECK", "off")
	skydiveV6Arm(t)
	probeCalls := skydiveUIPIStubProbe(t, false)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	_, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	if !ok || dispatched.Load() != 1 || probeCalls.Load() != 0 {
		t.Fatalf("precheck off: ok=%v dispatched=%d probe=%d, want true/1/0", ok, dispatched.Load(), probeCalls.Load())
	}
}

func TestSkydiveUIPINonGatedToolSkipsProbe(t *testing.T) {
	skydiveV6Arm(t)
	probeCalls := skydiveUIPIStubProbe(t, false)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "focused" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	_, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_focus", Args: map[string]interface{}{"ref": "e1"}})
	if !ok || dispatched.Load() != 1 || probeCalls.Load() != 0 {
		t.Fatalf("focus commit: ok=%v dispatched=%d probe=%d, want true/1/0", ok, dispatched.Load(), probeCalls.Load())
	}
}

func TestSkydiveCommitBatchReportsUIPIBlocked(t *testing.T) {
	skydiveV6Arm(t)
	skydiveUIPIStubProbe(t, false)
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "scrolled" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	beat := skydiveTestBeat(t, skydiveSourceVoice)
	n, firstOK, blocked := skydiveCommitBatch(beat, []skydiveToolCall{skydiveScrollCall(3), skydiveScrollCall(3)})
	if n != 0 || firstOK || !blocked || dispatched.Load() != 0 {
		t.Fatalf("blocked batch: n=%d firstOK=%v blocked=%v dispatched=%d, want 0/false/true/0", n, firstOK, blocked, dispatched.Load())
	}
}

func TestSkydiveUIPICheckSurfacesHumanReason(t *testing.T) {
	orig := skydiveUIPIPrecheck
	skydiveUIPIPrecheck = func(px, py int, hasPoint bool) (bool, string) {
		return false, "notepad.exe (High)"
	}
	t.Cleanup(func() { skydiveUIPIPrecheck = orig })
	allowed, human := skydiveUIPICheck(skydiveToolCall{Tool: "computer_type", Args: map[string]interface{}{"text": "hi"}})
	if allowed || human != "notepad.exe (High)" {
		t.Fatalf("check: allowed=%v human=%q, want false/\"notepad.exe (High)\"", allowed, human)
	}
}

func TestSkydiveUIPICheckPointRefForms(t *testing.T) {
	skydiveV6Arm(t)
	// One marked element becomes ref e0 (BuildMarks numbers from e0); every ref-only or ref-first
	// gated verb must resolve through it instead of falling back to
	// the foreground window.
	cuSession().CommitObserve(computeruse.ScreenMeta{Width: 100, Height: 100, ScaleFactor: 1}, nil, []taskengine.UIElement{
		{Type: "button", Name: "OK", BBox: [4]int{10, 10, 20, 20}, Interactable: true},
	}, nil, "")
	var lastHasPoint bool
	orig := skydiveUIPIPrecheck
	skydiveUIPIPrecheck = func(_, _ int, hasPoint bool) (bool, string) {
		lastHasPoint = hasPoint
		return true, ""
	}
	t.Cleanup(func() { skydiveUIPIPrecheck = orig })
	for _, call := range []skydiveToolCall{
		{Tool: "computer_select", Args: map[string]interface{}{"ref": "e0"}},
		{Tool: "computer_scroll_into_view", Args: map[string]interface{}{"ref": "e0"}},
		{Tool: "computer_scroll", Args: map[string]interface{}{"ref": "e0", "delta_y": 3}},
		{Tool: "computer_drag", Args: map[string]interface{}{"from_ref": "e0", "to_ref": "e0"}},
		{Tool: "computer_click", Args: map[string]interface{}{"ref": "e0"}},
	} {
		if allowed, _ := skydiveUIPICheck(call); !allowed || !lastHasPoint {
			t.Errorf("%s ref form: allowed=%v hasPoint=%v, want true/true", call.Tool, allowed, lastHasPoint)
		}
	}
	// An unresolvable ref has no point and falls back.
	skydiveUIPICheck(skydiveToolCall{Tool: "computer_select", Args: map[string]interface{}{"ref": "e9"}})
	if lastHasPoint {
		t.Error("unresolvable ref: hasPoint=true, want fallback (false)")
	}
}

func TestSkydiveUIPINoopStreakUntouchedByBlock(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	skydiveUIPIStubProbe(t, false)
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	skydiveRT.mu.Lock()
	skydiveRT.noopStreak = 2
	skydiveRT.mu.Unlock()
	skydiveRunWake(app)
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.noopStreak != 2 {
		t.Fatalf("noopStreak=%d after UIPI-blocked wake, want unchanged 2", skydiveRT.noopStreak)
	}
}

func TestSkydiveUIPIToolGatedTable(t *testing.T) {
	for _, tool := range []string{"computer_click", "computer_scroll", "computer_type", "computer_key", "computer_drag", "computer_select", "computer_scroll_into_view"} {
		if !skydiveUIPIToolGated(tool) {
			t.Errorf("%s should be gated", tool)
		}
	}
	for _, tool := range []string{"computer_focus", "computer_observe", "computer_done", "escalate", "none", ""} {
		if skydiveUIPIToolGated(tool) {
			t.Errorf("%s should not be gated", tool)
		}
	}
}
