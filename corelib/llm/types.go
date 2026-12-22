package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// Shared LLM types for both stream and non-stream responses

type Response struct {
	// ResponseID is the provider-issued correlation for this concrete model
	// response. Hosts may use it to bind a request-local dynamic tool surface;
	// it is never derived from tool-call arguments or a local loop ID.
	ResponseID    string   `json:"id,omitempty"`
	Choices       []Choice `json:"choices"`
	Usage         *Usage   `json:"usage,omitempty"`
	LocalCacheHit bool     `json:"-"`
	// SystemFingerprint is the provider's build stamp (llama.cpp b<ver>-<sha>),
	// in-process only so it never enters request or cache payloads.
	SystemFingerprint string `json:"-"`
}

type Choice struct {
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`

	// TruncatedToolNames lists tool names whose JSON arguments were
	// incomplete (output token limit hit) and were removed by
	// filterTruncatedToolCalls. Non-nil means the agent loop should
	// treat this as a recoverable error: inject a system message with
	// the truncation hint and continue the loop so the LLM can retry
	// with shorter arguments.
	// This is NOT serialized — it is an in-process signal only.
	TruncatedToolNames []string `json:"-"`

	// TruncatedToolArgs maps tool name to its raw (incomplete) JSON argument
	// string for truncated tool calls. This allows the agent loop to attempt
	// best-effort partial execution (e.g. extracting path and partial content
	// from a truncated write_file call and writing the partial content to disk).
	// This is NOT serialized — it is an in-process signal only.
	TruncatedToolArgs map[string]string `json:"-"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
	// ThoughtSignature is the Gemini thought signature that must be replayed
	// on this function call. Gemini 3+ rejects the next turn when it is dropped.
	ThoughtSignature string `json:"thought_signature,omitempty"`
	// GoogleFunctionCallID is generateContent functionCall.id when the model
	// sent one. The next functionResponse must echo it. Empty means the model
	// did not send an id; the local tool-call id is not a substitute.
	GoogleFunctionCallID string `json:"google_function_call_id,omitempty"`
}

type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	// ThoughtSignature is replayed on the next request. Gemini attaches it to
	// the visible text part. DeepSeek's Anthropic thinking block uses the same
	// field so a tool continuation can pass the signature back with the
	// thinking text. Tool-call signatures stay on ToolCall.
	ThoughtSignature string      `json:"thought_signature,omitempty"`
	RawContent       interface{} `json:"-"`
	// ThinkParked is set when ReasoningContent includes a scratchpad peeled out
	// of a think block. An empty Content must not copy that merged lane back
	// into the answer. ReasoningChannel is the provider reasoning channel
	// before that peel was joined, and is the only text that promotion may copy.
	ThinkParked      bool   `json:"think_parked,omitempty"`
	ReasoningChannel string `json:"-"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`     // OpenAI style
	CompletionTokens int `json:"completion_tokens"` // OpenAI style
	TotalTokens      int `json:"total_tokens"`      // OpenAI style

	InputTokens  int `json:"input_tokens,omitempty"`  // Anthropic style
	OutputTokens int `json:"output_tokens,omitempty"` // Anthropic style

	CachedInputTokens int `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int `json:"cache_write_tokens,omitempty"`

	// CreditsDeducted is the credits the Maclaw hub actually removed from the
	// caller's grant for this request. Nil means the server did not report a
	// debit (another provider, or settlement did not finish). A pointer to 0
	// is a settled free request, not a missing field.
	CreditsDeducted *float64 `json:"credits_deducted,omitempty"`

	// InputReported / OutputReported are true when the provider payload
	// contained that directional leg (including an explicit zero). Hosts must
	// not locally estimate a reported zero; that would diverge from HubCenter.
	InputReported  bool `json:"-"`
	OutputReported bool `json:"-"`
}

func (u *Usage) UnmarshalJSON(data []byte) error {
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	*u = usageFromFields(corelib.ParseLLMUsageFields(payload))
	if raw, ok := payload["credits_deducted"]; ok {
		if credits, ok := jsonCreditsDeducted(raw); ok {
			u.CreditsDeducted = &credits
		}
	}
	return nil
}

func jsonCreditsDeducted(raw any) (float64, bool) {
	var credits float64
	switch v := raw.(type) {
	case float64:
		credits = v
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return 0, false
		}
		credits = parsed
	default:
		return 0, false
	}
	if math.IsNaN(credits) || math.IsInf(credits, 0) || credits < 0 {
		return 0, false
	}
	return credits, true
}

func usageFromFields(fields corelib.LLMUsageFields) Usage {
	u := Usage{
		PromptTokens:      int(fields.Input),
		CompletionTokens:  int(fields.Output),
		TotalTokens:       int(fields.Total),
		InputTokens:       int(fields.Input),
		OutputTokens:      int(fields.Output),
		CachedInputTokens: int(fields.Cached),
		CacheWriteTokens:  int(fields.Written),
		InputReported:     fields.InputObserved,
		OutputReported:    fields.OutputObserved,
	}
	if u.TotalTokens <= 0 {
		u.TotalTokens = u.PromptTokens + u.CompletionTokens
	}
	return u
}

// usageFromPositiveCounts maps SDK typed counters onto the shared parser.
// Typed OpenAI structs use 0 for both "missing" and "zero", so only positive
// legs are passed through; explicit zeros must come from raw JSON instead.
func usageFromPositiveCounts(prompt, completion, total int64) *Usage {
	m := make(map[string]interface{}, 3)
	if prompt > 0 {
		m["prompt_tokens"] = prompt
	}
	if completion > 0 {
		m["completion_tokens"] = completion
	}
	if total > 0 {
		m["total_tokens"] = total
	}
	if len(m) == 0 {
		return nil
	}
	u := usageFromFields(corelib.ParseLLMUsageFields(m))
	return &u
}

type openAIWireResponse struct {
	ID                string             `json:"id,omitempty"`
	Object            string             `json:"object,omitempty"`
	Created           int64              `json:"created,omitempty"`
	Model             string             `json:"model,omitempty"`
	SystemFingerprint string             `json:"system_fingerprint,omitempty"`
	Choices           []openAIWireChoice `json:"choices"`
	Usage             *Usage             `json:"usage,omitempty"`
}

type openAIWireChoice struct {
	Index        int               `json:"index,omitempty"`
	Message      openAIWireMessage `json:"message"`
	FinishReason string            `json:"finish_reason"`
}

type openAIWireMessage struct {
	Role             string      `json:"role"`
	Content          interface{} `json:"content"`
	ReasoningContent string      `json:"reasoning_content,omitempty"`
	// Some OpenAI-compatible providers use these aliases instead of
	// reasoning_content. They are display-safe provider output and are kept in
	// the same lane as the canonical field.
	Reasoning        string     `json:"reasoning,omitempty"`
	Thinking         string     `json:"thinking,omitempty"`
	ThoughtSignature string     `json:"thought_signature,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	FunctionCall     *struct {
		Name      string          `json:"name,omitempty"`
		Arguments json.RawMessage `json:"arguments,omitempty"`
	} `json:"function_call,omitempty"`
}

func openAIReasoningText(reasoningContent, reasoning, thinking string) string {
	if reasoningContent != "" {
		return reasoningContent
	}
	if reasoning != "" {
		return reasoning
	}
	return thinking
}

// AnswerFromReasoningOnly returns the document a parser should read from a
// reasoning channel. Visible text outside <think> wins. A channel that is
// only a think block returns the inside, because that is where the document
// was written. Chat display keeps that block in the reasoning lane.
func AnswerFromReasoningOnly(reasoning string) string {
	reasoning = strings.TrimSpace(reasoning)
	if reasoning == "" {
		return ""
	}
	visible, inner := splitOpenAIThinkingTags(reasoning)
	if strings.TrimSpace(visible) != "" {
		return strings.TrimSpace(visible)
	}
	if strings.TrimSpace(inner) != "" {
		return strings.TrimSpace(inner)
	}
	return reasoning
}

// openAIFlexibleText reads a provider field that is either a string or a
// list of text or thinking blocks, and joins both lanes. Decoding the field
// as a string used to fail the whole chunk, so the tokens were counted and
// then discarded.
func openAIFlexibleText(raw json.RawMessage) string {
	visible, think := openAIFlexibleParts(raw)
	return mergeOpenAIReasoningText(visible, think)
}

// openAIFlexibleParts splits one provider field into visible text and
// thinking text. A number or other scalar is not text: stringifying it used
// to invent a body from a typed delta.
func openAIFlexibleParts(raw json.RawMessage) (visible, think string) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, ""
	}
	var generic interface{}
	if json.Unmarshal(raw, &generic) != nil {
		return "", ""
	}
	switch body := generic.(type) {
	case []interface{}:
		visible, think, _ = normalizeOpenAIMessageContent(body)
	case map[string]interface{}:
		visible, think, _ = normalizeOpenAIMessageContent([]interface{}{body})
	default:
		return "", ""
	}
	return visible, think
}

func splitOpenAIThinkingTags(content string) (visible string, reasoning string) {
	visible, reasoning = SplitInlineThinkTags(content)
	return strings.TrimSpace(visible), reasoning
}

// noteInlineThinkPark marks a message whose reasoning lane contains a scratchpad
// peeled out of a think block. channel is the provider reasoning channel
// before that peel is joined, so a later empty-content promotion can copy the
// answer without also copying the scratchpad.
func noteInlineThinkPark(msg *Message, channel, tagged string) {
	if msg == nil || strings.TrimSpace(tagged) == "" {
		return
	}
	msg.ThinkParked = true
	if strings.TrimSpace(msg.ReasoningChannel) == "" {
		msg.ReasoningChannel = channel
	}
}

func mergeOpenAIReasoningText(explicit, tagged string) string {
	if strings.TrimSpace(explicit) == "" {
		explicit = ""
	}
	if strings.TrimSpace(tagged) == "" {
		tagged = ""
	}
	switch {
	case explicit == "":
		return tagged
	case tagged == "", explicit == tagged, strings.Contains(explicit, tagged):
		return explicit
	case strings.Contains(tagged, explicit):
		return tagged
	default:
		return explicit + "\n" + tagged
	}
}

// TokenCallback is called with each text delta from the LLM streaming response.
type TokenCallback func(delta string)

// Anthropic specific structures

type AnthropicContentBlock struct {
	Type      string      `json:"type"`
	Text      string      `json:"text,omitempty"`
	Thinking  string      `json:"thinking,omitempty"`
	Signature string      `json:"signature,omitempty"`
	ID        string      `json:"id,omitempty"`
	Name      string      `json:"name,omitempty"`
	Input     interface{} `json:"input,omitempty"`
}

// ParseNonStreamAnthropicResponse handles the fallback case where the provider
// returned a normal JSON response instead of SSE for Anthropic protocol.
func ParseNonStreamAnthropicResponse(resp *http.Response) (*Response, error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, newHTTPStatusError(resp.StatusCode, body)
	}
	return parseAnthropicResponseBody(body)
}

// normalizeOpenAIMessageContent folds one OpenAI message.content value into
// visible text and reasoning text. A string returns as-is. An array folds its
// blocks in order: text blocks (text, input_text, output_text) join the reply,
// thinking/reasoning blocks join the reasoning lane, and an unknown block
// type is skipped with one log line. A scalar that is neither falls back to
// its JSON encoding.
func normalizeOpenAIMessageContent(raw interface{}) (content string, reasoning string, rawContent interface{}) {
	switch v := raw.(type) {
	case nil:
		return "", "", nil
	case string:
		return v, "", v
	default:
		items := toInterfaceSlice(v)
		// An empty array is still an array: it folds to empty text, matching
		// the current empty-string reply. Only a non-slice scalar falls back
		// to its JSON encoding.
		if _, isArray := v.([]interface{}); !isArray && len(items) == 0 {
			b, err := json.Marshal(v)
			if err != nil {
				return fmt.Sprintf("%v", v), "", v
			}
			return string(b), "", v
		}
		parts := make([]string, 0, len(items))
		var thinkParts []string
		for _, item := range items {
			m := toStringInterfaceMap(item)
			if m == nil {
				continue
			}
			switch typ := strings.ToLower(strings.TrimSpace(stringField(m, "type"))); typ {
			case "text", "input_text", "output_text":
				if text := stringField(m, "text"); text != "" {
					parts = append(parts, text)
					continue
				}
				if text := stringField(m, "content"); text != "" {
					parts = append(parts, text)
				}
			case "thinking", "reasoning", "reasoning_content":
				// Mistral nests the fragments:
				// {"type":"thinking","thinking":[{"type":"text","text":"..."}]}
				if inner := toInterfaceSlice(m["thinking"]); len(inner) > 0 {
					for _, part := range inner {
						if s := firstStringField(toStringInterfaceMap(part), "text", "content"); s != "" {
							thinkParts = append(thinkParts, s)
						}
					}
					continue
				}
				if s := firstStringField(m, "thinking", "reasoning", "reasoning_content", "text", "content"); s != "" {
					thinkParts = append(thinkParts, s)
				}
			default:
				logUnknownOpenAIBlockType("[llm]", typ)
			}
		}
		return strings.Join(parts, "\n"), strings.Join(thinkParts, "\n"), v
	}
}

// openAIContentThinkingSignature returns the first thinking-block signature.
// DeepSeek asks callers to pass that value back with the block. An empty
// signature is not a value.
func openAIContentThinkingSignature(raw interface{}) string {
	for _, item := range toInterfaceSlice(raw) {
		m := toStringInterfaceMap(item)
		if m == nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(stringField(m, "type")), "thinking") {
			continue
		}
		if sig := strings.TrimSpace(stringField(m, "signature")); sig != "" {
			return sig
		}
	}
	return ""
}

func projectOpenAIWireResponse(wire openAIWireResponse) *Response {
	return projectOpenAIWireResponseWithToolParser(wire, nil)
}

func projectOpenAIWireResponseWithToolParser(wire openAIWireResponse, contentToolParser contentToolCallParser) *Response {
	result := &Response{ResponseID: strings.TrimSpace(wire.ID), Usage: wire.Usage, SystemFingerprint: wire.SystemFingerprint}
	if len(wire.Choices) == 0 {
		return result
	}
	result.Choices = make([]Choice, 0, len(wire.Choices))
	for _, choice := range wire.Choices {
		content, blockReasoning, rawContent := normalizeOpenAIMessageContent(choice.Message.Content)
		// Clean the raw body before the inline <think> peel: a loop of tagged
		// blocks keeps only a short lane after peeling, below the final guard's
		// span, while the raw period is already degenerate.
		visibleContent, taggedReasoning := splitOpenAIThinkingTags(cleanDegenerationBeforeInlineThinkPeel(content))
		explicitReasoning := openAIReasoningText(choice.Message.ReasoningContent, choice.Message.Reasoning, choice.Message.Thinking)
		signature := strings.TrimSpace(choice.Message.ThoughtSignature)
		if signature == "" {
			signature = openAIContentThinkingSignature(choice.Message.Content)
		}
		msg := Message{
			Role:             choice.Message.Role,
			Content:          CleanStreamDegenerationText(StripAllExtra(visibleContent)),
			ReasoningContent: CleanStreamDegenerationText(StripModelProtocolTokens(StripLeakedReasoningProtocol(mergeOpenAIReasoningText(explicitReasoning, mergeOpenAIReasoningText(blockReasoning, taggedReasoning))))),
			ToolCalls:        choice.Message.ToolCalls,
			ThoughtSignature: signature,
			RawContent:       rawContent,
		}
		noteInlineThinkPark(&msg, explicitReasoning, taggedReasoning)
		finishReason := choice.FinishReason
		if finishReason == "function_call" {
			finishReason = "tool_calls"
		}
		if len(msg.ToolCalls) == 0 && choice.Message.FunctionCall != nil {
			if call, ok := normalizePlainContentToolCallWithID("", "function", choice.Message.FunctionCall.Name, choice.Message.FunctionCall.Arguments); ok {
				msg.ToolCalls = append(msg.ToolCalls, call)
				msg.Content = ""
				finishReason = "tool_calls"
			}
		}
		if finish, changed := adoptLeakedToolCallsWithParser(&msg, visibleContent, contentToolParser); changed {
			finishReason = finish
		}
		finishReason, truncatedTools, truncatedToolArgs := filterStreamTruncatedToolCalls(&msg, finishReason)
		result.Choices = append(result.Choices, Choice{
			Message:            msg,
			FinishReason:       finishReason,
			TruncatedToolNames: truncatedTools,
			TruncatedToolArgs:  truncatedToolArgs,
		})
	}
	return result
}

func ParseNonStreamOpenAIResponseBody(body []byte) (*Response, error) {
	return parseNonStreamOpenAIResponseBodyWithToolParser(body, nil)
}

func parseNonStreamOpenAIResponseBodyWithToolParser(body []byte, contentToolParser contentToolCallParser) (*Response, error) {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if responseBodyLooksLikeSSE(trimmed) {
		return parseSSEToResponseWithToolParser(body, contentToolParser)
	}
	if upstreamErr := upstreamModelErrorFromPayload(trimmed); upstreamErr != nil {
		return nil, upstreamErr
	}

	var wire openAIWireResponse
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return projectOpenAIWireResponseWithToolParser(wire, contentToolParser), nil
}

// responseBodyLooksLikeSSE reports whether a response body is an SSE stream.
//
// A gateway may open the stream with a comment frame (": ping"), an
// event/id/retry field, or blank lines before the first data field. Hub's
// own OpenAI endpoint writes a keepalive comment as its very first byte, so
// a body that starts with one is still a stream and not JSON: a test that
// looked for a "data:" prefix alone read it as JSON and every control-plane
// decision made through that provider failed to parse, which turned each
// message into a new task.
//
// A JSON body starts with "{" or "[", and no JSON body is mistaken for a
// stream here.
func responseBodyLooksLikeSSE(trimmed []byte) bool {
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '{', '[':
		return false
	}
	first := trimmed
	if i := bytes.IndexAny(first, "\r\n"); i >= 0 {
		first = first[:i]
	}
	first = bytes.TrimSpace(first)
	for _, field := range []string{"data:", ":", "event:", "id:", "retry:"} {
		if bytes.HasPrefix(first, []byte(field)) {
			return true
		}
	}
	return false
}

func ParseNonStreamOpenAIResponse(resp *http.Response) (*Response, error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, newHTTPStatusError(resp.StatusCode, body)
	}
	return ParseNonStreamOpenAIResponseBody(body)
}

// htmlStripRe matches HTML tags for sanitization.
var htmlStripRe = regexp.MustCompile(`<[^>]*>`)

// sanitizeHTMLBody strips HTML tags from body if it looks like HTML, then truncates.
func sanitizeHTMLBody(body []byte, maxLen int) string {
	s := string(body)
	lower := strings.ToLower(s)
	if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") ||
		strings.Contains(lower, "<center>") || strings.Contains(lower, "<head>") {
		s = htmlStripRe.ReplaceAllString(s, " ")
		s = strings.Join(strings.Fields(s), " ")
		s = strings.TrimSpace(s)
	}
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}
