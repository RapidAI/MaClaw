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
