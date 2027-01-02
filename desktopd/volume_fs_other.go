//go:build windows

package desktopd

func volumeRootOwner(mountpoint string) (uid, gid int, ok bool) {
	return 0, 0, false
}

func chownPathTo(p string, uid, gid int) error {
	return nil
}
