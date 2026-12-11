package application

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// TestCursorWatchdogRepairsOnlyAfterRepeatedEmptySprites pins the pointer
// watchdog policy.
//
// Chromium parks an empty cursor while it waits for the compositor to hand
// over the real one, so a single empty reading is normal and must not
// trigger anything. The repair runs only after a short run of empty
// readings over this window, and it must stay quiet while the pointer is
// visible or somewhere else.
func TestCursorWatchdogRepairsOnlyAfterRepeatedEmptySprites(t *testing.T) {
	origEmpty := cursorSpriteHooks.empty
	origOver := cursorSpriteHooks.overWindow
	t.Cleanup(func() {
		cursorSpriteHooks.empty = origEmpty
		cursorSpriteHooks.overWindow = origOver
	})

	empty := false
	over := true
	cursorSpriteHooks.empty = func() bool { return empty }
	cursorSpriteHooks.overWindow = func(w32.HWND) bool { return over }

	w := &windowsWebviewWindow{}
	repairs := 0
	repair := func() { repairs++ }

	// A visible pointer must never trigger a repair.
	for i := 0; i < 5; i++ {
		w.cursorWatchdogTick(repair)
	}
	if repairs != 0 {
		t.Fatalf("a visible pointer must not trigger a repair, got %d", repairs)
	}

	// One empty reading is normal: Chromium does that on every cursor change.
	empty = true
	w.cursorWatchdogTick(repair)
	if repairs != 0 {
		t.Fatalf("a single empty sprite must not trigger a repair, got %d", repairs)
	}

	// The pointer is somewhere else: no repair, and the run resets.
	over = false
	w.cursorWatchdogTick(repair)
	if repairs != 0 {
		t.Fatalf("a pointer outside the window must not trigger a repair, got %d", repairs)
	}
	if w.cursorEmptyTicks != 0 {
		t.Fatalf("a pointer outside the window must reset the run, got %d ticks", w.cursorEmptyTicks)
	}

	// A run of empty readings over this window repairs once.
	over = true
	for i := 0; i < cursorEmptyTicksBeforeRepair; i++ {
		w.cursorWatchdogTick(repair)
	}
	if repairs != 1 {
		t.Fatalf("a stuck empty sprite must trigger exactly one repair, got %d", repairs)
	}
}
