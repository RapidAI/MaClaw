package guiapp

import (
	"context"
	"errors"
	"strings"
	"sync"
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

// TestBubaoWatchCheckReportsAFailureWithItsReasonWhenAutoRetryIsOff 失败要
// 带上原因，不能只说一句"失败了"。
//
// 自动重试关掉时这一档才成立：开着的时候失败先走重试，中间轮次不汇报。
func TestBubaoWatchCheckReportsAFailureWithItsReasonWhenAutoRetryIsOff(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 0)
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

// bubaoPlanSendLog 记下布宝替任务批准计划时送出的那一句。
type bubaoPlanSendLog struct {
	mu    sync.Mutex
	calls []bubaoPlanSend
	err   error
}

type bubaoPlanSend struct {
	path, command, id string
}

func (l *bubaoPlanSendLog) install(t *testing.T) {
	t.Helper()
	original := bubaoPlanApproveFn
	t.Cleanup(func() {
		bubaoBackgroundWait()
		bubaoPlanApproveFn = original
	})
	bubaoPlanApproveFn = func(a *App, path, command, id string) error {
		l.mu.Lock()
		l.calls = append(l.calls, bubaoPlanSend{path: path, command: command, id: id})
		err := l.err
		l.mu.Unlock()
		return err
	}
}

func (l *bubaoPlanSendLog) snapshot() []bubaoPlanSend {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]bubaoPlanSend, len(l.calls))
	copy(out, l.calls)
	return out
}

func ageBubaoWatch(t *testing.T, path string) {
	t.Helper()
	entry := mustBubaoWatchEntry(t, path)
	bubaoWatch.Lock()
	entry.startedAt = time.Now().Add(-2 * bubaoWatchQuietAfter)
	bubaoWatch.Unlock()
}

func bubaoPlanTries(t *testing.T, path string) int {
	t.Helper()
	entry := mustBubaoWatchEntry(t, path)
	bubaoWatch.Lock()
	defer bubaoWatch.Unlock()
	return entry.planGateTries
}

func storeBubaoLocalPlanGate(app *App, path, id string) {
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath:      path,
		Name:             "计划任务",
		Mode:             "coding",
		Status:           mcpStatusNeedsConfirmation,
		RunID:            "run-plan",
		ConfirmationKind: mcpConfirmKindPlan,
		ConfirmationID:   id,
		Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
	})
}

// TestBubaoPlanApproveOffer 只认能自己批的计划卡。评审、询问、提交、
// 授权和远控设备都留给人。命令必须整句相同。
func TestBubaoPlanApproveOffer(t *testing.T) {
	planCommands := []string{"/plan approve", "/plan skip", "/plan reject"}
	cloudCommands := []string{"按计划开始", "不用计划，直接做", "取消这个计划"}
	cases := []struct {
		name    string
		view    mcpTaskView
		command string
		id      string
		ok      bool
	}{
		{
			name: "local plan",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlan,
				ConfirmationID:   "mcf_fixedplan01",
				Commands:         planCommands,
			},
			command: bubaoLocalPlanApproveCommand,
			id:      "mcf_fixedplan01",
			ok:      true,
		},
		{
			name: "cloud command",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationCloud,
				GrantID:          "grant-1",
				Mode:             taskCodingDevTag,
				ConfirmationKind: "ask",
				ConfirmationID:   "plan-approval;task-1",
				Commands:         cloudCommands,
			},
			command: bubaoCloudPlanApproveCommand,
			id:      "plan-approval;task-1",
			ok:      true,
		},
		{
			name: "cloud prefix without a command list",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationCloud,
				GrantID:          "grant-1",
				ConfirmationKind: "ask",
				ConfirmationID:   "plan-approval;task-2",
			},
			command: bubaoCloudPlanApproveCommand,
			id:      "plan-approval;task-2",
			ok:      true,
		},
		{
			name: "plan review keeps the commands for the person",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlanReview,
				ConfirmationID:   "mcf_review01",
				Commands:         planCommands,
			},
		},
		{
			name: "plan dialogue",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlanDialogue,
				ConfirmationID:   "mcf_talk01",
				Commands:         []string{"继续说"},
			},
		},
		{
			name: "plain ask is not a cloud plan",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: "ask",
				ConfirmationID:   "ask-1",
				Commands:         []string{"告诉我端口"},
			},
		},
		{
			name: "commit stays with the person even on a cloud plan sentence",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationCloud,
				GrantID:          "grant-1",
				ConfirmationKind: "commit",
				ConfirmationID:   "plan-approval;task-1",
				Commands:         cloudCommands,
			},
		},
		{
			name: "remote device",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationRemoteDevice,
				GrantID:          "grant-9",
				ConfirmationKind: mcpConfirmKindPlan,
				ConfirmationID:   "mcf_remote01",
				Commands:         planCommands,
			},
		},
		{
			name: "local plan without a confirmation id",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlan,
				Commands:         planCommands,
			},
		},
		{
			name: "running is not a gate",
			view: mcpTaskView{
				Status:           mcpStatusRunning,
				ConfirmationKind: mcpConfirmKindPlan,
				ConfirmationID:   "mcf_fixedplan01",
				Commands:         planCommands,
			},
		},
		{
			name: "skip and reject are not an approval",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlan,
				ConfirmationID:   "mcf_fixedplan01",
				Commands:         []string{"/plan skip", "/plan reject"},
			},
		},
		{
			name: "a longer sentence is not the approve command",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: mcpConfirmKindPlan,
				ConfirmationID:   "mcf_fixedplan01",
				Commands:         []string{"please /plan approve now"},
			},
		},
		{
			name: "a longer cloud sentence is not the approve command",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationCloud,
				GrantID:          "grant-1",
				ConfirmationKind: "ask",
				ConfirmationID:   "other-1",
				Commands:         []string{"按计划开始执行"},
			},
		},
		{
			name: "cloud ask without the plan shape",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				Location:         mcpLocationCloud,
				GrantID:          "grant-1",
				ConfirmationKind: "ask",
				ConfirmationID:   "ask-9",
				Commands:         []string{"告诉我端口"},
			},
		},
	}
	for _, kind := range []string{"confirm", "recovery", "scope", "critical", "desktop", "unfinished", "session"} {
		cases = append(cases, struct {
			name    string
			view    mcpTaskView
			command string
			id      string
			ok      bool
		}{
			name: kind + " stays with the person",
			view: mcpTaskView{
				Status:           mcpStatusNeedsConfirmation,
				ConfirmationKind: kind,
				ConfirmationID:   "mcf_person01",
				Commands:         []string{bubaoLocalPlanApproveCommand, bubaoCloudPlanApproveCommand},
			},
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			command, id, ok := bubaoPlanApproveOffer(tc.view)
			if ok != tc.ok || command != tc.command || id != tc.id {
				t.Fatalf("offer = %q / %q / %v, want %q / %q / %v", command, id, ok, tc.command, tc.id, tc.ok)
			}
		})
	}
}

// TestBubaoPlanWatchApprovesLocalGate 本地计划卡在安静期里就批掉，
// 而且带上这一次读到的确认编号。批完任务继续跑，跑完只汇报完成。
func TestBubaoPlanWatchApprovesLocalGate(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/local-plan"
	storeBubaoLocalPlanGate(app, path, "mcf_fixedplan01")
	bubaoWatchTask(path, "计划任务")
	logSend := &bubaoPlanSendLog{}
	logSend.install(t)
	originalJudge := bubaoImproveJudgeFn
	t.Cleanup(func() {
		bubaoBackgroundWait()
		bubaoImproveJudgeFn = originalJudge
	})
	bubaoImproveJudgeFn = func(a *App, ctx context.Context, req bubaoImproveRequest) (bubaoImproveVerdict, error) {
		t.Errorf("a plan gate must not be judged as an improvement")
		return bubaoImproveVerdict{}, errors.New("judge must not run")
	}

	app.bubaoWatchCheck(path)
	sends := logSend.snapshot()
	if len(sends) != 1 {
		t.Fatalf("sends = %+v, want one approve", sends)
	}
	if sends[0].command != bubaoLocalPlanApproveCommand || sends[0].id != "mcf_fixedplan01" {
		t.Fatalf("send = %+v, want /plan approve with mcf_fixedplan01", sends[0])
	}
	if sends[0].path != path {
		t.Fatalf("send path = %q, want %q", sends[0].path, path)
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("an approved plan must not say the task is waiting: %+v", reports)
	}
	if bubaoWatchAttempts(path) != 0 {
		t.Fatal("approving a plan is not an improvement round")
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "计划任务",
		Status:      mcpStatusRunning,
		RunID:       "run-plan",
	})
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != 1 {
		t.Fatalf("a running task must not be approved again: %+v", sends)
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("running is not a report: %+v", reports)
	}

	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "计划任务",
		Status:      mcpStatusCompleted,
		RunID:       "run-plan",
		Text:        "全部做完了",
	})
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != 1 {
		t.Fatalf("completion must not send another approve: %+v", sends)
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonCompleted {
		t.Fatalf("reports = %+v, want one completed report", reports)
	}
}

// TestBubaoPlanWatchApprovesCloudGate 云端计划卡只发「按计划开始」。
// 这一条不走 get_task：云端刷新会去问真的云端服务。
func TestBubaoPlanWatchApprovesCloudGate(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/cloud-plan"
	logSend := &bubaoPlanSendLog{}
	logSend.install(t)
	view := mcpTaskView{
		ProjectPath:      path,
		Status:           mcpStatusNeedsConfirmation,
		Location:         mcpLocationCloud,
		GrantID:          "grant-1",
		Mode:             taskCodingDevTag,
		ConfirmationKind: "ask",
		ConfirmationID:   "plan-approval;task-1",
		Commands:         []string{"按计划开始", "不用计划，直接做", "取消这个计划"},
		RunID:            "run-cloud",
	}
	if app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("a task bubao did not create must not be approved")
	}
	if sends := logSend.snapshot(); len(sends) != 0 {
		t.Fatalf("unwatched sends = %+v", sends)
	}
	bubaoWatchTask(path, "云端计划")
	if !app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("the cloud plan gate must be approved")
	}
	sends := logSend.snapshot()
	if len(sends) != 1 || sends[0].command != bubaoCloudPlanApproveCommand || sends[0].id != "plan-approval;task-1" {
		t.Fatalf("send = %+v, want 按计划开始 with the plan-approval id", sends)
	}
	prefixOnly := view
	prefixOnly.Commands = nil
	prefixOnly.ConfirmationID = "plan-approval;task-2"
	prefixOnly.RunID = "run-cloud-2"
	if !app.bubaoWatchApprovePlan(path, prefixOnly) {
		t.Fatal("a plan-approval id is enough when the command list is empty")
	}
	sends = logSend.snapshot()
	if len(sends) != 2 || sends[1].command != bubaoCloudPlanApproveCommand || sends[1].id != "plan-approval;task-2" {
		t.Fatalf("prefix send = %+v", sends)
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("an approved cloud plan must not report attention: %+v", reports)
	}
}

// TestBubaoPlanCloudGateFollowsTheParkedPlan 云端确认编号是任务的，
// 轮次也经常是空的。同一任务后来的另一份计划必须重新计数；同一份方案
// 换了 run 不能把三次上限清零。送出去的仍是「按计划开始」和原来的编号。
func TestBubaoPlanCloudGateFollowsTheParkedPlan(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/cloud-plan-identity"
	bubaoWatchTask(path, "云端计划")
	logSend := &bubaoPlanSendLog{}
	logSend.install(t)
	view := mcpTaskView{
		ProjectPath:      path,
		Status:           mcpStatusNeedsConfirmation,
		Location:         mcpLocationCloud,
		GrantID:          "grant-1",
		Mode:             taskCodingDevTag,
		ConfirmationKind: "ask",
		ConfirmationID:   "plan-approval;task-1",
		Commands:         []string{"按计划开始", "不用计划，直接做", "取消这个计划"},
		cloudPlan:        "T1 写接口",
	}
	for i := 1; i <= bubaoPlanApproveMaxTries; i++ {
		if !app.bubaoWatchApprovePlan(path, view) {
			t.Fatalf("approve %d of the first plan", i)
		}
		view.RunID = "run-cloud-" + string(rune('0'+i))
	}
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("sends = %d, want %d", len(sends), bubaoPlanApproveMaxTries)
	}
	view.RunID = "run-cloud-later"
	if app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("the same parked plan must stop after three tries")
	}
	view.RunID = ""
	view.cloudPlan = "T1 改存储"
	if !app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("a later plan on the same task must be approved")
	}
	sends := logSend.snapshot()
	if len(sends) != bubaoPlanApproveMaxTries+1 {
		t.Fatalf("sends = %d, want a fresh try", len(sends))
	}
	last := sends[len(sends)-1]
	if last.command != bubaoCloudPlanApproveCommand || last.id != "plan-approval;task-1" {
		t.Fatalf("send = %+v, want 按计划开始 with the same plan-approval id", last)
	}
	for i := 0; i < bubaoPlanApproveMaxTries-1; i++ {
		if !app.bubaoWatchApprovePlan(path, view) {
			t.Fatalf("approve %d of the later plan", i+2)
		}
	}
	if app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("the later plan must also stop after three tries")
	}
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries*2 {
		t.Fatalf("sends = %d, want %d", len(sends), bubaoPlanApproveMaxTries*2)
	}
}

// TestBubaoPlanCloudWatchCarriesTheParkedPlan watch 正文里的方案要进
// 任务视图，步骤修订号不算另一张卡。没有 workbench 时方案为空，轮次
// 仍是那张卡的名字。
func TestBubaoPlanCloudWatchCarriesTheParkedPlan(t *testing.T) {
	raw := `{
		"terminal": {
			"text": "我先把这次任务拆成了执行计划，确认后开始实施。",
			"confirmation": {"id": "plan-approval;task-9"},
			"actions": [{"command": "按计划开始"}]
		},
		"workbench": {
			"execution_plan": "T1 写接口",
			"requirement_restatement": "做一个接口",
			"steps_revision": 1,
			"pending_approval": true
		}
	}`
	view := mcpTaskView{Status: mcpStatusCompleted, Location: mcpLocationCloud, GrantID: "grant-1"}
	mcpApplyCloudAgentAsk(&view, raw)
	if view.Status != mcpStatusNeedsConfirmation || view.ConfirmationID != "plan-approval;task-9" {
		t.Fatalf("view status=%s id=%s", view.Status, view.ConfirmationID)
	}
	if view.cloudPlan != "T1 写接口\n做一个接口" {
		t.Fatalf("cloudPlan = %q", view.cloudPlan)
	}
	first := bubaoPlanGateKey(view, view.ConfirmationID, "")
	revised := view
	mcpApplyCloudAgentAsk(&revised, strings.Replace(raw, `"steps_revision": 1`, `"steps_revision": 4`, 1))
	if bubaoPlanGateKey(revised, revised.ConfirmationID, "") != first {
		t.Fatal("a step revision must not change the parked plan")
	}
	next := view
	mcpApplyCloudAgentAsk(&next, strings.Replace(raw, "T1 写接口", "T1 改存储", 1))
	if bubaoPlanGateKey(next, next.ConfirmationID, "") == first {
		t.Fatal("a new execution plan must be another card")
	}

	mcpStripDelegatedBookkeeping(&view)
	if view.cloudPlan != "" || view.ConfirmationID != "" {
		t.Fatalf("strip must drop the parked plan, plan=%q id=%s", view.cloudPlan, view.ConfirmationID)
	}

	bare := mcpTaskView{
		Status:   mcpStatusCompleted,
		Location: mcpLocationCloud,
		GrantID:  "grant-1",
		RunID:    "run-a",
	}
	mcpApplyCloudAgentAsk(&bare, `{"terminal":{"confirmation":{"id":"plan-approval;task-9"},"actions":[{"command":"按计划开始"}]}}`)
	if bare.cloudPlan != "" {
		t.Fatalf("cloudPlan = %q, want empty", bare.cloudPlan)
	}
	keyA := bubaoPlanGateKey(bare, bare.ConfirmationID, "")
	bare.RunID = "run-b"
	if bubaoPlanGateKey(bare, bare.ConfirmationID, "") == keyA {
		t.Fatal("without a parked plan the round still names the card")
	}
}

// TestBubaoPlanFailedSendAsksAfterTheQuietPeriod 送不出去先记一次。
// 安静期里不说「在等你」；安静期过了说一次。同一张卡试满就不再送。
func TestBubaoPlanFailedSendAsksAfterTheQuietPeriod(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/plan-fail"
	storeBubaoLocalPlanGate(app, path, "mcf_fixedplan01")
	bubaoWatchTask(path, "送不出去")
	logSend := &bubaoPlanSendLog{err: errors.New("send failed")}
	logSend.install(t)

	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != 1 {
		t.Fatalf("sends = %d, want 1", len(sends))
	}
	if bubaoPlanTries(t, path) != 1 {
		t.Fatalf("tries = %d, want 1", bubaoPlanTries(t, path))
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("a failed approve during the quiet period must stay quiet: %+v", reports)
	}

	ageBubaoWatch(t, path)
	app.bubaoWatchCheck(path)
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != 3 {
		t.Fatalf("sends = %d, want 3", len(sends))
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonAttention {
		t.Fatalf("reports = %+v, want one attention report", reports)
	}

	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != 3 {
		t.Fatalf("the fourth poll must stop sending, got %d", len(sends))
	}
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("attention must stay one report, got %+v", reports)
	}
}

// TestBubaoPlanStuckGateStopsAfterThreeApproves 批准送出去了卡还在，
// 就再试，最多三次。试完仍在，才说一次在等你。确认编号重铸不是一张新卡。
func TestBubaoPlanStuckGateStopsAfterThreeApproves(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/plan-stuck"
	storeBubaoLocalPlanGate(app, path, "mcf_fixedplan01")
	bubaoWatchTask(path, "卡住的计划")
	ageBubaoWatch(t, path)
	logSend := &bubaoPlanSendLog{}
	logSend.install(t)

	for i := 1; i <= bubaoPlanApproveMaxTries; i++ {
		app.bubaoWatchCheck(path)
		if sends := logSend.snapshot(); len(sends) != i {
			t.Fatalf("after check %d, sends = %d", i, len(sends))
		}
		if reports := collector.reports(); len(reports) != 0 {
			t.Fatalf("check %d must not report while tries remain: %+v", i, reports)
		}
	}
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("give-up must not send again: %d", len(sends))
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonAttention {
		t.Fatalf("reports = %+v, want one attention report", reports)
	}
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("a later poll must stay quiet on sends, got %d", len(sends))
	}
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("attention must not be repeated: %+v", reports)
	}

	storeBubaoLocalPlanGate(app, path, "mcf_fixedplan02")
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("a reminted confirmation id is the same plan, sends = %d", len(sends))
	}
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("the same run already reported attention: %+v", reports)
	}
}

// TestBubaoPlanGateFollowsThePlanNotTheMintedID 批准命令会新开一轮，
// 确认编号也会重铸。方案没变就接着数；方案改了才重新计数。
func TestBubaoPlanGateFollowsThePlanNotTheMintedID(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/plan-identity"
	storeBubaoLocalPlanGate(app, path, "mcf_fixedplan01")
	bubaoWatchTask(path, "同一张计划")
	ageBubaoWatch(t, path)
	logSend := &bubaoPlanSendLog{}
	logSend.install(t)
	stamp := "plan-v1"
	original := bubaoPlanStampFn
	t.Cleanup(func() { bubaoPlanStampFn = original })
	bubaoPlanStampFn = func(a *App, projectPath string) string { return stamp }

	for i := 1; i <= bubaoPlanApproveMaxTries; i++ {
		app.bubaoWatchCheck(path)
		app.mcpStoreRun(&mcpRunRecord{
			ProjectPath:      path,
			Name:             "计划任务",
			Mode:             "coding",
			Status:           mcpStatusNeedsConfirmation,
			RunID:            "run-plan-" + string(rune('0'+i)),
			ConfirmationKind: mcpConfirmKindPlan,
			ConfirmationID:   "mcf_aftersend0" + string(rune('0'+i)),
			Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
		})
	}
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("sends while the plan stays = %d, want %d", len(sends), bubaoPlanApproveMaxTries)
	}
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries {
		t.Fatalf("a new run and a new confirmation id must not send again, got %d", len(sends))
	}

	stamp = "plan-v2"
	for i := 1; i <= bubaoPlanApproveMaxTries; i++ {
		app.bubaoWatchCheck(path)
	}
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries*2 {
		t.Fatalf("an edited plan must get a fresh budget, sends = %d", len(sends))
	}
	if sends := logSend.snapshot(); sends[len(sends)-1].id != "mcf_aftersend03" {
		t.Fatalf("the fresh budget must send the id just read, got %+v", sends[len(sends)-1])
	}
	app.bubaoWatchCheck(path)
	if sends := logSend.snapshot(); len(sends) != bubaoPlanApproveMaxTries*2 {
		t.Fatalf("the edited plan must also stop, got %d", len(sends))
	}
	if reports := collector.reports(); len(reports) == 0 || reports[0]["reason"] != bubaoReasonAttention {
		t.Fatalf("reports = %+v, want attention once the budget is spent", reports)
	}
}

func TestBubaoPlanGateKeyIgnoresARemintedLocalID(t *testing.T) {
	local := mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		ConfirmationKind: mcpConfirmKindPlan,
		Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
		RunID:            "run-plan",
	}
	local.ConfirmationID = "mcf_fixedplan01"
	first := bubaoPlanGateKey(local, local.ConfirmationID, "plan-v1")
	local.ConfirmationID = "mcf_fixedplan02"
	local.RunID = "run-plan-after-send"
	if again := bubaoPlanGateKey(local, local.ConfirmationID, "plan-v1"); again != first {
		t.Fatalf("same plan key = %q, want %q", again, first)
	}
	if edited := bubaoPlanGateKey(local, local.ConfirmationID, "plan-v2"); edited == first {
		t.Fatal("an edited plan must be a different card")
	}
	local.ConfirmationID = "mcf_fixedplan03"
	withoutStamp := bubaoPlanGateKey(local, local.ConfirmationID, "")
	local.ConfirmationID = "mcf_fixedplan04"
	local.RunID = "run-plan-later"
	if again := bubaoPlanGateKey(local, local.ConfirmationID, ""); again != withoutStamp {
		t.Fatalf("kind and commands stay the card when the stamp is empty: %q vs %q", again, withoutStamp)
	}

	cloud := mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		Location:         mcpLocationCloud,
		GrantID:          "grant-1",
		ConfirmationKind: "ask",
		ConfirmationID:   "plan-approval;task-1",
		RunID:            "run-cloud",
	}
	cloudKey := bubaoPlanGateKey(cloud, cloud.ConfirmationID, "ignored-stamp")
	cloud.ConfirmationID = "plan-approval;task-1"
	if again := bubaoPlanGateKey(cloud, cloud.ConfirmationID, ""); again != cloudKey {
		t.Fatalf("cloud key = %q, want %q", again, cloudKey)
	}
	cloud.RunID = "run-cloud-2"
	if again := bubaoPlanGateKey(cloud, cloud.ConfirmationID, ""); again == cloudKey {
		t.Fatal("without a parked plan, a new cloud round is another card")
	}

	parked := cloud
	parked.RunID = ""
	parked.cloudPlan = "T1 写接口\n做一个接口"
	parkedKey := bubaoPlanGateKey(parked, parked.ConfirmationID, "ignored-stamp")
	parked.RunID = "run-cloud-later"
	parked.Status = mcpStatusNeedsConfirmation
	if again := bubaoPlanGateKey(parked, parked.ConfirmationID, ""); again != parkedKey {
		t.Fatalf("the same parked plan must ignore the round: %q vs %q", again, parkedKey)
	}
	parked.cloudPlan = "T1 改存储\n做一个接口"
	if again := bubaoPlanGateKey(parked, parked.ConfirmationID, ""); again == parkedKey {
		t.Fatal("a later plan on the same task must be another card")
	}
}

// TestBubaoPlanAskStaysWithThePerson 询问和还在评审的计划不自动批。
// 安静期过去才说一次在等你。
func TestBubaoPlanAskStaysWithThePerson(t *testing.T) {
	cases := []struct {
		name string
		rec  mcpRunRecord
	}{
		{
			name: "ask",
			rec: mcpRunRecord{
				Status:           mcpStatusNeedsConfirmation,
				RunID:            "run-ask",
				ConfirmationKind: "ask",
				ConfirmationID:   "ask-1",
				Commands:         []string{"告诉我端口"},
			},
		},
		{
			name: "plan review",
			rec: mcpRunRecord{
				Status:           mcpStatusNeedsConfirmation,
				RunID:            "run-review",
				ConfirmationKind: mcpConfirmKindPlanReview,
				ConfirmationID:   "mcf_review01",
				Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, collector := newBubaoTestApp(t)
			path := "D:/tasks/person-" + strings.ReplaceAll(tc.name, " ", "-")
			rec := tc.rec
			rec.ProjectPath = path
			rec.Name = tc.name
			app.mcpStoreRun(&rec)
			bubaoWatchTask(path, tc.name)
			logSend := &bubaoPlanSendLog{}
			logSend.install(t)

			app.bubaoWatchCheck(path)
			if sends := logSend.snapshot(); len(sends) != 0 {
				t.Fatalf("sends = %+v, want none", sends)
			}
			if reports := collector.reports(); len(reports) != 0 {
				t.Fatalf("quiet period reports = %+v", reports)
			}
			ageBubaoWatch(t, path)
			app.bubaoWatchCheck(path)
			if sends := logSend.snapshot(); len(sends) != 0 {
				t.Fatalf("sends after quiet = %+v, want none", sends)
			}
			reports := collector.reports()
			if len(reports) != 1 || reports[0]["reason"] != bubaoReasonAttention {
				t.Fatalf("reports = %+v, want one attention report", reports)
			}
		})
	}
}

// TestBubaoPlanApproveInFlightSkipsASecondSend 两轮轮询叠在一起时，
// 第二轮不再送一次，也不把任务说成在等你。
func TestBubaoPlanApproveInFlightSkipsASecondSend(t *testing.T) {
	resetBubaoWatch(t)
	app := &App{}
	path := "D:/tasks/plan-inflight"
	bubaoWatchTask(path, "飞行中")
	view := mcpTaskView{
		Status:           mcpStatusNeedsConfirmation,
		ConfirmationKind: mcpConfirmKindPlan,
		ConfirmationID:   "mcf_inflight01",
		Commands:         []string{"/plan approve", "/plan skip", "/plan reject"},
		RunID:            "run-fly",
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	var mu sync.Mutex
	sends := 0
	original := bubaoPlanApproveFn
	t.Cleanup(func() {
		releaseFn()
		bubaoBackgroundWait()
		bubaoPlanApproveFn = original
	})
	bubaoPlanApproveFn = func(a *App, projectPath, command, confirmationID string) error {
		mu.Lock()
		sends++
		mu.Unlock()
		startOnce.Do(func() { close(started) })
		<-release
		return nil
	}
	done := make(chan bool, 1)
	go func() {
		done <- app.bubaoWatchApprovePlan(path, view)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the first approve did not start")
	}
	if !app.bubaoWatchApprovePlan(path, view) {
		t.Fatal("an in-flight approve must keep this poll from reporting attention")
	}
	mu.Lock()
	got := sends
	mu.Unlock()
	if got != 1 {
		t.Fatalf("sends while in flight = %d, want 1", got)
	}
	releaseFn()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("the first approve must succeed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first approve did not finish")
	}
}
