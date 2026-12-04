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
	text, err := localTaskCall(context.Background(), scope, "create_task", `{"prompt":"build"}`, nil)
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
	if strings.Contains(mcpFollowMustNote, "get_task") || strings.Contains(mcpFollowOnceNote, "get_task") {
		t.Fatal("shared note names one server's tool")
	}
	read, err := localTaskCall(context.Background(), scope, "get_task", `{"project_path":"D:\\work"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read, "This call started or changed work") || strings.Contains(read, "Tools on this MCP server") {
		t.Fatalf("read appended a drive note:\n%s", read)
	}
	stopped, err := localTaskCall(context.Background(), scope, "stop_task", `{"project_path":"D:\\work"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stopped, "This call started or changed work") {
		t.Fatalf("stop appended a drive note:\n%s", stopped)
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
