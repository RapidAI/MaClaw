package main

// fswatch.go - drive the companion's own 全屏 button and then watch the
// cursor without touching the mouse.
//
// The click is the real path the user takes, but a click alone was never
// enough to reproduce the fault; the mouse move that the other modes do
// afterwards is exactly what makes Chromium re-assert its cursor. So this
// mode clicks and then only reads.
import (
	"fmt"
	"time"
)

func runFSWatch(hwnd uintptr, fsX, fsY int32, watchSeconds int) {
	fmt.Println("=== baseline ===")
	reportCursor("baseline")

	fmt.Println("=== click 全屏 ===")
	clickAt(fsX, fsY)
	time.Sleep(1500 * time.Millisecond)
	r := windowRect(hwnd)
	fmt.Printf("  window rect=[%d,%d-%d,%d]\n", r.Left, r.Top, r.Right, r.Bottom)
	reportCursor("after-fullscreen-click")

	fmt.Printf("=== watching %ds, mouse NOT touched ===\n", watchSeconds)
	runWatch(watchSeconds)
}
