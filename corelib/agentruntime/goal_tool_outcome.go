package agentruntime

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// goalToolFailurePrefixes are the first-line contracts emitted by the goal
// handler when the call did not land. Success text (计划已保存, 步骤已完成,
// 目标已完成, 目标失败) is absent on purpose: those bodies quote 失败.
//
// The handler localizes its refusals, so one refusal reaches the model in
// Simplified Chinese, Traditional Chinese, or English. Every variant is
// listed: a variant missing here falls through to the generic text
// classifier, which reads the refusal as a landed success and lets the
// working-state done-check push another round at a goal that never moved.
var goalToolFailurePrefixes = []string{
	"错误:",
	"错误：",
	"錯誤:",
	"錯誤：",
	"未知 goal action",
	"创建目标失败",
	"創建目標失敗",
	"已有活跃目标",
	"目标已处于终态",
	"目標已處於終態",
	"当前没有活跃目标",
	"當前沒有活躍目標",
	"目标不在活跃状态",
	"目標不在活躍狀態",
	"目标不在暂停状态",
	"目標不在暫停狀態",
	"There is no active goal right now",
	"The goal is already in a terminal state",
	"Goal creation failed",
	"The goal is not active",
	"The goal is not paused",
}

// goalHandlerSuccessPrefixes are first lines the goal handler emits after a
// landed call. "当前没有活跃目标" is a failure and is matched earlier.
var goalHandlerSuccessPrefixes = []string{
	"目标已创建",
	"计划已保存",
	"步骤 ",
	"目标已完成",
	"目标失败",
	"目标已暂停",
	"目标已恢复",
	"目标已清除",
	"當前沒有目標",
	"[>>] 當前目標",
	"[||] 當前目標",
	"[!!] 當前目標",
	"[OK] 當前目標",
	"[ERR] 當前目標",
	"[?] 當前目標",
	"目標已創建",
	"計劃已保存",
	"目標已完成",
	"目標失敗",
	"目標已暫停",
	"目標已恢復",
	"目標已清除",
	"当前没有目标",
	"目标 [",
	"[>>] 当前目标",
	"[||] 当前目标",
	"[!!] 当前目标",
	"[OK] 当前目标",
	"[ERR] 当前目标",
	"[?] 当前目标",
	"Goal created",
	"Plan saved",
	"Goal completed",
	"Goal failed",
	"Goal paused",
	"Goal resumed",
	"Goal cleared",
	"There is no goal",
	"[>>] current goal",
	"[||] current goal",
	"[!!] current goal",
	"[OK] current goal",
	"[ERR] current goal",
	"[?] current goal",
}

// goalClosingPrefixes are landed goal handler lines that end the goal this
// turn was driving. The handler call landed, so the outcome stays OK; the
// host loop reads this to stop pushing work after the goal closed.
var goalClosingPrefixes = []string{
	"目标已完成",
	"目标失败",
	"目标已暂停",
	"目标已清除",
	"目標已完成",
	"目標失敗",
	"目標已暫停",
	"目標已清除",
	"Goal completed",
	"Goal failed",
	"Goal paused",
	"Goal cleared",
}

func goalHandlerClosedGoal(text string) bool {
	first := goalOutcomeFirstLine(text)
	if first == "" {
		return false
	}
	for _, prefix := range goalClosingPrefixes {
		if strings.HasPrefix(first, prefix) {
			return true
		}
	}
	return false
}

// GoalToolReportedFailure is the goal handler's own refusal. A saved plan, a
// recorded step, and a recorded complete are success even when the body
// quotes 失败, 执行失败, or 已保存. Re-parsing that prose with ToolTextFailure
// told the model the write failed, so it never called complete and the row
// stayed active.
func GoalToolReportedFailure(text string) bool {
	first := goalOutcomeFirstLine(text)
	if first == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(first), "goal unavailable") {
		return true
	}
	for _, prefix := range goalToolFailurePrefixes {
		if strings.HasPrefix(first, prefix) {
			return true
		}
	}
	return false
}

// GoalToolExecutionResult classifies one goal tool result. Handler success
// lines stay successful without a body scan. Handler refusals stay failures;
// a refusal that stopped the goal in the same call still ends the goal turn.
// Any other text (a system rejection, an unknown tool, a panic) keeps the
// generic classifier.
func GoalToolExecutionResult(text string) agent.ToolExecutionResult {
	if GoalToolReportedFailure(text) {
		return agent.ToolExecutionResult{
			Result:       text,
			Outcome:      agent.ToolExecutionOutcomeError,
			EndsGoalTurn: goalFailureClosedGoal(text),
		}
	}
	if goalHandlerSuccessLine(text) {
		return agent.ToolExecutionResult{
			Result:       text,
			Outcome:      agent.ToolExecutionOutcomeOK,
			EndsGoalTurn: goalHandlerClosedGoal(text),
		}
	}
	return ToolTextResult(text)
}

// goalFailureClosedGoal reports a refusal that still closed the goal this
// turn was driving: the call was refused because the work did not pass, but
// the same call stopped the goal (the host's verifying rounds ran out). The
// outcome stays an error because the completion was refused; the turn still
// ends, or the loop would push another round at a stopped goal.
func goalFailureClosedGoal(text string) bool {
	return strings.Contains(text, goal.VerifyRoundsExhaustedNotice)
}

func goalHandlerSuccessLine(text string) bool {
	first := goalOutcomeFirstLine(text)
	if first == "" {
		return false
	}
	for _, prefix := range goalHandlerSuccessPrefixes {
		if strings.HasPrefix(first, prefix) {
			return true
		}
	}
	return false
}

func goalOutcomeFirstLine(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	first = strings.TrimSpace(first)
	// Strip leading CommonMark ATX heading prefix (1-6 '#' followed by space
	// or tab, e.g. "### 目标已完成") or outer bold wrapper so formatted
	// closeout reports still match the first-line outcome contract.
	if stripped := strings.TrimLeft(first, "#"); len(stripped) < len(first) && len(first)-len(stripped) <= 6 &&
		(strings.HasPrefix(stripped, " ") || strings.HasPrefix(stripped, "\t")) {
		first = strings.TrimSpace(stripped)
	}
	if len(first) > 4 && strings.HasPrefix(first, "**") && strings.HasSuffix(first, "**") {
		first = strings.TrimSpace(first[2 : len(first)-2])
	}
	return first
}
