package guiapp

import (
	"os"
	"strings"
)

// A13: before a coordinate action dispatches, the window actually under
// the point must still be the window that was observed. A title check
// alone cannot see a same-titled window coming to the front. The check
// only refuses on a KNOWN different root; an unreadable hit test or an
// unobserved beat never blocks.
var skydiveHitTest = skydiveWindowAtPoint
var skydiveForegroundRoot = skydiveForegroundWindowRoot

func skydiveScopeEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SCOPE")), "off")
}

// skydiveResolveRefPoint resolves a ref to its screen point from the
// current observation. ResolveClickRef already returns screen
// coordinates; a stale or unknown ref reports ok=false and the scope
// check treats it as unknown (dispatch refuses it with the same
// stale_ref error).
var skydiveResolveRefPoint = func(ref string) (int, int, bool) {
	sess := cuSession()
	if sess == nil {
		return 0, 0, false
	}
	x, y, _, err := sess.ResolveClickRef(ref)
	if err != nil {
		return 0, 0, false
	}
	return x, y, true
}

func skydiveNumericPoint(args map[string]interface{}, kx, ky string) (int, int, bool) {
	x, okX := skydivePointInt(args[kx])
	y, okY := skydivePointInt(args[ky])
	if !okX || !okY {
		return 0, 0, false
	}
	return x, y, true
}

// skydiveCallPoint returns the screen point a call will land on:
// numeric x/y first, then a ref resolved from the observation, then a
// drag's start point. Anything else reports ok=false (unknown).
func skydiveCallPoint(call skydiveToolCall) (int, int, bool) {
	if x, y, ok := skydiveNumericPoint(call.Args, "x", "y"); ok {
		return x, y, true
	}
	if ref, _ := call.Args["ref"].(string); strings.TrimSpace(ref) != "" {
		if x, y, ok := skydiveResolveRefPoint(ref); ok {
			return x, y, true
		}
	}
	if call.Tool == "computer_drag" {
		if x, y, ok := skydiveNumericPoint(call.Args, "x1", "y1"); ok {
			return x, y, true
		}
	}
	return 0, 0, false
}

func skydivePointInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	case uint64:
		return int(n), true
	}
	return 0, false
}

// skydiveScopeCheck returns true when the call may proceed. A known
// different root at the target point refuses the action and records it.
func skydiveScopeCheck(beat *skydiveBeat, call skydiveToolCall) bool {
	if !skydiveScopeEnabled() || beat == nil || beat.foregroundRoot == 0 {
		return true
	}
	x, y, ok := skydiveCallPoint(call)
	if !ok {
		return true
	}
	root, known := skydiveHitTest(x, y)
	if !known || root == beat.foregroundRoot {
		return true
	}
	skydiveDiagRecord(skydiveDiagEntry{
		Phase:  "commit",
		Reason: skydiveReasonWindowChanged,
		Tool:   call.Tool,
	})
	return false
}
