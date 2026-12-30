package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitTask(t *testing.T, tm *TaskManager, id string, timeout time.Duration) TaskSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	snap, err := tm.Wait(ctx, id)
	if err != nil {
		t.Fatalf("wait task %s: %v (last status=%q)", id, err, snap.Status)
	}
	return snap
}

func waitForCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestTaskSubmitRunsAndSucceedsInOrder(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	first, err := tm.Submit(TaskRequest{Prompt: "任务一", Folder: dir})
	if err != nil {
		t.Fatalf("submit first: %v", err)
	}
	if !strings.HasPrefix(first.TaskID, "gtask_") {
		t.Fatalf("taskId=%q", first.TaskID)
	}
	if first.Status != taskStatusQueued && first.Status != taskStatusRunning {
		t.Fatalf("initial status=%q", first.Status)
	}
	if first.Mode != "task" || first.Folder != filepath.Clean(dir) {
		t.Fatalf("mode=%q folder=%q", first.Mode, first.Folder)
	}
	if first.PromptPreview != "任务一" {
		t.Fatalf("promptPreview=%q", first.PromptPreview)
	}
	if first.CreatedAt == "" || first.QueuePosition == 0 && first.Status == taskStatusQueued {
		t.Fatalf("createdAt=%q queuePosition=%d", first.CreatedAt, first.QueuePosition)
	}
	second, err := tm.Submit(TaskRequest{Prompt: "任务二", Folder: dir})
	if err != nil {
		t.Fatalf("submit second: %v", err)
	}

	done1 := waitTask(t, tm, first.TaskID, 5*time.Second)
	done2 := waitTask(t, tm, second.TaskID, 5*time.Second)
	for _, snap := range []TaskSnapshot{done1, done2} {
		if snap.Status != taskStatusSucceeded {
			t.Fatalf("status=%q error=%q", snap.Status, snap.Error)
		}
		if snap.Result != "OK" {
			t.Fatalf("result=%q", snap.Result)
		}
		if snap.StartedAt == "" || snap.FinishedAt == "" {
			t.Fatalf("timestamps missing: %+v", snap)
		}
		if snap.Stage != taskStatusSucceeded || snap.QueuePosition != 0 {
			t.Fatalf("stage=%q queuePosition=%d", snap.Stage, snap.QueuePosition)
		}
	}
	if len(fake.composerTexts) != 2 || fake.composerTexts[0] != "任务一" || fake.composerTexts[1] != "任务二" {
		t.Fatalf("composerTexts=%v, want submission order", fake.composerTexts)
	}
	if fake.newChats != 2 {
		t.Fatalf("newChats=%d, want 2", fake.newChats)
	}
}

func TestTaskSubmitValidation(t *testing.T) {
	fake := newFakeDriver()
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	if _, err := tm.Submit(TaskRequest{Prompt: "   "}); err == nil {
		t.Fatal("empty prompt should fail")
	}
	if _, err := tm.Submit(TaskRequest{Prompt: "hi", Mode: "bogus"}); err == nil || !strings.Contains(err.Error(), "无效模式") {
		t.Fatalf("err=%v, want 无效模式", err)
	}
	if _, err := tm.Submit(TaskRequest{Prompt: "hi", Model: "bogus"}); err == nil || !strings.Contains(err.Error(), "未知模型") {
		t.Fatalf("err=%v, want 未知模型", err)
	}
	if _, err := tm.Submit(TaskRequest{Prompt: "hi", Mode: "task"}); err != nil {
		t.Fatalf("task submit without folder is valid at submit time: %v", err)
	}

	// chat mode drops the folder; model "keep" resolves to "keep current".
	fake2 := newFakeDriver()
	tm2 := newTaskManager(testConfig(), fake2, nil, 8, 8)
	defer tm2.Close()
	snap, err := tm2.Submit(TaskRequest{Prompt: "hi", Mode: "CHAT", Folder: "D:\\ignored", Model: "keep"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if snap.Mode != "chat" || snap.Folder != "" || snap.Model != "" {
		t.Fatalf("snapshot=%+v, want chat / no folder / keep-current model", snap)
	}
	done := waitTask(t, tm2, snap.TaskID, 5*time.Second)
	if done.Status != taskStatusSucceeded {
		t.Fatalf("status=%q error=%q", done.Status, done.Error)
	}
	if len(fake2.foldersChosen) != 0 {
		t.Fatalf("chat mode must not choose a folder: %v", fake2.foldersChosen)
	}
}

func TestTaskFailedCapturesError(t *testing.T) {
	fake := newFakeDriver()
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	snap, err := tm.Submit(TaskRequest{Prompt: "hi"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	done := waitTask(t, tm, snap.TaskID, 5*time.Second)
	if done.Status != taskStatusFailed || !strings.Contains(done.Error, "需要工作目录") {
		t.Fatalf("status=%q error=%q, want failed/需要工作目录", done.Status, done.Error)
	}
	if done.Result != "" {
		t.Fatalf("result=%q, want empty", done.Result)
	}
	list, err := tm.List(10, taskStatusFailed)
	if err != nil || len(list) != 1 || list[0].TaskID != snap.TaskID {
		t.Fatalf("list failed=%v err=%v", list, err)
	}
}

func TestTaskCancelQueuedAndRunning(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	first, err := tm.Submit(TaskRequest{Prompt: "长任务", Folder: dir})
	if err != nil {
		t.Fatalf("submit first: %v", err)
	}
	waitForCondition(t, 5*time.Second, "first task to start generating", func() bool {
		snap, ok := tm.Get(first.TaskID)
		return ok && snap.Status == taskStatusRunning && fake.hasCall("send")
	})
	second, err := tm.Submit(TaskRequest{Prompt: "排队任务", Folder: dir})
	if err != nil {
		t.Fatalf("submit second: %v", err)
	}
	queued, ok := tm.Get(second.TaskID)
	if !ok || queued.Status != taskStatusQueued || queued.QueuePosition != 1 {
		t.Fatalf("second snapshot=%+v ok=%v, want queued position 1", queued, ok)
	}

	cancelledQueued, err := tm.Cancel(second.TaskID)
	if err != nil {
		t.Fatalf("cancel queued: %v", err)
	}
	if cancelledQueued.Status != taskStatusCancelled || cancelledQueued.FinishedAt == "" || cancelledQueued.Error == "" {
		t.Fatalf("cancelled queued snapshot=%+v", cancelledQueued)
	}
	if got := waitTask(t, tm, second.TaskID, 5*time.Second); got.Status != taskStatusCancelled {
		t.Fatalf("queued task status=%q, want cancelled", got.Status)
	}

	running, err := tm.Cancel(first.TaskID)
	if err != nil {
		t.Fatalf("cancel running: %v", err)
	}
	if running.Status != taskStatusRunning && running.Status != taskStatusCancelled {
		t.Fatalf("cancel running snapshot status=%q", running.Status)
	}
	done := waitTask(t, tm, first.TaskID, 5*time.Second)
	if done.Status != taskStatusCancelled {
		t.Fatalf("first task status=%q, want cancelled", done.Status)
	}
	if fake.stopCalls < 1 {
		t.Fatalf("stopCalls=%d, want >=1", fake.stopCalls)
	}
	if len(fake.composerTexts) != 1 || fake.composerTexts[0] != "长任务" {
		t.Fatalf("cancelled queued task must never run: composerTexts=%v", fake.composerTexts)
	}
}

func TestTaskWaitTimeoutAndIdempotentCancel(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	snap, err := tm.Submit(TaskRequest{Prompt: "长任务", Folder: dir})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitForCondition(t, 5*time.Second, "task to start generating", func() bool {
		s, ok := tm.Get(snap.TaskID)
		return ok && s.Status == taskStatusRunning && fake.hasCall("send")
	})
	partial, timedOut, err := tm.WaitTimeout(context.Background(), snap.TaskID, 40*time.Millisecond)
	if err != nil {
		t.Fatalf("wait timeout err=%v", err)
	}
	if !timedOut || partial.Status != taskStatusRunning {
		t.Fatalf("timedOut=%v status=%q, want timed out while running", timedOut, partial.Status)
	}
	if _, err := tm.Cancel(snap.TaskID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	final := waitTask(t, tm, snap.TaskID, 5*time.Second)
	if final.Status != taskStatusCancelled {
		t.Fatalf("status=%q, want cancelled", final.Status)
	}
	// Cancelling a finished task returns its snapshot unchanged.
	again, err := tm.Cancel(snap.TaskID)
	if err != nil || again.Status != taskStatusCancelled {
		t.Fatalf("second cancel: status=%q err=%v", again.Status, err)
	}
	if _, err := tm.Cancel("missing"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("cancel missing err=%v, want ErrTaskNotFound", err)
	}
	if _, _, err := tm.WaitTimeout(context.Background(), "missing", 0); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("wait missing err=%v, want ErrTaskNotFound", err)
	}
}

func TestTaskQueueFullAndClose(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.alwaysBusy = true
	tm := newTaskManager(testConfig(), fake, nil, 2, 8)
	defer tm.Close()

	first, err := tm.Submit(TaskRequest{Prompt: "运行中", Folder: dir})
	if err != nil {
		t.Fatalf("submit running: %v", err)
	}
	waitForCondition(t, 5*time.Second, "first task to start generating", func() bool {
		s, ok := tm.Get(first.TaskID)
		return ok && s.Status == taskStatusRunning && fake.hasCall("send")
	})
	for i := 0; i < 2; i++ {
		if _, err := tm.Submit(TaskRequest{Prompt: "排队", Folder: dir}); err != nil {
			t.Fatalf("submit queued %d: %v", i, err)
		}
	}
	if _, err := tm.Submit(TaskRequest{Prompt: "溢出", Folder: dir}); !errors.Is(err, ErrTaskQueueFull) {
		t.Fatalf("err=%v, want ErrTaskQueueFull", err)
	}
	stats := tm.Stats()
	if stats.Running != 1 || stats.Queued != 2 || stats.QueueCap != 2 || stats.Retained != 3 {
		t.Fatalf("stats=%+v", stats)
	}
	tm.Close()
	if stats := tm.Stats(); stats.Running != 0 || stats.Queued != 0 || stats.Cancelled != 3 {
		t.Fatalf("stats after close=%+v", stats)
	}
	if _, err := tm.Submit(TaskRequest{Prompt: "closed", Folder: dir}); err == nil {
		t.Fatal("submit after close should fail")
	}
}

func TestTaskListOrderFilterLimitAndRetention(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tm := newTaskManager(testConfig(), fake, nil, 8, 2)
	defer tm.Close()

	var ids []string
	for i := 0; i < 3; i++ {
		snap, err := tm.Submit(TaskRequest{Prompt: "p" + string(rune('0'+i)), Folder: dir})
		if err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
		ids = append(ids, snap.TaskID)
		if done := waitTask(t, tm, snap.TaskID, 5*time.Second); done.Status != taskStatusSucceeded {
			t.Fatalf("task %d status=%q error=%q", i, done.Status, done.Error)
		}
	}
	if _, ok := tm.Get(ids[0]); ok {
		t.Fatalf("oldest finished task should have been pruned (retention=2)")
	}
	list, err := tm.List(10, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[0].TaskID != ids[2] || list[1].TaskID != ids[1] {
		t.Fatalf("list order=%v, want newest first [%s %s]", taskIDs(list), ids[2], ids[1])
	}
	limited, err := tm.List(1, "")
	if err != nil || len(limited) != 1 || limited[0].TaskID != ids[2] {
		t.Fatalf("limited=%v err=%v", taskIDs(limited), err)
	}
	if none, err := tm.List(10, taskStatusFailed); err != nil || len(none) != 0 {
		t.Fatalf("failed filter=%v err=%v", none, err)
	}
	if _, err := tm.List(10, "bogus"); err == nil {
		t.Fatal("unknown status filter should fail")
	}
	if stats := tm.Stats(); stats.Total != 2 || stats.Succeeded != 2 || stats.Retained != 2 {
		t.Fatalf("stats=%+v", stats)
	}
}

func TestDesktopNewChatSuccessAndBusyRefusal(t *testing.T) {
	fake := newFakeDriver()
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := tm.DesktopNewChat(ctx); err != nil {
		t.Fatalf("DesktopNewChat: %v", err)
	}
	if fake.newChatCount() != 1 || !fake.snapshot().NewChatPage {
		t.Fatalf("newChats=%d state=%+v", fake.newChatCount(), fake.snapshot())
	}

	// A generating window refuses without clicking new chat.
	fake.mu.Lock()
	fake.idleBusy = true
	fake.mu.Unlock()
	err := tm.DesktopNewChat(ctx)
	if err == nil || !strings.Contains(err.Error(), "忙于生成") {
		t.Fatalf("err=%v, want busy refusal", err)
	}
	if fake.newChatCount() != 1 {
		t.Fatalf("must not click new chat while busy: newChats=%d", fake.newChatCount())
	}
	fake.mu.Lock()
	fake.idleBusy = false
	fake.mu.Unlock()

	// An active local task refuses immediately rather than wiping its chat.
	dir := t.TempDir()
	fake.choosePicked = true
	fake.alwaysBusy = true
	snap, err := tm.Submit(TaskRequest{Prompt: "长任务", Folder: dir})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitForCondition(t, 5*time.Second, "task running", func() bool {
		s, ok := tm.Get(snap.TaskID)
		return ok && s.Status == taskStatusRunning && fake.hasCall("send")
	})
	before := fake.newChatCount()
	if err := tm.DesktopNewChat(ctx); err == nil || !strings.Contains(err.Error(), "任务正在执行") {
		t.Fatalf("err=%v, want active-task refusal", err)
	}
	if got := fake.newChatCount(); got != before {
		t.Fatalf("must not click new chat while a task runs: newChats=%d, want %d", got, before)
	}
}

func TestDesktopNewChatRestoreRefusalAndErrors(t *testing.T) {
	fake := newFakeDriver()
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// A minimized window is restored for the click and minimized again after.
	fake.mu.Lock()
	fake.st.Iconic = true
	fake.st.NewChatPage = false
	fake.mu.Unlock()
	if err := tm.DesktopNewChat(ctx); err != nil {
		t.Fatalf("DesktopNewChat from minimized: %v", err)
	}
	fake.mu.Lock()
	restores, minimizes, iconic := fake.restores, fake.minimizes, fake.st.Iconic
	fake.mu.Unlock()
	if restores != 1 || minimizes != 1 || !iconic {
		t.Fatalf("restores=%d minimizes=%d iconic=%v, want 1/1/true", restores, minimizes, iconic)
	}
	if got := fake.newChatCount(); got != 1 {
		t.Fatalf("newChats=%d, want 1", got)
	}

	// A missing window refuses before clicking.
	fake.mu.Lock()
	fake.st.Found = false
	fake.mu.Unlock()
	if err := tm.DesktopNewChat(ctx); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("err=%v, want missing-window refusal", err)
	}

	fake.mu.Lock()
	fake.st.Found = true
	fake.newChatErr = errors.New("click boom")
	fake.mu.Unlock()
	if err := tm.DesktopNewChat(ctx); err == nil || !strings.Contains(err.Error(), "新建 Gemini 对话失败：click boom") {
		t.Fatalf("err=%v, want wrapped new-chat error", err)
	}
	if got := fake.newChatCount(); got != 1 {
		t.Fatalf("failed click must not count as new chat: %d", got)
	}

	fake.mu.Lock()
	fake.newChatErr = nil
	fake.statusErr = errors.New("status boom")
	fake.mu.Unlock()
	if err := tm.DesktopNewChat(ctx); err == nil || !strings.Contains(err.Error(), "status boom") {
		t.Fatalf("err=%v, want status error surfaced", err)
	}
}

func TestLockWaitErrorMapping(t *testing.T) {
	tm := &TaskManager{cfg: Config{LockWait: 10 * time.Minute}}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tm.lockWaitError(cctx, context.Canceled); !errors.Is(err, errTurnCancelled) {
		t.Fatalf("cancelled ctx err=%v, want errTurnCancelled", err)
	}

	dctx, dcancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dcancel()
	err := tm.lockWaitError(dctx, context.DeadlineExceeded)
	if err == nil || !strings.Contains(err.Error(), "超时") || errors.Is(err, errTurnCancelled) || strings.Contains(err.Error(), "10m") {
		t.Fatalf("outer deadline err=%v, want timeout without LockWait duration", err)
	}

	err = tm.lockWaitError(context.Background(), context.DeadlineExceeded)
	if err == nil || !strings.Contains(err.Error(), "超时（10m0s）") {
		t.Fatalf("lock-wait deadline err=%v, want LockWait duration", err)
	}

	if err := tm.lockWaitError(context.Background(), context.Canceled); !errors.Is(err, errTurnCancelled) {
		t.Fatalf("lock canceled err=%v, want errTurnCancelled", err)
	}

	boom := errors.New("boom")
	err = tm.lockWaitError(context.Background(), boom)
	if err == nil || !strings.Contains(err.Error(), "等待其它进程") || !errors.Is(err, boom) {
		t.Fatalf("generic lock err=%v, want wrapped boom", err)
	}
}

func TestTaskPanicFailsTaskAndWorkerSurvives(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	fake.setPanicStatus(true)
	tm := newTaskManager(testConfig(), fake, nil, 8, 8)
	defer tm.Close()

	first, err := tm.Submit(TaskRequest{Prompt: "会 panic", Folder: dir})
	if err != nil {
		t.Fatalf("submit panicking task: %v", err)
	}
	done := waitTask(t, tm, first.TaskID, 5*time.Second)
	if done.Status != taskStatusFailed || !strings.Contains(done.Error, "内部错误") {
		t.Fatalf("panicking task snapshot=%+v, want failed with 内部错误", done)
	}

	// The worker must still be alive for later tasks.
	fake.setPanicStatus(false)
	second, err := tm.Submit(TaskRequest{Prompt: "恢复正常", Folder: dir})
	if err != nil {
		t.Fatalf("submit after panic: %v", err)
	}
	ok := waitTask(t, tm, second.TaskID, 5*time.Second)
	if ok.Status != taskStatusSucceeded || ok.Result != "OK" {
		t.Fatalf("task after panic snapshot=%+v, want succeeded OK", ok)
	}
}

func TestRunTurnEmitsProgressStagesAndAllowsNilEmit(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeDriver()
	fake.choosePicked = true
	tm := NewTaskManager(testConfig(), fake, nil)
	defer tm.Close()

	var stages []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := tm.runTurn(ctx, TurnInput{Cwd: dir, Mode: "task", Prompt: "hi"}, func(stage string) {
		stages = append(stages, stage)
	}, nil)
	if err != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v (nil emit must be allowed)", reply, err)
	}
	want := []string{"idle", "new_chat", "mode", "folder", "composer", "sent", "reply_ready", "emitted"}
	if len(stages) != len(want) {
		t.Fatalf("stages=%v, want %v", stages, want)
	}
	for i := range want {
		if stages[i] != want[i] {
			t.Fatalf("stages=%v, want %v", stages, want)
		}
	}
}

func taskIDs(list []TaskSnapshot) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.TaskID)
	}
	return out
}
