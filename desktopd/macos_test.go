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
		if args[i] != "--volume" || !strings.HasSuffix(args[i+1], ":/opt/idroid-shared/rootfs-base/firmware") {
			continue
		}
		host, _, ok := strings.Cut(args[i+1], ":/opt/idroid-shared/rootfs-base/firmware")
		if !ok || host == "" {
			continue
		}
		suffix := string(filepath.Separator) + filepath.Join("rootfs-base", "firmware")
		if !strings.HasSuffix(host, suffix) {
			return os.ErrNotExist
		}
		root = strings.TrimSuffix(host, suffix)
	}
	if root == "" {
		return os.ErrNotExist
	}
	join := func(parts ...string) string {
		return filepath.Join(parts...)
	}
	for _, rel := range []string{
		join("rootfs-base", "root", ".system-volume"),
		join("rootfs-base", "root", "private", "var", ".data-volume"),
		join("rootfs-base", "firmware", "DeviceTree.MacBookAir10,1.im4p"),
	} {
		path := join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte("seed\n"), 0o644); err != nil {
			return err
		}
	}
	system := join(root, "rootfs-base", "root", "System")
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
	root := t.TempDir()
	t.Cleanup(func() { _ = os.RemoveAll(root) })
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
		filepath.Join("rootfs-base", "root", ".system-volume"),
		filepath.Join("rootfs-base", "root", "private", "var", ".data-volume"),
		filepath.Join("rootfs-base", "firmware", "DeviceTree.MacBookAir10,1.im4p"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("firmware seed missing %s under %q: %v", rel, root, err)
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
	for _, want := range []string{"findmnt", "umount -l", "rm -rf", "mkdir -p", "mountpoint -q", "DeviceTree.*.im4p", "-size +0c", "test -s", "cp -f"} {
		if !strings.Contains(apply, want) {
			t.Fatalf("overlay recovery missing %q: %s", want, apply)
		}
	}
	if strings.Contains(apply, "ro,lowerdir=") || strings.Contains(apply, "lowerdir='"+desktop.MacOSStateDir+"/"+got.Key+"/mac/root:") {
		t.Fatalf("overlay recovery must stay writable and must not self-reference: %s", apply)
	}
	if len(rt.execs) != 0 {
		t.Fatalf("overlay must not be applied after the container starts: %+v", rt.execs)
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

func TestMacOSFirmwareArtifactsRejectEmptyTree(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "rootfs-base")
	for _, rel := range []string{
		filepath.Join("root", ".system-volume"),
		filepath.Join("root", "private", "var", ".data-volume"),
		filepath.Join("firmware", "DeviceTree.MacBookAir10,1.im4p"),
		".ready",
	} {
		path := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("seed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base, "root", "System"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := macosFirmwareArtifactsReady(root); err != nil {
		t.Fatal(err)
	}
	// Real iDroid fwprep writes 0-byte sentinel files for .system-volume and private/var/.data-volume.
	for _, sentinel := range []string{
		filepath.Join(base, "root", ".system-volume"),
		filepath.Join(base, "root", "private", "var", ".data-volume"),
	} {
		if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := macosFirmwareArtifactsReady(root); err != nil {
		t.Fatalf("0-byte fwprep volume sentinel files must be accepted: %v", err)
	}
	empty := filepath.Join(base, "firmware", "DeviceTree.MacBookAir10,1.im4p")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := macosFirmwareArtifactsReady(root); err == nil || !strings.Contains(err.Error(), "DeviceTree") {
		t.Fatalf("empty DeviceTree must not count as ready: %v", err)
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
