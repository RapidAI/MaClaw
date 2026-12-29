package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

const (
	defaultCheckpointThresholdPct  = 70
	defaultCheckpointKeepGroups    = 12
	defaultCheckpointPreviewLimit  = 4096
	defaultCheckpointTailTargetPct = 80
	// defaultCheckpointTriggerTokenCap caps automatic Stage 2 checkpoint
	// triggering on large-context models (e.g. 256K-1M windows) after Stage 1
	// micro-compaction (~55% / 56K) has already folded stale tool outputs.
	defaultCheckpointTriggerTokenCap = 80_000
	// defaultCheckpointTailTokenCap caps the kept recent history tail after
	// automatic compaction on large-window models (in addition to system prompt
	// and preview; the newest group always stays intact even if it carries a
	// huge user document).
	defaultCheckpointTailTokenCap = 28_000
	// defaultCheckpointHysteresisTokens guarantees headroom between the compact
	// target (system + tail) and the next trigger so large system prompts never
	// repeatedly enter group scanning only to return protected_window.
	defaultCheckpointHysteresisTokens = 16_000
	// defaultCheckpointHysteresisPct guarantees that even on medium/small
	// windows where the large-window 48K cap does not activate, a triggered
	// checkpoint compacts far enough below the trigger line (leaving at least
	// 40% of the trigger's non-system history as headroom, capped by
	// defaultCheckpointHysteresisTokens) so the very next tool call cannot
	// immediately re-trigger compaction in a per-step thrashing loop.
	defaultCheckpointHysteresisPct = 40
	// defaultCheckpointPreInputCompactMinTokens is the minimum older pre-turn
	// history size worth compacting immediately when the current turn itself
	// carries a large user input document.
	defaultCheckpointPreInputCompactMinTokens = 12_000
)

// ContextCheckpointOptions configures lossless model-context checkpoints.
// Compression is fail-closed: without an available reader or a persisted raw
// payload, Conversation is returned unchanged.
type ContextCheckpointOptions struct {
	ContextLimit   int
	ToolsTokens    int
	SessionKey     string
	Tools          []map[string]interface{}
	ThresholdPct   int
	KeepGroups     int
	PreviewLimit   int
	Root           string
	BeforeCompress func() error
	// DryRun evaluates checkpoint eligibility and savings without flushing,
	// persisting a handle, or changing Conversation. Used by shadow rollout.
	DryRun bool
	// KeepUserEquals pins a user group whose text equals one of these strings.
	// The host passes a pending confirmation's OriginalText. Empty leaves
	// that pin unset. The match uses the text before any memo is joined.
	KeepUserEquals []string
	// Summarize fills the memo after the transcript is already over the
	// threshold. It is not called for a short transcript, a dry run, or a
	// span that already contains a memo. Nil keeps the deterministic memo.
	Summarize func(string) string
	// Journal optionally overrides the session journal used to record dropped
	// events and render a <=2KB state snapshot. Nil falls back to
	// SessionJournalFor(SessionKey).
	Journal *SessionJournal
}

type ContextCheckpointResult struct {
	Conversation []interface{}
	Applied      bool
	BeforeTokens int
	AfterTokens  int
	SystemTokens int
	DroppedCount int
	Handle       *toolresult.Handle
	Reason       string
	WouldApply   bool
}

// ContextCheckpointMode controls the internal rollout. There is intentionally
// no user-facing setting: the environment switch is for operators/tests and
// defaults to the conservative active path.
type ContextCheckpointMode string

const (
	ContextCheckpointOff    ContextCheckpointMode = "off"
	ContextCheckpointShadow ContextCheckpointMode = "shadow"
	ContextCheckpointOn     ContextCheckpointMode = "on"
)

type contextCheckpointCounters struct {
	attempted       atomic.Int64
	applied         atomic.Int64
	fallbacks       atomic.Int64
	saved           atomic.Int64
	shadowEvaluated atomic.Int64
	shadowEligible  atomic.Int64
	shadowSaved     atomic.Int64
}

var globalContextCheckpoint contextCheckpointCounters

type ContextCheckpointStats struct {
	Attempted         int64 `json:"attempted"`
	Applied           int64 `json:"applied"`
	Fallbacks         int64 `json:"fallbacks"`
	SavedTokens       int64 `json:"saved_tokens"`
	ShadowEvaluated   int64 `json:"shadow_evaluated,omitempty"`
	ShadowEligible    int64 `json:"shadow_eligible,omitempty"`
	ShadowSavedTokens int64 `json:"shadow_saved_tokens,omitempty"`
}

func CurrentContextCheckpointStats() ContextCheckpointStats {
	return ContextCheckpointStats{
		Attempted:         globalContextCheckpoint.attempted.Load(),
		Applied:           globalContextCheckpoint.applied.Load(),
		Fallbacks:         globalContextCheckpoint.fallbacks.Load(),
		SavedTokens:       globalContextCheckpoint.saved.Load(),
		ShadowEvaluated:   globalContextCheckpoint.shadowEvaluated.Load(),
		ShadowEligible:    globalContextCheckpoint.shadowEligible.Load(),
		ShadowSavedTokens: globalContextCheckpoint.shadowSaved.Load(),
	}
}

// CheckpointConversation replaces completed old message groups with a compact
// structured checkpoint. The exact removed JSON is stored behind a
// read_tool_result handle, so summarization is never the sole information source.
func CheckpointConversation(conversation []interface{}, opts ContextCheckpointOptions) ContextCheckpointResult {
	conversation = FoldComputerUseObserves(conversation)
	result := ContextCheckpointResult{Conversation: conversation}
	if len(conversation) <= 3 || opts.ContextLimit <= 0 {
		result.Reason = "insufficient_context"
		return result
	}
	if HandoffMemoAll() && ConversationHasPendingAsk(conversation) {
		result.Reason = "pending_ask"
		return result
	}
	if !hasToolDefinition(opts.Tools, "read_tool_result") {
		result.Reason = "reader_unavailable"
		return result
	}
	budget := opts.ContextLimit - opts.ToolsTokens
	if budget < 4000 {
		budget = 4000
	}
	threshold := opts.ThresholdPct
	if threshold <= 0 || threshold > 100 {
		threshold = defaultCheckpointThresholdPct
		if HandoffMemoAll() {
			threshold = HandoffChatThresholdPct()
		}
	}
	// One pass per message. The keep decision and the savings check reuse
	// these costs; measuring the tail again would re-encode every large
	// tool result that is about to be spilled.
	msgTokens := checkpointMessageTokens(conversation)
	for _, n := range msgTokens {
		result.BeforeTokens += n
	}
	systemTokens := 0
	if len(msgTokens) > 0 {
		systemTokens = msgTokens[0]
	}
	result.SystemTokens = systemTokens

	// Stage 1: batch micro-compaction of older large tool outputs (read_file,
	// bash, grep, web_fetch, knowledge_search) at ~55% / 56K before Stage 2
	// full checkpointing. Respects opts.DryRun (shadow mode stays read-only).
	stage1Pruned := false
	stage1BeforeTokens := result.BeforeTokens
	if !opts.DryRun && MicroCompactThresholdExceeded(result.BeforeTokens, systemTokens, budget, DefaultMicroCompactThresholdPct, DefaultMicroCompactTriggerTokenCap) {
		if pruned, didPrune := FoldOldToolOutputs(conversation, FoldToolOutputsOptions{
			KeepRecentGroups: defaultMicroCompactKeepGroups,
			MinPayloadBytes:  defaultMicroCompactMinPayloadBytes,
		}); didPrune {
			prunedMsgTokens := checkpointMessageTokens(pruned)
			afterPrune := 0
			for _, n := range prunedMsgTokens {
				afterPrune += n
			}
			if afterPrune < result.BeforeTokens {
				stage1Pruned = true
				conversation = pruned
				result.Conversation = pruned
				msgTokens = prunedMsgTokens
				if !checkpointTriggerExceeded(afterPrune, systemTokens, budget, threshold, opts.ThresholdPct) {
					result.AfterTokens = afterPrune
					result.Reason = "micro_compacted"
					return result
				}
				result.BeforeTokens = afterPrune
			}
		}
	}

	if !checkpointTriggerExceeded(result.BeforeTokens, systemTokens, budget, threshold, opts.ThresholdPct) {
		result.Reason = "below_threshold"
		return result
	}

	tail := conversation[1:]
	groups, inlineOK := buildCheckpointGroups(tail)
	groupCosts := checkpointGroupCosts(msgTokens, groups)

	// Flag all replaces the default window. An explicit KeepGroups still
	// uses checkpointKeepCount, including its shrink to the full budget.
	memoWindow := HandoffMemoAll() && opts.KeepGroups <= 0

	// When compacting proactively under the large-window soft cap (still safely
	// inside the real provider window), protect the latest real user input group
	// across all tool rounds of the current turn so user-supplied documents or
	// prompts are never evicted mid-turn. Only non-input history and older turns
	// trigger and get compacted; once the user starts the next turn, the previous
	// input becomes normal history and compacts automatically.
	pinnedUserIdx := -1
	pinnedUserTokens := 0
	preInputOnlyTrigger := false
	postInputTokens := 0
	if checkpointLargeWindowCapActive(systemTokens, budget, threshold, opts.ThresholdPct) &&
		result.BeforeTokens <= budget*defaultCheckpointTailTargetPct/100 {
		if idx := latestRealUserCheckpointGroup(tail, groups, inlineOK); idx >= 0 {
			pinnedUserIdx = idx
			pinnedUserTokens = groupCosts[idx]
			nonInputTokens := result.BeforeTokens - pinnedUserTokens
			preInputTokens := 0
			for i := 0; i < idx; i++ {
				preInputTokens += groupCosts[i]
			}
			if !checkpointTriggerExceeded(nonInputTokens, systemTokens, budget, threshold, opts.ThresholdPct) {
				if preInputTokens < defaultCheckpointPreInputCompactMinTokens {
					if stage1Pruned {
						result.AfterTokens = result.BeforeTokens
						result.BeforeTokens = stage1BeforeTokens
						result.Reason = "micro_compacted"
						return result
					}
					result.Reason = "below_threshold"
					return result
				}
				preInputOnlyTrigger = true
				postInputTokens = nonInputTokens - systemTokens - preInputTokens
				if postInputTokens < 0 {
					postInputTokens = 0
				}
			}
		}
	}

	keepGroups := opts.KeepGroups
	if keepGroups <= 0 {
		keepGroups = defaultCheckpointKeepGroups
	}
	previewLimit := opts.PreviewLimit
	if previewLimit <= 0 {
		previewLimit = defaultCheckpointPreviewLimit
	}
	// KeepGroups is a maximum inline window, not a promise to leave an
	// over-budget tail in the prompt. A transcript with only a handful of
	// huge tool results used to stop here (protected_window) and the caller
	// then replaced the dropped JSON with "history was omitted". Shrink the
	// window until it fits; the newest group stays even when it alone is
	// larger than the budget.
	drop := make([]bool, len(groups))
	dropped := make([]interface{}, 0)
	opaqueBlocked := false
	var handoffMemo HandoffMemo
	handoffFromLLM := false
	keptExtra := false
	previewAnchorGroup := -1
	if memoWindow {
		drop, dropped, handoffMemo, keptExtra, opaqueBlocked = planHandoffCheckpoint(tail, groups, inlineOK, groupCosts, budget, opts.KeepUserEquals, pinnedUserIdx)
		previewAnchorGroup = checkpointPreviewAnchorGroup(drop, inlineOK, len(groups), pinnedUserIdx)
	} else {
		// Leave headroom for subsequent tool rounds. Compressing back to the
		// hard ceiling forced a new checkpoint and a new provider-prefix cache
		// miss after almost every tool batch. On large-window models (256K-1M),
		// also cap the kept history tail so accumulated turns compact to a lean
		// working window instead of sitting at hundreds of thousands of tokens.
		// The full JSON remains queryable via read_tool_result.
		previewReserve := 0
		if previewLimit > 0 {
			previewReserve = (previewLimit*10 + 24) / 25
		}
		fitBudget := budget * defaultCheckpointTailTargetPct / 100
		if opts.ThresholdPct <= 0 {
			tailCap := defaultCheckpointTailTokenCap
			if preInputOnlyTrigger && postInputTokens < tailCap {
				// Entered solely to clear stale pre-turn history (>=12K) behind
				// a large new user input; cap the kept tail to the current turn
				// so [12K..20K] pre-turn history is not rejected as protected_window.
				tailCap = postInputTokens
			}
			workingTarget := systemTokens + pinnedUserTokens + tailCap + previewReserve
			if fitBudget > workingTarget {
				fitBudget = workingTarget
			}
		}
		// Enforce hysteresis below the active trigger line across all window
		// sizes. On medium windows (e.g. 64K-110K models where the 50% trigger
		// sits near system+20K+preview), omitting this leaves <1K headroom and
		// causes mid-loop checkpoint thrashing on almost every tool call.
		// When a current-turn user input is pinned, the trigger check excluded
		// pinnedUserTokens, so the effective trigger ceiling is trigger+pinned.
		triggerTokens := checkpointTriggerTokens(systemTokens, budget, threshold, opts.ThresholdPct)
		effectiveTrigger := triggerTokens + pinnedUserTokens
		triggerHistory := triggerTokens - systemTokens - previewReserve
		if triggerHistory > 0 {
			hysteresis := triggerHistory * defaultCheckpointHysteresisPct / 100
			if hysteresis > defaultCheckpointHysteresisTokens {
				hysteresis = defaultCheckpointHysteresisTokens
			}
			if hysteresisTarget := effectiveTrigger - hysteresis; fitBudget > hysteresisTarget {
				fitBudget = hysteresisTarget
			}
		}
		fixedOverhead := systemTokens
		keepCosts := groupCosts
		if pinnedUserIdx >= 0 && pinnedUserIdx < len(groupCosts) {
			fixedOverhead += pinnedUserTokens
			keepCosts = append([]int(nil), groupCosts...)
			keepCosts[pinnedUserIdx] = 0
		}
		keepGroups = checkpointKeepCount(fixedOverhead, keepCosts, keepGroups, fitBudget, previewLimit, result.BeforeTokens)
		if keepGroups < 1 {
			result.Reason = "protected_window"
			return result
		}
		// A broken tool pair must not be sent inline: providers reject it.
		// Drop that pair even when it sits inside the recent window, and keep
		// the valid messages around it. Failing the whole checkpoint used to
		// drop those messages into the omission line.
		suffixStart := len(groups) - keepGroups
		for i, group := range groups {
			msgs := tail[group.Start:group.End]
			if i >= suffixStart && i < len(inlineOK) && inlineOK[i] {
				continue
			}
			if i == pinnedUserIdx && i < len(inlineOK) && inlineOK[i] {
				continue
			}
			// An image has to stay inline: the handle is text, and a spilled
			// picture cannot be shown again. Text around that image can still
			// be stored. Refusing the whole spill used to drop both.
			if checkpointContainsOpaqueContent(msgs) {
				opaqueBlocked = true
				continue
			}
			drop[i] = true
			dropped = append(dropped, msgs...)
		}
		previewAnchorGroup = checkpointPreviewAnchorGroup(drop, inlineOK, suffixStart, pinnedUserIdx)
	}
	if len(dropped) == 0 {
		if opaqueBlocked {
			result.Reason = "opaque_content"
		} else {
			result.Reason = "nothing_to_drop"
		}
		return result
	}
	if memoWindow && !opts.DryRun && opts.Summarize != nil {
		if _, hadMemo := LastMemoInMessages(tail); !hadMemo {
			if input := droppedMessagesForSummary(dropped); input != "" {
				summary := opts.Summarize(input)
				if summaryAccepted(summary) {
					// Same fill as the other writers. Assigning the parsed
					// summary directly dropped a measurement that lived only
					// in the covered span and skipped the field caps.
					if merged, fromLLM := MemoForCoveredSpan(tail, dropped, summary, true); fromLLM {
						handoffMemo = merged
						handoffFromLLM = true
					}
				}
			}
		}
	}
	globalContextCheckpoint.attempted.Add(1)
	if !opts.DryRun && opts.BeforeCompress != nil {
		if err := opts.BeforeCompress(); err != nil {
			globalContextCheckpoint.fallbacks.Add(1)
			result.Reason = "preflight_failed"
			return result
		}
	}
	limit := previewLimit
	preview := ""
	if memoWindow {
		preview = FitHandoffPreview(handoffMemo, checkpointPreviewFitLimit(limit))
	} else {
		preview = buildContextCheckpointPreview(dropped)
		// Project replaces a caller preview that exceeds its budget with a raw
		// JSON dump. That drops the checkpoint instruction, so the model sees
		// an unlabeled blob instead of "page this handle before guessing".
		// Keep the head (instruction and goals) and the tail (older handles).
		if reserve := 512; limit > reserve && len(preview) > limit-reserve {
			preview = compactCheckpointText(preview, limit-reserve)
		}
	}
	if opts.DryRun {
		globalContextCheckpoint.shadowEvaluated.Add(1)
		previewMsg := map[string]string{"role": "user", "content": toolresult.DefaultPreview(preview, limit)}
		result.AfterTokens = checkpointKeptTokens(systemTokens, groupCosts, drop, previewMsg)
		if result.AfterTokens >= result.BeforeTokens {
			result.Reason = "no_savings"
			return result
		}
		result.WouldApply = true
		result.DroppedCount = len(dropped)
		result.Reason = "dry_run"
		globalContextCheckpoint.shadowEligible.Add(1)
		globalContextCheckpoint.shadowSaved.Add(int64(result.BeforeTokens - result.AfterTokens))
		return result
	}
	raw, err := json.Marshal(checkpointMessagesForStorage(dropped))
	if err != nil {
		globalContextCheckpoint.fallbacks.Add(1)
		result.Reason = "marshal_failed"
		return result
	}
	projection, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:   "context_checkpoint",
		SessionKey: opts.SessionKey,
		Content:    string(raw),
		Preview:    preview,
		Limit:      limit,
		Root:       opts.Root,
		ForceSpill: true,
	})
	if err != nil || projection.Handle == nil || !projection.Spilled {
		globalContextCheckpoint.fallbacks.Add(1)
		result.Reason = "spill_failed"
		return result
	}

	content := projection.Preview
	// Extract journal events once; reuse for both the preview snapshot and the
	// committed journal (avoiding lazy global allocation on no_savings).
	var droppedEvents []JournalEntry
	if !memoWindow {
		droppedEvents = ExtractJournalEvents(dropped, projection.Handle.ID)
		tempJournal := NewSessionJournal(defaultJournalMaxEntries)
		tempJournal.RecordEntries(droppedEvents, true)
		if snap := tempJournal.FormatStateSnapshot(defaultSnapshotMaxBytes); snap != "" && len(content)+len(snap)+2 <= limit {
			if idx := strings.Index(content, toolresult.HandleFooterMarker); idx >= 0 {
				content = strings.TrimRight(content[:idx], "\n") + "\n\n" + snap + "\n\n" + content[idx:]
			} else {
				content = content + "\n\n" + snap
			}
		}
	} else {
		handoffMemo.ShelfHandles = append(handoffMemo.ShelfHandles, ShelfHandle{
			Kind: "checkpoint",
			ID:   projection.Handle.ID,
			Note: "context_checkpoint",
		})
		body := FitHandoffPreview(handoffMemo, checkpointPreviewFitLimit(limit))
		footer := ""
		if idx := strings.Index(projection.Preview, toolresult.HandleFooterMarker); idx >= 0 {
			footer = projection.Preview[idx:]
		}
		content = body
		if footer != "" && !strings.Contains(body, toolresult.HandleFooterMarker) {
			content = body + footer
		}
	}
	previewMsg := map[string]string{"role": "user", "content": content}
	result.AfterTokens = checkpointKeptTokens(systemTokens, groupCosts, drop, previewMsg)
	if result.AfterTokens >= result.BeforeTokens {
		// The just-created handle was never exposed in Conversation, so it is an
		// orphan on this fail-closed path. Remove only this call's fresh file.
		_ = os.Remove(projection.Handle.Path)
		globalContextCheckpoint.fallbacks.Add(1)
		result.Reason = "no_savings"
		return result
	}
	journal := opts.Journal
	if journal == nil {
		journal = SessionJournalFor(opts.SessionKey)
	}
	if journal != nil {
		if droppedEvents == nil {
			droppedEvents = ExtractJournalEvents(dropped, projection.Handle.ID)
		}
		journal.RecordEntries(droppedEvents, true)
	}
	next := assembleCheckpointConversationAt(conversation, groups, drop, content, previewAnchorGroup)
	if memoWindow {
		if idx := indexOfExactContent(next, content); idx >= 0 {
			next = FoldHandoffUser(next, idx, opts.KeepUserEquals)
		}
		primary := -1
		for i, msg := range next {
			text, ok := plainStringContent(msg)
			if ok && strings.Contains(text, handoffOpen) && projection.Handle != nil && strings.Contains(text, projection.Handle.ID) {
				primary = i
				break
			}
		}
		if primary >= 0 {
			next = StripExtraHandoffMemos(next, primary)
		}
	}
	if memoWindow {
		NoteCoveredMemo(handoffMemo, handoffFromLLM, keptExtra)
	}
	result.Conversation = next
	result.Applied = true
	result.WouldApply = true
	result.DroppedCount = len(dropped)
	result.Handle = projection.Handle
	result.Reason = "applied"
	globalContextCheckpoint.applied.Add(1)
	globalContextCheckpoint.saved.Add(int64(result.BeforeTokens - result.AfterTokens))
	return result
}

func checkpointPreviewFitLimit(limit int) int {
	if reserve := 512; limit > reserve {
		return limit - reserve
	}
	if limit < 1 {
		return defaultCheckpointPreviewLimit
	}
	return limit
}

// checkpointEffectiveThresholdPct resolves the percentage threshold used by
// CheckpointConversation and CompressionHook.
func checkpointEffectiveThresholdPct(explicitPct int) int {
	if explicitPct > 0 && explicitPct <= 100 {
		return explicitPct
	}
	if HandoffMemoAll() {
		return HandoffChatThresholdPct()
	}
	return defaultCheckpointThresholdPct
}

func checkpointLargeWindowCapTokens(systemTokens int) int {
	capTokens := defaultCheckpointTriggerTokenCap
	if minWithSystem := systemTokens + defaultCheckpointTailTokenCap + defaultCheckpointHysteresisTokens; minWithSystem > capTokens {
		capTokens = minWithSystem
	}
	return capTokens
}

func checkpointLargeWindowCapActive(systemTokens, budget, threshold, explicitPct int) bool {
	if explicitPct > 0 {
		return false
	}
	return budget*threshold > checkpointLargeWindowCapTokens(systemTokens)*100
}

func checkpointTriggerTokens(systemTokens, budget, threshold, explicitPct int) int {
	if checkpointLargeWindowCapActive(systemTokens, budget, threshold, explicitPct) {
		return checkpointLargeWindowCapTokens(systemTokens)
	}
	return budget * threshold / 100
}

// checkpointTriggerExceeded reports whether beforeTokens has reached the
// checkpoint trigger line. Small/medium windows use budget*threshold/100;
// large windows cap the trigger at max(48K, systemTokens+36K) so accumulated
// tool history compacts proactively while maintaining hysteresis above the
// compacted working tail (systemTokens+20K).
func checkpointTriggerExceeded(beforeTokens, systemTokens, budget, threshold, explicitPct int) bool {
	if checkpointLargeWindowCapActive(systemTokens, budget, threshold, explicitPct) {
		return beforeTokens >= checkpointLargeWindowCapTokens(systemTokens)
	}
	return beforeTokens*100 >= budget*threshold
}

// latestRealUserCheckpointGroup finds the newest inline-valid user message group
// that is real user input (skipping synthetic checkpoints, compaction handoffs,
// and framework-injected user wrappers).
func latestRealUserCheckpointGroup(tail []interface{}, groups []EntryGroup, inlineOK []bool) int {
	for i := len(groups) - 1; i >= 0; i-- {
		if i < len(inlineOK) && !inlineOK[i] {
			continue
		}
		g := groups[i]
		if g.Start < 0 || g.End > len(tail) || g.Start >= g.End {
			continue
		}
		if MsgRole(tail[g.Start]) != "user" {
			continue
		}
		if text, ok := plainStringContent(tail[g.Start]); ok {
			if isSyntheticCheckpointUserMessage(strings.TrimSpace(text)) {
				continue
			}
			return i
		}
		// Non-plain-string user content (e.g. multimodal image+text blocks) is
		// real user input; return directly without JSON-marshaling base64 payloads.
		if mm, ok := tail[g.Start].(map[string]interface{}); ok && mm["content"] != nil {
			return i
		}
	}
	return -1
}

func isSyntheticCheckpointUserMessage(trimmed string) bool {
	if trimmed == "" {
		return true
	}
	return corelib.IsSyntheticUserContent(trimmed)
}

// planHandoffCheckpoint chooses the flag-all window: a memo plus the newest
// four groups inside the tail cap, plus pins. It does not widen the tail to
// the full budget.
func planHandoffCheckpoint(tail []interface{}, groups []EntryGroup, inlineOK []bool, groupCosts []int, budget int, keepEquals []string, pinnedUserIdx int) (drop []bool, dropped []interface{}, memo HandoffMemo, keptExtra, opaqueBlocked bool) {
	n := len(groups)
	roles := make([]string, n)
	texts := make([]string, n)
	plain := make([]bool, n)
	pinned := make([]bool, n)
	if pinnedUserIdx >= 0 && pinnedUserIdx < n {
		pinned[pinnedUserIdx] = true
	}
	for i, group := range groups {
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		msgs := tail[group.Start:group.End]
		roles[i] = MsgRole(msgs[0])
		if text, ok := plainStringContent(msgs[0]); ok && roles[i] == "user" {
			texts[i] = text
			plain[i] = true
		}
		if checkpointContainsOpaqueContent(msgs) {
			pinned[i] = true
			opaqueBlocked = true
		}
	}
	for i, on := range HandoffPinnedGroupFlags(roles, texts, plain, keepEquals) {
		if on {
			pinned[i] = true
		}
	}
	keep := SelectHandoffKeep(groupCosts, pinned, HandoffTailTokenCap(budget))
	drop = make([]bool, n)
	for i, group := range groups {
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		msgs := tail[group.Start:group.End]
		if checkpointContainsOpaqueContent(msgs) {
			continue
		}
		broken := i < len(inlineOK) && !inlineOK[i]
		if broken && !pinned[i] {
			drop[i] = true
			continue
		}
		if !keep[i] {
			drop[i] = true
		}
	}
	dropped = collectCheckpointDropped(tail, groups, drop)
	if len(dropped) == 0 {
		return
	}
	memo, _ = MemoForCoveredSpan(tail, dropped, "", false)
	if memo.Usable() {
		return
	}
	for i := n - 1; i >= 0; i-- {
		if !drop[i] {
			continue
		}
		group := groups[i]
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		msgs := tail[group.Start:group.End]
		if checkpointContainsOpaqueContent(msgs) {
			continue
		}
		// Keeping the newest covered group inline is a context courtesy, not a
		// right to resurface covered material. A tool result inside the group
		// carries the body this checkpoint exists to get out of the prompt, so
		// such a group stays covered (same rule as coverLeadingOrphanTools).
		if checkpointGroupHasToolBody(msgs) {
			continue
		}
		if i < len(inlineOK) && !inlineOK[i] {
			continue
		}
		drop[i] = false
		keptExtra = true
		break
	}
	if keptExtra {
		dropped = collectCheckpointDropped(tail, groups, drop)
		memo, _ = MemoForCoveredSpan(tail, dropped, "", false)
	}
	return
}

// checkpointGroupHasToolBody reports whether any message in the group is a
// tool response with a non-empty body. Such groups cannot ride the keep-one
// fallback: their content is exactly what the covered span must not return.
func checkpointGroupHasToolBody(msgs []interface{}) bool {
	for _, msg := range msgs {
		role, content := ExtractRoleContent(msg)
		if role == "tool" && strings.TrimSpace(content) != "" {
			return true
		}
	}
	return false
}

func collectCheckpointDropped(tail []interface{}, groups []EntryGroup, drop []bool) []interface{} {
	dropped := make([]interface{}, 0)
	for i, group := range groups {
		if i >= len(drop) || !drop[i] {
			continue
		}
		if group.Start < 0 || group.End > len(tail) || group.Start >= group.End {
			continue
		}
		dropped = append(dropped, tail[group.Start:group.End]...)
	}
	return dropped
}

// checkpointMessageTokens is one estimate per message, in conversation order.
// String bodies are measured by length. Encoding them to JSON just to count
// the bytes copies every large tool result before the spill encodes it again.
func checkpointMessageTokens(conversation []interface{}) []int {
	costs := make([]int, len(conversation))
	for i, message := range conversation {
		costs[i] = estimateCheckpointMessageTokens(message)
	}
	return costs
}

func estimateStringTokens(s string) int {
	return corelib.EstimateTextTokens(s)
}

// EstimateMessageTokens is the allocation-free size of one conversation
// message. String bodies and tool-call arguments are measured by length.
// Hosts use it for the fast trim check so a large tool argument is not
// encoded to JSON just to decide that the transcript already fits.
func EstimateMessageTokens(message interface{}) int {
	return estimateCheckpointMessageTokens(message)
}

func estimateCheckpointMessageTokens(message interface{}) int {
	switch m := message.(type) {
	case map[string]string:
		return estimateStringTokens(m["role"]) + estimateStringTokens(m["content"]) + 4
	case map[string]interface{}:
		if _, multimodal := m["content"].([]interface{}); multimodal {
			return EstimateConversationTokens([]interface{}{message})
		}
		n := 4
		if role, ok := m["role"].(string); ok {
			n += estimateStringTokens(role)
		}
		switch content := m["content"].(type) {
		case string:
			n += estimateStringTokens(content)
		case nil:
		default:
			return EstimateConversationTokens([]interface{}{message})
		}
		if s, ok := m["reasoning_content"].(string); ok {
			n += estimateStringTokens(s)
		}
		if s, ok := m["tool_call_id"].(string); ok {
			n += estimateStringTokens(s)
		}
		if s, ok := m["name"].(string); ok {
			n += estimateStringTokens(s)
		}
		if calls, ok := m["tool_calls"]; ok && calls != nil {
			extra, known := estimateToolCallArgTokens(calls)
			if !known {
				return EstimateConversationTokens([]interface{}{message})
			}
			n += extra
		}
		return n
	default:
		return EstimateConversationTokens([]interface{}{message})
	}
}

func estimateToolCallArgTokens(calls interface{}) (int, bool) {
	switch arr := calls.(type) {
	case []interface{}:
		n := 0
		for _, item := range arr {
			m, ok := item.(map[string]interface{})
			if !ok {
				return 0, false
			}
			add, ok := estimateCallMapTokens(m)
			if !ok {
				return 0, false
			}
			n += add
		}
		return n, true
	case []map[string]interface{}:
		n := 0
		for _, m := range arr {
			add, ok := estimateCallMapTokens(m)
			if !ok {
				return 0, false
			}
			n += add
		}
		return n, true
	case []llm.ToolCall:
		n := 0
		for _, call := range arr {
			n += 8
			n += estimateStringTokens(call.ID)
			n += estimateStringTokens(call.Type)
			n += estimateStringTokens(call.Function.Name)
			n += estimateStringTokens(call.Function.Arguments)
		}
		return n, true
	default:
		return 0, false
	}
}

func estimateCallMapTokens(m map[string]interface{}) (int, bool) {
	n := 8
	if name, ok := m["name"].(string); ok {
		n += estimateStringTokens(name)
	}
	if id, ok := m["id"].(string); ok {
		n += estimateStringTokens(id)
	}
	add, ok := estimateArgumentTokens(m["arguments"])
	if !ok {
		return 0, false
	}
	n += add
	switch fn := m["function"].(type) {
	case nil:
	case map[string]interface{}:
		if name, ok := fn["name"].(string); ok {
			n += estimateStringTokens(name)
		}
		add, ok = estimateArgumentTokens(fn["arguments"])
		if !ok {
			return 0, false
		}
		n += add
	case map[string]string:
		n += estimateStringTokens(fn["name"]) + estimateStringTokens(fn["arguments"])
	default:
		return 0, false
	}
	return n, true
}

// estimateArgumentTokens counts a tool-call argument payload. A missing
// payload is zero. A non-string payload is refused so the caller falls back
// to the JSON estimator instead of treating a large object as empty.
func estimateArgumentTokens(args interface{}) (int, bool) {
	if args == nil {
		return 0, true
	}
	s, ok := args.(string)
	if !ok {
		return 0, false
	}
	return estimateStringTokens(s), true
}

// checkpointGroupCosts sums the already-measured tail messages covered by
// each group. Index 0 of msgTokens is the system message and is not a group.
func checkpointGroupCosts(msgTokens []int, groups []EntryGroup) []int {
	costs := make([]int, len(groups))
	for i, group := range groups {
		for j := group.Start; j < group.End; j++ {
			idx := j + 1
			if idx < 0 || idx >= len(msgTokens) {
				continue
			}
			costs[i] += msgTokens[idx]
		}
	}
	return costs
}

// checkpointKeptTokens is the system prompt, the checkpoint preview, and
// every group that stayed inline, including an image pinned in front of
// the spilled text.
func checkpointKeptTokens(systemTokens int, groupCosts []int, drop []bool, previewMessage interface{}) int {
	total := systemTokens + estimateCheckpointMessageTokens(previewMessage)
	for i, cost := range groupCosts {
		if i < len(drop) && drop[i] {
			continue
		}
		total += cost
	}
	return total
}

// checkpointPreviewAnchorGroup picks which dropped group receives the compact
// checkpoint preview message. By default (-1) it is inserted at the first
// dropped group. When a mid-turn compaction keeps pinnedUserIdx while dropping
// groups AFTER pinnedUserIdx (e.g. older turns before pinnedUserIdx AND earlier
// tool rounds of the current turn), anchoring the checkpoint at the first
// dropped group after pinnedUserIdx preserves turn chronology and keeps
// [system, pinnedUser] as an immutable prompt-cache prefix across subsequent
// mid-turn checkpoints.
func checkpointPreviewAnchorGroup(drop []bool, inlineOK []bool, prefixEnd int, pinnedUserIdx int) int {
	if pinnedUserIdx < 0 || pinnedUserIdx >= len(drop) || drop[pinnedUserIdx] {
		return -1
	}
	if prefixEnd > len(drop) {
		prefixEnd = len(drop)
	}
	for i := pinnedUserIdx + 1; i < prefixEnd; i++ {
		if drop[i] && (i >= len(inlineOK) || inlineOK[i]) {
			return i
		}
	}
	return -1
}

func assembleCheckpointConversation(conversation []interface{}, groups []EntryGroup, drop []bool, preview string) []interface{} {
	return assembleCheckpointConversationAt(conversation, groups, drop, preview, -1)
}

func assembleCheckpointConversationAt(conversation []interface{}, groups []EntryGroup, drop []bool, preview string, anchorGroup int) []interface{} {
	tail := conversation[1:]
	next := make([]interface{}, 0, len(conversation))
	if len(conversation) > 0 {
		next = append(next, conversation[0])
	}
	if anchorGroup < 0 || anchorGroup >= len(drop) || !drop[anchorGroup] {
		anchorGroup = -1
	}
	inserted := false
	for i, group := range groups {
		if i < len(drop) && drop[i] {
			if !inserted && (anchorGroup < 0 || i == anchorGroup) {
				next = append(next, map[string]string{"role": "user", "content": preview})
				inserted = true
			}
			continue
		}
		if group.Start < 0 || group.End > len(tail) || group.Start > group.End {
			continue
		}
		next = append(next, tail[group.Start:group.End]...)
	}
	return next
}

// checkpointKeepCount chooses how many trailing groups stay inline.
// Zero means the transcript already fits, so the caller leaves it untouched.
// KeepGroups limits how far back a shrink reaches; it does not hide a
// fitting history behind a handle. The newest group is never dropped.
// groupCosts must already be measured; this does not walk message bodies.
func checkpointKeepCount(systemTokens int, groupCosts []int, maxKeep, budget, previewLimit, beforeTokens int) int {
	if len(groupCosts) <= 1 || budget <= 0 {
		return 0
	}
	if beforeTokens <= budget {
		return 0
	}
	if maxKeep < 1 {
		maxKeep = 1
	}
	if len(groupCosts) <= maxKeep {
		maxKeep = len(groupCosts) - 1
	}
	if maxKeep < 1 {
		return 0
	}
	// System prompt plus the checkpoint preview that will replace the prefix.
	running := systemTokens
	if previewLimit > 0 {
		// Reserve conservatively before the actual preview is available;
		// checkpointKeptTokens measures the final rendered text below.
		running += (previewLimit*10 + 24) / 25
	}
	keep := 0
	oldest := len(groupCosts) - maxKeep
	for i := len(groupCosts) - 1; i >= oldest; i-- {
		cost := groupCosts[i]
		// A contiguous trailing window. Stop at the first older group that
		// does not fit; do not skip it to retain something further back.
		if keep >= 1 && running+cost > budget {
			break
		}
		running += cost
		keep++
	}
	if keep < 1 {
		return 1
	}
	return keep
}

func checkpointContainsOpaqueContent(messages []interface{}) bool {
	for _, message := range messages {
		mm, ok := message.(map[string]interface{})
		if !ok {
			continue
		}
		blocks, ok := mm["content"].([]interface{})
		if !ok {
			continue
		}
		for _, block := range blocks {
			bm, ok := block.(map[string]interface{})
			if !ok {
				continue
			}
			kind, _ := bm["type"].(string)
			if kind == "image" || kind == "image_url" || kind == "input_image" {
				return true
			}
		}
	}
	return false
}

func hasToolDefinition(tools []map[string]interface{}, name string) bool {
	for _, def := range tools {
		if tool.ExtractToolName(def) == name {
			return true
		}
	}
	return false
}

func buildCheckpointGroups(tail []interface{}) ([]EntryGroup, []bool) {
	groups := make([]EntryGroup, 0, len(tail))
	inlineOK := make([]bool, 0, len(tail))
	for i := 0; i < len(tail); {
		start := i
		if MsgRole(tail[i]) == "tool" {
			i++
			groups = append(groups, EntryGroup{Start: start, End: i})
			inlineOK = append(inlineOK, false)
			continue
		}
		if MsgRole(tail[i]) == "assistant" && MsgHasToolCalls(tail[i]) {
			declared, ok := checkpointDeclaredToolCallIDs(tail[i])
			i++
			actual := map[string]int{}
			pairOK := ok
			for i < len(tail) && MsgRole(tail[i]) == "tool" {
				id := checkpointToolMessageID(tail[i])
				if id == "" {
					pairOK = false
				} else {
					actual[id]++
				}
				i++
			}
			if pairOK && !sameCheckpointToolIDs(declared, actual) {
				pairOK = false
			}
			groups = append(groups, EntryGroup{Start: start, End: i})
			inlineOK = append(inlineOK, pairOK)
			continue
		}
		i++
		groups = append(groups, EntryGroup{Start: start, End: i})
		inlineOK = append(inlineOK, true)
	}
	return groups, inlineOK
}

func checkpointDeclaredToolCallIDs(message interface{}) (map[string]int, bool) {
	mm, ok := message.(map[string]interface{})
	if !ok {
		return nil, false
	}
	ids := map[string]int{}
	ok = visitToolCalls(mm["tool_calls"], func(id, _ string) bool {
		id = strings.TrimSpace(id)
		if id == "" {
			return false
		}
		ids[id]++
		return true
	})
	if !ok {
		return nil, false
	}
	return ids, true
}

// visitToolCalls walks a tool_calls value for ids and names. Arguments are
// not encoded: a bash or file-write payload can be the whole file, and both
// the checkpoint grouper and the desktop-observe fold only need the name.
// An unrecognized shape returns false so the caller can fail closed.
func visitToolCalls(calls interface{}, visit func(id, name string) bool) bool {
	switch arr := calls.(type) {
	case nil:
		return true
	case []llm.ToolCall:
		for _, call := range arr {
			if !visit(call.ID, call.Function.Name) {
				return false
			}
		}
		return true
	case []interface{}:
		for _, item := range arr {
			id, name, ok := toolCallIDAndName(item)
			if !ok || !visit(id, name) {
				return false
			}
		}
		return true
	case []map[string]interface{}:
		for _, item := range arr {
			id, name, ok := toolCallIDAndName(item)
			if !ok || !visit(id, name) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func toolCallIDAndName(item interface{}) (string, string, bool) {
	switch v := item.(type) {
	case llm.ToolCall:
		return v.ID, v.Function.Name, true
	case map[string]interface{}:
		id, _ := v["id"].(string)
		name, _ := v["name"].(string)
		switch fn := v["function"].(type) {
		case nil:
		case map[string]interface{}:
			if n, ok := fn["name"].(string); ok && strings.TrimSpace(n) != "" {
				name = n
			}
		case map[string]string:
			if strings.TrimSpace(fn["name"]) != "" {
				name = fn["name"]
			}
		default:
			return "", "", false
		}
		return id, name, true
	default:
		return "", "", false
	}
}

func checkpointToolMessageID(message interface{}) string {
	mm, ok := message.(map[string]interface{})
	if !ok {
		return ""
	}
	id, _ := mm["tool_call_id"].(string)
	return strings.TrimSpace(id)
}

func sameCheckpointToolIDs(declared, actual map[string]int) bool {
	if len(declared) != len(actual) {
		return false
	}
	for id, count := range declared {
		if count != 1 || actual[id] != 1 {
			return false
		}
	}
	return true
}

func checkpointMessagesForStorage(dropped []interface{}) []interface{} {
	out := make([]interface{}, 0, len(dropped))
	for _, msg := range dropped {
		if id := checkpointReferenceID(msg); id != "" {
			out = append(out, map[string]string{"role": "context_checkpoint_ref", "content": id})
			continue
		}
		out = append(out, msg)
	}
	return out
}

func checkpointReferenceID(msg interface{}) string {
	if MsgRole(msg) != "user" {
		return ""
	}
	_, content := ExtractRoleContent(msg)
	if !strings.HasPrefix(strings.TrimSpace(content), "[context_checkpoint]") {
		return ""
	}
	marker := toolresult.HandleFooterMarker
	idx := strings.LastIndex(content, marker)
	if idx < 0 {
		return ""
	}
	for _, line := range strings.Split(content[idx:], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "id:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		}
	}
	return ""
}

func buildContextCheckpointPreview(dropped []interface{}) string {
	var users []string
	seenUser := make(map[string]bool)
	addUser := func(text string, limit int) {
		text = strings.TrimSpace(text)
		if text == "" || strings.HasPrefix(text, "[context_checkpoint]") {
			return
		}
		compact := compactCheckpointText(text, limit)
		if seenUser[compact] {
			return
		}
		seenUser[compact] = true
		users = append(users, compact)
	}
	var progress []string
	var handles []string
	seenHandle := make(map[string]bool)
	addHandle := func(h string) {
		h = strings.TrimSpace(h)
		if h == "" || seenHandle[h] {
			return
		}
		seenHandle[h] = true
		handles = append(handles, h)
	}
	toolCount := 0
	toolCallsByName := make(map[string]int)
	for _, msg := range dropped {
		role := MsgRole(msg)
		if role == "tool" {
			toolCount++
		}
		if role == "assistant" {
			if mm, ok := msg.(map[string]interface{}); ok && mm["tool_calls"] != nil {
				visitToolCalls(mm["tool_calls"], func(_, name string) bool {
					name = strings.TrimSpace(name)
					if name != "" {
						toolCallsByName[name]++
					}
					return true
				})
			}
		}
		_, content := ExtractRoleContent(msg)
		content = strings.TrimSpace(content)
		switch role {
		case "user":
			if strings.HasPrefix(content, "[context_checkpoint]") {
				// Carry forward prior user goals and lossless handles cleanly
				// without nesting the prior [context_checkpoint] header itself.
				for _, priorGoal := range extractCheckpointSectionItems(content, "preserved_user_goals_and_constraints:") {
					addUser(priorGoal, 400)
				}
				for _, priorHandle := range extractCheckpointSectionItems(content, "older_lossless_tool_handles:") {
					addHandle(priorHandle)
				}
				if handle := checkpointHandleSummary(content); handle != "" {
					addHandle(handle)
				}
			} else if content != "" {
				if handle := checkpointHandleSummary(content); handle != "" {
					addHandle(handle)
				}
				if !corelib.IsSyntheticUserContent(content) || strings.HasPrefix(content, "[用户补充]") {
					addUser(content, 600)
				}
			}
		case "assistant":
			if content != "" {
				progress = append(progress, compactCheckpointText(content, 500))
			}
		case "tool":
			if handle := checkpointHandleSummary(content); handle != "" {
				addHandle(handle)
			}
			if checkpointOperationalSignal(content) {
				progress = append(progress, compactCheckpointText(content, 400))
			}
		}
	}
	if len(users) > 8 {
		// Preserve the initial task goal(s) and the most recent user constraints.
		kept := make([]string, 0, 8)
		kept = append(kept, users[:2]...)
		kept = append(kept, users[len(users)-6:]...)
		users = kept
	}
	if len(progress) > 8 {
		progress = progress[len(progress)-8:]
	}
	if len(handles) > 12 {
		handles = handles[len(handles)-12:]
	}
	var b strings.Builder
	b.WriteString("[context_checkpoint]\n")
	fmt.Fprintf(&b, "dropped_messages: %d\n", len(dropped))
	fmt.Fprintf(&b, "dropped_tool_results: %d\n", toolCount)
	if len(toolCallsByName) > 0 {
		names := make([]string, 0, len(toolCallsByName))
		for name := range toolCallsByName {
			names = append(names, name)
		}
		sort.Strings(names)
		parts := make([]string, 0, len(names))
		for _, name := range names {
			parts = append(parts, fmt.Sprintf("%s×%d", name, toolCallsByName[name]))
		}
		fmt.Fprintf(&b, "tools_called: %s\n", strings.Join(parts, ", "))
	}
	b.WriteString("status: full original message JSON is stored in the handle below\n")
	b.WriteString("instruction: preserve the user goals and constraints below; continue from recent messages; use read_tool_result with a query for the omitted decision, path, error, or tool detail before guessing or sequentially paging this checkpoint\n")
	if len(users) > 0 {
		b.WriteString("preserved_user_goals_and_constraints:\n")
		for _, user := range users {
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(user, "\n", "\n  "))
		}
	}
	if len(progress) > 0 {
		b.WriteString("recent_progress_decisions_paths_and_errors:\n")
		for _, item := range progress {
			fmt.Fprintf(&b, "- %s\n", strings.ReplaceAll(item, "\n", "\n  "))
		}
	}
	if len(handles) > 0 {
		b.WriteString("older_lossless_tool_handles:\n")
		for _, handle := range handles {
			fmt.Fprintf(&b, "- %s\n", handle)
		}
	}
	return b.String()
}

func extractCheckpointSectionItems(content, sectionHeader string) []string {
	var items []string
	lines := strings.Split(content, "\n")
	inSection := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if !inSection {
			if trimmed == sectionHeader {
				inSection = true
			}
			continue
		}
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, toolresult.HandleFooterMarker) {
			break
		}
		if strings.HasPrefix(raw, "- ") {
			item := strings.TrimSpace(strings.TrimPrefix(raw, "- "))
			if item != "" {
				items = append(items, item)
			}
			continue
		}
		if strings.HasPrefix(raw, "  ") && len(items) > 0 {
			items[len(items)-1] += "\n" + strings.TrimSpace(raw)
			continue
		}
		// Any other top-level key ends this section.
		if strings.HasSuffix(trimmed, ":") || strings.Contains(trimmed, ":") {
			break
		}
	}
	return items
}

func compactCheckpointText(content string, limit int) string {
	if len(content) <= limit {
		return content
	}
	marker := "\n...\n"
	budget := limit - len(marker)
	if budget <= 0 {
		return checkpointUTF8Prefix(content, limit)
	}
	head := budget * 2 / 3
	tail := budget - head
	return checkpointUTF8Prefix(content, head) + marker + checkpointUTF8Suffix(content, tail)
}

func checkpointUTF8Prefix(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && end < len(s) && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func checkpointUTF8Suffix(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func checkpointHandleSummary(content string) string {
	marker := toolresult.HandleFooterMarker
	idx := strings.LastIndex(content, marker)
	if idx < 0 {
		return ""
	}
	var id, toolName string
	for _, line := range strings.Split(content[idx:], "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "id:"):
			id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "tool:"):
			toolName = strings.TrimSpace(strings.TrimPrefix(line, "tool:"))
		}
	}
	if id == "" {
		return ""
	}
	return fmt.Sprintf("tool=%s id=%s", toolName, id)
}

func checkpointOperationalSignal(content string) bool {
	lower := strings.ToLower(content)
	for _, cue := range []string{"error", "failed", "failure", "denied", "warning", "path:", "file:", "错误", "失败", "拒绝", "路径"} {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}
