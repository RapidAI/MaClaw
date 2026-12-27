package guiapp

import (
	"bytes"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// While Skydive is working (listening or acting) it usually operates ANOTHER
// application's window, so the MaClaw workbench — and the rail panel with it —
// sits behind that app and the operator loses every piece of feedback but the
// cursor circle. The work card is a small frameless always-on-top window that
// mirrors the panel state (chip, waveform, heard text, action caption, stop
// hint) and is centered over the MAIN window so it lands where the operator
// expects. It never takes keyboard focus: Skydive's target window must keep
// it, so the card is WS_EX_NOACTIVATE and shows with SW_SHOWNA.

const (
	skydiveWorkWindowName = "skydive-work"
	// DIP sizes; wails3 positions are DIP on every platform.
	//
	// The card is FULL-BLEED since the 2026-12-21 redesign: .skydive-work
	// owns the whole window (no inset mat — the old fixed light mat was a
	// glaring ring around a dark card), so the height is the card's tallest
	// natural state plus slack. Measured at 440 CSS width in
	// skydive-work-preview.html: arming 218, plain listening 258, acting
	// 263, and the worst case — a two-transcript-row sentence under the
	// 你说的 overline AND a two-line action caption — 329. All line heights
	// and line clamps are fixed CSS, so 329 is deterministic; 340 = 329 + 11
	// slack, and .skydive-work__card hides overflow (a shorter state gets
	// balanced air, never a scrollbar).
	skydiveWorkCardWidth  = 440
	skydiveWorkCardHeight = 340
	// G5 mini-bar: the compact fold of the work card, shown instead
	// of the full card when the L0 preference asks for it. 380x64
	// carries the two-row layout (status rail + one live line beside
	// the 72px wave column) — the mini fold still shows what was
	// heard / what Skydive is doing, ellipsized to one line.
	skydiveWorkCompactWidth  = 380
	skydiveWorkCompactHeight = 64

	// skydiveWorkPrewarmDelay postpones the startup warm-up slightly after the
	// main React bundle loads so it does not compete with the main window's
	// first paint/env-check; opening the Skydive panel warms the card
	// immediately (SkydivePrewarmWorkWindow) if the operator gets there first.
	skydiveWorkPrewarmDelay = 1500 * time.Millisecond
)

var (
	skydiveWorkCompactMu      sync.Mutex
	skydiveWorkCompact        = true
	skydiveWorkCompactApplied *bool
	skydiveWorkMu             sync.Mutex
	skydiveWorkWin            *application.WebviewWindow
	skydiveWorkHWND           uintptr
	// skydiveWorkCardShown is the LOGICAL visibility, written only by the
	// executed show/hide tasks: the capture seam restores from it, so a card
	// the operator already stopped is never resurrected around a
	// screenshot.
	skydiveWorkCardShown bool
	// skydiveWorkCardNativeShown mirrors the card's on-screen state for the
	// screenshot exclusion/mask path without taking skydiveWorkMu.
	skydiveWorkCardNativeShown atomic.Bool
	// skydiveWorkCardWanted is the funnel's latest INTENT, written
	// synchronously with the status stream. Deduping on shown instead
	// raced a fast stop→re-arm: the hide task queued but had not run, the
	// status(on) de-duped against stale shown=true, the hide then executed
	// — and quiet listening emits no further status to bring the card
	// back.
	skydiveWorkCardWanted bool
	// skydiveWorkCardReady gates the first show on WindowRuntimeReady —
	// showing an un-navigated frameless window paints an empty gray card.
	skydiveWorkCardReady    bool
	skydiveWorkCardPending  bool
	skydiveWorkPolishedOnce bool
	// skydiveWorkUserDragged records that the operator manually dragged the
	// work card to a preferred spot, so placeSkydiveWorkWindow preserves that
	// position instead of snapping it back over the center.
	skydiveWorkUserDragged bool
)

var skydivePolishWorkCard = func(_ uintptr) {}

// Wails window seams. A test's dummy window must not reach the wails
// globals (Show reads globalApplication and would dereference a nil app),
// so the funnel goes through these indirections. ShowNoActivate both makes
// the WebView controller visible and keeps keyboard focus on the operated app.
var (
	skydiveWorkShowWindowFn = func(win *application.WebviewWindow) { win.ShowNoActivate() }
	skydiveWorkHideWindowFn = func(win *application.WebviewWindow) { win.Hide() }
	// skydiveWorkCreateFn is the creation step itself. Production wraps the
	// wails manager (its NewWithOptions InvokeSyncs the main thread and takes
	// seconds); a test swaps this in to block the choreography without
	// touching the wails globals. The second return registers the
	// runtime-ready listener on the created window (a zero-value dummy must
	// not reach OnWindowEvent). nil = production path.
	skydiveWorkCreateFn func(opts application.WebviewWindowOptions) (*application.WebviewWindow, func(func(*application.WindowEvent)))
)

// skydiveWorkOrigin centers a card of cardW×cardH over a main window at
// mainX,mainY sized mainW×mainH, clamped so the card never leaves the main
// window's screen edge.
// G3 placement modes, chosen in the L0 panel before arming and
// fixed for the session (the mode is read once at show time).
const (
	skydiveWorkPositionBottomRight = "bottom_right"
	skydiveWorkPositionCenter      = "center"
	skydiveWorkPositionFollow      = "follow"
	skydiveWorkPositionTopRight    = "top_right"
)

var (
	skydiveWorkPositionMu   sync.Mutex
	skydiveWorkPositionMode = skydiveWorkPositionTopRight
)

// SkydiveSetWorkCardPositionMode is the L0 panel's binding for the G3
// placement preference. Unknown modes are rejected so a stale frontend
// cannot silently pin the card somewhere unintended.
func (a *App) SkydiveSetWorkCardPositionMode(mode string) error {
	// Placement is fixed for the session: the L0 panel decides before
	// arming, so a change mid-session must not move the live card.
	if skydiveWorkArmedNow() {
		return errors.New("skydive is armed; work-card position is fixed for this session")
	}
	switch mode {
	case skydiveWorkPositionBottomRight, skydiveWorkPositionCenter, skydiveWorkPositionFollow, skydiveWorkPositionTopRight:
	default:
		return errors.New("unknown skydive work-card position mode: " + mode)
	}
	skydiveWorkPositionMu.Lock()
	skydiveWorkPositionMode = mode
	skydiveWorkPositionMu.Unlock()
	skydiveWorkMu.Lock()
	skydiveWorkUserDragged = false
	skydiveWorkMu.Unlock()
	return nil
}

// SkydiveMoveWorkCard shifts the floating work card by (dx, dy) DIPs when the
// operator drags it with the mouse, without activating the card window.
func (a *App) SkydiveMoveWorkCard(dx, dy int) {
	if dx == 0 && dy == 0 {
		return
	}
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	hwnd := skydiveWorkHWND
	skydiveWorkUserDragged = true
	skydiveWorkMu.Unlock()
	// Dragging the Skydive work card moves the mouse intentionally; clear the
	// takeover pointer anchor so the next voice click is not blocked by
	// pointer_moved.
	skydiveRT.mu.Lock()
	skydiveRT.pointerBaseSet = false
	skydiveRT.mu.Unlock()
	if hwnd != 0 {
		_, _, scale, ok := skydivePrimaryScreenSizeFn()
		if !ok || scale <= 0 {
			scale = 1
		}
		px := int(float64(dx) * scale)
		py := int(float64(dy) * scale)
		if px == 0 && dx != 0 {
			px = dx
		}
		if py == 0 && dy != 0 {
			py = dy
		}
		if skydiveWorkMoveNative(hwnd, px, py) {
			return
		}
	}
	if win != nil {
		x, y := win.Position()
		win.SetPosition(x+dx, y+dy)
	}
}

// skydiveWorkCardSize is the card's DIP size for a compactness
// preference: full card or the G5 mini-bar.
func skydiveWorkCardSize(compact bool) (w, h int) {
	if compact {
		return skydiveWorkCompactWidth, skydiveWorkCompactHeight
	}
	return skydiveWorkCardWidth, skydiveWorkCardHeight
}

// SkydiveSetWorkCardCompact is the L0 panel's binding for the G5
// mini-bar preference. It takes effect on the next show (the card is
// resized when the preference differs from the applied size).
func (a *App) SkydiveSetWorkCardCompact(compact bool) error {
	if skydiveWorkArmedNow() {
		return errors.New("skydive is armed; work-card compact is fixed for this session")
	}
	skydiveWorkCompactMu.Lock()
	skydiveWorkCompact = compact
	skydiveWorkCompactMu.Unlock()
	return nil
}

func skydiveWorkCompactGet() bool {
	skydiveWorkCompactMu.Lock()
	defer skydiveWorkCompactMu.Unlock()
	return skydiveWorkCompact
}

// skydiveWorkApplySizeFn resizes the card window; a seam so tests do
// not reach the wails globals.
var skydiveWorkApplySizeFn = func(win *application.WebviewWindow, w, h int) { win.SetSize(w, h) }

// skydiveWorkApplySize resizes the card when the compact preference
// differs from the size last applied.
func skydiveWorkApplySize(win *application.WebviewWindow) {
	if win == nil {
		return
	}
	want := skydiveWorkCompactGet()
	skydiveWorkCompactMu.Lock()
	applied := skydiveWorkCompactApplied
	skydiveWorkCompactApplied = &want
	skydiveWorkCompactMu.Unlock()
	if applied != nil && *applied == want {
		return
	}
	w, h := skydiveWorkCardSize(want)
	skydiveWorkApplySizeFn(win, w, h)
}

func skydiveWorkPositionModeGet() string {
	skydiveWorkPositionMu.Lock()
	defer skydiveWorkPositionMu.Unlock()
	return skydiveWorkPositionMode
}

// skydiveForegroundRectFn / skydivePrimaryScreenSizeFn are the G3
// platform seams: the foreground rect (physical pixels) and the
// primary screen size in DIP (wails3 positions are DIP). Tests stub
// both; production reads GetWindowRect and the primary monitor.
var (
	skydiveForegroundRectFn    = skydiveForegroundWindowRect
	skydivePrimaryScreenSizeFn = func() (w, h int, scale float64, ok bool) {
		if runningWails3App == nil {
			return 0, 0, 1, false
		}
		screens := runningWails3App.Screen.GetAll()
		if len(screens) == 0 || screens[0].Size.Width <= 0 || screens[0].Size.Height <= 0 {
			return 0, 0, 1, false
		}
		if screens[0].ScaleFactor <= 0 {
			return screens[0].Size.Width, screens[0].Size.Height, 1, true
		}
		return screens[0].Size.Width, screens[0].Size.Height, float64(screens[0].ScaleFactor), true
	}
)

// skydiveWorkPlacement decides where the card goes for a mode from the
// available rects. It is pure: the caller supplies the foreground
// rect (nil when the probe failed), the primary screen size, and the
// main window rect. "follow" and "top_right" fall back to centering
// over the main window when their own input is unavailable, so a
// failed probe never strands the card off-screen. mainW/mainH <= 0
// reports ok=false (the caller keeps the card where it was).
func skydiveWorkPlacement(mode string, fg *skydiveRect, screenW, screenH int, mainX, mainY, mainW, mainH, cardW, cardH int) (x, y int, ok bool) {
	if mainW <= 0 || mainH <= 0 {
		return 0, 0, false
	}
	switch mode {
	case skydiveWorkPositionFollow:
		if fg != nil && fg.W > 0 && fg.H > 0 {
			fx, fy := skydiveWorkOrigin(fg.X, fg.Y, fg.W, fg.H, cardW, cardH)
			return fx, fy, true
		}
	case skydiveWorkPositionBottomRight:
		if screenW > cardW && screenH > cardH {
			const (
				margin       = 16
				bottomMargin = 56 // clear the Windows taskbar
			)
			x := screenW - cardW - margin
			y := screenH - cardH - bottomMargin
			if x < 0 {
				x = 0
			}
			if y < 0 {
				y = 0
			}
			return x, y, true
		}
	case skydiveWorkPositionTopRight:
		if screenW > cardW && screenH > cardH {
			const margin = 16
			x := screenW - cardW - margin
			y := margin
			if x < 0 {
				x = 0
			}
			if y+cardH > screenH {
				y = screenH - cardH
			}
			return x, y, true
		}
	}
	cx, cy := skydiveWorkOrigin(mainX, mainY, mainW, mainH, cardW, cardH)
	return cx, cy, true
}

func skydiveWorkOrigin(mainX, mainY, mainW, mainH, cardW, cardH int) (int, int) {
	x := mainX + (mainW-cardW)/2
	y := mainY + (mainH-cardH)/2
	if x < mainX {
		x = mainX
	}
	if y < mainY {
		y = mainY
	}
	return x, y
}

// skydiveWorkPhaseVisible reports whether the status phase wants the card on
// screen. Only a working Skydive shows it: the rail panel owns the idle and
// consent states.
func skydiveWorkPhaseVisible(phase string) bool {
	return phase == "on" || phase == "acting"
}

// skydiveWorkArmedNow re-reads the live pipeline state. The task queue is
// FIFO, but it can drop on overflow and window creation takes seconds — a
// show that lost a race against a disarm must not pop the card into an
// idle session.
func skydiveWorkArmedNow() bool {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed
}

// skydiveWorkQueue serializes every card window op. Show and hide tasks
// must never interleave: a hide that lands between a show task's flag
// write and its native show would leave a visible card over a stopped
// session with no later status to correct it.
var (
	skydiveWorkQueueOnce sync.Once
	skydiveWorkQueue     chan func()
)

func skydiveWorkEnqueue(fn func()) {
	skydiveWorkQueueOnce.Do(func() {
		skydiveWorkQueue = make(chan func(), 16)
		go func() {
			for task := range skydiveWorkQueue {
				task()
			}
		}()
	})
	select {
	case skydiveWorkQueue <- fn:
	default:
		// Overflow means sixteen flips already pending behind a wedged
		// worker — dropping keeps the skydive loops alive; the next status
		// transition re-syncs the card.
		log.Printf("[skydive-work] task queue full, dropped a card op")
	}
}

func (a *App) ensureSkydiveWorkWindow() error {
	if a == nil {
		return errors.New("app unavailable")
	}
	skydiveWorkMu.Lock()
	if skydiveWorkWin != nil {
		skydiveWorkMu.Unlock()
		return nil
	}
	create := skydiveWorkCreateFn
	if create == nil {
		// Unit tests must not create real windows (the full suite would paint
		// cards across the desktop); the TUI/guiapp test binaries also run with
		// the evolution switch off for the same isolation reasons.
		if a.processHooks.showWindow != nil || testing.Testing() {
			skydiveWorkMu.Unlock()
			return nil
		}
		if runningWails3App == nil {
			skydiveWorkMu.Unlock()
			return errors.New("wails3 application is not initialized")
		}
		create = func(opts application.WebviewWindowOptions) (*application.WebviewWindow, func(func(*application.WindowEvent))) {
			win := runningWails3App.Window.NewWithOptions(opts)
			if win == nil {
				return nil, nil
			}
			return win, func(cb func(*application.WindowEvent)) {
				win.OnWindowEvent(events.Common.WindowRuntimeReady, cb)
			}
		}
	}
	cardW, cardH := skydiveWorkCardSize(skydiveWorkCompactGet())
	winOpts := application.WebviewWindowOptions{
		Name:        skydiveWorkWindowName,
		Title:       brand.Current().DisplayName + " Skydive",
		Width:       cardW,
		Height:      cardH,
		Frameless:   true,
		Hidden:      true,
		AlwaysOnTop: true,
		HideOnClose: true,
		// The card is full-bleed and the bundle paints the whole window with
		// the themed surface (.skydive-work carries a background, unlike the
		// old transparent mat), so this light fallback shows only behind the
		// first frame — and the window stays hidden until the card content
		// is up anyway.
		BackgroundColour: application.RGBA{Red: 243, Green: 245, Blue: 247, Alpha: 255},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: !a.IsNativeRoundedCorners(),
			WebView2CompositionHosting:        useVisualHostingWails3(),
			FramelessCornerRadius:             framelessCornerRadiusForPlatform(),
		},
	}
	applyPlatformWindowChrome(&winOpts)
	// Creation runs WITHOUT the mutex: NewWithOptions InvokeSyncs the main
	// thread and takes seconds (the card comment below says so), and while the
	// mutex was held across it, every status emit, the main-window recenter
	// handler and the capture seam's HWND lookup blocked for that whole time —
	// the Skydive diff loop and the arm-time status stream included. Only the
	// serial queue reaches this function, so a duplicate creation cannot race
	// in practice; the guard below is belt-and-braces.
	skydiveWorkMu.Unlock()
	win, registerReady := create(winOpts)
	if win == nil {
		return errors.New("skydive work window creation failed")
	}
	skydiveWorkMu.Lock()
	if skydiveWorkWin != nil {
		skydiveWorkMu.Unlock()
		return nil
	}
	skydiveWorkWin = win
	skydiveWorkPolishLocked()
	skydiveWorkMu.Unlock()
	if registerReady != nil {
		registerReady(func(*application.WindowEvent) {
			// Polish stays under the mutex: it reads/writes skydiveWorkWin,
			// skydiveWorkHWND and skydiveWorkPolishedOnce, all lock-guarded.
			skydiveWorkMu.Lock()
			skydiveWorkCardReady = true
			pending := skydiveWorkCardPending
			skydiveWorkPolishLocked()
			skydiveWorkMu.Unlock()
			if pending {
				skydiveWorkEnqueue(func() { a.showSkydiveWorkCardTask() })
			}
		})
	}
	return nil
}

// prewarmSkydiveWorkWindow creates the hidden work-card window ahead of the
// first arm. On-demand creation made the arm wait for Wails' window creation
// (main-thread InvokeSync; seconds on slower machines) plus the card's whole
// bundle boot before the card could show — the operator pressed the arm
// button, the rail panel closed, and nothing was visible for seconds. Warming
// after the main UI is up and when the Skydive panel opens leaves the arm
// path showing an already loaded window. Safe to call repeatedly:
// ensureSkydiveWorkWindow returns immediately once the window exists.
func (a *App) prewarmSkydiveWorkWindow() {
	// A hidden main window (companion-only launch) has no Skydive UI yet, and
	// a shutdown that started inside the prewarm delay must not create a
	// window while the Wails event loop is going away.
	if a == nil || a.mainWindowHidden.Load() || a.startupSuperseded.Load() {
		return
	}
	if testing.Testing() && skydiveWorkCreateFn == nil {
		return
	}
	skydiveWorkMu.Lock()
	exists := skydiveWorkWin != nil
	skydiveWorkMu.Unlock()
	if exists {
		return
	}
	skydiveWorkEnqueue(func() {
		if err := a.ensureSkydiveWorkWindow(); err != nil {
			log.Printf("[skydive-work] prewarm failed: %v", err)
		}
	})
}

// scheduleSkydiveWorkPrewarm runs the startup warm-up after the main UI has
// loaded, off the first-paint/env-check path. delay <= 0 warms immediately.
func (a *App) scheduleSkydiveWorkPrewarm(delay time.Duration) {
	if a == nil || (testing.Testing() && skydiveWorkCreateFn == nil) {
		return
	}
	if delay <= 0 {
		go a.prewarmSkydiveWorkWindow()
		return
	}
	go func() {
		time.Sleep(delay)
		a.prewarmSkydiveWorkWindow()
	}()
}

// SkydivePrewarmWorkWindow is the rail panel's warm-up binding: opening the
// panel asks for the card window before the operator presses the arm button.
// It also covers a session started before the app's startup warm-up landed.
func (a *App) SkydivePrewarmWorkWindow() {
	a.prewarmSkydiveWorkWindow()
}

// skydiveWorkPolishLocked applies the no-activate/no-taskbar style to the
// current HWND. It must run before the FIRST show (activation style), and
// again at runtime-ready as belt-and-braces — the style ORs in, so repeats
// are free. Caller holds skydiveWorkMu.
func skydiveWorkPolishLocked() {
	if skydiveWorkPolishedOnce {
		return
	}
	if skydiveWorkWin == nil {
		return
	}
	if hwnd := skydiveWorkWin.NativeWindow(); hwnd != nil {
		skydiveWorkHWND = uintptr(hwnd)
		skydiveWorkPolishedOnce = true
		skydivePolishWorkCard(skydiveWorkHWND)
	}
}

// skydiveWorkWindowSyncStatus is the show/hide funnel: every skydive:status
// payload lands here. Only an intent flip (against skydiveWorkCardWanted)
// enqueues a task; window ops always run on the serial queue — wails3
// window calls are InvokeSync and status emits come from arbitrary loops.
func (a *App) skydiveWorkWindowSyncStatus(st map[string]any) {
	if a == nil || st == nil {
		return
	}
	phase, _ := st["phase"].(string)
	visible := skydiveWorkPhaseVisible(phase)
	if !visible {
		// The card window stops reporting capture-readiness immediately and
		// hides its native HWND right away so disarm never leaves a visible
		// card behind a busy queue. Restoring the main window directly here
		// guarantees a stop is never stranded behind a slow card task.
		skydiveWorkCardNativeShown.Store(false)
		skydiveWorkHideNative(skydiveWorkCardHWND())
		a.restoreMainWindowAfterSkydive()
	}
	skydiveWorkMu.Lock()
	if skydiveWorkCardWanted == visible && (visible || !skydiveWorkCardShown) {
		skydiveWorkMu.Unlock()
		return
	}
	skydiveWorkCardWanted = visible
	skydiveWorkMu.Unlock()
	skydiveWorkEnqueue(func() {
		if visible {
			a.showSkydiveWorkCardTask()
		} else {
			hideSkydiveWorkCardTask()
		}
	})
}

// showSkydiveWorkCardTask runs on the serial queue.
func (a *App) showSkydiveWorkCardTask() {
	if err := a.ensureSkydiveWorkWindow(); err != nil {
		// A swallowed failure left skydiveWorkCardWanted=true with no window:
		// the dedup then blocked every future show for the whole session and
		// the card never appeared, silently. Log it and release the intent so
		// the next on-status retries the show.
		log.Printf("[skydive-work] card window unavailable: %v", err)
		skydiveWorkMu.Lock()
		skydiveWorkCardWanted = false
		skydiveWorkMu.Unlock()
		return
	}
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	ready := skydiveWorkCardReady
	skydiveWorkMu.Unlock()
	if win == nil {
		return
	}
	if !ready {
		// The webview has not painted yet; the runtime-ready callback
		// re-enqueues the show once the card can render.
		skydiveWorkMu.Lock()
		skydiveWorkCardPending = skydiveWorkArmedNow()
		skydiveWorkMu.Unlock()
		return
	}
	// Window creation took seconds; the operator may have stopped Skydive
	// in between (a stop emits its own status, but the funnel may have
	// de-duped it away while shown was still false).
	if !skydiveWorkArmedNow() {
		skydiveWorkMu.Lock()
		skydiveWorkCardPending = false
		skydiveWorkMu.Unlock()
		return
	}
	skydiveWorkMu.Lock()
	wanted := skydiveWorkCardWanted
	skydiveWorkMu.Unlock()
	if !wanted {
		skydiveWorkMu.Lock()
		skydiveWorkCardPending = false
		skydiveWorkMu.Unlock()
		return
	}
	skydiveWorkMu.Lock()
	skydiveWorkCardPending = false
	skydiveWorkMu.Unlock()
	skydiveWorkApplySize(win)
	placeSkydiveWorkWindow()
	skydiveWorkSetShown(true)
	skydiveWorkShowWindowFn(win)
	// The card is on screen; hand the screen to it by hiding the main window's
	// top-level shell while keeping the main WebView's controller visible so
	// the rail's microphone capture continues without hidden-page throttling.
	a.hideMainWindowForSkydive()
}

func hideSkydiveWorkCardTask() {
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	hwnd := skydiveWorkHWND
	skydiveWorkCardPending = false
	skydiveWorkMu.Unlock()
	skydiveWorkSetShown(false)
	skydiveWorkHideNative(hwnd)
	if win != nil {
		skydiveWorkHideWindowFn(win)
	}
}

// skydiveWorkSetShown writes the logical visibility under the mutex and
// reports whether it changed.
func skydiveWorkSetShown(shown bool) bool {
	skydiveWorkCardNativeShown.Store(shown)
	skydiveWorkMu.Lock()
	defer skydiveWorkMu.Unlock()
	if skydiveWorkCardShown == shown {
		return false
	}
	skydiveWorkCardShown = shown
	return true
}

// placeSkydiveWorkWindow positions the card per the G3 mode chosen
// before the arm. It reads the live rects through the seams and
// delegates the decision to skydiveWorkPlacement. A minimized main
// window keeps the card where it was.
func placeSkydiveWorkWindow() {
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	dragged := skydiveWorkUserDragged
	skydiveWorkMu.Unlock()
	if win == nil || dragged {
		return
	}
	mainWin := currentWails3MainWindow()
	if mainWin == nil || mainWin.IsMinimised() {
		return
	}
	mx, my := mainWin.Position()
	mw, mh := mainWin.Size()
	if mw <= 0 || mh <= 0 {
		return
	}
	mode := skydiveWorkPositionModeGet()
	var fg *skydiveRect
	if mode == skydiveWorkPositionFollow {
		if fx, fy, fw, fh, ok := skydiveForegroundRectFn(); ok {
			_, _, scale, _ := skydivePrimaryScreenSizeFn()
			if scale <= 0 {
				scale = 1
			}
			fg = &skydiveRect{X: int(float64(fx) / scale), Y: int(float64(fy) / scale), W: int(float64(fw) / scale), H: int(float64(fh) / scale)}
		}
	}
	screenW, screenH, _, screenOK := skydivePrimaryScreenSizeFn()
	if !screenOK {
		screenW, screenH = 0, 0
	}
	cardW, cardH := skydiveWorkCardSize(skydiveWorkCompactGet())
	x, y, ok := skydiveWorkPlacement(mode, fg, screenW, screenH, mx, my, mw, mh, cardW, cardH)
	if !ok {
		return
	}
	win.SetPosition(x, y)
}

// centerSkydiveWorkWindowOverMain re-centers the card over the ENTIRE main
// window's rect — the whole GUI window, not the central content column.
// Both windows report DIP, so no DPI conversion is needed. The card size is
// the configured constant: nothing ever resizes the card window, and a
// Size() read on a never-shown window is not a reliable input for the first
// show's placement.
func centerSkydiveWorkWindowOverMain() {
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	skydiveWorkMu.Unlock()
	if win == nil {
		return
	}
	mainWin := currentWails3MainWindow()
	if mainWin == nil {
		return
	}
	// A minimized main window reports the iconic position (-32000,…); the
	// card must stay where it was instead of flying off-screen.
	if mainWin.IsMinimised() {
		return
	}
	mx, my := mainWin.Position()
	mw, mh := mainWin.Size()
	if mw <= 0 || mh <= 0 {
		return
	}
	x, y := skydiveWorkOrigin(mx, my, mw, mh, skydiveWorkCardWidth, skydiveWorkCardHeight)
	win.SetPosition(x, y)
}

// currentWails3MainWindow returns the tracked main window. It is written
// once at startup before any card can exist, so a plain read is fine.
func currentWails3MainWindow() *application.WebviewWindow {
	return wails3MainWindow
}

// skydiveWatchMainWindowForWorkCard keeps the card centered while the
// operator moves or resizes the workbench mid-session. Move/resize arrive
// as storms (one event per WM_MOVE), so the recenter is debounced to a
// trailing 150ms and runs on the serial queue. Registration happens once
// at startup, next to the other main-window hooks.
func skydiveWatchMainWindowForWorkCard(win *application.WebviewWindow) {
	if win == nil {
		return
	}
	var (
		debounceMu    sync.Mutex
		debounceTimer *time.Timer
	)
	recenter := func(*application.WindowEvent) {
		skydiveWorkMu.Lock()
		shown := skydiveWorkCardShown
		skydiveWorkMu.Unlock()
		if !shown {
			return
		}
		debounceMu.Lock()
		defer debounceMu.Unlock()
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
		debounceTimer = time.AfterFunc(150*time.Millisecond, func() {
			debounceMu.Lock()
			debounceTimer = nil
			debounceMu.Unlock()
			skydiveWorkEnqueue(placeSkydiveWorkWindow)
		})
	}
	win.OnWindowEvent(events.Common.WindowDidMove, recenter)
	win.OnWindowEvent(events.Common.WindowDidResize, recenter)
}

// skydiveWorkCardScreenRectFn returns the on-screen card rectangle in screen
// coordinates (physical pixels on Windows). Capture exclusion never hides the
// card; fallback CAPTUREBLT captures mask this rectangle in the image instead.
var skydiveWorkCardScreenRectFn = skydiveWorkNativeScreenRect

func skydiveWorkCardScreenRect() (skydiveRect, bool) {
	if !skydiveWorkCardNativeShown.Load() {
		return skydiveRect{}, false
	}
	x, y, w, h, ok := skydiveWorkCardScreenRectFn()
	if !ok || w <= 0 || h <= 0 {
		return skydiveRect{}, false
	}
	return skydiveRect{X: x, Y: y, W: w, H: h}, true
}

// injectSkydiveWorkBootFlag marks the shell for the card window: the bundle
// mounts SkydiveWorkWindow instead of the workbench, the static splash never
// paints (the card is not an env-check surface), and the brand clip is
// skipped (index.html reads the bare token for that decision).
func injectSkydiveWorkBootFlag(html []byte) []byte {
	if bytes.Contains(html, []byte(skydiveWorkBootFlagMarker)) {
		return html
	}
	return insertAfterShellHead(html,
		"<script>"+skydiveWorkBootFlagMarker+
			"<style>#maclaw-boot-splash{display:none!important}</style>")
}
