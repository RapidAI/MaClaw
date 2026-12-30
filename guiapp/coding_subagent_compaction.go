package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// ---------------------------------------------------------------------------
// Mid-Task Compaction for CodingSubAgent
//
// Codex-inspired improvement: when a single coding task's conversation
// approaches the context window limit, perform in-place compaction —
// summarize older tool results while preserving key anchors (modified file
// paths, recent tool calls). This allows the SubAgent to handle large
// refactoring tasks (50+ file reads) without context degradation.
//
// Design principles:
// - Triggered at 75% of effective context window
// - Preserves: system prompt + last 5 tool call/result pairs + file paths
// - Middle section replaced with a static anchor summary (modified/created
//   file paths + recent command history); deliberately no LLM call — the
//   anchors carry the durable facts and the dropped middle is mostly tool
//   output whose key data is captured by them
// - Recovery prefix tells model "previous work was compacted"
// - Compaction stays armed for the life of the task. A compact that does not
//   shrink the estimate is sealed until the conversation grows past that size,
//   so a long task cannot run past the window after a fixed number of passes.
// ---------------------------------------------------------------------------

const (
	// subAgentCompactionTriggerRatio: compact when tokens exceed this ratio of context window
	subAgentCompactionTriggerRatio = 0.75

	// subAgentHandoffTriggerRatio is the coding/all flag threshold.
	subAgentHandoffTriggerRatio = 0.65

	// subAgentCompactionMaxTriggerTokens caps proactive mid-task compaction on
	// huge-context models (e.g. 256K-800K) after Stage 1 micro-compaction has
	// already folded stale file/bash outputs.
	subAgentCompactionMaxTriggerTokens = 96_000
	subAgentHandoffMaxTriggerTokens    = 72_000

	// subAgentCompactionMaxKeepTokens caps the fitted recent window on huge
	// models so Compact shrinks cleanly below the trigger while preserving
	// enough recent coding context.
	subAgentCompactionMaxKeepTokens = 36_000
	subAgentHandoffMaxKeepTokens    = 28_000

	// Read-only exploration/review/verify tasks lose verbatim evidence on
	// every compaction (no filesystem edits reflect completed work).
	subAgentReadOnlyMaxTriggerTokens        = 108_000
	subAgentReadOnlyHandoffMaxTriggerTokens = 84_000
	subAgentReadOnlyMaxKeepTokens           = 40_000
	subAgentReadOnlyHandoffMaxKeepTokens    = 32_000

	// subAgentCompactionHysteresisTokens guarantees headroom above the kept
	// fixed base (system + user task prompt) + recent tail so a large coding
	// task spec never thrashes compaction on every single tool call.
	subAgentCompactionHysteresisTokens = 16_000

	// MicroCompact guards: folding older tool outputs invalidates the LLM's
	// KV prefix cache, so skip micro-compaction unless it reclaims meaningful
	// headroom and enforce a high-water cooldown between consecutive folds.
	subAgentMicroMinSavedTokens = 4_000
	subAgentMicroMinSavedPct    = 8
	subAgentMicroCooldownDelta  = 12_000

	// subAgentCompactionRecencyWindow: keep last N complete assistant turns intact
	subAgentCompactionRecencyWindow = 5

	// subAgentHandoffRecencyWindow is the live tail when the handoff flag is on.
	subAgentHandoffRecencyWindow = 4

	// subAgentCompactionMarker is the flag-off summary lead. A later compact
	// replaces the previous block instead of appending another one.
	subAgentCompactionMarker = "[上下文压缩]"

	// subAgentDegeneratePromptTokens is a provider prompt size that cannot be a
	// real coding prompt after one that already filled the window. The incident
	// reported 122 tokens immediately after 257658, with no compaction between them.
	subAgentDegeneratePromptTokens = 1000

	// subAgentDegeneratePromptWindow keeps that check off tiny test windows.
	subAgentDegeneratePromptWindow = 8000

	// subAgentCompactionFallbackWindow is only an estimate trigger for a model
	// whose context length is still unknown. It is not a stall ceiling: a
	// guessed 128k window would stop a task that still has output room.
	subAgentCompactionFallbackWindow = 128000
)

// SubAgentCompactor handles mid-task context compaction for CodingSubAgent.
type SubAgentCompactor struct {
	// contextWindow is the effective window when windowFn is nil (tests).
	// Production reads the live model window through windowFn, because the
	// loop can route to a different context length after the hooks are built.
	contextWindow int
	// windowFn returns the context window of the model the loop is about to
	// call. A positive value is authoritative. Zero means unknown: the byte
	// estimate may still compact against the fallback, but a prompt size must
	// not stall the task against a guessed ceiling.
	windowFn        func() int
	compactionCount int
	// sealedEstimate is the token estimate after a compact that did not shrink.
	// ShouldCompact stays quiet until the conversation grows past it, unless
	// the provider prompt already fills the known window.
	sealedEstimate int
	// microHighWater prevents Stage 1 MicroCompact from firing on every turn
	// with 0-3% savings once the conversation settles above microTrigger.
	microHighWater int
	// lastPromptTokens is the provider-reported prompt size of the latest
	// accepted request. The byte estimate is not the only occupancy signal.
	// A shrink that lands under the trigger clears it so a missing usage
	// report cannot keep compacting. fullPromptLatched survives that clear:
	// a later sub-1000 report is still the incident's 122, not proof the
	// window now fits, until a plausible under-window prompt is accepted.
	lastPromptTokens  int
	fullPromptLatched bool
	// forceCompact is set when the latest accepted prompt already fills the
	// known window, so the next transform compacts even if a no-shrink seal
	// is holding. A later prompt under that window clears it.
	forceCompact bool
	// stalled means the prompt fills the window and the last compact did not
	// shrink it. The loop stops instead of sending that prompt again.
	stalled           bool
	filesModifiedFn   func() []string
	filesCreatedFn    func() []string
	filesReadFn       func() []string
	commandsRunFn     func() []CodingSubAgentCommandResult
	expectsMutationFn func() bool
	lossless          bool
	sessionKey        string
	onSpill           func(string)
	taskPrompt        string
	summarizeFn       func(string) string
	lastSummaryMode   string
}

// SetTaskPrompt records the current turn's authoritative user prompt so
// mid-task compaction anchors on this task rather than an older task carried
// at conversation[1] by resumed session history.
func (c *SubAgentCompactor) SetTaskPrompt(prompt string) {
	if c == nil {
		return
	}
	c.taskPrompt = strings.TrimSpace(prompt)
}

func (c *SubAgentCompactor) currentTaskIndex(conversation []interface{}) int {
	if len(conversation) < 2 {
		return -1
	}
	if c == nil || c.taskPrompt == "" {
		return 1
	}
	for i := len(conversation) - 1; i >= 1; i-- {
		if subAgentMsgRole(conversation[i]) != "user" {
			continue
		}
		text := subAgentMsgText(conversation[i])
		if strings.TrimSpace(text) == c.taskPrompt || stripSubAgentTaskDecorations(text) == c.taskPrompt {
			return i
		}
	}
	return 1
}

func subAgentMsgText(msg interface{}) string {
	var raw interface{}
	switch m := msg.(type) {
	case map[string]interface{}:
		raw = m["content"]
	case map[string]string:
		return m["content"]
	default:
		return ""
	}
	switch v := raw.(type) {
	case string:
		return v
	case []interface{}:
		var parts []string
		for _, item := range v {
			if block, ok := item.(map[string]interface{}); ok {
				if t, ok := block["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	case []map[string]interface{}:
		var parts []string
		for _, block := range v {
			if t, ok := block["text"].(string); ok && t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func stripSubAgentTaskDecorations(s string) string {
	if idx := strings.Index(s, toolresult.HandleFooterMarker); idx >= 0 {
		s = s[:idx]
	}
	const sep = "\n\n---\n\n"
	if idx := strings.Index(s, sep+subAgentCompactionMarker); idx >= 0 {
		s = s[:idx]
	} else if idx := strings.Index(s, subAgentCompactionMarker); idx >= 0 {
		s = strings.TrimRight(s[:idx], "\n- ")
	}
	s = agent.HandoffOutside(s)
	return strings.TrimSpace(s)
}

// NewSubAgentCompactor creates a compactor for a coding task.
func NewSubAgentCompactor(contextWindow int, filesModifiedFn func() []string, filesCreatedFn func() []string, filesReadFn func() []string, commandsRunFn func() []CodingSubAgentCommandResult) *SubAgentCompactor {
	return &SubAgentCompactor{
		contextWindow:   contextWindow,
		filesModifiedFn: filesModifiedFn,
		filesCreatedFn:  filesCreatedFn,
		filesReadFn:     filesReadFn,
		commandsRunFn:   commandsRunFn,
	}
}

// ShouldCompact checks if the conversation needs compaction based on token count.
// The provider's last prompt size counts as occupancy, so a prompt the byte
// estimate under-counted still compacts. A no-shrink seal holds until the
// conversation grows past the sealed estimate, but a prompt that already fills
// the known window bypasses it. If that pass still does not shrink, the
// compactor stalls and the loop stops.
func (c *SubAgentCompactor) ShouldCompact(conversation []interface{}) bool {
	if c == nil || c.stalled {
		return false
	}
	if agent.HandoffMemoCoding() && agent.ConversationHasPendingAsk(conversation) {
		return false
	}
	window := c.triggerWindow()
	if window <= 0 {
		return false
	}

	est := estimateConversationTokensForSubAgent(conversation)
	if c.sealedEstimate > 0 && est <= c.sealedEstimate && !c.promptPressured() {
		return false
	}
	threshold := c.effectiveTriggerThreshold(conversation)
	_, known := c.contextLimit()
	overPrompt := known && c.lastPromptTokens > threshold
	return c.forceCompact || overPrompt || est > threshold
}

// contextLimit is the effective window of the model about to be called.
// known is false when that length was never configured. Callers must not
// treat the fallback trigger as a full window.
func (c *SubAgentCompactor) contextLimit() (window int, known bool) {
	if c == nil {
		return 0, false
	}
	if c.windowFn != nil {
		if n := c.windowFn(); n > 0 {
			return n, true
		}
		return 0, false
	}
	if c.contextWindow > 0 {
		return c.contextWindow, true
	}
	return 0, false
}

// triggerWindow is the denominator for the byte-estimate trigger. An unknown
// live window still compacts against the fallback so a long task is not left
// unbounded, but promptPressured stays false in that case.
func (c *SubAgentCompactor) triggerWindow() int {
	if window, known := c.contextLimit(); known {
		return window
	}
	if c != nil && c.windowFn != nil {
		return subAgentCompactionFallbackWindow
	}
	return 0
}

// promptPressured reports that the latest provider prompt fills the known
// window, so a no-shrink seal must not skip compaction.
func (c *SubAgentCompactor) promptPressured() bool {
	window, known := c.contextLimit()
	return c != nil && known && (c.forceCompact || c.lastPromptTokens >= window)
}

func (c *SubAgentCompactor) isReadOnlyTask() bool {
	return c != nil && c.expectsMutationFn != nil && !c.expectsMutationFn()
}

func (c *SubAgentCompactor) triggerLimits() (ratio float64, maxCap int) {
	ratio = subAgentCompactionTriggerRatio
	maxCap = subAgentCompactionMaxTriggerTokens
	readOnly := c.isReadOnlyTask()
	if agent.HandoffMemoCoding() {
		ratio = subAgentHandoffTriggerRatio
		maxCap = subAgentHandoffMaxTriggerTokens
		if readOnly {
			maxCap = subAgentReadOnlyHandoffMaxTriggerTokens
		}
	} else if readOnly {
		maxCap = subAgentReadOnlyMaxTriggerTokens
	}
	return ratio, maxCap
}

func (c *SubAgentCompactor) triggerThreshold() int {
	window := c.triggerWindow()
	if window <= 0 {
		return 0
	}
	ratio, maxCap := c.triggerLimits()
	threshold := int(float64(window) * ratio)
	if threshold > maxCap {
		threshold = maxCap
	}
	return threshold
}

// keepTokenCap bounds the fitted recent window in Compact. Small/medium
// windows use 30% (or 15% under handoff mode); huge windows cap the recent
// tail at 24K (or 16K) so compaction genuinely shrinks below the 64K/48K
// trigger instead of keeping 192K+ inline.
func (c *SubAgentCompactor) keepTokenCap() int {
	window := c.triggerWindow()
	keepTokens := window * 3 / 10
	maxKeep := subAgentCompactionMaxKeepTokens
	readOnly := c.isReadOnlyTask()
	if agent.HandoffMemoCoding() {
		keepTokens = window * 25 / 100
		maxKeep = subAgentHandoffMaxKeepTokens
		if readOnly {
			maxKeep = subAgentReadOnlyHandoffMaxKeepTokens
		}
	} else if readOnly {
		maxKeep = subAgentReadOnlyMaxKeepTokens
	}
	if keepTokens > maxKeep {
		keepTokens = maxKeep
	}
	if keepTokens < 1000 {
		keepTokens = 1000
	}
	return keepTokens
}

// effectiveTriggerThreshold adjusts the large-window soft trigger when the
// always-preserved prefix (system prompt + user task specification) itself is
// large, maintaining hysteresis above (fixedBase + keepCap) while never
// exceeding the provider's normal percentage trigger.
func (c *SubAgentCompactor) effectiveTriggerThreshold(conversation []interface{}) int {
	threshold := c.triggerThreshold()
	if threshold <= 0 || len(conversation) < 2 {
		return threshold
	}
	window := c.triggerWindow()
	ratio, maxCap := c.triggerLimits()
	rawThreshold := int(float64(window) * ratio)
	if rawThreshold <= maxCap {
		return threshold
	}
	taskIdx := c.currentTaskIndex(conversation)
	if taskIdx < 1 || taskIdx >= len(conversation) {
		taskIdx = 1
	}
	fixedBase := estimateConversationTokensForSubAgent([]interface{}{conversation[0], conversation[taskIdx]})
	minWithBase := fixedBase + c.keepTokenCap() + subAgentCompactionHysteresisTokens
	if minWithBase > threshold {
		threshold = minWithBase
	}
	if threshold > rawThreshold {
		threshold = rawThreshold
	}
	return threshold
}

// notePromptTokens records a provider prompt size. A tiny report after a
// prompt that already filled the window is not a successful shrink: the
// over-window size stays, and the next transform still compacts. Compaction
// may clear lastPromptTokens once the byte estimate drops under the trigger;
// the latch still rejects that tiny report until a plausible under-window
// prompt is accepted. A later accepted prompt under the window clears the
// force, so a reference fan-out cannot stick a full-window flag onto the
// aggregator's smaller prompt. The bool reports whether the meter should
// treat n as the live fill.
func (c *SubAgentCompactor) notePromptTokens(n int) bool {
	if c == nil || n <= 0 {
		return false
	}
	window, known := c.contextLimit()
	if c.degeneratePrompt(window, known, n) {
		c.forceCompact = true
		return false
	}
	c.lastPromptTokens = n
	c.forceCompact = known && n >= window
	if c.forceCompact {
		c.fullPromptLatched = true
	} else if known {
		c.fullPromptLatched = false
	}
	return true
}

// degeneratePrompt is the incident's 122-token reading. It is not a real
// coding prompt after one that filled the window, including when the shrink
// itself already cleared the stored prompt size.
func (c *SubAgentCompactor) degeneratePrompt(window int, known bool, n int) bool {
	if c == nil || !known || n <= 0 || n >= subAgentDegeneratePromptTokens {
		return false
	}
	if window < subAgentDegeneratePromptWindow {
		return false
	}
	return c.fullPromptLatched || c.lastPromptTokens >= window
}

// promptFillsWindow reports that this prompt leaves no output room inside the
// known effective window, or that n is the degenerate tiny report that follows
// one. An unknown window does not fill: the fallback ceiling is not the model.
func (c *SubAgentCompactor) promptFillsWindow(promptTokens int) bool {
	window, known := c.contextLimit()
	if !known || promptTokens <= 0 {
		return false
	}
	if promptTokens >= window {
		return true
	}
	return c.degeneratePrompt(window, known, promptTokens)
}

// absorbOverflow arms one compaction before the next send. It returns false
// when a previous pass already stalled, so the loop stops instead of appending
// a continuation onto a full prompt.
func (c *SubAgentCompactor) absorbOverflow(promptTokens int) bool {
	if c == nil || !c.promptFillsWindow(promptTokens) || c.stalled {
		return false
	}
	window, known := c.contextLimit()
	if known && promptTokens >= window {
		c.lastPromptTokens = promptTokens
		c.fullPromptLatched = true
	}
	c.forceCompact = true
	return true
}

// codingPromptFill is the context-window meter value. A pathological tiny
// prompt after one that already filled the window does not replace it.
func codingPromptFill(prev, next, window int) int {
	if next <= 0 {
		return prev
	}
	if window >= subAgentDegeneratePromptWindow && prev >= window && next < subAgentDegeneratePromptTokens {
		return prev
	}
	return next
}

// MicroCompact performs Stage 1 batch folding of older large tool outputs
// (read_file, bash, grep, etc.) at ~55%-60% of the window before Stage 2 full
// compaction. It preserves all assistant reasoning/tool_calls, clears stale
// prompt pressure when it shrinks under Stage 2's trigger, and intentionally
// never increments compactionCount or triggers stalled.
func (c *SubAgentCompactor) MicroCompact(conversation []interface{}) ([]interface{}, bool) {
	if c == nil || c.stalled || len(conversation) < 6 {
		return conversation, false
	}
	window := c.triggerWindow()
	if window <= 0 {
		return conversation, false
	}
	microCap := 60_000
	if c.isReadOnlyTask() {
		microCap = 68_000
	}
	microTrigger := int(float64(window) * 0.58)
	if microTrigger > microCap {
		microTrigger = microCap
	}
	if stage2 := c.effectiveTriggerThreshold(conversation); stage2 > 0 && microTrigger >= stage2 {
		microTrigger = stage2 * 4 / 5
	}
	beforeTokens := estimateConversationTokensForSubAgent(conversation)
	_, known := c.contextLimit()
	overPrompt := known && c.lastPromptTokens >= microTrigger
	if !c.forceCompact && !overPrompt && beforeTokens < microTrigger {
		return conversation, false
	}
	if !c.forceCompact && c.microHighWater > 0 && beforeTokens < c.microHighWater && (!overPrompt || c.lastPromptTokens < c.microHighWater) {
		return conversation, false
	}
	cooldownDelta := subAgentMicroCooldownDelta
	if window/5 > 0 && window/5 < cooldownDelta {
		cooldownDelta = window / 5
	}
	observedTokens := beforeTokens
	if overPrompt && c.lastPromptTokens > observedTokens {
		observedTokens = c.lastPromptTokens
	}
	pruned, didPrune := agent.FoldOldToolOutputs(conversation, agent.FoldToolOutputsOptions{
		KeepRecentGroups: 6,
		MinPayloadBytes:  1024,
	})
	if !didPrune {
		c.microHighWater = observedTokens + cooldownDelta
		return conversation, false
	}
	afterTokens := estimateConversationTokensForSubAgent(pruned)
	if afterTokens >= beforeTokens {
		c.microHighWater = observedTokens + cooldownDelta
		return conversation, false
	}
	savedTokens := beforeTokens - afterTokens
	savedPct := 0
	if beforeTokens > 0 {
		savedPct = savedTokens * 100 / beforeTokens
	}
	if !c.forceCompact && savedPct < subAgentMicroMinSavedPct && savedTokens < subAgentMicroMinSavedTokens {
		// Avoid mutating the conversation prefix for trivial savings (0-3%),
		// which would invalidate the LLM's KV prefix cache on every turn.
		c.microHighWater = observedTokens + cooldownDelta
		return conversation, false
	}
	c.sealedEstimate = 0
	c.forceCompact = false
	afterObserved := afterTokens
	if afterTokens <= c.effectiveTriggerThreshold(pruned) {
		c.lastPromptTokens = 0
	} else if c.lastPromptTokens > 0 {
		if estPromptAfter := c.lastPromptTokens - savedTokens; estPromptAfter > afterObserved {
			afterObserved = estPromptAfter
		}
	}
	c.microHighWater = afterObserved + cooldownDelta
	log.Printf("[coding-subagent-compaction] stage=micro before=%d after=%d saved_pct=%d%%",
		beforeTokens, afterTokens, savedPct)
	return pruned, true
}

// Compact performs in-place compaction of the conversation.
// Preserves: system message + recent window + file/command anchors.
// Middle section is replaced with a static summary.
func (c *SubAgentCompactor) Compact(conversation []interface{}) []interface{} {
	if c == nil || len(conversation) < 4 {
		if c != nil {
			return c.finishCompact(conversation, conversation, 0)
		}
		return conversation // too short to compact
	}
	if agent.HandoffMemoCoding() && agent.ConversationHasPendingAsk(conversation) {
		return conversation
	}

	// Structure: [system, ...prior_history..., user(current_task), ...task_middle..., recent_window]
	// Keep: system (idx 0) + current user task (taskIdx) + recent window of the current task.
	// Anchoring on taskIdx prevents resumed session history at conversation[1]
	// from replacing the active task prompt when mid-task compaction runs.
	taskIdx := c.currentTaskIndex(conversation)
	if taskIdx < 1 || taskIdx >= len(conversation) {
		return c.finishCompact(conversation, conversation, 0)
	}
	minRecent := taskIdx + 1
	systemMsg := conversation[0]
	taskMsg := conversation[taskIdx]

	// Calculate recent window by counting assistant turns from the end.
	// Each "turn" is: assistant message + N tool result messages.
	// Flag off keeps the last 5 turns, then shrinks to 30% of the window.
	// Flag coding/all keeps the last 2, then shrinks to 15% (floor 1000).
	turns := subAgentCompactionRecencyWindow
	if agent.HandoffMemoCoding() {
		turns = subAgentHandoffRecencyWindow
	}
	keepTokens := c.keepTokenCap()
	recentStart := findSubAgentRecencyWindowStartFrom(conversation, turns, minRecent)
	if recentStart < minRecent {
		recentStart = minRecent
	}
	// Fit may already have dropped or truncated tool results. The shrink
	// decision has to see that original, not the fitted slice compared with
	// itself: a full window would otherwise stall and throw the shorter
	// prompt away.
	beforeFit := conversation
	conversation, recentStart = fitSubAgentRecentWindow(conversation, recentStart, keepTokens)
	if taskIdx == 1 && recentStart <= minRecent {
		return c.finishCompact(beforeFit, conversation, 0)
	}
	recentWindow := conversation[recentStart:]

	// Assemble compacted conversation.
	// Merge the summary into the current task message (user role) to avoid message
	// alternation issues. The original task text + compaction summary together
	// form the "what you need to know" context for subsequent turns.
	// This guarantees: system → user(task+summary) → assistant → tool → ...
	// which is valid for all LLM APIs (OpenAI, Anthropic, DeepSeek).
	taskContent := subAgentMsgText(taskMsg)
	// Only current-task turns after taskIdx belong to the summary/memo anchors;
	// prior history before taskIdx is dropped cleanly (and preserved in the
	// lossless spill handle) so older tasks cannot pollute the active memo.
	middleSection := conversation[minRecent:recentStart]
	var mergedContent string
	if agent.HandoffMemoCoding() {
		memo := c.memoFromAnchors(taskContent, middleSection)
		if !memo.Usable() {
			agent.NoteHandoffKeptExtraGroup()
			moved := subAgentKeepOneExtraGroupFrom(conversation, recentStart, minRecent)
			if moved < recentStart {
				recentStart = moved
				recentWindow = conversation[recentStart:]
				if taskIdx == 1 && recentStart <= minRecent {
					log.Printf("[coding-subagent-compaction] memo %s kept_extra", memo.LengthNote())
					return c.finishCompact(beforeFit, conversation, 0)
				}
				middleSection = conversation[minRecent:recentStart]
				memo = c.memoFromAnchors(taskContent, middleSection)
			}
		}
		if memo.Usable() {
			agent.NoteHandoffFallback()
			mergedContent = agent.ReplaceHandoffBlock(taskContent, memo.Render())
			log.Printf("[coding-subagent-compaction] memo %s", memo.LengthNote())
		} else {
			agent.NoteHandoffFallback()
			mergedContent = taskContent
			log.Printf("[coding-subagent-compaction] memo %s fallback", memo.LengthNote())
		}
	} else {
		summary := c.buildCompactionSummary(middleSection, taskContent)
		mergedContent = replaceSubAgentCompactionBlock(taskContent, summary)
	}
	mergedTask := map[string]interface{}{
		"role":    "user",
		"content": mergedContent,
	}

	compacted := make([]interface{}, 0, 2+len(recentWindow))
	compacted = append(compacted, systemMsg)
	compacted = append(compacted, mergedTask)
	compacted = append(compacted, recentWindow...)
	return c.finishLosslessCompact(beforeFit, compacted)
}

func (c *SubAgentCompactor) finishLosslessCompact(before, after []interface{}) []interface{} {
	projected, dropped, ok := c.preserveSubAgentCompaction(before, after)
	if !ok {
		return c.finishCompact(before, before, 0)
	}
	return c.finishCompact(before, projected, dropped)
}

func (c *SubAgentCompactor) preserveSubAgentCompaction(before, after []interface{}) ([]interface{}, int, bool) {
	dropped := removedSubAgentMessages(before, after)
	if c == nil || !c.lossless || len(dropped) == 0 {
		return after, len(dropped), true
	}
	if len(after) < 2 {
		return before, 0, false
	}
	task, ok := after[1].(map[string]interface{})
	if !ok {
		return before, 0, false
	}
	preview, _ := task["content"].(string)
	if index := strings.Index(preview, toolresult.HandleFooterMarker); index >= 0 {
		preview = strings.TrimRight(preview[:index], "\n")
		task["content"] = preview
	}
	raw, err := json.Marshal(dropped)
	if err != nil {
		log.Printf("[coding-subagent-compaction] keep original: marshal failed: %v", err)
		return before, 0, false
	}
	projection, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:   "context_checkpoint",
		SessionKey: c.sessionKey,
		Content:    string(raw),
		Preview:    preview,
		Limit:      len(preview) + 1024,
		ForceSpill: true,
		Encrypt:    true,
	})
	if err != nil || projection.Handle == nil || !projection.Spilled {
		log.Printf("[coding-subagent-compaction] keep original: spill failed: %v", err)
		return before, 0, false
	}
	task["content"] = projection.Preview
	if c.onSpill != nil {
		c.onSpill(projection.Preview)
	}
	return after, len(dropped), true
}

func removedSubAgentMessages(original, kept []interface{}) []interface{} {
	remaining := make(map[string]int, len(kept))
	for _, message := range kept {
		data, err := json.Marshal(message)
		if err == nil {
			remaining[string(data)]++
		}
	}
	var dropped []interface{}
	for _, message := range original {
		data, err := json.Marshal(message)
		if err != nil {
			dropped = append(dropped, message)
			continue
		}
		key := string(data)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		dropped = append(dropped, message)
	}
	return dropped
}

// finishCompact applies a shorter rewrite, and seals a rewrite that did not
// shrink so the next turn does not compact the same bytes again. An
// already-full provider prompt that still does not shrink stalls the loop.
func (c *SubAgentCompactor) finishCompact(before, after []interface{}, middle int) []interface{} {
	if c == nil {
		return after
	}
	if after == nil {
		after = before
	}
	beforeTokens := estimateConversationTokensForSubAgent(before)
	afterTokens := estimateConversationTokensForSubAgent(after)
	if afterTokens >= beforeTokens {
		seal := afterTokens
		if seal <= 0 {
			seal = 1
		}
		c.sealedEstimate = seal
		// Read pressure before clearing force. A full prompt stalls; an
		// estimate-only no-shrink only seals, so the task can still send.
		pressured := c.promptPressured()
		c.forceCompact = false
		if pressured {
			c.stalled = true
		}
		window, _ := c.contextLimit()
		log.Printf("[coding-subagent-compaction] sealed: %d -> %d tokens (window=%d prompt=%d)",
			beforeTokens, afterTokens, window, c.lastPromptTokens)
		return after
	}
	c.sealedEstimate = 0
	c.microHighWater = 0
	c.stalled = false
	c.forceCompact = false
	// Drop the stale size so a missing usage report does not compact again
	// and stall. The full-window latch stays: the next 122 is still degenerate.
	if afterTokens <= c.effectiveTriggerThreshold(after) {
		c.lastPromptTokens = 0
	}
	c.compactionCount++
	savedPct := 0
	if beforeTokens > 0 {
		savedPct = (beforeTokens - afterTokens) * 100 / beforeTokens
	}
	summaryMode := c.lastSummaryMode
	if summaryMode == "" {
		summaryMode = "static_fallback"
	}
	log.Printf("[coding-subagent-compaction] stage=full compaction=#%d summary_mode=%s before=%d after=%d saved_pct=%d%% entries=%d->%d middle=%d",
		c.compactionCount, summaryMode, beforeTokens, afterTokens, savedPct, len(before), len(after), middle)
	return after
}

// replaceSubAgentCompactionBlock keeps a single flag-off summary. Appending a
// new block on every compact grows the task message once compaction runs for
// the whole task.
func replaceSubAgentCompactionBlock(taskContent, summary string) string {
	const sep = "\n\n---\n\n"
	marker := sep + subAgentCompactionMarker
	if idx := strings.Index(taskContent, marker); idx >= 0 {
		taskContent = taskContent[:idx]
	} else if idx := strings.Index(taskContent, subAgentCompactionMarker); idx >= 0 {
		taskContent = strings.TrimRight(taskContent[:idx], "\n- ")
	}
	taskContent = strings.TrimRight(taskContent, "\n")
	if strings.TrimSpace(taskContent) == "" {
		return summary
	}
	return taskContent + sep + summary
}

func (c *SubAgentCompactor) memoFromAnchors(taskContent string, middle []interface{}) agent.HandoffMemo {
	prior, ok := agent.ParseHandoffMemo(taskContent)
	if !ok {
		if progress := agent.RecoveryHandoffProgress(taskContent); progress != "" {
			prior.Progress = progress
		}
	}
	var users []string
	if text := strings.TrimSpace(agent.HandoffOutside(taskContent)); text != "" {
		users = append(users, text)
	}
	for _, msg := range middle {
		if subAgentMsgRole(msg) != "user" {
			continue
		}
		m, ok := msg.(map[string]interface{})
		if !ok {
			continue
		}
		content, _ := m["content"].(string)
		if strings.TrimSpace(content) != "" {
			users = append(users, content)
		}
	}
	var commands []agent.HandoffCommand
	if c != nil && c.commandsRunFn != nil {
		for _, cmd := range c.commandsRunFn() {
			commands = append(commands, agent.HandoffCommand{
				Tool:      "bash",
				Path:      cmd.WorkingDir,
				Command:   cmd.Command,
				Succeeded: cmd.Succeeded,
				Outcome:   cmd.Summary,
			})
		}
	}
	// For read-only tasks under handoff mode, feed failed read/search probes
	// into DeadEnds and assistant findings into Progress so the memo preserves
	// exploration evidence across compactions just like buildCompactionSummary.
	if c.isReadOnlyTask() {
		for _, ft := range collectCompactionFailedToolCalls("", middle, 6, 140) {
			commands = append(commands, agent.HandoffCommand{
				Tool:      "explore",
				Command:   ft,
				Succeeded: false,
				Outcome:   "failed probe (do not repeat)",
			})
		}
	}
	memo := agent.FillHandoffMemo(agent.HandoffFill{
		UserTexts: users,
		Read:      callStringList(c.filesReadFn),
		Modified:  callStringList(c.filesModifiedFn),
		Created:   callStringList(c.filesCreatedFn),
		Commands:  commands,
		Prior:     prior,
	})
	agent.PreservePriorProgress(&memo, prior)
	if c.isReadOnlyTask() {
		notes := collectReadOnlyCompactionNotes("", middle, 6, 160)
		if len(notes) > 0 {
			var lines []string
			if trimmed := strings.TrimSpace(memo.Progress); trimmed != "" {
				lines = append(lines, strings.Split(trimmed, "\n")...)
			}
			lines = append(lines, notes...)
			memo.Progress = strings.Join(tailUniqueStrings(lines, 8), "\n")
		}
	}
	return memo
}

func (c *SubAgentCompactor) collapsePerRound(conversation []interface{}) []interface{} {
	if c == nil || !agent.HandoffMemoPerRound() || len(conversation) < 4 {
		return nil
	}
	if codingPerRoundBlocked(conversation) {
		return conversation
	}
	taskIdx := c.currentTaskIndex(conversation)
	if taskIdx < 1 || taskIdx >= len(conversation) {
		return nil
	}
	hasTool := false
	for _, msg := range conversation[taskIdx+1:] {
		if subAgentMsgRole(msg) == "tool" {
			hasTool = true
			break
		}
	}
	if !hasTool {
		return nil
	}
	taskContent := subAgentMsgText(conversation[taskIdx])
	memo := c.memoFromAnchors(taskContent, conversation[taskIdx+1:])
	if !memo.Usable() {
		agent.NoteHandoffKeptExtraGroup()
		return conversation
	}
	agent.NoteHandoffFallback()
	log.Printf("[coding-subagent-compaction] per-round memo %s", memo.LengthNote())
	collapsed := []interface{}{
		conversation[0],
		map[string]interface{}{
			"role":    "user",
			"content": agent.ReplaceHandoffBlock(taskContent, memo.Render()),
		},
	}
	if c.lossless {
		projected, _, ok := c.preserveSubAgentCompaction(conversation, collapsed)
		if !ok {
			return conversation
		}
		return projected
	}
	return collapsed
}

// sameConversationHead reports that b is a, returned unchanged.
// collapsePerRound does that when it refuses to fold the wave.
func sameConversationHead(a, b []interface{}) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return &a[0] == &b[0]
}

func codingPerRoundBlocked(conversation []interface{}) bool {
	if agent.ConversationHasPendingAsk(conversation) {
		return true
	}
	for _, msg := range conversation {
		if subAgentMsgRole(msg) != "user" {
			continue
		}
		m, ok := msg.(map[string]interface{})
		if !ok {
			continue
		}
		content, _ := m["content"].(string)
		if strings.HasPrefix(strings.TrimSpace(content), agent.SessionRoundPrefix) {
			return true
		}
	}
	return false
}

func subAgentKeepOneExtraGroup(conversation []interface{}, recentStart int) int {
	return subAgentKeepOneExtraGroupFrom(conversation, recentStart, 2)
}

func subAgentKeepOneExtraGroupFrom(conversation []interface{}, recentStart, minStart int) int {
	if minStart < 2 {
		minStart = 2
	}
	for i := recentStart - 1; i >= minStart; i-- {
		if subAgentMsgRole(conversation[i]) == "assistant" {
			return i
		}
	}
	return recentStart
}

// findSubAgentRecencyWindowStart finds the start index for keeping the last N
// complete assistant turns. A "turn" = one assistant message + all following
// tool result messages until the next assistant/user message.
func findSubAgentRecencyWindowStart(conversation []interface{}, turnsToKeep int) int {
	return findSubAgentRecencyWindowStartFrom(conversation, turnsToKeep, 2)
}

func findSubAgentRecencyWindowStartFrom(conversation []interface{}, turnsToKeep, minStart int) int {
	if minStart < 2 {
		minStart = 2
	}
	turnsFound := 0
	for i := len(conversation) - 1; i >= minStart; i-- {
		msg, ok := conversation[i].(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "assistant" {
			turnsFound++
			if turnsFound >= turnsToKeep {
				return i
			}
		}
	}
	// Couldn't find enough turns — keep everything from minStart
	if minStart > len(conversation) {
		return len(conversation)
	}
	return minStart
}

// buildCompactionSummary creates a static summary of the compacted middle section.
// This includes file modification anchors and command history.
func (c *SubAgentCompactor) buildCompactionSummary(middleSection []interface{}, taskContent string) string {
	var b strings.Builder

	expectsMutation := c.expectsMutationFn == nil || c.expectsMutationFn()
	b.WriteString(subAgentCompactionMarker + " 之前的工具调用因 context 长度限制被压缩。以下是工作摘要。\n\n")
	if expectsMutation {
		b.WriteString("另一个编码执行器已经开始处理此任务。文件系统反映了已完成的工作。请基于已完成的工作继续，避免重复已做过的事情。\n\n")
	} else {
		b.WriteString("这是一个只读探查/复核任务，没有文件系统修改。此前收集的关键证据与进度摘要如下，请不要重复从头读取已检查过的文件。\n\n")
	}

	c.lastSummaryMode = "static_fallback"
	if c.summarizeFn != nil && len(middleSection) > 0 {
		if prompt := buildSubAgentSemanticHandoffPrompt(middleSection); prompt != "" {
			if sem := strings.TrimSpace(c.summarizeFn(prompt)); sem != "" && !compactionSummaryUnusable(sem, "") {
				b.WriteString("## 语义交接摘要\n")
				b.WriteString(sem)
				b.WriteString("\n\n")
				c.lastSummaryMode = "llm"
			}
		}
	}

	// File anchors. Read paths accumulate with any list already written
	// into the task message by an earlier compaction.
	readFiles := mergeSubAgentPaths(callStringList(c.filesReadFn), filePathsFromSection(taskContent, "已读取文件"))
	if len(readFiles) > 0 {
		b.WriteString("## 已读取文件\n")
		for _, f := range readFiles {
			b.WriteString(fmt.Sprintf("- %s\n", f))
		}
		b.WriteString("\n")
	}
	var modified []string
	if c.filesModifiedFn != nil || taskContent != "" {
		modified = mergeSubAgentPaths(callStringList(c.filesModifiedFn), filePathsFromSection(taskContent, "已修改文件"))
		if len(modified) > 0 {
			b.WriteString("## 已修改文件\n")
			for _, f := range modified {
				b.WriteString(fmt.Sprintf("- %s\n", f))
			}
			b.WriteString("\n")
		}
	}
	var created []string
	if c.filesCreatedFn != nil || taskContent != "" {
		created = mergeSubAgentPaths(callStringList(c.filesCreatedFn), filePathsFromSection(taskContent, "已创建文件"))
		if len(created) > 0 {
			b.WriteString("## 已创建文件\n")
			for _, f := range created {
				b.WriteString(fmt.Sprintf("- %s\n", f))
			}
			b.WriteString("\n")
		}
	}

	// Command history summary
	if c.commandsRunFn != nil {
		commands := c.commandsRunFn()
		if len(commands) > 0 {
			b.WriteString("## 已执行命令\n")
			shown := 0
			shownFailed := make(map[string]bool)
			succeededLater := make(map[string]bool)
			for i := len(commands) - 1; i >= 0 && shown < 10; i-- {
				cmd := commands[i]
				key := strings.TrimSpace(cmd.Command)
				status := "OK"
				if cmd.Succeeded {
					if key != "" {
						succeededLater[key] = true
					}
				} else {
					status = "ERR"
					if key != "" {
						shownFailed[key] = true
					}
				}
				b.WriteString(fmt.Sprintf("- [%s] %s\n", status, truncateRunesForSubAgent(cmd.Command, 100)))
				shown++
			}
			b.WriteString("\n")
			// Preserve older failed commands (e.g., unavailable wsl/docker
			// environment probes) across compactions so the model does not
			// repeatedly re-run commands that already failed earlier, while
			// skipping any command that later succeeded.
			var olderFailed []string
			for i := len(commands) - 1 - shown; i >= 0 && len(olderFailed) < 6; i-- {
				cmd := commands[i]
				key := strings.TrimSpace(cmd.Command)
				if key == "" {
					continue
				}
				if cmd.Succeeded {
					succeededLater[key] = true
					continue
				}
				if shownFailed[key] || succeededLater[key] {
					continue
				}
				shownFailed[key] = true
				olderFailed = append(olderFailed, truncateRunesForSubAgent(key, 100))
			}
			if len(olderFailed) > 0 {
				b.WriteString("## 此前已失败命令（勿重复探测）\n")
				for _, fc := range olderFailed {
					b.WriteString(fmt.Sprintf("- [ERR] %s\n", fc))
				}
				b.WriteString("\n")
			}
		}
	}

	// Preserve prior assistant notes/findings and failed tool calls (e.g.
	// non-existent paths, invalid regexes, unmatched edit_file targets) across
	// compactions for both read-only and mutation coding tasks so the agent
	// accumulates conclusions instead of repeating failed reads or edits.
	noteLimit := 8
	failedToolLimit := 8
	if expectsMutation {
		noteLimit = 6
		failedToolLimit = 6
	}
	notes := collectReadOnlyCompactionNotes(taskContent, middleSection, noteLimit, 220)
	if len(notes) > 0 {
		b.WriteString("## 此前已记录的探查结论与笔记\n")
		for _, n := range notes {
			b.WriteString(fmt.Sprintf("- %s\n", n))
		}
		b.WriteString("\n")
	}
	failedTools := collectCompactionFailedToolCalls(taskContent, middleSection, failedToolLimit, 180)
	if len(failedTools) > 0 {
		b.WriteString("## 此前已失败的工具调用（勿重复探测）\n")
		for _, ft := range failedTools {
			b.WriteString(fmt.Sprintf("- %s\n", ft))
		}
		b.WriteString("\n")
	}

	// Middle section statistics
	toolCallCount := 0
	for _, msg := range middleSection {
		if m, ok := msg.(map[string]interface{}); ok {
			if m["role"] == "tool" {
				toolCallCount++
			}
		}
	}
	if !expectsMutation {
		if c.compactionCount >= 1 && len(readFiles) > 0 {
			b.WriteString(fmt.Sprintf("压缩了 %d 条对话条目（含 %d 次工具调用）。注意：本只读探查已发生 %d 次上下文压缩，不要继续大范围重复读取「已读取文件」中的内容；请直接基于已有结论输出结构化报告，仅对确实缺失的关键证据做定向补充。\n", len(middleSection), toolCallCount, c.compactionCount+1))
		} else if len(readFiles) > 0 {
			b.WriteString(fmt.Sprintf("压缩了 %d 条对话条目（含 %d 次工具调用）。注意：请不要因上下文被压缩就从头重复读取「已读取文件」中的内容；如需核对具体片段请直接用 read_tool_result 读取检查点，完成后尽快输出结构化结论。\n", len(middleSection), toolCallCount))
		} else {
			b.WriteString(fmt.Sprintf("压缩了 %d 条对话条目（含 %d 次工具调用）。请基于已收集的证据继续并尽快收敛输出结论。\n", len(middleSection), toolCallCount))
		}
	} else if len(modified) == 0 && len(created) == 0 && len(readFiles) > 0 {
		b.WriteString(fmt.Sprintf("压缩了 %d 条对话条目（含 %d 次工具调用）。注意：当前尚未修改任何文件，请不要因上下文被压缩就从头重复读取「已读取文件」中的内容；如需核对具体片段请直接用 read_tool_result 读取检查点或仅读待编辑目标行，若任务描述与仓库实际命名/环境有细微差异请按仓库现状做合理工程决策并立即落盘最小改动。\n", len(middleSection), toolCallCount))
	} else {
		b.WriteString(fmt.Sprintf("压缩了 %d 条对话条目（含 %d 次工具调用）。请继续当前任务。\n", len(middleSection), toolCallCount))
	}

	return b.String()
}

// collectReadOnlyCompactionNotes merges assistant notes already recorded in a
// previous compaction summary with substantive assistant text from the newly
// compacted middle section, keeping the most recent unique items bounded.
func collectReadOnlyCompactionNotes(taskContent string, middleSection []interface{}, maxItems, maxRunes int) []string {
	var all []string
	all = append(all, filePathsFromSection(taskContent, "此前已记录的探查结论与笔记")...)
	for _, msg := range middleSection {
		if subAgentMsgRole(msg) != "assistant" {
			continue
		}
		text := strings.TrimSpace(agent.StripThinkingTags(subAgentMsgText(msg)))
		if text == "" {
			continue
		}
		text = strings.Join(strings.Fields(text), " ")
		if text == "" {
			continue
		}
		all = append(all, truncateRunesForSubAgent(text, maxRunes))
	}
	return tailUniqueStrings(all, maxItems)
}

// collectCompactionFailedToolCalls extracts failed non-existent path / invalid
// argument / search errors from tool results in the compacted middle section
// so the model stops retrying identical dead paths after compaction.
func collectCompactionFailedToolCalls(taskContent string, middleSection []interface{}, maxItems, maxRunes int) []string {
	var all []string
	all = append(all, filePathsFromSection(taskContent, "此前已失败的工具调用（勿重复探测）")...)
	for _, msg := range middleSection {
		if subAgentMsgRole(msg) != "tool" {
			continue
		}
		text := strings.TrimSpace(subAgentMsgText(msg))
		firstLine := strings.Join(strings.Fields(strings.SplitN(text, "\n", 2)[0]), " ")
		if firstLine == "" || !looksLikeCompactionFailedToolResult(text, firstLine) {
			continue
		}
		all = append(all, truncateRunesForSubAgent(firstLine, maxRunes))
	}
	return tailUniqueStrings(all, maxItems)
}

// looksLikeCompactionFailedToolResult checks the leading error text (not the
// body of a large successful file read or grep output) so source files that
// quote error strings are never misrecorded as failed tool calls.
func looksLikeCompactionFailedToolResult(fullText, firstLine string) bool {
	if firstLine == "" {
		return false
	}
	lowerFirst := strings.ToLower(firstLine)
	for _, prefix := range []string{
		"file does not exist",
		"search failed:",
		"invalid regex:",
		"no navigation matches for",
		"error: tool call ",
		"edit_file failed",
		"edit failed:",
		"old_string not found",
		"target not found",
		"multiple matches",
		"write_file failed",
		"permission denied",
	} {
		if strings.HasPrefix(lowerFirst, prefix) {
			return true
		}
	}
	// Only match substring OS/edit errors on short error-only tool responses.
	if len(fullText) > 600 {
		return false
	}
	for _, marker := range []string{
		"no such file or directory",
		"cannot find the path specified",
		"cannot find the file specified",
		"路径不存在或无法访问",
		"未找到目标",
		"匹配到多处",
		"old_string not found",
		"access is denied",
		"permission denied",
		"read-only file system",
	} {
		if strings.Contains(lowerFirst, marker) {
			return true
		}
	}
	return false
}

func tailUniqueStrings(items []string, maxItems int) []string {
	if len(items) == 0 || maxItems <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	rev := make([]string, 0, maxItems)
	for i := len(items) - 1; i >= 0 && len(rev) < maxItems; i-- {
		s := strings.TrimSpace(items[i])
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		rev = append(rev, s)
	}
	// Restore chronological order.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// estimateConversationTokensForSubAgent shares the main loop's CJK-aware count
// so routing between chat and coding cannot change the effective budget.
func estimateConversationTokensForSubAgent(conversation []interface{}) int {
	return estimateConversationTokens(conversation)
}

// codingSubAgentHooks implements agent.LoopHooks with mid-task compaction and
// live guide-launch / supplementary injection support for pure coding loops.
type codingSubAgentHooks struct {
	agent.DefaultLoopHooks
	compactor *SubAgentCompactor
	handler   *IMMessageHandler
	userID    string
	iteration int
	loopCtx   *LoopContext
	// replanRevision belongs to the callback queried by RunLoop. The hook only
	// advances it after incorporating the revision observed before draining.
	// A steer accepted during drain must remain visible to the replacement loop.
	replanRevision *atomic.Int64
	// steerRevision is the combined replan+supplement watermark consumed by the
	// same drain; finalization seals against it so an accepted additive
	// supplement cannot be dropped by a final response.
	steerRevision *atomic.Int64
	// midWaveNudgeFn optionally supplies a one-shot user-lane nudge when an
	// implement task spends too many consecutive iterations exploring without
	// writing any file.
	midWaveNudgeFn func() string
}

// OnLoopInputBreakdown records the outbound request's estimated input split
// for the owner's context-capacity card.
func (c *codingSubAgentCallbacks) OnLoopInputBreakdown(b agent.LoopInputBreakdown) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return
	}
	c.subagent.handler.noteContextWindowBreakdown(codingSubAgentOwnerUserID(c.subagent.loopCtx), b)
}

// OnLLMUsageDetail receives the full provider round before OnLLMUsage so the
// capacity card carries this request's prompt-cache hit rate.
func (c *codingSubAgentCallbacks) OnLLMUsageDetail(round agent.TurnUsage) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return
	}
	c.subagent.handler.noteContextWindowCacheRate(codingSubAgentOwnerUserID(c.subagent.loopCtx), round)
}

// OnLLMUsage records the provider prompt size for the next compaction decision
// and for the context-window meter. The session total stays a sum; this path
// only publishes the latest prompt.
func (c *codingSubAgentCallbacks) OnLLMUsage(model string, inputTokens, outputTokens int) {
	if c == nil || c.compactor == nil {
		return
	}
	fill, _, fromEstimate := c.contextMeter.providerFill(inputTokens)
	if !c.compactor.notePromptTokens(fill) {
		return
	}
	if c.subagent == nil || c.subagent.handler == nil {
		return
	}
	c.subagent.handler.noteCodingContextFillEstimate(codingSubAgentOwnerUserID(c.subagent.loopCtx), fill, outputTokens, fromEstimate)
}

func (c *codingSubAgentCallbacks) ReportContextWindowUsage(usedTokens, maxTokens int, estimated bool) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return
	}
	if estimated {
		c.contextMeter.observeEstimate(usedTokens, maxTokens)
	}
	c.subagent.handler.publishContextWindowUsageEstimate(codingSubAgentOwnerUserID(c.subagent.loopCtx), usedTokens, maxTokens, estimated)
}

// PromptFillsContextWindow reports that promptTokens leaves no output room
// inside this attempt's effective window.
func (c *codingSubAgentCallbacks) PromptFillsContextWindow(promptTokens int) bool {
	if c == nil || c.compactor == nil {
		return false
	}
	return c.compactor.promptFillsWindow(promptTokens)
}

// AbsorbContextOverflow arms compaction before the next send.
func (c *codingSubAgentCallbacks) AbsorbContextOverflow(promptTokens int) bool {
	if c == nil || c.compactor == nil {
		return false
	}
	return c.compactor.absorbOverflow(promptTokens)
}

// ContextCompactStalled reports that compaction cannot shrink a full window.
func (c *codingSubAgentCallbacks) ContextCompactStalled() bool {
	return c != nil && c.compactor != nil && c.compactor.stalled
}

func (h *codingSubAgentHooks) TransformConversation(conversation []interface{}) []interface{} {
	out := conversation
	changed := false
	processedRevision := int64(0)
	processedSteerRevision := int64(0)
	if h != nil && h.loopCtx != nil {
		// Snapshot before drain, exactly like the shared agent loop. This closes
		// the race where a steer arrives while pending injections are consumed.
		processedRevision, processedSteerRevision = h.loopCtx.SteerSnapshot()
	}
	if h != nil && h.handler != nil && strings.TrimSpace(h.userID) != "" {
		// Prefer length growth over injected payload text: a drained-but-empty
		// guide wrapper should not force a no-op conversation rewrite.
		next, _, _ := h.handler.appendPendingSteerInjections(h.userID, out, h.iteration)
		if len(next) > len(out) {
			out = next
			changed = true
		}
	}
	if h != nil && h.replanRevision != nil {
		h.replanRevision.Store(processedRevision)
	}
	if h != nil && h.steerRevision != nil {
		h.steerRevision.Store(processedSteerRevision)
	}
	if h != nil {
		h.iteration++
	}
	didCollapse := false
	if h != nil && h.compactor != nil && agent.HandoffMemoPerRound() {
		if collapsed := h.compactor.collapsePerRound(out); collapsed != nil && !sameConversationHead(collapsed, out) {
			// A per-round memo used to return before the occupancy compact.
			// A blocked call returns the same slice (session-round wave or
			// pending ask). That is not a finished collapse: the occupancy
			// check below still runs. A real shrink is applied here so a
			// two-message memo is not compared with itself and stalled.
			if !h.compactor.promptPressured() {
				out = collapsed
				changed = true
				didCollapse = true
			} else if estimateConversationTokensForSubAgent(collapsed) < estimateConversationTokensForSubAgent(out) {
				out = h.compactor.finishCompact(out, collapsed, len(out)-len(collapsed))
				changed = true
				didCollapse = true
			} else {
				out = collapsed
				changed = true
			}
		}
	}
	if !didCollapse && h != nil && h.compactor != nil {
		if pruned, didPrune := h.compactor.MicroCompact(out); didPrune {
			out = pruned
			changed = true
		}
		if h.compactor.ShouldCompact(out) {
			if compacted := h.compactor.Compact(out); compacted != nil {
				out = compacted
				changed = true
			}
		}
	}
	if h != nil && h.midWaveNudgeFn != nil {
		if note := strings.TrimSpace(h.midWaveNudgeFn()); note != "" {
			out = appendSubAgentUserNote(out, note)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return out
}

// appendSubAgentUserNote attaches a host-generated user-lane note without
// creating consecutive user messages (which strict providers reject) and
// without mutating the caller's slice or message map in place.
func appendSubAgentUserNote(conversation []interface{}, note string) []interface{} {
	if len(conversation) > 0 && subAgentMsgRole(conversation[len(conversation)-1]) == "user" {
		if lastMap, ok := conversation[len(conversation)-1].(map[string]interface{}); ok {
			if existing, ok := lastMap["content"].(string); ok {
				next := make([]interface{}, len(conversation))
				copy(next, conversation)
				cloned := make(map[string]interface{}, len(lastMap))
				for k, v := range lastMap {
					cloned[k] = v
				}
				if strings.TrimSpace(existing) == "" {
					cloned["content"] = note
				} else {
					cloned["content"] = existing + "\n\n" + note
				}
				next[len(next)-1] = cloned
				return next
			}
		}
	}
	next := make([]interface{}, len(conversation), len(conversation)+1)
	copy(next, conversation)
	return append(next, map[string]interface{}{
		"role":    "user",
		"content": note,
	})
}

func codingSubAgentOwnerUserID(loopCtx *LoopContext) string {
	if loopCtx == nil {
		return ""
	}
	return strings.TrimSpace(loopCtx.UserID)
}

// buildLoopHooks creates LoopHooks for the SubAgent with compaction + steer injection.
func (s *CodingSubAgent) buildLoopHooks(cb *codingSubAgentCallbacks) *codingSubAgentHooks {
	compactor := NewSubAgentCompactor(
		0,
		func() []string { return cb.getFilesModified() },
		func() []string { return cb.getFilesCreated() },
		func() []string { return cb.getObservedFilesRead() },
		func() []CodingSubAgentCommandResult { return cb.getCommandsRun() },
	)
	compactor.lossless = true
	if cb != nil {
		compactor.expectsMutationFn = cb.expectsMutation
	}
	if s != nil && s.handler != nil {
		compactor.sessionKey = s.handler.currentRuntimeOrLegacyPolicyOwnerID()
		compactor.summarizeFn = makeBoundedCodingCompactionSummarizer(s.handler)
	}
	if cb != nil {
		compactor.onSpill = func(preview string) {
			noteSpilledCodingToolResult(&cb.spilledToolResultReader, preview)
		}
	}
	// RouteTurn can replace cfg after these hooks are built. Read the window
	// at compaction time so the stall ceiling is the model that just ran.
	if s != nil {
		compactor.windowFn = func() int {
			return s.cfg.EffectiveContextTokens()
		}
	}
	if cb != nil {
		cb.compactor = compactor
	}

	var handler *IMMessageHandler
	var loopCtx *LoopContext
	if s != nil {
		handler = s.handler
		loopCtx = s.loopCtx
	}
	return &codingSubAgentHooks{
		compactor: compactor,
		handler:   handler,
		userID:    codingSubAgentOwnerUserID(loopCtx),
		loopCtx:   loopCtx,
		replanRevision: func() *atomic.Int64 {
			if cb == nil {
				return nil
			}
			return &cb.llmReplanRevision
		}(),
		steerRevision: func() *atomic.Int64 {
			if cb == nil {
				return nil
			}
			return &cb.llmSteerRevision
		}(),
		midWaveNudgeFn: func() func() string {
			if cb == nil {
				return nil
			}
			return cb.pendingMidWaveExplorationNudge
		}(),
	}
}

// buildRemoteCodingLoopHooks wires guide-launch injection for pure remote coding.
func (r *RemoteCodingSubAgent) buildRemoteCodingLoopHooks(cb *remoteCodingCallbacks) *codingSubAgentHooks {
	var handler *IMMessageHandler
	var loopCtx *LoopContext
	if r != nil {
		handler = r.handler
		loopCtx = r.loopCtx
	}
	var compactor *SubAgentCompactor
	if cb != nil {
		compactor = NewSubAgentCompactor(
			0,
			func() []string { return append([]string(nil), cb.filesModified...) },
			func() []string { return append([]string(nil), cb.filesCreated...) },
			func() []string { return append([]string(nil), cb.filesRead...) },
			func() []CodingSubAgentCommandResult {
				return append([]CodingSubAgentCommandResult(nil), cb.commandsRun...)
			},
		)
		compactor.lossless = true
		compactor.expectsMutationFn = cb.remoteExpectsMutation
		compactor.onSpill = func(preview string) {
			noteSpilledCodingToolResult(&cb.spilledToolResultReader, preview)
		}
		if r != nil {
			compactor.windowFn = func() int { return r.cfg.EffectiveContextTokens() }
			if r.handler != nil {
				compactor.sessionKey = r.handler.currentRuntimeOrLegacyPolicyOwnerID()
			}
		}
		cb.compactor = compactor
	}
	return &codingSubAgentHooks{
		compactor: compactor,
		handler:   handler,
		userID:    codingSubAgentOwnerUserID(loopCtx),
		loopCtx:   loopCtx,
		replanRevision: func() *atomic.Int64 {
			if cb == nil {
				return nil
			}
			return &cb.llmReplanRevision
		}(),
		steerRevision: func() *atomic.Int64 {
			if cb == nil {
				return nil
			}
			return &cb.llmSteerRevision
		}(),
	}
}

func callStringList(fn func() []string) []string {
	if fn == nil {
		return nil
	}
	return fn()
}

func mergeSubAgentPaths(parts ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, part := range parts {
		for _, path := range part {
			path = strings.TrimSpace(path)
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			out = append(out, path)
		}
	}
	return out
}

func filePathsFromSection(summary, heading string) []string {
	marker := "## " + heading
	idx := strings.Index(summary, marker)
	if idx < 0 {
		return nil
	}
	rest := summary[idx+len(marker):]
	if next := strings.Index(rest, "\n## "); next >= 0 {
		rest = rest[:next]
	}
	var paths []string
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			paths = append(paths, strings.TrimSpace(strings.TrimPrefix(line, "- ")))
		}
	}
	return paths
}

// fitSubAgentRecentWindow shrinks the kept suffix to keepTokens. A single
// assistant turn that is still too large is split so its trailing tool
// results stay verbatim and the earlier tool results fall into the summary.
func fitSubAgentRecentWindow(conversation []interface{}, recentStart, keepTokens int) ([]interface{}, int) {
	if keepTokens <= 0 || recentStart >= len(conversation) {
		return conversation, recentStart
	}
	start := recentStart
	for start < len(conversation)-1 && estimateConversationTokensForSubAgent(conversation[start:]) > keepTokens {
		if subAgentMsgHasToolCalls(conversation[start]) {
			rewritten, next, ok := splitSubAgentToolGroup(conversation, start, keepTokens)
			if ok {
				return rewritten, next
			}
		}
		start++
		for start < len(conversation) && subAgentMsgRole(conversation[start]) == "tool" {
			start++
		}
	}
	return conversation, start
}

func subAgentMsgRole(msg interface{}) string {
	switch m := msg.(type) {
	case map[string]interface{}:
		role, _ := m["role"].(string)
		return role
	case map[string]string:
		return m["role"]
	default:
		return ""
	}
}

func subAgentMsgHasToolCalls(msg interface{}) bool {
	m, ok := msg.(map[string]interface{})
	if !ok || m["tool_calls"] == nil {
		return false
	}
	switch calls := m["tool_calls"].(type) {
	case []llm.ToolCall:
		return len(calls) > 0
	case []interface{}:
		return len(calls) > 0
	default:
		return true
	}
}

func splitSubAgentToolGroup(conversation []interface{}, start, keepTokens int) ([]interface{}, int, bool) {
	end := start + 1
	for end < len(conversation) && subAgentMsgRole(conversation[end]) == "tool" {
		end++
	}
	if end-start < 2 {
		return conversation, start, false
	}
	assistantTokens := estimateConversationTokensForSubAgent(conversation[start : start+1])
	tailTokens := estimateConversationTokensForSubAgent(conversation[end:])
	remaining := keepTokens - assistantTokens - tailTokens
	if remaining <= 0 {
		return conversation, start, false
	}
	firstKept := end
	used := 0
	for i := end - 1; i > start; i-- {
		tokens := estimateConversationTokensForSubAgent(conversation[i : i+1])
		if used+tokens > remaining {
			break
		}
		used += tokens
		firstKept = i
	}
	if firstKept >= end {
		last, ok := conversation[end-1].(map[string]interface{})
		if !ok {
			return conversation, start, false
		}
		content, _ := last["content"].(string)
		maxRunes := remaining * 2
		if maxRunes < 200 {
			maxRunes = 200
		}
		truncated, _ := truncateEntryContent(content, maxRunes).(string)
		if strings.TrimSpace(truncated) == "" {
			return conversation, start, false
		}
		copied := map[string]interface{}{}
		for k, v := range last {
			copied[k] = v
		}
		copied["content"] = truncated
		assistant, ok := filterSubAgentAssistantCalls(conversation[start], []interface{}{copied})
		if !ok {
			return conversation, start, false
		}
		out := make([]interface{}, 0, len(conversation))
		out = append(out, conversation[:start]...)
		out = append(out, conversation[start+1:end-1]...)
		newStart := len(out)
		out = append(out, assistant)
		out = append(out, copied)
		out = append(out, conversation[end:]...)
		return out, newStart, true
	}
	assistant, ok := filterSubAgentAssistantCalls(conversation[start], conversation[firstKept:end])
	if !ok {
		return conversation, start, false
	}
	out := make([]interface{}, 0, len(conversation)-(firstKept-start-1))
	out = append(out, conversation[:start]...)
	out = append(out, conversation[start+1:firstKept]...)
	newStart := len(out)
	out = append(out, assistant)
	out = append(out, conversation[firstKept:]...)
	return out, newStart, true
}

func filterSubAgentAssistantCalls(assistant interface{}, keptTools []interface{}) (interface{}, bool) {
	msg, ok := assistant.(map[string]interface{})
	if !ok {
		return assistant, false
	}
	keep := map[string]bool{}
	for _, toolMsg := range keptTools {
		m, ok := toolMsg.(map[string]interface{})
		if !ok {
			return assistant, false
		}
		id, _ := m["tool_call_id"].(string)
		if id == "" {
			return assistant, false
		}
		keep[id] = true
	}
	copied := map[string]interface{}{}
	for k, v := range msg {
		copied[k] = v
	}
	switch calls := msg["tool_calls"].(type) {
	case []llm.ToolCall:
		filtered := make([]llm.ToolCall, 0, len(keep))
		for _, call := range calls {
			if keep[call.ID] {
				filtered = append(filtered, call)
			}
		}
		if len(filtered) == 0 {
			return assistant, false
		}
		copied["tool_calls"] = filtered
		return copied, true
	case []interface{}:
		filtered := make([]interface{}, 0, len(keep))
		for _, item := range calls {
			tc, ok := item.(map[string]interface{})
			if !ok {
				return assistant, false
			}
			id, _ := tc["id"].(string)
			if keep[id] {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			return assistant, false
		}
		copied["tool_calls"] = filtered
		return copied, true
	default:
		return assistant, false
	}
}

const subAgentSemanticHandoffPromptPrefix = `你是编程任务上下文交接摘要器。请根据以下被压缩的历史执行片段，输出一份精炼、准确的结构化编程交接单（总字数不超过 600 字），严格使用以下 5 个标题：
1. **当前目标与验收标准**
2. **已确认根因与关键代码位置**（精确到文件与符号/行号）
3. **已修改文件与变更意图**
4. **已尝试但失败的路径（Dead Ends）**
5. **下一步精确动作**

要求：直接引用精确的文件路径、函数名和报错信息；不要粘贴原始文件内容或冗长日志。

待压缩片段：
`

func buildSubAgentSemanticHandoffPrompt(middleSection []interface{}) string {
	var b strings.Builder
	for _, msg := range middleSection {
		role := subAgentMsgRole(msg)
		text := strings.TrimSpace(agent.StripThinkingTags(subAgentMsgText(msg)))
		if text == "" {
			continue
		}
		if role == "tool" {
			text = truncateRunesForSubAgent(text, 240)
		} else {
			text = truncateRunesForSubAgent(text, 400)
		}
		b.WriteString("[")
		b.WriteString(role)
		b.WriteString("] ")
		b.WriteString(text)
		b.WriteString("\n")
		if b.Len() >= 12000 {
			break
		}
	}
	material := strings.TrimSpace(b.String())
	if material == "" {
		return ""
	}
	return subAgentSemanticHandoffPromptPrefix + truncateRunesForSubAgent(material, 6000)
}

func makeBoundedCodingCompactionSummarizer(h *IMMessageHandler) func(string) string {
	if h == nil {
		return nil
	}
	return func(prompt string) string {
		if h == nil || h.client == nil {
			return ""
		}
		return summarizeSubAgentHandoff(h.getMaclawLLMConfig(), h.client, prompt)
	}
}

func summarizeSubAgentHandoff(cfg corelib.MaclawLLMConfig, client *http.Client, prompt string) string {
	if client == nil || strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" || strings.TrimSpace(prompt) == "" {
		return ""
	}
	msgs := []interface{}{
		map[string]string{"role": "user", "content": prompt},
	}
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{Caller: "coding-subagent-compaction-summary"})
	res, err := doSimpleLLMRequest(ctx, attachLightweightHubHint(cfg, llm.TaskSummary), msgs, client, 4*time.Second)
	if err != nil || res == nil || compactionSummaryUnusable(res.Content, res.FinishReason) {
		return ""
	}
	return strings.TrimSpace(res.Content)
}
