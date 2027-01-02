//go:build !windows

package desktopd

import (
	"os"
	"syscall"
)

func volumeRootOwner(mountpoint string) (uid, gid int, ok bool) {
	info, err := os.Stat(mountpoint)
	if err != nil {
		return 0, 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

func chownPathTo(p string, uid, gid int) error {
	if os.Geteuid() == uid && os.Getegid() == gid {
		return nil
	}
	return os.Chown(p, uid, gid)
}
