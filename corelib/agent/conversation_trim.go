package agent

// Conversation trimming: token estimation, context window management,
// and conversation history compaction utilities.
//
// Migrated from gui/im_conversation_trim.go as part of the agent-unification
// plan. This is the single source of truth — gui/ will import and alias
// these functions.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/i18n"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

func EstimateConversationEntryTokens(entries []ConversationEntry) int {
	total := 0
	for _, e := range entries {
		// Match what the model sees. Checkpoint source and branch metadata
		// stay on the entry but are not sent in the prompt.
		// EstimateMessageTokens measures string bodies by length instead of
		// JSON-encoding every entry just to count bytes (same allocation-free
		// estimator the live checkpoint gate uses).
		total += EstimateMessageTokens(e.ToMessage())
	}
	return total
}

// EstimateConversationTokens estimates the token count for a raw conversation
// slice ([]interface{}) used inside the agent loop with the shared CJK-aware
// text estimator.
//
// For multimodal messages (content is []interface{} with image_url blocks),
// base64 image data is excluded from the estimate since it doesn't consume
// text tokens — vision tokens are counted separately by the API.
func EstimateConversationTokens(msgs []interface{}) int {
	total := 0
	for _, m := range msgs {
		mm, ok := m.(map[string]interface{})
		if !ok {
			total += estimateJSONValueTokens(m)
			continue
		}
		// Check if content is a multimodal array (vision messages).
		if content, ok := mm["content"].([]interface{}); ok {
			// Estimate each content block, skipping base64 image data.
			for _, block := range content {
				bm, ok := block.(map[string]interface{})
				if !ok {
					continue
				}
				blockType, _ := bm["type"].(string)
				if blockType == "image_url" {
					// Vision image block — count a fixed ~85 tokens (low-detail)
					// instead of serializing the huge base64 string.
					total += 85
					continue
				}
				if blockType == "image" {
					// Anthropic-style image block — same treatment.
					total += 85
					continue
				}
				// Text or other block — estimate normally without JSON allocation.
				total += estimateJSONValueTokens(bm)
			}
			// Also count role and other top-level fields (minus content).
			total += 10 // rough overhead for role, etc.
		} else {
			total += estimateJSONValueTokens(mm)
		}
	}
	return total
}

// EstimateToolsTokens estimates the token count consumed by tool definitions.
func EstimateToolsTokens(tools []map[string]interface{}) int {
	if len(tools) == 0 {
		return 0
	}
	total := 0
	for _, def := range tools {
		total += estimateJSONValueTokens(def)
	}
	return total
}

// EstimateTextTokens delegates to corelib.EstimateTextTokens.
// Kept as a package-level alias for backward compatibility with callers
// that import corelib/agent.
func EstimateTextTokens(text string) int {
	return corelib.EstimateTextTokens(text)
}

// EstimateBytesToTokens uses the shared CJK-aware estimator for JSON payloads.
// A byte-only ratio counts every non-ASCII rune as several ASCII characters and
// makes identical text trigger compaction at different sizes after JSON encoding.
func EstimateBytesToTokens(data []byte) int {
	return corelib.EstimateTextTokens(string(data))
}

// defaultContextTokens is re-exported from corelib for local use.
const defaultContextTokens = corelib.DefaultContextTokens

// MsgRole extracts the "role" field from a conversation message regardless
// of whether it's map[string]string or map[string]interface{}.
func MsgRole(m interface{}) string {
	switch v := m.(type) {
	case map[string]interface{}:
		r, _ := v["role"].(string)
		return r
	case map[string]string:
		return v["role"]
	}
	return ""
}

func isPendingAskContent(content string) bool {
	content = strings.TrimSpace(content)
	if IsAskUserResult(content) {
		return true
	}
	return strings.HasPrefix(content, "Asked user:") || content == "Asked user"
}

func conversationHasPendingAsk(msgs []interface{}) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		role := MsgRole(msgs[i])
		if role == "user" {
			return false
		}
		if role == "tool" {
			_, content := ExtractRoleContent(msgs[i])
			if isPendingAskContent(content) {
				return true
			}
		}
	}
	return false
}

// MsgHasToolCalls checks if a conversation message has a non-nil tool_calls field.
func MsgHasToolCalls(m interface{}) bool {
	if v, ok := m.(map[string]interface{}); ok {
		return v["tool_calls"] != nil
	}
	return false
}

// ---------------------------------------------------------------------------
// Entry groups: the structural primitive for tool_calls integrity.
//
// An assistant message with tool_calls and its immediately following tool
// messages form an indivisible unit. All operations on conversation history
// (trimming, compaction, boundary selection) MUST operate on groups, never
// on individual entries. This structurally prevents broken tool_calls/tool
// pairs — the same pattern used by trimConversation's msgGroup for the
// []interface{} conversation format.
// ---------------------------------------------------------------------------

// EntryGroup represents a contiguous range [Start, End) of entries that
// must be kept or dropped as a unit. An assistant(tool_calls) + its
// following tool entries = one group. All other entries = single-entry groups.
type EntryGroup struct {
	Start, End int // half-open range in the entries slice
}

// BuildEntryGroups partitions entries into indivisible groups.
// This is the single source of truth for group boundaries — all trimming
// and selection code must use this function.
func BuildEntryGroups(entries []ConversationEntry) []EntryGroup {
	var groups []EntryGroup
	i := 0
	for i < len(entries) {
		start := i
		if entries[i].Role == "assistant" && entryHasToolCalls(entries[i]) {
			// assistant(tool_calls) + all following tool entries = one group
			i++
			for i < len(entries) && entries[i].Role == "tool" {
				i++
			}
		} else {
			i++
		}
		groups = append(groups, EntryGroup{Start: start, End: i})
	}
	return groups
}

// entryHasToolCalls returns true if the entry has a non-nil, non-empty
// ToolCalls field. Handles both typed slices and []interface{} (from JSON
// round-trip). An empty slice is treated as no tool calls.
func entryHasToolCalls(e ConversationEntry) bool {
	if e.ToolCalls == nil {
		return false
	}
	// After JSON round-trip, ToolCalls (interface{}) may hold an empty
	// []interface{}{} which is non-nil but has no actual tool calls.
	switch v := e.ToolCalls.(type) {
	case []interface{}:
		return len(v) > 0
	default:
		// For typed slices ([]llm.ToolCall etc.), marshal to check length.
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		return len(data) > 2 // "[]" is 2 bytes = empty
	}
}

// GroupContaining returns the group that contains the entry at idx.
// Uses binary search since groups are sorted by Start.
func GroupContaining(groups []EntryGroup, idx int) *EntryGroup {
	lo, hi := 0, len(groups)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if idx < groups[mid].Start {
			hi = mid
		} else if idx >= groups[mid].End {
			lo = mid + 1
		} else {
			return &groups[mid]
		}
	}
	return nil
}

// TrimConversation keeps the first message (system prompt) and trims older
// middle messages so the total estimated tokens stay under the limit.
// It preserves tool-call integrity: assistant messages with tool_calls and
// their corresponding tool-result messages are always kept or dropped together.
// TrimConversation trims conversation messages to fit within tokenLimit.
// toolsTokens is the estimated token count consumed by tool definitions,
// which must be subtracted from the available budget for messages.
// summarizer is an optional callback that summarizes dropped messages into a
// short text so the LLM retains key context. When nil, or when the summary is
// incomplete, dropped messages are replaced with a handoff of user requests
// and file paths. A generic note is used only when that handoff cannot fit.
func TrimConversation(msgs []interface{}, tokenLimit int, toolsTokens int, summarizer func(string) string) []interface{} {
	msgs = FoldComputerUseObserves(msgs)
	if conversationHasPendingAsk(msgs) {
		return msgs
	}
	if tokenLimit <= 0 {
		tokenLimit = defaultContextTokens * 80 / 100
	}
	// Reserve space for tool definitions.
	msgBudget := tokenLimit - toolsTokens
	if msgBudget < 4000 {
		msgBudget = 4000 // absolute minimum to avoid degenerate cases
	}
	if EstimateConversationTokens(msgs) <= msgBudget {
		return msgs
	}
	if len(msgs) <= 3 {
		return msgs
	}
	if HandoffMemoAll() {
		return trimConversationHandoff(msgs, msgBudget, summarizer)
	}

	// Strategy: keep msgs[0] (system prompt), drop oldest middle messages
	// until we fit. We scan from index 1 forward, skipping the tail we want
	// to keep, and grow the tail until it fits.
	//
	// To avoid breaking tool-call pairs we identify "logical groups":
	// an assistant message with tool_calls + all immediately following tool
	// messages form one indivisible group.

	type msgGroup struct {
		start, end int // half-open range [start, end) in msgs
	}

	// Build groups from msgs[1:]
	var groups []msgGroup
	i := 1
	for i < len(msgs) {
		gStart := i
		role := MsgRole(msgs[i])
		if role == "assistant" && MsgHasToolCalls(msgs[i]) {
			// This assistant message + all following tool messages = one group
			i++
			for i < len(msgs) {
				if MsgRole(msgs[i]) != "tool" {
					break
				}
				i++
			}
		} else {
			i++
		}
		groups = append(groups, msgGroup{start: gStart, end: i})
	}

	// Try dropping the fewest groups from the front first (dropCount=1),
	// increasing until the remaining tail fits within the budget.
	// This preserves as much recent context as possible.
	systemMsg := msgs[:1]
	fallbackPlaceholder := []interface{}{map[string]string{
		"role":    "user",
		"content": "[注意：中间的对话历史因上下文长度限制已被省略，请基于最近的上下文继续工作]",
	}}

	// Start from keeping all groups, then drop from the front.
	// Precompute per-group token estimates once in O(M) so finding the minimum
	// dropCount is O(G) arithmetic instead of O(G²) full-history json.Marshal.
	baseTokens := EstimateConversationTokens(systemMsg) + EstimateConversationTokens(fallbackPlaceholder)
	groupTokens := make([]int, len(groups))
	keptTokens := 0
	for i, g := range groups {
		gt := EstimateConversationTokens(msgs[g.start:g.end])
		groupTokens[i] = gt
		keptTokens += gt
	}
	bestDropCount := -1
	for dropCount := 1; dropCount < len(groups); dropCount++ {
		keptTokens -= groupTokens[dropCount-1]
		if baseTokens+keptTokens <= msgBudget {
			bestDropCount = dropCount
			break
		}
	}

	if bestDropCount > 0 {
		dropped := append([]msgGroup(nil), groups[:bestDropCount]...)
		kept := append([]msgGroup(nil), groups[bestDropCount:]...)
		collect := func(gs []msgGroup) []interface{} {
			out := make([]interface{}, 0)
			for _, g := range gs {
				out = append(out, msgs[g.start:g.end]...)
			}
			return out
		}
		assemble := func(placeholder []interface{}, keptGroups []msgGroup) []interface{} {
			result := make([]interface{}, 0, 1+len(placeholder)+8)
			result = append(result, systemMsg...)
			result = append(result, placeholder...)
			for _, g := range keptGroups {
				result = append(result, msgs[g.start:g.end]...)
			}
			return result
		}
		// One summary of the first dropped prefix. Dropping more groups after
		// that invalidates it; those extra groups stay in the handoff instead.
		summary := ""
		if summarizer != nil {
			if input := droppedMessagesForSummary(collect(dropped)); input != "" {
				summary = summarizer(input)
			}
		}
		for {
			handoff := droppedMessagesHandoff(collect(dropped))
			if summaryAccepted(summary) {
				result := assemble([]interface{}{
					map[string]string{"role": "user", "content": conversationSummaryPrefix + "\n" + strings.TrimSpace(summary)},
					map[string]string{"role": "assistant", "content": "好的，我已了解之前的对话上下文。", "reasoning_content": ""},
				}, kept)
				if EstimateConversationTokens(result) <= msgBudget {
					return result
				}
			}
			if handoff != "" {
				result := assemble([]interface{}{
					map[string]string{"role": "user", "content": handoff},
				}, kept)
				if EstimateConversationTokens(result) <= msgBudget {
					return result
				}
			}
			if len(kept) <= 1 {
				return assemble(fallbackPlaceholder, kept)
			}
			summary = ""
			dropped = append(dropped, kept[0])
			kept = kept[1:]
		}
	}

	// Even keeping only the last group doesn't fit — try secondary truncation
	// of tool results within the last group to squeeze it in. Prefer a handoff
	// of the dropped prefix when that still fits.
	lastG := groups[len(groups)-1]
	placeholders := [][]interface{}{fallbackPlaceholder}
	if lastG.start > 1 {
		if handoff := droppedMessagesHandoff(msgs[1:lastG.start]); handoff != "" {
			placeholders = append([][]interface{}{{map[string]string{"role": "user", "content": handoff}}}, placeholders...)
		}
	}
	for _, placeholder := range placeholders {
		result := truncateLastGroup(msgs, lastG.start, lastG.end, systemMsg, placeholder)
		if EstimateConversationTokens(result) <= msgBudget {
			return result
		}
		result = TruncateAssistantContent(result, msgBudget)
		if EstimateConversationTokens(result) <= msgBudget {
			return result
		}
	}

	// Last resort: drop the entire tool-call group, keep only system +
	// placeholder so the LLM can still respond. This avoids orphaned tool
	// messages that would cause API errors.
	if handoff := droppedMessagesHandoff(msgs[1:]); handoff != "" {
		only := append(append([]interface{}{}, systemMsg...), map[string]string{"role": "user", "content": handoff})
		if EstimateConversationTokens(only) <= msgBudget {
			return only
		}
	}
	return append(systemMsg, fallbackPlaceholder...)
}

// TruncateToolContentPreservingHandle truncates tool-result content to a
// head/tail rune window, but keeps the trailing run of toolresult spill
// footers intact. A result can carry its own spill and, after it, the spill
// of an oversized argument body. Keeping only the last footer orphans the
// earlier one. A footer-shaped quote inside the result is body text: the
// hits after it are still the result. The host footers sit outside the
// window, so the tail is still the end of the result body. Footers stay
// whole even when they exceed the window, because an oversized-but-readable
// handle beats a lost one.
func TruncateToolContentPreservingHandle(content string, headRunes, tailRunes int) string {
	runes := []rune(content)
	if len(runes) <= headRunes+tailRunes {
		return content
	}
	const sep = "\n…(截断)…\n"
	if kept, ok := toolresult.PreserveHandleFooters(content, headRunes, tailRunes, sep); ok {
		return kept
	}
	return string(runes[:headRunes]) + sep + string(runes[len(runes)-tailRunes:])
}

// truncateLastGroup builds a result from system + placeholder + the last
// message group, truncating tool-result content to fit.
func truncateLastGroup(msgs []interface{}, start, end int, systemMsg, placeholder []interface{}) []interface{} {
	var result []interface{}
	result = append(result, systemMsg...)
	result = append(result, placeholder...)
	for idx := start; idx < end; idx++ {
		m := msgs[idx]
		if mm, ok := m.(map[string]interface{}); ok {
			if role, _ := mm["role"].(string); role == "tool" {
				if content, _ := mm["content"].(string); len(content) > 1024 {
					runes := []rune(content)
					headRunes := 400
					tailRunes := 200
					if len(runes) > headRunes+tailRunes {
						truncated := TruncateToolContentPreservingHandle(content, headRunes, tailRunes)
						cp := make(map[string]interface{}, len(mm))
						for k, v := range mm {
							cp[k] = v
						}
						cp["content"] = truncated
						result = append(result, cp)
						continue
					}
				}
			}
		}
		result = append(result, m)
	}
	return result
}

// TruncateAssistantContent shrinks assistant message text content in the
// conversation to help fit within the token budget. It never touches
// tool_calls or tool messages to avoid breaking call/result pairing.
func TruncateAssistantContent(msgs []interface{}, budget int) []interface{} {
	result := make([]interface{}, len(msgs))
	copy(result, msgs)
	for i, m := range result {
		if EstimateConversationTokens(result) <= budget {
			break
		}
		mm, ok := m.(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := mm["role"].(string)
		if role != "assistant" {
			continue
		}
		cp := make(map[string]interface{}, len(mm))
		for k, v := range mm {
			cp[k] = v
		}
		// Leave reasoning_content whole. DeepSeek thinking mode requires the
		// full chain on every later tool turn; a shortened value is not a
		// valid replay and the request returns 400. Visible content is the
		// field this pass may shorten. A trace that still exceeds the budget
		// is dropped with its group by the caller.
		content, _ := cp["content"].(string)
		if len(content) <= 200 {
			result[i] = cp
			continue
		}
		runes := []rune(content)
		if len(runes) <= 200 {
			result[i] = cp
			continue
		}
		cp["content"] = string(runes[:100]) + "\n…(截断)…\n" + string(runes[len(runes)-50:])
		result[i] = cp
	}
	return result
}

// MakeSummarizer returns a summarizer callback that uses DoSimpleLLMRequest
// to condense dropped conversation history into a short summary.
func MakeSummarizer(cfg corelib.MaclawLLMConfig, httpClient *http.Client) func(string) string {
	return func(text string) string {
		msgs := []interface{}{
			map[string]string{"role": "user", "content": "请简洁总结以下对话历史，保留关键事实、决策和待办事项：\n\n" + text},
		}
		result, err := DoSimpleLLMRequest(cfg, msgs, httpClient, 30*time.Second)
		if err != nil || result == nil || !summaryAccepted(result.Content) {
			return ""
		}
		return strings.TrimSpace(result.Content)
	}
}

func TrimHistory(entries []ConversationEntry) []ConversationEntry {
	entries = FoldComputerUseObserveEntries(entries)
	if HandoffMemoAll() {
		return trimHistoryWithMemo(entries)
	}
	if len(entries) <= MaxConversationTurns {
		// Within turn limit — check token budget.
		if EstimateConversationEntryTokens(entries) <= MaxMemoryTokenEstimate {
			return entries
		}
		// Over token budget but within turn limit — skip turn-based trim,
		// go straight to token-level trimming below.
	}

	// Build indivisible groups so we never split an assistant(tool_calls)
	// from its tool result entries. This is the same pattern used by
	// TrimConversation's msgGroup for the []interface{} format.
	groups := BuildEntryGroups(entries)

	// Turn-based trim: drop oldest groups until the total entry count
	// fits within MaxConversationTurns.
	dropCount := 0
	totalEntries := len(entries)
	for dropCount < len(groups) && totalEntries > MaxConversationTurns {
		totalEntries -= groups[dropCount].End - groups[dropCount].Start
		dropCount++
	}

	// Assemble the kept entries.
	var trimmed []ConversationEntry
	for _, g := range groups[dropCount:] {
		trimmed = append(trimmed, entries[g.Start:g.End]...)
	}

	// Token-level secondary validation: if the turn-trimmed result still
	// exceeds the token budget (e.g. turns with large tool outputs), drop
	// additional oldest groups until we fit. Precompute per-group token counts
	// once in O(M) instead of re-marshaling all remaining entries on each drop.
	keptGroups := groups[dropCount:]
	groupTokens := make([]int, len(keptGroups))
	keptTokens := 0
	for i, g := range keptGroups {
		gt := EstimateConversationEntryTokens(entries[g.Start:g.End])
		groupTokens[i] = gt
		keptTokens += gt
	}
	for len(keptGroups) > 1 && keptTokens > MaxMemoryTokenEstimate {
		groupSize := keptGroups[0].End - keptGroups[0].Start
		trimmed = trimmed[groupSize:]
		keptTokens -= groupTokens[0]
		keptGroups = keptGroups[1:]
		groupTokens = groupTokens[1:]
	}

	cut := 0
	if len(keptGroups) > 0 {
		cut = keptGroups[0].Start
	} else {
		cut = len(entries)
	}
	if cut <= 0 {
		return trimmed
	}
	if len(trimmed) > 0 && trimmed[0].Role == "tool" {
		return trimmed
	}
	// The handoff is part of the saved history. Drop another group while it
	// pushes the checkpoint over the budget, and always keep the newest group.
	for {
		withHandoff := prependHistoryHandoff(entries[:cut], trimmed)
		prefixLen := len(withHandoff) - len(trimmed)
		handoffTokens := 0
		if prefixLen > 0 {
			handoffTokens = EstimateConversationEntryTokens(withHandoff[:prefixLen])
		}
		if len(keptGroups) <= 1 || handoffTokens+keptTokens <= MaxMemoryTokenEstimate {
			return withHandoff
		}
		groupSize := keptGroups[0].End - keptGroups[0].Start
		if groupSize <= 0 || groupSize > len(trimmed) {
			return withHandoff
		}
		trimmed = trimmed[groupSize:]
		keptTokens -= groupTokens[0]
		keptGroups = keptGroups[1:]
		groupTokens = groupTokens[1:]
		if len(keptGroups) > 0 {
			cut = keptGroups[0].Start
		} else {
			cut = len(entries)
		}
		if len(trimmed) > 0 && trimmed[0].Role == "tool" {
			return trimmed
		}
	}
}

// prependHistoryHandoff keeps a deterministic note of what TrimHistory dropped.
// Callers such as the WeChat gateway have no summarizer; the note is the checkpoint.
func prependHistoryHandoff(dropped, kept []ConversationEntry) []ConversationEntry {
	if HandoffMemoAll() {
		return prependHandoffMemo(dropped, kept)
	}
	handoff := historyHandoffEntry(dropped)
	if handoff.Content == "" {
		return kept
	}
	out := make([]ConversationEntry, 0, len(kept)+2)
	out = append(out, handoff)
	if len(kept) == 0 || kept[0].Role != "assistant" {
		out = append(out, ConversationEntry{Role: "assistant", Content: "好的，我已了解之前被省略的工作。"})
	}
	return append(out, kept...)
}

func droppedMessagesHandoff(msgs []interface{}) string {
	entries := make([]ConversationEntry, 0, len(msgs))
	for _, msg := range msgs {
		role, content := ExtractRoleContent(msg)
		entry := ConversationEntry{Role: role, Content: content}
		if typed, ok := msg.(map[string]interface{}); ok {
			if calls, exists := typed["tool_calls"]; exists {
				entry.ToolCalls = calls
			}
		}
		entries = append(entries, entry)
	}
	text, _ := historyHandoffEntry(entries).Content.(string)
	return text
}

func summaryAccepted(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false
	}
	if len([]rune(summary)) > 5000 {
		return false
	}
	if strings.Contains(summary, `"tool_calls"`) || strings.Contains(summary, "<tool_call") {
		return false
	}
	return true
}

func historyHandoffEntry(dropped []ConversationEntry) ConversationEntry {
	if HandoffMemoAll() {
		return historyHandoffMemoEntry(dropped)
	}
	var users []string
	var paths []string
	seenUser := map[string]bool{}
	seenPath := map[string]bool{}
	priorSummary := ""
	addUser := func(text string) {
		text = handoffOneLine(text)
		if text == "" || seenUser[text] {
			return
		}
		seenUser[text] = true
		users = append(users, TruncateRunes(text, 180))
	}
	addPath := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seenPath[path] {
			return
		}
		seenPath[path] = true
		paths = append(paths, path)
	}
	for _, entry := range dropped {
		// The live checkpoint lists paths in tags. Those calls are already
		// gone, so a later trim has to read the tags or the paths disappear.
		if text, ok := entry.Content.(string); ok {
			for _, path := range taggedHandoffPaths(text) {
				addPath(path)
			}
		}
		if entry.Role == "user" {
			if text, ok := entry.Content.(string); ok {
				text = strings.TrimSpace(text)
				if strings.HasPrefix(text, contextHandoffPrefix) {
					parsedUsers := parseHandoffSection(text, "用户要求:")
					parsedPaths := parseHandoffSection(text, "涉及文件:")
					parsedSummary := parseHandoffSection(text, "先前摘要:")
					for _, item := range parsedUsers {
						addUser(item)
					}
					for _, item := range parsedPaths {
						addPath(item)
					}
					if len(parsedSummary) > 0 {
						priorSummary = handoffOneLine(parsedSummary[len(parsedSummary)-1])
					} else if len(parsedUsers) == 0 && len(parsedPaths) == 0 {
						body := handoffOneLine(strings.TrimPrefix(text, contextHandoffPrefix))
						if body != "" {
							priorSummary = TruncateRunes(body, 500)
						}
					}
					continue
				}
				if strings.HasPrefix(text, conversationSummaryPrefix) {
					body := handoffOneLine(strings.TrimPrefix(text, conversationSummaryPrefix))
					if body != "" {
						priorSummary = TruncateRunes(body, 500)
					}
					continue
				}
				if corelib.IsSyntheticUserContent(text) {
					continue
				}
				addUser(text)
			}
		}
		for _, path := range toolArgumentPaths(entry) {
			addPath(path)
		}
	}
	if len(users) > 6 {
		users = users[len(users)-6:]
	}
	if len(paths) > 20 {
		paths = paths[len(paths)-20:]
	}
	var b strings.Builder
	b.WriteString("[上下文恢复] 更早的对话因长度限制被省略。请基于下面的要点和最近的原文继续，不要重复已完成的工作。")
	if priorSummary != "" {
		b.WriteString("\n\n先前摘要:\n- ")
		b.WriteString(TruncateRunes(priorSummary, 500))
		b.WriteByte('\n')
	}
	if len(users) > 0 {
		b.WriteString("\n\n用户要求:\n")
		for _, text := range users {
			b.WriteString("- ")
			b.WriteString(text)
			b.WriteByte('\n')
		}
	}
	if len(paths) > 0 {
		b.WriteString("\n涉及文件:\n")
		for _, path := range paths {
			b.WriteString("- ")
			b.WriteString(path)
			b.WriteByte('\n')
		}
	}
	return ConversationEntry{Role: "user", Content: strings.TrimSpace(b.String())}
}

const contextHandoffPrefix = "[上下文恢复]"
const conversationSummaryPrefix = "[对话历史摘要]"

func handoffOneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func taggedHandoffPaths(text string) []string {
	var paths []string
	for _, tags := range [][2]string{{"<read-files>", "</read-files>"}, {"<modified-files>", "</modified-files>"}} {
		paths = append(paths, taggedSectionLines(text, tags[0], tags[1])...)
	}
	return paths
}

func taggedSectionLines(text, open, close string) []string {
	i := strings.Index(text, open)
	if i < 0 {
		return nil
	}
	rest := text[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(rest[:j], "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func parseHandoffSection(text, header string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if trim == header {
			in = true
			continue
		}
		if !in {
			continue
		}
		if trim == "" {
			continue
		}
		if !strings.HasPrefix(trim, "- ") {
			break
		}
		item := strings.TrimSpace(strings.TrimPrefix(trim, "- "))
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func droppedMessagesForSummary(msgs []interface{}) string {
	var b strings.Builder
	for _, msg := range msgs {
		role, content := ExtractRoleContent(msg)
		content = strings.TrimSpace(content)
		if typed, ok := msg.(map[string]interface{}); ok {
			if calls, exists := typed["tool_calls"]; exists {
				if paths := toolArgumentPaths(ConversationEntry{ToolCalls: calls}); len(paths) > 0 {
					if content != "" {
						content += " "
					}
					content += "files=" + strings.Join(paths, ",")
				}
			}
		}
		if role == "" && content == "" {
			continue
		}
		b.WriteString(role)
		b.WriteString(": ")
		b.WriteString(TruncateRunes(content, 400))
		b.WriteByte('\n')
		if b.Len() > 48000 {
			break
		}
	}
	text := b.String()
	runes := []rune(text)
	if len(runes) > 16000 {
		text = string(runes[:16000])
	}
	return strings.TrimSpace(text)
}

func toolArgumentPaths(entry ConversationEntry) []string {
	if entry.ToolCalls == nil {
		return nil
	}
	data, err := json.Marshal(entry.ToolCalls)
	if err != nil {
		return nil
	}
	var calls []map[string]interface{}
	if json.Unmarshal(data, &calls) != nil {
		return nil
	}
	var paths []string
	for _, call := range calls {
		args := argumentMap(call["arguments"])
		if fn, ok := call["function"].(map[string]interface{}); ok {
			if nested := argumentMap(fn["arguments"]); len(nested) > 0 {
				args = nested
			}
		}
		if len(args) == 0 {
			continue
		}
		for _, key := range []string{"path", "file_path"} {
			path, _ := args[key].(string)
			path = strings.TrimSpace(path)
			if path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

func argumentMap(raw interface{}) map[string]interface{} {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		var args map[string]interface{}
		if json.Unmarshal([]byte(v), &args) != nil {
			return nil
		}
		return args
	case map[string]interface{}:
		return v
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var args map[string]interface{}
		if json.Unmarshal(data, &args) != nil {
			return nil
		}
		return args
	}
}

// ToolsSearchMaxToolResult is the inline budget for one tools_search page.
// A discovery page carries the surface decision and the built-in directory.
// The generic 4KB head/tail cut deleted planned names that sorted in the
// middle and left the petition sermon as the surviving instruction.
const ToolsSearchMaxToolResult = 8192

// CodeNavigationMaxToolResult keeps one code_navigation payload inline.
// The navigation output is already capped near 24KB. The JSON around it
// carries that source and continue_with. 64KB holds the capped payload.
// A larger result still goes through the normal projector.
const CodeNavigationMaxToolResult = 65536

// KnowledgeReadMaxToolResult keeps one knowledge page inline. The reader
// returns at most 8 hits, and each hit is the stored chunk plus the two
// adjacent stored siblings. Each of those texts is at most 1558 runes,
// which is one chunk plus overlap at about two runes per token. CJK text
// is 3 bytes per rune. The extra 16KB covers titles, one claim, and the
// list formatting. The generic 4KB preview cut this page, and the model
// treated that cut as a missing record.
const KnowledgeReadMaxToolResult = 8*3*1558*3 + 16*1024

// MaxToolResultLen caps individual tool results to ~4KB before they enter
// the conversation. This prevents a single verbose tool output (e.g. bash
// stdout, large file read) from dominating the context window.
const MaxToolResultLen = 4096

// TerminalMaxToolResult is the inline budget for shell and SSH output.
// A remote status command (login banner, uptime, disk, listeners) is often
// past 4KB; cutting it there dropped the metrics in the middle, and the
// spilled handle could not be paged when read_tool_result was off the
// rendered tool list. 16KB still spills real log dumps.
const TerminalMaxToolResult = 16 * 1024

// ToolResultReadMaxToolResult keeps one read_tool_result page inline, including
// the [tool_result_read] header and its next_offset line. The reader never
// returns more than toolresult.MaxReadLimit bytes of payload; a 4KB preview
// cut that page again and hid the continuation fields.
const ToolResultReadMaxToolResult = toolresult.MaxReadLimit + 1024

// TruncateToolResult caps a tool result string to MaxToolResultLen bytes.
// If truncated, it keeps the first and last portions so the LLM sees both
// the beginning (often headers/status) and the end (often the conclusion).
func TruncateToolResult(s string) string {
	if len(s) <= MaxToolResultLen {
		return s
	}
	headLen := MaxToolResultLen * 2 / 3
	tailLen := MaxToolResultLen - headLen - 40 // 40 bytes for the separator
	return s[:headLen] + "\n\n... (已截断，共 " + fmt.Sprintf("%d", len(s)) + " 字节) ...\n\n" + s[len(s)-tailLen:]
}

// TruncateToolResultForTool applies tool-specific truncation strategies.
// Terminal output (get_session_output, bash) keeps more tail (recent output
// is more relevant). Structured data keeps more head (headers/schema).
// WebFetchMaxToolResult allows web_fetch to return up to 32KB to the LLM,
// since its content is already windowed inside the handler and carries
// continuation metadata that must survive truncation.
const (
	// GoalMaxToolResult keeps structured goal state (objective, step statuses,
	// and acceptance criteria) inline instead of truncating at 4 KiB and forcing
	// an extra read_tool_result round-trip.
	GoalMaxToolResult = 12 * 1024

	WebFetchMaxToolResult = 32768

	// ComputerObserveMaxToolResult keeps eN refs in the latest observe.
	// FoldComputerUseObserves fingerprints older dumps; this is the first cut
	// so a 4 KiB generic cap cannot strip every click target.
	ComputerObserveMaxToolResult = 32768

	// BrowserObserveMaxToolResult keeps one managed probe inline. The excerpt
	// is a 1600-character prefix plus ship-to and payable windows, and the
	// ref list runs to 80 lines. CJK makes that larger than 4 KiB; cutting
	// there drops the product the confirmation card copies.
	// FoldBrowserObservations fingerprints every older probe, the same way
	// FoldComputerUseObserves fingerprints older desktop screens, so a turn
	// that probes after each click keeps this budget once.
	BrowserObserveMaxToolResult = 32768

	// DocumentReadMaxToolResult is deliberately larger than the general 4 KiB
	// tool-result preview. Current model providers expose at least 200K-token
	// windows (normally 400K), while document readers have their own paging
	// contracts. A 96 KiB page keeps a normal CJK document page inline without
	// consuming an unreasonable share of the turn's context budget.
	DocumentReadMaxToolResult = 96 * 1024

	// OfficeReadMaxToolResult is retained for callers that referred to the
	// original Office-specific name. The budget now also covers the built-in
	// plain-text reader used for Markdown, JSON, XML, YAML, and log files.
	OfficeReadMaxToolResult = DocumentReadMaxToolResult
)

// DocumentReadToolResultLimit scales the model-visible document page to the
// configured usable context window. It deliberately returns a bounded range:
// a small-context provider still gets a useful page, while a very large window
// cannot let one tool call monopolize the complete turn.
func DocumentReadToolResultLimit(contextTokens int) int {
	const (
		minBytes = 32 * 1024
		maxBytes = 256 * 1024
	)
	if contextTokens <= 0 {
		return DocumentReadMaxToolResult
	}
	// Reserve about one quarter of the usable input window for one document
	// page. Keep the historical byte cap while token estimation is calibrated
	// independently from provider usage.
	bytes := contextTokens * 5 / 8
	if bytes < minBytes {
		return minBytes
	}
	if bytes > maxBytes {
		return maxBytes
	}
	return bytes
}

func TruncateToolResultForTool(toolName, s string) string {
	return PreviewToolResultForTool(toolName, s)
}

// TruncateToolResultForToolWithSession truncates for the model and spills the
// full original result to a tool_result handle when the preview is shorter.
// Preview uses toolresult.StructuredPreview (Phase 4: tool-aware reducers).
func TruncateToolResultForToolWithSession(toolName, sessionKey, original string) string {
	proj, err := ProjectToolResult(toolName, sessionKey, original)
	if err != nil {
		if proj.Preview != "" {
			return proj.Preview
		}
		limit := toolResultPreviewLimit(toolName)
		return toolresult.StructuredPreview(toolName, original, limit)
	}
	return proj.Preview
}

// PreviewToolResultForTool returns only the bounded model preview. It keeps the
// legacy no-footer size contract for callers that are not committing a tool
// message. Agent-loop paths should use TruncateToolResultForToolWithSession.
func PreviewToolResultForTool(toolName, original string) string {
	includeFooter := false
	limit := toolResultPreviewLimit(toolName)
	proj, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:            toolName,
		Content:             original,
		Limit:               limit,
		IncludeHandleFooter: &includeFooter,
	})
	if err != nil && proj.Preview == "" {
		return toolresult.StructuredPreview(toolName, original, limit)
	}
	return proj.Preview
}

// ProjectToolResult exposes the canonical core model-facing projection for
// hosts that need the full Projection metadata (for tests/metrics) instead of
// only the preview string returned by TruncateToolResultForToolWithSession.
func ProjectToolResult(toolName, sessionKey, original string) (toolresult.Projection, error) {
	return ProjectToolResultWithContext(toolName, sessionKey, original, 0)
}

// ProjectToolResultWithContext projects a tool result against the active
// model's usable context window. A zero contextTokens keeps the stable default
// used by legacy callers and direct tests.
func ProjectToolResultWithContext(toolName, sessionKey, original string, contextTokens int) (toolresult.Projection, error) {
	return ProjectToolResultWithContextAndFooter(toolName, sessionKey, original, contextTokens, true)
}

// ProjectToolResultWithContextAndFooter projects a tool result against the
// active model's usable context window. Callers whose active tool surface does
// not expose read_tool_result should pass includeHandleFooter=false so the
// preview does not instruct the model to invoke an unavailable tool.
func ProjectToolResultWithContextAndFooter(toolName, sessionKey, original string, contextTokens int, includeHandleFooter bool) (toolresult.Projection, error) {
	limit := toolResultPreviewLimitForContext(toolName, contextTokens)
	return toolresult.Project(toolresult.ProjectOptions{
		ToolName:            toolName,
		SessionKey:          sessionKey,
		Content:             original,
		Limit:               limit,
		IncludeHandleFooter: &includeHandleFooter,
	})
}

// ToolResultBudgetClass declares the outer projection budget class for a tool.
// Tools with their own pagination or structured windowing contract register
// their class alongside their definition instead of relying solely on a
// central string switch.
type ToolResultBudgetClass string

const (
	ToolResultBudgetDefault         ToolResultBudgetClass = "default"
	ToolResultBudgetDocument        ToolResultBudgetClass = "document"
	ToolResultBudgetWebFetch        ToolResultBudgetClass = "web_fetch"
	ToolResultBudgetComputerObserve ToolResultBudgetClass = "computer_observe"
	ToolResultBudgetBrowserObserve  ToolResultBudgetClass = "browser_observe"
	ToolResultBudgetTerminal        ToolResultBudgetClass = "terminal"
	ToolResultBudgetDesktop         ToolResultBudgetClass = "desktop"
	ToolResultBudgetToolResultRead  ToolResultBudgetClass = "tool_result_read"
	ToolResultBudgetToolsSearch     ToolResultBudgetClass = "tools_search"
	ToolResultBudgetCodeNavigation  ToolResultBudgetClass = "code_navigation"
	ToolResultBudgetKnowledgeRead   ToolResultBudgetClass = "knowledge_read"
	ToolResultBudgetGoal            ToolResultBudgetClass = "goal"
)

var (
	toolResultBudgetMu       sync.RWMutex
	toolResultBudgetRegistry = map[string]ToolResultBudgetClass{}
)

// RegisterToolResultBudgetClass associates a tool name with an outer
// projection budget class. Host packages call this from init() alongside
// paginated tool definitions so new readers cannot silently fall back to
// MaxToolResultLen (4 KiB).
func RegisterToolResultBudgetClass(toolName string, class ToolResultBudgetClass) {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return
	}
	toolResultBudgetMu.Lock()
	defer toolResultBudgetMu.Unlock()
	if class == "" || class == ToolResultBudgetDefault {
		delete(toolResultBudgetRegistry, name)
		return
	}
	toolResultBudgetRegistry[name] = class
}

// ToolResultBudgetClassFor returns the effective budget class for toolName.
func ToolResultBudgetClassFor(toolName string) ToolResultBudgetClass {
	name := strings.ToLower(strings.TrimSpace(toolName))
	toolResultBudgetMu.RLock()
	if class, ok := toolResultBudgetRegistry[name]; ok {
		toolResultBudgetMu.RUnlock()
		return class
	}
	toolResultBudgetMu.RUnlock()
	switch name {
	case "office", "read_document", "read_doc", "read_docx", "read_pdf", "pdf_read_pages", "read_excel", "read_pptx",
		"read_file", "file_read", "fileread", "read_files":
		return ToolResultBudgetDocument
	case "web_fetch":
		return ToolResultBudgetWebFetch
	case "computer_observe":
		return ToolResultBudgetComputerObserve
	case "browser":
		return ToolResultBudgetBrowserObserve
	case "bash", "get_session_output", "run_terminal_command":
		return ToolResultBudgetTerminal
	case "desktop":
		return ToolResultBudgetDesktop
	case "read_tool_result":
		return ToolResultBudgetToolResultRead
	case "tools_search":
		return ToolResultBudgetToolsSearch
	case "code_navigation":
		return ToolResultBudgetCodeNavigation
	case "semantic_read_trusted_knowledge", "knowledge_search", "knowledge_context_pack", "coding_knowledge_search":
		return ToolResultBudgetKnowledgeRead
	case "goal":
		return ToolResultBudgetGoal
	default:
		if strings.HasPrefix(name, "ssh") {
			return ToolResultBudgetTerminal
		}
		return ToolResultBudgetDefault
	}
}

// ToolResultPreviewLimit returns the static outer preview byte budget for a
// tool. Host contract tests can check that paginated readers do not silently
// fall back to MaxToolResultLen.
func ToolResultPreviewLimit(toolName string) int {
	return toolResultPreviewLimitForContext(toolName, 0)
}

// toolResultPreviewLimit keeps the outer tool-result projection aligned with
// readers that already provide their own safe pagination. The GUI exposes
// binary document reads through the generic "office" tool, other hosts expose
// format-specific readers directly, and read_file/FileRead cover text-like
// documents such as Markdown, JSON, XML, YAML, and logs.
func toolResultPreviewLimit(toolName string) int {
	return toolResultPreviewLimitForContext(toolName, 0)
}

func toolResultPreviewLimitForContext(toolName string, contextTokens int) int {
	name := strings.ToLower(strings.TrimSpace(toolName))
	switch ToolResultBudgetClassFor(name) {
	case ToolResultBudgetDocument:
		if contextTokens > 0 {
			return DocumentReadToolResultLimit(contextTokens)
		}
		return DocumentReadMaxToolResult
	case ToolResultBudgetWebFetch:
		return WebFetchMaxToolResult
	case ToolResultBudgetComputerObserve:
		return ComputerObserveMaxToolResult
	case ToolResultBudgetBrowserObserve:
		return BrowserObserveMaxToolResult
	case ToolResultBudgetTerminal:
		return TerminalMaxToolResult
	case ToolResultBudgetDesktop:
		return desktop.ToolResultMax
	case ToolResultBudgetToolResultRead:
		return ToolResultReadMaxToolResult
	case ToolResultBudgetToolsSearch:
		return ToolsSearchMaxToolResult
	case ToolResultBudgetCodeNavigation:
		return CodeNavigationMaxToolResult
	case ToolResultBudgetKnowledgeRead:
		return KnowledgeReadMaxToolResult
	case ToolResultBudgetGoal:
		return GoalMaxToolResult
	default:
		if strings.HasPrefix(name, "browser") {
			return max(MaxToolResultLen, 4096)
		}
		return MaxToolResultLen
	}
}

// InferFileDeliveryMessage is kept for compatibility. Without structured
// document metadata it returns the generic file-delivery prompt.
func InferFileDeliveryMessage(fileName string) string {
	return InferFileDeliveryMessageForDocType("", fileName)
}

// InferFileDeliveryMessageForDocType generates a user-facing prompt from
// structured document metadata when no explicit message was provided.
func InferFileDeliveryMessageForDocType(docType, fileName string) string {
	switch normalizeDeliveryDocType(docType) {
	case "requirements":
		return i18n.T(i18n.MsgFileRequirements, "zh")
	case "design":
		return i18n.T(i18n.MsgFileDesign, "zh")
	case "tasks":
		return i18n.T(i18n.MsgFileTaskList, "zh")
	default:
		return i18n.Tf(i18n.MsgFileGeneric, "zh", fileName)
	}
}

func normalizeDeliveryDocType(docType string) string {
	switch strings.ToLower(strings.TrimSpace(docType)) {
	case "requirements", "requirement", "requirements_doc":
		return "requirements"
	case "design", "tech_design", "technical_design":
		return "design"
	case "tasks", "task", "task_breakdown", "task_list", "task_plan":
		return "tasks"
	default:
		return ""
	}
}

// NOTE: thinkTagPattern and StripThinkingTags are defined in llm_helper.go
// within this same package. They are not redeclared here.

// rolePrefixRe matches hallucinated role prefixes that some LLMs produce
// when tool definitions (especially 25+ browser tools) are in context.
// The LLM confuses tool categories with chat roles and emits lines like
// "Browser: 伯伯，API 服务器资源状况如下：" in the middle or at the start
// of an otherwise normal response.
//
// Only "Browser:" and "Tool:" are matched — these are the observed
// hallucination patterns. "Assistant:"/"System:"/"User:" are intentionally
// excluded because they appear too often in legitimate LLM output (e.g.
// explaining chat roles, quoting API docs).
// Allows optional leading whitespace, Markdown block-level markers (>, -, *, digits),
// and an optional space before the colon.
// Also matches fullwidth colon (：U+FF1A) which Chinese LLMs sometimes produce.
var rolePrefixRe = regexp.MustCompile(`(?m)^[\s>*\-]*(?:\d+\.\s*)?(Browser|Tool)\s*(?::[ \t]?|：)`)

// StripRolePrefixHallucination removes hallucinated role-prefix lines from
// LLM output. Two cases:
//
//  1. Prefix at the very start of the text → strip the prefix token, keep
//     the rest (the content after "Browser: " is the actual response).
//  2. Prefix in the middle of the text → the content after the prefix is
//     almost always a duplicate of the preceding text. Truncate at the
//     prefix boundary to remove the duplicate.
//
// Code blocks (``` fenced) are excluded from matching to avoid false positives
// on lines like "Browser: connected" inside a code sample.
func StripRolePrefixHallucination(s string) string {
	if s == "" {
		return s
	}

	// Fast path: no known prefix present at all.
	// Check both ASCII colon (:) and fullwidth colon (：U+FF1A).
	if !strings.Contains(s, "Browser:") && !strings.Contains(s, "Tool:") &&
		!strings.Contains(s, "Browser：") && !strings.Contains(s, "Tool：") {
		return s
	}

	// Split into code-block-aware segments. We only process segments that
	// are outside fenced code blocks.
	type segment struct {
		text   string
		isCode bool
	}
	var segments []segment
	rest := s
	for {
		idx := strings.Index(rest, "```")
		if idx < 0 {
			segments = append(segments, segment{text: rest, isCode: false})
			break
		}
		if idx > 0 {
			segments = append(segments, segment{text: rest[:idx], isCode: false})
		}
		// Find closing ```.
		closeIdx := strings.Index(rest[idx+3:], "```")
		if closeIdx < 0 {
			// Unclosed code block — treat the rest as code.
			segments = append(segments, segment{text: rest[idx:], isCode: true})
			break
		}
		end := idx + 3 + closeIdx + 3
		segments = append(segments, segment{text: rest[idx:end], isCode: true})
		rest = rest[end:]
	}

	// Scan non-code segments for role prefix.
	for i, seg := range segments {
		if seg.isCode {
			continue
		}
		loc := rolePrefixRe.FindStringIndex(seg.text)
		if loc == nil {
			continue
		}

		// Compute absolute offset of the match in the original string.
		absOffset := 0
		for j := 0; j < i; j++ {
			absOffset += len(segments[j].text)
		}
		absOffset += loc[0]

		trimmedBefore := strings.TrimSpace(s[:absOffset])
		if trimmedBefore == "" {
			// Case 1: prefix at the start — strip the "Browser: " token.
			// Find the end of the matched prefix (e.g. "Browser: ").
			prefixEnd := absOffset + loc[1]
			return strings.TrimSpace(s[prefixEnd:])
		}
		// Case 2: prefix in the middle — truncate before it.
		return strings.TrimSpace(trimmedBefore)
	}

	return s
}

// StripRolePrefixHallucinationLeading is the reasoning-safe variant of
// StripRolePrefixHallucination: it applies only Case 1 (strip a role-prefix
// token at the very start of the text) and never performs Case 2's mid-text
// truncation. Model reasoning ("thinking") legitimately contains lines like
// "Tool: bash ..." when planning tool use, so truncating at the first such
// line would silently destroy most of the recorded reasoning_content.
func StripRolePrefixHallucinationLeading(s string) string {
	if s == "" {
		return s
	}
	loc := rolePrefixRe.FindStringIndex(s)
	if loc == nil {
		return s
	}
	// Only strip when nothing but whitespace/markdown markers precede the
	// match. Any real content before it (including an opening code fence)
	// means this is not a leading hallucinated prefix — leave it alone.
	if strings.TrimSpace(s[:loc[0]]) != "" {
		return s
	}
	return strings.TrimSpace(s[loc[1]:])
}

// ---------------------------------------------------------------------------
// Tool availability hallucination detection
// ---------------------------------------------------------------------------

// toolClaimPatterns extracts tool-name-like identifiers that the LLM claims
// are unavailable. Patterns use a generic [a-z][a-z0-9_]+ capture instead of
// hardcoded tool names — the actual verification is done against the real
// tool list passed to DetectToolAvailabilityHallucination.
var toolClaimPatterns = []*regexp.Regexp{
	// Chinese: 没有/不具备/无法使用 + identifier + 工具/命令/可用
	// Requires a tool-related suffix to avoid false positives like "没有找到 bash 脚本".
	regexp.MustCompile(`(?:没有|不具备|无法使用|不可用|没有找到|缺少)\s{0,5}([a-z][a-z0-9_]{1,30})\s{0,3}(?:工具|命令|可用)`),
	// Chinese: identifier + 工具 + 不可用/不存在/没有
	regexp.MustCompile(`([a-z][a-z0-9_]{1,30})\s{0,3}(?:工具|命令)\s{0,2}(?:不可用|不存在|没有|缺失|不在)`),
	// Chinese: 没有 X 和 Y 工具 (two identifiers joined by 和/以及/、)
	regexp.MustCompile(`没有\s{0,3}([a-z][a-z0-9_]{1,30})\s{0,3}(?:和|以及|、)\s{0,3}([a-z][a-z0-9_]{1,30})\s{0,3}(?:工具|命令)?(?:可用)?`),
	// English: don't have / do not have / unavailable + the? + identifier + tool?
	regexp.MustCompile(`(?i)(?:don'?t have|do not have|not have|unavailable|no access to)\s{1,10}(?:the\s+)?([a-z][a-z0-9_]{1,30})\s{0,3}(?:tool)?`),
}

// DetectToolAvailabilityHallucination checks if the LLM output claims a tool
// is unavailable, then verifies against the actual tool list sent to the LLM.
// Only returns a correction when the claimed tool IS in the actual list —
// meaning the LLM is lying about its capabilities.
//
// This is mechanism-level: no hardcoded tool name set. Any tool the LLM
// falsely claims is missing will be caught, whether it's bash, ssh, or a
// future tool not yet invented.
//
// actualTools is the tool definitions sent to the LLM in this iteration.
func DetectToolAvailabilityHallucination(text string, actualTools []map[string]interface{}) string {
	if text == "" || len(actualTools) == 0 {
		return ""
	}

	// Build set of tool names actually sent to the LLM.
	available := make(map[string]bool, len(actualTools))
	for _, t := range actualTools {
		if name := tool.ExtractToolName(t); name != "" {
			available[name] = true
		}
	}
	if len(available) == 0 {
		return ""
	}

	// Strip fenced code blocks to avoid false positives.
	stripped := StripCodeBlocks(text)
	if stripped == "" {
		return ""
	}

	// Extract identifiers the LLM claims are unavailable,
	// then verify each against the actual tool list.
	claimed := make(map[string]bool)
	for _, re := range toolClaimPatterns {
		for _, m := range re.FindAllStringSubmatch(stripped, 5) {
			for i := 1; i < len(m); i++ {
				name := m[i]
				if name != "" && available[name] {
					claimed[name] = true
				}
			}
		}
	}
	if len(claimed) == 0 {
		return ""
	}

	var tools []string
	for name := range claimed {
		tools = append(tools, name)
	}
	sort.Strings(tools)

	return fmt.Sprintf("[系统纠正] 你声称没有 %s 工具，但这些工具在你当前的工具列表中。"+
		"请直接使用它们完成任务。", strings.Join(tools, "、"))
}

// StripCodeBlocks removes ``` fenced code blocks from text, returning only
// the prose portions for hallucination scanning.
func StripCodeBlocks(s string) string {
	var b strings.Builder
	rest := s
	for {
		idx := strings.Index(rest, "```")
		if idx < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:idx])
		closeIdx := strings.Index(rest[idx+3:], "```")
		if closeIdx < 0 {
			break
		}
		rest = rest[idx+3+closeIdx+3:]
	}
	return b.String()
}
