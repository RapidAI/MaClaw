package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

func TestProjectOversizedToolCallArgumentsKeepsValidPreviewAndOriginal(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"D:/work/demo.go","content":"` + strings.Repeat("package demo\n", 200) + `UNIQUE_IMPLEMENTATION"}`
	tc := llm.ToolCall{ID: "call-1", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	conversation := []interface{}{map[string]interface{}{
		"role": "assistant", "content": "",
		"tool_calls": []llm.ToolCall{tc},
	}}
	history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}}
	h := &IMMessageHandler{}
	var note string
	conversation, history, note = h.projectOversizedToolCallArguments(conversation, history, tc, "desktop-user", "", tc.ID, nil)
	stored := conversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments
	if stored != original {
		t.Fatalf("function.arguments changed: %d -> %d", len(original), len(stored))
	}
	if toolresult.IsContextProjectedArguments(stored) {
		t.Fatalf("parameter object was replaced by a projection: %s", stored)
	}
	if !strings.Contains(note, toolresult.HandleFooterMarker) {
		t.Fatalf("spill note has no recovery handle: %s", note)
	}
	if strings.Contains(note, "UNIQUE_IMPLEMENTATION") || len(note) >= len(original) {
		t.Fatalf("spill note repeated the parameter object: %d bytes", len(note))
	}
	if got := history[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("history arguments diverged from the parameter object")
	}
	if tc.Function.Arguments != original {
		t.Fatal("projection mutated the execution input")
	}
	id := argumentSpillID(note)
	if id == "" {
		t.Fatalf("spill note has no id: %s", note)
	}
	res, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "desktop-user", Query: "UNIQUE_IMPLEMENTATION"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "UNIQUE_IMPLEMENTATION") {
		t.Fatalf("original arguments not recoverable: %s", res.Content)
	}
}

func TestProjectOversizedToolCallArgumentsNotePointsAtTheNewSpill(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	quoted := toolresult.HandleFooterMarker + "\nid: quoted-older-spill\ntool: ripgrep\n"
	original := `{"path":"D:/work/demo.go","content":"` + strings.Repeat("package demo\n", 200) + quoted + `"}`
	tc := llm.ToolCall{ID: "call-quoted", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	h := &IMMessageHandler{}
	_, _, note := h.projectOversizedToolCallArguments(nil, nil, tc, "desktop-user", "", tc.ID, nil)
	id := argumentSpillID(note)
	if id == "" || id == "quoted-older-spill" {
		t.Fatalf("note id = %q, want the spill just written", id)
	}
	if strings.Contains(note, "完整结果已落盘") || strings.Contains(note, "package demo") {
		t.Fatalf("argument note copied a result preview: %s", note)
	}
	res, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "desktop-user"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != original {
		t.Fatalf("spill is not the parameter object: %s", res.Content)
	}
}

func TestCommitAgentLoopToolResultProjectsOversizedArguments(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"D:/work/commit.go","content":"` + strings.Repeat("package commit\n", 200) + `"}`
	tc := llm.ToolCall{ID: "commit-call", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	h := &IMMessageHandler{}
	result := h.commitAgentLoopToolResult(agentLoopToolCommitOptions{
		UserID:          "desktop-user",
		ToolCall:        tc,
		TruncatedResult: "ok",
		Execution:       toolExecutionResult{Outcome: toolOutcomeSucceeded},
		Conversation: []interface{}{map[string]interface{}{
			"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{tc},
		}},
		History: []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}},
	})
	calls := result.History[0].ToolCalls.([]llm.ToolCall)
	if calls[0].Function.Arguments != original || toolresult.IsContextProjectedArguments(calls[0].Function.Arguments) {
		t.Fatalf("committed history rewrote function.arguments: %s", calls[0].Function.Arguments)
	}
	if len(result.History) != 2 || result.History[1].Role != "tool" || result.History[1].ToolCallID != tc.ID {
		t.Fatalf("tool result pairing changed: %#v", result.History)
	}
	content, _ := result.History[1].Content.(string)
	if !strings.Contains(content, "ok") || !strings.Contains(content, toolresult.HandleFooterMarker) {
		t.Fatalf("tool result lost the spill note: %s", content)
	}
	if strings.Contains(content, "package commit") {
		t.Fatal("tool result repeated the parameter object")
	}
}

func TestCommitAgentLoopToolResultSpillsArgumentsUnderPolicyOwner(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"D:/work/commit.go","content":"` + strings.Repeat("package commit\n", 200) + `"}`
	tc := llm.ToolCall{ID: "commit-policy", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	h := &IMMessageHandler{}
	result := h.commitAgentLoopToolResult(agentLoopToolCommitOptions{
		UserID:          "desktop-user",
		ArgumentSession: "remote:mobile",
		ToolCall:        tc,
		TruncatedResult: "ok",
		Execution:       toolExecutionResult{Outcome: toolOutcomeSucceeded},
		Conversation: []interface{}{map[string]interface{}{
			"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{tc},
		}},
		History: []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}},
	})
	calls := result.History[0].ToolCalls.([]llm.ToolCall)
	if calls[0].Function.Arguments != original {
		t.Fatal("commit rewrote function.arguments")
	}
	content, _ := result.History[1].Content.(string)
	id := argumentSpillID(content)
	res, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "remote:mobile"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != original {
		t.Fatalf("commit spill missed the reader session: %s", res.Content)
	}
	if _, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "desktop-user"}); err == nil {
		t.Fatal("commit spill was written under the conversation user")
	}
}

func TestSharedLoopProjectsOversizedArgumentsBeforeExecution(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"D:/work/shared.go","content":"` + strings.Repeat("package shared\n", 200) + `"}`
	call := llm.ToolCall{ID: "shared-call", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	conversation := []interface{}{map[string]interface{}{"role": "assistant", "tool_calls": []llm.ToolCall{call}}}
	history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{call}}}
	cb := &sharedAgentLoopCallbacks{handler: &IMMessageHandler{}, userID: "desktop-user"}
	conversation, history = cb.ProjectToolCallArguments(conversation, history, call)

	wireCalls := conversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)
	if wireCalls[0].Function.Arguments != original || toolresult.IsContextProjectedArguments(wireCalls[0].Function.Arguments) {
		t.Fatal("shared live conversation rewrote function.arguments")
	}
	if got := history[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("shared durable history diverged from the parameter object")
	}
	if call.Function.Arguments != original {
		t.Fatal("projection must not mutate the original execution input")
	}
	if !strings.Contains(cb.ToolCallArgumentNote(call.ID), toolresult.HandleFooterMarker) {
		t.Fatalf("shared spill note = %q", cb.ToolCallArgumentNote(call.ID))
	}
}

func TestSharedLoopArgumentSpillUsesRuntimePolicyOwner(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	ctx := NewLoopContext("chat", 3, nil)
	ctx.Runtime.PolicyOwnerID = "remote:mobile"
	cb := &sharedAgentLoopCallbacks{handler: &IMMessageHandler{}, loopCtx: ctx, userID: "desktop-user"}
	original := `{"path":"D:/work/shared.go","content":"` + strings.Repeat("package shared\n", 200) + `"}`
	call := llm.ToolCall{ID: "policy-call", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	conversation := []interface{}{map[string]interface{}{"role": "assistant", "tool_calls": []llm.ToolCall{call}}}
	history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{call}}}
	cb.ProjectToolCallArguments(conversation, history, call)
	if got := conversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("policy-owner spill rewrote function.arguments")
	}
	id := argumentSpillID(cb.ToolCallArgumentNote(call.ID))
	res, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "remote:mobile"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != original {
		t.Fatalf("reader session did not receive the parameter object: %s", res.Content)
	}
	if _, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "desktop-user"}); err == nil {
		t.Fatal("argument spill was written under the conversation user")
	}

	envelope, legacyID := legacyArgumentEnvelope(t, "desktop-user", original)
	got, spillID, ok := cb.RepairStoredToolCallArguments(envelope)
	if !ok || got != original || spillID != legacyID {
		t.Fatalf("legacy spill changed id: ok=%v id=%s legacy=%s", ok, spillID, legacyID)
	}
	copied, err := toolresult.Read(toolresult.ReadOptions{ID: spillID, SessionKey: "remote:mobile"})
	if err != nil {
		t.Fatal(err)
	}
	if copied.Content != original {
		t.Fatalf("copied spill is not the parameter object: %s", copied.Content)
	}
	kept, err := toolresult.Read(toolresult.ReadOptions{ID: legacyID, SessionKey: "desktop-user"})
	if err != nil || kept.Content != original {
		t.Fatalf("legacy copy removed the original spill: %v", err)
	}
	dir := filepath.Join(maclawpath.ToolResultsDir(), toolresult.SessionDirectoryName("remote:mobile"))
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, spillID, ok = cb.RepairStoredToolCallArguments(envelope)
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || got != original || spillID != legacyID || len(after) != len(before) {
		t.Fatalf("replaying the legacy envelope wrote another spill: ok=%v id=%s files %d -> %d", ok, spillID, len(before), len(after))
	}

	readerEnvelope, readerID := legacyArgumentEnvelope(t, "remote:mobile", original)
	got, spillID, ok = cb.RepairStoredToolCallArguments(readerEnvelope)
	if !ok || got != original || spillID != readerID {
		t.Fatalf("reader-session spill was copied again: ok=%v id=%s want %s", ok, spillID, readerID)
	}
}

func TestSharedLoopArgumentRepairKeepsTheLegacySpillWhenTheReaderFileDiffers(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	ctx := NewLoopContext("chat", 3, nil)
	ctx.Runtime.PolicyOwnerID = "remote:mobile"
	cb := &sharedAgentLoopCallbacks{handler: &IMMessageHandler{}, loopCtx: ctx, userID: "desktop-user"}
	readerDir := filepath.Join(maclawpath.ToolResultsDir(), toolresult.SessionDirectoryName("remote:mobile"))
	if err := os.MkdirAll(readerDir, 0o755); err != nil {
		t.Fatal(err)
	}

	original := `{"pattern":"desktop_type"}`
	envelope, legacyID := legacyArgumentEnvelope(t, "desktop-user", original)
	if err := os.WriteFile(filepath.Join(readerDir, legacyID+".txt"), []byte(`{"pattern":"wrong"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, spillID, ok := cb.RepairStoredToolCallArguments(envelope)
	if !ok || got != original || spillID != "" {
		t.Fatalf("shadowed reader file changed the parameter object: ok=%v id=%q got=%s", ok, spillID, got)
	}
	entries, err := os.ReadDir(readerDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), legacyID) && strings.HasSuffix(entry.Name(), ".enc") {
			t.Fatalf("copy published beside the other suffix: %s", entry.Name())
		}
	}
	shadow, err := toolresult.Read(toolresult.ReadOptions{ID: legacyID, SessionKey: "remote:mobile"})
	if err != nil || shadow.Content != `{"pattern":"wrong"}` {
		t.Fatalf("reader file = %q err=%v", shadow.Content, err)
	}

	other := `{"pattern":"root-object"}`
	otherEnvelope, otherID := legacyArgumentEnvelope(t, "desktop-user", other)
	occupant := filepath.Join(readerDir, otherID+".enc")
	if err := os.WriteFile(occupant, []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, spillID, ok = cb.RepairStoredToolCallArguments(otherEnvelope)
	if !ok || got != other || spillID != "" {
		t.Fatalf("different reader file was advertised: ok=%v id=%q got=%s", ok, spillID, got)
	}
	raw, err := os.ReadFile(occupant)
	if err != nil || string(raw) != "different" {
		t.Fatalf("occupant = %q err=%v", raw, err)
	}
}

func TestCodingLoopsProjectOversizedArgumentsAndExposeReader(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"D:/work/coding.go","content":"` + strings.Repeat("package coding\n", 200) + `"}`
	call := llm.ToolCall{ID: "coding-call", Type: "function", Function: llm.ToolCallFunction{Name: "write_file", Arguments: original}}
	h := &IMMessageHandler{}
	local := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: h}}
	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{handler: h}}
	tests := []struct {
		name       string
		project    func([]interface{}, []agent.ConversationEntry, llm.ToolCall) ([]interface{}, []agent.ConversationEntry)
		readerOpen func() bool
		note       func(string) string
	}{
		{name: "local", project: local.ProjectToolCallArguments, readerOpen: local.spilledToolResultReader.Load, note: local.ToolCallArgumentNote},
		{name: "remote", project: remote.ProjectToolCallArguments, readerOpen: remote.spilledToolResultReader.Load, note: remote.ToolCallArgumentNote},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conversation := []interface{}{map[string]interface{}{"role": "assistant", "tool_calls": []llm.ToolCall{call}}}
			history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{call}}}
			conversation, history = test.project(conversation, history, call)
			wireCalls := conversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)
			if wireCalls[0].Function.Arguments != original || toolresult.IsContextProjectedArguments(wireCalls[0].Function.Arguments) {
				t.Fatal("coding conversation rewrote function.arguments")
			}
			if got := history[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
				t.Fatal("coding history diverged from the parameter object")
			}
			if !strings.Contains(test.note(call.ID), toolresult.HandleFooterMarker) {
				t.Fatal("argument spill note has no handle")
			}
			if !test.readerOpen() {
				t.Fatal("argument spill did not expose read_tool_result")
			}
			if call.Function.Arguments != original {
				t.Fatal("projection mutated the original coding execution input")
			}
		})
	}
}

func TestProjectOversizedToolCallArgumentsLeavesSmallArgumentsUnchanged(t *testing.T) {
	h := &IMMessageHandler{}
	tc := llm.ToolCall{ID: "small", Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"demo.go"}`}}
	conversation := []interface{}{map[string]interface{}{"role": "assistant", "tool_calls": []llm.ToolCall{tc}}}
	history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}}
	gotConversation, gotHistory, note := h.projectOversizedToolCallArguments(conversation, history, tc, "desktop-user", "", tc.ID, nil)
	if note != "" {
		t.Fatalf("small arguments produced a spill note: %s", note)
	}
	if gotConversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments != tc.Function.Arguments ||
		gotHistory[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments != tc.Function.Arguments {
		t.Fatal("small arguments were rewritten")
	}
}

var (
	_ agent.ToolCallArgumentsProjector     = (*codingSubAgentCallbacks)(nil)
	_ agent.ToolCallArgumentsProjector     = (*remoteCodingCallbacks)(nil)
	_ agent.ToolCallArgumentsProjector     = (*sharedAgentLoopCallbacks)(nil)
	_ agent.StoredToolCallArgumentRepairer = (*codingSubAgentCallbacks)(nil)
	_ agent.StoredToolCallArgumentRepairer = (*remoteCodingCallbacks)(nil)
	_ agent.StoredToolCallArgumentRepairer = (*sharedAgentLoopCallbacks)(nil)
	_ agent.ToolCallArgumentNoteSource     = (*codingSubAgentCallbacks)(nil)
	_ agent.ToolCallArgumentNoteSource     = (*remoteCodingCallbacks)(nil)
	_ agent.ToolCallArgumentNoteSource     = (*sharedAgentLoopCallbacks)(nil)
)

func TestProjectedToolArgumentsReplayRestoresTheOriginal(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	original := `{"path":"E:/workprj/maclaw/desktopd","pattern":"desktop_type|` + strings.Repeat("orientation_", 180) + `"}`
	if len(original) <= projectedToolArgumentsMinBytes {
		t.Fatalf("fixture is not oversized: %d", len(original))
	}
	h := &IMMessageHandler{currentLoopCtx: &LoopContext{Runtime: RuntimeContext{RequestID: "replay", PolicyOwnerID: "desktop-user"}}}
	tc := llm.ToolCall{ID: "call-ripgrep", Type: "function", Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: original}}
	conversation := []interface{}{map[string]interface{}{
		"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{tc},
	}}
	history := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{tc}}}
	var note string
	conversation, history, note = h.projectOversizedToolCallArguments(conversation, history, tc, "desktop-user", "", tc.ID, nil)
	stored := conversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments
	if stored != original || toolresult.IsContextProjectedArguments(stored) {
		t.Fatalf("first spill rewrote function.arguments: %s", stored)
	}
	if !strings.Contains(stored, `"pattern"`) {
		t.Fatalf("stored arguments lost pattern: %s", stored)
	}
	if !strings.Contains(note, toolresult.HandleFooterMarker) {
		t.Fatalf("first spill note missing handle: %s", note)
	}
	if tc.Function.Arguments != original {
		t.Fatal("first projection mutated the execution input")
	}
	if got := history[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("history diverged from the parameter object")
	}
	id := argumentSpillID(note)
	res, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "desktop-user", Query: "desktop_type"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, `"pattern"`) || !strings.Contains(res.Content, "desktop_type") {
		t.Fatalf("spill is not the parameter object: %s", res.Content)
	}

	againConversation, againHistory, _ := h.projectOversizedToolCallArguments(conversation, history, tc, "desktop-user", "", tc.ID, nil)
	again := againConversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments
	if again != original || toolresult.IsContextProjectedArguments(again) {
		t.Fatalf("second spill wrapped the parameter object: %s", again)
	}
	if got := againHistory[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("second spill rewrote history arguments")
	}

	envelope, envelopeID := legacyArgumentEnvelope(t, "desktop-user", original)
	replay := llm.ToolCall{ID: "call-replay", Type: "function", Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: envelope}}
	replayConversation := []interface{}{map[string]interface{}{
		"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{replay},
	}}
	replayHistory := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{replay}}}
	var replayNote string
	replayConversation, replayHistory, replayNote = h.projectOversizedToolCallArguments(replayConversation, replayHistory, replay, "desktop-user", "", replay.ID, nil)
	if argumentSpillID(replayNote) != envelopeID {
		t.Fatalf("heal wrote a second spill: note id=%s want %s", argumentSpillID(replayNote), envelopeID)
	}
	healed := replayConversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments
	if healed != original || toolresult.IsContextProjectedArguments(healed) {
		t.Fatalf("stored envelope was not healed to the parameter object: %s", healed)
	}
	if got := replayHistory[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatal("healed history diverged from the parameter object")
	}
	if replay.Function.Arguments != envelope {
		t.Fatal("healing mutated the execution input")
	}

	local := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: h}}
	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{handler: h}}
	shared := &sharedAgentLoopCallbacks{handler: h, userID: "desktop-user"}
	for _, repairer := range []struct {
		name string
		fn   func(string) (string, string, bool)
	}{
		{name: "coding", fn: local.RepairStoredToolCallArguments},
		{name: "remote", fn: remote.RepairStoredToolCallArguments},
		{name: "shared", fn: shared.RepairStoredToolCallArguments},
	} {
		got, spillID, ok := repairer.fn(envelope)
		if !ok || got != original || spillID != envelopeID {
			t.Fatalf("%s repair ok=%v id=%s want %s", repairer.name, ok, spillID, envelopeID)
		}
	}

	healedHistory := []agent.ConversationEntry{
		{Role: "assistant", ToolCalls: []llm.ToolCall{replay}},
		{Role: "tool", ToolCallID: replay.ID, Content: "missing pattern"},
	}
	repairHistoryToolCallArguments(healedHistory, "desktop-user", "")
	if got := healedHistory[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != original {
		t.Fatalf("history repair left arguments as %s", got)
	}
	if replay.Function.Arguments != envelope {
		t.Fatal("history repair mutated the execution input")
	}
	repairedContent, _ := healedHistory[1].Content.(string)
	if !strings.Contains(repairedContent, "missing pattern") || argumentSpillID(repairedContent) != envelopeID {
		t.Fatalf("history repair dropped the root spill: %s", repairedContent)
	}

	unreadable := `{"_context_compressed":true,"preview":"no handle"}`
	unreadableCall := llm.ToolCall{ID: "call-unreadable", Type: "function", Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: unreadable}}
	unreadableConversation := []interface{}{map[string]interface{}{
		"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{unreadableCall},
	}}
	unreadableHistory := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{unreadableCall}}}
	unreadableConversation, unreadableHistory, unreadableNote := h.projectOversizedToolCallArguments(unreadableConversation, unreadableHistory, unreadableCall, "desktop-user", "", unreadableCall.ID, nil)
	if got := unreadableConversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments; got != unreadable {
		t.Fatalf("unreadable projection was wrapped again: %s", got)
	}
	if got := unreadableHistory[0].ToolCalls.([]llm.ToolCall)[0].Function.Arguments; got != unreadable {
		t.Fatal("unreadable projection was rewritten in history")
	}
	if unreadableNote != "" {
		t.Fatalf("unreadable projection produced a note: %s", unreadableNote)
	}

	foreignCall := llm.ToolCall{ID: "call-foreign", Type: "function", Function: llm.ToolCallFunction{Name: "ripgrep", Arguments: envelope}}
	foreignConversation := []interface{}{map[string]interface{}{
		"role": "assistant", "content": "", "tool_calls": []llm.ToolCall{foreignCall},
	}}
	foreignHistory := []agent.ConversationEntry{{Role: "assistant", ToolCalls: []llm.ToolCall{foreignCall}}}
	foreignConversation, _, foreignNote := h.projectOversizedToolCallArguments(foreignConversation, foreignHistory, foreignCall, "other-user", "", foreignCall.ID, nil)
	if got := foreignConversation[0].(map[string]interface{})["tool_calls"].([]llm.ToolCall)[0].Function.Arguments; got != envelope {
		t.Fatalf("foreign session rewrote the envelope: %s", got)
	}
	if foreignNote != "" {
		t.Fatalf("foreign session spilled the envelope: %s", foreignNote)
	}
	foreign := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: &IMMessageHandler{
		currentLoopCtx: &LoopContext{Runtime: RuntimeContext{RequestID: "other", PolicyOwnerID: "other-user"}},
	}}}
	if _, _, ok := foreign.RepairStoredToolCallArguments(envelope); ok {
		t.Fatal("foreign coding session recovered the spill")
	}
}

func legacyArgumentEnvelope(t *testing.T, session, original string) (string, string) {
	t.Helper()
	projection, err := toolresult.Project(toolresult.ProjectOptions{
		ToolName:   toolresult.ArgumentsSpillTool,
		SessionKey: session,
		Content:    original,
		Preview:    original,
		Limit:      2048,
		ForceSpill: true,
		Encrypt:    true,
	})
	if err != nil || projection.Handle == nil || !strings.Contains(projection.Preview, toolresult.HandleFooterMarker) {
		t.Fatalf("legacy spill: err=%v handle=%v", err, projection.Handle)
	}
	body, err := json.Marshal(map[string]any{
		"_context_compressed": true,
		"tool":                "ripgrep",
		"original_bytes":      len(original),
		"preview":             projection.Preview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !toolresult.IsContextProjectedArguments(string(body)) {
		t.Fatalf("legacy envelope was not recognized: %s", body)
	}
	return string(body), projection.Handle.ID
}

func argumentSpillID(note string) string {
	idx := strings.LastIndex(note, toolresult.HandleFooterMarker)
	if idx < 0 {
		return ""
	}
	for _, line := range strings.Split(note[idx:], "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if strings.HasPrefix(line, "id: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		}
	}
	return ""
}
