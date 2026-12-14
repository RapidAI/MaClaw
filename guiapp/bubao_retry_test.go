package guiapp

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝的异常失败重试。
//
// 任务失败或停滞之后，布宝自己再试几轮；次数用完仍然不成，才向用户报告并
// 请用户亲自接管。测试把裁判和送命令都替掉，所以这里不碰模型、不碰真的
// 任务，只钉住四件事：什么时候重试、同一轮只发一次、命令送不出去怎么算、
// 什么时候请用户接管。

// stubBubaoRetryLimit 换掉这一档测试里的重试上限。
func stubBubaoRetryLimit(t *testing.T, limit int) {
	t.Helper()
	original := bubaoRetryLimitFn
	t.Cleanup(func() {
		bubaoBackgroundWait()
		bubaoRetryLimitFn = original
	})
	bubaoRetryLimitFn = func(a *App) int { return limit }
}

// waitForBubaoRetries 等重试轮次记上。命令是在别的 goroutine 里送的，测试
// 不能假设它已经结束。
func waitForBubaoRetries(t *testing.T, path string, want int, within time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if bubaoWatchRetries(path) == want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// TestBubaoWatchRetryRetriesAFailedTaskWithoutAGoal 没有记下用户的要求也能
// 重试：没有尺子照样可以让任务带着失败原因再跑一遍，比干等着强。
func TestBubaoWatchRetryRetriesAFailedTaskWithoutAGoal(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/nogoal-fail"
	registerBubaoTask(t, app, path, "没有要求的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			t.Errorf("a task without a recorded requirement has nothing to be judged")
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case command := <-sent:
		if !strings.Contains(command, "编译失败") {
			t.Fatalf("the retry command must carry the failure: %q", command)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never retried the failed task")
	}
	if !waitForBubaoRetries(t, path, 1, 3*time.Second) {
		t.Fatalf("retries = %d, want 1", bubaoWatchRetries(path))
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("an intermediate retry is not news: %v", reports)
	}
}

// TestBubaoWatchRetrySendsOneCommandPerRound 轮询每十秒一次：同一轮不能发
// 两条命令，否则一次失败会变成一串命令。
func TestBubaoWatchRetrySendsOneCommandPerRound(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/one-per-round"
	registerBubaoTask(t, app, path, "只重试一次的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never retried the failed task")
	}
	if !waitForBubaoRetries(t, path, 1, 3*time.Second) {
		t.Fatalf("retries = %d, want 1", bubaoWatchRetries(path))
	}

	// 同一轮再问一次：不能再发一条命令，也不能把失败报出去。
	app.bubaoWatchCheck(path)
	select {
	case command := <-sent:
		t.Fatalf("the same round must not be retried twice: %q", command)
	case <-time.After(300 * time.Millisecond):
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("the watcher must stay quiet: %v", reports)
	}
}

// TestBubaoWatchRetryAsksForTakeoverWhenTheLimitIsUsedUp 次数用完仍然不成：
// 报告问题，并且请用户亲自接管。
func TestBubaoWatchRetryAsksForTakeoverWhenTheLimitIsUsedUp(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 1)
	path := "D:/tasks/takeover"
	registerBubaoTask(t, app, path, "接管的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never retried the failed task")
	}
	if !waitForBubaoRetries(t, path, 1, 3*time.Second) {
		t.Fatalf("retries = %d, want 1", bubaoWatchRetries(path))
	}
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("an intermediate retry is not news: %v", reports)
	}

	// 下一轮又失败：次数用完了，请用户亲自接管。
	view := mcpTaskView{
		ProjectPath: path,
		Name:        "接管的活",
		Status:      mcpStatusFailed,
		RunID:       "run-2",
		Error:       "还是编译失败",
	}
	if !app.bubaoWatchRetry(path, view, bubaoReasonFailed) {
		t.Fatal("the watcher must own the round when it asks for a takeover")
	}
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %v, want one takeover report", reports)
	}
	payload := reports[0]
	if payload["reason"] != bubaoReasonTakeover {
		t.Fatalf("reason = %v, want %q", payload["reason"], bubaoReasonTakeover)
	}
	if payload["attempts"] != 1 {
		t.Fatalf("attempts = %v, want 1", payload["attempts"])
	}
	if payload["text"] != "还是编译失败" {
		t.Fatalf("text = %v, want the failure reason", payload["text"])
	}
}

// TestBubaoWatchRetryIsOffWhenTheLimitIsZero 用户把自动重试关了：失败直接说
// 清楚，不替他做主。
func TestBubaoWatchRetryIsOffWhenTheLimitIsZero(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 0)
	path := "D:/tasks/no-retry"
	registerBubaoTask(t, app, path, "不重试的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case command := <-sent:
		t.Fatalf("no command may go out when the retry limit is 0: %q", command)
	case <-time.After(300 * time.Millisecond):
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonFailed {
		t.Fatalf("reports = %v, want one plain failure report", reports)
	}
}

// TestBubaoWatchRetryFallsBackWhenTheJudgeIsDown 裁判自己坏了不等于放弃：
// 换成那句固定的话，照样让任务再跑一遍。
func TestBubaoWatchRetryFallsBackWhenTheJudgeIsDown(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/judge-down"
	registerBubaoTask(t, app, path, "裁判坏了的活", "把周报整理出来", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, errors.New("the judge is down")
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case command := <-sent:
		if !strings.Contains(command, "编译失败") {
			t.Fatalf("the fixed command must carry the failure: %q", command)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher gave up instead of retrying with the fixed command")
	}
}

// TestBubaoWatchRetryUsesTheJudgesCommandWhenAGoalIsRecorded 记下了用户的要求
// 就用裁判写的那条命令：它知道用户到底要什么。
func TestBubaoWatchRetryUsesTheJudgesCommandWhenAGoalIsRecorded(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/judged-retry"
	registerBubaoTask(t, app, path, "有要求的活", "把周报整理出来", mcpStatusFailed, "run-1", "", "编译失败")
	seen := make(chan bubaoImproveRequest, 1)
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			seen <- req
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "编译没过",
				Command:   "先看看数据目录在哪",
				Summary:   "我换了条路",
			}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case req := <-seen:
		if !req.Failed {
			t.Fatal("a failed round is a failed round")
		}
		if req.Goal != "把周报整理出来" {
			t.Fatalf("goal = %q", req.Goal)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never judged the failed round")
	}
	select {
	case command := <-sent:
		if command != "先看看数据目录在哪" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never sent the judge's retry command")
	}
}

// TestBubaoWatchRetryDoesNotCountACommandThatFailedToGoOut 命令没送出去就不算
// 一轮：次数是给用户看的账，不能凭空多一笔。但失败还是要让用户知道。
func TestBubaoWatchRetryDoesNotCountACommandThatFailedToGoOut(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/send-fails"
	registerBubaoTask(t, app, path, "送不出去的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			return errors.New("the task is gone")
		})

	app.bubaoWatchCheck(path)
	reports := waitForBubaoReports(t, collector, 1, 3*time.Second)
	if len(reports) != 1 {
		t.Fatalf("reports = %v, want the failure to be reported", reports)
	}
	if reports[0]["reason"] != bubaoReasonFailed {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonFailed)
	}
	if attempts := bubaoWatchRetries(path); attempts != 0 {
		t.Fatalf("retries = %d, want 0: a command that never went out is not a round", attempts)
	}
}

// TestBubaoWatchResetRetriesForgetsTheFailureStreak 跑成了：这一串失败就过去
// 了，下一次失败从头算。
func TestBubaoWatchResetRetriesForgetsTheFailureStreak(t *testing.T) {
	resetBubaoWatch(t)
	path := "D:/tasks/reset"
	bubaoWatchTask(path, "跑成的活")
	bubaoWatchFinishRetry(path, true, bubaoWatchRetryEpoch(path))
	if attempts := bubaoWatchRetries(path); attempts != 1 {
		t.Fatalf("retries = %d, want 1", attempts)
	}
	bubaoWatchResetRetries(path)
	if attempts := bubaoWatchRetries(path); attempts != 0 {
		t.Fatalf("retries = %d, want 0 after the task got there", attempts)
	}
}

// TestBubaoWatchFinishRetryIgnoresAnAttemptFromAResetStreak 重试在途的时候
// 任务跑成了：这一笔属于已经作废的那一串失败，不能算进新的账里 —— 用户
// 看到的「我重试了 N 次」必须是这一串失败自己的账。
func TestBubaoWatchFinishRetryIgnoresAnAttemptFromAResetStreak(t *testing.T) {
	resetBubaoWatch(t)
	path := "D:/tasks/stale-retry"
	bubaoWatchTask(path, "跑成的活")
	epoch := bubaoWatchRetryEpoch(path)
	// 任务在重试还在路上的时候跑成了：这一串失败作废。
	bubaoWatchResetRetries(path)
	bubaoWatchFinishRetry(path, true, epoch)
	if attempts := bubaoWatchRetries(path); attempts != 0 {
		t.Fatalf("retries = %d, want 0: a retry from a reset streak is not a round of the new one", attempts)
	}
}

// TestBubaoRetryLimitReadsTheConfiguredLimit 上限从设置里来：没设置用默认值，
// 显式设成 0 是不重试。
func TestBubaoRetryLimitReadsTheConfiguredLimit(t *testing.T) {
	if got := corelib.BubaoRetryLimitValue(corelib.AppConfig{}); got != corelib.DefaultBubaoRetryLimit {
		t.Fatalf("default limit = %d, want %d", got, corelib.DefaultBubaoRetryLimit)
	}
	zero := 0
	if got := corelib.BubaoRetryLimitValue(corelib.AppConfig{BubaoRetryLimit: &zero}); got != 0 {
		t.Fatalf("an explicit 0 must stay 0, got %d", got)
	}
	three := 3
	if got := corelib.BubaoRetryLimitValue(corelib.AppConfig{BubaoRetryLimit: &three}); got != 3 {
		t.Fatalf("limit = %d, want 3", got)
	}
}

// TestSettingsTabExposesTheBubaoRetryLimit 设置里的布宝页要能读到重试上限。
func TestSettingsTabExposesTheBubaoRetryLimit(t *testing.T) {
	keys, ok := settingsTabFieldKeys["bubao"]
	if !ok {
		t.Fatal("the bubao settings tab must ask for its own config fields")
	}
	found := false
	for _, key := range keys {
		if key == "bubao_retry_limit" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the bubao tab must read bubao_retry_limit, got %v", keys)
	}
	for _, missing := range validateSettingsTabFieldKeys() {
		if missing == "bubao.bubao_retry_limit" {
			t.Fatalf("%s is not an AppConfig field", missing)
		}
	}
}

// TestBubaoReportBodyShowsTheFailureForATakeover 接管报告要带着失败的原因：
// 用户要接手，得先看见是什么坏了。
func TestBubaoReportBodyShowsTheFailureForATakeover(t *testing.T) {
	view := mcpTaskView{Status: mcpStatusFailed, Error: "编译失败"}
	if body := bubaoReportBody(nil, view, bubaoReasonTakeover); body != "编译失败" {
		t.Fatalf("body = %q, want the failure reason", body)
	}
	if label := bubaoReportBodyLabel(bubaoReasonTakeover); label == "任务的结果" {
		t.Fatalf("the takeover report must not call a failure a result: %q", label)
	}
	if brief := bubaoReportConclusionBrief(bubaoReasonTakeover); brief == "" {
		t.Fatal("the takeover report needs a brief")
	}
}

// TestBubaoWatchRetryDoesNotStaySilentWhenTheSameFailureSticks 同一处失败反复
// 出现时，宽限期内不再发命令，但沉默必须有尽头：预算会再花一次。
func TestBubaoWatchRetryDoesNotStaySilentWhenTheSameFailureSticks(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 2)
	path := "D:/tasks/stuck"
	registerBubaoTask(t, app, path, "卡住的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 8)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never retried the failed task")
	}
	if !waitForBubaoRetries(t, path, 1, 3*time.Second) {
		t.Fatalf("retries = %d, want 1", bubaoWatchRetries(path))
	}

	// 宽限期内：同一处失败不再发命令。
	for i := 0; i < bubaoRetryGracePolls; i++ {
		app.bubaoWatchCheck(path)
		time.Sleep(30 * time.Millisecond)
	}
	select {
	case command := <-sent:
		t.Fatalf("the same failure must not be retried inside the grace: %q", command)
	case <-time.After(200 * time.Millisecond):
	}

	// 宽限期过了：再花一次预算。沉默到此为止。
	for i := 0; i < bubaoRetryGracePolls+2; i++ {
		app.bubaoWatchCheck(path)
		time.Sleep(30 * time.Millisecond)
	}
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("a stuck failure must not stay silent: the budget is spent again")
	}
	if !waitForBubaoRetries(t, path, 2, 3*time.Second) {
		t.Fatalf("retries = %d, want 2", bubaoWatchRetries(path))
	}
}

// TestBubaoWatchRetryAsksForTakeoverWhenTheBudgetIsSpent 预算用完了就报告问题
// 并请用户接管——哪怕失败还停在同一轮。
func TestBubaoWatchRetryAsksForTakeoverWhenTheBudgetIsSpent(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	stubBubaoRetryLimit(t, 1)
	path := "D:/tasks/takeover-stuck"
	registerBubaoTask(t, app, path, "接管的活", "", mcpStatusFailed, "run-1", "", "编译失败")
	sent := make(chan string, 8)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})

	app.bubaoWatchCheck(path)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never retried the failed task")
	}
	if !waitForBubaoRetries(t, path, 1, 3*time.Second) {
		t.Fatalf("retries = %d, want 1", bubaoWatchRetries(path))
	}

	// 同一轮又失败：预算用完了，请用户接管。
	app.bubaoWatchCheck(path)
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonTakeover {
		t.Fatalf("reports = %v, want one takeover report", reports)
	}
	if reports[0]["attempts"] != 1 {
		t.Fatalf("attempts = %v, want 1", reports[0]["attempts"])
	}
}
