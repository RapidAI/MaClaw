package guiapp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// dispatchPath normalizes a task path the way the host does, so the test
// does not care which separator the platform uses.
func dispatchPath(path string) string {
	return normalizeProjectSessionPath(path)
}

// withStubbedDispatchModel swaps the model's replies: the first call is the
// trigger, the second one is the judgment.
func withStubbedDispatchModel(t *testing.T, replies []string, err error) {
	t.Helper()
	origAsk := bubaoDispatchAskLLM
	origConfig := bubaoDispatchLLMConfig
	t.Cleanup(func() {
		bubaoDispatchAskLLM = origAsk
		bubaoDispatchLLMConfig = origConfig
	})
	bubaoDispatchLLMConfig = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, true
	}
	index := 0
	bubaoDispatchAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration) (string, error) {
		if err != nil {
			return "", err
		}
		if index >= len(replies) {
			return "", errors.New("no more replies")
		}
		reply := replies[index]
		index++
		return reply, nil
	}
}

// withStubbedDispatchTasks makes the survey read a fixed set of tasks.
func withStubbedDispatchTasks(t *testing.T, views map[string]mcpTaskView) {
	t.Helper()
	orig := bubaoGetTaskFn
	t.Cleanup(func() { bubaoGetTaskFn = orig })
	bubaoGetTaskFn = func(a *App, ctx context.Context, projectPath string) (mcpTaskView, error) {
		view, ok := views[projectPath]
		if !ok {
			return mcpTaskView{}, errors.New("没有找到这个任务")
		}
		return view, nil
	}
}

// 任务目录是宿主自己的（<数据目录>/tasks/<标题>-<时间戳>），项目是这件活
// 实际跑在哪个目录里 —— 两者不是一回事：拿任务目录的末段当项目名，用户
// 说的项目名就永远对不上。
const (
	dispatchTaskQ4 = "D:/data/tasks/q4-规划-1710000000"
	dispatchTaskLx = "D:/data/tasks/龙芯开发-1710000001"
	dispatchWorkQ4 = "D:/work/projects/Q4"
	dispatchWorkLx = "D:/work/projects/龙芯"
)

func dispatchCandidates() []BubaoDispatchCandidate {
	return []BubaoDispatchCandidate{
		{Name: "Q4 规划", ProjectPath: dispatchPath(dispatchTaskQ4), WorkingDir: dispatchPath(dispatchWorkQ4), Status: "进行中", Recency: 20},
		{Name: "龙芯开发", ProjectPath: dispatchPath(dispatchTaskLx), WorkingDir: dispatchPath(dispatchWorkLx), Status: "待处理", Recency: 10},
	}
}

func dispatchViews() map[string]mcpTaskView {
	return map[string]mcpTaskView{
		dispatchPath(dispatchTaskQ4): {
			ProjectPath:         dispatchPath(dispatchTaskQ4),
			Name:                "Q4 规划",
			Status:              mcpStatusRunning,
			Text:                "正在等接口对齐",
			Round:               3,
			Location:            mcpLocationLocal,
			WorkingDirEffective: dispatchPath(dispatchWorkQ4),
		},
		dispatchPath(dispatchTaskLx): {
			ProjectPath:         dispatchPath(dispatchTaskLx),
			Name:                "龙芯开发",
			Status:              mcpStatusNeedsConfirmation,
			Text:                "等确认要不要改接口",
			Round:               1,
			WorkingDirEffective: dispatchPath(dispatchWorkLx),
		},
	}
}

// 触发：模型认得出这是调度回合，并且指得出说的是哪几件。
func TestBubaoDispatchTriggerReadsTheModel(t *testing.T) {
	withStubbedDispatchModel(t, []string{`{"arrange": true, "focus": ["Q4 规划", "没听过的那件"]}`}, nil)
	result := (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{
		Text: "看看这两个项目还有什么要安排的",
		Rows: dispatchCandidates(),
	})
	if !result.Arrange {
		t.Fatalf("the turn should have been recognized: %+v", result)
	}
	if len(result.Focus) != 1 || result.Focus[0] != "Q4 规划" {
		t.Fatalf("focus = %+v, want only the board's own rows", result.Focus)
	}
}

// 不是调度请求就走调用方自己那条路：布宝不抢活。
func TestBubaoDispatchTriggerKeepsTheCallersPathWhenItIsNotASchedulingRequest(t *testing.T) {
	withStubbedDispatchModel(t, []string{`{"arrange": false}`}, nil)
	result := (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{
		Text: "北京天气，生成pdf",
		Rows: dispatchCandidates(),
	})
	if result.Arrange {
		t.Fatalf("a new assignment is not a scheduling turn: %+v", result)
	}
	if result.Reason == "" {
		t.Fatalf("the caller needs to know why: %+v", result)
	}
}

// 模型够不着时宿主自己说了算：这一轮不是调度回合。
func TestBubaoDispatchTriggerFallsBackWhenTheModelIsUnreachable(t *testing.T) {
	withStubbedDispatchModel(t, nil, errors.New("provider down"))
	result := (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{
		Text: "看看这几个项目",
		Rows: dispatchCandidates(),
	})
	if result.Arrange {
		t.Fatalf("without a model the turn must not trigger: %+v", result)
	}
	if result.Reason == "" {
		t.Fatalf("the caller needs to know why: %+v", result)
	}
}

// 没有模型就触发不了：宿主不猜。
func TestBubaoDispatchTriggerNeedsAModel(t *testing.T) {
	orig := bubaoDispatchLLMConfig
	t.Cleanup(func() { bubaoDispatchLLMConfig = orig })
	bubaoDispatchLLMConfig = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	result := (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{
		Text: "看看这几个项目",
		Rows: dispatchCandidates(),
	})
	if result.Arrange {
		t.Fatalf("without a model the turn must not trigger: %+v", result)
	}
}

// 一次调度回合：先调查，再判断。事实是宿主的，方案是模型的。
func TestBubaoDispatchPlanSurveysAndJudges(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"findings":[{"scope":"","note":"两个项目卡在同一个接口上"}],
		  "new_tasks":[{"name":"抽出公共接口","goal":"把两个项目共用的接口抽成一个公共模块","project":"Q4","why":"重复"}],
		  "adjustments":[{"task":"龙芯开发","command":"改成调用 Q4 那边抽出来的公共接口"}]}`,
	}, nil)
	withStubbedDispatchTasks(t, dispatchViews())

	result := (&App{}).BubaoDispatchPlan(BubaoDispatchPlanRequest{
		Text:  "看看这两个项目还有什么要安排的",
		Focus: []string{"Q4 规划", "龙芯开发"},
		Rows:  dispatchCandidates(),
	})
	if len(result.Survey) != 2 {
		t.Fatalf("survey rows = %d, want 2: %+v", len(result.Survey), result.Survey)
	}
	if result.Survey[0].Status != "running" {
		t.Fatalf("the survey must speak 布宝's own word: %+v", result.Survey[0])
	}
	if result.Survey[0].Output != "正在等接口对齐" {
		t.Fatalf("the survey must carry the task's last words: %+v", result.Survey[0])
	}
	if len(result.Findings) != 1 || result.Findings[0].Note != "两个项目卡在同一个接口上" {
		t.Fatalf("unexpected findings: %+v", result.Findings)
	}
	if len(result.NewTasks) != 1 || result.NewTasks[0].Name != "抽出公共接口" {
		t.Fatalf("unexpected new tasks: %+v", result.NewTasks)
	}
	if result.NewTasks[0].Project != "Q4" {
		t.Fatalf("the new task must keep the surveyed project: %+v", result.NewTasks[0])
	}
	if len(result.Adjustments) != 1 {
		t.Fatalf("unexpected adjustments: %+v", result.Adjustments)
	}
	adjustment := result.Adjustments[0]
	if adjustment.Task != "龙芯开发" {
		t.Fatalf("the adjustment must name the surveyed row: %+v", adjustment)
	}
	if adjustment.ProjectPath != dispatchPath(dispatchTaskLx) {
		t.Fatalf("the adjustment must carry the host's path: %+v", adjustment)
	}
	if adjustment.Status != "waiting" {
		t.Fatalf("the adjustment must carry the host's status: %+v", adjustment)
	}
}

// 两件活同名时，标识要把它们分开：命令不能发进错的那一件。
func TestBubaoDispatchLabelsDisambiguateSameNamedRows(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"findings":[],
		  "adjustments":[{"task":"同步（龙芯）","command":"先停掉"},
		                 {"task":"同步","command":"两边都停"}]}`,
	}, nil)
	withStubbedDispatchTasks(t, map[string]mcpTaskView{
		dispatchPath(dispatchTaskQ4): {
			ProjectPath:         dispatchPath(dispatchTaskQ4),
			Name:                "同步",
			Status:              mcpStatusRunning,
			WorkingDirEffective: dispatchPath(dispatchWorkQ4),
		},
		dispatchPath(dispatchTaskLx): {
			ProjectPath:         dispatchPath(dispatchTaskLx),
			Name:                "同步",
			Status:              mcpStatusRunning,
			WorkingDirEffective: dispatchPath(dispatchWorkLx),
		},
	})
	result := (&App{}).BubaoDispatchPlan(BubaoDispatchPlanRequest{
		Text:  "看看这两个同步",
		Focus: []string{"同步"},
		Rows: []BubaoDispatchCandidate{
			{Name: "同步", ProjectPath: dispatchPath(dispatchTaskQ4), WorkingDir: dispatchPath(dispatchWorkQ4)},
			{Name: "同步", ProjectPath: dispatchPath(dispatchTaskLx), WorkingDir: dispatchPath(dispatchWorkLx)},
		},
	})
	if len(result.Survey) != 2 {
		t.Fatalf("both rows are surveyed: %+v", result.Survey)
	}
	labels := map[string]string{}
	for _, row := range result.Survey {
		if row.Label == "" || row.Label == row.Name {
			t.Fatalf("a same-named row needs a distinguishing label: %+v", row)
		}
		labels[row.Label] = row.ProjectPath
	}
	if len(labels) != 2 {
		t.Fatalf("the two rows need two labels: %+v", labels)
	}
	if len(result.Adjustments) != 1 {
		t.Fatalf("an ambiguous name must not be acted on: %+v", result.Adjustments)
	}
	adjustment := result.Adjustments[0]
	if adjustment.Task != "同步（龙芯）" {
		t.Fatalf("the adjustment must name the row it read: %+v", adjustment)
	}
	if adjustment.ProjectPath != dispatchPath(dispatchTaskLx) {
		t.Fatalf("the command must go to the right task: %+v", adjustment)
	}
}

// 没调查过的活和项目，模型碰不到：白名单是宿主说了算。
func TestBubaoDispatchWhitelistDropsWhatTheSurveyDidNotShow(t *testing.T) {
	withStubbedDispatchModel(t, []string{
		`{"findings":[],
		  "new_tasks":[{"name":"给龙芯也做一份","goal":"在龙芯项目里也做一份","project":"龙芯"}],
		  "adjustments":[{"task":"龙芯开发","command":"先停掉"}]}`,
	}, nil)
	withStubbedDispatchTasks(t, map[string]mcpTaskView{
		dispatchPath(dispatchTaskQ4): {
			ProjectPath:         dispatchPath(dispatchTaskQ4),
			Name:                "Q4 规划",
			Status:              mcpStatusRunning,
			Text:                "在跑",
			WorkingDirEffective: dispatchPath(dispatchWorkQ4),
		},
	})
	result := (&App{}).BubaoDispatchPlan(BubaoDispatchPlanRequest{
		Text:  "看看Q4项目",
		Focus: []string{"Q4 规划"},
		Rows:  dispatchCandidates(),
	})
	if len(result.Survey) != 1 {
		t.Fatalf("only the focused row is surveyed: %+v", result.Survey)
	}
	if len(result.NewTasks) != 0 {
		t.Fatalf("a project the survey did not show must not get new work: %+v", result.NewTasks)
	}
	if len(result.Adjustments) != 0 {
		t.Fatalf("a task the survey did not show must not be adjusted: %+v", result.Adjustments)
	}
}

// 判断不出来时，调查到的事实照样交出去：事实是真的，判断不是。
func TestBubaoDispatchPlanKeepsTheSurveyWhenTheJudgmentIsUnreadable(t *testing.T) {
	withStubbedDispatchModel(t, []string{`no json here`}, nil)
	withStubbedDispatchTasks(t, dispatchViews())
	result := (&App{}).BubaoDispatchPlan(BubaoDispatchPlanRequest{
		Text:  "看看Q4项目",
		Focus: []string{"Q4 规划"},
		Rows:  dispatchCandidates(),
	})
	if len(result.Survey) != 1 {
		t.Fatalf("the survey must survive an unreadable judgment: %+v", result)
	}
	if result.Source != "survey" {
		t.Fatalf("source = %q, want survey", result.Source)
	}
	if len(result.NewTasks) != 0 || len(result.Adjustments) != 0 {
		t.Fatalf("an unreadable judgment must not act: %+v", result)
	}
}

// 调查读的是任务自己的权威状态，和 BubaoTaskStatus 同一把尺子。
func TestBubaoDispatchSurveyReadsTheAuthoritativeTaskView(t *testing.T) {
	path := dispatchPath(dispatchTaskLx)
	bubaoWatchTask(path, "龙芯开发")
	t.Cleanup(func() { bubaoWatchForget(path) })
	bubaoWatchGoal(path, "把龙芯的推理性能提上去")
	withStubbedDispatchTasks(t, map[string]mcpTaskView{
		path: {
			ProjectPath: path,
			Name:        "龙芯开发",
			Status:      mcpStatusFailed,
			Error:       "编译失败：找不到头文件",
			EndReason:   "error",
			Round:       2,
			Location:    mcpLocationCloud,
		},
	})
	row := (&App{}).bubaoSurveyOne(BubaoDispatchCandidate{Name: "龙芯开发", ProjectPath: path})
	if row.Status != "failed" {
		t.Fatalf("status = %q, want failed", row.Status)
	}
	if row.Error != "编译失败：找不到头文件" {
		t.Fatalf("the failure must survive: %+v", row)
	}
	if row.Location != mcpLocationCloud {
		t.Fatalf("location = %q, want %q", row.Location, mcpLocationCloud)
	}
	if row.Goal != "把龙芯的推理性能提上去" {
		t.Fatalf("the requirement is the yardstick: %+v", row)
	}
}

// 云端/远端跑的那几件没有本机项目：它们的目录不是本机目录，新活开不进去。
func TestBubaoDispatchCloudRowHasNoLocalProject(t *testing.T) {
	path := dispatchPath(dispatchTaskLx)
	withStubbedDispatchTasks(t, map[string]mcpTaskView{
		path: {
			ProjectPath:         path,
			Name:                "龙芯开发",
			Status:              mcpStatusRunning,
			Location:            mcpLocationCloud,
			WorkingDirEffective: "cloud-agent/实例1/任务2",
		},
	})
	row := (&App{}).bubaoSurveyOne(BubaoDispatchCandidate{Name: "龙芯开发", ProjectPath: path})
	if row.Project != "" {
		t.Fatalf("a cloud row has no local project: %+v", row)
	}
	if row.Location != mcpLocationCloud {
		t.Fatalf("location = %q", row.Location)
	}
}

// 读不到的那一件要说读不到，不能当成没事发生。
func TestBubaoDispatchSurveySaysWhenARowCannotBeRead(t *testing.T) {
	withStubbedDispatchTasks(t, map[string]mcpTaskView{})
	row := (&App{}).bubaoSurveyOne(BubaoDispatchCandidate{Name: "不见了", ProjectPath: dispatchPath("D:/data/tasks/x-1")})
	if row.ReadError == "" {
		t.Fatalf("an unreadable row must say so: %+v", row)
	}
}

// 触发放大镜只认板上的行：模型指不到它没看见的那一行。
func TestBubaoDispatchFocusKeepsOnlyRowsThatAreOnTheBoard(t *testing.T) {
	focus := bubaoDispatchFocusRows([]string{"Q4 规划", "没听过的那件", "q4 规划"}, dispatchCandidates())
	if len(focus) != 1 || focus[0] != "Q4 规划" {
		t.Fatalf("focus = %+v, want only the board's own spelling", focus)
	}
}

// 没有对象就读最近动过的那几件。
func TestBubaoDispatchSelectRowsFallsBackToTheMostRecent(t *testing.T) {
	selected := bubaoDispatchSelectRows(dispatchCandidates(), nil)
	if len(selected) != 2 {
		t.Fatalf("selected = %+v", selected)
	}
	if selected[0].Name != "Q4 规划" {
		t.Fatalf("the most recently moved row comes first: %+v", selected)
	}
}

// 候选行按路径去重，空路径不算数。
func TestBubaoDispatchCandidatesDedupesByPath(t *testing.T) {
	rows := bubaoDispatchCandidates([]BubaoDispatchCandidate{
		{Name: "一件", ProjectPath: dispatchPath(dispatchTaskQ4), WorkingDir: dispatchPath(dispatchWorkQ4)},
		{Name: "另一件", ProjectPath: dispatchPath(dispatchTaskQ4), WorkingDir: dispatchPath(dispatchWorkQ4)},
		{Name: "空", ProjectPath: "   "},
	})
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	if rows[0].Project != "Q4" {
		t.Fatalf("the project comes from the working directory: %+v", rows[0])
	}
}

// 项目名是**活实际跑在的那个目录**的名字 —— 不是任务自己的目录。
//
// 任务目录的末段是任务的标题（"q4-规划-1710000000"），拿它当项目名，用户
// 说的项目名就永远对不上，新活也就开不进对的目录。
func TestBubaoDispatchProjectComesFromTheWorkingDirectory(t *testing.T) {
	taskPath := dispatchPath(dispatchTaskQ4)
	if got := bubaoDispatchProjectOf(dispatchPath(dispatchWorkQ4), taskPath); got != "Q4" {
		t.Fatalf("project = %q, want Q4", got)
	}
	// 任务自己的目录不是项目：它的末段是标题。
	if got := bubaoDispatchProjectOf("", taskPath); got != "" {
		t.Fatalf("a managed task folder is not a project: %q", got)
	}
	// 跑在自己的沙箱里（<任务目录>/workspace）：那一件没有项目。
	sandbox := taskPath + "/workspace"
	if got := bubaoDispatchProjectOf(sandbox, taskPath); got != "" {
		t.Fatalf("a task sandbox is not a project: %q", got)
	}
	// 不是托管任务目录时，任务目录自己的末段才算项目。
	if got := bubaoDispatchProjectOf("", dispatchPath("D:/work/projects/QmStampRegV26")); got != "QmStampRegV26" {
		t.Fatalf("project = %q", got)
	}
}

// 没有事实就不安排：空回合与空候选都不该有动作。
func TestBubaoDispatchNeedsTextAndRows(t *testing.T) {
	trigger := (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{Text: "  ", Rows: dispatchCandidates()})
	if trigger.Arrange {
		t.Fatalf("an empty turn is not a scheduling turn: %+v", trigger)
	}
	trigger = (&App{}).BubaoDispatchTrigger(BubaoDispatchTriggerRequest{Text: "看看", Rows: nil})
	if trigger.Arrange {
		t.Fatalf("without existing work there is nothing to schedule: %+v", trigger)
	}
	if !strings.Contains(trigger.Reason, "no existing work") {
		t.Fatalf("reason = %q", trigger.Reason)
	}
	plan := (&App{}).BubaoDispatchPlan(BubaoDispatchPlanRequest{Text: "看看", Rows: nil})
	if len(plan.Survey) != 0 {
		t.Fatalf("nothing to survey: %+v", plan.Survey)
	}
}
