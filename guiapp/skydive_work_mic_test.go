package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func setupSkydiveWorkMicTest(t *testing.T, initiallyHidden bool) (*App, *atomic.Int32, *atomic.Int32, func()) {
	t.Helper()
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, true)
	skydiveWorkSetShown(true)
	skydiveWorkTestArm(t, true)
	app := &App{}
	app.mainWindowHidden.Store(initiallyHidden)

	skydiveRT.mu.Lock()
	prevOwner, prevToken, prevLive, prevErr, prevApp := skydiveRT.micOwner, skydiveRT.workCardMicToken, skydiveRT.workCardMicLive, skydiveRT.micError, skydiveRT.app
	skydiveRT.micOwner = skydiveMicOwnerRail
	skydiveRT.workCardMicLive = false
	skydiveRT.micError = ""
	skydiveRT.app = app
	skydiveRT.mu.Unlock()

	prevHide, prevReveal := skydiveHideMainWindowFn, skydiveRevealMainWindowFn
	prevShowFn, prevHideWinFn := skydiveWorkShowWindowFn, skydiveWorkHideWindowFn
	hides, reveals := &atomic.Int32{}, &atomic.Int32{}
	skydiveHideMainWindowFn = func(a *App) { hides.Add(1); a.mainWindowHidden.Store(true) }
	skydiveRevealMainWindowFn = func(a *App) { reveals.Add(1); a.mainWindowHidden.Store(false) }
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) {}
	skydiveWorkHideWindowFn = func(*application.WebviewWindow) {}

	drain := func() {
		done := make(chan struct{})
		skydiveWorkEnqueue(func() { close(done) })
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("skydive work queue did not drain")
		}
	}
	t.Cleanup(func() {
		drain()
		skydiveHideMainWindowFn, skydiveRevealMainWindowFn = prevHide, prevReveal
		skydiveWorkShowWindowFn, skydiveWorkHideWindowFn = prevShowFn, prevHideWinFn
		skydiveRT.mu.Lock()
		skydiveRT.micOwner, skydiveRT.workCardMicToken, skydiveRT.workCardMicLive, skydiveRT.micError, skydiveRT.app = prevOwner, prevToken, prevLive, prevErr, prevApp
		skydiveRT.mu.Unlock()
		app.mainWindowHidden.Store(false)
	})
	return app, hides, reveals, drain
}

func TestSkydiveWorkCardMicLiveHidesMainOnceAndOffRestores(t *testing.T) {
	app, hides, reveals, drain := setupSkydiveWorkMicTest(t, false)
	token := app.SkydiveClaimWorkCardMic()
	if token <= 0 {
		t.Fatal("claim failed while armed")
	}
	if hides.Load() != 0 || app.mainWindowHidden.Load() {
		t.Fatal("main window hid before the work-card mic reported live")
	}
	if app.SkydiveWorkCardMicLive(token + 1) {
		t.Fatal("wrong token accepted as live")
	}
	if hides.Load() != 0 {
		t.Fatal("wrong token hid the main window")
	}
	if !app.SkydiveWorkCardMicLive(token) {
		t.Fatal("valid live report refused")
	}
	if hides.Load() != 1 || !app.mainWindowHidden.Load() || !skydiveHidMainWindow.Load() {
		t.Fatalf("after live: hides=%d hidden=%v flag=%v, want 1/true/true", hides.Load(), app.mainWindowHidden.Load(), skydiveHidMainWindow.Load())
	}
	if !app.SkydiveWorkCardMicLive(token) || hides.Load() != 1 {
		t.Fatalf("repeated live report hid main again: %d", hides.Load())
	}

	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	drain()
	if reveals.Load() != 1 || app.mainWindowHidden.Load() {
		t.Fatalf("after off: reveals=%d hidden=%v, want 1/false", reveals.Load(), app.mainWindowHidden.Load())
	}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 1 {
		t.Fatalf("second off restored again: %d", reveals.Load())
	}
}

func TestSkydiveWorkMicPreExistingHiddenMainIsNotRestored(t *testing.T) {
	app, _, reveals, _ := setupSkydiveWorkMicTest(t, true)
	token := app.SkydiveClaimWorkCardMic()
	if !app.SkydiveWorkCardMicLive(token) {
		t.Fatal("live refused")
	}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 || !app.mainWindowHidden.Load() {
		t.Fatalf("pre-hidden main window was restored: reveals=%d hidden=%v", reveals.Load(), app.mainWindowHidden.Load())
	}
}

func TestSkydiveWorkMicManualRevealIsNotUndoneAtStop(t *testing.T) {
	app, hides, reveals, _ := setupSkydiveWorkMicTest(t, false)
	token := app.SkydiveClaimWorkCardMic()
	app.SkydiveWorkCardMicLive(token)
	if hides.Load() != 1 {
		t.Fatal("expected Skydive to hide main once")
	}
	// Operator clicked tray Show mid-session: main is already visible.
	app.mainWindowHidden.Store(false)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 {
		t.Fatalf("stop re-revealed an already visible main window: %d", reveals.Load())
	}
}

func TestSkydiveWorkMicShutdownDisarmDoesNotRevealMain(t *testing.T) {
	app, _, reveals, _ := setupSkydiveWorkMicTest(t, false)
	token := app.SkydiveClaimWorkCardMic()
	app.SkydiveWorkCardMicLive(token)
	app.startupSuperseded.Store(true)
	t.Cleanup(func() { app.startupSuperseded.Store(false) })
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 {
		t.Fatalf("shutdown revealed main window: %d", reveals.Load())
	}
}

func TestSkydiveWorkMicTokensRejectStaleReleaseAndLive(t *testing.T) {
	app, _, reveals, _ := setupSkydiveWorkMicTest(t, false)
	t1 := app.SkydiveClaimWorkCardMic()
	t2 := app.SkydiveClaimWorkCardMic()
	if t1 <= 0 || t2 <= t1 {
		t.Fatalf("tokens not increasing: %d then %d", t1, t2)
	}
	app.SkydiveReleaseWorkCardMic(t1)
	app.SkydiveWorkCardMicLive(t1)
	if st := skydiveStatusSnapshot(); st["mic_owner"] != skydiveMicOwnerWorkCard {
		t.Fatalf("stale release/live changed owner: %v", st["mic_owner"])
	}
	app.SkydiveReleaseWorkCardMic(t2)
	st := skydiveStatusSnapshot()
	if st["mic_owner"] != skydiveMicOwnerRail || !st["armed"].(bool) {
		t.Fatalf("valid release did not return owner to rail: %v", st["mic_owner"])
	}
	if reveals.Load() != 0 {
		t.Fatalf("rail fallback while main was visible revealed main: %d", reveals.Load())
	}
}

func TestSkydiveWorkMicReleaseRestoresHiddenMainForRail(t *testing.T) {
	app, _, reveals, _ := setupSkydiveWorkMicTest(t, false)
	token := app.SkydiveClaimWorkCardMic()
	app.SkydiveWorkCardMicLive(token)
	// Card stops owning capture unexpectedly while the session stays armed:
	// ownership returns to rail and the hidden main window comes back.
	app.SkydiveReleaseWorkCardMic(token)
	if reveals.Load() != 1 || app.mainWindowHidden.Load() {
		t.Fatalf("release did not restore main for rail capture: reveals=%d hidden=%v", reveals.Load(), app.mainWindowHidden.Load())
	}
	if st := skydiveStatusSnapshot(); st["mic_owner"] != skydiveMicOwnerRail {
		t.Fatalf("mic_owner after release = %v, want rail", st["mic_owner"])
	}
}

func TestSkydiveWorkCardMicFailedDisarmsWithPersistentReason(t *testing.T) {
	app, _, _, _ := setupSkydiveWorkMicTest(t, false)
	var emitted []map[string]any
	app.testEmit = func(name string, data ...interface{}) {
		if name == "skydive:status" && len(data) > 0 {
			if m, ok := data[0].(map[string]any); ok {
				emitted = append(emitted, m)
			}
		}
	}
	token := app.SkydiveClaimWorkCardMic()
	app.SkydiveWorkCardMicLive(token)

	st, err := app.SkydiveWorkCardMicFailed("麦克风已断开，Skydive 已关闭")
	if err != nil {
		t.Fatal(err)
	}
	if st["phase"] != "off" || st["armed"] != false || st["mic_error"] != "麦克风已断开，Skydive 已关闭" || st["mic_owner"] != skydiveMicOwnerRail {
		t.Fatalf("failed status = %#v", st)
	}
	foundEmit := false
	for _, m := range emitted {
		if m["mic_error"] == "麦克风已断开，Skydive 已关闭" && m["phase"] == "off" {
			foundEmit = true
		}
	}
	if !foundEmit {
		t.Fatalf("no emitted skydive:status carried mic_error: %#v", emitted)
	}
	if skydiveWorkCardNativeShown.Load() {
		t.Fatal("card still logically native-shown after off status")
	}

	// A later manual disarm clears the old mic error; a fresh arm also clears it.
	_, _ = skydiveDisarmCore(skydiveReasonDisarmed, app)
	if st := skydiveStatusSnapshot(); st["mic_error"] != "" {
		t.Fatalf("manual disarm kept stale mic_error: %v", st["mic_error"])
	}
}

func TestSkydiveWorkMicLiveRequiresCurrentTokenAtHandoff(t *testing.T) {
	app, hides, _, _ := setupSkydiveWorkMicTest(t, false)
	t1 := app.SkydiveClaimWorkCardMic()
	t2 := app.SkydiveClaimWorkCardMic()
	// Even inside the handoff helper itself, an older token cannot hide main
	// for the newer claim's session.
	app.hideMainWindowForSkydive(t1)
	if hides.Load() != 0 || app.mainWindowHidden.Load() {
		t.Fatalf("stale token hid main inside handoff: hides=%d", hides.Load())
	}
	app.hideMainWindowForSkydive(t2)
	if hides.Load() != 1 {
		t.Fatalf("current token did not hide main in handoff: hides=%d", hides.Load())
	}
}

func TestSkydiveWorkMicLiveRefusesHiddenCard(t *testing.T) {
	app, hides, _, _ := setupSkydiveWorkMicTest(t, false)
	token := app.SkydiveClaimWorkCardMic()
	skydiveWorkSetShown(false)
	if app.SkydiveWorkCardMicLive(token) {
		t.Fatal("live accepted for a card that is not natively shown")
	}
	if hides.Load() != 0 || app.mainWindowHidden.Load() {
		t.Fatalf("hidden card caused a main hide: hides=%d", hides.Load())
	}
}

func TestSkydiveWorkMicFailureCheckedDisarmRejectsStaleEpoch(t *testing.T) {
	app, _, _, _ := setupSkydiveWorkMicTest(t, false)
	skydiveRT.mu.Lock()
	skydiveRT.epoch = 500
	skydiveRT.armed = true
	skydiveRT.micError = ""
	skydiveRT.mu.Unlock()

	// Session 500 already ended and session 501 re-armed before session 500's
	// delayed mic failure reached the disarm critical section.
	skydiveRT.mu.Lock()
	skydiveRT.epoch = 501
	skydiveRT.mu.Unlock()
	st, inFlight, disarmed := skydiveDisarmCoreChecked(skydiveReasonMicFailed, app, 500, "旧会话麦克风断开")
	if disarmed || inFlight != 0 {
		t.Fatalf("stale epoch disarmed live session: disarmed=%v inFlight=%d", disarmed, inFlight)
	}
	if st["armed"] != true || st["phase"] != "on" || st["mic_error"] != "" {
		t.Fatalf("stale failure modified new session status: %#v", st)
	}
	skydiveRT.mu.Lock()
	stillArmed, errText := skydiveRT.armed, skydiveRT.micError
	skydiveRT.mu.Unlock()
	if !stillArmed || errText != "" {
		t.Fatalf("stale failure left side effects: armed=%v err=%q", stillArmed, errText)
	}
}

func TestSkydiveWorkMicCaptureMaskMasksOnlyCardIntersection(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	green := color.RGBA{R: 10, G: 220, B: 40, A: 255}
	img.SetRGBA(5, 5, green)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngB64 := base64.StdEncoding.EncodeToString(buf.Bytes())

	prevRectFn := skydiveWorkCardScreenRectFn
	skydiveWorkCardScreenRectFn = func() (int, int, int, int, bool) { return 120, 215, 20, 30, true }
	t.Cleanup(func() { skydiveWorkCardScreenRectFn = prevRectFn })
	skydiveWorkCardNativeShown.Store(true)
	t.Cleanup(func() { skydiveWorkCardNativeShown.Store(false) })

	meta := computeruse.ScreenMeta{}
	computeruse.ApplyDisplayGeometry(&meta, 100, 200, 100, 100, 100, 100)
	masked, ok := maskWorkCardInCapture(pngB64, meta)
	if !ok {
		t.Fatal("intersecting card was not masked")
	}
	raw, err := base64.StdEncoding.DecodeString(masked)
	if err != nil {
		t.Fatal(err)
	}
	out, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.RGBAModel.Convert(out.At(25, 20)).(color.RGBA); got != skydiveWorkMaskColor {
		t.Fatalf("card area pixel = %+v, want mask color %+v", got, skydiveWorkMaskColor)
	}
	if got := color.RGBAModel.Convert(out.At(5, 5)).(color.RGBA); got != green {
		t.Fatalf("outside pixel changed to %+v", got)
	}

	// A card outside the captured region leaves the original PNG untouched.
	skydiveWorkCardScreenRectFn = func() (int, int, int, int, bool) { return 500, 500, 20, 30, true }
	if _, ok := maskWorkCardInCapture(pngB64, meta); ok {
		t.Fatal("disjoint card produced a modified image")
	}
	skydiveWorkCardScreenRectFn = func() (int, int, int, int, bool) { return 120, 215, 20, 30, true }
	skydiveWorkCardNativeShown.Store(false)
	if _, ok := maskWorkCardInCapture(pngB64, meta); ok {
		t.Fatal("hidden card masked an image")
	}
}
