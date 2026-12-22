package goal

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/verify"
)

// The verifying phase.
//
// /goal used to end the moment the model called complete: the steps were all
// marked done and the completion summary had to mention every acceptance
// criterion. That check reads the model's own narration, so it can only prove
// that the model wrote something -- never that the work was done.
//
// The verifying phase replaces "the model says it is done" with "the host
// measured it". The plan may declare a verification plan: one host-run
// command per acceptance criterion. When the goal asks to complete, the host
// runs those commands itself, reads the exit code, and grades the criteria
// against what it measured. A command that failed opens a gap; the goal goes
// back into the verifying phase with the gap named, and the next turn fixes
// it and asks to complete again.
//
// The grading lives in corelib/verify and the state machine lives here, so
// the desktop GUI, the coding workbench, and the cloud agent share one
// implementation. Only the part that actually runs a command is per host.

// VerifyState is the goal's verifying-phase state.
type VerifyState string

const (
	// VerifyStateNone means the goal never entered the verifying phase.
	VerifyStateNone VerifyState = ""
	// VerifyStatePending means the host is about to run the checks.
	VerifyStatePending VerifyState = "pending"
	// VerifyStateGaps means the host measured something that did not hold.
	VerifyStateGaps VerifyState = "gaps"
	// VerifyStatePassed means every declared check the host could run passed.
	VerifyStatePassed VerifyState = "passed"
)

// MaxVerifyRounds bounds how many times a goal may re-enter the verifying
// phase. A goal that cannot satisfy its own acceptance criteria must not run
// forever; after this many rounds the host stops it instead of asking again.
const MaxVerifyRounds = 3

// MaxVerificationChecks bounds how many checks one plan may declare.
const MaxVerificationChecks = 8

// MaxVerificationCommandRunes bounds one declared command.
const MaxVerificationCommandRunes = 400

// VerificationCheck is one host-run check the plan declared for a criterion.
type VerificationCheck struct {
	// Criterion is the acceptance criterion text this check verifies. It
	// must match one of the goal's acceptance criteria exactly.
	Criterion string `json:"criterion"`
	// Command is what the host runs itself. The host reads the exit code;
	// the model's report of the command is never evidence.
	Command string `json:"command"`
}

// Verification is the goal's verifying-phase record. It holds the declared
// plan, the facts the host measured, and the gaps the last assessment found.
type Verification struct {
	// State is the verifying-phase state.
	State VerifyState `json:"state,omitempty"`
	// Rounds counts how many times the goal has been sent back for gaps.
	Rounds int `json:"rounds,omitempty"`
	// Gaps names the acceptance criteria the last assessment could not confirm.
	Gaps []string `json:"gaps,omitempty"`
	// Unverified names the criteria that were covered by inference only.
	Unverified []string `json:"unverified,omitempty"`
	// Facts are the host measurements the last assessment was based on.
	Facts []verify.Fact `json:"facts,omitempty"`
	// Plan is the declared verification plan.
	Plan []VerificationCheck `json:"plan,omitempty"`
	// Coverage is the per-criterion assessment.
	Coverage []verify.Coverage `json:"coverage,omitempty"`
	// Scope is the acceptance scope of the last assessment.
	Scope string `json:"scope,omitempty"`
}

// CommandRunner runs one verification command and reports what the host
// measured. A host that cannot run commands returns an error; the goal then
// records the check as unmeasured instead of failed.
type CommandRunner interface {
	RunVerificationCommand(ctx context.Context, command, workingDir string) (CommandResult, error)
}

// CommandResult is what the host measured about one command.
type CommandResult struct {
	// ExitCode is the command's exit status. It is meaningful only when
	// Measured is true.
	ExitCode int
	// Output is the tail of the command output, for the failure report.
	Output string
	// Measured is false when the host could not run the command at all: the
	// tool was missing, the command timed out, or the run was cancelled.
	// An unmeasured command is not a failure -- it is an absence.
	Measured bool
	// Err explains why the command could not be measured.
	Err string
}

// CommandFact turns one measured command into the fact the grader reads.
//
// The three outcomes are kept apart on purpose: a command that exited 0
// confirms its criterion, a command that ran and failed refutes it, and a
// command that never ran leaves the criterion unmeasured.
func CommandFact(check VerificationCheck, result CommandResult) verify.Fact {
	fact := verify.Fact{
		Kind:      verify.KindCommandVerified,
		Source:    "goal_host",
		Criterion: strings.TrimSpace(check.Criterion),
	}
	switch {
	case !result.Measured:
		fact.Kind = verify.KindCommandUnverified
		fact.Summary = "验证命令未能执行"
		if result.Err != "" {
			fact.Summary += "：" + result.Err
		}
	case result.ExitCode == 0:
		fact.Summary = "验证命令通过（exit=0）"
	default:
		fact.Kind = verify.KindCommandFailed
		fact.Summary = fmt.Sprintf("验证命令未通过（exit=%d）", result.ExitCode)
		if tail := strings.TrimSpace(result.Output); tail != "" {
			fact.Summary += "：" + tail
		}
	}
	return fact
}

// DeliveryFacts records, for every acceptance criterion the completion
// summary mentions, that the deliverable covers it.
//
// This is the weakest evidence class, and it is deliberately so: the summary
// is the model's own text. It is what a pure-answer task has and nothing
// else, so it is accepted for a criterion that no host-run check covers --
// but it never stands in for a check that was declared and did not pass.
func DeliveryFacts(summary string, criteria []string) []verify.Fact {
	summary = strings.ToLower(strings.TrimSpace(summary))
	if summary == "" {
		return nil
	}
	var facts []verify.Fact
	for _, criterion := range criteria {
		criterion = strings.TrimSpace(criterion)
		if criterion == "" {
			continue
		}
		if !strings.Contains(summary, strings.ToLower(criterion)) {
			continue
		}
		facts = append(facts, verify.Fact{
			Kind:      verify.KindResponseDelivery,
			Source:    "goal_host",
			Criterion: criterion,
			Summary:   "完成总结覆盖了该验收标准",
		})
	}
	return facts
}

// CompletionDecision is the host's verdict on a completion claim.
type CompletionDecision struct {
	// Complete is true when the host measured enough to close the goal.
	Complete bool
	// Gaps names the acceptance criteria the host could not confirm.
	Gaps []string
	// Unverified names the criteria that were covered by inference only.
	Unverified []string
	// Scope is the acceptance scope of the assessment.
	Scope string
	// Coverage is the per-criterion assessment.
	Coverage []verify.Coverage
	// Facts are the host measurements the decision was based on.
	Facts []verify.Fact
}

// AssessVerification grades the goal's acceptance criteria against the host
// facts collected for this completion attempt.
//
// A criterion that a declared check covers is satisfied only by that check.
// Every other criterion is satisfied by the deliverable mentioning it, which
// is inference grade: enough to close a pure-answer goal, never enough to
// stand in for a command that did not pass.
func AssessVerification(g *Goal, facts []verify.Fact) CompletionDecision {
	decision := CompletionDecision{Complete: true, Facts: facts}
	if g == nil || len(g.AcceptanceCriteria) == 0 {
		return decision
	}
	checks := map[string]VerificationCheck{}
	if g.Verification != nil {
		for _, check := range g.Verification.Plan {
			name := strings.TrimSpace(check.Criterion)
			if name == "" {
				continue
			}
			checks[name] = check
		}
	}
	criteria := make([]verify.Criterion, 0, len(g.AcceptanceCriteria))
	for _, text := range g.AcceptanceCriteria {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		criterion := verify.Criterion{Text: text, ExpectedKinds: []string{verify.KindResponseDelivery}}
		if _, ok := checks[text]; ok {
			criterion.ExpectedKinds = []string{verify.KindCommandVerified}
		}
		criteria = append(criteria, criterion)
	}
	if len(criteria) == 0 {
		return decision
	}
	decision.Coverage = verify.Assess(criteria, facts)
	decision.Scope = verify.Scope(decision.Coverage)
	decision.Gaps = verify.Gaps(decision.Coverage)
	decision.Unverified = verify.Unverified(decision.Coverage)
	// The scope owns the policy: only an uncovered scope keeps the goal open.
	decision.Complete = verify.AcceptsScope(decision.Scope)
	return decision
}

// CommandPolicy reports why the host will not run a command, or "" when it
// may run.
//
// The planning turn asks the host before the plan is stored. A check the host
// will never run must not be stored as if it would: the model would believe
// the work was verified, and the host would never measure it.
type CommandPolicy func(command string) string

// ValidateVerificationPlan applies the host's command policy to a declared
// verification plan.
//
// A host that cannot run commands passes a nil policy, and the plan is
// accepted as it always was.
func ValidateVerificationPlan(checks []VerificationCheck, policy CommandPolicy) error {
	if policy == nil {
		return nil
	}
	for _, check := range checks {
		if rejection := policy(check.Command); rejection != "" {
			return fmt.Errorf("验证命令被安全策略拒绝：%s", rejection)
		}
	}
	return nil
}

// FormatVerificationSummary renders the verifying-phase record as one closeout
// line: what the host measured, what failed, and what was never measured.
//
// The host's own rejection text is long and English. The Chinese reason the
// runner recorded is enough for the person reading the row, and the full text
// still reaches the model in the next verify prompt.
func FormatVerificationSummary(g *Goal) string {
	return FormatVerificationSummaryLang(g, "")
}

// FormatVerificationSummaryLang is FormatVerificationSummary with the
// interface language of the channel; an empty lang keeps the Chinese default.
func FormatVerificationSummaryLang(g *Goal, lang string) string {
	if g == nil || g.Verification == nil {
		return ""
	}
	v := g.Verification
	if len(v.Facts) == 0 && len(v.Gaps) == 0 && len(v.Unverified) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(goalPick(lang, "Host verification: ", "宿主核验：", "宿主核驗："))
	switch v.State {
	case VerifyStatePassed:
		b.WriteString(goalPick(lang, "passed", "通过", "通過"))
	case VerifyStateGaps:
		b.WriteString(goalPick(lang, "failed", "未通过", "未通過"))
	default:
		b.WriteString(goalPick(lang, "not verified", "未核验", "未核驗"))
	}
	if len(v.Gaps) > 0 {
		b.WriteString(goalPick(lang, " (failed: ", "（未通过：", "（未通過：") + strings.Join(verificationLineTexts(v.Gaps), "；") + goalPick(lang, ")", "）", "）"))
	}
	if len(v.Unverified) > 0 {
		b.WriteString(goalPick(lang, " (unverified: ", "（未实测：", "（未實測：") + strings.Join(verificationLineTexts(v.Unverified), "；") + goalPick(lang, ")", "）", "）"))
	}
	// A command the host refused or could not run leaves a hole in the
	// evidence. Say so, or the row reads like a clean pass.
	for _, fact := range v.Facts {
		if fact.Kind != verify.KindCommandUnverified {
			continue
		}
		reason := verificationShortReason(fact.Summary)
		if reason == "" {
			continue
		}
		b.WriteString("\n" + goalPick(lang, "host did not verify: ", "宿主未实测：", "宿主未實測：") + reason)
	}
	return b.String()
}

// verificationLineTexts keeps one record on one line. The criteria are
// model-authored and may carry newlines or control characters.
func verificationLineTexts(texts []string) []string {
	out := make([]string, 0, len(texts))
	for _, text := range texts {
		clean := verificationLineText(text)
		if clean == "" {
			continue
		}
		out = append(out, clean)
	}
	return out
}

// verificationShortReason keeps the reason a person reads short: the host's
// own rejection text follows a "[system rejected]" marker and is dropped.
func verificationShortReason(summary string) string {
	summary = verificationLineText(summary)
	if summary == "" {
		return ""
	}
	if idx := strings.Index(summary, "[system rejected]"); idx >= 0 {
		summary = strings.TrimSpace(summary[:idx])
	}
	summary = strings.TrimRight(summary, "：: ")
	runes := []rune(summary)
	if len(runes) > 120 {
		summary = string(runes[:120]) + "…"
	}
	return summary
}

// FormatVerificationReport renders the verifying-phase record for a status
// readout: what the host measured, what is still unmeasured, and the plan it
// ran.
//
// A model that asks for the goal status must be able to see why the host is
// sending it back. "阶段: verify" alone does not say which acceptance
// criteria failed.
func FormatVerificationReport(g *Goal) string {
	return FormatVerificationReportLang(g, "")
}

// FormatVerificationReportLang is FormatVerificationReport with the interface
// language of the channel; an empty lang keeps the Chinese default.
func FormatVerificationReportLang(g *Goal, lang string) string {
	if g == nil || g.Verification == nil {
		return ""
	}
	v := g.Verification
	if len(v.Facts) == 0 && len(v.Gaps) == 0 && len(v.Unverified) == 0 && len(v.Plan) == 0 {
		return ""
	}
	var b strings.Builder
	switch v.State {
	case VerifyStatePassed:
		b.WriteString(goalPick(lang, "Host verification: passed", "宿主核验: 通过", "宿主核驗: 通過"))
	case VerifyStateGaps:
		b.WriteString(goalPick(lang, "Host verification: failed", "宿主核验: 未通过", "宿主核驗: 未通過"))
	case VerifyStatePending:
		b.WriteString(goalPick(lang, "Host verification: pending", "宿主核验: 待核验", "宿主核驗: 待核驗"))
	default:
		b.WriteString(goalPick(lang, "Host verification: not verified", "宿主核验: 未核验", "宿主核驗: 未核驗"))
	}
	if v.Rounds > 0 {
		b.WriteString(fmt.Sprintf(goalPick(lang, " (round %d/%d)", "（第 %d/%d 轮）", "（第 %d/%d 輪）"), v.Rounds, MaxVerifyRounds))
	}
	b.WriteString("\n")
	for _, gap := range v.Gaps {
		if text := verificationLineText(gap); text != "" {
			b.WriteString("  " + goalPick(lang, "failed: ", "未通过: ", "未通過: ") + text + "\n")
		}
	}
	for _, unverified := range v.Unverified {
		if text := verificationLineText(unverified); text != "" {
			b.WriteString("  " + goalPick(lang, "unverified: ", "未实测: ", "未實測: ") + text + "\n")
		}
	}
	if len(v.Plan) > 0 {
		b.WriteString(goalPick(lang, "  verification plan:\n", "  验证计划:\n", "  驗證計劃:\n"))
		for _, check := range v.Plan {
			criterion := verificationLineText(check.Criterion)
			command := verificationLineText(check.Command)
			if criterion == "" || command == "" {
				continue
			}
			b.WriteString("    • " + criterion + " → " + command + "\n")
		}
	}
	return b.String()
}

// verificationLineText keeps one record on one line. The criteria and the
// commands are model-authored and may carry newlines or control characters.
func verificationLineText(text string) string {
	text = strings.TrimSpace(text)
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ParseVerificationPlan accepts the verification_plan argument of the plan
// call: an array of {criterion, command} objects.
//
// A JSON-encoded array is accepted as well, because models hand the same
// argument in both shapes. Every entry must name a criterion and a command;
// a partial entry is refused so the model learns the shape instead of
// silently losing a check.
func ParseVerificationPlan(raw interface{}) ([]VerificationCheck, error) {
	if raw == nil {
		return nil, nil
	}
	entries, err := verificationPlanEntries(raw)
	if err != nil {
		return nil, err
	}
	out := make([]VerificationCheck, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		criterion, _ := entry["criterion"].(string)
		command, _ := entry["command"].(string)
		criterion = strings.TrimSpace(criterion)
		command = strings.TrimSpace(command)
		if criterion == "" || command == "" {
			return nil, fmt.Errorf("verification_plan entries need both criterion and command")
		}
		if len([]rune(command)) > MaxVerificationCommandRunes {
			// The cap is part of the message: a blind "too long" cost the
			// model a whole round in the field (it had to guess how short to
			// make the command before the plan would save).
			return nil, fmt.Errorf("verification_plan command is too long (max %d runes)", MaxVerificationCommandRunes)
		}
		if seen[criterion] {
			// Two commands for one criterion leave the grading ambiguous, and
			// silently keeping one of them would leave the model believing
			// the other ran.
			return nil, fmt.Errorf("verification_plan has two checks for the same criterion: %s", criterion)
		}
		if len(out) >= MaxVerificationChecks {
			// A dropped check is a check the model believes in and the host
			// never runs.
			return nil, fmt.Errorf("verification_plan declares more than %d checks", MaxVerificationChecks)
		}
		seen[criterion] = true
		out = append(out, VerificationCheck{Criterion: criterion, Command: command})
	}
	return out, nil
}

// verificationPlanEntries normalizes the argument into a list of objects.
func verificationPlanEntries(raw interface{}) ([]map[string]interface{}, error) {
	switch value := raw.(type) {
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(value))
		for _, item := range value {
			entry, ok := item.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("verification_plan must be an array of {criterion, command} objects")
			}
			out = append(out, entry)
		}
		return out, nil
	case []map[string]interface{}:
		out := make([]map[string]interface{}, 0, len(value))
		out = append(out, value...)
		return out, nil
	case map[string]interface{}:
		return []map[string]interface{}{value}, nil
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return nil, nil
		}
		var decoded interface{}
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			return nil, fmt.Errorf("verification_plan must be an array of {criterion, command} objects")
		}
		return verificationPlanEntries(decoded)
	default:
		return nil, fmt.Errorf("verification_plan must be an array of {criterion, command} objects")
	}
}
