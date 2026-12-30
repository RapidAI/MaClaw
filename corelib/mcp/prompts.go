package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// PromptArgument describes one parameter accepted by an MCP prompt template.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt represents one MCP prompt template returned by prompts/list.
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// PromptEmbeddedResource captures an embedded resource inside a prompt message.
type PromptEmbeddedResource struct {
	URI         string `json:"uri"`
	MIMEType    string `json:"mimeType,omitempty"`
	Text        string `json:"text,omitempty"`
	BlobSummary string `json:"blobSummary,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// PromptMessage represents one normalized message returned by prompts/get.
type PromptMessage struct {
	Role             string                  `json:"role"`
	Text             string                  `json:"text,omitempty"`
	EmbeddedResource *PromptEmbeddedResource `json:"embeddedResource,omitempty"`
	Truncated        bool                    `json:"truncated,omitempty"`
}

// PromptResult is the normalized output of prompts/get.
type PromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
	Text        string          `json:"text"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// ParsePromptsList parses a prompts/list payload (bare result or JSON-RPC
// envelope).
func ParsePromptsList(raw json.RawMessage) ([]Prompt, error) {
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return nil, nil
	}
	var payload struct {
		Prompts json.RawMessage `json:"prompts"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil {
		return nil, fmt.Errorf("MCP prompts/list result: %w", err)
	}
	trimmed := bytes.TrimSpace(payload.Prompts)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var wire []Prompt
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, fmt.Errorf("MCP prompts/list prompts: %w", err)
	}
	out := make([]Prompt, 0, len(wire))
	for _, p := range wire {
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// ParsePromptGetResult parses and normalizes a prompts/get payload, enforcing
// maxBytes UTF-8 truncation and summarizing binary payloads.
func ParsePromptGetResult(raw json.RawMessage, maxBytes int) (PromptResult, error) {
	if maxBytes == 0 {
		maxBytes = DefaultToolResultBytes
	}
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return PromptResult{}, nil
	}
	var payload struct {
		Description string `json:"description"`
		Messages    []struct {
			Role    string `json:"role"`
			Content struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Data     string `json:"data"`
				MIMEType string `json:"mimeType"`
				Resource *struct {
					URI      string `json:"uri"`
					MIMEType string `json:"mimeType"`
					Text     string `json:"text"`
					Blob     string `json:"blob"`
				} `json:"resource"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil {
		return PromptResult{}, fmt.Errorf("MCP prompts/get result: %w", err)
	}
	res := PromptResult{
		Description: strings.TrimSpace(payload.Description),
		Messages:    make([]PromptMessage, 0, len(payload.Messages)),
	}
	var combined []string
	remaining := maxBytes
	consumeText := func(s string) (string, bool) {
		if maxBytes <= 0 {
			return s, false
		}
		if remaining <= 0 {
			return "", true
		}
		out, cut := TruncateUTF8(s, remaining)
		if cut {
			remaining = 0
			return out, true
		}
		remaining -= len(out)
		return out, false
	}

	for _, item := range payload.Messages {
		role := strings.TrimSpace(item.Role)
		if role == "" {
			role = "user"
		}
		msg := PromptMessage{Role: role}
		switch strings.TrimSpace(item.Content.Type) {
		case "", "text":
			text, cut := consumeText(item.Content.Text)
			msg.Text = text
			if cut {
				msg.Truncated = true
				res.Truncated = true
			}
			if text != "" {
				combined = append(combined, text)
			}
		case "resource":
			if item.Content.Resource != nil {
				r := item.Content.Resource
				emb := &PromptEmbeddedResource{
					URI:      strings.TrimSpace(r.URI),
					MIMEType: strings.TrimSpace(r.MIMEType),
				}
				if r.Text != "" {
					text, cut := consumeText(r.Text)
					emb.Text = text
					if cut {
						emb.Truncated = true
						msg.Truncated = true
						res.Truncated = true
					}
					if text != "" {
						combined = append(combined, text)
					}
				} else if strings.TrimSpace(r.Blob) != "" {
					emb.BlobSummary = SummarizeBlob(emb.MIMEType, r.Blob)
					combined = append(combined, emb.BlobSummary)
				}
				msg.EmbeddedResource = emb
			}
		case "image", "audio":
			summary := SummarizeBlob(item.Content.MIMEType, item.Content.Data)
			msg.Text = summary
			combined = append(combined, summary)
		default:
			if item.Content.Text != "" {
				text, cut := consumeText(item.Content.Text)
				msg.Text = text
				if cut {
					msg.Truncated = true
					res.Truncated = true
				}
				if text != "" {
					combined = append(combined, text)
				}
			}
		}
		res.Messages = append(res.Messages, msg)
	}
	joined := strings.Join(combined, "\n\n")
	if maxBytes > 0 {
		var cut bool
		joined, cut = TruncateUTF8(joined, maxBytes)
		if cut {
			res.Truncated = true
		}
	}
	res.Text = joined
	return res, nil
}

// ListPrompts returns the server's prompt templates, following nextCursor
// until completion. If unsupported or -32601, returns nil, nil.
func (c *Client) ListPrompts(ctx context.Context) ([]Prompt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	if !caps.Prompts {
		return nil, nil
	}
	var prompts []Prompt
	seenNames := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.roundTrip(ctx, "prompts/list", params, true)
		if err != nil {
			if IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := ParsePromptsList(resp.Result)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenNames[item.Name] {
				continue
			}
			seenNames[item.Name] = true
			prompts = append(prompts, item)
		}
		next := NextCursor(resp.Result)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP prompts/list returned repeated cursor %q", next)
		}
		if page+1 >= c.maxPages {
			return nil, fmt.Errorf("MCP prompts/list exceeded %d page limit", c.maxPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return prompts, nil
}

// GetPrompt resolves a named prompt template with optional string arguments.
func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]string) (PromptResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return PromptResult{}, errors.New("mcp prompt name is required")
	}
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	resp, err := c.roundTrip(ctx, "prompts/get", params, true)
	if err != nil {
		return PromptResult{}, err
	}
	return ParsePromptGetResult(resp.Result, c.maxResultBytes)
}
