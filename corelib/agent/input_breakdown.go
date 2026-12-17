package agent

import (
	"encoding/json"
	"strconv"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib"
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
		tokens := estimateJSONValueTokens(def)
		if tokens <= 0 {
			continue
		}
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

// jsonTokenCounter walks JSON-shaped tool definitions without allocating a
// serialized copy just to count bytes. Tool schemas can be large and are
// estimated on every model iteration for diagnostics.
type jsonTokenCounter struct {
	ascii int
	cjk   int
}

func (c *jsonTokenCounter) addASCII(n int) {
	if n > 0 {
		c.ascii += n
	}
}

func (c *jsonTokenCounter) addText(text string) {
	for _, r := range text {
		if corelib.IsCJKRune(r) {
			c.cjk++
			continue
		}
		c.ascii++
	}
}

func (c *jsonTokenCounter) tokens() int {
	return (c.ascii+3)/4 + (c.cjk*2+2)/3
}

func estimateJSONValueTokens(value interface{}) int {
	var counter jsonTokenCounter
	walkJSONValueTokens(&counter, value)
	return counter.tokens()
}

func walkJSONValueTokens(counter *jsonTokenCounter, value interface{}) {
	if counter == nil {
		return
	}
	switch v := value.(type) {
	case nil:
		counter.addASCII(4)
	case string:
		counter.addASCII(2)
		counter.addText(v)
	case json.Number:
		counter.addText(string(v))
	case bool:
		if v {
			counter.addASCII(4)
		} else {
			counter.addASCII(5)
		}
	case int:
		walkJSONIntTokens(counter, int64(v))
	case int8:
		walkJSONIntTokens(counter, int64(v))
	case int16:
		walkJSONIntTokens(counter, int64(v))
	case int32:
		walkJSONIntTokens(counter, int64(v))
	case int64:
		walkJSONIntTokens(counter, v)
	case uint:
		walkJSONUintTokens(counter, uint64(v))
	case uint8:
		walkJSONUintTokens(counter, uint64(v))
	case uint16:
		walkJSONUintTokens(counter, uint64(v))
	case uint32:
		walkJSONUintTokens(counter, uint64(v))
	case uint64:
		walkJSONUintTokens(counter, v)
	case float32:
		var buf [32]byte
		counter.addASCII(len(strconv.AppendFloat(buf[:0], float64(v), 'g', -1, 32)))
	case float64:
		var buf [32]byte
		counter.addASCII(len(strconv.AppendFloat(buf[:0], v, 'g', -1, 64)))
	case map[string]interface{}:
		counter.addASCII(2)
		for key, nested := range v {
			counter.addASCII(3)
			counter.addText(key)
			walkJSONValueTokens(counter, nested)
			counter.addASCII(1)
		}
	case map[string]string:
		counter.addASCII(2)
		for key, nested := range v {
			counter.addASCII(3)
			counter.addText(key)
			counter.addASCII(2)
			counter.addText(nested)
			counter.addASCII(1)
		}
	case []interface{}:
		counter.addASCII(2)
		for _, nested := range v {
			walkJSONValueTokens(counter, nested)
			counter.addASCII(1)
		}
	case []string:
		counter.addASCII(2)
		for _, nested := range v {
			counter.addASCII(3)
			counter.addText(nested)
			counter.addASCII(1)
		}
	case []map[string]interface{}:
		counter.addASCII(2)
		for _, nested := range v {
			walkJSONValueTokens(counter, nested)
			counter.addASCII(1)
		}
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return
		}
		counter.addText(string(data))
	}
}

func walkJSONIntTokens(counter *jsonTokenCounter, value int64) {
	var buf [24]byte
	counter.addASCII(len(strconv.AppendInt(buf[:0], value, 10)))
}

func walkJSONUintTokens(counter *jsonTokenCounter, value uint64) {
	var buf [24]byte
	counter.addASCII(len(strconv.AppendUint(buf[:0], value, 10)))
}

func classifyLoopInputMessage(out *LoopInputBreakdown, msg interface{}) {
	if out == nil {
		return
	}
	role := MsgRole(msg)
	if role != "tool" {
		tokens := estimateLoopMessageTokens(msg)
		if role == "system" {
			out.SystemPromptTokens += tokens
		} else {
			out.HistoryTokens += tokens
		}
		return
	}

	// A tool message contains protocol/history envelope plus the actual tool
	// payload. Split them so the buckets remain mutually exclusive and their
	// sum still equals the estimate of the original message. Estimate bodies by
	// length instead of JSON-encoding every large tool result for diagnostics.
	whole := estimateLoopMessageTokens(msg)
	contentOnly := loopToolMessageContentOnly(msg)
	contentTokens := estimateLoopMessageTokens(contentOnly)
	if contentTokens > whole {
		contentTokens = whole
	}
	// Attribute all estimator interaction/JSON overhead to history. This keeps
	// the content bucket conservative while preserving exact additivity.
	out.ToolResultTokens += contentTokens
	out.HistoryTokens += whole - contentTokens
}

// estimateLoopMessageTokens reuses the allocation-free message estimator and
// adds a small JSON-envelope allowance for braces, quotes, commas and keys, so
// diagnostics stay close to the old json.Marshal-based estimate without
// copying multi-megabyte tool results on every model iteration.
func estimateLoopMessageTokens(msg interface{}) int {
	n := EstimateMessageTokens(msg) + estimateLoopMessageEnvelopeTokens(msg)
	return n
}

func estimateLoopMessageEnvelopeTokens(msg interface{}) int {
	fields := 0
	switch m := msg.(type) {
	case map[string]string:
		fields = len(m)
	case map[string]interface{}:
		fields = len(m)
	default:
		return 0
	}
	if fields <= 0 {
		return 0
	}
	// EstimateTextTokens on ASCII counts four bytes per token; each key adds
	// quotes/colon/comma plus its own bytes, approximated as 4 bytes per field
	// plus the two outer braces.
	asciiChars := fields*4 + 6
	return (asciiChars + 3) / 4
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
