//go:build darwin || linux

package guiapp

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"testing"
)

// platformAcceptanceProgramOwnsWindow reports whether the started program
// owns a visible top-level window of its own. A console program has none.
func platformAcceptanceProgramOwnsWindow(ctx context.Context, pid int) bool {
	scan, err := acceptanceForeignScanWindows(ctx, pid)
	if err != nil || len(scan.Windows) == 0 {
		return false
	}
	return true
}

// acceptanceUnixLaunch starts the built program in its own process group.
// The acceptance kill ends that group. Tests never reach this function:
// the portable session uses the launch hook, and this body refuses a
// second time so a missed hook cannot open a window.
func acceptanceUnixLaunch(ctx context.Context, exe, dir string) (int, func(), error) {
	if testing.Testing() {
		return 0, nil, errors.New("refusing to launch a window under test")
	}
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	cmd := exec.Command(exe)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	pid := cmd.Process.Pid
	var once sync.Once
	kill := func() {
		once.Do(func() {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
	}
	return pid, kill, nil
}
