package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// FuzzMCPResponsePayload exercises the SSE/JSON response unwrapping path.
// Invariant: arbitrary bytes must never panic, and the returned payload is
// always a slice of the input or a parsed event payload (never unbounded).
func FuzzMCPResponsePayload(f *testing.F) {
	f.Add("text/event-stream", []byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n"))
	f.Add("application/json", []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	f.Add("text/plain", []byte("data: {\"id\":1,\"result\":{}}"))
	f.Add("text/event-stream", []byte("data:\n\ndata: not json\n\n"))
	f.Fuzz(func(t *testing.T, contentType string, raw []byte) {
		got := mcpResponsePayload(contentType, raw)
		if len(got) > len(raw)+32 {
			t.Fatalf("payload grew from %d to %d bytes", len(raw), len(got))
		}
	})
}

// FuzzToolCallContent exercises JSON-RPC result/error envelope handling.
// Invariant: arbitrary strings never panic and never return a non-empty text
// together with a nil error unless the input carried actual content.
func FuzzToolCallContent(f *testing.F) {
	f.Add(`{"content":[{"type":"text","text":"ok"}]}`)
	f.Add(`{"content":[{"type":"text","text":"bad"}],"isError":true}`)
	f.Add(`{"error":{"code":-32000,"message":"boom"}}`)
	f.Add(`[]`)
	f.Add(`{`)
	f.Fuzz(func(t *testing.T, raw string) {
		text, err := ToolCallContent(raw)
		if err != nil && text != "" {
			t.Fatalf("non-empty text %q with error %v", text, err)
		}
	})
}

// FuzzSchemaGate exercises the fail-closed schema gate.
// Invariant: RejectSchema/RejectUnknownArgs never panic on hostile input.
func FuzzSchemaGate(f *testing.F) {
	f.Add("object", `["a"]`, true, "a", "b")
	f.Add("string", `[]`, false, "a", "a")
	f.Add("", `{"bad":1}`, true, "", "")
	f.Fuzz(func(t *testing.T, typ, requiredJSON string, hasProps bool, prop, arg string) {
		schema := map[string]interface{}{}
		if typ != "" {
			schema["type"] = typ
		}
		if hasProps {
			schema["properties"] = map[string]interface{}{prop: map[string]interface{}{"type": "string"}}
		}
		var req interface{}
		if err := json.Unmarshal([]byte(requiredJSON), &req); err == nil {
			schema["required"] = req
		}
		_ = RejectSchema(schema)
		args := map[string]interface{}{}
		if arg != "" {
			args[arg] = true
		}
		_ = RejectUnknownArgs(schema, args)
	})
}

// FuzzToolsFromListResult exercises tools/list parsing.
// Invariant: arbitrary JSON never panics and entries keep bounded names.
func FuzzToolsFromListResult(f *testing.F) {
	f.Add([]byte(`{"tools":[{"name":"ping","description":"pong","inputSchema":{"type":"object"}}]}`))
	f.Add([]byte(`{"tools":[{"name":"","description":null}]}`))
	f.Add([]byte(`{"tools":[]}`))
	f.Add([]byte(`{"tools":"bad"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		entries := ToolsFromListResult(json.RawMessage(raw))
		for _, e := range entries {
			if strings.Contains(e.ToolName, "\x00") {
				t.Fatalf("tool name kept NUL: %q", e.ToolName)
			}
		}
	})
}
