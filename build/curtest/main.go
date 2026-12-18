package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	procShowCursor   = user32.NewProc("ShowCursor")
	procGetCursorInf = user32.NewProc("GetCursorInfo")
)

type cursorInfo struct {
	Size   uint32
	Flags  uint32
	Cursor uintptr
	PosX   int32
	PosY   int32
}

func cursorShowing() (bool, uintptr) {
	var ci cursorInfo
	ci.Size = uint32(unsafe.Sizeof(ci))
	r, _, _ := procGetCursorInf.Call(uintptr(unsafe.Pointer(&ci)))
	if r == 0 {
		return false, 0
	}
	return ci.Flags&1 != 0, ci.Cursor
}

func main() {
	show, cur := cursorShowing()
	fmt.Printf("[A] thread A: showing=%v cursor=%#x\n", show, cur)
	for i := 1; i <= 3; i++ {
		c, _, _ := procShowCursor.Call(0)
		s, _ := cursorShowing()
		fmt.Printf("[A] after ShowCursor(FALSE) #%d: count=%d showing=%v\n", i, int32(c), s)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond)
		s, c := cursorShowing()
		fmt.Printf("[B] other thread sees: showing=%v cursor=%#x  (true => per-thread, false => global)\n", s, c)
		close(done)
	}()
	<-done
	for i := 1; i <= 4; i++ {
		c, _, _ := procShowCursor.Call(1)
		s, _ := cursorShowing()
		fmt.Printf("[A] after ShowCursor(TRUE) #%d: count=%d showing=%v\n", i, int32(c), s)
	}
}
