package corelib

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var ErrLLMPromptCacheInvalidResponse = errors.New("llm prompt cache invalid response")

// DefaultLLMPromptCacheMaxResponseBytes caps a single cached response body.
const DefaultLLMPromptCacheMaxResponseBytes = 2 * 1024 * 1024

type LLMPromptCacheOptions struct {
	Enabled                      bool
	NormalizeDeterministicParams bool
	IgnoreModelField             bool
	IgnoreUserField              bool
	IgnoreMetadataField          bool
}

type LLMPromptCacheDecision struct {
	Reason    string
	Cacheable bool
}

// LLMPromptCacheStoreDecision reports whether a completed response may be stored.
type LLMPromptCacheStoreDecision struct {
	Reason string
	Store  bool
}

func LLMPromptCacheable(body map[string]any, opts LLMPromptCacheOptions) LLMPromptCacheDecision {
	if !opts.Enabled {
		return LLMPromptCacheDecision{Reason: "disabled"}
	}
	if len(body) == 0 {
		return LLMPromptCacheDecision{Reason: "empty_body"}
	}
	if store, ok := body["store"].(bool); ok && store {
		return LLMPromptCacheDecision{Reason: "store"}
	}
	if n, ok := promptCacheIntValue(body["n"]); ok && n > 1 {
		return LLMPromptCacheDecision{Reason: "multi_choice"}
	}
	if n, ok := promptCacheIntValue(body["best_of"]); ok && n > 1 {
		return LLMPromptCacheDecision{Reason: "multi_choice"}
	}
	if value, ok := promptCacheFloatValue(body["top_k"]); ok && value > 0 {
		return LLMPromptCacheDecision{Reason: "top_k"}
	}
	if value, ok := promptCacheFloatValue(body["temperature"]); ok && value != 0 {
		return LLMPromptCacheDecision{Reason: "temperature"}
	}
	if value, ok := promptCacheFloatValue(body["top_p"]); ok && value > 0 && value < 1 {
		return LLMPromptCacheDecision{Reason: "top_p"}
	}
	if value, ok := promptCacheFloatValue(body["presence_penalty"]); ok && value != 0 {
		return LLMPromptCacheDecision{Reason: "presence_penalty"}
	}
	if value, ok := promptCacheFloatValue(body["frequency_penalty"]); ok && value != 0 {
		return LLMPromptCacheDecision{Reason: "frequency_penalty"}
	}
	if hasNonEmptyPromptCacheMap(body["logit_bias"]) {
		return LLMPromptCacheDecision{Reason: "logit_bias"}
	}
	// A cached payload cannot reproduce per-token logprobs, and synthesized SSE
	// hits omit them entirely. Serving such a hit would return a different
	// response shape than the caller asked for.
	if value, ok := body["logprobs"].(bool); ok && value {
		return LLMPromptCacheDecision{Reason: "logprobs"}
	}
	if value, ok := promptCacheIntValue(body["top_logprobs"]); ok && value > 0 {
		return LLMPromptCacheDecision{Reason: "logprobs"}
	}
	return LLMPromptCacheDecision{Cacheable: true}
}

func LLMPromptCacheKey(authorizedModel string, requestedModel string, body map[string]any, opts LLMPromptCacheOptions) (string, string, error) {
	authorizedModel = strings.TrimSpace(authorizedModel)
	if authorizedModel == "" {
		return "", "", fmt.Errorf("authorized model is required")
	}
	normalizedBody := NormalizeLLMPromptCacheBody(body, opts)
	return LLMPromptCacheKeyFromNormalized(authorizedModel, requestedModel, normalizedBody, opts)
}

// LLMPromptCacheKeyFromNormalized is LLMPromptCacheKey for callers that already
// hold a normalized body (for example Hub, which also stores the normalized
// request alongside the cached response). It avoids re-normalizing large
// message arrays more than once per request.
func LLMPromptCacheKeyFromNormalized(authorizedModel string, requestedModel string, normalizedBody map[string]any, opts LLMPromptCacheOptions) (string, string, error) {
	authorizedModel = strings.TrimSpace(authorizedModel)
	if authorizedModel == "" {
		return "", "", fmt.Errorf("authorized model is required")
	}
	if normalizedBody == nil {
		normalizedBody = map[string]any{}
	}
	canonicalBody, err := json.Marshal(normalizedBody)
	if err != nil {
		return "", "", err
	}
	requestedModel = strings.TrimSpace(requestedModel)
	if opts.IgnoreModelField {
		requestedModel = ""
	}
	// Build the same JSON fingerprint as json.Marshal(map[string]any{...})
	// directly into one buffer. Re-marshalling the map would copy the whole
	// canonical body a second time on every request.
	var fingerprint bytes.Buffer
	fingerprint.Grow(len(canonicalBody) + len(authorizedModel) + len(requestedModel) + 64)
	fingerprint.WriteString(`{"authorized_model":`)
	writePromptCacheJSONString(&fingerprint, authorizedModel)
	fingerprint.WriteString(`,"body":`)
	fingerprint.Write(canonicalBody)
	fingerprint.WriteString(`,"requested_model":`)
	writePromptCacheJSONString(&fingerprint, requestedModel)
	fingerprint.WriteByte('}')
	sum := sha256.Sum256(fingerprint.Bytes())
	hash := hex.EncodeToString(sum[:])
	return "llm_resp_" + hash, hash, nil
}

func writePromptCacheJSONString(buf *bytes.Buffer, value string) {
	encoded, _ := json.Marshal(value)
	buf.Write(encoded)
}

func NormalizeLLMPromptCacheBody(body map[string]any, opts LLMPromptCacheOptions) map[string]any {
	normalized, _ := normalizePromptCacheValue(body).(map[string]any)
	if normalized == nil {
		return map[string]any{}
	}
	if opts.IgnoreModelField {
		delete(normalized, "model")
	}
	if opts.IgnoreUserField {
		delete(normalized, "user")
	}
	if opts.IgnoreMetadataField {
		delete(normalized, "metadata")
	}
	delete(normalized, "stream")
	delete(normalized, "stream_options")
	delete(normalized, "prompt_cache_key")
	delete(normalized, "safety_identifier")
	delete(normalized, "service_tier")
	if store, ok := normalized["store"].(bool); ok && !store {
		delete(normalized, "store")
	}
	if opts.NormalizeDeterministicParams {
		deleteDefaultDeterministicParams(normalized)
	}
	if tools, ok := normalized["tools"].([]any); ok && len(tools) == 0 {
		delete(normalized, "tools")
	}
	if functions, ok := normalized["functions"].([]any); ok && len(functions) == 0 {
		delete(normalized, "functions")
	}
	_, hasTools := normalized["tools"]
	_, hasFunctions := normalized["functions"]
	if !hasTools {
		delete(normalized, "tool_choice")
		delete(normalized, "parallel_tool_calls")
	} else if isDefaultPromptCacheToolChoice(normalized["tool_choice"]) {
		delete(normalized, "tool_choice")
	}
	if !hasFunctions {
		// Legacy OpenAI functions API: absent functions means function_call is noise.
		delete(normalized, "function_call")
	} else if isDefaultPromptCacheFunctionCall(normalized["function_call"]) {
		delete(normalized, "function_call")
	}
	if value, ok := normalized["parallel_tool_calls"].(bool); ok && value {
		delete(normalized, "parallel_tool_calls")
	}
	if value, ok := normalized["logprobs"].(bool); ok && !value {
		delete(normalized, "logprobs")
		delete(normalized, "top_logprobs")
	}
	if isDefaultPromptCacheResponseFormat(normalized["response_format"]) {
		delete(normalized, "response_format")
	}
	if isDefaultPromptCacheModalities(normalized["modalities"]) {
		delete(normalized, "modalities")
	}
	return normalized
}

// LLMPromptCacheShouldStore reports whether a completed upstream response is safe to cache.
// statusCode 0 is treated as HTTP 200 for callers that only have a body.
func LLMPromptCacheShouldStore(respBody []byte, statusCode int) LLMPromptCacheStoreDecision {
	return LLMPromptCacheShouldStoreWithLimit(respBody, statusCode, DefaultLLMPromptCacheMaxResponseBytes)
}

// LLMPromptCacheShouldStoreWithLimit is like LLMPromptCacheShouldStore with an explicit size cap.
// maxBytes <= 0 uses DefaultLLMPromptCacheMaxResponseBytes.
func LLMPromptCacheShouldStoreWithLimit(respBody []byte, statusCode int, maxBytes int) LLMPromptCacheStoreDecision {
	if maxBytes <= 0 {
		maxBytes = DefaultLLMPromptCacheMaxResponseBytes
	}
	if statusCode == 0 {
		statusCode = 200
	}
	if statusCode < 200 || statusCode >= 300 {
		return LLMPromptCacheStoreDecision{Reason: "status"}
	}
	if len(respBody) == 0 {
		return LLMPromptCacheStoreDecision{Reason: "empty_body"}
	}
	if len(respBody) > maxBytes {
		return LLMPromptCacheStoreDecision{Reason: "too_large"}
	}
	envelope, ok := decodePromptCacheResponseEnvelope(respBody)
	if !ok {
		return LLMPromptCacheStoreDecision{Reason: "invalid_json"}
	}
	if envelope.hasToolCall() {
		return LLMPromptCacheStoreDecision{Reason: "tool_calls"}
	}
	if !envelope.hasCompletionShape() {
		// HTTP 200 bodies that are not a completion (for example a provider
		// error object) must never poison future cache hits.
		return LLMPromptCacheStoreDecision{Reason: "invalid_response"}
	}
	return LLMPromptCacheStoreDecision{Store: true}
}

// promptCacheResponseEnvelope captures only the completion-shape fields the
// cache validates. Decoding into this small struct lets encoding/json skip
// message text and other large response fields without allocating a full
// map[string]any for bodies up to the 2 MB cache limit.
type promptCacheResponseEnvelope struct {
	Type    string                      `json:"type"`
	Content json.RawMessage             `json:"content"`
	Choices []promptCacheChoiceEnvelope `json:"choices"`
	Output  []promptCacheOutputEnvelope `json:"output"`
}

type promptCacheChoiceEnvelope struct {
	FinishReason string                      `json:"finish_reason"`
	Message      *promptCacheMessageEnvelope `json:"message"`
}

type promptCacheMessageEnvelope struct {
	ToolCalls    []json.RawMessage `json:"tool_calls"`
	FunctionCall json.RawMessage   `json:"function_call"`
}

type promptCacheOutputEnvelope struct {
	Type string `json:"type"`
}

func decodePromptCacheResponseEnvelope(respBody []byte) (*promptCacheResponseEnvelope, bool) {
	if len(respBody) == 0 {
		return nil, false
	}
	var envelope *promptCacheResponseEnvelope
	if err := json.Unmarshal(respBody, &envelope); err != nil || envelope == nil {
		return nil, false
	}
	return envelope, true
}

// LLMPromptCacheResponseHasToolCall detects chat-completion and responses-API tool/function calls.
func LLMPromptCacheResponseHasToolCall(respBody []byte) bool {
	envelope, ok := decodePromptCacheResponseEnvelope(respBody)
	if !ok {
		return false
	}
	return envelope.hasToolCall()
}

// hasCompletionShape accepts the completion envelopes the shared cache stores:
// OpenAI chat completions, Responses API payloads, and Anthropic messages.
// Everything else (error objects, empty choices) is not a reusable answer.
func (e *promptCacheResponseEnvelope) hasCompletionShape() bool {
	if e == nil {
		return false
	}
	if len(e.Choices) > 0 || len(e.Output) > 0 {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(e.Type), "message") {
		return e.Content != nil
	}
	return false
}

func (e *promptCacheResponseEnvelope) hasToolCall() bool {
	if e == nil {
		return false
	}
	for i := range e.Choices {
		choice := &e.Choices[i]
		finish := strings.ToLower(strings.TrimSpace(choice.FinishReason))
		if finish == "tool_calls" || finish == "function_call" {
			return true
		}
		message := choice.Message
		if message == nil {
			continue
		}
		if len(message.ToolCalls) > 0 {
			return true
		}
		if promptCacheRawJSONObjectNonEmpty(message.FunctionCall) {
			return true
		}
	}
	for i := range e.Output {
		if strings.EqualFold(strings.TrimSpace(e.Output[i].Type), "function_call") {
			return true
		}
	}
	return false
}

func promptCacheRawJSONObjectNonEmpty(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(trimmed, &obj) != nil {
		return false
	}
	return len(obj) > 0
}

// SynthesizeOpenAIChatCompletionSSE converts a cached non-streaming chat.completion
// JSON body into an OpenAI-compatible SSE stream (content and/or tool_calls + finish + [DONE]).
func SynthesizeOpenAIChatCompletionSSE(respBody []byte) ([]byte, error) {
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return nil, err
	}
	id := promptCacheStringValue(payload["id"])
	model := promptCacheStringValue(payload["model"])
	created, _ := promptCacheIntValue(payload["created"])
	choices := promptCacheAnySlice(payload["choices"])
	if len(choices) == 0 {
		return nil, fmt.Errorf("%w: missing choices", ErrLLMPromptCacheInvalidResponse)
	}

	var events []string
	for i, rawChoice := range choices {
		choice, _ := rawChoice.(map[string]any)
		if choice == nil {
			continue
		}
		index := i
		if idx, ok := promptCacheIntValue(choice["index"]); ok {
			index = int(idx)
		}
		message, _ := choice["message"].(map[string]any)
		role := "assistant"
		content := ""
		var toolCalls []any
		var functionCall map[string]any
		if message != nil {
			if r := strings.TrimSpace(promptCacheStringValue(message["role"])); r != "" {
				role = r
			}
			content = promptCacheMessageContentString(message["content"])
			toolCalls = promptCacheAnySlice(message["tool_calls"])
			if fc, ok := message["function_call"].(map[string]any); ok && len(fc) > 0 {
				functionCall = fc
			}
		}
		finish := promptCacheStringValue(choice["finish_reason"])
		if finish == "" {
			if len(toolCalls) > 0 {
				finish = "tool_calls"
			} else if functionCall != nil {
				finish = "function_call"
			} else {
				finish = "stop"
			}
		}

		delta := map[string]any{"role": role}
		if content != "" {
			delta["content"] = content
		}
		if len(toolCalls) > 0 {
			streamTCs := make([]any, 0, len(toolCalls))
			for ti, rawTC := range toolCalls {
				tc, _ := rawTC.(map[string]any)
				if tc == nil {
					continue
				}
				// OpenAI stream tool_calls include an index field for multi-call assembly.
				streamTC := map[string]any{"index": ti}
				for k, v := range tc {
					streamTC[k] = v
				}
				if _, ok := streamTC["type"]; !ok {
					streamTC["type"] = "function"
				}
				streamTCs = append(streamTCs, streamTC)
			}
			if len(streamTCs) > 0 {
				delta["tool_calls"] = streamTCs
			}
		}
		if functionCall != nil {
			delta["function_call"] = functionCall
		}
		contentChunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index":         index,
					"delta":         delta,
					"finish_reason": nil,
				},
			},
		}
		contentJSON, err := json.Marshal(contentChunk)
		if err != nil {
			return nil, err
		}
		events = append(events, "data: "+string(contentJSON))

		finishChunk := map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index":         index,
					"delta":         map[string]any{},
					"finish_reason": finish,
				},
			},
		}
		if usage := payload["usage"]; usage != nil && i == len(choices)-1 {
			finishChunk["usage"] = usage
		}
		finishJSON, err := json.Marshal(finishChunk)
		if err != nil {
			return nil, err
		}
		events = append(events, "data: "+string(finishJSON))
	}
	events = append(events, "data: [DONE]")
	return []byte(strings.Join(events, "\n\n") + "\n\n"), nil
}

func deleteDefaultDeterministicParams(normalized map[string]any) {
	if value, ok := promptCacheFloatValue(normalized["temperature"]); ok && value == 0 {
		delete(normalized, "temperature")
	}
	if value, ok := promptCacheFloatValue(normalized["top_p"]); ok && value >= 1 {
		delete(normalized, "top_p")
	}
	if value, ok := promptCacheFloatValue(normalized["presence_penalty"]); ok && value == 0 {
		delete(normalized, "presence_penalty")
	}
	if value, ok := promptCacheFloatValue(normalized["frequency_penalty"]); ok && value == 0 {
		delete(normalized, "frequency_penalty")
	}
	if value, ok := promptCacheIntValue(normalized["n"]); ok && value <= 1 {
		delete(normalized, "n")
	}
	if value, ok := promptCacheIntValue(normalized["best_of"]); ok && value <= 1 {
		delete(normalized, "best_of")
	}
	if value, ok := promptCacheIntValue(normalized["seed"]); ok && value == 0 {
		delete(normalized, "seed")
	}
	if value, ok := promptCacheIntValue(normalized["max_tokens"]); ok && value <= 0 {
		delete(normalized, "max_tokens")
	}
	if value, ok := promptCacheIntValue(normalized["max_completion_tokens"]); ok && value <= 0 {
		delete(normalized, "max_completion_tokens")
	}
}

func normalizePromptCacheValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			// cache_control is a provider-side prompt-cache hint (Anthropic system
			// blocks, content parts, tools). It never changes the completion, so
			// keeping it would split otherwise identical requests into separate
			// cache entries whenever a client adds or moves a breakpoint.
			if key == "cache_control" {
				continue
			}
			var normalized any
			switch key {
			case "messages":
				normalized = normalizePromptCacheMessages(child)
			case "system":
				normalized = normalizePromptCacheContentValue(child)
			default:
				normalized = normalizePromptCacheValue(child)
			}
			if normalized == nil {
				continue
			}
			out[key] = normalized
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, child := range typed {
			out = append(out, normalizePromptCacheValue(child))
		}
		return out
	case string, bool, nil:
		return typed
	default:
		return typed
	}
}

func normalizePromptCacheMessages(value any) any {
	items, ok := value.([]any)
	if !ok {
		return normalizePromptCacheValue(value)
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			out = append(out, normalizePromptCacheValue(item))
			continue
		}
		out = append(out, normalizePromptCacheMessage(msg))
	}
	return out
}

func normalizePromptCacheMessage(msg map[string]any) map[string]any {
	out := make(map[string]any, len(msg))
	for key, child := range msg {
		if key == "cache_control" {
			continue
		}
		var normalized any
		if key == "content" {
			normalized = normalizePromptCacheContentValue(child)
		} else {
			normalized = normalizePromptCacheValue(child)
		}
		if normalized == nil {
			continue
		}
		out[key] = normalized
	}
	return out
}

// normalizePromptCacheContentValue collapses a single plain text block array
// into the plain string form. Both OpenAI and Anthropic treat them as the same
// content, but SDKs serialize them differently, which used to split identical
// prompts into different cache keys. Multi-part or non-text content is kept as
// an array so semantics are preserved.
func normalizePromptCacheContentValue(value any) any {
	normalized := normalizePromptCacheValue(value)
	items, ok := normalized.([]any)
	if !ok || len(items) != 1 {
		return normalized
	}
	block, ok := items[0].(map[string]any)
	if !ok || len(block) != 2 {
		return normalized
	}
	if typ, _ := block["type"].(string); !strings.EqualFold(strings.TrimSpace(typ), "text") {
		return normalized
	}
	text, ok := block["text"].(string)
	if !ok {
		return normalized
	}
	return text
}

func promptCacheStringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	default:
		return ""
	}
}

func promptCacheMessageContentString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		var b strings.Builder
		for _, part := range typed {
			switch p := part.(type) {
			case string:
				b.WriteString(p)
			case map[string]any:
				if t := strings.TrimSpace(promptCacheStringValue(p["type"])); t == "" || strings.EqualFold(t, "text") {
					b.WriteString(promptCacheStringValue(p["text"]))
				}
			}
		}
		return b.String()
	default:
		return promptCacheStringValue(value)
	}
}

func promptCacheAnySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func hasNonEmptyPromptCacheMap(value any) bool {
	m, ok := value.(map[string]any)
	return ok && len(m) > 0
}

func isDefaultPromptCacheResponseFormat(value any) bool {
	m, ok := value.(map[string]any)
	if !ok || len(m) != 1 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(promptCacheStringValue(m["type"])), "text")
}

func isDefaultPromptCacheModalities(value any) bool {
	items, ok := value.([]any)
	if !ok || len(items) != 1 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(promptCacheStringValue(items[0])), "text")
}

func isDefaultPromptCacheToolChoice(value any) bool {
	// "none" is NOT default when tools are present — it disables tool use.
	s := strings.ToLower(strings.TrimSpace(promptCacheStringValue(value)))
	return s == "" || s == "auto"
}

func isDefaultPromptCacheFunctionCall(value any) bool {
	// "none" is NOT default when functions are present — it disables function calls.
	s := strings.ToLower(strings.TrimSpace(promptCacheStringValue(value)))
	return s == "" || s == "auto"
}

func promptCacheFloatValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func promptCacheIntValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case float64:
		return int64(typed), true
	case float32:
		return int64(typed), true
	case json.Number:
		i, err := typed.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}
