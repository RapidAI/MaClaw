package desktopd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func setupVolumeTestService(t *testing.T) (*Service, string, string) {
	t.Helper()
	root := t.TempDir()
	key, err := desktop.UserKey("tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	homeVol := filepath.Join(root, "maclaw-home-"+key)
	scratchVol := filepath.Join(root, "maclaw-desktops-"+key)
	if err := os.MkdirAll(filepath.Join(homeVol, "work", "bot1", "run1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(scratchVol, ".scratch", "maclaw-bot1"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		VolumeRoot: root,
		Run: func(ctx context.Context, args ...string) (string, error) {
			t.Fatalf("unexpected docker call during Volume-Direct FS op: %v", args)
			return "", nil
		},
		RunCommand: func(ctx context.Context, stdin io.Reader, args ...string) (string, int, error) {
			t.Fatalf("unexpected docker exec during Volume-Direct FS op: %v", args)
			return "", 0, nil
		},
	}
	return svc, homeVol, scratchVol
}

func TestVolumeDirectFSReadWriteEditListWithoutContainer(t *testing.T) {
	svc, _, _ := setupVolumeTestService(t)
	ctx := context.Background()

	// Isolated bot user id must normalize to the owner's volume key.
	isolatedUser := "alice" + desktop.BotUserSep + "bot1"

	msg, err := svc.WriteFile(ctx, "tenant-a", isolatedUser, "/home/desktop/work/bot1/run1/hello.txt", "hello world")
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if !strings.Contains(msg, "11 bytes") {
		t.Fatalf("unexpected write message: %s", msg)
	}
	got, err := svc.ReadFile(ctx, "tenant-a", "alice", "/home/desktop/work/bot1/run1/hello.txt")
	if err != nil || got != "hello world" {
		t.Fatalf("ReadFile = %q, err=%v", got, err)
	}
	if _, err := svc.EditFile(ctx, "tenant-a", isolatedUser, "/home/desktop/work/bot1/run1/hello.txt", "world", "mbot"); err != nil {
		t.Fatalf("EditFile: %v", err)
	}
	got, err = svc.ReadFile(ctx, "tenant-a", "alice", "/home/desktop/work/bot1/run1/hello.txt")
	if err != nil || got != "hello mbot" {
		t.Fatalf("ReadFile after edit = %q, err=%v", got, err)
	}
	b64, err := svc.ReadDesktopLink(ctx, "tenant-a", "alice", "/home/desktop/work/bot1/run1/hello.txt")
	if err != nil {
		t.Fatalf("ReadDesktopLink: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(b64)
	if string(raw) != "hello mbot" {
		t.Fatalf("ReadDesktopLink bytes = %q", string(raw))
	}
	entries, err := svc.ListDirEntries(ctx, "tenant-a", "alice", "/home/desktop/work/bot1/run1")
	if err != nil {
		t.Fatalf("ListDirEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello.txt" || entries[0].IsDir {
		t.Fatalf("unexpected ListDirEntries: %+v", entries)
	}
	listText, err := svc.ListFile(ctx, "tenant-a", "alice", "/desktops/.scratch/maclaw-bot1")
	if err != nil || !strings.Contains(listText, "(empty)") {
		t.Fatalf("ListFile scratch = %q err=%v", listText, err)
	}
	if svc.volumeDirtyVersion("tenant-a", "alice") < 2 {
		t.Fatalf("expected dirty version >= 2, got %d", svc.volumeDirtyVersion("tenant-a", "alice"))
	}
}

func TestVolumeDirectFSUploadFileAtomic(t *testing.T) {
	svc, homeVol, _ := setupVolumeTestService(t)
	ctx := context.Background()
	dest := desktop.MaterialsRoot + "/note.bin"
	data := []byte("0123456789")

	if _, err := svc.UploadFile(ctx, "tenant-a", "alice", dest, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("UploadFile: %v", err)
	}
	onDisk, err := os.ReadFile(filepath.Join(homeVol, "素材", "note.bin"))
	if err != nil || !bytes.Equal(onDisk, data) {
		t.Fatalf("uploaded bytes=%q err=%v", string(onDisk), err)
	}
	// Short upload must fail and remove .partial.
	if _, err := svc.UploadFile(ctx, "tenant-a", "alice", dest, bytes.NewReader([]byte("short")), 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on short upload, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(homeVol, "素材", "note.bin.partial")); !os.IsNotExist(err) {
		t.Fatalf(".partial was not cleaned up")
	}
}

func TestVolumeDirectFSBlocksSymlinkEscapeAndRedactsHostPath(t *testing.T) {
	svc, homeVol, _ := setupVolumeTestService(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(homeVol, "work", "bot1", "run1", "escape.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink not permitted on this host: %v", err)
	}
	_, err := svc.ReadFile(context.Background(), "tenant-a", "alice", "/home/desktop/work/bot1/run1/escape.txt")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on symlink escape, got %v", err)
	}
	if strings.Contains(err.Error(), homeVol) {
		t.Fatalf("host mountpoint leaked in error: %v", err)
	}
	// Missing file error must not leak host path either.
	_, err = svc.ReadFile(context.Background(), "tenant-a", "alice", "/home/desktop/work/bot1/run1/missing.txt")
	if err == nil || strings.Contains(err.Error(), homeVol) {
		t.Fatalf("missing file error leaked host path or was nil: %v", err)
	}
}

func TestWorkspaceReapSkipsActiveBackgroundProcs(t *testing.T) {
	h := &fakeHost{desktop: "stopped", work: "running", workImage: "sha256:state1"}
	svc := h.service(t)
	now := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	svc.Now = func() time.Time { return now }
	work := workspaceName("tenant", "alice")
	psLine := work + "\ttenant\talice"
	base := h.run
	svc.Run = func(ctx context.Context, a ...string) (string, error) {
		if a[0] == "ps" {
			return psLine, nil
		}
		if a[0] == "top" {
			return "PID COMM ARGS\n1 sh sh -c trap 'exit 0' TERM INT; sleep infinity & wait\n42 python3 python3 build.py\n", nil
		}
		return base(ctx, a...)
	}
	svc.reapWorkspaces(context.Background(), 15*time.Minute)
	now = now.Add(20 * time.Minute)
	svc.reapWorkspaces(context.Background(), 15*time.Minute)
	if h.work != "running" {
		t.Fatal("workspace with active background process was stopped")
	}
}

func TestSyncDirtySleepingVolumesFlushesWithoutWaking(t *testing.T) {
	running := false
	syncCalls := 0
	svc := &Service{
		Stage2Sleep: true,
		Run: func(ctx context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				if running {
					return "true\n", nil
				}
				return "false\n", nil
			}
			t.Fatalf("unexpected docker call: %v", args)
			return "", nil
		},
		VolumeSync: func(ctx context.Context, meta SleepMeta, mounts []desktop.Mount) (VolumeSyncResult, error) {
			syncCalls++
			return VolumeSyncResult{Generation: "gen-1", Volumes: append([]string(nil), sleepVolumeNames...)}, nil
		},
	}

	svc.markVolumeDirty("tenant-a", "alice")
	// Running desktop defers sync to its own sleep path.
	running = true
	svc.syncDirtySleepingVolumes(context.Background())
	if syncCalls != 0 {
		t.Fatalf("expected 0 sync calls while desktop running, got %d", syncCalls)
	}
	// Sleeping desktop flushes offline dirty volume once without starting container.
	running = false
	svc.syncDirtySleepingVolumes(context.Background())
	if syncCalls != 1 {
		t.Fatalf("expected 1 sync call while desktop sleeping, got %d", syncCalls)
	}
	if got := svc.volumeSyncedVersion("tenant-a", "alice"); got != 1 {
		t.Fatalf("expected synced version 1, got %d", got)
	}
	// Second pass with no new writes is a no-op.
	svc.syncDirtySleepingVolumes(context.Background())
	if syncCalls != 1 {
		t.Fatalf("expected no extra sync call when clean, got %d", syncCalls)
	}
}

func TestOpenDeliverableStreamAndProcGuardPrecision(t *testing.T) {
	svc, _, _ := setupVolumeTestService(t)
	ctx := context.Background()
	target := "/home/desktop/work/bot1/run1/stream.bin"
	content := strings.Repeat("STREAMDATA", 1024)
	if _, err := svc.WriteFile(ctx, "tenant-a", "alice", target, content); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	rc, size, err := svc.OpenDeliverableStream(ctx, "tenant-a", "alice", target)
	if err != nil {
		t.Fatalf("OpenDeliverableStream: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil || int64(len(got)) != size || string(got) != content {
		t.Fatalf("stream mismatch: size=%d len=%d err=%v", size, len(got), err)
	}
	// Directory must be rejected with ErrInvalid.
	if _, _, err := svc.OpenDeliverableStream(ctx, "tenant-a", "alice", "/home/desktop/work/bot1/run1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on dir stream, got %v", err)
	}
	// Non-PID-1 user shell mentioning "sleep infinity" must count as active.
	procSvc := &Service{
		Run: func(ctx context.Context, args ...string) (string, error) {
			return "PID COMM ARGS\n1 sh sh -c " + workspaceHold + "\n12 sh sh -c sleep infinity & build\n", nil
		},
	}
	active, n, err := procSvc.workspaceHasActiveProcs(ctx, "maclaw-work-test")
	if err != nil || !active || n != 1 {
		t.Fatalf("expected 1 active user shell, got active=%v n=%d err=%v", active, n, err)
	}
}
