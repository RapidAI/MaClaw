package guiapp

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

// The sidebar row sorts and labels every task by `last_activity`. That stamp
// used to be the project index's memory-write clock, so a task whose runs
// never land a memory entry — the long remote deployment kind — stayed parked
// at its creation-era time and sank below brand-new tasks while it was still
// the most active thing on the machine. The row time now follows the task's
// last run: in flight counts as now, finished counts at its completion time,
// and an older run never pulls the row back.

// A task created 22h ago whose turn is running right now reads as activity
// now, not 22h ago, and the row reports itself as running.
func TestTaskListRowTimeFollowsTheLiveRun(t *testing.T) {
	app := newProjectSearchTestApp(t)
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	const projectPath = "D:/work/deploy-deepseek"
	created := time.Now().Add(-22 * time.Hour)
	result := &ProjectSearchResult{
		ProjectPath:  projectPath,
		CreatedAt:    created.Format(time.RFC3339),
		LastActivity: created.Format(time.RFC3339),
	}
	live := map[string]struct{}{normalizeRecentTaskPathKey(projectPath): {}}
	source := taskListStatusSource{live: live, now: time.Now()}
	app.applyTaskListStatusSource(result, projectPath, source)

	if result.ActiveWorkflow == nil || result.ActiveWorkflow.Status != "running" {
		t.Fatalf("live row status = %#v, want running", result.ActiveWorkflow)
	}
	rowTime, err := time.Parse(time.RFC3339, result.LastActivity)
	if err != nil {
		t.Fatalf("row time %q is not RFC3339: %v", result.LastActivity, err)
	}
	if age := source.now.Sub(rowTime); age > time.Minute {
		t.Fatalf("live row time = %s, want the current pass (age %s)", result.LastActivity, age)
	}
	if !rowTime.After(created) {
		t.Fatalf("live row time %s did not move past the creation stamp %s", result.LastActivity, created)
	}
}

// A turn that finished five minutes ago counts at its completion time even
// when no memory entry ever advanced the index stamp.
func TestTaskListRowTimeFollowsTheLastFinishedRun(t *testing.T) {
	app := newProjectSearchTestApp(t)
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	const projectPath = "D:/work/deploy-deepseek"
	owner := projectSessionOwnerID(projectPath)
	done := time.Now().Add(-5 * time.Minute)
	setOwnerQuietPeriodForTest(owner, done)
	defer setOwnerQuietPeriodForTest(owner, time.Time{})

	created := time.Now().Add(-22 * time.Hour)
	result := &ProjectSearchResult{
		ProjectPath:  projectPath,
		CreatedAt:    created.Format(time.RFC3339),
		LastActivity: created.Format(time.RFC3339),
	}
	source := taskListStatusSource{runDone: taskListRunDoneTimes(), now: time.Now()}
	app.applyTaskListStatusSource(result, projectPath, source)

	rowTime, err := time.Parse(time.RFC3339, result.LastActivity)
	if err != nil {
		t.Fatalf("row time %q is not RFC3339: %v", result.LastActivity, err)
	}
	if delta := (rowTime.Unix() - done.Unix()); delta < -1 || delta > 1 {
		t.Fatalf("finished row time = %s, want the run completion %s", result.LastActivity, done)
	}
}

// An old run must not pull a row back: a newer index stamp (a memory entry
// written after that run) stays the row time.
func TestTaskListRowTimeKeepsANewerIndexStamp(t *testing.T) {
	app := newProjectSearchTestApp(t)
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	const projectPath = "D:/work/deploy-deepseek"
	owner := projectSessionOwnerID(projectPath)
	setOwnerQuietPeriodForTest(owner, time.Now().Add(-22*time.Hour))
	defer setOwnerQuietPeriodForTest(owner, time.Time{})

	recent := time.Now().Add(-time.Hour)
	result := &ProjectSearchResult{
		ProjectPath:  projectPath,
		LastActivity: recent.Format(time.RFC3339),
	}
	source := taskListStatusSource{runDone: taskListRunDoneTimes(), now: time.Now()}
	app.applyTaskListStatusSource(result, projectPath, source)

	if !strings.HasPrefix(result.LastActivity, recent.Format("2006-01-02T15:04")) {
		t.Fatalf("row time = %s, want the newer index stamp kept", result.LastActivity)
	}
}

// A dated run fact the status pass attached — here the workbench turn
// outcome — is also a last-run time for the row.
func TestTaskListRowTimeFollowsTheWorkbenchOutcome(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	app.aiConversationMemory = memory

	const projectPath = "D:/work/coding-task"
	const workDir = "D:/repo"
	owner := projectSessionOwnerID(projectPath)
	outcomeAt := time.Now().Add(-3 * time.Minute)
	handler := &IMMessageHandler{app: app}
	handler.stickyCodingWorkbenchMemory.Store(owner, stickyCodingWorkbenchMemory{
		Kind: "local", LastOutcome: "completed", LastOutcomeAtUnix: outcomeAt.Unix(),
	})
	app.imHandler = handler

	created := time.Now().Add(-22 * time.Hour)
	result := &ProjectSearchResult{
		ProjectPath:  projectPath,
		HasOutput:    true,
		Tags:         []string{"coding_dev", "working_dir:" + workDir},
		CreatedAt:    created.Format(time.RFC3339),
		LastActivity: created.Format(time.RFC3339),
	}
	source := taskListStatusSource{now: time.Now()}
	app.applyTaskListStatusSource(result, projectPath, source)

	if result.ActiveWorkflow == nil || result.ActiveWorkflow.Status != "completed" {
		t.Fatalf("outcome row status = %#v, want completed", result.ActiveWorkflow)
	}
	rowTime, err := time.Parse(time.RFC3339, result.LastActivity)
	if err != nil {
		t.Fatalf("row time %q is not RFC3339: %v", result.LastActivity, err)
	}
	if delta := (rowTime.Unix() - outcomeAt.Unix()); delta < -1 || delta > 1 {
		t.Fatalf("outcome row time = %s, want the outcome time %s", result.LastActivity, outcomeAt)
	}
}

// A small limit must not cut the most active task out of the list: the cap
// keeps the FRONT of the list, so the list has to be ordered by the run time
// the rows now carry, not the memory-write clock the index sorts by. Thirty
// one-hour-old chats used to fill a 15-row window and leave the running
// 22h-old deploy task out entirely.
func TestSearchTasksKeepsTheLiveTaskPastSmallLimits(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	resetForegroundAgentOwnersForTest()
	defer resetForegroundAgentOwnersForTest()

	now := time.Now()
	for i := 0; i < 30; i++ {
		at := now.Add(-time.Hour).Add(time.Duration(i) * time.Second)
		if err := app.memoryStore.Save(memory.Entry{
			Title:      fmt.Sprintf("Old chat %d", i),
			Content:    fmt.Sprintf("Task: old %d\nResult: settled", i),
			Category:   memory.CategoryTaskArtifact,
			SourceType: "task_sediment",
			Tags:       []string{taskManagementTag, taskUserCreatedTag, filepath.Join(app.GetDataDir(), "tasks", fmt.Sprintf("old-chat-%d", i))},
			CreatedAt:  at,
			UpdatedAt:  at,
		}); err != nil {
			t.Fatalf("Save old task %d: %v", i, err)
		}
	}
	livePath := filepath.Join(app.GetDataDir(), "tasks", "deploy-deepseek")
	liveAt := now.Add(-22 * time.Hour)
	if err := app.memoryStore.Save(memory.Entry{
		Title:      "部署DeepSeek 4.1 Flash",
		Content:    "Task: deploy\nResult: running",
		Category:   memory.CategoryTaskArtifact,
		SourceType: "task_sediment",
		Tags:       []string{taskManagementTag, taskUserCreatedTag, livePath},
		CreatedAt:  liveAt,
		UpdatedAt:  liveAt,
	}); err != nil {
		t.Fatalf("Save live task: %v", err)
	}
	owner := projectSessionOwnerID(livePath)
	stopLive := app.beginForegroundAgentLoop(owner, "req-live", "loop-live")
	defer func() {
		stopLive()
		setOwnerQuietPeriodForTest(owner, time.Time{})
	}()

	results := app.SearchTasks("", 15)
	if len(results) != 15 {
		t.Fatalf("SearchTasks returned %d rows, want the capped 15", len(results))
	}
	if !strings.HasSuffix(results[0].ProjectPath, "deploy-deepseek") {
		t.Fatalf("first row = %q, want the running task on top", results[0].ProjectPath)
	}
	rowTime, err := time.Parse(time.RFC3339, results[0].LastActivity)
	if err != nil {
		t.Fatalf("live row time %q is not RFC3339: %v", results[0].LastActivity, err)
	}
	if age := time.Since(rowTime); age > time.Minute {
		t.Fatalf("live row time = %s (age %s), want the current pass", results[0].LastActivity, age)
	}
}

// 重启恢复：应用退出把运行中的轮次记成未完成槽（durable）。重启后行时间
// 跟随槽的保存时刻，而不是索引上停住的旧 stamp —— 重启缺口由已有的
// durable 事实（未完成槽 / ledger / workbench outcome）覆盖，不需要为
// 「最后一次运行时间」另建持久化面。
func TestTaskListRowTimeFollowsTheRecoverySlot(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.ensureMemoryStore()
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	app.aiConversationMemory = memory

	const projectPath = "D:/work/deploy-deepseek"
	owner := projectSessionOwnerID(projectPath)
	memory.UpsertUnfinishedSlot(owner, &agent.UnfinishedTaskSlot{
		SlotID:   "slot-restart",
		UserID:   owner,
		Status:   agent.UnfinishedTaskSlotStatusInterrupted,
		Source:   agent.UnfinishedTaskSlotSourceAppExit,
		LastTask: "继续上次未完成的修改",
	})

	created := time.Now().Add(-22 * time.Hour)
	result := &ProjectSearchResult{
		ProjectPath:  projectPath,
		CreatedAt:    created.Format(time.RFC3339),
		LastActivity: created.Format(time.RFC3339),
	}
	source := taskListStatusSource{now: time.Now()}
	app.applyTaskListStatusSource(result, projectPath, source)

	if result.ActiveWorkflow == nil || result.ActiveWorkflow.Status != "interrupted" {
		t.Fatalf("recovery row status = %#v, want interrupted", result.ActiveWorkflow)
	}
	rowTime, err := time.Parse(time.RFC3339, result.LastActivity)
	if err != nil {
		t.Fatalf("row time %q is not RFC3339: %v", result.LastActivity, err)
	}
	if age := time.Since(rowTime); age > time.Minute {
		t.Fatalf("recovery row time = %s (age %s), want the slot save time", result.LastActivity, age)
	}
	if !rowTime.After(created) {
		t.Fatalf("recovery row time %s did not move past the creation stamp %s", result.LastActivity, created)
	}
}
