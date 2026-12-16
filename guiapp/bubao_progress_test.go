package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func withProgressTaskStub(t *testing.T, fn func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error)) {
	t.Helper()
	orig := bubaoGetTaskFn
	origTTL := bubaoProgressCacheTTL
	origNow := bubaoProgressNow
	origList := bubaoProgressListTasksFn
	t.Cleanup(func() {
		bubaoGetTaskFn = orig
		bubaoProgressCacheTTL = origTTL
		bubaoProgressNow = origNow
		bubaoProgressListTasksFn = origList
		bubaoProgressClearCache()
	})
	bubaoGetTaskFn = fn
	bubaoProgressListTasksFn = func(a *App, limit int) []ProjectSearchResult { return nil }
	bubaoProgressCacheTTL = 0
	bubaoProgressClearCache()
}

func TestBubaoTaskStateWordCoversWaitingReviewAndBlockedUnknown(t *testing.T) {
	if got := bubaoTaskStateWord(mcpStatusWaitingReview); got != "waiting" {
		t.Fatalf("waiting_review word = %q, want waiting", got)
	}
	if got := bubaoTaskStateWord(mcpStatusBlockedUnknown); got != "unknown" {
		t.Fatalf("blocked_unknown word = %q, want unknown", got)
	}
}

func TestBubaoTaskProgressRunningStepBeatsLastOutput(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	view := mcpTaskView{
		ProjectPath: "D:/work/tasks/chart",
		TaskID:      "D:/work/tasks/chart",
		Name:        "生成图表",
		Status:      mcpStatusRunning,
		StartedAt:   now.Add(-5 * time.Minute).Format(time.RFC3339),
		Text:        "最后说了一句",
		Steps: []mcpStepView{
			{ID: "T1", Title: "收集数据", Status: mcpStepPassed},
			{ID: "T2", Title: "生成图表", Status: mcpStatusRunning, Checks: []mcpCheckView{{Action: "screenshot", OK: true, Stale: true}}},
			{ID: "T3", Title: "写报告", Status: mcpStepUnfinished},
			{ID: "T4", Title: "发布", Status: mcpStepUnfinished},
		},
	}
	out := bubaoTaskProgressView(view, bubaoTaskProgressOptions{
		Now:          now,
		LastActivity: now.Add(-10 * time.Second),
	})
	if out.Status != "running" {
		t.Fatalf("status = %q", out.Status)
	}
	if out.Current.Kind != "step_running" || !strings.Contains(out.Current.Text, "第 2/4 步：生成图表") {
		t.Fatalf("current = %+v", out.Current)
	}
	if out.StepCounts == nil || out.StepCounts.Total != 4 || out.StepCounts.Done != 1 || out.StepCounts.Running != 1 || out.StepCounts.Pending != 2 {
		t.Fatalf("step counts = %+v", out.StepCounts)
	}
	if out.CheckCounts == nil || out.CheckCounts.Total != 1 || out.CheckCounts.OK != 1 || out.CheckCounts.Stale != 1 {
		t.Fatalf("check counts = %+v", out.CheckCounts)
	}
	if out.ElapsedSeconds == nil || *out.ElapsedSeconds != 300 {
		t.Fatalf("elapsed = %v", out.ElapsedSeconds)
	}
}

func TestBubaoTaskProgressCurrentPriorities(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	base := bubaoTaskProgressOptions{Now: now, LastActivity: now.Add(-20 * time.Second)}

	// 1. 等待确认
	waiting := bubaoTaskProgressView(mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		ConfirmationKind: "scope",
		ConfirmationID:   "cf-1",
		Commands:         []string{"npm install"},
	}, base)
	if waiting.Current.Kind != "waiting_confirmation" || !strings.Contains(waiting.Current.Text, "scope") || !strings.Contains(waiting.Current.Text, "点确认") {
		t.Fatalf("waiting current = %+v", waiting.Current)
	}
	if waiting.Waiting == nil || waiting.Waiting.ConfirmationID != "cf-1" || !strings.Contains(waiting.Waiting.CommandsSummary, "npm install") {
		t.Fatalf("waiting facts = %+v", waiting.Waiting)
	}
	// 2. waiting_review：没有确认卡，原词留在 statusRaw
	review := bubaoTaskProgressView(mcpTaskView{Status: mcpStatusWaitingReview, Text: "子任务结果待审阅\n细节"}, base)
	if review.Status != "waiting" || review.StatusRaw != mcpStatusWaitingReview {
		t.Fatalf("review status = %q raw = %q", review.Status, review.StatusRaw)
	}
	if review.Current.Kind != "waiting_review" || !strings.Contains(review.Current.Text, "待你审阅") || strings.Contains(review.Current.Text, "确认") {
		t.Fatalf("review current = %+v", review.Current)
	}
	// 3. blocked_unknown：状态不明，不是阻塞
	blockedUnknown := bubaoTaskProgressView(mcpTaskView{Status: mcpStatusBlockedUnknown, StatusRaw: "mystery"}, base)
	if blockedUnknown.Status != "unknown" || blockedUnknown.StatusRaw != "mystery" {
		t.Fatalf("blocked unknown status = %q raw = %q", blockedUnknown.Status, blockedUnknown.StatusRaw)
	}
	if blockedUnknown.Current.Kind != "blocked_unknown" || !strings.Contains(blockedUnknown.Current.Text, "mystery") {
		t.Fatalf("blocked unknown current = %+v", blockedUnknown.Current)
	}
	// 4. 已停止（带原因/来源/步骤/截止）
	stopped := bubaoTaskProgressView(mcpTaskView{
		Status: mcpStatusCancelled,
		Steps:  []mcpStepView{{ID: "T1", Title: "收集数据", Status: mcpStepPassed}, {ID: "T2", Title: "生成图表", Status: mcpStepFailed}},
		Stop:   &mcpStopView{Class: mcpStopTimeout, Source: "scheduler", Reason: "超时停止", At: now.Format(time.RFC3339), StepID: "T2", Deadline: "2026-12-15T09:55:00Z"},
	}, base)
	if stopped.Current.Kind != "stopped" || !strings.Contains(stopped.Current.Text, "超时停止") || !strings.Contains(stopped.Current.Text, "scheduler") || !strings.Contains(stopped.Current.Text, "第 2/2 步") || !strings.Contains(stopped.Current.Text, "已超时") {
		t.Fatalf("stopped current = %+v", stopped.Current)
	}
	// 6. 卡在阻塞步骤 + 异常台账
	bubaoBlocked := bubaoTaskProgressView(mcpTaskView{
		Status: mcpStatusRunning,
		Steps:  []mcpStepView{{ID: "T1", Title: "拉依赖", Status: mcpStepBlocked, BlockReason: "上游失败"}},
	}, bubaoTaskProgressOptions{
		Now:          now,
		LastActivity: now.Add(-20 * time.Second),
		Incidents:    []BubaoIncident{{Kind: "task_failed", Target: "D:/x", Title: "任务反复失败", Attempts: 3}},
	})
	if bubaoBlocked.Current.Kind != "step_blocked" || !strings.Contains(bubaoBlocked.Current.Text, "卡在第 1/1 步：拉依赖") || !strings.Contains(bubaoBlocked.Current.Text, "上游失败") || !strings.Contains(bubaoBlocked.Current.Text, "任务反复失败（出现 3 次）") {
		t.Fatalf("blocked step current = %+v", bubaoBlocked.Current)
	}
	// 8. 无活动超阈值排在最后输出之前
	stalled := bubaoTaskProgressView(mcpTaskView{
		Status:    mcpStatusRunning,
		StartedAt: now.Add(-20 * time.Minute).Format(time.RFC3339),
		Text:      "很久以前说的一句",
	}, bubaoTaskProgressOptions{Now: now, LastActivity: now.Add(-15 * time.Minute)})
	if stalled.Current.Kind != "stalled" || !strings.Contains(stalled.Current.Text, "约 15 分钟没有新活动") {
		t.Fatalf("stalled current = %+v", stalled.Current)
	}
	if strings.Contains(stalled.Current.Text, "正在做") {
		t.Fatalf("stalled current must not claim running: %q", stalled.Current.Text)
	}
	// 10. 只有输出文本（没有 steps）
	outputOnly := bubaoTaskProgressView(mcpTaskView{
		Status:    mcpStatusRunning,
		StartedAt: now.Add(-3 * time.Minute).Format(time.RFC3339),
		Text:      "开始写了第一段\n第二段",
	}, base)
	if outputOnly.Current.Kind != "last_output" || !strings.Contains(outputOnly.Current.Text, "最后一段输出：开始写了第一段") || !strings.Contains(outputOnly.Current.Text, "不是当前步骤") {
		t.Fatalf("output only current = %+v", outputOnly.Current)
	}
	if outputOnly.StepCounts != nil {
		t.Fatalf("no steps must not invent counts: %+v", outputOnly.StepCounts)
	}
	// 12. 读不到任何事实
	unknown := bubaoTaskProgressView(mcpTaskView{Status: mcpStatusRunning}, base)
	if unknown.Current.Kind != "unknown" || !strings.Contains(unknown.Current.Text, "读不到当前步骤") {
		t.Fatalf("unknown current = %+v", unknown.Current)
	}
	// 11. 已结束/失败带未结异常
	failed := bubaoTaskProgressView(mcpTaskView{Status: mcpStatusFailed, Error: "编译失败"}, bubaoTaskProgressOptions{
		Now:       now,
		Incidents: []BubaoIncident{{Kind: "task_failed", Title: "编译一直失败", Attempts: 2}},
	})
	if failed.Current.Kind != "failed" || !strings.Contains(failed.Current.Text, "编译失败") || !strings.Contains(failed.Current.Text, "编译一直失败（出现 2 次）") {
		t.Fatalf("failed current = %+v", failed.Current)
	}

	// 7. 运行中暂无运行步骤但存在子任务
	children := bubaoTaskProgressView(mcpTaskView{
		Status:   mcpStatusRunning,
		Children: []mcpChildView{{Name: "子任务一", Status: "running", Progress: "写接口"}, {Name: "子任务二", Status: "admitted"}},
	}, base)
	if children.Current.Kind != "children" || !strings.Contains(children.Current.Text, "子系统：子任务一") {
		t.Fatalf("children current = %+v", children.Current)
	}
}

func TestBubaoTaskProgressReadResolvesAndRefusesToGuess(t *testing.T) {
	resetBubaoPendingForTest(t)
	root := t.TempDir()
	a := newBubaoOpsTestApp(t)
	withProgressTaskStub(t, func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		if strings.HasSuffix(projectPath, "missing") {
			return mcpTaskView{}, errors.New("没有找到任务")
		}
		return mcpTaskView{ProjectPath: projectPath, Name: "生成图表", Status: mcpStatusRunning, Steps: []mcpStepView{{ID: "T1", Title: "生成图表", Status: mcpStatusRunning}}}, nil
	})
	// 精确路径可读
	view, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{ProjectPath: root + "\\chart", Detail: "detail"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Current.Kind != "step_running" || !strings.Contains(view.Current.Text, "生成图表") {
		t.Fatalf("progress = %+v", view)
	}
	// 已删除/读不到如实失败
	deleted, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{ProjectPath: root + "\\missing"})
	if err == nil {
		t.Fatal("deleted task must fail")
	}
	if deleted.Current.Kind != "unknown" || !strings.Contains(deleted.Current.Text, "读不到") {
		t.Fatalf("deleted view = %+v", deleted)
	}
	// 同名多件列候选，不猜
	ta := root + "\\same-a"
	tb := root + "\\same-b"
	watchPendingTestTask(ta, "同名任务", mcpTaskView{Status: mcpStatusRunning})
	watchPendingTestTask(tb, "同名任务", mcpTaskView{Status: mcpStatusCompleted})
	amb, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{Name: "同名任务"})
	if err != nil {
		t.Fatalf("ambiguous should list candidates: %v", err)
	}
	if amb.Current.Kind != "ambiguous" || len(amb.Candidates) != 2 {
		t.Fatalf("ambiguous view = %+v", amb)
	}
	// 找不到不编
	if _, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{Name: "根本没有这个任务"}); err == nil {
		t.Fatal("missing name must fail")
	}
}

func TestBubaoDataCatalogTaskProgressIsReadOnly(t *testing.T) {
	if !bubaoDataActionIsRead("task.progress") {
		t.Fatal("task.progress must be a read action")
	}
	action, ok := bubaoDataAction("task.progress")
	if !ok || action.Domain != "task" || action.RequiresConfirm || action.Destructive {
		t.Fatalf("task.progress action = %+v ok=%v", action, ok)
	}
	a := newBubaoOpsTestApp(t)
	withProgressTaskStub(t, func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		return mcpTaskView{
			ProjectPath: projectPath,
			Name:        "生成图表",
			Status:      mcpStatusRunning,
			Steps:       []mcpStepView{{ID: "T1", Title: "生成图表", Status: mcpStatusRunning}},
			Checks:      []mcpCheckView{{Action: "screenshot", OK: true}},
		}, nil
	})
	out, err := a.BubaoDataRead(BubaoDataReadRequest{Action: "task.progress", ID: "D:/work/tasks/chart", Detail: "detail"})
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" {
		t.Fatalf("status = %v", out["status"])
	}
	current, _ := out["current"].(map[string]interface{})
	if current == nil || !strings.Contains(current["text"].(string), "生成图表") {
		t.Fatalf("current = %v", out["current"])
	}
	// 读动作不会产生任何写入。
	if res, err := a.bubaoDataApply(action, BubaoDataWriteRequest{ID: "D:/work/tasks/chart"}); err == nil && res.OK {
		t.Fatalf("read action must not be writable: %+v", res)
	}
}

func TestBubaoOpsReadRequestPassesDetail(t *testing.T) {
	req := bubaoOpsStepToReadRequest(BubaoOpsStep{Action: "task.progress", ID: "D:/x", Detail: "detail"})
	if req.Detail != "detail" || req.Action != "task.progress" || req.ID != "D:/x" {
		t.Fatalf("read request = %+v", req)
	}
	if !strings.Contains(bubaoOpsSystemPrompt(), "detail") {
		t.Fatal("ops prompt does not list detail field")
	}
}

func TestBubaoProgressViewAttachesOpenIncidents(t *testing.T) {
	a := newBubaoOpsTestApp(t)
	path := "D:/work/tasks/chart"
	if inc := a.bubaoIncidentRecord("task_failed", path, "任务反复失败", "两次失败"); inc == nil {
		t.Fatal("incident record failed")
	}
	withProgressTaskStub(t, func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		return mcpTaskView{
			ProjectPath: path,
			Name:        "生成图表",
			Status:      mcpStatusFailed,
			Error:       "编译失败",
			Stop:        &mcpStopView{Class: mcpStopNoProgress, Source: "host", Reason: "这一轮没有进展", At: "2026-12-15T10:00:00Z"},
		}, nil
	})
	view, err := a.BubaoTaskProgress(BubaoTaskProgressRequest{ProjectPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Incidents) != 1 || view.Incidents[0].Title != "任务反复失败" {
		t.Fatalf("incidents = %+v", view.Incidents)
	}
	if !strings.Contains(view.Current.Text, "任务反复失败") {
		t.Fatalf("current text lacks incident title: %q", view.Current.Text)
	}
}

func TestBubaoComposeReplyFactSheetCarriesProgress(t *testing.T) {
	sheet := bubaoReplyFactSheet(BubaoComposeReplyRequest{
		Intent:   "status_query",
		Goal:     "生成图表做到哪了",
		Progress: "第 2/4 步 · 生成图表；已运行 5 分钟",
	}, "生成图表做到哪了")
	if !strings.Contains(sheet, "第 2/4 步 · 生成图表") {
		t.Fatalf("fact sheet = %q", sheet)
	}
}
