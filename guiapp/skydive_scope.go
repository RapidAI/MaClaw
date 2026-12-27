package guiapp

import (
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// A13 + N2: before a coordinate action dispatches, the window actually under
// the point must still be the window that was observed, and the observed
// window must still be visible, unminimized, and within the geometry
// tolerance of its observed bounds. A title check alone cannot see a
// same-titled window coming to the front, and a hit-test alone cannot see
// the same window moving or resizing out from under a pixel coordinate.
// An unreadable probe or an unobserved beat never blocks.
var skydiveHitTest = skydiveWindowAtPoint
var skydiveForegroundRoot = skydiveForegroundWindowRoot
var skydiveWindowStateFn = skydiveWindowState

const skydiveDefaultGeometryTolerancePx = 8

func skydiveGeometryTolerancePx() int {
	raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_GEOMETRY_TOLERANCE_PX"))
	if raw == "" {
		return skydiveDefaultGeometryTolerancePx
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return skydiveDefaultGeometryTolerancePx
	}
	return v
}

// skydiveSnapshotForeground captures the current foreground top-level root
// handle and its screen-space bounds together at observation time.
func skydiveSnapshotForeground() (uintptr, skydiveRect) {
	root := skydiveForegroundRoot()
	if root == 0 {
		return 0, skydiveRect{}
	}
	x, y, w, h, ok := skydiveForegroundRectFn()
	if !ok || w <= 0 || h <= 0 {
		return root, skydiveRect{}
	}
	return root, skydiveRect{X: x, Y: y, W: w, H: h}
}

func skydiveCallUsesRef(call skydiveToolCall) bool {
	if ref, _ := call.Args["ref"].(string); strings.TrimSpace(ref) != "" {
		return true
	}
	if call.Tool == "computer_drag" {
		if ref, _ := call.Args["from_ref"].(string); strings.TrimSpace(ref) != "" {
			return true
		}
	}
	return false
}

func skydiveAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func skydiveScopeEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SCOPE")), "off")
}

// skydiveActiveSession returns Skydive's own computer-use session when it has
// an observation, falling back to the current goroutine's cuSession() for
// unit tests that seed the default session directly. Pre-dispatch gates
// (scope, UIPI) run outside skydiveRunToolWithEntered, where the goroutine is
// not yet bound to skydiveOwner, so calling cuSession() directly would read
// the chat session instead of Skydive's.
func skydiveActiveSession() *computeruse.Session {
	if skydiveBound() || skydiveArmed() {
		if sess := cuSessionForOwner(skydiveOwner); sess != nil && sess.LastObserve() != nil {
			return sess
		}
	}
	return cuSession()
}

// skydiveMapPixelToScreen maps vision-space coordinates to physical screen
// coordinates when an observation is active, matching cuHandleClick/Drag.
func skydiveMapPixelToScreen(x, y int) (int, int) {
	sess := skydiveActiveSession()
	if sess == nil || sess.LastObserve() == nil {
		return x, y
	}
	x, y = sess.MapVisionClick(x, y)
	x, y = sess.MapCaptureClick(x, y)
	return x, y
}

// skydiveResolveRefPoint resolves a ref to its screen point from the
// current observation. ResolveClickRef already returns screen
// coordinates; a stale or unknown ref reports ok=false and the scope
// check treats it as unknown (dispatch refuses it with the same
// stale_ref error).
var skydiveResolveRefPoint = func(ref string) (int, int, bool) {
	sess := skydiveActiveSession()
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
// numeric x/y first (mapped through vision/capture metadata when available),
// then a ref resolved from the observation, then a drag's start point.
// Anything else reports ok=false (unknown).
func skydiveCallPoint(call skydiveToolCall) (int, int, bool) {
	if x, y, ok := skydiveNumericPoint(call.Args, "x", "y"); ok {
		sx, sy := skydiveMapPixelToScreen(x, y)
		return sx, sy, true
	}
	if ref, _ := call.Args["ref"].(string); strings.TrimSpace(ref) != "" {
		if x, y, ok := skydiveResolveRefPoint(ref); ok {
			return x, y, true
		}
	}
	if call.Tool == "computer_drag" {
		if x, y, ok := skydiveNumericPoint(call.Args, "from_x", "from_y"); ok {
			sx, sy := skydiveMapPixelToScreen(x, y)
			return sx, sy, true
		}
		if x, y, ok := skydiveNumericPoint(call.Args, "x1", "y1"); ok {
			sx, sy := skydiveMapPixelToScreen(x, y)
			return sx, sy, true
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

// skydiveScopeCheck returns true when the call may proceed.
func skydiveScopeCheck(beat *skydiveBeat, call skydiveToolCall) bool {
	ok, _ := skydiveScopeCheckReason(beat, call)
	return ok
}

// skydiveScopeCheckReason validates that the target point still lands on
// the observed window (A13) and, when observed window bounds were captured,
// that the window is still visible, unminimized, and within the geometry
// tolerance for pixel-coordinate actions (N2).
func skydiveScopeCheckReason(beat *skydiveBeat, call skydiveToolCall) (bool, string) {
	if !skydiveScopeEnabled() || beat == nil || beat.foregroundRoot == 0 {
		return true, ""
	}
	// Launching a new app or focusing another window does not target the
	// previously observed window's geometry; minimizing/hiding the old window
	// must never block opening or switching to the requested app.
	if call.Tool == "computer_launch" || call.Tool == "computer_focus" {
		return true, ""
	}
	x, y, hasPoint := skydiveCallPoint(call)
	if hasPoint {
		root, known := skydiveHitTest(x, y)
		if known && root != beat.foregroundRoot {
			log.Printf("[skydive] scope blocked tool=%s reason=%s pt=(%d,%d) observed_root=%#x hit_root=%#x",
				call.Tool, skydiveReasonWindowChanged, x, y, beat.foregroundRoot, root)
			skydiveDiagRecord(skydiveDiagEntry{
				Phase:  "commit",
				Reason: skydiveReasonWindowChanged,
				Tool:   call.Tool,
			})
			return false, skydiveReasonWindowChanged
		}
	}
	// N2: visibility, minimize and geometry drift checks only run when
	// real bounds were captured for this beat. Beats with zero observedRect
	// (e.g. non-Windows stubs or unit tests using synthetic root handles)
	// keep A13 hit-test semantics unchanged.
	if beat.observedRect.W <= 0 || beat.observedRect.H <= 0 {
		return true, ""
	}
	cur, visible, minimized, ok := skydiveWindowStateFn(beat.foregroundRoot)
	if !ok {
		return true, ""
	}
	if !visible || minimized {
		log.Printf("[skydive] scope blocked tool=%s reason=%s subreason=minimized_or_hidden visible=%t minimized=%t observed_root=%#x",
			call.Tool, skydiveReasonWindowGeometryChanged, visible, minimized, beat.foregroundRoot)
		skydiveDiagRecord(skydiveDiagEntry{
			Phase:  "commit",
			Reason: skydiveReasonWindowGeometryChanged,
			Tool:   call.Tool,
		})
		return false, skydiveReasonWindowGeometryChanged
	}
	// Semantic ref actions resolve fresh element bounds inside the handler
	// (or fail with stale_ref); pixel-coordinate actions require the window
	// geometry to stay within tolerance and the point to lie inside root.
	if hasPoint && !skydiveCallUsesRef(call) {
		tol := skydiveGeometryTolerancePx()
		obs := beat.observedRect
		if skydiveAbsInt(cur.X-obs.X) > tol || skydiveAbsInt(cur.Y-obs.Y) > tol ||
			skydiveAbsInt(cur.W-obs.W) > tol || skydiveAbsInt(cur.H-obs.H) > tol {
			log.Printf("[skydive] scope blocked tool=%s reason=%s subreason=geometry_changed obs=(%d,%d,%d,%d) cur=(%d,%d,%d,%d) tol=%d",
				call.Tool, skydiveReasonWindowGeometryChanged, obs.X, obs.Y, obs.W, obs.H, cur.X, cur.Y, cur.W, cur.H, tol)
			skydiveDiagRecord(skydiveDiagEntry{
				Phase:  "commit",
				Reason: skydiveReasonWindowGeometryChanged,
				Tool:   call.Tool,
			})
			return false, skydiveReasonWindowGeometryChanged
		}
		if x < cur.X || x >= cur.X+cur.W || y < cur.Y || y >= cur.Y+cur.H {
			log.Printf("[skydive] scope blocked tool=%s reason=%s subreason=outside_root pt=(%d,%d) cur=(%d,%d,%d,%d)",
				call.Tool, skydiveReasonWindowGeometryChanged, x, y, cur.X, cur.Y, cur.W, cur.H)
			skydiveDiagRecord(skydiveDiagEntry{
				Phase:  "commit",
				Reason: skydiveReasonWindowGeometryChanged,
				Tool:   call.Tool,
			})
			return false, skydiveReasonWindowGeometryChanged
		}
	}
	return true, ""
}
