package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestHostDesktopSessionCapabilitiesGateTidyTrajectoryBashAndScreenScan(t *testing.T) {
	runID := "run-host-caps-test"
	scope := agentruntime.Scope{TenantID: "t1", UserID: "u1::desk::bot_host", RunID: runID}
	wake := &desktopRoundWake{
		have: true,
		endpoint: desktopEndpoint{
			Display:  ":gui",
			HostKind: "gui",
		},
	}
	desktopRoundWakes.Store(runID, wake)
	t.Cleanup(func() { desktopRoundWakes.Delete(runID) })

	caps := desktopRunSessionCapabilities(scope)
	if caps.SupportsBash || caps.SupportsContainerFile || caps.SupportsTrajectory || caps.SupportsTidy {
		t.Fatalf("expected all container capabilities disabled for host desktop, got %+v", caps)
	}

	// 1. Tidy must not invoke desktopTidyBash on host desktop.
	origTidyBash := desktopTidyBash
	tidyCalled := 0
	desktopTidyBash = func(ctx context.Context, s agentruntime.Scope, cmd string) (string, error) {
		tidyCalled++
		return "", nil
	}
	t.Cleanup(func() { desktopTidyBash = origTidyBash })
	ctx := context.WithValue(context.Background(), desktopPhaseKey{}, "execute")
	desktopTidyOnce(ctx, scope, "app_open")
	if tidyCalled != 0 {
		t.Fatalf("desktopTidyOnce called bash %d times on host desktop, want 0", tidyCalled)
	}

	// 2. Container bash must be refused locally with actionable host guidance, without calling remote bash.
	origRemoteBash := desktopRemoteBash
	remoteBashCalled := 0
	desktopRemoteBash = func(ctx context.Context, tenant, user, cmd string) (string, error) {
		remoteBashCalled++
		return "ok", nil
	}
	t.Cleanup(func() { desktopRemoteBash = origRemoteBash })
	if _, err := desktopContainerBash(context.Background(), scope, "echo hi"); err == nil || !strings.Contains(err.Error(), "does not support container bash") {
		t.Fatalf("expected local host bash refusal, got err=%v", err)
	}
	if remoteBashCalled != 0 {
		t.Fatalf("desktopContainerBash hit remote bash %d times on host desktop, want 0", remoteBashCalled)
	}

	// 2b. Container file actions must also be refused locally on host desktop.
	origRemoteFile := desktopRemoteFile
	remoteFileCalled := 0
	desktopRemoteFile = func(ctx context.Context, tenant, user, action, path, content, oldString, newString string) (string, error) {
		remoteFileCalled++
		return "ok", nil
	}
	t.Cleanup(func() { desktopRemoteFile = origRemoteFile })
	if _, err := desktopContainerFile(context.Background(), scope, "file_read", map[string]any{"path": "/home/desktop/a.txt"}); err == nil || !strings.Contains(err.Error(), "does not support container file") {
		t.Fatalf("expected local host file refusal, got err=%v", err)
	}
	if remoteFileCalled != 0 {
		t.Fatalf("desktopContainerFile hit remote file %d times on host desktop, want 0", remoteFileCalled)
	}

	// 3. Background screen-scan must yield while a foreground screenshot is in flight,
	// and background shot context must be distinguishable from foreground shots.
	if isDesktopBackgroundShot(context.Background()) || !isDesktopBackgroundShot(withDesktopBackgroundShot(context.Background())) {
		t.Fatal("background shot context marker failed")
	}
	done := desktopForegroundShotBegin(scope.TenantID, scope.UserID)
	if ch, started := desktopStartScreenScan(scope, "k-host-fg"); started || ch != nil {
		t.Fatalf("expected screen-scan to yield during foreground screenshot, got started=%v ch=%v", started, ch)
	}
	done()

	// 4. Backward compatibility: Linux container defaults keep all capabilities enabled.
	linuxCaps := desktop.SessionCapabilitiesForDesktop("", "", ":20")
	if !linuxCaps.SupportsBash || !linuxCaps.SupportsContainerFile || !linuxCaps.SupportsTrajectory || !linuxCaps.SupportsTidy {
		t.Fatalf("expected Linux defaults enabled, got %+v", linuxCaps)
	}
}
