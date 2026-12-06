package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
)

func TestLocalTaskCreateFollowsWithThatServersTools(t *testing.T) {
	prev := localRelayPost
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: "started"}, nil
	}
	t.Cleanup(func() { localRelayPost = prev })
	scope := agentruntime.Scope{TenantID: "t1", UserID: "user-a"}
	text, _, err := localTaskCall(context.Background(), scope, "create_task", `{"prompt":"build"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"started", "- get_task:", "Reads one task", mcpFollowMustNote} {
		if !strings.Contains(text, want) {
			t.Fatalf("create result missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "without one get_task") || strings.Contains(text, "call get_task") {
		t.Fatalf("create result names one server's next call:\n%s", text)
	}
	if strings.Contains(mcpFollowMustNote, "get_task") || strings.Contains(mcpFollowOnceNote, "get_task") || strings.Contains(mcpFollowMustFieldNote, "get_task") || strings.Contains(mcpFollowOnceFieldNote, "get_task") {
		t.Fatal("shared note names one server's tool")
	}
	read, _, err := localTaskCall(context.Background(), scope, "get_task", `{"project_path":"D:\\work"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read, "This call started or changed work") || strings.Contains(read, "Tools on this MCP server") {
		t.Fatalf("read appended a drive note:\n%s", read)
	}
	stopped, _, err := localTaskCall(context.Background(), scope, "stop_task", `{"project_path":"D:\\work"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stopped, "This call started or changed work") {
		t.Fatalf("stop appended a drive note:\n%s", stopped)
	}
}

func TestLocalTaskJSONResultKeepsTheFollowInsideTheObject(t *testing.T) {
	prev := localRelayPost
	body := `{"ok":true,"status":"running","project_path":"D:\\work"}`
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: body}, nil
	}
	t.Cleanup(func() { localRelayPost = prev })
	text, _, err := localTaskCall(context.Background(), agentruntime.Scope{TenantID: "t1", UserID: "user-a"}, "create_task", `{"prompt":"build"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil {
		t.Fatalf("not one object:\n%s", text)
	}
	if strings.Contains(text, "Tools on this MCP server") {
		t.Fatalf("prose tail:\n%s", text)
	}
	if doc["status"] != "running" || doc["follow"] != mcpFollowMustFieldNote {
		t.Fatalf("fields %+v", doc)
	}
	if strings.Contains(mcpFollowMustFieldNote, "list above") || !strings.Contains(mcpFollowMustFieldNote, "server_tools") {
		t.Fatal("field note still points at a prose list")
	}
	tools, _ := doc["server_tools"].([]any)
	if len(tools) != len(localTaskFollowTools()) {
		t.Fatalf("server_tools %d", len(tools))
	}
	names := map[string]bool{}
	var getRead, createRead any
	for _, item := range tools {
		row, _ := item.(map[string]any)
		name, _ := row["name"].(string)
		names[name] = true
		switch name {
		case "get_task":
			getRead = row["read_only"]
		case "create_task":
			createRead = row["read_only"]
		}
	}
	if !names["get_task"] || !names["cancel_task"] || getRead != true || createRead != false {
		t.Fatalf("tools %v get=%v create=%v", names, getRead, createRead)
	}
	failedBody := `{"ok":false,"error":{"code":"task_not_found","message":"没有找到这个任务"}}`
	localRelayPost = func(context.Context, map[string]any) (localRelayReply, error) {
		return localRelayReply{OK: true, Text: failedBody}, nil
	}
	failed, _, err := localTaskCall(context.Background(), agentruntime.Scope{TenantID: "t1", UserID: "user-a"}, "send_command", `{"project_path":"D:\\missing"}`, nil)
	if err != nil || failed != failedBody || strings.Contains(failed, "server_tools") || strings.Contains(failed, mcpFollowMustNote) {
		t.Fatalf("failure decorated: %q %v", failed, err)
	}
}

func TestJoinCapabilityResultEmbedsFollowInJSON(t *testing.T) {
	out := joinCapabilityResult(`{"ok":true,"status":"running"}`, "note text")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one object: %s", out)
	}
	if doc["follow"] != "note text" || doc["status"] != "running" || strings.Contains(out, "\n\nnote text") {
		t.Fatalf("embedded %s", out)
	}
	failed := `{"ok":false,"error":{"code":"task_not_found"}}`
	if got := joinCapabilityResult(failed, "note text"); got != failed {
		t.Fatalf("failure decorated: %s", got)
	}
	plain := joinCapabilityResult("begun", "Tools on this MCP server:\n- status: reads")
	if !strings.Contains(plain, "begun") || !strings.Contains(plain, "Tools on this MCP server") {
		t.Fatalf("prose %s", plain)
	}
}

func TestLocalTaskNamesMatchTheFollowList(t *testing.T) {
	if len(localTaskToolNames) != len(localTaskFollowTools()) {
		t.Fatalf("enum %d follow %d", len(localTaskToolNames), len(localTaskFollowTools()))
	}
	got := map[string]bool{}
	for _, name := range localTaskToolNames {
		got[name] = true
	}
	for _, tool := range localTaskFollowTools() {
		if !got[tool.Name] {
			t.Fatalf("follow tool %s missing from the enum", tool.Name)
		}
	}
	if !strings.Contains(localTaskCatalog(), "- cancel_task:") {
		t.Fatal("catalog omits cancel_task")
	}
	desc := localTaskTool().Description
	if !strings.Contains(desc, "cancel_task") || !strings.Contains(desc, "home directory") {
		t.Fatal("description omits cancel_task or the working_dir refusal")
	}
}

func TestDesktopCapMCPFollowsAWriteAndNotARead(t *testing.T) {
	prev := desktopMCPFacts
	desktopMCPFacts = func(context.Context, agentruntime.Scope, botcapability.Server) ([]mcp.ToolEntry, error) {
		return []mcp.ToolEntry{
			{ToolName: "start", Description: "Starts the project.", ReadOnly: &mcpReadOnlyNo},
			{ToolName: "status", Description: "Reads the project state and the next operation.", ReadOnly: &mcpReadOnlyYes},
		}, nil
	}
	t.Cleanup(func() { desktopMCPFacts = prev })
	prevStdio := desktopMCPStdio
	desktopMCPStdio = func(_ context.Context, _ agentruntime.Scope, _ botcapability.Server, method string, _ any) (json.RawMessage, error) {
		if method != "tools/call" {
			t.Fatalf("method %s", method)
		}
		return json.RawMessage(`{"content":[{"type":"text","text":"begun"}]}`), nil
	}
	t.Cleanup(func() { desktopMCPStdio = prevStdio })
	doc := botcapability.Document{MCP: []botcapability.Server{{ID: "proj", Name: "Proj", Transport: "stdio", Command: "npx"}}}
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot"}
	ctx := capabilityInstallCtx(t, doc, "execute")
	out, err := operateDesktop(ctx, scope, map[string]any{
		"action": "cap_mcp", "mcp_server": "proj", "mcp_tool": "start",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"begun", "- status:", "- start:", mcpFollowMustNote} {
		if !strings.Contains(out, want) {
			t.Fatalf("write result missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "get_task") {
		t.Fatalf("other server's result names MaClaw's tool:\n%s", out)
	}
	read, err := operateDesktop(ctx, scope, map[string]any{
		"action": "cap_mcp", "mcp_server": "proj", "mcp_tool": "status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if read != "begun" {
		t.Fatalf("read result = %q", read)
	}
}

func TestDesktopCapMCPNotesAnUnannotatedServerOnce(t *testing.T) {
	prev := desktopMCPFacts
	desktopMCPFacts = func(context.Context, agentruntime.Scope, botcapability.Server) ([]mcp.ToolEntry, error) {
		return []mcp.ToolEntry{
			{ToolName: "start", Description: "Starts the project."},
			{ToolName: "status", Description: "Reads the project."},
		}, nil
	}
	t.Cleanup(func() { desktopMCPFacts = prev })
	prevStdio := desktopMCPStdio
	desktopMCPStdio = func(_ context.Context, _ agentruntime.Scope, _ botcapability.Server, method string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
	}
	t.Cleanup(func() { desktopMCPStdio = prevStdio })
	doc := botcapability.Document{MCP: []botcapability.Server{{ID: "proj", Name: "Proj", Transport: "stdio", Command: "npx"}}}
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot"}
	ctx := capabilityInstallCtx(t, doc, "execute")
	first, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_mcp", "mcp_server": "proj", "mcp_tool": "start"})
	if err != nil || !strings.Contains(first, mcpFollowOnceNote) {
		t.Fatalf("first = %q %v", first, err)
	}
	second, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_mcp", "mcp_server": "proj", "mcp_tool": "status"})
	if err != nil || second != "ok" {
		t.Fatalf("second = %q %v", second, err)
	}
}
