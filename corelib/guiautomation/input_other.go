//go:build !windows && !darwin && !linux

package guiautomation

import "fmt"

// NewInputSimulator returns a no-op simulator on unsupported platforms.
func NewInputSimulator() InputSimulator {
	return &noopInputSimulator{}
}

func cursorPosition() (int, int, error) {
	return 0, 0, fmt.Errorf("%w", ErrUnsupportedPlatform)
}
