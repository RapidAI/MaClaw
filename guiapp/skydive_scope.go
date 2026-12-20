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

func skydiveCallPoint(call skydiveToolCall) (int, int, bool) {
	x, okX := skydivePointInt(call.Args["x"])
	y, okY := skydivePointInt(call.Args["y"])
	if !okX || !okY {
		return 0, 0, false
	}
	return x, y, true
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
