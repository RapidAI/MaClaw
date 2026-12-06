package guiapp

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

// argumentSpillNotes holds the tool-result note for an oversized argument
// body, keyed by tool-call id. The note is not the call's arguments.
type argumentSpillNotes struct {
	mu    sync.Mutex
	notes map[string]string
}

func (n *argumentSpillNotes) remember(id, note string) {
	if n == nil || id == "" || note == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.notes == nil {
		n.notes = map[string]string{}
	}
	n.notes[id] = note
}

func (n *argumentSpillNotes) get(id string) string {
	if n == nil || id == "" {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.notes[id]
}

// noteSpilledCodingToolResult remembers that this turn spilled a full tool
// result. The next model request lists read_tool_result so the omitted middle
// can be paged. The static coding inventory stays unchanged until a spill
// actually happens.
func noteSpilledCodingToolResult(flag *atomic.Bool, preview string) {
	if flag != nil && strings.Contains(preview, toolresult.HandleFooterMarker) {
		flag.Store(true)
	}
}

func appendSpilledToolResultReader(tools []map[string]interface{}, needed bool) []map[string]interface{} {
	if !needed {
		return tools
	}
	for _, def := range tools {
		if extractToolName(def) == "read_tool_result" {
			return tools
		}
	}
	return append(tools, toolDefFromCore("read_tool_result", "", nil))
}

func codingReadToolResultExecution(handler *IMMessageHandler, argsJSON string) agent.ToolExecutionResult {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(argsJSON)), &args); err != nil || args == nil {
		args = map[string]interface{}{}
	}
	// The spill is stored under the runtime owner. A model-supplied session
	// key or path must not read another conversation's handle.
	delete(args, "path")
	if handler != nil {
		if owner := strings.TrimSpace(handler.currentRuntimeOrLegacyPolicyOwnerID()); owner != "" {
			args["session_key"] = owner
		}
	}
	text := agent.ToolReadToolResult(args)
	outcome := agent.ToolExecutionOutcomeOK
	if strings.HasPrefix(strings.TrimSpace(text), "error:") {
		outcome = agent.ToolExecutionOutcomeError
	}
	return agent.ToolExecutionResult{Result: text, Outcome: outcome}
}
