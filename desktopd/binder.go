package desktopd

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// An Android container cannot boot without the binder driver. Every Android
// process that opens /dev/binder dies at once when that device is missing,
// the device never reports a completed boot, and no picture ever appears.
//
// Linux 5.0 and newer expose binder through binderfs instead of the old
// /dev/binder node. A redroid container then needs the host's binderfs
// instance bound into it: Android's own init mounts its binderfs over
// /dev/binderfs and creates the binder, hwbinder and vndbinder nodes there.
// A host without that bind leaves the container offline, which is what kept
// a phone desktop from ever showing a screen.

const (
	// binderFSPath is where the host keeps the binderfs instance the
	// Android containers bind.
	binderFSPath = "/dev/binderfs"
	// binderFSType is the filesystem type a binderfs mount carries.
	binderFSType = "binder"
)

// binderFSMounted reports whether the mount table has a binderfs at path.
// The source of a binderfs mount reads "none"; the type is what matters.
func binderFSMounted(mounts, path string) bool {
	for _, line := range strings.Split(mounts, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if fields[1] == path && fields[2] == binderFSType {
			return true
		}
	}
	return false
}

// binderFSMountsFile is the mount table desktopd reads. A test points
// it at a fixture.
var binderFSMountsFile = "/proc/self/mounts"

// hostBinderFS reports whether this host already has a binderfs at
// binderFSPath.
func hostBinderFS() bool {
	raw, err := os.ReadFile(binderFSMountsFile)
	if err != nil {
		return false
	}
	return binderFSMounted(string(raw), binderFSPath)
}

// ensureBinderFS mounts the host binderfs when it is missing and returns the
// path an Android container binds. It is idempotent: a host that already has
// one keeps it, and a host whose kernel has no binderfs is told so instead
// of getting a container that can never boot.
//
// Every container bind-mounts this one host instance. A second
// "mount -t binder" is a separate binderfs (kernel binderfs.txt: devices in
// a new instance are independent), but Docker cannot swap a container's
// bind without recreate. redroidRecreateReason does not include the binder
// path, and a recreate stops a running phone. Per-container binderfs stays
// deferred until a maintenance window can rebuild each container with its
// data volume kept. The cached-apps freezer disable is the live mitigation.
func (s *Service) ensureBinderFS(ctx context.Context) (string, error) {
	if hostBinderFS() {
		return binderFSPath, nil
	}
	// The mount point is created only where /dev exists: a host
	// without it has no binder either, and the mount reports that.
	if info, err := os.Stat("/dev"); err == nil && info.IsDir() {
		if err := os.MkdirAll(binderFSPath, 0o755); err != nil {
			return "", fmt.Errorf("binderfs: %w", err)
		}
	}
	// The mount command is the truth: it fails when the kernel has no
	// binderfs, and says so.
	if _, err := s.hostBinary(ctx, "mount", "-t", binderFSType, "none", binderFSPath); err != nil {
		return "", fmt.Errorf("binderfs: %w", err)
	}
	return binderFSPath, nil
}
