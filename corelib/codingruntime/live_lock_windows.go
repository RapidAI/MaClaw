//go:build windows

package codingruntime

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLockFileExclusive takes a non-blocking exclusive lock on the first byte.
// The lock belongs to the open handle and is released by the OS when the
// process exits, so a crashed owner never keeps a live marker alive.
func tryLockFileExclusive(f *os.File) (bool, error) {
	ol := new(windows.Overlapped)
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return false, nil
	}
	return false, err
}

// tryLockFileShared probes a lock without excluding other probes. A live
// holder takes the region exclusively, so the shared lock is refused while
// the holder exists; concurrent probes do not see each other as holders.
func tryLockFileShared(f *os.File) (bool, error) {
	ol := new(windows.Overlapped)
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return false, nil
	}
	return false, err
}

func unlockFileExclusive(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}
