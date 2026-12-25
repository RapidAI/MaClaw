package guiapp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const acpToolCallOpenTag = "<tool_call>"
const acpToolCallCloseTag = "</tool_call>"

var acpToolCallBlockRe = regexp.MustCompile(`(?s)<tool_call>\s*(\{.*?\})\s*</tool_call>`)

// formatToolsForACPCLI serializes OpenAI function-calling tool definitions into
// a concise prompt block so local ACP/CLI models can invoke MaClaw's tools
// (such as web_search, read_file, generate_pdf, bash, etc.) natively.
func formatToolsForACPCLI(tools []map[string]interface{}) string {
	if len(tools) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Available Tools\n")
	b.WriteString("You can invoke the host's tools to fulfill the user's request.\n")
	b.WriteString("When you need to call a tool, output one or more blocks in EXACTLY this format:\n")
	b.WriteString("<tool_call>{\"name\":\"<tool_name>\",\"arguments\":{...}}</tool_call>\n")
	b.WriteString("Rules:\n")
	b.WriteString("- Use valid JSON inside <tool_call>...</tool_call>.\n")
	b.WriteString("- Only use tool names listed below. Do NOT claim you lack tools if a relevant tool is listed.\n")
	b.WriteString("- Wait for tool results before writing the final answer.\n\n")

	for _, t := range tools {
		fn, _ := t["function"].(map[string]interface{})
		if fn == nil {
			fn = t
		}
		name, _ := fn["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		desc, _ := fn["description"].(string)
		desc = strings.Join(strings.Fields(strings.TrimSpace(desc)), " ")
		if len(desc) > 240 {
			desc = desc[:240] + "…"
		}
		b.WriteString("- ")
		b.WriteString(name)
		if desc != "" {
			b.WriteString(": ")
			b.WriteString(desc)
		}
		if params := fn["parameters"]; params != nil {
			if raw, err := json.Marshal(params); err == nil && len(raw) > 0 && string(raw) != "null" {
				b.WriteString("\n  parameters: ")
				b.Write(raw)
			}
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

// parseACPToolCalls extracts <tool_call>{...}</tool_call> blocks into standard
// llm.ToolCall entries and returns the cleaned assistant text with those blocks
// removed. If no valid tool call is found, the original text is returned intact.
func parseACPToolCalls(text string, allowedTools []map[string]interface{}) (cleaned string, calls []llm.ToolCall) {
	if !strings.Contains(text, acpToolCallOpenTag) {
		return text, nil
	}
	allowed := map[string]bool{}
	for _, t := range allowedTools {
		fn, _ := t["function"].(map[string]interface{})
		if fn == nil {
			fn = t
		}
		if name, _ := fn["name"].(string); strings.TrimSpace(name) != "" {
			allowed[strings.TrimSpace(name)] = true
		}
	}

	idx := 0
	cleaned = acpToolCallBlockRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := acpToolCallBlockRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		var payload struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal([]byte(sub[1]), &payload); err != nil {
			return match
		}
		name := strings.TrimSpace(payload.Name)
		if name == "" {
			return match
		}
		if len(allowed) > 0 && !allowed[name] {
			return match
		}
		argsStr := strings.TrimSpace(string(payload.Arguments))
		if argsStr == "" || argsStr == "null" {
			argsStr = "{}"
		}
		idx++
		calls = append(calls, llm.ToolCall{
			ID:   fmt.Sprintf("acp_call_%d", idx),
			Type: "function",
			Function: llm.ToolCallFunction{
				Name:      name,
				Arguments: argsStr,
			},
		})
		return ""
	})
	if len(calls) == 0 {
		return text, nil
	}
	return strings.TrimSpace(cleaned), calls
}

// acpToolStreamFilter suppresses live streaming once `<tool_call>` begins so
// raw JSON tool invocations do not flash in the chat bubble while normal prose
// still streams token-by-token.
type acpToolStreamFilter struct {
	downstream llm.TokenCallback
	pending    string
	suppressed bool
}

func newACPToolStreamFilter(downstream llm.TokenCallback, hasTools bool) (llm.TokenCallback, func()) {
	if downstream == nil || !hasTools {
		return downstream, func() {}
	}
	f := &acpToolStreamFilter{downstream: downstream}
	return f.Write, f.Flush
}

func (f *acpToolStreamFilter) Flush() {
	if f.suppressed || f.pending == "" {
		return
	}
	f.downstream(f.pending)
	f.pending = ""
}

func (f *acpToolStreamFilter) Write(delta string) {
	if f.suppressed || delta == "" {
		return
	}
	combined := f.pending + delta
	if idx := strings.Index(combined, acpToolCallOpenTag); idx >= 0 {
		if idx > 0 {
			f.downstream(combined[:idx])
		}
		f.pending = ""
		f.suppressed = true
		return
	}
	// Hold back a short suffix only if it could be the start of "<tool_call>".
	hold := 0
	maxHold := len(acpToolCallOpenTag) - 1
	if maxHold > len(combined) {
		maxHold = len(combined)
	}
	for k := maxHold; k > 0; k-- {
		if strings.HasPrefix(acpToolCallOpenTag, combined[len(combined)-k:]) {
			hold = k
			break
		}
	}
	emitLen := len(combined) - hold
	if emitLen > 0 {
		f.downstream(combined[:emitLen])
	}
	f.pending = combined[emitLen:]
}
