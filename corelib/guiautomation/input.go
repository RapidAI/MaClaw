package guiautomation

import (
	"errors"
	"fmt"
)

// InputSimulator provides cross-platform input event simulation.
type InputSimulator interface {
	// Click performs a left mouse click at the given screen coordinates.
	Click(x, y int) error
	// RightClick performs a right mouse click at the given screen coordinates.
	RightClick(x, y int) error
	// DoubleClick performs a double left-click at the given screen coordinates.
	DoubleClick(x, y int) error
	// Type simulates typing the given text string character by character.
	Type(text string) error
	// KeyCombo simulates a keyboard shortcut, e.g. KeyCombo("ctrl", "c").
	KeyCombo(keys ...string) error
	// Scroll simulates mouse wheel scrolling at the given screen coordinates.
	Scroll(x, y, deltaX, deltaY int) error
	// DragDrop simulates a mouse drag from (fromX, fromY) to (toX, toY).
	DragDrop(fromX, fromY, toX, toY int) error
	// Move moves the cursor without clicking.
	Move(x, y int) error
	// DragPath presses at the first point, moves through the rest, releases at the last.
	DragPath(points [][2]int) error
}

// CursorPosition returns the cursor in screen pixels.
func CursorPosition() (int, int, error) {
	return cursorPosition()
}

// ErrUnsupportedPlatform is returned when no input backend exists so callers
// do not treat a missing simulator as a successful click or type.
var ErrUnsupportedPlatform = fmt.Errorf("input simulation not supported on this platform")

// ErrPasteChordUnavailable means this simulator cannot paste with an
// arbitrary chord. Callers fall back to their own clipboard path.
var ErrPasteChordUnavailable = errors.New("paste chord is not available on this simulator")

// ErrClipboardUnchanged means the clipboard holds a file or an image, so
// a text write was refused. A copied file often also carries its path as
// text; that text does not make the clipboard safe to replace.
var ErrClipboardUnchanged = errors.New("clipboard holds non-text data")

// PasteChord writes text, sends the chord, waits for the target to read
// the clipboard, then restores the previous text. A file or image
// clipboard is left as it was.
func PasteChord(sim InputSimulator, text string, keys ...string) error {
	return pasteChord(sim, text, keys...)
}

// ErrInputDenied is returned when the desktop refuses the input channel.
// SetCursorPos failing with no last error, and SendInput returning
// ERROR_ACCESS_DENIED, are privilege isolation: the call did not reach the
// foreground window. A bad coordinate is not this error.
var ErrInputDenied = fmt.Errorf("desktop input denied")

// ErrElevatedTarget is returned on Windows when a non-elevated process tries
// to inject mouse or keyboard input into an elevated (Administrator) window,
// where Windows UIPI would otherwise silently discard the event.
var ErrElevatedTarget = fmt.Errorf("target window requires administrator privileges")

// clampToVirtual keeps a click inside the virtual desktop.
// Origins may be negative when a monitor sits left of or above the primary.
func clampToVirtual(x, y, originX, originY, width, height int) (int, int) {
	if width <= 0 || height <= 0 {
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		return x, y
	}
	if x < originX {
		x = originX
	}
	if y < originY {
		y = originY
	}
	if x >= originX+width {
		x = originX + width - 1
	}
	if y >= originY+height {
		y = originY + height - 1
	}
	return x, y
}

// typeUsesClipboard reports whether text should be pasted instead of injected
// as Unicode keystrokes. Chinese IM, Office, and Electron apps often drop
// KEYEVENTF_UNICODE, while Ctrl+V still lands in the focused control.
func typeUsesClipboard(text string) bool {
	for _, r := range text {
		if r > 127 {
			return true
		}
	}
	return false
}

// noopInputSimulator is a no-op fallback for unsupported platforms.
type noopInputSimulator struct{}

func (n *noopInputSimulator) Click(x, y int) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) RightClick(x, y int) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) DoubleClick(x, y int) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) Type(text string) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) KeyCombo(keys ...string) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) Scroll(x, y, deltaX, deltaY int) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) DragDrop(fromX, fromY, toX, toY int) error {
	return ErrUnsupportedPlatform
}
func (n *noopInputSimulator) Move(x, y int) error            { return ErrUnsupportedPlatform }
func (n *noopInputSimulator) DragPath(points [][2]int) error { return ErrUnsupportedPlatform }
