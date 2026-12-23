package guiapp

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func setupSkydiveMainWindowTest(t *testing.T, initiallyHidden bool) (*App, *atomic.Int32, *atomic.Int32, func() []string, func()) {
	t.Helper()
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, true)
	skydiveWorkTestArm(t, true)
	app := &App{}
	app.mainWindowHidden.Store(initiallyHidden)

	prevHideMain, prevRevealMain := skydiveHideMainWindowFn, skydiveRevealMainWindowFn
	prevShowWin, prevHideWin := skydiveWorkShowWindowFn, skydiveWorkHideWindowFn
	hides, reveals := &atomic.Int32{}, &atomic.Int32{}
	var orderMu sync.Mutex
	var order []string
	appendOrder := func(s string) {
		orderMu.Lock()
		order = append(order, s)
		orderMu.Unlock()
	}
	skydiveHideMainWindowFn = func(a *App) { hides.Add(1); a.mainWindowHidden.Store(true); appendOrder("main-hide") }
	skydiveRevealMainWindowFn = func(a *App) { reveals.Add(1); a.mainWindowHidden.Store(false); appendOrder("main-show") }
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) { appendOrder("card-show") }
	skydiveWorkHideWindowFn = func(*application.WebviewWindow) { appendOrder("card-hide") }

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
		skydiveHideMainWindowFn, skydiveRevealMainWindowFn = prevHideMain, prevRevealMain
		skydiveWorkShowWindowFn, skydiveWorkHideWindowFn = prevShowWin, prevHideWin
	})
	return app, hides, reveals, func() []string {
		orderMu.Lock()
		defer orderMu.Unlock()
		out := make([]string, len(order))
		copy(out, order)
		return out
	}, drain
}

func TestSkydiveWorkMainWindowHidesAfterCardShowAndRestoresOnOff(t *testing.T) {
	app, hides, reveals, snapshot, drain := setupSkydiveMainWindowTest(t, false)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	drain()
	got := snapshot()
	if len(got) < 2 || got[0] != "card-show" || got[1] != "main-hide" {
		t.Fatalf("expected card shown before main hidden, order = %v", got)
	}
	if hides.Load() != 1 || !app.mainWindowHidden.Load() || !skydiveHidMainWindow.Load() {
		t.Fatalf("after show: hides=%d mainHidden=%v skydiveHid=%v", hides.Load(), app.mainWindowHidden.Load(), skydiveHidMainWindow.Load())
	}

	// on→acting is the same working intent: nothing re-shows or re-hides.
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "acting"})
	drain()
	if hides.Load() != 1 {
		t.Fatalf("acting re-hid main: %d", hides.Load())
	}
	// Stop returns the main window and hides the card; a second off is a no-op.
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 1 || app.mainWindowHidden.Load() {
		t.Fatalf("after off reveals=%d mainHidden=%v, want 1/false", reveals.Load(), app.mainWindowHidden.Load())
	}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	drain()
	got = snapshot()
	if got[len(got)-1] != "card-hide" || hides.Load() != 1 || reveals.Load() != 1 {
		t.Fatalf("after stop: order=%v hides=%d reveals=%d", got, hides.Load(), reveals.Load())
	}
}

func TestSkydiveWorkMainWindowPreExistingHiddenNotRestored(t *testing.T) {
	app, hides, reveals, _, drain := setupSkydiveMainWindowTest(t, true)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	drain()
	if hides.Load() != 0 {
		t.Fatalf("pre-hidden main window was hidden by Skydive: %d", hides.Load())
	}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 || !app.mainWindowHidden.Load() {
		t.Fatalf("pre-hidden main window was restored: reveals=%d hidden=%v", reveals.Load(), app.mainWindowHidden.Load())
	}
}

func TestSkydiveWorkMainWindowOperatorRevealNotUndoneAtStop(t *testing.T) {
	app, hides, reveals, _, _ := setupSkydiveMainWindowTest(t, false)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkFlag(t, func() bool { return hides.Load() == 1 })
	// Operator explicitly reveals main via tray mid-session.
	app.mainWindowHidden.Store(false)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 {
		t.Fatalf("stop re-revealed an already visible main window: %d", reveals.Load())
	}
}

func TestSkydiveWorkMainWindowShutdownDoesNotReveal(t *testing.T) {
	app, hides, reveals, _, _ := setupSkydiveMainWindowTest(t, false)
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkFlag(t, func() bool { return hides.Load() == 1 })
	app.startupSuperseded.Store(true)
	t.Cleanup(func() { app.startupSuperseded.Store(false) })
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	if reveals.Load() != 0 {
		t.Fatalf("shutdown revealed main window: %d", reveals.Load())
	}
}

func TestSkydiveMainWindowKeepingCaptureUsesHideKeepRendering(t *testing.T) {
	prevMainWin := wails3MainWindow
	prevSeam := skydiveMainHideKeepRenderingFn
	prevTray := UpdateTrayVisibility
	t.Cleanup(func() {
		wails3MainWindow = prevMainWin
		skydiveMainHideKeepRenderingFn = prevSeam
		UpdateTrayVisibility = prevTray
	})
	dummy := &application.WebviewWindow{}
	wails3MainWindow = dummy
	keepCalls := 0
	seenWin := (*application.WebviewWindow)(nil)
	skydiveMainHideKeepRenderingFn = func(win *application.WebviewWindow) { keepCalls++; seenWin = win }
	trayVisible, trayCalls := true, 0
	UpdateTrayVisibility = func(v bool) { trayCalls++; trayVisible = v }

	app := &App{} // no processHooks override: production wails3 path
	app.hideMainWindowKeepingCapture()
	if keepCalls != 1 || seenWin != dummy {
		t.Fatalf("HideKeepRendering calls=%d win=%p, want 1/%p", keepCalls, seenWin, dummy)
	}
	if !app.mainWindowHidden.Load() {
		t.Fatal("mainWindowHidden flag not set")
	}
	if trayCalls != 1 || trayVisible {
		t.Fatalf("tray visibility updates = %d last=%v, want 1/false", trayCalls, trayVisible)
	}
}

func TestSkydiveDisarmResetsEarlyPCMRequestSequence(t *testing.T) {
	skydiveEarlyReqSeq.Store(42)
	t.Cleanup(func() { skydiveEarlyReqSeq.Store(0) })
	_, _ = skydiveDisarmCore(skydiveReasonDisarmed, nil)
	if skydiveEarlyReqSeq.Load() != 0 {
		t.Fatalf("disarm left early req seq = %d, want 0", skydiveEarlyReqSeq.Load())
	}
}

func TestSkydiveWorkCaptureMaskOnlyCardIntersection(t *testing.T) {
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
