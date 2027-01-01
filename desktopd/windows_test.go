package desktopd

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

type fakeWindows struct {
	view     windowsView
	ran      []string
	exec     []string
	stopped  int
	removed  int
	failExec bool
}

func (f *fakeWindows) Inspect(context.Context, string) (windowsView, error) {
	return f.view, nil
}

func (f *fakeWindows) Run(_ context.Context, args []string) error {
	f.ran = append([]string{}, args...)
	f.view = windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}
	return nil
}

func (f *fakeWindows) Exec(_ context.Context, _ string, argv []string) error {
	f.exec = append([]string{}, argv...)
	if f.failExec {
		return errors.New("overlay failed")
	}
	return nil
}

func (f *fakeWindows) Stop(context.Context, string) error {
	f.stopped++
	f.view.Running = false
	return nil
}

func (f *fakeWindows) Remove(context.Context, string) error {
	f.removed++
	f.view = windowsView{}
	return nil
}

func TestEnsureWindowsPlansOverlayAndLeavesARunningDesktop(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake}
	got, err := svc.EnsureWindows(context.Background(), desktop.WindowsSpec{TenantID: "tenant", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || fake.ran != nil {
		t.Fatalf("running desktop was recreated: %+v ran=%v", got, fake.ran)
	}
	if !strings.Contains(got.Overlay, "lowerdir=/opt/pocketnt/rootfs-base") || !strings.Contains(got.Overlay, "/upper") || !strings.Contains(got.Overlay, "/work") {
		t.Fatalf("overlay = %s", got.Overlay)
	}
	if strings.Contains(got.Overlay, "lowerdir=/,") || strings.HasSuffix(got.Overlay, "lowerdir=/") || strings.Contains(got.Overlay, "lowerdir=/opt/pocketnt,") {
		t.Fatal("overlay covers the install root")
	}
	if got.Drive != "--drive S=/shared" {
		t.Fatalf("drive = %s", got.Drive)
	}
}

func TestEnsureWindowsRecreatesOnImageDriftAndRollsBack(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: "maclaw-win:0", Display: "vnc"}, failExec: true}
	svc := &Service{Windows: fake}
	_, err := svc.EnsureWindows(context.Background(), desktop.WindowsSpec{TenantID: "tenant", DesktopUser: "alice"})
	if err == nil {
		t.Fatal("overlay failure was ignored")
	}
	if fake.stopped != 1 || fake.removed < 1 {
		t.Fatalf("cleanup = stop %d remove %d", fake.stopped, fake.removed)
	}
	joined := strings.Join(fake.exec, " ")
	if !strings.Contains(joined, "mount -t overlay") || strings.Contains(joined, "lowerdir=/ ") || strings.Contains(joined, "lowerdir=/opt/pocketnt,") {
		t.Fatalf("exec = %s", joined)
	}
	if !strings.Contains(joined, "lowerdir=/opt/pocketnt/rootfs-base") || !strings.Contains(joined, "/merged") {
		t.Fatalf("exec = %s", joined)
	}
}

func TestStopWindowsUnmountsBeforeStopping(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	if _, err := svc.StopWindows(context.Background(), "tenant", "alice"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(fake.exec, " ")
	if !strings.Contains(joined, "umount \"/shared\"") || !strings.Contains(joined, "umount \"/var/lib/maclaw/windows/state/") || !strings.Contains(joined, "/merged\"") {
		t.Fatalf("cleanup = %s", joined)
	}
	if fake.stopped != 1 {
		t.Fatalf("stopped = %d", fake.stopped)
	}
}

func TestWindowsOverlayIsPerBot(t *testing.T) {
	aliceKey, err := desktop.DesktopKey("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	bobKey, err := desktop.DesktopKey("tenant", "bob")
	if err != nil {
		t.Fatal(err)
	}
	alice := planWindowsOverlay(aliceKey)
	bob := planWindowsOverlay(bobKey)
	if alice.Lower != "/opt/pocketnt/rootfs-base" || alice.Lower != bob.Lower {
		t.Fatalf("shared lower = %s %s", alice.Lower, bob.Lower)
	}
	if alice.Upper == bob.Upper || alice.Merge == bob.Merge || alice.Work == bob.Work {
		t.Fatal("bots share a writable layer")
	}
	if alice.Shared != "/shared" || alice.DriveFlag() != "--drive S=/shared" {
		t.Fatalf("drive = %s %s", alice.Shared, alice.DriveFlag())
	}
	cleanup := strings.Join(WindowsOverlayCleanupArgs(aliceKey), " ")
	if !strings.Contains(cleanup, "umount \"/shared\"") || strings.Contains(cleanup, "rm -") {
		t.Fatalf("cleanup = %s", cleanup)
	}
	injected := strings.Join(WindowsOverlayApplyArgs("alice;touch /tmp/pwn"), " ")
	if strings.Contains(injected, "touch") || !strings.Contains(injected, "/invalid/") {
		t.Fatalf("overlay key was interpolated: %s", injected)
	}
}

func TestEnsureKindWindowsDoesNotStartTheLinuxContainer(t *testing.T) {
	fake := &fakeWindows{}
	svc := &Service{Windows: fake, Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows ensure started the linux container")
		return "", nil
	}}
	err := svc.Ensure(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if fake.ran == nil || !strings.Contains(strings.Join(fake.ran, " "), desktop.WindowsImage) {
		t.Fatalf("windows runtime was not used: %v", fake.ran)
	}
}

func TestOpenSessionWindowsReportsPocketNT(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake}
	got, err := svc.OpenSession(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if got.DesktopType != desktop.BotDesktopTypeWindows || got.State != "running" || got.Display != "vnc" || !strings.Contains(got.Novnc, "maclaw-win-") {
		t.Fatalf("session = %+v", got)
	}
	if fake.ran != nil {
		t.Fatalf("a matching desktop was recreated: %v", fake.ran)
	}
}

func TestViewStateWindowsDoesNotInspectTheLinuxContainer(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake, Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows view inspected the linux container")
		return "", nil
	}}
	got, err := svc.ViewState(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != DesktopRunning || got.DesktopType != desktop.BotDesktopTypeWindows || got.Novnc == "" {
		t.Fatalf("view = %+v", got)
	}
}

func TestReleaseWindowsBotDoesNotExecTheLinuxContainer(t *testing.T) {
	svc := &Service{Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows release exec'd the linux container")
		return "", nil
	}}
	got, err := svc.ReleaseBotKind(context.Background(), "tenant", "alice"+desktop.BotUserSep+"bot1", desktop.BotDesktopTypeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if released, _ := got["released"].(bool); released {
		t.Fatalf("released = %#v", got)
	}
}

func TestStopKindWindowsKeepsTheVolume(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	got, err := svc.StopKind(context.Background(), "tenant", "alice", desktop.BotDesktopTypeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" || fake.removed != 0 || !strings.HasPrefix(got.Container, "maclaw-win-") {
		t.Fatalf("stop = %+v removed=%d", got, fake.removed)
	}
}

func TestStopWindowsKeepsTheVolume(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	got, err := svc.StopWindows(context.Background(), "tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" || fake.removed != 0 || got.Volume == "" {
		t.Fatalf("stop removed data: %+v removed=%d", got, fake.removed)
	}
}
