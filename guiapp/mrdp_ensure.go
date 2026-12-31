package guiapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/mrdp/install"
)

// localMRDPPlan builds the host installation plan for this desktop machine.
func localMRDPPlan() (install.Plan, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return install.Plan{}, err
	}
	desktopEnv := strings.TrimSpace(os.Getenv("XDG_SESSION_TYPE"))
	if desktopEnv == "" && os.Getenv("WAYLAND_DISPLAY") != "" {
		desktopEnv = "wayland"
	}
	return install.DefaultPlan(runtime.GOOS, home, os.Getenv("USER"), desktopEnv, false), nil
}

// bundledMRDPBinary returns the maclaw-rdpd path bundled alongside the current
// executable (or inside an AppImage's $APPDIR/usr/bin).
func bundledMRDPBinary() string {
	if appDir := strings.TrimSpace(os.Getenv("APPDIR")); appDir != "" {
		p := filepath.Join(appDir, "usr", "bin", "maclaw-rdpd")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	name := "maclaw-rdpd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

// CheckLocalMRDPService runs the non-blocking startup self-check for maclaw-rdpd.
// On Linux AppImage it extracts the bundled binary and writes the systemd --user
// unit file; on Windows/macOS it verifies the installer-managed binary exists.
func CheckLocalMRDPService() (install.EnsureResult, error) {
	plan, err := localMRDPPlan()
	if err != nil {
		return install.EnsureResult{}, err
	}
	return install.EnsureInstalled(plan, bundledMRDPBinary())
}
