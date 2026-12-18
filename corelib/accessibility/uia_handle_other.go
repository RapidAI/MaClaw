//go:build !windows

package accessibility

// EnumByHandle is the Windows UI Automation tree of one window.
func EnumByHandle(id uint64, depth int) ([]Element, error) {
	return nil, ErrUnsupportedPlatform
}

// PasswordAt reports whether a screen point is a password control.
func PasswordAt(x, y int) (bool, error) {
	return false, ErrUnsupportedPlatform
}

// FocusedControl reads the focused control.
func FocusedControl() (password bool, text, role string, err error) {
	return false, "", "", ErrUnsupportedPlatform
}
