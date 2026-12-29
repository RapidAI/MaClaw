//go:build !windows

package remote

import "fmt"

// NativeScreenshot is not available on non-Windows platforms.
// Falls back to the command-line approach.
func NativeScreenshot() (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// NativeScreenshotRect is not available on non-Windows platforms.
func NativeScreenshotRect(x, y, w, h int) (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// NativeScreenshotVirtual is not available on non-Windows platforms.
func NativeScreenshotVirtual() (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// NativeScreenshotRectNoLayered is not available on non-Windows platforms.
func NativeScreenshotRectNoLayered(x, y, w, h int) (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// NativeScreenshotVirtualNoLayered is not available on non-Windows platforms.
func NativeScreenshotVirtualNoLayered() (string, error) {
	return "", fmt.Errorf("native screenshot not supported on this platform")
}

// NativeScreenshotRGBA is not available on non-Windows platforms.
func NativeScreenshotRGBA(x, y, w, h int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("native pixel capture is not supported on this platform")
}
