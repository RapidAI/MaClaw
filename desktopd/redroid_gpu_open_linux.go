//go:build linux

package desktopd

import (
	"os"
	"syscall"
)

// redroidGPUOpenFile opens a render node without following a symlink.
// O_NOFOLLOW closes the window between Lstat and open: a name that
// became a link in that gap must not be handed to redroid.
func redroidGPUOpenFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
}
