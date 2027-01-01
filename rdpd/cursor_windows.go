//go:build windows

package rdpd

import (
	"unsafe"
)

var procWinGetCursorInfo = winUser32.NewProc("GetCursorInfo")

const winCursorShowing = 0x00000001

type winPoint struct {
	X int32
	Y int32
}

type winCursorInfo struct {
	CbSize      uint32
	Flags       uint32
	HCursor     uintptr
	PtScreenPos winPoint
}

// CurrentCursorPosition returns the current screen cursor position and visibility.
func CurrentCursorPosition() (x, y int, visible bool) {
	var ci winCursorInfo
	ci.CbSize = uint32(unsafe.Sizeof(ci))
	ok, _, _ := procWinGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci)))
	if ok == 0 {
		return 0, 0, false
	}
	return int(ci.PtScreenPos.X), int(ci.PtScreenPos.Y), (ci.Flags & winCursorShowing) != 0
}

// CurrentCursorNormalized returns the cursor position normalized to [0..1]
// against (srcW, srcH), along with whether the cursor is currently visible.
func CurrentCursorNormalized(srcW, srcH int) (nx, ny float64, visible bool) {
	x, y, vis := CurrentCursorPosition()
	if !vis || srcW <= 1 || srcH <= 1 {
		return 0, 0, false
	}
	nx = float64(x) / float64(srcW-1)
	ny = float64(y) / float64(srcH-1)
	if nx < 0 {
		nx = 0
	} else if nx > 1 {
		nx = 1
	}
	if ny < 0 {
		ny = 0
	} else if ny > 1 {
		ny = 1
	}
	return nx, ny, true
}
