package goal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/verify"
)

type stubRunner struct {
	calls []string
	exit  int
	err   error
}

func (r *stubRunner) RunVerificationCommand(ctx context.Context, command, workingDir string) (CommandResult, error) {
	r.calls = append(r.calls, command+"@"+workingDir)
	if r.err != nil {
		return CommandResult{}, r.err
	}
	return CommandResult{ExitCode: r.exit, Measured: true, Output: "output"}, nil
}

func TestParseVerificationPlanAcceptsObjectsAndJSON(t *testing.T) {
	checks, err := ParseVerificationPlan([]interface{}{
		map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
	})
	if err != nil || len(checks) != 1 {
		t.Fatalf("checks=%#v err=%v", checks, err)
	}
	if checks[0].Criterion != "构建通过" || checks[0].Command != "go build ./..." {
		t.Fatalf("check = %#v", checks[0])
	}
	encoded, err := ParseVerificationPlan("[{\"criterion\":\"构建通过\",\"command\":\"go build ./...\"}]")
	if err != nil || len(encoded) != 1 || encoded[0].Command != "go build ./..." {
		t.Fatalf("encoded=%#v err=%v", encoded, err)
	}
	if none, err := ParseVerificationPlan(nil); err != nil || none != nil {
		t.Fatalf("none=%#v err=%v", none, err)
	}
}

func TestParseVerificationPlanRejectsIncompleteEntry(t *testing.T) {
	if _, err := ParseVerificationPlan([]interface{}{
		map[string]interface{}{"criterion": "构建通过"},
	}); err == nil {
		t.Fatal("a check without a command must be refused")
	}
	if _, err := ParseVerificationPlan([]interface{}{"go build ./..."}); err == nil {
		t.Fatal("a bare string is not a check")
	}
}

func TestDeliveryFactsOnlyNamesMentionedCriteria(t *testing.T) {
	facts := DeliveryFacts("已完成 构建通过，其余略", []string{"构建通过", "测试通过"})
	if len(facts) != 1 {
		t.Fatalf("facts = %#v", facts)
	}
	if facts[0].Kind != verify.KindResponseDelivery || facts[0].Criterion != "构建通过" {
		t.Fatalf("fact = %#v", facts[0])
	}
}

func TestCommandFactSeparatesPassFailAndUnmeasured(t *testing.T) {
	check := VerificationCheck{Criterion: "构建通过", Command: "go build ./..."}
	passed := CommandFact(check, CommandResult{ExitCode: 0, Measured: true})
	if passed.Kind != verify.KindCommandVerified {
		t.Fatalf("kind = %q", passed.Kind)
	}
	failed := CommandFact(check, CommandResult{ExitCode: 2, Measured: true, Output: "boom"})
	if failed.Kind != verify.KindCommandFailed {
		t.Fatalf("kind = %q", failed.Kind)
	}
	unmeasured := CommandFact(check, CommandResult{Measured: false, Err: "命令未启动"})
	if unmeasured.Kind != verify.KindCommandUnverified {
		t.Fatalf("kind = %q", unmeasured.Kind)
	}
}

func TestAssessVerificationBlocksOnFailedCommand(t *testing.T) {
	g := &Goal{
		AcceptanceCriteria: []string{"构建通过", "测试通过"},
		Verification: &Verification{Plan: []VerificationCheck{
			{Criterion: "构建通过", Command: "go build ./..."},
		}},
	}
	facts := []verify.Fact{
		{Kind: verify.KindResponseDelivery, Criterion: "构建通过"},
		{Kind: verify.KindResponseDelivery, Criterion: "测试通过"},
		{Kind: verify.KindCommandFailed, Criterion: "构建通过", Summary: "exit=2"},
	}
	decision := AssessVerification(g, facts)
	if decision.Complete {
		t.Fatal("a failed command must keep the goal open")
	}
	if len(decision.Gaps) != 1 || decision.Gaps[0] != "构建通过" {
		t.Fatalf("gaps = %#v", decision.Gaps)
	}
}

func TestAssessVerificationAcceptsDeliveryWhenNoRunnerMeasured(t *testing.T) {
	g := &Goal{
		AcceptanceCriteria: []string{"写一篇安装指南"},
		Verification:       &Verification{},
	}
	facts := DeliveryFacts("写一篇安装指南", g.AcceptanceCriteria)
	decision := AssessVerification(g, facts)
	if !decision.Complete {
		t.Fatalf("a deliverable-only goal must still close: %#v", decision)
	}
	if len(decision.Unverified) != 1 {
		t.Fatalf("unverified = %#v", decision.Unverified)
	}
}

func TestVerifyWithRunnerRunsTheDeclaredPlan(t *testing.T) {
	g := &Goal{
		AcceptanceCriteria: []string{"构建通过"},
		ProjectPath:        "/repo",
		Verification: &Verification{Plan: []VerificationCheck{
			{Criterion: "构建通过", Command: "go build ./..."},
		}},
	}
	runner := &stubRunner{exit: 0}
	decision := VerifyWithRunner(context.Background(), g, "构建通过", runner)
	if len(runner.calls) != 1 || runner.calls[0] != "go build ./...@/repo" {
		t.Fatalf("calls = %#v", runner.calls)
	}
	if !decision.Complete {
		t.Fatalf("decision = %#v", decision)
	}
	if decision.Scope != verify.ScopeDirect {
		t.Fatalf("scope = %q", decision.Scope)
	}
}

func TestEnterVerifyPhaseStopsAfterMaxRounds(t *testing.T) {
	store := NewStore("")
	g, err := store.Set("u", "修复构建")
	if err != nil {
		t.Fatal(err)
	}
	decision := CompletionDecision{Gaps: []string{"构建通过"}}
	for round := 1; round <= MaxVerifyRounds; round++ {
		outcome := EnterVerifyPhase(store, "u", g, decision)
		if outcome.Status != StatusActive {
			t.Fatalf("round %d status = %q", round, outcome.Status)
		}
		g = store.Get("u")
		if g.EffectivePhase() != PhaseVerify {
			t.Fatalf("round %d phase = %q", round, g.EffectivePhase())
		}
		if g.Verification == nil || g.Verification.Rounds != round {
			t.Fatalf("round %d record = %#v", round, g.Verification)
		}
	}
	outcome := EnterVerifyPhase(store, "u", g, decision)
	if outcome.Status != StatusFailed {
		t.Fatalf("status = %q", outcome.Status)
	}
	if !strings.Contains(outcome.Message, "错误: 不能完成目标") {
		t.Fatalf("message = %q", outcome.Message)
	}
	if !strings.Contains(outcome.Message, VerifyRoundsExhaustedNotice) {
		t.Fatalf("message must carry the stop notice the tool classifier reads: %q", outcome.Message)
	}
}

// TestEnterVerifyPhaseNamesThePlanRevisionPath pins the structural-gap exit.
// A gap the project layout itself makes impossible (the declared command
// cannot pass whatever the work does) has no "fix and resubmit" repair, and a
// refusal that names only that repair pushes the model into looping until the
// rounds run out or failing by hand a goal whose deliverable is done. The
// refusal must name goal(action="plan") revision as the way out, while the
// first line stays the failure vocabulary the tool classifier reads.
func TestEnterVerifyPhaseNamesThePlanRevisionPath(t *testing.T) {
	store := NewStore("")
	g, err := store.Set("u", "按移植计划彻底完成彻底工作")
	if err != nil {
		t.Fatal(err)
	}
	decision := CompletionDecision{Gaps: []string{"在工作区执行 go test ./... 退出码为 0"}}
	outcome := EnterVerifyPhase(store, "u", g, decision)
	if outcome.Status != StatusActive {
		t.Fatalf("status = %q", outcome.Status)
	}
	if first, _, _ := strings.Cut(outcome.Message, "\n"); first != "错误: 不能完成目标" {
		t.Fatalf("first line must stay the refusal vocabulary the classifier reads: %q", first)
	}
	if !strings.Contains(outcome.Message, `goal(action="plan")`) {
		t.Fatalf("refusal must name the plan-revision exit: %q", outcome.Message)
	}
	if !strings.Contains(outcome.Message, "验收意图不变") {
		t.Fatalf("the revision exit must keep the acceptance intent: %q", outcome.Message)
	}
}

// TestSavePlanWithVerificationDropsThePreviousMeasurement keeps a re-plan
// honest. The gaps and facts of the previous plan described a plan that no
// longer exists, and reporting them beside the new one would be a lie. The
// round counter survives, so a re-plan cannot buy more verifying rounds.
// TestParseVerificationPlanRefusesMoreThanTheCap keeps a declared check from
// disappearing. A dropped check is a check the model believes in and the
// host never runs.
func TestParseVerificationPlanRefusesMoreThanTheCap(t *testing.T) {
	entries := make([]interface{}, 0, MaxVerificationChecks+1)
	for i := 0; i <= MaxVerificationChecks; i++ {
		entries = append(entries, map[string]interface{}{
			"criterion": fmt.Sprintf("标准 %d", i),
			"command":   fmt.Sprintf("echo %d", i),
		})
	}
	if _, err := ParseVerificationPlan(entries); err == nil {
		t.Fatal("a plan with more checks than the cap must be refused")
	}
}

// TestParseVerificationPlanLengthErrorStatesTheCap pins the over-length error.
// A blind "too long" cost a whole planning round in the field: the model had
// to guess how short to make the command before the plan would save.
func TestParseVerificationPlanLengthErrorStatesTheCap(t *testing.T) {
	_, err := ParseVerificationPlan([]interface{}{
		map[string]interface{}{
			"criterion": "测试通过",
			"command":   strings.Repeat("go test ./...", 40),
		},
	})
	if err == nil {
		t.Fatal("an over-length command must be refused")
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("max %d", MaxVerificationCommandRunes)) {
		t.Fatalf("the error must state the cap: %v", err)
	}
}

// TestParseVerificationPlanRefusesDuplicateCriteria keeps the grading
// unambiguous: two commands for one criterion would leave it unclear which
// one graded it.
func TestParseVerificationPlanRefusesDuplicateCriteria(t *testing.T) {
	_, err := ParseVerificationPlan([]interface{}{
		map[string]interface{}{"criterion": "构建通过", "command": "go build ./..."},
		map[string]interface{}{"criterion": "构建通过", "command": "go test ./..."},
	})
	if err == nil {
		t.Fatal("two checks for one criterion must be refused")
	}
}

// TestFormatVerificationReportShowsTheGapsAndPlan pins the status readout. A
// model that asks for the goal status must be able to see why the host is
// sending it back.
func TestFormatVerificationReportShowsTheGapsAndPlan(t *testing.T) {
	g := &Goal{
		Verification: &Verification{
			State:  VerifyStateGaps,
			Rounds: 2,
			Gaps:   []string{"构建\n通过"},
			Plan:   []VerificationCheck{{Criterion: "构建通过", Command: "go build ./..."}},
		},
	}
	report := FormatVerificationReport(g)
	if !strings.Contains(report, "宿主核验: 未通过") {
		t.Fatalf("report = %q", report)
	}
	if !strings.Contains(report, "未通过: 构建 通过") {
		t.Fatalf("the gap must be on one line: %q", report)
	}
	if !strings.Contains(report, "go build ./...") {
		t.Fatalf("the report must name the declared check: %q", report)
	}
	if !strings.Contains(report, "2/3") {
		t.Fatalf("the report must carry the round counter: %q", report)
	}
	if got := FormatVerificationReport(&Goal{}); got != "" {
		t.Fatalf("a goal without a record has nothing to report: %q", got)
	}
}

// TestValidateVerificationPlanAppliesTheHostPolicy pins the plan-time
// policy. A host that cannot run commands passes a nil policy and the plan is
// accepted as it always was.
func TestValidateVerificationPlanAppliesTheHostPolicy(t *testing.T) {
	checks := []VerificationCheck{{Criterion: "构建通过", Command: "go build ./..."}}
	if err := ValidateVerificationPlan(checks, nil); err != nil {
		t.Fatalf("a host without a policy must accept the plan: %v", err)
	}
	if err := ValidateVerificationPlan(checks, func(command string) string { return "" }); err != nil {
		t.Fatalf("a policy that allows the command must accept the plan: %v", err)
	}
	err := ValidateVerificationPlan(checks, func(command string) string { return "命令不被允许" })
	if err == nil {
		t.Fatal("a policy that refuses the command must refuse the plan")
	}
	if !strings.Contains(err.Error(), "验证命令被安全策略拒绝") {
		t.Fatalf("err = %v", err)
	}
}

// TestFormatVerificationSummaryRendersTheCloseoutLine pins the closeout the
// two hosts share: what the host measured, what failed, and what was never
// measured.
func TestFormatVerificationSummaryRendersTheCloseoutLine(t *testing.T) {
	g := &Goal{
		Verification: &Verification{
			State:      VerifyStateGaps,
			Rounds:     1,
			Gaps:       []string{"构建通过"},
			Unverified: []string{"文档完善"},
			Facts: []verify.Fact{{
				Kind:    verify.KindCommandUnverified,
				Summary: "验证命令未能执行：验证命令被安全策略拒绝：[system rejected] Raw ssh command execution through bash is disabled.",
			}},
		},
	}
	summary := FormatVerificationSummary(g)
	if !strings.Contains(summary, "宿主核验：未通过") {
		t.Fatalf("summary = %q", summary)
	}
	if !strings.Contains(summary, "未通过：构建通过") {
		t.Fatalf("summary = %q", summary)
	}
	if !strings.Contains(summary, "未实测：文档完善") {
		t.Fatalf("summary = %q", summary)
	}
	if strings.Contains(summary, "[system rejected]") {
		t.Fatalf("the row must not carry the raw host rejection text: %q", summary)
	}
	if !strings.Contains(summary, "宿主未实测") {
		t.Fatalf("summary = %q", summary)
	}
	if got := FormatVerificationSummary(&Goal{}); got != "" {
		t.Fatalf("a goal without a record has nothing to report: %q", got)
	}
}

func TestSavePlanWithVerificationDropsThePreviousMeasurement(t *testing.T) {
	store := NewStore("")
	g, err := store.Set("u", "让构建通过", WithAcceptanceCriteria([]string{"构建通过"}))
	if err != nil {
		t.Fatal(err)
	}
	checks := []VerificationCheck{{Criterion: "构建通过", Command: "exit 1"}}
	if err := store.SavePlanWithVerification("u", g.GoalID, "理解", []Step{{Title: "步骤"}}, []string{"构建通过"}, checks); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveVerification("u", g.GoalID, &Verification{
		State:  VerifyStateGaps,
		Rounds: 2,
		Gaps:   []string{"构建通过"},
		Facts: []verify.Fact{{
			Kind:      verify.KindCommandFailed,
			Source:    "goal_host",
			Criterion: "构建通过",
			Summary:   "验证命令未通过（exit=1）",
		}},
		Plan: checks,
	}); err != nil {
		t.Fatal(err)
	}
	// The model re-plans, this time without a verification plan.
	if err := store.SavePlanWithVerification("u", g.GoalID, "新理解", []Step{{Title: "新步骤"}}, []string{"构建通过"}, nil); err != nil {
		t.Fatal(err)
	}
	got := store.Get("u")
	if got.Verification == nil {
		t.Fatal("verification record missing")
	}
	if len(got.Verification.Gaps) != 0 || len(got.Verification.Facts) != 0 || len(got.Verification.Coverage) != 0 {
		t.Fatalf("the old measurement must not survive a new plan: %#v", got.Verification)
	}
	if got.Verification.State != VerifyStateNone {
		t.Fatalf("state = %q, want none", got.Verification.State)
	}
	if got.Verification.Rounds != 2 {
		t.Fatalf("rounds = %d, want 2", got.Verification.Rounds)
	}
	if got.EffectivePhase() != PhaseExecute {
		t.Fatalf("phase = %q, want execute", got.EffectivePhase())
	}
}

func TestSavePlanWithVerificationRejectsUnknownCriterion(t *testing.T) {
	store := NewStore("")
	g, err := store.Set("u", "修复构建")
	if err != nil {
		t.Fatal(err)
	}
	err = store.SavePlanWithVerification("u", g.GoalID, "理解", []Step{{Title: "步骤"}}, []string{"构建通过"},
		[]VerificationCheck{{Criterion: "别的标准", Command: "go build ./..."}})
	if err == nil {
		t.Fatal("a check for an unknown criterion must be refused")
	}
}

func TestVerificationPlanSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	g, err := store.Set("u", "修复构建", WithProjectPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	checks := []VerificationCheck{{Criterion: "构建通过", Command: "go build ./..."}}
	if err := store.SavePlanWithVerification("u", g.GoalID, "理解", []Step{{Title: "步骤"}}, []string{"构建通过"}, checks); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveVerification("u", g.GoalID, &Verification{State: VerifyStateGaps, Rounds: 1, Gaps: []string{"构建通过"}}); err != nil {
		t.Fatal(err)
	}

	reopened := NewStore(dir)
	loaded := reopened.Get("u")
	if loaded == nil || loaded.Verification == nil {
		t.Fatalf("verification record lost: %#v", loaded)
	}
	if len(loaded.Verification.Plan) != 1 || loaded.Verification.Plan[0].Command != "go build ./..." {
		t.Fatalf("plan = %#v", loaded.Verification.Plan)
	}
	if loaded.Verification.Rounds != 1 || len(loaded.Verification.Gaps) != 1 {
		t.Fatalf("record = %#v", loaded.Verification)
	}
}

// TestVerificationTotalTimeoutScalesWithThePlan pins the shared budget.
//
// Every host runs the same plan under the same rules, so the time the plan
// gets must be the same on every host: a host that gave a plan five minutes
// while another gave it fifteen would report the very same work as verified
// in one place and unmeasured in the other, and the difference would read as
// a difference in the work.
func TestVerificationTotalTimeoutScalesWithThePlan(t *testing.T) {
	one := VerificationTotalTimeout([]VerificationCheck{{Criterion: "a", Command: "exit 0"}})
	three := VerificationTotalTimeout([]VerificationCheck{{}, {}, {}})
	if three <= one {
		t.Fatalf("a bigger plan needs a bigger budget: one=%s three=%s", one, three)
	}
	if three > VerificationMaxTotalTimeout {
		t.Fatalf("the budget must stay capped: %s", three)
	}
	if empty := VerificationTotalTimeout(nil); empty <= 0 {
		t.Fatalf("budget = %s", empty)
	}
	big := make([]VerificationCheck, MaxVerificationChecks)
	if got := VerificationTotalTimeout(big); got != VerificationMaxTotalTimeout {
		t.Fatalf("a maximal plan must hit the cap: got %s want %s", got, VerificationMaxTotalTimeout)
	}
	// The unit matters: an untyped constant here would be nanoseconds, and the
	// deadline would expire before the first command started.
	if VerificationCommandTimeout < time.Second {
		t.Fatalf("the per-command budget must be in seconds, not nanoseconds: %s", VerificationCommandTimeout)
	}
}

// TestGoalReplacedMessageKeepsOneWording pins the message every host uses
// when the store refused a status update.
//
// The hosts must say the same thing: a model that reads "目标已完成" for a
// goal the store never closed would move on, and the next turn would try to
// complete a goal that no longer exists.
func TestGoalReplacedMessageKeepsOneWording(t *testing.T) {
	if got := GoalReplacedMessage("完成"); got != "错误: 目标已被取消或替换，无法完成。" {
		t.Fatalf("message = %q", got)
	}
	if got := GoalReplacedMessage("标记失败"); !strings.Contains(got, "无法标记失败") {
		t.Fatalf("message = %q", got)
	}
	if got := GoalReplacedMessage(""); !strings.Contains(got, "该操作未生效") {
		t.Fatalf("message = %q", got)
	}
}

func TestVerificationRecordIsRemovedWithTheGoal(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	g, err := store.Set("u", "修复构建")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveVerification("u", g.GoalID, &Verification{State: VerifyStateGaps}); err != nil {
		t.Fatal(err)
	}
	store.Clear("u")
	if _, err := os.Stat(filepath.Join(dir, "goals.db")); err != nil {
		t.Fatalf("goals.db missing: %v", err)
	}
	reopened := NewStore(dir)
	if loaded := reopened.Get("u"); loaded != nil {
		t.Fatalf("cleared goal came back: %#v", loaded)
	}
}
