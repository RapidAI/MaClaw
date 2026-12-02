//go:build linux

package toolresult

import (
	"errors"

	"golang.org/x/sys/unix"
)

// publishExclusive moves a finished temp onto path only when path is absent.
// rename(2) replaces. Creating path first and writing into it would also
// publish a short file: readers and a later copy treat any .txt/.enc name
// as a finished spill and will not replace it.
func publishExclusive(tmpPath, path string) error {
	return unix.Renameat2(unix.AT_FDCWD, tmpPath, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE)
}

func exclusiveCollision(err error) bool {
	return errors.Is(err, unix.EEXIST)
}
