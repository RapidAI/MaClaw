package agent

import (
	"strings"
	"testing"
)

// Bot 1 (2026-12-10): the turn was stopped by the drift guard and the
// receipt told the person "同样的操作刚才已经成功过了". The build had never
// completed. The stop sentence is the person's verdict on the whole turn,
// so it must state only what is true: one call returned the same result,
// which says nothing about whether the TASK succeeded.

func TestDriftStopSentenceDoesNotClaimTheTaskSucceeded(t *testing.T) {
	// The sentence that ends a drifted turn.
	if strings.Contains(driftStopText(false), "已经执行成功") {
		t.Fatalf("the stop claims a success: %q", driftStopText(false))
	}
	if !strings.Contains(driftStopText(false), "停止重复") {
		t.Fatalf("the stop does not say what it did: %q", driftStopText(false))
	}
	// A skipped call is a different fact: the payload had already landed,
	// so this call did not run.
	skip := driftStopText(true)
	if !strings.Contains(skip, "这次没有再执行") {
		t.Fatalf("the skip is not named: %q", skip)
	}
	if !strings.Contains(skip, "停止重复") {
		t.Fatalf("the skip does not say what it did: %q", skip)
	}
}

// The model's own words about a tool that was not on this turn's list are
// a handoff, not a finished report. Without this the loop ended the turn on
// the model's claim ("本机桌面工具本轮被限制，无法再执行构建命令") and the
// claim became the person's conclusion (Bot 1, 2026-12-10).
func TestRestrictedToolSelfReportIsAHandoff(t *testing.T) {
	for _, said := range []string{
		"本机桌面工具本轮被限制，无法再执行构建命令。",
		"我这边卡在继续编译这一步：桌面工具被限制了，不能执行构建命令。",
		"工具不可用，我不能再执行这条命令了。",
		"这个工具用不了，我没法再执行构建。",
	} {
		if !answerHandsWorkBackToUser(said) {
			t.Fatalf("not treated as a handoff: %q", said)
		}
	}
	// A finished report that mentions a limit is still a finished report.
	for _, said := range []string{
		"构建完成了，二进制在 build/ 下。",
		"沙箱里的编译器版本太旧，这次改不了。",
	} {
		if answerHandsWorkBackToUser(said) {
			t.Fatalf("a finished report was treated as a handoff: %q", said)
		}
	}
}

// A spent budget is a real dead end, not a restriction to work around.
// The sentence looks like a tool refusal ("我无法再执行 bash"), but
// continuing would only spend one more turn against the same exhausted
// budget, so it must stay a final answer (2026-12-10 review of the
// phrase list).
func TestSpentBudgetIsNotAHandoff(t *testing.T) {
	for _, said := range []string{
		"当前对话的工具调用额度已耗尽，我无法再执行 bash/curl。请输入 /new 开启新对话。",
		"当前工具调用配额已用完，无法再请求视频接口。",
		"本轮的构建预算不足，我不能再执行这条命令了。",
	} {
		if answerHandsWorkBackToUser(said) {
			t.Fatalf("a spent budget was treated as a handoff: %q", said)
		}
	}
}
