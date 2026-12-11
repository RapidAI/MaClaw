package main

// watch.go - observe the cursor state WITHOUT touching the mouse.
//
// Every other mode of this tool moves the pointer, and a mouse move over the
// WebView is exactly what makes Chromium re-assert its cursor. Sampling
// while moving therefore reports a healthy cursor even when the user cannot
// see one. This mode only reads.
//
// The decisive measurement is the cursor bitmap: GetCursorInfo can report a
// valid, visible cursor while the sprite that is actually painted is empty.
// The bitmap is captured whenever the cursor handle or the visibility flag
// changes, so a broken sample is kept even if the state recovers later.
import (
	"fmt"
	"time"
	"unsafe"
)

func cursorPos() point {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt
}

func runWatch(seconds int) {
	fmt.Printf("=== watching cursor state for %ds (mouse is NOT touched) ===\n", seconds)
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	lastPos := ""
	lastShape := ""
	captures := 0
	for time.Now().Before(deadline) {
		pt := cursorPos()
		showing, cur := cursorShowing()
		under := windowFromPoint(pt.X, pt.Y)
		cls := className(under)
		pid := pidOf(under)

		posKey := fmt.Sprintf("%d,%d", pt.X, pt.Y)
		if posKey != lastPos {
			fmt.Printf("[%s] pos=(%d,%d) SHOWING=%v cur=%#x under=%#x class=%q pid=%d\n",
				time.Now().Format("15:04:05.000"), pt.X, pt.Y, showing, cur, under, cls, pid)
			lastPos = posKey
		}

		shapeKey := fmt.Sprintf("%v|%#x|%#x|%s|%d", showing, cur, under, cls, pid)
		if shapeKey != lastShape {
			lastShape = shapeKey
			captures++
			fmt.Printf("[%s] *** cursor state changed: showing=%v cur=%#x owner=%#x %q pid=%d ***\n",
				time.Now().Format("15:04:05.000"), showing, cur, under, cls, pid)
			captureCursor(fmt.Sprintf("watch-%02d", captures), outDir)
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Printf("=== watch finished, %d cursor states captured ===\n", captures)
}
