package guiapp

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// coding_plan_coverage.go implements the pre-approval requirement coverage
// check (§14.5/§14.12): the coding slot checks the review-written plan and maps
// every requirement in the request to a step or a gap. Gaps trigger one plan
// model rewrite; a check that cannot run is recorded coverage_unchecked and
// never blocks the approval gate. Same-model pairs are lint only (self_check).

const codingPlanCoverageSystemPrompt = `You check whether a coding plan covers every requirement of the user's request. The plan was written by another model. Return JSON only.

Schema: {"items":[{"requirement":"the user requirement","step":"T1|T2|... or empty","gap":"what is missing, empty when covered"}]}

Rules:
- List each concrete requirement stated in the request. Do not invent requirements the request never stated.
- Name the step that covers it (T1, T2, ...). If no step covers it, leave step empty and explain the gap.
- If everything is covered, every item has a step and an empty gap.`

type codingPlanCoverageItem struct {
	Requirement string `json:"requirement"`
	Step        string `json:"step"`
	Gap         string `json:"gap"`
}

type codingPlanCoverageResult struct {
	Items []codingPlanCoverageItem `json:"items"`
}

// codingPlanCoverageCheckEnabled reads only the published config snapshot.
// Default is off (gray rollout); a missing app stays off instead of reading
// config files on the plan hot path.
func codingPlanCoverageCheckEnabled(h *IMMessageHandler) bool {
	if h == nil || h.app == nil {
		return false
	}
	cfg := h.app.PeekConfig()
	if cfg == nil {
		return false
	}
	return cfg.IsCodingPlanCoverageCheckEnabled()
}

// codingPlanCoverageModelCall is a test hook (nil in production); it lets
// tests supply a deterministic coverage answer without a live coding provider.
var codingPlanCoverageModelCall func(h *IMMessageHandler, userID, goal, planMarkdown string) (string, corelib.MaclawLLMConfig)

func (h *IMMessageHandler) callCodingPlanCoverageModel(userID, goal, planMarkdown string) (string, corelib.MaclawLLMConfig, codingLLMUsageTotals) {
	if codingPlanCoverageModelCall != nil {
		raw, cfg := codingPlanCoverageModelCall(h, userID, goal, planMarkdown)
		return raw, cfg, codingLLMUsageTotals{}
	}
	if h == nil {
		return "", corelib.MaclawLLMConfig{}, codingLLMUsageTotals{}
	}
	cfg := h.resolveCodingSessionRole(userID, codingModelRoleCoding, false)
	model := strings.TrimSpace(cfg.Model)
	sameModel := !h.codingRolesDistinct(userID)
	if strings.TrimSpace(cfg.URL) == "" || model == "" {
		log.Printf("[coding-role] task=- kind=plan_coverage role=coding layer= model= same_model=%t caller=%q result=unavailable", sameModel, "coding-plan-coverage")
		return "", cfg, codingLLMUsageTotals{}
	}
	layer := h.codingRoleLayer(userID, codingModelRoleCoding)
	log.Printf("[coding-role] task=- kind=plan_coverage role=coding layer=%s model=%s same_model=%t caller=%q result=ok", layer, model, sameModel, "coding-plan-coverage")
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
		Caller:  "coding-plan-coverage",
		OwnerID: strings.TrimSpace(userID),
		Role:    codingModelRoleCoding,
		Layer:   layer,
	})
	payload := codingPlanCoveragePayload(goal, planMarkdown)
	raw, usage := h.callLightweightLLMWithAttemptsCtxUsage(ctx, cfg, codingPlanCoverageSystemPrompt, payload, 20, 3)
	return raw, cfg, usage
}

// codingPlanCoverageRewrite is a test hook (nil in production) for the one
// allowed plan-model rewrite when the coverage check reports gaps.
var codingPlanCoverageRewrite func(h *IMMessageHandler, userID, goal, projectPath, planMarkdown, feedback string, tasks []*v2.TaskItem) ([]*v2.TaskItem, bool)

const codingPlanCoverageRewriteSystemPrompt = `You update one existing coding plan so every listed requirement gap is covered. The plan was written by another model. Return JSON only.

Schema: {"steps":[{"title":"...","description":"...","kind":"explore|implement|verify|review","files":["..."],"depends_on":[]}]}

Rules:
- Keep every existing step with its current title. Add steps or extend descriptions only to close the listed gaps.
- Do not broaden the request or add features that are not required by the request or the gaps.
- Each gap must be covered by a concrete step.`

// codingPlanCoverageRewriteModelCall is a test hook (nil in production) for
// the one allowed plan-model rewrite call.
var codingPlanCoverageRewriteModelCall func(h *IMMessageHandler, userID, goal, projectPath, planMarkdown, feedback string) string

func (h *IMMessageHandler) callCodingPlanCoverageRewriteModel(userID, goal, projectPath, planMarkdown, feedback string) string {
	if codingPlanCoverageRewriteModelCall != nil {
		return codingPlanCoverageRewriteModelCall(h, userID, goal, projectPath, planMarkdown, feedback)
	}
	if h == nil {
		return ""
	}
	cfg := h.codingPlanLLMConfigForSession(userID)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		log.Printf("[coding-role] task=- kind=plan_coverage_rewrite role=review layer= model= same_model=%t caller=%q result=unavailable", !h.codingRolesDistinct(userID), "coding-plan-coverage-rewrite")
		return ""
	}
	var b strings.Builder
	b.WriteString("User request:\n")
	b.WriteString(truncateRunesV2(strings.TrimSpace(goal), 2000))
	b.WriteString("\n\nCurrent plan:\n")
	b.WriteString(truncateRunesV2(strings.TrimSpace(planMarkdown), 3000))
	b.WriteString("\n\nRequirement gaps to close:\n")
	b.WriteString(truncateRunesV2(strings.TrimSpace(feedback), 2000))
	if p := strings.TrimSpace(projectPath); p != "" {
		b.WriteString("\n\nProject path: ")
		b.WriteString(p)
	}
	layer := h.codingRoleLayer(userID, codingModelRoleReview)
	log.Printf("[coding-role] task=- kind=plan_coverage_rewrite role=review layer=%s model=%s same_model=%t caller=%q result=ok",
		layer, strings.TrimSpace(cfg.Model), !h.codingRolesDistinct(userID), "coding-plan-coverage-rewrite")
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{
		Caller:  "coding-plan-coverage-rewrite",
		OwnerID: strings.TrimSpace(userID),
		Role:    codingModelRoleReview,
		Layer:   layer,
	})
	return h.callLightweightLLMWithAttemptsCtx(ctx, cfg, codingPlanCoverageRewriteSystemPrompt, b.String(), 45, 3)
}

func runCodingPlanCoverageRewrite(h *IMMessageHandler, userID, goal, projectPath, planMarkdown, feedback string, tasks []*v2.TaskItem) ([]*v2.TaskItem, bool) {
	if codingPlanCoverageRewrite != nil {
		return codingPlanCoverageRewrite(h, userID, goal, projectPath, planMarkdown, feedback, tasks)
	}
	if h == nil {
		return tasks, false
	}
	raw := h.callCodingPlanCoverageRewriteModel(userID, goal, projectPath, planMarkdown, feedback)
	if strings.TrimSpace(raw) == "" {
		return tasks, false
	}
	revised := parseCodingWorkbenchPlan(raw)
	if len(revised) < codingWorkbenchPlanMinTasks {
		return tasks, false
	}
	revised = finalizeCodingWorkbenchTasks(revised, goal)
	revised = softenExploreOnlyPlanDeps(revised)
	for _, task := range revised {
		if task != nil {
			task.Description = codingPlanStepBody(task.Description)
		}
	}
	if len(revised) > codingWorkbenchPlanMaxTasks {
		revised = revised[:codingWorkbenchPlanMaxTasks]
	}
	if len(revised) < codingWorkbenchPlanMinTasks || codingPlanTasksSame(tasks, revised) {
		return tasks, false
	}
	if codingPlanRevisionDropsSteps(tasks, revised, "") {
		log.Printf("[coding-plan] coverage rewrite dropped an existing step; kept original plan")
		return tasks, false
	}
	return revised, true
}

func codingPlanCoveragePayload(goal, planMarkdown string) string {
	var b strings.Builder
	b.WriteString("User request:\n")
	b.WriteString(truncateRunesV2(strings.TrimSpace(goal), 2000))
	b.WriteString("\n\nPlan:\n")
	b.WriteString(truncateRunesV2(strings.TrimSpace(planMarkdown), 4000))
	return b.String()
}

func codingPlanCoverageSingleLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func codingPlanCoverageItems(res codingPlanCoverageResult) []codingPlanCoverageItem {
	out := make([]codingPlanCoverageItem, 0, len(res.Items))
	for _, it := range res.Items {
		req := codingPlanCoverageSingleLine(it.Requirement)
		if req == "" {
			continue
		}
		step := codingPlanCoverageSingleLine(it.Step)
		gap := codingPlanCoverageSingleLine(it.Gap)
		if gap == "" && step == "" {
			gap = "未映射到具体步骤"
		}
		out = append(out, codingPlanCoverageItem{Requirement: req, Step: step, Gap: gap})
	}
	return out
}

func parseCodingPlanCoverage(raw string) (codingPlanCoverageResult, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return codingPlanCoverageResult{}, false
	}
	i := strings.Index(raw, "{")
	j := strings.LastIndex(raw, "}")
	if i < 0 || j <= i {
		return codingPlanCoverageResult{}, false
	}
	var payload struct {
		Items        []codingPlanCoverageItem `json:"items"`
		Requirements []codingPlanCoverageItem `json:"requirements"`
	}
	if err := json.Unmarshal([]byte(raw[i:j+1]), &payload); err != nil {
		return codingPlanCoverageResult{}, false
	}
	items := payload.Items
	if len(items) == 0 {
		items = payload.Requirements
	}
	res := codingPlanCoverageResult{Items: items}
	if len(codingPlanCoverageItems(res)) == 0 {
		return codingPlanCoverageResult{}, false
	}
	return res, true
}

func codingPlanCoverageGaps(res codingPlanCoverageResult) []codingPlanCoverageItem {
	var gaps []codingPlanCoverageItem
	for _, it := range codingPlanCoverageItems(res) {
		if it.Gap != "" {
			gaps = append(gaps, it)
		}
	}
	return gaps
}

// codingPlanCoverageBanner renders the approve-card coverage table. An
// unchecked banner is explicitly non-blocking; a same-model check is marked as
// lint only so it is never read as an independent review.
func codingPlanCoverageBanner(res codingPlanCoverageResult, model string, sameModel, rewritten, unchecked bool) string {
	if unchecked {
		return "> 需求覆盖：未核对（coverage_unchecked），不阻塞确认。"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = "编码模型"
	}
	mode := "编码模型核对 review 模型计划"
	if sameModel {
		mode = "同款仅 lint，不计独立复核"
	}
	var b strings.Builder
	b.WriteString("> 需求覆盖核对（模型：")
	b.WriteString(model)
	b.WriteString("，")
	b.WriteString(mode)
	b.WriteString("）：")
	items := codingPlanCoverageItems(res)
	for _, it := range items {
		b.WriteString("\n> - ")
		b.WriteString(it.Requirement)
		b.WriteString(" → ")
		switch {
		case it.Gap != "" && it.Step != "":
			b.WriteString(it.Step)
			b.WriteString("，⚠ 缺口：")
			b.WriteString(it.Gap)
		case it.Gap != "":
			b.WriteString("⚠ 缺口：")
			b.WriteString(it.Gap)
		default:
			b.WriteString(it.Step)
		}
	}
	if rewritten {
		b.WriteString("\n> 缺项已由计划模型重写 1 次。")
	}
	return b.String()
}

func codingPlanCoverageFeedback(gaps []codingPlanCoverageItem) string {
	var b strings.Builder
	b.WriteString("需求覆盖核对发现缺口，请只补齐下列缺口，不扩大请求范围：\n")
	for _, it := range gaps {
		if strings.TrimSpace(it.Gap) == "" {
			continue
		}
		b.WriteString("- 要求：")
		b.WriteString(codingPlanCoverageSingleLine(it.Requirement))
		if step := codingPlanCoverageSingleLine(it.Step); step != "" {
			b.WriteString("（当前步骤 ")
			b.WriteString(step)
			b.WriteString("）")
		}
		b.WriteString("：缺口 ")
		b.WriteString(codingPlanCoverageSingleLine(it.Gap))
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// applyCodingPlanCoverageCheck runs the pre-approval coverage check when the
// gray switch is on. It returns the (possibly once-rewritten) plan plus the
// banner to prepend to the approve card markdown. A failed or unparsable check
// records unreviewed and returns the original plan with coverage_unchecked.
func (h *IMMessageHandler) applyCodingPlanCoverageCheck(userID, goal, projectPath string, tasks []*v2.TaskItem) ([]*v2.TaskItem, string) {
	if h == nil || len(tasks) < codingWorkbenchPlanMinTasks || !codingPlanCoverageCheckEnabled(h) {
		return tasks, ""
	}
	started := time.Now()
	planMarkdown := formatCodingWorkbenchPlanMarkdown(goal, tasks)
	raw, cfg, planUsage := h.callCodingPlanCoverageModel(userID, goal, planMarkdown)
	elapsed := time.Since(started).Milliseconds()
	model := strings.TrimSpace(cfg.Model)
	sameModel := !h.codingRolesDistinct(userID)
	entry := codingagent.ReviewLedgerEntry{
		TaskID:          "coding-plan",
		Trigger:         codingagent.ReviewTriggerRequirementCoverage,
		ReviewerRole:    codingModelRoleCoding,
		ReviewerModel:   model,
		SameModel:       sameModel,
		DurationMS:      elapsed,
		MaterialsDigest: codingagent.ReviewMaterialsDigest(goal, planMarkdown),
	}
	entry = planUsage.applyToLedger(entry)
	res, parsed := parseCodingPlanCoverage(raw)
	if strings.TrimSpace(raw) == "" || model == "" || !parsed {
		entry.Verdict = codingagent.ReviewVerdictUnreviewed
		h.appendCodingReviewLedger(userID, entry)
		log.Printf("[coding-plan] coverage unchecked user=%s model=%s reason=unavailable_or_unparsed", userID, model)
		return tasks, codingPlanCoverageBanner(codingPlanCoverageResult{}, model, sameModel, false, true)
	}
	gaps := codingPlanCoverageGaps(res)
	issues := make([]codingagent.ReviewIssue, 0, len(gaps))
	for _, it := range gaps {
		target := it.Step
		if target == "" {
			target = "plan"
		}
		issues = append(issues, codingagent.ReviewIssue{
			Op:       "insert",
			Target:   target,
			Change:   it.Gap,
			Evidence: it.Requirement,
		})
	}
	entry.Issues = issues
	outTasks := tasks
	rewritten := false
	if len(gaps) > 0 {
		entry.Verdict = codingagent.ReviewVerdictIssues
		if revised, ok := runCodingPlanCoverageRewrite(h, userID, goal, projectPath, planMarkdown, codingPlanCoverageFeedback(gaps), tasks); ok {
			outTasks, rewritten = revised, true
		}
	} else {
		entry.Verdict = codingagent.ReviewVerdictPass
	}
	h.appendCodingReviewLedger(userID, entry)
	log.Printf("[coding-plan] coverage checked user=%s items=%d gaps=%d same_model=%t rewritten=%t", userID, len(codingPlanCoverageItems(res)), len(gaps), sameModel, rewritten)
	return outTasks, codingPlanCoverageBanner(res, model, sameModel, rewritten, false)
}
