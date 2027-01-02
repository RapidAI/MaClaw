//go:build unix

package desktopd

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockMacOSRootfsFile(lock *os.File) error {
	return unix.Flock(int(lock.Fd()), unix.LOCK_EX)
}

func unlockMacOSRootfsFile(lock *os.File) error {
	return unix.Flock(int(lock.Fd()), unix.LOCK_UN)
}

func tryLockMacOSRootfsFile(lock *os.File) (bool, error) {
	err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if err == unix.EWOULDBLOCK || err == unix.EAGAIN {
		return false, nil
	}
	return false, err
}
