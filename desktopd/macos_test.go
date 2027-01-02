package desktopd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type fakeMacOS struct {
	inspected MacOSInspect
	ran       []string
	execs     [][]string
	stopped   bool
	removed   bool
	port      string
}

func (f *fakeMacOS) Inspect(context.Context, string) (MacOSInspect, error) {
	return f.inspected, nil
}
func (f *fakeMacOS) Run(_ context.Context, args []string) error {
	f.ran = append([]string(nil), args...)
	f.inspected.Exists = true
	f.inspected.Running = true
	f.inspected.Image = desktop.MacOSImage
	f.inspected.Display = "vnc"
	return nil
}
func (f *fakeMacOS) Exec(_ context.Context, _ string, args []string) error {
	f.execs = append(f.execs, append([]string(nil), args...))
	return nil
}
func (f *fakeMacOS) Stop(context.Context, string) error { f.stopped = true; return nil }
func (f *fakeMacOS) Remove(context.Context, string) error {
	f.removed = true
	f.inspected = MacOSInspect{}
	return nil
}
func (f *fakeMacOS) Port(context.Context, string, string) (string, error) { return f.port, nil }

func TestEnsureMacOSUsesARM64TTYAndStateVolume(t *testing.T) {
	rt := &fakeMacOS{port: "127.0.0.1:16080"}
	root := t.TempDir()
	svc := &Service{MacOS: rt, MacOSRoot: root}
	got, err := svc.EnsureMacOS(context.Background(), desktop.MacOSSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.Image != desktop.MacOSImage || !strings.HasPrefix(got.Volume, "maclaw-macos-data-") {
		t.Fatalf("desktop: %+v", got)
	}
	joined := strings.Join(rt.ran, " ")
	for _, want := range []string{
		"run -d -t", "--platform linux/arm64", got.Volume + ":" + desktop.MacOSStateDir,
		"--security-opt seccomp=unconfined", "--oom-score-adj 500", "127.0.0.1::6080/tcp",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("run missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "--privileged") || strings.Contains(joined, "0.0.0.0") {
		t.Fatalf("run published too widely: %s", joined)
	}
	if _, err := os.Stat(filepath.Join(root, "rootfs-base", ".ready")); !os.IsNotExist(err) {
		t.Fatalf("host wrote .ready before firmware seed: %v", err)
	}
	if !strings.Contains(joined, desktop.MacOSComputeDir) || strings.Contains(joined, desktop.MacOSComputeDir+":ro") {
		t.Fatalf("first boot must mount compute writable: %s", joined)
	}
	ready := filepath.Join(root, "rootfs-base", ".ready")
	if err := os.WriteFile(ready, []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt.inspected.Running = false
	if _, err := svc.EnsureMacOS(context.Background(), desktop.MacOSSpec{TenantID: "t", DesktopUser: "alice"}); err != nil {
		t.Fatal(err)
	}
	againJoined := strings.Join(rt.ran, " ")
	if !strings.Contains(againJoined, desktop.MacOSComputeDir+":ro") {
		t.Fatalf("seeded boot must mount compute read-only: %s", againJoined)
	}
	cleanup := strings.Join(MacOSOverlayCleanupArgs(got.Key), " ")
	if !strings.Contains(cleanup, "umount -l") || !strings.Contains(cleanup, "rmdir") {
		t.Fatalf("overlay cleanup must detach a busy mount and remove the empty point: %s", cleanup)
	}
	if len(rt.execs) != 2 {
		t.Fatalf("overlay not applied on both boots: %+v", rt.execs)
	}
	for i, execArgs := range rt.execs {
		if !strings.Contains(strings.Join(execArgs, " "), "mount -t overlay") {
			t.Fatalf("boot %d missing overlay: %+v", i, execArgs)
		}
	}
	rt.stopped = false
	again, err := svc.EnsureMacOS(context.Background(), desktop.MacOSSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil || again.Container != got.Container || rt.stopped {
		t.Fatalf("running container was recreated: %+v stopped=%v err=%v", again, rt.stopped, err)
	}
}

func TestOpenMacOSSessionDoesNotUseLinuxPorts(t *testing.T) {
	rt := &fakeMacOS{port: "127.0.0.1:16080"}
	svc := &Service{MacOS: rt}
	session, err := svc.openMacOSSession(context.Background(), Spec{TenantID: "t", UserID: "alice", DesktopType: desktop.BotDesktopTypeMacOS})
	if err != nil {
		t.Fatal(err)
	}
	if session.DesktopType != desktop.BotDesktopTypeMacOS || !strings.Contains(session.Novnc, ":16080") || strings.Contains(session.Novnc, ":6081") {
		t.Fatalf("session: %+v", session)
	}
	if session.CDP != "" {
		t.Fatal("macos session published a linux CDP port")
	}
}

func TestMacOSRootfsLockReleaseIsIdempotent(t *testing.T) {
	root := t.TempDir()
	release, err := acquireMacOSRootfsLock(root)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	again, err := acquireMacOSRootfsLock(root)
	if err != nil {
		t.Fatalf("second acquire after double release: %v", err)
	}
	again()
}

func TestMacOSCapabilityRequiresARM64(t *testing.T) {
	amd := desktopTypeCapabilities(desktop.Capabilities{Docker: desktop.DockerCapability{Arch: "amd64"}})
	arm := desktopTypeCapabilities(desktop.Capabilities{
		Docker: desktop.DockerCapability{Arch: "aarch64"},
		Images: []desktop.ImageCapability{{Name: desktop.MacOSImage, Present: true}},
	})
	amdCap := capOf(t, amd, desktop.BotDesktopTypeMacOS)
	if amdCap.Supported || !strings.Contains(amdCap.Reason, "arm64") {
		t.Fatalf("amd64 reported macos supported: %+v", amdCap)
	}
	armCap := capOf(t, arm, desktop.BotDesktopTypeMacOS)
	if armCap.Supported {
		t.Fatal("docker arm64 alone must not report macos supported on a non-arm64 process")
	}
	if !strings.Contains(armCap.Reason, "arm64") {
		t.Fatalf("arm64 gate reason: %+v", armCap)
	}
}

func capOf(t *testing.T, caps []DesktopTypeCapability, kind string) DesktopTypeCapability {
	t.Helper()
	for _, item := range caps {
		if item.Type == kind {
			return item
		}
	}
	t.Fatalf("missing %s", kind)
	return DesktopTypeCapability{}
}
