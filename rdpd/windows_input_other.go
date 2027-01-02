//go:build !windows

package rdpd

func attachCurrentThreadToInputDesktop() (uintptr, uintptr) { return 0, 0 }
func detachCurrentThreadFromInputDesktop(uintptr, uintptr)  {}
