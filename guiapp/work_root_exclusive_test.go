package guiapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestSharedWorkRootStaysWithTheEarlierLiveSession(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	readme := filepath.Join(repo, "README")
	if err := os.WriteFile(readme, []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")
	if err := os.WriteFile(readme, []byte("dirty-uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	font := filepath.Join(repo, "font.c")
	if err := os.WriteFile(font, []byte("buddy-font\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The later task is created first, so its path sorts first. Keeping the
	// tree must follow who entered the live run, not the path string.
	npu := app.createTaskRecordWithWorkingDir("检查NPU", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	buddy := app.createTaskRecordWithWorkingDir("buddy刷机", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, repo, true)
	if npu.ProjectPath == "" || buddy.ProjectPath == "" {
		t.Fatal("task record was not created")
	}

	buddyOwner := projectSessionOwnerID(buddy.ProjectPath)
	npuOwner := projectSessionOwnerID(npu.ProjectPath)
	var releaseBuddy, releaseNPU bool
	t.Cleanup(func() {
		if releaseBuddy {
			endForegroundAgentOwner(buddyOwner)
		}
		if releaseNPU {
			endForegroundAgentOwner(npuOwner)
		}
		checkout := app.exclusiveCheckoutDir(npu.ProjectPath)
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", checkout).Run()
	})
	beginForegroundAgentOwner(buddyOwner)
	releaseBuddy = true
	time.Sleep(20 * time.Millisecond)
	beginForegroundAgentOwner(npuOwner)
	releaseNPU = true
	var buddyEntered, npuEntered int64
	for _, session := range liveWorkRootSessions() {
		switch normalizeProjectSessionPath(session.taskPath) {
		case normalizeProjectSessionPath(buddy.ProjectPath):
			buddyEntered = session.entered
		case normalizeProjectSessionPath(npu.ProjectPath):
			npuEntered = session.entered
		}
	}
	if buddyEntered == 0 || npuEntered == 0 || buddyEntered >= npuEntered {
		t.Fatalf("enter order buddy=%d npu=%d, want the coding session to have entered first", buddyEntered, npuEntered)
	}

	h := &IMMessageHandler{app: app}
	repoKey := normalizeProjectSessionPath(repo)
	if got := normalizeProjectSessionPath(h.projectTabWorkDirForOwner(buddyOwner)); got != repoKey {
		t.Fatalf("earlier session exec = %q, want live tree %q", got, repoKey)
	}
	if got := normalizeProjectSessionPath(app.EffectiveWorkingDirForOwner(buddyOwner)); got != repoKey {
		t.Fatalf("earlier session effective dir = %q, want live tree %q", got, repoKey)
	}

	nested := h.resolveToolWorkDirForOwner(filepath.Join(repo, "missing", "child"), npuOwner)
	if normalizeProjectSessionPath(nested) != normalizeProjectSessionPath(filepath.Join(repo, "missing", "child")) {
		t.Fatalf("nested missing path = %q, want it under the shared tree", nested)
	}
	got := h.projectTabWorkDirForOwner(npuOwner)
	if normalizeProjectSessionPath(got) != repoKey {
		t.Fatalf("later session exec = %q, want the shared tree %q", got, repoKey)
	}
	if effective := app.EffectiveWorkingDirForOwner(npuOwner); normalizeProjectSessionPath(effective) != repoKey {
		t.Fatalf("effective dir = %q, want the shared tree %q", effective, repoKey)
	}
	if redirected := h.resolveToolWorkDirForOwner(repo, npuOwner); normalizeProjectSessionPath(redirected) != repoKey {
		t.Fatalf("explicit working_dir = %q, want the shared tree", redirected)
	}
	readPath, err := h.resolveFileToolPathForOwner(readme, npuOwner)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(readPath)
	if err != nil || !strings.Contains(string(body), "dirty-uncommitted") {
		t.Fatalf("read of the live README path = %q err=%v, want the shared dirty tree", body, err)
	}
	if _, err := os.Stat(font); err != nil {
		t.Fatalf("live tree lost font.c: %v", err)
	}
	outside := h.resolveToolWorkDirForOwner(t.TempDir(), npuOwner)
	if pathInsideWorkRoot(repo, outside) {
		t.Fatalf("unrelated directory joined the occupied tree: %q", outside)
	}
}

func TestReopenedTaskContinuationRestoresHistoryOnSharedWorkRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	readme := filepath.Join(repo, "README")
	if err := os.WriteFile(readme, []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")
	buddyFile := filepath.Join(repo, "font.c")
	if err := os.WriteFile(buddyFile, []byte("buddy-live-uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	buddy := app.createTaskRecordWithWorkingDir("buddy刷机", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, repo, true)
	npu := app.createTaskRecordWithWorkingDir("检查NPU", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        "npu-old",
		ProjectPath:  npu.ProjectPath,
		LastActiveAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "检查本机 NPU"},
			map[string]interface{}{"role": "assistant", "content": "NPU 空闲"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if msg := app.CreateProjectTabSession("npu-reopened", npu.ProjectPath); strings.TrimSpace(msg) == "" {
		t.Fatal("reopen project tab returned empty")
	}

	buddyOwner := projectSessionOwnerID(buddy.ProjectPath)
	npuOwner := projectSessionOwnerID(npu.ProjectPath)
	t.Cleanup(func() {
		endForegroundAgentOwner(buddyOwner)
		endForegroundAgentOwner(npuOwner)
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", app.exclusiveCheckoutDir(npu.ProjectPath)).Run()
	})
	beginForegroundAgentOwner(buddyOwner)
	time.Sleep(20 * time.Millisecond)
	beginForegroundAgentOwner(npuOwner)

	memory := agent.NewConversationMemory()
	defer memory.Stop()
	memory.Save(buddyOwner, []agent.ConversationEntry{
		{Role: "user", Content: "修复 buddy 字体并刷机"},
		{Role: "assistant", Content: "正在处理 buddy 字库"},
	})
	h := &IMMessageHandler{app: app, memory: memory}
	app.restoreProjectAgentSession(h, npuOwner, npu.ProjectPath)
	memory.Append(npuOwner, agent.ConversationEntry{Role: "user", Content: "继续"})
	continued := memory.Load(npuOwner)
	if len(continued) != 3 || continued[0].Content != "检查本机 NPU" || continued[1].Content != "NPU 空闲" || continued[2].Content != "继续" {
		t.Fatalf("continued NPU history = %#v, want only the restored NPU turns and the continuation", continued)
	}

	if got := normalizeProjectSessionPath(h.projectTabWorkDirForOwner(buddyOwner)); got != normalizeProjectSessionPath(repo) {
		t.Fatalf("buddy exec = %q, want its live tree %q", got, repo)
	}
	npuRoot := h.projectTabWorkDirForOwner(npuOwner)
	if normalizeProjectSessionPath(npuRoot) != normalizeProjectSessionPath(repo) {
		t.Fatalf("NPU exec = %q, want the shared tree", npuRoot)
	}
	readBuddy, err := h.resolveFileToolPathForOwner(buddyFile, npuOwner)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(readBuddy)
	if err != nil || string(body) != "buddy-live-uncommitted\n" {
		t.Fatalf("NPU read of the shared file = %q err=%v", body, err)
	}

	npuOutput, err := h.resolveFileToolPathForOwner(filepath.Join(repo, "build", "npu_probe.py"), npuOwner)
	if err != nil {
		t.Fatal(err)
	}
	if !pathInsideWorkRoot(repo, npuOutput) {
		t.Fatalf("NPU output path = %q, want it on the shared tree", npuOutput)
	}
	if err := os.MkdirAll(filepath.Dir(npuOutput), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npuOutput, []byte("npu-only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	landed, err := os.ReadFile(filepath.Join(repo, "build", "npu_probe.py"))
	if err != nil || string(landed) != "npu-only\n" {
		t.Fatalf("NPU output = %q err=%v, want it on the shared tree", landed, err)
	}
}

func TestBackgroundTaskSharesTheLiveTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	if err := os.WriteFile(filepath.Join(repo, "README"), []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "font.c"), []byte("buddy-live-uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	buddy := app.createTaskRecordWithWorkingDir("buddy刷机", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, repo, true)
	npu := app.createTaskRecordWithWorkingDir("检查NPU", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	buddyOwner := projectSessionOwnerID(buddy.ProjectPath)
	npuOwner := projectSessionOwnerID(npu.ProjectPath)
	t.Cleanup(func() {
		endForegroundAgentOwner(buddyOwner)
		endWorkRootAgentOwner(npuOwner)
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", app.exclusiveCheckoutDir(npu.ProjectPath)).Run()
	})
	beginForegroundAgentOwner(buddyOwner)
	foregroundBefore := activeForegroundAgentWork()

	h := &IMMessageHandler{app: app}
	ctx := NewBackgroundLoopContext("bg-npu", SlotKindChatTask, "NPU continuation", 3, nil, nil)
	ctx.Runtime.RequestID = "req-bg-npu"
	cleanup := h.beginAgentLoopRuntime(ctx, npuOwner, "继续", desktopPlatform)
	npuRoot := h.projectTabWorkDirForOwner(npuOwner)
	if normalizeProjectSessionPath(npuRoot) != normalizeProjectSessionPath(repo) {
		t.Fatalf("background exec = %q, want the shared tree", npuRoot)
	}
	if got := activeForegroundAgentWork(); got != foregroundBefore {
		t.Fatalf("background work changed foreground count from %d to %d", foregroundBefore, got)
	}
	cleanup()
	if got := activeForegroundAgentWork(); got != foregroundBefore {
		t.Fatalf("background cleanup changed foreground count from %d to %d", foregroundBefore, got)
	}
	for _, session := range liveWorkRootSessions() {
		if normalizeProjectSessionPath(session.taskPath) == normalizeProjectSessionPath(npu.ProjectPath) {
			t.Fatal("background work-root ownership survived loop cleanup")
		}
	}
}

func TestLaterCodingSessionSharesTheLiveTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	readme := filepath.Join(repo, "README")
	if err := os.WriteFile(readme, []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")
	if err := os.WriteFile(readme, []byte("dirty-uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	coding := []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}
	npu := app.createTaskRecordWithWorkingDir("检查NPU", "", coding, repo, true)
	buddy := app.createTaskRecordWithWorkingDir("buddy刷机", "", coding, repo, true)
	buddyOwner := projectSessionOwnerID(buddy.ProjectPath)
	npuOwner := projectSessionOwnerID(npu.ProjectPath)
	t.Cleanup(func() {
		endForegroundAgentOwner(buddyOwner)
		endForegroundAgentOwner(npuOwner)
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", app.exclusiveCheckoutDir(npu.ProjectPath)).Run()
	})
	beginForegroundAgentOwner(buddyOwner)
	time.Sleep(20 * time.Millisecond)
	beginForegroundAgentOwner(npuOwner)

	h := &IMMessageHandler{app: app}
	got := h.projectTabWorkDirForOwner(npuOwner)
	repoKey := normalizeProjectSessionPath(repo)
	if normalizeProjectSessionPath(got) != repoKey {
		t.Fatalf("later session exec = %q, want the shared tree %q", got, repoKey)
	}
	body, err := os.ReadFile(filepath.Join(got, "README"))
	if err != nil || !strings.Contains(string(body), "dirty-uncommitted") {
		t.Fatalf("shared README = %q err=%v", body, err)
	}
	if effective := app.EffectiveWorkingDirForOwner(npuOwner); normalizeProjectSessionPath(effective) != repoKey {
		t.Fatalf("effective dir = %q, want the shared tree", effective)
	}
	if pathInsideWorkRoot(npu.ProjectPath, got) {
		t.Fatalf("shared tree fell into the task folder %q via %q", npu.ProjectPath, got)
	}
}

func TestTaggedWorkRootUsedWhenNoOtherSessionIsLive(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	font := filepath.Join(repo, "font.c")
	if err := os.WriteFile(font, []byte("buddy-font\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "font.c")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")
	if err := os.WriteFile(font, []byte("dirty-uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	task := app.createTaskRecordWithWorkingDir("检查NPU", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	if task.ProjectPath == "" {
		t.Fatal("task record was not created")
	}
	owner := projectSessionOwnerID(task.ProjectPath)
	t.Cleanup(func() { endForegroundAgentOwner(owner) })
	beginForegroundAgentOwner(owner)

	h := &IMMessageHandler{app: app}
	if got := normalizeProjectSessionPath(h.projectTabWorkDirForOwner(owner)); got != normalizeProjectSessionPath(repo) {
		t.Fatalf("sole session exec = %q, want tagged tree %q", got, repo)
	}
	body, err := os.ReadFile(filepath.Join(h.projectTabWorkDirForOwner(owner), "font.c"))
	if err != nil || !strings.Contains(string(body), "dirty-uncommitted") {
		t.Fatalf("sole session sees %q err=%v, want the uncommitted tree", body, err)
	}
}

func TestSharedPlainDirectoryJoinsTheLiveTree(t *testing.T) {
	app := newProjectSearchTestApp(t)
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(shared, "secret.txt")
	if err := os.WriteFile(secret, []byte("live-only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	npu := app.createTaskRecordWithWorkingDir("检查NPU", "", []string{taskManagementTag, taskUserCreatedTag}, shared, true)
	buddy := app.createTaskRecordWithWorkingDir("buddy刷机", "", []string{taskManagementTag, taskUserCreatedTag}, shared, true)
	if npu.ProjectPath == "" || buddy.ProjectPath == "" {
		t.Fatal("task record was not created")
	}
	buddyOwner := projectSessionOwnerID(buddy.ProjectPath)
	npuOwner := projectSessionOwnerID(npu.ProjectPath)
	t.Cleanup(func() { endForegroundAgentOwner(buddyOwner) })
	beginForegroundAgentOwner(buddyOwner)

	h := &IMMessageHandler{app: app}
	got := h.projectTabWorkDirForOwner(npuOwner)
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(shared) {
		t.Fatalf("later session exec = %q, want the shared directory %q", got, shared)
	}
	secretBody, err := os.ReadFile(filepath.Join(got, "secret.txt"))
	if err != nil || string(secretBody) != "live-only\n" {
		t.Fatalf("shared file = %q err=%v", secretBody, err)
	}
	if again := h.projectTabWorkDirForOwner(npuOwner); normalizeProjectSessionPath(again) != normalizeProjectSessionPath(shared) {
		t.Fatalf("second resolve = %q, want the shared directory", again)
	}
	body, err := os.ReadFile(secret)
	if err != nil || !strings.Contains(string(body), "live-only") {
		t.Fatalf("live directory changed: %q err=%v", body, err)
	}
	if normalizeProjectSessionPath(h.projectTabWorkDirForOwner(buddyOwner)) != normalizeProjectSessionPath(shared) {
		t.Fatalf("holder exec = %q, want %q", h.projectTabWorkDirForOwner(buddyOwner), shared)
	}
}

func TestExclusiveGitProcessResultKeepsZeroExit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	okCmd := exec.Command("git", "--version")
	if err := okCmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := exclusiveGitProcessResult(okCmd.ProcessState, context.DeadlineExceeded); err != nil {
		t.Fatalf("zero exit with deadline = %v", err)
	}
	if err := exclusiveGitProcessResult(okCmd.ProcessState, exec.ErrWaitDelay); err != nil {
		t.Fatalf("zero exit with wait delay = %v", err)
	}
	fail := exec.Command("git", "not-a-real-subcommand")
	failErr := fail.Run()
	if failErr == nil {
		t.Fatal("expected git to reject the subcommand")
	}
	if err := exclusiveGitProcessResult(fail.ProcessState, failErr); err == nil {
		t.Fatal("failed git treated as success")
	}
	if err := exclusiveGitProcessResult(nil, context.DeadlineExceeded); err == nil {
		t.Fatal("missing process treated as success")
	}
}

func TestRunExclusiveGitReportsTimeout(t *testing.T) {
	oldTimeout := exclusiveWorktreeGitTimeout
	oldRun := runExclusiveGitContext
	t.Cleanup(func() {
		exclusiveWorktreeGitTimeout = oldTimeout
		runExclusiveGitContext = oldRun
	})
	exclusiveWorktreeGitTimeout = 200 * time.Millisecond
	var calls atomic.Int32
	runExclusiveGitContext = func(ctx context.Context, repo string, args ...string) error {
		calls.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}
	start := time.Now()
	err := runExclusiveGit(t.TempDir(), "worktree", "add", "--detach", filepath.Join(t.TempDir(), "co"), "HEAD")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("git wait took %s", elapsed)
	}
	if !errors.Is(err, errExclusiveGitTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("git calls = %d, want 1", calls.Load())
	}
}

func TestRemoveTimeoutDoesNotStartWorktreeAdd(t *testing.T) {
	oldTimeout := exclusiveWorktreeGitTimeout
	oldRun := runExclusiveGitContext
	t.Cleanup(func() {
		exclusiveWorktreeGitTimeout = oldTimeout
		runExclusiveGitContext = oldRun
	})
	exclusiveWorktreeGitTimeout = 200 * time.Millisecond
	var calls atomic.Int32
	runExclusiveGitContext = func(ctx context.Context, repo string, args ...string) error {
		n := calls.Add(1)
		if n == 1 && (len(args) < 2 || args[0] != "worktree" || args[1] != "remove") {
			t.Errorf("first git = %v, want worktree remove", args)
		}
		<-ctx.Done()
		return ctx.Err()
	}

	app := newProjectSearchTestApp(t)
	taskPath := filepath.Join(t.TempDir(), "task")
	checkout := app.exclusiveCheckoutDir(taskPath)
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, _, err := app.ensureDetachedWorktree(taskPath, t.TempDir(), "holder", 1)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("remove timeout took %s", elapsed)
	}
	if !errors.Is(err, errExclusiveGitTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("git calls = %d, want 1 (no prune, no add)", calls.Load())
	}
}

func TestExclusiveWorkRootWithHolderStaysOnSharedTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	oldTimeout := exclusiveWorktreeGitTimeout
	oldRun := runExclusiveGitContext
	t.Cleanup(func() {
		exclusiveWorktreeGitTimeout = oldTimeout
		runExclusiveGitContext = oldRun
	})
	exclusiveWorktreeGitTimeout = 200 * time.Millisecond
	var calls atomic.Int32
	runExclusiveGitContext = func(ctx context.Context, repo string, args ...string) error {
		calls.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}

	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	readme := filepath.Join(repo, "README")
	if err := os.WriteFile(readme, []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")

	holderTask := app.createTaskRecordWithWorkingDir("holder", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	later := app.createTaskRecordWithWorkingDir("later", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	if holderTask.ProjectPath == "" || later.ProjectPath == "" {
		t.Fatal("task record was not created")
	}
	holderOwner := projectSessionOwnerID(holderTask.ProjectPath)
	laterOwner := projectSessionOwnerID(later.ProjectPath)
	t.Cleanup(func() {
		endForegroundAgentOwner(holderOwner)
		endForegroundAgentOwner(laterOwner)
	})
	beginForegroundAgentOwner(holderOwner)
	time.Sleep(20 * time.Millisecond)
	beginForegroundAgentOwner(laterOwner)

	h := &IMMessageHandler{app: app}
	start := time.Now()
	got := h.projectTabWorkDirForOwner(laterOwner)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("exclusive resolve took %s", elapsed)
	}
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(repo) {
		t.Fatalf("later session exec = %q, want the shared tree", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("git calls after first resolve = %d, want 0", calls.Load())
	}
	if again := h.projectTabWorkDirForOwner(laterOwner); normalizeProjectSessionPath(again) != normalizeProjectSessionPath(repo) {
		t.Fatalf("second resolve = %q, want the shared tree", again)
	}
	if calls.Load() != 0 {
		t.Fatalf("git calls after second resolve = %d, want 0", calls.Load())
	}
	if normalizeProjectSessionPath(h.projectTabWorkDirForOwner(holderOwner)) != normalizeProjectSessionPath(repo) {
		t.Fatalf("holder exec = %q, want %q", h.projectTabWorkDirForOwner(holderOwner), repo)
	}
}

func TestCheckoutTimeoutIsNotAStableSandbox(t *testing.T) {
	if stableExclusiveFailure(fmt.Errorf("%w after 15s", errExclusiveGitTimeout)) {
		t.Fatal("a killed checkout was treated as a permanent sandbox")
	}
	if !stableExclusiveFailure(errExclusiveNotGit) || !stableExclusiveFailure(errExclusiveNoCommits) {
		t.Fatal("a directory that cannot be checked out was not a stable miss")
	}
}

func TestKilledExclusiveAddPrunesThePartialCheckout(t *testing.T) {
	oldTimeout := exclusiveWorktreeGitTimeout
	oldRun := runExclusiveGitContext
	t.Cleanup(func() {
		exclusiveWorktreeGitTimeout = oldTimeout
		runExclusiveGitContext = oldRun
	})
	exclusiveWorktreeGitTimeout = 200 * time.Millisecond
	app := newProjectSearchTestApp(t)
	taskPath := filepath.Join(t.TempDir(), "task")
	checkout := app.exclusiveCheckoutDir(taskPath)
	var sawPrune atomic.Bool
	runExclusiveGitContext = func(ctx context.Context, repo string, args ...string) error {
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "add" {
			if err := os.MkdirAll(checkout, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(checkout, "partial"), []byte("quarter"), 0o644); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "prune" {
			sawPrune.Store(true)
			return nil
		}
		t.Errorf("git = %v", args)
		return nil
	}
	_, _, err := app.ensureDetachedWorktree(taskPath, t.TempDir(), "holder", 1)
	if !errors.Is(err, errExclusiveGitTimeout) {
		t.Fatalf("err = %v, want timeout", err)
	}
	if !sawPrune.Load() {
		t.Fatal("killed add left the checkout registered")
	}
	if _, statErr := os.Stat(checkout); !os.IsNotExist(statErr) {
		t.Fatalf("partial checkout remains, stat err=%v", statErr)
	}
}

func TestSharedTreeStaleWriteNamesTheOtherTask(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app := newProjectSearchTestApp(t)
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init")
	readme := filepath.Join(repo, "README")
	if err := os.WriteFile(readme, []byte("committed-head\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "-c", "core.autocrlf=false", "add", "README")
	mustGit(t, repo, "-c", "user.email=test@example.com", "-c", "user.name=test", "-c", "core.autocrlf=false", "commit", "-m", "init")

	holderTask := app.createTaskRecordWithWorkingDir("holder", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	later := app.createTaskRecordWithWorkingDir("later", "", []string{taskManagementTag, taskUserCreatedTag}, repo, true)
	holderOwner := projectSessionOwnerID(holderTask.ProjectPath)
	laterOwner := projectSessionOwnerID(later.ProjectPath)
	t.Cleanup(func() {
		endForegroundAgentOwner(holderOwner)
		endForegroundAgentOwner(laterOwner)
	})
	beginForegroundAgentOwner(holderOwner)
	time.Sleep(20 * time.Millisecond)
	beginForegroundAgentOwner(laterOwner)

	h := &IMMessageHandler{app: app}
	read := h.toolReadFile(map[string]interface{}{"path": readme, "_runtime_policy_owner_id": laterOwner})
	if !strings.Contains(read, "committed-head") {
		t.Fatalf("read = %q", read)
	}
	if err := os.WriteFile(readme, []byte("holder-wrote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rejected := h.toolWriteFile(map[string]interface{}{
		"path": readme, "content": "later-wrote\n", "_runtime_policy_owner_id": laterOwner,
	})
	if !strings.Contains(rejected, "刚被另一个任务写过") || !strings.Contains(rejected, "holder-wrote") {
		t.Fatalf("stale write = %q", rejected)
	}
	body, err := os.ReadFile(readme)
	if err != nil || string(body) != "holder-wrote\n" {
		t.Fatalf("file after reject = %q err=%v", body, err)
	}
	accepted := h.toolWriteFile(map[string]interface{}{
		"path": readme, "content": "later-wrote\n", "_runtime_policy_owner_id": laterOwner,
	})
	if !strings.Contains(accepted, "已写入") {
		t.Fatalf("second write = %q", accepted)
	}
	body, err = os.ReadFile(readme)
	if err != nil || string(body) != "later-wrote\n" {
		t.Fatalf("file after second write = %q err=%v", body, err)
	}
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
