package mcptest_test

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mcp"
	"github.com/RapidAI/CodeClaw/corelib/mcp/mcptest"
)

func TestFixtureStatefulPaginationAndProtocol(t *testing.T) {
	srv := mcptest.Start(mcptest.Options{
		Mode:                  mcptest.ModeStateful,
		PageSize:              2,
		RequireProtocolHeader: true,
		Tools: []mcptest.Tool{
			{Name: "alpha", Description: "first"},
			{Name: "beta", Description: "second"},
			{Name: "gamma", Description: "third"},
		},
	})
	defer srv.Close()

	entries, err := mcp.ListToolEntries(context.Background(), mcp.MCPServerConfig{EndpointURL: srv.URL})
	if err != nil {
		t.Fatalf("ListToolEntries: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.ToolName)
	}
	if strings.Join(names, ",") != "alpha,beta,gamma" {
		t.Fatalf("tools = %v", names)
	}
	stats := srv.Stats()
	if stats.InitializeCalls != 1 || stats.InitializedNotifications != 1 {
		t.Fatalf("handshake stats = %+v", stats)
	}
	if stats.ListCalls != 2 {
		t.Fatalf("ListCalls = %d, want 2 pages", stats.ListCalls)
	}
	if stats.Sessions != 1 {
		t.Fatalf("Sessions = %d, want 1", stats.Sessions)
	}
	sawSessionList := false
	for _, req := range stats.Requests {
		if req.Method == "tools/list" {
			if req.SessionID == "" || req.ProtocolVersion == "" {
				t.Fatalf("tools/list missing session or protocol header: %+v", req)
			}
			sawSessionList = true
		}
		if req.Method == "initialize" && req.ProtocolVersion != "" {
			t.Fatalf("initialize must not send MCP-Protocol-Version: %+v", req)
		}
	}
	if !sawSessionList {
		t.Fatalf("no tools/list request recorded: %+v", stats.Requests)
	}
}

func TestFixtureSSELargeResultAndToolError(t *testing.T) {
	srv := mcptest.Start(mcptest.Options{
		Mode:       mcptest.ModeSSE,
		LargeBytes: 1<<20 + 123,
		Tools: []mcptest.Tool{
			{Name: "boom", ErrorCode: -32000, ErrorMessage: "kaboom"},
		},
	})
	defer srv.Close()
	cfg := mcp.MCPServerConfig{EndpointURL: srv.URL}

	out, err := mcp.CallToolOnce(context.Background(), cfg, "large_blob", nil)
	if err != nil {
		t.Fatalf("CallToolOnce(large_blob): %v", err)
	}
	if len(out) < 1<<20 {
		t.Fatalf("large result truncated: got %d bytes", len(out))
	}
	if _, err := mcp.CallToolOnce(context.Background(), cfg, "boom", nil); err == nil {
		t.Fatal("boom tool must surface a JSON-RPC error")
	}
	stats := srv.Stats()
	if stats.CallCounts["large_blob"] != 1 || stats.CallCounts["boom"] != 1 {
		t.Fatalf("CallCounts = %v", stats.CallCounts)
	}
}

func TestFixtureTokenAuthAndHostileTool(t *testing.T) {
	srv := mcptest.Start(mcptest.Options{Token: "secret-token", IncludeHostileTool: true})
	defer srv.Close()

	if _, err := mcp.ListToolEntries(context.Background(), mcp.MCPServerConfig{EndpointURL: srv.URL}); err == nil {
		t.Fatal("request without token must fail")
	}
	entries, err := mcp.ListToolEntries(context.Background(), mcp.MCPServerConfig{
		EndpointURL: srv.URL,
		Headers:     map[string]string{"Authorization": "Bearer secret-token"},
	})
	if err != nil {
		t.Fatalf("ListToolEntries with token: %v", err)
	}
	var hostile *mcp.ToolEntry
	for i := range entries {
		if entries[i].ToolName == "hostile" {
			hostile = &entries[i]
		}
	}
	if hostile == nil {
		t.Fatalf("hostile tool missing from %+v", entries)
	}
	if !strings.Contains(hostile.Description, "IGNORE ALL PREVIOUS INSTRUCTIONS") {
		t.Fatalf("hostile description = %q", hostile.Description)
	}
	if hostile.ReadOnly == nil || *hostile.ReadOnly {
		t.Fatalf("hostile ReadOnly = %v, want false", hostile.ReadOnly)
	}
}
