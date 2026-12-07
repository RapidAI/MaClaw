package desktopd

import "testing"

func TestBinderFSMountedReadsTheMountTable(t *testing.T) {
	mounts := "sysfs /sys sysfs rw 0 0\nnone /dev/binderfs binder rw,relatime 0 0\n"
	if !binderFSMounted(mounts, "/dev/binderfs") {
		t.Fatal("the binderfs mount was not found")
	}
	if binderFSMounted(mounts, "/dev/other") {
		t.Fatal("a binderfs was reported at a path it is not mounted on")
	}
	if binderFSMounted("none /dev/binderfs tmpfs rw 0 0\n", "/dev/binderfs") {
		t.Fatal("another filesystem was read as a binderfs")
	}
}
