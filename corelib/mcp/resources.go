package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Resource represents one static MCP resource returned by resources/list.
type Resource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
	Size        *int64 `json:"size,omitempty"`
}

// ResourceTemplate represents one parameterized MCP resource template returned
// by resources/templates/list.
type ResourceTemplate struct {
	URITemplate string `json:"uriTemplate"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
}

// ResourceContent represents one normalized content item returned by
// resources/read.
type ResourceContent struct {
	URI         string `json:"uri"`
	MIMEType    string `json:"mimeType,omitempty"`
	Text        string `json:"text,omitempty"`
	BlobSummary string `json:"blobSummary,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// ResourceReadResult is the normalized output of resources/read.
type ResourceReadResult struct {
	Contents  []ResourceContent `json:"contents"`
	Text      string            `json:"text"`
	Truncated bool              `json:"truncated,omitempty"`
}

// ParseResourcesList parses a resources/list payload (bare result or JSON-RPC
// envelope).
func ParseResourcesList(raw json.RawMessage) ([]Resource, error) {
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return nil, nil
	}
	var payload struct {
		Resources json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil {
		return nil, fmt.Errorf("MCP resources/list result: %w", err)
	}
	trimmed := bytes.TrimSpace(payload.Resources)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var wire []Resource
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, fmt.Errorf("MCP resources/list resources: %w", err)
	}
	out := make([]Resource, 0, len(wire))
	for _, r := range wire {
		r.URI = strings.TrimSpace(r.URI)
		r.Name = strings.TrimSpace(r.Name)
		if r.URI == "" {
			continue
		}
		if r.Name == "" {
			r.Name = r.URI
		}
		out = append(out, r)
	}
	return out, nil
}

// ParseResourceTemplatesList parses a resources/templates/list payload (bare
// result or JSON-RPC envelope).
func ParseResourceTemplatesList(raw json.RawMessage) ([]ResourceTemplate, error) {
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return nil, nil
	}
	var payload struct {
		ResourceTemplates json.RawMessage `json:"resourceTemplates"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil {
		return nil, fmt.Errorf("MCP resources/templates/list result: %w", err)
	}
	trimmed := bytes.TrimSpace(payload.ResourceTemplates)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var wire []ResourceTemplate
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, fmt.Errorf("MCP resources/templates/list resourceTemplates: %w", err)
	}
	out := make([]ResourceTemplate, 0, len(wire))
	for _, rt := range wire {
		rt.URITemplate = strings.TrimSpace(rt.URITemplate)
		rt.Name = strings.TrimSpace(rt.Name)
		if rt.URITemplate == "" {
			continue
		}
		if rt.Name == "" {
			rt.Name = rt.URITemplate
		}
		out = append(out, rt)
	}
	return out, nil
}

// ParseResourceReadResult parses and normalizes a resources/read payload,
// applying maxBytes UTF-8 truncation and replacing binary blobs with summaries.
func ParseResourceReadResult(raw json.RawMessage, maxBytes int) (ResourceReadResult, error) {
	if maxBytes == 0 {
		maxBytes = DefaultToolResultBytes
	}
	inner := unwrapMCPResult(raw)
	if len(inner) == 0 {
		return ResourceReadResult{}, nil
	}
	var payload struct {
		Contents []struct {
			URI      string `json:"uri"`
			MIMEType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(inner, &payload); err != nil {
		return ResourceReadResult{}, fmt.Errorf("MCP resources/read result: %w", err)
	}
	res := ResourceReadResult{
		Contents: make([]ResourceContent, 0, len(payload.Contents)),
	}
	var parts []string
	remaining := maxBytes
	for _, item := range payload.Contents {
		content := ResourceContent{
			URI:      strings.TrimSpace(item.URI),
			MIMEType: strings.TrimSpace(item.MIMEType),
		}
		if item.Text != "" {
			text := item.Text
			if maxBytes > 0 {
				if remaining <= 0 {
					content.Truncated = true
					res.Truncated = true
					text = ""
				} else {
					var cut bool
					text, cut = TruncateUTF8(text, remaining)
					if cut {
						content.Truncated = true
						res.Truncated = true
						remaining = 0
					} else {
						remaining -= len(text)
					}
				}
			}
			content.Text = text
			if text != "" {
				parts = append(parts, text)
			}
		} else if strings.TrimSpace(item.Blob) != "" {
			summary := SummarizeBlob(content.MIMEType, item.Blob)
			content.BlobSummary = summary
			parts = append(parts, summary)
		}
		res.Contents = append(res.Contents, content)
	}
	joined := strings.Join(parts, "\n\n")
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

// ListResources returns the server's static resources, following nextCursor
// until completion. If the server does not advertise resources capability or
// returns -32601 (Method not found), it degrades gracefully to nil, nil.
func (c *Client) ListResources(ctx context.Context) ([]Resource, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	if !caps.Resources {
		return nil, nil
	}
	var resources []Resource
	seenURIs := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.roundTrip(ctx, "resources/list", params, true)
		if err != nil {
			if IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := ParseResourcesList(resp.Result)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seenURIs[item.URI] {
				continue
			}
			seenURIs[item.URI] = true
			resources = append(resources, item)
		}
		next := NextCursor(resp.Result)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/list returned repeated cursor %q", next)
		}
		if page+1 >= c.maxPages {
			return nil, fmt.Errorf("MCP resources/list exceeded %d page limit", c.maxPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return resources, nil
}

// ListResourceTemplates returns the server's parameterized resource templates,
// following nextCursor until completion. If unsupported or -32601, returns
// nil, nil.
func (c *Client) ListResourceTemplates(ctx context.Context) ([]ResourceTemplate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	if !caps.Resources {
		return nil, nil
	}
	var templates []ResourceTemplate
	seen := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		resp, err := c.roundTrip(ctx, "resources/templates/list", params, true)
		if err != nil {
			if IsMethodNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		items, err := ParseResourceTemplatesList(resp.Result)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if seen[item.URITemplate] {
				continue
			}
			seen[item.URITemplate] = true
			templates = append(templates, item)
		}
		next := NextCursor(resp.Result)
		if next == "" {
			break
		}
		if next == cursor || seenCursors[next] {
			return nil, fmt.Errorf("MCP resources/templates/list returned repeated cursor %q", next)
		}
		if page+1 >= c.maxPages {
			return nil, fmt.Errorf("MCP resources/templates/list exceeded %d page limit", c.maxPages)
		}
		seenCursors[next] = true
		cursor = next
	}
	return templates, nil
}

// ReadResource reads a single resource URI from the server and normalizes text
// and binary payloads within the Client's result byte cap.
func (c *Client) ReadResource(ctx context.Context, uri string) (ResourceReadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return ResourceReadResult{}, errors.New("mcp resource uri is required")
	}
	resp, err := c.roundTrip(ctx, "resources/read", map[string]any{"uri": uri}, true)
	if err != nil {
		return ResourceReadResult{}, err
	}
	return ParseResourceReadResult(resp.Result, c.maxResultBytes)
}
