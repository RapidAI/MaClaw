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
	skydiveTakeoverVKFirst  = 8
	skydiveTakeoverVKLast   = 222
	skydiveAsyncKeyDownMask = 0x8000
)

// skydiveAsyncKeyStateCall wraps GetAsyncKeyState so unit tests can verify
// the bitmask decoding without synthesizing OS input.
var skydiveAsyncKeyStateCall = func(vk int) uintptr {
	r, _, _ := procSkydiveTakeoverAsyncKey.Call(uintptr(vk))
	return r
}

// skydiveAsyncKeyStateDown reports whether a GetAsyncKeyState return value
// indicates the key is physically held down right now.
//
// Win32 GetAsyncKeyState returns a 16-bit SHORT:
//   - 0x8000 (most significant bit): key is currently down.
//   - 0x0001 (least significant bit): key was pressed after the previous
//     call to GetAsyncKeyState (a sticky edge bit).
//
// Only 0x8000 counts as a held key. Reading 0x0001 turns any prior tap or
// click (including clicking the Skydive arm button itself) into a false
// human_takeover on the next action.
func skydiveAsyncKeyStateDown(r uintptr) bool {
	return r&skydiveAsyncKeyDownMask != 0
}

// skydiveRawHeldKeyCodes reports the virtual key codes that are held down
// right now.
var skydiveRawHeldKeyCodes = func() ([]int, bool) {
	codes := make([]int, 0, 4)
	for vk := skydiveTakeoverVKFirst; vk <= skydiveTakeoverVKLast; vk++ {
		if vk >= 0xC3 && vk <= 0xDA {
			continue
		}
		if !skydiveAsyncKeyStateDown(skydiveAsyncKeyStateCall(vk)) {
			continue
		}
		codes = append(codes, vk)
	}
	return codes, true
}

// skydiveRawMouseButton reports whether a mouse button is held down. The
// mouse buttons live below the scanned range, so they are read separately.
var skydiveRawMouseButton = func() (bool, bool) {
	for _, vk := range []int{skydiveVKLBUTTON, skydiveVKRBUTTON, skydiveVKMBUTTON} {
		if skydiveKeyIsInjected(vk) {
			continue
		}
		if skydiveAsyncKeyStateDown(skydiveAsyncKeyStateCall(vk)) {
			return true, true
		}
	}
	return false, true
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
