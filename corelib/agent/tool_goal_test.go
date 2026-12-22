package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/goal"
)

type goalStubRunner struct {
	exit int
	ran  bool
}

func (r *goalStubRunner) RunVerificationCommand(ctx context.Context, command, workingDir string) (goal.CommandResult, error) {
	r.ran = true
	return goal.CommandResult{ExitCode: r.exit, Measured: true, Output: "output"}, nil
}

// TestToolGoalWithHostMeasuresBeforeCompleting pins the shared host seam: the
// host measures the declared check before the goal may close, and a failing
// check keeps the goal open.
func TestToolGoalWithHostMeasuresBeforeCompleting(t *testing.T) {
	store := goal.NewStore("")
	runner := &goalStubRunner{exit: 1}
	host := GoalHost{Runner: runner, Policy: func(command string) string { return "" }}

	created := ToolGoalWithHost(store, host, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	if !strings.Contains(created, "目标已创建") {
		t.Fatalf("create = %q", created)
	}
	planned := ToolGoalWithHost(store, host, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
		},
	})
	if strings.HasPrefix(planned, "错误") {
		t.Fatalf("plan = %q", planned)
	}
	step := ToolGoalWithHost(store, host, map[string]interface{}{
		"action": "step", "index": 1, "status": "done", "result": "改完了",
	})
	if strings.HasPrefix(step, "错误") {
		t.Fatalf("step = %q", step)
	}
	refused := ToolGoalWithHost(store, host, map[string]interface{}{"action": "complete", "summary": "构建通过"})
	if !strings.Contains(refused, "宿主核验未通过") {
		t.Fatalf("a failing check must keep the goal open: %q", refused)
	}
	if !runner.ran {
		t.Fatal("the host must have run the declared check")
	}
	runner.exit = 0
	finished := ToolGoalWithHost(store, host, map[string]interface{}{"action": "complete", "summary": "构建通过"})
	if !strings.Contains(finished, "目标已完成") {
		t.Fatalf("a passing check must close the goal: %q", finished)
	}
	if !strings.Contains(finished, "宿主核验：通过") {
		t.Fatalf("the closeout must say what the host measured: %q", finished)
	}
}

// TestToolGoalWithHostRefusesACheckTheHostWillNotRun pins the plan-time
// policy: a declared check the host will never run must not be stored as if
// it would.
func TestToolGoalWithHostRefusesACheckTheHostWillNotRun(t *testing.T) {
	store := goal.NewStore("")
	host := GoalHost{
		Runner: &goalStubRunner{},
		Policy: func(command string) string {
			if strings.Contains(command, "ssh ") {
				return "[system rejected] Raw ssh command execution through bash is disabled."
			}
			return ""
		},
	}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	planned := ToolGoalWithHost(store, host, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": "ssh user@host uptime"},
		},
	})
	if !strings.HasPrefix(planned, "错误") || !strings.Contains(planned, "验证命令被安全策略拒绝") {
		t.Fatalf("the plan must be refused: %q", planned)
	}
	g := store.Get("default")
	if g == nil {
		t.Fatal("goal missing")
	}
	if len(g.Steps) != 0 {
		t.Fatalf("a refused plan must not store its steps: %#v", g.Steps)
	}
	if g.Verification != nil && len(g.Verification.Plan) != 0 {
		t.Fatalf("a refused plan must not store a verification plan: %#v", g.Verification.Plan)
	}
}

// TestToolGoalPlanParseErrorSaysThePlanWasNotSaved pins the parse-refusal
// note. The error only names verification_plan, but the failure voids the
// whole submission; a model that just submitted a full plan must not believe
// the steps saved and start executing against a goal that still has none
// (2026-12-22 rune-go incident: an over-length command burned a planning
// round on this).
func TestToolGoalPlanParseErrorSaysThePlanWasNotSaved(t *testing.T) {
	store := goal.NewStore("")
	ToolGoalWithHost(store, GoalHost{}, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	refused := ToolGoalWithHost(store, GoalHost{}, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": strings.Repeat("go test ./...", 40)},
		},
	})
	if !strings.HasPrefix(refused, "错误") {
		t.Fatalf("the plan must be refused: %q", refused)
	}
	if !strings.Contains(refused, fmt.Sprintf("max %d", goal.MaxVerificationCommandRunes)) || !strings.Contains(refused, "本次计划未保存") {
		t.Fatalf("the refusal must state the cap and that nothing saved: %q", refused)
	}
	g := store.Get("default")
	if g == nil || len(g.Steps) != 0 {
		t.Fatalf("a parse-refused plan must not store its steps: %#v", g)
	}
}

func TestToolGoalPlanUnknownCriterionSaysThePlanWasNotSaved(t *testing.T) {
	store := goal.NewStore("")
	ToolGoalWithHost(store, GoalHost{}, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	refused := ToolGoalWithHost(store, GoalHost{}, map[string]interface{}{
		"action":              "plan",
		"understanding":       "修订验收命令",
		"steps":               []interface{}{map[string]interface{}{"title": "验证构建"}},
		"acceptance_criteria": []interface{}{"所有模块测试通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "旧标准文案", "command": "go test ./mod"},
		},
	})
	if !strings.HasPrefix(refused, "错误") || !strings.Contains(refused, "本次计划未保存") {
		t.Fatalf("the mismatch refusal must say nothing saved: %q", refused)
	}
	g := store.Get("default")
	if g == nil || len(g.Steps) != 0 {
		t.Fatalf("a mismatch-refused plan must not store its steps: %#v", g)
	}
}

// goalBudgetRunner records the deadline the host gave it.
type goalBudgetRunner struct {
	sawDeadline bool
	budget      time.Duration
}

func (r *goalBudgetRunner) RunVerificationCommand(ctx context.Context, command, workingDir string) (goal.CommandResult, error) {
	if deadline, ok := ctx.Deadline(); ok {
		r.sawDeadline = true
		r.budget = time.Until(deadline)
	}
	return goal.CommandResult{ExitCode: 0, Measured: true, Output: "output"}, nil
}

// TestToolGoalCompleteGivesThePlanTheSharedBudget keeps the goal tool on the
// shared budget. A flat cap cut off a plan with several slow checks, and two
// hosts on different caps would report the very same work as verified in one
// place and unmeasured in the other.
func TestToolGoalCompleteGivesThePlanTheSharedBudget(t *testing.T) {
	store := goal.NewStore("")
	runner := &goalBudgetRunner{}
	host := GoalHost{Runner: runner, Policy: func(command string) string { return "" }}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	planned := ToolGoalWithHost(store, host, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过", "测试通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
			map[string]interface{}{"criterion": "测试通过", "command": "go test ./..."},
		},
	})
	if strings.HasPrefix(planned, "错误") {
		t.Fatalf("plan = %q", planned)
	}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "step", "index": 1, "status": "done", "result": "改完了"})
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "complete", "summary": "构建通过 测试通过"})
	if !runner.sawDeadline {
		t.Fatal("the host must bound the measurement it runs inside the tool call")
	}
	want := goal.VerificationTotalTimeout([]goal.VerificationCheck{{}, {}})
	if runner.budget > want || runner.budget < want-2*time.Second {
		t.Fatalf("budget = %s, want the shared %s", runner.budget, want)
	}
}

// replacingRunner replaces the goal while the host is measuring it. The
// store's stale-update protection then refuses the completion the tool is
// about to write.
type replacingRunner struct {
	store *goal.Store
}

func (r *replacingRunner) RunVerificationCommand(ctx context.Context, command, workingDir string) (goal.CommandResult, error) {
	if _, err := r.store.Set("default", "另一个目标"); err != nil {
		return goal.CommandResult{}, err
	}
	return goal.CommandResult{ExitCode: 0, Measured: true, Output: "output"}, nil
}

// TestToolGoalCompleteRefusesAReplacedGoal keeps the tool honest about what
// the store accepted.
//
// The goal was replaced while the host was measuring it, so the store refuses
// the completion. Reporting the completion anyway would tell the model the
// goal is done when it is not, and the closeout row would describe whatever
// goal happens to be in the store now -- a different one.
func TestToolGoalCompleteRefusesAReplacedGoal(t *testing.T) {
	store := goal.NewStore("")
	host := GoalHost{Runner: &replacingRunner{store: store}, Policy: func(command string) string { return "" }}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	planned := ToolGoalWithHost(store, host, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
		},
	})
	if strings.HasPrefix(planned, "错误") {
		t.Fatalf("plan = %q", planned)
	}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "step", "index": 1, "status": "done", "result": "改完了"})
	out := ToolGoalWithHost(store, host, map[string]interface{}{"action": "complete", "summary": "构建通过"})
	if strings.Contains(out, "目标已完成") {
		t.Fatalf("a goal the store refused to close must not be reported as complete: %q", out)
	}
	if !strings.Contains(out, "目标已被取消或替换") {
		t.Fatalf("the tool must say the goal was replaced: %q", out)
	}
	current := store.Get("default")
	if current == nil || current.Objective != "另一个目标" {
		t.Fatalf("the replacement goal must survive the refused completion: %#v", current)
	}
	if current.IsTerminal() {
		t.Fatalf("the replacement goal must not be closed by the refused completion: %#v", current)
	}
}

// TestToolGoalStepIsRefusedInTheVerifyPhase keeps the verifying phase's
// invariant on every host. In that phase every step is done and the host is
// waiting for a fix; a step report would reopen a closed step, and the goal
// could then no longer complete.
func TestToolGoalStepIsRefusedInTheVerifyPhase(t *testing.T) {
	store := goal.NewStore("")
	runner := &goalStubRunner{exit: 1}
	host := GoalHost{Runner: runner, Policy: func(command string) string { return "" }}
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "create", "objective": "让构建通过"})
	ToolGoalWithHost(store, host, map[string]interface{}{
		"action":              "plan",
		"understanding":       "先量再改",
		"steps":               []interface{}{map[string]interface{}{"title": "修复构建"}},
		"acceptance_criteria": []interface{}{"构建通过"},
		"verification_plan": []interface{}{
			map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
		},
	})
	ToolGoalWithHost(store, host, map[string]interface{}{"action": "step", "index": 1, "status": "done", "result": "改完了"})
	refused := ToolGoalWithHost(store, host, map[string]interface{}{"action": "complete", "summary": "构建通过"})
	if !strings.Contains(refused, "宿主核验未通过") {
		t.Fatalf("the failing check must send the goal back: %q", refused)
	}
	step := ToolGoalWithHost(store, host, map[string]interface{}{"action": "step", "index": 1, "status": "done", "result": "再改一次"})
	if step != goal.VerifyPhaseStepRefusal {
		t.Fatalf("a step report in the verifying phase must be refused: %q", step)
	}
}

// TestToolGoalWithoutAHostGradesTheDeliverableAlone keeps the fallback: a
// host that cannot run commands must behave exactly as the goal tool did
// before the verifying phase existed.
func TestToolGoalWithoutAHostGradesTheDeliverableAlone(t *testing.T) {
	store := goal.NewStore("")
	ToolGoal(store, map[string]interface{}{"action": "create", "objective": "写一篇安装指南"})
	ToolGoal(store, map[string]interface{}{
		"action":              "plan",
		"understanding":       "写文档",
		"steps":               []interface{}{map[string]interface{}{"title": "写文档"}},
		"acceptance_criteria": []interface{}{"写一篇安装指南"},
	})
	ToolGoal(store, map[string]interface{}{"action": "step", "index": 1, "status": "done", "result": "写完了"})
	out := ToolGoal(store, map[string]interface{}{"action": "complete", "summary": "写一篇安装指南"})
	if !strings.Contains(out, "目标已完成") {
		t.Fatalf("a goal without a host must still close: %q", out)
	}
}

// TestToolGoalGetShowsLastFailureAfterContinue pins the persisted verdict on
// the portable status read: Continue clears Summary, so get still names the
// last failure until a new plan answers it.
func TestToolGoalGetShowsLastFailureAfterContinue(t *testing.T) {
	store := goal.NewStore("")
	ToolGoal(store, map[string]interface{}{"action": "create", "objective": "实现登录"})
	ToolGoal(store, map[string]interface{}{
		"action":              "plan",
		"understanding":       "交付登录",
		"steps":               []interface{}{map[string]interface{}{"title": "检查环境"}},
		"acceptance_criteria": []interface{}{"go test 通过"},
	})
	out := ToolGoal(store, map[string]interface{}{
		"action": "step", "index": 1, "status": "failed", "result": "没有编译器",
	})
	if !strings.HasPrefix(out, "目标失败") {
		t.Fatalf("failed step report = %q", out)
	}
	g := store.Get("default")
	if g == nil {
		t.Fatal("goal missing")
	}
	if got := ToolGoal(store, map[string]interface{}{"action": "get"}); strings.Contains(got, "上次失败") {
		t.Fatalf("failed state already shows the verdict as the note: %q", got)
	}
	if !store.ReleaseForContinue("default", g.GoalID) {
		t.Fatal("failed goal should continue")
	}
	got := ToolGoal(store, map[string]interface{}{"action": "get"})
	if !strings.Contains(got, "上次失败: 步骤 1 失败：没有编译器") {
		t.Fatalf("continued goal lost the last failure: %q", got)
	}
	if strings.Contains(got, "备注:") {
		t.Fatalf("continued goal still carried a note: %q", got)
	}
}

// TestToolGoalFailedStepEndsTheGoalWithTheFailureReport pins the failed step
// report: recording the failure landed and stopped the goal in the same call,
// so it uses the same closing failure report as goal(action="fail") instead of
// a raw error the host loop would treat as retryable.
func TestToolGoalFailedStepEndsTheGoalWithTheFailureReport(t *testing.T) {
	store := goal.NewStore("")
	ToolGoal(store, map[string]interface{}{"action": "create", "objective": "实现登录"})
	ToolGoal(store, map[string]interface{}{
		"action":              "plan",
		"understanding":       "交付登录",
		"steps":               []interface{}{map[string]interface{}{"title": "检查环境"}},
		"acceptance_criteria": []interface{}{"go test 通过"},
	})
	out := ToolGoal(store, map[string]interface{}{
		"action": "step", "index": 1, "status": "failed", "result": "没有编译器",
	})
	if !strings.HasPrefix(out, "目标失败") {
		t.Fatalf("failed step report = %q", out)
	}
	if !strings.Contains(out, "步骤 1 失败：没有编译器") {
		t.Fatalf("failed step report lost the reason: %q", out)
	}
	stored := store.Get("default")
	if stored == nil || stored.Status != goal.StatusFailed {
		t.Fatalf("stored = %+v", stored)
	}
	if stored.LastFailure == "" || !strings.Contains(stored.LastFailure, "没有编译器") {
		t.Fatalf("failed step verdict not kept on the goal: %+v", stored)
	}
}
