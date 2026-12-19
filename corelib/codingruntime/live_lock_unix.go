//go:build !windows

package codingruntime

import (
	"errors"
	"os"
	"syscall"
)

// tryLockFileExclusive takes a non-blocking exclusive flock. flock locks are
// tied to the open file description, so a second handle (another process or
// another store instance) conflicts; the kernel drops the lock when the owner
// exits.
func tryLockFileExclusive(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

// tryLockFileShared probes a lock without excluding other probes. A live
// holder takes the region exclusively, so the shared lock is refused while
// the holder exists; concurrent probes do not see each other as holders.
func tryLockFileShared(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

func unlockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
