//go:build !windows

package guiapp

// Non-Windows builds have no hit-test platform: the scope check reports
// "unknown" and never blocks an action.
func skydiveWindowAtPoint(x, y int) (uintptr, bool) {
	return 0, false
}

func skydiveForegroundWindowRoot() uintptr {
	return 0
}

// No foreground rect on non-Windows builds: "follow" placement falls
// back to centering over the main window.
func skydiveForegroundWindowRect() (x, y, w, h int, ok bool) {
	return 0, 0, 0, 0, false
}

func skydiveWindowState(hwnd uintptr) (r skydiveRect, visible bool, minimized bool, ok bool) {
	return skydiveRect{}, false, false, false
}
