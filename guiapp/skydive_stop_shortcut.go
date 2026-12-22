package guiapp

import (
	"errors"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// G2: the stop shortcut is the third stop insurance, beside the voice
// "stop" phrase and the rail button. It is a global accelerator, so it
// works while the main window is fully occluded by the operated app.
// The chord lives in the skydive_stop_shortcut config key; the operator
// fixed the default as Ctrl+Shift+M. It is registered on a fresh arm
// and unregistered (by chord, never UnregisterAll) on every disarm,
// through the vendored GlobalShortcutManager; no hand written
// RegisterHotKey. Esc x2 is not a chord the manager can express and
// is dropped in favour of this binding.
const skydiveStopShortcutDefaultChord = "Ctrl+Shift+M"

var (
	skydiveStopShortcutMu           sync.Mutex
	skydiveStopShortcutHeldChord    string
	skydiveStopShortcutRegisterFn   = func(chord string) error { return skydiveStopShortcutRegisterDefault(chord) }
	skydiveStopShortcutUnregisterFn = func(chord string) error { return skydiveStopShortcutUnregisterDefault(chord) }
)

// skydiveStopShortcutChordFor resolves the configured stop chord,
// falling back to the default when unset or the config cannot load.
// A failed load must not strand the arm without a stop chord.
func skydiveStopShortcutChordFor(a *App) string {
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil && strings.TrimSpace(cfg.SkydiveStopShortcut) != "" {
			return strings.TrimSpace(cfg.SkydiveStopShortcut)
		}
	}
	return skydiveStopShortcutDefaultChord
}

// skydiveRegisterStopShortcut binds the stop chord. Registration
// failure never blocks arming (voice and rail stop remain), but the
// caller records the outcome in the status payload so the rail and
// the work card can surface it instead of failing silently.
func skydiveRegisterStopShortcut(chord string) bool {
	if strings.TrimSpace(chord) == "" {
		return false
	}
	skydiveStopShortcutMu.Lock()
	if skydiveStopShortcutHeldChord == chord {
		skydiveStopShortcutMu.Unlock()
		return true
	}
	// A different chord is already held: release it before binding the
	// new one, or the stale binding keeps firing after disarm.
	prevHeld := skydiveStopShortcutHeldChord
	skydiveStopShortcutHeldChord = ""
	skydiveStopShortcutMu.Unlock()
	if prevHeld != "" && skydiveStopShortcutUnregisterFn != nil {
		_ = skydiveStopShortcutUnregisterFn(prevHeld)
	}
	if skydiveStopShortcutRegisterFn == nil {
		return false
	}
	if err := skydiveStopShortcutRegisterFn(chord); err != nil {
		return false
	}
	skydiveStopShortcutMu.Lock()
	skydiveStopShortcutHeldChord = chord
	skydiveStopShortcutMu.Unlock()
	return true
}

// skydiveUnregisterStopShortcut releases the stop chord. Idempotent:
// a disarm for a session that never held the chord is a no-op.
func skydiveUnregisterStopShortcut(chord string) {
	// An empty chord is the disarmed marker, never a held binding.
	if strings.TrimSpace(chord) == "" {
		return
	}
	skydiveStopShortcutMu.Lock()
	held := skydiveStopShortcutHeldChord == chord
	if held {
		skydiveStopShortcutHeldChord = ""
	}
	skydiveStopShortcutMu.Unlock()
	if !held {
		return
	}
	_ = skydiveStopShortcutUnregisterFn(chord)
}

func skydiveStopShortcutManager() *application.GlobalShortcutManager {
	if runningWails3App == nil || runningWails3App.GlobalShortcut == nil {
		return nil
	}
	return runningWails3App.GlobalShortcut
}

func skydiveStopShortcutRegisterDefault(chord string) error {
	mgr := skydiveStopShortcutManager()
	if mgr == nil {
		return errors.New("wails app is not running")
	}
	if mgr.IsRegistered(chord) {
		return nil
	}
	return mgr.Register(chord, func() {
		// Fires on its own goroutine; disarm is goroutine-safe.
		skydiveDisarmControl(skydiveReasonDisarmed)
	})
}

func skydiveStopShortcutUnregisterDefault(chord string) error {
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
