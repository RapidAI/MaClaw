package guiapp

import (
	"sync/atomic"
	"testing"
)

func TestSkydiveCallPoint(t *testing.T) {
	if x, y, ok := skydiveCallPoint(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(10), "y": float64(20)}}); !ok || x != 10 || y != 20 {
		t.Fatalf("point=(%d,%d,%v)", x, y, ok)
	}
	if _, _, ok := skydiveCallPoint(skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}); ok {
		t.Fatal("ref click has no coordinate point")
	}
}

func TestSkydiveScopeCheck(t *testing.T) {
	t.Cleanup(func() { skydiveHitTest = skydiveWindowAtPoint })
	beat := &skydiveBeat{foregroundRoot: 42}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(1), "y": float64(2)}}
	skydiveHitTest = func(x, y int) (uintptr, bool) { return 42, true }
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("same root refused")
	}
	skydiveHitTest = func(x, y int) (uintptr, bool) { return 99, true }
	if skydiveScopeCheck(beat, call) {
		t.Fatal("different root allowed")
	}
	skydiveHitTest = func(x, y int) (uintptr, bool) { return 0, false }
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("unknown hit test refused")
	}
	if !skydiveScopeCheck(&skydiveBeat{}, call) {
		t.Fatal("unobserved beat refused")
	}
}

func TestSkydiveCommitRefusesWindowChanged(t *testing.T) {
	skydiveV6Arm(t)
	t.Cleanup(func() { skydiveHitTest = skydiveWindowAtPoint })
	var dispatched atomic.Int64
	skydiveToolDispatch = func(skydiveToolCall) string { dispatched.Add(1); return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	skydiveHitTest = func(x, y int) (uintptr, bool) { return 99, true }
	beat := skydiveTestBeat(t, skydiveSourceWake)
	beat.foregroundRoot = 42
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(1), "y": float64(2)}}
	if _, ok := skydiveCommitAction(beat, call); ok {
		t.Fatal("commit allowed on a changed window")
	}
	if dispatched.Load() != 0 {
		t.Fatal("changed-window action dispatched")
	}
}

func TestSkydiveScopeOffBypasses(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_SCOPE", "off")
	t.Cleanup(func() { skydiveHitTest = skydiveWindowAtPoint })
	skydiveHitTest = func(x, y int) (uintptr, bool) { return 99, true }
	beat := &skydiveBeat{foregroundRoot: 42}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(1), "y": float64(2)}}
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("SCOPE=off still refused")
	}
}
