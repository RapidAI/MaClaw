//go:build windows

package guiapp

var procAllowSetForegroundWindow = recoverUser32.NewProc("AllowSetForegroundWindow")

func allowCompanionForeground() {
	// ASFW_ANY. The button click is in the foreground process.
	procAllowSetForegroundWindow.Call(^uintptr(0))
}
