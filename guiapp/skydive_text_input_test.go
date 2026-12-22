package guiapp

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// G4: the input chord is registered on a fresh arm and released on
// disarm, mirroring the stop chord.
func TestSkydiveTextInputShortcutArmRegistersAndDisarmUnregisters(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydiveTextInputRegisterFn
	prevUnreg := skydiveTextInputUnregisterFn
	prevHeld := skydiveTextInputHeldChord
	var regCalls, unregCalls atomic.Int32
	skydiveTextInputRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydiveTextInputUnregisterFn = func(string) error { unregCalls.Add(1); return nil }
	skydiveTextInputShortcutMu.Lock()
	skydiveTextInputHeldChord = ""
	skydiveTextInputShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveTextInputRegisterFn = prevReg
		skydiveTextInputUnregisterFn = prevUnreg
		skydiveTextInputShortcutMu.Lock()
		skydiveTextInputHeldChord = prevHeld
		skydiveTextInputShortcutMu.Unlock()
	})

	app := &App{}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if regCalls.Load() != 1 {
		t.Fatalf("register calls = %d, want 1", regCalls.Load())
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls = %d, want 1", unregCalls.Load())
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("second SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls after second disarm = %d, want 1", unregCalls.Load())
	}
}

func TestSkydiveTextInputShortcutRegistrationFailureDoesNotBlockArm(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydiveTextInputRegisterFn
	prevUnreg := skydiveTextInputUnregisterFn
	prevHeld := skydiveTextInputHeldChord
	skydiveTextInputRegisterFn = func(string) error { return errors.New("already owned") }
	skydiveTextInputUnregisterFn = func(string) error { return nil }
	skydiveTextInputShortcutMu.Lock()
	skydiveTextInputHeldChord = ""
	skydiveTextInputShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveTextInputRegisterFn = prevReg
		skydiveTextInputUnregisterFn = prevUnreg
		skydiveTextInputShortcutMu.Lock()
		skydiveTextInputHeldChord = prevHeld
		skydiveTextInputShortcutMu.Unlock()
	})
	if _, err := (&App{}).SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("arm must succeed despite input chord failure: %v", err)
	}
}

// Submitting typed text feeds the voice pipeline and hands focus
// back to the window that was foreground before the input opened.
func TestSkydiveSubmitTextInputFeedsPipelineAndRestoresFocus(t *testing.T) {
	withSkydiveArmHooks(t)
	prevWin := skydiveTextInputWin
	prevPrev := skydiveTextInputPrevHWND
	prevHide := skydiveTextInputHideFn
	prevRestore := skydiveRestoreForegroundFn
	var hideCalls atomic.Int32
	var restored uintptr
	// A dummy window pointer: the hide seam is stubbed, so no wails
	// call ever reaches it.
	skydiveTextInputWin = &application.WebviewWindow{}
	skydiveTextInputPrevHWND = 0xBEEF
	skydiveTextInputHideFn = func(*application.WebviewWindow) { hideCalls.Add(1) }
	skydiveRestoreForegroundFn = func(hwnd uintptr) { restored = hwnd }
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydiveTextInputWin = prevWin
		skydiveTextInputPrevHWND = prevPrev
		skydiveTextInputHideFn = prevHide
		skydiveRestoreForegroundFn = prevRestore
	})

	app := &App{}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if err := app.SkydiveSubmitTextInput("  打开设置  "); err != nil {
		t.Fatalf("SkydiveSubmitTextInput: %v", err)
	}
	skydiveRT.mu.Lock()
	u := skydiveRT.utterance
	skydiveRT.mu.Unlock()
	if u != "打开设置" {
		t.Fatalf("utterance = %q, want the typed text", u)
	}
	if hideCalls.Load() != 1 || restored != 0xBEEF {
		t.Fatalf("hide=%d restored=%#x, want hide=1 restored=0xBEEF", hideCalls.Load(), restored)
	}
	if err := app.SkydiveSubmitTextInput(""); err != nil {
		t.Fatalf("empty submit: %v", err)
	}
	app.SkydiveHideTextInputWindow()
	if hideCalls.Load() != 2 {
		t.Fatalf("hide calls = %d, want 2", hideCalls.Load())
	}
	if restored != 0xBEEF {
		t.Fatalf("restored after spent capture = %#x, want unchanged 0xBEEF", restored)
	}
}

func TestSkydiveTextInputBootFlagInjection(t *testing.T) {
	shell := []byte("<html><head><title>x</title></head><body></body></html>")
	injected := injectSkydiveTextInputBootFlag(shell)
	if !bytes.Contains(injected, []byte(skydiveTextInputBootFlagMarker)) {
		t.Fatal("boot flag marker missing from injected shell")
	}
	if again := injectSkydiveTextInputBootFlag(injected); bytes.Count(again, []byte(skydiveTextInputBootFlagMarker)) != 1 {
		t.Fatal("injection must be idempotent")
	}
}
