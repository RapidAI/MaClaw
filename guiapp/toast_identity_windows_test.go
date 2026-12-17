//go:build windows

package guiapp

import (
	"os"
	"path/filepath"
	"testing"
)

// The shortcut written by ensureToastAppIdentityAt must carry the AUMID
// property — that property is what turns the toast attribution from the exe
// file name into the product name. Runs the real COM path against a temp
// directory; no process is spawned.
func TestEnsureToastAppIdentityWritesShortcutWithAUMID(t *testing.T) {
	dir := t.TempDir()
	lnkPath := filepath.Join(dir, "MaClaw.lnk")
	exePath, err := os.Executable() // SetPath validates the file exists
	if err != nil {
		t.Fatalf("executable path: %v", err)
	}

	if !ensureToastAppIdentityAt([]string{lnkPath}, exePath, "maclaw.Desktop") {
		t.Fatalf("shortcut was not created")
	}
	if _, err := os.Stat(lnkPath); err != nil {
		t.Fatalf("shortcut missing after create: %v", err)
	}
	target, appID := readToastShortcutIdentity(lnkPath)
	if appID != "maclaw.Desktop" {
		t.Fatalf("app id = %q, want maclaw.Desktop", appID)
	}
	if target != exePath {
		t.Fatalf("target = %q, want %q", target, exePath)
	}

	// A second run over a correct shortcut must not rewrite the file: the
	// launch-time helper runs every start and must stay quiet.
	info, err := os.Stat(lnkPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !ensureToastAppIdentityAt([]string{lnkPath}, exePath, "maclaw.Desktop") {
		t.Fatalf("second run failed")
	}
	again, err := os.Stat(lnkPath)
	if err != nil {
		t.Fatalf("stat after second run: %v", err)
	}
	if !info.ModTime().Equal(again.ModTime()) {
		t.Fatalf("correct shortcut was rewritten on the second run")
	}

	// An AUMID pointing at another exe is stale (an upgrade moved the app) and
	// must be refreshed in place.
	if !ensureToastAppIdentityAt([]string{lnkPath}, exePath+"x", "maclaw.Desktop") {
		t.Fatalf("refresh run failed")
	}
	target, _ = readToastShortcutIdentity(lnkPath)
	if target != exePath+"x" {
		t.Fatalf("target after refresh = %q, want %q", target, exePath+"x")
	}
}
