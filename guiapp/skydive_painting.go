package guiapp

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// G6: optional annotation painting (borrowed from MiniSkydive's
// painting mode). While painting, Skydive keeps listening but
// dispatches no actions: the full-screen canvas needs the pointer,
// which breaks the click-through / never-steal-focus contract, so
// painting is an explicit exception state, not the default.
//
// Entry is a global shortcut (config key
// skydive_paint_shortcut, default Ctrl+Shift+P) bound while armed.
// Exit is Esc inside the canvas window, which calls
// SkydiveExitPaintingMode; disarm also exits.

const (
	skydivePaintWindowName   = "skydive-paint-canvas"
	skydivePaintDefaultChord = "Ctrl+Shift+P"
	// Fallback canvas size when the primary-screen seam is unavailable.
	skydivePaintFallbackWidth  = 1280
	skydivePaintFallbackHeight = 720
)

var (
	skydivePaintMu           sync.Mutex
	skydivePaintWin          *application.WebviewWindow
	skydivePaintCreateFn     func(opts application.WebviewWindowOptions) *application.WebviewWindow
	skydivePaintShowFn       = func(win *application.WebviewWindow) { win.Show() }
	skydivePaintHideFn       = func(win *application.WebviewWindow) { win.Hide() }
	skydivePaintShortcutMu   sync.Mutex
	skydivePaintHeldChord    string
	skydivePaintRegisterFn   = func(chord string) error { return skydivePaintRegisterDefault(chord) }
	skydivePaintUnregisterFn = func(chord string) error { return skydivePaintUnregisterDefault(chord) }
)

// skydivePaintingLocked reports painting mode. Callers hold
// skydiveRT.mu.
func skydivePaintingLocked() bool {
	return skydiveRT.painting
}

// skydiveDecisionSuppressedLocked reports whether voice/screen
// decisions must be dropped: a soft pause, or painting mode (which
// keeps listening but dispatches nothing). Callers hold skydiveRT.mu.
func skydiveDecisionSuppressedLocked(now time.Time) bool {
	return skydivePausedLocked(now) || skydivePaintingLocked()
}

func skydivePaintShortcutChordFor(a *App) string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil && strings.TrimSpace(cfg.SkydivePaintShortcut) != "" {
			return strings.TrimSpace(cfg.SkydivePaintShortcut)
		}
	}
	return skydivePaintDefaultChord
}

func skydiveRegisterPaintShortcut(chord string) {
	if strings.TrimSpace(chord) == "" {
		return
	}
	skydivePaintShortcutMu.Lock()
	if skydivePaintHeldChord == chord {
		skydivePaintShortcutMu.Unlock()
		return
	}
	// Release a previously held chord before binding a new one, or the
	// stale binding keeps firing after disarm.
	prevHeld := skydivePaintHeldChord
	skydivePaintHeldChord = ""
	skydivePaintShortcutMu.Unlock()
	if prevHeld != "" && skydivePaintUnregisterFn != nil {
		_ = skydivePaintUnregisterFn(prevHeld)
	}
	if skydivePaintRegisterFn == nil {
		return
	}
	if err := skydivePaintRegisterFn(chord); err != nil {
		log.Printf("[skydive-paint] shortcut %s registration failed: %v", chord, err)
		return
	}
	skydivePaintShortcutMu.Lock()
	skydivePaintHeldChord = chord
	skydivePaintShortcutMu.Unlock()
}

func skydiveUnregisterPaintShortcut(chord string) {
	if strings.TrimSpace(chord) == "" {
		return
	}
	skydivePaintShortcutMu.Lock()
	held := skydivePaintHeldChord == chord
	if held {
		skydivePaintHeldChord = ""
	}
	skydivePaintShortcutMu.Unlock()
	if !held {
		return
	}
	_ = skydivePaintUnregisterFn(chord)
}

func skydivePaintRegisterDefault(chord string) error {
	mgr := skydiveStopShortcutManager()
	if mgr == nil {
		return errors.New("wails app is not running")
	}
	if mgr.IsRegistered(chord) {
		return nil
	}
	return mgr.Register(chord, func() {
		if a := skydiveCurrentApp(); a != nil {
			_, _ = a.SkydiveEnterPaintingMode()
		}
	})
}

func skydivePaintUnregisterDefault(chord string) error {
	mgr := skydiveStopShortcutManager()
	if mgr == nil {
		return nil
	}
	if err := mgr.Unregister(chord); err != nil &&
		!strings.Contains(err.Error(), "not registered") {
		return err
	}
	return nil
}

// SkydiveEnterPaintingMode opens the painting canvas and suppresses
// dispatch until exit. A no-op when Skydive is not armed.
func (a *App) SkydiveEnterPaintingMode() (map[string]any, error) {
	skydiveRT.mu.Lock()
	if !skydiveRT.armed {
		skydiveRT.mu.Unlock()
		return skydiveStatusSnapshot(), errors.New("skydive is off")
	}
	skydiveRT.painting = true
	skydiveRT.voicePendingText = ""
	skydiveRT.voicePendingHas = false
	skydiveRT.handoffObserve = nil
	st := skydiveBumpStatusLocked()
	skydiveRT.mu.Unlock()
	skydiveDiagRecord(skydiveDiagEntry{Phase: "paint", Reason: "entered"})
	skydiveEmitStatusPayload(st, a)
	if err := skydiveShowPaintCanvas(); err != nil {
		log.Printf("[skydive-paint] canvas unavailable: %v", err)
	}
	return st, nil
}

// SkydiveExitPaintingMode closes the canvas and resumes dispatch.
// Idempotent: exiting when not painting is a status bump only.
func (a *App) SkydiveExitPaintingMode() (map[string]any, error) {
	skydiveRT.mu.Lock()
	wasPainting := skydiveRT.painting
	skydiveRT.painting = false
	st := skydiveBumpStatusLocked()
	skydiveRT.mu.Unlock()
	if wasPainting {
		skydiveDiagRecord(skydiveDiagEntry{Phase: "paint", Reason: "exited"})
	}
	skydiveEmitStatusPayload(st, a)
	skydiveHidePaintCanvas()
	return st, nil
}

func skydivePaintCanvasSize() (w, h int) {
	if sw, sh, _, ok := skydivePrimaryScreenSizeFn(); ok && sw > 0 && sh > 0 {
		return sw, sh
	}
	return skydivePaintFallbackWidth, skydivePaintFallbackHeight
}

func skydiveShowPaintCanvas() error {
	skydivePaintMu.Lock()
	win := skydivePaintWin
	skydivePaintMu.Unlock()
	if win == nil {
		if err := skydiveEnsurePaintCanvas(); err != nil {
			return err
		}
		skydivePaintMu.Lock()
		win = skydivePaintWin
		skydivePaintMu.Unlock()
	}
	if win == nil {
		return errors.New("skydive paint canvas unavailable")
	}
	skydivePaintShowFn(win)
	return nil
}

func skydiveEnsurePaintCanvas() error {
	skydivePaintMu.Lock()
	if skydivePaintWin != nil {
		skydivePaintMu.Unlock()
		return nil
	}
	skydivePaintMu.Unlock()
	create := skydivePaintCreateFn
	if create == nil {
		if testing.Testing() {
			return errors.New("skydive paint canvas unavailable in tests without a create seam")
		}
		if runningWails3App == nil {
			return errors.New("wails3 application is not initialized")
		}
		create = func(opts application.WebviewWindowOptions) *application.WebviewWindow {
			return runningWails3App.Window.NewWithOptions(opts)
		}
	}
	w, h := skydivePaintCanvasSize()
	win := create(application.WebviewWindowOptions{
		Name:             skydivePaintWindowName,
		Title:            brand.Current().DisplayName + " Skydive",
		Width:            w,
		Height:           h,
		Frameless:        true,
		Hidden:           true,
		AlwaysOnTop:      true,
		HideOnClose:      true,
		BackgroundColour: application.RGBA{Red: 0, Green: 0, Blue: 0, Alpha: 0},
	})
	if win == nil {
		return errors.New("skydive paint canvas creation failed")
	}
	win.SetPosition(0, 0)
	skydivePaintMu.Lock()
	if skydivePaintWin == nil {
		skydivePaintWin = win
	}
	skydivePaintMu.Unlock()
	return nil
}

func skydiveHidePaintCanvas() {
	skydivePaintMu.Lock()
	win := skydivePaintWin
	skydivePaintMu.Unlock()
	if win != nil {
		skydivePaintHideFn(win)
	}
}

// skydiveSuspendPaintCanvas hides the canvas for a capture and
// skydiveResumePaintCanvas re-shows it only while painting is still
// active, mirroring the label pair.
func skydiveSuspendPaintCanvas() { skydiveHidePaintCanvas() }

func skydiveResumePaintCanvas() {
	skydiveRT.mu.Lock()
	painting := skydiveRT.painting
	skydiveRT.mu.Unlock()
	if !painting {
		return
	}
	skydivePaintMu.Lock()
	win := skydivePaintWin
	skydivePaintMu.Unlock()
	if win != nil {
		skydivePaintShowFn(win)
	}
}

const skydivePaintBootFlagMarker = "window.__MACLAW_SKYDIVE_PAINT__=true</script>"

// injectSkydivePaintBootFlag marks the shell for the paint canvas.
func injectSkydivePaintBootFlag(html []byte) []byte {
	if bytes.Contains(html, []byte(skydivePaintBootFlagMarker)) {
		return html
	}
	return insertAfterShellHead(html,
		"<script>"+skydivePaintBootFlagMarker+
			"<style>#maclaw-boot-splash{display:none!important}</style>")
}
