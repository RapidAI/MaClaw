package guiapp

import (
	"bytes"
	"errors"
	"log"
	"sync"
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
)

var (
	skydiveWorkMu   sync.Mutex
	skydiveWorkWin  *application.WebviewWindow
	skydiveWorkHWND uintptr
	// skydiveWorkCardShown is the LOGICAL visibility, written only by the
	// executed show/hide tasks: the capture seam restores from it, so a card
	// the operator already stopped is never resurrected around a
	// screenshot.
	skydiveWorkCardShown bool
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
)

// Capture seam, mirroring skydiveHideCircle: nativeScreenshot photographs
// topmost windows, so a visible work card would feed its own pixels into
// the model's screen observation. (The card is click-through — WS_EX_TRANSPARENT
// in skydive_work_window_windows.go — so it never intercepts the physical
// clicks Skydive dispatches.) Default no-ops keep non-Windows builds and
// tests honest; the Windows impl wires the synchronous ShowWindow pair.
var (
	skydiveShowWorkCard   = func() {}
	skydiveHideWorkCard   = func() {}
	skydivePolishWorkCard = func(_ uintptr) {}
)

// Wails window seams. A test's dummy window must not reach the wails
// globals (Show reads globalApplication and would dereference a nil app),
// so the funnel goes through these indirections.
var (
	skydiveWorkShowWindowFn = func(win *application.WebviewWindow) { win.Show() }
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
	winOpts := application.WebviewWindowOptions{
		Name:        skydiveWorkWindowName,
		Title:       brand.Current().DisplayName + " Skydive",
		Width:       skydiveWorkCardWidth,
		Height:      skydiveWorkCardHeight,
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
	skydiveWorkMu.Lock()
	if skydiveWorkCardWanted == visible {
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
	if !skydiveWorkSetShown(true) {
		skydiveWorkMu.Lock()
		skydiveWorkCardPending = false
		skydiveWorkMu.Unlock()
		return
	}
	skydiveWorkMu.Lock()
	skydiveWorkCardPending = false
	skydiveWorkMu.Unlock()
	centerSkydiveWorkWindowOverMain()
	skydiveShowWorkCard()
	// Show the wails-level state once so Hide/Close bookkeeping stays
	// coherent; the native SW_SHOWNA above did the visible work without
	// stealing focus.
	skydiveWorkShowWindowFn(win)
}

func hideSkydiveWorkCardTask() {
	skydiveWorkMu.Lock()
	win := skydiveWorkWin
	skydiveWorkCardPending = false
	skydiveWorkMu.Unlock()
	skydiveWorkSetShown(false)
	if win != nil {
		skydiveWorkHideWindowFn(win)
	}
}

// skydiveWorkSetShown writes the logical visibility under the mutex and
// reports whether it changed.
func skydiveWorkSetShown(shown bool) bool {
	skydiveWorkMu.Lock()
	defer skydiveWorkMu.Unlock()
	if skydiveWorkCardShown == shown {
		return false
	}
	skydiveWorkCardShown = shown
	return true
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
			skydiveWorkEnqueue(centerSkydiveWorkWindowOverMain)
		})
	}
	win.OnWindowEvent(events.Common.WindowDidMove, recenter)
	win.OnWindowEvent(events.Common.WindowDidResize, recenter)
}

// skydiveHideWorkCardForScreenWork hides the card around a screen capture
// when it is visible, remembering that fact so the restore cannot resurrect
// a card the operator already stopped. (Only the capture exclusion calls
// this now: the click-through card cannot intercept physical input.)
func skydiveHideWorkCardForScreenWork() {
	skydiveWorkMu.Lock()
	shown := skydiveWorkCardShown
	skydiveWorkMu.Unlock()
	if shown {
		skydiveHideWorkCard()
	}
}

// skydiveRestoreWorkCardAfterScreenWork puts the card back after the
// capture.
func skydiveRestoreWorkCardAfterScreenWork() {
	skydiveWorkMu.Lock()
	shown := skydiveWorkCardShown
	skydiveWorkMu.Unlock()
	if shown {
		skydiveShowWorkCard()
	}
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
