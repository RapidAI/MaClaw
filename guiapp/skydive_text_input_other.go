//go:build !windows

package guiapp

// No foreground restore on non-Windows builds; the input window
// still hides and the target window regains focus on its own.
func skydiveRestoreForegroundWindow(hwnd uintptr) {}
