package desktopd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if len(args) > 0 && args[0] == "run" && strings.Contains(strings.Join(args, " "), "fwprep") {
		return f.seedFirmware(args)
	}
	f.ran = append([]string(nil), args...)
	f.inspected.Exists = true
	f.inspected.Running = true
	f.inspected.Image = desktop.MacOSImage
	f.inspected.Display = "vnc"
	return nil
}

func (f *fakeMacOS) seedFirmware(args []string) error {
	script := strings.Join(args, " ")
	for _, want := range []string{
		"/usr/local/bin/fwprep",
		"install -local-ipsw",
		"/opt/idroid/docker/fetch-firmware.py",
		"--device",
		"test -f",
		".system-volume",
		".data-volume",
		"/System",
		"sync",
		"mv -f",
		"rootfs-base/.ready",
	} {
		if !strings.Contains(script, want) {
			return os.ErrInvalid
		}
	}
	var root string
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--volume" || !strings.HasSuffix(args[i+1], ":firmware") {
			continue
		}
		host, _, ok := strings.Cut(args[i+1], ":firmware")
		if !ok || host == "" {
			continue
		}
		root = filepath.Dir(host)
	}
	if root == "" {
		return os.ErrNotExist
	}
	for _, rel := range []string{
		filepath.Join("root", ".system-volume"),
		filepath.Join("root", "private", "var", ".data-volume"),
		filepath.Join("firmware", "DeviceTree.MacBookAir10,1.im4p"),
		filepath.Join("rootfs-base", "DeviceTree.MacBookAir10,1.im4p"),
	} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte("seed\n"), 0o644); err != nil {
			return err
		}
	}
	system := filepath.Join(root, "root", "System")
	if err := os.MkdirAll(system, 0o755); err != nil {
		return err
	}
	ready := filepath.Join(root, "rootfs-base", ".ready")
	tmp, err := os.CreateTemp(filepath.Dir(ready), ".ready-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString("ready\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, ready)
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
	root := "/tmp/maclaw-macos-test-root"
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
	if strings.Contains(joined, "--privileged") || strings.Contains(joined, "0.0.0.0") ||
		strings.Contains(joined, "::5900/tcp") || strings.Contains(joined, "::8080/tcp") || strings.Contains(joined, "::27042/tcp") {
		t.Fatalf("run published too widely: %s", joined)
	}
	readyPath := filepath.Join(root, "rootfs-base", ".ready")
	info, err := os.Stat(readyPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("firmware seed must write .ready after both markers and DeviceTree: %v", err)
	}
	for _, rel := range []string{
		filepath.Join("root", ".system-volume"),
		filepath.Join("root", "private", "var", ".data-volume"),
		filepath.Join("firmware", "DeviceTree.MacBookAir10,1.im4p"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("firmware seed missing %s: %v", rel, err)
		}
	}
	if !strings.Contains(joined, root+":"+desktop.MacOSSharedDir+":ro") || strings.Contains(joined, ":"+desktop.MacOSComputeDir+":") || strings.Contains(joined, ":"+desktop.MacOSComputeDir+" ") {
		t.Fatalf("shared layer must be read-only and must not cover the image runtime: %s", joined)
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
	if !strings.Contains(againJoined, root+":"+desktop.MacOSSharedDir+":ro") || strings.Contains(againJoined, ":"+desktop.MacOSComputeDir+":") || strings.Contains(againJoined, ":"+desktop.MacOSComputeDir+" ") {
		t.Fatalf("seeded boot must keep the shared layer read-only: %s", againJoined)
	}
	cleanup := strings.Join(MacOSOverlayCleanupArgs(got.Key), " ")
	if !strings.Contains(cleanup, "umount -l") || !strings.Contains(cleanup, "rmdir") {
		t.Fatalf("overlay cleanup must detach a busy mount and remove the empty point: %s", cleanup)
	}
	apply := strings.Join(MacOSOverlayApplyArgs(got.Key), " ")
	for _, want := range []string{"findmnt", "umount -l", "rm -rf", "mkdir -p", "mountpoint -q", "ro,"} {
		if !strings.Contains(apply, want) {
			t.Fatalf("overlay recovery missing %q: %s", want, apply)
		}
	}
	mounts := 0
	for i, execArgs := range rt.execs {
		joinedExec := strings.Join(execArgs, " ")
		if strings.Contains(joinedExec, "mount -t overlay") {
			mounts++
		}
		if strings.Contains(joinedExec, "umount") && !strings.Contains(joinedExec, "umount -l") && !strings.Contains(joinedExec, "mountpoint -q") {
			t.Fatalf("exec %d missing a safe detach: %+v", i, execArgs)
		}
	}
	if mounts != 2 {
		t.Fatalf("overlay not applied on both boots: %+v", rt.execs)
	}
	rt.stopped = false
	again, err := svc.EnsureMacOS(context.Background(), desktop.MacOSSpec{TenantID: "t", DesktopUser: "alice"})
	if err != nil || again.Container != got.Container || rt.stopped {
		t.Fatalf("running container was recreated: %+v stopped=%v err=%v", again, rt.stopped, err)
	}
}

func TestOpenMacOSSessionDoesNotUseLinuxPorts(t *testing.T) {
	rt := &fakeMacOS{port: "127.0.0.1:16080"}
	svc := &Service{MacOS: rt, MacOSRoot: "/tmp/maclaw-macos-test-root"}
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

func TestMacOSRootfsLockWaitsThenTimesOut(t *testing.T) {
	root := t.TempDir()
	held, err := acquireMacOSRootfsLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	oldWait := macosRootfsLockWait
	macosRootfsLockWait = 20 * time.Millisecond
	t.Cleanup(func() { macosRootfsLockWait = oldWait })
	started := time.Now()
	_, err = acquireMacOSRootfsLock(root)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("held lock must time out, got %v", err)
	}
	if time.Since(started) < macosRootfsLockWait {
		t.Fatal("lock returned before the wait budget")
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
