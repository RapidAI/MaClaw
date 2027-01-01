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
		"--memory " + WindowsDefaultMemory,
		"--cpus 2",
		"--volume " + resolved.Volume + ":" + WindowsStateDir,
		"--volume " + WindowsPocketNTDir + ":" + WindowsPocketNTDir + ":ro",
		"127.0.0.1:3389:6080/tcp",
		"--cap-add SYS_ADMIN",
		"--security-opt apparmor=unconfined",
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
		WindowsImage + " " + resolved.Key,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if imageAt := strings.Index(joined, " "+WindowsImage+" "); imageAt < 0 || strings.LastIndex(joined, "--env ") > imageAt {
		t.Fatalf("env flags must precede the image: %s", joined)
	}
	if !strings.HasSuffix(joined, WindowsImage+" "+resolved.Key) {
		t.Fatalf("image command must be only the key: %s", joined)
	}
	for _, banned := range []string{
		"--isolation", "--cpu-count", "--security-opt seccomp", "--security-opt apparmor=docker-default", "--init", "/usr/bin/tini",
		"maclaw-windows-entry", "--shm-size", "--privileged",
		"seccomp=unconfined", "seccomp=default", "SYS_PTRACE", "--userns", "/home/", DefaultImage, LegacyImage,
	} {
		if strings.Contains(joined, banned) {
			t.Fatalf("windows argv contains refused flag %s: %s", banned, joined)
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
	for _, want := range []string{"--network maclaw-win", "--cpus 4", "10.0.0.8:3390:3389/tcp", "maclaw.display=rdp", "maclaw.windows.isolation=hyperv"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--isolation ") {
		t.Fatalf("hyper-v isolation was passed to linux docker: %s", joined)
	}
	if _, err := WindowsRunArgs(resolved, "10.0.0.8"); err != nil {
		t.Fatal(err)
	}
	resolved.Spec.PocketNTRoot = "/srv/pocketnt"
	custom, err := WindowsRunArgs(resolved, "10.0.0.8")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(custom, " "), "--volume /srv/pocketnt:/opt/pocketnt:ro") {
		t.Fatalf("custom pocketnt root missing: %s", strings.Join(custom, " "))
	}
	resolved.Spec.PocketNTRoot = "relative"
	if _, err := WindowsRunArgs(resolved, "10.0.0.8"); err == nil {
		t.Fatal("relative pocketnt root accepted")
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
