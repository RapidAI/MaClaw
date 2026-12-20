//go:build windows

package guiapp

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var skydiveScopeUser32 = windows.NewLazySystemDLL("user32.dll")

var (
	procSkydiveWindowFromPoint   = skydiveScopeUser32.NewProc("WindowFromPoint")
	procSkydiveGetAncestor        = skydiveScopeUser32.NewProc("GetAncestor")
	procSkydiveGetForegroundWindow = skydiveScopeUser32.NewProc("GetForegroundWindow")
)

type skydiveScopePoint struct {
	X int32
	Y int32
}

// skydiveWindowAtPoint reports the top-level (GA_ROOT) window under a
// screen point. ok=false means the hit test could not be performed; an
// unknown answer never blocks an action by itself.
func skydiveWindowAtPoint(x, y int) (uintptr, bool) {
	hwnd, _, _ := procSkydiveWindowFromPoint.Call(uintptr(unsafe.Pointer(&skydiveScopePoint{X: int32(x), Y: int32(y)})))
	if hwnd == 0 {
		return 0, false
	}
	root, _, _ := procSkydiveGetAncestor.Call(hwnd, 2) // GA_ROOT
	if root == 0 {
		return 0, false
	}
	return root, true
}

// skydiveForegroundWindowRoot returns the top-level window of the current
// foreground window, or 0 when it cannot be read.
func skydiveForegroundWindowRoot() uintptr {
	hwnd, _, _ := procSkydiveGetForegroundWindow.Call()
	if hwnd == 0 {
		return 0
	}
	root, _, _ := procSkydiveGetAncestor.Call(hwnd, 2) // GA_ROOT
	if root == 0 {
		return hwnd
	}
	return root
}
