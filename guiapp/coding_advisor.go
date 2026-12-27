package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// coding_advisor.go — the review-slot advisor.
//
// The reference MiniMax Code advisor is MODEL-initiated: the main model asks
// for advice at four moments (before acting, when stuck, before changing
// direction, before declaring the work done), the advisor answers in text, and
// the answer costs the main conversation nothing but one tool result.
//
// This file is the desktop half of that contract:
//
//   - the tool definition and its dispatch branch,
//   - the review-slot resolution (the advisor runs on the REVIEW slot; there
//     is no third slot and the review pin keeps the same protection the
//     locked review child gets),
//   - the bounded payload the advisor reads (requirement, goal, changes,
//     verification, the main model's own question),
//   - the per-turn call cap and the timeout, so one turn can neither run away
//     with money nor hang on a slow endpoint.
//
// The advisor's answer is advice. It is not a verifier's evidence, it does not
// unlock a write permission, and it never replaces the host's own gates. A
// host that cannot reach the advisor degrades to "not reviewed" and the turn
// keeps moving.

const codingAdvisorToolName = codingagent.AdvisorToolName

var (
	// codingAdvisorMaxCallsPerTask bounds the advisor cost of one coding TASK.
	// The shared review budget on the handler enforces this per-trigger cap,
	// so it covers every agent turn of that task and survives a rebuilt
	// callbacks object (resume/retry).
	// The reference advisor lets the main model ask whenever it wants; an
	// unbounded budget would let one turn spend the user's money without a
	// decision.
	codingAdvisorMaxCallsPerTask = 3
)

// codingAdvisorTimeoutSec is the whole-call limit for one advisor
// consultation, including scheduling/queue wait and reading the response body.
// It reuses the provider's EffectiveTimeoutSec (NormalizeAgentTimeoutSec:
// <=0 -> 600, 1..239 -> 240, >900 -> 900; default 600s). There is no separate
// two-minute cap any more.
func codingAdvisorTimeoutSec(cfg corelib.MaclawLLMConfig) int {
	return cfg.EffectiveTimeoutSec()
}

// codingAdvisorTimeoutForCall is a variable only so tests can shorten the
// whole-call deadline without waiting 240s.
var codingAdvisorTimeoutForCall = func(cfg corelib.MaclawLLMConfig) time.Duration {
	return time.Duration(codingAdvisorTimeoutSec(cfg)) * time.Second
}

// codingAdvisorModelForCall replaces the advisor model lookup. Tests install
// it so an advisor call does not need a saved profile.
var codingAdvisorModelForCall func(*IMMessageHandler, string) corelib.MaclawLLMConfig

func init() {
	codingStaticCompatibilityInventory = append(codingStaticCompatibilityInventory, codingStaticAdvisorItem())
}

// codingStaticAdvisorItem is the local inventory row for the advisor. The
// advisor returns text, so it has no workspace effect; but it does spend the
// review slot on an independent model call, so it is control-plane: the
// uncorrelated compatibility surface must not offer it, exactly like the
// read-only child delegation it resembles. There is no remote row: a remote
// model must not make this host spend the local review slot.
func codingStaticAdvisorItem() codingStaticCompatibilityInventoryItem {
	return codingStaticCompatibilityInventoryItem{
		HostKind:     codingStaticCompatibilityHostLocal,
		Name:         codingAdvisorToolName,
		Capability:   tool.CapabilityID("coding.advisor_consult"),
		Effect:       tool.EffectReadOnly,
		BindingScope: "host",
		ControlPlane: true,
	}
}

// codingAdvisorEnabled reports whether coding turns may consult the review-slot
// advisor. The product default is on; an explicit off is the operator's opt-out
// (编程设置 → 审查模型顾问).
//
// Only the published config snap is read. A cold app has no snap, and a cold
// read here would pull the config file into a path that runs on every model
// request. An unpublished snap is an UNKNOWN operator choice, and a feature
// that spends the review slot must not fire on unknown state, so the missing
// snap keeps failing closed; the side-effect-free peek stays intact.
func codingAdvisorEnabled(h *IMMessageHandler) bool {
	if h == nil || h.app == nil {
		return false
	}
	cfg := h.app.PeekConfig()
	if cfg == nil {
		return false
	}
	return cfg.IsCodingAdvisorEnabled()
}

// codingAdvisorOn is the per-turn decision. The tool and the prompt section
// both read it, so the model never sees a tool the prompt does not describe.
func (c *codingSubAgentCallbacks) codingAdvisorOn() bool {
	if c == nil || c.subagent == nil {
		return false
	}
	return codingAdvisorEnabled(c.subagent.handler)
}

// codingAdvisorToolAvailableForTask mirrors the BuildTools branch
// conditions: the advisor belongs to the ordinary coding belt only. A
// goal-plan turn has its own review channel, a read-only inquiry turn has
// nothing to check, and a run/build turn has nothing to change direction
// about. The prompt section, the rendered tool and the execution gate all
// agree on this answer.
func codingAdvisorToolAvailableForTask(task *TaskItem, reqCtx string) bool {
	if task == nil {
		return false
	}
	if taskIsGoalPlanPhase(task, reqCtx) {
		return false
	}
	if codingTaskLooksInquiry(task) {
		return false
	}
	if codingTaskLooksOperational(task) {
		return false
	}
	return true
}

// codingAdvisorSurfaceOffers reports whether THIS request surface offers the
// advisor tool.
//
// It is the single answer for all three faces of the advisor:
//
//   - the rendered tool list: the ordinary coding belt carries the advisor,
//     and the posture, role and compatibility filters drop it elsewhere;
//   - the prompt section: a prompt that names an uncallable tool creates a
//     failed-call loop;
//   - the execution gate: a call that arrives on a surface without the
//     advisor must not spend the review slot.
//
// The prompt cache is scoped to it as well: replaying a prompt whose advisor
// state no longer holds would leave the model reading about a tool the
// surface does not offer.
func (c *codingSubAgentCallbacks) codingAdvisorSurfaceOffers() bool {
	if c == nil || c.subagent == nil {
		return false
	}
	if !c.codingAdvisorOn() {
		return false
	}
	// Horizon owns its own frozen episode surface; the advisor is not in it.
	if c.subagent.horizonPosture {
		return false
	}
	// The uncorrelated compatibility surface has no transport correlation:
	// its prompt never mentions the advisor and its tool list drops it.
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		return false
	}
	// A read-only inspection child renders a lean brief and a role-filtered
	// tool list. Neither of them carries the advisor.
	if c.codingAdvisorInspectionRole() {
		return false
	}
	return codingAdvisorToolAvailableForTask(c.task, c.reqCtx)
}

// codingAdvisorDistinctModelAvailable reports whether the advisor would run on
// a model distinct from the current coding turn. When both pairs are known and
// identical, hiding the tool from the prompt and tool list avoids wasting
// prompt tokens on a call that would short-circuit with self_check anyway.
// executeConsultAdvisor still keeps its own R5 short-circuit as defense in
// depth for direct or stale calls.
func (c *codingSubAgentCallbacks) codingAdvisorDistinctModelAvailable() bool {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return true
	}
	if strings.TrimSpace(c.subagent.cfg.URL) == "" || strings.TrimSpace(c.subagent.cfg.Model) == "" {
		return true
	}
	cfg := codingAdvisorLLMConfig(c.subagent.handler, c.codingAdvisorOwnerID())
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return true
	}
	return !codingAdvisorSameModelAsTurn(cfg, c.subagent.cfg)
}

// codingAdvisorOfferedInPromptAndTools is the single gate for rendering the
// advisor tool definition, its prompt section, and host-side stuck nudges.
func (c *codingSubAgentCallbacks) codingAdvisorOfferedInPromptAndTools() bool {
	return c.codingAdvisorSurfaceOffers() && c.codingAdvisorDistinctModelAvailable()
}

const codingAdvisorStuckNudgeThreshold = 3

// codingAdvisorRecordToolOutcomeAndNudge tracks consecutive failed/timed-out
// tool calls in the current turn and appends a one-shot hint once the coding
// model hits a failure streak while a distinct advisor is offered and still
// has call budget left. Policy blocks (codingToolOutcomeBlocked) are ignored
// because the advisor cannot grant permission.
func (c *codingSubAgentCallbacks) codingAdvisorRecordToolOutcomeAndNudge(name string, result *codingToolExecutionResult) {
	if c == nil || result == nil {
		return
	}
	c.advisorNudgeMu.Lock()
	if strings.EqualFold(strings.TrimSpace(name), codingAdvisorToolName) {
		c.advisorFailStreak = 0
		c.advisorNudgeSent = false
		c.advisorNudgeMu.Unlock()
		return
	}
	switch result.Outcome {
	case codingToolOutcomeSuccess:
		c.advisorFailStreak = 0
		c.advisorNudgeSent = false
		c.advisorNudgeMu.Unlock()
		return
	case codingToolOutcomeFailed, codingToolOutcomeTimeout:
		c.advisorFailStreak++
	default:
		// Policy blocks and other non-execution outcomes do not indicate a
		// coding impasse that the advisor can help resolve.
		c.advisorNudgeMu.Unlock()
		return
	}
	streak := c.advisorFailStreak
	if streak < codingAdvisorStuckNudgeThreshold || c.advisorNudgeSent {
		c.advisorNudgeMu.Unlock()
		return
	}
	c.advisorNudgeMu.Unlock()

	if !c.codingAdvisorOfferedInPromptAndTools() {
		return
	}
	if c.subagent != nil && c.subagent.handler != nil {
		if calls, _, _, _ := c.subagent.handler.reviewBudgetUsageSnapshot(c.codingAdvisorOwnerID(), codingAdvisorTaskLabel(c)); calls >= codingAdvisorMaxCallsPerTask {
			return
		}
	}
	c.advisorNudgeMu.Lock()
	if c.advisorNudgeSent {
		c.advisorNudgeMu.Unlock()
		return
	}
	c.advisorNudgeSent = true
	c.advisorNudgeMu.Unlock()

	nudge := fmt.Sprintf("\n\n[系统提示] 工具已连续失败 %d 次。建议调用 %s 向审查模型简要说明当前卡点与失败输出，获取独立诊断后再继续修改。", streak, codingAdvisorToolName)
	result.Text += nudge
}

// codingAdvisorInspectionRole reports whether this subagent is a read-only
// inspection child. Those children get their own lean prompt and a
// role-filtered tool list, so neither of them carries the advisor.
func (c *codingSubAgentCallbacks) codingAdvisorInspectionRole() bool {
	if c == nil || c.subagent == nil || c.subagent.nestDepth <= 0 {
		return false
	}
	return c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer
}

// codingAdvisorPromptAllowed decides whether the prompt may mention the
// advisor. Both conditions must hold: the operator turned it on, and this
// turn's posture actually offers the tool.
func codingAdvisorPromptAllowed(task *TaskItem, reqCtx string, opts []codingSystemPromptOptions) bool {
	enabled := false
	for _, opt := range opts {
		if opt.advisorEnabled {
			enabled = true
			break
		}
	}
	if !enabled {
		return false
	}
	return codingAdvisorToolAvailableForTask(task, reqCtx)
}

// buildCodingAdvisorToolDefinition describes the advisor to the main model.
func buildCodingAdvisorToolDefinition() map[string]interface{} {
	return buildToolDef(
		codingAdvisorToolName,
		"请顾问模型复核当前回合。顾问跑在审查模型上，只读到你写在这里的内容：不读文件、不跑命令、不解锁任何写权限。它的意见是建议，不是授权，也不能替代你自己的验证证据。调用前先用一句话在对话里说明你要核对什么、为什么现在问。question 必填，写清楚要核对什么；context 可选，贴宿主不知道、但顾问需要的事实（例如命令失败输出、你推断出的语义差别）；宿主已经给出的计划、改动与已执行的验证不用重复贴。本任务的调用次数有上限，顾问不可用时它只会回一句「未复核」。",
		map[string]interface{}{
			"question": map[string]interface{}{
				"type":        "string",
				"description": "必填。你想让顾问核对什么。",
			},
			"context": map[string]interface{}{
				"type":        "string",
				"description": "可选。宿主不知道、但顾问需要的事实：命令失败输出、你推断出的语义差别等。宿主已提供的计划、改动与验证不用重复贴。",
			},
		},
		nil,
	)
}

// codingAdvisorArgs is the model-facing argument shape.
type codingAdvisorArgs struct {
	Question string `json:"question"`
	Context  string `json:"context"`
}

func parseCodingAdvisorArgs(argsJSON string) (codingAdvisorArgs, error) {
	raw := strings.TrimSpace(argsJSON)
	if raw == "" {
		return codingAdvisorArgs{}, errors.New("question is required")
	}
	var args codingAdvisorArgs
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return codingAdvisorArgs{}, fmt.Errorf("invalid arguments: %v", err)
	}
	args.Question = strings.TrimSpace(args.Question)
	args.Context = strings.TrimSpace(args.Context)
	if args.Question == "" {
		return codingAdvisorArgs{}, errors.New("question is required")
	}
	return args, nil
}

// codingAdvisorNotReviewedResult builds the "not reviewed" answer.
//
// The advisor is ADVISORY: a consultation that cannot run must never be
// recorded as a rejected dynamic tool. The quality gate counts a rejected
// dynamic tool as a task failure, so without this flag an unreachable review
// model, a timeout, or the per-task cap would fail the whole coding task
// over an optional second opinion.
func codingAdvisorNotReviewedResult(text string, outcome codingToolOutcome) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:                          text,
		Outcome:                       outcome,
		SkipRejectedDynamicToolRecord: true,
	}
}

// executeConsultAdvisor is the dispatch branch for the advisor tool. Every
// failure path answers "not reviewed" instead of blocking the turn: a missing
// review model, a timeout or a dead endpoint must not strand the main model.
func (c *codingSubAgentCallbacks) executeConsultAdvisor(argsJSON string) codingToolExecutionResult {
	if c == nil || c.subagent == nil {
		return codingAdvisorNotReviewedResult("顾问未复核：编程回合未初始化。", codingToolOutcomeFailed)
	}
	if c.ShouldStop() {
		return codingAdvisorNotReviewedResult("顾问未复核：本回合已取消。", codingToolOutcomeFailed)
	}
	// Defense in depth: the tool is not rendered while the feature is off, so
	// a call that arrives anyway must not spend the review slot.
	if !c.codingAdvisorOn() {
		return codingAdvisorNotReviewedResult("顾问未复核：审查模型顾问未启用。", codingToolOutcomeBlocked)
	}
	// Defense in depth, second gate: the tool list, the prompt and this
	// branch must agree. A surface that does not offer the advisor (a plan,
	// inquiry or run/build turn, a horizon episode, a read-only inspection
	// child, or a request without transport correlation) must not start an
	// advisor call: it would spend the review slot on a surface whose prompt
	// never described it.
	if !c.codingAdvisorSurfaceOffers() {
		return codingAdvisorNotReviewedResult(
			"顾问未复核：本回合不提供顾问（该界面的工具与提示词都没有顾问）。请按自己的判断继续推进。",
			codingToolOutcomeBlocked,
		)
	}
	args, err := parseCodingAdvisorArgs(argsJSON)
	if err != nil {
		return codingAdvisorNotReviewedResult(
			fmt.Sprintf("顾问未复核：参数不合法（%v）。请用 question 说明要核对什么后重试。", err),
			codingToolOutcomeFailed,
		)
	}
	cfg := codingAdvisorLLMConfig(c.subagent.handler, c.codingAdvisorOwnerID())
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return codingAdvisorNotReviewedResult(
			"顾问未复核：审查模型未配置（没有可用的端点与模型名）。请按自己的判断继续推进。",
			codingToolOutcomeFailed,
		)
	}
	// The review slot keeps its pair. The Hub workload hint must not replace
	// the model the operator pinned; this is the same protection the locked
	// review child gets through RouteTurn.
	if cfg.RouteSource != mcpCallerModelRoute {
		cfg.RouteSource = codingReviewModelRoute
	}
	sameModel := codingAdvisorSameModelAsTurn(cfg, c.subagent.cfg)
	// R5 short-circuit: a same-model pair has little independent value. Do
	// not call the review model, show no waiting state (the pending model is
	// empty for a same-model pair) and do not spend the per-task advisor cap;
	// the ledger records self_check only, never advised.
	if sameModel {
		started := time.Now()
		entry := codingAdvisorLedgerEntry(c, cfg, true, started, "", nil)
		entry.StopReason = codingagent.ReviewStopReasonSelfCheck
		c.recordCodingAdvisorLedgerEntry(entry, codingLLMUsageTotals{})
		return codingAdvisorNotReviewedResult(
			fmt.Sprintf("顾问未复核：审查模型与本回合主模型是同一个模型（%s），同款自审不发起独立调用。请按自己的判断自查并在回复里说明。", strings.TrimSpace(cfg.Model)),
			codingToolOutcomeFailed,
		)
	}
	diffText, diffScope := c.codingAdvisorDiff()
	adviceHistory := c.codingAdvisorAdviceHistory()
	payload := codingagent.BuildAdvisorUserPrompt(codingagent.AdvisorRequest{
		Requirement:    c.codingAdvisorRequirement(),
		HostContext:    c.codingAdvisorHostContext(),
		Plan:           c.codingAdvisorGoal(),
		Changes:        c.codingAdvisorChanges(),
		Diff:           diffText,
		DiffScope:      diffScope,
		Verification:   c.codingAdvisorVerification(),
		Context:        args.Context,
		Question:       args.Question,
		PreviousAdvice: c.codingAdvisorPreviousAdvice(),
		AdviceHistory:  adviceHistory,
		SameModel:      sameModel,
		AdvisorModel:   strings.TrimSpace(cfg.Model),
	})
	// Shared review budget: the pre-call gates use only what the host
	// already knows (call counts, wall clock, payload size warning).
	if reason := c.codingAdvisorReserveBudget(payload); reason != "" {
		entry := codingAdvisorLedgerEntry(c, cfg, false, time.Time{}, payload, nil)
		entry.Verdict = codingagent.ReviewVerdictBudgetExhausted
		entry.BudgetExhausted = true
		entry.BudgetReason = reason
		entry.StopReason = codingagent.ReviewStopReasonBudgetExhaust
		entry.MaterialsScope = diffScope
		c.recordCodingAdvisorLedgerEntry(entry, codingLLMUsageTotals{})
		if reason == "advisor_cap" {
			return codingAdvisorNotReviewedResult(
				fmt.Sprintf("顾问未复核：本任务的顾问调用次数已达上限（%d）。请按自己的判断继续推进，不要再调用顾问。", codingAdvisorMaxCallsPerTask),
				codingToolOutcomeBlocked,
			)
		}
		return codingAdvisorNotReviewedResult(
			fmt.Sprintf("顾问未复核：本任务的共享审查预算已用尽（%s）。请按自己的判断继续推进，不要再调用顾问。", reason),
			codingToolOutcomeBlocked,
		)
	}
	// The trail names the model the advice came from, so the reader knows
	// which second opinion the turn bought. The name is taken back when the
	// call fails: a consultation that answered nothing bought no advice, and
	// the marker must not claim otherwise.
	started := time.Now()
	c.codingAdvisorRecordModel(cfg.Model)
	advice, usage, stopReason, err := c.callCodingAdvisor(cfg, payload)
	if err != nil {
		entry := codingAdvisorLedgerEntry(c, cfg, sameModel, started, payload, err)
		entry.StopReason = stopReason
		entry.MaterialsScope = diffScope
		c.recordCodingAdvisorLedgerEntry(entry, usage)
		c.codingAdvisorForgetModel()
		log.Printf("[coding-advisor] consult failed owner=%q stop=%s: %v", c.codingAdvisorOwnerID(), stopReason, err)
		return codingAdvisorNotReviewedResult(
			fmt.Sprintf("顾问未复核：%v。这不是复核意见，也不能替代你自己的验证；请按自己的判断继续推进，不要反复重试顾问。", err),
			codingToolOutcomeFailed,
		)
	}
	// Record what the main model actually received: the next consultation's
	// "follow up on earlier advice" section must quote the advice the model
	// was given, and the retained copy stays bounded by the advice budget
	// instead of keeping the raw answer for the whole task.
	text := codingagent.TruncateAdvisorAdvice(codingAdvisorAdviceText(advice))
	entry := codingAdvisorLedgerEntry(c, cfg, sameModel, started, payload, nil)
	entry.MaterialsScope = diffScope
	entry.AdviceID = c.codingAdvisorNextAdviceID()
	entry.AdviceSummary = text
	c.recordCodingAdvisorLedgerEntry(entry, usage)
	c.codingAdvisorRecordAdvice(text)
	return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeSuccess}
}

// codingAdvisorTaskLabel names the task whose coding round asked for advice.
func codingAdvisorTaskLabel(c *codingSubAgentCallbacks) string {
	if c == nil || c.task == nil {
		return "-"
	}
	if n := taskDisplayNumber(c.task); n > 0 {
		return fmt.Sprintf("T%d", n)
	}
	return "-"
}

// codingAdvisorLedgerEntry builds the unified-ledger record for one advisor
// consultation. A successful distinct consultation is advisory only (advised,
// never pass); a same-model answer is self_check (invariant 1); a failed call
// is unreviewed so it never counts as a review.
func codingAdvisorLedgerEntry(c *codingSubAgentCallbacks, cfg corelib.MaclawLLMConfig, sameModel bool, started time.Time, payload string, callErr error) codingagent.ReviewLedgerEntry {
	verdict := codingagent.ReviewVerdictAdvised
	if callErr != nil {
		verdict = codingagent.ReviewVerdictUnreviewed
	} else if sameModel {
		verdict = codingagent.ReviewVerdictSelfCheck
	}
	duration := int64(0)
	if !started.IsZero() {
		duration = time.Since(started).Milliseconds()
	}
	return codingagent.ReviewLedgerEntry{
		TaskID:          codingAdvisorTaskLabel(c),
		Trigger:         codingagent.ReviewTriggerAdvisor,
		ReviewerRole:    codingModelRoleReview,
		ReviewerModel:   strings.TrimSpace(cfg.Model),
		SameModel:       sameModel,
		DurationMS:      duration,
		MaterialsDigest: codingagent.ReviewMaterialsDigest(payload),
		Verdict:         verdict,
	}
}

// recordCodingAdvisorLedgerEntry appends one advisor consultation to the
// host's unified review ledger. It never changes the turn outcome.
func (c *codingSubAgentCallbacks) recordCodingAdvisorLedgerEntry(entry codingagent.ReviewLedgerEntry, usage codingLLMUsageTotals) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return
	}
	c.subagent.handler.appendCodingReviewLedger(c.codingAdvisorOwnerID(), usage.applyToLedger(entry))
}

// codingAdvisorReserveBudget reserves one review-slot call from the shared
// per-(user, task) budget. An empty return means the call may proceed.
func (c *codingSubAgentCallbacks) codingAdvisorReserveBudget(payload string) string {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return ""
	}
	return c.subagent.handler.reserveCodingReviewCall(
		c.codingAdvisorOwnerID(),
		codingAdvisorTaskLabel(c),
		codingagent.ReviewTriggerAdvisor,
		len([]rune(payload)),
	)
}

// codingAdvisorPendingModel resolves the advisor model for the tool_started
// event without changing any state. A same-model pair returns empty: the
// consultation short-circuits (R5) and must not show a waiting state.
func (c *codingSubAgentCallbacks) codingAdvisorPendingModel() string {
	if c == nil || c.subagent == nil {
		return ""
	}
	cfg := codingAdvisorLLMConfig(c.subagent.handler, c.codingAdvisorOwnerID())
	model := strings.TrimSpace(cfg.Model)
	if model == "" || strings.TrimSpace(cfg.URL) == "" {
		return ""
	}
	if codingAdvisorSameModelAsTurn(cfg, c.subagent.cfg) {
		return ""
	}
	return model
}

// codingAdvisorAdviceText strips the child-result review header from the
// advice. The advisor is not a read-only child: its answer must never look
// like a child handoff, even when the advisor model quotes that header back.
func codingAdvisorAdviceText(advice string) string {
	advice = strings.TrimSpace(advice)
	if advice == "" {
		return ""
	}
	lines := strings.Split(advice, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == codingagent.ChildResultHeader {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// codingAdvisorLLMConfig resolves the advisor pair. It reuses the review-slot
// resolution the locked read-only child uses, so the advisor inherits the
// review pin without inventing a third slot.
func codingAdvisorLLMConfig(handler *IMMessageHandler, ownerID string) corelib.MaclawLLMConfig {
	switch {
	case codingAdvisorModelForCall != nil:
		return codingAdvisorModelForCall(handler, ownerID)
	case codingReviewModelForChild != nil:
		return codingReviewModelForChild(handler, ownerID)
	case handler != nil:
		return handler.codingPlanLLMConfigForSession(ownerID)
	}
	return corelib.MaclawLLMConfig{}
}

// codingAdvisorSameModelAsTurn compares the MATERIALIZED advisor pair with the
// pair this turn's main model actually runs on. The comparison is on endpoint
// and model id, because that is what decides whether the advisor is a second
// opinion or the same model talking to itself.
func codingAdvisorSameModelAsTurn(advisor, turn corelib.MaclawLLMConfig) bool {
	advisorURL := strings.TrimSpace(advisor.URL)
	turnURL := strings.TrimSpace(turn.URL)
	if advisorURL == "" || turnURL == "" {
		return false
	}
	if !strings.EqualFold(advisorURL, turnURL) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(advisor.Model), strings.TrimSpace(turn.Model))
}

// codingAdvisorRequestTrace mirrors the request trace of the coding round
// that asked for the consultation.
//
// The advisor runs as a tool inside a coding round, so its model request must
// carry that round's owner, request id, loop id and iteration. Without them
// the scheduler splits one turn's usage across two owners, logs a trace gap,
// and the per-turn diagnostics cannot correlate the advisor call with the
// turn that made it. Only the caller name is the advisor's own.
func (c *codingSubAgentCallbacks) codingAdvisorRequestTrace() llm.RequestTrace {
	trace := llm.RequestTrace{Caller: "coding-advisor", Role: codingModelRoleReview}
	if c == nil || c.subagent == nil {
		return trace
	}
	// The round trace is the identity of the model round that is running
	// now. The advisor tool executes AFTER that round's request finished, so
	// the scheduler lease slot is already released by then; the round trace is
	// what still names the owner, the request, the loop and the iteration.
	haveRound := false
	if inherited := c.llmRoundTrace; strings.TrimSpace(inherited.Caller) != "" {
		trace = inherited
		haveRound = true
	} else if slot := c.llmLeaseSlot; slot != nil {
		slot.mu.Lock()
		inherited := slot.trace
		slot.mu.Unlock()
		if strings.TrimSpace(inherited.Caller) != "" {
			trace = inherited
			haveRound = true
		}
	}
	if !haveRound {
		// No round at all (the advisor ran outside a model round): fall back
		// to the loop identity, which is the same source the round trace uses.
		if loopCtx := c.subagent.loopCtx; loopCtx != nil {
			trace.OwnerID = strings.TrimSpace(loopCtx.Runtime.PolicyOwnerID)
			if trace.OwnerID == "" {
				trace.OwnerID = strings.TrimSpace(loopCtx.UserID)
			}
			trace.RequestID = strings.TrimSpace(loopCtx.Runtime.RequestID)
			trace.LoopID = strings.TrimSpace(loopCtx.ID)
		}
	}
	if strings.TrimSpace(trace.OwnerID) == "" {
		trace.OwnerID = c.codingAdvisorOwnerID()
	}
	// The advisor spends the review slot on every path, including the
	// inherited-round path, so the trace must always say review and name the
	// pin layer that supplied the advisor model.
	trace.Caller = "coding-advisor"
	trace.Role = codingModelRoleReview
	trace.Layer = ""
	if c.subagent.handler != nil {
		trace.Layer = c.subagent.handler.codingRoleLayer(c.codingAdvisorOwnerID(), codingModelRoleReview)
	}
	return trace
}

// callCodingAdvisor runs one advisor call bounded by the provider's whole-call
// limit (codingAdvisorTimeoutSec -> EffectiveTimeoutSec, 240–900s, default
// 600s). Queue wait and reading the response body both count inside that
// deadline. AwaitResponse keeps the read alive across a scheduling slot
// release; YieldSlotOnPreempt releases the slot on preemption without
// cancelling the read. The same total is passed as the request timeout: with
// AwaitResponse the timeout only releases the scheduling slot, while the ctx
// deadline is the single hard upper bound. The turn ctx still cancels the
// call immediately.
func (c *codingSubAgentCallbacks) callCodingAdvisor(cfg corelib.MaclawLLMConfig, payload string) (string, codingLLMUsageTotals, string, error) {
	var usage codingLLMUsageTotals
	total := codingAdvisorTimeoutForCall(cfg)
	if total <= 0 {
		total = time.Duration(codingAdvisorTimeoutSec(cfg)) * time.Second
	}
	parent, cancelParent := c.toolContext()
	defer cancelParent()
	ctx, cancel := context.WithTimeout(parent, total)
	defer cancel()
	ctx = llm.WithRequestTrace(ctx, c.codingAdvisorRequestTrace())
	messages := []interface{}{
		map[string]string{"role": "system", "content": codingagent.AdvisorSystemPrompt()},
		map[string]string{"role": "user", "content": payload},
	}
	resp, err := doSimpleLLMRequestWithOptions(ctx, cfg, messages, c.codingAdvisorHTTPClient(), total, simpleLLMRequestOptions{
		AwaitResponse:      true,
		YieldSlotOnPreempt: true,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", usage, codingagent.ReviewStopReasonTimeout, fmt.Errorf("等待超过总时限（%s）", total.Round(time.Second))
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return "", usage, codingagent.ReviewStopReasonCancelled, errors.New("本回合已取消")
		}
		stop := codingagent.ReviewStopReasonUpstreamError
		if isLLMBudgetFiredError(err) {
			stop = codingagent.ReviewStopReasonTimeout
		}
		return "", usage, stop, fmt.Errorf("顾问模型调用失败：%v", err)
	}
	if resp == nil {
		return "", usage, codingagent.ReviewStopReasonEmptyResponse, errors.New("顾问模型没有返回内容")
	}
	usage.add(cfg, resp.Usage)
	advice := strings.TrimSpace(resp.Content)
	if advice == "" {
		advice = strings.TrimSpace(resp.RawContent)
	}
	if advice == "" {
		return "", usage, codingagent.ReviewStopReasonEmptyResponse, errors.New("顾问模型返回了空内容")
	}
	return advice, usage, "", nil
}

func (c *codingSubAgentCallbacks) codingAdvisorHTTPClient() *http.Client {
	if c != nil && c.subagent != nil && c.subagent.httpClient != nil {
		return c.subagent.httpClient
	}
	if c != nil && c.subagent != nil && c.subagent.handler != nil && c.subagent.handler.client != nil {
		return c.subagent.handler.client
	}
	return &http.Client{}
}

// codingAdvisorOwnerID is the session owner the review slot is pinned for.
func (c *codingSubAgentCallbacks) codingAdvisorOwnerID() string {
	if c == nil || c.subagent == nil {
		return ""
	}
	if c.subagent.permissionOwnerID != "" {
		return strings.TrimSpace(c.subagent.permissionOwnerID)
	}
	if c.subagent.loopCtx != nil {
		return strings.TrimSpace(c.subagent.loopCtx.UserID)
	}
	return ""
}

// codingAdvisorRecordAdvice keeps the bounded recent advice history so the
// next consultation can ask the advisor to follow up on each numbered entry.
func (c *codingSubAgentCallbacks) codingAdvisorRecordAdvice(advice string) {
	if c == nil {
		return
	}
	advice = strings.TrimSpace(advice)
	if advice == "" {
		return
	}
	c.advisorMu.Lock()
	defer c.advisorMu.Unlock()
	c.advisorAdviceHistory = append(c.advisorAdviceHistory, advice)
	if len(c.advisorAdviceHistory) > codingagent.AdvisorMaxAdviceEntries {
		c.advisorAdviceHistory = c.advisorAdviceHistory[len(c.advisorAdviceHistory)-codingagent.AdvisorMaxAdviceEntries:]
	}
}

// codingAdvisorAdviceHistory returns the recent advice the main model
// received, oldest to newest. If this callbacks object is fresh (a resumed or
// retried task), the history is restored from the persisted review ledger.
func (c *codingSubAgentCallbacks) codingAdvisorAdviceHistory() []string {
	if c == nil {
		return nil
	}
	c.advisorMu.Lock()
	if len(c.advisorAdviceHistory) > 0 {
		out := append([]string(nil), c.advisorAdviceHistory...)
		c.advisorMu.Unlock()
		return out
	}
	c.advisorMu.Unlock()
	if c.subagent == nil || c.subagent.handler == nil {
		return nil
	}
	label := codingAdvisorTaskLabel(c)
	entries := c.subagent.handler.codingReviewLedgerEntries(c.codingAdvisorOwnerID())
	var restored []string
	for _, entry := range entries {
		if entry.Trigger != codingagent.ReviewTriggerAdvisor || entry.TaskID != label {
			continue
		}
		if summary := strings.TrimSpace(entry.AdviceSummary); summary != "" {
			restored = append(restored, summary)
		}
	}
	if len(restored) > codingagent.AdvisorMaxAdviceEntries {
		restored = restored[len(restored)-codingagent.AdvisorMaxAdviceEntries:]
	}
	return restored
}

// codingAdvisorPreviousAdvice is the newest advice the main model already
// received.
func (c *codingSubAgentCallbacks) codingAdvisorPreviousAdvice() string {
	history := c.codingAdvisorAdviceHistory()
	if len(history) == 0 {
		return ""
	}
	return history[len(history)-1]
}

// codingAdvisorNextAdviceID numbers the next advisory answer for this task so
// the ledger can trace which consultation produced it. It uses the highest
// existing suffix rather than a row count: the ledger is capped, so an evicted
// a1/a2 would otherwise make the count restart and reuse a retained a3/a4.
func (c *codingSubAgentCallbacks) codingAdvisorNextAdviceID() string {
	label := codingAdvisorTaskLabel(c)
	maxN := 0
	used := map[string]bool{}
	if c != nil && c.subagent != nil && c.subagent.handler != nil {
		prefix := label + "-a"
		for _, entry := range c.subagent.handler.codingReviewLedgerEntries(c.codingAdvisorOwnerID()) {
			if entry.Trigger != codingagent.ReviewTriggerAdvisor || entry.TaskID != label {
				continue
			}
			id := strings.TrimSpace(entry.AdviceID)
			if id == "" {
				continue
			}
			used[id] = true
			if strings.HasPrefix(id, prefix) {
				if n, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); err == nil && n > maxN {
					maxN = n
				}
			}
		}
	}
	for n := maxN + 1; ; n++ {
		candidate := fmt.Sprintf("%s-a%d", label, n)
		if !used[candidate] {
			return candidate
		}
	}
}

// codingAdvisorDiff collects the bounded, filtered diff excerpt for this
// consultation. It reuses GitDiffInspect with localGitDiffRunner (no tool
// event is emitted). When the turn has changed files, only those paths enter
// the excerpt and the scope says so; otherwise the excerpt explicitly covers
// the whole work tree. Sensitive/generated/binary files are replaced with a
// placeholder and kept text is redacted before it reaches the payload, so the
// materials digest is computed over the filtered text.
func (c *codingSubAgentCallbacks) codingAdvisorDiff() (string, string) {
	if c == nil || c.subagent == nil {
		return "", ""
	}
	workDir := strings.TrimSpace(c.projectPath())
	if workDir == "" {
		return "", ""
	}
	ctx, cancel := c.toolContext()
	defer cancel()
	raw, nonGit, err := codingagent.GitDiffInspect(ctx, localGitDiffRunner{c: c}, workDir, false)
	if err != nil || nonGit {
		return "", ""
	}
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == codingagent.GitDiffNoChanges {
		return "", ""
	}
	paths := c.codingAdvisorTurnPaths(workDir)
	scope := codingagent.AdvisorDiffScopeWorkTree
	if len(paths) > 0 {
		scope = codingagent.AdvisorDiffScopeTurnFiles
	}
	excerpt := codingagent.FilterAdvisorDiff(raw, paths)
	if strings.TrimSpace(excerpt) == "" {
		return "", ""
	}
	return excerpt, scope
}

// codingAdvisorTurnPaths lists the work-tree paths this turn changed, so the
// diff excerpt is filtered to them when possible.
func (c *codingSubAgentCallbacks) codingAdvisorTurnPaths(workDir string) []string {
	if c == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		p := raw
		if filepath.IsAbs(p) {
			if rel, err := filepath.Rel(workDir, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				p = rel
			}
		}
		p = strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "./")
		if p == "" || strings.HasPrefix(p, "../") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, f := range c.getFilesModified() {
		add(f)
	}
	for _, f := range c.getFilesCreated() {
		add(f)
	}
	if stat := c.getDiffStat(); stat != nil {
		for _, f := range stat.FileStats {
			add(f.Path)
		}
	}
	return out
}

// codingAdvisorRequirement quotes the confirmed task: what the user asked for.
//
// A goal continuation carries the host's phase contract ("[系统续接] ..."), and
// that contract is a host script, not a user request. The contract belongs to
// the host context; the user's objective inside it is the requirement.
func (c *codingSubAgentCallbacks) codingAdvisorRequirement() string {
	if c == nil || c.task == nil {
		return ""
	}
	var b strings.Builder
	if title := strings.TrimSpace(c.task.Title); title != "" && !isGoalSystemContinuation(title) {
		b.WriteString(title)
		b.WriteString("\n")
	}
	if desc := strings.TrimSpace(c.task.Description); desc != "" && !isGoalSystemContinuation(desc) {
		b.WriteString(desc)
		b.WriteString("\n")
	}
	// A goal continuation states the user's objective inside the contract.
	if objective := goalContinuationObjective(goalContinuationSource(c.task, c.reqCtx)); objective != "" {
		b.WriteString(objective)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// codingAdvisorHostContext is the host's own context for this turn: the
// requirement summary the workbench prepared, the goal continuation contract,
// or the delegation brief of a nested worker.
//
// None of it is the user's own message. The advisor contract says only the
// user's message counts as the requirement, so this text must not be quoted as
// one: it travels in its own, marked section instead.
func (c *codingSubAgentCallbacks) codingAdvisorHostContext() string {
	if c == nil {
		return ""
	}
	var parts []string
	contract := strings.TrimSpace(goalContinuationSource(c.task, c.reqCtx))
	if contract != "" {
		parts = append(parts, contract)
	}
	if ctx := codingPromptChannelText(c.reqCtx, 1200); ctx != "" && ctx != contract {
		parts = append(parts, ctx)
	}
	return strings.Join(parts, "\n\n")
}

// codingAdvisorGoal is the plan side of the payload: what the task must
// satisfy and which files it expects to touch.
func (c *codingSubAgentCallbacks) codingAdvisorGoal() string {
	if c == nil || c.task == nil {
		return ""
	}
	var b strings.Builder
	if len(c.task.AcceptanceCriteria) > 0 {
		b.WriteString("验收标准：\n")
		for _, item := range c.task.AcceptanceCriteria {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			b.WriteString("- " + item + "\n")
		}
	}
	if len(c.task.Files) > 0 {
		b.WriteString("预期涉及文件：" + strings.Join(c.task.Files, "、") + "\n")
	}
	return strings.TrimSpace(b.String())
}

// codingAdvisorChanges summarizes what the main model changed so far.
func (c *codingSubAgentCallbacks) codingAdvisorChanges() string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	if stat := c.getDiffStat(); stat != nil && stat.FilesChanged > 0 {
		b.WriteString(stat.Summary())
		b.WriteString("\n")
		for _, file := range stat.FileStats {
			if !file.HasCounts {
				b.WriteString("- " + file.Path + "（行数未知）\n")
				continue
			}
			b.WriteString(fmt.Sprintf("- %s +%d -%d\n", file.Path, file.Insertions, file.Deletions))
		}
	}
	if modified := c.getFilesModified(); len(modified) > 0 {
		b.WriteString("已修改文件：" + strings.Join(modified, "、") + "\n")
	}
	if created := c.getFilesCreated(); len(created) > 0 {
		b.WriteString("新建文件：" + strings.Join(created, "、") + "\n")
	}
	return strings.TrimSpace(b.String())
}

// codingAdvisorVerification reports what the main model actually ran and
// observed. This is the fact base the advisor checks the plan against.
func (c *codingSubAgentCallbacks) codingAdvisorVerification() string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	commands := c.getCommandsRun()
	if len(commands) == 0 {
		b.WriteString("本回合还没有执行命令。\n")
	} else {
		b.WriteString("已执行命令：\n")
		for _, cmd := range commands {
			status := "失败"
			if cmd.Succeeded {
				status = "成功"
			}
			b.WriteString(fmt.Sprintf("- %s → %s\n", compactSubAgentSearchText(cmd.Command), status))
		}
	}
	if read := c.getFilesRead(); len(read) > 0 {
		b.WriteString(fmt.Sprintf("已读取文件 %d 个。\n", len(read)))
	}
	return strings.TrimSpace(b.String())
}
