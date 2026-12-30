package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
	_ "modernc.org/sqlite"
)

func newProjectSearchTestApp(t *testing.T) *App {
	t.Helper()
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	// applyDataDirFromConfigLocked pushes this test's base dir into the
	// process-global corelib base dir and nothing restores it. Snapshot and
	// restore so later tests (for example computer-use log pruning) never see
	// a deleted TempDir as the effective base dir.
	prevBaseDir := corelib.MaclawBaseDir()
	t.Cleanup(func() {
		corelib.SetMaclawBaseDir(prevBaseDir)
	})
	app := &App{testHomeDir: tempHome, disableBackgroundEmbeddingForTest: true}
	t.Cleanup(func() {
		// Drain fire-and-forget background writers (task flush, hub skill
		// recommendations → HubCenter selection persist) before stopping the
		// store so no write lands while t.TempDir removes the config directory.
		taskAsyncFlushWG.Wait()
		skillHubRefreshWG.Wait()
		app.stopMemoryPipelineSchedule("test-cleanup")
		if app.memoryStore != nil {
			app.memoryStore.Stop()
		}
	})
	return app
}

func TestEnsureMemoryStoreDefaultsToSQLite(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	if app.memoryStore == nil {
		t.Fatal("memory store was not initialized")
	}
	dbPath := filepath.Join(memory.DataDirStoreDir(app.getMaclawBaseDir()), "memory.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected SQLite memory database at %s: %v", dbPath, err)
	}
}

func TestProjectIndexChangeTriggersDebouncedMemoryPipeline(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.memoryPipelineDebounce = 10 * time.Millisecond
	app.ensureMemoryStore()
	if app.currentMemoryPipeline() == nil {
		t.Fatal("memory pipeline was not initialized")
	}
	app.stopAndClearMemoryPipeline()
	pipeline := memory.NewMaintenance(app.memoryStore, nil, nil).Pipeline()
	app.setMemoryPipeline(pipeline)
	pipeline.Start()

	_, lastRun, _ := pipeline.Status()
	if lastRun.IsZero() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			_, lastRun, _ = pipeline.Status()
			if !lastRun.IsZero() {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if lastRun.IsZero() {
		t.Fatal("memory pipeline did not complete its initial run")
	}

	taskDir := filepath.Join(app.GetDataDir(), "tasks", "pipeline-trigger-smoke")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", taskDir, err)
	}
	taskFile := filepath.Join(taskDir, "task.md")
	if err := os.WriteFile(taskFile, []byte("# Pipeline trigger smoke\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", taskFile, err)
	}
	now := time.Now()
	if err := app.memoryStore.Save(memory.Entry{
		Title:      "Pipeline trigger smoke",
		Content:    "# Pipeline trigger smoke\n",
		Category:   memory.CategoryTaskArtifact,
		Tags:       []string{"manual_task", "recent_task"},
		SourceURL:  taskFile,
		SourceType: "manual",
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("Save(memory.Entry): %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, nextRun, _ := pipeline.Status()
		if nextRun.After(lastRun) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("project index change did not trigger a debounced memory pipeline run")
}

func TestTriggerMemoryPipelineWaitsForGlobalQuietPeriod(t *testing.T) {
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	app := newProjectSearchTestApp(t)
	app.memoryPipelineDebounce = 1 * time.Millisecond
	app.ensureMemoryStore()
	if app.currentMemoryPipeline() == nil {
		t.Fatal("memory pipeline was not initialized")
	}
	app.stopAndClearMemoryPipeline()
	pipeline := memory.NewMaintenance(app.memoryStore, nil, nil).Pipeline()
	app.setMemoryPipeline(pipeline)

	setOwnerQuietPeriodForTest("test-global", time.Now())
	app.triggerMemoryPipelineSoon(1 * time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	_, lastRun, _ := pipeline.Status()
	if !lastRun.IsZero() {
		t.Fatal("memory pipeline ran during foreground quiet period")
	}

	setOwnerQuietPeriodForTest("test-global", time.Now().Add(-foregroundAgentBackgroundQuietPeriod))
	app.triggerMemoryPipelineSoon(1 * time.Millisecond)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		_, lastRun, _ = pipeline.Status()
		if !lastRun.IsZero() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("memory pipeline did not run after quiet period elapsed")
}

func TestTriggerMemoryPipelineDefersWhilePreviousRunActive(t *testing.T) {
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	app := newProjectSearchTestApp(t)
	app.memoryPipelineDebounce = 1 * time.Millisecond
	app.ensureMemoryStore()
	if app.currentMemoryPipeline() == nil {
		t.Fatal("memory pipeline was not initialized")
	}
	app.stopAndClearMemoryPipeline()
	pipeline := memory.NewMaintenance(app.memoryStore, nil, nil).Pipeline()
	app.setMemoryPipeline(pipeline)

	app.memoryPipelineScheduleMu.Lock()
	app.memoryPipelineScheduleSeq = 11
	app.memoryPipelineRunActive = true
	app.memoryPipelineScheduleMu.Unlock()

	app.runMemoryPipelineWhenIdle(11)

	app.memoryPipelineScheduleMu.Lock()
	timer := app.memoryPipelineTimer
	active := app.memoryPipelineRunActive
	app.memoryPipelineScheduleMu.Unlock()
	if timer == nil {
		t.Fatal("active memory pipeline did not defer later run")
	}
	if !active {
		t.Fatal("deferred active run marker was cleared too early")
	}
	_, lastRun, _ := pipeline.Status()
	if !lastRun.IsZero() {
		t.Fatal("memory pipeline started a second run while previous run was active")
	}
}

func TestMemoryPipelinePanicRecoversAndReschedules(t *testing.T) {
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	app := newProjectSearchTestApp(t)
	app.memoryPipelineDebounce = 1 * time.Millisecond
	app.setMemoryPipeline(memory.NewPipeline(nil, nil, nil, nil, nil))
	app.memoryPipelineScheduleMu.Lock()
	app.memoryPipelineScheduleSeq = 21
	app.memoryPipelineScheduleMu.Unlock()

	app.runMemoryPipelineWhenIdle(21)

	app.memoryPipelineScheduleMu.Lock()
	timer := app.memoryPipelineTimer
	active := app.memoryPipelineRunActive
	runSeq := app.memoryPipelineRunSeq
	app.memoryPipelineScheduleMu.Unlock()
	if active || runSeq != 0 {
		t.Fatalf("panic cleanup left active=%v runSeq=%d", active, runSeq)
	}
	if timer == nil {
		t.Fatal("panic did not reschedule memory pipeline")
	}
}

func TestCreateRecentTaskAddsSearchableRecentTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	created := app.CreateRecentTask("  \u65b0\u4efb\u52a1  ")
	if created.Name != "\u65b0\u4efb\u52a1" {
		t.Fatalf("Name = %q, want new task title", created.Name)
	}
	if created.ProjectPath == "" || created.ID == "" {
		t.Fatalf("expected project identifiers, got %#v", created)
	}
	if !strings.Contains(filepath.Clean(created.ProjectPath), filepath.Clean(filepath.Join(".maclaw", "data", "tasks"))) {
		t.Fatalf("ProjectPath = %q, want a synthetic task path under data/tasks", created.ProjectPath)
	}
	if created.EntryCount != 1 {
		t.Fatalf("EntryCount = %d, want 1", created.EntryCount)
	}
	if !created.HasOutput {
		t.Fatalf("HasOutput = false, want true for manual task")
	}
	taskFile := filepath.Join(created.ProjectPath, "task.md")
	content, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", taskFile, err)
	}
	if !strings.Contains(string(content), "# \u65b0\u4efb\u52a1") {
		t.Fatalf("task file content = %q, want task title", content)
	}

	found := false
	for _, result := range app.SearchProjects("\u65b0\u4efb\u52a1", 10) {
		if result.ProjectPath == created.ProjectPath && result.Name == "\u65b0\u4efb\u52a1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("created task was not returned by SearchProjects")
	}
}

func TestSearchProjectsFiltersNonOutputRecords(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	now := time.Now()

	if err := app.memoryStore.Save(memory.Entry{
		Title:      "Small Talk Continue",
		Content:    "Task: continue\nResult: ok",
		Category:   memory.CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", filepath.Join(app.GetDataDir(), "tasks", "small-talk")},
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("Save non-output: %v", err)
	}
	if err := app.memoryStore.Save(memory.Entry{
		Title:      "Improve Task Management Filtering",
		Content:    "Task: task management\nResult: Added has_output filtering",
		Category:   memory.CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", filepath.Join(app.GetDataDir(), "tasks", "output-task")},
		CreatedAt:  now,
		UpdatedAt:  now.Add(time.Second),
	}); err != nil {
		t.Fatalf("Save output: %v", err)
	}

	results := app.SearchProjects("", 10)
	if len(results) != 1 {
		t.Fatalf("SearchProjects returned %d records, want 1: %+v", len(results), results)
	}
	if results[0].Name != "Improve Task Management Filtering" || !results[0].HasOutput {
		t.Fatalf("result = %+v, want output-backed task", results[0])
	}
}

func TestRecoverManagedTaskRecordsFromDiskRestoresMissingIndexRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.disableBackgroundEmbeddingForTest = true

	created := app.CreateTask("磁盘恢复任务", "")
	coding := app.CreateTaskWithMode("本地编程恢复", "", "coding_dev")
	if created.ProjectPath == "" || coding.ProjectPath == "" {
		t.Fatalf("setup paths created=%q coding=%q", created.ProjectPath, coding.ProjectPath)
	}
	if err := os.WriteFile(filepath.Join(coding.ProjectPath, stickyCodingMemoryFileName), []byte(`{"kind":"local"}`), 0o644); err != nil {
		t.Fatalf("write coding workbench: %v", err)
	}

	hidden := app.CreateTask("Hidden restore", "")
	if hidden.ProjectPath == "" {
		t.Fatal("CreateTask hidden returned empty path")
	}
	app.HideTask(hidden.ProjectPath)

	stampedAt := time.Date(2026, 3, 1, 12, 0, 0, 0, time.Local)
	stampedDir := filepath.Join(app.GetDataDir(), "tasks", fmt.Sprintf("stamped-restore-%d", stampedAt.UnixNano()))
	if err := os.MkdirAll(stampedDir, 0o755); err != nil {
		t.Fatalf("mkdir stamped: %v", err)
	}
	stampedFile := filepath.Join(stampedDir, "task.md")
	if err := os.WriteFile(stampedFile, []byte(fmt.Sprintf("# 带时间戳恢复\n\nCreated from task management.\nTask ID: %d\n", stampedAt.UnixNano())), 0o644); err != nil {
		t.Fatalf("write stamped task.md: %v", err)
	}
	if err := os.Chtimes(stampedFile, stampedAt, stampedAt); err != nil {
		t.Fatalf("chtimes stamped task.md: %v", err)
	}

	forkDir := filepath.Join(app.GetDataDir(), "tasks", "fork-restore-1787000000000000001")
	if err := os.MkdirAll(forkDir, 0o755); err != nil {
		t.Fatalf("mkdir fork: %v", err)
	}
	if err := os.WriteFile(filepath.Join(forkDir, "task.md"), []byte("# Forked restore\n\nOpened from task management.\nSource task: "+created.ProjectPath+"\nFork ID: 1\n"), 0o644); err != nil {
		t.Fatalf("write fork task.md: %v", err)
	}

	memoryDir := memory.DataDirStoreDir(app.getMaclawBaseDir())
	if app.memoryStore != nil {
		app.memoryStore.Stop()
	}
	app.memoryStore = nil
	// Wipe active memories while preserving SQLite task_prefs to verify restart
	// task recovery from disk + persisted preferences.
	dbPath := filepath.Join(memoryDir, "memory.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open memory.db: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM memories; DELETE FROM memories_fts; DELETE FROM memories_fts_rowid;`); err != nil {
		_ = db.Close()
		t.Fatalf("clear memories table: %v", err)
	}
	_ = db.Close()

	app.ensureMemoryStore()
	listed := app.ListTasks(50)
	paths := map[string]bool{}
	var codingItem ProjectSearchResult
	var stampedItem ProjectSearchResult
	for _, item := range listed {
		paths[item.ProjectPath] = true
		if item.ProjectPath == coding.ProjectPath {
			codingItem = item
		}
		if item.ProjectPath == stampedDir {
			stampedItem = item
		}
	}
	if !paths[created.ProjectPath] || !paths[coding.ProjectPath] || !paths[stampedDir] {
		t.Fatalf("ListTasks after restart = %#v, want recovered created, coding, and stamped tasks", paths)
	}
	if got, err := time.Parse(time.RFC3339, stampedItem.CreatedAt); err != nil || !got.Equal(stampedAt) {
		t.Fatalf("stamped CreatedAt = %q err=%v, want %s", stampedItem.CreatedAt, err, stampedAt.Format(time.RFC3339))
	}
	if got, err := time.Parse(time.RFC3339, stampedItem.LastActivity); err != nil || !got.Equal(stampedAt) {
		t.Fatalf("stamped LastActivity = %q err=%v, want %s", stampedItem.LastActivity, err, stampedAt.Format(time.RFC3339))
	}
	if paths[hidden.ProjectPath] {
		t.Fatalf("ListTasks recovered hidden task %q", hidden.ProjectPath)
	}
	if paths[forkDir] {
		t.Fatalf("ListTasks recovered forked task %q", forkDir)
	}
	if !projectRecordHasTag(memory.ProjectRecord{Tags: codingItem.Tags}, taskCodingDevTag) {
		t.Fatalf("recovered coding tags = %#v, want coding_dev", codingItem.Tags)
	}

	if n := app.recoverManagedTaskRecordsFromDisk(); n != 0 {
		t.Fatalf("second recover wrote %d records, want 0", n)
	}
}

func TestRecoveredTaskMetadataHelpers(t *testing.T) {
	t.Parallel()
	if !isRecoveredForkedTaskContent("# Forked\n\nOpened from task management.\nSource task: C:/tasks/src\nFork ID: 1\n") {
		t.Fatal("fork content should be detected")
	}
	if isRecoveredForkedTaskContent("# Chat\n\nCreated from task management.\nNotes mention Fork ID: only in prose.\n") {
		t.Fatal("prose mentioning Fork ID should not look like a fork")
	}
	createdAt := recoveredTaskCreatedAt(fmt.Sprintf("Task ID: %d\n", time.Date(2026, 3, 1, 12, 0, 0, 0, time.Local).UnixNano()), "")
	if createdAt.IsZero() || createdAt.Year() != 2026 || createdAt.Month() != time.March {
		t.Fatalf("createdAt = %v, want March 2026 from Task ID", createdAt)
	}

	title, tags := inferRecoveredTaskMetadata(
		`C:\Users\me\.maclaw\data\tasks\本地编程-1787000000001`,
		"# 贪吃蛇\n\nCreated from task management.\nWorking directory: C:\\Users\\me\\Desktop\\prog-test\n",
	)
	if title != "贪吃蛇" {
		t.Fatalf("title = %q, want 贪吃蛇", title)
	}
	if !projectRecordHasTag(memory.ProjectRecord{Tags: tags}, taskCodingDevTag) {
		t.Fatalf("tags = %#v, want coding_dev from directory name", tags)
	}
	if recentTaskWorkingDirFromTags(tags) == "" {
		t.Fatalf("tags = %#v, want working_dir", tags)
	}

	expertID := recoveredExpertIDFromTaskContent("AI expert task. Reopen this task to continue working with expert: paper-review.")
	if expertID != "paper-review" {
		t.Fatalf("expert id = %q, want paper-review", expertID)
	}
	if recoveredExpertIDFromTaskContent("Talk about an AI expert: not-an-id") != "" {
		t.Fatal("loose expert: mention should not become a source tag")
	}
	if recoveredCodingMode("search-remote-papers-1", "") != "" {
		t.Fatal("generic remote/coding directory names must not force a coding mode")
	}

	merged := mergeRecoveredTaskTags(
		[]string{taskForkedTag, "remote_host:10.0.0.1", taskRemoteCodingDevTag, taskGitServiceTagPrefix + "github", taskGitRepoTagPrefix + "acme/app"},
		[]string{taskLegacyManualTag, taskLegacyRecentTag, "C:/tasks/keep", taskManagementTag},
	)
	if projectRecordHasTag(memory.ProjectRecord{Tags: merged}, taskForkedTag) {
		t.Fatalf("merged tags = %#v, must drop forked_task", merged)
	}
	if !projectRecordHasTag(memory.ProjectRecord{Tags: merged}, taskRemoteCodingDevTag) {
		t.Fatalf("merged tags = %#v, want preserved remote coding tag", merged)
	}
	if !projectRecordHasTag(memory.ProjectRecord{Tags: merged}, taskGitServiceTagPrefix+"github") ||
		!projectRecordHasTag(memory.ProjectRecord{Tags: merged}, taskGitRepoTagPrefix+"acme/app") {
		t.Fatalf("merged tags = %#v, want preserved repository association", merged)
	}
}

func TestStripTaskDirTimestampSuffix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		want string
	}{
		{"长江学者申请-1788863843672061400", "长江学者申请"},
		{"码卡龙9-19演讲ppt-1788765400560920", "码卡龙9-19演讲ppt"},
		{"search-remote-papers-1", "search-remote-papers-1"},
		{"年度报告-2024", "年度报告-2024"},
		{"no-dash", "no-dash"},
		{"-1788863843672061400", "-1788863843672061400"},
		{"trailing-", "trailing-"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := stripTaskDirTimestampSuffix(tc.name); got != tc.want {
			t.Fatalf("stripTaskDirTimestampSuffix(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestListTasksOnlyShowsExplicitTaskManagementRecords(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	now := time.Now()

	if err := app.memoryStore.Save(memory.Entry{
		Title:      "Automatic sediment",
		Content:    "Task: automatic\nResult: generated",
		Category:   memory.CategoryProjectKnowledge,
		SourceType: "task_sediment",
		Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", filepath.Join(app.GetDataDir(), "tasks", "auto")},
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("Save automatic sediment: %v", err)
	}

	created := app.CreateTask("Explicit created task", "")
	saved := app.createTaskRecord("Explicit saved task", "# Explicit saved task\n", []string{taskManagementTag, taskUserSavedTag}, true)
	forked := app.ForkRecentTask(created.ProjectPath)
	if created.ProjectPath == "" || saved.ProjectPath == "" || forked.ProjectPath == "" {
		t.Fatalf("setup task paths created=%q saved=%q forked=%q", created.ProjectPath, saved.ProjectPath, forked.ProjectPath)
	}

	results := app.ListTasks(20)
	paths := map[string]bool{}
	for _, result := range results {
		paths[result.ProjectPath] = true
	}
	if !paths[created.ProjectPath] || !paths[saved.ProjectPath] {
		t.Fatalf("ListTasks paths = %#v, want explicit created and saved tasks", paths)
	}
	if paths[forked.ProjectPath] {
		t.Fatalf("ListTasks included forked task path %q", forked.ProjectPath)
	}
	if paths[filepath.Join(app.GetDataDir(), "tasks", "auto")] {
		t.Fatalf("ListTasks included automatic sediment path")
	}
}

// The CategoryTaskArtifact row written on task creation is the task's
// identity/sidebar record, not a delivered artifact. It must stay classified
// as a durable task-management entry so scene-index consumers (for example the
// phone remote-control detail view) can filter it out of RecentArtifacts and
// never offer it as a downloadable file.
func TestCreateTaskRecordWritesDurableIdentityEntry(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()

	created := app.CreateTask("Identity row task", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty path")
	}

	var identity *memory.Entry
	for _, e := range app.memoryStore.List(memory.CategoryTaskArtifact, "") {
		e := e
		if e.SourceURL == filepath.Join(created.ProjectPath, "task.md") ||
			strings.Contains(strings.ToLower(e.SourceURL), strings.ToLower(created.ProjectPath)) {
			identity = &e
			break
		}
	}
	if identity == nil {
		t.Fatalf("no task artifact row for %q; entries=%#v", created.ProjectPath, app.memoryStore.List(memory.CategoryTaskArtifact, ""))
	}
	if memory.MapToCanonical(identity.Category) != memory.CategoryTaskArtifact {
		t.Fatalf("identity category=%q, want task artifact", identity.Category)
	}
	if identity.SourceType != "manual" {
		t.Fatalf("identity SourceType=%q, want manual", identity.SourceType)
	}
	if !memory.IsDurableTaskManagementEntry(identity) {
		t.Fatalf("identity row not durable task-management; tags=%v", identity.Tags)
	}
	// The SourceURL still points at the task's own task.md, which is precisely
	// why downstream artifact lists must drop it instead of surfacing it as a
	// file the phone can download.
	if !strings.HasSuffix(strings.ReplaceAll(identity.SourceURL, "\\", "/"), "/task.md") {
		t.Fatalf("identity SourceURL=%q, want .../task.md", identity.SourceURL)
	}
}

// Regression: a brand-new empty task must not surface its identity/sidebar row
// as a downloadable artifact on the phone remote-control detail view. The
// scene RecentArtifacts and the remote detail's Artifacts both come out empty.
// A workflow_output_ref is listed only when its absolute SourceURL was also
// recorded in the conversation LocalFilePaths that fetch_file accepts.
func TestRemoteControlTaskDetailFiltersNonDownloadableArtifacts(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()

	created := app.CreateTask("Artifact filter task", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty path")
	}

	// (1) Fresh task: the identity row is filtered out of the scene's
	// RecentArtifacts, so the snapshot exposes none.
	snap := app.remoteControlTaskSnapshot(created.ProjectPath)
	if len(snap.RecentArtifacts) != 0 {
		t.Fatalf("fresh task RecentArtifacts=%+v, want empty", snap.RecentArtifacts)
	}

	// (2) The remote detail view returns a zero-length Artifacts list (and a
	// non-nil empty slice, never a fake identity record).
	detail, err := app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail: %v", err)
	}
	if len(detail.Artifacts) != 0 {
		t.Fatalf("fresh task detail Artifacts=%+v, want empty", detail.Artifacts)
	}
	if detail.Artifacts == nil {
		t.Fatal("detail Artifacts is nil, want non-nil empty slice")
	}

	// (3) An existing regular file is not enough. SourceURL is often a source
	// pointer (task.md, a markdown/session ref). The phone card must list only
	// absolute paths recorded in LocalFilePaths, the same set fetch_file serves.
	dir := t.TempDir()
	outFile := filepath.Join(dir, "report.txt")
	pointer := filepath.Join(created.ProjectPath, "task.md")
	relative := "notes.md"
	if err := os.WriteFile(outFile, []byte("delivered output"), 0o644); err != nil {
		t.Fatalf("write artifact file: %v", err)
	}
	if err := os.WriteFile(pointer, []byte("# task"), 0o644); err != nil {
		t.Fatalf("write source pointer: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, relative), []byte("session note"), 0o644); err != nil {
		t.Fatalf("write relative ref: %v", err)
	}
	now := time.Now()
	saveArtifact := func(title, sourceURL string, at time.Time) {
		t.Helper()
		if err := app.memoryStore.Save(memory.Entry{
			Title: title, Content: title,
			Category: memory.CategoryTaskArtifact, SourceType: "workflow_output_ref",
			SourceURL: sourceURL, Boundary: &memory.MemoryBoundary{ProjectPath: created.ProjectPath},
			CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatalf("Save %s: %v", title, err)
		}
	}
	saveArtifact("Delivered report", outFile, now)
	saveArtifact("Task identity pointer", pointer, now.Add(time.Second))
	saveArtifact("Relative session ref", relative, now.Add(2*time.Second))
	if err := app.memoryStore.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Without a transcript record, even the real file must stay off the card.
	detail, err = app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail before delivery: %v", err)
	}
	if len(detail.Artifacts) != 0 {
		t.Fatalf("undelivered Artifacts=%+v, want empty", detail.Artifacts)
	}

	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)
	app.aiConversationMemory = mem
	app.remoteSessions = NewRemoteSessionManager(app)
	app.interactionInfraDone.Store(true)
	handler := NewIMMessageHandler(app, app.remoteSessions)
	app.imHandler = handler
	handler.memory.Save(projectSessionOwnerID(created.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "生成报告"},
		{Role: "assistant", Content: "已生成", LocalFilePaths: []string{outFile, "relative.txt"}},
	})

	detail, err = app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail after delivery: %v", err)
	}
	if len(detail.Artifacts) != 1 {
		t.Fatalf("detail Artifacts=%+v, want only the delivered file", detail.Artifacts)
	}
	got := detail.Artifacts[0]
	if got.SourceType != "workflow_output_ref" {
		t.Fatalf("artifact SourceType=%q, want workflow_output_ref", got.SourceType)
	}
	if got.SourceURL != outFile {
		t.Fatalf("artifact SourceURL=%q, want %q", got.SourceURL, outFile)
	}
	if !got.Downloadable {
		t.Fatalf("delivered file Downloadable=false, artifact=%+v", got)
	}

	// A delivery older than the 40-message phone window must still match
	// fetch_file, which scans the full transcript.
	older := filepath.Join(dir, "older.txt")
	if err := os.WriteFile(older, []byte("older delivery"), 0o644); err != nil {
		t.Fatalf("write older file: %v", err)
	}
	saveArtifact("Older delivery", older, now.Add(3*time.Second))
	if err := app.memoryStore.Flush(); err != nil {
		t.Fatalf("Flush older: %v", err)
	}
	longHistory := make([]agent.ConversationEntry, 0, 42)
	longHistory = append(longHistory, agent.ConversationEntry{
		Role: "assistant", Content: "early file", LocalFilePaths: []string{older},
	})
	for i := 0; i < 41; i++ {
		longHistory = append(longHistory, agent.ConversationEntry{
			Role: "user", Content: fmt.Sprintf("follow-up %d", i),
		})
	}
	handler.memory.Save(projectSessionOwnerID(created.ProjectPath), longHistory)
	detail, err = app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail long history: %v", err)
	}
	foundOlder := false
	for _, artifact := range detail.Artifacts {
		if artifact.SourceURL == older {
			foundOlder = true
		}
		if artifact.SourceURL == pointer || artifact.SourceURL == relative {
			t.Fatalf("source pointer survived long history: %+v", artifact)
		}
		if artifact.SourceURL != "" && !artifact.Downloadable {
			t.Fatalf("listed artifact is not downloadable: %+v", artifact)
		}
	}
	if !foundOlder {
		t.Fatalf("older delivery missing from Artifacts=%+v", detail.Artifacts)
	}
	if len(detail.Messages) != 40 {
		t.Fatalf("default window Messages=%d, want 40", len(detail.Messages))
	}
	if detail.MessageTotal != 42 {
		t.Fatalf("MessageTotal=%d, want 42", detail.MessageTotal)
	}
	wide, err := json.Marshal(map[string]any{
		"project_path":  created.ProjectPath,
		"history_limit": 400,
	})
	if err != nil {
		t.Fatalf("marshal wide body: %v", err)
	}
	detail, err = app.remoteControlTaskDetail(wide)
	if err != nil {
		t.Fatalf("remoteControlTaskDetail wide history: %v", err)
	}
	if len(detail.Messages) != 42 || detail.MessageTotal != 42 {
		t.Fatalf("wide window messages=%d total=%d, want 42/42", len(detail.Messages), detail.MessageTotal)
	}
	if detail.Messages[0].Content != "early file" {
		t.Fatalf("wide window head=%q, want early file", detail.Messages[0].Content)
	}
}

// mustRemoteControlTaskDetailBody builds the {"project_path": ...} request the
// remote control handler unmarshals for the task-detail operation.
func mustRemoteControlTaskDetailBody(t *testing.T, projectPath string) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(map[string]string{"project_path": projectPath})
	if err != nil {
		t.Fatalf("marshal detail body: %v", err)
	}
	return body
}

func TestRemoteControlTaskDetailUsesCodingAgentStateWhenSessionHasNoTurns(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	created := app.CreateTask("Completed coding task", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty path")
	}
	state := map[string]any{
		"project_path": created.ProjectPath,
		"history": []map[string]any{
			{"role": "user", "content": "修这个接口"},
			{"role": "assistant", "content": "已改完", "reasoning_content": "先看调用点"},
			{"role": "tool", "content": "hidden tool row"},
		},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(created.ProjectPath, codingAgentResumeFileName), raw, 0o644); err != nil {
		t.Fatalf("write coding agent state: %v", err)
	}

	detail, err := app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail: %v", err)
	}
	if detail.MessageTotal != 2 || len(detail.Messages) != 2 {
		t.Fatalf("fallback messages=%d total=%d, want 2/2: %+v", len(detail.Messages), detail.MessageTotal, detail.Messages)
	}
	if detail.Messages[0].Role != "user" || detail.Messages[0].Content != "修这个接口" {
		t.Fatalf("fallback user=%+v", detail.Messages[0])
	}
	if detail.Messages[1].ReasoningContent != "先看调用点" {
		t.Fatalf("fallback reasoning=%q", detail.Messages[1].ReasoningContent)
	}

	app.ensureInteractionInfra()
	handler := NewIMMessageHandler(app, NewRemoteSessionManager(app))
	app.imHandler = handler
	handler.memory.Save(projectSessionOwnerID(created.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "会话里已有这一轮"},
		{Role: "assistant", Content: "不要被状态文件替换"},
	})
	detail, err = app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail after session turns: %v", err)
	}
	if len(detail.Messages) != 2 || detail.Messages[0].Content != "会话里已有这一轮" {
		t.Fatalf("session turns replaced by state file: %+v", detail.Messages)
	}
	if detail.Messages[1].Content != "不要被状态文件替换" {
		t.Fatalf("session assistant=%q", detail.Messages[1].Content)
	}
}

func TestRemoteControlTaskDetailCodingAgentStateFiltersInternalRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	created := app.CreateTask("Coding task with internal rows", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty path")
	}
	state := map[string]any{
		"project_path": created.ProjectPath,
		"history": []map[string]any{
			{"role": "user", "content": "修这个接口"},
			{"role": "user", "content": "继续", "host_continuation": true},
			{"role": "assistant", "content": "先看调用点", "reasoning_content": "先看调用点", "finish_reason": "tool_calls", "tool_calls": []any{map[string]any{"name": "read_file"}}},
			{"role": "assistant", "content": "已改完"},
		},
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(created.ProjectPath, codingAgentResumeFileName), raw, 0o644); err != nil {
		t.Fatalf("write coding agent state: %v", err)
	}

	detail, err := app.remoteControlTaskDetail(mustRemoteControlTaskDetailBody(t, created.ProjectPath))
	if err != nil {
		t.Fatalf("remoteControlTaskDetail: %v", err)
	}
	// host_continuation user row and planning-echo assistant row must be hidden,
	// matching LoadProjectConversationHistory's visibleProjectConversationHistory.
	if len(detail.Messages) != 2 {
		t.Fatalf("messages=%d want 2: %+v", len(detail.Messages), detail.Messages)
	}
	if detail.Messages[0].Role != "user" || detail.Messages[0].Content != "修这个接口" {
		t.Fatalf("first=%+v", detail.Messages[0])
	}
	if detail.Messages[1].Role != "assistant" || detail.Messages[1].Content != "已改完" {
		t.Fatalf("second=%+v", detail.Messages[1])
	}
}

func TestSearchTasksCollapsesDuplicateCloudWorkspaceRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	workspaceID := "cws_duplicate"
	older := app.createTaskRecordWithWorkingDir("新建云端工作区任务", "# 新建云端工作区任务\n", []string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag(workspaceID)}, "C:/cloud/cws_duplicate", true)
	newer := app.createTaskRecordWithWorkingDir("码卡龙9.19演讲ppt", "# 码卡龙9.19演讲ppt\n", []string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag(workspaceID)}, "C:/cloud/cws_duplicate", true)
	if older.ProjectPath == "" || newer.ProjectPath == "" {
		t.Fatalf("setup paths older=%q newer=%q", older.ProjectPath, newer.ProjectPath)
	}
	results := app.ListTasks(20)
	count := 0
	for _, result := range results {
		if cloudWorkspaceIDFromTags(result.Tags) == workspaceID {
			count++
			if result.Name != "码卡龙9.19演讲ppt" {
				t.Fatalf("duplicate winner=%+v", result)
			}
		}
	}
	if count != 1 {
		t.Fatalf("cloud workspace rows=%d results=%+v", count, results)
	}
}

func TestSearchTasksCloudDedupUsesCustomName(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	workspaceID := "cws_custom_name"
	legacy := app.createTaskRecordWithWorkingDir("新建云端工作区任务", "# legacy\n", []string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag(workspaceID)}, "C:/cloud/cws_custom_name", true)
	renamed := app.createTaskRecordWithWorkingDir("新建云端工作区任务", "# placeholder\n", []string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag(workspaceID)}, "C:/cloud/cws_custom_name", true)
	app.memoryStore.ProjectIndex().SetCustomName(renamed.ProjectPath, "我的演讲稿")
	results := app.ListTasks(20)
	for _, result := range results {
		if cloudWorkspaceIDFromTags(result.Tags) == workspaceID {
			if result.ProjectPath != renamed.ProjectPath || result.Name != "我的演讲稿" {
				t.Fatalf("winner=%+v, want renamed custom task", result)
			}
			return
		}
	}
	t.Fatalf("workspace %q not found in results (legacy=%q renamed=%q)", workspaceID, legacy.ProjectPath, renamed.ProjectPath)
}

func TestCollapseDuplicateCloudWorkspaceRecordsUsesWorkingDirForLegacyTags(t *testing.T) {
	now := time.Now()
	records := []memory.ProjectRecord{
		{ProjectPath: "legacy", Name: "新建云端工作区任务", Tags: []string{
			taskManagementTag, cloudWorkspaceTag("cws_a"), cloudWorkspaceTag("cws_b"),
			recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant_default/cws_b"),
		}, LastActivity: now.Add(time.Minute)},
		{ProjectPath: "named-a", Name: "保留的 A", Tags: []string{taskManagementTag, cloudWorkspaceTag("cws_a")}, LastActivity: now},
	}
	got := collapseDuplicateCloudWorkspaceRecords(records)
	if len(got) != 2 {
		t.Fatalf("records=%+v, want both unrelated workspace rows", got)
	}
	if got[0].ProjectPath != "legacy" || got[1].ProjectPath != "named-a" {
		t.Fatalf("records order/content=%+v", got)
	}
}

func TestCloudWorkspaceTaskNameScoreTreatsTraditionalGenericTitleAsPlaceholder(t *testing.T) {
	if cloudWorkspaceTaskNameScore("新建雲端工作區任務") != 0 {
		t.Fatal("traditional generic title should score as placeholder")
	}
	if cloudWorkspaceTaskNameScore("长江学者申请") == 0 {
		t.Fatal("user title should stay meaningful")
	}
}

func TestCollapseDuplicateCloudWorkspaceRecordsPrefersNamedRegardlessOfOrder(t *testing.T) {
	records := []memory.ProjectRecord{
		{ProjectPath: "named", Name: "用户命名任务", Tags: []string{cloudWorkspaceTag("cws_x")}},
		{ProjectPath: "generic", Name: "新建云端工作区任务", Tags: []string{cloudWorkspaceTag("cws_x")}},
	}
	got := collapseDuplicateCloudWorkspaceRecords(records)
	if len(got) != 1 || got[0].ProjectPath != "named" {
		t.Fatalf("records=%+v, want named winner", got)
	}
}

func TestCollapseDuplicateCloudWorkspaceRecordsMergesWorkingDirOnlyRow(t *testing.T) {
	now := time.Now()
	records := []memory.ProjectRecord{
		{ProjectPath: "legacy", Name: "长江学者申请", Tags: []string{
			taskManagementTag, recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant_default/cws_scholar"),
		}, LastActivity: now},
		{ProjectPath: "tagged", Name: "长江学者申请", Tags: []string{
			taskManagementTag, cloudWorkspaceTag("cws_scholar"),
			recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant_default/cws_scholar"),
		}, LastActivity: now.Add(time.Minute)},
	}
	got := collapseDuplicateCloudWorkspaceRecords(records)
	if len(got) != 1 || got[0].ProjectPath != "tagged" {
		t.Fatalf("records=%+v, want tagged winner", got)
	}
}

func TestLocalCloudWorkspaceIDIgnoresRemoteCodingStrayTag(t *testing.T) {
	remote := memory.ProjectRecord{
		ProjectPath: "D:/tasks/remote-fix",
		Tags: []string{
			taskManagementTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("/var/www/app"),
		},
	}
	if got := localCloudWorkspaceID(remote); got != "" {
		t.Fatalf("remote SSH row id=%q, want empty", got)
	}
	cloud := memory.ProjectRecord{
		ProjectPath: "C:/data/cloud-workspaces/tenant/cws_math",
		Tags: []string{
			taskManagementTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant/cws_math"),
		},
	}
	if got := localCloudWorkspaceID(cloud); got != "cws_math" {
		t.Fatalf("cloud row id=%q", got)
	}
}

func TestNormalizeCloudWorkspaceTaskModeIsExclusive(t *testing.T) {
	if got := normalizeCloudWorkspaceTaskMode("remote_coding_dev"); got != "" {
		t.Fatalf("mode=%q, want exclusive cloud identity", got)
	}
	if got := normalizeCloudWorkspaceTaskMode("coding_dev"); got != "" {
		t.Fatalf("coding mode=%q, want exclusive cloud identity", got)
	}
	if got := normalizeCloudWorkspaceTaskMode(""); got != "" {
		t.Fatalf("chat mode=%q", got)
	}
	if got := cloudWorkspaceModeFromTags([]string{taskManagementTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_x")}); got != "" {
		t.Fatalf("sidecar mode=%q, want empty identity mode", got)
	}
}

func TestScrubCloudWorkspaceIdentityTagsDropsCodingAndRemote(t *testing.T) {
	got := scrubCloudWorkspaceIdentityTags([]string{
		taskManagementTag, taskCodingDevTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_scholar"),
		"remote_host:www.example.test", recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant/cws_scholar"),
	})
	if projectRecordHasTagLike(got, taskCodingDevTag) || projectRecordHasTagLike(got, taskRemoteCodingDevTag) || projectRecordHasTagLike(got, "remote_host:www.example.test") {
		t.Fatalf("overlap tags survived: %v", got)
	}
	if !projectRecordHasTagLike(got, cloudWorkspaceTag("cws_scholar")) || !projectRecordHasTagLike(got, taskManagementTag) {
		t.Fatalf("cloud identity dropped: %v", got)
	}
}

func TestListTasksScrubsCodingTagsFromCloudWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	created := app.createTaskRecordWithWorkingDir(
		"长江学者申请",
		"# 长江学者申请\n",
		[]string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag("cws_scholar"), taskCodingDevTag},
		"C:/data/cloud-workspaces/tenant/cws_scholar",
		true,
	)
	if created.ProjectPath == "" {
		t.Fatal("cloud task path empty")
	}
	for _, result := range app.ListTasks(20) {
		if result.ProjectPath != created.ProjectPath {
			continue
		}
		if projectRecordHasTagLike(result.Tags, taskCodingDevTag) || projectRecordHasTagLike(result.Tags, taskRemoteCodingDevTag) {
			t.Fatalf("list leaked coding identity tags: %v", result.Tags)
		}
		if !projectRecordHasTagLike(result.Tags, cloudWorkspaceTag("cws_scholar")) {
			t.Fatalf("cloud tag missing: %v", result.Tags)
		}
		return
	}
	t.Fatal("cloud workspace row missing from ListTasks")
}

func TestCodingModeForProjectRecordRemapsCloudRemoteOverlap(t *testing.T) {
	cloud := memory.ProjectRecord{
		ProjectPath: "C:/data/cloud-workspaces/tenant/cws_math",
		Tags: []string{
			taskManagementTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant/cws_math"),
		},
	}
	if got := codingModeForProjectRecord(cloud); got != "" {
		t.Fatalf("cloud+remote mode=%q, want exclusive cloud identity", got)
	}
	remote := memory.ProjectRecord{
		ProjectPath: "D:/tasks/remote-fix",
		Tags: []string{
			taskManagementTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("/var/www/app"),
		},
	}
	if got := codingModeForProjectRecord(remote); got != taskRemoteCodingDevTag {
		t.Fatalf("ssh mode=%q, want remote coding", got)
	}
	chat := memory.ProjectRecord{
		ProjectPath: "C:/data/cloud-workspaces/tenant/cws_chat",
		Tags:        []string{taskManagementTag, cloudWorkspaceTag("cws_chat")},
	}
	if got := codingModeForProjectRecord(chat); got != "" {
		t.Fatalf("cloud chat mode=%q, want empty", got)
	}
}

func TestCollapseDuplicateCloudWorkspaceRecordsDoesNotAbsorbRemoteCoding(t *testing.T) {
	now := time.Now()
	records := []memory.ProjectRecord{
		{ProjectPath: "remote", Name: "远程修复", Tags: []string{
			taskManagementTag, taskRemoteCodingDevTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("/var/www/app"),
		}, LastActivity: now.Add(time.Hour)},
		{ProjectPath: "cloud", Name: "人工智能数学基础", Tags: []string{
			taskManagementTag, cloudWorkspaceTag("cws_math"),
			recentTaskWorkingDirTag("C:/data/cloud-workspaces/tenant/cws_math"),
		}, LastActivity: now},
	}
	got := collapseDuplicateCloudWorkspaceRecords(records)
	if len(got) != 2 {
		t.Fatalf("records=%+v, want remote SSH and cloud workspace kept apart", got)
	}
}

func TestCapTaskSearchResultsKeepsOlderCloudWorkspace(t *testing.T) {
	results := []ProjectSearchResult{
		{ProjectPath: "local-new", Name: "newer chat", Tags: []string{taskManagementTag}},
		{ProjectPath: "local-mid", Name: "mid chat", Tags: []string{taskManagementTag}},
		{ProjectPath: "cloud-old", Name: "人工智能数学基础", Tags: []string{taskManagementTag, cloudWorkspaceTag("cws_math")}, WorkingDir: "C:/data/cloud-workspaces/tenant/cws_math"},
	}
	got := capTaskSearchResultsKeepingCloudWorkspaces(results, 2)
	if len(got) != 2 {
		t.Fatalf("got=%+v, want 2 rows", got)
	}
	foundCloud := false
	for _, result := range got {
		if result.ProjectPath == "cloud-old" {
			foundCloud = true
		}
	}
	if !foundCloud {
		t.Fatalf("older cloud workspace dropped: %+v", got)
	}
}

func TestTaskSearchLimitIsBounded(t *testing.T) {
	if got := taskSearchLimit(1); got != 50 {
		t.Fatalf("taskSearchLimit(1)=%d, want 50", got)
	}
	if got := taskSearchLimit(20); got != 80 {
		t.Fatalf("taskSearchLimit(20)=%d, want 80", got)
	}
	if got := taskSearchLimit(int(^uint(0) >> 1)); got != maxTaskSearchLimit {
		t.Fatalf("taskSearchLimit(maxint)=%d, want %d", got, maxTaskSearchLimit)
	}
}

func TestSearchTasksDoesNotInjectUnrelatedCloudWorkspaces(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	cloud := app.createTaskRecordWithWorkingDir(
		"人工智能数学基础",
		"# 人工智能数学基础\n",
		[]string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag("cws_math")},
		"C:/data/cloud-workspaces/tenant/cws_math",
		true,
	)
	if cloud.ProjectPath == "" {
		t.Fatal("cloud task path empty")
	}
	if created := app.CreateTask("unrelated local chat", ""); created.ProjectPath == "" {
		t.Fatal("local task empty")
	}
	results := app.SearchTasks("zzz-no-such-task-xyz", 20)
	for _, result := range results {
		if result.ProjectPath == cloud.ProjectPath {
			t.Fatalf("search injected unrelated cloud workspace: %+v", results)
		}
	}
}

func TestListTasksDoesNotDropVisibleCloudWorkspaceForHiddenDuplicate(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	named := app.createTaskRecordWithWorkingDir(
		"人工智能数学基础",
		"# named\n",
		[]string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag("cws_dup")},
		"C:/data/cloud-workspaces/tenant/cws_dup",
		true,
	)
	generic := app.createTaskRecordWithWorkingDir(
		"新建云端工作区任务",
		"# generic\n",
		[]string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag("cws_dup")},
		"C:/data/cloud-workspaces/tenant/cws_dup",
		true,
	)
	if named.ProjectPath == "" || generic.ProjectPath == "" {
		t.Fatal("setup paths empty")
	}
	app.memoryStore.ProjectIndex().SetHidden(named.ProjectPath, true)
	results := app.ListTasks(20)
	foundGeneric, foundNamed := false, false
	for _, result := range results {
		if result.ProjectPath == generic.ProjectPath {
			foundGeneric = true
		}
		if result.ProjectPath == named.ProjectPath {
			foundNamed = true
		}
	}
	if foundNamed {
		t.Fatalf("hidden named row must stay off the list: %+v", results)
	}
	if !foundGeneric {
		t.Fatalf("visible cloud row dropped after hidden duplicate merged: %+v", results)
	}
}

func TestListTasksKeepsOlderCloudWorkspaceWhenLimitIsFull(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	older := app.createTaskRecordWithWorkingDir(
		"人工智能数学基础",
		"# 人工智能数学基础\n",
		[]string{taskManagementTag, taskUserCreatedTag, cloudWorkspaceTag("cws_math")},
		"C:/data/cloud-workspaces/tenant/cws_math",
		true,
	)
	if older.ProjectPath == "" {
		t.Fatal("cloud task path empty")
	}
	for i := 0; i < 4; i++ {
		if created := app.CreateTask(fmt.Sprintf("newer local %d", i), ""); created.ProjectPath == "" {
			t.Fatalf("local task %d empty", i)
		}
	}
	results := app.ListTasks(2)
	foundCloud := false
	for _, result := range results {
		if result.ProjectPath == older.ProjectPath {
			foundCloud = true
		}
	}
	if !foundCloud {
		t.Fatalf("ListTasks(2)=%+v, want older cloud workspace kept", results)
	}
}

func TestListTasksFillsLimitPastRecentAutomaticRecords(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	now := time.Now()

	for i := 0; i < 60; i++ {
		if err := app.memoryStore.Save(memory.Entry{
			Title:      "Automatic sediment",
			Content:    "Task: automatic\nResult: generated",
			Category:   memory.CategoryProjectKnowledge,
			SourceType: "task_sediment",
			Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", filepath.Join(app.GetDataDir(), "tasks", fmt.Sprintf("auto-%d", i))},
			CreatedAt:  now.Add(time.Duration(i) * time.Second),
			UpdatedAt:  now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("Save automatic sediment %d: %v", i, err)
		}
	}
	created := app.CreateTask("Visible explicit task", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty project path")
	}

	results := app.ListTasks(1)
	if len(results) != 1 || results[0].ProjectPath != created.ProjectPath {
		t.Fatalf("ListTasks(1) = %+v, want explicit task %q", results, created.ProjectPath)
	}
}

func TestSearchTasksFillsLimitPastMoreRelevantAutomaticRecords(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	now := time.Now()
	for i := 0; i < 60; i++ {
		if err := app.memoryStore.Save(memory.Entry{
			Title:      "Find code automatic",
			Content:    "Task: automatic\nResult: generated",
			Category:   memory.CategoryProjectKnowledge,
			SourceType: "task_sediment",
			Tags:       []string{"task_sediment", "tangible_output", "output_tool:edit_file", filepath.Join(app.GetDataDir(), "tasks", fmt.Sprintf("search-auto-%d", i))},
			CreatedAt:  now.Add(time.Duration(i) * time.Second),
			UpdatedAt:  now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("Save automatic sediment %d: %v", i, err)
		}
	}
	created := app.CreateTask("Find code explicit task", "")
	results := app.SearchTasks("Find code", 1)
	if len(results) != 1 || results[0].ProjectPath != created.ProjectPath {
		t.Fatalf("SearchTasks = %+v, want explicit task %q", results, created.ProjectPath)
	}
}

func TestCreateRecentTaskUsesTaskNamePreview(t *testing.T) {
	app := newProjectSearchTestApp(t)

	created := app.CreateRecentTask("Draft task management filtering implementation")
	if created.Name != "Draft task management filtering implementation" {
		t.Fatalf("Name = %q, want task name", created.Name)
	}
	if created.Preview == "Manual task placeholder." {
		t.Fatalf("Preview = %q, want a user-facing task preview", created.Preview)
	}
}

func TestNormalizeCreateTaskMode(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"chat":              "",
		"coding_dev":        taskCodingDevTag,
		"CODING":            taskCodingDevTag,
		"programming":       taskCodingDevTag,
		"code":              taskCodingDevTag,
		"remote_coding_dev": taskRemoteCodingDevTag,
		"remote_coding":     taskRemoteCodingDevTag,
		"remote_code":       taskRemoteCodingDevTag,
	}
	for input, want := range cases {
		if got := NormalizeCreateTaskMode(input); got != want {
			t.Fatalf("NormalizeCreateTaskMode(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCreateRemoteCodingTaskTagsMetadata(t *testing.T) {
	app := newProjectSearchTestApp(t)
	hasTag := func(tags []string, target string) bool {
		for _, tag := range tags {
			if tag == target {
				return true
			}
		}
		return false
	}

	created := app.CreateRemoteCodingTask("Fix remote API", "10.0.0.8", "ubuntu", "/home/ubuntu/app", 22)
	if created.ProjectPath == "" {
		t.Fatal("CreateRemoteCodingTask returned empty project path")
	}
	if !hasTag(created.Tags, taskRemoteCodingDevTag) {
		t.Fatalf("tags = %#v, want remote_coding_dev", created.Tags)
	}
	if !hasTag(created.Tags, taskRemoteHostTagPrefix+"10.0.0.8") {
		t.Fatalf("tags = %#v, want remote_host", created.Tags)
	}
	if !hasTag(created.Tags, taskRemoteUserTagPrefix+"ubuntu") {
		t.Fatalf("tags = %#v, want remote_user", created.Tags)
	}
	if !hasTag(created.Tags, taskRemoteWorkDirTagPrefix+"/home/ubuntu/app") {
		t.Fatalf("tags = %#v, want remote_workdir", created.Tags)
	}
	// Password must never appear in tags.
	for _, tag := range created.Tags {
		if strings.Contains(strings.ToLower(tag), "password") || strings.Contains(tag, "secret") {
			t.Fatalf("tags must not contain password material: %#v", created.Tags)
		}
	}

	if empty := app.CreateRemoteCodingTask("x", "", "u", "/tmp", 22); empty.ProjectPath != "" {
		t.Fatal("missing host should fail")
	}

	// Host values that contain ":" (e.g. IPv6) must remain connectable.
	ipv6 := app.CreateRemoteCodingTask("ipv6", "2001:db8::1", "root", "/tmp/app", 22)
	if !hasTag(ipv6.Tags, taskRemoteHostTagPrefix+"2001:db8::1") {
		t.Fatalf("ipv6 host tags = %#v", ipv6.Tags)
	}
	meta, err := app.GetRemoteCodingTaskMeta(ipv6.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Host != "2001:db8::1" {
		t.Fatalf("GetRemoteCodingTaskMeta host=%q", meta.Host)
	}
}

func TestSanitizeTaskMetadataTagValue(t *testing.T) {
	if got := sanitizeTaskMetadataTagValue(" a:b\nc "); got != "a:b c" {
		t.Fatalf("sanitize = %q want %q", got, "a:b c")
	}
	if got := sanitizeTaskMetadataTagValue("2001:db8::1"); got != "2001:db8::1" {
		t.Fatalf("ipv6 sanitize = %q", got)
	}
	if got := sanitizeTaskMetadataTagValue("x\x00y"); got != "xy" {
		t.Fatalf("control strip = %q", got)
	}
	if got := normalizeSSHHostInput("[2001:db8::1]"); got != "2001:db8::1" {
		t.Fatalf("bracket ipv6 = %q", got)
	}
	if !looksLikeAbsoluteProjectPathTag(`D:\work\tasks\x`) || looksLikeAbsoluteProjectPathTag("remote_host:10.0.0.1") {
		t.Fatal("looksLikeAbsoluteProjectPathTag")
	}
	if shouldKeepTaskTagOnRemoteMetaUpdate("task_sediment") || !shouldKeepTaskTagOnRemoteMetaUpdate(taskRemoteCodingDevTag) {
		t.Fatal("shouldKeepTaskTagOnRemoteMetaUpdate")
	}
	if !shouldKeepTaskTagOnRemoteMetaUpdate(taskGitRepoTagPrefix + "acme/app") {
		t.Fatal("repository association must survive SSH metadata edits")
	}
}

func TestTestRemoteSSHConnectionValidation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if _, err := app.TestRemoteSSHConnection("", "u", "p", "/tmp", 22); err == nil {
		t.Fatal("expected missing host error")
	}
	if _, err := app.TestRemoteSSHConnection("h", "", "p", "/tmp", 22); err == nil {
		t.Fatal("expected missing user error")
	}
	if _, err := app.TestRemoteSSHConnection("h", "u", "", "/tmp", 22); err == nil {
		t.Fatal("expected missing password error")
	}
}

func TestUpdateRemoteCodingTaskMeta(t *testing.T) {
	app := newProjectSearchTestApp(t)
	hasTag := func(tags []string, target string) bool {
		for _, tag := range tags {
			if tag == target {
				return true
			}
		}
		return false
	}
	created := app.CreateRemoteCodingTask("Edit remote meta", "10.0.0.1", "dev", "/old/path", 22)
	if created.ProjectPath == "" {
		t.Fatal("create failed")
	}
	taskFile := filepath.Join(created.ProjectPath, "task.md")
	before, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("read task.md: %v", err)
	}
	if !strings.Contains(string(before), "Edit remote meta") && !strings.Contains(string(before), "Created from task management") {
		t.Fatalf("unexpected initial task.md body: %q", before)
	}
	if err := app.UpdateRemoteCodingTaskMeta(created.ProjectPath, "10.0.0.9", "ops", "/new/app", 2222); err != nil {
		t.Fatalf("UpdateRemoteCodingTaskMeta: %v", err)
	}
	meta, err := app.GetRemoteCodingTaskMeta(created.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Host != "10.0.0.9" || meta.User != "ops" || meta.Port != 2222 {
		t.Fatalf("meta=%+v", meta)
	}
	if meta.WorkDir != "/new/app" {
		t.Fatalf("workdir=%q want /new/app", meta.WorkDir)
	}
	// Re-read from index tags after update.
	pi := app.memoryStore.ProjectIndex()
	rec := pi.Get(created.ProjectPath)
	if rec == nil {
		t.Fatal("record missing")
	}
	if !hasTag(rec.Tags, taskRemoteHostTagPrefix+"10.0.0.9") {
		t.Fatalf("tags=%#v", rec.Tags)
	}
	if hasTag(rec.Tags, taskRemoteHostTagPrefix+"10.0.0.1") {
		t.Fatalf("old host should be replaced: %#v", rec.Tags)
	}
	if hasTag(rec.Tags, taskRemoteWorkDirTagPrefix+"/old/path") {
		t.Fatalf("old workdir should be replaced: %#v", rec.Tags)
	}
	if !hasTag(rec.Tags, taskRemoteWorkDirTagPrefix+"/new/app") {
		t.Fatalf("new workdir missing: %#v", rec.Tags)
	}
	after, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("read task.md after update: %v", err)
	}
	// Body must not be wiped to bare title — original create content kept.
	if !strings.Contains(string(after), "Created from task management") {
		t.Fatalf("task.md content wiped: %q", after)
	}
	if !strings.Contains(string(after), "Remote work directory: /new/app") {
		t.Fatalf("task.md missing workdir line: %q", after)
	}
	// Second update should rewrite the workdir line, not stack duplicates.
	if err := app.UpdateRemoteCodingTaskMeta(created.ProjectPath, "10.0.0.9", "ops", "/newer", 2222); err != nil {
		t.Fatalf("second update: %v", err)
	}
	after2, _ := os.ReadFile(taskFile)
	if c := strings.Count(string(after2), "Remote work directory:"); c != 1 {
		t.Fatalf("expected 1 workdir line, got %d in %q", c, after2)
	}
	// Non-remote task should reject.
	chat := app.CreateTask("plain", "")
	if err := app.UpdateRemoteCodingTaskMeta(chat.ProjectPath, "h", "u", "/w", 22); err == nil {
		t.Fatal("expected reject for non-remote task")
	}
}

func TestCreateRemoteCodingTaskReusesSameRemoteProject(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("First task", "10.0.0.8", "ubuntu", "/srv/app/", 22)
	if first.ProjectPath == "" {
		t.Fatal("first create failed")
	}

	// A different title and an equivalent trailing-slash variant must still
	// represent the same remote project.
	second := app.CreateRemoteCodingTask("Second task", "10.0.0.8", "ubuntu", "/srv/app", 2200)
	if second.ProjectPath != first.ProjectPath {
		t.Fatalf("duplicate remote task created: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}

	tasks := app.ListTasks(10)
	remoteCount := 0
	for _, task := range tasks {
		if projectRecordHasTagLike(task.Tags, taskRemoteCodingDevTag) {
			remoteCount++
		}
	}
	if remoteCount != 1 {
		t.Fatalf("remote task count=%d, want 1; tasks=%#v", remoteCount, tasks)
	}

	meta, err := app.GetRemoteCodingTaskMeta(first.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Port != 2200 || meta.WorkDir != "/srv/app" {
		t.Fatalf("reused task metadata = %+v", meta)
	}
}

func TestCreateRemoteOpsDiagnosisTaskMarksReusedRemoteTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	standard := app.CreateRemoteCodingTask("Remote task", "10.0.0.15", "deploy", "/srv/app", 22)
	if standard.ProjectPath == "" {
		t.Fatal("standard remote task creation failed")
	}
	diagnosis := app.CreateRemoteOpsDiagnosisTask("Diagnose incident", "10.0.0.15", "deploy", "/srv/app", 22)
	if diagnosis.ProjectPath != standard.ProjectPath {
		t.Fatalf("diagnosis task did not reuse target: got %q want %q", diagnosis.ProjectPath, standard.ProjectPath)
	}
	pi := app.memoryStore.ProjectIndex()
	rec := pi.Get(standard.ProjectPath)
	if rec == nil || !projectRecordHasTag(*rec, taskSourceRemoteOpsDiagnosisTag) {
		t.Fatalf("reused remote task is missing diagnosis tag: index=%#v entries=%#v", rec, app.memoryStore.List(memory.CategoryTaskArtifact, ""))
	}
	if status := app.GetCodingWorkbenchStatus(standard.ProjectPath); status.RemoteSafety != "diagnosis" {
		t.Fatalf("status remote safety = %q, want diagnosis", status.RemoteSafety)
	}
}

func TestLoadProjectTabIndexRestoresRemoteDiagnosisMetadata(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.CreateRemoteOpsDiagnosisTask("Diagnose incident", "ops.example.test", "deploy", "/srv/app", 2222)
	if task.ProjectPath == "" {
		t.Fatal("diagnosis task creation failed")
	}
	if msg := app.CreateProjectTabSession("proj-remote-incident", task.ProjectPath); msg == "" {
		t.Fatal("CreateProjectTabSession returned empty message")
	}

	got := app.LoadProjectTabIndex()
	if len(got) != 1 {
		t.Fatalf("LoadProjectTabIndex = %+v, want one entry", got)
	}
	if got[0].AgentMode != taskRemoteCodingDevTag || got[0].RemoteHost != "ops.example.test" || got[0].RemoteSafety != "diagnosis" {
		t.Fatalf("restored coding metadata = %+v, want remote diagnosis metadata", got[0])
	}
}

func TestLoadProjectTabIndexPreservesCreationOrderDespiteActivity(t *testing.T) {
	app := newProjectSearchTestApp(t)
	paths := []string{}
	for _, title := range []string{"First task", "Second task", "Third task"} {
		task := app.CreateRecentTask(title)
		if task.ProjectPath == "" {
			t.Fatalf("CreateRecentTask(%q) returned empty project path", title)
		}
		paths = append(paths, task.ProjectPath)
		if msg := app.CreateProjectTabSession("proj-"+strings.ToLower(strings.Split(title, " ")[0]), task.ProjectPath); msg == "" {
			t.Fatalf("CreateProjectTabSession(%q) returned empty message", title)
		}
	}

	persist := app.ensureProjectTabSessionPersist()
	index, err := persist.LoadIndex()
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	for i := range index.Tabs {
		index.Tabs[i].LastActiveAt = int64(1000 - i*100)
	}
	if err := persist.SaveIndex(index); err != nil {
		t.Fatalf("SaveIndex: %v", err)
	}

	got := app.LoadProjectTabIndex()
	if len(got) != len(paths) {
		t.Fatalf("LoadProjectTabIndex = %+v, want %d entries", got, len(paths))
	}
	for i, entry := range got {
		if entry.ProjectPath != paths[i] {
			t.Fatalf("entry %d project path = %q, want creation-order path %q", i, entry.ProjectPath, paths[i])
		}
	}
}

func TestCreateRemoteCodingTaskConcurrentCallsReuseOneProject(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const callers = 8
	results := make(chan ProjectSearchResult, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- app.CreateRemoteCodingTask(fmt.Sprintf("Concurrent %d", i), "10.0.0.9", "deploy", "/srv/app", 22)
		}(i)
	}
	wg.Wait()
	close(results)

	projectPath := ""
	for result := range results {
		if result.ProjectPath == "" {
			t.Fatal("concurrent create returned an empty project path")
		}
		if projectPath == "" {
			projectPath = result.ProjectPath
			continue
		}
		if result.ProjectPath != projectPath {
			t.Fatalf("concurrent duplicate remote task: first=%q result=%q", projectPath, result.ProjectPath)
		}
	}

	remoteCount := 0
	for _, task := range app.ListTasks(20) {
		if projectRecordHasTagLike(task.Tags, taskRemoteCodingDevTag) {
			remoteCount++
		}
	}
	if remoteCount != 1 {
		t.Fatalf("remote task count=%d, want 1", remoteCount)
	}
}

func TestUpdateRemoteCodingTaskMetaRejectsExistingRemoteProject(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("first", "10.0.0.10", "deploy", "/srv/first", 22)
	second := app.CreateRemoteCodingTask("second", "10.0.0.10", "deploy", "/srv/second", 22)
	if first.ProjectPath == "" || second.ProjectPath == "" {
		t.Fatal("failed to create remote task fixtures")
	}

	if err := app.UpdateRemoteCodingTaskMeta(first.ProjectPath, "10.0.0.10", "deploy", "/srv/second/", 2200); err == nil {
		t.Fatal("expected duplicate remote project update to be rejected")
	}
	meta, err := app.GetRemoteCodingTaskMeta(first.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.WorkDir != "/srv/first" {
		t.Fatalf("first task was incorrectly retargeted: %+v", meta)
	}
}

func TestCreateRemoteCodingTaskCreatesFreshTaskAfterHiddenRemoteProject(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("first", "10.0.0.11", "deploy", "/srv/app", 22)
	if first.ProjectPath == "" {
		t.Fatal("first create failed")
	}
	app.HideTask(first.ProjectPath)

	second := app.CreateRemoteCodingTask("retry", "10.0.0.11", "deploy", "/srv/app/", 2200)
	if second.ProjectPath == "" || second.ProjectPath == first.ProjectPath {
		t.Fatalf("hidden remote task should be replaced: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
	if got := app.FindRemoteCodingTaskByMeta("10.0.0.11", "deploy", "/srv/app"); got.ProjectPath != second.ProjectPath {
		t.Fatalf("active remote task lookup = %q, want %q", got.ProjectPath, second.ProjectPath)
	}
	if visible := app.ListTasks(10); len(visible) != 1 || visible[0].ProjectPath != second.ProjectPath {
		t.Fatalf("visible tasks = %#v, want replacement task", visible)
	}
}

func TestRenameTaskNormalizesPathAndKeepsDisplayNameInSync(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.CreateTask("Original task name", "")
	if task.ProjectPath == "" {
		t.Fatal("CreateTask returned an empty project path")
	}

	aliasedPath := strings.ReplaceAll(task.ProjectPath, "/", "\\") + "\\."
	if got := app.RenameTask(aliasedPath, "  Renamed task  "); got != "Renamed task" {
		t.Fatalf("RenameTask display name = %q, want %q", got, "Renamed task")
	}
	pi := app.memoryStore.ProjectIndex()
	if got := pi.GetDisplayName(task.ProjectPath); got != "Renamed task" {
		t.Fatalf("task index display name = %q, want %q", got, "Renamed task")
	}

	if got := app.RenameTask(task.ProjectPath, "  "); got != "Original task name" {
		t.Fatalf("RenameTask reset display name = %q, want original generated name", got)
	}
	if got := pi.CustomName(task.ProjectPath); got != "" {
		t.Fatalf("custom name after reset = %q, want empty", got)
	}
}

func TestDeleteTaskClearsRemoteTaskState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("first", "10.0.0.14", "deploy", "/srv/app", 22)
	if first.ProjectPath == "" {
		t.Fatal("first create failed")
	}
	app.RenameTask(first.ProjectPath, "Renamed task")
	app.PinTask(first.ProjectPath, true)
	if msg := app.CreateProjectTabSession("delete-remote-task", first.ProjectPath); msg == "" {
		t.Fatal("CreateProjectTabSession returned empty message")
	}
	// DeleteTask must purge workflow state even before an IM handler has been
	// initialized (for example, when deletion happens directly from the list).
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())
	ownerID := projectSessionOwnerID(first.ProjectPath)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: first.ProjectPath,
		Status:      workflow.StatusActive,
	}); err != nil {
		t.Fatalf("seed workflow state: %v", err)
	}

	if err := app.DeleteTask(first.ProjectPath); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if state, err := app.workflowV2.store.Load(ownerID); err != nil || state != nil {
		t.Fatalf("deleted task workflow remains: state=%#v err=%v", state, err)
	}
	pi := app.memoryStore.ProjectIndex()
	if rec := pi.Get(first.ProjectPath); rec != nil {
		t.Fatalf("deleted task still indexed: %+v", rec)
	}
	if pi.IsHidden(first.ProjectPath) || pi.IsArchived(first.ProjectPath) || pi.IsPinned(first.ProjectPath) || pi.CustomName(first.ProjectPath) != "" {
		t.Fatal("deleted task preferences were retained")
	}
	if index, err := app.ensureProjectTabSessionPersist().LoadIndex(); err != nil {
		t.Fatal(err)
	} else if len(index.Tabs) != 0 {
		t.Fatalf("deleted task sessions remain in index: %+v", index.Tabs)
	}
	if session, err := app.ensureProjectTabSessionPersist().LoadSession("delete-remote-task"); err != nil {
		t.Fatal(err)
	} else if session != nil {
		t.Fatalf("deleted task session file remains: %+v", session)
	}
	if _, err := os.Stat(first.ProjectPath); !os.IsNotExist(err) {
		t.Fatalf("deleted task workspace still exists, err=%v", err)
	}

	second := app.CreateRemoteCodingTask("retry", "10.0.0.14", "deploy", "/srv/app/", 2200)
	if second.ProjectPath == "" || second.ProjectPath == first.ProjectPath {
		t.Fatalf("deleted task was reused: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
	if msg := app.CreateProjectTabSession("new-remote-task", second.ProjectPath); msg == "" {
		t.Fatal("new remote task was treated as closed")
	}
}

func TestDeleteTaskReleasesDirectoryLockBeforeCleanup(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("lock", "10.0.0.14", "deploy", "/srv/app", 22)
	if first.ProjectPath == "" {
		t.Fatal("create failed")
	}
	if msg := app.CreateProjectTabSession("delete-lock", first.ProjectPath); msg == "" {
		t.Fatal("session was not created")
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		free()
		deleteTaskDurableStarted = nil
	})
	deleteTaskDurableStarted = func() {
		close(started)
		<-release
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.DeleteTask(first.ProjectPath)
	}()
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		free()
		t.Fatal("durable cleanup did not start")
	}

	createCh := make(chan string, 1)
	go func() {
		createCh <- app.CreateProjectTabSession("during-delete", first.ProjectPath)
	}()
	select {
	case msg := <-createCh:
		if msg != "" {
			free()
			t.Fatalf("create during delete returned %q", msg)
		}
	case <-time.After(3 * time.Second):
		free()
		t.Fatal("CreateProjectTabSession blocked while delete cleanup was in progress")
	}

	locked := make(chan struct{})
	go func() {
		app.tabWorkingDirMu.Lock()
		app.tabWorkingDirMu.Unlock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		free()
		t.Fatal("tabWorkingDirMu still held during durable cleanup")
	}

	app.SaveProjectTabConversation("delete-lock", []interface{}{
		map[string]string{"role": "user", "content": "late flush"},
	})

	free()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("DeleteTask: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("DeleteTask did not return after cleanup was released")
	}

	if rec := app.memoryStore.ProjectIndex().Get(first.ProjectPath); rec != nil {
		t.Fatalf("deleted task still indexed: %+v", rec)
	}
	if session, err := app.ensureProjectTabSessionPersist().LoadSession("delete-lock"); err != nil {
		t.Fatal(err)
	} else if session != nil {
		t.Fatalf("session survived delete: %+v", session)
	}
	if session, err := app.ensureProjectTabSessionPersist().LoadSession("during-delete"); err != nil {
		t.Fatal(err)
	} else if session != nil {
		t.Fatalf("create during delete wrote a session: %+v", session)
	}
	if _, err := os.Stat(first.ProjectPath); !os.IsNotExist(err) {
		t.Fatalf("task directory still exists, err=%v", err)
	}
}

func TestDeleteTaskRejectsExpertTabFlushUntilReturn(t *testing.T) {
	app := newProjectSearchTestApp(t)
	rec := app.CreateExpertTask("code-reviewer", "Code Reviewer")
	if rec.ProjectPath == "" {
		t.Fatal("CreateExpertTask failed")
	}
	tabID := expertTabSessionID("code-reviewer")
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        tabID,
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed expert tab session: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() {
		free()
		deleteTaskBeforeExpertTabRelease = nil
	})
	type flushResult struct {
		exists   bool
		deleting bool
		err      error
	}
	flushed := make(chan flushResult, 1)
	deleteTaskBeforeExpertTabRelease = func() {
		app.SaveProjectTabConversation(tabID, []interface{}{
			map[string]string{"role": "user", "content": "resurrected"},
		})
		session, err := persist.LoadSession(tabID)
		flushed <- flushResult{session != nil, app.projectTabDeleting(tabID), err}
		close(started)
		<-release
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.DeleteTask(rec.ProjectPath)
	}()
	var got flushResult
	select {
	case got = <-flushed:
	case <-time.After(15 * time.Second):
		free()
		t.Fatal("expert tab release hook did not run")
	}
	if got.err != nil {
		free()
		t.Fatal(got.err)
	}
	if !got.deleting {
		free()
		t.Fatal("expert tab tombstone was already cleared")
	}
	if got.exists {
		free()
		t.Fatal("flush during delete recreated the expert session")
	}

	free()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("DeleteTask: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("DeleteTask did not return")
	}
	if app.projectTabDeleting(tabID) {
		t.Fatal("expert tab tombstone survived DeleteTask")
	}
	app.SaveProjectTabConversation(tabID, []interface{}{
		map[string]string{"role": "user", "content": "fresh"},
	})
	session, err := persist.LoadSession(tabID)
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || !sessionSnapshotHasUserTurn(session.Conversation) {
		t.Fatalf("expert tab could not be saved after delete returned: %+v", session)
	}
}

func TestDeleteTaskClearsExpertSessionState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	rec := app.CreateExpertTask("code-reviewer", "Code Reviewer")
	if rec.ProjectPath == "" {
		t.Fatal("CreateExpertTask failed")
	}
	if got := app.expertIDForTaskPath(rec.ProjectPath); got != "code-reviewer" {
		t.Fatalf("expertIDForTaskPath = %q, want code-reviewer", got)
	}

	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)
	app.imHandler = &IMMessageHandler{memory: mem}
	// Pre-wire a hub client holding the same handler so DeleteTask's
	// cancelProjectTaskLoop does not rebuild the full production handler
	// (which requires GUI tool infrastructure unavailable in tests).
	app.ensureRemoteInfra()
	hub := NewRemoteHubClient(app, app.remoteSessions)
	hub.imHandler = app.imHandler
	app.remoteSessions.SetHubClient(hub)
	expertOwner := expertSessionUserID("code-reviewer")
	expertWorkDir := filepath.Join(t.TempDir(), "expert-workdir")
	if err := os.MkdirAll(expertWorkDir, 0o755); err != nil {
		t.Fatalf("MkdirAll expert workdir: %v", err)
	}
	app.assistantSessionWorkingDirs.Store(expertOwner, expertWorkDir)
	app.tabWorkingDirOverrides.Store(expertTabSessionID("code-reviewer"), expertWorkDir)
	mem.Save(expertOwner, []agent.ConversationEntry{{Role: "user", Content: "审查这个 PR 的改动"}})
	mem.UpsertUnfinishedSlot(expertOwner, &agent.UnfinishedTaskSlot{
		SlotID:   "expert-slot-1",
		UserID:   expertOwner,
		Status:   agent.UnfinishedTaskSlotStatusInterrupted,
		LastTask: "审查这个 PR 的改动",
		Source:   agent.UnfinishedTaskSlotSourceAppExit,
	})
	if err := app.ensureProjectTabSessionPersist().SaveSession(&TabSessionData{
		TabID:        expertTabSessionID("code-reviewer"),
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed expert tab session: %v", err)
	}

	if err := app.DeleteTask(rec.ProjectPath); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}

	if entries := mem.Load(expertOwner); len(entries) != 0 {
		t.Fatalf("expert conversation memory survives DeleteTask: %d entries", len(entries))
	}
	if slot := mem.GetUnfinishedSlot(expertOwner); slot != nil {
		t.Fatalf("expert unfinished slot survives DeleteTask: %#v", slot)
	}
	if session, err := app.ensureProjectTabSessionPersist().LoadSession(expertTabSessionID("code-reviewer")); err != nil {
		t.Fatal(err)
	} else if session != nil {
		t.Fatalf("expert tab session file remains: %+v", session)
	}
	if _, ok := app.assistantSessionWorkingDirs.Load(expertOwner); ok {
		t.Fatal("expert runtime working-directory override survives DeleteTask")
	}
	if _, ok := app.tabWorkingDirOverrides.Load(expertTabSessionID("code-reviewer")); ok {
		t.Fatal("expert tab working-directory override survives DeleteTask")
	}

	// Recreating the expert after deletion must start a genuinely fresh task.
	fresh := app.CreateExpertTask("code-reviewer", "Code Reviewer")
	if fresh.ProjectPath == "" {
		t.Fatal("expert recreate failed after delete")
	}
}

func TestDeleteOlderExpertTaskKeepsTheLiveConversation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	older := app.CreateExpertTask("expert-paper", "Paper reviewer")
	if older.ProjectPath == "" {
		t.Fatal("CreateExpertTask failed")
	}
	newer, err := app.CreateTaskUnified(TaskCreateOptions{
		Name:       "another deck",
		ExpertID:   "expert-paper",
		ExpertName: "Paper reviewer",
	})
	if err != nil {
		t.Fatalf("CreateTaskUnified: %v", err)
	}
	if newer.ProjectPath == "" || newer.ProjectPath == older.ProjectPath {
		t.Fatalf("newer task = %q, want a new record (older %q)", newer.ProjectPath, older.ProjectPath)
	}

	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)
	app.imHandler = &IMMessageHandler{memory: mem}
	app.ensureRemoteInfra()
	hub := NewRemoteHubClient(app, app.remoteSessions)
	hub.imHandler = app.imHandler
	app.remoteSessions.SetHubClient(hub)
	expertOwner := expertSessionUserID("expert-paper")
	mem.Save(expertOwner, []agent.ConversationEntry{{Role: "user", Content: "live conversation"}})
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        expertTabSessionID("expert-paper"),
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "live conversation"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed live expert session: %v", err)
	}

	// Removing an older task is a project-row operation. The newest task still
	// owns the expert tab, its session file, and its agent memory.
	if err := app.DeleteTask(older.ProjectPath); err != nil {
		t.Fatalf("DeleteTask older: %v", err)
	}
	if entries := mem.Load(expertOwner); len(entries) != 1 {
		t.Fatalf("live expert memory was cleared by deleting an older task: %+v", entries)
	}
	session, err := persist.LoadSession(expertTabSessionID("expert-paper"))
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || !sessionSnapshotHasUserTurn(session.Conversation) {
		t.Fatalf("live expert transcript was cleared by deleting an older task: %+v", session)
	}
}

func TestArchiveLiveExpertTaskPromotesTheNextConversation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.insertExpertTaskRecord("expert-paper", "Paper reviewer", "")
	if first.ProjectPath == "" {
		t.Fatal("first expert task was not created")
	}
	second, err := app.CreateTaskUnified(TaskCreateOptions{
		Name:       "another deck",
		ExpertID:   "expert-paper",
		ExpertName: "Paper reviewer",
	})
	if err != nil {
		t.Fatalf("CreateTaskUnified: %v", err)
	}
	if second.ProjectPath == "" || second.ProjectPath == first.ProjectPath {
		t.Fatalf("second task = %q, want a new record (first %q)", second.ProjectPath, first.ProjectPath)
	}

	persist := app.ensureProjectTabSessionPersist()
	// The older task keeps its own archived transcript; the live session is
	// still the second task's conversation.
	if err := persist.SaveSession(&TabSessionData{
		TabID:        expertTaskArchiveTabID(first.ProjectPath),
		ProjectPath:  first.ProjectPath,
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "first deck"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed older task archive: %v", err)
	}
	mem := agent.NewConversationMemory()
	t.Cleanup(mem.Stop)
	app.imHandler = &IMMessageHandler{memory: mem}
	expertOwner := expertSessionUserID("expert-paper")
	firstOwner := projectSessionOwnerID(first.ProjectPath)
	mem.Save(firstOwner, []agent.ConversationEntry{{Role: "user", Content: "first deck"}})
	mem.Save(expertOwner, []agent.ConversationEntry{{Role: "user", Content: "second deck"}})
	if err := persist.SaveSession(&TabSessionData{
		TabID:        expertTabSessionID("expert-paper"),
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "second deck"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed live expert session: %v", err)
	}

	// Archiving the live task retires its session and promotes the next task.
	app.retireExpertTaskSession("expert-paper", first.ProjectPath)

	session, err := persist.LoadSession(expertTabSessionID("expert-paper"))
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || !sessionSnapshotHasUserTurn(session.Conversation) {
		t.Fatalf("expert session was not promoted: %+v", session)
	}
	if got := strings.Join(conversationContentList(session.Conversation), "|"); got != "first deck" {
		t.Fatalf("promoted transcript = %q, want the older task's conversation", got)
	}
	entries := mem.Load(expertOwner)
	if len(entries) != 1 || stringifyProjectConversationContent(entries[0].Content) != "first deck" {
		t.Fatalf("promoted expert memory = %+v, want the older task's context", entries)
	}
}

func TestHideLiveExpertTaskRetiresTheSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.insertExpertTaskRecord("expert-paper", "Paper reviewer", "")
	second := app.insertExpertTaskRecord("expert-paper", "Paper reviewer", "")
	if first.ProjectPath == "" || second.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        expertTaskArchiveTabID(first.ProjectPath),
		ProjectPath:  first.ProjectPath,
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "first deck"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed older task archive: %v", err)
	}
	if err := persist.SaveSession(&TabSessionData{
		TabID:        expertTabSessionID("expert-paper"),
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "second deck"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed live expert session: %v", err)
	}

	app.HideTask(second.ProjectPath)

	pi := app.memoryStore.ProjectIndex()
	if !pi.IsHidden(second.ProjectPath) {
		t.Fatal("hidden expert task is still visible")
	}
	session, err := persist.LoadSession(expertTabSessionID("expert-paper"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(conversationContentList(session.Conversation), "|"); got != "first deck" {
		t.Fatalf("expert session = %q, want the promoted older task", got)
	}
}

func TestResetExpertConversationClearsThePreviousTaskWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	owner := expertSessionUserID("expert-paper")
	tabID := expertTabSessionID("expert-paper")
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        tabID,
		ProjectPath:  "D:/tasks/old-deck",
		WorkingDir:   "D:/tasks/old-deck/workspace",
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "old deck"}},
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	app.assistantSessionWorkingDirs.Store(owner, "D:/tasks/old-deck/workspace")
	app.tabWorkingDirOverrides.Store(tabID, "D:/tasks/old-deck/workspace")
	app.expertSessionTaskPaths.Store(owner, "D:/tasks/old-deck")

	app.resetExpertConversation("expert-paper")

	session, err := persist.LoadSession(tabID)
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || len(session.Conversation) != 0 || session.ProjectPath != "" || session.WorkingDir != "" {
		t.Fatalf("expert session was not fully reset: %+v", session)
	}
	if _, ok := app.assistantSessionWorkingDirs.Load(owner); ok {
		t.Fatal("expert owner kept the previous task's working directory")
	}
	if _, ok := app.tabWorkingDirOverrides.Load(tabID); ok {
		t.Fatal("expert tab kept the previous task's working-directory override")
	}
	if _, ok := app.expertSessionTaskPaths.Load(owner); ok {
		t.Fatal("expert session kept the previous task binding")
	}
}

func TestBindExpertTaskWorkspaceReplacesProcessDefault(t *testing.T) {
	app := newProjectSearchTestApp(t)
	userDir := filepath.Join(t.TempDir(), "homework")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	created := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", userDir)
	if created.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	owner := expertSessionUserID("builtin-pptx-maker")
	tabID := expertTabSessionID("builtin-pptx-maker")
	processDefault := corelib.EffectiveWorkspaceDir()
	app.assistantSessionWorkingDirs.Store(owner, processDefault)
	app.tabWorkingDirOverrides.Store(tabID, processDefault)

	app.bindExpertTaskWorkspace(owner, tabID, created.ProjectPath)

	if got := app.BoundWorkingDirForOwner(owner); normalizeProjectSessionPath(got) != normalizeProjectSessionPath(userDir) {
		t.Fatalf("expert working dir = %q, want the task directory %q", got, userDir)
	}

	otherDir := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", otherDir)
	app.bindExpertTaskWorkspace(owner, tabID, other.ProjectPath)
	if got := app.BoundWorkingDirForOwner(owner); normalizeProjectSessionPath(got) != normalizeProjectSessionPath(userDir) {
		t.Fatalf("a chosen directory was replaced: %q, want %q", got, userDir)
	}
}

func TestExpertTaskDoesNotInheritAnotherTasksWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const expertID = "builtin-pptx-maker"
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	if err := os.MkdirAll(firstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secondDir, 0o755); err != nil {
		t.Fatal(err)
	}
	first := app.insertExpertTaskRecord(expertID, "PPT", firstDir)
	second := app.insertExpertTaskRecord(expertID, "PPT", secondDir)
	if first.ProjectPath == "" || second.ProjectPath == "" || first.ProjectPath == second.ProjectPath {
		t.Fatalf("tasks = %q %q", first.ProjectPath, second.ProjectPath)
	}
	tabID := expertTabSessionID(expertID)
	firstOwner := expertTaskSessionUserID(expertID, first.ProjectPath)
	secondOwner := expertTaskSessionUserID(expertID, second.ProjectPath)
	app.tabWorkingDirOverrides.Store(tabID, firstDir)
	app.assistantSessionWorkingDirs.Store(firstOwner, firstDir)
	app.expertSessionTaskPaths.Store(firstOwner, first.ProjectPath)
	app.expertTabSessionOwners.Store(tabID, firstOwner)

	app.applyExpertTabWorkingDir(tabID, secondOwner, second.ProjectPath)
	if got := app.BoundWorkingDirForOwner(secondOwner); got != "" {
		t.Fatalf("second task took the previous tab directory %q", got)
	}
	app.expertTabSessionOwners.Store(tabID, secondOwner)
	app.bindExpertTaskWorkspace(secondOwner, tabID, second.ProjectPath)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(secondOwner)); got != normalizeProjectSessionPath(secondDir) {
		t.Fatalf("second task workspace = %q, want %q", got, secondDir)
	}
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("first task workspace changed to %q", got)
	}

	chip := filepath.Join(t.TempDir(), "chip")
	if err := os.MkdirAll(chip, 0o755); err != nil {
		t.Fatal(err)
	}
	app.tabWorkingDirOverrides.Store(tabID, chip)
	app.applyExpertTabWorkingDir(tabID, secondOwner, second.ProjectPath)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(secondOwner)); got != normalizeProjectSessionPath(chip) {
		t.Fatalf("follow-up send ignored the chosen directory, got %q want %q", got, chip)
	}

	app.tabWorkingDirOverrides.Store(tabID, secondDir)
	app.assistantSessionWorkingDirs.Store(secondOwner, secondDir)
	app.applyExpertTabWorkingDir(tabID, firstOwner, first.ProjectPath)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("returning to the first task took the second workspace %q", got)
	}
	app.expertTabSessionOwners.Store(tabID, firstOwner)
	app.bindExpertTaskWorkspace(firstOwner, tabID, first.ProjectPath)
	if got := normalizeProjectSessionPath(app.assistantTabWorkingDir(tabID)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("expert tab chip = %q, want the first task directory %q", got, firstDir)
	}
}

func TestProjectTabOfExpertTaskUsesTheTaskSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const expertID = "builtin-pptx-maker"
	dir := filepath.Join(t.TempDir(), "deck")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	created := app.insertExpertTaskRecord(expertID, "PPT", dir)
	if created.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	tabID := "proj-older-expert"
	_ = app.CreateProjectTabSession(tabID, created.ProjectPath)
	owner, path := app.assistantOwnerForTab(tabID)
	wantOwner := expertTaskSessionUserID(expertID, created.ProjectPath)
	if owner != wantOwner || normalizeProjectSessionPath(path) != normalizeProjectSessionPath(created.ProjectPath) {
		t.Fatalf("owner = %q path = %q, want %q %q", owner, path, wantOwner, created.ProjectPath)
	}
	app.assistantSessionWorkingDirs.Store(owner, dir)
	_ = app.GetTabWorkingDir(tabID)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(owner)); got != normalizeProjectSessionPath(dir) {
		t.Fatalf("reading the project tab cleared the task directory, got %q", got)
	}
}

func TestSetTabWorkingDirDoesNotMoveAnotherExpertTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const expertID = "builtin-pptx-maker"
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	custom := filepath.Join(t.TempDir(), "custom")
	for _, dir := range []string{firstDir, secondDir, custom} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first := app.insertExpertTaskRecord(expertID, "PPT", firstDir)
	second := app.insertExpertTaskRecord(expertID, "PPT", secondDir)
	if first.ProjectPath == "" || second.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	tabID := expertTabSessionID(expertID)
	firstOwner := expertTaskSessionUserID(expertID, first.ProjectPath)
	app.expertTabSessionOwners.Store(tabID, firstOwner)
	app.assistantSessionWorkingDirs.Store(firstOwner, firstDir)
	app.expertSessionTaskPaths.Store(firstOwner, first.ProjectPath)

	secondExec := app.recentTaskExecutionProjectPath(second.ProjectPath)
	if err := app.SetTabWorkingDir(tabID, secondExec); err != nil {
		t.Fatal(err)
	}
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("first task tools moved to %q", got)
	}
	if got := normalizeProjectSessionPath(app.assistantTabWorkingDir(tabID)); got != normalizeProjectSessionPath(secondExec) {
		t.Fatalf("tab chip = %q, want %q", got, secondExec)
	}
	if got := normalizeProjectSessionPath(fmt.Sprint(app.GetTabWorkingDir(tabID)["path"])); got != normalizeProjectSessionPath(secondExec) {
		t.Fatalf("chip read = %q, want %q", got, secondExec)
	}
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("reading the chip moved the first task to %q", got)
	}
	app.applyExpertTabWorkingDir(tabID, firstOwner, first.ProjectPath)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("follow-up send moved the first task to %q", got)
	}
	app.tabWorkingDirOverrides.Delete(tabID)
	_ = app.GetTabWorkingDir(tabID)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(firstDir) {
		t.Fatalf("cleared chip dropped the first task directory, got %q", got)
	}
	app.tabWorkingDirOverrides.Store(tabID, secondExec)

	if err := app.SetTabWorkingDir(tabID, custom); err != nil {
		t.Fatal(err)
	}
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(firstOwner)); got != normalizeProjectSessionPath(custom) {
		t.Fatalf("chosen directory = %q, want %q", got, custom)
	}
}

func TestBindExpertTaskWorkspaceUsesTaskWorkspaceWhenTagIsMissing(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", "")
	if created.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	want := normalizeProjectSessionPath(app.recentTaskExecutionProjectPath(created.ProjectPath))
	if want == "" || isProcessDefaultWorkspacePath(want) {
		t.Fatalf("task workspace = %q, want the task directory", want)
	}
	owner := expertSessionUserID("builtin-pptx-maker")
	tabID := expertTabSessionID("builtin-pptx-maker")
	processDefault := corelib.EffectiveWorkspaceDir()
	app.assistantSessionWorkingDirs.Store(owner, processDefault)
	app.tabWorkingDirOverrides.Store(tabID, processDefault)

	app.bindExpertTaskWorkspace(owner, tabID, created.ProjectPath)

	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(owner)); got != want {
		t.Fatalf("expert working dir = %q, want task workspace %q", got, want)
	}
}

func TestBindExpertTaskWorkspaceSurvivesTabReloadWithoutTabID(t *testing.T) {
	app := newProjectSearchTestApp(t)
	userDir := filepath.Join(t.TempDir(), "homework")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	created := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", userDir)
	if created.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	owner := expertSessionUserID("builtin-pptx-maker")
	tabID := expertTabSessionID("builtin-pptx-maker")
	processDefault := corelib.EffectiveWorkspaceDir()
	if err := app.persistAssistantTabWorkingDir(tabID, "", processDefault); err != nil {
		t.Fatal(err)
	}
	app.assistantSessionWorkingDirs.Store(owner, processDefault)
	app.tabWorkingDirOverrides.Store(tabID, processDefault)

	app.bindExpertTaskWorkspace(owner, "", created.ProjectPath)

	// The directory chip drops the in-memory override and reloads the tab file.
	app.tabWorkingDirOverrides.Delete(tabID)
	app.bindAssistantTabWorkingDir(tabID, owner)
	if got := normalizeProjectSessionPath(app.BoundWorkingDirForOwner(owner)); got != normalizeProjectSessionPath(userDir) {
		t.Fatalf("tab reload restored %q, want %q", got, userDir)
	}
}

func TestReleaseStaleExpertTaskWorkspaceClearsFileWrittenWithoutTabID(t *testing.T) {
	app := newProjectSearchTestApp(t)
	userDir := filepath.Join(t.TempDir(), "homework")
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	older := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", userDir)
	newer := app.insertExpertTaskRecord("builtin-pptx-maker", "PPT", filepath.Join(t.TempDir(), "next"))
	if older.ProjectPath == "" || newer.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	owner := expertSessionUserID("builtin-pptx-maker")
	tabID := expertTabSessionID("builtin-pptx-maker")
	app.bindExpertTaskWorkspace(owner, "", older.ProjectPath)

	app.releaseStaleExpertTaskWorkspace(owner, newer.ProjectPath, "")

	app.tabWorkingDirOverrides.Delete(tabID)
	app.bindAssistantTabWorkingDir(tabID, owner)
	if got := app.BoundWorkingDirForOwner(owner); got != "" {
		t.Fatalf("previous task directory survived the switch: %q", got)
	}
	session, err := app.ensureProjectTabSessionPersist().LoadSession(tabID)
	if err != nil {
		t.Fatal(err)
	}
	if session != nil && strings.TrimSpace(session.WorkingDir) != "" {
		t.Fatalf("persisted working directory survived the switch: %q", session.WorkingDir)
	}
}

func TestReleaseStaleExpertTaskWorkspaceForScheduledSwitch(t *testing.T) {
	app := newProjectSearchTestApp(t)
	older := app.insertExpertTaskRecord("expert-paper", "Paper reviewer", "")
	newer := app.insertExpertTaskRecord("expert-paper", "Paper reviewer", "")
	if older.ProjectPath == "" || newer.ProjectPath == "" {
		t.Fatal("expert task creation failed")
	}
	owner := expertSessionUserID("expert-paper")
	tabID := expertTabSessionID("expert-paper")
	oldDir := app.recentTaskExecutionProjectPath(older.ProjectPath)
	if oldDir == "" {
		t.Fatal("older task has no execution directory")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:      tabID,
		WorkingDir: oldDir,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	app.assistantSessionWorkingDirs.Store(owner, oldDir)
	app.tabWorkingDirOverrides.Store(tabID, oldDir)
	app.expertSessionTaskPaths.Store(owner, older.ProjectPath)

	app.releaseStaleExpertTaskWorkspace(owner, newer.ProjectPath, tabID)

	if got := app.BoundWorkingDirForOwner(owner); got != "" {
		t.Fatalf("stale task workspace survived the switch: %q", got)
	}
	if _, ok := app.tabWorkingDirOverrides.Load(tabID); ok {
		t.Fatal("stale tab working-directory override survived the switch")
	}
	session, err := persist.LoadSession(tabID)
	if err != nil {
		t.Fatal(err)
	}
	if session != nil && session.WorkingDir != "" {
		t.Fatalf("stale persisted working directory survived the switch: %q", session.WorkingDir)
	}
	if _, ok := app.expertSessionTaskPaths.Load(owner); ok {
		t.Fatal("stale task binding survived the switch")
	}

	// A directory the user explicitly chose is not the old task's own
	// workspace, so it follows the expert into the new task.
	userDir := filepath.Join(t.TempDir(), "user-chosen")
	app.assistantSessionWorkingDirs.Store(owner, userDir)
	app.expertSessionTaskPaths.Store(owner, older.ProjectPath)
	app.releaseStaleExpertTaskWorkspace(owner, newer.ProjectPath, tabID)
	if got := app.BoundWorkingDirForOwner(owner); got != userDir {
		t.Fatalf("user-chosen directory was dropped: %q, want %q", got, userDir)
	}
	if prev, _ := app.expertSessionTaskPaths.Load(owner); prev != normalizeProjectSessionPath(newer.ProjectPath) {
		t.Fatalf("expert task binding = %v, want %q", prev, newer.ProjectPath)
	}
}

func TestCreateRemoteCodingTaskReusesCanonicalPOSIXWorkDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateRemoteCodingTask("first", "10.0.0.12", "deploy", "/srv/app", 22)
	if first.ProjectPath == "" {
		t.Fatal("first create failed")
	}
	second := app.CreateRemoteCodingTask("retry", "10.0.0.12", "deploy", "/srv//app/./", 2200)
	if second.ProjectPath != first.ProjectPath {
		t.Fatalf("equivalent POSIX workdir was duplicated: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
	if matched := app.FindRemoteCodingTaskByMeta("10.0.0.12", "deploy", "/srv/other/../app/"); matched.ProjectPath != first.ProjectPath {
		t.Fatalf("canonical remote workdir lookup = %q, want %q", matched.ProjectPath, first.ProjectPath)
	}
}

func TestCreateRemoteCodingTaskKeepsCaseDistinctSSHUsersSeparate(t *testing.T) {
	app := newProjectSearchTestApp(t)
	lower := app.CreateRemoteCodingTask("lowercase account", "10.0.0.13", "deploy", "/srv/app", 22)
	upper := app.CreateRemoteCodingTask("uppercase account", "10.0.0.13", "Deploy", "/srv/app", 22)
	if lower.ProjectPath == "" || upper.ProjectPath == "" {
		t.Fatal("remote task creation failed")
	}
	if lower.ProjectPath == upper.ProjectPath {
		t.Fatalf("case-distinct SSH users were merged: %q", lower.ProjectPath)
	}
	if matched := app.FindRemoteCodingTaskByMeta("10.0.0.13", "deploy", "/srv/app"); matched.ProjectPath != lower.ProjectPath {
		t.Fatalf("lowercase user lookup = %q, want %q", matched.ProjectPath, lower.ProjectPath)
	}
	if matched := app.FindRemoteCodingTaskByMeta("10.0.0.13", "Deploy", "/srv/app"); matched.ProjectPath != upper.ProjectPath {
		t.Fatalf("uppercase user lookup = %q, want %q", matched.ProjectPath, upper.ProjectPath)
	}
}

func TestMergeTagsReplacePrefixed(t *testing.T) {
	existing := []string{
		"manual_task", "recent_task", "/task",
		taskRemoteHostTagPrefix + "old",
		taskRemoteWorkDirTagPrefix + "/old/path",
		"coding_extra",
	}
	desired := []string{
		"manual_task", "recent_task", "/task",
		taskRemoteHostTagPrefix + "new",
		taskRemoteWorkDirTagPrefix + "/new/app",
	}
	got := mergeTagsReplacePrefixed(existing, desired, remoteCodingMetaTagPrefixes)
	has := func(s string) bool {
		for _, t := range got {
			if t == s {
				return true
			}
		}
		return false
	}
	if !has(taskRemoteHostTagPrefix+"new") || has(taskRemoteHostTagPrefix+"old") {
		t.Fatalf("host replace failed: %#v", got)
	}
	if !has(taskRemoteWorkDirTagPrefix+"/new/app") || has(taskRemoteWorkDirTagPrefix+"/old/path") {
		t.Fatalf("workdir replace failed: %#v", got)
	}
	if !has("coding_extra") {
		t.Fatalf("should keep non-meta existing tag: %#v", got)
	}
}

func TestUpsertRemoteWorkDirContentLine(t *testing.T) {
	base := "# Title\n\nCreated from task management.\n"
	once := upsertRemoteWorkDirContentLine(base, "/a")
	if !strings.Contains(once, "Remote work directory: /a") {
		t.Fatalf("append failed: %q", once)
	}
	twice := upsertRemoteWorkDirContentLine(once, "/b")
	if strings.Count(twice, "Remote work directory:") != 1 {
		t.Fatalf("duplicate lines: %q", twice)
	}
	if !strings.Contains(twice, "Remote work directory: /b") {
		t.Fatalf("replace failed: %q", twice)
	}
	if !strings.Contains(twice, "Created from task management") {
		t.Fatalf("body wiped: %q", twice)
	}
}

func TestUpdateRemoteCodingTaskMetaSlashPathVariant(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateRemoteCodingTask("Path identity", "10.0.0.1", "dev", "/old", 22)
	if created.ProjectPath == "" {
		t.Fatal("create failed")
	}
	// UI may send forward-slash paths on Windows; update must still hit the same artifact.
	alt := strings.ReplaceAll(created.ProjectPath, `\`, `/`)
	if err := app.UpdateRemoteCodingTaskMeta(alt, "10.0.0.2", "ops", "/new", 22); err != nil {
		t.Fatalf("update via slash variant: %v", err)
	}
	meta, err := app.GetRemoteCodingTaskMeta(created.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Host != "10.0.0.2" || meta.WorkDir != "/new" {
		t.Fatalf("meta=%+v", meta)
	}
	rec := app.memoryStore.ProjectIndex().Get(created.ProjectPath)
	if rec == nil {
		t.Fatal("record missing")
	}
	hostTags := 0
	for _, tag := range rec.Tags {
		if strings.HasPrefix(tag, taskRemoteHostTagPrefix) {
			hostTags++
		}
	}
	if hostTags != 1 {
		t.Fatalf("want single remote_host tag, got %#v", rec.Tags)
	}
}

func TestBuildRemoteCodingMetaTags(t *testing.T) {
	tags := buildRemoteCodingMetaTags("h", "u", "/w", 0)
	if len(tags) != 4 || tags[2] != taskRemotePortTagPrefix+"22" {
		t.Fatalf("default port tags=%#v", tags)
	}
	if !isRemoteCodingMetaTag(taskRemoteHostTagPrefix + "x") {
		t.Fatal("isRemoteCodingMetaTag host")
	}
	if isRemoteCodingMetaTag(taskRemoteCodingDevTag) {
		t.Fatal("mode tag is not meta host/user/port/workdir")
	}
}

func TestCreateTaskWithModeTagsCodingDev(t *testing.T) {
	app := newProjectSearchTestApp(t)
	hasTag := func(tags []string, target string) bool {
		for _, tag := range tags {
			if tag == target {
				return true
			}
		}
		return false
	}

	ordinary := app.CreateTask("Ordinary chat task", "")
	if ordinary.ProjectPath == "" {
		t.Fatal("CreateTask returned empty project path")
	}
	if hasTag(ordinary.Tags, taskCodingDevTag) {
		t.Fatalf("ordinary CreateTask tags = %#v, did not expect coding_dev", ordinary.Tags)
	}

	coding := app.CreateTaskWithMode("Implement auth module", "", "coding_dev")
	if coding.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	if !hasTag(coding.Tags, taskCodingDevTag) {
		t.Fatalf("coding CreateTaskWithMode tags = %#v, want coding_dev", coding.Tags)
	}
	if !hasTag(coding.Tags, taskManagementTag) || !hasTag(coding.Tags, taskUserCreatedTag) {
		t.Fatalf("coding CreateTaskWithMode tags = %#v, want management + user_created", coding.Tags)
	}

	// Alias modes should also stamp coding_dev.
	aliased := app.CreateTaskWithMode("Fix bug with tools", "", "programming")
	if !hasTag(aliased.Tags, taskCodingDevTag) {
		t.Fatalf("alias CreateTaskWithMode tags = %#v, want coding_dev", aliased.Tags)
	}

	// History list must surface coding tags so the sidebar can show pure-coding badges.
	listed := app.ListTasks(50)
	foundCoding := false
	for _, item := range listed {
		if item.ProjectPath == coding.ProjectPath {
			foundCoding = true
			if !hasTag(item.Tags, taskCodingDevTag) {
				t.Fatalf("ListTasks coding tags = %#v, want coding_dev", item.Tags)
			}
		}
	}
	if !foundCoding {
		t.Fatal("ListTasks missing coding task")
	}
}

func TestCreateCodingTaskInheritsCurrentWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "prog-test")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", workingDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}

	created := app.CreateTaskWithMode("新建本地编程任务", "", "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	want := filepath.Clean(workingDir)
	if created.WorkingDir != want {
		t.Fatalf("WorkingDir = %q, want current working dir %q", created.WorkingDir, want)
	}
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != want {
		t.Fatalf("recentTaskExecutionProjectPath = %q, want %q", got, want)
	}
	root, err := codingWorkbenchBrowserLocalRoot(app, created.ProjectPath)
	if err != nil {
		t.Fatalf("codingWorkbenchBrowserLocalRoot: %v", err)
	}
	if filepath.Clean(root) != want {
		t.Fatalf("preview root = %q, want current working dir %q (not task dir %q)", root, want, created.ProjectPath)
	}
}

func TestCodingWorkbenchPreviewUsesTaskWorkingDirWhenDesktopDiffers(t *testing.T) {
	app := newProjectSearchTestApp(t)
	desktopDir := filepath.Join(t.TempDir(), "personal-intro")
	taskDir := filepath.Join(t.TempDir(), "test-prog")
	for _, dir := range []string{desktopDir, taskDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", dir, err)
		}
	}
	if err := app.SetTabWorkingDir("", desktopDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}

	created := app.CreateTaskWithMode("新建本地编程任务", taskDir, "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	if created.WorkingDir != filepath.Clean(taskDir) {
		t.Fatalf("WorkingDir = %q, want task dir %q", created.WorkingDir, filepath.Clean(taskDir))
	}
	// Preview listing happens before CreateProjectTabSession binds the owner
	// override. It must still use the task workspace, not the main-session dir.
	if got := app.EffectiveWorkingDirForOwner(projectSessionOwnerID(created.ProjectPath)); filepath.Clean(got) != filepath.Clean(taskDir) {
		t.Fatalf("unbound owner working dir = %q, want task dir %q (not desktop %q)", got, filepath.Clean(taskDir), filepath.Clean(desktopDir))
	}
	root, err := codingWorkbenchBrowserLocalRoot(app, created.ProjectPath)
	if err != nil {
		t.Fatalf("codingWorkbenchBrowserLocalRoot: %v", err)
	}
	if filepath.Clean(root) != filepath.Clean(taskDir) {
		t.Fatalf("preview root = %q, want task dir %q (not desktop %q)", root, filepath.Clean(taskDir), filepath.Clean(desktopDir))
	}
}

func TestSetTabWorkingDirSyncsCodingWorkbenchDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	initial := filepath.Join(t.TempDir(), "initial")
	next := filepath.Join(t.TempDir(), "next")
	for _, dir := range []string{initial, next} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", dir, err)
		}
	}
	if err := app.SetTabWorkingDir("", initial); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}

	created := app.CreateTaskWithMode("Snake game", "", "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	tabID := "proj-coding-workdir"
	if msg := app.CreateProjectTabSession(tabID, created.ProjectPath); msg == "" {
		t.Fatal("CreateProjectTabSession returned empty message")
	}
	if err := app.SetTabWorkingDir(tabID, next); err != nil {
		t.Fatalf("SetTabWorkingDir coding tab: %v", err)
	}

	want := filepath.Clean(next)
	if got := app.recentTaskWorkingDir(created.ProjectPath); got != want {
		t.Fatalf("persisted working dir = %q, want %q", got, want)
	}
	if got := app.GetTabWorkingDir(tabID)["path"]; got != want {
		t.Fatalf("tab working dir = %q, want %q", got, want)
	}
	root, err := codingWorkbenchBrowserLocalRoot(app, created.ProjectPath)
	if err != nil {
		t.Fatalf("codingWorkbenchBrowserLocalRoot: %v", err)
	}
	if filepath.Clean(root) != want {
		t.Fatalf("preview root = %q, want switched dir %q", root, want)
	}
}

func TestCodingWorkbenchWorkRootIgnoresTaskSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "prog-test")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", workingDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}

	// Legacy coding task: tagged coding_dev but no working_dir tag, so the
	// metadata helper still points at taskDir/workspace.
	created := app.createTaskRecordWithWorkingDir("legacy coding", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, "", true)
	if created.ProjectPath == "" {
		t.Fatal("createTaskRecordWithWorkingDir returned empty project path")
	}
	sandbox := filepath.Join(created.ProjectPath, "workspace")
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != sandbox {
		t.Fatalf("metadata exec path = %q, want sandbox %q (must stay unused)", got, sandbox)
	}

	want := filepath.Clean(workingDir)
	if got := app.codingWorkbenchLocalExecDir(created.ProjectPath); got != want {
		t.Fatalf("coding work root = %q, want current working dir %q", got, want)
	}
	root, err := codingWorkbenchBrowserLocalRoot(app, created.ProjectPath)
	if err != nil {
		t.Fatalf("codingWorkbenchBrowserLocalRoot: %v", err)
	}
	if filepath.Clean(root) != want {
		t.Fatalf("preview root = %q, want current working dir %q, not sandbox %q", root, want, sandbox)
	}

	h := &IMMessageHandler{app: app}
	if got := h.projectTabWorkDirForOwner(projectSessionOwnerID(created.ProjectPath)); got != want {
		t.Fatalf("tool cwd = %q, want current working dir %q", got, want)
	}
	staleSandbox := sandbox
	if got := h.liveLocalCodingExecDir(projectSessionOwnerID(created.ProjectPath), staleSandbox); got != want {
		t.Fatalf("live exec dir = %q, want current working dir %q (stale pending %q ignored)", got, want, staleSandbox)
	}
	planPath, _, remote, errMsg := h.resolveCodingPlanExecutionTarget(projectSessionOwnerID(created.ProjectPath), staleSandbox, stickyCodingWorkbenchMemory{
		Kind:        "local",
		ProjectPath: staleSandbox,
	})
	if remote {
		t.Fatal("expected local plan target")
	}
	if errMsg != "" {
		t.Fatalf("resolveCodingPlanExecutionTarget err=%q", errMsg)
	}
	if filepath.Clean(planPath) != want {
		t.Fatalf("plan target = %q, want current working dir %q", planPath, want)
	}
}

func TestRemoteCodingWorkbenchDoesNotUseLocalCurrentDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	localDir := filepath.Join(t.TempDir(), "local-cwd")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", localDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}
	created := app.CreateTaskWithMode("Remote coding", "", "remote_coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	if app.projectPathIsLocalCodingWorkbench(created.ProjectPath) {
		t.Fatal("remote coding task must not be treated as a local workbench")
	}
	root, err := codingWorkbenchBrowserLocalRoot(app, created.ProjectPath)
	if err != nil {
		t.Fatalf("codingWorkbenchBrowserLocalRoot: %v", err)
	}
	if filepath.Clean(root) == filepath.Clean(localDir) {
		t.Fatalf("remote preview listed local cwd %q", localDir)
	}

	h := &IMMessageHandler{app: app}
	owner := projectSessionOwnerID(created.ProjectPath)
	got := h.codingSessionWorkRoot(owner, stickyCodingWorkbenchMemory{})
	if filepath.Clean(got) == filepath.Clean(localDir) {
		t.Fatalf("remote slash root used local cwd %q (sticky kind empty)", localDir)
	}
}

func TestCodingSessionWorkRoot_LocalIgnoresStaleSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "prog-test")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", workingDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}
	created := app.createTaskRecordWithWorkingDir("legacy coding", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, "", true)
	if created.ProjectPath == "" {
		t.Fatal("createTaskRecordWithWorkingDir returned empty project path")
	}
	sandbox := filepath.Join(created.ProjectPath, "workspace")
	h := &IMMessageHandler{app: app}
	got := h.codingSessionWorkRoot(projectSessionOwnerID(created.ProjectPath), stickyCodingWorkbenchMemory{
		Kind:        "local",
		ProjectPath: sandbox,
	})
	want := filepath.Clean(workingDir)
	if filepath.Clean(got) != want {
		t.Fatalf("codingSessionWorkRoot = %q, want live cwd %q (stale sandbox %q ignored)", got, want, sandbox)
	}
}

func TestAssistantTabWorkingDirIgnoresCodingSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "prog-test")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", workingDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}
	created := app.createTaskRecordWithWorkingDir("legacy coding", "", []string{taskManagementTag, taskUserCreatedTag, taskCodingDevTag}, "", true)
	if created.ProjectPath == "" {
		t.Fatal("createTaskRecordWithWorkingDir returned empty project path")
	}
	tabID := "proj-coding-stale-sandbox"
	if msg := app.CreateProjectTabSession(tabID, created.ProjectPath); msg == "" {
		t.Fatal("CreateProjectTabSession returned empty message")
	}
	sandbox := filepath.Join(created.ProjectPath, "workspace")
	persist := app.ensureProjectTabSessionPersist()
	session, err := persist.LoadSession(tabID)
	if err != nil || session == nil {
		t.Fatalf("LoadSession: %v session=%#v", err, session)
	}
	session.WorkingDir = sandbox
	if err := persist.SaveSession(session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	app.tabWorkingDirOverrides.Delete(tabID)
	app.assistantSessionWorkingDirs.Delete(projectSessionOwnerID(created.ProjectPath))

	if got := app.assistantTabWorkingDir(tabID); got != "" {
		t.Fatalf("assistantTabWorkingDir = %q, want empty (sandbox is not a coding work root)", got)
	}
	want := filepath.Clean(workingDir)
	if got := app.GetTabWorkingDir(tabID)["path"]; got != want {
		t.Fatalf("GetTabWorkingDir = %q, want live cwd %q", got, want)
	}
	if got := app.codingWorkbenchLocalExecDir(created.ProjectPath); filepath.Clean(got) != want {
		t.Fatalf("coding work root = %q, want live cwd %q", got, want)
	}
}

func TestResolveCodingPlanExecutionTarget_RemoteByTagDoesNotUseLocalCwd(t *testing.T) {
	app := newProjectSearchTestApp(t)
	localDir := filepath.Join(t.TempDir(), "local-cwd")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", localDir); err != nil {
		t.Fatalf("SetTabWorkingDir: %v", err)
	}
	created := app.CreateTaskWithMode("Remote coding", "", "remote_coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	h := &IMMessageHandler{app: app}
	owner := projectSessionOwnerID(created.ProjectPath)
	path, remoteCtx, remote, errMsg := h.resolveCodingPlanExecutionTarget(owner, localDir, stickyCodingWorkbenchMemory{})
	if !remote {
		t.Fatal("expected remote plan target from task tag")
	}
	if path != "" {
		t.Fatalf("local plan path = %q, want empty", path)
	}
	if filepath.Clean(remoteCtx.WorkDir) == filepath.Clean(localDir) {
		t.Fatalf("remote work dir used local cwd %q", localDir)
	}
	if errMsg == "" {
		t.Fatal("expected a remote session error, not a silent local run")
	}
}

func TestResolveCodingPlanExecutionTarget_RejectsSandboxFallback(t *testing.T) {
	h := &IMMessageHandler{}
	identity := filepath.Join(t.TempDir(), "task")
	sandbox := filepath.Join(identity, "workspace")
	owner := projectSessionOwnerID(identity)
	path, _, remote, errMsg := h.resolveCodingPlanExecutionTarget(owner, sandbox, stickyCodingWorkbenchMemory{
		Kind:        "local",
		ProjectPath: sandbox,
	})
	if remote {
		t.Fatal("expected local plan target")
	}
	if path != "" {
		t.Fatalf("plan path = %q, want empty (sandbox must not be a work root)", path)
	}
	if errMsg == "" {
		t.Fatal("expected missing-path error when only a sandbox path is available")
	}
}

func TestSetTabWorkingDirRewritesCodingIdentitySandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "prog-test")
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := app.SetTabWorkingDir("", workingDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}
	created := app.CreateTaskWithMode("Snake game", "", "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	tabID := "proj-coding-reject-sandbox"
	if msg := app.CreateProjectTabSession(tabID, created.ProjectPath); msg == "" {
		t.Fatal("CreateProjectTabSession returned empty message")
	}
	sandbox := filepath.Join(created.ProjectPath, "workspace")
	if err := os.MkdirAll(sandbox, 0o755); err != nil {
		t.Fatalf("MkdirAll sandbox: %v", err)
	}
	if err := app.SetTabWorkingDir(tabID, sandbox); err != nil {
		t.Fatalf("SetTabWorkingDir sandbox: %v", err)
	}
	want := filepath.Clean(workingDir)
	if got := app.GetTabWorkingDir(tabID)["path"]; got != want {
		t.Fatalf("GetTabWorkingDir = %q, want live cwd %q after sandbox pick", got, want)
	}
	if got := app.recentTaskWorkingDir(created.ProjectPath); filepath.Clean(got) == filepath.Clean(sandbox) {
		t.Fatalf("persisted working_dir tag must not be sandbox %q", got)
	}
	if got := app.codingWorkbenchLocalExecDir(created.ProjectPath); filepath.Clean(got) != want {
		t.Fatalf("coding work root = %q, want live cwd %q", got, want)
	}
}

func TestIsLocalCodingIdentityOrSandboxRejectsTaskChildren(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateTaskWithMode("Snake game", "", "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	child := filepath.Join(created.ProjectPath, "workspace", "src")
	if !isLocalCodingIdentityOrSandbox(created.ProjectPath, child) {
		t.Fatalf("child of managed task identity must not be a work root: %q", child)
	}
	outside := filepath.Join(t.TempDir(), "prog-test")
	if isLocalCodingIdentityOrSandbox(created.ProjectPath, outside) {
		t.Fatalf("live cwd %q must not be treated as identity", outside)
	}
	if got := app.codingWorkbenchLocalExecDirOrDesktop(created.ProjectPath); isLocalCodingIdentityOrSandbox(created.ProjectPath, got) {
		t.Fatalf("OrDesktop returned identity/sandbox %q", got)
	}
}

func TestCreateExpertTaskIsListedAndDeduplicated(t *testing.T) {
	app := newProjectSearchTestApp(t)

	first := app.CreateExpertTask("expert-paper", "Paper reviewer")
	if first.ProjectPath == "" {
		t.Fatal("CreateExpertTask returned empty project path")
	}
	if !projectRecordHasTagLike(first.Tags, taskManagementTag) || !projectRecordHasTagLike(first.Tags, taskSourceExpertPrefix+"expert-paper") {
		t.Fatalf("CreateExpertTask tags = %#v, want task-management expert source", first.Tags)
	}

	second := app.CreateExpertTask("expert-paper", "Renamed expert")
	if second.ProjectPath != first.ProjectPath {
		t.Fatalf("second expert task path = %q, want %q", second.ProjectPath, first.ProjectPath)
	}

	listed := app.ListTasks(50)
	found := 0
	for _, item := range listed {
		if item.ProjectPath != first.ProjectPath {
			continue
		}
		found++
		if !projectRecordHasTagLike(item.Tags, taskSourceExpertPrefix+"expert-paper") {
			t.Fatalf("ListTasks expert tags = %#v, want source tag", item.Tags)
		}
	}
	if found != 1 {
		t.Fatalf("ListTasks found expert task %d times, want 1", found)
	}
}

func TestEnsureAssistantTabTaskVEDoesNotCreateLocalChatTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	got := app.EnsureAssistantTabTask("ve", "machine-123", "码卡龙安妮小姐姐", "")
	if got.ProjectPath != "" {
		t.Fatalf("digital employee chat created local task %q", got.ProjectPath)
	}
	if listed := app.ListTasks(50); len(listed) != 0 {
		t.Fatalf("ListTasks = %#v, want no local chat task for a digital employee", listed)
	}

	// A row already written by an older build must stay off the sidebar.
	legacy := app.createTaskRecord("码卡龙安妮小姐姐", "# 码卡龙安妮小姐姐\n\nSecondary AI assistant tab.\nType: ve", []string{
		taskManagementTag,
		taskUserCreatedTag,
		assistantTabSourceTag("ve", "machine-123"),
	})
	if legacy.ProjectPath == "" {
		t.Fatal("legacy digital employee task was not created")
	}
	for _, item := range app.ListTasks(50) {
		if item.ProjectPath == legacy.ProjectPath || item.Name == "码卡龙安妮小姐姐" {
			t.Fatalf("legacy digital employee chat still listed: %#v", item)
		}
	}
	for _, item := range app.SearchProjects("码卡龙安妮小姐姐", 20) {
		if item.ProjectPath == legacy.ProjectPath {
			t.Fatalf("project search still returned digital employee chat: %#v", item)
		}
	}

	ordinary := app.CreateTask("Ordinary chat", "")
	if ordinary.ProjectPath == "" {
		t.Fatal("ordinary task was not created")
	}
	newerVE := app.createTaskRecord("另一个数字员工", "# 另一个数字员工\n\nSecondary AI assistant tab.\nType: ve", []string{
		taskManagementTag,
		taskUserCreatedTag,
		assistantTabSourceTag("ve", "machine-456"),
	})
	if newerVE.ProjectPath == "" {
		t.Fatal("newer digital employee task was not created")
	}
	// The digital-employee row is newest. A one-row search must still return the
	// real task instead of an empty window.
	recent := app.SearchProjects("", 1)
	if len(recent) != 1 || recent[0].ProjectPath != ordinary.ProjectPath {
		t.Fatalf("SearchProjects recent = %#v, want ordinary task %q", recent, ordinary.ProjectPath)
	}
}

func TestRecoverManagedTaskRecordsFromDiskSkipsDigitalEmployeeChat(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	taskDir := filepath.Join(app.GetDataDir(), "tasks", "码卡龙安妮小姐姐-1787000000001")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatalf("mkdir VE leftover: %v", err)
	}
	content := "# 码卡龙安妮小姐姐\n\nSecondary AI assistant tab.\nType: ve\n"
	if err := os.WriteFile(filepath.Join(taskDir, "task.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("write VE leftover: %v", err)
	}
	if n := app.recoverManagedTaskRecordsFromDisk(); n != 0 {
		t.Fatalf("recoverManagedTaskRecordsFromDisk = %d, want 0", n)
	}
	wantPath := normalizeProjectSessionPath(taskDir)
	for _, item := range app.ListTasks(50) {
		if normalizeProjectSessionPath(item.ProjectPath) == wantPath {
			t.Fatalf("recovered digital employee chat %q", item.ProjectPath)
		}
	}
}

func TestEnsureAssistantTabTaskIsListedAndDeduplicated(t *testing.T) {
	app := newProjectSearchTestApp(t)

	first := app.EnsureAssistantTabTask("discussion", "discussion-123", "Research assistant", "")
	if first.ProjectPath == "" {
		t.Fatal("EnsureAssistantTabTask returned empty project path")
	}
	second := app.EnsureAssistantTabTask("discussion", "discussion-123", "Renamed assistant", "")
	if second.ProjectPath != first.ProjectPath {
		t.Fatalf("second assistant tab task path = %q, want %q", second.ProjectPath, first.ProjectPath)
	}

	listed := app.ListTasks(50)
	found := false
	for _, item := range listed {
		if item.ProjectPath == first.ProjectPath {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("ListTasks missing assistant tab task %q", first.ProjectPath)
	}
	content, err := os.ReadFile(filepath.Join(first.ProjectPath, "task.md"))
	if err != nil {
		t.Fatalf("read assistant task content: %v", err)
	}
	if strings.Contains(string(content), "discussion-123") {
		t.Fatalf("assistant task content leaked raw tab identity: %q", content)
	}
}

func TestEnsureAssistantTabTaskReusesVisibleProjectTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectTask := app.CreateTask("Existing project task", "")
	got := app.EnsureAssistantTabTask("project", projectTask.ProjectPath, "Existing project task", projectTask.ProjectPath)
	if got.ProjectPath != projectTask.ProjectPath {
		t.Fatalf("EnsureAssistantTabTask project path = %q, want existing %q", got.ProjectPath, projectTask.ProjectPath)
	}
	count := 0
	for _, item := range app.ListTasks(50) {
		if item.ProjectPath == projectTask.ProjectPath {
			count++
		}
	}
	if count != 1 {
		t.Fatal("EnsureAssistantTabTask created a duplicate task for an existing project task")
	}
}

func TestEnsureAssistantTabTaskACPDoesNotReuseForeignProject(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectTask := app.CreateTask("Existing project task", "")
	got := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", projectTask.ProjectPath)
	if got.ProjectPath == "" {
		t.Fatal("ACP task has an empty project path")
	}
	if got.ProjectPath == projectTask.ProjectPath {
		t.Fatal("ACP registration reused the editor workspace task")
	}
	if !isAutoACPAssistantTabDirName(got.ProjectPath) {
		t.Fatalf("ACP task path = %q, want vs-code-acp workspace", got.ProjectPath)
	}
}

func TestEnsureAssistantTabTaskCreatesFreshTaskAfterHiddenEntry(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("discussion", "discussion-123", "Vendor review", "")
	if first.ProjectPath == "" {
		t.Fatal("first assistant task has an empty project path")
	}
	app.HideTask(first.ProjectPath)

	second := app.EnsureAssistantTabTask("discussion", "discussion-123", "Vendor review", "")
	if second.ProjectPath == "" {
		t.Fatal("second assistant task has an empty project path")
	}
	if second.ProjectPath == first.ProjectPath {
		t.Fatalf("assistant task reused hidden path %q", second.ProjectPath)
	}
	for _, item := range app.ListTasks(50) {
		if item.ProjectPath == first.ProjectPath {
			t.Fatalf("ListTasks resurrected hidden assistant task %q", first.ProjectPath)
		}
	}
}

func TestListTasksOmitsAutoACPAssistantTab(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if created.ProjectPath == "" {
		t.Fatal("ACP task has an empty project path")
	}
	for _, item := range app.ListTasks(50) {
		if isAutoACPAssistantTabDirName(item.ProjectPath) {
			t.Fatalf("ListTasks included ACP task %q", item.ProjectPath)
		}
	}
}

func TestEnsureAssistantTabTaskACPUsesStableIdentity(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if first.ProjectPath == "" {
		t.Fatal("first ACP task has an empty project path")
	}
	second := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-2", "VS Code / ACP", "")
	if second.ProjectPath != first.ProjectPath {
		t.Fatalf("ACP identity was per-session: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
}

func TestEnsureAssistantTabTaskACPDoesNotRecreateAfterDelete(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if first.ProjectPath == "" {
		t.Fatal("first ACP task has an empty project path")
	}
	if err := app.DeleteTask(first.ProjectPath); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	second := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-2", "VS Code / ACP", "")
	if second.ProjectPath != "" {
		t.Fatalf("EnsureAssistantTabTask recreated ACP task at %q after delete", second.ProjectPath)
	}
	for _, item := range app.ListTasks(50) {
		if isAutoACPAssistantTabDirName(item.ProjectPath) {
			t.Fatalf("ListTasks still has ACP task %q", item.ProjectPath)
		}
	}
}

func TestDismissedACPLeftoverIsPurgedOnStoreReload(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if first.ProjectPath == "" {
		t.Fatal("ACP task has an empty project path")
	}
	app.dismissAssistantTabType(assistantTabACPType)
	found := false
	for _, item := range app.ListTasks(50) {
		if item.ProjectPath == first.ProjectPath {
			found = true
			break
		}
	}
	if found {
		t.Fatal("ListTasks still showed the ACP row after dismiss")
	}
	if app.memoryStore != nil {
		app.memoryStore.Stop()
	}
	app.memoryStore = nil
	for _, item := range app.ListTasks(50) {
		if isAutoACPAssistantTabDirName(item.ProjectPath) {
			t.Fatalf("ListTasks after reload still has ACP task %q", item.ProjectPath)
		}
	}
	if _, err := os.Stat(first.ProjectPath); !os.IsNotExist(err) {
		t.Fatalf("dismissed ACP dir still on disk: %v", err)
	}
}

func TestEnsureAssistantTabTaskACPStaysDeletedAfterStoreReload(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if first.ProjectPath == "" {
		t.Fatal("first ACP task has an empty project path")
	}
	if err := app.DeleteTask(first.ProjectPath); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if app.memoryStore != nil {
		app.memoryStore.Stop()
	}
	app.memoryStore = nil
	reopened := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-2", "VS Code / ACP", "")
	if reopened.ProjectPath != "" {
		t.Fatalf("ACP task resurrected after store reload at %q", reopened.ProjectPath)
	}
	for _, item := range app.ListTasks(50) {
		if isAutoACPAssistantTabDirName(item.ProjectPath) {
			t.Fatalf("ListTasks after reload still has ACP task %q", item.ProjectPath)
		}
	}
}

func TestRecoverManagedTaskRecordsFromDiskSkipsAutoACPAssistantTab(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	taskDir := filepath.Join(app.GetDataDir(), "tasks", "vs-code-acp-1787000000001")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatalf("mkdir ACP leftover: %v", err)
	}
	content := "# VS Code / ACP\n\nSecondary AI assistant tab.\nType: acp\n"
	if err := os.WriteFile(filepath.Join(taskDir, "task.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("write ACP leftover: %v", err)
	}
	if n := app.recoverManagedTaskRecordsFromDisk(); n != 0 {
		t.Fatalf("recoverManagedTaskRecordsFromDisk = %d, want 0", n)
	}
	wantPath := normalizeProjectSessionPath(taskDir)
	for _, item := range app.ListTasks(50) {
		if normalizeProjectSessionPath(item.ProjectPath) == wantPath {
			t.Fatalf("recovered ACP leftover %q", item.ProjectPath)
		}
	}
}

func TestDeleteACPTaskPurgesLeftoverClones(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.EnsureAssistantTabTask("acp", "desktop-user:acp:old", "VS Code / ACP", "")
	if first.ProjectPath == "" {
		t.Fatal("ACP task has an empty project path")
	}
	leftover := filepath.Join(app.GetDataDir(), "tasks", "vs-code-acp-1787000000002")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatalf("mkdir leftover: %v", err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "task.md"), []byte("# VS Code / ACP\n\nSecondary AI assistant tab.\nType: acp\n"), 0o644); err != nil {
		t.Fatalf("write leftover: %v", err)
	}
	if err := app.DeleteTask(first.ProjectPath); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("leftover ACP dir still exists: %v", err)
	}
	if n := app.recoverManagedTaskRecordsFromDisk(); n != 0 {
		t.Fatalf("recover after delete = %d, want 0", n)
	}
}

func TestPurgeAutoACPAssistantTabTasksDropsTabIndex(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.EnsureAssistantTabTask("acp", "desktop-user:acp:session-1", "VS Code / ACP", "")
	if created.ProjectPath == "" {
		t.Fatal("ACP task has an empty project path")
	}
	if id := app.CreateProjectTabSession("acp-mirror", created.ProjectPath); id == "" {
		t.Fatal("CreateProjectTabSession returned empty id")
	}
	app.purgeAutoACPAssistantTabTasks("")
	for _, entry := range app.LoadProjectTabIndex() {
		if normalizeProjectSessionPath(entry.ProjectPath) == normalizeProjectSessionPath(created.ProjectPath) {
			t.Fatalf("LoadProjectTabIndex still has ACP tab %q", entry.ProjectPath)
		}
	}
}

func TestAutoACPAssistantTabDetectors(t *testing.T) {
	t.Parallel()
	if !isAutoACPAssistantTabDirName(`C:\Users\me\.maclaw\data\tasks\vs-code-acp-1787000000001`) {
		t.Fatal("expected vs-code-acp dir")
	}
	if isAutoACPAssistantTabDirName(`C:\Users\me\.maclaw\data\tasks\vendor-review-1787000000001`) {
		t.Fatal("discussion dir must not look like ACP")
	}
	if !isAutoACPAssistantTabContent("# VS Code / ACP\n\nSecondary AI assistant tab.\nType: acp\n") {
		t.Fatal("expected ACP content")
	}
	if isAutoACPAssistantTabContent("# Vendor review\n\nSecondary AI assistant tab.\nType: discussion\n") {
		t.Fatal("discussion content must not look like ACP")
	}
	if isAutoACPAssistantTabContent("# VS Code / ACP\n\nNotes about an assistant tab.\n") {
		t.Fatal("heading alone must not look like ACP")
	}
	codingDir := `C:\Users\me\.maclaw\data\tasks\vs-code-acp-1787000000001`
	if isAutoACPAssistantTabTask(codingDir, "# 贪吃蛇\n\nCreated from task management.\n") {
		t.Fatal("non-ACP content in a vs-code-acp dir must be kept")
	}
	if !isAutoACPAssistantTabTask(codingDir, "") {
		t.Fatal("empty leftover vs-code-acp dir should still be treated as auto ACP")
	}
	if !isAutoACPAssistantTabTask(codingDir, "# VS Code / ACP\n\nSecondary AI assistant tab.\nType: acp\n") {
		t.Fatal("auto ACP content should still be detected")
	}
	if isAutoACPAssistantTabRecord(memory.ProjectRecord{
		ProjectPath: codingDir,
		Name:        "贪吃蛇",
		Tags:        []string{taskManagementTag},
	}) {
		t.Fatal("user task in a vs-code-acp dir must stay listed")
	}
}

func TestCreateExpertTaskRejectsInvalidExpertID(t *testing.T) {
	app := newProjectSearchTestApp(t)
	if created := app.CreateExpertTask("invalid expert id", "Expert"); created.ProjectPath != "" {
		t.Fatalf("CreateExpertTask invalid id = %#v, want zero result", created)
	}
}

func TestAssistantTabWorkingDirectoriesAreIsolatedAndRestore(t *testing.T) {
	app := newProjectSearchTestApp(t)
	mainDir := filepath.Join(t.TempDir(), "main")
	updatedMainDir := filepath.Join(t.TempDir(), "main-updated")
	firstDir := filepath.Join(t.TempDir(), "first")
	secondDir := filepath.Join(t.TempDir(), "second")
	for _, dir := range []string{mainDir, updatedMainDir, firstDir, secondDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", dir, err)
		}
	}
	if err := app.SetTabWorkingDir("", mainDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}

	firstTask := app.CreateRecentTask("first tab")
	secondTask := app.CreateRecentTask("second tab")
	firstTab, secondTab := "proj-first-dir", "proj-second-dir"
	_ = app.CreateProjectTabSession(firstTab, firstTask.ProjectPath)
	_ = app.CreateProjectTabSession(secondTab, secondTask.ProjectPath)

	// An unset managed-task tab resolves to its own workspace/ sandbox — the
	// directory tools actually run in — not the main tab's directory.
	firstWorkspace := filepath.Join(firstTask.ProjectPath, "workspace")
	if got := app.GetTabWorkingDir(firstTab)["path"]; got != filepath.Clean(firstWorkspace) {
		t.Fatalf("unset first tab dir = %q, want task workspace %q", got, firstWorkspace)
	}
	if err := app.SetTabWorkingDir(firstTab, firstDir); err != nil {
		t.Fatalf("SetTabWorkingDir first: %v", err)
	}
	// A main-tab change must not leak into the other task's sandbox tab.
	if err := app.SetTabWorkingDir("", updatedMainDir); err != nil {
		t.Fatalf("SetTabWorkingDir updated main: %v", err)
	}
	secondWorkspace := filepath.Join(secondTask.ProjectPath, "workspace")
	if got := app.GetTabWorkingDir(secondTab)["path"]; got != filepath.Clean(secondWorkspace) {
		t.Fatalf("unset second tab dir after main change = %q, want task workspace %q", got, secondWorkspace)
	}
	if got := app.GetTabWorkingDir(firstTab)["path"]; got != filepath.Clean(firstDir) {
		t.Fatalf("private first tab dir after main change = %q, want %q", got, firstDir)
	}
	if err := app.SetTabWorkingDir(secondTab, secondDir); err != nil {
		t.Fatalf("SetTabWorkingDir second: %v", err)
	}
	if got := app.EffectiveWorkingDirForOwner(projectSessionOwnerID(firstTask.ProjectPath)); got != filepath.Clean(firstDir) {
		t.Fatalf("first owner dir = %q, want %q", got, firstDir)
	}
	if got := app.EffectiveWorkingDirForOwner(projectSessionOwnerID(secondTask.ProjectPath)); got != filepath.Clean(secondDir) {
		t.Fatalf("second owner dir = %q, want %q", got, secondDir)
	}
	if got := app.EffectiveDesktopWorkingDir(); got != filepath.Clean(updatedMainDir) {
		t.Fatalf("main dir changed by a child tab: got %q, want %q", got, updatedMainDir)
	}
	// Closing clears runtime caches, while reopening must restore the tab-owned
	// durable override rather than falling back to the task path or main tab.
	app.CloseProjectTabSession(firstTab)
	if _, ok := app.assistantSessionWorkingDirs.Load(projectSessionOwnerID(firstTask.ProjectPath)); ok {
		t.Fatal("closed tab left its runtime working-directory override behind")
	}
	if err := app.SetTabWorkingDir(firstTab, secondDir); err == nil {
		t.Fatal("closed tab accepted a working-directory update")
	}
	_ = app.CreateProjectTabSession(firstTab, firstTask.ProjectPath)
	if got := app.GetTabWorkingDir(firstTab)["path"]; got != filepath.Clean(firstDir) {
		t.Fatalf("reopened first tab dir = %q, want restored private dir %q", got, firstDir)
	}

	// Simulate restart: the durable tab session restores the first override.
	restored := newProjectSearchTestApp(t)
	restored.testHomeDir = app.testHomeDir
	restored.projectTabSessionPersist = app.projectTabSessionPersist
	if got := restored.GetTabWorkingDir(firstTab)["path"]; got != filepath.Clean(firstDir) {
		t.Fatalf("restored first tab dir = %q, want %q", got, firstDir)
	}
	if _, ok := restored.tabProjectPaths.Load(firstTab); !ok {
		t.Fatal("restored project tab path was not hydrated from its session")
	}
}

func TestExpertFileWritePreviewCarriesTaskWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateExpertTask("builtin-latex-paper", "LaTeX")
	if created.ProjectPath == "" {
		t.Fatal("expert task was not created")
	}
	owner := expertSessionUserID("builtin-latex-paper")
	app.bindExpertTaskWorkspace(owner, "expert-builtin-latex-paper", created.ProjectPath)
	handler := &IMMessageHandler{app: app}
	workspace := app.recentTaskExecutionProjectPath(created.ProjectPath)
	if got := localToolCodePreviewProjectPath(handler, owner); filepath.Clean(got) != filepath.Clean(workspace) {
		t.Fatalf("preview route = %q, want task workspace %q", got, workspace)
	}
	if got := localToolCodePreviewProjectPath(handler, desktopUserID); got != "" {
		t.Fatalf("desktop preview route = %q, want empty", got)
	}
	texPath := filepath.Join(workspace, "main.tex")
	if err := os.WriteFile(texPath, []byte("\\documentclass{article}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	events := buildCodingSubAgentCodeFileEventsForPaths("local-tools:"+owner, workspace, []subAgentCodeEventInput{{
		path: texPath, forceOpen: true,
	}})
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].ProjectPath != workspace {
		t.Fatalf("event project = %q, want %q", events[0].ProjectPath, workspace)
	}
	if events[0].FilePath != "main.tex" {
		t.Fatalf("event file = %q, want main.tex", events[0].FilePath)
	}
}

func TestLatexExpertEmptyProjectPathResolvesExistingTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateExpertTask("builtin-latex-paper", "LaTeX")
	if created.ProjectPath == "" {
		t.Fatal("expert task was not created")
	}
	got := app.resolveLatexExpertProjectPath("builtin-latex-paper")
	if filepath.Clean(got) != filepath.Clean(created.ProjectPath) {
		t.Fatalf("resolved path = %q, want existing task %q", got, created.ProjectPath)
	}
	if again := app.CreateExpertTask("builtin-latex-paper", "LaTeX"); filepath.Clean(again.ProjectPath) != filepath.Clean(created.ProjectPath) {
		t.Fatalf("recovery created a second task %q, want %q", again.ProjectPath, created.ProjectPath)
	}
	if got := app.resolveLatexExpertProjectPath("expert-other"); got != "" {
		t.Fatalf("non-latex expert path = %q, want empty", got)
	}
	mainDir := filepath.Join(t.TempDir(), "desktop")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatalf("MkdirAll desktop: %v", err)
	}
	if err := app.SetTabWorkingDir("", mainDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}
	owner := expertSessionUserID("builtin-latex-paper")
	app.bindExpertTaskWorkspace(owner, "expert-builtin-latex-paper", got)
	want := app.recentTaskExecutionProjectPath(created.ProjectPath)
	if cwd := app.EffectiveWorkingDirForOwner(owner); filepath.Clean(cwd) != filepath.Clean(want) {
		t.Fatalf("expert cwd = %q, want task workspace %q", cwd, want)
	}
	if cwd := app.EffectiveDesktopWorkingDir(); filepath.Clean(cwd) != filepath.Clean(mainDir) {
		t.Fatalf("desktop cwd = %q, want %q", cwd, mainDir)
	}
}

func TestExpertTaskWorkspaceIsWhereToolsWrite(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateExpertTask("builtin-latex-paper", "LaTeX")
	if created.ProjectPath == "" {
		t.Fatal("expert task was not created")
	}
	mainDir := filepath.Join(t.TempDir(), "desktop")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatalf("MkdirAll desktop: %v", err)
	}
	if err := app.SetTabWorkingDir("", mainDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}
	owner := expertSessionUserID("builtin-latex-paper")
	tabID := "expert-builtin-latex-paper"
	app.bindExpertTaskWorkspace(owner, tabID, created.ProjectPath)
	want := app.recentTaskExecutionProjectPath(created.ProjectPath)
	if got := app.EffectiveWorkingDirForOwner(owner); filepath.Clean(got) != filepath.Clean(want) {
		t.Fatalf("expert cwd = %q, want task workspace %q", got, want)
	}
	if got := app.EffectiveDesktopWorkingDir(); filepath.Clean(got) != filepath.Clean(mainDir) {
		t.Fatalf("desktop cwd = %q, want %q", got, mainDir)
	}
	// The next turn reloads the tab override. It must still be the paper
	// workspace, not the desktop directory the expert used to inherit.
	app.bindAssistantTabWorkingDir(tabID, owner)
	if got := app.EffectiveWorkingDirForOwner(owner); filepath.Clean(got) != filepath.Clean(want) {
		t.Fatalf("restored expert cwd = %q, want %q", got, want)
	}
	custom := filepath.Join(t.TempDir(), "custom")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatalf("MkdirAll custom: %v", err)
	}
	if err := app.SetTabWorkingDir(tabID, custom); err != nil {
		t.Fatalf("SetTabWorkingDir expert: %v", err)
	}
	app.bindExpertTaskWorkspace(owner, tabID, created.ProjectPath)
	if got := app.EffectiveWorkingDirForOwner(owner); filepath.Clean(got) != filepath.Clean(custom) {
		t.Fatalf("chosen expert cwd overwritten: got %q, want %q", got, custom)
	}
}

func TestExpertTabWorkingDirectoryIsPrivateAndFallsBackToMain(t *testing.T) {
	app := newProjectSearchTestApp(t)
	mainDir := filepath.Join(t.TempDir(), "main")
	expertDir := filepath.Join(t.TempDir(), "expert")
	for _, dir := range []string{mainDir, expertDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", dir, err)
		}
	}
	if err := app.SetTabWorkingDir("", mainDir); err != nil {
		t.Fatalf("SetTabWorkingDir main: %v", err)
	}
	if got := app.GetTabWorkingDir("expert-code-reviewer")["path"]; got != filepath.Clean(mainDir) {
		t.Fatalf("unset expert dir = %q, want inherited main dir %q", got, mainDir)
	}
	if err := app.SetTabWorkingDir("expert-code-reviewer", expertDir); err != nil {
		t.Fatalf("SetTabWorkingDir expert: %v", err)
	}
	if got := app.EffectiveWorkingDirForOwner(expertSessionUserID("code-reviewer")); got != filepath.Clean(expertDir) {
		t.Fatalf("expert dir = %q, want %q", got, expertDir)
	}
	if got := app.EffectiveDesktopWorkingDir(); got != filepath.Clean(mainDir) {
		t.Fatalf("main dir changed by expert: got %q, want %q", got, mainDir)
	}
	app.CloseAssistantTabSession("expert-code-reviewer")
	if _, ok := app.assistantSessionWorkingDirs.Load(expertSessionUserID("code-reviewer")); ok {
		t.Fatal("closed expert tab left its runtime working-directory override behind")
	}
	if got := app.EffectiveWorkingDirForOwner(expertSessionUserID("code-reviewer")); got != filepath.Clean(mainDir) {
		t.Fatalf("closed expert dir = %q, want inherited main dir %q", got, mainDir)
	}
	if got := app.GetTabWorkingDir("expert-code-reviewer")["path"]; got != filepath.Clean(expertDir) {
		t.Fatalf("reopened expert dir = %q, want restored private dir %q", got, expertDir)
	}
}

func TestCloseTabSessionDropsRuntimeOwnerBindings(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const expertTabID = "expert-code-reviewer"
	expertOwner := expertTaskSessionUserID("code-reviewer", filepath.Join(t.TempDir(), "deck"))
	app.expertTabSessionOwners.Store(expertTabID, expertOwner)
	app.assistantSessionWorkingDirs.Store(expertOwner, filepath.Join(t.TempDir(), "work"))
	app.CloseAssistantTabSession(expertTabID)
	if _, ok := app.expertTabSessionOwners.Load(expertTabID); ok {
		t.Fatal("closed expert tab kept its runtime owner binding")
	}
	if _, ok := app.assistantSessionWorkingDirs.Load(expertOwner); ok {
		t.Fatal("closed expert tab kept its session working dir")
	}

	const projectTabID = "proj-runtime-owner"
	app.expertTabSessionOwners.Store(projectTabID, expertOwner)
	app.CloseProjectTabSession(projectTabID)
	if _, ok := app.expertTabSessionOwners.Load(projectTabID); ok {
		t.Fatal("closed project tab kept its runtime owner binding")
	}
}

func TestUnconfiguredManagedTaskResolvesToWorkspaceSandbox(t *testing.T) {
	app := newProjectSearchTestApp(t)
	task := app.CreateRecentTask("paper translate")
	if task.ProjectPath == "" {
		t.Fatal("task creation failed")
	}
	workspace := filepath.Join(task.ProjectPath, "workspace")
	if got := app.EffectiveWorkingDirForOwner(projectSessionOwnerID(task.ProjectPath)); got != filepath.Clean(workspace) {
		t.Fatalf("effective owner dir = %q, want task workspace %q", got, workspace)
	}
	tabID := "proj-managed-sandbox"
	_ = app.CreateProjectTabSession(tabID, task.ProjectPath)
	if got := app.GetTabWorkingDir(tabID)["path"]; got != filepath.Clean(workspace) {
		t.Fatalf("tab working dir = %q, want task workspace %q", got, workspace)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, item := range app.ListTasks(50) {
			if item.ProjectPath != task.ProjectPath {
				continue
			}
			if item.ExecutionDir != workspace {
				t.Fatalf("list execution_dir = %q, want task workspace %q", item.ExecutionDir, workspace)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ListTasks did not surface task %q", task.ProjectPath)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCreateExpertTaskCreatesFreshTaskAfterHiddenExpert(t *testing.T) {
	app := newProjectSearchTestApp(t)
	first := app.CreateExpertTask("expert-paper", "Paper reviewer")
	if first.ProjectPath == "" {
		t.Fatal("first expert task creation failed")
	}
	app.HideTask(first.ProjectPath)

	second := app.CreateExpertTask("expert-paper", "Paper reviewer")
	if second.ProjectPath == "" || second.ProjectPath == first.ProjectPath {
		t.Fatalf("hidden expert task should be replaced: first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
	// Task creation intentionally flushes asynchronously. Wait for the derived
	// index to settle before asserting list visibility, as callers receive the
	// returned task record immediately and the UI inserts it optimistically.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, visible := range app.ListTasks(10) {
			if visible.ProjectPath == second.ProjectPath {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("ListTasks did not surface replacement expert task %q", second.ProjectPath)
}

func TestCreateExpertTaskConcurrentCallsAreDeduplicated(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const callers = 8
	results := make(chan ProjectSearchResult, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- app.CreateExpertTask("expert-concurrent", "Concurrent expert")
		}()
	}
	wg.Wait()
	close(results)

	var projectPath string
	for result := range results {
		if result.ProjectPath == "" {
			t.Fatal("CreateExpertTask returned an empty project path")
		}
		if projectPath == "" {
			projectPath = result.ProjectPath
			continue
		}
		if result.ProjectPath != projectPath {
			t.Fatalf("concurrent expert task path = %q, want %q", result.ProjectPath, projectPath)
		}
	}

	found := 0
	for _, item := range app.ListTasks(50) {
		if item.ProjectPath == projectPath {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("ListTasks found concurrent expert task %d times, want 1", found)
	}
}

func TestEnsureCodingWorkbenchArmedRestoresPureCodingOnly(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.interactionInfraDone.Store(true)
	app.warmupDone.Store(true)
	app.disableBackgroundEmbeddingForTest = true
	// Wire a hub/IM handler so Ensure can re-arm sticky coding sessions.
	manager := NewRemoteSessionManager(app)
	app.remoteSessions = manager
	client := NewRemoteHubClient(app, manager)
	manager.SetHubClient(client)
	handler := client.ensureIMHandler()
	if handler == nil {
		t.Fatal("expected IM handler")
	}

	ordinary := app.CreateTask("Chat only task", "")
	coding := app.CreateTaskWithMode("Pure coding restore", "", "coding_dev")
	if ordinary.ProjectPath == "" || coding.ProjectPath == "" {
		t.Fatal("failed to create tasks")
	}

	// Simulate sticky pollution (legacy bug left kind=local on a chat task).
	ordinaryUser := projectSessionOwnerID(ordinary.ProjectPath)
	handler.markStickyCodingSessionFullAccess(ordinaryUser, "local", ordinary.ProjectPath)
	handler.rearmStickyLocalCodingEnvironment(ordinaryUser, ordinary.ProjectPath)
	if !handler.hasPendingTemplateSubAgentExecution(ordinaryUser) {
		t.Fatal("setup: expected polluted sticky pending for ordinary task")
	}

	// Ordinary tasks must NOT arm CodingSubAgent routing, even with sticky pollution.
	stOrdinary, err := app.EnsureCodingWorkbenchArmed(ordinary.ProjectPath)
	if err != nil {
		t.Fatalf("Ensure ordinary: %v", err)
	}
	if stOrdinary.Armed || stOrdinary.Kind == "local" || stOrdinary.Kind == "remote" {
		t.Fatalf("ordinary task should not arm pure coding, status=%+v", stOrdinary)
	}
	if handler.hasPendingTemplateSubAgentExecution(ordinaryUser) {
		t.Fatal("ordinary task should clear polluted sticky coding pending")
	}
	if mem := handler.getStickyCodingWorkbenchMemory(ordinaryUser); mem.Kind == "local" || mem.Kind == "remote" {
		t.Fatalf("ordinary task should clear polluted sticky kind, got %+v", mem)
	}

	// Pure coding tasks re-arm local CodingSubAgent and seed plan for compaction recovery.
	stCoding, err := app.EnsureCodingWorkbenchArmed(coding.ProjectPath)
	if err != nil {
		t.Fatalf("Ensure coding: %v", err)
	}
	if !stCoding.Armed || stCoding.Kind != "local" {
		t.Fatalf("coding task should arm local workbench, status=%+v", stCoding)
	}
	userID := projectSessionOwnerID(coding.ProjectPath)
	if !handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("coding restore should re-arm sticky local coding pending")
	}
	mem := handler.getStickyCodingWorkbenchMemory(userID)
	if mem.Kind != "local" {
		t.Fatalf("sticky kind = %q, want local", mem.Kind)
	}
	if strings.TrimSpace(mem.SessionPlan) == "" {
		t.Fatal("expected session plan seeded from task title for compaction recovery")
	}
}

func TestIncomingCodingMessageRearmsDroppedPending(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.interactionInfraDone.Store(true)
	app.warmupDone.Store(true)
	app.disableBackgroundEmbeddingForTest = true
	manager := NewRemoteSessionManager(app)
	app.remoteSessions = manager
	client := NewRemoteHubClient(app, manager)
	manager.SetHubClient(client)
	handler := client.ensureIMHandler()
	if handler == nil {
		t.Fatal("expected IM handler")
	}

	coding := app.CreateTaskWithMode("Luxury hello world", "", "coding_dev")
	if coding.ProjectPath == "" {
		t.Fatal("failed to create coding task")
	}
	userID := projectSessionOwnerID(coding.ProjectPath)
	if _, err := app.EnsureCodingWorkbenchArmed(coding.ProjectPath); err != nil {
		t.Fatalf("initial arm: %v", err)
	}
	handler.pendingV2SubAgentExecution.Delete(userID)
	handler.pendingTemplateCodingProjectPath.Delete(userID)
	if handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("setup: pending should be dropped")
	}

	handler.ensurePureCodingArmedForIncomingMessage(userID)
	if !handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("incoming coding workbench message must re-arm CodingSubAgent")
	}
}

func TestIncomingCodingMessageRearmsAfterSessionClear(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.interactionInfraDone.Store(true)
	app.warmupDone.Store(true)
	app.disableBackgroundEmbeddingForTest = true
	manager := NewRemoteSessionManager(app)
	app.remoteSessions = manager
	client := NewRemoteHubClient(app, manager)
	manager.SetHubClient(client)
	handler := client.ensureIMHandler()
	if handler == nil {
		t.Fatal("expected IM handler")
	}

	coding := app.CreateTaskWithMode("Snake GUI rewrite", "", "coding_dev")
	if coding.ProjectPath == "" {
		t.Fatal("failed to create coding task")
	}
	userID := projectSessionOwnerID(coding.ProjectPath)
	if _, err := app.EnsureCodingWorkbenchArmed(coding.ProjectPath); err != nil {
		t.Fatalf("initial arm: %v", err)
	}
	handler.clearPerUserSessionState(userID)
	if handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("setup: /clear must drop pending")
	}
	if mem := handler.getStickyCodingWorkbenchMemory(userID); strings.TrimSpace(mem.Kind) != "" {
		t.Fatalf("setup: /clear must drop sticky kind, got %q", mem.Kind)
	}

	handler.ensurePureCodingArmedForIncomingMessage(userID)
	if !handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("/clear follow-up on a coding_dev tab must re-arm CodingSubAgent")
	}
}

func TestCodingWorkbenchSessionRecognizedWithoutPendingOrSticky(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.interactionInfraDone.Store(true)
	app.warmupDone.Store(true)
	app.disableBackgroundEmbeddingForTest = true
	manager := NewRemoteSessionManager(app)
	app.remoteSessions = manager
	client := NewRemoteHubClient(app, manager)
	manager.SetHubClient(client)
	handler := client.ensureIMHandler()
	if handler == nil {
		t.Fatal("expected IM handler")
	}

	coding := app.CreateTaskWithMode("Luxury hello world", "", "coding_dev")
	if coding.ProjectPath == "" {
		t.Fatal("failed to create coding task")
	}
	userID := projectSessionOwnerID(coding.ProjectPath)
	handler.clearStickyCodingEnvironment(userID)
	if handler.hasPendingTemplateSubAgentExecution(userID) {
		t.Fatal("setup: pending should be empty")
	}
	if mem := handler.getStickyCodingWorkbenchMemory(userID); strings.TrimSpace(mem.Kind) != "" {
		t.Fatalf("setup: sticky kind should be empty, got %q", mem.Kind)
	}
	if !handler.isPureCodingWorkbenchSession(userID) {
		t.Fatal("coding_dev tab must stay a workbench after pending and sticky Kind drop")
	}
	if !app.projectPathIsCodingWorkbench(coding.ProjectPath) {
		t.Fatal("coding_dev project must keep the workbench tag")
	}
}

func TestCreateRecentTaskWithWorkingDirPersistsDirectory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "project")

	created := app.CreateRecentTaskWithWorkingDir("Build local feature", "  "+workingDir+"  ")
	if created.ProjectPath == "" {
		t.Fatalf("ProjectPath is empty: %#v", created)
	}
	if created.WorkingDir != filepath.Clean(workingDir) {
		t.Fatalf("WorkingDir = %q, want %q", created.WorkingDir, filepath.Clean(workingDir))
	}
	if got := app.recentTaskWorkingDir(created.ProjectPath); got != filepath.Clean(workingDir) {
		t.Fatalf("recentTaskWorkingDir = %q, want %q", got, filepath.Clean(workingDir))
	}
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != filepath.Clean(workingDir) {
		t.Fatalf("recentTaskExecutionProjectPath = %q, want %q", got, filepath.Clean(workingDir))
	}
	taskFile := filepath.Join(created.ProjectPath, "task.md")
	content, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", taskFile, err)
	}
	if !strings.Contains(string(content), "Working directory: "+filepath.Clean(workingDir)) {
		t.Fatalf("task file content missing working directory: %q", content)
	}

	found := false
	for _, result := range app.SearchProjects("Build local feature", 10) {
		if result.ProjectPath == created.ProjectPath {
			found = true
			if result.WorkingDir != filepath.Clean(workingDir) {
				t.Fatalf("search WorkingDir = %q, want %q", result.WorkingDir, filepath.Clean(workingDir))
			}
		}
	}
	if !found {
		t.Fatalf("created task was not returned by SearchProjects")
	}
}

func TestEnsureRecentTaskExecutionWorkingDirCreatesMissingDirectory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "project", "presentation_design")
	created := app.CreateRecentTaskWithWorkingDir("Generate presentation", workingDir)
	if created.ProjectPath == "" {
		t.Fatalf("ProjectPath is empty: %#v", created)
	}
	if _, err := os.Stat(workingDir); !os.IsNotExist(err) {
		t.Fatalf("workingDir should start missing, stat err=%v", err)
	}

	executionPath := app.recentTaskExecutionProjectPath(created.ProjectPath)
	if err := app.ensureRecentTaskExecutionWorkingDir(created.ProjectPath, executionPath); err != nil {
		t.Fatalf("ensureRecentTaskExecutionWorkingDir failed: %v", err)
	}
	info, err := os.Stat(workingDir)
	if err != nil {
		t.Fatalf("workingDir was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("workingDir is not a directory: %s", workingDir)
	}
}

func TestEnsureRecentTaskExecutionWorkingDirRejectsRelativeDirectory(t *testing.T) {
	app := newProjectSearchTestApp(t)

	err := app.ensureRecentTaskExecutionWorkingDir(filepath.Join(t.TempDir(), "task"), "relative-presentation-design")
	if err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("ensureRecentTaskExecutionWorkingDir error = %v, want not-absolute error", err)
	}
}

func TestCreateRecentTaskWithWorkingDirRejectsFilePath(t *testing.T) {
	app := newProjectSearchTestApp(t)
	filePath := filepath.Join(t.TempDir(), "not-a-directory.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	created := app.CreateRecentTaskWithWorkingDir("Reject invalid working dir", filePath)
	if created.ProjectPath == "" {
		t.Fatalf("ProjectPath is empty: %#v", created)
	}
	if created.WorkingDir != "" {
		t.Fatalf("WorkingDir = %q, want empty for file path", created.WorkingDir)
	}
	if got := app.recentTaskWorkingDir(created.ProjectPath); got != "" {
		t.Fatalf("recentTaskWorkingDir = %q, want empty", got)
	}
	wantExecutionPath := filepath.Join(created.ProjectPath, "workspace")
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != wantExecutionPath {
		t.Fatalf("recentTaskExecutionProjectPath = %q, want workspace path %q", got, wantExecutionPath)
	}
}

func TestCreateRecentTaskWithWorkingDirRejectsRelativePath(t *testing.T) {
	app := newProjectSearchTestApp(t)

	created := app.CreateRecentTaskWithWorkingDir("Reject relative working dir", "relative-presentation-design")
	if created.ProjectPath == "" {
		t.Fatalf("ProjectPath is empty: %#v", created)
	}
	if created.WorkingDir != "" {
		t.Fatalf("WorkingDir = %q, want empty for relative path", created.WorkingDir)
	}
	if got := app.recentTaskWorkingDir(created.ProjectPath); got != "" {
		t.Fatalf("recentTaskWorkingDir = %q, want empty", got)
	}
	wantExecutionPath := filepath.Join(created.ProjectPath, "workspace")
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != wantExecutionPath {
		t.Fatalf("recentTaskExecutionProjectPath = %q, want workspace path %q", got, wantExecutionPath)
	}
}

func searchResultsContainProjectPath(results []ProjectSearchResult, projectPath string) bool {
	for _, result := range results {
		if result.ProjectPath == projectPath {
			return true
		}
	}
	return false
}

func TestForkRecentTaskCreatesIndependentTaskPath(t *testing.T) {
	app := newProjectSearchTestApp(t)

	workingDir := filepath.Join(t.TempDir(), "worktree")
	source := app.CreateRecentTaskWithWorkingDir("Draft task management filtering implementation", workingDir)
	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}
	if forked.Name != source.Name {
		t.Fatalf("ForkRecentTask Name = %q, want %q", forked.Name, source.Name)
	}
	if forked.WorkingDir != filepath.Clean(workingDir) {
		t.Fatalf("ForkRecentTask WorkingDir = %q, want %q", forked.WorkingDir, filepath.Clean(workingDir))
	}
	if got := app.recentTaskExecutionProjectPath(forked.ProjectPath); got != filepath.Clean(workingDir) {
		t.Fatalf("fork execution project path = %q, want %q", got, filepath.Clean(workingDir))
	}
	content, err := os.ReadFile(filepath.Join(forked.ProjectPath, "task.md"))
	if err != nil {
		t.Fatalf("ReadFile(fork task.md): %v", err)
	}
	if !strings.Contains(string(content), "Opened from task management.") || !strings.Contains(string(content), source.ProjectPath) {
		t.Fatalf("fork task content = %q, want source metadata", content)
	}
	if !strings.Contains(string(content), "Working directory: "+filepath.Clean(workingDir)) {
		t.Fatalf("fork task content missing working directory: %q", content)
	}
	recent := app.SearchProjects("", 10)
	if len(recent) != 1 || !searchResultsContainProjectPath(recent, forked.ProjectPath) {
		t.Fatalf("task management after fork = %+v, want only independent fork", recent)
	}
	search := app.SearchProjects("Draft task management", 10)
	if len(search) != 1 || !searchResultsContainProjectPath(search, forked.ProjectPath) {
		t.Fatalf("search after fork = %+v, want only independent fork", search)
	}
}

func TestForkRecentTaskRepeatedOpenReusesIndependentTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Draft task management filtering implementation")
	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	second := app.ForkRecentTask(source.ProjectPath)
	if second.ProjectPath != forked.ProjectPath {
		t.Fatalf("second ForkRecentTask path = %q, want reused fork %q", second.ProjectPath, forked.ProjectPath)
	}
	if second.Name != forked.Name {
		t.Fatalf("second ForkRecentTask Name = %q, want %q", second.Name, forked.Name)
	}
	child := app.ForkRecentTask(forked.ProjectPath)
	if child.ProjectPath != forked.ProjectPath {
		t.Fatalf("child ForkRecentTask path = %q, want same existing fork %q", child.ProjectPath, forked.ProjectPath)
	}
	recent := app.SearchProjects("Draft task management", 10)
	if len(recent) != 1 || !searchResultsContainProjectPath(recent, forked.ProjectPath) {
		t.Fatalf("task management after repeated opens = %+v, want one independent fork", recent)
	}
}

func TestRecentTaskCarriesActiveWorkflowState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = workflow.NewWorkflowEngine(workflow.NewWorkflowRegistry(), nil, nil, nil)

	source := app.CreateRecentTask("Workflow stage output")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	if _, err := app.workflowEngine.StartWorkflowWithOptions(projectSessionOwnerID(source.ProjectPath), workflow.StructuredIntent{Category: workflow.WorkflowCoding, Summary: "build app"}, workflow.WorkflowStartOptions{ProjectPath: source.ProjectPath}); err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}

	recent := app.SearchProjects("Workflow stage output", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects returned %d results: %+v", len(recent), recent)
	}
	if recent[0].ActiveWorkflow == nil || recent[0].ActiveWorkflow.ProjectPath != source.ProjectPath || recent[0].ActiveWorkflow.Type != string(workflow.WorkflowCoding) {
		t.Fatalf("ActiveWorkflow = %#v, want source coding workflow", recent[0].ActiveWorkflow)
	}
}

func TestForkedRecentTaskKeepsPointerToSourceWorkflow(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = workflow.NewWorkflowEngine(workflow.NewWorkflowRegistry(), nil, nil, nil)

	source := app.CreateRecentTask("Forked workflow stage output")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	if _, err := app.workflowEngine.StartWorkflowWithOptions(projectSessionOwnerID(source.ProjectPath), workflow.StructuredIntent{Category: workflow.WorkflowCoding, Summary: "build app"}, workflow.WorkflowStartOptions{ProjectPath: source.ProjectPath}); err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}

	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	recent := app.SearchProjects("Forked workflow stage output", 10)
	if len(recent) != 1 || recent[0].ProjectPath != forked.ProjectPath {
		t.Fatalf("SearchProjects after fork = %+v, want visible fork only", recent)
	}
	if recent[0].ActiveWorkflow == nil || recent[0].ActiveWorkflow.ProjectPath != source.ProjectPath {
		t.Fatalf("fork ActiveWorkflow = %#v, want pointer to source %q", recent[0].ActiveWorkflow, source.ProjectPath)
	}
	scene, err := app.GetProjectScene(forked.ProjectPath)
	if err != nil {
		t.Fatalf("GetProjectScene(fork) error = %v", err)
	}
	if scene.ActiveWorkflow == nil || scene.ActiveWorkflow.ProjectPath != source.ProjectPath {
		t.Fatalf("scene ActiveWorkflow = %#v, want pointer to source %q", scene.ActiveWorkflow, source.ProjectPath)
	}
}

func TestRecentTaskWithWorkingDirCarriesExecutionWorkflowState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	workingDir := filepath.Join(t.TempDir(), "workflow-workdir")
	task := app.CreateRecentTaskWithWorkingDir("Working dir workflow state", workingDir)
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTaskWithWorkingDir returned empty project path")
	}
	now := time.Now()
	state := &workflow.WorkflowState{
		ID:          workflow.GenerateID(projectSessionOwnerID(filepath.Clean(workingDir))),
		UserID:      projectSessionOwnerID(filepath.Clean(workingDir)),
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: filepath.Clean(workingDir),
		Summary:     "build app",
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Name:   "Requirements",
			Status: workflow.PhaseRunning,
		}},
		CurrentPhase: 0,
		Status:       workflow.StatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := app.workflowV2.store.Save(state); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	recent := app.SearchProjects("Working dir workflow state", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects returned %d results: %+v", len(recent), recent)
	}
	if recent[0].ActiveWorkflow == nil || recent[0].ActiveWorkflow.ProjectPath != filepath.Clean(workingDir) || recent[0].ActiveWorkflow.Type != string(workflow.WorkflowCoding) || recent[0].ActiveWorkflow.Status != string(workflow.StatusActive) {
		t.Fatalf("ActiveWorkflow = %#v, want execution-path coding workflow", recent[0].ActiveWorkflow)
	}

	scene, err := app.GetProjectScene(task.ProjectPath)
	if err != nil {
		t.Fatalf("GetProjectScene error = %v", err)
	}
	if scene.ActiveWorkflow == nil || scene.ActiveWorkflow.ProjectPath != filepath.Clean(workingDir) {
		t.Fatalf("scene ActiveWorkflow = %#v, want execution-path workflow", scene.ActiveWorkflow)
	}
}

func TestRecentTaskWithWorkingDirCarriesTerminalWorkflowState(t *testing.T) {
	for _, status := range []workflow.WorkflowStatus{workflow.StatusCompleted, workflow.StatusCancelled} {
		t.Run(string(status), func(t *testing.T) {
			app := newProjectSearchTestApp(t)
			app.workflowEngine = nil
			app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

			workingDir := filepath.Join(t.TempDir(), string(status)+"-workflow-workdir")
			task := app.CreateRecentTaskWithWorkingDir("Terminal workflow state "+string(status), workingDir)
			state := &workflow.WorkflowState{
				ID:          workflow.GenerateID(projectSessionOwnerID(filepath.Clean(workingDir))),
				UserID:      projectSessionOwnerID(filepath.Clean(workingDir)),
				Type:        string(workflow.WorkflowCoding),
				ProjectPath: filepath.Clean(workingDir),
				Phases: []workflow.Phase{{
					ID:     workflow.PhaseCodingRequirements,
					Name:   "Requirements",
					Status: workflow.PhaseCompleted,
				}},
				CurrentPhase: 1,
				Status:       status,
			}
			if err := app.workflowV2.store.Save(state); err != nil {
				t.Fatalf("workflowV2 Save failed: %v", err)
			}

			recent := app.SearchProjects("Terminal workflow state "+string(status), 10)
			if len(recent) != 1 || recent[0].ActiveWorkflow == nil {
				t.Fatalf("SearchProjects = %+v, want terminal workflow snapshot", recent)
			}
			got := recent[0].ActiveWorkflow
			if got.Status != string(status) || got.ProjectPath != filepath.Clean(workingDir) || got.Phase != workflow.PhaseCodingRequirements {
				t.Fatalf("ActiveWorkflow = %#v, want %q workflow for %q", got, status, workingDir)
			}

			scene, err := app.GetProjectScene(task.ProjectPath)
			if err != nil {
				t.Fatalf("GetProjectScene error = %v", err)
			}
			if scene.ActiveWorkflow == nil || scene.ActiveWorkflow.Status != string(status) {
				t.Fatalf("scene ActiveWorkflow = %#v, want terminal %q workflow", scene.ActiveWorkflow, status)
			}
		})
	}
}

func TestCancelledWorkflowSnapshotDoesNotRequestReview(t *testing.T) {
	state := &workflow.WorkflowState{
		ID:          "wf2-cancelled",
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: "D:/work/cancelled",
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Status: workflow.PhaseWaitingConfirm,
		}},
		Status: workflow.StatusCancelled,
	}

	got := projectWorkflowStateFromV2(state)
	if got == nil || got.Status != string(workflow.StatusCancelled) || got.PendingReview {
		t.Fatalf("projectWorkflowStateFromV2() = %#v, want cancelled snapshot without pending review", got)
	}
	if got.Phase != workflow.PhaseCodingRequirements {
		t.Fatalf("projectWorkflowStateFromV2().Phase = %q, want %q", got.Phase, workflow.PhaseCodingRequirements)
	}
}

// A workflow that was active when the app was killed is suspended on the next
// startup. Its task row must not keep counting as in progress (sidebar filter,
// tray badge); it shows as interrupted until the user resumes it.
func TestSuspendedWorkflowSnapshotIsInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name        string
		phaseStatus workflow.PhaseStatus
	}{
		{name: "mid-execute", phaseStatus: workflow.PhaseRunning},
		{name: "waiting-confirm", phaseStatus: workflow.PhaseWaitingConfirm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &workflow.WorkflowState{
				ID:          "wf2-suspended",
				Type:        string(workflow.WorkflowCoding),
				ProjectPath: "D:/work/suspended",
				Phases: []workflow.Phase{{
					ID:     workflow.PhaseCodingImplementation,
					Name:   "Implementation",
					Status: tc.phaseStatus,
				}},
				Status:    workflow.StatusActive,
				Suspended: true,
			}

			got := projectWorkflowStateFromV2(state)
			if got == nil || got.Status != string(codingruntime.TaskInterrupted) {
				t.Fatalf("projectWorkflowStateFromV2() = %#v, want interrupted snapshot", got)
			}
			if projectWorkflowSnapshotActive(got) {
				t.Fatalf("suspended snapshot still counts as active: %#v", got)
			}
			// A suspended workflow cannot present its confirm until resumed, so
			// even a phase frozen at waiting-confirm must not invite a review.
			if got.PendingReview {
				t.Fatalf("suspended snapshot requests review: %#v", got)
			}
		})
	}
}

func TestStartupSuspensionDropsStaleRunningTaskRow(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	workingDir := filepath.Join(t.TempDir(), "killed-workflow-workdir")
	task := app.CreateRecentTaskWithWorkingDir("Killed mid-run", workingDir)
	ownerID := projectSessionOwnerID(filepath.Clean(workingDir))
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: filepath.Clean(workingDir),
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingImplementation,
			Name:   "Implementation",
			Status: workflow.PhaseRunning,
		}},
		CurrentPhase: 0,
		Status:       workflow.StatusActive,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	// Startup recovery: the app was killed while this workflow ran.
	if !app.cancelStaleWorkflowsOnStartup(app.workflowV2.machine, nil) {
		t.Fatal("cancelStaleWorkflowsOnStartup suspended nothing")
	}

	tasks := app.ListTasks(10)
	var row *ProjectSearchResult
	for i := range tasks {
		if tasks[i].ProjectPath == task.ProjectPath {
			row = &tasks[i]
			break
		}
	}
	if row == nil || row.ActiveWorkflow == nil {
		t.Fatalf("ListTasks = %+v, want workflow snapshot for %q", tasks, task.ProjectPath)
	}
	if row.ActiveWorkflow.Status != string(codingruntime.TaskInterrupted) {
		t.Fatalf("ActiveWorkflow.Status = %q, want interrupted so the row no longer counts as in progress", row.ActiveWorkflow.Status)
	}
	if projectWorkflowSnapshotActive(row.ActiveWorkflow) {
		t.Fatalf("suspended snapshot still counts as active: %#v", row.ActiveWorkflow)
	}
}

func TestRecentTaskPrefersActiveLegacyWorkflowOverTerminalV2Snapshot(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())
	app.workflowEngine = workflow.NewWorkflowEngine(workflow.NewWorkflowRegistry(), nil, nil, nil)

	workingDir := filepath.Join(t.TempDir(), "workflow-workdir")
	task := app.CreateRecentTaskWithWorkingDir("Prefer active workflow", workingDir)
	ownerID := projectSessionOwnerID(filepath.Clean(workingDir))
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: filepath.Clean(workingDir),
		Status:      workflow.StatusCompleted,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}
	if _, err := app.workflowEngine.StartWorkflowWithOptions(ownerID, workflow.StructuredIntent{Category: workflow.WorkflowProductDesign, Summary: "design app"}, workflow.WorkflowStartOptions{ProjectPath: filepath.Clean(workingDir)}); err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}

	recent := app.SearchProjects("Prefer active workflow", 10)
	if len(recent) != 1 || recent[0].ActiveWorkflow == nil {
		t.Fatalf("SearchProjects = %+v, want active workflow", recent)
	}
	if got := recent[0].ActiveWorkflow; got.Status != string(workflow.StatusActive) || got.Type != string(workflow.WorkflowProductDesign) {
		t.Fatalf("ActiveWorkflow = %#v, want active legacy workflow", got)
	}
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTaskWithWorkingDir returned empty project path")
	}
}

func TestNonForkSourceTagDoesNotBorrowWorkflowState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = workflow.NewWorkflowEngine(workflow.NewWorkflowRegistry(), nil, nil, nil)

	source := app.CreateRecentTask("Workflow source owner")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty source project path")
	}
	if _, err := app.workflowEngine.StartWorkflowWithOptions(projectSessionOwnerID(source.ProjectPath), workflow.StructuredIntent{Category: workflow.WorkflowCoding, Summary: "build app"}, workflow.WorkflowStartOptions{ProjectPath: source.ProjectPath}); err != nil {
		t.Fatalf("StartWorkflowWithOptions failed: %v", err)
	}

	other := app.createTaskRecord("Ordinary task with source tag", "ordinary output", []string{"source:" + source.ProjectPath}, false)
	if other.ProjectPath == "" {
		t.Fatal("createTaskRecord returned empty ordinary project path")
	}

	recent := app.SearchProjects("Ordinary task with source tag", 10)
	var ordinary *ProjectSearchResult
	for i := range recent {
		if recent[i].ProjectPath == other.ProjectPath {
			ordinary = &recent[i]
			break
		}
	}
	if ordinary == nil {
		t.Fatalf("SearchProjects results = %+v, want ordinary project %q", recent, other.ProjectPath)
	}
	if ordinary.ActiveWorkflow != nil {
		t.Fatalf("ordinary source-tagged task borrowed workflow state: %#v", ordinary.ActiveWorkflow)
	}
}

func TestNonForkSourceTagDoesNotCollapseRecentTaskLineage(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Ordinary source task")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty source project path")
	}
	other := app.createTaskRecord("Ordinary task with metadata source", "ordinary output", []string{"source:" + source.ProjectPath}, false)
	if other.ProjectPath == "" {
		t.Fatal("createTaskRecord returned empty ordinary project path")
	}

	recent := app.SearchProjects("", 10)
	if !searchResultsContainProjectPath(recent, source.ProjectPath) || !searchResultsContainProjectPath(recent, other.ProjectPath) {
		t.Fatalf("SearchProjects collapsed ordinary source tag lineage: %+v", recent)
	}
}

func TestForkRecentTaskRepeatedOpenRepairsMissingForkWorkspace(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Repair missing fork workspace")
	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}
	if err := os.RemoveAll(forked.ProjectPath); err != nil {
		t.Fatalf("RemoveAll fork workspace: %v", err)
	}

	reopened := app.ForkRecentTask(source.ProjectPath)
	if reopened.ProjectPath != forked.ProjectPath {
		t.Fatalf("reopened fork path = %q, want existing fork %q", reopened.ProjectPath, forked.ProjectPath)
	}
	if info, err := os.Stat(reopened.ProjectPath); err != nil || !info.IsDir() {
		t.Fatalf("reopened fork workspace not repaired, info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(reopened.ProjectPath, "task.md")); err != nil {
		t.Fatalf("reopened fork task.md missing: %v", err)
	}
}

func TestForkRecentTaskReopenAfterClosedTabReusesIndependentTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Reopen forked task")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	tabID := "proj-reopen-forked"
	_ = app.CreateProjectTabSession(tabID, forked.ProjectPath)
	app.CloseProjectTabSession(tabID)
	if got := app.LoadProjectTabIndex(); len(got) != 0 {
		t.Fatalf("LoadProjectTabIndex after close = %+v, want no restored tabs", got)
	}

	reopened := app.ForkRecentTask(source.ProjectPath)
	if reopened.ProjectPath != forked.ProjectPath {
		t.Fatalf("reopened fork path = %q, want existing fork %q", reopened.ProjectPath, forked.ProjectPath)
	}
	_ = app.CreateProjectTabSession(tabID, reopened.ProjectPath)
	got := app.LoadProjectTabIndex()
	if len(got) != 1 || got[0].ID != tabID || got[0].ProjectPath != forked.ProjectPath || got[0].Archived {
		t.Fatalf("LoadProjectTabIndex after reopen = %+v, want same fork tab active", got)
	}
	search := app.SearchProjects("Reopen forked task", 10)
	if len(search) != 1 || !searchResultsContainProjectPath(search, forked.ProjectPath) {
		t.Fatalf("search after reopen = %+v, want only existing fork", search)
	}
}

func TestForkRecentTaskConcurrentCallsReuseIndependentTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Concurrent task fork")
	const workers = 8
	results := make([]ProjectSearchResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = app.ForkRecentTask(source.ProjectPath)
		}(i)
	}
	close(start)
	wg.Wait()

	forks := map[string]bool{}
	for i, result := range results {
		if result.ProjectPath == "" {
			t.Fatalf("result[%d].ProjectPath empty", i)
		}
		if result.ProjectPath == source.ProjectPath {
			t.Fatalf("result[%d].ProjectPath = source %q", i, source.ProjectPath)
		}
		forks[result.ProjectPath] = true
	}
	if len(forks) != 1 {
		t.Fatalf("concurrent fork paths = %+v, want one reused independent fork", forks)
	}
	recent := app.SearchProjects("", 10)
	if len(recent) != 1 {
		t.Fatalf("task management after concurrent open = %+v, want one fork", recent)
	}
	for forkPath := range forks {
		if !searchResultsContainProjectPath(recent, forkPath) {
			t.Fatalf("task management after concurrent fork = %+v, missing fork %q", recent, forkPath)
		}
	}
}

func TestForkRecentTaskDoesNotReuseHiddenIndependentTask(t *testing.T) {
	app := newProjectSearchTestApp(t)

	source := app.CreateRecentTask("Hidden independent task")
	forked := app.ForkRecentTask(source.ProjectPath)
	app.HideTask(forked.ProjectPath)

	self := app.ForkRecentTask(forked.ProjectPath)
	if self.ProjectPath != "" {
		t.Fatalf("ForkRecentTask hidden fork path = %q, want empty", self.ProjectPath)
	}
}

func TestForkRecentTaskDoesNotCancelSourceProjectLoop(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Fork cancels running source task")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	mgr := NewRemoteSessionManager(app)
	client := NewRemoteHubClient(app, mgr)
	h := &IMMessageHandler{}
	client.imHandler = h
	mgr.SetHubClient(client)
	app.remoteSessions = mgr

	userID := "desktop-user:" + source.ProjectPath
	loop := NewLoopContext("project-loop", 3, nil)
	h.setSessionLoopCtx(userID, loop)
	go func() {
		<-loop.CancelC
		loop.Done()
	}()

	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	select {
	case <-loop.DoneC:
		t.Fatal("forking managed task cancelled source project loop")
	case <-time.After(50 * time.Millisecond):
	}
	loop.Cancel()
	select {
	case <-loop.DoneC:
	case <-time.After(2 * time.Second):
		t.Fatal("test cleanup did not stop source project loop")
	}
}

func TestForkRecentTaskRepeatedForkDoesNotCancelSourceProjectLoop(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Reuse fork cancels running source task")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	mgr := NewRemoteSessionManager(app)
	client := NewRemoteHubClient(app, mgr)
	h := &IMMessageHandler{}
	client.imHandler = h
	mgr.SetHubClient(client)
	app.remoteSessions = mgr

	userID := "desktop-user:" + forked.ProjectPath
	loop := NewLoopContext("project-loop", 3, nil)
	h.setSessionLoopCtx(userID, loop)
	go func() {
		<-loop.CancelC
		loop.Done()
	}()

	again := app.ForkRecentTask(forked.ProjectPath)
	if again.ProjectPath != forked.ProjectPath {
		t.Fatalf("second ForkRecentTask path = %q, want same existing fork %q", again.ProjectPath, forked.ProjectPath)
	}

	select {
	case <-loop.DoneC:
		t.Fatal("repeated fork cancelled source project loop")
	case <-time.After(50 * time.Millisecond):
	}
	loop.Cancel()
	select {
	case <-loop.DoneC:
	case <-time.After(2 * time.Second):
		t.Fatal("test cleanup did not stop source project loop")
	}
}

func TestLoadProjectTabIndexSkipsHiddenTasks(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Hidden restored tab task")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	_ = app.CreateProjectTabSession("proj-hidden", source.ProjectPath)
	if got := app.LoadProjectTabIndex(); len(got) != 1 || got[0].ProjectPath != source.ProjectPath {
		t.Fatalf("LoadProjectTabIndex before hide = %+v, want one active tab", got)
	}

	app.HideTask(source.ProjectPath)
	if got := app.LoadProjectTabIndex(); len(got) != 0 {
		t.Fatalf("LoadProjectTabIndex after hide = %+v, want hidden task skipped", got)
	}
}

func TestCreateProjectTabSessionReopensArchivedExistingSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Reopen closed managed task tab")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	tabID := "proj-reopen-existing"
	_ = app.CreateProjectTabSession(tabID, source.ProjectPath)
	app.CloseProjectTabSession(tabID)
	if got := app.LoadProjectTabIndex(); len(got) != 0 {
		t.Fatalf("LoadProjectTabIndex after close = %+v, want no active tabs", got)
	}

	_ = app.CreateProjectTabSession(tabID, source.ProjectPath)
	got := app.LoadProjectTabIndex()
	if len(got) != 1 || got[0].ID != tabID || got[0].ProjectPath != source.ProjectPath || got[0].Archived {
		t.Fatalf("LoadProjectTabIndex after reopen = %+v, want active reopened tab", got)
	}
	if got[0].Title != source.Name {
		t.Fatalf("restored tab title = %q, want task name %q", got[0].Title, source.Name)
	}
}

func TestProjectSessionOwnerIDNormalizesPathVariants(t *testing.T) {
	base := filepath.Clean(`D:\workprj\managed-task`)
	variants := []string{
		` D:\workprj\managed-task\ `,
		`d:/workprj/managed-task`,
		`D:/workprj/managed-task/.`,
	}
	want := projectSessionOwnerID(base)
	for _, variant := range variants {
		if got := projectSessionOwnerID(variant); got != want {
			t.Fatalf("projectSessionOwnerID(%q) = %q, want %q", variant, got, want)
		}
	}
}

func TestCreateProjectTabSessionNormalizesStoredProjectPath(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := filepath.Join(t.TempDir(), "task")
	variant := projectPath + string(filepath.Separator) + "."
	_ = app.CreateProjectTabSession("proj-normalized", variant)

	got := app.LoadProjectTabIndex()
	if len(got) != 1 {
		t.Fatalf("LoadProjectTabIndex = %+v, want one tab", got)
	}
	if got[0].ProjectPath != normalizeProjectSessionPath(projectPath) {
		t.Fatalf("stored project path = %q, want normalized %q", got[0].ProjectPath, normalizeProjectSessionPath(projectPath))
	}
}

func TestLoadProjectTabIndexRestoresRecentTaskDisplayName(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("北京天气")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	tabID := "proj-display-name"
	_ = app.CreateProjectTabSession(tabID, source.ProjectPath)
	got := app.LoadProjectTabIndex()
	if len(got) != 1 {
		t.Fatalf("LoadProjectTabIndex = %+v, want one active tab", got)
	}
	if got[0].Title != "北京天气" {
		t.Fatalf("restored tab title = %q, want task display name", got[0].Title)
	}
}

func TestCreateProjectTabSessionRejectsHiddenTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Reject hidden project tab create")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	app.HideTask(source.ProjectPath)

	msg := app.CreateProjectTabSession("proj-hidden-create", source.ProjectPath)
	if msg != "" {
		t.Fatalf("CreateProjectTabSession hidden task message = %q, want empty", msg)
	}
	if got := app.LoadProjectTabIndex(); len(got) != 0 {
		t.Fatalf("LoadProjectTabIndex after hidden create = %+v, want no active tabs", got)
	}
}

func TestCancelProjectTaskLoopForHandlerCancelsMatchingProjectSession(t *testing.T) {
	projectPath := "D:/tasks/running"
	userID := projectSessionOwnerID(projectPath)
	h := &IMMessageHandler{}
	loop := NewLoopContext("project-loop", 3, nil)
	h.setSessionLoopCtx(userID, loop)
	go func() {
		<-loop.CancelC
		loop.Done()
	}()

	if !cancelProjectTaskLoopForHandler(h, projectPath) {
		t.Fatal("cancelProjectTaskLoopForHandler returned false, want true for active project loop")
	}
	select {
	case <-loop.DoneC:
	case <-time.After(2 * time.Second):
		t.Fatal("project loop was not cancelled")
	}
	if !loop.IsCancelled() {
		t.Fatal("project loop CancelC was not closed")
	}
}

func TestCloseProjectTabSessionCancelsRunningProjectLoop(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Close running managed task tab")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	tabID := "proj-close-running"
	_ = app.CreateProjectTabSession(tabID, source.ProjectPath)
	mgr := NewRemoteSessionManager(app)
	client := NewRemoteHubClient(app, mgr)
	h := &IMMessageHandler{}
	client.imHandler = h
	mgr.SetHubClient(client)
	app.remoteSessions = mgr

	userID := "desktop-user:" + source.ProjectPath
	loop := NewLoopContext("project-loop", 3, nil)
	h.setSessionLoopCtx(userID, loop)
	go func() {
		<-loop.CancelC
		loop.Done()
	}()

	app.CloseProjectTabSession(tabID)

	select {
	case <-loop.DoneC:
	case <-time.After(2 * time.Second):
		t.Fatal("closing project tab did not cancel running project loop")
	}
	if _, ok := app.tabProjectPaths.Load(tabID); ok {
		t.Fatal("tab project path cache was not cleared")
	}

	index, err := app.ensureProjectTabSessionPersist().LoadIndex()
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	for _, entry := range index.Tabs {
		if entry.ID == tabID {
			if !entry.Archived {
				t.Fatalf("tab index entry = %+v, want archived", entry)
			}
			return
		}
	}
	t.Fatalf("tab %q not found in index: %+v", tabID, index.Tabs)
}

func TestCloseProjectTabSessionCancelsCachedLoopWhenTabMissingFromIndex(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := filepath.Join(app.GetDataDir(), "tasks", "cached-running")
	tabID := "proj-cached-running"
	app.tabProjectPaths.Store(tabID, projectPath)

	mgr := NewRemoteSessionManager(app)
	client := NewRemoteHubClient(app, mgr)
	h := &IMMessageHandler{}
	client.imHandler = h
	mgr.SetHubClient(client)
	app.remoteSessions = mgr

	userID := "desktop-user:" + projectPath
	loop := NewLoopContext("project-loop", 3, nil)
	h.setSessionLoopCtx(userID, loop)
	go func() {
		<-loop.CancelC
		loop.Done()
	}()

	app.CloseProjectTabSession(tabID)

	select {
	case <-loop.DoneC:
	case <-time.After(2 * time.Second):
		t.Fatal("closing cached project tab did not cancel running project loop")
	}
	if _, ok := app.tabProjectPaths.Load(tabID); ok {
		t.Fatal("tab project path cache was not cleared")
	}
}

func TestSendMessageForTabRejectsHiddenTask(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Reject hidden project tab send")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	tabID := "proj-hidden-send"
	_ = app.CreateProjectTabSession(tabID, source.ProjectPath)
	app.HideTask(source.ProjectPath)

	if _, err := app.SendMessageForTab(tabID, "continue", ""); err == nil || !strings.Contains(err.Error(), "project task is closed") {
		t.Fatalf("SendMessageForTab hidden task err = %v, want closed-task error", err)
	}
}

func TestSendAIAssistantMessageRejectsHiddenProjectPath(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Reject hidden direct project send")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	app.HideTask(source.ProjectPath)

	if _, err := app.SendAIAssistantMessage(AIAssistantSendRequest{Text: "continue", ProjectPath: source.ProjectPath}); err == nil || !strings.Contains(err.Error(), "project task is closed") {
		t.Fatalf("SendAIAssistantMessage hidden project err = %v, want closed-task error", err)
	}
}

func TestSendAIAssistantMessageRoutesRecentTaskToWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "task-worktree")
	source := app.CreateRecentTaskWithWorkingDir("Route direct project send", workingDir)
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTaskWithWorkingDir returned empty project path")
	}

	resp, err := app.SendAIAssistantMessage(AIAssistantSendRequest{
		Text:         "continue",
		ProjectPath:  source.ProjectPath,
		EventScopeID: "tab-direct-working-dir",
	})
	if err != nil {
		t.Fatalf("SendAIAssistantMessage err = %v", err)
	}
	if resp == nil || !resp.Deferred {
		t.Fatalf("SendAIAssistantMessage resp = %#v, want deferred response", resp)
	}
	if info, err := os.Stat(workingDir); err != nil || !info.IsDir() {
		t.Fatalf("workingDir was not prepared, info=%v err=%v", info, err)
	}

	taskSession := desktopAIAssistantUserIDForProjectPath(source.ProjectPath)
	scope, ok := app.sessionEventScopeIDs.Load(taskSession)
	if !ok || scope != "tab-direct-working-dir" {
		t.Fatalf("task session scope = %#v, %v; want tab-direct-working-dir", scope, ok)
	}
	workingDirSession := desktopAIAssistantUserIDForProjectPath(filepath.Clean(workingDir))
	if _, ok := app.sessionEventScopeIDs.Load(workingDirSession); ok {
		t.Fatalf("working dir session %q unexpectedly received event scope", workingDirSession)
	}
}

func TestSendMessageForTabRoutesRecentTaskToWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "task-worktree")
	source := app.CreateRecentTaskWithWorkingDir("Route tab project send", workingDir)
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTaskWithWorkingDir returned empty project path")
	}

	tabID := "proj-working-dir-send"
	if msg := app.CreateProjectTabSession(tabID, source.ProjectPath); strings.TrimSpace(msg) == "" {
		t.Fatal("CreateProjectTabSession returned empty context message")
	}

	resp, err := app.SendMessageForTab(tabID, "continue", source.ProjectPath)
	if err != nil {
		t.Fatalf("SendMessageForTab err = %v", err)
	}
	if resp == nil || !resp.Deferred {
		t.Fatalf("SendMessageForTab resp = %#v, want deferred response", resp)
	}
	if info, err := os.Stat(workingDir); err != nil || !info.IsDir() {
		t.Fatalf("workingDir was not prepared, info=%v err=%v", info, err)
	}

	taskSession := desktopAIAssistantUserIDForProjectPath(source.ProjectPath)
	scope, ok := app.sessionEventScopeIDs.Load(taskSession)
	if !ok || scope != tabID {
		t.Fatalf("task session scope = %#v, %v; want %q", scope, ok, tabID)
	}
	workingDirSession := desktopAIAssistantUserIDForProjectPath(filepath.Clean(workingDir))
	if _, ok := app.sessionEventScopeIDs.Load(workingDirSession); ok {
		t.Fatalf("working dir session %q unexpectedly received event scope", workingDirSession)
	}
}

func TestCreateRecentTaskRejectsGenericCommandName(t *testing.T) {
	app := newProjectSearchTestApp(t)

	created := app.CreateRecentTask("Review/Fix/Optimize")
	if created.ID != "" || created.Name != "" || created.ProjectPath != "" || created.HasOutput {
		t.Fatalf("generic CreateRecentTask = %#v, want zero result", created)
	}
	if got := app.SearchProjects("", 10); len(got) != 0 {
		t.Fatalf("SearchProjects returned %d records for generic task", len(got))
	}
}

func TestCreateRecentTaskIgnoresBlankName(t *testing.T) {
	app := newProjectSearchTestApp(t)

	created := app.CreateRecentTask(" \t\n ")
	if created.ID != "" || created.Name != "" || created.ProjectPath != "" || len(created.Tags) != 0 {
		t.Fatalf("blank CreateRecentTask = %#v, want zero result", created)
	}
	if got := app.SearchProjects("", 10); len(got) != 0 {
		t.Fatalf("SearchProjects returned %d records for blank task", len(got))
	}
}

func TestRecentTaskSlug(t *testing.T) {
	tests := map[string]string{
		"Hello World!":                  "hello-world",
		"---Alpha_Beta---":              "alpha_beta",
		"\u4e2d\u6587\u4efb\u52a1":      "\u4e2d\u6587\u4efb\u52a1", // Chinese letters kept
		"\u6280\u672f\u670d\u52a1 2026": "\u6280\u672f\u670d\u52a1-2026",
		"  A   B   C  ":                 "a-b-c",
		"!!!":                           "task",
		"CON":                           "con-task", // Windows reserved device name
		"com1":                          "com1-task",
		"01234567890123456789012345678901234567890123456789": "0123456789012345678901234567890123456789",
	}
	for input, want := range tests {
		if got := recentTaskSlug(input); got != want {
			t.Fatalf("recentTaskSlug(%q) = %q, want %q", input, got, want)
		}
	}
	// Rune cap (not byte): 50 CJK letters → 40-rune slug.
	longCJK := strings.Repeat("\u6d4b", 50)
	if got := recentTaskSlug(longCJK); len([]rune(got)) != 40 {
		t.Fatalf("recentTaskSlug long CJK runes = %d, want 40 (got %q)", len([]rune(got)), got)
	}
}

func TestCreateTaskSeedsWorkspaceAndChineseSlug(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	if app.memoryStore == nil {
		t.Fatal("memory store nil")
	}

	created := app.CreateTask("技术服务响应分析", "")
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty project path")
	}
	base := filepath.Base(created.ProjectPath)
	if !strings.HasPrefix(base, "技术服务响应分析-") {
		t.Fatalf("expected Chinese slug prefix, got base=%q path=%q", base, created.ProjectPath)
	}
	ws := filepath.Join(created.ProjectPath, "workspace")
	if info, err := os.Stat(ws); err != nil || !info.IsDir() {
		t.Fatalf("workspace dir missing: %v", err)
	}
	readme := filepath.Join(ws, "README.md")
	data, err := os.ReadFile(readme)
	if err != nil {
		t.Fatalf("workspace README missing: %v", err)
	}
	if !strings.Contains(string(data), "默认执行目录") {
		t.Fatalf("README content unexpected: %s", data)
	}
	// Execution path for managed task with no working_dir tag is workspace/.
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); got != ws {
		t.Fatalf("execution path = %q, want %q", got, ws)
	}
}

func TestCreateTaskWithWorkingDirSkipsSandboxReadme(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	custom := t.TempDir()
	created := app.CreateTask("WithDir", custom)
	if created.ProjectPath == "" {
		t.Fatal("empty project path")
	}
	wsReadme := filepath.Join(created.ProjectPath, "workspace", "README.md")
	if _, err := os.Stat(wsReadme); !os.IsNotExist(err) {
		t.Fatalf("sandbox README should not be written when custom working dir is set; err=%v", err)
	}
	if got := app.recentTaskExecutionProjectPath(created.ProjectPath); filepath.Clean(got) != filepath.Clean(custom) {
		t.Fatalf("execution path = %q, want custom %q", got, custom)
	}
}

func TestCreateProjectTabSessionUsesNewTaskWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := filepath.Join(t.TempDir(), "chosen-workspace")
	created := app.CreateTask("Open in chosen workspace", workingDir)
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty project path")
	}

	tabID := "proj-new-task-working-dir"
	if msg := app.CreateProjectTabSession(tabID, created.ProjectPath); strings.TrimSpace(msg) == "" {
		t.Fatal("CreateProjectTabSession returned empty context message")
	}
	if got := app.GetTabWorkingDir(tabID)["path"]; got != filepath.Clean(workingDir) {
		t.Fatalf("new task tab working dir = %q, want %q", got, filepath.Clean(workingDir))
	}
	if got := app.EffectiveWorkingDirForOwner(projectSessionOwnerID(created.ProjectPath)); got != filepath.Clean(workingDir) {
		t.Fatalf("new task owner working dir = %q, want %q", got, filepath.Clean(workingDir))
	}

	app.CloseProjectTabSession(tabID)
	if msg := app.CreateProjectTabSession(tabID, created.ProjectPath); strings.TrimSpace(msg) == "" {
		t.Fatal("reopened CreateProjectTabSession returned empty context message")
	}
	if got := app.GetTabWorkingDir(tabID)["path"]; got != filepath.Clean(workingDir) {
		t.Fatalf("reopened new task tab working dir = %q, want %q", got, filepath.Clean(workingDir))
	}
}

func TestHideTaskRejectsPathVariantsWhenOpeningProjectTab(t *testing.T) {
	app := newProjectSearchTestApp(t)
	created := app.CreateTask("Hidden task path normalization", t.TempDir())
	if created.ProjectPath == "" {
		t.Fatal("CreateTask returned empty project path")
	}

	app.HideTask(created.ProjectPath + string(filepath.Separator))
	if msg := app.CreateProjectTabSession("proj-hidden-path-variant", created.ProjectPath); msg != "" {
		t.Fatalf("CreateProjectTabSession hidden task message = %q, want empty", msg)
	}
}

func TestNormalizeRecentTaskName(t *testing.T) {
	if got := normalizeRecentTaskName("  Alpha\n\tBeta   Gamma  "); got != "Alpha Beta Gamma" {
		t.Fatalf("normalizeRecentTaskName whitespace = %q", got)
	}
	long := strings.Repeat("\u6d4b", 130)
	if got := normalizeRecentTaskName(long); len([]rune(got)) != 120 {
		t.Fatalf("normalizeRecentTaskName length = %d, want 120", len([]rune(got)))
	}
}

func TestRepairMergedTaskIdentityEntriesRestoresAbsorbedTasks(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.disableBackgroundEmbeddingForTest = true

	taskA := app.CreateTask("合并幸存任务", "")
	taskB := app.CreateTask("被吸收任务", "")
	if taskA.ProjectPath == "" || taskB.ProjectPath == "" {
		t.Fatalf("setup paths A=%q B=%q", taskA.ProjectPath, taskB.ProjectPath)
	}
	entryWithTag := func(tag string) (memory.Entry, bool) {
		for _, e := range app.memoryStore.List(memory.CategoryTaskArtifact, "") {
			for _, tg := range e.Tags {
				if tg == tag {
					return e, true
				}
			}
		}
		return memory.Entry{}, false
	}
	entryA, okA := entryWithTag(taskA.ProjectPath)
	entryB, okB := entryWithTag(taskB.ProjectPath)
	if !okA || !okB {
		t.Fatalf("identity entries missing: A=%v B=%v", okA, okB)
	}

	// Simulate the compressor/semantic-dedup merge: union B's tags into A's
	// identity entry and tombstone B's entry. B's sidebar record disappears,
	// and B's identity upserts now hit the merged A entry.
	merged := entryA
	merged.Tags = append(append([]string{}, entryA.Tags...), entryB.Tags...)
	if err := app.memoryStore.UpdateEntriesAndDeleteIDs([]memory.Entry{merged}, []string{entryB.ID}); err != nil {
		t.Fatalf("simulate merge: %v", err)
	}
	app.memoryStore.WaitRebuild()

	if n := app.repairMergedTaskIdentityEntries(app.memoryStore); n != 1 {
		t.Fatalf("repairMergedTaskIdentityEntries = %d, want 1", n)
	}
	// The merged entry keeps its own task but no longer carries B's dir tag.
	for _, e := range app.memoryStore.List(memory.CategoryTaskArtifact, "") {
		if e.ID != entryA.ID {
			continue
		}
		for _, tag := range e.Tags {
			if tag == taskB.ProjectPath {
				t.Fatalf("absorbed dir tag not stripped from merged entry: %v", e.Tags)
			}
		}
	}

	if n := app.recoverManagedTaskRecordsFromDisk(); n < 1 {
		t.Fatalf("recoverManagedTaskRecordsFromDisk = %d, want >= 1", n)
	}
	// B has its own identity entry again (not the merged A entry).
	if _, ok := entryWithTag(taskB.ProjectPath); !ok {
		t.Fatal("absorbed task identity entry was not recreated")
	}
	if e, ok := entryWithTag(taskB.ProjectPath); ok && e.ID == entryA.ID {
		t.Fatal("absorbed task identity still points at the merged entry")
	}

	listed := app.ListTasks(50)
	paths := map[string]bool{}
	for _, item := range listed {
		paths[item.ProjectPath] = true
	}
	if !paths[taskA.ProjectPath] || !paths[taskB.ProjectPath] {
		t.Fatalf("ListTasks = %#v, want both surviving and absorbed tasks", paths)
	}
}

// 库被 retire 掉的那一刻正好夹在「判空」与「读库」之间 —— 这一路不能再崩。
//
// 原来那份代码读两遍字段（判空一遍、List 一遍）：换数据目录那条路把
// a.memoryStore 置 nil，第二遍拿到 nil，整个进程崩在 nil 解引用上
// （guiapp/app.go 的 ensureMemoryStore：解锁之后、repair 之前正好是那个
// 窗口）。
func TestRepairMergedTaskIdentityEntriesSurvivesAConcurrentRetire(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.disableBackgroundEmbeddingForTest = true
	app.ensureMemoryStore()

	store := app.memoryStore
	if store == nil {
		t.Fatal("memory store missing")
	}
	// 库归这条用例自己关：a.memoryStore 会被置 nil，应用那份清理就关不到它了。
	t.Cleanup(func() { store.Stop() })

	original := repairMergedTaskIdentityEntriesHook
	repairMergedTaskIdentityEntriesHook = func() {
		app.memoryStoreMu.Lock()
		app.memoryStore = nil
		app.memoryStoreMu.Unlock()
	}
	t.Cleanup(func() { repairMergedTaskIdentityEntriesHook = original })

	if n := app.repairMergedTaskIdentityEntries(store); n != 0 {
		t.Fatalf("repairMergedTaskIdentityEntries = %d, want 0", n)
	}
}

func TestSearchProjectsMergesRemoteCodingRuntimeRunningStatus(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	created := app.CreateRemoteCodingTask("Remote run task", "10.0.0.8", "ubuntu", "/home/testprj-2", 22)
	if created.ProjectPath == "" {
		t.Fatal("CreateRemoteCodingTask returned empty project path")
	}
	// No runtime row yet: the task files under its regular (completed) bucket.
	recent := app.SearchProjects("Remote run task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the remote task row", recent)
	}
	if recent[0].ActiveWorkflow != nil {
		t.Fatalf("ActiveWorkflow = %#v, want nil before any run", recent[0].ActiveWorkflow)
	}

	// A remote coding runtime attempt starts on the same workdir.
	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-remote", ProjectRef: "/home/testprj-2", Mode: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: "/home/testprj-2", Mode: "remote"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	recent = app.SearchProjects("Remote run task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the remote task row", recent)
	}
	if got := recent[0].ActiveWorkflow; got == nil || got.Status != string(codingruntime.TaskRunning) {
		t.Fatalf("ActiveWorkflow = %#v, want coding runtime running snapshot", got)
	}
}

func TestSharedWorkingDirectoryCodingRunDoesNotMarkIdleSibling(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	workingDir := filepath.Join(t.TempDir(), "shared-prog")
	runningTask := app.CreateTaskWithMode("Running shared task", workingDir, "coding_dev")
	idleTask := app.CreateTaskWithMode("zxq-quiet-only", workingDir, "coding_dev")
	if runningTask.ProjectPath == "" || idleTask.ProjectPath == "" || runningTask.ProjectPath == idleTask.ProjectPath {
		t.Fatalf("task paths running=%q idle=%q", runningTask.ProjectPath, idleTask.ProjectPath)
	}
	// The idle task already finished its own work. Its snapshot records the
	// shared directory as the project path, which is also where the other
	// task is running. That path must stay this task's completed status.
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())
	idleOwner := projectSessionOwnerID(idleTask.ProjectPath)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(idleOwner),
		UserID:      idleOwner,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: filepath.Clean(workingDir),
		Status:      workflow.StatusCompleted,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Status: workflow.PhaseCompleted,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-shared", ProjectRef: filepath.Clean(workingDir), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: filepath.Clean(workingDir), Mode: "local"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	statusOf := func(path string) string {
		t.Helper()
		for _, item := range app.ListTasks(50) {
			if item.ProjectPath != path {
				continue
			}
			if item.ActiveWorkflow == nil {
				return ""
			}
			return item.ActiveWorkflow.Status
		}
		t.Fatalf("ListTasks missing %s", path)
		return ""
	}
	// The ledger only knows the directory. Until a task session owns the run,
	// neither sibling should display that directory status as its own.
	if got := statusOf(runningTask.ProjectPath); got != "" {
		t.Fatalf("unattributed running task status = %q, want empty", got)
	}
	if got := statusOf(idleTask.ProjectPath); got != string(workflow.StatusCompleted) {
		t.Fatalf("idle task status = %q, want its own completed snapshot", got)
	}

	owner := projectSessionOwnerID(runningTask.ProjectPath)
	beginForegroundAgentOwner(owner)
	defer endForegroundAgentOwner(owner)

	if got := statusOf(runningTask.ProjectPath); got != string(codingruntime.TaskRunning) {
		t.Fatalf("executing task status = %q, want running", got)
	}
	if got := statusOf(idleTask.ProjectPath); got != string(workflow.StatusCompleted) {
		t.Fatalf("idle sibling status = %q, want its own completed snapshot", got)
	}
	// A search that hits only the idle task must not treat its directory as
	// unique and inherit the other task's run.
	searched := app.SearchTasks("zxq-quiet-only", 10)
	if len(searched) != 1 || searched[0].ProjectPath != idleTask.ProjectPath {
		t.Fatalf("SearchTasks = %+v, want only the idle task", searched)
	}
	if searched[0].ActiveWorkflow == nil || searched[0].ActiveWorkflow.Status != string(workflow.StatusCompleted) {
		t.Fatalf("searched idle status = %#v, want completed", searched[0].ActiveWorkflow)
	}

	// Two sessions can edit different parts of the same directory at once.
	beginForegroundAgentOwner(idleOwner)
	defer endForegroundAgentOwner(idleOwner)
	if got := statusOf(runningTask.ProjectPath); got != string(codingruntime.TaskRunning) {
		t.Fatalf("first executing task status = %q, want running", got)
	}
	if got := statusOf(idleTask.ProjectPath); got != string(codingruntime.TaskRunning) {
		t.Fatalf("second executing task status = %q, want running", got)
	}
}

func TestSharedWorkingDirectoryWorkflowDoesNotMarkIdleSibling(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	workingDir := filepath.Join(t.TempDir(), "shared-workflow")
	runningTask := app.CreateTaskWithMode("Running workflow task", workingDir, "coding_dev")
	idleTask := app.CreateTaskWithMode("Idle workflow task", workingDir, "coding_dev")
	if runningTask.ProjectPath == "" || idleTask.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned an empty project path")
	}
	dir := runningTask.WorkingDir
	if dir == "" {
		t.Fatal("shared working directory was not stored")
	}
	ownerID := projectSessionOwnerID(dir)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: dir,
		Status:      workflow.StatusActive,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Status: workflow.PhaseRunning,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	statusOf := func(path string) string {
		t.Helper()
		for _, item := range app.ListTasks(50) {
			if item.ProjectPath != path {
				continue
			}
			if item.ActiveWorkflow == nil {
				return ""
			}
			return item.ActiveWorkflow.Status
		}
		t.Fatalf("ListTasks missing %s", path)
		return ""
	}
	if got := statusOf(idleTask.ProjectPath); got != "" {
		t.Fatalf("idle sibling status = %q, want empty", got)
	}
	if got := statusOf(runningTask.ProjectPath); got != "" {
		t.Fatalf("unattributed task status = %q, want empty", got)
	}

	owner := projectSessionOwnerID(runningTask.ProjectPath)
	beginForegroundAgentOwner(owner)
	defer endForegroundAgentOwner(owner)
	if got := statusOf(runningTask.ProjectPath); got != string(workflow.StatusActive) {
		t.Fatalf("executing task status = %q, want active", got)
	}
	if got := statusOf(idleTask.ProjectPath); got != "" {
		t.Fatalf("idle sibling status = %q, want empty while the other task runs", got)
	}

	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:     workflow.GenerateID(ownerID),
		UserID: ownerID,
		Type:   string(workflow.WorkflowCoding),
		Status: workflow.StatusActive,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Status: workflow.PhaseRunning,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(runningTask.ProjectPath); got != string(workflow.StatusActive) {
		t.Fatalf("executing task status with pathless directory workflow = %q, want active", got)
	}
	if got := statusOf(idleTask.ProjectPath); got != "" {
		t.Fatalf("idle sibling status with pathless directory workflow = %q, want empty", got)
	}
}

func TestSearchProjectsMergesLocalCodingRuntimeBlockedStatus(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	workingDir := filepath.Join(t.TempDir(), "coding-workdir")
	created := app.CreateTaskWithMode("Local coding task", workingDir, "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}

	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-local", ProjectRef: filepath.Clean(workingDir), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: filepath.Clean(workingDir), Mode: "local"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishAttempt(attempt.AttemptID, "worker", codingruntime.FinishInput{Status: codingruntime.TaskBlocked, SideEffectState: codingruntime.SideEffectNone}, time.Now()); err != nil {
		t.Fatal(err)
	}

	recent := app.SearchProjects("Local coding task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the local coding task row", recent)
	}
	got := recent[0].ActiveWorkflow
	if got == nil || got.PendingReview || got.Status != string(codingruntime.TaskFailed) {
		t.Fatalf("ActiveWorkflow = %#v, want a fatal block surfaced as failed", got)
	}
}

func TestSearchProjectsKeepsFailedCodingTurnFailedWhenItWroteFiles(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	workingDir := filepath.Join(t.TempDir(), "coding-workdir")
	created := app.CreateTaskWithMode("Send mail task", workingDir, "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}

	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-failed", ProjectRef: filepath.Clean(workingDir), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: filepath.Clean(workingDir), Mode: "local"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishAttempt(attempt.AttemptID, "worker", codingruntime.FinishInput{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectObserved}, time.Now()); err != nil {
		t.Fatal(err)
	}

	recent := app.SearchProjects("Send mail task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the coding task row", recent)
	}
	if !recent[0].HasOutput {
		t.Fatal("task row lost has_output; the regression is a failed turn that still produced a file")
	}
	got := recent[0].ActiveWorkflow
	if got == nil || got.Status != string(codingruntime.TaskFailed) {
		t.Fatalf("ActiveWorkflow = %#v, want failed despite has_output", got)
	}
}

func TestSearchProjectsOpensExistingLedgerAfterRestart(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	t.Cleanup(func() { app.closeCodingRuntimeStore() })

	dbPath := filepath.Join(app.GetDataDir(), "coding_runtime.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := codingruntime.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	workingDir := filepath.Join(t.TempDir(), "coding-workdir")
	created := app.CreateTaskWithMode("Send mail task", workingDir, "coding_dev")
	if created.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-failed", ProjectRef: filepath.Clean(workingDir), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: filepath.Clean(workingDir), Mode: "local"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishAttempt(attempt.AttemptID, "worker", codingruntime.FinishInput{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectObserved}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// A restarted process has the file and no open store. The sidebar must
	// still read the failure instead of treating the written file as success.
	if app.codingRuntimeStore != nil {
		t.Fatal("test setup left the ledger open")
	}

	recent := app.SearchProjects("Send mail task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the coding task row", recent)
	}
	got := recent[0].ActiveWorkflow
	if got == nil || got.Status != string(codingruntime.TaskFailed) {
		t.Fatalf("ActiveWorkflow = %#v, want failed from the existing ledger", got)
	}
}

func TestCodingRuntimeRefForTaskTagsPrefersRemoteWorkDir(t *testing.T) {
	tags := []string{
		"task_management",
		"remote_coding_dev",
		"coding_dev",
		`working_dir:F:\test-prog`,
		"remote_host:www.driverdevelop.com",
		"remote_workdir:/home/testprj-2",
	}
	if ref := codingRuntimeRefForTaskTags(tags); ref != "/home/testprj-2" {
		t.Fatalf("ref = %q, want remote workdir", ref)
	}
	if ref := codingRuntimeRefForTaskTags([]string{"coding_dev", `working_dir:F:\test-prog`}); ref != `F:\test-prog` {
		t.Fatalf("ref = %q, want local working dir", ref)
	}
	if ref := codingRuntimeRefForTaskTags([]string{"task_management", `working_dir:F:\test-prog`}); ref != "" {
		t.Fatalf("ref = %q, want empty for non-coding row", ref)
	}
}

func TestSearchProjectsKeepsActiveWorkflowSnapshotOverCodingRuntimeMerge(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	created := app.CreateRemoteCodingTask("Snapshot precedence task", "10.0.0.8", "ubuntu", "/home/testprj-2", 22)
	if created.ProjectPath == "" {
		t.Fatal("CreateRemoteCodingTask returned empty project path")
	}
	// Active workflow snapshot for the task row itself: it must win over the
	// coding runtime merge so phase detail is preserved.
	now := time.Now()
	state := &workflow.WorkflowState{
		ID:          workflow.GenerateID(projectSessionOwnerID(created.ProjectPath)),
		UserID:      projectSessionOwnerID(created.ProjectPath),
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: created.ProjectPath,
		Summary:     "review phase",
		Phases: []workflow.Phase{{
			ID:     "review",
			Name:   "Review",
			Status: workflow.PhaseRunning,
		}},
		CurrentPhase: 0,
		Status:       workflow.StatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := app.workflowV2.store.Save(state); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}
	// A coding runtime run is also active on the same remote workdir.
	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-precedence", ProjectRef: "/home/testprj-2", Mode: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: "/home/testprj-2", Mode: "remote"}, now); err != nil {
		t.Fatal(err)
	}

	recent := app.SearchProjects("Snapshot precedence task", 10)
	if len(recent) != 1 {
		t.Fatalf("SearchProjects = %+v, want the remote task row", recent)
	}
	got := recent[0].ActiveWorkflow
	if got == nil || got.Status != string(workflow.StatusActive) || got.Phase != "review" {
		t.Fatalf("ActiveWorkflow = %#v, want active workflow snapshot with phase detail", got)
	}
}

// A task that is executing right now must not keep the pause/interrupt left by
// the previous attempt. The sidebar reads only this durable row, so a run that
// keeps going while another task's tab is open has to say 进行中 here; the
// visible-tab live signal disappears as soon as the user switches away.
func TestTaskListRowShowsRunningWhileItsSessionExecutes(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	task := app.CreateRecentTask("Live run keeps its row running")
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	ownerID := projectSessionOwnerID(task.ProjectPath)
	// The app was killed mid-run, so the durable snapshot is a suspended
	// (interrupted) workflow and the row is filed as pending.
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: task.ProjectPath,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingImplementation,
			Name:   "Implementation",
			Status: workflow.PhaseRunning,
		}},
		Status:    workflow.StatusActive,
		Suspended: true,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	rowFor := func() *ProjectSearchResult {
		t.Helper()
		for _, row := range app.ListTasks(10) {
			if row.ProjectPath == task.ProjectPath {
				found := row
				return &found
			}
		}
		t.Fatalf("ListTasks has no row for %q", task.ProjectPath)
		return nil
	}

	if row := rowFor(); row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(codingruntime.TaskInterrupted) {
		t.Fatalf("idle row = %#v, want the interrupted snapshot", row.ActiveWorkflow)
	}

	// The user resumed the task; its own session now owns a foreground loop.
	cleanup := app.beginForegroundAgentLoop(ownerID, "req-live-row", "chat")
	defer cleanup()

	row := rowFor()
	if row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(codingruntime.TaskRunning) {
		t.Fatalf("running row = %#v, want running while the session executes", row.ActiveWorkflow)
	}
	// The task's evidence panel reads the same rule, so it cannot present the
	// old pause beside a row that says in progress.
	scene, err := app.GetProjectScene(task.ProjectPath)
	if err != nil {
		t.Fatalf("GetProjectScene error = %v", err)
	}
	if scene.ActiveWorkflow == nil || scene.ActiveWorkflow.Status != string(codingruntime.TaskRunning) {
		t.Fatalf("scene ActiveWorkflow = %#v, want running while the session executes", scene.ActiveWorkflow)
	}

	// The loop ends and the durable outcome is authoritative again.
	cleanup()
	if row := rowFor(); row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(codingruntime.TaskInterrupted) {
		t.Fatalf("finished row = %#v, want the interrupted snapshot again", row.ActiveWorkflow)
	}
}

// The coding ledger files a dead lease as interrupted and asks for recovery.
// Once the same task is executing again, that recovery prompt is about the
// attempt the live run already continued, so the row is in progress.
func TestTaskListRowShowsRunningOverInterruptedCodingLedger(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	store, err := codingruntime.NewSQLiteStore(filepath.Join(t.TempDir(), "coding_runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app.codingRuntimeStore = store

	workingDir := filepath.Join(t.TempDir(), "ledger-prog")
	task := app.CreateTaskWithMode("Interrupted ledger task", workingDir, "coding_dev")
	if task.ProjectPath == "" {
		t.Fatal("CreateTaskWithMode returned empty project path")
	}
	runtimeTask, err := store.CreateTask(codingruntime.Task{TaskID: "rt-interrupted", ProjectRef: filepath.Clean(workingDir), Mode: "local"})
	if err != nil {
		t.Fatal(err)
	}
	// The app died with this lease held, so the attempt is already dead.
	if _, err := store.StartAttempt(runtimeTask.TaskID, "worker", time.Minute, codingruntime.PolicySnapshot{ProjectRoot: filepath.Clean(workingDir), Mode: "local"}, time.Now().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExpireLeases(time.Now()); err != nil {
		t.Fatal(err)
	}

	statusOf := func() string {
		t.Helper()
		for _, item := range app.ListTasks(50) {
			if item.ProjectPath != task.ProjectPath {
				continue
			}
			if item.ActiveWorkflow == nil {
				return ""
			}
			return item.ActiveWorkflow.Status
		}
		t.Fatalf("ListTasks missing %s", task.ProjectPath)
		return ""
	}
	if got := statusOf(); got != string(codingruntime.TaskInterrupted) {
		t.Fatalf("dead ledger status = %q, want interrupted", got)
	}

	owner := projectSessionOwnerID(task.ProjectPath)
	cleanup := app.beginForegroundAgentLoop(owner, "req-ledger-live", "chat")
	defer cleanup()
	if got := statusOf(); got != string(codingruntime.TaskRunning) {
		t.Fatalf("executing task status = %q, want running over the interrupted ledger", got)
	}
}

// A live run belongs to its own row. A sibling task that shares nothing with
// it keeps the outcome of its own last attempt.
func TestTaskListLiveRunMarksOnlyItsOwnRow(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	running := app.CreateRecentTask("Live row")
	quiet := app.CreateRecentTask("Quiet row")
	if running.ProjectPath == "" || quiet.ProjectPath == "" || running.ProjectPath == quiet.ProjectPath {
		t.Fatalf("task paths running=%q quiet=%q", running.ProjectPath, quiet.ProjectPath)
	}
	for _, task := range []ProjectSearchResult{running, quiet} {
		ownerID := projectSessionOwnerID(task.ProjectPath)
		if err := app.workflowV2.store.Save(&workflow.WorkflowState{
			ID:          workflow.GenerateID(ownerID),
			UserID:      ownerID,
			Type:        string(workflow.WorkflowCoding),
			ProjectPath: task.ProjectPath,
			Phases: []workflow.Phase{{
				ID:     workflow.PhaseCodingImplementation,
				Name:   "Implementation",
				Status: workflow.PhaseRunning,
			}},
			Status:    workflow.StatusActive,
			Suspended: true,
		}); err != nil {
			t.Fatalf("workflowV2 Save failed: %v", err)
		}
	}

	statusOf := func(path string) string {
		t.Helper()
		for _, row := range app.ListTasks(10) {
			if row.ProjectPath != path {
				continue
			}
			if row.ActiveWorkflow == nil {
				return ""
			}
			return row.ActiveWorkflow.Status
		}
		t.Fatalf("ListTasks has no row for %q", path)
		return ""
	}

	cleanup := app.beginForegroundAgentLoop(projectSessionOwnerID(running.ProjectPath), "req-own-row", "chat")
	defer cleanup()

	if got := statusOf(running.ProjectPath); got != string(codingruntime.TaskRunning) {
		t.Fatalf("executing row status = %q, want running", got)
	}
	if got := statusOf(quiet.ProjectPath); got != string(codingruntime.TaskInterrupted) {
		t.Fatalf("idle sibling status = %q, want its own interrupted snapshot", got)
	}
}

// A run that is waiting on the user's approval is not in progress. The row
// keeps the review request even while the session still owns a loop.
func TestTaskListLiveRunKeepsWaitingReviewRow(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	task := app.CreateRecentTask("Review waiting row")
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	ownerID := projectSessionOwnerID(task.ProjectPath)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: task.ProjectPath,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingRequirements,
			Name:   "Requirements",
			Status: workflow.PhaseWaitingConfirm,
		}},
		Status: workflow.StatusActive,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	cleanup := app.beginForegroundAgentLoop(ownerID, "req-review-row", "chat")
	defer cleanup()

	for _, row := range app.ListTasks(10) {
		if row.ProjectPath != task.ProjectPath {
			continue
		}
		if row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(workflow.StatusActive) || !row.ActiveWorkflow.PendingReview {
			t.Fatalf("review row = %#v, want the waiting-confirm snapshot kept", row.ActiveWorkflow)
		}
		return
	}
	t.Fatalf("ListTasks has no row for %q", task.ProjectPath)
}

// A follow-up turn in a task whose workflow already finished is still that
// task working. The visible row said 进行中 through its live signal while the
// durable row kept 已完成, so switching tabs flipped a working task to done.
func TestTaskListLiveRunReplacesCompletedRow(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	task := app.CreateRecentTask("Follow-up after completion")
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	ownerID := projectSessionOwnerID(task.ProjectPath)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: task.ProjectPath,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingImplementation,
			Name:   "Implementation",
			Status: workflow.PhaseCompleted,
		}},
		Status: workflow.StatusCompleted,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	rowFor := func() *ProjectSearchResult {
		t.Helper()
		for _, row := range app.ListTasks(10) {
			if row.ProjectPath == task.ProjectPath {
				found := row
				return &found
			}
		}
		t.Fatalf("ListTasks has no row for %q", task.ProjectPath)
		return nil
	}

	if row := rowFor(); row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(workflow.StatusCompleted) {
		t.Fatalf("idle row = %#v, want the completed snapshot", row.ActiveWorkflow)
	}

	cleanup := app.beginForegroundAgentLoop(ownerID, "req-follow-up", "chat")
	defer cleanup()

	row := rowFor()
	if row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(codingruntime.TaskRunning) {
		t.Fatalf("follow-up row = %#v, want running while the session executes", row.ActiveWorkflow)
	}
	// The evidence panel reads the same rule, so it cannot offer a continuation
	// for the run in progress.
	scene, err := app.GetProjectScene(task.ProjectPath)
	if err != nil {
		t.Fatalf("GetProjectScene error = %v", err)
	}
	if scene.ActiveWorkflow == nil || scene.ActiveWorkflow.Status != string(codingruntime.TaskRunning) {
		t.Fatalf("scene ActiveWorkflow = %#v, want running while the session executes", scene.ActiveWorkflow)
	}

	cleanup()
	if row := rowFor(); row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(workflow.StatusCompleted) {
		t.Fatalf("finished row = %#v, want the completed snapshot again", row.ActiveWorkflow)
	}
}

// A snapshot that already reports progress keeps its own phase: the row still
// says "进行中 · Implementation" instead of a bare status.
func TestTaskListLiveRunKeepsRunningPhaseDetail(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.workflowEngine = nil
	app.workflowV2 = buildWorkflowV2State(workflow.NewMemoryStore())

	task := app.CreateRecentTask("Running phase detail")
	if task.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}
	ownerID := projectSessionOwnerID(task.ProjectPath)
	if err := app.workflowV2.store.Save(&workflow.WorkflowState{
		ID:          workflow.GenerateID(ownerID),
		UserID:      ownerID,
		Type:        string(workflow.WorkflowCoding),
		ProjectPath: task.ProjectPath,
		Phases: []workflow.Phase{{
			ID:     workflow.PhaseCodingImplementation,
			Name:   "Implementation",
			Status: workflow.PhaseRunning,
		}},
		Status: workflow.StatusActive,
	}); err != nil {
		t.Fatalf("workflowV2 Save failed: %v", err)
	}

	cleanup := app.beginForegroundAgentLoop(ownerID, "req-phase-detail", "chat")
	defer cleanup()

	for _, row := range app.ListTasks(10) {
		if row.ProjectPath != task.ProjectPath {
			continue
		}
		if row.ActiveWorkflow == nil || row.ActiveWorkflow.Status != string(workflow.StatusActive) {
			t.Fatalf("active row = %#v, want the active snapshot kept", row.ActiveWorkflow)
		}
		if !strings.EqualFold(row.ActiveWorkflow.Phase, workflow.PhaseCodingImplementation) {
			t.Fatalf("active row phase = %q, want %q kept", row.ActiveWorkflow.Phase, workflow.PhaseCodingImplementation)
		}
		return
	}
	t.Fatalf("ListTasks has no row for %q", task.ProjectPath)
}

// A live run is the newer answer than the attempt that already ended, so it
// replaces a pause, an interrupt, and a finished, failed, or cancelled outcome
// alike. Two snapshots stand: an approval the user still owes, and one that
// already reports progress with its own phase detail.
func TestTaskListLiveRunReplacesEndedAttemptSnapshots(t *testing.T) {
	for _, state := range []*ProjectWorkflowState{
		nil,
		{Status: ""},
		{Status: "pending"},
		{Status: "paused"},
		{Status: "paused", Phase: "execute"},
		// A pause with no decision belongs to the attempt that already stopped.
		{Status: "paused", PendingReview: false},
		{Status: "interrupted"},
		// The recovery prompt belongs to the attempt the live run continued.
		{Status: "interrupted", PendingReview: true},
		{Status: "suspended"},
		{Status: "completed"},
		{Status: "completed", Phase: "quality_review"},
		// A review flag cannot resurrect an outcome: the attempt that set it
		// already ended.
		{Status: "completed", PendingReview: true},
		{Status: "failed"},
		{Status: "failed", PendingReview: true},
		{Status: "cancelled"},
		{Status: "queued"},
	} {
		if !liveRunReplacesSnapshot(state) {
			t.Fatalf("snapshot %#v must be replaced by a live run", state)
		}
	}
	for _, state := range []*ProjectWorkflowState{
		{Status: "waiting_review", PendingReview: true},
		{Status: "waiting_approval"},
		// Scope approval is a pause the user still owes. A newer live signal
		// must not paint that parked attempt as running.
		{Status: "paused", PendingReview: true},
		// A V1 workflow keeps "active" while it waits on a review gate.
		{Status: "active", PendingReview: true},
		// A review request is a current decision even when the status is vague.
		{Status: "pending", PendingReview: true},
		{Status: "running"},
		{Status: "running", Phase: "implement"},
		{Status: "active", Phase: "review"},
	} {
		if liveRunReplacesSnapshot(state) {
			t.Fatalf("snapshot %#v must not be replaced by a live run", state)
		}
	}
}

func TestProjectWorkflowSnapshotActiveIgnoresFinishedPhaseNames(t *testing.T) {
	if projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "completed", Phase: "execute"}) {
		t.Fatal("completed execution phase is not a live run")
	}
	if projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "failed", Phase: "processing"}) {
		t.Fatal("failed processing phase is not a live run")
	}
	if !projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "interrupted", Phase: "execute"}) {
		t.Fatal("interrupted execution phase should stay ahead of the ledger")
	}
	if !projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "paused", Phase: "execute"}) {
		t.Fatal("paused execution phase should stay ahead of the ledger")
	}
	if !projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "running", Phase: "implement"}) {
		t.Fatal("running snapshot should stay live")
	}
	if !projectWorkflowSnapshotActive(&ProjectWorkflowState{Status: "active", Phase: "review"}) {
		t.Fatal("active snapshot should stay live")
	}
	if projectWorkflowSnapshotActive(nil) {
		t.Fatal("nil snapshot is not live")
	}
}
