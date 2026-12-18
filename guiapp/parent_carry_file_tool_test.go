package guiapp

import (
	"strings"
	"testing"
)

func newParentCarryFileToolTestHandler() *IMMessageHandler {
	h := &IMMessageHandler{registry: NewToolRegistry()}
	registerBuiltinTools(h.registry, h)
	h.toolBuilder = NewDynamicToolBuilder(h.registry)
	return h
}

func parentCarryFileToolDefs(names ...string) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(names))
	for _, name := range names {
		out = append(out, map[string]interface{}{
			"type":     "function",
			"function": map[string]interface{}{"name": name},
		})
	}
	return out
}

func parentCarryFileToolCallbacks(h *IMMessageHandler, ctx *LoopContext, userID string) *sharedAgentLoopCallbacks {
	return &sharedAgentLoopCallbacks{
		handler: h,
		loopCtx: ctx,
		userID:  userID,
	}
}

func parentCarryFileToolRequest(t *testing.T, cb *sharedAgentLoopCallbacks) []map[string]interface{} {
	t.Helper()
	request := cb.BuildToolsForModelRequest("继续呀", 1)
	if !cb.legacySurface.HasSnapshot() {
		t.Fatal("legacy request surface was not published")
	}
	return request
}

// A legacy parent-carry surface has no semantic grants, so the old
// writeGranted check saw false even when write_file was listed. The shell
// write refusal then told the model to call tools_search, which a legacy
// carry does not list; production followed that advice into a bash loop.
func TestParentContinuationWriteRejectPointsAtListedWriteFile(t *testing.T) {
	const userID = "desktop-user:carry-write"
	h := newParentCarryFileToolTestHandler()
	h.noteParentExecution(userID, true, parentCarryFileToolDefs("bash", "write_file", "read_file"))
	ctx := NewLoopContext("chat", 3, nil)
	ctx.Runtime.Execution = fullExecutionProfile(shortContinuationReason)

	cb := parentCarryFileToolCallbacks(h, ctx, userID)
	have := turnDirectoryHave(parentCarryFileToolRequest(t, cb))
	if !have["bash"] || !have["write_file"] {
		t.Fatalf("carried surface = %v", turnDirectoryNames(cb.tools))
	}
	command := bashCommandJSON(t, `python -c "open('patch.py','w').write('x')"`)
	allowed, reason := cb.IsToolCallAllowed("bash", command)
	if allowed {
		t.Fatal("shell file write was allowed")
	}
	if !strings.Contains(reason, "调用 write_file") || strings.Contains(reason, "tools_search") || strings.Contains(reason, "discover_tool") {
		t.Fatalf("rejection = %q", reason)
	}
	if allowed, why := cb.IsToolCallAllowed("edit_file", `{"path":"patch.py","old_string":"a","new_string":"b"}`); allowed || !strings.Contains(why, "调用 write_file") || strings.Contains(why, "tools_search") || strings.Contains(why, "discover_tool") {
		t.Fatalf("edit alias allowed=%v reason=%q", allowed, why)
	}
}

// When the carried list really lacks write_file, the continuation must keep a
// callable discovery entry so the host can grant it onto the next request.
func TestParentContinuationKeepsLegacyDiscoveryForMissingWriteFile(t *testing.T) {
	const userID = "desktop-user:carry-discovery"
	h := newParentCarryFileToolTestHandler()
	h.noteParentExecution(userID, true, parentCarryFileToolDefs("bash"))
	ctx := NewLoopContext("chat", 3, nil)
	ctx.Runtime.Execution = fullExecutionProfile(shortContinuationReason)

	cb := parentCarryFileToolCallbacks(h, ctx, userID)
	have := turnDirectoryHave(parentCarryFileToolRequest(t, cb))
	if !have["bash"] || !have[legacyDiscoverToolName] || have["write_file"] {
		t.Fatalf("carried surface = %v", turnDirectoryNames(cb.tools))
	}
	if got := h.parentExecutionTools(userID); len(got) != 1 || got[0] != "bash" {
		t.Fatalf("discovery control leaked into parent carry: %v", got)
	}
	command := bashCommandJSON(t, `python -c "open('patch.py','w').write('x')"`)
	allowed, reason := cb.IsToolCallAllowed("bash", command)
	if allowed {
		t.Fatal("shell file write was allowed")
	}
	if !strings.Contains(reason, legacyDiscoverToolName) || !strings.Contains(reason, "write_file") || strings.Contains(reason, "tools_search") {
		t.Fatalf("rejection = %q", reason)
	}
	if allowed, why := cb.IsToolCallAllowed(legacyDiscoverToolName, `{"need":"write_file"}`); !allowed {
		t.Fatalf("listed discover_tool was refused: %q", why)
	}
	if allowed, why := cb.IsToolCallAllowed("edit_file", `{"path":"patch.py","old_string":"a","new_string":"b"}`); allowed || !strings.Contains(why, legacyDiscoverToolName) || !strings.Contains(why, "write_file") || strings.Contains(why, "tools_search") {
		t.Fatalf("edit alias allowed=%v reason=%q", allowed, why)
	}

	if !ctx.rememberDiscoveredConditionalTool("write_file") {
		t.Fatal("failed to record the discovery grant")
	}
	next := parentCarryFileToolRequest(t, cb)
	if !turnDirectoryHave(next)["write_file"] {
		t.Fatalf("granted write_file missing from next surface: %v", turnDirectoryNames(next))
	}
	for _, name := range h.parentExecutionTools(userID) {
		if name == legacyDiscoverToolName {
			t.Fatalf("discovery control leaked into parent carry: %v", h.parentExecutionTools(userID))
		}
	}
}

// A legacy surface with neither write_file nor a discovery entry must not be
// told to call a tool that is not listed either.
func TestLegacyWriteDenialDoesNotInventAbsentDiscoveryTool(t *testing.T) {
	h := newParentCarryFileToolTestHandler()
	ctx := NewLoopContext("chat", 3, nil)
	tools := parentCarryFileToolDefs("bash")
	cb := &sharedAgentLoopCallbacks{
		handler:       h,
		loopCtx:       ctx,
		userID:        "desktop-user:no-loader",
		tools:         tools,
		legacySurface: newLegacyToolSurface(tools),
	}
	command := bashCommandJSON(t, `python -c "open('patch.py','w').write('x')"`)
	allowed, reason := cb.IsToolCallAllowed("bash", command)
	if allowed {
		t.Fatal("shell file write was allowed")
	}
	if reason == "" || strings.Contains(reason, "tools_search") || strings.Contains(reason, legacyDiscoverToolName) {
		t.Fatalf("rejection named an absent discovery tool: %q", reason)
	}
}
