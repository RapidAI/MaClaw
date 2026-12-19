package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// StandardResponse represents a normalized successful MCP tool response.
type StandardResponse struct {
	Status   string `json:"status"` // always "ok"
	ServerID string `json:"server_id"`
	ToolName string `json:"tool_name"`
	Result   string `json:"result"` // original response content
}

// StandardError represents a normalized MCP error response.
type StandardError struct {
	Status       string `json:"status"` // always "error"
	ServerID     string `json:"server_id"`
	ToolName     string `json:"tool_name"`
	ErrorCode    string `json:"error_code"`    // category from ClassifyError
	ErrorMessage string `json:"error_message"` // human-readable description
}

// NewStandardError creates a StandardError with the status field pre-set to "error".
func NewStandardError(serverID, toolName, errorCode, errorMessage string) *StandardError {
	return &StandardError{
		Status:       "error",
		ServerID:     serverID,
		ToolName:     toolName,
		ErrorCode:    errorCode,
		ErrorMessage: errorMessage,
	}
}

// NormalizeResponse wraps a raw MCP response string into a StandardResponse.
// It detects MCP protocol errors (result.isError=true) in the rawResponse and
// converts them to StandardError with error_code "tool_error".
// Returns (*StandardResponse, nil) on success, or (nil, *StandardError) on error.
func NormalizeResponse(serverID, toolName, rawResponse string) (*StandardResponse, *StandardError) {
	// Try to detect MCP protocol errors (result.isError=true) in the raw response.
	if rawResponse != "" {
		var envelope struct {
			Result *struct {
				IsError bool `json:"isError"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(rawResponse), &envelope); err == nil {
			if envelope.Result != nil && envelope.Result.IsError {
				// Collect text content entries.
				var parts []string
				for _, c := range envelope.Result.Content {
					if c.Text != "" {
						parts = append(parts, c.Text)
					}
				}
				errMsg := "unknown tool error"
				if len(parts) > 0 {
					errMsg = strings.Join(parts, "; ")
				}
				return nil, NewStandardError(serverID, toolName, ErrTool, fmt.Sprintf("Tool error: %s", errMsg))
			}
		}
	}

	// No error detected — wrap as successful response.
	return &StandardResponse{
		Status:   "ok",
		ServerID: serverID,
		ToolName: toolName,
		Result:   rawResponse,
	}, nil
}

// ToolCallError is a completed tools/call. The transport returned a JSON-RPC
// error or result.isError, so the tool did not produce a successful body.
// Callers must not treat the message as lookup evidence.
type ToolCallError struct {
	Message string
}

func (e *ToolCallError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "unknown tool error"
	}
	return e.Message
}

// JSONRPCProtocolError is a JSON-RPC error object the peer returned. A
// tools/call that receives one finished: the server rejected the call. A
// timeout, a closed pipe, or an HTTP failure is a different error and must
// not use this type. Stdio transports have to keep this object intact;
// flattening it into an untyped Go error makes the semantic executor record
// an unobserved transport and hide the server message.
type JSONRPCProtocolError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *JSONRPCProtocolError) Error() string {
	if e == nil {
		return "JSON-RPC error"
	}
	return fmt.Sprintf("JSON-RPC error %d: %s", e.Code, e.Message)
}

// mcpRPCProtocolError carries the JSON-RPC error produced by the legacy HTTP
// postMCP path. Its Error text stays identical to the historical formatted
// string, while Unwrap lets errors.As recover the structured protocol error so
// Client.CallTool can project it to ToolCallError.
type mcpRPCProtocolError struct {
	protocol JSONRPCProtocolError
}

func (e *mcpRPCProtocolError) Error() string {
	return fmt.Sprintf("MCP JSON-RPC error (code %d): %s", e.protocol.Code, e.protocol.Message)
}

func (e *mcpRPCProtocolError) Unwrap() error {
	return &e.protocol
}

// AsToolCallError projects the protocol error the same way ToolCallContent
// does for an intact envelope. An empty message becomes "mcp tool call failed".
func (e *JSONRPCProtocolError) AsToolCallError() *ToolCallError {
	message := ""
	if e != nil {
		message = strings.TrimSpace(e.Message)
	}
	if message == "" {
		message = "mcp tool call failed"
	}
	return &ToolCallError{Message: message}
}

// JSONRPCToolCallError reports a completed tools/call rejection carried by
// err. Other errors, including a wrapped transport failure, are not one.
func JSONRPCToolCallError(err error) (*ToolCallError, bool) {
	var protocol *JSONRPCProtocolError
	if err == nil || !errors.As(err, &protocol) || protocol == nil {
		return nil, false
	}
	return protocol.AsToolCallError(), true
}

// ToolCallContent projects a tools/call payload to the tool body. Remote
// transports return a JSON-RPC envelope; local transports return the result
// object. Neither envelope, server id, nor tool name is part of the body.
// Text content is joined in order. A payload that is not a tool result is
// returned unchanged. isError and a JSON-RPC error are ToolCallError.
func ToolCallContent(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return raw, nil
	}
	if rawErr, ok := envelope["error"]; ok && !jsonRawNull(rawErr) {
		return "", &ToolCallError{Message: jsonRPCErrorMessage(rawErr)}
	}
	resultRaw := json.RawMessage(raw)
	if rawResult, ok := envelope["result"]; ok {
		if jsonRawNull(rawResult) {
			return "", nil
		}
		resultRaw = rawResult
	} else if _, ok := envelope["content"]; !ok {
		if _, ok := envelope["isError"]; !ok {
			return raw, nil
		}
	}
	return projectMCPToolResult(resultRaw)
}

func projectMCPToolResult(raw json.RawMessage) (string, error) {
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return text, nil
		}
	}
	var result struct {
		Content json.RawMessage `json:"content"`
		IsError bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return string(raw), nil
	}
	texts := mcpTextContent(result.Content)
	if result.IsError {
		message := strings.Join(texts, "\n")
		if strings.TrimSpace(message) == "" {
			message = "unknown tool error"
		}
		return "", &ToolCallError{Message: message}
	}
	if len(texts) > 0 {
		return strings.Join(texts, "\n"), nil
	}
	return string(slimMCPBinary(raw)), nil
}

// slimMCPBinary drops long image and audio payloads. A short value stays so
// the caller can still see the content type. A multi-megabyte data URL does
// not go back to the bot.
func slimMCPBinary(raw json.RawMessage) json.RawMessage {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}
	slimmed := slimMCPValue(value)
	out, err := json.Marshal(slimmed)
	if err != nil {
		return raw
	}
	return out
}

func slimMCPValue(value any) any {
	switch item := value.(type) {
	case map[string]any:
		kind, _ := item["type"].(string)
		if data, ok := item["data"].(string); ok && (kind == "image" || kind == "audio") && len(data) > 200 {
			item["data"] = ""
		}
		for key, child := range item {
			item[key] = slimMCPValue(child)
		}
		return item
	case []any:
		for i, child := range item {
			item[i] = slimMCPValue(child)
		}
		return item
	default:
		return value
	}
}

func mcpTextContent(raw json.RawMessage) []string {
	if jsonRawNull(raw) {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []string{text}
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Resource struct {
			URI  string `json:"uri"`
			Text string `json:"text"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type == "resource" {
			if text := strings.TrimSpace(part.Resource.Text); text != "" {
				texts = append(texts, text)
			} else if uri := strings.TrimSpace(part.Resource.URI); uri != "" {
				texts = append(texts, uri)
			}
			continue
		}
		if strings.TrimSpace(part.Text) == "" {
			continue
		}
		if part.Type != "" && part.Type != "text" {
			continue
		}
		texts = append(texts, part.Text)
	}
	return texts
}

func jsonRPCErrorMessage(raw json.RawMessage) string {
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &body); err == nil {
		if message := strings.TrimSpace(body.Message); message != "" {
			return message
		}
	}
	return "mcp tool call failed"
}

func jsonRawNull(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null"
}

// FormatForLLM formats a StandardResponse or StandardError as a human-readable
// string suitable for returning to the LLM.
//
// For success: "[MCP OK] server={serverID} tool={toolName}\n{result}"
// For error:   "[MCP ERROR] server={serverID} tool={toolName} code={errorCode}\n{errorMessage}"
//
// If both resp and err are nil, returns an empty string.
// If both are provided, the error takes precedence.
func FormatForLLM(resp *StandardResponse, err *StandardError) string {
	if err != nil {
		return fmt.Sprintf("[MCP ERROR] server=%s tool=%s code=%s\n%s",
			err.ServerID, err.ToolName, err.ErrorCode, err.ErrorMessage)
	}
	if resp != nil {
		return fmt.Sprintf("[MCP OK] server=%s tool=%s\n%s",
			resp.ServerID, resp.ToolName, resp.Result)
	}
	return ""
}
