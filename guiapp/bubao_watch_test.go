package guiapp

import (
	"strings"
	"testing"
	"time"
)

// resetBubaoWatch 清掉 watcher 的全局状态。watcher 是进程级的，
// 每个用例都要从干净的状态开始。
func resetBubaoWatch(t *testing.T) {
	t.Helper()
	clear := func() {
		bubaoWatch.Lock()
		bubaoWatch.state.tasks = map[string]*bubaoWatchEntry{}
		bubaoWatch.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

// mustBubaoWatchEntry 取一项被观察的任务；没有登记就直接让用例失败。
func mustBubaoWatchEntry(t *testing.T, path string) *bubaoWatchEntry {
	t.Helper()
	key := normalizeProjectSessionPath(path)
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	entry := bubaoWatch.state.tasks[key]
	if entry == nil {
		t.Fatalf("task %q is not watched", path)
	}
	return entry
}

// TestBubaoWatchReasonReadsTheAuthoritativeMCPStatus 汇报的原因只能来自 MCP
// 的权威状态，不能靠猜。还在跑不是结局，所以不报。
func TestBubaoWatchReasonReadsTheAuthoritativeMCPStatus(t *testing.T) {
	cases := []struct {
		name   string
		view   mcpTaskView
		reason string
	}{
		{"running is not an ending", mcpTaskView{Status: mcpStatusRunning}, ""},
		{"completed", mcpTaskView{Status: mcpStatusCompleted}, bubaoReasonCompleted},
		{"failed", mcpTaskView{Status: mcpStatusFailed, Error: "boom"}, bubaoReasonFailed},
		{
			"stalled is a failed round without progress",
			mcpTaskView{Status: mcpStatusFailed, Error: errMCPRunStalled.Error()},
			bubaoReasonStalled,
		},
		{"needs confirmation", mcpTaskView{Status: mcpStatusNeedsConfirmation}, bubaoReasonAttention},
		{"waiting review", mcpTaskView{Status: mcpStatusWaitingReview}, bubaoReasonAttention},
		{"blocked unknown", mcpTaskView{Status: mcpStatusBlockedUnknown}, bubaoReasonAttention},
		{"cancelled", mcpTaskView{Status: mcpStatusCancelled}, bubaoReasonCancelled},
		{"idle", mcpTaskView{Status: mcpStatusIdle}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := bubaoWatchReason(tc.view); got != tc.reason {
				t.Fatalf("bubaoWatchReason = %q, want %q", got, tc.reason)
			}
		})
	}
}

// TestBubaoWatchClaimReportsOneReasonPerRun 同一轮、同一个原因只报一次；
// 换一轮就是一件新的事，可以再报一次。
func TestBubaoWatchClaimReportsOneReasonPerRun(t *testing.T) {
	entry := &bubaoWatchEntry{path: "p", reported: map[string]bool{}}
	view := mcpTaskView{Status: mcpStatusCompleted, RunID: "run-1"}
	if !bubaoWatchClaim(entry, view, bubaoReasonCompleted) {
		t.Fatal("the first claim must win")
	}
	if bubaoWatchClaim(entry, view, bubaoReasonCompleted) {
		t.Fatal("the same run and reason must not be claimed twice")
	}
	if !bubaoWatchClaim(entry, view, bubaoReasonFailed) {
		t.Fatal("another reason in the same run is a new finding")
	}
	next := mcpTaskView{Status: mcpStatusCompleted, RunID: "run-2"}
	if !bubaoWatchClaim(entry, next, bubaoReasonCompleted) {
		t.Fatal("a new run is a new finding")
	}
}

// TestBubaoWatchVerdictNeedsARegisteredTask 没有交待过的任务不在观察名单里。
func TestBubaoWatchVerdictNeedsARegisteredTask(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	reason, ok := app.bubaoWatchVerdict("D:/tasks/unknown", mcpTaskView{Status: mcpStatusCompleted})
	if ok || reason != "" {
		t.Fatalf("verdict for an unwatched task = %q/%v, want no report", reason, ok)
	}
}

// TestBubaoWatchVerdictKeepsANewTaskQuiet 刚建的任务先安静一会儿：
// 用户就在旁边看着，这时候说"在等你"是纯噪音。安静期过去还在等，才报。
func TestBubaoWatchVerdictKeepsANewTaskQuiet(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	path := "D:/tasks/quiet"
	bubaoWatchTask(path, "安静的活")
	view := mcpTaskView{Status: mcpStatusNeedsConfirmation, RunID: "run-1"}
	if reason, ok := app.bubaoWatchVerdict(path, view); ok {
		t.Fatalf("a brand new task must stay quiet, got %q", reason)
	}
	entry := mustBubaoWatchEntry(t, path)
	bubaoWatch.Lock()
	entry.startedAt = time.Now().Add(-2 * bubaoWatchQuietAfter)
	bubaoWatch.Unlock()
	reason, ok := app.bubaoWatchVerdict(path, view)
	if !ok || reason != bubaoReasonAttention {
		t.Fatalf("verdict = %q/%v, want attention", reason, ok)
	}
}

// TestBubaoWatchCheckReportsATaskOnce 任务跑完了要汇报，而且同一轮只汇报一次。
func TestBubaoWatchCheckReportsATaskOnce(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/report"
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "报告任务",
		Status:      mcpStatusCompleted,
		RunID:       "run-1",
		Text:        "全部做完了",
	})
	bubaoWatchTask(path, "报告任务")

	app.bubaoWatchCheck(path)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %v, want exactly one report", reports)
	}
	payload := reports[0]
	if payload["reason"] != bubaoReasonCompleted {
		t.Fatalf("reason = %v, want %q", payload["reason"], bubaoReasonCompleted)
	}
	if payload["project_path"] != normalizeProjectSessionPath(path) {
		t.Fatalf("project_path = %v, want %q", payload["project_path"], normalizeProjectSessionPath(path))
	}
	if payload["name"] != "报告任务" {
		t.Fatalf("name = %v", payload["name"])
	}
	if payload["run_id"] != "run-1" {
		t.Fatalf("run_id = %v", payload["run_id"])
	}
	if payload["mcp_status"] != mcpStatusCompleted {
		t.Fatalf("mcp_status = %v", payload["mcp_status"])
	}
	if payload["text"] != "全部做完了" {
		t.Fatalf("text = %v", payload["text"])
	}

	// 同一轮再问一次，不该再报一次。
	app.bubaoWatchCheck(path)
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("the same run must not be reported twice, got %d reports", len(reports))
	}
}

// TestBubaoWatchCheckReportsAFailureWithItsReason 失败要带上原因，
// 不能只说一句"失败了"。
func TestBubaoWatchCheckReportsAFailureWithItsReason(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/broken"
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "会坏的活",
		Status:      mcpStatusFailed,
		RunID:       "run-fail",
		Error:       "编译失败",
	})
	bubaoWatchTask(path, "会坏的活")
	app.bubaoWatchCheck(path)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("a failed task must be reported, got %d reports", len(reports))
	}
	payload := reports[0]
	if payload["reason"] != bubaoReasonFailed {
		t.Fatalf("reason = %v, want %q", payload["reason"], bubaoReasonFailed)
	}
	if payload["text"] != "编译失败" {
		t.Fatalf("text = %v", payload["text"])
	}
}

// TestBubaoWatchReportTextClipsLongOutput 汇报正文要短：完整答案在任务里看。
func TestBubaoWatchReportTextClipsLongOutput(t *testing.T) {
	long := strings.Repeat("字", bubaoWatchReportRunes+50)
	got := bubaoWatchReportText(mcpTaskView{Status: mcpStatusCompleted, Text: long}, bubaoReasonCompleted)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped text must end with an ellipsis: %q", got)
	}
	if runes := len([]rune(got)); runes != bubaoWatchReportRunes+1 {
		t.Fatalf("clipped length = %d, want %d", runes, bubaoWatchReportRunes+1)
	}
	stalled := bubaoWatchReportText(mcpTaskView{Status: mcpStatusFailed}, bubaoReasonStalled)
	if stalled != errMCPRunStalled.Error() {
		t.Fatalf("stalled text = %q", stalled)
	}
}

// TestBubaoWatchForgetStopsWatching 用户自己停掉的任务不用再汇报。
func TestBubaoWatchForgetStopsWatching(t *testing.T) {
	resetBubaoWatch(t)
	path := "D:/tasks/stopped"
	bubaoWatchTask(path, "停掉的活")
	if len(bubaoWatchPaths()) != 1 {
		t.Fatalf("watched = %v, want one task", bubaoWatchPaths())
	}
	bubaoWatchForget(path)
	if len(bubaoWatchPaths()) != 0 {
		t.Fatalf("watched = %v, want none", bubaoWatchPaths())
	}
}

// TestBubaoCreateTaskWatchesTheCreatedTask 布宝交待出去的任务要进观察名单：
// 不登记就没有人盯着它，任务跑完了也不会有人汇报。
func TestBubaoCreateTaskWatchesTheCreatedTask(t *testing.T) {
	resetBubaoWatch(t)
	original := bubaoCreateTaskFn
	t.Cleanup(func() { bubaoCreateTaskFn = original })
	bubaoCreateTaskFn = func(a *App, args mcpCreateArgs) (mcpTaskView, error) {
		return mcpTaskView{
			ProjectPath: "D:/work/tasks/made",
			Status:      mcpStatusRunning,
			Name:        args.Name,
		}, nil
	}
	if _, err := (*App)(nil).BubaoCreateTask("周报", "整理周报", "chat", "", ""); err != nil {
		t.Fatal(err)
	}
	paths := bubaoWatchPaths()
	if len(paths) != 1 || paths[0] != normalizeProjectSessionPath("D:/work/tasks/made") {
		t.Fatalf("watch list = %v", paths)
	}
}

// TestBubaoStopTaskStopsWatching 用户自己停掉的任务不用再汇报。
func TestBubaoStopTaskStopsWatching(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	path := "D:/work/tasks/stopped"
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Status:      mcpStatusRunning,
		RequestID:   "mcp-1",
		RunID:       "run-1",
	})
	bubaoWatchTask(path, "会停的活")
	if _, err := app.BubaoStopTask(path); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if paths := bubaoWatchPaths(); len(paths) != 0 {
		t.Fatalf("a task the user stopped must leave the watch list: %v", paths)
	}
}

// TestBubaoWatchStartStopIsIdempotent 启动两次保留已经在跑的那个，
// 停止两次也不会把同一个 channel 关两遍。
func TestBubaoWatchStartStopIsIdempotent(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	app.startBubaoWatch()
	app.startBubaoWatch()
	bubaoWatch.Lock()
	running := bubaoWatch.state.running
	bubaoWatch.Unlock()
	if !running {
		t.Fatal("the watcher must be running after start")
	}
	app.stopBubaoWatch()
	app.stopBubaoWatch()
	bubaoWatch.Lock()
	running = bubaoWatch.state.running
	bubaoWatch.Unlock()
	if running {
		t.Fatal("the watcher must be stopped after stop")
	}
}
// TestBubaoWatchPollReportsEveryWatchedTask 一轮轮询要把所有被观察的任务都
// 看一遍：并发查也不能漏掉谁。
func TestBubaoWatchPollReportsEveryWatchedTask(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	for _, name := range []string{"one", "two", "three"} {
		path := "D:/tasks/poll-" + name
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath: path,
			Name:        name,
			Status:      mcpStatusCompleted,
			RunID:       "run-" + name,
			Text:        "做完了",
		})
		bubaoWatchTask(path, name)
	}
	app.bubaoWatchPoll()
	reports := collector.reports()
	if len(reports) != 3 {
		t.Fatalf("reports = %d, want one per watched task: %v", len(reports), reports)
	}
}

// TestBubaoWatchDropsTheOldestTaskWhenFull 观察名单满了就挤掉最老的那一项。
func TestBubaoWatchDropsTheOldestTaskWhenFull(t *testing.T) {
	resetBubaoWatch(t)
	oldest := "D:/tasks/oldest"
	bubaoWatchTask(oldest, "最老的活")
	bubaoWatch.Lock()
	bubaoWatch.state.tasks[normalizeProjectSessionPath(oldest)].startedAt = time.Now().Add(-time.Hour)
	bubaoWatch.Unlock()
	for i := 0; i < bubaoWatchMaxTasks; i++ {
		bubaoWatchTask("D:/tasks/"+strings.Repeat("x", i+1), "新活")
	}
	paths := bubaoWatchPaths()
	if len(paths) != bubaoWatchMaxTasks {
		t.Fatalf("watched = %d tasks, want %d", len(paths), bubaoWatchMaxTasks)
	}
	for _, p := range paths {
		if p == normalizeProjectSessionPath(oldest) {
			t.Fatal("the oldest task must be dropped first")
		}
	}
}
