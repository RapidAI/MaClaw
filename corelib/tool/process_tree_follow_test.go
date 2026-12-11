package tool

import (
	"context"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func withSurvivingStop(t *testing.T, stop func(*exec.Cmd)) {
	t.Helper()
	prevStop := stopCommandTree
	prevWindow := commandReapWindow
	stopCommandTree = stop
	commandReapWindow = 20 * time.Millisecond
	t.Cleanup(func() {
		stopCommandTree = prevStop
		commandReapWindow = prevWindow
	})
}

func TestWaitCommandThroughKeepsACleanExitInsideTheReapWindow(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses the Windows sleep host")
	}
	withSurvivingStop(t, func(*exec.Cmd) {})
	commandReapWindow = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Milliseconds 200")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	err := WaitCommandThrough(ctx, context.Background(), cmd)
	if err != nil {
		t.Fatalf("exit 0 inside the reap window = %v, want the real exit", err)
	}
}

func TestWaitCommandThroughKeepsALiveProcessUntilItExits(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses the Windows sleep host")
	}
	withSurvivingStop(t, func(*exec.Cmd) {})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Milliseconds 350")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	err := WaitCommandThrough(ctx, context.Background(), cmd)
	if err != nil {
		t.Fatalf("live process wait = %v, want the real exit", err)
	}
}

func TestWaitCommandThroughStopFollowsTheCallerCancel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses the Windows sleep host")
	}
	calls := 0
	withSurvivingStop(t, func(cmd *exec.Cmd) {
		calls++
		if calls == 1 {
			return
		}
		TerminateCommandTree(cmd)
	})
	// The first stop is a no-op, so the reap window has to finish before the
	// follow wait starts. The caller's cancel lands after that, and the
	// second stop is a real kill that needs the same window to be observed.
	commandReapWindow = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	follow, stop := context.WithCancel(context.Background())
	defer stop()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(1500 * time.Millisecond)
		stop()
	}()
	err := WaitCommandThrough(ctx, follow, cmd)
	if err != context.Canceled {
		t.Fatalf("follow cancel = %v, want context.Canceled", err)
	}
}
