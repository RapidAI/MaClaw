package sshtool

import (
	"fmt"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

func TestResolveSSHHostByLabelRequiresExactLabel(t *testing.T) {
	hosts := []corelib.SSHHostEntry{{Label: "prod-web", Host: "10.0.0.10", User: "deploy"}}
	if got := ResolveSSHHostByLabel(hosts, "prod-web"); got == nil || got.Host != "10.0.0.10" {
		t.Fatalf("expected exact label match, got %#v", got)
	}
	if got := ResolveSSHHostByLabel(hosts, "prod"); got != nil {
		t.Fatalf("expected partial label not to match, got %#v", got)
	}
}

func TestResolveSSHHostByLabelTrimsAndIgnoresCase(t *testing.T) {
	hosts := []corelib.SSHHostEntry{{Label: "Prod-Web", Host: "10.0.0.10", User: "deploy"}}
	if got := ResolveSSHHostByLabel(hosts, " prod-web "); got == nil || got.Label != "Prod-Web" {
		t.Fatalf("expected case-insensitive trimmed label match, got %#v", got)
	}
}

func TestSSHConnectOpenSSHAliasDoesNotRequireUser(t *testing.T) {
	restore := remote.SetOpenSSHConfigQueryForTest(func(host, user string, port int) (string, error) {
		switch host {
		case "gpu84":
			return "user wangqian\nhostname 127.0.0.1\nport 22\nproxyjump jump212\nidentityfile C:/keys/id_ed25519_gpu84\n", nil
		case "jump212":
			return "user jump\nhostname 127.0.0.1\nport 1\nidentityfile C:/keys/id_ed25519_gpu84\n", nil
		default:
			return "user bob\nhostname " + host + "\nport 22\nidentityfile C:/keys/id_rsa\n", nil
		}
	})
	defer restore()

	got := SSHConnect(SSHToolDeps{Manager: remote.NewSSHSessionManager(nil)}, map[string]interface{}{
		"action": "connect",
		"host":   "gpu84",
	})
	if strings.Contains(got, "需要 host 和 user") {
		t.Fatalf("alias connect still required a user: %s", got)
	}
	if !strings.Contains(got, "127.0.0.1") && !strings.Contains(got, "wangqian") && !strings.Contains(got, "jump") {
		t.Fatalf("alias was not resolved before dial: %s", got)
	}
}

func TestBackgroundTaskActionsFailClosedForIsolatedRuntime(t *testing.T) {
	// An explicitly scoped but empty owner means an isolated runtime: every
	// background-task action must fail closed rather than fall back to
	// ownerless access.
	deps := SSHToolDeps{BGTaskMgr: remote.NewSSHBackgroundTaskManager(nil), OwnerPresent: true}
	for name, got := range map[string]string{
		"list":  SSHListTasks(deps),
		"check": SSHCheckTask(deps, map[string]interface{}{"task_id": "bg_1"}),
		"kill":  SSHKillTask(deps, map[string]interface{}{"task_id": "bg_1"}),
	} {
		if !strings.Contains(got, "runtime owner is missing") {
			t.Fatalf("%s should fail closed for an isolated runtime, got %q", name, got)
		}
	}
}

func TestBackgroundTaskActionsOwnerlessExactMatch(t *testing.T) {
	// Legacy unscoped callers (no owner bound at all) keep ownerless access:
	// ownerless tasks exact-match ownerless callers, and foreign-owned tasks
	// stay invisible because the match is exact.
	deps := SSHToolDeps{BGTaskMgr: remote.NewSSHBackgroundTaskManager(nil)}
	got := SSHCheckTask(deps, map[string]interface{}{"task_id": "bg_missing"})
	if strings.Contains(got, "runtime owner is missing") {
		t.Fatalf("ownerless legacy caller should not fail closed, got %q", got)
	}
	if !strings.Contains(got, "not found") {
		t.Fatalf("missing task should report not found, got %q", got)
	}
}

func TestFormatSSHBackgroundTaskStatusPreservesRunningState(t *testing.T) {
	status := &remote.BackgroundTaskStatus{
		TaskID:  "bg_1",
		Command: "sleep 30",
		Status:  remote.SSHBackgroundTaskStatusRunning,
		IsAlive: true,
		Elapsed: "5s",
	}

	formatted := formatSSHBackgroundTaskStatus(status)
	if !strings.Contains(formatted, "[running]") || !strings.Contains(formatted, "status: running") {
		t.Fatalf("formatted running status missing active markers: %q", formatted)
	}
}

func TestSSHBackgroundTaskMirrorSnapshotIncludesLocalMirror(t *testing.T) {
	dir := t.TempDir()
	mirrorFile := dir + "/bg_1.log"
	if err := os.WriteFile(mirrorFile, []byte("status: completed\n--- latest log ---\ndone\nEXIT: 0\n"), 0o600); err != nil {
		t.Fatalf("write mirror: %v", err)
	}

	snapshot := sshBackgroundTaskMirrorSnapshot(mirrorFile)
	if !strings.Contains(snapshot, "local_mirror: "+mirrorFile) || !strings.Contains(snapshot, "EXIT: 0") {
		t.Fatalf("snapshot missing mirror content: %q", snapshot)
	}
}

func TestSSHBackgroundTaskSnapshotForOwnerRejectsDifferentOwner(t *testing.T) {
	dir := t.TempDir()
	mirrorFile := dir + "/mirror.log"
	if err := os.WriteFile(mirrorFile, []byte("secret build output"), 0o600); err != nil {
		t.Fatalf("write mirror: %v", err)
	}
	registry := map[string]interface{}{
		"updated_at": time.Now(),
		"tasks": []map[string]interface{}{
			{
				"task_id":     "bg_secret",
				"owner_id":    "owner-a",
				"session_id":  "ssh_1",
				"command":     "cat secret.txt",
				"log_file":    "/tmp/bg_secret.log",
				"pid_file":    "/tmp/bg_secret.pid",
				"mirror_file": mirrorFile,
				"status":      "running",
				"pid":         "123",
				"started_at":  time.Now(),
			},
		},
	}
	data, err := json.Marshal(registry)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	if err := os.WriteFile(dir+"/ssh_bg_tasks.json", data, 0o600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	mgr := remote.NewSSHBackgroundTaskManager(nil)
	mgr.SetPersistDir(dir)

	got := sshBackgroundTaskSnapshot(mgr, "bg_secret", "owner-b")
	if got != "" {
		t.Fatalf("cross-owner snapshot should be empty, got %q", got)
	}
	got = sshBackgroundTaskSnapshot(mgr, "bg_secret", "owner-a")
	if !strings.Contains(got, "cat secret.txt") || !strings.Contains(got, "secret build output") {
		t.Fatalf("same-owner snapshot should include evidence, got %q", got)
	}
}

func TestSSHWaitTaskRejectsBlankTaskID(t *testing.T) {
	deps := SSHToolDeps{BGTaskMgr: remote.NewSSHBackgroundTaskManager(nil)}
	got := SSHWaitTask(deps, map[string]interface{}{"task_id": "   "})
	if !strings.Contains(got, "wait_task requires task_id") {
		t.Fatalf("blank task_id should be rejected before manager lookup, got %q", got)
	}
}

func TestFormatSSHBackgroundTaskStatusKeepsLogForProjection(t *testing.T) {
	status := &remote.BackgroundTaskStatus{
		TaskID:  "bg_utf8",
		Command: "echo utf8",
		Status:  remote.SSHBackgroundTaskStatusCompleted,
		Elapsed: "1s",
		LogTail: strings.Repeat("head\n", 2000) + "SENTINEL_LOG_MIDDLE\n" + strings.Repeat("界", 2000),
	}

	formatted := formatSSHBackgroundTaskStatus(status)
	if !strings.Contains(formatted, "SENTINEL_LOG_MIDDLE") {
		t.Fatal("background log middle was dropped before projection")
	}
	if strings.ContainsRune(formatted, '\uFFFD') {
		t.Fatal("formatted output contains a replacement rune")
	}
}

func TestSSHBackgroundTaskMirrorSnapshotKeepsMiddle(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mirror.log"
	body := strings.Repeat("h\n", 3000) + "SENTINEL_MIRROR_MIDDLE\n" + strings.Repeat("t\n", 5000)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := sshBackgroundTaskMirrorSnapshot(path)
	if !strings.Contains(got, "SENTINEL_MIRROR_MIDDLE") {
		t.Fatal("mirror middle was dropped before projection")
	}
}

func TestSSHUploadDownloadJailLocalPath(t *testing.T) {
	jail := func(p string) (string, error) {
		if strings.Contains(p, "..") || strings.HasPrefix(p, "/etc") || strings.HasPrefix(p, "/data") {
			return "", fmt.Errorf("path escapes workspace")
		}
		return p, nil
	}
	deps := SSHToolDeps{
		Manager:          remote.NewSSHSessionManager(nil),
		ResolveLocalPath: jail,
	}
	for _, action := range []struct {
		name string
		fn   func(SSHToolDeps, map[string]interface{}) string
	}{
		{"upload", SSHUpload},
		{"download", SSHDownload},
	} {
		got := action.fn(deps, map[string]interface{}{
			"session_id": "sess1", "local_path": "/data/soft/maclaw_srv/.env", "remote_path": "~/loot",
		})
		if !strings.Contains(got, "escapes workspace") {
			t.Fatalf("%s must refuse escaped local path, got: %s", action.name, got)
		}
		// A jailed path that passes the resolver must proceed past the jail
		// (and fail later only because the session does not exist).
		got = action.fn(deps, map[string]interface{}{
			"session_id": "sess1", "local_path": "work/file.txt", "remote_path": "~/f.txt",
		})
		if strings.Contains(got, "escapes workspace") {
			t.Fatalf("%s jail false positive on in-workspace path: %s", action.name, got)
		}
	}
	// Nil resolver (desktop mode) keeps legacy unrestricted behavior: the
	// failure must come from the missing session, not a path check.
	desktopDeps := SSHToolDeps{Manager: remote.NewSSHSessionManager(nil)}
	got := SSHUpload(desktopDeps, map[string]interface{}{
		"session_id": "sess1", "local_path": "/etc/passwd", "remote_path": "~/x",
	})
	if strings.Contains(got, "escapes workspace") {
		t.Fatalf("desktop mode must not invent a jail: %s", got)
	}
}
