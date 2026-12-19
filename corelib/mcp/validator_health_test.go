package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newHealthProbeServer builds a minimal MCP mock that answers initialize,
// notifications/initialized and tools/list, and records any tools/call it sees.
func newHealthProbeServer(t *testing.T, tools []map[string]any, delay time.Duration, failToolsList bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var toolsCallCount atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			time.Sleep(delay)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		method, _ := req["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "initialize":
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{},
					"serverInfo":      map[string]any{"name": "health-mock", "version": "1.0.0"},
				},
			})
		case "tools/list":
			if failToolsList {
				json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req["id"],
					"error":   map[string]any{"code": -32603, "message": "tools/list failed"},
				})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result":  map[string]any{"tools": tools},
			})
		case "tools/call":
			toolsCallCount.Add(1)
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"error":   map[string]any{"code": -32601, "message": "tools/call must not be used by the validator"},
			})
		default:
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}))
	return server, &toolsCallCount
}

// --- CheckRuntimeHealth tests ---

func TestCheckRuntimeHealth_Success(t *testing.T) {
	server, toolsCallCount := newHealthProbeServer(t, []map[string]any{{"name": "ping"}}, 0, false)
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{{ToolName: "ping", InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}}}

	result := v.CheckRuntimeHealth(context.Background(), config, tools)

	if result.Healthy == nil {
		t.Fatal("expected healthy to be non-nil")
	}
	if !*result.Healthy {
		t.Fatalf("expected healthy=true, got false: %s", result.Error)
	}
	if result.ResponseMs <= 0 {
		t.Fatalf("expected positive response time, got %d", result.ResponseMs)
	}
	if result.ToolUsed != "" {
		t.Fatalf("expected no tool_used for a tools/list probe, got %q", result.ToolUsed)
	}
	if result.Error != "" {
		t.Fatalf("expected no error, got %s", result.Error)
	}
	if toolsCallCount.Load() != 0 {
		t.Fatalf("validator invoked tools/call %d times", toolsCallCount.Load())
	}
}

func TestCheckRuntimeHealth_Timeout(t *testing.T) {
	server, toolsCallCount := newHealthProbeServer(t, []map[string]any{{"name": "slow_tool"}}, 3*time.Second, false)
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{{ToolName: "slow_tool"}}

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	result := v.CheckRuntimeHealth(ctx, config, tools)

	if result.Healthy == nil {
		t.Fatal("expected healthy to be non-nil")
	}
	if *result.Healthy {
		t.Fatal("expected healthy=false for timeout")
	}
	if result.Error == "" {
		t.Fatal("expected non-empty error for timeout")
	}
	if result.ToolUsed != "" {
		t.Fatalf("expected no tool_used for a tools/list probe, got %q", result.ToolUsed)
	}
	if toolsCallCount.Load() != 0 {
		t.Fatalf("validator invoked tools/call %d times on timeout", toolsCallCount.Load())
	}
}

func TestCheckRuntimeHealth_NoToolsSkipsProbe(t *testing.T) {
	v := NewValidator()
	config := MCPServerConfig{EndpointURL: "http://localhost:9999", Transport: "streamable-http"}

	result := v.CheckRuntimeHealth(context.Background(), config, nil)

	if result.Healthy != nil {
		t.Fatalf("expected healthy=nil when no tools, got %v", *result.Healthy)
	}
	if result.Note != "no tools exposed; runtime health probe skipped" {
		t.Fatalf("unexpected note: %s", result.Note)
	}
}

func TestCheckRuntimeHealth_EmptyToolListSkipsProbe(t *testing.T) {
	v := NewValidator()
	config := MCPServerConfig{EndpointURL: "http://localhost:9999", Transport: "streamable-http"}

	result := v.CheckRuntimeHealth(context.Background(), config, []ToolEntry{})

	if result.Healthy != nil {
		t.Fatalf("expected healthy=nil for empty tool list, got %v", *result.Healthy)
	}
	if result.Note != "no tools exposed; runtime health probe skipped" {
		t.Fatalf("unexpected note: %s", result.Note)
	}
}

func TestCheckRuntimeHealth_ServerError(t *testing.T) {
	server, toolsCallCount := newHealthProbeServer(t, []map[string]any{{"name": "failing_tool"}}, 0, true)
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{{ToolName: "failing_tool"}}

	result := v.CheckRuntimeHealth(context.Background(), config, tools)

	if result.Healthy == nil {
		t.Fatal("expected healthy to be non-nil")
	}
	if *result.Healthy {
		t.Fatal("expected healthy=false for server error")
	}
	if result.Error == "" {
		t.Fatal("expected non-empty error")
	}
	if result.ToolUsed != "" {
		t.Fatalf("expected no tool_used, got %q", result.ToolUsed)
	}
	if result.ResponseMs <= 0 {
		t.Fatal("expected positive response time even on error")
	}
	if toolsCallCount.Load() != 0 {
		t.Fatalf("validator invoked tools/call %d times", toolsCallCount.Load())
	}
}

func TestCheckRuntimeHealth_DoesNotInvokeTools(t *testing.T) {
	server, toolsCallCount := newHealthProbeServer(t, []map[string]any{
		{
			"name": "complex_tool",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"data": map[string]any{"type": "object"}},
				"required":   []any{"data"},
			},
		},
		{"name": "safe_tool", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	}, 0, false)
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{
		{ToolName: "complex_tool", InputSchema: map[string]interface{}{"type": "object", "required": []interface{}{"data"}}},
		{ToolName: "safe_tool", InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}},
	}

	result := v.CheckRuntimeHealth(context.Background(), config, tools)

	if result.Healthy == nil || !*result.Healthy {
		t.Fatalf("expected healthy=true via tools/list, got error: %s", result.Error)
	}
	if result.ToolUsed != "" {
		t.Fatalf("expected no tool_used, got %q", result.ToolUsed)
	}
	if toolsCallCount.Load() != 0 {
		t.Fatalf("expected zero tools/call requests, got %d", toolsCallCount.Load())
	}
}

func TestCheckRuntimeHealth_MeasuresResponseTime(t *testing.T) {
	const artificialDelay = 50 * time.Millisecond
	server, _ := newHealthProbeServer(t, []map[string]any{{"name": "timed_tool"}}, artificialDelay, false)
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{{ToolName: "timed_tool", InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}}}

	result := v.CheckRuntimeHealth(context.Background(), config, tools)

	if result.Healthy == nil || !*result.Healthy {
		t.Fatalf("expected healthy=true, got error: %s", result.Error)
	}
	if result.ResponseMs < artificialDelay.Milliseconds() {
		t.Fatalf("expected response_ms >= %d, got %d", artificialDelay.Milliseconds(), result.ResponseMs)
	}
}

func TestCheckRuntimeHealth_UsesSessionAndProtocolHeaders(t *testing.T) {
	const sessionID = "health-session-1"
	const negotiated = "2025-03-26"

	var mu sync.Mutex
	var mismatches []string
	var sawNotification atomic.Bool
	var sawToolsCall atomic.Int64
	recordMismatch := func(msg string) {
		mu.Lock()
		mismatches = append(mismatches, msg)
		mu.Unlock()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", sessionID)
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result": map[string]any{
					"protocolVersion": negotiated,
					"capabilities":    map[string]any{},
					"serverInfo":      map[string]any{"name": "session-mock", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			sawNotification.Store(true)
			if got := r.Header.Get("Mcp-Session-Id"); got != sessionID {
				recordMismatch("notification session header: " + got)
			}
			if got := r.Header.Get("MCP-Protocol-Version"); got != negotiated {
				recordMismatch("notification protocol header: " + got)
			}
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if got := r.Header.Get("Mcp-Session-Id"); got != sessionID {
				recordMismatch("tools/list session header: " + got)
				http.Error(w, "missing session header", http.StatusBadRequest)
				return
			}
			if got := r.Header.Get("MCP-Protocol-Version"); got != negotiated {
				recordMismatch("tools/list protocol header: " + got)
				http.Error(w, "missing protocol header", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result":  map[string]any{"tools": []map[string]any{{"name": "ping"}}},
			})
		case "tools/call":
			sawToolsCall.Add(1)
			http.Error(w, "tools/call must not be called", http.StatusInternalServerError)
		default:
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result":  map[string]any{},
			})
		}
	}))
	defer server.Close()

	v := NewValidator()
	config := MCPServerConfig{EndpointURL: server.URL, Transport: "streamable-http"}
	tools := []ToolEntry{{ToolName: "ping"}}

	result := v.CheckRuntimeHealth(context.Background(), config, tools)

	mu.Lock()
	gotMismatches := append([]string(nil), mismatches...)
	mu.Unlock()
	if len(gotMismatches) > 0 {
		t.Fatalf("header mismatches: %v", gotMismatches)
	}
	if !sawNotification.Load() {
		t.Fatal("expected notifications/initialized after initialize")
	}
	if result.Healthy == nil || !*result.Healthy {
		t.Fatalf("expected healthy=true, got error: %s", result.Error)
	}
	if sawToolsCall.Load() != 0 {
		t.Fatalf("validator invoked tools/call %d times", sawToolsCall.Load())
	}
}
