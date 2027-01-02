//go:build !windows

package rdpd

// CursorShape describes a cached remote cursor PNG icon and hotspot.
type CursorShape struct {
	ID   uint32
	HotX uint16
	HotY uint16
	PNG  []byte
}

// CurrentCursorPosition returns zeros and false on non-Windows hosts.
func CurrentCursorPosition() (x, y int, visible bool) { return 0, 0, false }

// CurrentCursorNormalized returns zeros and false on non-Windows hosts.
func CurrentCursorNormalized(srcW, srcH int) (nx, ny float64, visible bool) { return 0, 0, false }

// CurrentCursorShape returns nil and false on non-Windows hosts.
func CurrentCursorShape() (*CursorShape, bool) { return nil, false }
