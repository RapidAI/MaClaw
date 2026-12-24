package guiapp

import (
	"testing"
	"time"
)

func TestBubaoControlsMatrixByLocationAndStatus(t *testing.T) {
	bubaoResetPauseStoreForTest()
	defer bubaoResetPauseStoreForTest()

	localRunning := bubaoControlsForView(nil, mcpTaskView{
		ProjectPath: "C:/tasks/local-1",
		Location:    "local",
		Status:      mcpStatusRunning,
	})
	if !localRunning.Pause || !localRunning.Stop || !localRunning.SteerAppend || !localRunning.SteerRedirect || !localRunning.Preempt {
		t.Fatalf("local running controls mismatch: %+v", localRunning)
	}
	if localRunning.Resume || localRunning.QueueReorder {
		t.Fatalf("local running should not allow resume/queue_reorder: %+v", localRunning)
	}

	mbotRunning := bubaoControlsForView(nil, mcpTaskView{
		ProjectPath: "mbot/bot-1/run-9",
		Status:      mcpStatusRunning,
	})
	if !mbotRunning.Pause || !mbotRunning.Stop || !mbotRunning.SteerAppend || !mbotRunning.SteerNext {
		t.Fatalf("mbot running controls mismatch: %+v", mbotRunning)
	}
	if mbotRunning.Preempt {
		t.Fatalf("mbot running should not advertise preempt: %+v", mbotRunning)
	}

	queued := bubaoControlsForView(nil, mcpTaskView{
		ProjectPath: "bubao-queue-1",
		Status:      mcpStatusQueued,
	})
	if !queued.Stop || !queued.QueueReorder || !queued.QueueEdit {
		t.Fatalf("queued controls mismatch: %+v", queued)
	}
	if queued.Pause || queued.SteerAppend {
		t.Fatalf("queued should not advertise pause/steer: %+v", queued)
	}
}

func TestBubaoLocalPauseStepBoundaryHoldAndResume(t *testing.T) {
	bubaoResetPauseStoreForTest()
	defer bubaoResetPauseStoreForTest()

	path := "C:/tasks/pause-boundary"
	app, handler := newBubaoSteerApp(t, path, "run-pause-1")
	userID := desktopAIAssistantUserIDForProjectPath(path)

	st, err := app.BubaoPauseTask(path, "先停一下看看", 60)
	if err != nil {
		t.Fatalf("BubaoPauseTask: %v", err)
	}
	if !st.Paused || st.Held {
		t.Fatalf("expected paused=true held=false before boundary, got %+v", st)
	}

	loopCtx := &LoopContext{
		ID:      "loop-pause-test",
		CancelC: make(chan struct{}),
	}
	done := make(chan bool, 1)
	go func() {
		done <- handler.waitIfBubaoPaused(loopCtx, userID)
	}()

	// 等待到达步骤边界 (held=true)。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := app.BubaoTaskPauseState(path)
		if cur.Held {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cur := app.BubaoTaskPauseState(path)
	if !cur.Held {
		t.Fatalf("expected held=true at step boundary, got %+v", cur)
	}

	// 恢复后应继续同一轮，不取消。
	resumed, err := app.BubaoResumeTask(path)
	if err != nil {
		t.Fatalf("BubaoResumeTask: %v", err)
	}
	if resumed.Paused || resumed.Outcome != "resumed" {
		t.Fatalf("unexpected resumed state: %+v", resumed)
	}
	if cancelled := <-done; cancelled {
		t.Fatal("waitIfBubaoPaused returned cancelled=true on resume")
	}
}

func TestBubaoPauseAllTasksPausesAllRunningLocalTasks(t *testing.T) {
	bubaoResetPauseStoreForTest()
	defer bubaoResetPauseStoreForTest()

	app := &App{}
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "C:/tasks/a", Name: "任务A", Status: mcpStatusRunning, RunID: "r1"})
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "C:/tasks/b", Name: "任务B", Status: mcpStatusRunning, RunID: "r2"})
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: "C:/tasks/c", Name: "任务C", Status: mcpStatusCompleted, RunID: "r3"})

	res, err := app.BubaoPauseAllTasks("紧急暂停")
	if err != nil {
		t.Fatalf("BubaoPauseAllTasks: %v", err)
	}
	if res.Total != 2 || res.Paused != 2 || res.Failed != 0 {
		t.Fatalf("unexpected pause-all result: %+v", res)
	}
}

func TestBubaoSteerTaskWithModeTicketsAndReceipt(t *testing.T) {
	bubaoResetSteerTicketsForTest()
	defer bubaoResetSteerTicketsForTest()

	path := "C:/tasks/steer-v2"
	app, handler := newBubaoSteerApp(t, path, "run-v2")
	userID := desktopAIAssistantUserIDForProjectPath(path)

	r1, err := app.BubaoSteerTaskWithMode(path, "加上导出 PDF", BubaoSteerKindAppend)
	if err != nil || !r1.Accepted || r1.SteerID == "" {
		t.Fatalf("append steer failed: res=%+v err=%v", r1, err)
	}
	r2, err := app.BubaoSteerTaskWithMode(path, "改用暗色主题", BubaoSteerKindRedirect)
	if err != nil || !r2.Accepted || r2.Kind != BubaoSteerKindRedirect {
		t.Fatalf("redirect steer failed: res=%+v err=%v", r2, err)
	}

	// 模拟迭代边界消费：两条票据同时原子落账为第 3 步已消费。
	_, injected, _ := handler.appendPendingSteerInjections(userID, []interface{}{}, 3)
	if injected == "" {
		t.Fatal("expected injected text at iteration 3")
	}

	tickets := app.BubaoSteerTickets(path)
	if len(tickets) != 2 {
		t.Fatalf("expected 2 steer tickets, got %d: %+v", len(tickets), tickets)
	}
	for _, tk := range tickets {
		if tk.Status != BubaoSteerStatusConsumed || tk.Iteration != 3 {
			t.Fatalf("ticket not marked consumed at iteration 3: %+v", tk)
		}
	}
}

func TestBubaoSteerTaskWithModeNextRoundAndMbot(t *testing.T) {
	bubaoResetSteerTicketsForTest()
	defer bubaoResetSteerTicketsForTest()

	// Next-round 模式
	path := "C:/tasks/steer-next"
	app, _ := newBubaoSteerApp(t, path, "run-next")
	res, err := app.BubaoSteerTaskWithMode(path, "下一轮做总结", BubaoSteerKindNextRound)
	if err != nil || !res.Accepted || res.Status != BubaoSteerStatusQueued {
		t.Fatalf("next_round steer failed: res=%+v err=%v", res, err)
	}

	var sentCmd string
	origSend := bubaoSendCommandFn
	bubaoSendCommandFn = func(a *App, p, cmd string) (mcpTaskView, error) {
		sentCmd = cmd
		return mcpTaskView{ProjectPath: p, Status: mcpStatusRunning}, nil
	}
	defer func() { bubaoSendCommandFn = origSend }()

	cmd, ok := app.bubaoDrainNextRoundSteer(path)
	if !ok || cmd != "下一轮做总结" || sentCmd != "下一轮做总结" {
		t.Fatalf("drain next round failed: ok=%v cmd=%q sent=%q", ok, cmd, sentCmd)
	}

	// MBot 路由
	var notifiedBot, notifiedText string
	origMbot := bubaoMbotNotifyFn
	bubaoMbotNotifyFn = func(a *App, botID, text string) error {
		notifiedBot = botID
		notifiedText = text
		return nil
	}
	defer func() { bubaoMbotNotifyFn = origMbot }()

	mres, err := app.BubaoSteerTaskWithMode("mbot/bot-alpha/run-7", "顺便截图", BubaoSteerKindAppend)
	if err != nil || !mres.Accepted || mres.Status != BubaoSteerStatusSentMbot {
		t.Fatalf("mbot steer failed: res=%+v err=%v", mres, err)
	}
	if notifiedBot != "bot-alpha" || notifiedText != "顺便截图" {
		t.Fatalf("mbot notify mismatch: bot=%q text=%q", notifiedBot, notifiedText)
	}
}

func TestBubaoNextRoundTicketNotConsumedByLiveSteer(t *testing.T) {
	bubaoResetSteerTicketsForTest()
	defer bubaoResetSteerTicketsForTest()

	path := "C:/tasks/steer-mixed"
	app, handler := newBubaoSteerApp(t, path, "run-mix")
	userID := desktopAIAssistantUserIDForProjectPath(path)

	if _, err := app.BubaoSteerTaskWithMode(path, "等这轮完再做A", BubaoSteerKindNextRound); err != nil {
		t.Fatal(err)
	}
	if _, err := app.BubaoSteerTaskWithMode(path, "立刻补充B", BubaoSteerKindAppend); err != nil {
		t.Fatal(err)
	}

	// 本轮迭代消费时，只有 append 变成 consumed，next_round 必须保持 queued。
	handler.appendPendingSteerInjections(userID, []interface{}{}, 2)
	tickets := app.BubaoSteerTickets(path)
	if len(tickets) != 2 {
		t.Fatalf("expected 2 tickets, got %d", len(tickets))
	}
	for _, tk := range tickets {
		if tk.Kind == BubaoSteerKindNextRound && tk.Status != BubaoSteerStatusQueued {
			t.Fatalf("next_round ticket was falsely settled: %+v", tk)
		}
		if tk.Kind == BubaoSteerKindAppend && (tk.Status != BubaoSteerStatusConsumed || tk.Iteration != 2) {
			t.Fatalf("append ticket not marked consumed at iteration 2: %+v", tk)
		}
	}
}

func TestBubaoForwardFailureDoesNotConsumeGuardQuota(t *testing.T) {
	bubaoResetForwardGuardForTest()
	defer bubaoResetForwardGuardForTest()

	app := &App{}
	// 目标任务不存在且没有可用 sendCommandFn，先让它失败。
	origSend := bubaoSendCommandFn
	bubaoSendCommandFn = func(a *App, p, cmd string) (mcpTaskView, error) {
		return mcpTaskView{}, errBubaoSteerNotRunning
	}
	defer func() { bubaoSendCommandFn = origSend }()

	if _, err := app.BubaoForwardTaskResult(BubaoForwardRequest{
		SourceTaskPath: "C:/tasks/src",
		TargetTaskPath: "C:/tasks/missing",
		Summary:        "关键结论",
		Confirm:        true,
	}); err == nil {
		t.Fatal("expected failure when target task is missing")
	}

	// 目标任务上线后，相同内容应允许重试，不被误判为 10 分钟重复。
	target := "C:/tasks/target-live"
	app.mcpStoreRun(&mcpRunRecord{ProjectPath: target, Name: "目标", Status: mcpStatusRunning, RunID: "r1"})
	app.imHandler = &IMMessageHandler{}
	bubaoSendCommandFn = origSend
	if res, err := app.BubaoForwardTaskResult(BubaoForwardRequest{
		SourceTaskPath: "C:/tasks/src",
		TargetTaskPath: target,
		Summary:        "关键结论",
		Confirm:        true,
	}); err != nil || !res.OK {
		t.Fatalf("retry after failure should succeed, got res=%+v err=%v", res, err)
	}
}

func TestBubaoDispatchObserveSkipsNextRoundOnFailure(t *testing.T) {
	bubaoResetSteerTicketsForTest()
	defer bubaoResetSteerTicketsForTest()

	path := normalizeProjectSessionPath("C:/tasks/fail-no-next")
	app, _ := newBubaoSteerApp(t, path, "run-fail-1")
	app.bubaoQueueActive = map[string]bool{path: true}

	if _, err := app.BubaoSteerTaskWithMode(path, "结束后再做B", BubaoSteerKindNextRound); err != nil {
		t.Fatal(err)
	}

	called := false
	origSend := bubaoSendCommandFn
	bubaoSendCommandFn = func(a *App, p, cmd string) (mcpTaskView, error) {
		called = true
		return mcpTaskView{ProjectPath: p, Status: mcpStatusRunning}, nil
	}
	defer func() { bubaoSendCommandFn = origSend }()

	app.bubaoDispatchObserve(mcpTaskView{ProjectPath: path, Status: mcpStatusFailed})
	if called {
		t.Fatal("next_round steer must not auto-start when task failed")
	}
}
