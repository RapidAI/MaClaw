//go:build windows

package guiapp

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

// The shortcut written by ensureToastAppIdentityAt must carry the AUMID
// property — that property is what turns the toast attribution from the exe
// file name into the product name. Runs the real COM path against a temp
// directory; no process is spawned. On machines where hardening/sandbox
// products neuter shell-link APIs for spawned processes the helper refuses to
// write (and reports false) instead of clobbering a shortcut it cannot read,
// so the test skips there and verifies fully on normal machines.
// Windows 10 RDP sessions hand back half-initialized ShellLink objects whose
// vtable method slots hold values like 0x1. comIface.call must reject such
// slots with a failure HRESULT instead of calling through them — an AV on the
// tray goroutine takes the whole process down (0xc0000005 at PC=0x1).
func TestToastIdentityWorkerFlagDispatch(t *testing.T) {
	if !isToastIdentityWorkerCommand([]string{"exe", "--toast-identity-worker", "a", "b", "c"}) {
		t.Fatal("flag not recognized")
	}
	if isToastIdentityWorkerCommand([]string{"exe"}) || isToastIdentityWorkerCommand([]string{"exe", "open-file"}) {
		t.Fatal("false positive on other argv")
	}
	if code := runToastIdentityWorker([]string{"exePath", "appID", "Name"}); code != 0 {
		t.Fatalf("worker exit code %d", code)
	}
	if code := runToastIdentityWorker([]string{"exePath"}); code != 2 {
		t.Fatalf("short argv exit code %d", code)
	}
}

func TestComIfaceCallRejectsGarbageVtableSlots(t *testing.T) {
	mem := make([]uintptr, 64)
	objPtr := uintptr(unsafe.Pointer(&mem[0]))
	mem[0] = objPtr + 8*32 // vtable region inside the same allocation

	vtbl := mem[32:]
	vtbl[shellLinkSetPath] = 0x1
	vtbl[comReleaseSlot] = 0x2

	c := comIface{ptr: unsafe.Pointer(objPtr)}
	if hr := c.call(shellLinkSetPath); int32(hr) >= 0 {
		t.Fatalf("garbage method slot returned hr=%#x", hr)
	}
	if hr := c.call(comReleaseSlot); int32(hr) >= 0 {
		t.Fatalf("garbage release slot returned hr=%#x", hr)
	}

	// A wholly bogus interface pointer (dereferencing it would AV) is
	// rejected before any read, and release on both objects stays silent.
	bad := comIface{ptr: unsafe.Pointer(uintptr(0x1))}
	if hr := bad.call(shellLinkSetPath); int32(hr) >= 0 {
		t.Fatalf("bogus iface pointer returned hr=%#x", hr)
	}
	bad.release()
	c.release()
}

func TestEnsureToastAppIdentityWritesShortcutWithAUMID(t *testing.T) {
	dir := t.TempDir()
	lnkPath := filepath.Join(dir, "MaClaw.lnk")
	exePath, err := os.Executable() // SetPath validates the file exists
	if err != nil {
		t.Fatalf("executable path: %v", err)
	}
	const appID = "maclaw.Desktop"

	if !ensureToastAppIdentityAt([]string{lnkPath}, exePath, appID) {
		if _, statErr := os.Stat(lnkPath); statErr == nil {
			t.Fatalf("reported failure but touched the file")
		}
		t.Skipf("shell-link APIs unavailable in this environment; nothing was written")
	}
	target, gotAppID := readToastShortcutIdentity(lnkPath)
	if gotAppID != appID {
		t.Fatalf("app id = %q, want %q", gotAppID, appID)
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
	if !ensureToastAppIdentityAt([]string{lnkPath}, exePath, appID) {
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
	// must be refreshed in place. The replacement target is a real file:
	// SetPath may reject paths that do not exist.
	nextExe := filepath.Join(dir, "next.exe")
	if err := os.WriteFile(nextExe, []byte{0x4D, 0x5A}, 0o644); err != nil { // "MZ"
		t.Fatalf("seed next exe: %v", err)
	}
	if !ensureToastAppIdentityAt([]string{lnkPath}, nextExe, appID) {
		t.Fatalf("refresh run failed")
	}
	target, _ = readToastShortcutIdentity(lnkPath)
	if target != nextExe {
		t.Fatalf("target after refresh = %q, want %q", target, nextExe)
	}
}

// A shortcut whose content cannot be read back must be left untouched, not
// overwritten with what the shell failed to return.
func TestEnsureToastAppIdentityLeavesUnreadableShortcutAlone(t *testing.T) {
	dir := t.TempDir()
	lnkPath := filepath.Join(dir, "MaClaw.lnk")
	// A substantial non-shortcut file: the shell cannot parse it, so Load
	// either fails or yields an empty target — both must lead to a skip.
	junk := make([]byte, 1024)
	for i := range junk {
		junk[i] = byte('A' + i%26)
	}
	if err := os.WriteFile(lnkPath, junk, 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("executable path: %v", err)
	}
	ensureToastAppIdentityAt([]string{lnkPath}, exePath, "maclaw.Desktop")
	got, err := os.ReadFile(lnkPath)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != string(junk) {
		t.Fatalf("unreadable shortcut was overwritten")
	}
}
