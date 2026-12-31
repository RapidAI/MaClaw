package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultPlanContracts(t *testing.T) {
	container := DefaultPlan("linux", "/root", "", "x11", true)
	if container.BinaryPath != "/usr/bin/maclaw-rdpd" {
		t.Fatalf("container binary must be /usr/bin/maclaw-rdpd, got %s", container.BinaryPath)
	}
	if strings.HasPrefix(container.BinaryPath, "/opt") || strings.HasPrefix(container.BinaryPath, "/usr/local") {
		t.Fatalf("container binary violates Dockerfile.v2 volume contract: %s", container.BinaryPath)
	}

	appimage := DefaultPlan("linux", "/home/alice", "", "wayland", false)
	if !appimage.NeedsMainAppFix || appimage.DisplayBackend != "wayland" {
		t.Fatalf("unexpected Linux AppImage plan: %+v", appimage)
	}

	mac := DefaultPlan("darwin", "/Users/alice", "", "", false)
	if !strings.Contains(mac.BinaryPath, ".app/Contents/Helpers/maclaw-rdpd") {
		t.Fatalf("macOS helper must live inside .app bundle for TCC persistence: %s", mac.BinaryPath)
	}
	if !strings.Contains(mac.ServiceUnitPath, "LaunchAgents") {
		t.Fatalf("macOS must use LaunchAgent, got %s", mac.ServiceUnitPath)
	}

	win := DefaultPlan("windows", `C:\Users\alice`, "S-1-5-21-1001", "", false)
	if !strings.Contains(win.IPCAddress, `\\.\pipe\maclaw-rdpd-S-1-5-21-1001`) {
		t.Fatalf("unexpected Windows IPC pipe: %s", win.IPCAddress)
	}
}

func TestInstallBinaryAtomicIdempotent(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "bin", "maclaw-rdpd")
	if err := os.WriteFile(src, []byte("v1-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err := InstallBinaryAtomic(src, dst)
	if err != nil || !changed {
		t.Fatalf("expected initial install changed=true, got changed=%v err=%v", changed, err)
	}
	changed, err = InstallBinaryAtomic(src, dst)
	if err != nil || changed {
		t.Fatalf("expected second install changed=false, got changed=%v err=%v", changed, err)
	}
	if err := os.WriteFile(src, []byte("v2-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed, err = InstallBinaryAtomic(src, dst)
	if err != nil || !changed {
		t.Fatalf("expected upgrade install changed=true, got changed=%v err=%v", changed, err)
	}
}

func TestRenderUnits(t *testing.T) {
	unit := RenderSystemdUserUnit("/home/a/.local/lib/maclaw/maclaw-rdpd", "/home/a/.maclaw/run/rdpd.sock")
	if !strings.Contains(unit, "After=graphical-session.target") {
		t.Fatalf("missing graphical-session.target ordering:\n%s", unit)
	}
	plist := RenderLaunchAgentPlist("/Applications/MaClaw.app/Contents/Helpers/maclaw-rdpd", "/Users/a/.maclaw/run/rdpd.sock")
	if !strings.Contains(plist, "<string>Interactive</string>") {
		t.Fatalf("missing Interactive ProcessType:\n%s", plist)
	}
}
