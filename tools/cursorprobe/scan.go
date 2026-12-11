package main

// scan.go - inventory of the visible top-level windows.
// The cursor is only invisible where it is painted, so the first question
// is always: which window is under the pointer and which process owns it.
import (
	"fmt"
	"syscall"
)

func findAllWindows() []uintptr {
	var out []uintptr
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		out = append(out, hwnd)
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

func runScan() {
	pt := cursorPos()
	showing, cur := cursorShowing()
	under := windowFromPoint(pt.X, pt.Y)
	fmt.Printf("pointer pos=(%d,%d) SHOWING=%v cur=%#x under=%#x class=%q pid=%d\n",
		pt.X, pt.Y, showing, cur, under, className(under), pidOf(under))
	fmt.Println("=== visible top-level windows ===")
	for _, h := range findAllWindows() {
		if !visible(h) {
			continue
		}
		r := windowRect(h)
		fmt.Printf("hwnd=%#x pid=%-6d class=%-30s rect=[%d,%d-%d,%d] %q\n",
			h, pidOf(h), className(h), r.Left, r.Top, r.Right, r.Bottom, windowText(h))
	}
}
