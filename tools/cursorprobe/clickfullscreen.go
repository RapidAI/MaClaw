// clickfullscreen.go — reproduce the user's exact path: really click the
// companion's 全屏 button with injected mouse input, then measure the cursor.
//
// The F11 path (postF11) is not the same state as a real click on the button:
// the click leaves the pointer over the title bar and the mouse button
// transition happens inside the native fullscreen transition.
package main

import (
	"fmt"
	"time"
	"unsafe"
)

type mouseInputEx struct {
	Type  uint32
	_     [4]byte
	Dx    int32
	Dy    int32
	Data  uint32
	Flags uint32
	Time  uint32
	Extra uintptr
}

func abs32(v, max int32) int32 {
	if max <= 1 {
		return v
	}
	return v * 65535 / (max - 1)
}

// clickAt moves the pointer to (x,y) and performs a real left click.
func clickAt(x, y int32) {
	move := mouseInputEx{Type: 0, Dx: abs32(x, 2560), Dy: abs32(y, 1440), Flags: 0x0001 | 0x8000}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&move)), unsafe.Sizeof(move))
	time.Sleep(200 * time.Millisecond)
	down := mouseInputEx{Type: 0, Dx: abs32(x, 2560), Dy: abs32(y, 1440), Flags: 0x0002}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
	time.Sleep(60 * time.Millisecond)
	up := mouseInputEx{Type: 0, Dx: abs32(x, 2560), Dy: abs32(y, 1440), Flags: 0x0004}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
	time.Sleep(400 * time.Millisecond)
}

// reportCursor prints the cursor state at the current pointer position.
func reportCursor(tag string) {
	cur := getCursor()
	showing, shown := cursorShowing()
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	fmt.Printf("  [%s] pos=(%d,%d) GetCursor=%#x SHOWING=%v shownCur=%#x shape=%s\n",
		tag, pt.X, pt.Y, cur, showing, shown, describeCursor(shown))
	captureCursor(tag, outDir)
}

// runClickFullscreen clicks the title-bar fullscreen button, measures the
// cursor in the fullscreen state, then clicks again to restore.
func runClickFullscreen(hwnd uintptr, buttonX, buttonY int32) {
	fmt.Println("=== before click ===")
	r := windowRect(hwnd)
	fmt.Printf("  window rect=[%d,%d-%d,%d]\n", r.Left, r.Top, r.Right, r.Bottom)
	reportCursor("before")

	fmt.Println("=== clicking 全屏 button ===")
	clickAt(buttonX, buttonY)
	time.Sleep(1200 * time.Millisecond)
	r = windowRect(hwnd)
	fmt.Printf("  window rect=[%d,%d-%d,%d] (fullscreen would be 0,0-2560,1440)\n", r.Left, r.Top, r.Right, r.Bottom)
	fmt.Println("  --- cursor at rest, pointer still on the button ---")
	reportCursor("fs-rest")
	time.Sleep(500 * time.Millisecond)
	reportCursor("fs-rest-2")

	fmt.Println("  --- moving across the window ---")
	for _, p := range [][2]int32{{1280, 20}, {1280, 400}, {1280, 900}, {300, 500}, {2400, 700}} {
		injectMouseMove(p[0], p[1])
		time.Sleep(250 * time.Millisecond)
		reportCursor(fmt.Sprintf("fs-move-%d-%d", p[0], p[1]))
	}

	fmt.Println("=== clicking 恢复 button (leave fullscreen) ===")
	clickAt(buttonX, buttonY)
	time.Sleep(1200 * time.Millisecond)
	r = windowRect(hwnd)
	fmt.Printf("  window rect=[%d,%d-%d,%d]\n", r.Left, r.Top, r.Right, r.Bottom)
	reportCursor("after-restore")
	injectMouseMove(1280, 400)
	time.Sleep(250 * time.Millisecond)
	reportCursor("after-restore-move")
}
