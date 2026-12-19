package cloudagent

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// Pre-approval requirement coverage check for cloud coding plans (plan §11.3
// item 2). The cloud planner writes the plan with the review model; the
// implement model (the coding slot) then maps every requirement of the user's
// request to a plan step or a gap, in one lightweight model call. Gaps trigger
// one plan rewrite by the planner model. The coverage table rides on the plan
// record and on the confirmation workbench payload so the operator sees
// "requirement -> step" while looking at the card. A check that cannot run is
// recorded unchecked and never blocks the gate.
//
// The cloud gate is its own switch, default off like the desktop's
// coding_plan_coverage_check_enabled gray gate, and the single-slot instance
// (no implement row, review serves every phase) still runs the check flagged
// as same-model lint — never as an independent review.

const (
	cloudPlanCoverageEnv           = "MACLAW_CLOUD_PLAN_COVERAGE"
	cloudPlanCoverageTimeout       = 20 * time.Second
	cloudPlanCoverageRewriteWindow = 45 * time.Second
)

func cloudPlanCoverageEnabled() bool {
	return cloudEnvTruthy(os.Getenv(cloudPlanCoverageEnv))
}

// cloudEnvTruthy reads an opt-in cloud gate switch. Only an explicit on value
// enables it; unset, off, and anything else keep the gray gate closed.
func cloudEnvTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "on", "true", "yes":
		return true
	}
	return false
}

type planCoverageItem struct {
	Requirement string `json:"requirement"`
	Step        string `json:"step,omitempty"`
	Gap         string `json:"gap,omitempty"`
}

// planCoverageRecord is the persisted coverage verdict of one plan.
type planCoverageRecord struct {
	Items     []planCoverageItem `json:"items,omitempty"`
	Model     string             `json:"model,omitempty"`
	SameModel bool               `json:"same_model,omitempty"`
	Rewritten bool               `json:"rewritten,omitempty"`
	Unchecked bool               `json:"unchecked,omitempty"`
}

const cloudPlanCoverageSystemPrompt = `你核对一份编程计划是否覆盖了用户要求的每一条。计划由另一个模型（审查模型）撰写。只输出 JSON 对象，不要输出其它内容。

格式：{"items":[{"requirement":"用户的一条要求","step":"T1|T2|... 或空","gap":"缺什么；已覆盖则为空"}]}

规则：
- 只列用户请求里明确提出的具体要求，不要编造请求没说的要求。
- 写明覆盖它的步骤（T1、T2……）。没有步骤覆盖时 step 留空，并在 gap 里说明缺口。
- 每条都覆盖时，每一项都有 step 且 gap 为空。`

const cloudPlanCoverageRewriteSystemPrompt = `你在修订一份已有的编程计划，让覆盖核对列出的每个缺口都被补齐。计划由审查模型撰写。只输出一个 JSON 对象，不要输出其它内容：
{"restatement":"一句话概括用户要做什么","needs_plan":true,"steps":[{"title":"短标题","summary":"这一步做什么"}]}
规则：
- 保留原有每一步的标题不变，只通过新增步骤或补充步骤说明来补缺口。
- 不要扩大请求范围，不要加请求与缺口都没有要求的功能。
- 每个缺口都要由一个具体步骤覆盖。`

// cloudPlanCoverageCall is the model-call seam. Tests replace it with a
// deterministic answer; production calls the instance's provider once.
var cloudPlanCoverageCall = func(ctx context.Context, rt *Runtime, inst *instance, cfg corelib.MaclawLLMConfig, timeout time.Duration, systemPrompt, payload string) (string, error) {
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("coverage model unavailable")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	messages := []interface{}{
		map[string]any{"role": "system", "content": systemPrompt},
		map[string]any{"role": "user", "content": payload},
	}
	resp, err := rt.llmOnce(withInstance(callCtx, inst.meta.ID), cfg, messages)
	if err != nil {
		return "", err
	}
	return responseText(resp), nil
}

// cloudSameModelPair mirrors the desktop taskModelSamePair rule: the
// materialized endpoint is the identity when both sides carry one, the
// provider name is the fallback for a row without a URL, and the model name
// folds case with no capability-band tolerance. Two slots on one endpoint and
// one model name are one model, so the check is lint only.
func cloudSameModelPair(a, b corelib.MaclawLLMConfig) bool {
	leftModel := strings.ToLower(strings.TrimSpace(a.Model))
	rightModel := strings.ToLower(strings.TrimSpace(b.Model))
	if leftModel == "" || rightModel == "" || leftModel != rightModel {
		return false
	}
	leftURL := strings.ToLower(strings.TrimRight(strings.TrimSpace(a.URL), "/"))
	rightURL := strings.ToLower(strings.TrimRight(strings.TrimSpace(b.URL), "/"))
	leftID, rightID := leftURL, rightURL
	if leftID == "" || rightID == "" {
		leftID = strings.ToLower(strings.TrimSpace(a.ProviderName))
		rightID = strings.ToLower(strings.TrimSpace(b.ProviderName))
	}
	return leftID != "" && leftID == rightID
}

func cloudPlanSingleLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func cloudClipRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

func cloudPlanCoveragePayload(goal, planText string) string {
	var b strings.Builder
	b.WriteString("用户请求：\n")
	b.WriteString(cloudClipRunes(strings.TrimSpace(goal), 2000))
	b.WriteString("\n\n计划：\n")
	b.WriteString(cloudClipRunes(strings.TrimSpace(planText), 4000))
	return b.String()
}

// parseCloudPlanCoverage tolerates a model wrapping the object in prose or a
// code fence and accepts the common key aliases weak models emit.
func parseCloudPlanCoverage(raw string) ([]planCoverageItem, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false
	}
	type rawItem struct {
		Requirement string `json:"requirement"`
		Req         string `json:"req"`
		Step        string `json:"step"`
		Target      string `json:"target"`
		Gap         string `json:"gap"`
		Missing     string `json:"missing"`
		Note        string `json:"note"`
	}
	type payloadShape struct {
		Items        []rawItem `json:"items"`
		Requirements []rawItem `json:"requirements"`
	}
	payload, ok := cloudDecodeLastJSONObject(raw, func(p payloadShape) bool {
		return len(p.Items) > 0 || len(p.Requirements) > 0
	})
	if !ok {
		return nil, false
	}
	rows := payload.Items
	if len(rows) == 0 {
		rows = payload.Requirements
	}
	out := make([]planCoverageItem, 0, len(rows))
	for _, row := range rows {
		req := cloudPlanSingleLine(firstNonEmptyField(row.Requirement, row.Req))
		if req == "" {
			continue
		}
		step := cloudPlanSingleLine(firstNonEmptyField(row.Step, row.Target))
		gap := cloudPlanSingleLine(firstNonEmptyField(row.Gap, row.Missing, row.Note))
		if gap == "" && step == "" {
			gap = "未映射到具体步骤"
		}
		out = append(out, planCoverageItem{Requirement: req, Step: step, Gap: gap})
	}
	if len(out) == 0 {
		return nil, false
	}
	for i := range out {
		out[i].Requirement = cloudClipRunes(out[i].Requirement, 120)
		out[i].Step = cloudClipRunes(out[i].Step, 40)
		out[i].Gap = cloudClipRunes(out[i].Gap, 160)
	}
	return out, true
}

func firstNonEmptyField(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cloudPlanCoverageGaps(items []planCoverageItem) []planCoverageItem {
	var gaps []planCoverageItem
	for _, item := range items {
		if strings.TrimSpace(item.Gap) != "" {
			gaps = append(gaps, item)
		}
	}
	return gaps
}

// cloudPlanCoverageFeedback renders the gaps for the one allowed plan rewrite.
func cloudPlanCoverageFeedback(gaps []planCoverageItem) string {
	var b strings.Builder
	b.WriteString("需求覆盖核对发现缺口，请只补齐下列缺口，不扩大请求范围：\n")
	for _, item := range gaps {
		if strings.TrimSpace(item.Gap) == "" {
			continue
		}
		b.WriteString("- 要求：")
		b.WriteString(cloudPlanSingleLine(item.Requirement))
		if step := cloudPlanSingleLine(item.Step); step != "" {
			b.WriteString("（当前步骤 ")
			b.WriteString(step)
			b.WriteString("）")
		}
		b.WriteString("：缺口 ")
		b.WriteString(cloudPlanSingleLine(item.Gap))
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// cloudPlanCoverageBanner renders the confirm-card coverage table in the same
// markdown shape the desktop uses (blockquote list prepended to the plan).
func cloudPlanCoverageBanner(cov *planCoverageRecord) string {
	if cov == nil {
		return ""
	}
	if cov.Unchecked {
		return "> 需求覆盖：未核对（coverage_unchecked），不阻塞确认。"
	}
	model := strings.TrimSpace(cov.Model)
	if model == "" {
		model = "编码模型"
	}
	mode := "编码模型核对 review 模型计划"
	if cov.SameModel {
		mode = "同款仅 lint，不计独立复核"
	}
	if len(cov.Items) == 0 {
		return "> 需求覆盖：未核对（coverage_unchecked），不阻塞确认。"
	}
	var b strings.Builder
	b.WriteString("> 需求覆盖核对（模型：")
	b.WriteString(model)
	b.WriteString("，")
	b.WriteString(mode)
	b.WriteString("）：")
	for _, item := range cov.Items {
		b.WriteString("\n> - ")
		b.WriteString(item.Requirement)
		b.WriteString(" → ")
		switch {
		case item.Gap != "" && item.Step != "":
			b.WriteString(item.Step)
			b.WriteString("，⚠ 缺口：")
			b.WriteString(item.Gap)
		case item.Gap != "":
			b.WriteString("⚠ 缺口：")
			b.WriteString(item.Gap)
		default:
			b.WriteString(item.Step)
		}
	}
	if cov.Rewritten {
		b.WriteString("\n> 缺项已由计划模型重写 1 次。")
	}
	return b.String()
}

// cloudPlanTitleKey normalizes a step title for the rewrite preservation check.
func cloudPlanTitleKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), ""))
}

// cloudPlanRewriteKeepsSteps accepts a rewritten plan only when it still
// carries every original step (the desktop rule: close gaps, never drop a
// step) and stays inside the 2..6 step shape.
func cloudPlanRewriteKeepsSteps(original, revised []planStep) bool {
	if len(revised) < 2 || len(revised) > 6 {
		return false
	}
	have := make(map[string]bool, len(revised))
	for _, step := range revised {
		if key := cloudPlanTitleKey(step.Title); key != "" {
			have[key] = true
		}
	}
	for _, step := range original {
		key := cloudPlanTitleKey(step.Title)
		if key != "" && !have[key] {
			return false
		}
	}
	return true
}

func parseCloudPlanRewrite(raw string, original []planStep) ([]planStep, bool) {
	decision := parsePlanDecision(raw)
	if len(decision.Steps) == 0 || !cloudPlanRewriteKeepsSteps(original, decision.Steps) {
		return nil, false
	}
	return decision.Steps, true
}

// applyCloudPlanCoverage runs the pre-approval coverage check and the optional
// single plan rewrite. It returns the (possibly rewritten) steps plus the
// coverage record to persist; a failed or unparsable check returns the
// original steps with Unchecked set and never blocks the gate.
func (rt *Runtime) applyCloudPlanCoverage(ctx context.Context, inst *instance, plannerCfg, checkerCfg corelib.MaclawLLMConfig, input string, steps []planStep) ([]planStep, *planCoverageRecord) {
	if len(steps) == 0 {
		return steps, nil
	}
	model := strings.TrimSpace(checkerCfg.Model)
	sameModel := cloudSameModelPair(plannerCfg, checkerCfg)
	unchecked := &planCoverageRecord{Model: model, SameModel: sameModel, Unchecked: true}
	unavailable := func() ([]planStep, *planCoverageRecord) {
		if ctx.Err() != nil {
			return steps, nil
		}
		return steps, unchecked
	}
	if strings.TrimSpace(checkerCfg.URL) == "" || model == "" {
		return unavailable()
	}
	planText := planTextOf(steps)
	raw, err := cloudPlanCoverageCall(ctx, rt, inst, checkerCfg, cloudPlanCoverageTimeout, cloudPlanCoverageSystemPrompt, cloudPlanCoveragePayload(input, planText))
	if err != nil {
		return unavailable()
	}
	if ctx.Err() != nil {
		return steps, nil
	}
	items, parsed := parseCloudPlanCoverage(raw)
	if strings.TrimSpace(raw) == "" || !parsed {
		return steps, unchecked
	}
	outSteps := steps
	rewritten := false
	gaps := cloudPlanCoverageGaps(items)
	if len(gaps) > 0 {
		rewritePayload := cloudPlanCoveragePayload(input, planText) +
			"\n\n覆盖缺口：\n" + cloudPlanCoverageFeedback(gaps)
		revisedRaw, rerr := cloudPlanCoverageCall(ctx, rt, inst, plannerCfg, cloudPlanCoverageRewriteWindow, cloudPlanCoverageRewriteSystemPrompt, rewritePayload)
		if ctx.Err() != nil {
			return steps, nil
		}
		if rerr == nil {
			if revised, ok := parseCloudPlanRewrite(revisedRaw, steps); ok {
				outSteps = revised
				rewritten = true
			}
		}
	}
	return outSteps, &planCoverageRecord{
		Items:     items,
		Model:     model,
		SameModel: sameModel,
		Rewritten: rewritten,
	}
}
