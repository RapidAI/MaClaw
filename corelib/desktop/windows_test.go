package desktop

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeDesktopTypeAcceptsWindows(t *testing.T) {
	got, err := NormalizeDesktopType(" Windows ")
	if err != nil || got != BotDesktopTypeWindows {
		t.Fatalf("normalize windows: %q %v", got, err)
	}
	if !BotDesktopTypeIsWindows(got) || BotDesktopTypeIsAndroid(got) {
		t.Fatal("windows kind classified wrong")
	}
	if BotDesktopTypeLabel(got) != "windows" || BotDesktopTypeName(got) != "Windows 电脑桌面" {
		t.Fatal("windows label")
	}
	linux, err := NormalizeDesktopType("")
	if err != nil || linux != "" || BotDesktopTypeIsWindows(linux) {
		t.Fatalf("empty kind changed: %q %v", linux, err)
	}
	if _, err := NormalizeDesktopType("win32"); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestWindowsRunArgsUsesWindowsIsolation(t *testing.T) {
	resolved, err := NormalizeWindowsSpec(WindowsSpec{
		TenantID:    "t",
		DesktopUser: "alice",
		DNSServers:  []string{"1.1.1.1", ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Spec.Image != WindowsImage || resolved.Spec.Memory != WindowsDefaultMemory || resolved.Spec.CPUCount != WindowsDefaultCPUCount || resolved.Spec.Isolation != WindowsIsolationProcess {
		t.Fatalf("defaults: %+v", resolved.Spec)
	}
	args, err := WindowsRunArgs(resolved, "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run -d",
		"--name " + resolved.Container,
		"--isolation process",
		"--memory " + WindowsDefaultMemory,
		"--cpu-count 2",
		"--volume " + resolved.Volume + ":" + WindowsStateDir,
		"127.0.0.1:3389:6080/tcp",
		"--volume " + resolved.Volume + ":" + WindowsStateDir,
		"/usr/bin/tini -- /usr/local/bin/maclaw-windows-entry " + resolved.Key,
		"--security-opt seccomp=default",
		"--init",
		"--env MACLAW_WINDOWS_KEY=" + resolved.Key,
		"--env MACLAW_WINDOWS_DISPLAY=:20",
		"--env MACLAW_DESKTOP_GEOMETRY=1280x800x24",
		"--env MACLAW_WINDOWS_VNC_PORT=5900",
		"--env MACLAW_WINDOWS_WEB_PORT=6080",
		"--env MACLAW_WINDOWS_EDGE_CDP_PORT=18020",
		"--env MACLAW_WINDOWS_EDGE_CDP_ADDRESS=127.0.0.1",
		windowsKindLabel,
		ImageLabel + "=" + WindowsImage,
		"--dns 1.1.1.1",
		WindowsImage,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	for _, banned := range []string{
		"--cpus", "--shm-size", "--privileged", "--cap-add", "--cap-drop",
		"seccomp=unconfined", "SYS_PTRACE", "--userns", "/home/", DefaultImage, LegacyImage,
	} {
		if strings.Contains(joined, banned) {
			t.Fatalf("windows argv contains linux flag %s: %s", banned, joined)
		}
	}
	if strings.Contains(joined, "--network") {
		t.Fatalf("empty network emitted: %s", joined)
	}
}

func TestWindowsRunArgsHyperVAndNetwork(t *testing.T) {
	resolved, err := NormalizeWindowsSpec(WindowsSpec{
		TenantID:    "t",
		DesktopUser: "alice",
		Isolation:   "HyperV",
		Network:     "maclaw-win",
		CPUCount:    4,
		RDPPort:     3390,
		Display:     "rdp",
	})
	if err != nil {
		t.Fatal(err)
	}
	args, err := WindowsRunArgs(resolved, "10.0.0.8")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--isolation hyperv", "--network maclaw-win", "--cpu-count 4", "10.0.0.8:3390:3389/tcp", "maclaw.display=rdp"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
}

func TestWindowsRunArgsRejectsLinuxImageAndBadIsolation(t *testing.T) {
	if _, err := NormalizeWindowsSpec(WindowsSpec{TenantID: "t", DesktopUser: "alice", Image: DefaultImage}); err == nil {
		t.Fatal("linux image accepted")
	}
	if _, err := NormalizeWindowsIsolation("default"); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown isolation accepted")
	}
	resolved, err := NormalizeWindowsSpec(WindowsSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	resolved.Spec.Image = DefaultImage
	if _, err := WindowsRunArgs(resolved, ""); err == nil {
		t.Fatal("run args accepted the linux image")
	}
	if _, err := WindowsRunArgs(resolved, "not-an-ip"); err == nil {
		t.Fatal("run args accepted a host name bind")
	}
}

func TestWindowsRunArgsRejectsLabelAndKeyInjection(t *testing.T) {
	if _, err := NormalizeWindowsSpec(WindowsSpec{
		TenantID:    "tenant\n--privileged",
		DesktopUser: "alice",
	}); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatal("newline tenant accepted")
	}
	if _, err := NormalizeWindowsSpec(WindowsSpec{
		TenantID:    "tenant=other",
		DesktopUser: "alice",
	}); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatal("tenant label injection accepted")
	}
	resolved, err := NormalizeWindowsSpec(WindowsSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	resolved.Spec.TenantID = "tenant=other"
	if _, err := WindowsRunArgs(resolved, ""); err == nil {
		t.Fatal("run args accepted a label-breaking tenant")
	}
	resolved.Spec.TenantID = "t"
	resolved.Key = resolved.Key + " --privileged"
	if _, err := WindowsRunArgs(resolved, ""); err == nil {
		t.Fatal("run args accepted an injected user key")
	}
	resolved.Key = strings.ToUpper(UserKeyMust(t, "t", "alice"))
	if _, err := WindowsRunArgs(resolved, ""); err == nil {
		t.Fatal("run args accepted a non-lowercase user key")
	}
}

func UserKeyMust(t *testing.T, tenantID, userID string) string {
	t.Helper()
	key, err := UserKey(tenantID, userID)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
