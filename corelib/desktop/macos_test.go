package desktop

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeDesktopTypeAcceptsMacOS(t *testing.T) {
	got, err := NormalizeDesktopType(" macOS ")
	if err != nil || got != BotDesktopTypeMacOS {
		t.Fatalf("normalize macos: %q %v", got, err)
	}
	if !BotDesktopTypeIsMacOS(got) || BotDesktopTypeIsWindows(got) || BotDesktopTypeIsAndroid(got) {
		t.Fatal("macos kind classified wrong")
	}
	if !BotDesktopTypeIsOwnContainer(got) || BotDesktopTypeIsOwnContainer("") {
		t.Fatal("own-container classification")
	}
	if BotDesktopTypeLabel(got) != "macos" || BotDesktopTypeName(got) != "macOS 电脑桌面" {
		t.Fatal("macos label")
	}
	linux, err := NormalizeDesktopType("")
	if err != nil || linux != "" || BotDesktopTypeIsMacOS(linux) {
		t.Fatalf("empty kind changed: %q %v", linux, err)
	}
	if _, err := NormalizeDesktopType("darwin"); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestMacOSRunArgsRequiresARM64AndTTY(t *testing.T) {
	resolved, err := NormalizeMacOSSpec(MacOSSpec{
		TenantID:    "t",
		DesktopUser: "alice",
		DNSServers:  []string{"1.1.1.1", ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Spec.Image != MacOSImage || resolved.Spec.Memory != MacOSDefaultMemory || resolved.Spec.CPUCount != MacOSDefaultCPUCount {
		t.Fatalf("defaults: %+v", resolved.Spec)
	}
	if resolved.Volume != "maclaw-macos-data-"+resolved.Key || !strings.HasPrefix(resolved.Container, "maclaw-macos-") {
		t.Fatalf("names: %+v", resolved)
	}
	args, err := MacOSRunArgs(resolved, "", false)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run -d -t",
		"--platform " + MacOSPlatform,
		"--name " + resolved.Container,
		"--memory " + MacOSDefaultMemory,
		"--cpus 4",
		"--volume " + resolved.Volume + ":" + MacOSStateDir,
		"--volume " + MacOSComputeDir + ":" + MacOSSharedDir + ":ro",
		"--memory-swap 16g",
		"--oom-score-adj 500",
		"127.0.0.1::" + MacOSNoVNCPort + "/tcp",
		"--cap-add SYS_ADMIN",
		"--security-opt seccomp=unconfined",
		"--security-opt apparmor=unconfined",
		"--env IDROID_DATA=" + MacOSStateDir + "/" + resolved.Key,
		"--env IDROID_DEVICE=" + MacOSDevice,
		"--env IDROID_PROFILE=" + MacOSProfile,
		"--env IDROID_VNC_PORT=" + MacOSVNCPort,
		"--env IDROID_WEB_PORT=" + MacOSWebPort,
		"--env IDROID_PANEL_PORT=" + MacOSPanelPort,
		"--env MACLAW_MACOS_KEY=" + resolved.Key,
		"--env MACLAW_MACOS_PLATFORM=" + MacOSPlatform,
		macosKindLabel,
		ImageLabel + "=" + MacOSImage,
		"--dns 1.1.1.1",
		MacOSImage,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
	if imageAt := strings.LastIndex(joined, " "+MacOSImage); imageAt < 0 || strings.LastIndex(joined, "--env ") > imageAt {
		t.Fatalf("env flags must precede the image: %s", joined)
	}
	if !strings.HasSuffix(joined, " "+MacOSImage) || strings.Contains(joined, MacOSImage+" "+resolved.Key) {
		t.Fatalf("image must have no positional key: %s", joined)
	}
	for _, banned := range []string{
		"--isolation", "--cpu-count", "--privileged", "--shm-size",
		"maclaw-gui:2", WindowsImage, "--platform linux/amd64",
		"--entrypoint", "tini", "maclaw-macos-entry", "0.0.0.0",
		"::" + MacOSVNCPort + "/tcp", "::" + MacOSWebPort + "/tcp", "::" + MacOSPanelPort + "/tcp",
	} {
		if strings.Contains(joined, banned) {
			t.Fatalf("args contain %q: %s", banned, joined)
		}
	}
	if strings.Contains(joined, ":"+MacOSComputeDir+":") || strings.Contains(joined, ":"+MacOSComputeDir+" ") || strings.Contains(joined, MacOSSharedDir+":"+MacOSSharedDir) {
		t.Fatal("host mount must not cover the image runtime or reuse the container path as its source")
	}
	ready, err := MacOSRunArgs(resolved, "", true)
	if err != nil {
		t.Fatal(err)
	}
	readyJoined := strings.Join(ready, " ")
	if !strings.Contains(readyJoined, "--volume "+MacOSComputeDir+":"+MacOSSharedDir+":ro") || strings.Contains(readyJoined, MacOSSharedDir+":"+MacOSSharedDir) {
		t.Fatalf("host default must mount read-only at the container path: %s", readyJoined)
	}
}

func TestMacOSRunArgsRejectsWrongImageAndRoot(t *testing.T) {
	if _, err := NormalizeMacOSSpec(MacOSSpec{TenantID: "t", DesktopUser: "alice", Image: DefaultImage}); err == nil {
		t.Fatal("linux image accepted")
	}
	resolved, err := NormalizeMacOSSpec(MacOSSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	resolved.Spec.ComputeRoot = "../escape"
	if _, err := MacOSRunArgs(resolved, "", true); err == nil {
		t.Fatal("relative compute root accepted")
	}
	if _, err := MacOSRunArgs(resolved, "not-an-ip", true); err == nil {
		t.Fatal("bad bind accepted")
	}
}
