//go:build !windows

package rdpd

// CurrentCursorPosition returns zeros and false on non-Windows hosts.
func CurrentCursorPosition() (x, y int, visible bool) { return 0, 0, false }

// CurrentCursorNormalized returns zeros and false on non-Windows hosts.
func CurrentCursorNormalized(srcW, srcH int) (nx, ny float64, visible bool) { return 0, 0, false }
