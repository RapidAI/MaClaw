//go:build !linux

package desktopd

import "os"

// redroidGPUOpenFile is the non-Linux probe open. Host GPU detection
// never runs here, so there is no render node to follow.
func redroidGPUOpenFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR, 0)
}
