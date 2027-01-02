//go:build !windows

package rdpd

func attachCurrentThreadToInputDesktop() uintptr { return 0 }
func closeDesktopHandle(uintptr)                 {}
