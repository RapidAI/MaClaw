//go:build windows

package guiapp

import (
	"syscall"
	"unsafe"
)

var (
	skydiveTakeoverUser32        = syscall.NewLazyDLL("user32.dll")
	procSkydiveTakeoverAsyncKey  = skydiveTakeoverUser32.NewProc("GetAsyncKeyState")
	procSkydiveTakeoverCursorPos = skydiveTakeoverUser32.NewProc("GetCursorPos")
)

// The virtual key codes the probe scans. Upstream AnyDive scans 8..222 and
// skips 0xC3-0xDA (the IME and dead-key range); the same range is used here.
const (
	skydiveTakeoverVKFirst = 8
	skydiveTakeoverVKLast  = 222
)

// skydiveRawHeldKeyCodes reports the virtual key codes that are held down
// right now.
//
// Only the low bit of GetAsyncKeyState counts (0x01 = currently down). The
// high bit (0x02 = "was pressed since the last call") is an edge, not a
// held key: reading it would turn every quick tap between two polls into a
// takeover, and the takeover disposition is not a cheap mistake.
var skydiveRawHeldKeyCodes = func() ([]int, bool) {
	codes := make([]int, 0, 4)
	for vk := skydiveTakeoverVKFirst; vk <= skydiveTakeoverVKLast; vk++ {
		if vk >= 0xC3 && vk <= 0xDA {
			continue
		}
		r, _, _ := procSkydiveTakeoverAsyncKey.Call(uintptr(vk))
		if r&0x0001 == 0 {
			continue
		}
		codes = append(codes, vk)
	}
	return codes, true
}

// skydiveRawMouseButton reports whether a mouse button is held down. The
// mouse buttons live below the scanned range, so they are read separately.
var skydiveRawMouseButton = func() (bool, bool) {
	held := false
	for _, vk := range []int{skydiveVKLBUTTON, skydiveVKRBUTTON, skydiveVKMBUTTON} {
		r, _, _ := procSkydiveTakeoverAsyncKey.Call(uintptr(vk))
		if r&0x0001 != 0 {
			held = true
		}
	}
	return held, true
}

// skydiveRawPointer reports the pointer position in screen pixels.
var skydiveRawPointer = func() (int, int, bool) {
	var pt struct {
		X, Y int32
	}
	r, _, _ := procSkydiveTakeoverCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return 0, 0, false
	}
	return int(pt.X), int(pt.Y), true
}
