package guiapp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func TestDuplicateTaskForksConfigAndConversation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "worktree")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.CreateTaskWithMode("调研报告", workingDir, "coding_dev")
	if source.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty path")
	}
	app.RenameTask(source.ProjectPath, "调研报告")

	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr
	handler.memory.Save(projectSessionOwnerID(source.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "上一轮问题"},
		{Role: "assistant", Content: "上一轮回答"},
	})
	workbench := stickyCodingWorkbenchMemory{
		Kind:                  "local",
		ProjectPath:           workingDir,
		LastUserText:          "上一轮问题",
		LastSummary:           "上一轮回答",
		SessionPlan:           "把报告写完",
		TurnCount:             3,
		SessionPermissionMode: "workspace",
		PlanMode:              "approve",
		RoutePref:             "reasoning",
		WorktreeMode:          "off",
	}
	raw, err := json.Marshal(workbench)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.ProjectPath, stickyCodingMemoryFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if copied.ProjectPath == "" || copied.ProjectPath == source.ProjectPath {
		t.Fatalf("copy path = %q, source = %q", copied.ProjectPath, source.ProjectPath)
	}
	if copied.Name != "（副本）调研报告" {
		t.Fatalf("copy name = %q", copied.Name)
	}
	if copied.WorkingDir != filepath.Clean(workingDir) {
		t.Fatalf("copy working dir = %q, want %q", copied.WorkingDir, filepath.Clean(workingDir))
	}
	if !projectRecordHasTagLike(copied.Tags, taskCodingDevTag) || !projectRecordHasTagLike(copied.Tags, taskCopyTag) {
		t.Fatalf("copy tags = %#v, want coding_dev and task_copy", copied.Tags)
	}
	if projectRecordHasTagLike(copied.Tags, taskForkedTag) {
		t.Fatalf("copy tags = %#v, must not be a fork", copied.Tags)
	}
	copyHistory := app.LoadProjectConversationHistory(copied.ProjectPath)
	if len(copyHistory) != 2 {
		t.Fatalf("copy history = %+v, want the source transcript", copyHistory)
	}
	if copyHistory[0].Role != "user" || copyHistory[0].Content != "上一轮问题" || copyHistory[1].Content != "上一轮回答" {
		t.Fatalf("copy history = %+v, want copied turns", copyHistory)
	}
	if history := app.LoadProjectConversationHistory(source.ProjectPath); len(history) != 2 {
		t.Fatalf("source history len = %d, want 2", len(history))
	}

	copiedRaw, err := os.ReadFile(filepath.Join(copied.ProjectPath, stickyCodingMemoryFileName))
	if err != nil {
		t.Fatal(err)
	}
	var copiedWorkbench stickyCodingWorkbenchMemory
	if err := json.Unmarshal(copiedRaw, &copiedWorkbench); err != nil {
		t.Fatal(err)
	}
	if copiedWorkbench.RoutePref != "reasoning" || copiedWorkbench.PlanMode != "approve" || copiedWorkbench.SessionPermissionMode != "workspace" || copiedWorkbench.WorktreeMode != "off" {
		t.Fatalf("copied workbench settings = %+v", copiedWorkbench)
	}
	if copiedWorkbench.LastUserText != "上一轮问题" || copiedWorkbench.LastSummary != "上一轮回答" || copiedWorkbench.SessionPlan != "把报告写完" || copiedWorkbench.TurnCount != 3 {
		t.Fatalf("copied workbench lost chat continuity: %+v", copiedWorkbench)
	}

	listed := app.ListTasks(20)
	if !searchResultsContainProjectPath(listed, source.ProjectPath) || !searchResultsContainProjectPath(listed, copied.ProjectPath) {
		t.Fatalf("task list = %+v, want source and copy", listed)
	}
}

func TestDuplicateTaskForksLiveExpertSessionOverStaleProjectMemory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.insertExpertTaskRecordWithTitle("paper-review", "", "专家任务")
	if source.ProjectPath == "" {
		t.Fatal("expert task was not created")
	}
	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr

	// The project owner lags behind as an archive; the live task's chat is in
	// the shared expert session.
	handler.memory.Save(projectSessionOwnerID(source.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "旧归档"},
	})
	handler.memory.Save(expertSessionUserID("paper-review"), []agent.ConversationEntry{
		{Role: "user", Content: "当前对话"},
		{Role: "assistant", Content: "当前回答"},
	})

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	history := app.LoadProjectConversationHistory(copied.ProjectPath)
	if len(history) != 2 || history[0].Content != "当前对话" || history[1].Content != "当前回答" {
		t.Fatalf("copy history = %+v, want the live expert transcript", history)
	}
}

func TestDuplicateTaskForksPersistedTranscriptWithoutProjectMemory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	// Expert tasks keep their chat under the shared expert session, so the
	// task's project-scoped memory stays empty; the persisted tab transcript
	// is what reopening the task shows.
	source := app.createTaskRecordWithWorkingDir("专家任务", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskSourceExpertPrefix + "paper-review",
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "expert-tab",
		ProjectPath: source.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "user-1", "role": "user", "content": "帮我审一下这篇论文"},
			map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "已给出审稿意见"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	history := app.LoadProjectConversationHistory(copied.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("copy history len = %d, want the persisted transcript: %+v", len(history), history)
	}
	if history[0].Content != "帮我审一下这篇论文" || history[1].Content != "已给出审稿意见" {
		t.Fatalf("copy history = %+v, want copied turns", history)
	}
	if history := app.LoadProjectConversationHistory(source.ProjectPath); len(history) != 2 {
		t.Fatalf("source history was changed: %+v", history)
	}
}

func TestCopiedTaskFirstTabAdoptsStagedTranscript(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("专家任务", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "source-tab",
		ProjectPath: source.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "user-1", "role": "user", "content": "先写个提纲"},
			map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "提纲已给出"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := persist.SaveConversationViewArchive("source-tab", []interface{}{
		map[string]interface{}{"id": "older-user", "role": "user", "content": "更早的一轮"},
	}); err != nil {
		t.Fatalf("SaveConversationViewArchive: %v", err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}

	// Opening the copy creates a fresh tab session. It must adopt the staged
	// transcript instead of hiding it as a newer empty session.
	if notice := app.CreateProjectTabSession("proj-copy-tab", copied.ProjectPath); notice == "" {
		t.Fatal("CreateProjectTabSession returned an empty notice")
	}
	session, err := persist.LoadSession("proj-copy-tab")
	if err != nil || session == nil {
		t.Fatalf("LoadSession: %v %v", session, err)
	}
	if len(session.Conversation) != 2 {
		t.Fatalf("adopted conversation = %+v, want the staged turns", session.Conversation)
	}
	archive, err := persist.LoadConversationViewArchive("proj-copy-tab")
	if err != nil || len(archive) != 1 {
		t.Fatalf("adopted archive = %+v err=%v, want the earlier turn", archive, err)
	}
	history := app.LoadProjectConversationHistory(copied.ProjectPath)
	if len(history) != 2 || history[0].Content != "先写个提纲" {
		t.Fatalf("history after opening the copy = %+v", history)
	}
}

func TestReopenCopiedTaskRestoresCodingProcessRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("指令集", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	persist := app.ensureProjectTabSessionPersist()
	timeline := []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress", "content": "code_search"}}
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "source-tab",
		ProjectPath: source.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "user-1", "role": "user", "content": "本程序现在支持哪些指令集"},
			map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "结论：支持 AVX512", "codingTimeline": timeline},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if notice := app.CreateProjectTabSession("proj-copy-tab", copied.ProjectPath); notice == "" {
		t.Fatal("CreateProjectTabSession returned an empty notice")
	}
	session, err := persist.LoadSession("proj-copy-tab")
	if err != nil || session == nil {
		t.Fatalf("LoadSession: %v %v", session, err)
	}
	// The open race used to persist this shape: same words, new ids, no tool rows.
	session.Conversation = []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "结论：支持 AVX512", "reasoning": "先把各段思考拼在一起"},
		map[string]interface{}{"id": "restored-2", "role": "user", "content": "再问一句"},
	}
	if err := persist.SaveSession(session); err != nil {
		t.Fatal(err)
	}

	loaded := app.LoadProjectTabConversation("proj-copy-tab")
	if len(loaded) != 3 || firstCodingTimelineID(loaded[1]) != "search-1" {
		t.Fatalf("reopened copy = %#v, want the staged process list and the later turn", loaded)
	}
	stored, err := persist.LoadSession("proj-copy-tab")
	if err != nil || stored == nil || firstCodingTimelineID(stored.Conversation[1]) != "search-1" {
		t.Fatalf("healed session = %#v err=%v", stored, err)
	}
}

func TestReopenCopiedTaskRestoresArchivedProcessRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("指令集", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskCodingDevTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	persist := app.ensureProjectTabSessionPersist()
	older := []interface{}{map[string]interface{}{"id": "search-old", "kind": "progress", "content": "code_search"}}
	hot := []interface{}{map[string]interface{}{"id": "search-hot", "kind": "progress", "content": "code_search"}}
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "source-tab",
		ProjectPath: source.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "user-hot", "role": "user", "content": "继续看指令集"},
			map[string]interface{}{"id": "assistant-hot", "role": "assistant", "content": "结论：还有 AVX2", "codingTimeline": hot},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := persist.SaveConversationViewArchive("source-tab", []interface{}{
		map[string]interface{}{"id": "user-old", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "assistant-old", "role": "assistant", "content": "结论：支持 AVX512", "codingTimeline": older},
	}); err != nil {
		t.Fatalf("SaveConversationViewArchive: %v", err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if notice := app.CreateProjectTabSession("proj-copy-tab", copied.ProjectPath); notice == "" {
		t.Fatal("CreateProjectTabSession returned an empty notice")
	}
	session, err := persist.LoadSession("proj-copy-tab")
	if err != nil || session == nil {
		t.Fatalf("LoadSession: %v %v", session, err)
	}
	session.Conversation = []interface{}{
		map[string]interface{}{"id": "restored-2", "role": "user", "content": "继续看指令集"},
		map[string]interface{}{"id": "restored-3", "role": "assistant", "content": "结论：还有 AVX2"},
	}
	if err := persist.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	if err := persist.SaveConversationViewArchive("proj-copy-tab", []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "结论：支持 AVX512"},
	}); err != nil {
		t.Fatal(err)
	}

	loaded := app.LoadProjectTabConversation("proj-copy-tab")
	if len(loaded) != 2 || firstCodingTimelineID(loaded[1]) != "search-hot" {
		t.Fatalf("reopened hot tail = %#v, want search-hot", loaded)
	}
	archive, err := persist.LoadConversationViewArchive("proj-copy-tab")
	if err != nil || len(archive) != 2 || firstCodingTimelineID(archive[1]) != "search-old" {
		t.Fatalf("reopened archive = %#v err=%v, want search-old", archive, err)
	}

	// A later slim save of the hot tail must not strip the archived process list.
	app.SaveProjectTabConversation("proj-copy-tab", []interface{}{
		map[string]interface{}{"id": "restored-2", "role": "user", "content": "继续看指令集"},
		map[string]interface{}{"id": "restored-3", "role": "assistant", "content": "结论：还有 AVX2"},
	})
	if !conversationHasTimelineID(app, "proj-copy-tab", "search-old") || !conversationHasTimelineID(app, "proj-copy-tab", "search-hot") {
		session, _ = persist.LoadSession("proj-copy-tab")
		archive, _ = persist.LoadConversationViewArchive("proj-copy-tab")
		t.Fatalf("slim save dropped a process list session=%#v archive=%#v", session.Conversation, archive)
	}
}

func conversationHasTimelineID(app *App, tabID, timelineID string) bool {
	persist := app.ensureProjectTabSessionPersist()
	session, err := persist.LoadSession(tabID)
	if err == nil && session != nil {
		for _, raw := range session.Conversation {
			if firstCodingTimelineID(raw) == timelineID {
				return true
			}
		}
	}
	archive, err := persist.LoadConversationViewArchive(tabID)
	if err != nil {
		return false
	}
	for _, raw := range archive {
		if firstCodingTimelineID(raw) == timelineID {
			return true
		}
	}
	return false
}

func TestDuplicateTaskKeepsDefaultWorkspaceDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("未指定目录", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	sandbox := filepath.Join(source.ProjectPath, "workspace")
	if err := os.WriteFile(filepath.Join(sandbox, "notes.txt"), []byte("同一目录"), 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := normalizeProjectSessionPath(copied.WorkingDir); got != normalizeProjectSessionPath(sandbox) {
		t.Fatalf("copy working dir = %q, want %q", got, sandbox)
	}
	if !app.anotherVisibleTaskUsesWorkingDir(copied.ProjectPath, sandbox) {
		t.Fatal("closing the copy would cancel the source sandbox")
	}
	if err := app.DeleteTask(source.ProjectPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(sandbox, "notes.txt"))
	if err != nil || string(data) != "同一目录" {
		t.Fatalf("shared workspace after source delete: %q err=%v", data, err)
	}
	if got := app.recentTaskWorkingDir(copied.ProjectPath); normalizeProjectSessionPath(got) != normalizeProjectSessionPath(sandbox) {
		t.Fatalf("copy working dir after source delete = %q", got)
	}
	if err := app.DeleteTask(copied.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sandbox); !os.IsNotExist(err) {
		t.Fatalf("shared workspace remains after the last task is deleted: %v", err)
	}
	if _, err := os.Stat(source.ProjectPath); !os.IsNotExist(err) {
		t.Fatalf("source task dir remains after the last task is deleted: %v", err)
	}
}

func TestDeleteDefaultWorkspaceCopyKeepsSourceSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("未指定目录", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, "", true)
	sandbox := filepath.Join(source.ProjectPath, "workspace")
	if err := os.WriteFile(filepath.Join(sandbox, "notes.txt"), []byte("同一目录"), 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("用户目录"), 0o644); err != nil {
		t.Fatal(err)
	}
	explicit := app.createTaskRecordWithWorkingDir("指定目录", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, outside, true)
	if err := app.DeleteTask(copied.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sandbox, "notes.txt")); err != nil {
		t.Fatalf("deleting the copy removed the source sandbox: %v", err)
	}
	if err := app.DeleteTask(explicit.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("deleting a task removed its explicit working directory: %v", err)
	}
	inside := filepath.Join(app.GetDataDir(), "tasks", "hand-made-2024")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inside, "keep.txt"), []byte("任务目录下的用户文件夹"), 0o644); err != nil {
		t.Fatal(err)
	}
	pinned := app.createTaskRecordWithWorkingDir("指向任务目录", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, inside, true)
	if err := app.DeleteTask(pinned.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(inside, "keep.txt")); err != nil {
		t.Fatalf("deleting a task removed a chosen folder inside the tasks directory: %v", err)
	}
}

// A task created from the sidebar "新任务" action with the source row's
// execution_dir runs in that same sandbox. The sandbox belongs to the source
// task's folder, so the new task must survive deleting the source and the
// shared directory must only disappear with its last user.
func TestNewTaskFromTaskSharesSourceSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("未指定目录", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}
	sandbox := filepath.Join(source.ProjectPath, "workspace")
	if err := os.WriteFile(filepath.Join(sandbox, "notes.txt"), []byte("同一目录"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed := app.ListTasks(50)
	executionDir := ""
	for _, item := range listed {
		if item.ProjectPath == source.ProjectPath {
			executionDir = item.ExecutionDir
		}
	}
	if normalizeProjectSessionPath(executionDir) != normalizeProjectSessionPath(sandbox) {
		t.Fatalf("list execution_dir = %q, want the source sandbox %q", executionDir, sandbox)
	}
	// This is the wizard's contract: workingDir carries the execution_dir the
	// sidebar row reported.
	created, err := app.CreateTaskUnified(TaskCreateOptions{Name: "同目录新任务", WorkingDir: executionDir})
	if err != nil {
		t.Fatalf("CreateTaskUnified: %v", err)
	}
	if created.ProjectPath == "" {
		t.Fatalf("CreateTaskUnified returned no project path")
	}
	if got := normalizeProjectSessionPath(app.recentTaskWorkingDir(created.ProjectPath)); got != normalizeProjectSessionPath(sandbox) {
		t.Fatalf("new task working dir = %q, want %q", got, sandbox)
	}
	if got := normalizeProjectSessionPath(app.EffectiveWorkingDirForOwner(projectSessionOwnerID(created.ProjectPath))); got != normalizeProjectSessionPath(sandbox) {
		t.Fatalf("new task executes in %q, want %q", got, sandbox)
	}
	if err := app.DeleteTask(source.ProjectPath); err != nil {
		t.Fatalf("DeleteTask source: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(sandbox, "notes.txt")); err != nil || string(data) != "同一目录" {
		t.Fatalf("deleting the source removed the shared sandbox: %q err=%v", data, err)
	}
	if err := app.DeleteTask(created.ProjectPath); err != nil {
		t.Fatalf("DeleteTask new task: %v", err)
	}
	if _, err := os.Stat(sandbox); !os.IsNotExist(err) {
		t.Fatalf("shared sandbox remains after the last task is deleted: %v", err)
	}
}

func TestDuplicateTaskKeepsRemoteMetadata(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("远程巡检", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskRemoteCodingDevTag,
		taskRemoteHostTagPrefix + "10.0.0.8",
		taskRemoteUserTagPrefix + "ubuntu",
		taskRemotePortTagPrefix + "22",
		taskRemoteWorkDirTagPrefix + "/app",
		taskSourceRemoteOpsDiagnosisTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source path empty")
	}

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Name != "（副本）远程巡检" {
		t.Fatalf("name = %q", copied.Name)
	}
	for _, want := range []string{
		taskRemoteCodingDevTag,
		taskRemoteHostTagPrefix + "10.0.0.8",
		taskRemoteUserTagPrefix + "ubuntu",
		taskRemotePortTagPrefix + "22",
		taskRemoteWorkDirTagPrefix + "/app",
		taskSourceRemoteOpsDiagnosisTag,
		taskCopyTag,
	} {
		if !projectRecordHasTagLike(copied.Tags, want) {
			t.Fatalf("copy tags = %#v, missing %q", copied.Tags, want)
		}
	}
}

func TestDuplicateTaskCloudCopyStaysBesideSource(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy01"),
	}, workingDir, true)
	if source.ProjectPath == "" {
		t.Fatal("source path empty")
	}

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if !projectRecordHasTagLike(copied.Tags, cloudWorkspaceTag("cws_copy01")) {
		t.Fatalf("copy tags = %#v, want cloud workspace", copied.Tags)
	}
	listed := app.ListTasks(20)
	if !searchResultsContainProjectPath(listed, source.ProjectPath) || !searchResultsContainProjectPath(listed, copied.ProjectPath) {
		t.Fatalf("task list = %+v, want both cloud rows", listed)
	}

	app.hideOtherLocalCloudWorkspaceTasks("cws_copy01", source.ProjectPath)
	if !cloudTaskVisible(t, app, copied.ProjectPath) || !cloudTaskVisible(t, app, source.ProjectPath) {
		t.Fatal("hiding leftovers must keep the source and its copy")
	}
	app.hideOtherLocalCloudWorkspaceTasks("cws_copy01", copied.ProjectPath)
	if !cloudTaskVisible(t, app, source.ProjectPath) || !cloudTaskVisible(t, app, copied.ProjectPath) {
		t.Fatal("opening the copy must not hide the source")
	}
	if got := app.findVisibleCloudWorkspaceTask("cws_copy01").ProjectPath; got != source.ProjectPath {
		t.Fatalf("canonical cloud task = %q, want source %q", got, source.ProjectPath)
	}
	if got := app.cloudWorkspaceTaskProjectPath("cws_copy01"); got != source.ProjectPath {
		t.Fatalf("sidecar owner = %q, want source %q", got, source.ProjectPath)
	}
}

func TestCloudCopyDoesNotOwnSidecarAfterSourceHidden(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy02"),
	}, workingDir, true)
	if _, err := app.DuplicateTask(source.ProjectPath); err != nil {
		t.Fatal(err)
	}
	app.memoryStore.ProjectIndex().SetHidden(source.ProjectPath, true)
	if got := app.cloudWorkspaceTaskProjectPath("cws_copy02"); got != "" {
		t.Fatalf("hidden source must not leave the copy as sidecar owner, got %q", got)
	}
}

func TestDuplicateExpertTaskDoesNotStealResumeTarget(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.insertExpertTaskRecord("paper-review", "审稿专家", "")
	if source.ProjectPath == "" {
		t.Fatal("expert task path empty")
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	pi := app.memoryStore.ProjectIndex()
	got, ok := app.newestVisibleExpertTask(pi, taskSourceExpertPrefix+"paper-review")
	if !ok || got.ProjectPath != source.ProjectPath {
		t.Fatalf("resume target = %q, want source %q (copy %q)", got.ProjectPath, source.ProjectPath, copied.ProjectPath)
	}
	if !projectRecordHasTagLike(copied.Tags, taskSourceExpertPrefix+"paper-review") {
		t.Fatalf("copy tags = %#v, want expert configuration", copied.Tags)
	}
}

func TestDeleteTaskCopyKeepsExpertTranscript(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.insertExpertTaskRecord("paper-review", "审稿专家", "")
	if source.ProjectPath == "" {
		t.Fatal("expert task path empty")
	}
	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)
	app.imHandler = &IMMessageHandler{memory: mem}
	app.ensureRemoteInfra()
	hub := NewRemoteHubClient(app, app.remoteSessions)
	hub.imHandler = app.imHandler
	app.remoteSessions.SetHubClient(hub)

	expertOwner := expertSessionUserID("paper-review")
	mem.Save(expertOwner, []agent.ConversationEntry{{Role: "user", Content: "原稿意见"}})
	if err := app.ensureProjectTabSessionPersist().SaveSession(&TabSessionData{
		TabID:        expertTabSessionID("paper-review"),
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "原稿意见"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteTask(copied.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if entries := mem.Load(expertOwner); len(entries) != 1 || entries[0].Content != "原稿意见" {
		t.Fatalf("expert transcript after deleting copy = %+v", entries)
	}
	if session, err := app.ensureProjectTabSessionPersist().LoadSession(expertTabSessionID("paper-review")); err != nil || session == nil {
		t.Fatalf("expert tab session = %v err=%v", session, err)
	}
	if app.memoryStore.ProjectIndex().Get(source.ProjectPath) == nil {
		t.Fatal("deleting the copy removed the source task")
	}
}

func TestDeleteCloudCopyKeepsSharedWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy03"),
	}, workingDir, true)
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteTask(copied.ProjectPath); err != nil {
		t.Fatal(err)
	}
	if !cloudTaskVisible(t, app, source.ProjectPath) {
		t.Fatal("deleting the copy hid the source")
	}
	if _, dismissed := app.loadDismissedCloudWorkspaceTasks()["cws_copy03"]; dismissed {
		t.Fatal("deleting the copy dismissed the shared workspace")
	}
	if err := app.flushCloudWorkspaceSession(context.Background(), "cws_copy03", copied.ProjectPath); err != nil {
		t.Fatalf("copy session flush should stay local, err=%v", err)
	}
}

func TestRestoreCloudWorkspaceRecreatesCanonicalBehindCopy(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy06"),
	}, workingDir, true)
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	app.ensureMemoryStore()
	if pi := app.memoryStore.ProjectIndex(); pi != nil {
		pi.SetHidden(source.ProjectPath, true)
	}
	found := app.findCanonicalCloudWorkspaceTask("cws_copy06", true)
	if found.ProjectPath != source.ProjectPath {
		t.Fatalf("hidden canonical = %q, want %q", found.ProjectPath, source.ProjectPath)
	}
	if err := app.DeleteTask(source.ProjectPath); err != nil {
		t.Fatal(err)
	}
	restored := app.restoreCloudWorkspaceTaskRecord(CloudWorkspaceEntitlementWorkspace{
		ID: "cws_copy06", Name: "经营材料",
	}, "经营材料", "")
	if restored.ProjectPath == "" || restored.ProjectPath == copied.ProjectPath || projectResultIsTaskCopy(restored) {
		t.Fatalf("restored = %+v, want a new canonical row", restored)
	}
	if !cloudTaskVisible(t, app, copied.ProjectPath) {
		t.Fatal("restoring the canonical hid the copy")
	}
}

func TestRenameCloudCopyKeepsCanonicalWorkspaceTitle(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy07"),
	}, workingDir, true)
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	rememberCloudWorkspaceTask("cws_copy07", source)
	if got := app.RenameTask(copied.ProjectPath, "草稿"); got != "草稿" {
		t.Fatalf("copy rename = %q", got)
	}
	cached, ok := lookupCloudWorkspaceTask("cws_copy07")
	if !ok || normalizeProjectSessionPath(cached.ProjectPath) != normalizeProjectSessionPath(source.ProjectPath) || cached.Name != source.Name {
		t.Fatalf("cached workspace task = %+v, want source name %q", cached, source.Name)
	}
	payload := app.cloudWorkspaceTaskSidecarPayload("cws_copy07")
	if payload.Name != source.Name {
		t.Fatalf("sidecar name = %q, want %q", payload.Name, source.Name)
	}
	if err := app.DeleteTask(source.ProjectPath); err != nil {
		t.Fatal(err)
	}
	payload = app.cloudWorkspaceTaskSidecarPayload("cws_copy07")
	if payload.Name != "" || payload.Mode != "" {
		t.Fatalf("copy-only sidecar = %+v", payload)
	}
	if pi := app.memoryStore.ProjectIndex(); pi == nil || pi.GetDisplayName(copied.ProjectPath) != "草稿" {
		t.Fatal("copy display name was not renamed")
	}
}

func TestKeepCloudWorkspacePendingSidecarsAcrossCopyPrepare(t *testing.T) {
	const workspaceID = "cws_copy08"
	t.Cleanup(func() { takeCloudWorkspacePendingSidecars(workspaceID) })
	original := &TabSessionData{InputText: "canonical draft"}
	storeCloudWorkspacePendingSidecars(workspaceID, cloudWorkspaceSidecarBundle{Session: original})
	err := keepCloudWorkspacePendingSidecars(workspaceID, true, func() error {
		storeCloudWorkspacePendingSidecars(workspaceID, cloudWorkspaceSidecarBundle{Session: &TabSessionData{InputText: "copy fetch"}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := peekCloudWorkspacePendingSidecars(workspaceID)
	if !ok || got.Session == nil || got.Session.InputText != "canonical draft" {
		t.Fatalf("pending session = %+v", got.Session)
	}
}

func TestCloseCopyTabKeepsSharedCloudWorkspaceLease(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy04"),
	}, workingDir, true)
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	app.tabProjectPaths.Store("tab-source", source.ProjectPath)
	app.tabProjectPaths.Store("tab-copy", copied.ProjectPath)
	app.tabProjectPaths.Delete("tab-copy")
	if !app.anotherOpenTabUsesCloudWorkspace("cws_copy04", copied.ProjectPath) {
		t.Fatal("source tab should keep the shared workspace mounted")
	}
	if !app.anotherVisibleTaskUsesWorkingDir(copied.ProjectPath, workingDir) {
		t.Fatal("copy should not cancel the source working directory")
	}
	if !app.anotherVisibleTaskUsesWorkingDir(source.ProjectPath, workingDir) {
		t.Fatal("source should not cancel the copy working directory")
	}
	app.tabProjectPaths.Delete("tab-source")
	if app.anotherOpenTabUsesCloudWorkspace("cws_copy04", copied.ProjectPath) {
		t.Fatal("workspace should release once the last tab closes")
	}
}

func TestRefreshCloudSidecarsLeavesCanonicalBundleOnCopy(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-cache")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := app.createTaskRecordWithWorkingDir("经营材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_copy05"),
	}, workingDir, true)
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	keep := &TabSessionData{Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "原稿"}}}
	storeCloudWorkspacePendingSidecars("cws_copy05", cloudWorkspaceSidecarBundle{Session: keep})
	t.Cleanup(func() { takeCloudWorkspacePendingSidecars("cws_copy05") })
	app.refreshCloudWorkspaceSidecars("cws_copy05", copied.ProjectPath)
	app.refreshCloudWorkspaceSessionSidecar("cws_copy05", copied.ProjectPath)
	bundle, ok := peekCloudWorkspacePendingSidecars("cws_copy05")
	if !ok || bundle.Session == nil || len(bundle.Session.Conversation) != 1 {
		t.Fatalf("pending sidecar after copy refresh = ok:%v session:%v", ok, bundle.Session)
	}
}

func TestDuplicateTaskWithoutConversationStagesNoTranscript(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.createTaskRecordWithWorkingDir("空任务", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
	}, "", true)
	if source.ProjectPath == "" {
		t.Fatal("source task was not created")
	}

	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	persist := app.ensureProjectTabSessionPersist()
	stagedID := taskCopyArchiveTabID(copied.ProjectPath)
	if session, err := persist.LoadSession(stagedID); err != nil || session != nil {
		t.Fatalf("staged session = %+v err=%v, want none", session, err)
	}
	if archive, err := persist.LoadConversationViewArchive(stagedID); err != nil || len(archive) != 0 {
		t.Fatalf("staged archive = %+v err=%v, want none", archive, err)
	}
	if history := app.LoadProjectConversationHistory(copied.ProjectPath); len(history) != 0 {
		t.Fatalf("copy history = %+v, want empty", history)
	}
}

func TestDuplicateTaskRejectsMissingSource(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if _, err := app.DuplicateTask(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if _, err := app.DuplicateTask(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing task should fail")
	}
}

func TestShouldCopyTaskConfigTagDropsChatLineage(t *testing.T) {
	if shouldCopyTaskConfigTag(taskForkedTag) || shouldCopyTaskConfigTag(taskSavedConversationTag) {
		t.Fatal("fork and saved conversation tags must not be copied")
	}
	if shouldCopyTaskConfigTag(taskSourceTagPrefix + `D:\tasks\source`) {
		t.Fatal("source path lineage must not be copied")
	}
	if shouldCopyTaskConfigTag(taskSourceAssistantTabPrefix + "acp:abc") {
		t.Fatal("assistant tab identity must not be copied")
	}
	if !shouldCopyTaskConfigTag(taskSourceExpertPrefix+"paper-review") || !shouldCopyTaskConfigTag(latexEntryTagPrefix+"main.tex") {
		t.Fatal("expert and latex entry are configuration")
	}
	if !shouldCopyTaskConfigTag(cloudWorkspaceShareReadTagPrefix) || !shouldCopyTaskConfigTag(cloudWorkspaceSharedFromPrefix+"owner@example.com") {
		t.Fatal("cloud share permission is configuration")
	}
	if !shouldCopyTaskConfigTag(taskGitServiceTagPrefix+"github") || !shouldCopyTaskConfigTag(taskGitRepoTagPrefix+"acme/app") {
		t.Fatal("repository association is configuration")
	}
	if shouldCopyTaskConfigTag(cloudWorkspaceSharedFromPrefix) {
		t.Fatal("empty share owner must not be copied")
	}
}

func TestDuplicateReadOnlyCloudShareBecomesLocalTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "cloud-read")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workingDir, "brief.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workingDir, ".maclaw-cloud"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workingDir, ".maclaw-cloud", "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workingDir, "src", ".maclaw-cloud"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workingDir, "src", ".maclaw-cloud", "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "notes.txt")
	source := app.createTaskRecordWithWorkingDir("分享材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_share01"),
		cloudWorkspaceShareReadTagPrefix,
		cloudWorkspaceSharedFromPrefix + "owner@example.com",
	}, workingDir, true)
	sticky, err := json.Marshal(stickyCodingWorkbenchMemory{
		Kind:          "local",
		ProjectPath:   workingDir,
		LastUserText:  "continue this",
		ApprovedDirs:  []string{workingDir},
		FilesModified: []string{filepath.Join(workingDir, "brief.md"), outside},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.ProjectPath, stickyCodingMemoryFileName), sticky, 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if cloudWorkspaceTaskIsReadShare(copied) || cloudWorkspaceIDFromTags(copied.Tags) != "" {
		t.Fatalf("copy tags = %#v, want a local task", copied.Tags)
	}
	if projectRecordHasTagLike(copied.Tags, cloudWorkspaceSharedFromPrefix+"owner@example.com") {
		t.Fatalf("copy tags = %#v, still names the share owner", copied.Tags)
	}
	if !projectRecordHasTagLike(copied.Tags, taskCopyTag) {
		t.Fatalf("copy tags = %#v, want task_copy", copied.Tags)
	}
	data, err := os.ReadFile(filepath.Join(copied.ProjectPath, "workspace", "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("copied artifact = %q", data)
	}
	if _, err := os.Stat(filepath.Join(copied.ProjectPath, "workspace", ".maclaw-cloud", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("cloud sync state was copied into the local task: %v", err)
	}
	if _, err := os.Stat(filepath.Join(copied.ProjectPath, "workspace", "src", ".maclaw-cloud", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("nested cloud sync state was copied into the local task: %v", err)
	}
	if _, err := os.Stat(filepath.Join(copied.ProjectPath, "workspace", "README.md")); !os.IsNotExist(err) {
		t.Fatal("empty-sandbox readme should not sit beside the copied files")
	}
	copiedSticky, err := os.ReadFile(filepath.Join(copied.ProjectPath, stickyCodingMemoryFileName))
	if err != nil {
		t.Fatal(err)
	}
	var mem stickyCodingWorkbenchMemory
	if err := json.Unmarshal(copiedSticky, &mem); err != nil {
		t.Fatal(err)
	}
	localWorkspace := filepath.Join(copied.ProjectPath, "workspace")
	if normalizeProjectSessionPath(mem.ProjectPath) != normalizeProjectSessionPath(localWorkspace) {
		t.Fatalf("coding project path = %q, want %q", mem.ProjectPath, localWorkspace)
	}
	if len(mem.ApprovedDirs) != 1 || normalizeProjectSessionPath(mem.ApprovedDirs[0]) != normalizeProjectSessionPath(localWorkspace) {
		t.Fatalf("approved dirs = %#v, want the local workspace", mem.ApprovedDirs)
	}
	wantFile := filepath.Join(localWorkspace, "brief.md")
	if len(mem.FilesModified) != 2 || normalizeProjectSessionPath(mem.FilesModified[0]) != normalizeProjectSessionPath(wantFile) {
		t.Fatalf("files modified = %#v, want %q first", mem.FilesModified, wantFile)
	}
	if normalizeProjectSessionPath(mem.FilesModified[1]) != normalizeProjectSessionPath(outside) {
		t.Fatalf("outside file was rewritten: %#v", mem.FilesModified)
	}
	if copied.CopyNotice != "" {
		t.Fatalf("copy notice = %q", copied.CopyNotice)
	}
	if normalizeProjectSessionPath(copied.WorkingDir) == normalizeProjectSessionPath(workingDir) {
		t.Fatal("local copy still executes in the shared cache")
	}
	kept := app.memoryStore.ProjectIndex().Get(source.ProjectPath)
	if kept == nil || !projectRecordHasTag(*kept, cloudWorkspaceShareReadTagPrefix) || !projectRecordHasTag(*kept, cloudWorkspaceTag("cws_share01")) {
		t.Fatalf("shared task should stay a read-only view, tags = %+v", kept)
	}
}

func TestDuplicateReadShareMissingCacheReportsFilesUnavailable(t *testing.T) {
	app := newProjectSearchTestApp(t)
	missing := filepath.Join(t.TempDir(), "gone")
	source := app.createTaskRecordWithWorkingDir("分享材料", "", []string{
		taskManagementTag,
		taskUserCreatedTag,
		cloudWorkspaceTag("cws_missing"),
		cloudWorkspaceShareReadTagPrefix,
		cloudWorkspaceSharedFromPrefix + "owner@example.com",
	}, missing, true)
	payload, err := json.Marshal(stickyCodingWorkbenchMemory{
		Kind:         "local",
		ProjectPath:  missing,
		LastUserText: "continue this",
		ApprovedDirs: []string{missing},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source.ProjectPath, stickyCodingMemoryFileName), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := app.DuplicateTask(source.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if copied.CopyNotice != taskCopyFilesUnavailable {
		t.Fatalf("copy notice = %q, want %q", copied.CopyNotice, taskCopyFilesUnavailable)
	}
	if cloudWorkspaceIDFromTags(copied.Tags) != "" || cloudWorkspaceTaskIsReadShare(copied) {
		t.Fatalf("copy tags = %#v, want a local task", copied.Tags)
	}
	data, err := os.ReadFile(filepath.Join(copied.ProjectPath, stickyCodingMemoryFileName))
	if err != nil {
		t.Fatal(err)
	}
	var mem stickyCodingWorkbenchMemory
	if err := json.Unmarshal(data, &mem); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(copied.ProjectPath, "workspace")
	if normalizeProjectSessionPath(mem.ProjectPath) != normalizeProjectSessionPath(workspace) {
		t.Fatalf("project path = %q, want %q", mem.ProjectPath, workspace)
	}
	if len(mem.ApprovedDirs) != 1 || normalizeProjectSessionPath(mem.ApprovedDirs[0]) != normalizeProjectSessionPath(workspace) {
		t.Fatalf("approved dirs = %#v, want the local workspace", mem.ApprovedDirs)
	}
}
func TestCopyTaskCodingConfigRelocatesEveryCacheRoot(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "task")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	newer := filepath.Join(root, "cache-new")
	older := filepath.Join(root, "cache-old")
	dest := filepath.Join(root, "copy")
	workspace := filepath.Join(dest, "workspace")
	payload, err := json.Marshal(stickyCodingWorkbenchMemory{
		Kind:          "local",
		ProjectPath:   newer,
		LastUserText:  "continue this",
		ApprovedDirs:  []string{older},
		FilesModified: []string{filepath.Join(older, "brief.md")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, stickyCodingMemoryFileName), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyTaskCodingConfig(source, dest, workspace, newer, older); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, stickyCodingMemoryFileName))
	if err != nil {
		t.Fatal(err)
	}
	var mem stickyCodingWorkbenchMemory
	if err := json.Unmarshal(data, &mem); err != nil {
		t.Fatal(err)
	}
	if normalizeProjectSessionPath(mem.ProjectPath) != normalizeProjectSessionPath(workspace) {
		t.Fatalf("project path = %q, want %q", mem.ProjectPath, workspace)
	}
	if len(mem.ApprovedDirs) != 1 || normalizeProjectSessionPath(mem.ApprovedDirs[0]) != normalizeProjectSessionPath(workspace) {
		t.Fatalf("approved dirs = %#v", mem.ApprovedDirs)
	}
	want := filepath.Join(workspace, "brief.md")
	if len(mem.FilesModified) != 1 || normalizeProjectSessionPath(mem.FilesModified[0]) != normalizeProjectSessionPath(want) {
		t.Fatalf("files modified = %#v, want %q", mem.FilesModified, want)
	}
}

func TestRelocateCopiedPathIgnoresLetterCase(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "CloudCache")
	flipped := flipASCIICase(from)
	workspace := filepath.Join(base, "workspace")
	file := filepath.Join(flipped, "src", "brief.md")
	got := relocateCopiedPath(file, from, workspace)
	want := filepath.Join(workspace, "src", "brief.md")
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(want) {
		t.Fatalf("relocated = %q, want %q", got, want)
	}
	outside := filepath.Join(base, "other", "notes.txt")
	if got := relocateCopiedPath(outside, from, workspace); normalizeProjectSessionPath(got) != normalizeProjectSessionPath(outside) {
		t.Fatalf("outside path was rewritten: %q", got)
	}
	dotted := filepath.Join(from, "..notes", "a.txt")
	got = relocateCopiedPath(dotted, from, workspace)
	want = filepath.Join(workspace, "..notes", "a.txt")
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(want) {
		t.Fatalf("dotted name = %q, want %q", got, want)
	}
}

func flipASCIICase(path string) string {
	b := []byte(path)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = c - 'a' + 'A'
		case c >= 'A' && c <= 'Z':
			b[i] = c - 'A' + 'a'
		}
	}
	return string(b)
}

func TestReadShareCopyNoticeWhenPullLeavesNoArtifacts(t *testing.T) {
	dest := t.TempDir()
	if err := os.WriteFile(filepath.Join(dest, "README.md"), []byte("sandbox"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dest, ".maclaw-cloud"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, ".maclaw-cloud", "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readShareCopyNotice(dest, true, dest); got != taskCopyFilesUnavailable {
		t.Fatalf("notice = %q, want files unavailable when the pull failed and only sync state remains", got)
	}
	if err := os.WriteFile(filepath.Join(dest, "brief.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readShareCopyNotice(dest, true, dest); got != "" {
		t.Fatalf("notice = %q, want none when the fallback directory has the shared file", got)
	}
	if got := readShareCopyNotice("", false, dest); got != taskCopyFilesUnavailable {
		t.Fatalf("notice = %q, want files unavailable when there is no source directory", got)
	}
	if got := readShareCopyNotice(dest, false, dest); got != "" {
		t.Fatalf("notice = %q, want none when the files were read locally", got)
	}
}

func TestReadShareRelocateRootsSkipsParentOfDestination(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	dest := filepath.Join(root, "tasks", "copy", "workspace")
	got := readShareRelocateRoots(cache, root, dest)
	if len(got) != 1 || normalizeProjectSessionPath(got[0]) != normalizeProjectSessionPath(cache) {
		t.Fatalf("roots = %#v, want only the cache", got)
	}
	got = readShareRelocateRoots(cache, cache, dest)
	if len(got) != 1 || normalizeProjectSessionPath(got[0]) != normalizeProjectSessionPath(cache) {
		t.Fatalf("roots = %#v, want the cache once", got)
	}
	got = readShareRelocateRoots("", "", dest)
	if len(got) != 1 || normalizeProjectSessionPath(got[0]) != normalizeProjectSessionPath(dest) {
		t.Fatalf("roots = %#v, want the new sandbox", got)
	}
}

func TestRetargetCopiedCodingProjectPathKeepsExternalDir(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	target := filepath.Join(root, "copy")
	working := filepath.Join(source, "workspace")
	external := filepath.Join(root, "repo")
	got := retargetCopiedCodingProjectPath(source, target, working, external)
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(external) {
		t.Fatalf("external project path = %q, want %q", got, external)
	}
	inside := filepath.Join(source, "notes")
	got = retargetCopiedCodingProjectPath(source, target, working, inside)
	if normalizeProjectSessionPath(got) != normalizeProjectSessionPath(working) {
		t.Fatalf("path inside the source task = %q, want %q", got, working)
	}
}

func cloudTaskVisible(t *testing.T, app *App, projectPath string) bool {
	t.Helper()
	pi := app.memoryStore.ProjectIndex()
	if pi == nil {
		t.Fatal("project index missing")
	}
	rec := pi.Get(projectPath)
	if rec == nil {
		return false
	}
	return !pi.IsHidden(projectPath) && !pi.IsArchived(projectPath)
}

func TestCollapseKeepsExplicitCloudCopies(t *testing.T) {
	source := memory.ProjectRecord{
		ProjectPath: "D:/tasks/source",
		Name:        "经营材料",
		Tags:        []string{taskManagementTag, cloudWorkspaceTag("cws_copy01")},
	}
	copy := memory.ProjectRecord{
		ProjectPath: "D:/tasks/copy",
		Name:        "（副本）经营材料",
		Tags:        []string{taskManagementTag, cloudWorkspaceTag("cws_copy01"), taskCopyTag},
	}
	got := collapseDuplicateCloudWorkspaceRecords([]memory.ProjectRecord{source, copy})
	if len(got) != 2 {
		t.Fatalf("collapsed = %+v, want source and copy", got)
	}
}
