//go:build windows

package accessibility

import "fmt"

// EnumByHandle reads the accessibility tree of one top-level window.
// The window id is sent as a hex string, not a 32-bit number.
func EnumByHandle(id uint64, depth int) ([]Element, error) {
	if id == 0 {
		return nil, fmt.Errorf("window id required")
	}
	if depth < 1 {
		depth = 1
	}
	if depth > 8 {
		depth = 8
	}
	return globalUIASidecar.enumHandle(WindowHandleHex(id), depth)
}

// PasswordAt reports whether the control at a screen point hides its value.
func PasswordAt(x, y int) (bool, error) {
	return globalUIASidecar.passwordAt(x, y)
}

// FocusedControl reads the focused control. A password control returns
// password=true and an empty text.
func FocusedControl() (password bool, text, role string, err error) {
	return globalUIASidecar.focusInfo()
}
