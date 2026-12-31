// Package install provides shared, idempotent installation, path resolution,
// and service unit generation helpers for maclaw-rdpd across Windows, macOS,
// and Linux (both AppImage desktop installs and cloud desktop containers).
package install

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Plan describes where maclaw-rdpd and its IPC endpoint live for a given OS.
type Plan struct {
	OS              string
	BinaryPath      string
	IPCAddress      string // Unix socket (0600) or Windows named pipe with user SID DACL
	ServiceUnitPath string // systemd user unit, LaunchAgent plist, or empty on Windows default user mode
	DisplayBackend  string // "x11" | "wayland" | "dxgi" | "screencapturekit"
	NeedsMainAppFix bool   // true for Linux AppImage (no postinstall hook)
}

// DefaultPlan computes the platform-specific installation layout.
func DefaultPlan(goos, homeDir, userSID, desktopEnv string, isContainer bool) Plan {
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "windows":
		sid := strings.TrimSpace(userSID)
		if sid == "" {
			sid = "current-user"
		}
		return Plan{
			OS:              "windows",
			BinaryPath:      filepath.Join(homeDir, "AppData", "Local", "Programs", "MaClaw", "maclaw-rdpd.exe"),
			IPCAddress:      `\\.\pipe\maclaw-rdpd-` + sid,
			DisplayBackend:  "dxgi",
			NeedsMainAppFix: false,
		}
	case "darwin":
		return Plan{
			OS:              "darwin",
			BinaryPath:      "/Applications/MaClaw.app/Contents/Helpers/maclaw-rdpd",
			IPCAddress:      filepath.Join(homeDir, ".maclaw", "run", "rdpd.sock"),
			ServiceUnitPath: filepath.Join(homeDir, "Library", "LaunchAgents", "com.maclaw.rdpd.plist"),
			DisplayBackend:  "screencapturekit",
			NeedsMainAppFix: false,
		}
	default:
		if isContainer {
			return Plan{
				OS:              "linux",
				BinaryPath:      "/maclaw-rdpd", // Root path: avoids shadowing by legacy /usr package volumes
				IPCAddress:      ":19100",
				DisplayBackend:  "x11",
				NeedsMainAppFix: false,
			}
		}
		backend := "x11"
		if strings.EqualFold(strings.TrimSpace(desktopEnv), "wayland") {
			backend = "wayland"
		}
		return Plan{
			OS:              "linux",
			BinaryPath:      filepath.Join(homeDir, ".local", "lib", "maclaw", "maclaw-rdpd"),
			IPCAddress:      filepath.Join(homeDir, ".maclaw", "run", "rdpd.sock"),
			ServiceUnitPath: filepath.Join(homeDir, ".config", "systemd", "user", "maclaw-rdpd.service"),
			DisplayBackend:  backend,
			NeedsMainAppFix: true,
		}
	}
}

// RenderSystemdUserUnit returns the systemd --user unit content for Linux AppImage.
func RenderSystemdUserUnit(binaryPath, ipcSocket string) string {
	return fmt.Sprintf(`[Unit]
Description=MaClaw Remote Desktop Service (maclaw-rdpd)
After=graphical-session.target
PartOf=graphical-session.target

[Service]
Type=simple
ExecStart=%s --listen-unix %s
Restart=on-failure
RestartSec=2s

[Install]
WantedBy=graphical-session.target
`, binaryPath, ipcSocket)
}

// RenderLaunchAgentPlist returns the macOS LaunchAgent plist (must never be LaunchDaemon).
func RenderLaunchAgentPlist(binaryPath, ipcSocket string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.maclaw.rdpd</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>--listen-unix</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
`, binaryPath, ipcSocket)
}

// InstallBinaryAtomic copies srcPath into dstPath via a temp file + atomic rename
// when the destination is missing or has a different SHA-256 digest.
func InstallBinaryAtomic(srcPath, dstPath string) (changed bool, err error) {
	srcHash, err := fileSHA256(srcPath)
	if err != nil {
		return false, err
	}
	if dstHash, derr := fileSHA256(dstPath); derr == nil && dstHash == srcHash {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return false, err
	}
	tmp := dstPath + ".tmp"
	in, err := os.Open(srcPath)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return false, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
