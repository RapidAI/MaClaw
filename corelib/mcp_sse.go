package corelib

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	mcpssesub "github.com/RapidAI/CodeClaw/corelib/mcp/sse"
)

// ParseMCPResponse reads an HTTP response body and extracts the JSON-RPC
// payload. It handles both plain JSON responses (Content-Type: application/json)
// and SSE/Streamable HTTP responses (Content-Type: text/event-stream).
//
// MCP Streamable HTTP servers (e.g. 智谱 BigModel) return SSE frames like:
//
//	id:1
//	event:message
//	data:{"jsonrpc":"2.0","id":1,"result":{...}}
//
// This function extracts the JSON from the "data:" line of "event:message" frames.
//
// maxBytes limits how much of the body is read (0 = 256KB default). A body
// larger than the limit is rejected with an error instead of being silently
// truncated into an unparseable result. SSE parsing is delegated to the shared
// parser in corelib/mcp/sse, which has no 64 KiB line cap.
func ParseMCPResponse(body io.Reader, contentType string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read MCP response body: %w", err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("MCP response body exceeds the %d byte limit", maxBytes)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty MCP response body")
	}

	ct := strings.ToLower(contentType)

	// Plain JSON response — return as-is.
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		return raw, nil
	}

	// SSE / Streamable HTTP response — parse SSE frames.
	if strings.Contains(ct, "text/event-stream") {
		return ParseSSEMessageData(raw)
	}

	// Unknown content type — try JSON first, then SSE fallback.
	if json.Valid(raw) {
		return raw, nil
	}
	if result, sseErr := ParseSSEMessageData(raw); sseErr == nil {
		return result, nil
	}

	return raw, nil
}

// ParseSSEMessageData extracts the JSON-RPC payload from an SSE byte stream.
// It looks for "event:message" lines followed by "data:{...}" lines.
// Falls back to the last "data:" line if no "event:message" is found.
//
// Per the SSE spec, a single event's data can span multiple "data:" lines,
// which are concatenated with newlines. This function handles that case.
//
// Deprecated: the shared MCP HTTP transport uses the parser in
// corelib/mcp/sse directly; this wrapper is kept for existing callers.
func ParseSSEMessageData(raw []byte) ([]byte, error) {
	return mcpssesub.MessageData(raw)
}
