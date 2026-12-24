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
	if _, ok, _ := skydiveCommitAction(beat, call); ok {
		t.Fatal("commit allowed on a changed window")
	}
	if dispatched.Load() != 0 {
		t.Fatal("changed-window action dispatched")
	}
}

func TestSkydiveScopeCheckRefClick(t *testing.T) {
	prevHit := skydiveHitTest
	prevResolve := skydiveResolveRefPoint
	t.Cleanup(func() {
		skydiveHitTest = prevHit
		skydiveResolveRefPoint = prevResolve
	})
	beat := &skydiveBeat{foregroundRoot: 42}
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}
	skydiveResolveRefPoint = func(ref string) (int, int, bool) { return 5, 6, ref == "e1" }
	skydiveHitTest = func(x, y int) (uintptr, bool) {
		if x != 5 || y != 6 {
			t.Fatalf("hit test at (%d,%d), want resolved (5,6)", x, y)
		}
		return 99, true
	}
	if skydiveScopeCheck(beat, call) {
		t.Fatal("ref click on different root allowed")
	}
	skydiveHitTest = func(int, int) (uintptr, bool) { return 42, true }
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("ref click on same root refused")
	}
	call.Args["ref"] = "e9"
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("unresolvable ref refused (dispatch refuses it instead)")
	}
}

func TestSkydiveScopeCheckDragStartPoint(t *testing.T) {
	prevHit := skydiveHitTest
	t.Cleanup(func() { skydiveHitTest = prevHit })
	beat := &skydiveBeat{foregroundRoot: 42}
	call := skydiveToolCall{Tool: "computer_drag", Args: map[string]interface{}{"x1": float64(1), "y1": float64(2), "x2": float64(3), "y2": float64(4)}}
	skydiveHitTest = func(int, int) (uintptr, bool) { return 99, true }
	if skydiveScopeCheck(beat, call) {
		t.Fatal("drag starting on different root allowed")
	}
	skydiveHitTest = func(int, int) (uintptr, bool) { return 42, true }
	if !skydiveScopeCheck(beat, call) {
		t.Fatal("drag starting on same root refused")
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

// N2: window geometry drift, minimization and out-of-root pixel clicks are
// refused with skydiveReasonWindowGeometryChanged, while ref clicks tolerate
// minor window movement and multi-monitor negative coordinates are supported.
func TestSkydiveScopeCheckGeometryAndVisibility(t *testing.T) {
	prevHit := skydiveHitTest
	prevState := skydiveWindowStateFn
	prevResolve := skydiveResolveRefPoint
	t.Cleanup(func() {
		skydiveHitTest = prevHit
		skydiveWindowStateFn = prevState
		skydiveResolveRefPoint = prevResolve
	})
	skydiveHitTest = func(int, int) (uintptr, bool) { return 42, true }
	beat := &skydiveBeat{
		foregroundRoot: 42,
		observedRect:   skydiveRect{X: 100, Y: 100, W: 500, H: 400},
	}
	pixelCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(200), "y": float64(200)}}

	// Within tolerance (<= 8px): allowed.
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{X: 105, Y: 103, W: 500, H: 400}, true, false, true
	}
	if ok, reason := skydiveScopeCheckReason(beat, pixelCall); !ok || reason != "" {
		t.Fatalf("within tolerance refused: ok=%v reason=%q", ok, reason)
	}

	// Moved beyond tolerance (> 8px): refused with window_geometry_changed.
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{X: 120, Y: 100, W: 500, H: 400}, true, false, true
	}
	if ok, reason := skydiveScopeCheckReason(beat, pixelCall); ok || reason != skydiveReasonWindowGeometryChanged {
		t.Fatalf("geometry drift: ok=%v reason=%q, want false %q", ok, reason, skydiveReasonWindowGeometryChanged)
	}

	// Semantic ref click tolerates geometry drift as long as window is visible.
	skydiveResolveRefPoint = func(string) (int, int, bool) { return 200, 200, true }
	refCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}
	if ok, reason := skydiveScopeCheckReason(beat, refCall); !ok || reason != "" {
		t.Fatalf("ref click blocked by geometry drift: ok=%v reason=%q", ok, reason)
	}

	// Minimized window refuses both pixel and ref/keyboard actions.
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{}, true, true, true
	}
	if ok, reason := skydiveScopeCheckReason(beat, refCall); ok || reason != skydiveReasonWindowGeometryChanged {
		t.Fatalf("minimized window allowed ref click: ok=%v reason=%q", ok, reason)
	}
	keyCall := skydiveToolCall{Tool: "computer_key", Args: map[string]interface{}{"key": "enter"}}
	if ok, reason := skydiveScopeCheckReason(beat, keyCall); ok || reason != skydiveReasonWindowGeometryChanged {
		t.Fatalf("minimized window allowed key: ok=%v reason=%q", ok, reason)
	}

	// Pixel point outside current window rect is refused.
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{X: 100, Y: 100, W: 500, H: 400}, true, false, true
	}
	outsideCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(700), "y": float64(200)}}
	if ok, reason := skydiveScopeCheckReason(beat, outsideCall); ok || reason != skydiveReasonWindowGeometryChanged {
		t.Fatalf("outside-root point allowed: ok=%v reason=%q", ok, reason)
	}

	// Multi-monitor negative physical coordinates inside a negative-X window are allowed.
	negBeat := &skydiveBeat{
		foregroundRoot: 42,
		observedRect:   skydiveRect{X: -1000, Y: 100, W: 500, H: 400},
	}
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{X: -1000, Y: 100, W: 500, H: 400}, true, false, true
	}
	negCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": float64(-800), "y": float64(250)}}
	if ok, reason := skydiveScopeCheckReason(negBeat, negCall); !ok || reason != "" {
		t.Fatalf("negative-monitor point refused: ok=%v reason=%q", ok, reason)
	}
}
