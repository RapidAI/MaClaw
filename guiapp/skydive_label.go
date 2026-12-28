package guiapp

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// G6: pointer + short label. The 48px click circle (skydive_circle.go)
// marks the landing point but carries no text; this independent,
// pointer-transparent label window shows the action caption beside
// the circle, fed from the same skydiveCaption channel the work card
// uses. It is a separate window on purpose: the circle is a layered
// bitmap with no text-rendering path.
//
// The label is owned by the Go side: skydiveShowPointerLabel positions
// it next to the landing point and pushes the text over the
// skydive:pointer-label event; the window itself only renders what it
// hears and never takes input (pointer-events: none in CSS).

const (
	skydiveLabelWindowName = "skydive-label"
	// DIP sizes; wails3 positions are DIP on every platform.
	skydiveLabelWidth  = 280
	skydiveLabelHeight = 40
	// How long a label stays up after the click preview.
	skydiveLabelHold = 2600 * time.Millisecond
	// S3: adaptive hold bounds for read-only guidance labels.
	skydiveGuidanceLabelHoldMin     = 3000 * time.Millisecond
	skydiveGuidanceLabelHoldMax     = 12000 * time.Millisecond
	skydiveGuidanceLabelHoldPerRune = 150 * time.Millisecond
)

// skydiveLabelHoldFor returns how long a pointer label stays visible.
// Click previews keep the fixed short 2.6s hold so they do not linger over
// subsequent interactions; read-only guidance labels scale linearly with
// rune length so longer explanations remain readable.
func skydiveLabelHoldFor(text string, guidance bool) time.Duration {
	if !guidance {
		return skydiveLabelHold
	}
	d := skydiveGuidanceLabelHoldMin + time.Duration(utf8.RuneCountInString(strings.TrimSpace(text)))*skydiveGuidanceLabelHoldPerRune
	if d < skydiveGuidanceLabelHoldMin {
		return skydiveGuidanceLabelHoldMin
	}
	if d > skydiveGuidanceLabelHoldMax {
		return skydiveGuidanceLabelHoldMax
	}
	return d
}

var (
	skydiveLabelMu       sync.Mutex
	skydiveLabelWin      *application.WebviewWindow
	skydiveLabelShown    bool // intent: the label should be visible
	skydiveLabelPolished bool
	skydiveLabelTimer    *time.Timer
	skydiveLabelGen      atomic.Uint64
	skydiveLabelQueue    chan func()
	skydiveLabelQueueOne sync.Once
	skydiveLabelCreateFn func(opts application.WebviewWindowOptions) *application.WebviewWindow
	// ShowNoActivate keeps keyboard focus on the operated target window
	// instead of stealing foreground focus to the pointer-label HUD.
	skydiveLabelShowFn = func(win *application.WebviewWindow) { win.ShowNoActivate() }
	skydiveLabelHideFn = func(win *application.WebviewWindow) { win.Hide() }
)

func skydiveEnqueueLabelOp(fn func()) {
	skydiveLabelQueueOne.Do(func() {
		skydiveLabelQueue = make(chan func(), 16)
		go func() {
			for op := range skydiveLabelQueue {
				if op != nil {
					op()
				}
			}
		}()
	})
	select {
	case skydiveLabelQueue <- fn:
	default:
		// Drop stale HUD updates when the UI thread is busy rather than
		// ever blocking computer_click execution.
	}
}

// skydivePointerLabelOrigin places the label beside a landing point:
// above-right of the point, flipped below it when there is no room
// above. The result is clamped inside the bounds (in DIP) when they
// are known; zero bounds mean "no clamp".
func skydivePointerLabelOrigin(x, y, w, h, boundW, boundH int) (int, int) {
	lx, ly := x+14, y-h-8
	if ly < 0 {
		ly = y + 14
	}
	if boundW > 0 && boundH > 0 {
		if lx+w > boundW {
			lx = boundW - w
		}
		if lx < 0 {
			lx = 0
		}
		if ly+h > boundH {
			ly = boundH - h
		}
		if ly < 0 {
			ly = 0
		}
	}
	return lx, ly
}

// skydiveClickLabelText turns a click into the short label text: the
// target element's name when known, otherwise a bare "点击".
func skydiveClickLabelText(markName string) string {
	if name := strings.TrimSpace(markName); name != "" {
		return "点击 " + name
	}
	return "点击"
}

// skydiveShowPointerLabel shows the label for a click preview. Empty
// text is a no-op so a refused or unnamed click never flashes a
// blank pill. Dispatched asynchronously so WebView2 creation or UI-thread
// contention can never stall computer_click.
func skydiveShowPointerLabel(x, y int, text string) {
	skydiveShowPointerLabelWithHold(x, y, text, skydiveLabelHoldFor(text, false))
}

// skydiveShowGuidanceLabel displays a read-only guidance label with a
// length-adaptive TTL and returns the chosen hold duration so the paired
// guide circle can match its auto-hide timer.
func skydiveShowGuidanceLabel(x, y int, text string) time.Duration {
	hold := skydiveLabelHoldFor(text, true)
	skydiveShowPointerLabelWithHold(x, y, text, hold)
	return hold
}

func skydiveShowPointerLabelWithHold(x, y int, text string, hold time.Duration) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if hold <= 0 {
		hold = skydiveLabelHold
	}
	app := skydiveCurrentApp()
	gen := skydiveLabelGen.Add(1)
	skydiveEnqueueLabelOp(func() {
		skydiveShowPointerLabelSyncWithHold(app, gen, x, y, text, hold)
	})
}

func skydiveEnsureLabelPolished(win *application.WebviewWindow) {
	if win == nil || skydivePolishWorkCard == nil {
		return
	}
	skydiveLabelMu.Lock()
	polished := skydiveLabelPolished
	skydiveLabelMu.Unlock()
	if polished {
		return
	}
	if hwnd := uintptr(win.NativeWindow()); hwnd != 0 {
		skydivePolishWorkCard(hwnd)
		skydiveLabelMu.Lock()
		skydiveLabelPolished = true
		skydiveLabelMu.Unlock()
	}
}

func skydiveShowPointerLabelSync(app *App, gen uint64, x, y int, text string) {
	skydiveShowPointerLabelSyncWithHold(app, gen, x, y, text, skydiveLabelHold)
}

func skydiveShowPointerLabelSyncWithHold(app *App, gen uint64, x, y int, text string, hold time.Duration) {
	if skydiveLabelGen.Load() != gen {
		return
	}
	skydiveLabelMu.Lock()
	win := skydiveLabelWin
	skydiveLabelMu.Unlock()
	if win == nil {
		if err := skydiveEnsureLabelWindow(app); err != nil {
			log.Printf("[skydive-label] window unavailable: %v", err)
			return
		}
		skydiveLabelMu.Lock()
		win = skydiveLabelWin
		skydiveLabelMu.Unlock()
	}
	if win == nil || skydiveLabelGen.Load() != gen {
		return
	}
	// Ensure WS_EX_NOACTIVATE and layered attributes are applied once the
	// native HWND exists (Wails3 may materialize the HWND after NewWithOptions).
	skydiveEnsureLabelPolished(win)
	// Bounds are best-effort: the primary-screen seam may be unavailable
	// (tests, non-Windows), in which case the label is only flipped
	// below the point and left unclamped. The seam reports DIP.
	boundW, boundH := 0, 0
	if sw, sh, _, ok := skydivePrimaryScreenSizeFn(); ok && sw > 0 && sh > 0 {
		boundW, boundH = sw, sh
	}
	lx, ly := skydivePointerLabelOrigin(x, y, skydiveLabelWidth, skydiveLabelHeight, boundW, boundH)
	if skydiveLabelGen.Load() != gen {
		return
	}
	win.SetPosition(lx, ly)
	skydiveLabelShowFn(win)
	// Wails3 may materialize the native HWND inside ShowNoActivate/Run; apply
	// the layered/no-activate polish once it exists (especially for
	// SetLayeredWindowAttributes, which CreateWindowExW ExStyle alone does not set).
	skydiveEnsureLabelPolished(win)
	skydiveLabelMu.Lock()
	if skydiveLabelGen.Load() != gen {
		skydiveLabelMu.Unlock()
		skydiveLabelHideFn(win)
		return
	}
	skydiveLabelShown = true
	if skydiveLabelTimer != nil {
		skydiveLabelTimer.Stop()
	}
	if hold <= 0 {
		hold = skydiveLabelHold
	}
	skydiveLabelTimer = time.AfterFunc(hold, skydiveHidePointerLabel)
	skydiveLabelMu.Unlock()
	if app != nil {
		app.emitEvent("skydive:pointer-label", map[string]any{"text": text})
	}
}

func skydiveEnsureLabelWindow(app *App) error {
	skydiveLabelMu.Lock()
	if skydiveLabelWin != nil {
		skydiveLabelMu.Unlock()
		return nil
	}
	skydiveLabelMu.Unlock()
	create := skydiveLabelCreateFn
	if create == nil {
		if testing.Testing() {
			return errors.New("skydive label window unavailable in tests without a create seam")
		}
		if runningWails3App == nil {
			return errors.New("wails3 application is not initialized")
		}
		create = func(opts application.WebviewWindowOptions) *application.WebviewWindow {
			return runningWails3App.Window.NewWithOptions(opts)
		}
	}
	win := create(application.WebviewWindowOptions{
		Name:             skydiveLabelWindowName,
		Title:            brand.Current().DisplayName + " Skydive Label",
		Width:            skydiveLabelWidth,
		Height:           skydiveLabelHeight,
		Frameless:        true,
		Hidden:           true,
		AlwaysOnTop:      true,
		HideOnClose:      true,
		BackgroundColour: application.RGBA{Red: 0, Green: 0, Blue: 0, Alpha: 0},
		Windows:          skydiveLabelWindowsOptions(),
	})
	if win == nil {
		return errors.New("skydive label window creation failed")
	}
	if skydivePolishWorkCard != nil {
		if hwnd := uintptr(win.NativeWindow()); hwnd != 0 {
			skydivePolishWorkCard(hwnd)
			skydiveLabelMu.Lock()
			skydiveLabelPolished = true
			skydiveLabelMu.Unlock()
		}
	}
	skydiveLabelMu.Lock()
	if skydiveLabelWin == nil {
		skydiveLabelWin = win
	}
	skydiveLabelMu.Unlock()
	return nil
}

// skydiveHidePointerLabel clears the label intent and hides the window.
// The capture exclusion uses skydiveSuspendPointerLabel /
// skydiveResumePointerLabel instead, so a capture does not eat the
// label's hold time.
func skydiveHidePointerLabel() {
	skydiveLabelGen.Add(1)
	skydiveLabelMu.Lock()
	skydiveLabelShown = false
	if skydiveLabelTimer != nil {
		skydiveLabelTimer.Stop()
		skydiveLabelTimer = nil
	}
	win := skydiveLabelWin
	skydiveLabelMu.Unlock()
	if win != nil {
		skydiveLabelHideFn(win)
	}
}

// skydiveSuspendPointerLabel hides the label for a capture without
// clearing its intent; the capture exclusion restores it afterwards
// when the intent is still set.
func skydiveSuspendPointerLabel() {
	skydiveLabelGen.Add(1)
	skydiveLabelMu.Lock()
	win := skydiveLabelWin
	skydiveLabelMu.Unlock()
	if win != nil {
		skydiveLabelHideFn(win)
	}
}

// skydiveResumePointerLabel re-shows the label after a capture, but
// only while the intent is still set (the hold timer may have fired
// during the capture).
func skydiveResumePointerLabel() {
	skydiveLabelMu.Lock()
	win, shown := skydiveLabelWin, skydiveLabelShown
	skydiveLabelMu.Unlock()
	if win != nil && shown {
		skydiveLabelShowFn(win)
	}
}

const skydiveLabelBootFlagMarker = "window.__MACLAW_SKYDIVE_LABEL__=true</script>"

// injectSkydiveLabelBootFlag marks the shell for the label window,
// mirroring injectSkydiveTextInputBootFlag.
func injectSkydiveLabelBootFlag(html []byte) []byte {
	if bytes.Contains(html, []byte(skydiveLabelBootFlagMarker)) {
		return html
	}
	return insertAfterShellHead(html,
		"<script>"+skydiveLabelBootFlagMarker+
			"<style>#maclaw-boot-splash{display:none!important}</style>")
}
