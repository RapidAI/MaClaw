package tool

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// The legacy wait keeps its contract: a command whose budget ended first is
// reported as the deadline or the cancel, even when the process happened to
// exit cleanly inside the reap window. The follow wait is the one that
// reports the exit.
func TestWaitCommandWithContextKeepsTheBudgetVerdict(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses the Windows sleep host")
	}
	withSurvivingStop(t, func(*exec.Cmd) {})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Milliseconds 200")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	err := WaitCommandWithContext(ctx, cmd)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("legacy wait = %v, want the deadline", err)
	}
}
