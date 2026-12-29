package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MicroCompactedToolPrefix marks a historical large tool output that was
// folded in place during Stage 1 micro-compaction while preserving the
// assistant reasoning, tool_calls skeleton, and tool_call_id pairing.
const MicroCompactedToolPrefix = "[micro-compacted "

const (
	defaultMicroCompactKeepGroups      = 6
	defaultMicroCompactMinPayloadBytes = 1024
	// DefaultMicroCompactThresholdPct is the Stage 1 high-water mark for
	// CheckpointConversation (below Stage 2's 70% full checkpoint trigger).
	DefaultMicroCompactThresholdPct = 55
	// DefaultMicroCompactTriggerTokenCap caps Stage 1 triggering on huge
	// windows so stale file/bash dumps are batch-folded before Stage 2 fires.
	DefaultMicroCompactTriggerTokenCap = 56_000
)

// FoldToolOutputsOptions configures Stage 1 batch micro-compaction of older
// large tool outputs (read_file, bash, grep, web_fetch, knowledge_search, etc.).
type FoldToolOutputsOptions struct {
	// KeepRecentGroups preserves the last K assistant/tool message groups in
	// full. Defaults to 6 when <= 0.
	KeepRecentGroups int
	// MinPayloadBytes is the minimum byte length of a tool output before it is
	// eligible for in-place folding. Defaults to 1024 when <= 0.
	MinPayloadBytes int
}

// MicroCompactThresholdExceeded reports whether the conversation has crossed
// the Stage 1 high-water mark for batch tool-output folding.
func MicroCompactThresholdExceeded(beforeTokens, systemTokens, budget, triggerPct, triggerCap int) bool {
	if budget <= 0 || beforeTokens <= 0 {
		return false
	}
	if triggerPct <= 0 || triggerPct > 100 {
		triggerPct = DefaultMicroCompactThresholdPct
	}
	if triggerCap <= 0 {
		triggerCap = DefaultMicroCompactTriggerTokenCap
	}
	pctThreshold := budget * triggerPct / 100
	threshold := pctThreshold
	if threshold > triggerCap {
		// Keep headroom above large system prompts so micro-compaction does
		// not thrash on every turn.
		minWithSystem := systemTokens + 16_000
		if minWithSystem > triggerCap {
			threshold = minWithSystem
		} else {
			threshold = triggerCap
		}
		if threshold > pctThreshold {
			threshold = pctThreshold
		}
	}
	return beforeTokens >= threshold
}

// FoldOldToolOutputs replaces older large prunable tool outputs in msgs with
// compact metadata stubs while keeping the last KeepRecentGroups groups in
// full, preserving all assistant messages (content, tool_calls,
// reasoning_content) and tool_call_id pairings intact.
//
// It is strictly idempotent and returns (msgs, false) when nothing changed.
func FoldOldToolOutputs(msgs []interface{}, opts FoldToolOutputsOptions) ([]interface{}, bool) {
	if len(msgs) <= 3 {
		return msgs, false
	}
	keepGroups := opts.KeepRecentGroups
	if keepGroups <= 0 {
		keepGroups = defaultMicroCompactKeepGroups
	}
	minBytes := opts.MinPayloadBytes
	if minBytes <= 0 {
		minBytes = defaultMicroCompactMinPayloadBytes
	}

	// Determine the protected tail boundary by counting assistant turns from
	// the end so recent tool outputs remain verbatim.
	cutoff := microCompactCutoffIndex(msgs, keepGroups)
	if cutoff <= 1 {
		return msgs, false
	}

	// Map tool_call_id -> (name, keyArg) from assistant messages.
	callNames := make(map[string]string)
	callArgs := make(map[string]string)
	for i := 0; i < cutoff; i++ {
		if MsgRole(msgs[i]) == "assistant" && MsgHasToolCalls(msgs[i]) {
			for id, name := range toolCallNamesFromMessage(msgs[i]) {
				callNames[id] = name
			}
			for id, arg := range toolCallKeyArgsFromMessage(msgs[i]) {
				callArgs[id] = arg
			}
		}
	}

	var out []interface{}
	changed := false
	for i := 1; i < cutoff; i++ {
		if MsgRole(msgs[i]) != "tool" {
			continue
		}
		_, content := ExtractRoleContent(msgs[i])
		if len(content) < minBytes || isAlreadyMicroCompacted(content) {
			continue
		}
		id := checkpointToolMessageID(msgs[i])
		toolName := strings.ToLower(strings.TrimSpace(callNames[id]))
		if !isPrunableToolOutputName(toolName) {
			continue
		}
		// Never fold opaque/multimodal content blocks.
		if MessageContainsOpaque(msgs[i]) {
			continue
		}
		stub := buildMicroCompactedToolStub(toolName, callArgs[id], content)
		if len(stub) >= len(content) {
			continue
		}
		if out == nil {
			out = append([]interface{}(nil), msgs...)
		}
		out[i] = replaceMessageContent(out[i], stub)
		changed = true
	}
	if !changed {
		return msgs, false
	}
	return out, true
}

// FoldOldToolOutputEntries is the ConversationEntry counterpart of
// FoldOldToolOutputs for persistence and checkpoint reload paths.
func FoldOldToolOutputEntries(entries []ConversationEntry, opts FoldToolOutputsOptions) ([]ConversationEntry, bool) {
	if len(entries) <= 3 {
		return entries, false
	}
	keepGroups := opts.KeepRecentGroups
	if keepGroups <= 0 {
		keepGroups = defaultMicroCompactKeepGroups
	}
	minBytes := opts.MinPayloadBytes
	if minBytes <= 0 {
		minBytes = defaultMicroCompactMinPayloadBytes
	}

	groups := BuildEntryGroups(entries)
	if len(groups) <= keepGroups {
		return entries, false
	}
	cutoff := groups[len(groups)-keepGroups].Start
	if cutoff <= 0 {
		return entries, false
	}

	callNames := make(map[string]string)
	callArgs := make(map[string]string)
	for i := 0; i < cutoff; i++ {
		if entries[i].Role == "assistant" && entries[i].ToolCalls != nil {
			msg := entries[i].ToMessage()
			for id, name := range toolCallNamesFromMessage(msg) {
				callNames[id] = name
			}
			for id, arg := range toolCallKeyArgsFromMessage(msg) {
				callArgs[id] = arg
			}
		}
	}

	var out []ConversationEntry
	changed := false
	for i := 0; i < cutoff; i++ {
		if entries[i].Role != "tool" {
			continue
		}
		content, ok := entries[i].Content.(string)
		if !ok || len(content) < minBytes || isAlreadyMicroCompacted(content) {
			continue
		}
		toolName := strings.ToLower(strings.TrimSpace(entries[i].ToolName))
		if toolName == "" {
			toolName = strings.ToLower(strings.TrimSpace(callNames[entries[i].ToolCallID]))
		}
		if !isPrunableToolOutputName(toolName) {
			continue
		}
		stub := buildMicroCompactedToolStub(toolName, callArgs[entries[i].ToolCallID], content)
		if len(stub) >= len(content) {
			continue
		}
		if out == nil {
			out = append([]ConversationEntry(nil), entries...)
		}
		out[i].Content = stub
		// Clear node ID so persisted SQLite rows are not overwritten in place
		// with a folded stub when full transcripts are kept separately.
		out[i].ID = ""
		out[i].ParentID = ""
		changed = true
	}
	if !changed {
		return entries, false
	}
	return out, true
}

func microCompactCutoffIndex(msgs []interface{}, keepGroups int) int {
	turns := 0
	for i := len(msgs) - 1; i >= 1; i-- {
		if MsgRole(msgs[i]) == "assistant" {
			turns++
			if turns >= keepGroups {
				return i
			}
		}
	}
	return 0
}

func isAlreadyMicroCompacted(content string) bool {
	trimmed := strings.TrimSpace(content)
	return strings.HasPrefix(trimmed, MicroCompactedToolPrefix) ||
		strings.HasPrefix(trimmed, ComputerObserveFingerprintPrefix) ||
		strings.HasPrefix(trimmed, "[browser observe fingerprint]")
}

func isPrunableToolOutputName(name string) bool {
	switch name {
	case "read_file", "file_read", "fileread", "read_files",
		"grep", "search_files", "find_files", "list_directory", "code_navigation",
		"bash", "run_terminal_command", "get_session_output",
		"web_fetch", "web_search",
		"knowledge_search", "semantic_read_trusted_knowledge", "coding_knowledge_search",
		"office", "read_document", "read_pdf", "read_docx", "read_excel", "read_pptx",
		"read_tool_result":
		return true
	default:
		return strings.HasPrefix(name, "ssh")
	}
}

func buildMicroCompactedToolStub(toolName, keyArg, content string) string {
	if toolName == "" {
		toolName = "tool"
	}
	var parts []string
	if keyArg != "" {
		parts = append(parts, keyArg)
	}
	parts = append(parts, fmt.Sprintf("%dB cleared", len(content)))
	if handleID := extractToolResultHandleID(content); handleID != "" {
		parts = append(parts, "handle="+handleID)
	}

	var b strings.Builder
	b.WriteString(MicroCompactedToolPrefix)
	b.WriteString(toolName)
	b.WriteString(": ")
	b.WriteString(strings.Join(parts, "; "))
	b.WriteString("]")

	// For shell/terminal tools, retain the last 2 short non-empty lines so
	// exit codes and final error lines stay visible without re-running.
	if toolName == "bash" || toolName == "run_terminal_command" || toolName == "get_session_output" || strings.HasPrefix(toolName, "ssh") {
		if tail := lastNonEmptyLines(content, 2, 160); tail != "" {
			b.WriteString("\ntail: ")
			b.WriteString(tail)
		}
	}
	return b.String()
}

func extractToolResultHandleID(content string) string {
	idx := strings.Index(content, "[tool_result_handle]")
	if idx < 0 {
		return ""
	}
	rest := content[idx:]
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "id:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		}
	}
	return ""
}

func lastNonEmptyLines(content string, maxLines, maxRunesPerLine int) string {
	if idx := strings.Index(content, "\n[tool_result_handle]"); idx >= 0 {
		content = content[:idx]
	}
	lines := strings.Split(content, "\n")
	picked := make([]string, 0, maxLines)
	for i := len(lines) - 1; i >= 0 && len(picked) < maxLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > maxRunesPerLine {
			line = string(runes[:maxRunesPerLine]) + "..."
		}
		picked = append(picked, line)
	}
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	return strings.Join(picked, " | ")
}

func toolCallKeyArgsFromMessage(message interface{}) map[string]string {
	mm, ok := message.(map[string]interface{})
	if !ok {
		return nil
	}
	rawCalls, ok := mm["tool_calls"]
	if !ok || rawCalls == nil {
		return nil
	}
	data, err := json.Marshal(rawCalls)
	if err != nil {
		return nil
	}
	var calls []map[string]interface{}
	if json.Unmarshal(data, &calls) != nil {
		return nil
	}
	out := make(map[string]string, len(calls))
	for _, call := range calls {
		id, _ := call["id"].(string)
		if id == "" {
			continue
		}
		var argsStr string
		if fn, ok := call["function"].(map[string]interface{}); ok {
			argsStr, _ = fn["arguments"].(string)
		}
		if argsStr == "" {
			continue
		}
		var args map[string]interface{}
		if json.Unmarshal([]byte(argsStr), &args) != nil {
			continue
		}
		for _, k := range []string{"path", "file_path", "command", "url", "query"} {
			if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
				v = strings.TrimSpace(v)
				runes := []rune(v)
				if len(runes) > 80 {
					v = string(runes[:80]) + "..."
				}
				out[id] = k + "=" + v
				break
			}
		}
	}
	return out
}
