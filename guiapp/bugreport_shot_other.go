//go:build !windows && !linux && !(darwin && cgo)

package guiapp

import "fmt"

func captureBugReportWindowPNG() ([]byte, error) {
	return nil, fmt.Errorf("main window screenshot is not supported on this platform")
}
