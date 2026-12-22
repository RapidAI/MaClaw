package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// ToolGoal handles the goal management tool for the TUI/pipe agent loop.
// Actions: create, complete, fail, get
//
// Note: pause/resume are system-controlled and not exposed to the model.
// The GUI has its own richer toolGoal handler that also handles pause/resume
// and integrates with the continuation engine. This implementation is the
// minimal portable version for corelib consumers (TUI, pipe mode).
//
// UserID scoping: TUI is single-user, so all goal operations use a fixed
// "default" userID. The GUI's im_tool_goal.go uses h.lastUserID for proper
// multi-user isolation. This mirrors how ToolTask uses a single shared
// task.Store without user scoping in TUI.
func ToolGoal(store *goal.Store, args map[string]interface{}) string {
	return ToolGoalWithHost(store, GoalHost{}, args)
}

// GoalHost is the host seam for the goal tool.
//
// Runner measures the declared verification commands; Policy says which
// commands this host will not run at all. A host with neither grades the
// goal on the deliverable alone, which is what the tool did before the
// verifying phase existed.
type GoalHost struct {
	// Runner runs the declared verification commands and reports the exit
	// code the host observed. Nil means the host cannot measure.
	Runner goal.CommandRunner
	// Policy reports why the host will not run a command, or "" when it may
	// run. Nil means the host has no command rule.
	Policy goal.CommandPolicy
}

// ToolGoalWithRunner is ToolGoal plus the host's ability to run the goal's
// declared verification commands.
//
// Without a runner the goal is graded on the deliverable alone. With one the
// host measures the acceptance criteria itself before the goal may close, so
// a declared check that fails keeps the goal open instead of being taken on
// the model's word.
func ToolGoalWithRunner(store *goal.Store, runner goal.CommandRunner, args map[string]interface{}) string {
	return ToolGoalWithHost(store, GoalHost{Runner: runner}, args)
}

// ToolGoalWithHost is the goal tool wired to one host: it runs the declared
// verification commands and refuses a declared check this host will not run.
func ToolGoalWithHost(store *goal.Store, host GoalHost, args map[string]interface{}) string {
	if store == nil {
		return "目标管理器未初始化"
	}

	action := goal.ApplyMissingAction(args)

	switch action {
	case "create":
		return toolGoalCreate(store, args)
	case "plan":
		return toolGoalPlan(store, args, host.Policy)
	case "step":
		return toolGoalStep(store, args)
	case "complete":
		return toolGoalComplete(store, host.Runner, args)
	case "fail":
		return toolGoalFail(store, args)
	case "get":
		return toolGoalGet(store)
	default:
		return fmt.Sprintf("未知 goal action: %s（支持: create/plan/step/complete/fail/get）", action)
	}
}

func toolGoalCreate(store *goal.Store, args map[string]interface{}) string {
	objective, _ := args["objective"].(string)
	if objective == "" {
		return "错误: 缺少 objective 参数"
	}

	var opts []goal.SetOption
	if budget, ok := intFromArg(args, "token_budget"); ok && budget > 0 {
		opts = append(opts, goal.WithTokenBudget(budget))
	}
	if maxTurns, ok := intFromArg(args, "max_turns"); ok && maxTurns > 0 {
		opts = append(opts, goal.WithMaxTurns(maxTurns))
	}
	if criteria := stringSliceFromArg(args, "acceptance_criteria"); len(criteria) > 0 {
		opts = append(opts, goal.WithAcceptanceCriteria(criteria))
	}

	g, err := store.Set("default", objective, opts...)
	if err != nil {
		return fmt.Sprintf("创建目标失败: %v", err)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("目标已创建: %s\n", g.Objective))
	b.WriteString(fmt.Sprintf("Goal ID: %s\n", g.GoalID))
	b.WriteString("最大轮次: " + goal.MaxTurnsLabel(g.MaxTurns))
	if g.TokenBudget > 0 {
		b.WriteString(fmt.Sprintf(" | Token 预算: %d", g.TokenBudget))
	}
	return b.String()
}

func toolGoalComplete(store *goal.Store, runner goal.CommandRunner, args map[string]interface{}) string {
	g := store.Get("default")
	if g == nil {
		return "当前没有活跃目标。"
	}
	if g.IsTerminal() {
		return fmt.Sprintf("目标已处于终态（%s）。", g.Status)
	}
	summary, _ := args["summary"].(string)
	summary = strings.TrimSpace(summary)
	if refusal := goal.CompletionRefusal(g, summary); refusal != "" {
		return refusal
	}
	// The model asked to complete; the host measures whether the acceptance
	// criteria actually hold before the goal may close. The measurement runs
	// inside the tool call, so it is bounded: a command that never returns
	// must not hang the turn. The budget is the shared one, so this host
	// gives a plan exactly the time every other host gives it.
	var plan []goal.VerificationCheck
	if g.Verification != nil {
		plan = g.Verification.Plan
	}
	ctx, cancel := context.WithTimeout(context.Background(), goal.VerificationTotalTimeout(plan))
	defer cancel()
	decision := goal.VerifyWithRunner(ctx, g, summary, runner)
	if !decision.Complete {
		outcome := goal.EnterVerifyPhase(store, "default", g, decision)
		return outcome.Message
	}
	goal.RecordVerificationPassed(store, "default", g, decision)
	// The store refuses a stale update: the goal was cancelled or replaced
	// while the host was measuring it. Reporting the completion anyway
	// would tell the model the goal is done when the store never accepted
	// it, and the closeout row would then describe whatever goal happens
	// to be in the store now -- possibly a different one.
	if !store.UpdateStatus("default", g.GoalID, goal.StatusComplete, summary) {
		return goal.GoalReplacedMessage("完成")
	}
	updated := store.Get("default")
	if updated == nil || updated.GoalID != g.GoalID {
		updated = g
	}
	return goal.FormatCompletionReport(updated, summary)
}

func toolGoalPlan(store *goal.Store, args map[string]interface{}, policy goal.CommandPolicy) string {
	g := store.Get("default")
	if g == nil {
		return "错误: 当前没有活跃目标"
	}
	if g.IsTerminal() {
		return fmt.Sprintf("错误: 目标已处于终态（%s）", g.Status)
	}
	understanding, _ := args["understanding"].(string)
	steps, err := goal.ParseSteps(args["steps"])
	if err != nil {
		return "错误: " + err.Error()
	}
	criteria := stringSliceFromArg(args, "acceptance_criteria")
	if len(criteria) == 0 {
		criteria = goal.ParseStringList(args["acceptance_criteria"])
	}
	// The verification plan is optional: a goal without one is graded on the
	// deliverable alone, a goal with one is graded on what the host measured.
	checks, err := goal.ParseVerificationPlan(args["verification_plan"])
	if err != nil {
		// A parse failure voids the whole submission -- steps and criteria
		// included -- but the error only names verification_plan. Saying the
		// plan was not saved keeps the model from executing against a goal
		// that still has no steps.
		return "错误: " + err.Error() +
			"\n本次计划未保存（steps 与 acceptance_criteria 一并作废），请修正 verification_plan 后重新提交 goal(action=\"plan\")。"
	}
	// A declared check this host will not run must not be stored as if it
	// would: the model would believe the work was verified, and the host
	// would never measure it.
	if err := goal.ValidateVerificationPlan(checks, policy); err != nil {
		return "错误: " + err.Error() +
			"\n本次计划未保存（steps 与 acceptance_criteria 一并作废），请重新提交 goal(action=\"plan\")：" +
			"换一条宿主能执行的验证命令，或者不声明 verification_plan、只提交 steps 与 acceptance_criteria。"
	}
	if err := store.SavePlanWithVerification("default", g.GoalID, understanding, steps, criteria, checks); err != nil {
		if strings.Contains(err.Error(), "verification_plan") {
			return "错误: " + err.Error() +
				"\n本次计划未保存（steps 与 acceptance_criteria 一并作废），请修正 verification_plan 后重新提交 goal(action=\"plan\")。"
		}
		return "错误: " + err.Error()
	}
	updated := store.Get("default")
	report := formatGoalPlanSaved(updated)
	// g is the pre-save goal, so its criteria are what this re-plan replaced.
	// A re-plan resubmits the whole set; naming the removals makes an
	// accidental weakening visible where it happens instead of at the
	// closeout the weakened contract no longer guards.
	if updated != nil {
		if note := goal.CriteriaDiffNote(g.AcceptanceCriteria, updated.AcceptanceCriteria, ""); note != "" {
			report += "\n" + note
		}
	}
	return report
}

func toolGoalStep(store *goal.Store, args map[string]interface{}) string {
	g := store.Get("default")
	if g == nil {
		return "错误: 当前没有活跃目标"
	}
	if g.IsTerminal() {
		return fmt.Sprintf("错误: 目标已处于终态（%s）", g.Status)
	}
	if g.EffectivePhase() == goal.PhaseVerify {
		// Every step is done in the verifying phase: the host measured the
		// acceptance criteria and is waiting for a fix. A step report would
		// reopen a closed step, and the goal could then no longer complete.
		return goal.VerifyPhaseStepRefusal
	}
	index, indexOK := goal.IndexArg(args, "index")
	statusRaw, _ := args["status"].(string)
	result, _ := args["result"].(string)
	if strings.TrimSpace(result) == "" {
		result, _ = args["reason"].(string)
	}
	resolved := g.ResolveReportedStep(index, indexOK && index > 0)
	if resolved.Refusal != "" {
		return "错误: " + resolved.Refusal
	}
	if resolved.FollowUp.Index > 0 {
		saved := false
		if strings.TrimSpace(result) != "" {
			var err error
			saved, err = store.AppendStepNote("default", g.GoalID, resolved.FollowUp.Index, result)
			if err != nil {
				return "错误: " + err.Error()
			}
		}
		return goal.FormatDoneStepNote(resolved.FollowUp, resolved.Current, saved)
	}
	index = resolved.Index
	if strings.TrimSpace(statusRaw) == "" {
		statusRaw = string(goal.StepProgress)
	}
	if err := store.UpdateStep("default", g.GoalID, index, goal.StepStatus(statusRaw), result); err != nil {
		return "错误: " + err.Error()
	}
	updated := store.Get("default")
	if updated == nil {
		return "错误: 步骤更新后目标丢失"
	}
	for _, step := range updated.Steps {
		if step.Index != index {
			continue
		}
		if step.Status == goal.StepFailed {
			reason := fmt.Sprintf("步骤 %d 失败：%s", index, step.Result)
			// Recording the failure landed: the step is marked failed and the
			// goal stops in the same call. Report it with the same vocabulary
			// goal(action="fail") uses, so the host loop reads the goal as
			// closed instead of an error it should retry.
			if !store.UpdateStatus("default", g.GoalID, goal.StatusFailed, reason) {
				return goal.GoalReplacedMessage("标记失败")
			}
			return toolGoalFailureReport(g, reason)
		}
		if step.Status == goal.StepProgress {
			return fmt.Sprintf("步骤 %d 仍在进行\n下一轮继续这一步，不要开始下一步。", index)
		}
		reply := fmt.Sprintf("步骤 %d 已完成", index)
		if next, ok := updated.CurrentStep(); ok {
			reply += fmt.Sprintf("\n下一步将单独执行步骤 %d：%s。本轮不要开始它。", next.Index, next.Title)
		}
		return reply
	}
	return fmt.Sprintf("步骤 %d 已完成", index)
}

func formatGoalPlanSaved(g *goal.Goal) string {
	if g == nil {
		return "计划已保存"
	}
	var b strings.Builder
	b.WriteString("计划已保存\n")
	b.WriteString("理解: " + g.Understanding + "\n")
	b.WriteString("步骤:\n")
	for _, step := range g.Steps {
		b.WriteString(fmt.Sprintf("  %d. %s\n", step.Index, step.Title))
	}
	b.WriteString("验收标准:\n")
	for _, criterion := range g.AcceptanceCriteria {
		b.WriteString("  • " + criterion + "\n")
	}
	b.WriteString("下一轮只执行第 1 步。")
	return b.String()
}

func toolGoalFail(store *goal.Store, args map[string]interface{}) string {
	g := store.Get("default")
	if g == nil {
		return "当前没有活跃目标。"
	}
	if g.IsTerminal() {
		return fmt.Sprintf("目标已处于终态（%s）。", g.Status)
	}
	reason, _ := args["reason"].(string)
	if reason == "" {
		reason = "目标无法完成"
	}
	// Same stale-update protection as the completion path: a goal the store
	// would not close is not a failed goal, and saying so would retire a
	// target that is still running.
	if !store.UpdateStatus("default", g.GoalID, goal.StatusFailed, reason) {
		return goal.GoalReplacedMessage("标记失败")
	}
	return toolGoalFailureReport(g, reason)
}

// toolGoalFailureReport is the landed failure report shared by the fail action
// and a failed step report. Its first line is the goal tool's closing
// contract, so both close the goal turn the same way.
func toolGoalFailureReport(g *goal.Goal, reason string) string {
	return fmt.Sprintf("目标失败: %s\n原因: %s", g.Objective, reason)
}

func toolGoalGet(store *goal.Store) string {
	g := store.Get("default")
	if g == nil {
		return "当前没有目标。使用 goal(action=\"create\", objective=\"...\") 创建目标。"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("目标 [%s]: %s\n", g.Status, g.Objective))
	if g.TokenBudget > 0 {
		b.WriteString(fmt.Sprintf("Token: %d/%d\n", g.TokensUsed, g.TokenBudget))
	}
	b.WriteString(fmt.Sprintf("轮次: %s | 耗时: %ds", goal.FormatTurnCount(g.TurnsUsed, g.MaxTurns), g.TimeUsedSeconds))
	if report := goal.FormatVerificationReport(g); report != "" {
		b.WriteString("\n" + report)
	}
	if g.Summary != "" {
		b.WriteString(fmt.Sprintf("\n备注: %s", g.Summary))
	}
	// A continued failed goal keeps the verdict here after Continue clears
	// Summary, so a status read still names why the last attempt stopped.
	if failure := strings.TrimSpace(g.LastFailure); failure != "" && failure != strings.TrimSpace(g.Summary) {
		b.WriteString(fmt.Sprintf("\n上次失败: %s", failure))
	}
	return b.String()
}

// --- helpers (avoid importing encoding/json for simple arg extraction) ---

func intFromArg(args map[string]interface{}, key string) (int, bool) {
	raw, ok := args[key]
	if !ok {
		return 0, false
	}
	switch v := raw.(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	}
	return 0, false
}

func stringSliceFromArg(args map[string]interface{}, key string) []string {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	arr, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	var result []string
	for _, item := range arr {
		if s, ok := item.(string); ok {
			result = append(result, s)
		}
	}
	return result
}
