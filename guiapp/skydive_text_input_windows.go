//go:build windows

package guiapp

import "golang.org/x/sys/windows"

var skydiveTextInputUser32 = windows.NewLazySystemDLL("user32.dll")

var procSkydiveSetForegroundWindow = skydiveTextInputUser32.NewProc("SetForegroundWindow")

// skydiveRestoreForegroundWindow hands keyboard focus back to the
// window that was foreground before the input window opened.
func skydiveRestoreForegroundWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procSkydiveSetForegroundWindow.Call(hwnd)
}
