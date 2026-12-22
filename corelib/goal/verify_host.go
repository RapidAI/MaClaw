package goal

import (
	"context"
	"fmt"
	"strings"
)

// VerifyWithRunner grades the goal against the host's own measurements.
//
// The declared verification plan runs first: the host executes each command
// itself and reads the exit code. The completion summary covers the criteria
// no check covers, because for a pure answer task the deliverable is the
// reply and there is nothing else to measure.
//
// A nil runner leaves the goal graded on the deliverable alone. That is the
// right behaviour for a host that cannot run commands, and it is never the
// right behaviour for a host that can: a declared check the host skipped must
// not read as a check that passed.
func VerifyWithRunner(ctx context.Context, g *Goal, summary string, runner CommandRunner) CompletionDecision {
	if g == nil {
		return CompletionDecision{Complete: true}
	}
	facts := DeliveryFacts(summary, g.AcceptanceCriteria)
	if runner != nil && g.Verification != nil && len(g.Verification.Plan) > 0 {
		workingDir := strings.TrimSpace(g.ProjectPath)
		for _, check := range g.Verification.Plan {
			result, err := runner.RunVerificationCommand(ctx, check.Command, workingDir)
			if err != nil {
				result = CommandResult{Measured: false, Err: err.Error()}
			}
			facts = append(facts, CommandFact(check, result))
		}
	}
	return AssessVerification(g, facts)
}

// VerifyOutcome is what the host does after a completion attempt that did not
// pass the verification.
type VerifyOutcome struct {
	// Message is the text the host returns to the model.
	Message string
	// Status is the goal's status after the attempt: StatusActive when the
	// goal went back into the verifying phase, StatusFailed when the rounds
	// ran out, and the goal's own status when the result could not be
	// recorded at all.
	Status Status
	// Rounds is how many verifying rounds have run.
	Rounds int
}

// VerifyRoundsExhaustedNotice closes the refusal returned when a goal spent
// its verifying rounds without passing. EnterVerifyPhase stops the goal in
// the same call, so the message carries this fixed line: it is the contract
// the goal tool result classifier reads to end the host turn instead of
// pushing another round at a goal that is already stopped.
const VerifyRoundsExhaustedNotice = "宿主核验轮次已用尽，目标已停止。"

// EnterVerifyPhase records the gaps and puts the goal back into the verifying
// phase, so the next turn fixes what the host measured and asks to complete
// again.
//
// After MaxVerifyRounds rounds the goal is stopped instead of asked again: a
// goal that cannot satisfy its own acceptance criteria must not run forever.
func EnterVerifyPhase(store *Store, userID string, g *Goal, decision CompletionDecision) VerifyOutcome {
	rounds := 0
	var plan []VerificationCheck
	if g != nil && g.Verification != nil {
		rounds = g.Verification.Rounds
		plan = g.Verification.Plan
	}
	rounds++
	record := &Verification{
		State:      VerifyStateGaps,
		Rounds:     rounds,
		Gaps:       decision.Gaps,
		Unverified: decision.Unverified,
		Facts:      decision.Facts,
		Plan:       plan,
		Coverage:   decision.Coverage,
		Scope:      decision.Scope,
	}
	if rounds > MaxVerifyRounds {
		reason := fmt.Sprintf("宿主核验连续 %d 轮未通过：%s", rounds-1, strings.Join(decision.Gaps, "；"))
		if store != nil && g != nil {
			store.UpdateStatus(userID, g.GoalID, StatusFailed, reason)
		}
		return VerifyOutcome{
			Message: "错误: 不能完成目标\n" + reason + "\n" + VerifyRoundsExhaustedNotice,
			Status:  StatusFailed,
			Rounds:  rounds,
		}
	}
	if store != nil && g != nil {
		if err := store.SaveVerification(userID, g.GoalID, record); err != nil {
			// The record could not be stored: the goal was cancelled or
			// replaced while the host was measuring it. Blaming the work
			// for the goal's own disappearance would be a lie the model
			// would then try to fix.
			return VerifyOutcome{
				Message: "错误: 不能完成目标\n目标已变更或结束，宿主核验结果无法记录：" + err.Error(),
				Status:  g.Status,
				Rounds:  rounds,
			}
		}
		store.SetPhase(userID, g.GoalID, PhaseVerify)
	}
	// The refusal keeps the goal handler's own failure vocabulary: the tool
	// result must classify as a failure, or the model reads a blocked
	// completion as a landed one.
	//
	// The repair loop needs the plan-revision exit spelled out. A gap the
	// model can close with work is fixed and resubmitted; a gap the project
	// itself makes impossible (the declared command cannot pass in this
	// layout no matter what the work does) has no such fix, and a model left
	// with "fix it and resubmit" alone either loops until the rounds run out
	// or fails by hand a goal whose deliverable is done. Revising the plan is
	// the state machine's own way out -- it keeps the acceptance intent and
	// re-grounds the check in what the host can actually measure.
	return VerifyOutcome{
		Message: "错误: 不能完成目标\n宿主核验未通过，以下验收标准没有通过主机实测：" + strings.Join(decision.Gaps, "；") +
			"\n请实际修复这些问题后，再调用 goal(action=\"complete\", summary=\"...\") 重新提交。" +
			"\n若某条标准未通过的原因是结构性限制（验证命令在当前项目布局下无法成立，例如工作区根目录不是模块时 go test ./... 必然失败），而不是代码问题：" +
			"用 goal(action=\"plan\") 整份重投计划（其余标准与步骤原样保留），把该条验收标准与对应验证命令修订成项目里可执行的等价形式（验收意图不变），再按新计划执行并收尾。",
		Status: StatusActive,
		Rounds: rounds,
	}
}

// RecordVerificationPassed keeps the measurement that closed the goal, so the
// closeout row can show what the host actually ran.
func RecordVerificationPassed(store *Store, userID string, g *Goal, decision CompletionDecision) {
	if store == nil || g == nil {
		return
	}
	record := &Verification{
		State:      VerifyStatePassed,
		Unverified: decision.Unverified,
		Facts:      decision.Facts,
		Coverage:   decision.Coverage,
		Scope:      decision.Scope,
	}
	if g.Verification != nil {
		record.Rounds = g.Verification.Rounds
		record.Plan = g.Verification.Plan
	}
	_ = store.SaveVerification(userID, g.GoalID, record)
}
