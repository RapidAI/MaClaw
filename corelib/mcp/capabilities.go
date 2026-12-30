package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Canonical MCP protocol method names shared by clients and servers so
// callers outside corelib/mcp reference these constants instead of spelling
// protocol literals.
const (
	MethodToolsList         = "tools/list"
	MethodToolsCall         = "tools/call"
	MethodNotificationsInit = "notifications/initialized"
)

// ServerCapabilities captures the MCP server capabilities advertised in the
// initialize response.
type ServerCapabilities struct {
	Tools                bool `json:"tools"`
	ToolsListChanged     bool `json:"tools_list_changed,omitempty"`
	Resources            bool `json:"resources"`
	ResourcesSubscribe   bool `json:"resources_subscribe,omitempty"`
	ResourcesListChanged bool `json:"resources_list_changed,omitempty"`
	Prompts              bool `json:"prompts"`
	PromptsListChanged   bool `json:"prompts_list_changed,omitempty"`
}

// unwrapMCPResult accepts either a bare JSON-RPC result object or a full
// JSON-RPC response envelope (`{"jsonrpc":"2.0","id":...,"result":{...}}`) and
// returns the inner result bytes.
func unwrapMCPResult(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(trimmed, &env); err == nil && len(bytes.TrimSpace(env.Result)) > 0 {
		return bytes.TrimSpace(env.Result)
	}
	return trimmed
}

// ParseServerCapabilities extracts server capabilities from an initialize
// response (either the raw result object or a full JSON-RPC envelope).
func ParseServerCapabilities(raw json.RawMessage) ServerCapabilities {
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return ServerCapabilities{}
	}
	var payload struct {
		Capabilities *struct {
			Tools *struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
			Resources *struct {
				Subscribe   bool `json:"subscribe"`
				ListChanged bool `json:"listChanged"`
			} `json:"resources"`
			Prompts *struct {
				ListChanged bool `json:"listChanged"`
			} `json:"prompts"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil || payload.Capabilities == nil {
		return ServerCapabilities{}
	}
	caps := ServerCapabilities{}
	if payload.Capabilities.Tools != nil {
		caps.Tools = true
		caps.ToolsListChanged = payload.Capabilities.Tools.ListChanged
	}
	if payload.Capabilities.Resources != nil {
		caps.Resources = true
		caps.ResourcesSubscribe = payload.Capabilities.Resources.Subscribe
		caps.ResourcesListChanged = payload.Capabilities.Resources.ListChanged
	}
	if payload.Capabilities.Prompts != nil {
		caps.Prompts = true
		caps.PromptsListChanged = payload.Capabilities.Prompts.ListChanged
	}
	return caps
}

// IsMethodNotFound reports whether err represents JSON-RPC -32601 (Method not
// found). Clients use this to gracefully degrade when a server does not
// implement optional resources/* or prompts/* methods.
func IsMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	var protocol *JSONRPCProtocolError
	if errors.As(err, &protocol) && protocol != nil {
		return protocol.Code == -32601
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "-32601") || strings.Contains(msg, "method not found")
}

// NextCursor extracts nextCursor from an MCP list response (raw result or
// JSON-RPC envelope).
func NextCursor(raw json.RawMessage) string {
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return ""
	}
	var page struct {
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal(inner, &page); err != nil {
		return ""
	}
	return strings.TrimSpace(page.NextCursor)
}

// TruncateUTF8 cuts text at a UTF-8 rune boundary when it exceeds limit bytes
// and appends an explicit truncation marker. A non-positive limit disables
// truncation.
func TruncateUTF8(text string, limit int) (string, bool) {
	if limit <= 0 || len(text) <= limit {
		return text, false
	}
	const marker = "\n...[truncated]"
	cut := limit
	if cut > len(marker) {
		cut -= len(marker)
	}
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + marker, true
}

// SummarizeBlob returns a compact human- and model-readable summary for a
// base64-encoded binary MCP payload without retaining raw binary data.
func SummarizeBlob(mimeType, b64 string) string {
	mimeType = strings.TrimSpace(mimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	clean := strings.TrimSpace(b64)
	if clean == "" {
		return fmt.Sprintf("[binary %s, 0 bytes]", mimeType)
	}
	decodedLen := base64.StdEncoding.DecodedLen(len(clean))
	if strings.HasSuffix(clean, "==") && decodedLen >= 2 {
		decodedLen -= 2
	} else if strings.HasSuffix(clean, "=") && decodedLen >= 1 {
		decodedLen--
	}
	return fmt.Sprintf("[binary %s, %d bytes]", mimeType, decodedLen)
}

// NewJSONRPCRequest builds a standard JSON-RPC 2.0 request envelope map.
func NewJSONRPCRequest(id int, method string, params map[string]interface{}) map[string]interface{} {
	req := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	return req
}

// NewInitializedNotification builds the MCP notifications/initialized envelope.
func NewInitializedNotification() map[string]interface{} {
	return map[string]interface{}{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}
}

func paginateClientList[T any](
	ctx context.Context,
	c *Client,
	method string,
	capEnabled func(ServerCapabilities) bool,
	parse func(json.RawMessage) ([]T, error),
	keyFn func(T) string,
) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	if !capEnabled(caps) {
		return nil, nil
	}
	var all []T
	seenKeys := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.roundTrip(ctx, method, params, true)
		if err != nil {
			if IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := parse(resp.Result)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			k := keyFn(item)
			if seenKeys[k] {
				continue
			}
			seenKeys[k] = true
			all = append(all, item)
		}
		next := NextCursor(resp.Result)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP %s returned repeated cursor %q", method, next)
		}
		if page+1 >= c.maxPages {
			return nil, fmt.Errorf("MCP %s exceeded %d page limit", method, c.maxPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return all, nil
}
