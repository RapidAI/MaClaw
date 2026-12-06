package agent

import (
	"encoding/json"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

// LoopInputBreakdown is an exclusive estimate of one model request's input.
// It is intentionally provider-independent: provider-reported usage remains the
// billing source of truth, while this split identifies where context is spent.
type LoopInputBreakdown struct {
	SystemPromptTokens   int `json:"system_prompt_tokens"`
	ToolDefinitionTokens int `json:"tool_definition_tokens"`
	HistoryTokens        int `json:"history_tokens"`
	ToolResultTokens     int `json:"tool_result_tokens"`
	TotalEstimatedTokens int `json:"total_estimated_tokens"`
	// Exclusive split of ToolDefinitionTokens by tool class (tool_category.go):
	// BuiltinToolTokens + MCPToolTokens + SkillToolTokens equals
	// ToolDefinitionTokens. Per-def estimates, so the sum stays additive.
	BuiltinToolTokens int `json:"builtin_tool_tokens,omitempty"`
	MCPToolTokens     int `json:"mcp_tool_tokens,omitempty"`
	SkillToolTokens   int `json:"skill_tool_tokens,omitempty"`
}

// LoopInputBreakdownObserver lets a host retain the per-request split alongside
// its existing turn telemetry without changing the model request or UI.
type LoopInputBreakdownObserver interface {
	OnLoopInputBreakdown(LoopInputBreakdown)
}

// EstimateLoopInputBreakdown classifies conversation messages into exclusive
// buckets. HistoryTokens contains user/assistant/other non-system messages.
func EstimateLoopInputBreakdown(conversation []interface{}, tools []map[string]interface{}) LoopInputBreakdown {
	var out LoopInputBreakdown
	for _, msg := range conversation {
		classifyLoopInputMessage(&out, msg)
	}
	out.ToolDefinitionTokens, out.BuiltinToolTokens, out.MCPToolTokens, out.SkillToolTokens = EstimateToolsTokensByCategory(tools)
	out.TotalEstimatedTokens = out.SystemPromptTokens + out.ToolDefinitionTokens + out.HistoryTokens + out.ToolResultTokens
	return out
}

// EstimateToolsTokensByCategory estimates tool-definition tokens per class.
// Like EstimateLoopInputBreakdown the buckets are exclusive: each definition
// is estimated alone, so the first return equals their sum.
func EstimateToolsTokensByCategory(tools []map[string]interface{}) (total, builtin, mcp, skill int) {
	for _, def := range tools {
		data, err := json.Marshal(def)
		if err != nil {
			continue
		}
		tokens := EstimateBytesToTokens(data)
		switch tool.ToolPromptNameCategory(tooldef.Name(def)) {
		case tool.ToolCategoryMCP:
			mcp += tokens
		case tool.ToolCategorySkill:
			skill += tokens
		default:
			builtin += tokens
		}
	}
	return builtin + mcp + skill, builtin, mcp, skill
}

func classifyLoopInputMessage(out *LoopInputBreakdown, msg interface{}) {
	if out == nil {
		return
	}
	role := MsgRole(msg)
	if role != "tool" {
		tokens := EstimateConversationTokens([]interface{}{msg})
		if role == "system" {
			out.SystemPromptTokens += tokens
		} else {
			out.HistoryTokens += tokens
		}
		return
	}

	// A tool message contains protocol/history envelope plus the actual tool
	// payload. Split them so the buckets remain mutually exclusive and their
	// sum still equals the exact estimate of the original message.
	whole := EstimateConversationTokens([]interface{}{msg})
	contentOnly := loopToolMessageContentOnly(msg)
	contentTokens := EstimateConversationTokens([]interface{}{contentOnly})
	if contentTokens > whole {
		contentTokens = whole
	}
	// Attribute all estimator interaction/JSON overhead to history. This keeps
	// the content bucket conservative while preserving exact additivity.
	out.ToolResultTokens += contentTokens
	out.HistoryTokens += whole - contentTokens
}

func loopToolMessageContentOnly(msg interface{}) interface{} {
	switch m := msg.(type) {
	case map[string]interface{}:
		return map[string]interface{}{"content": m["content"]}
	case map[string]string:
		return map[string]string{"content": m["content"]}
	default:
		return map[string]string{"content": ""}
	}
}

type loopInputBreakdownCounters struct {
	requests       atomic.Int64
	system         atomic.Int64
	tools          atomic.Int64
	history        atomic.Int64
	toolResults    atomic.Int64
	totalEstimated atomic.Int64
	builtinTools   atomic.Int64
	mcpTools       atomic.Int64
	skillTools     atomic.Int64
}

var globalLoopInputBreakdown loopInputBreakdownCounters

// LoopInputBreakdownStats is the process-local baseline used by diagnostics.
type LoopInputBreakdownStats struct {
	Requests             int64 `json:"requests"`
	SystemPromptTokens   int64 `json:"system_prompt_tokens"`
	ToolDefinitionTokens int64 `json:"tool_definition_tokens"`
	HistoryTokens        int64 `json:"history_tokens"`
	ToolResultTokens     int64 `json:"tool_result_tokens"`
	TotalEstimatedTokens int64 `json:"total_estimated_tokens"`
	BuiltinToolTokens    int64 `json:"builtin_tool_tokens"`
	MCPToolTokens        int64 `json:"mcp_tool_tokens"`
	SkillToolTokens      int64 `json:"skill_tool_tokens"`
}

// RecordLoopInputBreakdown records one request without retaining prompt text.
func RecordLoopInputBreakdown(b LoopInputBreakdown) {
	globalLoopInputBreakdown.requests.Add(1)
	globalLoopInputBreakdown.system.Add(int64(b.SystemPromptTokens))
	globalLoopInputBreakdown.tools.Add(int64(b.ToolDefinitionTokens))
	globalLoopInputBreakdown.history.Add(int64(b.HistoryTokens))
	globalLoopInputBreakdown.toolResults.Add(int64(b.ToolResultTokens))
	globalLoopInputBreakdown.totalEstimated.Add(int64(b.TotalEstimatedTokens))
	globalLoopInputBreakdown.builtinTools.Add(int64(b.BuiltinToolTokens))
	globalLoopInputBreakdown.mcpTools.Add(int64(b.MCPToolTokens))
	globalLoopInputBreakdown.skillTools.Add(int64(b.SkillToolTokens))
}

// CurrentLoopInputBreakdownStats returns a race-safe process-local snapshot.
func CurrentLoopInputBreakdownStats() LoopInputBreakdownStats {
	return LoopInputBreakdownStats{
		Requests:             globalLoopInputBreakdown.requests.Load(),
		SystemPromptTokens:   globalLoopInputBreakdown.system.Load(),
		ToolDefinitionTokens: globalLoopInputBreakdown.tools.Load(),
		HistoryTokens:        globalLoopInputBreakdown.history.Load(),
		ToolResultTokens:     globalLoopInputBreakdown.toolResults.Load(),
		TotalEstimatedTokens: globalLoopInputBreakdown.totalEstimated.Load(),
		BuiltinToolTokens:    globalLoopInputBreakdown.builtinTools.Load(),
		MCPToolTokens:        globalLoopInputBreakdown.mcpTools.Load(),
		SkillToolTokens:      globalLoopInputBreakdown.skillTools.Load(),
	}
}

// observeLoopInputBreakdown records one request's split and returns it so the
// caller (the outbound-context reporter) can reuse the same tool-definition
// estimate instead of re-marshalling the whole list with slightly different
// JSON separator accounting.
func observeLoopInputBreakdown(cb LoopCallbacks, conversation []interface{}, tools []map[string]interface{}) LoopInputBreakdown {
	breakdown := EstimateLoopInputBreakdown(conversation, tools)
	RecordLoopInputBreakdown(breakdown)
	if observer, ok := cb.(LoopInputBreakdownObserver); ok {
		observer.OnLoopInputBreakdown(breakdown)
	}
	return breakdown
}
