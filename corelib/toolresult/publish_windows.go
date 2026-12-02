//go:build windows

package toolresult

import (
	"errors"

	"golang.org/x/sys/windows"
)

// publishExclusive moves tmpPath onto path only when path is absent.
// MoveFile does not replace. os.Rename does: Go implements it with
// MOVEFILE_REPLACE_EXISTING.
func publishExclusive(tmpPath, path string) error {
	from, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}

func exclusiveCollision(err error) bool {
	return errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS)
}
