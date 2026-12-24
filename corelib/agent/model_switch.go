package agent

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// sanitizeConversationForModelSwitch removes provider-bound reasoning and
// signature artifacts from prior assistant turns before sending the
// conversation to a newly switched model.
//
// Specifically:
//   - Drops top-level thought_signature (Anthropic/Google cryptographic signature
//     bound to the originating model/provider; replaying it to a different model
//     triggers HTTP 400 Invalid Signature).
//   - Resets non-empty reasoning_content to "" (clears the previous model's
//     private chain-of-thought while preserving the empty string key required
//     by DeepSeek V4+ thinking-mode relays).
//   - Drops Anthropic "thinking" / "redacted_thinking" blocks inside structured
//     content arrays.
//   - Clears per-tool-call thought_signature and Google metadata
//     (function_call_id and thought_signature under extra_content.google) from
//     tool_calls.
//
// Non-assistant messages and already-clean messages are returned untouched
// without extra allocations.
func sanitizeConversationForModelSwitch(conversation []interface{}) []interface{} {
	if len(conversation) == 0 {
		return conversation
	}
	var out []interface{}
	for i, raw := range conversation {
		msg, ok := raw.(map[string]interface{})
		if !ok || msg == nil {
			if out != nil {
				out[i] = raw
			}
			continue
		}
		role, _ := msg["role"].(string)
		if !strings.EqualFold(strings.TrimSpace(role), "assistant") {
			if out != nil {
				out[i] = raw
			}
			continue
		}
		cleaned, changed := sanitizeAssistantMessageForModelSwitch(msg)
		if !changed {
			if out != nil {
				out[i] = raw
			}
			continue
		}
		if out == nil {
			out = make([]interface{}, len(conversation))
			copy(out[:i], conversation[:i])
		}
		out[i] = cleaned
	}
	if out == nil {
		return conversation
	}
	return out
}

func sanitizeAssistantMessageForModelSwitch(msg map[string]interface{}) (map[string]interface{}, bool) {
	_, hasTopSig := msg["thought_signature"]
	reasoning, hasReasoning := msg["reasoning_content"].(string)
	needsReasoningClear := hasReasoning && reasoning != ""

	cleanedContent, contentChanged := sanitizeContentForModelSwitch(msg["content"])
	cleanedToolCalls, toolCallsChanged := sanitizeToolCallsForModelSwitch(msg["tool_calls"])

	if !hasTopSig && !needsReasoningClear && !contentChanged && !toolCallsChanged {
		return msg, false
	}

	cloned := make(map[string]interface{}, len(msg))
	for k, v := range msg {
		if k == "thought_signature" {
			continue
		}
		cloned[k] = v
	}
	if needsReasoningClear {
		cloned["reasoning_content"] = ""
	}
	if contentChanged {
		cloned["content"] = cleanedContent
	}
	if toolCallsChanged {
		cloned["tool_calls"] = cleanedToolCalls
	}
	return cloned, true
}

func sanitizeContentForModelSwitch(raw interface{}) (interface{}, bool) {
	switch blocks := raw.(type) {
	case []interface{}:
		if len(blocks) == 0 {
			return raw, false
		}
		changed := false
		kept := make([]interface{}, 0, len(blocks))
		for _, item := range blocks {
			if isThinkingContentBlock(item) {
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		if !changed {
			return raw, false
		}
		if len(kept) == 0 {
			return "", true
		}
		return kept, true
	case []map[string]interface{}:
		if len(blocks) == 0 {
			return raw, false
		}
		changed := false
		kept := make([]map[string]interface{}, 0, len(blocks))
		for _, item := range blocks {
			if isThinkingContentBlock(item) {
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		if !changed {
			return raw, false
		}
		if len(kept) == 0 {
			return "", true
		}
		return kept, true
	default:
		return raw, false
	}
}

func isThinkingContentBlock(item interface{}) bool {
	m, ok := item.(map[string]interface{})
	if !ok || m == nil {
		return false
	}
	t, _ := m["type"].(string)
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "thinking" || t == "redacted_thinking"
}

func sanitizeToolCallsForModelSwitch(raw interface{}) (interface{}, bool) {
	switch calls := raw.(type) {
	case []llm.ToolCall:
		if len(calls) == 0 {
			return raw, false
		}
		changed := false
		for _, tc := range calls {
			if strings.TrimSpace(tc.ThoughtSignature) != "" || strings.TrimSpace(tc.GoogleFunctionCallID) != "" {
				changed = true
				break
			}
		}
		if !changed {
			return raw, false
		}
		cloned := make([]llm.ToolCall, len(calls))
		for i, tc := range calls {
			tc.ThoughtSignature = ""
			tc.GoogleFunctionCallID = ""
			cloned[i] = tc
		}
		return cloned, true
	case []map[string]interface{}:
		if len(calls) == 0 {
			return raw, false
		}
		var out []map[string]interface{}
		for i, m := range calls {
			if m == nil {
				if out != nil {
					out[i] = nil
				}
				continue
			}
			cleaned, changed := sanitizeToolCallMapForModelSwitch(m)
			if !changed {
				if out != nil {
					out[i] = m
				}
				continue
			}
			if out == nil {
				out = make([]map[string]interface{}, len(calls))
				copy(out[:i], calls[:i])
			}
			out[i] = cleaned
		}
		if out == nil {
			return raw, false
		}
		return out, true
	case []interface{}:
		if len(calls) == 0 {
			return raw, false
		}
		var out []interface{}
		for i, item := range calls {
			m, ok := item.(map[string]interface{})
			if !ok || m == nil {
				if out != nil {
					out[i] = item
				}
				continue
			}
			cleaned, changed := sanitizeToolCallMapForModelSwitch(m)
			if !changed {
				if out != nil {
					out[i] = item
				}
				continue
			}
			if out == nil {
				out = make([]interface{}, len(calls))
				copy(out[:i], calls[:i])
			}
			out[i] = cleaned
		}
		if out == nil {
			return raw, false
		}
		return out, true
	default:
		return raw, false
	}
}

func sanitizeToolCallMapForModelSwitch(m map[string]interface{}) (map[string]interface{}, bool) {
	_, hasSig := m["thought_signature"]
	_, hasGoogleCallID := m["google_function_call_id"]
	extra, extraChanged := sanitizeToolCallExtraContentForModelSwitch(m["extra_content"])
	if !hasSig && !hasGoogleCallID && !extraChanged {
		return m, false
	}
	cloned := make(map[string]interface{}, len(m))
	for k, v := range m {
		if k == "thought_signature" || k == "google_function_call_id" {
			continue
		}
		cloned[k] = v
	}
	if extraChanged {
		if extra == nil {
			delete(cloned, "extra_content")
		} else {
			cloned["extra_content"] = extra
		}
	}
	return cloned, true
}

func sanitizeToolCallExtraContentForModelSwitch(raw interface{}) (interface{}, bool) {
	extra, ok := raw.(map[string]interface{})
	if !ok || extra == nil {
		return raw, false
	}
	googleRaw, hasGoogle := extra["google"]
	if !hasGoogle {
		return raw, false
	}
	googleMap, ok := googleRaw.(map[string]interface{})
	if !ok || googleMap == nil {
		return raw, false
	}
	_, hasCallID := googleMap["function_call_id"]
	_, hasThoughtSig := googleMap["thought_signature"]
	if !hasCallID && !hasThoughtSig {
		return raw, false
	}
	newGoogle := make(map[string]interface{}, len(googleMap))
	for k, v := range googleMap {
		if k == "function_call_id" || k == "thought_signature" {
			continue
		}
		newGoogle[k] = v
	}
	newExtra := make(map[string]interface{}, len(extra))
	for k, v := range extra {
		if k == "google" {
			continue
		}
		newExtra[k] = v
	}
	if len(newGoogle) > 0 {
		newExtra["google"] = newGoogle
	}
	if len(newExtra) == 0 {
		return nil, true
	}
	return newExtra, true
}
