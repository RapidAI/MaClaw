package agent

import (
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// HealProjectedToolCallArguments restores spilled parameter objects into
// function.arguments and moves each root spill footer onto the paired tool
// result. The footer is the read-back pointer. Leaving it inside
// function.arguments is what made the model replay a projection.
func HealProjectedToolCallArguments(history []ConversationEntry, repair func(string) (payload, spillID string, ok bool)) {
	if repair == nil || len(history) == 0 {
		return
	}
	notes := map[string]string{}
	for i := range history {
		updated, found, changed := healProjectedToolCalls(history[i].ToolCalls, repair)
		if changed {
			history[i].ToolCalls = updated
		}
		for id, spillID := range found {
			if footer := toolresult.ArgumentSpillFooter(spillID); footer != "" {
				notes[id] = footer
			}
		}
	}
	if len(notes) == 0 {
		return
	}
	for i := range history {
		if history[i].Role != "tool" {
			continue
		}
		note := notes[history[i].ToolCallID]
		if note == "" {
			continue
		}
		history[i].Content = toolresult.AppendSpillNote(entryContentString(history[i]), note)
	}
}

// RepairToolCallArguments rewrites a context projection stored in
// function.arguments back to the spilled parameter object. A value that is
// already tool parameters is left alone. repair reports ok only when it
// recovered a parameter object.
func RepairToolCallArguments(toolCalls interface{}, repair func(string) (string, bool)) interface{} {
	if repair == nil || toolCalls == nil {
		return toolCalls
	}
	switch calls := toolCalls.(type) {
	case []llm.ToolCall:
		out := append([]llm.ToolCall(nil), calls...)
		if !repairLLMToolCalls(out, repair) {
			return toolCalls
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(calls))
		changed := false
		for i, raw := range calls {
			next, one := repairOneToolCallArguments(raw, repair)
			out[i] = next
			if one {
				changed = true
			}
		}
		if !changed {
			return toolCalls
		}
		return out
	default:
		return toolCalls
	}
}

func repairLLMToolCalls(calls []llm.ToolCall, repair func(string) (string, bool)) bool {
	changed := false
	for i := range calls {
		next, ok := repair(calls[i].Function.Arguments)
		if !ok || next == "" || next == calls[i].Function.Arguments {
			continue
		}
		calls[i].Function.Arguments = next
		changed = true
	}
	return changed
}

func healProjectedToolCalls(toolCalls interface{}, repair func(string) (string, string, bool)) (interface{}, map[string]string, bool) {
	if repair == nil || toolCalls == nil {
		return toolCalls, nil, false
	}
	notes := map[string]string{}
	switch calls := toolCalls.(type) {
	case []llm.ToolCall:
		out := append([]llm.ToolCall(nil), calls...)
		changed := false
		for i := range out {
			payload, spillID, ok := repair(out[i].Function.Arguments)
			if !ok || payload == "" || payload == out[i].Function.Arguments {
				continue
			}
			out[i].Function.Arguments = payload
			changed = true
			if out[i].ID != "" && spillID != "" {
				notes[out[i].ID] = spillID
			}
		}
		if !changed {
			return toolCalls, nil, false
		}
		return out, notes, true
	case []interface{}:
		out := make([]interface{}, len(calls))
		changed := false
		for i, raw := range calls {
			next, spillID, id, one := healOneProjectedToolCall(raw, repair)
			out[i] = next
			if !one {
				continue
			}
			changed = true
			if id != "" && spillID != "" {
				notes[id] = spillID
			}
		}
		if !changed {
			return toolCalls, nil, false
		}
		return out, notes, true
	default:
		return toolCalls, nil, false
	}
}

func healOneProjectedToolCall(raw interface{}, repair func(string) (string, string, bool)) (interface{}, string, string, bool) {
	switch v := raw.(type) {
	case llm.ToolCall:
		payload, spillID, ok := repair(v.Function.Arguments)
		if !ok || payload == "" || payload == v.Function.Arguments {
			return raw, "", "", false
		}
		v.Function.Arguments = payload
		return v, spillID, v.ID, true
	case map[string]interface{}:
		id, _ := v["id"].(string)
		cp := make(map[string]interface{}, len(v))
		for k, val := range v {
			cp[k] = val
		}
		changed := false
		spillID := ""
		if fn, ok := cp["function"].(map[string]interface{}); ok {
			fnCopy := make(map[string]interface{}, len(fn))
			for k, val := range fn {
				fnCopy[k] = val
			}
			if args, _ := fnCopy["arguments"].(string); args != "" {
				if payload, idFound, ok := repair(args); ok && payload != "" && payload != args {
					fnCopy["arguments"] = payload
					spillID = idFound
					changed = true
				}
			}
			cp["function"] = fnCopy
		} else if args, _ := cp["arguments"].(string); args != "" {
			if payload, idFound, ok := repair(args); ok && payload != "" && payload != args {
				cp["arguments"] = payload
				spillID = idFound
				changed = true
			}
		}
		if !changed {
			return raw, "", "", false
		}
		return cp, spillID, id, true
	default:
		return raw, "", "", false
	}
}

func repairOneToolCallArguments(raw interface{}, repair func(string) (string, bool)) (interface{}, bool) {
	switch v := raw.(type) {
	case llm.ToolCall:
		next, ok := repair(v.Function.Arguments)
		if !ok || next == "" || next == v.Function.Arguments {
			return raw, false
		}
		v.Function.Arguments = next
		return v, true
	case map[string]interface{}:
		cp := make(map[string]interface{}, len(v))
		for k, val := range v {
			cp[k] = val
		}
		changed := false
		if fn, ok := cp["function"].(map[string]interface{}); ok {
			fnCopy := make(map[string]interface{}, len(fn))
			for k, val := range fn {
				fnCopy[k] = val
			}
			if args, _ := fnCopy["arguments"].(string); args != "" {
				if next, ok := repair(args); ok && next != "" && next != args {
					fnCopy["arguments"] = next
					changed = true
				}
			}
			cp["function"] = fnCopy
		} else if args, _ := cp["arguments"].(string); args != "" {
			if next, ok := repair(args); ok && next != "" && next != args {
				cp["arguments"] = next
				changed = true
			}
		}
		if !changed {
			return raw, false
		}
		return cp, true
	default:
		return raw, false
	}
}
