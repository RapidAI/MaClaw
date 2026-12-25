//go:build !windows

package guiapp

// The work card window is created through wails3 on every platform, but the
// no-activate/no-taskbar polish and the synchronous capture-seam hide/show
// are Win32 calls. Non-Windows keeps the default no-op seams: the card shows
// with the ordinary wails Show and is never hidden around captures.

func init() {
	skydivePolishWorkCard = func(uintptr) {}
}

// skydiveWorkCardHWND is the Win32 helper that reads the card window's HWND
// (skydive_work_window_windows.go). The shared test calls it on every
// platform, so the stub reports 0 — "no card window" — off Windows.
func skydiveWorkCardHWND() uintptr { return 0 }

func skydiveWorkNativeScreenRect() (x, y, w, h int, ok bool) { return 0, 0, 0, 0, false }

func skydiveWorkMoveNative(hwnd uintptr, dx, dy int) bool { return false }

func skydiveWorkHideNative(hwnd uintptr) {}
