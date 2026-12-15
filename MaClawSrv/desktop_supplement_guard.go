package main

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// desktopRunHasPendingSupplement reports whether the run has a user
// supplement queued that the agent loop has not folded into the conversation
// yet. It reads the process-local queue on the bound service; tests replace
// this var so the guard can be exercised without a service.
var desktopRunHasPendingSupplement = func(runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" || desktopAgentService == nil {
		return false
	}
	return desktopAgentService.HasPendingRunSupplement(runID)
}

func desktopSupplementPending(scope agentruntime.Scope) bool {
	return desktopRunHasPendingSupplement(scope.RunID)
}

// desktopSupplementGuardNote tells the model why the step it just asked for
// did not run. It deliberately carries no page flag, handoff marker or
// ask-user marker: the step is postponed until the next loop iteration, where
// TransformConversation folds the person's newest words into the conversation
// and the model re-plans. Returning a marker here would pause the run and let
// the terminal path reap the supplement as missed — the exact failure that
// left a bot asking to pay for an order the person had already replaced.
const desktopSupplementGuardNote = "USER_UPDATED_REQUEST: 用户刚刚补充或更改了要求，这条最新要求还没有进入模型上下文。旧的这一步已经搁置：不要重复这一步，也不要现在结束任务、交还桌面、请求接管或请用户支付、登录、验证；下一轮会带上用户最新要求，请按最新要求重新规划后再操作。"

// desktopWithSupplementGuard appends the guard note to an observation so the
// model still sees what the page said, but knows the next action must wait
// for the updated instruction.
func desktopWithSupplementGuard(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return desktopSupplementGuardNote
	}
	return text + "\n" + desktopSupplementGuardNote
}
