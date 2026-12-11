// reprotyping.go — reproduce the reported bug the way a user hits it.
//
// WebView2 152+ honours the Windows "hide pointer while typing" option and
// hides the pointer while a text field has focus. When the WebView is torn
// down or hidden while the pointer is hidden, Chromium never balances the
// Win32 cursor display count, and it stays negative: the pointer is then
// invisible over every window of that thread while the app keeps working
// (MicrosoftEdge/WebView2Feedback#5687).
//
// This walks the reported sequence — type into the reader's search box, then
// click the 全屏 button — and reports CURSOR_SHOWING after every step.
package main

import (
	"fmt"
	"time"
	"unsafe"
)

const (
	keyEventfUnicode = 0x0004
	keyEventfKeyUp    = 0x0002
)

type keyboardInput struct {
	Type    uint32
	_       [4]byte
	Vk      uint16
	Scan    uint16
	Flags   uint32
	Time    uint32
	Extra   uintptr
	_       [8]byte
}

// typeText sends unicode keystrokes (no Enter, so nothing is submitted).
func typeText(s string) {
	for _, r := range s {
		down := keyboardInput{Type: 1, Scan: uint16(r), Flags: keyEventfUnicode}
		up := keyboardInput{Type: 1, Scan: uint16(r), Flags: keyEventfUnicode | keyEventfKeyUp}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
		time.Sleep(30 * time.Millisecond)
		procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
		time.Sleep(60 * time.Millisecond)
	}
}

// runReproTyping types into the reader search box, then clicks 全屏.
func runReproTyping(hwnd uintptr, searchX, searchY, fsX, fsY int32) {
	fmt.Println("=== baseline ===")
	reportCursor("baseline")

	fmt.Println("=== click the search box and type ===")
	clickAt(searchX, searchY)
	reportCursor("after-click-search")
	typeText("ab")
	time.Sleep(300 * time.Millisecond)
	reportCursor("while-typing")
	reportCursor("while-typing-2")

	fmt.Println("=== click 全屏 ===")
	clickAt(fsX, fsY)
	time.Sleep(1500 * time.Millisecond)
	r := windowRect(hwnd)
	fmt.Printf("  window rect=[%d,%d-%d,%d]\n", r.Left, r.Top, r.Right, r.Bottom)
	reportCursor("after-fullscreen-click")
	injectMouseMove(1280, 400)
	time.Sleep(300 * time.Millisecond)
	reportCursor("fs-move-mid")
	injectMouseMove(1280, 20)
	time.Sleep(300 * time.Millisecond)
	reportCursor("fs-move-top")

	fmt.Println("=== click 恢复 ===")
	clickAt(fsX, fsY)
	time.Sleep(1500 * time.Millisecond)
	reportCursor("after-restore")
}
