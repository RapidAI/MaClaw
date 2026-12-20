package guiapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestSkydiveWorkCardOriginCentersOverMain(t *testing.T) {
	// A 1600x900 main window at (100, 80) centers a 360x216 card at its
	// middle.
	x, y := skydiveWorkOrigin(100, 80, 1600, 900, 360, 216)
	if x != 100+(1600-360)/2 {
		t.Fatalf("x = %d, want %d", x, 100+(1600-360)/2)
	}
	if y != 80+(900-216)/2 {
		t.Fatalf("y = %d, want %d", y, 80+(900-216)/2)
	}
	// A main window smaller than the card clamps to its origin instead of
	// going negative.
	x, y = skydiveWorkOrigin(500, 400, 200, 150, 360, 216)
	if x != 500 || y != 400 {
		t.Fatalf("clamped origin = (%d,%d), want (500,400)", x, y)
	}
}

// The card centers on the WHOLE GUI window, not on the central content
// column: with a 64px rail + 339px task sidebar on the left, the card's
// center must still be the window's geometric center — centering on the
// content column alone would sit half a sidebar to the right of it.
func TestSkydiveWorkCardOriginCentersOnWholeWindowNotContentColumn(t *testing.T) {
	const (
		mainX, mainY = 120, 60
		mainW, mainH = 1600, 900
		cardW, cardH = 360, 216
	)
	x, y := skydiveWorkOrigin(mainX, mainY, mainW, mainH, cardW, cardH)
	if cardCenterX, want := x+cardW/2, mainX+mainW/2; cardCenterX != want {
		t.Fatalf("card center x = %d, want whole-window center %d", cardCenterX, want)
	}
	if cardCenterY, want := y+cardH/2, mainY+mainH/2; cardCenterY != want {
		t.Fatalf("card center y = %d, want whole-window center %d", cardCenterY, want)
	}
}

func TestSkydiveWorkCardFollowsWorkingPhasesOnly(t *testing.T) {
	for _, tc := range []struct {
		phase string
		want  bool
	}{
		{"off", false},
		{"arming", false},
		{"on", true},
		{"acting", true},
		{"", false},
		{"paused", false},
	} {
		if got := skydiveWorkPhaseVisible(tc.phase); got != tc.want {
			t.Fatalf("phase %q visible = %v, want %v", tc.phase, got, tc.want)
		}
	}
}

// skydiveWorkTestArm plants the armed pipeline state the show task's live
// recheck reads, and cleans it up afterwards.
func skydiveWorkTestArm(t *testing.T, armed bool) {
	t.Helper()
	skydiveRT.mu.Lock()
	prev := skydiveRT.armed
	skydiveRT.armed = armed
	skydiveRT.mu.Unlock()
	t.Cleanup(func() {
		skydiveRT.mu.Lock()
		skydiveRT.armed = prev
		skydiveRT.mu.Unlock()
	})
}

// skydiveWorkTestResetState resets every flag the funnel reads; each funnel
// test starts from a pristine card state.
func skydiveWorkTestResetState(t *testing.T, win *application.WebviewWindow, ready bool) {
	t.Helper()
	skydiveWorkMu.Lock()
	skydiveWorkWin = win
	skydiveWorkCardShown = false
	skydiveWorkCardWanted = false
	skydiveWorkCardReady = ready
	skydiveWorkCardPending = false
	skydiveWorkMu.Unlock()
	t.Cleanup(func() {
		skydiveWorkMu.Lock()
		skydiveWorkWin = nil
		skydiveWorkCardShown = false
		skydiveWorkCardWanted = false
		skydiveWorkCardReady = false
		skydiveWorkCardPending = false
		skydiveWorkMu.Unlock()
	})
}

func TestSkydiveWorkWindowSyncShowsAndHidesOnPhase(t *testing.T) {
	prevShow, prevHide := skydiveShowWorkCard, skydiveHideWorkCard
	prevShowFn, prevHideFn := skydiveWorkShowWindowFn, skydiveWorkHideWindowFn
	t.Cleanup(func() {
		skydiveShowWorkCard, skydiveHideWorkCard = prevShow, prevHide
		skydiveWorkShowWindowFn, skydiveWorkHideWindowFn = prevShowFn, prevHideFn
	})

	var nativeShows, wailsShows, wailsHides atomic.Int32
	skydiveShowWorkCard = func() { nativeShows.Add(1) }
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) { wailsShows.Add(1) }
	skydiveWorkHideWindowFn = func(*application.WebviewWindow) { wailsHides.Add(1) }
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, true)
	skydiveWorkTestArm(t, true)

	app := &App{}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkCounter(t, &wailsShows, 1)
	if n := nativeShows.Load(); n != 1 {
		t.Fatalf("native show calls = %d, want 1", n)
	}
	skydiveWorkMu.Lock()
	shown := skydiveWorkCardShown
	skydiveWorkMu.Unlock()
	if !shown {
		t.Fatal("card not marked shown after phase=on")
	}

	// on→acting keeps the card: the window state must not flip.
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "acting"})
	if n := wailsHides.Load(); n != 0 {
		t.Fatalf("hides = %d after acting, want 0", n)
	}
	if n := wailsShows.Load(); n != 1 {
		t.Fatalf("shows = %d after acting, want 1 (no re-show)", n)
	}

	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	waitForSkydiveWorkCounter(t, &wailsHides, 1)
	skydiveWorkMu.Lock()
	shown = skydiveWorkCardShown
	skydiveWorkMu.Unlock()
	if shown {
		t.Fatal("card still marked shown after phase=off")
	}
}

// A fast stop→re-arm must not strand the card: the hide task may still be
// queued when status(on) arrives, so the funnel dedups on the INTENT
// (skydiveWorkCardWanted), never on the shown flag — quiet listening emits
// no further status to bring a wrongly-hidden card back.
func TestSkydiveWorkFunnelSurvivesFastStopRearm(t *testing.T) {
	prevShow, prevHide := skydiveShowWorkCard, skydiveHideWorkCard
	prevShowFn, prevHideFn := skydiveWorkShowWindowFn, skydiveWorkHideWindowFn
	t.Cleanup(func() {
		skydiveShowWorkCard, skydiveHideWorkCard = prevShow, prevHide
		skydiveWorkShowWindowFn, skydiveWorkHideWindowFn = prevShowFn, prevHideFn
	})

	var wailsShows, wailsHides atomic.Int32
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) { wailsShows.Add(1) }
	skydiveWorkHideWindowFn = func(*application.WebviewWindow) { wailsHides.Add(1) }
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, true)
	skydiveWorkTestArm(t, true)

	app := &App{}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkCounter(t, &wailsShows, 1)
	// Stop and re-arm back to back — no waiting for the hide task to run.
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "off"})
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkCounter(t, &wailsShows, 2)
	waitForSkydiveWorkFlag(t, func() bool {
		skydiveWorkMu.Lock()
		defer skydiveWorkMu.Unlock()
		return skydiveWorkCardShown
	})
	skydiveWorkMu.Lock()
	shown, pending := skydiveWorkCardShown, skydiveWorkCardPending
	skydiveWorkMu.Unlock()
	if !shown || pending {
		t.Fatalf("after stop→re-arm: shown=%v pending=%v, want shown=true pending=false", shown, pending)
	}
}

// A show task that loses the race against a stop (window creation takes
// seconds; the disarm status de-duped away because shown was still false)
// must not pop the card into an idle session.
func TestSkydiveWorkShowTaskBailsWhenDisarmed(t *testing.T) {
	prevShow, prevHide := skydiveShowWorkCard, skydiveHideWorkCard
	prevShowFn := skydiveWorkShowWindowFn
	t.Cleanup(func() {
		skydiveShowWorkCard, skydiveHideWorkCard = prevShow, prevHide
		skydiveWorkShowWindowFn = prevShowFn
	})

	var nativeShows, wailsShows atomic.Int32
	skydiveShowWorkCard = func() { nativeShows.Add(1) }
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) { wailsShows.Add(1) }
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, true)
	skydiveWorkTestArm(t, false)

	app := &App{}
	app.showSkydiveWorkCardTask()
	if n := nativeShows.Load(); n != 0 {
		t.Fatalf("native shows = %d, want 0 (skydive is off)", n)
	}
	skydiveWorkMu.Lock()
	shown, pending := skydiveWorkCardShown, skydiveWorkCardPending
	skydiveWorkMu.Unlock()
	if shown || pending {
		t.Fatalf("shown=%v pending=%v, want both false", shown, pending)
	}
}

// A card created before the webview painted waits for runtime-ready: the
// pending show flushes from the ready callback.
func TestSkydiveWorkShowWaitsForRuntimeReady(t *testing.T) {
	prevShow, prevShowFn := skydiveShowWorkCard, skydiveWorkShowWindowFn
	t.Cleanup(func() {
		skydiveShowWorkCard, skydiveWorkShowWindowFn = prevShow, prevShowFn
	})

	var nativeShows, wailsShows atomic.Int32
	skydiveShowWorkCard = func() { nativeShows.Add(1) }
	skydiveWorkShowWindowFn = func(*application.WebviewWindow) { wailsShows.Add(1) }
	skydiveWorkTestResetState(t, &application.WebviewWindow{}, false)
	skydiveWorkTestArm(t, true)

	app := &App{}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	// The task runs on the serial queue and parks on the ready gate.
	waitForSkydiveWorkFlag(t, func() bool {
		skydiveWorkMu.Lock()
		defer skydiveWorkMu.Unlock()
		return skydiveWorkCardPending
	})
	if n := nativeShows.Load(); n != 0 {
		t.Fatalf("native shows = %d before ready, want 0", n)
	}

	// The webview finished: the ready path re-runs the show task (this is
	// what the WindowRuntimeReady callback enqueues).
	skydiveWorkMu.Lock()
	skydiveWorkCardReady = true
	skydiveWorkMu.Unlock()
	app.showSkydiveWorkCardTask()
	waitForSkydiveWorkCounter(t, &wailsShows, 1)
	if n := nativeShows.Load(); n != 1 {
		t.Fatalf("native shows = %d after ready, want 1", n)
	}
	skydiveWorkMu.Lock()
	shown, pending := skydiveWorkCardShown, skydiveWorkCardPending
	skydiveWorkMu.Unlock()
	if !shown || pending {
		t.Fatalf("after ready flush: shown=%v pending=%v, want shown=true pending=false", shown, pending)
	}
}

// The screen-work seam (captures and physical input dispatches) hides the
// card only when it is visible, so a card the operator stopped mid-action is
// never resurrected by a restore.
func TestSkydiveCaptureSeamRestoresOnlyAShownCard(t *testing.T) {
	prevShow, prevHide := skydiveShowWorkCard, skydiveHideWorkCard
	t.Cleanup(func() { skydiveShowWorkCard, skydiveHideWorkCard = prevShow, prevHide })

	var hidden, shown atomic.Int32
	skydiveShowWorkCard = func() { shown.Add(1) }
	skydiveHideWorkCard = func() { hidden.Add(1) }

	skydiveWorkMu.Lock()
	skydiveWorkCardShown = false
	skydiveWorkMu.Unlock()
	skydiveHideWorkCardForScreenWork()
	skydiveRestoreWorkCardAfterScreenWork()
	if hidden.Load() != 0 || shown.Load() != 0 {
		t.Fatalf("hidden=%d shown=%d, want both 0 (card was not visible)", hidden.Load(), shown.Load())
	}

	skydiveWorkMu.Lock()
	skydiveWorkCardShown = true
	skydiveWorkMu.Unlock()
	skydiveHideWorkCardForScreenWork()
	if hidden.Load() != 1 {
		t.Fatalf("hidden = %d, want 1", hidden.Load())
	}
	skydiveRestoreWorkCardAfterScreenWork()
	if shown.Load() != 1 {
		t.Fatalf("shown = %d, want 1", shown.Load())
	}
}

// SkydiveHearPartial broadcasts every heard partial on skydive:partial so
// the work card can mirror the transcript without running its own capture.
func TestSkydiveHearPartialEmitsTheWorkCardEvent(t *testing.T) {
	app := skydiveV6Arm(t)
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return skydiveToolCall{Tool: "none"}, nil
	}
	var texts []string
	app.testEmit = func(name string, data ...interface{}) {
		if name != "skydive:partial" || len(data) == 0 {
			return
		}
		m, ok := data[0].(map[string]any)
		if !ok {
			return
		}
		if v, ok := m["text"].(string); ok {
			texts = append(texts, v)
		}
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatalf("SkydiveHearPartial: %v", err)
	}
	skydiveWaitFor(t, 3*time.Second, skydiveIdleForTest, "worker did not park")
	if len(texts) != 1 || texts[0] != "打开记事本" {
		t.Fatalf("emitted partials = %v, want [打开记事本]", texts)
	}

	// The off error path must not emit.
	skydiveRT.mu.Lock()
	skydiveRT.armed = false
	skydiveRT.mu.Unlock()
	if err := app.SkydiveHearPartial("第二条"); err == nil {
		t.Fatal("expected the skydive-is-off error")
	}
	if len(texts) != 1 {
		t.Fatalf("emitted partials after off = %v, want no new emission", texts)
	}
}

// The status payload carries the freshest heard text so the card, mounting
// mid-listening, renders the current sentence without waiting for the next
// partial.
func TestSkydiveStatusPayloadCarriesTheUtterance(t *testing.T) {
	skydiveRT.mu.Lock()
	skydiveRT.utterance = "把这份表格另存到桌面"
	st := skydiveStatusLocked()
	skydiveRT.mu.Unlock()
	if v, _ := st["utterance"].(string); v != "把这份表格另存到桌面" {
		t.Fatalf("status utterance = %v", st["utterance"])
	}
}

func waitForSkydiveWorkCounter(t *testing.T, counter *atomic.Int32, want int32) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if counter.Load() == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("work card counter never reached %d (now %d)", want, counter.Load())
}

func waitForSkydiveWorkFlag(t *testing.T, check func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if check() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("work card flag never settled")
}

// The shell-injection contract for the card window: the shipped index.html
// receives the assignment marker BEFORE the splash script reads the bare
// token, the splash suppression rides along, and a re-injection is a no-op.
// The bare-token idempotence trap is the one the companion flag shipped
// (2026-12-08): index.html reads `__MACLAW_SKYDIVE_WORK__` itself.
func TestInjectSkydiveWorkBootFlagIntoRealShell(t *testing.T) {
	shell, err := os.ReadFile(filepath.Join("frontend", "index.html"))
	if err != nil {
		t.Fatalf("read frontend/index.html: %v", err)
	}
	if !strings.Contains(string(shell), "__MACLAW_SKYDIVE_WORK__") {
		t.Fatal("the shipped shell no longer reads the skydive token; the injection guard contract is broken")
	}
	got := string(injectSkydiveWorkBootFlag(shell))
	assign := strings.Index(got, skydiveWorkBootFlagMarker)
	if assign < 0 {
		t.Fatal("the shipped shell did not receive the skydive work boot flag")
	}
	read := strings.Index(got, "window.__MACLAW_SKYDIVE_WORK__)")
	if read < 0 {
		t.Fatal("the static splash skydive check is gone from the shell")
	}
	if assign > read {
		t.Fatal("the flag must be set before the shell reads it")
	}
	if !strings.Contains(got, "#maclaw-boot-splash{display:none!important}") {
		t.Fatal("the card shell is missing the boot splash suppression")
	}
	again := string(injectSkydiveWorkBootFlag([]byte(got)))
	if strings.Count(again, skydiveWorkBootFlagMarker) != 1 {
		t.Fatal("injection is not idempotent on the injected shell")
	}
}

// The middleware serves the card window an injected shell while the main
// window keeps passing through untouched.
func TestSkydiveWorkWindowBootMiddlewareInjectsTheCardFlag(t *testing.T) {
	shell, err := os.ReadFile(filepath.Join("frontend", "index.html"))
	if err != nil {
		t.Fatalf("read frontend/index.html: %v", err)
	}
	app := &App{}
	handler := fileCompanionBootMiddleware(app, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(shell)
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("x-wails-window-name", skydiveWorkWindowName)
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), skydiveWorkBootFlagMarker) {
		t.Fatal("card window shell missing the skydive boot flag")
	}
	if strings.Contains(rec.Body.String(), fileCompanionBootFlagMarker) {
		t.Fatal("card window shell must not carry the companion flag")
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.Header.Set("x-wails-window-name", "main")
	handler.ServeHTTP(rec2, req2)
	if strings.Contains(rec2.Body.String(), skydiveWorkBootFlagMarker) {
		t.Fatal("main window shell must not carry the skydive flag")
	}
}

// While the card window is being created (production InvokeSyncs the main
// thread for seconds), nothing else may block on skydiveWorkMu: the status
// funnel, the main-window recenter handler and the capture seam's HWND
// lookup all take it. The mutex used to be held ACROSS the creation and the
// whole Skydive loop stalled with it.
func TestSkydiveWorkWindowCreationDoesNotBlockStatusSync(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	var closeOnce, enterOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(release) }) }
	prevCreate := skydiveWorkCreateFn
	skydiveWorkCreateFn = func(application.WebviewWindowOptions) (*application.WebviewWindow, func(func(*application.WindowEvent))) {
		// The serial queue's show task may enter creation too; only the
		// first entry signals the test.
		enterOnce.Do(func() { close(entered) })
		<-release
		return &application.WebviewWindow{}, func(func(*application.WindowEvent)) {}
	}
	t.Cleanup(func() {
		closeRelease()
		skydiveWorkCreateFn = prevCreate
	})
	skydiveWorkTestResetState(t, nil, false)

	app := &App{}
	ensureDone := make(chan error, 1)
	go func() { ensureDone <- app.ensureSkydiveWorkWindow() }()

	// Wait until the ensure goroutine is actually blocked inside creation —
	// only then does a free status sync prove the mutex was released.
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("ensure never reached window creation")
	}

	syncDone := make(chan struct{})
	go func() {
		app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
		close(syncDone)
	}()
	select {
	case <-syncDone:
	case <-time.After(2 * time.Second):
		t.Fatal("status sync blocked behind in-flight window creation")
	}
	if hwnd := skydiveWorkCardHWND(); hwnd != 0 {
		t.Fatalf("capture seam hwnd during creation = %d, want 0", hwnd)
	}

	closeRelease()
	select {
	case err := <-ensureDone:
		if err != nil {
			t.Fatalf("ensure: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ensure never returned after creation released")
	}
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	skydiveWorkMu.Unlock()
	if win == nil {
		t.Fatal("created window not published")
	}
}

// A failed creation must not strand the intent: skydiveWorkCardWanted stuck
// true with no window made the funnel dedup away every later show for the
// whole session (the card never appeared, silently). The show task logs and
// releases the intent so the next on-status retries.
func TestSkydiveWorkShowTaskReleasesIntentWhenCreationFails(t *testing.T) {
	prevCreate := skydiveWorkCreateFn
	skydiveWorkCreateFn = func(application.WebviewWindowOptions) (*application.WebviewWindow, func(func(*application.WindowEvent))) {
		return nil, nil
	}
	t.Cleanup(func() { skydiveWorkCreateFn = prevCreate })
	skydiveWorkTestResetState(t, nil, false)

	app := &App{}
	app.skydiveWorkWindowSyncStatus(map[string]any{"phase": "on"})
	waitForSkydiveWorkFlag(t, func() bool {
		skydiveWorkMu.Lock()
		defer skydiveWorkMu.Unlock()
		return !skydiveWorkCardWanted
	})
	skydiveWorkMu.Lock()
	shown := skydiveWorkCardShown
	skydiveWorkMu.Unlock()
	if shown {
		t.Fatal("card marked shown without a window")
	}
}
