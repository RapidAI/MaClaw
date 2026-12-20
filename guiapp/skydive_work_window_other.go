//go:build !windows

package guiapp

// The work card window is created through wails3 on every platform, but the
// no-activate/no-taskbar polish and the synchronous capture-seam hide/show
// are Win32 calls. Non-Windows keeps the default no-op seams: the card shows
// with the ordinary wails Show and is never hidden around captures.

func init() {
	skydiveShowWorkCard = func() {}
	skydiveHideWorkCard = func() {}
	skydivePolishWorkCard = func(uintptr) {}
}
