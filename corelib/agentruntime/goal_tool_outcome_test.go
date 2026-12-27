package agentruntime

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// TestGoalToolSharedRefusalsStayFailures pins the refusal wording the
// goal kernel owns.
//
// The model reads the outcome of the tool call. A refusal that classified as
// a success would let the model move on while the goal was still open: it
// would believe the goal was completed, replaced, or still verifying.
func TestGoalToolSharedRefusalsStayFailures(t *testing.T) {
	for _, refusal := range []string{
		goal.GoalReplacedMessage("完成"),
		goal.GoalReplacedMessage("标记失败"),
		goal.VerifyPhaseStepRefusal,
	} {
		if !GoalToolReportedFailure(refusal) {
			t.Fatalf("a refusal must read as a failure: %q", refusal)
		}
		if got := GoalToolExecutionResult(refusal); got.Outcome != agent.ToolExecutionOutcomeError {
			t.Fatalf("outcome = %s for %q", got.Outcome, refusal)
		}
	}
}

// TestGoalToolTerminalResultsEndTheGoalTurn pins the structured end-of-goal
// marker. A landed closeout, fail, pause or clear ends the goal this turn was
// driving: the working-state done-check must not invent another tool round
// after it. The outcome stays OK because the handler call landed.
func TestGoalToolTerminalResultsEndTheGoalTurn(t *testing.T) {
	for _, closing := range []string{
		"目标已完成\n总结: 性能提升20%",
		"### 目标已完成\n\n**目标**：提升性能",
		"### **目标已完成**\n\n**目标**：提升性能",
		"### Goal completed\n\n**Goal:** ship it",
		"### 目标失败\n\n**原因**：验收未过",
		"### Goal failed\n\n**Reason:** build failed",
		goal.FormatCompletionReport(&goal.Goal{Objective: "提升性能"}, "性能提升20%"),
		"目标失败\n原因: 验收未过，不能收尾",
		"目标已暂停: 等待用户确认\n使用 goal(action=\"resume\") 或发送 /goal resume 恢复。",
		"目标已清除。",
		"目標失敗\n原因: 验收未过",
		"Goal failed\nGoal: 做游戏\nReason: 验收未过",
		"Goal completed\nGoal: 做游戏",
		"Goal paused: 等待用户确认",
		"Goal cleared.",
		"目标失败: 读取配置\n原因: 步骤 1 失败：没有编译器",
		"Goal failed\nGoal: 做游戏\nReason: 步骤 1 失败：没有编译器",
	} {
		got := GoalToolExecutionResult(closing)
		if got.Outcome != agent.ToolExecutionOutcomeOK {
			t.Fatalf("closing goal outcome = %s for %q", got.Outcome, closing)
		}
		if !got.EndsGoalTurn {
			t.Fatalf("closing goal did not end the turn: %q", closing)
		}
	}
	for _, open := range []string{
		"计划已保存\n理解: 交付游戏",
		"步骤 1 已完成: 结果已保存，旧方案失败已排除",
		"步骤 1 仍在进行：骨架已写",
		"[ERR] 当前目标 [failed]\n理解: 上一轮执行失败",
		"目标不在活跃状态（当前: paused），无法暂停。",
		"错误: 不能完成目标\n总结未覆盖验收标准：性能提升20%",
		"####### 目标已完成",
	} {
		if got := GoalToolExecutionResult(open); got.EndsGoalTurn {
			t.Fatalf("non-closing goal result ended the turn: %q", open)
		}
	}
}

func TestGoalToolReportedFailureIgnoresPlanProse(t *testing.T) {
	plan := "计划已保存\n理解: 上一轮执行失败，日志里有 error: unavailable，只是被复核。\n"
	if !ToolTextFailure(plan) {
		t.Fatal("generic classifier should still flag 执行失败 in the plan body")
	}
	if GoalToolReportedFailure(plan) {
		t.Fatalf("plan prose classified as failure: %q", plan)
	}
	for _, success := range []string{
		"目标已完成\n总结: 性能提升20%",
		"目标失败\n原因: 无法收尾",
		"步骤 1 已完成: 结果已保存，旧方案失败已排除",
		"步骤 1 已完成: 失败: 旧路径已排除",
		"目標已創建\n目標: 做遊戲",
		"計劃已保存\n理解: 上一轮执行失败，日志里有 error: unavailable，只是被复核。\n",
	} {
		if GoalToolReportedFailure(success) {
			t.Fatalf("success classified as failure: %q", success)
		}
		if got := GoalToolExecutionResult(success); got.Outcome != agent.ToolExecutionOutcomeOK {
			t.Fatalf("handler success = %s for %q", got.Outcome, success)
		}
	}
	if got := GoalToolExecutionResult(plan); got.Outcome != agent.ToolExecutionOutcomeOK {
		t.Fatalf("plan prose = %s", got.Outcome)
	}
	status := "[ERR] 当前目标 [failed]\n理解: 上一轮执行失败"
	if got := GoalToolExecutionResult(status); got.Outcome != agent.ToolExecutionOutcomeOK {
		t.Fatalf("status read = %s", got.Outcome)
	}
	bare := "[ERR] 工具执行失败"
	if got := GoalToolExecutionResult(bare); got.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("bare status mark = %s", got.Outcome)
	}
	for _, failure := range []string{
		"错误: 不能完成目标\n总结未覆盖验收标准：性能提升20%",
		"错误: 当前没有活跃目标",
		"错误: 目标已处于终态（failed）",
		"错误: 目标不在活跃状态（当前: paused），无法暂停。",
		"错误: 目标不在暂停状态（当前: active），无法恢复。",
		"错误: 步骤更新后目标丢失",
		"错误: 缺少 objective 参数（目标描述）",
		"错误: 没有声明任何步骤",
		"已有活跃目标（active）：提升20%",
		"目标不在活跃状态（当前: paused），无法暂停。",
		"目标不在暂停状态（当前: active），无法恢复。",
		"goal unavailable: coding session owner is missing",
		"未知 goal action: pause（支持: create/plan/step/complete/fail/get）",
		// The handler localizes refusals: Traditional Chinese and English
		// variants must stay failures, or a refused complete/fail reads as a
		// landed success and the loop pushes another round at a stopped goal.
		"錯誤: 不能完成目標\n總結未覆蓋驗收標準：性能提升20%",
		"錯誤: 當前沒有活躍目標",
		"錯誤: 目標已處於終態（failed）",
		"錯誤: 目標不在活躍狀態（當前: paused），無法暫停。",
		"錯誤: 目標不在暫停狀態（當前: active），無法恢復。",
		"當前沒有活躍目標。",
		"目標已處於終態（failed），無需再次完成。",
		"目標不在活躍狀態（當前: paused），無法暫停。",
		"目標不在暫停狀態（當前: active），無法恢復。",
		"創建目標失敗: duplicate goal",
		"There is no active goal right now.",
		"The goal is already in a terminal state (failed); no need to complete it again.",
		"The goal is already in a terminal state (failed).",
		"The goal is not active (current: paused); cannot pause.",
		"The goal is not paused (current: active); cannot resume.",
		"Goal creation failed: duplicate goal",
	} {
		if !GoalToolReportedFailure(failure) {
			t.Fatalf("handler refusal classified as success: %q", failure)
		}
		got := GoalToolExecutionResult(failure)
		if got.Outcome != agent.ToolExecutionOutcomeError || got.EndsGoalTurn {
			t.Fatalf("handler refusal classification = %+v for %q", got, failure)
		}
	}
	for _, boundary := range []string{
		"[system rejected] tool not permitted",
		"Error: there is no active goal",
		"Unknown tool: goal",
		"Tool execution panicked: boom",
		"tool execution interrupted: context canceled",
	} {
		if GoalToolReportedFailure(boundary) {
			t.Fatalf("transport text matched the handler contract: %q", boundary)
		}
		if got := GoalToolExecutionResult(boundary); got.Outcome != agent.ToolExecutionOutcomeError {
			t.Fatalf("transport text = %s for %q", got.Outcome, boundary)
		}
	}
}

// TestGoalToolVerifyRoundsExhaustedRefusalEndsTheGoalTurn pins the refusal
// that still closed the goal: the completion was refused (outcome error) and
// the same call stopped the goal because the host's verifying rounds ran out,
// so the turn ends instead of looping on a stopped goal. A refusal that left
// the goal open keeps pushing.
func TestGoalToolVerifyRoundsExhaustedRefusalEndsTheGoalTurn(t *testing.T) {
	store := goal.NewStore("")
	g, err := store.Set("u", "修复构建")
	if err != nil {
		t.Fatal(err)
	}
	decision := goal.CompletionDecision{Gaps: []string{"构建通过"}}
	for round := 1; round <= goal.MaxVerifyRounds; round++ {
		if outcome := goal.EnterVerifyPhase(store, "u", g, decision); outcome.Status != goal.StatusActive {
			t.Fatalf("round %d status = %q", round, outcome.Status)
		}
		g = store.Get("u")
	}
	outcome := goal.EnterVerifyPhase(store, "u", g, decision)
	if !strings.Contains(outcome.Message, goal.VerifyRoundsExhaustedNotice) {
		t.Fatalf("message = %q", outcome.Message)
	}
	got := GoalToolExecutionResult(outcome.Message)
	if got.Outcome != agent.ToolExecutionOutcomeError {
		t.Fatalf("refused completion outcome = %s", got.Outcome)
	}
	if !got.EndsGoalTurn {
		t.Fatalf("a refusal that stopped the goal did not end the turn: %q", outcome.Message)
	}
	stillOpen := GoalToolExecutionResult("错误: 不能完成目标\n宿主核验未通过，以下验收标准没有通过主机实测：构建通过")
	if stillOpen.Outcome != agent.ToolExecutionOutcomeError || stillOpen.EndsGoalTurn {
		t.Fatalf("a refusal that left the goal open = %+v", stillOpen)
	}
}
