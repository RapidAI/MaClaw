package guiapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝的任务自我改进。
//
// 改进是布宝自己的活：结果不满足用户当初的要求时，它自己判断、自己下一条
// 改进命令、让任务再跑一遍。测试把判断和送命令都替掉，所以这里不碰模型、
// 不碰真的任务，只钉住三件事：什么时候动手、动手几轮、试完了怎么报告。

// bubaoEventCollector 收集 watcher 推给前端的事件。
//
// 富汇报（bubao_report.go）在自己的 goroutine 里补发一条同名事件，所以收集
// 器用锁保护，并且把普通汇报和富汇报分开数：一条任务一轮只应该有一条普通
// 汇报，富汇报是同一件事的补充，不是第二条消息。
type bubaoEventCollector struct {
	mu       sync.Mutex
	payloads []map[string]any
}

func (c *bubaoEventCollector) add(payload map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.payloads = append(c.payloads, payload)
}

// reports 返回普通汇报（不带 enriched 标记的那一条）。
func (c *bubaoEventCollector) reports() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []map[string]any
	for _, payload := range c.payloads {
		if enriched, _ := payload["enriched"].(bool); enriched {
			continue
		}
		out = append(out, payload)
	}
	return out
}

// newBubaoTestApp 造一个只够跑 watcher 的 App。
//
// 空的 home 有两个用处：读不到任何 provider，汇报里的模型调用因此不会真的
// 发出去；数据目录落在临时目录里，测试不会碰到用户自己的任务记录。
//
// 富汇报要读会话历史，裸 App 服务不了——真读的话它会把整套交互基建（模型、
// embedding）在测试里拉起来。所以这里让它读不到东西。
func newBubaoTestApp(t *testing.T) (*App, *bubaoEventCollector) {
	t.Helper()
	resetBubaoWatch(t)
	app := &App{}
	app.testHomeDir = t.TempDir()
	collector := &bubaoEventCollector{}
	app.testEmit = func(name string, data ...interface{}) {
		if name != EventBubaoTaskStatus || len(data) == 0 {
			return
		}
		payload, ok := data[0].(map[string]any)
		if !ok {
			return
		}
		collector.add(payload)
	}
	// 富汇报不在单元测试里跑：它读会话记忆，裸 App 会在测试里把整套
	// 交互基建（模型、embedding、sqlite）拉起来，测试早就结束了它还在写
	// 临时目录。
	originalReport := bubaoReportEnabled
	bubaoReportEnabled = func(a *App) bool { return false }
	t.Cleanup(func() {
		// 换回替身之前要等后台 goroutine 跑完：它读的就是这个变量（§19.66）。
		bubaoBackgroundWait()
		bubaoReportEnabled = originalReport
	})
	// 第二道闸：会话记忆裸 App 服务不了，让它读不到东西。
	originalHistory := bubaoReportHistoryFunc
	bubaoReportHistoryFunc = func(a *App, path string) []ProjectConversationHistoryItem { return nil }
	t.Cleanup(func() {
		bubaoBackgroundWait()
		bubaoReportHistoryFunc = originalHistory
	})
	// 重试上限钉成默认值：单元测试不读用户真实的配置文件。要试别的上限，
	// 用 stubBubaoRetryLimit 自己换。
	originalLimit := bubaoRetryLimitFn
	bubaoRetryLimitFn = func(a *App) int { return corelib.DefaultBubaoRetryLimit }
	t.Cleanup(func() {
		bubaoBackgroundWait()
		bubaoRetryLimitFn = originalLimit
	})
	return app, collector
}

// stubBubaoImprove 把判断和送命令都替掉。
func stubBubaoImprove(t *testing.T, judge func(req bubaoImproveRequest) (bubaoImproveVerdict, error), send func(path, command string) error) {
	t.Helper()
	originalJudge := bubaoImproveJudgeFn
	originalSend := bubaoImproveSendFn
	t.Cleanup(func() {
		// 判定 goroutine 读的就是这两个变量：换回去之前要等它跑完（§19.66）。
		bubaoBackgroundWait()
		bubaoImproveJudgeFn = originalJudge
		bubaoImproveSendFn = originalSend
	})
	bubaoImproveJudgeFn = func(a *App, ctx context.Context, req bubaoImproveRequest) (bubaoImproveVerdict, error) {
		return judge(req)
	}
	bubaoImproveSendFn = func(a *App, path, command string) error {
		return send(path, command)
	}
}

// registerBubaoTask 登记一项被观察的任务，并记下用户当初的要求。
func registerBubaoTask(t *testing.T, app *App, path, name, goal, status, runID, text, taskErr string) {
	t.Helper()
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        name,
		Status:      status,
		RunID:       runID,
		Text:        text,
		Error:       taskErr,
	})
	bubaoWatchTask(path, name)
	if goal != "" {
		bubaoWatchGoal(path, goal)
	}
}

// waitForBubaoAttempts 等改进轮次记上。判断在别的 goroutine 里跑，测试不能
// 假设它已经结束。
func waitForBubaoAttempts(t *testing.T, path string, want int, within time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if bubaoWatchAttempts(path) == want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// TestParseBubaoImproveVerdictReadsTheJudge 裁判的 JSON 要读得对：差在哪、
// 下一条命令是什么、给用户的一句话。
func TestParseBubaoImproveVerdictReadsTheJudge(t *testing.T) {
	raw := `{"satisfied": false, "gap": "指标只到 85%", "command": "把并发调到 16 再跑一遍", "summary": "我把并发调大了"}`
	verdict, err := parseBubaoImproveVerdict(raw, false)
	if err != nil {
		t.Fatalf("verdict: %v", err)
	}
	if verdict.Satisfied {
		t.Fatal("a result that falls short is not satisfied")
	}
	if verdict.Gap != "指标只到 85%" {
		t.Fatalf("gap = %q", verdict.Gap)
	}
	if verdict.Command != "把并发调到 16 再跑一遍" {
		t.Fatalf("command = %q", verdict.Command)
	}
	if verdict.Summary != "我把并发调大了" {
		t.Fatalf("summary = %q", verdict.Summary)
	}
}

// TestParseBubaoImproveVerdictTreatsAFailureAsUnsatisfied 失败永远不是达标：
// 裁判说达标也不算。
func TestParseBubaoImproveVerdictTreatsAFailureAsUnsatisfied(t *testing.T) {
	verdict, err := parseBubaoImproveVerdict(`{"satisfied": true, "summary": "应该没问题"}`, true)
	if err != nil {
		t.Fatalf("verdict: %v", err)
	}
	if verdict.Satisfied {
		t.Fatal("a failed round is never satisfied")
	}
}

// TestParseBubaoImproveVerdictRejectsAnAnswerWithoutJSON 读不出 JSON 就老实
// 报错：不能猜一个结论出来。
func TestParseBubaoImproveVerdictRejectsAnAnswerWithoutJSON(t *testing.T) {
	if _, err := parseBubaoImproveVerdict("我觉得还行吧", false); err == nil {
		t.Fatal("an answer without JSON must be an error")
	}
}

// TestBubaoJudgeAndImproveSendsABetterCommandAndSaysItIsTryingAgain 结果不
// 达标时布宝自己下一条更好的命令，并让任务再跑一遍——这一轮要说一声：用户
// 不用一直盯着，但要知道布宝在改。
func TestBubaoJudgeAndImproveSendsABetterCommandAndSaysItIsTryingAgain(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/perf"
	registerBubaoTask(t, app, path, "性能任务", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			if req.Goal != "性能指标要达到 90%" {
				t.Errorf("goal = %q", req.Goal)
			}
			if req.Failed {
				t.Errorf("a completed round is not a failed one")
			}
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我把并发调大了",
			}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})
	view := mcpTaskView{ProjectPath: path, Name: "性能任务", Status: mcpStatusCompleted, RunID: "run-1", Text: "吞吐 85%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	select {
	case command := <-sent:
		if command != "把并发调到 16 再跑一遍" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the improvement command never went out")
	}
	if attempts := bubaoWatchAttempts(path); attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
	// 这一轮要说一声：布宝在让它重跑，用户得知道。
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one improving report", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonImproving {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonImproving)
	}
	if gap, _ := reports[0]["gap"].(string); gap != "吞吐只到 85%" {
		t.Fatalf("gap = %v, want what is missing", reports[0]["gap"])
	}
	if next, _ := reports[0]["next_step"].(string); next != "把并发调到 16 再跑一遍" {
		t.Fatalf("next_step = %v, want what 布宝 is about to make the task do", reports[0]["next_step"])
	}
	if attempts, _ := reports[0]["attempts"].(int); attempts != 1 {
		t.Fatalf("attempts = %v, want 1", reports[0]["attempts"])
	}
}

// TestBubaoJudgeAndImproveMarksACutNextStep 太长的命令要标出被裁了：直接切
// 一刀，用户看到的是半句话，还以为命令就那么长。
func TestBubaoJudgeAndImproveMarksACutNextStep(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/long-command"
	registerBubaoTask(t, app, path, "长命令的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	long := strings.Repeat("很长的改进说明", 40)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   long,
				Summary:   "我改了",
			}, nil
		},
		func(p, command string) error { return nil })
	view := mcpTaskView{ProjectPath: path, Name: "长命令的活", Status: mcpStatusCompleted, RunID: "run-1", Text: "吞吐 85%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one improving report", len(reports))
	}
	next, _ := reports[0]["next_step"].(string)
	if !strings.HasSuffix(next, "…") {
		t.Fatalf("next_step = %q, want the cut marked", next)
	}
	if len([]rune(next)) > bubaoImproveNextStepMaxRunes+1 {
		t.Fatalf("next_step is %d runes, want it bounded", len([]rune(next)))
	}
}

// TestBubaoJudgeAndImproveDoesNotSayItIsTryingAgainTwiceForTheSameRound 同一轮
// 只说一次：轮询可能落在改进命令发出后、任务状态翻成 running 之前的那一小
// 会儿，那一眼不该变成第二句「我在改」。
func TestBubaoJudgeAndImproveDoesNotSayItIsTryingAgainTwiceForTheSameRound(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/said-twice"
	registerBubaoTask(t, app, path, "说两遍的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我把并发调大了",
			}, nil
		},
		func(p, command string) error { return nil })
	view := mcpTaskView{ProjectPath: path, Name: "说两遍的活", Status: mcpStatusCompleted, RunID: "run-1", Text: "吞吐 85%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one improving report for the same round", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonImproving {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonImproving)
	}
}

// TestBubaoJudgeAndImproveReportsTheResultWhenTheJudgeFails 判断不了的时候
// 不能让用户什么都听不到：任务跑完了就是跑完了，照实汇报。
func TestBubaoJudgeAndImproveReportsTheResultWhenTheJudgeFails(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/judgeless"
	registerBubaoTask(t, app, path, "判不了的活", "把周报整理出来", mcpStatusCompleted, "run-1", "周报写好了", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{}, errors.New("模型没答上来")
		},
		func(p, command string) error {
			t.Errorf("no command may go out when the judge failed")
			return nil
		})
	view := mcpTaskView{ProjectPath: path, Name: "判不了的活", Status: mcpStatusCompleted, RunID: "run-1", Text: "周报写好了"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("the user must still hear the result, got %d reports", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonCompleted {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonCompleted)
	}
}

// TestBubaoJudgeAndImproveReportsUnimprovableAfterTheRoundsRunOut 试完了还是
// 不行：诚实报告结果与改不动的原因，不再偷偷试。
func TestBubaoJudgeAndImproveReportsUnimprovableAfterTheRoundsRunOut(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/stubborn"
	registerBubaoTask(t, app, path, "改不动的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	for i := 0; i < bubaoImproveMaxRounds; i++ {
		bubaoWatchRecordAttempt(path, bubaoImproveVerdict{Summary: fmt.Sprintf("第 %d 次", i+1)})
	}
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "并发调到 32 也只有 85%",
				Command:   "再试一次",
				Summary:   "还是没到",
			}, nil
		},
		func(p, command string) error {
			t.Errorf("the rounds are used up, no command may go out")
			return nil
		})
	view := mcpTaskView{ProjectPath: path, Name: "改不动的活", Status: mcpStatusCompleted, RunID: "run-1", Text: "吞吐 85%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one honest report", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonUnimprovable {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonUnimprovable)
	}
	attempts, ok := reports[0]["attempts"].(int)
	if !ok || attempts != bubaoImproveMaxRounds {
		t.Fatalf("attempts = %v, want %d", reports[0]["attempts"], bubaoImproveMaxRounds)
	}
	if gap, _ := reports[0]["gap"].(string); gap != "并发调到 32 也只有 85%" {
		t.Fatalf("gap = %v", reports[0]["gap"])
	}
}

// TestBubaoJudgeAndImproveReportsImprovedAfterTheRetryWorks 改过之后达标了：
// 告诉用户改了什么、效果好了。
func TestBubaoJudgeAndImproveReportsImprovedAfterTheRetryWorks(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/improved"
	registerBubaoTask(t, app, path, "改好了的活", "性能指标要达到 90%", mcpStatusCompleted, "run-2", "吞吐 93%", "")
	bubaoWatchRecordAttempt(path, bubaoImproveVerdict{Summary: "我把并发调大了"})
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			if req.Attempts != 1 {
				t.Errorf("attempts = %d, want 1", req.Attempts)
			}
			return bubaoImproveVerdict{Satisfied: true, Summary: "这次到了"}, nil
		},
		func(p, command string) error {
			t.Errorf("a satisfied result needs no command")
			return nil
		})
	view := mcpTaskView{ProjectPath: path, Name: "改好了的活", Status: mcpStatusCompleted, RunID: "run-2", Text: "吞吐 93%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	reports := collector.reports()
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one report", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonImproved {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonImproved)
	}
	if summary, _ := reports[0]["summary"].(string); summary != "我把并发调大了" {
		t.Fatalf("summary = %v, want what changed", reports[0]["summary"])
	}
}

// TestBubaoJudgeAndImproveDoesNotCountACommandThatFailedToGoOut 命令没送出去
// 就不算一次改进：否则「试了 N 次」是假的。
func TestBubaoJudgeAndImproveDoesNotCountACommandThatFailedToGoOut(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/unsent"
	registerBubaoTask(t, app, path, "送不出去的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我改了并发",
			}, nil
		},
		func(p, command string) error {
			return errors.New("任务不接这条命令")
		})
	view := mcpTaskView{ProjectPath: path, Name: "送不出去的活", Status: mcpStatusCompleted, RunID: "run-1", Text: "吞吐 85%"}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonCompleted)
	if attempts := bubaoWatchAttempts(path); attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonUnimprovable {
		t.Fatalf("reports = %v, want one unimprovable report", reports)
	}
}

// TestBubaoWatchCheckJudgesATaskThatFallsShort watcher 自己会发现结果不达标，
// 自己改进，用户不用盯着。
func TestBubaoWatchCheckJudgesATaskThatFallsShort(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/judged"
	registerBubaoTask(t, app, path, "要判的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我把并发调大了",
			}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})
	app.bubaoWatchCheck(path)
	select {
	case command := <-sent:
		if command != "把并发调到 16 再跑一遍" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never sent an improvement command")
	}
	if !waitForBubaoAttempts(t, path, 1, 3*time.Second) {
		t.Fatalf("attempts = %d, want 1", bubaoWatchAttempts(path))
	}
	// 这一轮要说一声：布宝在让它重跑，用户得知道。
	reports := waitForBubaoReports(t, collector, 1, 5*time.Second)
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one improving report", len(reports))
	}
	if reports[0]["reason"] != bubaoReasonImproving {
		t.Fatalf("reason = %v, want %q", reports[0]["reason"], bubaoReasonImproving)
	}
}

// TestBubaoWatchCheckSkipsTheJudgeWithoutARecordedGoal 没有记下用户的要求
// 就没有什么可比：没有可比就不判断，任务照常汇报。
func TestBubaoWatchCheckSkipsTheJudgeWithoutARecordedGoal(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/nogoal"
	registerBubaoTask(t, app, path, "没有要求的活", "", mcpStatusCompleted, "run-1", "做完了", "")
	judged := make(chan struct{}, 1)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			judged <- struct{}{}
			return bubaoImproveVerdict{Satisfied: true}, nil
		},
		func(p, command string) error { return nil })
	app.bubaoWatchCheck(path)
	select {
	case <-judged:
		t.Fatal("a task without a recorded requirement has nothing to be measured against")
	default:
	}
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonCompleted {
		t.Fatalf("reports = %v, want one plain completion report", reports)
	}
}

// TestBubaoWatchCheckJudgesAStalledRound 停滞也是没达标：它没有结果，改进
// 命令比干看着强。
func TestBubaoWatchCheckJudgesAStalledRound(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/stalled"
	registerBubaoTask(t, app, path, "卡住的活", "把周报整理出来", mcpStatusFailed, "run-1", "", errMCPRunStalled.Error())
	seen := make(chan bubaoImproveRequest, 1)
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			seen <- req
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "卡住了",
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
			t.Fatal("a stalled round is a failed round")
		}
		if req.Goal != "把周报整理出来" {
			t.Fatalf("goal = %q", req.Goal)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never judged the stalled round")
	}
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never sent an improvement command for the stalled round")
	}
	// 停滞走的是失败自动重试那条路：重试的中间轮次照旧不汇报（重试次数
	// 用完才请用户接管），改进循环的「我在改」不在这儿。
	if reports := collector.reports(); len(reports) != 0 {
		t.Fatalf("a retried failure must stay quiet this round, got %v", reports)
	}
}

// TestBubaoImproveTaskSendsAnImprovementOnDemand 用户自己说「改进这个任务」
// 时，布宝照样自己判断、自己下一条命令。
func TestBubaoImproveTaskSendsAnImprovementOnDemand(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/manual"
	registerBubaoTask(t, app, path, "手动改进的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我把并发调大了",
			}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})
	outcome, err := app.BubaoImproveTask(path)
	if err != nil {
		t.Fatalf("improve: %v", err)
	}
	if outcome["sent"] != true {
		t.Fatalf("sent = %v, want true", outcome["sent"])
	}
	if outcome["command"] != "把并发调到 16 再跑一遍" {
		t.Fatalf("command = %v", outcome["command"])
	}
	select {
	case command := <-sent:
		if command != "把并发调到 16 再跑一遍" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the improvement command never went out")
	}
	if attempts := bubaoWatchAttempts(path); attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

// TestBubaoImproveTaskSaysItIsAlreadyGoodEnough 已经达标了就不用改：用户
// 要的是省注意力，不是多一次任务运行。
func TestBubaoImproveTaskSaysItIsAlreadyGoodEnough(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/goodenough"
	registerBubaoTask(t, app, path, "够好了的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 94%", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{Satisfied: true, Summary: "已经达标"}, nil
		},
		func(p, command string) error {
			t.Errorf("a satisfied task needs no command")
			return nil
		})
	outcome, err := app.BubaoImproveTask(path)
	if err != nil {
		t.Fatalf("improve: %v", err)
	}
	if outcome["sent"] != false {
		t.Fatalf("sent = %v, want false", outcome["sent"])
	}
	if outcome["satisfied"] != true {
		t.Fatalf("satisfied = %v, want true", outcome["satisfied"])
	}
	if attempts := bubaoWatchAttempts(path); attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
}

// TestBubaoImproveTaskNeedsATaskBubaoKnows 没有交待过的任务布宝改进不了：
// 它连用户当初的要求都没有。
func TestBubaoImproveTaskNeedsATaskBubaoKnows(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	if _, err := app.BubaoImproveTask("D:/tasks/unknown"); err == nil {
		t.Fatal("an unknown task must be refused")
	}
}

// TestBubaoImproveTaskNeedsARecordedRequirement 没有记下用户的要求就没有尺子，
// 没有尺子就没有「没达标」这回事。
func TestBubaoImproveTaskNeedsARecordedRequirement(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/nogoal-manual"
	registerBubaoTask(t, app, path, "没要求的活", "", mcpStatusCompleted, "run-1", "做完了", "")
	if _, err := app.BubaoImproveTask(path); err == nil {
		t.Fatal("without a recorded requirement there is nothing to compare against")
	}
}

// TestBubaoImproveTaskRefusesToJudgeARunningTask 还在跑的任务没有结果可改：
// 半截结果拿去和用户的要求比，比出来的结论是假的。
func TestBubaoImproveTaskRefusesToJudgeARunningTask(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/running"
	registerBubaoTask(t, app, path, "还在跑的活", "性能指标要达到 90%", mcpStatusRunning, "run-1", "跑到一半", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			t.Errorf("a running task must not be judged")
			return bubaoImproveVerdict{Satisfied: true}, nil
		},
		func(p, command string) error { return nil })
	if _, err := app.BubaoImproveTask(path); err == nil {
		t.Fatal("a running task has no result to improve yet")
	}
}

// waitForBubaoReports 等汇报落下来。判断在别的 goroutine 里跑，测试不能假设
// 它已经结束。
func waitForBubaoReports(t *testing.T, collector *bubaoEventCollector, want int, within time.Duration) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if reports := collector.reports(); len(reports) >= want {
			return reports
		}
		time.Sleep(10 * time.Millisecond)
	}
	return collector.reports()
}

// TestBubaoWatchCheckReportsTheImprovedResultWhenTheRunKeepsItsID 任务重跑
// 之后结果换了就该重新判：改进达标的汇报不能被吞掉。
func TestBubaoWatchCheckReportsTheImprovedResultWhenTheRunKeepsItsID(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/samerun"
	registerBubaoTask(t, app, path, "同轮改进的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			if req.Attempts == 0 {
				return bubaoImproveVerdict{
					Satisfied: false,
					Gap:       "吞吐只到 85%",
					Command:   "把并发调到 16 再跑一遍",
					Summary:   "我把并发调大了",
				}, nil
			}
			// 重跑之后的结果达标了。
			return bubaoImproveVerdict{Satisfied: true, Summary: "这次到了"}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})
	app.bubaoWatchCheck(path)
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher never sent an improvement command")
	}
	if !waitForBubaoAttempts(t, path, 1, 3*time.Second) {
		t.Fatalf("attempts = %d, want 1", bubaoWatchAttempts(path))
	}
	// 第一轮也要说话：布宝在让它重跑，用户得知道。
	reports := waitForBubaoReports(t, collector, 1, 5*time.Second)
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonImproving {
		t.Fatalf("reports = %v, want one improving report", reports)
	}
	// 任务重跑了，轮次标识没换，但结果换了。
	app.mcpStoreRun(&mcpRunRecord{
		ProjectPath: path,
		Name:        "同轮改进的活",
		Status:      mcpStatusCompleted,
		RunID:       "run-1",
		Text:        "吞吐 93%",
	})
	app.bubaoWatchCheck(path)
	reports = waitForBubaoReports(t, collector, 2, 5*time.Second)
	if len(reports) != 2 {
		t.Fatalf("reports = %d, want the improving report and the final one", len(reports))
	}
	if reports[1]["reason"] != bubaoReasonImproved {
		t.Fatalf("reason = %v, want %q", reports[1]["reason"], bubaoReasonImproved)
	}
}

// TestBubaoWatchCheckDoesNotRepeatTheReportForAnEmptyResult 结果是空的
// 也不能一轮报一次：同一个轮次、同一个结果，只说一次。
func TestBubaoWatchCheckDoesNotRepeatTheReportForAnEmptyResult(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/empty-result"
	registerBubaoTask(t, app, path, "空结果的活", "把周报整理出来", mcpStatusCompleted, "run-1", "", "")
	judged := make(chan struct{}, 8)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			judged <- struct{}{}
			return bubaoImproveVerdict{Satisfied: true, Summary: "这次到了"}, nil
		},
		func(p, command string) error { return nil })
	app.bubaoWatchCheck(path)
	reports := waitForBubaoReports(t, collector, 1, 5*time.Second)
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want one report", len(reports))
	}
	select {
	case <-judged:
	default:
	}
	app.bubaoWatchCheck(path)
	select {
	case <-judged:
		t.Fatal("an empty result must not be judged again")
	case <-time.After(300 * time.Millisecond):
	}
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("reports = %d, want the same report once", len(reports))
	}
}

// TestBubaoWatchCheckRejudgesAnUnchangedResultAfterAnImprovement 改进之后
// 任务又跑了一遍，结果还是一模一样：这一轮也要判、也要说话。用户等的是
// 「改好了」或「还是没行」，等来一片安静最糟。
func TestBubaoWatchCheckRejudgesAnUnchangedResultAfterAnImprovement(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/samerun-same-result"
	registerBubaoTask(t, app, path, "改不动的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "把并发调到 16 再跑一遍",
				Summary:   "我把并发调大了",
			}, nil
		},
		func(p, command string) error { return nil })
	// 第一轮：判完就改进，这一轮要说一声。
	app.bubaoWatchCheck(path)
	if !waitForBubaoAttempts(t, path, 1, 5*time.Second) {
		t.Fatalf("attempts = %d, want 1", bubaoWatchAttempts(path))
	}
	reports := waitForBubaoReports(t, collector, 1, 5*time.Second)
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonImproving {
		t.Fatalf("reports = %v, want one improving report", reports)
	}
	// 第二轮：轮次标识没换，结果也一模一样。任务真的又跑了一遍，这一轮
	// 必须再判一次。结果一模一样就不用再说第二句「我在改」——轮次用完
	// 时的终局汇报会说明试了几次。
	app.bubaoWatchCheck(path)
	if !waitForBubaoAttempts(t, path, 2, 5*time.Second) {
		t.Fatalf("attempts = %d, want the second round to be judged too", bubaoWatchAttempts(path))
	}
	// 第三轮：轮次用完了，要给用户一个说法。
	app.bubaoWatchCheck(path)
	reports = waitForBubaoReports(t, collector, 2, 5*time.Second)
	if len(reports) != 2 {
		t.Fatalf("reports = %d, want the improving report and the honest one after the rounds ran out", len(reports))
	}
	if reports[1]["reason"] != bubaoReasonUnimprovable {
		t.Fatalf("reason = %v, want %q", reports[1]["reason"], bubaoReasonUnimprovable)
	}
}

// TestBubaoWatchCheckStaysQuietWhenNothingChanged 没有改进在跑的时候，同一个
// 结果不判第二遍、也不报第二次：同一件事说两遍只是噪声。
func TestBubaoWatchCheckStaysQuietWhenNothingChanged(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/unchanged"
	registerBubaoTask(t, app, path, "一次就行的活", "把周报整理出来", mcpStatusCompleted, "run-1", "周报写好了", "")
	judged := make(chan struct{}, 8)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			judged <- struct{}{}
			return bubaoImproveVerdict{Satisfied: true, Summary: "这次到了"}, nil
		},
		func(p, command string) error { return nil })
	app.bubaoWatchCheck(path)
	reports := waitForBubaoReports(t, collector, 1, 5*time.Second)
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonCompleted {
		t.Fatalf("reports = %v, want one plain completion report", reports)
	}
	// 把第一轮那一次判读取走：下面要数的是「有没有再判一次」。
	select {
	case <-judged:
	default:
	}
	// 同一个轮次、同一个结果：不判第二遍，也不报第二次。
	app.bubaoWatchCheck(path)
	select {
	case <-judged:
		t.Fatal("the same result must not be judged twice")
	case <-time.After(300 * time.Millisecond):
	}
	if reports := collector.reports(); len(reports) != 1 {
		t.Fatalf("reports = %d, want the same report once", len(reports))
	}
}

// TestBubaoJudgeAndImproveReportsUnimprovableForAStalledRound 停滞的轮次也
// 走改进，但轮次用完了就诚实报告：不能悄悄再跑一遍。
func TestBubaoJudgeAndImproveReportsUnimprovableForAStalledRound(t *testing.T) {
	app, collector := newBubaoTestApp(t)
	path := "D:/tasks/stalled-unimprovable"
	registerBubaoTask(t, app, path, "卡住又改不动的活", "把周报整理出来", mcpStatusFailed, "run-1", "", errMCPRunStalled.Error())
	for i := 0; i < bubaoImproveMaxRounds; i++ {
		bubaoWatchRecordAttempt(path, bubaoImproveVerdict{Summary: fmt.Sprintf("第 %d 次", i+1)})
	}
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			if !req.Failed {
				t.Errorf("a stalled round is a failed round")
			}
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "换条路也不行",
				Command:   "再试一次",
				Summary:   "还是卡住",
			}, nil
		},
		func(p, command string) error {
			t.Errorf("the rounds are used up, no command may go out")
			return nil
		})
	view := mcpTaskView{
		ProjectPath: path,
		Name:        "卡住又改不动的活",
		Status:      mcpStatusFailed,
		RunID:       "run-1",
		Error:       errMCPRunStalled.Error(),
	}
	app.bubaoJudgeAndImprove(path, view, bubaoReasonStalled)
	reports := collector.reports()
	if len(reports) != 1 || reports[0]["reason"] != bubaoReasonUnimprovable {
		t.Fatalf("reports = %v, want one unimprovable report", reports)
	}
}

// TestBubaoImproveTaskIgnoresTheAutomaticRoundLimit 用户自己又要求改进时不受
// 自动轮次上限限制：上限是给布宝自己省事用的，不是用来驳回用户的。
func TestBubaoImproveTaskIgnoresTheAutomaticRoundLimit(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/manual-again"
	registerBubaoTask(t, app, path, "再来一次也不怕的活", "性能指标要达到 90%", mcpStatusCompleted, "run-1", "吞吐 85%", "")
	for i := 0; i < bubaoImproveMaxRounds; i++ {
		bubaoWatchRecordAttempt(path, bubaoImproveVerdict{Summary: fmt.Sprintf("第 %d 次", i+1)})
	}
	sent := make(chan string, 4)
	stubBubaoImprove(t,
		func(req bubaoImproveRequest) (bubaoImproveVerdict, error) {
			return bubaoImproveVerdict{
				Satisfied: false,
				Gap:       "吞吐只到 85%",
				Command:   "再调一档",
				Summary:   "我又改了",
			}, nil
		},
		func(p, command string) error {
			sent <- command
			return nil
		})
	outcome, err := app.BubaoImproveTask(path)
	if err != nil {
		t.Fatalf("improve: %v", err)
	}
	if outcome["sent"] != true {
		t.Fatalf("sent = %v, want true: the user asked again", outcome["sent"])
	}
	select {
	case command := <-sent:
		if command != "再调一档" {
			t.Fatalf("command = %q", command)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the improvement command never went out")
	}
	if attempts := bubaoWatchAttempts(path); attempts != bubaoImproveMaxRounds+1 {
		t.Fatalf("attempts = %d, want %d", attempts, bubaoImproveMaxRounds+1)
	}
}
