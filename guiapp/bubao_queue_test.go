package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

type bubaoQueueFakeCreate struct {
	mu     sync.Mutex
	paths  []string
	calls  []mcpCreateArgs
	failed bool
}

func (f *bubaoQueueFakeCreate) fn(a *App, args mcpCreateArgs) (mcpTaskView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := len(f.calls)
	path := ""
	if idx < len(f.paths) {
		path = f.paths[idx]
	} else if len(f.paths) > 0 {
		path = f.paths[len(f.paths)-1]
	}
	f.calls = append(f.calls, args)
	return mcpTaskView{
		ProjectPath:       path,
		Status:            mcpStatusRunning,
		Name:              args.Name,
		Mode:              args.Mode,
		Location:          mcpLocationLocal,
		ProviderEffective: "MaClaw官方",
		ModelEffective:    "test-model",
	}, nil
}

func (f *bubaoQueueFakeCreate) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newBubaoQueueTestApp(t *testing.T, cap int, restore bool) *App {
	t.Helper()
	resetBubaoWatch(t)
	prevCap, prevRestore := bubaoMaxConcurrentTasksFn, bubaoQueueRestoreOnRestartFn
	prevCatalog, prevPairing := bubaoProviderCatalogFunc, bubaoTaskModelPairingFunc
	prevCreate := bubaoCreateTaskFn
	t.Cleanup(func() {
		bubaoMaxConcurrentTasksFn, bubaoQueueRestoreOnRestartFn = prevCap, prevRestore
		bubaoProviderCatalogFunc, bubaoTaskModelPairingFunc = prevCatalog, prevPairing
		bubaoCreateTaskFn = prevCreate
	})
	bubaoProviderCatalogFunc = func(a *App) ([]corelib.MaclawLLMProvider, string) {
		return bubaoModelTaskCatalog(), "MaClaw官方"
	}
	bubaoTaskModelPairingFunc = func(a *App) corelib.BubaoModelPairingConfig {
		return corelib.BubaoModelPairingConfig{}
	}
	bubaoMaxConcurrentTasksFn = func(a *App) int { return cap }
	bubaoQueueRestoreOnRestartFn = func(a *App) bool { return restore }
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	prevBaseDir := corelib.MaclawBaseDir()
	t.Cleanup(func() {
		corelib.SetMaclawBaseDir(prevBaseDir)
	})
	app := &App{testHomeDir: tempHome, disableBackgroundEmbeddingForTest: true}
	t.Cleanup(func() {
		taskAsyncFlushWG.Wait()
		skillHubRefreshWG.Wait()
		app.stopMemoryPipelineSchedule("test-cleanup")
		if app.memoryStore != nil {
			app.memoryStore.Stop()
		}
	})
	return app
}

func installBubaoQueueFakeCreate(t *testing.T, paths ...string) *bubaoQueueFakeCreate {
	t.Helper()
	fake := &bubaoQueueFakeCreate{paths: paths}
	bubaoCreateTaskFn = fake.fn
	return fake
}

func TestBubaoMaxConcurrentTasksConfigNormalizesPersistsAndClamps(t *testing.T) {
	cases := map[int]int{
		0:                                  corelib.DefaultBubaoMaxConcurrentTasks,
		-5:                                 corelib.DefaultBubaoMaxConcurrentTasks,
		1:                                  corelib.MinBubaoMaxConcurrentTasks,
		4:                                  4,
		corelib.MaxBubaoMaxConcurrentTasks: corelib.MaxBubaoMaxConcurrentTasks,
		99:                                 corelib.MaxBubaoMaxConcurrentTasks,
	}
	for in, want := range cases {
		if got := corelib.NormalizeBubaoMaxConcurrentTasks(in); got != want {
			t.Fatalf("NormalizeBubaoMaxConcurrentTasks(%d) = %d, want %d", in, got, want)
		}
	}

	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if got := app.GetBubaoMaxConcurrentTasks(); got != corelib.DefaultBubaoMaxConcurrentTasks {
		t.Fatalf("default cap = %d, want %d", got, corelib.DefaultBubaoMaxConcurrentTasks)
	}
	if err := app.SetBubaoMaxConcurrentTasks(99); err != nil {
		t.Fatalf("SetBubaoMaxConcurrentTasks(99): %v", err)
	}
	if got := app.GetBubaoMaxConcurrentTasks(); got != corelib.MaxBubaoMaxConcurrentTasks {
		t.Fatalf("clamped cap = %d, want %d", got, corelib.MaxBubaoMaxConcurrentTasks)
	}
	reloaded, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if reloaded.BubaoMaxConcurrentTasks != corelib.MaxBubaoMaxConcurrentTasks {
		t.Fatalf("persisted cap = %d, want %d", reloaded.BubaoMaxConcurrentTasks, corelib.MaxBubaoMaxConcurrentTasks)
	}
	if err := app.SetBubaoMaxConcurrentTasks(0); err != nil {
		t.Fatalf("SetBubaoMaxConcurrentTasks(0): %v", err)
	}
	if got := app.GetBubaoMaxConcurrentTasks(); got != corelib.DefaultBubaoMaxConcurrentTasks {
		t.Fatalf("unset cap = %d, want default %d", got, corelib.DefaultBubaoMaxConcurrentTasks)
	}

	if cfg, err := app.LoadConfig(); err != nil {
		t.Fatal(err)
	} else if corelib.BubaoQueueRestoreOnRestartValue(cfg) {
		t.Fatal("queue restore must be off by default")
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_queue_restore_on_restart": true}); err != nil {
		t.Fatalf("patch restore: %v", err)
	}
	restoredCfg, err := (&App{testHomeDir: tmpHome}).LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !corelib.BubaoQueueRestoreOnRestartValue(restoredCfg) {
		t.Fatal("queue restore flag did not persist")
	}
}

func TestBubaoDispatchQueueQueuesOverCapAndReportsAcrossViews(t *testing.T) {
	app := newBubaoQueueTestApp(t, 1, false)
	home := app.testHomeDir
	pathA := filepath.Join(home, "task-a")
	pathB := filepath.Join(home, "task-b")
	pathC := filepath.Join(home, "task-c")
	fake := installBubaoQueueFakeCreate(t, pathA, pathB, pathC)

	gotA, err := app.BubaoCreateTask("任务A", "做 A", "chat", "", "")
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	if gotA["status"] != mcpStatusRunning || gotA["project_path"] != pathA {
		t.Fatalf("A result = %#v", gotA)
	}
	gotB, err := app.BubaoCreateTask("任务B", "做 B", "chat", "", "")
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	if gotB["status"] != mcpStatusQueued {
		t.Fatalf("B status = %v, want queued", gotB["status"])
	}
	queueB, _ := gotB["project_path"].(string)
	if !bubaoQueuePathIsQueued(queueB) {
		t.Fatalf("B synthetic path = %q", queueB)
	}
	if gotB["queue_position"] != 1 || gotB["queue_limit"] != 1 {
		t.Fatalf("B queue position/limit = %v/%v", gotB["queue_position"], gotB["queue_limit"])
	}
	if notice, _ := gotB["queue_notice"].(string); !strings.Contains(notice, "重启后未开始的排队任务不保留") {
		t.Fatalf("B queue notice = %q", notice)
	}
	gotC, err := app.BubaoCreateTask("任务C", "做 C", "chat", "", "")
	if err != nil {
		t.Fatalf("create C: %v", err)
	}
	queueC, _ := gotC["project_path"].(string)
	if gotC["status"] != mcpStatusQueued || gotC["queue_position"] != 2 {
		t.Fatalf("C result = %#v", gotC)
	}
	if fake.count() != 1 {
		t.Fatalf("create calls = %d, queued tasks must not be created", fake.count())
	}
	if bubaoWatchEntryFor(queueB) != nil || bubaoWatchEntryFor(queueC) != nil {
		t.Fatal("queued tasks must not occupy watcher slots")
	}
	if bubaoWatchEntryFor(pathA) == nil {
		t.Fatal("running task A must be watched")
	}

	ctx := context.Background()
	viewB, err := app.mcpGetTask(ctx, queueB, "")
	if err != nil {
		t.Fatalf("mcpGetTask(queued B): %v", err)
	}
	if viewB.Status != mcpStatusQueued || viewB.QueuePosition != 1 || viewB.QueueLimit != 1 {
		t.Fatalf("queued B view = %#v", viewB)
	}
	if bubaoPendingViewKind(viewB) != "" {
		t.Fatal("queued task must not appear in the pending bar")
	}
	statusB, err := app.BubaoTaskStatus(queueB)
	if err != nil {
		t.Fatalf("BubaoTaskStatus(queued B): %v", err)
	}
	if statusB.Status != "queued" || statusB.QueuePosition != 1 || statusB.QueueLimit != 1 {
		t.Fatalf("queued B status = %#v", statusB)
	}
	progressC, err := app.BubaoTaskProgress(BubaoTaskProgressRequest{ProjectPath: queueC})
	if err != nil {
		t.Fatalf("BubaoTaskProgress(queued C): %v", err)
	}
	if progressC.Status != "queued" || progressC.Current.Kind != "queued" || !strings.Contains(progressC.Current.Text, "前面还有 1 件") {
		t.Fatalf("queued C progress = %#v", progressC)
	}
	if bubaoWatchReason(viewB) != "" {
		t.Fatal("watcher must not report a queued task")
	}

	// 取消排队：直接移除，不留下任何产物或 watcher 条目。
	stopped, err := app.BubaoStopTask(queueB)
	if err != nil {
		t.Fatalf("stop queued B: %v", err)
	}
	if stopped["status"] != mcpStatusCancelled {
		t.Fatalf("stopped status = %v, want cancelled", stopped["status"])
	}
	if len(app.bubaoQueueSnapshot()) != 1 {
		t.Fatalf("queue after cancel = %#v", app.bubaoQueueSnapshot())
	}
	if _, err := app.mcpGetTask(ctx, queueB, ""); err == nil {
		t.Fatal("cancelled queued task should no longer resolve")
	}
	if fake.count() != 1 {
		t.Fatalf("cancelling a queued task must not create anything, calls = %d", fake.count())
	}
	if _, err := os.Stat(queueB); !os.IsNotExist(err) {
		t.Fatalf("queued cancel left a path behind: %v", err)
	}
	if err := app.DeleteTask(queueC); err != nil {
		t.Fatalf("DeleteTask(queued C): %v", err)
	}
	if len(app.bubaoQueueSnapshot()) != 0 {
		t.Fatalf("queue after delete = %#v", app.bubaoQueueSnapshot())
	}
	if err := app.DeleteTask("bubao-queue-does-not-exist"); err != nil {
		t.Fatalf("DeleteTask(unknown queued): %v", err)
	}
}

func TestBubaoDispatchQueuePromotesInFIFOAndReleasesSlots(t *testing.T) {
	app := newBubaoQueueTestApp(t, 1, false)
	home := app.testHomeDir
	pathA := filepath.Join(home, "task-a")
	pathB := filepath.Join(home, "task-b")
	pathC := filepath.Join(home, "task-c")
	fake := installBubaoQueueFakeCreate(t, pathA, pathB, pathC)

	if _, err := app.BubaoCreateTask("任务A", "做 A", "chat", "", ""); err != nil {
		t.Fatal(err)
	}
	gotB, err := app.BubaoCreateTask("任务B", "做 B", "chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	queueB, _ := gotB["project_path"].(string)
	if _, err := app.BubaoCreateTask("任务C", "做 C", "chat", "", ""); err != nil {
		t.Fatal(err)
	}

	// A 结束：B 按 FIFO 自动开始，C 仍在排队。
	app.bubaoDispatchRelease(pathA)
	if fake.count() != 2 {
		t.Fatalf("create calls after releasing A = %d, want 2", fake.count())
	}
	snapshot := app.bubaoQueueSnapshot()
	if len(snapshot) != 1 || snapshot[0].Position != 1 {
		t.Fatalf("queue after promoting B = %#v", snapshot)
	}
	if _, err := app.mcpGetTask(context.Background(), queueB, ""); err == nil {
		t.Fatal("promoted task's synthetic record should be gone")
	}
	app.bubaoQueueMu.Lock()
	activeB := app.bubaoQueueActive[pathB]
	app.bubaoQueueMu.Unlock()
	if !activeB {
		t.Fatalf("promoted B should hold a slot, active = %#v", app.bubaoQueueActive)
	}

	// B 结束：C 开始，队列清空。
	app.bubaoDispatchRelease(pathB)
	if fake.count() != 3 {
		t.Fatalf("create calls after releasing B = %d, want 3", fake.count())
	}
	if len(app.bubaoQueueSnapshot()) != 0 {
		t.Fatalf("queue after promoting C = %#v", app.bubaoQueueSnapshot())
	}
	app.bubaoQueueMu.Lock()
	activeC := app.bubaoQueueActive[pathC]
	app.bubaoQueueMu.Unlock()
	if !activeC {
		t.Fatal("promoted C should hold a slot")
	}
}

func TestBubaoDispatchQueueStaysQueuedWhenWatcherRosterIsFull(t *testing.T) {
	app := newBubaoQueueTestApp(t, 1, false)
	home := app.testHomeDir
	pathA := filepath.Join(home, "task-a")
	fake := installBubaoQueueFakeCreate(t, pathA)

	// 填满 64 个观察槽位（P2-1 要求排队项不挤占观察名单）。
	dummy := make([]string, 0, bubaoWatchMaxTasks)
	for i := 0; i < bubaoWatchMaxTasks; i++ {
		p := filepath.Join(home, "dummy", "task-"+string(rune('a'+i%26))+"-"+time.Now().Format("150405.000000")+"-"+itoaTest(i))
		bubaoWatchTask(p, "dummy")
		dummy = append(dummy, p)
	}
	got, err := app.BubaoCreateTask("任务A", "做 A", "chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got["status"] != mcpStatusQueued {
		t.Fatalf("status with full watcher roster = %v, want queued", got["status"])
	}
	if fake.count() != 0 {
		t.Fatalf("no task should be created while the roster is full, calls = %d", fake.count())
	}
	// 腾出一个观察名额，队列里的任务下一轮就能开始。
	bubaoWatchForget(dummy[0])
	app.bubaoQueuePump()
	if fake.count() != 1 {
		t.Fatalf("create calls after roster freed = %d, want 1", fake.count())
	}
	if len(app.bubaoQueueSnapshot()) != 0 {
		t.Fatalf("queue should be empty after promotion, got %#v", app.bubaoQueueSnapshot())
	}
}

func itoaTest(v int) string {
	if v == 0 {
		return "0"
	}
	digits := make([]byte, 0, 6)
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}

func TestBubaoDispatchQueueRestartPolicyCancelAndRestore(t *testing.T) {
	ctx := context.Background()

	// 策略一：重启即取消未开始项，并清理队列文件（UI 写明不保留）。
	sharedCancel := t.TempDir()
	app1 := newBubaoQueueTestApp(t, 1, false)
	app1.testHomeDir = sharedCancel
	fake := installBubaoQueueFakeCreate(t,
		filepath.Join(sharedCancel, "task-a"),
		filepath.Join(sharedCancel, "task-b"),
	)
	if _, err := app1.BubaoCreateTask("任务A", "做 A", "chat", "", ""); err != nil {
		t.Fatal(err)
	}
	gotB, err := app1.BubaoCreateTask("任务B", "做 B", "chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	queueB, _ := gotB["project_path"].(string)
	queueFile := app1.bubaoQueueFilePath()
	if _, err := os.Stat(queueFile); err != nil {
		t.Fatalf("queue file missing before restart: %v", err)
	}
	app2 := &App{testHomeDir: sharedCancel}
	app2.bubaoQueueRestorePending()
	if len(app2.bubaoQueueSnapshot()) != 0 {
		t.Fatalf("cancel policy restored entries: %#v", app2.bubaoQueueSnapshot())
	}
	if _, err := os.Stat(queueFile); !os.IsNotExist(err) {
		t.Fatalf("cancel policy left the queue file behind: %v", err)
	}
	if fake.count() != 1 {
		t.Fatalf("cancel policy created a queued task, calls = %d", fake.count())
	}
	if _, err := app2.mcpGetTask(ctx, queueB, ""); err == nil {
		t.Fatal("cancel policy should not keep queued B resolvable")
	}

	// 策略二：显式开启恢复时，未开始项从队列文件恢复并继续 FIFO。
	sharedRestore := t.TempDir()
	app3 := newBubaoQueueTestApp(t, 1, true)
	app3.testHomeDir = sharedRestore
	fake2 := installBubaoQueueFakeCreate(t,
		filepath.Join(sharedRestore, "task-a"),
		filepath.Join(sharedRestore, "task-b"),
	)
	if _, err := app3.BubaoCreateTask("任务A", "做 A", "chat", "", ""); err != nil {
		t.Fatal(err)
	}
	gotRestored, err := app3.BubaoCreateTask("任务B", "做 B", "chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	restoredID, _ := gotRestored["project_path"].(string)
	app4 := &App{testHomeDir: sharedRestore}
	app4.bubaoQueueRestorePending()
	snapshot := app4.bubaoQueueSnapshot()
	if len(snapshot) != 1 || snapshot[0].ID != restoredID || snapshot[0].Position != 1 {
		t.Fatalf("restore policy snapshot = %#v, want id %q", snapshot, restoredID)
	}
	view, err := app4.mcpGetTask(ctx, restoredID, "")
	if err != nil || view.Status != mcpStatusQueued {
		t.Fatalf("restored queued view = %#v err=%v", view, err)
	}
	app4.bubaoQueuePump()
	if fake2.count() != 2 {
		t.Fatalf("restore pump calls = %d, want 2", fake2.count())
	}
	if len(app4.bubaoQueueSnapshot()) != 0 {
		t.Fatalf("restored queue should be promoted, got %#v", app4.bubaoQueueSnapshot())
	}
	if _, err := app4.mcpGetTask(ctx, restoredID, ""); err == nil {
		t.Fatal("restored synthetic record should be removed after promotion")
	}
}
