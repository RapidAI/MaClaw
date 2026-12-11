package main

// setarrow.go - can the host process replace a cursor that another process
// (the WebView2 browser) set on its own window?
//
// The disappearing pointer is a fully transparent sprite that Chromium set
// on the WebView's own window. The host process cannot touch that window,
// but SetCursor changes the current cursor for the system. If the host's
// SetCursor wins, the pointer comes back without touching Chromium at all.
import (
	"fmt"
	"time"
)

func runSetArrow() {
	showing, cur := cursorShowing()
	fmt.Printf("before: SHOWING=%v cur=%#x\n", showing, cur)
	captureCursor("before-setarrow", outDir)

	arrow, _, _ := procLoadCursor.Call(0, idcArrow)
	fmt.Printf("LoadCursor(IDC_ARROW)=%#x\n", arrow)
	set, _, _ := procSetCursor.Call(arrow)
	fmt.Printf("SetCursor -> previous=%#x\n", set)
	time.Sleep(300 * time.Millisecond)
	showing, cur = cursorShowing()
	fmt.Printf("after: SHOWING=%v cur=%#x\n", showing, cur)
	captureCursor("after-setarrow", outDir)
}
