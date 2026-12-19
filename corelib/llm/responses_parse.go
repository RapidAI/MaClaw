package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ---------------------------------------------------------------------------
// Responses API response wire types (unexported)
// ---------------------------------------------------------------------------

type responsesAPIResponse struct {
	ID     string                   `json:"id"`
	Status string                   `json:"status,omitempty"`
	Output []responsesAPIOutputItem `json:"output"`
	Usage  *Usage                   `json:"usage,omitempty"`
}

type responsesAPIOutputItem struct {
	Type      string                    `json:"type"` // "message" or "function_call"
	Role      string                    `json:"role,omitempty"`
	Content   []responsesAPIContentPart `json:"content,omitempty"`
	CallID    string                    `json:"call_id,omitempty"`
	Name      string                    `json:"name,omitempty"`
	Arguments string                    `json:"arguments,omitempty"`
	// ID is the provider item identity (fc_...), distinct from call_id. Stream
	// argument events address the item by this id when output_index is omitted.
	ID string `json:"id,omitempty"`
	// OutputIndex is the position the provider gave this item in the stream.
	// Stream events address items by output_index, but response.output can
	// interleave reasoning and message items, so slice position is not that
	// index. Keeping the provider value lets the final snapshot merge onto the
	// item the deltas created instead of a same-positioned neighbour.
	OutputIndex *int `json:"output_index,omitempty"`
	// Summary is the user-displayable reasoning summary returned by Responses
	// reasoning items. It is intentionally distinct from private chain of thought.
	Summary []responsesAPIContentPart `json:"summary,omitempty"`
}

type responsesAPIReasoningOutputItem struct {
	Type    string                    `json:"type"`
	Summary []responsesAPIContentPart `json:"summary,omitempty"`
	Content []responsesAPIContentPart `json:"content,omitempty"`
}

// DisplaySummary returns the display-safe summary included by a Responses API
// provider. It never attempts to derive or request private chain-of-thought.
func (item responsesAPIReasoningOutputItem) DisplaySummary() string {
	switch strings.ToLower(strings.TrimSpace(item.Type)) {
	case "reasoning", "analysis", "reasoning_summary":
	default:
		return ""
	}
	parts := item.Summary
	if len(parts) == 0 {
		parts = item.Content
	}
	var out strings.Builder
	for _, part := range parts {
		switch part.Type {
		case "summary_text", "reasoning_text", "reasoning_content", "text", "output_text", "thinking":
			text := part.Text
			if text == "" {
				text = part.Content
			}
			out.WriteString(text)
		}
	}
	return out.String()
}

type responsesAPIContentPart struct {
	Type string `json:"type"` // "output_text" or provider-compatible text part
	Text string `json:"text"`
	// Some OpenAI-compatible Responses endpoints emit text under content rather
	// than text. Accept both so a valid vision reply cannot be misclassified as
	// an empty response.
	Content string `json:"content"`
}

type responsesAPIUsageEvent struct {
	Usage    *Usage `json:"usage,omitempty"`
	Response struct {
		Usage *Usage `json:"usage,omitempty"`
	} `json:"response,omitempty"`
}

// ExtractResponsesAPIUsageFromEventPayload extracts usage from Responses API
// streaming event payloads. Current providers usually place usage under
// response.usage on response.completed, while some proxies expose it at the
// top level.
func ExtractResponsesAPIUsageFromEventPayload(payload []byte) *Usage {
	var event responsesAPIUsageEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil
	}
	if event.Response.Usage != nil {
		return event.Response.Usage
	}
	return event.Usage
}

// ---------------------------------------------------------------------------
// Parsers
// ---------------------------------------------------------------------------

// ParseNonStreamResponsesAPIBody parses a Responses API JSON body into the
// internal Response type.
func ParseNonStreamResponsesAPIBody(body []byte) (*Response, error) {
	var wire responsesAPIResponse
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	msg := Message{Role: "assistant"}
	var textParts []string

	for _, item := range wire.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				switch part.Type {
				case "output_text", "text", "input_text":
					if text := strings.TrimSpace(part.Text); text != "" {
						textParts = append(textParts, text)
					} else if content := strings.TrimSpace(part.Content); content != "" {
						textParts = append(textParts, content)
					}
				}
			}
		case "function_call":
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				ID:   item.CallID,
				Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{
					Name:      item.Name,
					Arguments: item.Arguments,
				},
			})
		case "reasoning", "analysis", "reasoning_summary":
			reasoningItem := responsesAPIReasoningOutputItem{
				Type:    item.Type,
				Summary: item.Summary,
				Content: item.Content,
			}
			if summary := reasoningItem.DisplaySummary(); summary != "" {
				// Separate summaries from distinct reasoning items, mirroring
				// appendResponsesStreamReasoning's item separation.
				if msg.ReasoningContent != "" {
					msg.ReasoningContent += "\n"
				}
				msg.ReasoningContent += summary
			}
		}
	}

	// Compatible models put chain-of-thought in the answer as <think> blocks.
	// The chat-completions parser peels those into reasoning; a JSON Responses
	// body has to do the same or the bubble shows the raw thought.
	channelReasoning := msg.ReasoningContent
	visible, tagged := splitOpenAIThinkingTags(cleanDegenerationBeforeInlineThinkPeel(strings.Join(textParts, "")))
	msg.Content = CleanStreamDegenerationText(StripAllExtra(visible))
	if tagged = strings.TrimSpace(tagged); tagged != "" {
		if msg.ReasoningContent != "" {
			msg.ReasoningContent += "\n"
		}
		msg.ReasoningContent += tagged
		noteInlineThinkPark(&msg, channelReasoning, tagged)
	}
	msg.ReasoningContent = CleanStreamDegenerationText(StripModelProtocolTokens(msg.ReasoningContent))

	finishReason := "stop"
	if len(msg.ToolCalls) > 0 {
		finishReason = "tool_calls"
	}
	// status incomplete is the JSON form of the SSE response.incomplete event.
	// A provider that answers stream=true with one JSON body must not look
	// like a clean stop, or the caller will execute a cut-off program.
	if strings.EqualFold(strings.TrimSpace(wire.Status), "incomplete") {
		finishReason = "length"
	}
	finishReason, truncatedTools, truncatedToolArgs := filterStreamTruncatedToolCalls(&msg, finishReason)

	out := &Response{
		ResponseID: strings.TrimSpace(wire.ID),
		Choices:    []Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedToolArgs}},
		Usage:      wire.Usage,
	}
	// Official Responses failures are HTTP 200 with status "failed". The
	// non-stream retry after a stream error is this body. Leaving it as a
	// successful parse turns a temporary server_error into the step's answer.
	if strings.EqualFold(strings.TrimSpace(wire.Status), "failed") {
		return out, responsesStreamEventError(string(body))
	}
	return out, nil
}

// ParseNonStreamResponsesAPIResponse reads and parses a non-streaming
// Responses API HTTP response into the internal Response type.
func ParseNonStreamResponsesAPIResponse(resp *http.Response) (*Response, error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, newHTTPStatusError(resp.StatusCode, body)
	}
	return ParseNonStreamResponsesAPIBody(body)
}
