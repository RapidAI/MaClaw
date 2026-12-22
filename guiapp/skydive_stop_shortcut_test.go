package guiapp

import (
	"errors"
	"sync/atomic"
	"testing"
)

// G2: arm binds the stop chord, disarm releases it by chord, and a
// registration failure surfaces in the status flag without blocking
// the arm. The native manager is stubbed through the seams.
func TestSkydiveStopShortcutArmRegistersAndDisarmUnregisters(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydiveStopShortcutRegisterFn
	prevUnreg := skydiveStopShortcutUnregisterFn
	prevHeldChord := skydiveStopShortcutHeldChord
	var regCalls, unregCalls atomic.Int32
	skydiveStopShortcutRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydiveStopShortcutUnregisterFn = func(string) error { unregCalls.Add(1); return nil }
	skydiveStopShortcutMu.Lock()
	skydiveStopShortcutHeldChord = ""
	skydiveStopShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveStopShortcutRegisterFn = prevReg
		skydiveStopShortcutUnregisterFn = prevUnreg
		skydiveStopShortcutMu.Lock()
		skydiveStopShortcutHeldChord = prevHeldChord
		skydiveStopShortcutMu.Unlock()
	})

	app := &App{}
	st, err := app.SkydiveArm("desktop-user:proj", false)
	if err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if regCalls.Load() != 1 {
		t.Fatalf("register calls = %d, want 1", regCalls.Load())
	}
	if got, ok := st["stop_shortcut_available"].(bool); !ok || !got {
		t.Fatalf("stop_shortcut_available = %v, want true", st["stop_shortcut_available"])
	}
	if got, _ := st["stop_shortcut"].(string); got != skydiveStopShortcutDefaultChord {
		t.Fatalf("stop_shortcut = %q, want %q", got, skydiveStopShortcutDefaultChord)
	}

	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls = %d, want 1", unregCalls.Load())
	}
	// A second disarm must not unregister again: the chord is no
	// longer held.
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("second SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls after second disarm = %d, want 1", unregCalls.Load())
	}
}

func TestSkydiveStopShortcutRegistrationFailureDoesNotBlockArm(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydiveStopShortcutRegisterFn
	prevUnreg := skydiveStopShortcutUnregisterFn
	prevHeldChord := skydiveStopShortcutHeldChord
	var unregCalls atomic.Int32
	skydiveStopShortcutRegisterFn = func(string) error { return errors.New("already owned by another app") }
	skydiveStopShortcutUnregisterFn = func(string) error { unregCalls.Add(1); return nil }
	skydiveStopShortcutMu.Lock()
	skydiveStopShortcutHeldChord = ""
	skydiveStopShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveStopShortcutRegisterFn = prevReg
		skydiveStopShortcutUnregisterFn = prevUnreg
		skydiveStopShortcutMu.Lock()
		skydiveStopShortcutHeldChord = prevHeldChord
		skydiveStopShortcutMu.Unlock()
	})

	app := &App{}
	st, err := app.SkydiveArm("desktop-user:proj", false)
	if err != nil {
		t.Fatalf("SkydiveArm must succeed despite shortcut failure: %v", err)
	}
	if got, ok := st["stop_shortcut_available"].(bool); !ok || got {
		t.Fatalf("stop_shortcut_available = %v, want false", st["stop_shortcut_available"])
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 0 {
		t.Fatalf("unregister calls = %d, want 0 (never held)", unregCalls.Load())
	}
}

func TestSkydiveStopShortcutRegisterUnregisterIdempotent(t *testing.T) {
	prevReg := skydiveStopShortcutRegisterFn
	prevUnreg := skydiveStopShortcutUnregisterFn
	prevHeldChord := skydiveStopShortcutHeldChord
	var regCalls, unregCalls atomic.Int32
	skydiveStopShortcutRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydiveStopShortcutUnregisterFn = func(string) error { unregCalls.Add(1); return nil }
	skydiveStopShortcutMu.Lock()
	skydiveStopShortcutHeldChord = ""
	skydiveStopShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveStopShortcutRegisterFn = prevReg
		skydiveStopShortcutUnregisterFn = prevUnreg
		skydiveStopShortcutMu.Lock()
		skydiveStopShortcutHeldChord = prevHeldChord
		skydiveStopShortcutMu.Unlock()
	})

	if !skydiveRegisterStopShortcut("Ctrl+Shift+M") || !skydiveRegisterStopShortcut("Ctrl+Shift+M") {
		t.Fatal("register should report available")
	}
	if regCalls.Load() != 1 {
		t.Fatalf("register calls = %d, want 1", regCalls.Load())
	}
	skydiveUnregisterStopShortcut("Ctrl+Shift+M")
	skydiveUnregisterStopShortcut("Ctrl+Shift+M")
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls = %d, want 1", unregCalls.Load())
	}
}

// Changing the chord (e.g. via config) and re-registering must release
// the previously held chord, or the stale binding keeps firing after
// disarm.
func TestSkydiveStopShortcutRegisterChangeReleasesPrevious(t *testing.T) {
	prevReg := skydiveStopShortcutRegisterFn
	prevUnreg := skydiveStopShortcutUnregisterFn
	prevHeldChord := skydiveStopShortcutHeldChord
	var regCalls, unregCalls atomic.Int32
	var unregistered []string
	skydiveStopShortcutRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydiveStopShortcutUnregisterFn = func(chord string) error { unregCalls.Add(1); unregistered = append(unregistered, chord); return nil }
	skydiveStopShortcutMu.Lock()
	skydiveStopShortcutHeldChord = ""
	skydiveStopShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveStopShortcutRegisterFn = prevReg
		skydiveStopShortcutUnregisterFn = prevUnreg
		skydiveStopShortcutMu.Lock()
		skydiveStopShortcutHeldChord = prevHeldChord
		skydiveStopShortcutMu.Unlock()
	})

	if !skydiveRegisterStopShortcut("Ctrl+Shift+M") {
		t.Fatal("first register should report available")
	}
	if !skydiveRegisterStopShortcut("Ctrl+Shift+K") {
		t.Fatal("second register should report available")
	}
	if regCalls.Load() != 2 {
		t.Fatalf("register calls = %d, want 2", regCalls.Load())
	}
	if unregCalls.Load() != 1 || len(unregistered) != 1 || unregistered[0] != "Ctrl+Shift+M" {
		t.Fatalf("unregister calls = %d unregistered = %v, want exactly [Ctrl+Shift+M]", unregCalls.Load(), unregistered)
	}
	skydiveStopShortcutMu.Lock()
	gotHeld := skydiveStopShortcutHeldChord
	skydiveStopShortcutMu.Unlock()
	if gotHeld != "Ctrl+Shift+K" {
		t.Fatalf("held chord = %q, want Ctrl+Shift+K", gotHeld)
	}
	// Disarm releases only the current chord.
	skydiveUnregisterStopShortcut("Ctrl+Shift+K")
	if unregCalls.Load() != 2 {
		t.Fatalf("unregister calls after disarm = %d, want 2", unregCalls.Load())
	}
}
