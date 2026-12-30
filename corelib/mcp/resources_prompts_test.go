package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseServerCapabilities(t *testing.T) {
	raw := json.RawMessage(`{
		"jsonrpc": "2.0",
		"id": 1,
		"result": {
			"protocolVersion": "2025-11-25",
			"capabilities": {
				"tools": {"listChanged": true},
				"resources": {"subscribe": true, "listChanged": false},
				"prompts": {"listChanged": true}
			}
		}
	}`)
	caps := ParseServerCapabilities(raw)
	if !caps.Tools || !caps.ToolsListChanged {
		t.Fatalf("expected tools + listChanged, got %+v", caps)
	}
	if !caps.Resources || !caps.ResourcesSubscribe || caps.ResourcesListChanged {
		t.Fatalf("unexpected resources caps: %+v", caps)
	}
	if !caps.Prompts || !caps.PromptsListChanged {
		t.Fatalf("unexpected prompts caps: %+v", caps)
	}
}

func TestClientResourcesAndPromptsFlow(t *testing.T) {
	binData := base64.StdEncoding.EncodeToString([]byte("hello binary"))
	tr := &kernelMockTransport{
		roundTripFn: func(_ context.Context, req Request) (Response, error) {
			switch req.Method {
			case "initialize":
				return Response{
					SessionID: "sess-1",
					Result: json.RawMessage(`{
						"protocolVersion": "2025-11-25",
						"capabilities": {
							"tools": {},
							"resources": {"subscribe": false},
							"prompts": {"listChanged": false}
						}
					}`),
				}, nil
			case "resources/list":
				params, _ := req.Params.(map[string]any)
				if params["cursor"] == "p2" {
					return Response{
						Result: json.RawMessage(`{
							"resources": [{"uri": "file:///b.md", "name": "B", "mimeType": "text/markdown"}]
						}`),
					}, nil
				}
				return Response{
					Result: json.RawMessage(`{
						"resources": [{"uri": "file:///a.md", "name": "A", "mimeType": "text/markdown"}],
						"nextCursor": "p2"
					}`),
				}, nil
			case "resources/templates/list":
				return Response{
					Result: json.RawMessage(`{
						"resourceTemplates": [{"uriTemplate": "db://{table}", "name": "Table Schema", "mimeType": "application/json"}]
					}`),
				}, nil
			case "resources/read":
				return Response{
					Result: json.RawMessage(`{
						"contents": [
							{"uri": "file:///a.md", "mimeType": "text/markdown", "text": "hello world"},
							{"uri": "file:///img.png", "mimeType": "image/png", "blob": "` + binData + `"}
						]
					}`),
				}, nil
			case "prompts/list":
				return Response{
					Result: json.RawMessage(`{
						"prompts": [{
							"name": "review",
							"description": "Review code",
							"arguments": [{"name": "branch", "required": true}]
						}]
					}`),
				}, nil
			case "prompts/get":
				return Response{
					Result: json.RawMessage(`{
						"description": "Code review prompt",
						"messages": [
							{"role": "user", "content": {"type": "text", "text": "Please review branch main"}},
							{"role": "user", "content": {"type": "resource", "resource": {"uri": "git://diff", "mimeType": "text/plain", "text": "diff --git"}}}
						]
					}`),
				}, nil
			default:
				return Response{}, &JSONRPCProtocolError{Code: -32601, Message: "method not found"}
			}
		},
	}

	c := NewClient(tr, ClientOptions{MaxResultBytes: 4096})
	ctx := context.Background()

	caps, err := c.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities error: %v", err)
	}
	if !caps.Resources || !caps.Prompts {
		t.Fatalf("expected resources and prompts capabilities, got %+v", caps)
	}

	resources, err := c.ListResources(ctx)
	if err != nil {
		t.Fatalf("ListResources error: %v", err)
	}
	if len(resources) != 2 || resources[0].URI != "file:///a.md" || resources[1].URI != "file:///b.md" {
		t.Fatalf("unexpected resources: %+v", resources)
	}

	templates, err := c.ListResourceTemplates(ctx)
	if err != nil {
		t.Fatalf("ListResourceTemplates error: %v", err)
	}
	if len(templates) != 1 || templates[0].URITemplate != "db://{table}" {
		t.Fatalf("unexpected templates: %+v", templates)
	}

	readRes, err := c.ReadResource(ctx, "file:///a.md")
	if err != nil {
		t.Fatalf("ReadResource error: %v", err)
	}
	if len(readRes.Contents) != 2 {
		t.Fatalf("expected 2 contents, got %d", len(readRes.Contents))
	}
	if !strings.Contains(readRes.Text, "hello world") || !strings.Contains(readRes.Text, "[binary image/png, 12 bytes]") {
		t.Fatalf("unexpected read text: %q", readRes.Text)
	}

	prompts, err := c.ListPrompts(ctx)
	if err != nil {
		t.Fatalf("ListPrompts error: %v", err)
	}
	if len(prompts) != 1 || prompts[0].Name != "review" || len(prompts[0].Arguments) != 1 {
		t.Fatalf("unexpected prompts: %+v", prompts)
	}

	promptRes, err := c.GetPrompt(ctx, "review", map[string]string{"branch": "main"})
	if err != nil {
		t.Fatalf("GetPrompt error: %v", err)
	}
	if len(promptRes.Messages) != 2 || promptRes.Messages[1].EmbeddedResource == nil || promptRes.Messages[1].EmbeddedResource.URI != "git://diff" {
		t.Fatalf("unexpected prompt result: %+v", promptRes)
	}
}

func TestClientGracefulDegradeWhenUnsupportedOrMethodNotFound(t *testing.T) {
	tr := &kernelMockTransport{
		roundTripFn: func(_ context.Context, req Request) (Response, error) {
			switch req.Method {
			case "initialize":
				return Response{
					Result: json.RawMessage(`{
						"protocolVersion": "2025-11-25",
						"capabilities": {"tools": {}, "resources": {}}
					}`),
				}, nil
			case "resources/list", "resources/templates/list":
				return Response{}, &JSONRPCProtocolError{Code: -32601, Message: "method not found"}
			default:
				return Response{}, &JSONRPCProtocolError{Code: -32601, Message: "method not found"}
			}
		},
	}

	c := NewClient(tr, ClientOptions{})
	ctx := context.Background()

	// prompts not advertised -> no roundtrip and nil, nil
	prompts, err := c.ListPrompts(ctx)
	if err != nil || len(prompts) != 0 {
		t.Fatalf("expected nil, nil for unsupported prompts, got %+v, %v", prompts, err)
	}
	if tr.countMethod("prompts/list") != 0 {
		t.Fatalf("expected prompts/list not called when capability absent")
	}

	// resources advertised but server returns -32601 -> graceful degrade
	resources, err := c.ListResources(ctx)
	if err != nil || len(resources) != 0 {
		t.Fatalf("expected graceful degrade on -32601, got %+v, %v", resources, err)
	}
}

func TestParseResourceReadResultUTF8Truncation(t *testing.T) {
	longText := strings.Repeat("中", 200) // 600 bytes
	raw := json.RawMessage(`{"contents":[{"uri":"file:///zh.txt","mimeType":"text/plain","text":"` + longText + `"}]}`)
	res, err := ParseResourceReadResult(raw, 64)
	if err != nil {
		t.Fatalf("ParseResourceReadResult error: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true")
	}
	if !strings.HasSuffix(res.Text, "...[truncated]") {
		t.Fatalf("expected truncation marker, got %q", res.Text)
	}
}
