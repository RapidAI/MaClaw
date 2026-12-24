package guiapp

import (
	"testing"
	"time"
)

func TestBubaoQueueReorderAndEdit(t *testing.T) {
	app := &App{}
	app.bubaoQueueEntries = []*bubaoDispatchEntry{
		{ID: "bubao-queue-1", CreatedAt: time.Now(), Limit: 2, Job: bubaoDispatchJob{Name: "任务A", Prompt: "做A", WorkingDir: "C:/proj/alpha"}},
		{ID: "bubao-queue-2", CreatedAt: time.Now(), Limit: 2, Job: bubaoDispatchJob{Name: "任务B", Prompt: "做B", WorkingDir: "C:/proj/beta"}},
		{ID: "bubao-queue-3", CreatedAt: time.Now(), Limit: 2, Job: bubaoDispatchJob{Name: "任务C", Prompt: "做C", WorkingDir: "C:/proj/gamma"}},
	}

	// 置顶任务C
	list, err := app.BubaoQueueReorder("bubao-queue-3", 0)
	if err != nil {
		t.Fatalf("BubaoQueueReorder: %v", err)
	}
	if len(list) != 3 || list[0].ID != "bubao-queue-3" || list[0].Position != 1 {
		t.Fatalf("expected bubao-queue-3 at top, got %+v", list)
	}

	// 编辑任务B
	edited, err := app.BubaoQueueEdit("bubao-queue-2", "任务B-新", "改做B2")
	if err != nil {
		t.Fatalf("BubaoQueueEdit: %v", err)
	}
	if edited.Name != "任务B-新" || edited.Prompt != "改做B2" {
		t.Fatalf("unexpected edited item: %+v", edited)
	}
}

func TestBubaoCheckWorkingDirConflict(t *testing.T) {
	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: "C:/tasks/t1",
		Name:        "后端重构",
		Status:      mcpStatusRunning,
		Workspace:   "C:/work/myrepo",
	})
	app.bubaoQueueEntries = []*bubaoDispatchEntry{
		{ID: "bubao-queue-10", CreatedAt: time.Now(), Job: bubaoDispatchJob{Name: "前端联调", WorkingDir: "C:/work/myrepo"}},
	}

	conflict := app.BubaoCheckWorkingDirConflict("C:/work/myrepo")
	if !conflict.HasConflict || len(conflict.Running) != 1 || len(conflict.Queued) != 1 {
		t.Fatalf("expected conflict with 1 running and 1 queued, got %+v", conflict)
	}

	noConflict := app.BubaoCheckWorkingDirConflict("C:/work/other")
	if noConflict.HasConflict {
		t.Fatalf("unexpected conflict for other dir: %+v", noConflict)
	}
}

func TestBubaoQueuePromoteHooksRebind(t *testing.T) {
	var gotOld, gotNew string
	registerBubaoQueuePromoteHook(func(a *App, oldID, newPath string) {
		gotOld = oldID
		gotNew = newPath
	})

	app := &App{}
	app.fireBubaoQueuePromoteHooks("bubao-queue-42", "C:/tasks/real-42")
	if gotOld != "bubao-queue-42" || gotNew != normalizeProjectSessionPath("C:/tasks/real-42") {
		t.Fatalf("promote hook did not fire properly: old=%q new=%q", gotOld, gotNew)
	}
}
