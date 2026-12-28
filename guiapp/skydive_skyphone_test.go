package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

func makeSkydiveSolidFrame(luma byte, root uintptr) skydiveFrame {
	n := skydiveDiffGridW * skydiveDiffGridH
	pix := make([]byte, n)
	mask := make([]byte, n)
	for i := range pix {
		pix[i] = luma
		mask[i] = 1
	}
	return skydiveFrame{
		pixels:         pix,
		mask:           mask,
		foregroundRoot: root,
		meta:           computeruse.ScreenMeta{OriginX: 0, OriginY: 0, Width: 1280, Height: 720},
	}
}

func makeSkydivePNG(w, h int) string {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// --- S1 tests ---

func TestSkydiveScrollSpreadFiltersLocalAnimation(t *testing.T) {
	before := makeSkydiveSolidFrame(20, 100)
	after := makeSkydiveSolidFrame(20, 100)
	// Paint a compact 5x5 bright block (mean diff across 64x36 = 25*220/2304 ≈ 2.38 >= 2.0,
	// but only 5 cols x 5 rows < 8 cols x 6 rows).
	for y := 10; y < 15; y++ {
		for x := 10; x < 15; x++ {
			after.pixels[y*skydiveDiffGridW+x] = 240
		}
	}
	scrollCall := skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}
	if got := skydiveEffectVerdictForCall(before, after, scrollCall); got != skydiveEffectUnchanged {
		t.Fatalf("scroll with compact 5x5 animation: got %q, want %q", got, skydiveEffectUnchanged)
	}
	// Click at the same spot still counts as changed (N3a ROI preserved).
	clickCall := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 240, "y": 240}}
	if got := skydiveEffectVerdictForCall(before, after, clickCall); got != skydiveEffectChanged {
		t.Fatalf("click with local 5x5 change: got %q, want %q", got, skydiveEffectChanged)
	}
	// Distributed change across 12 cols x 10 rows counts as changed for scroll.
	afterDistributed := makeSkydiveSolidFrame(20, 100)
	for y := 5; y < 15; y++ {
		for x := 5; x < 17; x++ {
			afterDistributed.pixels[y*skydiveDiffGridW+x] = 180
		}
	}
	if got := skydiveEffectVerdictForCall(before, afterDistributed, scrollCall); got != skydiveEffectChanged {
		t.Fatalf("scroll with distributed 12x10 change: got %q, want %q", got, skydiveEffectChanged)
	}
}

func TestSkydiveScrollBoundaryCooldownBlocksSameDirectionWithoutDisarm(t *testing.T) {
	skydiveV6Arm(t)
	staticFrame := makeSkydiveSolidFrame(40, 200)
	origCapture := skydiveCaptureFrame
	origRoot := skydiveForegroundRoot
	t.Cleanup(func() {
		skydiveCaptureFrame = origCapture
		skydiveForegroundRoot = origRoot
		skydiveToolDispatch = nil
	})
	skydiveCaptureFrame = func() (skydiveFrame, error) { return staticFrame, nil }
	skydiveForegroundRoot = func() uintptr { return 200 }

	var dispatched atomic.Int32
	skydiveToolDispatch = func(call skydiveToolCall) string {
		dispatched.Add(1)
		return "scrolled down"
	}

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	beat.foregroundRoot = 200

	// 1st down-scroll: dispatches, sees unchanged screen, sets 4s "down" cooldown, does NOT disarm.
	if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}); !ok {
		t.Fatal("first scroll should dispatch")
	}
	if !skydiveArmed() {
		t.Fatal("scroll boundary must not disarm Skydive")
	}
	if dispatched.Load() != 1 {
		t.Fatalf("dispatched=%d, want 1", dispatched.Load())
	}

	// 2nd down-scroll with IDENTICAL delta_y must also hit directional
	// cooldown (not shadowed by noEffectSigs) and return scroll_blocked.
	beatSame := skydiveTestBeat(t, skydiveSourceVoice)
	beatSame.foregroundRoot = 200
	_, okSame, reasonSame := skydiveCommitAction(beatSame, skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}})
	if okSame || reasonSame != skydiveReasonScrollBlocked {
		t.Fatalf("identical down-scroll: ok=%t reason=%q, want false / %q", okSame, reasonSame, skydiveReasonScrollBlocked)
	}

	// 3rd down-scroll with DIFFERENT delta_y (bypasses exact-sig noEffectSigs):
	// must be blocked by directional cooldown with zero dispatch and no disarm.
	beat2 := skydiveTestBeat(t, skydiveSourceVoice)
	beat2.foregroundRoot = 200
	_, ok2, reason2 := skydiveCommitAction(beat2, skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 6}})
	if ok2 || reason2 != skydiveReasonScrollBlocked {
		t.Fatalf("2nd down-scroll: ok=%t reason=%q, want false / %q", ok2, reason2, skydiveReasonScrollBlocked)
	}
	if dispatched.Load() != 1 {
		t.Fatalf("blocked scroll should not dispatch, dispatched=%d", dispatched.Load())
	}
	if !skydiveArmed() {
		t.Fatal("blocked scroll must not disarm Skydive")
	}

	// Local user-issued down-scroll is exempt from cooldown.
	beatLocal := skydiveTestBeat(t, skydiveSourceVoice)
	beatLocal.foregroundRoot = 200
	if _, okL, _ := skydiveCommitAction(beatLocal, skydiveToolCall{Tool: "computer_scroll", Local: true, Args: map[string]interface{}{"delta_y": 9}}); !okL {
		t.Fatal("local scroll must bypass directional cooldown")
	}
	if dispatched.Load() != 2 {
		t.Fatalf("local scroll should dispatch, dispatched=%d", dispatched.Load())
	}

	// Opposite direction ("up") clears cooldown and dispatches.
	beatUp := skydiveTestBeat(t, skydiveSourceVoice)
	beatUp.foregroundRoot = 200
	if _, okUp, _ := skydiveCommitAction(beatUp, skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": -3}}); !okUp {
		t.Fatal("opposite direction scroll should clear cooldown and dispatch")
	}
	if dispatched.Load() != 3 {
		t.Fatalf("opposite scroll should dispatch, dispatched=%d", dispatched.Load())
	}
}

func TestSkydiveScrollGuardRollbackSwitch(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_SCROLL_GUARD", "off")
	before := makeSkydiveSolidFrame(20, 100)
	after := makeSkydiveSolidFrame(20, 100)
	for y := 10; y < 15; y++ {
		for x := 10; x < 15; x++ {
			after.pixels[y*skydiveDiffGridW+x] = 240
		}
	}
	scrollCall := skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}
	if got := skydiveEffectVerdictForCall(before, after, scrollCall); got != skydiveEffectChanged {
		t.Fatalf("with SCROLL_GUARD=off: got %q, want %q", got, skydiveEffectChanged)
	}
}

// --- S2 tests ---

func TestSkydiveDSLZoomAtParsing(t *testing.T) {
	calls := skydiveParseActions("zoom_at 400 300")
	if len(calls) != 1 || calls[0].Tool != "zoom" || calls[0].Args["center_x"] != 400 || calls[0].Args["center_y"] != 300 || calls[0].Args["size"] != "medium" {
		t.Fatalf("default zoom_at parsed=%+v", calls)
	}
	callsSmall := skydiveParseActions("zoom_at 120, 80 small")
	if len(callsSmall) != 1 || callsSmall[0].Args["size"] != "small" || callsSmall[0].Args["center_x"] != 120 {
		t.Fatalf("small zoom_at parsed=%+v", callsSmall)
	}
	if bad := skydiveParseActions("zoom_at 100 100 huge"); len(bad) != 0 {
		t.Fatalf("invalid size should fail parse, got %+v", bad)
	}
	// JSON explicit (0,0) center preserved; mutually exclusive width rejected.
	zeroCalls := skydiveParseActions(`{"tool":"zoom","center_x":0,"center_y":0,"size":"large"}`)
	if len(zeroCalls) != 1 || zeroCalls[0].Args["center_x"] != 0 || zeroCalls[0].Args["center_y"] != 0 || zeroCalls[0].Args["size"] != "large" {
		t.Fatalf("JSON zero center zoom parsed=%+v", zeroCalls)
	}
	if conflict := skydiveParseActions(`{"tool":"zoom","center_x":100,"center_y":100,"width":200,"height":200}`); len(conflict) > 0 && conflict[0].Tool != "none" {
		t.Fatalf("conflicting rect+center zoom must be rejected, got %+v", conflict)
	}
}

func TestSkydiveZoomRectFromCenterAndResolve(t *testing.T) {
	r, ok := skydiveZoomRectFromCenter(600, 300, "medium", 1200, 600)
	if !ok || r.W != 400 || r.H != 200 || r.X != 400 || r.Y != 200 {
		t.Fatalf("medium center rect=%+v ok=%t", r, ok)
	}
	// Near top-left edge: stays clamped at (0,0) while keeping full WxH.
	edge, ok := skydiveZoomRectFromCenter(10, 10, "small", 1200, 600)
	if !ok || edge.X != 0 || edge.Y != 0 || edge.W != 200 || edge.H != 100 {
		t.Fatalf("edge small rect=%+v ok=%t", edge, ok)
	}
	if _, ok := skydiveZoomRectFromCenter(-1, 50, "medium", 1200, 600); ok {
		t.Fatal("negative center_x must be rejected")
	}
	if _, ok := skydiveZoomRectFromCenter(1200, 50, "medium", 1200, 600); ok {
		t.Fatal("out-of-bounds center_x must be rejected")
	}

	// End-to-end skydiveResolveZoom with center zoom.
	origZoomAsk := skydiveAskModelZoom
	t.Cleanup(func() { skydiveAskModelZoom = origZoomAsk })
	skydiveAskModelZoom = func(_ context.Context, _ *App, _, _, _ string, cropW, cropH int) ([]skydiveToolCall, error) {
		// Click the exact center of the magnified crop.
		return []skydiveToolCall{{Tool: "computer_click", Args: map[string]interface{}{"x": cropW / 2, "y": cropH / 2}}}, nil
	}
	src := makeSkydivePNG(600, 300)
	in := []skydiveToolCall{{Tool: "zoom", Args: map[string]interface{}{"center_x": 300, "center_y": 150, "size": "medium"}}}
	out, used, err := skydiveResolveZoom(nil, context.Background(), nil, skydiveSourceVoice, "prompt", "obs", src, 600, 300, in)
	if err != nil || !used || len(out) != 1 || out[0].Tool != "computer_click" {
		t.Fatalf("resolve zoom_at: out=%+v used=%t err=%v", out, used, err)
	}
	vx, _ := skydivePointInt(out[0].Args["x"])
	vy, _ := skydivePointInt(out[0].Args["y"])
	if vx < 298 || vx > 302 || vy < 148 || vy > 152 {
		t.Fatalf("remapped center=(%d,%d), want ~(300,150)", vx, vy)
	}
}

// --- S3 tests ---

func TestSkydiveLabelHoldForAdaptiveTTL(t *testing.T) {
	if got := skydiveLabelHoldFor("很长很长的点击说明文案测试", false); got != skydiveLabelHold {
		t.Fatalf("click preview hold=%v, want %v", got, skydiveLabelHold)
	}
	if got := skydiveLabelHoldFor("", true); got != skydiveGuidanceLabelHoldMin {
		t.Fatalf("empty guidance hold=%v, want %v", got, skydiveGuidanceLabelHoldMin)
	}
	short := skydiveLabelHoldFor("导出按钮", true)
	if short != 3600*time.Millisecond {
		t.Fatalf("4-rune guidance hold=%v, want 3.6s", short)
	}
	long := skydiveLabelHoldFor(strings.Repeat("字", 200), true)
	if long != skydiveGuidanceLabelHoldMax {
		t.Fatalf("long guidance hold=%v, want max %v", long, skydiveGuidanceLabelHoldMax)
	}
}

func TestSkydiveGuideCircleHasNoClickSideEffects(t *testing.T) {
	skydiveClearLanding()
	skydiveRT.mu.Lock()
	skydiveRT.actionAt = time.Time{}
	skydiveRT.mu.Unlock()

	origPlace := skydivePlaceCircle
	origShow := skydiveShowCircle
	origHide := skydiveHideCircle
	t.Cleanup(func() {
		skydivePlaceCircle = origPlace
		skydiveShowCircle = origShow
		skydiveHideCircle = origHide
		skydiveClearLanding()
	})

	var placedX, placedY int
	var hidden atomic.Bool
	skydivePlaceCircle = func(x, y int) { placedX, placedY = x, y }
	skydiveShowCircle = func() {}
	skydiveHideCircle = func() { hidden.Store(true) }

	skydiveShowGuideCircle(320, 180, 40*time.Millisecond)
	if placedX != 320 || placedY != 180 {
		t.Fatalf("placed=(%d,%d), want (320,180)", placedX, placedY)
	}
	if !skydiveCircleIsPlaced() {
		t.Fatal("guide circle must set skydiveCirclePlaced for capture exclusion")
	}
	skydiveLandingMu.Lock()
	landingSet := skydiveLandingSet
	skydiveLandingMu.Unlock()
	if landingSet {
		t.Fatal("guide circle must not set skydiveLandingSet")
	}
	skydiveRT.mu.Lock()
	actionAt := skydiveRT.actionAt
	skydiveRT.mu.Unlock()
	if !actionAt.IsZero() {
		t.Fatalf("guide circle must not write actionAt, got %v", actionAt)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && !hidden.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !hidden.Load() || skydiveCircleIsPlaced() {
		t.Fatal("guide circle should auto-hide after TTL")
	}
}

func TestSkydiveDSLPointAndCommitReadOnly(t *testing.T) {
	calls := skydiveParseActions(`point 200 150 "导出按钮在这里"`)
	if len(calls) != 1 || calls[0].Tool != "skydive_point" || calls[0].Args["x"] != 200 || calls[0].Args["y"] != 150 || calls[0].Args["text"] != "导出按钮在这里" {
		t.Fatalf("point DSL parsed=%+v", calls)
	}
	if skydiveToolAllowedForSource(skydiveSourcePartial, "skydive_point") {
		t.Fatal("partial source must not allow skydive_point")
	}
	if !skydiveToolAllowedForSource(skydiveSourceVoice, "skydive_point") || !skydiveToolAllowedForSource(skydiveSourceWake, "skydive_point") {
		t.Fatal("voice and wake sources must allow skydive_point")
	}

	skydiveV6Arm(t)
	origPlace := skydivePlaceCircle
	origShow := skydiveShowCircle
	origHide := skydiveHideCircle
	origUIPI := skydiveUIPIPrecheck
	origScreen := skydivePrimaryScreenSizeFn
	t.Cleanup(func() {
		skydivePlaceCircle = origPlace
		skydiveShowCircle = origShow
		skydiveHideCircle = origHide
		skydiveUIPIPrecheck = origUIPI
		skydivePrimaryScreenSizeFn = origScreen
		skydiveToolDispatch = nil
		skydiveClearLanding()
	})
	var physX, physY int
	skydivePlaceCircle = func(x, y int) { physX, physY = x, y }
	skydiveShowCircle = func() {}
	skydiveHideCircle = func() {}
	// Even when UIPI would block physical injection, read-only point must succeed.
	skydiveUIPIPrecheck = func(int, int, bool) (bool, string) { return false, "elevated" }
	skydivePrimaryScreenSizeFn = func() (int, int, float64, bool) { return 1280, 720, 1.5, true }
	var sendInputCalled atomic.Bool
	skydiveToolDispatch = func(skydiveToolCall) string {
		sendInputCalled.Store(true)
		return "unexpected"
	}

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	out, ok, reason := skydiveCommitAction(beat, calls[0])
	if !ok || reason != "" || !strings.Contains(out, "pointed at") {
		t.Fatalf("commit skydive_point: ok=%t reason=%q out=%q", ok, reason, out)
	}
	if sendInputCalled.Load() {
		t.Fatal("skydive_point must never call tool dispatcher / SendInput")
	}
	if physX != 200 || physY != 150 {
		t.Fatalf("placed=(%d,%d), want (200,150)", physX, physY)
	}
	skydiveRT.mu.Lock()
	taskActive := skydiveRT.taskActive
	actionCount := skydiveRT.actionCount
	skydiveRT.mu.Unlock()
	if taskActive || actionCount != 0 {
		t.Fatalf("read-only point must not mutate taskActive=%t actionCount=%d", taskActive, actionCount)
	}
}

// --- S4a tests ---

func TestSkydiveProtectedBlackFrameDoesNotDisarm(t *testing.T) {
	if !skydiveFrameAllBlack(makeSkydiveSolidFrame(0, 1).pixels, makeSkydiveSolidFrame(0, 1).mask) {
		t.Fatal("all-zero frame must be detected as black")
	}
	dark := makeSkydiveSolidFrame(0, 1)
	dark.pixels[10] = 20
	if skydiveFrameAllBlack(dark.pixels, dark.mask) {
		t.Fatal("dark non-black frame with maxLuma=20 must not be flagged")
	}

	skydiveV6Arm(t)
	normal := makeSkydiveSolidFrame(80, 300)
	black := makeSkydiveSolidFrame(0, 300)
	origCapture := skydiveCaptureFrame
	origRoot := skydiveForegroundRoot
	origHit := skydiveHitTest
	t.Cleanup(func() {
		skydiveCaptureFrame = origCapture
		skydiveForegroundRoot = origRoot
		skydiveHitTest = origHit
		skydiveToolDispatch = nil
	})
	var reads atomic.Int32
	skydiveCaptureFrame = func() (skydiveFrame, error) {
		if reads.Add(1)%2 == 1 {
			return normal, nil
		}
		return black, nil
	}
	skydiveForegroundRoot = func() uintptr { return 300 }
	skydiveHitTest = func(int, int) (uintptr, bool) { return 300, true }
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }

	for i := 0; i < 3; i++ {
		beat := skydiveTestBeat(t, skydiveSourceVoice)
		beat.foregroundRoot = 300
		if _, ok, _ := skydiveCommitAction(beat, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 100 + i, "y": 100}}); !ok {
			t.Fatalf("iter %d: click should succeed", i)
		}
	}
	if !skydiveArmed() {
		t.Fatal("protected black frames must not trigger no_visible_effect disarm")
	}
	entries := skydiveDiagEntriesByPhase("effect")
	found := false
	for _, e := range entries {
		if e.Reason == skydiveReasonProtectedFrame && e.Effect == skydiveEffectUnknown {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected protected_black_frame effect diagnostic, got %+v", entries)
	}
}

// --- S4b tests ---

func TestSkydiveDoctorReportAndZeroSideEffects(t *testing.T) {
	origModel := skydiveDoctorModelFn
	origASR := skydiveDoctorASRFn
	origLease := skydiveDoctorLeaseFn
	origUIPI := skydiveDoctorUIPIFn
	origShortcut := skydiveDoctorShortcutFn
	t.Cleanup(func() {
		skydiveDoctorModelFn = origModel
		skydiveDoctorASRFn = origASR
		skydiveDoctorLeaseFn = origLease
		skydiveDoctorUIPIFn = origUIPI
		skydiveDoctorShortcutFn = origShortcut
	})

	skydiveDoctorModelFn = func(*App) SkydiveDoctorCheck {
		return SkydiveDoctorCheck{ID: "model_service", Status: skydiveDoctorOK, Message: "ok"}
	}
	skydiveDoctorASRFn = func(*App) SkydiveDoctorCheck {
		return SkydiveDoctorCheck{ID: "asr_ready", Status: skydiveDoctorWarn, Message: "not ready", Fix: "arm"}
	}
	skydiveDoctorLeaseFn = func() SkydiveDoctorCheck {
		return SkydiveDoctorCheck{ID: "desktop_lease", Status: skydiveDoctorFail, Message: "busy", Fix: "stop"}
	}
	skydiveDoctorUIPIFn = func() SkydiveDoctorCheck {
		return SkydiveDoctorCheck{ID: "uipi_foreground", Status: skydiveDoctorOK, Message: "ok"}
	}
	skydiveDoctorShortcutFn = func(*App) SkydiveDoctorCheck {
		return SkydiveDoctorCheck{ID: "stop_shortcut", Status: skydiveDoctorOK, Message: "ok"}
	}

	var a *App
	report := a.SkydiveDoctor()
	if report.OK {
		t.Fatal("report with 1 fail must have OK=false")
	}
	if report.Summary.OK != 3 || report.Summary.Warn != 1 || report.Summary.Fail != 1 {
		t.Fatalf("summary=%+v, want ok=3 warn=1 fail=1", report.Summary)
	}
	diag := a.SkydiveDiagnostics()
	if _, hasDoctor := diag["doctor"]; !hasDoctor {
		t.Fatal("SkydiveDiagnostics must embed doctor report")
	}
}
