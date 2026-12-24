package guiapp

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// G4: typed commands while Skydive works. The work card is
// click-through, so it cannot host an input; a small dedicated
// window is opened by a global shortcut (chord in the
// skydive_text_input_shortcut config key, default Ctrl+Shift+Space
// pending the operator's final chord decision). Submitting feeds the
// text through the same partial/finish pipeline as a heard
// utterance, then the window hides and keyboard focus is handed
// back to the window that was foreground before the input opened.

const (
	skydiveTextInputWindowName   = "skydive-text-input"
	skydiveTextInputDefaultChord = "Ctrl+Shift+Space"
	// DIP sizes; wails3 positions are DIP on every platform.
	skydiveTextInputWidth  = 520
	skydiveTextInputHeight = 160
)

var (
	skydiveTextInputMu           sync.Mutex
	skydiveTextInputWin          *application.WebviewWindow
	skydiveTextInputPrevHWND     uintptr
	skydiveTextInputShortcutMu   sync.Mutex
	skydiveTextInputHeldChord    string
	skydiveTextInputRegisterFn   = func(chord string) error { return skydiveTextInputRegisterDefault(chord) }
	skydiveTextInputUnregisterFn = func(chord string) error { return skydiveTextInputUnregisterDefault(chord) }
	// skydiveTextInputCreateFn is the window-creation seam (nil =
	// production wails path); skydiveTextInputShow/HideFn wrap the
	// wails Show/Hide so tests never reach the wails globals.
	skydiveTextInputCreateFn func(opts application.WebviewWindowOptions) *application.WebviewWindow
	skydiveTextInputShowFn   = func(win *application.WebviewWindow) { win.Show() }
	skydiveTextInputHideFn   = func(win *application.WebviewWindow) { win.Hide() }
	// skydiveRestoreForegroundFn is the focus-return seam: it makes
	// hwnd the foreground window again (Windows SetForegroundWindow).
	skydiveRestoreForegroundFn = skydiveRestoreForegroundWindow
)

// skydiveTextInputShortcutChordFor resolves the configured input
// chord, falling back to the default when unset or unreadable.
func skydiveTextInputShortcutChordFor(a *App) string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil && strings.TrimSpace(cfg.SkydiveTextInputShortcut) != "" {
			return strings.TrimSpace(cfg.SkydiveTextInputShortcut)
		}
	}
	return skydiveTextInputDefaultChord
}

func skydiveRegisterTextInputShortcut(chord string) {
	if strings.TrimSpace(chord) == "" {
		return
	}
	skydiveTextInputShortcutMu.Lock()
	if skydiveTextInputHeldChord == chord {
		skydiveTextInputShortcutMu.Unlock()
		return
	}
	// Release a previously held chord before binding a new one, or the
	// stale binding keeps firing after disarm.
	prevHeld := skydiveTextInputHeldChord
	skydiveTextInputHeldChord = ""
	skydiveTextInputShortcutMu.Unlock()
	if prevHeld != "" && skydiveTextInputUnregisterFn != nil {
		_ = skydiveTextInputUnregisterFn(prevHeld)
	}
	if skydiveTextInputRegisterFn == nil {
		return
	}
	if err := skydiveTextInputRegisterFn(chord); err != nil {
		log.Printf("[skydive-text-input] shortcut %s registration failed: %v", chord, err)
		return
	}
	skydiveTextInputShortcutMu.Lock()
	skydiveTextInputHeldChord = chord
	skydiveTextInputShortcutMu.Unlock()
}

func skydiveUnregisterTextInputShortcut(chord string) {
	if strings.TrimSpace(chord) == "" {
		return
	}
	skydiveTextInputShortcutMu.Lock()
	held := skydiveTextInputHeldChord == chord
	if held {
		skydiveTextInputHeldChord = ""
	}
	skydiveTextInputShortcutMu.Unlock()
	if !held {
		return
	}
	_ = skydiveTextInputUnregisterFn(chord)
}

func skydiveTextInputRegisterDefault(chord string) error {
	mgr := skydiveStopShortcutManager()
	if mgr == nil {
		return errors.New("wails app is not running")
	}
	if mgr.IsRegistered(chord) {
		return nil
	}
	return mgr.Register(chord, func() {
		if a := skydiveCurrentApp(); a != nil {
			a.showSkydiveTextInputWindow()
		}
	})
}

func skydiveTextInputUnregisterDefault(chord string) error {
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

// SkydiveShowTextInputWindow is the manual/debug entry for the
// input window (the global shortcut is the normal trigger). It is a
// no-op when Skydive is not armed: typing into a stopped session
// must not pretend to work.
func (a *App) SkydiveShowTextInputWindow() {
	if a == nil || !skydiveWorkArmedNow() {
		return
	}
	a.showSkydiveTextInputWindow()
}

func (a *App) showSkydiveTextInputWindow() {
	if a == nil || !skydiveWorkArmedNow() {
		return
	}
	skydiveTextInputMu.Lock()
	win := skydiveTextInputWin
	skydiveTextInputMu.Unlock()
	if win == nil {
		if err := a.ensureSkydiveTextInputWindow(); err != nil {
			log.Printf("[skydive-text-input] window unavailable: %v", err)
			return
		}
		skydiveTextInputMu.Lock()
		win = skydiveTextInputWin
		skydiveTextInputMu.Unlock()
	}
	if win == nil {
		return
	}
	// Capture the foreground BEFORE the input window takes it, so the
	// submit/hide path can hand focus back to the operated window.
	skydiveTextInputMu.Lock()
	skydiveTextInputPrevHWND = skydiveForegroundWindowRoot()
	skydiveTextInputMu.Unlock()
	centerSkydiveTextInputWindow(win)
	skydiveTextInputShowFn(win)
}

func (a *App) ensureSkydiveTextInputWindow() error {
	skydiveTextInputMu.Lock()
	if skydiveTextInputWin != nil {
		skydiveTextInputMu.Unlock()
		return nil
	}
	skydiveTextInputMu.Unlock()
	create := skydiveTextInputCreateFn
	if create == nil {
		if testing.Testing() {
			return errors.New("skydive text input window unavailable in tests without a create seam")
		}
		if runningWails3App == nil {
			return errors.New("wails3 application is not initialized")
		}
		create = func(opts application.WebviewWindowOptions) *application.WebviewWindow {
			return runningWails3App.Window.NewWithOptions(opts)
		}
	}
	win := create(application.WebviewWindowOptions{
		Name:             skydiveTextInputWindowName,
		Title:            brand.Current().DisplayName + " Skydive",
		Width:            skydiveTextInputWidth,
		Height:           skydiveTextInputHeight,
		Frameless:        true,
		Hidden:           true,
		AlwaysOnTop:      true,
		HideOnClose:      true,
		BackgroundColour: application.RGBA{Red: 243, Green: 245, Blue: 247, Alpha: 255},
		Windows: application.WindowsWindow{
			DisableFramelessWindowDecorations: !a.IsNativeRoundedCorners(),
			WebView2CompositionHosting:        useVisualHostingWails3(),
			FramelessCornerRadius:             framelessCornerRadiusForPlatform(),
		},
	})
	if win == nil {
		return errors.New("skydive text input window creation failed")
	}
	skydiveTextInputMu.Lock()
	if skydiveTextInputWin == nil {
		skydiveTextInputWin = win
	}
	skydiveTextInputMu.Unlock()
	return nil
}

func centerSkydiveTextInputWindow(win *application.WebviewWindow) {
	if win == nil {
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
	x, y := skydiveWorkOrigin(mx, my, mw, mh, skydiveTextInputWidth, skydiveTextInputHeight)
	win.SetPosition(x, y)
}

// SkydiveSubmitTextInput hides the input window and restores focus to the
// operated window BEFORE feeding the finalized typed command through the
// voice pipeline. Running HearPartial+Finish before hiding raced the focus
// hand-back: the worker observed the text-input window itself instead of
// the operated app, and the speculative partial could also consume the
// sentence before Finish ran.
func (a *App) SkydiveSubmitTextInput(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	log.Printf("[skydive] text_input submit armed=%t text=%q", skydiveArmed(), skydiveTruncateRunes(skydiveOneLine(redactCredentialText(text)), 80))
	a.hideSkydiveTextInputWindow()
	if a != nil && skydiveArmed() {
		a.emitEvent("skydive:partial", map[string]any{"text": text})
	}
	return a.SkydiveFinishUtterance(text)
}

// SkydiveHideTextInputWindow dismisses the input window without
// submitting (Esc) and returns focus to the operated window.
func (a *App) SkydiveHideTextInputWindow() {
	a.hideSkydiveTextInputWindow()
}

func (a *App) hideSkydiveTextInputWindow() {
	skydiveTextInputMu.Lock()
	win := skydiveTextInputWin
	prev := skydiveTextInputPrevHWND
	skydiveTextInputPrevHWND = 0
	skydiveTextInputMu.Unlock()
	if win != nil {
		skydiveTextInputHideFn(win)
	}
	if prev != 0 {
		skydiveRestoreForegroundFn(prev)
	}
}

const skydiveTextInputBootFlagMarker = "window.__MACLAW_SKYDIVE_TEXT_INPUT__=true</script>"

// injectSkydiveTextInputBootFlag marks the shell for the input
// window, mirroring injectSkydiveWorkBootFlag.
func injectSkydiveTextInputBootFlag(html []byte) []byte {
	if bytes.Contains(html, []byte(skydiveTextInputBootFlagMarker)) {
		return html
	}
	return insertAfterShellHead(html,
		"<script>"+skydiveTextInputBootFlagMarker+
			"<style>#maclaw-boot-splash{display:none!important}</style>")
}
