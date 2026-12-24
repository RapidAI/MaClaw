package agentservice

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// verificationProbePlan is the host-side state for the single verification
// round. The model only sees the missing effects; reconciliation and grading
// stay here so a persuasive declaration cannot choose its own evidence class.
type verificationProbePlan struct {
	commitment Commitment
	coverage   []CriterionCoverage
	missing    []verificationProbeMissingEffect
}

type verificationProbeMissingEffect struct {
	Effect    string
	Kind      string
	Criterion string
}

func directKindProbeEffect(kind string) string {
	kind = strings.TrimSpace(kind)
	if kind == "message_sent_confirmed" {
		return "message_sent"
	}
	return strings.TrimSuffix(kind, "_verified")
}

// verificationProbePlanForRun decides whether this run is eligible for the
// opt-in probe round. Eligibility is deliberately narrower than the generic
// evidence gate: there must be a user requirement with a missing effect kind
// that probes are allowed to measure. Strict publish/payment gaps remain
// platform-measurement problems; a shell probe must not pretend to settle them.
func (s *Service) verificationProbePlanForRun(run *Run) (verificationProbePlan, bool) {
	if s == nil || run == nil || strings.TrimSpace(run.ID) == "" {
		return verificationProbePlan{}, false
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return verificationProbePlan{}, false
	}
	lease, err := db.ActiveLeaseForRun(context.Background(), run.ID)
	if err != nil {
		return verificationProbePlan{}, false
	}
	stored := run
	if current, getErr := db.GetRun(run.TenantID, run.UserID, run.InstanceID, run.ID); getErr == nil {
		stored = &current
	}
	commitment, err := db.GetCommitment(context.Background(), lease.CommitmentID)
	if err != nil || !commitmentRequiresExternalEvidenceForRun(commitment, stored) {
		return verificationProbePlan{}, false
	}
	facts := structuredVerificationFactsForRun(stored)
	for _, fact := range s.inMemoryMeasuredVerificationFacts(run.ID) {
		duplicate := false
		for _, existing := range facts {
			if existing.Kind == fact.Kind && existing.Summary == fact.Summary {
				duplicate = true
				break
			}
		}
		if !duplicate {
			facts = append(facts, fact)
		}
	}
	for _, fact := range s.commitmentPriorRunVerificationFacts(db, commitment, run.ID) {
		duplicate := false
		for _, existing := range facts {
			if existing.Kind == fact.Kind && existing.Summary == fact.Summary {
				duplicate = true
				break
			}
		}
		if !duplicate {
			facts = append(facts, fact)
		}
	}
	var coverage []CriterionCoverage
	if declaredEffects, declared := runRequiredEffects(stored); declared {
		coverage = assessDeclaredEffectsCoverage(declaredEffects, facts)
	} else {
		coverage = assessAcceptanceCriteriaCoverage(commitment.AcceptanceCriteria, facts)
	}
	plan := verificationProbePlan{commitment: commitment, coverage: coverage}
	seen := map[string]bool{}
	for _, cov := range coverage {
		if cov.Coverage == "contradicted" {
			continue
		}
		for _, kind := range cov.MissingKinds {
			effect := directKindProbeEffect(kind)
			if !probeEffectKinds[effect] {
				continue
			}
			key := effect + "\x00" + cov.Criterion
			if seen[key] {
				continue
			}
			seen[key] = true
			plan.missing = append(plan.missing, verificationProbeMissingEffect{
				Effect: effect, Kind: kind, Criterion: cov.Criterion,
			})
		}
	}
	if len(plan.missing) == 0 {
		return verificationProbePlan{}, false
	}
	return plan, true
}

func buildVerificationProbePrompt(plan verificationProbePlan) string {
	var b strings.Builder
	b.WriteString("[系统验证请求]\n")
	b.WriteString("本轮任务包含外部效果，但宿主还缺少直接测量。你有一轮、且只有这一轮机会声明验证 probe。\n")
	b.WriteString("不要继续执行任务，不要调用任何工具，不要输出除 YAML 外的解释。最多声明 3 个 probe。\n")
	b.WriteString("probe 必须是只读观察命令：单条命令，禁止 shell 元字符 & | ; > < ` $ ( ) { } [ ] 和换行。命令退出码 0 表示效果已发生，非 0 表示未发生。\n")
	b.WriteString("effect 与 target 必须对应下面未覆盖的验收条目；target 必须是该条目原文中的连续子串。\n")
	b.WriteString("输出格式必须是：\n")
	b.WriteString("verify:\n")
	b.WriteString(" - effect: <download|install|deploy|delete|submit|upload|message_sent>\n")
	b.WriteString("   target: <验收条目原文中的目标>\n")
	b.WriteString("   probe: \"<只读验证命令>\"\n")
	b.WriteString("未覆盖效果：\n")
	limit := len(plan.missing)
	if limit > 4 {
		limit = 4
	}
	for _, item := range plan.missing[:limit] {
		b.WriteString("- effect: ")
		b.WriteString(item.Effect)
		b.WriteString("；验收条目：")
		b.WriteString(clipVerificationEvidence(item.Criterion, 140))
		b.WriteString("\n")
	}
	return b.String()
}

func (c *coreAgentCallbacks) verificationProbeRun() Run {
	if c == nil {
		return Run{}
	}
	return Run{
		ID: c.runID, TenantID: c.principal.TenantID, UserID: c.principal.UserID,
		InstanceID: c.instance.ID, SessionID: c.session.ID,
		Metadata: cloneMap(c.messageMetadata),
	}
}

// VerificationProbePrompt implements agent.VerificationProbeRoundHost. It is
// called once, immediately before the loop would accept a final answer. Any
// error or uncertainty here means no prompt: verification must never invent a
// round for a commitment it cannot scope to this run.
func (c *coreAgentCallbacks) VerificationProbePrompt() string {
	if c == nil || !c.enableVerificationProbes || strings.TrimSpace(c.runID) == "" || c.executor == nil {
		return ""
	}
	svc := c.executor.getService()
	if svc == nil {
		return ""
	}
	run := c.verificationProbeRun()
	plan, ok := svc.verificationProbePlanForRun(&run)
	if !ok {
		return ""
	}
	return buildVerificationProbePrompt(plan)
}

func cleanProbeEvidenceOutput(out string) string {
	out = strings.TrimSpace(out)
	for _, marker := range []string{"\n[错误] 退出码:", "\n[错误] 命令超时", "\n[error] command cancelled"} {
		if idx := strings.Index(out, marker); idx >= 0 {
			out = strings.TrimSpace(out[:idx])
		}
	}
	if out == "" {
		return "(无输出)"
	}
	return clipVerificationEvidence(out, 360)
}

// ExecuteVerificationProbeResponse implements agent.VerificationProbeRoundHost.
// A response with tool calls is invalid and produces no facts: probes are a
// declaration surface, not a second work round. Valid declarations are still
// reconciled immediately before execution so a stale or unrelated target cannot
// become evidence.
func (c *coreAgentCallbacks) ExecuteVerificationProbeResponse(responseText string, responseHasToolCalls bool) {
	if c == nil || !c.enableVerificationProbes || responseHasToolCalls || strings.TrimSpace(c.runID) == "" || c.executor == nil {
		return
	}
	svc := c.executor.getService()
	if svc == nil {
		return
	}
	run := c.verificationProbeRun()
	plan, ok := svc.verificationProbePlanForRun(&run)
	if !ok {
		return
	}
	specs := ParseVerificationProbeSpecs(responseText)
	if len(specs) > 3 {
		specs = specs[:3]
	}
	for _, spec := range specs {
		event := verificationProbeExecutionEvent{Effect: spec.Effect, Target: spec.Target, Probe: spec.Probe, ExitCode: -1}
		kind := ReconcileProbeSpec(spec, plan.coverage)
		if kind == "" {
			event.InvalidReason = "probe declaration does not reconcile with a missing acceptance effect or fails command-shape validation"
			svc.emitRunEvent(run, agentruntime.EventToolResult, map[string]any{
				"name":   VerificationProbeToolName,
				"result": marshalVerificationProbeExecutionEvent(event),
			})
			continue
		}
		event.Kind = kind
		argsRaw, err := json.Marshal(map[string]any{
			"command":     spec.Probe,
			"working_dir": c.workspace,
			"timeout":     30,
		})
		if err != nil {
			continue
		}
		var toolArgs map[string]interface{}
		if err := json.Unmarshal(argsRaw, &toolArgs); err != nil {
			continue
		}
		bashArgs, err := c.resolveBashWorkingDir(toolArgs)
		if err != nil {
			event.Output = clipVerificationEvidence(err.Error(), 180)
			event.ExecError = true
			svc.emitRunEvent(run, agentruntime.EventToolResult, map[string]any{
				"name":   VerificationProbeToolName,
				"result": marshalVerificationProbeExecutionEvent(event),
			})
			continue
		}
		// Execute the bash primitive directly rather than the model-facing tool
		// dispatcher. The probe is host-owned measurement: admission has already
		// been constrained by ProbeCommandShapeOk and effect reconciliation.
		// The verification executor is explicitly opt-in at the MaClawSrv
		// executor boundary; the model-facing local-bash enablement is separate.
		// A bot-container policy meant for model-authored work must not turn the
		// measurement itself into silent uncertainty.
		result := commandOutputToolResult(agent.ToolBashWithContext(c.parentContext(), bashArgs, c.OnProgress))
		event.Output = cleanProbeEvidenceOutput(result.Result)
		switch result.Outcome {
		case agent.ToolExecutionOutcomeTimeout:
			event.TimedOut = true
		case agent.ToolExecutionOutcomeError:
			if strings.Contains(result.Result, "[错误] 退出码:") {
				event.ExitCode = 1
			} else {
				event.ExecError = true
			}
		default:
			event.ExitCode = 0
		}
		svc.emitRunEvent(run, agentruntime.EventToolResult, map[string]any{
			"name":   VerificationProbeToolName,
			"result": marshalVerificationProbeExecutionEvent(event),
		})
	}
}
