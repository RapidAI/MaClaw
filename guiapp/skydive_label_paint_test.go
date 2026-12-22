package guiapp

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// G6: the label sits above-right of the landing point and flips
// below it near the top edge, clamped inside known bounds.
func TestSkydivePointerLabelOrigin(t *testing.T) {
	if x, y := skydivePointerLabelOrigin(200, 200, 280, 40, 0, 0); x != 214 || y != 152 {
		t.Fatalf("above-right = (%d, %d), want (214, 152)", x, y)
	}
	if x, y := skydivePointerLabelOrigin(200, 20, 280, 40, 0, 0); x != 214 || y != 34 {
		t.Fatalf("flipped below = (%d, %d), want (214, 34)", x, y)
	}
	if x, y := skydivePointerLabelOrigin(1900, 200, 280, 40, 1920, 1080); x != 1640 || y != 152 {
		t.Fatalf("clamped right = (%d, %d), want (1640, 152)", x, y)
	}
}

func TestSkydiveClickLabelText(t *testing.T) {
	if got := skydiveClickLabelText("保存"); got != "点击 保存" {
		t.Fatalf("named click = %q, want %q", got, "点击 保存")
	}
	if got := skydiveClickLabelText("  "); got != "点击" {
		t.Fatalf("unnamed click = %q, want bare label", got)
	}
}

// Full capture scope hides the label and paint canvas and restores
// both on leave; the thumbnail scope touches neither.
func TestSkydiveCaptureExclusionFullScopeHidesLabelAndPaintCanvas(t *testing.T) {
	prevLabelWin := skydiveLabelWin
	prevPaintWin := skydivePaintWin
	prevLabelShow, prevLabelHide := skydiveLabelShowFn, skydiveLabelHideFn
	prevPaintShow, prevPaintHide := skydivePaintShowFn, skydivePaintHideFn
	var labelShows, labelHides, paintShows, paintHides atomic.Int32
	skydiveLabelWin = &application.WebviewWindow{}
	skydivePaintWin = &application.WebviewWindow{}
	skydiveLabelShowFn = func(*application.WebviewWindow) { labelShows.Add(1) }
	skydiveLabelHideFn = func(*application.WebviewWindow) { labelHides.Add(1) }
	skydivePaintShowFn = func(*application.WebviewWindow) { paintShows.Add(1) }
	skydivePaintHideFn = func(*application.WebviewWindow) { paintHides.Add(1) }
	skydiveRT.mu.Lock()
	skydiveRT.painting = true
	skydiveRT.mu.Unlock()
	skydiveLabelMu.Lock()
	skydiveLabelShown = true
	skydiveLabelMu.Unlock()
	t.Cleanup(func() {
		skydiveLabelWin, skydivePaintWin = prevLabelWin, prevPaintWin
		skydiveLabelShowFn, skydiveLabelHideFn = prevLabelShow, prevLabelHide
		skydivePaintShowFn, skydivePaintHideFn = prevPaintShow, prevPaintHide
		skydiveRT.mu.Lock()
		skydiveRT.painting = false
		skydiveRT.mu.Unlock()
		skydiveLabelMu.Lock()
		skydiveLabelShown = false
		skydiveLabelMu.Unlock()
	})

	_, _ = skydiveCaptureExclusionEnterThumbnail()
	if labelHides.Load() != 0 || paintHides.Load() != 0 {
		t.Fatalf("thumbnail scope hid label/canvas: %d/%d", labelHides.Load(), paintHides.Load())
	}
	_, _ = skydiveCaptureExclusionEnter()
	if labelHides.Load() != 1 || paintHides.Load() != 1 {
		t.Fatalf("full scope hid label/canvas: %d/%d, want 1/1", labelHides.Load(), paintHides.Load())
	}
	skydiveCaptureExclusionLeave()
	if labelShows.Load() != 0 || paintShows.Load() != 0 {
		t.Fatalf("inner leave restored label/canvas: %d/%d", labelShows.Load(), paintShows.Load())
	}
	skydiveCaptureExclusionLeave()
	if labelShows.Load() != 1 || paintShows.Load() != 1 {
		t.Fatalf("outer leave restored label/canvas: %d/%d, want 1/1", labelShows.Load(), paintShows.Load())
	}
}

// Painting suppresses decisions but keeps listening: a partial
// heard while painting does not reach the utterance, and resumes
// after exit.
func TestSkydivePaintingSuppressesDispatch(t *testing.T) {
	withSkydiveArmHooks(t)
	prevShow, prevHide := skydivePaintShowFn, skydivePaintHideFn
	prevWin := skydivePaintWin
	var shows, hides atomic.Int32
	skydivePaintWin = &application.WebviewWindow{}
	skydivePaintShowFn = func(*application.WebviewWindow) { shows.Add(1) }
	skydivePaintHideFn = func(*application.WebviewWindow) { hides.Add(1) }
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydivePaintShowFn, skydivePaintHideFn = prevShow, prevHide
		skydivePaintWin = prevWin
	})

	app := &App{}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if _, err := app.SkydiveEnterPaintingMode(); err != nil {
		t.Fatalf("SkydiveEnterPaintingMode: %v", err)
	}
	if st := skydiveStatusSnapshot(); st["painting"] != true {
		t.Fatalf("status painting = %v, want true", st["painting"])
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatalf("HearPartial during painting: %v", err)
	}
	skydiveRT.mu.Lock()
	u := skydiveRT.utterance
	skydiveRT.mu.Unlock()
	if u != "" {
		t.Fatalf("utterance during painting = %q, want dropped", u)
	}
	if _, err := app.SkydiveExitPaintingMode(); err != nil {
		t.Fatalf("SkydiveExitPaintingMode: %v", err)
	}
	if st := skydiveStatusSnapshot(); st["painting"] != false {
		t.Fatalf("status painting after exit = %v, want false", st["painting"])
	}
	if err := app.SkydiveHearPartial("打开记事本"); err != nil {
		t.Fatalf("HearPartial after exit: %v", err)
	}
	skydiveRT.mu.Lock()
	u = skydiveRT.utterance
	skydiveRT.mu.Unlock()
	if u != "打开记事本" {
		t.Fatalf("utterance after exit = %q, want the heard text", u)
	}
	if hides.Load() == 0 {
		t.Fatal("exit did not hide the canvas")
	}
}

// The paint chord registers on arm and unregisters once on disarm.
func TestSkydivePaintShortcutArmRegistersAndDisarmUnregisters(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydivePaintRegisterFn
	prevUnreg := skydivePaintUnregisterFn
	prevHeld := skydivePaintHeldChord
	var regCalls, unregCalls atomic.Int32
	skydivePaintRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydivePaintUnregisterFn = func(string) error { unregCalls.Add(1); return nil }
	skydivePaintShortcutMu.Lock()
	skydivePaintHeldChord = ""
	skydivePaintShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydivePaintRegisterFn = prevReg
		skydivePaintUnregisterFn = prevUnreg
		skydivePaintShortcutMu.Lock()
		skydivePaintHeldChord = prevHeld
		skydivePaintShortcutMu.Unlock()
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
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("second SkydiveDisarm: %v", err)
	}
	if unregCalls.Load() != 1 {
		t.Fatalf("unregister calls = %d, want 1", unregCalls.Load())
	}
}

func TestSkydivePaintShortcutRegistrationFailureDoesNotBlockArm(t *testing.T) {
	withSkydiveArmHooks(t)
	prevReg := skydivePaintRegisterFn
	prevUnreg := skydivePaintUnregisterFn
	prevHeld := skydivePaintHeldChord
	skydivePaintRegisterFn = func(string) error { return errors.New("already owned") }
	skydivePaintUnregisterFn = func(string) error { return nil }
	skydivePaintShortcutMu.Lock()
	skydivePaintHeldChord = ""
	skydivePaintShortcutMu.Unlock()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		skydivePaintRegisterFn = prevReg
		skydivePaintUnregisterFn = prevUnreg
		skydivePaintShortcutMu.Lock()
		skydivePaintHeldChord = prevHeld
		skydivePaintShortcutMu.Unlock()
	})
	if _, err := (&App{}).SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("arm must succeed despite paint chord failure: %v", err)
	}
}

func TestSkydiveDecisionSuppressedLocked(t *testing.T) {
	now := time.Now()
	skydiveRT.mu.Lock()
	skydiveRT.pausedUntil = time.Time{}
	skydiveRT.painting = false
	if skydiveDecisionSuppressedLocked(now) {
		t.Fatal("neither pause nor painting must not suppress")
	}
	skydiveRT.painting = true
	if !skydiveDecisionSuppressedLocked(now) {
		t.Fatal("painting must suppress decisions")
	}
	skydiveRT.painting = false
	skydiveRT.pausedUntil = now.Add(time.Minute)
	if !skydiveDecisionSuppressedLocked(now) {
		t.Fatal("pause must suppress decisions")
	}
	skydiveRT.pausedUntil = time.Time{}
	skydiveRT.mu.Unlock()
}

func TestInjectSkydiveLabelAndPaintBootFlags(t *testing.T) {
	html := []byte("<html><head></head><body></body></html>")
	out := injectSkydiveLabelBootFlag(html)
	if bytes.Equal(out, html) || !bytes.Equal(injectSkydiveLabelBootFlag(out), out) {
		t.Fatal("label boot flag injection is not idempotent")
	}
	out = injectSkydivePaintBootFlag(out)
	if bytes.Equal(out, html) || !bytes.Equal(injectSkydivePaintBootFlag(out), out) {
		t.Fatal("paint boot flag injection is not idempotent")
	}
}

// Registering a different chord must release the previously held one,
// or the stale binding keeps firing after disarm.
func TestSkydivePaintRegisterChangeReleasesPrevious(t *testing.T) {
	prevReg := skydivePaintRegisterFn
	prevUnreg := skydivePaintUnregisterFn
	prevHeld := skydivePaintHeldChord
	var regCalls, unregCalls atomic.Int32
	var unregistered []string
	skydivePaintRegisterFn = func(string) error { regCalls.Add(1); return nil }
	skydivePaintUnregisterFn = func(chord string) error { unregCalls.Add(1); unregistered = append(unregistered, chord); return nil }
	skydivePaintShortcutMu.Lock()
	skydivePaintHeldChord = ""
	skydivePaintShortcutMu.Unlock()
	t.Cleanup(func() {
		skydivePaintRegisterFn = prevReg
		skydivePaintUnregisterFn = prevUnreg
		skydivePaintShortcutMu.Lock()
		skydivePaintHeldChord = prevHeld
		skydivePaintShortcutMu.Unlock()
	})

	skydiveRegisterPaintShortcut("Ctrl+Shift+P")
	skydiveRegisterPaintShortcut("Ctrl+Shift+B")
	if regCalls.Load() != 2 {
		t.Fatalf("register calls = %d, want 2", regCalls.Load())
	}
	if unregCalls.Load() != 1 || len(unregistered) != 1 || unregistered[0] != "Ctrl+Shift+P" {
		t.Fatalf("unregister calls = %d unregistered = %v, want exactly [Ctrl+Shift+P]", unregCalls.Load(), unregistered)
	}
	skydivePaintShortcutMu.Lock()
	gotHeld := skydivePaintHeldChord
	skydivePaintShortcutMu.Unlock()
	if gotHeld != "Ctrl+Shift+B" {
		t.Fatalf("held chord = %q, want Ctrl+Shift+B", gotHeld)
	}
}
