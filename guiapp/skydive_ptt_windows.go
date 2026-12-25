//go:build windows

package guiapp

import "syscall"

var (
	skydivePTTUser32          = syscall.NewLazyDLL("user32.dll")
	procSkydiveGetAsyncKeyState = skydivePTTUser32.NewProc("GetAsyncKeyState")
)

// VK_RMENU is the right Alt key — ergonomic for Push-to-Talk and never types
// a character into Word, Calculator, or editors.
const skydiveVKRightAlt = 0xA5

func skydivePTTKeyDownOS() bool {
	r, _, _ := procSkydiveGetAsyncKeyState.Call(uintptr(skydiveVKRightAlt))
	return (uint16(r) & 0x8000) != 0
}
