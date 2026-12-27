package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// toolGoal handles the goal management tool. The shared loop dispatch passes
// the turn owner from the call context; this entry remains for callers that
// only have lastUserID.
// Model-facing actions: create, plan, step, complete, get, fail
// System-only transitions: pause, resume (also used by /goal slash commands).
func (h *IMMessageHandler) toolGoal(args map[string]interface{}) string {
	return h.toolGoalForUser(h.lastUserID, args)
}

// toolGoalForUser is the session-scoped goal tool entry point (pure coding tabs
// use desktop-user:<projectPath> as the store key).
func (h *IMMessageHandler) toolGoalForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	action := goal.ApplyMissingAction(args)

	switch action {
	case "create":
		return h.goalCreateForUser(userID, args)
	case "plan":
		return h.goalPlanForUser(userID, args)
	case "step":
		return h.goalStepForUser(userID, args)
	case "complete":
		return h.goalCompleteForUser(userID, args)
	case "fail":
		return h.goalFailForUser(userID, args)
	case "get":
		return h.goalGetForUser(userID)
	case "pause":
		return h.goalPauseForUser(userID)
	case "resume":
		return h.goalResumeForUser(userID)
	case "cancel", "clear":
		return h.goalClearForUser(userID)
	default:
		return fmt.Sprintf("未知 goal action: %s（模型可用: create/plan/step/complete/fail/get）", action)
	}
}

// goalExecutionOwner is the session that owns the goal store row for this
// tool call. A mailbox owner is the turn that dispatched the call. lastUserID
// remains the fallback for callers that do not carry a turn context.
func goalExecutionOwner(ctx context.Context, lastUserID string) string {
	if ctx != nil {
		if id, ok := ctx.Value(mailboxOwnerContextKey{}).(string); ok {
			if id = strings.TrimSpace(id); id != "" {
				return id
			}
		}
	}
	return strings.TrimSpace(lastUserID)
}

func (h *IMMessageHandler) resolveGoalUserID(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID != "" {
		return userID
	}
	if h != nil {
		return strings.TrimSpace(h.lastUserID)
	}
	return ""
}

// goalAddress is the goal row a chat command must read or change.
// The bar resolves slash and drive spellings to one row. Slash commands
// and the goal tool use that same row. A session with no row keeps the
// chat id so a create still writes on the session that asked.
type goalAddress struct {
	id    string
	store *goal.Store
	goal  *goal.Goal
}

func (h *IMMessageHandler) goalAddressFor(userID string) goalAddress {
	userID = h.resolveGoalUserID(userID)
	if h != nil && h.app != nil {
		hit := h.app.goalBarHit(userID)
		if hit.goal != nil && hit.store != nil && strings.TrimSpace(hit.id) != "" {
			return goalAddress{id: hit.id, store: hit.store, goal: hit.goal}
		}
	}
	if h == nil {
		return goalAddress{id: userID}
	}
	store := h.getGoalStore()
	if store == nil {
		return goalAddress{id: userID}
	}
	return goalAddress{id: userID, store: store, goal: store.Get(userID)}
}

func (h *IMMessageHandler) goalCreate(args map[string]interface{}) string {
	return h.goalCreateForUser(h.lastUserID, args)
}

func (h *IMMessageHandler) goalCreateForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	chatID := userID
	store := h.getGoalStore()
	addr := h.goalAddressFor(userID)

	// The bar may already show this session under the other slash spelling.
	existing := addr.goal
	if existing != nil && !existing.IsTerminal() {
		return fmt.Sprintf("已有活跃目标（%s）：%s\n如需替换请先取消当前目标（goal action=cancel），或等待当前目标完成。",
			existing.Status, existing.Objective)
	}
	if existing != nil && addr.store != nil && addr.id != "" {
		store = addr.store
		userID = addr.id
	}

	objective, _ := args["objective"].(string)
	if objective == "" {
		return "错误: 缺少 objective 参数（目标描述）"
	}

	var opts []goal.SetOption

	if budget, ok := getIntArg(args, "token_budget"); ok && budget > 0 {
		opts = append(opts, goal.WithTokenBudget(budget))
	}
	if maxTurns, ok := getIntArg(args, "max_turns"); ok && maxTurns > 0 {
		opts = append(opts, goal.WithMaxTurns(maxTurns))
	}
	if criteria := getStringSliceArg(args, "acceptance_criteria"); len(criteria) > 0 {
		opts = append(opts, goal.WithAcceptanceCriteria(criteria))
	}
	projPath, _ := args["project_path"].(string)
	projPath = strings.TrimSpace(projPath)
	if projPath == "" {
		projPath = h.resolveGoalProjectPath(userID)
	}
	if projPath != "" {
		opts = append(opts, goal.WithProjectPath(projPath))
	}

	g, err := store.Set(userID, objective, opts...)
	if err != nil {
		return fmt.Sprintf(askUserHintPick(h.imUILang(), "Goal creation failed: %v", "创建目标失败: %v", "創建目標失敗: %v"), err)
	}

	// Pure coding workbench: mirror objective into durable session plan so the
	// multi-turn coding banner stays aligned with /goal.
	h.syncCodingWorkbenchSessionPlanFromGoal(chatID, objective)

	// Schedule first continuation turn
	if h.app != nil && h.app.goalContinuation != nil {
		// Note: don't scheduleDelayed here — the post-loop side effects
		// (maybeScheduleGoalContinuation) will handle it after this agent loop
		// finishes. Scheduling here would create a timer that gets immediately
		// replaced by the post-loop schedule anyway.
		h.app.goalContinuation.emitGoalStateChanged(userID, g)
	}

	lang := h.imUILang()
	var b strings.Builder
	b.WriteString(askUserHintPick(lang, "Goal created\n", "目标已创建\n", "目標已創建\n"))
	b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Goal: %s\n", "目标: %s\n", "目標: %s\n"), g.Objective))
	b.WriteString(fmt.Sprintf("Goal ID: %s\n", g.GoalID))
	if g.TokenBudget > 0 {
		b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Token budget: %d\n", "Token 预算: %d\n", "Token 預算: %d\n"), g.TokenBudget))
	}
	b.WriteString(askUserHintPick(lang, "Max turns: ", "最大轮次: ", "最大輪次: ") + goal.MaxTurnsLabelLang(g.MaxTurns, lang) + "\n")
	if len(g.AcceptanceCriteria) > 0 {
		b.WriteString(askUserHintPick(lang, "Acceptance criteria:\n", "验收标准:\n", "驗收標準:\n"))
		for _, c := range g.AcceptanceCriteria {
			b.WriteString(fmt.Sprintf("  • %s\n", c))
		}
	}
	b.WriteString("\n" + askUserHintPick(lang,
		"The system will keep driving this goal automatically until it is achieved or the budget runs out.",
		"系统将自动持续推进此目标，直到目标达成或预算耗尽。",
		"系統將自動持續推進此目標，直到目標達成或預算耗盡。"))
	return b.String()
}

func (h *IMMessageHandler) goalComplete(args map[string]interface{}) string {
	return h.goalCompleteForUser(h.lastUserID, args)
}

func (h *IMMessageHandler) goalCompleteForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	store := h.getGoalStore()
	g := store.Get(userID)
	if g == nil {
		return askUserHintPick(h.imUILang(), "There is no active goal right now.", "当前没有活跃目标。", "當前沒有活躍目標。")
	}
	if g.IsTerminal() {
		return fmt.Sprintf(askUserHintPick(h.imUILang(),
			"The goal is already in a terminal state (%s); no need to complete it again.",
			"目标已处于终态（%s），无需再次完成。",
			"目標已處於終態（%s），無需再次完成。"), g.Status)
	}

	summary, _ := args["summary"].(string)
	summary = strings.TrimSpace(summary)
	if refusal := goal.CompletionRefusalLang(g, summary, h.imUILang()); refusal != "" {
		return refusal
	}

	// The model asked to complete; the host measures whether the acceptance
	// criteria actually hold. A criterion the host could not confirm sends the
	// goal back into the verifying phase instead of closing it on the model's
	// own word.
	decision := h.runGoalVerification(g, summary)
	if !decision.Complete {
		return h.enterGoalVerifyPhase(userID, g, decision)
	}
	h.recordGoalVerificationPassed(userID, g, decision)

	// A concurrent cancel/clear can remove the row between the read above and
	// this write. Do not retire the checklist or report completion for a goal
	// that no longer exists.
	if !store.UpdateStatus(userID, g.GoalID, goal.StatusComplete, summary) {
		return goal.GoalReplacedMessage("完成")
	}
	h.cancelGoalContinuation(userID)
	// Clear the checklist on the handler that owns this tool call. The
	// continuation engine's emit below also clears, but it reaches the app's
	// current handler; a hub reconnect can leave those instances different.
	h.clearGoalFinishedCodingChecklist(userID)

	// Notify frontend of terminal state
	if h.app != nil && h.app.goalContinuation != nil {
		updated := store.Get(userID)
		if updated != nil {
			h.app.goalContinuation.emitGoalStateChanged(userID, updated)
		}
	}

	updated := store.Get(userID)
	if updated == nil {
		updated = g
	}
	report := goalCompletionReport(updated, summary, h.imUILang())
	// The tool result goes back to the model; this notice is the transcript's
	// authoritative closeout row. The post-loop announce never sees a goal
	// that turned terminal mid-turn (maybeScheduleGoalContinuation returns
	// before reaching it), so the report is emitted at the transition.
	if h.app != nil && h.app.goalContinuation != nil {
		h.app.goalContinuation.emitGoalNotice(userID, report, false)
	}
	return report
}

// goalPlanParseRefusal explains a verification_plan that did not parse or did
// not match acceptance_criteria. The failure voids the whole submission --
// steps and criteria included -- but the error itself only names
// verification_plan, so a model that just submitted a full plan can believe
// the rest saved and start executing against a goal that still has no steps.
// The refusal says so, the same way the policy-refusal path does (2026-12-22
// rune-go incident: an over-length command burned a whole planning round on this).
func goalPlanParseRefusal(err error, lang string) string {
	return askUserHintPick(lang, "Error: ", "错误: ", "錯誤: ") + err.Error() +
		askUserHintPick(lang,
			"\nThis plan was not saved (steps and acceptance_criteria are voided together). Fix verification_plan and resubmit goal(action=\"plan\").",
			"\n本次计划未保存（steps 与 acceptance_criteria 一并作废），请修正 verification_plan 后重新提交 goal(action=\"plan\")。",
			"\n本次計劃未保存（steps 與 acceptance_criteria 一併作廢），請修正 verification_plan 後重新提交 goal(action=\"plan\")。")
}

func (h *IMMessageHandler) goalPlanForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	store := h.getGoalStore()
	lang := h.imUILang()
	g := store.Get(userID)
	if g == nil {
		return askUserHintPick(lang, "Error: there is no active goal", "错误: 当前没有活跃目标", "錯誤: 當前沒有活躍目標")
	}
	if g.IsTerminal() {
		return fmt.Sprintf(askUserHintPick(lang, "Error: the goal is already in a terminal state (%s)", "错误: 目标已处于终态（%s）", "錯誤: 目標已處於終態（%s）"), g.Status)
	}
	understanding, _ := args["understanding"].(string)
	steps, err := goal.ParseSteps(args["steps"])
	if err != nil {
		return "错误: " + err.Error()
	}
	criteria := getStringSliceArg(args, "acceptance_criteria")
	if len(criteria) == 0 {
		criteria = goal.ParseStringList(args["acceptance_criteria"])
	}
	// The verification plan is optional: a goal without one is graded on the
	// deliverable alone, a goal with one is graded on what the host measured.
	checks, err := goal.ParseVerificationPlan(args["verification_plan"])
	if err != nil {
		return goalPlanParseRefusal(err, lang)
	}
	// A declared check the host would refuse would be silently voided at the
	// end of the work: the goal would close on the deliverable alone while
	// the model believed it had been measured. The planning turn is the
	// cheapest place to say so, and no verification round is spent on it.
	//
	// The whole plan is refused, steps and criteria included, so the message
	// says so and names the way out: a command the host can run, or no
	// verification plan at all. A half-saved plan would leave the goal
	// without steps and without a way to say what went wrong.
	if err := goal.ValidateVerificationPlan(checks, goalVerificationCommandRejection); err != nil {
		return askUserHintPick(h.imUILang(), "Error: ", "错误: ", "錯誤: ") + err.Error() +
			askUserHintPick(h.imUILang(),
				"\nThis plan was not saved (steps and acceptance_criteria are voided together). Resubmit goal(action=\"plan\") with ",
				"\n本次计划未保存（steps 与 acceptance_criteria 一并作废），请重新提交 goal(action=\"plan\")：",
				"\n本次計劃未保存（steps 與 acceptance_criteria 一併作廢），請重新提交 goal(action=\"plan\")：") +
			askUserHintPick(h.imUILang(),
				"a verification command the host can run, or no verification_plan at all — just steps and acceptance_criteria.",
				"换一条宿主能执行的验证命令，或者不声明 verification_plan、只提交 steps 与 acceptance_criteria。",
				"換一條宿主能執行的驗證命令，或者不聲明 verification_plan、只提交 steps 與 acceptance_criteria。")
	}
	if err := store.SavePlanWithVerification(userID, g.GoalID, understanding, steps, criteria, checks); err != nil {
		if strings.Contains(err.Error(), "verification_plan") {
			return goalPlanParseRefusal(err, lang)
		}
		return "错误: " + err.Error()
	}
	updated := store.Get(userID)
	h.syncCodingWorkbenchSessionPlanFromGoal(userID, g.Objective)
	if h.app != nil && h.app.goalContinuation != nil && updated != nil {
		h.app.goalContinuation.emitGoalStateChanged(userID, updated)
	}
	report := formatGoalPlanSavedText(updated, h.imUILang())
	// g above is the pre-save goal, so its criteria are what this re-plan
	// replaced. A re-plan resubmits the whole set; naming the removals makes
	// an accidental weakening visible where it happens instead of at the
	// closeout the weakened contract no longer guards.
	if updated != nil {
		if note := goal.CriteriaDiffNote(g.AcceptanceCriteria, updated.AcceptanceCriteria, h.imUILang()); note != "" {
			report += "\n" + note
		}
	}
	return report
}

func (h *IMMessageHandler) goalStepForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	store := h.getGoalStore()
	lang := h.imUILang()
	g := store.Get(userID)
	if g == nil {
		return askUserHintPick(lang, "Error: there is no active goal", "错误: 当前没有活跃目标", "錯誤: 當前沒有活躍目標")
	}
	if g.IsTerminal() {
		return fmt.Sprintf(askUserHintPick(lang, "Error: the goal is already in a terminal state (%s)", "错误: 目标已处于终态（%s）", "錯誤: 目標已處於終態（%s）"), g.Status)
	}
	if g.EffectivePhase() == goal.PhaseVerify {
		return goal.VerifyPhaseStepRefusal
	}
	if g.EffectivePhase() != goal.PhaseExecute {
		return askUserHintPick(lang, "Error: the goal is still in the planning phase; call goal(action=\"plan\") first", "错误: 目标仍在规划阶段，请先调用 goal(action=\"plan\")", "錯誤: 目標仍在規劃階段，請先調用 goal(action=\"plan\")")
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
			saved, err = store.AppendStepNote(userID, g.GoalID, resolved.FollowUp.Index, result)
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
	if err := store.UpdateStep(userID, g.GoalID, index, goal.StepStatus(statusRaw), result); err != nil {
		return "错误: " + err.Error()
	}
	updated := store.Get(userID)
	if updated == nil {
		return "错误: 步骤更新后目标丢失"
	}
	for _, step := range updated.Steps {
		if step.Index != index {
			continue
		}
		if step.Status == goal.StepFailed {
			reason := fmt.Sprintf("步骤 %d 失败：%s", index, step.Result)
			// The failure was recorded and the goal stopped in the same call.
			// Return goalFailForUser's own report: it is the landed failure
			// vocabulary goal(action="fail") uses, so the loop reads the goal
			// as closed, and a stale update still reports replaced instead of
			// a failure that never landed.
			return h.goalFailForUser(userID, map[string]interface{}{"reason": reason})
		}
		if h.app != nil && h.app.goalContinuation != nil {
			h.app.goalContinuation.emitGoalStateChanged(userID, updated)
		}
		if step.Status == goal.StepProgress {
			return fmt.Sprintf("步骤 %d 仍在进行：%s\n下一轮继续这一步，不要开始下一步。", index, step.Title)
		}
		reply := fmt.Sprintf("步骤 %d 已完成: %s", index, result)
		if next, ok := updated.CurrentStep(); ok {
			reply += fmt.Sprintf("\n下一步将单独执行步骤 %d：%s。本轮不要开始它。", next.Index, next.Title)
		}
		return reply
	}
	return fmt.Sprintf("步骤 %d 已完成: %s", index, result)
}

func (h *IMMessageHandler) goalFail(args map[string]interface{}) string {
	return h.goalFailForUser(h.lastUserID, args)
}

func (h *IMMessageHandler) goalFailForUser(userID string, args map[string]interface{}) string {
	userID = h.resolveGoalUserID(userID)
	store := h.getGoalStore()
	lang := h.imUILang()
	g := store.Get(userID)
	if g == nil {
		return askUserHintPick(lang, "There is no active goal right now.", "当前没有活跃目标。", "當前沒有活躍目標。")
	}
	if g.IsTerminal() {
		return fmt.Sprintf(askUserHintPick(lang, "The goal is already in a terminal state (%s).", "目标已处于终态（%s）。", "目標已處於終態（%s）。"), g.Status)
	}

	reason, _ := args["reason"].(string)
	if reason == "" {
		reason = askUserHintPick(lang, "the goal cannot be completed", "目标无法完成", "目標無法完成")
	}

	// The store refuses a stale update: the goal was cancelled or replaced
	// while the host was working on it. Retiring the continuation of a goal
	// that is still running would stop a live target, and the failure notice
	// would describe a goal the store never closed.
	if !store.UpdateStatus(userID, g.GoalID, goal.StatusFailed, reason) {
		return goal.GoalReplacedMessage("标记失败")
	}
	h.cancelGoalContinuation(userID)
	// A failed goal owns no live step progress either: the finished checklist
	// beside a failed goal kept the session looking like it was still running.
	// Same closeout as completion; the handler here is the one that ran the
	// tool call, so call it directly as well as through the state emit.
	h.clearGoalFinishedCodingChecklist(userID)

	// Notify frontend of terminal state
	if h.app != nil && h.app.goalContinuation != nil {
		updated := store.Get(userID)
		if updated != nil {
			h.app.goalContinuation.emitGoalStateChanged(userID, updated)
		}
	}

	text := goalFailureReport(g, reason, h.imUILang())
	// Same closeout row as the completion report: a tool-driven fail ends the
	// turn before the post-loop announce can run.
	if h.app != nil && h.app.goalContinuation != nil {
		h.app.goalContinuation.emitGoalNotice(userID, text, true)
	}
	return text
}

func (h *IMMessageHandler) goalGet() string {
	return h.goalGetForUser(h.lastUserID)
}

func (h *IMMessageHandler) goalGetForUser(userID string) string {
	lang := h.imUILang()
	g := h.goalAddressFor(userID).goal
	if g == nil {
		return askUserHintPick(lang,
			"There is no goal. Create one with goal(action=\"create\", objective=\"...\").",
			"当前没有目标。使用 goal(action=\"create\", objective=\"...\") 创建目标。",
			"當前沒有目標。使用 goal(action=\"create\", objective=\"...\") 創建目標。")
	}

	statusMark := map[goal.Status]string{
		goal.StatusActive:      "[>>]",
		goal.StatusPaused:      "[||]",
		goal.StatusBudgetLimit: "[!!]",
		goal.StatusComplete:    "[OK]",
		goal.StatusFailed:      "[ERR]",
	}

	var b strings.Builder
	icon := statusMark[g.Status]
	if icon == "" {
		icon = "[?]"
	}
	b.WriteString(fmt.Sprintf(askUserHintPick(lang, "%s current goal [%s]\n", "%s 当前目标 [%s]\n", "%s 當前目標 [%s]\n"), icon, g.Status))
	b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Goal: %s\n", "目标: %s\n", "目標: %s\n"), g.Objective))
	b.WriteString(fmt.Sprintf("Goal ID: %s\n", g.GoalID))
	if g.TokenBudget > 0 {
		b.WriteString(fmt.Sprintf("Token: %d / %d\n", g.TokensUsed, g.TokenBudget))
	} else {
		b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Tokens used: %d (unlimited)\n", "Token 已用: %d（无限制）\n", "Token 已用: %d（無限制）\n"), g.TokensUsed))
	}
	b.WriteString(askUserHintPick(lang, "Turns: ", "轮次: ", "輪次: ") + goal.FormatTurnCountLang(g.TurnsUsed, g.MaxTurns, lang) + "\n")
	b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Elapsed: %ds\n", "耗时: %ds\n", "耗時: %ds\n"), g.TimeUsedSeconds))
	if g.Understanding != "" {
		b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Understanding: %s\n", "理解: %s\n", "理解: %s\n"), g.Understanding))
	}
	b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Phase: %s\n", "阶段: %s\n", "階段: %s\n"), g.EffectivePhase()))
	if len(g.Steps) > 0 {
		b.WriteString(askUserHintPick(lang, "Steps:\n", "步骤:\n", "步驟:\n"))
		for _, step := range g.Steps {
			b.WriteString(fmt.Sprintf("  %d. [%s] %s", step.Index, step.Status, step.Title))
			if step.Result != "" {
				b.WriteString(" — " + step.Result)
			}
			b.WriteString("\n")
		}
	}
	if len(g.AcceptanceCriteria) > 0 {
		b.WriteString(askUserHintPick(lang, "Acceptance criteria:\n", "验收标准:\n", "驗收標準:\n"))
		for _, c := range g.AcceptanceCriteria {
			b.WriteString(fmt.Sprintf("  • %s\n", c))
		}
	}
	if report := goal.FormatVerificationReportLang(g, h.imUILang()); report != "" {
		b.WriteString(report)
	}
	_ = lang
	if g.Summary != "" {
		b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Note: %s\n", "备注: %s\n", "備註: %s\n"), g.Summary))
	}
	// A continued failed goal clears Summary but keeps LastFailure until a new
	// plan or completion answers it. Show the verdict without repeating the
	// note that already carries it.
	if failure := strings.TrimSpace(g.LastFailure); failure != "" && failure != strings.TrimSpace(g.Summary) {
		b.WriteString(fmt.Sprintf(askUserHintPick(lang, "Last failure: %s\n", "上次失败: %s\n", "上次失敗: %s\n"), failure))
	}
	return b.String()
}

func (h *IMMessageHandler) goalPause() string {
	return h.goalPauseForUser(h.lastUserID)
}

func (h *IMMessageHandler) goalPauseForUser(userID string) string {
	userID = h.resolveGoalUserID(userID)
	addr := h.goalAddressFor(userID)
	g := addr.goal
	if g == nil {
		return askUserHintPick(h.imUILang(), "There is no active goal right now.", "当前没有活跃目标。", "當前沒有活躍目標。")
	}
	if g.Status != goal.StatusActive {
		return fmt.Sprintf(askUserHintPick(h.imUILang(),
			"The goal is not active (current: %s); cannot pause.",
			"目标不在活跃状态（当前: %s），无法暂停。",
			"目標不在活躍狀態（當前: %s），無法暫停。"), g.Status)
	}
	// Same row and timers as the goal bar. A composer id and a Windows
	// store key differ by slash; cancelling only the chat id leaves the
	// live continuation armed.
	if h.app != nil {
		hit := h.app.goalBarHit(userID)
		if hit.goal != nil && hit.goal.GoalID == g.GoalID && hit.goal.Status == goal.StatusActive {
			h.app.PauseSessionGoal(userID)
		} else if addr.store != nil {
			addr.store.Pause(addr.id, g.GoalID)
			h.app.cancelGoalBarTimers(addr.id)
			h.app.stopGoalBarLoops(userID)
			if h.app.goalContinuation != nil {
				if updated := addr.store.Get(addr.id); updated != nil {
					h.app.goalContinuation.emitGoalStateChanged(addr.id, updated)
				}
			}
		}
	} else if addr.store != nil {
		addr.store.Pause(addr.id, g.GoalID)
	}
	return fmt.Sprintf(askUserHintPick(h.imUILang(),
		"Goal paused: %s\nResume with goal(action=\"resume\") or send /goal resume.",
		"目标已暂停: %s\n使用 goal(action=\"resume\") 或发送 /goal resume 恢复。",
		"目標已暫停: %s\n使用 goal(action=\"resume\") 或發送 /goal resume 恢復。"), g.Objective)
}

func (h *IMMessageHandler) goalResume() string {
	return h.goalResumeForUser(h.lastUserID)
}

func (h *IMMessageHandler) goalResumeForUser(userID string) string {
	userID = h.resolveGoalUserID(userID)
	addr := h.goalAddressFor(userID)
	g := addr.goal
	if g == nil {
		return askUserHintPick(h.imUILang(), "There is no goal.", "当前没有目标。", "當前沒有目標。")
	}
	if g.Status != goal.StatusPaused {
		return fmt.Sprintf(askUserHintPick(h.imUILang(),
			"The goal is not paused (current: %s); cannot resume.",
			"目标不在暂停状态（当前: %s），无法恢复。",
			"目標不在暫停狀態（當前: %s），無法恢復。"), g.Status)
	}
	resumed := false
	if h.app != nil {
		hit := h.app.goalBarHit(userID)
		if hit.goal != nil && hit.goal.GoalID == g.GoalID {
			h.app.eachSameGoal(hit, func(store *goal.Store, id string, row *goal.Goal) {
				if row.Status == goal.StatusPaused && store.Resume(id, row.GoalID) {
					resumed = true
				}
			})
		}
	}
	if !resumed && addr.store != nil {
		resumed = addr.store.Resume(addr.id, g.GoalID)
	}
	if !resumed {
		return fmt.Sprintf(askUserHintPick(h.imUILang(),
			"The goal is not paused (current: %s); cannot resume.",
			"目标不在暂停状态（当前: %s），无法恢复。",
			"目標不在暫停狀態（當前: %s），無法恢復。"), g.Status)
	}
	if h.app != nil && h.app.goalContinuation != nil && addr.store != nil {
		if updated := addr.store.Get(addr.id); updated != nil {
			h.app.goalContinuation.emitGoalStateChanged(addr.id, updated)
		}
	}
	return fmt.Sprintf(askUserHintPick(h.imUILang(),
		"Goal resumed: %s\nThe system will keep driving it automatically.",
		"目标已恢复: %s\n系统将继续自动推进。",
		"目標已恢復: %s\n系統將繼續自動推進。"), g.Objective)
}

func (h *IMMessageHandler) goalClear() string {
	return h.goalClearForUser(h.lastUserID)
}

func (h *IMMessageHandler) goalClearForUser(userID string) string {
	userID = h.resolveGoalUserID(userID)
	addr := h.goalAddressFor(userID)
	// The bar drops every slash spelling. Clearing only the chat id leaves
	// the live row and its timer, and the next fire starts the goal again. With
	// no goal there is nothing to stop: CancelSessionGoal would also retire the
	// session's pending question, injection, and steer for no reason.
	if h.app != nil && addr.goal != nil {
		h.app.CancelSessionGoal(userID)
	}
	if addr.store != nil && addr.store.Get(addr.id) != nil {
		if addr.goal != nil && addr.goal.Status == goal.StatusActive {
			h.clearGoalFinishedCodingChecklist(userID)
		}
		addr.store.Clear(addr.id)
		if h.app != nil {
			h.app.cancelGoalBarTimers(addr.id)
			if h.app.goalContinuation != nil {
				h.app.goalContinuation.emitGoalCleared(addr.id)
			}
		}
	}
	if addr.goal != nil {
		return askUserHintPick(h.imUILang(), "Goal cleared.", "目标已清除。", "目標已清除。")
	}
	return askUserHintPick(h.imUILang(), "There is no goal.", "当前没有目标。", "當前沒有目標。")
}

func (h *IMMessageHandler) activeContinuationWorkingStateGoal(userID string) string {
	if h == nil {
		return ""
	}
	store := h.getGoalStore()
	if store == nil {
		return ""
	}
	g := store.Get(h.resolveGoalUserID(userID))
	if g == nil || !g.ShouldContinue() {
		return ""
	}
	return strings.TrimSpace(g.Objective)
}

// getGoalStore returns the goal store, lazily initializing if needed.
func (h *IMMessageHandler) getGoalStore() *goal.Store {
	if h.goalStore != nil {
		return h.goalStore
	}
	// Try to get from app's continuation engine
	if h.app != nil && h.app.goalContinuation != nil {
		h.goalStore = h.app.goalContinuation.store
		return h.goalStore
	}
	// Fallback: create standalone store
	dataDir := ""
	if h.app != nil {
		dataDir = h.app.GetDataDir()
		if dataDir != "" {
			dataDir = dataDir + "/goals"
		}
	}
	h.goalStore = goal.NewStore(dataDir)
	return h.goalStore
}

// --- Helpers ---

func (h *IMMessageHandler) cancelGoalContinuation(userID string) {
	if h == nil || h.app == nil || h.app.goalContinuation == nil {
		return
	}
	h.app.cancelGoalBarTimers(userID)
}

// goalToolCallFailed is the outcome the model should see. Handler success
// lines stay success. Anything else, including a bare [ERR] line, uses
// GoalToolExecutionResult so it is not treated as a landed get.
func goalToolCallFailed(text string) bool {
	return agentruntime.GoalToolExecutionResult(text).Outcome != agent.ToolExecutionOutcomeOK
}

// goalToolResultEndsGoalTurn reports a landed goal lifecycle call that closed
// (or stopped) the goal this turn was driving. The classifier lives in
// corelib/agentruntime so every host surface reads the same contract.
func goalToolResultEndsGoalTurn(text string) bool {
	return agentruntime.GoalToolExecutionResult(text).EndsGoalTurn
}

func formatGoalPlanSavedText(g *goal.Goal, lang string) string {
	if g == nil {
		return askUserHintPick(lang, "Plan saved", "计划已保存", "計劃已保存")
	}
	var b strings.Builder
	b.WriteString(askUserHintPick(lang, "Plan saved\n", "计划已保存\n", "計劃已保存\n"))
	b.WriteString(askUserHintPick(lang, "Understanding: ", "理解: ", "理解: ") + g.Understanding + "\n")
	b.WriteString(askUserHintPick(lang, "Steps:\n", "步骤:\n", "步驟:\n"))
	for _, step := range g.Steps {
		b.WriteString(fmt.Sprintf("  %d. %s\n", step.Index, step.Title))
	}
	b.WriteString(askUserHintPick(lang, "Acceptance criteria:\n", "验收标准:\n", "驗收標準:\n"))
	for _, criterion := range g.AcceptanceCriteria {
		b.WriteString("  • " + criterion + "\n")
	}
	b.WriteString(askUserHintPick(lang,
		"The next round executes step 1 only.",
		"下一轮只执行第 1 步。",
		"下一輪只執行第 1 步。"))
	return b.String()
}

func getIntArg(args map[string]interface{}, key string) (int, bool) {
	raw, ok := args[key]
	if !ok {
		return 0, false
	}
	switch v := raw.(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}

func getStringSliceArg(args map[string]interface{}, key string) []string {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case []interface{}:
		var result []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				result = append(result, s)
			}
		}
		return result
	case string:
		var parsed []string
		if json.Unmarshal([]byte(v), &parsed) == nil {
			return parsed
		}
		// Single value as one criterion.
		if strings.TrimSpace(v) != "" {
			return []string{strings.TrimSpace(v)}
		}
	}
	return nil
}
