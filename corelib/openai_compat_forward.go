package corelib

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
)

// ForwardOpenAICompatRequest forwards an OpenAI chat/completions style request
// to the configured upstream and returns an OpenAI-compatible JSON response.
// It centralizes protocol conversion in corelib so business layers only handle
// provider selection and persistence.
func ForwardOpenAICompatRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client, responseModel string) ([]byte, int, error) {
	if client == nil {
		client = http.DefaultClient
	}
	cfg = BindOpenCodeSessionID(ctx, cfg)
	if strings.TrimSpace(cfg.SessionID) == "" && ShouldAttachOpenCodeSession(cfg) {
		cfg.SessionID = StableOpenCodeSessionID(OpenCodeConversationSeed(body))
	}

	// Shallow-copy body and remove streaming-only fields that are meaningless
	// when all forward paths force stream:false.
	clean := make(map[string]interface{}, len(body))
	for k, v := range body {
		clean[k] = v
	}
	delete(clean, "stream_options")
	delete(clean, "provider")
	delete(clean, "model_provider")

	wireAPI := strings.ToLower(strings.TrimSpace(cfg.WireAPI))
	switch {
	case wireAPI == "responses" || wireAPI == "responses-ws":
		return forwardResponsesCompat(ctx, cfg, clean, client, responseModel)
	case strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic"):
		return forwardAnthropicCompatRequest(ctx, cfg, clean, client, responseModel)
	default:
		// OpenAI-compatible path: preserve caller fields, with narrowly scoped
		// CodeGen compatibility fixes applied immediately before forwarding.
		// Most OpenAI-compatible providers (GLM, GPT, Kimi, etc.) support tool calling natively.
		// If a provider rejects role:"tool" (e.g. some DeepSeek endpoints),
		// the Hub's failover mechanism will try the next provider.
		return forwardOpenAICompatRequest(ctx, cfg, clean, client, responseModel)
	}
}

// ForwardOpenAICompatStreamRequest forwards an OpenAI chat/completions style
// streaming request to the configured upstream and returns the live response
// body to the caller. The caller owns closing resp.Body.
func ForwardOpenAICompatStreamRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client) (*http.Response, error) {
	if client == nil {
		client = http.DefaultClient
	}
	cfg = BindOpenCodeSessionID(ctx, cfg)
	if strings.TrimSpace(cfg.SessionID) == "" && ShouldAttachOpenCodeSession(cfg) {
		cfg.SessionID = StableOpenCodeSessionID(OpenCodeConversationSeed(body))
	}
	clean := make(map[string]interface{}, len(body))
	for k, v := range body {
		clean[k] = v
	}
	delete(clean, "provider")
	delete(clean, "model_provider")

	if wireAPI := strings.ToLower(strings.TrimSpace(cfg.WireAPI)); wireAPI == "responses" || wireAPI == "responses-ws" {
		return nil, fmt.Errorf("streaming passthrough is not supported for responses wire api")
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return nil, fmt.Errorf("streaming passthrough is not supported for anthropic protocol")
	}
	return forwardOpenAICompatStreamRequest(ctx, cfg, clean, client)
}

func forwardOpenAICompatStreamRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client) (*http.Response, error) {
	fwd := make(map[string]interface{}, len(body))
	for k, v := range body {
		fwd[k] = v
	}
	fwd["model"] = cfg.UpstreamModel()
	fwd["stream"] = true
	sanitizeOpenAICompatForwardBody(cfg, fwd)

	jsonBody, err := json.Marshal(fwd)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	upstreamURL := openAIChatCompletionsEndpointForConfig(cfg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", cfg.UserAgent())
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	ApplyOpenCodeSessionHeader(req, cfg)
	return client.Do(req)
}

// RewriteOpenAIStreamDataModel rewrites a single SSE data payload's model
// field when it contains JSON. Non-JSON payloads such as [DONE] pass through.
func RewriteOpenAIStreamDataModel(payload []byte, model string) []byte {
	if strings.TrimSpace(model) == "" {
		return payload
	}
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" || trimmed == "[DONE]" || !json.Valid([]byte(trimmed)) {
		return payload
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return payload
	}
	obj["model"] = model
	data, err := json.Marshal(obj)
	if err != nil {
		return payload
	}
	return data
}

// OpenAIStreamUsageFromData extracts usage from an SSE data JSON payload.
func OpenAIStreamUsageFromData(payload []byte) TokenUsageStat {
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" || trimmed == "[DONE]" {
		return TokenUsageStat{}
	}
	return parseOpenAIUsageJSON([]byte(trimmed))
}

// LLMUsageFields is a provider usage object after directional normalization.
// Presence flags distinguish an explicit zero from a missing field so callers
// do not replace a measured zero with a local token estimate.
type LLMUsageFields struct {
	Input, Output, Total                         int64
	Cached, Written                              int64
	InputObserved, OutputObserved, TotalObserved bool
	CachedObserved, WrittenObserved              bool
}

// Stat converts the normalized fields into the persistence/display shape used
// by Hub, HubCenter, and GUI token counters.
func (f LLMUsageFields) Stat() TokenUsageStat {
	stat := TokenUsageStat{
		InputTokens:       f.Input,
		OutputTokens:      f.Output,
		TotalTokens:       f.Total,
		CachedInputTokens: f.Cached,
		CacheWriteTokens:  f.Written,
		CacheUsageSource:  "unavailable",
		Requests:          1,
	}
	if f.CachedObserved || f.WrittenObserved || f.Cached > 0 || f.Written > 0 {
		stat.CacheUsageSource = "provider_reported"
	}
	if stat.TotalTokens <= 0 {
		stat.TotalTokens = stat.InputTokens + stat.OutputTokens
	}
	if stat.CachedInputTokens > stat.InputTokens || stat.CacheWriteTokens > stat.InputTokens-stat.CachedInputTokens {
		stat.UsageAnomaly = "cache_tokens_exceed_input"
	}
	if stat.UsageAnomaly == "" && stat.TotalTokens > 0 && stat.InputTokens <= 0 && stat.OutputTokens <= 0 && stat.CachedInputTokens <= 0 && stat.CacheWriteTokens <= 0 {
		stat.UsageAnomaly = "total_tokens_without_directional_legs"
	}
	if stat.CachedInputTokens > 0 || stat.CacheWriteTokens > 0 {
		stat.CachedRequests = 1
	}
	return stat
}

// ParseLLMResponseUsage extracts normalized token usage from an OpenAI-style
// response body. GUI, Hub, and HubCenter must share this parser so the same
// provider payload cannot produce three different totals.
func ParseLLMResponseUsage(respBody []byte) TokenUsageStat {
	return parseOpenAIUsageJSON(respBody)
}

// ParseLLMUsageFields normalizes one provider `usage` object. It infers a
// missing directional leg from total_tokens, accepts string-encoded counts,
// and folds separately reported reasoning_tokens into output when the provider
// billed them outside completion_tokens.
func ParseLLMUsageFields(usage map[string]interface{}) LLMUsageFields {
	var f LLMUsageFields
	if usage == nil {
		return f
	}
	f.Input, f.InputObserved = llmUsageFirstPresent(usage, "prompt_tokens", "input_tokens")
	f.Output, f.OutputObserved = llmUsageFirstPresent(usage, "completion_tokens", "output_tokens")
	f.Total, f.TotalObserved = llmUsageNumberPresent(usage["total_tokens"])
	if f.Total > 0 {
		switch {
		case !f.InputObserved && !f.OutputObserved:
			// A total-only usage is a complete measurement. Record it as input
			// and do not later fill the missing side with a local estimate.
			f.Input = f.Total
			f.InputObserved = true
			f.OutputObserved = true
		case !f.InputObserved && f.Total > f.Output:
			f.Input = f.Total - f.Output
			f.InputObserved = true
		case !f.OutputObserved && f.Total > f.Input:
			f.Output = f.Total - f.Input
			f.OutputObserved = true
		}
	}
	if f.TotalObserved && f.Total == 0 {
		switch {
		case !f.InputObserved && !f.OutputObserved:
			f.InputObserved = true
			f.OutputObserved = true
		case !f.InputObserved && f.OutputObserved && f.Output == 0:
			f.InputObserved = true
		case f.InputObserved && f.Input == 0 && !f.OutputObserved:
			f.OutputObserved = true
		}
	}
	if reasoning := llmUsageReasoningTokens(usage); reasoning > 0 {
		accounted := f.Input + f.Output
		switch {
		case f.TotalObserved && f.Total == accounted+reasoning:
			f.Output += reasoning
			f.OutputObserved = true
		case f.TotalObserved && f.Total == accounted:
			// reasoning is already inside completion/output tokens
		case f.TotalObserved && f.Total > accounted && f.Total-accounted <= reasoning:
			f.Output += f.Total - accounted
			f.OutputObserved = true
		case !f.OutputObserved:
			f.Output += reasoning
			f.OutputObserved = true
		}
	}
	f.Cached, f.CachedObserved = llmUsageCachedTokens(usage)
	f.Written, f.WrittenObserved = llmUsageCacheWriteTokens(usage)
	if !f.TotalObserved || f.Total <= 0 || f.Input+f.Output > f.Total {
		f.Total = f.Input + f.Output
	}
	return f
}

func parseOpenAIUsageJSON(body []byte) TokenUsageStat {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return TokenUsageStat{}
	}
	usage, _ := payload["usage"].(map[string]interface{})
	if usage == nil {
		return TokenUsageStat{}
	}
	return ParseLLMUsageFields(usage).Stat()
}

func llmUsageFirstPresent(m map[string]interface{}, keys ...string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	for _, key := range keys {
		if value, ok := llmUsageNumberPresent(m[key]); ok {
			return value, true
		}
	}
	return 0, false
}

func llmUsageNumberPresent(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int:
		if n < 0 {
			return 0, false
		}
		return int64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return n, true
	case float64:
		if n < 0 || n >= float64(math.MaxInt64) || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil && i >= 0 {
			return i, true
		}
		if f, err := n.Float64(); err == nil && f >= 0 && f < float64(math.MaxInt64) && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
		return 0, false
	case string:
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			return 0, false
		}
		return llmUsageNumberPresent(json.Number(trimmed))
	default:
		return 0, false
	}
}

func llmUsageReasoningTokens(usage map[string]interface{}) int64 {
	if usage == nil {
		return 0
	}
	if value, ok := llmUsageNumberPresent(usage["reasoning_tokens"]); ok && value > 0 {
		return value
	}
	for _, key := range []string{"completion_tokens_details", "output_tokens_details"} {
		details := mapFromAny(usage[key])
		if details == nil {
			continue
		}
		if value, ok := llmUsageNumberPresent(details["reasoning_tokens"]); ok && value > 0 {
			return value
		}
	}
	return 0
}

func llmUsageCachedTokens(usage map[string]interface{}) (int64, bool) {
	for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
		if details := mapFromAny(usage[key]); details != nil {
			if value, ok := llmUsageFirstPresent(details, "cached_tokens", "cached_input_tokens"); ok {
				return value, true
			}
		}
	}
	return llmUsageFirstPresent(usage, "cached_input_tokens", "cache_read_input_tokens")
}

func llmUsageCacheWriteTokens(usage map[string]interface{}) (int64, bool) {
	if value, ok := llmUsageFirstPresent(usage, "cache_write_tokens", "cache_write_input_tokens", "cache_creation_input_tokens", "cache_creation_tokens"); ok {
		return value, true
	}
	for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
		if details := mapFromAny(usage[key]); details != nil {
			if value, ok := llmUsageFirstPresent(details, "cache_write_tokens", "cache_write_input_tokens", "cache_creation_input_tokens", "cache_creation_tokens"); ok {
				return value, true
			}
		}
	}
	return 0, false
}

func firstOpenAICompatNonNil(values ...interface{}) interface{} {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func sanitizeOpenAICompatForwardStreamOptions(body map[string]interface{}) {
	if body == nil {
		return
	}
	stream, _ := body["stream"].(bool)
	if !stream {
		delete(body, "stream_options")
		return
	}
	opts := mapFromAny(body["stream_options"])
	if opts == nil {
		delete(body, "stream_options")
		return
	}
	out := map[string]interface{}{}
	if includeUsage, ok := opts["include_usage"].(bool); ok {
		out["include_usage"] = includeUsage
	}
	if len(out) == 0 {
		delete(body, "stream_options")
		return
	}
	body["stream_options"] = out
}

func numberToInt64(v interface{}) int64 {
	switch n := v.(type) {
	case float64:
		if n < 0 || n >= float64(math.MaxInt64) || math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0
		}
		return int64(n)
	case int:
		if n < 0 {
			return 0
		}
		return int64(n)
	case int64:
		if n < 0 {
			return 0
		}
		return n
	case json.Number:
		value, err := n.Int64()
		if err != nil || value < 0 {
			return 0
		}
		return value
	default:
		return 0
	}
}

func forwardOpenAICompatRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client, responseModel string) ([]byte, int, error) {
	fwd := make(map[string]interface{}, len(body))
	for k, v := range body {
		fwd[k] = v
	}
	fwd["model"] = cfg.UpstreamModel()
	fwd["stream"] = false
	sanitizeOpenAICompatForwardBody(cfg, fwd)
	return forwardOpenAICompatRequestWithSDK(ctx, cfg, fwd, client, responseModel)
}

func sanitizeOpenAICompatForwardBody(cfg MaclawLLMConfig, body map[string]interface{}) {
	sanitizeOpenAICompatForwardBodyWithOptions(cfg, body, true, false)
	normalizeForwardedAssistantReasoning(cfg, body)
}

func sanitizeOpenAICompatForwardBodyForResponses(cfg MaclawLLMConfig, body map[string]interface{}) {
	sanitizeOpenAICompatForwardBodyWithOptions(cfg, body, true, true)
	normalizeForwardedAssistantReasoning(cfg, body)
}

func sanitizeOpenAICompatForwardBodyWithOptions(cfg MaclawLLMConfig, body map[string]interface{}, dropOrphanedToolHistory bool, preserveStandaloneToolResults bool) {
	if body == nil {
		return
	}
	sanitizeOpenAICompatForwardStreamOptions(body)
	if cfg.NeedsConservativeOpenAICompatSanitization() {
		// Forwarding receives a caller-owned payload. Output and tool controls
		// define its semantics, so preserve them and surface an upstream
		// capability error rather than silently issuing a different request.
		SanitizeCodeGenOpenAICompatBodyPreservingSemanticContracts(body)
		// A forwarded parallel_tool_calls is raw caller payload, not the
		// host's explicit Responses contract: the conservative upstreams
		// behind this branch reject the field outright, so it must not reach
		// them. The Responses request builder keeps its own host-authored
		// value by calling the sanitizer directly.
		delete(body, "parallel_tool_calls")
	}
	normalizeOpenAICompatForwardToolChoice(body)
	isDeepSeekFlash := IsDeepSeekFlashOpenAICompat(cfg)
	isGLMCodingPlan := IsGLMCodingPlanOpenAICompat(cfg)
	ApplyReasoningControls(cfg, body, ReasoningAPIChat)
	// The caller may have stated reasoning intent in a spelling the upstream
	// does not accept (for example a DeepSeek-style thinking object forwarded
	// to Agnes, which only honors reasoning_effort). Retarget it here so a
	// thinking request survives the forward instead of being silently ignored.
	RetargetReasoningControlsForUpstream(cfg, body, ReasoningAPIChat)
	// DeepSeek V4+ thinking mode: explicitly enable thinking so the API
	// returns reasoning_content. AMD's public gateway rejects this object.
	AddAutoDeepSeekThinkingObject(cfg, body)
	// WorkBuddy returns empty reasoning_content unless reasoning_effort is set.
	// AMD skips that stamp: it would keep thinking and fold medium into high.
	FinishOpenAIChatReasoningControls(cfg, body)
	if isDeepSeekFlash {
		normalizeDeepSeekFlashForwardBody(cfg, body)
	}
	if isDeepSeekFlash || isGLMCodingPlan {
		normalizeOpenAICompatForwardTools(body)
	}
	if isGLMCodingPlan || isDeepSeekFlash {
		// Normalize message roles/thinking/empty-user placeholders, but keep
		// media blocks: the forwarded caller chose what to send, and whether
		// the model accepts images is an upstream capability answer, not a
		// model-name decision. Flattening here silently dropped pictures.
		normalizeOpenAICompatForwardTextOnlyMessages(body, isGLMCodingPlan, isDeepSeekFlash)
	}
	if isDeepSeekFlash {
		ensureDeepSeekFlashForwardJSONResponseInstruction(body)
	}
	sanitizeOpenAICompatForwardStructuredFields(body, dropOrphanedToolHistory, preserveStandaloneToolResults)
	ensureOpenAICompatForwardAssistantMessageContent(body)
	// Kimi rejects a caller temperature. Drop the locked sampling fields after
	// the other normalizers have finished.
	OmitKimiLockedSampling(cfg, body)
	// Member extra_body and drop_fields run last, so they survive reasoning
	// stamps and can still remove a field those stamps added.
	cfg.applyMemberUpstreamBody(body)
}

func sanitizeOpenAICompatForwardStructuredFields(body map[string]interface{}, dropOrphanedToolHistory bool, preserveStandaloneToolResults bool) {
	if messages := sanitizeOpenAICompatForwardMessagesForSDK(body["messages"]); len(messages) > 0 {
		if dropOrphanedToolHistory {
			messages = sanitizeOpenAICompatForwardOrphanedToolHistory(messages, preserveStandaloneToolResults)
		}
		body["messages"] = messages
	}
	if tools := sanitizeOpenAICompatForwardToolsForSDK(body["tools"]); len(tools) > 0 {
		body["tools"] = tools
	} else {
		delete(body, "tools")
	}
	// The earlier orphan check runs on the caller's tools. Sanitization can
	// drop every tool after that, and a choice with nothing to call is not a
	// request the upstream can run. none/auto/required objects are strings by
	// then, so they would otherwise survive without tools.
	if _, ok := body["tools"]; !ok {
		delete(body, "tool_choice")
	} else if toolChoice, ok := body["tool_choice"]; ok {
		if sanitized := sanitizeOpenAICompatForwardToolChoiceForSDK(toolChoice); sanitized != nil {
			body["tool_choice"] = sanitized
		} else {
			delete(body, "tool_choice")
		}
	}
	if responseFormat, ok := body["response_format"]; ok {
		if sanitized := sanitizeOpenAICompatForwardResponseFormatForSDK(responseFormat); sanitized != nil {
			body["response_format"] = sanitized
		} else {
			delete(body, "response_format")
		}
	}
	if functionCall, ok := body["function_call"]; ok {
		if sanitized := sanitizeOpenAICompatForwardFunctionCallForSDK(functionCall); sanitized != nil {
			body["function_call"] = sanitized
		} else {
			delete(body, "function_call")
		}
	}
}

// ensureOpenAICompatForwardAssistantMessageContent repairs assistant turns
// whose malformed or orphaned tool calls were removed during sanitization.
// Several OpenAI-compatible providers, including DeepSeek V4 Flash, require
// every assistant message to include content or a non-empty tool_calls array.
func ensureOpenAICompatForwardAssistantMessageContent(body map[string]interface{}) {
	messages := openAICompatForwardMessageSlice(body["messages"])
	if len(messages) == 0 {
		return
	}
	changed := false
	for i, item := range messages {
		message := mapFromAny(item)
		if message == nil || !strings.EqualFold(strings.TrimSpace(fmt.Sprint(message["role"])), "assistant") {
			continue
		}
		if _, hasContent := message["content"]; hasContent || len(sanitizeOpenAICompatForwardToolCallsForSDK(message["tool_calls"])) > 0 {
			continue
		}
		patched := make(map[string]interface{}, len(message)+1)
		for key, value := range message {
			patched[key] = value
		}
		patched["content"] = ""
		messages[i] = patched
		changed = true
	}
	if changed {
		body["messages"] = messages
	}
}

func sanitizeOpenAICompatForwardOrphanedToolHistory(messages []interface{}, preserveStandaloneToolResults bool) []interface{} {
	if len(messages) == 0 {
		return messages
	}
	stripToolCalls := make(map[int]bool)
	validToolMessages := make(map[int]bool)
	dropToolMessages := make(map[int]bool)
	hasAssistantToolCalls := false
	for i, item := range messages {
		msg := mapFromAny(item)
		if msg == nil || strings.TrimSpace(fmt.Sprint(msg["role"])) != "assistant" {
			continue
		}
		ids := openAICompatForwardToolCallIDs(msg["tool_calls"])
		if len(ids) == 0 {
			continue
		}
		hasAssistantToolCalls = true
		idSet := make(map[string]bool, len(ids))
		for _, id := range ids {
			idSet[id] = true
		}
		j := i + 1
		for j < len(messages) {
			next := mapFromAny(messages[j])
			if next == nil || strings.TrimSpace(fmt.Sprint(next["role"])) != "tool" {
				break
			}
			j++
		}
		found := map[string]bool{}
		extra := false
		for k := i + 1; k < j; k++ {
			toolMsg := mapFromAny(messages[k])
			callID := strings.TrimSpace(fmt.Sprint(toolMsg["tool_call_id"]))
			if callID == "" || callID == "<nil>" || !idSet[callID] {
				extra = true
				continue
			}
			found[callID] = true
		}
		complete := !extra && len(found) == len(idSet)
		if complete {
			for k := i + 1; k < j; k++ {
				validToolMessages[k] = true
			}
			continue
		}
		stripToolCalls[i] = true
		for k := i + 1; k < j; k++ {
			dropToolMessages[k] = true
		}
	}
	if preserveStandaloneToolResults && !hasAssistantToolCalls {
		return messages
	}
	for i, item := range messages {
		msg := mapFromAny(item)
		if msg == nil || strings.TrimSpace(fmt.Sprint(msg["role"])) != "tool" {
			continue
		}
		if !validToolMessages[i] {
			dropToolMessages[i] = true
		}
	}
	if len(stripToolCalls) == 0 && len(dropToolMessages) == 0 {
		return messages
	}
	out := make([]interface{}, 0, len(messages))
	for i, item := range messages {
		if dropToolMessages[i] {
			continue
		}
		if !stripToolCalls[i] {
			out = append(out, item)
			continue
		}
		msg := mapFromAny(item)
		clean := make(map[string]interface{}, len(msg))
		for k, v := range msg {
			if k == "tool_calls" {
				continue
			}
			clean[k] = v
		}
		out = append(out, clean)
	}
	return out
}

func openAICompatForwardToolCallIDs(raw interface{}) []string {
	items := openAICompatForwardSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		call := mapFromAny(item)
		if call == nil {
			continue
		}
		id := strings.TrimSpace(fmt.Sprint(call["id"]))
		if id != "" && id != "<nil>" {
			out = append(out, id)
		}
	}
	return out
}

// deepSeekOpenAIKeepsReasoning reports that this OpenAI-compatible forward
// must keep assistant reasoning_content. DeepSeek thinking mode rejects a
// replay that drops the field. Other providers, and an explicit off switch,
// must not see it.
func deepSeekOpenAIKeepsReasoning(cfg MaclawLLMConfig, body map[string]interface{}) bool {
	if !IsDeepSeekThinking(cfg) || IsMistralAIAPIEndpoint(cfg) {
		return false
	}
	if normalizeReasoningMode(cfg.ThinkingMode) == "disabled" || thinkingTypeDisabled(body) {
		return false
	}
	return true
}

// normalizeForwardedAssistantReasoning finishes an OpenAI-shaped body.
// Thinking blocks are Anthropic content. On the OpenAI wire they fold into
// reasoning_content for DeepSeek and are removed for everyone else.
func normalizeForwardedAssistantReasoning(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil {
		return
	}
	keep := deepSeekOpenAIKeepsReasoning(cfg, body)
	messages := openAICompatForwardMessageSlice(body["messages"])
	if len(messages) == 0 {
		return
	}
	changed := false
	for i, item := range messages {
		msg := mapFromAny(item)
		if msg == nil || !strings.EqualFold(strings.TrimSpace(fmt.Sprint(msg["role"])), "assistant") {
			continue
		}
		thinking, rest, split := splitAssistantThinkingContent(msg["content"])
		mutated := false
		if keep {
			reasoning, isString := msg["reasoning_content"].(string)
			if len(thinking) > 0 {
				text := thinkingBlocksText(thinking)
				// An empty string is the loop's placeholder for a missing
				// trace. A thinking block beside it is the real chain.
				if !isString || (reasoning == "" && text != "") {
					msg["reasoning_content"] = text
					mutated = true
				}
			}
		} else if _, ok := msg["reasoning_content"]; ok {
			delete(msg, "reasoning_content")
			mutated = true
		}
		if split {
			msg["content"] = rest
			mutated = true
		}
		// thought_signature is only an input to the Anthropic converter.
		// OpenAI-compatible forwards keep the previous wire shape.
		if _, ok := msg["thought_signature"]; ok {
			delete(msg, "thought_signature")
			mutated = true
		}
		if mutated {
			messages[i] = msg
			changed = true
		}
	}
	if changed {
		body["messages"] = messages
	}
}

// splitAssistantThinkingContent pulls Anthropic thinking blocks out of an
// assistant content array. split is false when content had no thinking block,
// so the caller leaves the original value alone.
func splitAssistantThinkingContent(raw interface{}) (thinking []interface{}, rest interface{}, split bool) {
	blocks := openAICompatForwardSlice(raw)
	if len(blocks) == 0 {
		return nil, raw, false
	}
	kept := make([]interface{}, 0, len(blocks))
	for _, block := range blocks {
		m := mapFromAny(block)
		if m == nil {
			kept = append(kept, block)
			continue
		}
		if strings.EqualFold(strings.TrimSpace(fmt.Sprint(m["type"])), "thinking") {
			thinking = append(thinking, cloneThinkingBlock(m))
			split = true
			continue
		}
		kept = append(kept, block)
	}
	if !split {
		return nil, raw, false
	}
	if len(kept) == 0 {
		return thinking, "", true
	}
	return thinking, kept, true
}

func cloneThinkingBlock(m map[string]interface{}) map[string]interface{} {
	block := map[string]interface{}{"type": "thinking"}
	if thinking, ok := m["thinking"].(string); ok {
		block["thinking"] = thinking
	} else if text, ok := m["text"].(string); ok {
		block["thinking"] = text
	} else {
		block["thinking"] = ""
	}
	if sig := strings.TrimSpace(fmt.Sprint(m["signature"])); sig != "" && sig != "<nil>" {
		block["signature"] = sig
	}
	return block
}

func thinkingBlocksText(blocks []interface{}) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		m := mapFromAny(block)
		if m == nil {
			continue
		}
		text, _ := m["thinking"].(string)
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "")
}

func sanitizeOpenAICompatForwardMessagesForSDK(raw interface{}) []interface{} {
	items := openAICompatForwardMessageSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]interface{}, 0, len(items))
	var pendingToolCallIDs []string
	for _, item := range items {
		m := mapFromAny(item)
		if m == nil {
			pendingToolCallIDs = nil
			continue
		}
		role := strings.TrimSpace(fmt.Sprint(m["role"]))
		switch role {
		case "system", "developer":
			pendingToolCallIDs = nil
			out = append(out, map[string]interface{}{
				"role":    role,
				"content": sanitizeOpenAICompatForwardMessageContent(m["content"], false),
			})
		case "user":
			pendingToolCallIDs = nil
			clean := map[string]interface{}{
				"role":    role,
				"content": sanitizeOpenAICompatForwardMessageContent(m["content"], true),
			}
			if name := strings.TrimSpace(fmt.Sprint(m["name"])); name != "" && name != "<nil>" {
				clean["name"] = name
			}
			out = append(out, clean)
		case "assistant":
			clean := map[string]interface{}{"role": role}
			if _, ok := m["content"]; ok {
				// Keep thinking blocks. The Anthropic converter turns them into
				// content[].thinking. The OpenAI wire strips them again below.
				clean["content"] = sanitizeOpenAICompatForwardMessageContentMode(m["content"], true, true)
			}
			if reasoning, ok := m["reasoning_content"].(string); ok {
				clean["reasoning_content"] = reasoning
			}
			if sig := strings.TrimSpace(fmt.Sprint(m["thought_signature"])); sig != "" && sig != "<nil>" {
				clean["thought_signature"] = sig
			}
			if toolCalls := sanitizeOpenAICompatForwardToolCallsForSDK(m["tool_calls"]); len(toolCalls) > 0 {
				clean["tool_calls"] = toolCalls
				pendingToolCallIDs = openAICompatForwardToolCallIDs(toolCalls)
			} else {
				pendingToolCallIDs = nil
			}
			if functionCall := sanitizeOpenAICompatForwardFunctionCallForSDK(m["function_call"]); functionCall != nil {
				clean["function_call"] = functionCall
			}
			out = append(out, clean)
		case "tool":
			callID := strings.TrimSpace(fmt.Sprint(m["tool_call_id"]))
			if (callID == "" || callID == "<nil>") && len(pendingToolCallIDs) > 0 {
				callID = pendingToolCallIDs[0]
				pendingToolCallIDs = pendingToolCallIDs[1:]
			} else if len(pendingToolCallIDs) > 0 && callID == pendingToolCallIDs[0] {
				pendingToolCallIDs = pendingToolCallIDs[1:]
			}
			if callID == "" || callID == "<nil>" {
				continue
			}
			out = append(out, map[string]interface{}{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      stringifyOpenAICompatForwardToolOutput(m["content"]),
			})
		default:
			pendingToolCallIDs = nil
			if role == "" || role == "<nil>" {
				continue
			}
			out = append(out, map[string]interface{}{
				"role":    role,
				"content": sanitizeOpenAICompatForwardMessageContent(m["content"], true),
			})
		}
	}
	return out
}

func sanitizeOpenAICompatForwardMessageContent(raw interface{}, allowBlocks bool) interface{} {
	return sanitizeOpenAICompatForwardMessageContentMode(raw, allowBlocks, false)
}

func sanitizeOpenAICompatForwardMessageContentMode(raw interface{}, allowBlocks, keepThinking bool) interface{} {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	if !allowBlocks {
		return openAICompatForwardTextContent(raw)
	}
	blocks := openAICompatForwardSlice(raw)
	if len(blocks) == 0 {
		return stringifyOpenAICompatForwardToolOutput(raw)
	}
	out := make([]interface{}, 0, len(blocks))
	for _, block := range blocks {
		m := mapFromAny(block)
		if m == nil {
			continue
		}
		switch strings.TrimSpace(fmt.Sprint(m["type"])) {
		case "text", "input_text", "output_text":
			text := strings.TrimSpace(fmt.Sprint(firstOpenAICompatNonNil(m["text"], m["content"])))
			if text != "" && text != "<nil>" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			}
		case "thinking":
			if !keepThinking {
				continue
			}
			block := map[string]interface{}{"type": "thinking"}
			if thinking, ok := m["thinking"].(string); ok {
				block["thinking"] = thinking
			} else if text, ok := m["text"].(string); ok {
				block["thinking"] = text
			} else {
				// DeepSeek rejects a thinking block that omits this field,
				// including when the text is empty.
				block["thinking"] = ""
			}
			if sig := strings.TrimSpace(fmt.Sprint(m["signature"])); sig != "" && sig != "<nil>" {
				block["signature"] = sig
			}
			out = append(out, block)
		case "image_url":
			if imageURL := mapFromAny(m["image_url"]); imageURL != nil {
				clean := map[string]interface{}{}
				if url := strings.TrimSpace(fmt.Sprint(imageURL["url"])); url != "" && url != "<nil>" {
					clean["url"] = url
				}
				if detail := strings.TrimSpace(fmt.Sprint(imageURL["detail"])); detail != "" && detail != "<nil>" {
					clean["detail"] = detail
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "image_url", "image_url": clean})
				}
			} else if rawURL, ok := m["image_url"].(string); ok {
				if url := strings.TrimSpace(rawURL); url != "" && url != "<nil>" {
					out = append(out, map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": url}})
				}
			}
		case "input_audio":
			if audio := mapFromAny(m["input_audio"]); audio != nil {
				clean := map[string]interface{}{}
				if data := strings.TrimSpace(fmt.Sprint(audio["data"])); data != "" && data != "<nil>" {
					clean["data"] = data
				}
				if format := strings.TrimSpace(fmt.Sprint(audio["format"])); format != "" && format != "<nil>" {
					clean["format"] = format
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "input_audio", "input_audio": clean})
				}
			}
		case "file":
			if file := mapFromAny(m["file"]); file != nil {
				clean := map[string]interface{}{}
				for _, key := range []string{"file_id", "filename", "file_data"} {
					if value := strings.TrimSpace(fmt.Sprint(file[key])); value != "" && value != "<nil>" {
						clean[key] = value
					}
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "file", "file": clean})
				}
			}
		}
	}
	if len(out) == 0 {
		return openAICompatForwardTextContent(raw)
	}
	return out
}

func sanitizeOpenAICompatForwardToolCallsForSDK(raw interface{}) []interface{} {
	items := openAICompatForwardSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		call := mapFromAny(item)
		if call == nil {
			continue
		}
		id := strings.TrimSpace(fmt.Sprint(call["id"]))
		fn := mapFromAny(call["function"])
		name := ""
		if fn != nil {
			name = strings.TrimSpace(fmt.Sprint(fn["name"]))
		}
		if name == "" || name == "<nil>" {
			continue
		}
		if id == "" || id == "<nil>" {
			id = randomOpenAICompatForwardToolCallID()
		}
		args := "{}"
		if rawArgs, ok := fn["arguments"]; ok {
			args = stringifyOpenAICompatForwardFunctionArguments(rawArgs)
		}
		out = append(out, map[string]interface{}{
			"id":   id,
			"type": "function",
			"function": map[string]interface{}{
				"name":      name,
				"arguments": args,
			},
		})
	}
	return out
}

func randomOpenAICompatForwardToolCallID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "call_generated"
	}
	return fmt.Sprintf("call_%x", b)
}

func sanitizeOpenAICompatForwardToolsForSDK(raw interface{}) []interface{} {
	items := openAICompatForwardSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]interface{}, 0, len(items))
	for _, item := range items {
		tool := mapFromAny(item)
		if tool == nil {
			continue
		}
		fn := mapFromAny(tool["function"])
		if fn == nil && strings.TrimSpace(fmt.Sprint(tool["type"])) == "function" {
			fn = tool
		}
		if fn == nil {
			continue
		}
		name := strings.TrimSpace(fmt.Sprint(fn["name"]))
		if name == "" || name == "<nil>" {
			continue
		}
		cleanFn := map[string]interface{}{"name": name}
		if desc := strings.TrimSpace(fmt.Sprint(fn["description"])); desc != "" && desc != "<nil>" {
			cleanFn["description"] = desc
		}
		if params, ok := fn["parameters"]; ok && params != nil {
			cleanFn["parameters"] = params
		}
		if strict, ok := fn["strict"].(bool); ok {
			cleanFn["strict"] = strict
		}
		out = append(out, map[string]interface{}{"type": "function", "function": cleanFn})
	}
	return out
}

func sanitizeOpenAICompatForwardToolChoiceForSDK(raw interface{}) interface{} {
	if s, ok := raw.(string); ok {
		choice := strings.TrimSpace(s)
		switch choice {
		case "none", "auto", "required":
			return choice
		default:
			return nil
		}
	}
	m := mapFromAny(raw)
	if m == nil {
		return nil
	}
	typ := strings.TrimSpace(fmt.Sprint(m["type"]))
	if typ == "<nil>" {
		typ = ""
	}
	// These three are already the legal string values. Keeping the object
	// makes hy3 return HTTP 400, and dropping it turns an explicit none into
	// the default auto.
	switch typ {
	case "none", "auto", "required":
		return typ
	}
	if typ == "" {
		typ = "function"
	}
	if typ != "function" {
		return nil
	}
	fn := mapFromAny(m["function"])
	name := strings.TrimSpace(fmt.Sprint(m["name"]))
	if (name == "" || name == "<nil>") && fn != nil {
		name = strings.TrimSpace(fmt.Sprint(fn["name"]))
	}
	if name == "" || name == "<nil>" {
		return nil
	}
	return map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": name}}
}

func sanitizeOpenAICompatForwardFunctionCallForSDK(raw interface{}) interface{} {
	if s, ok := raw.(string); ok {
		choice := strings.TrimSpace(s)
		switch choice {
		case "none", "auto":
			return choice
		default:
			return nil
		}
	}
	m := mapFromAny(raw)
	if m == nil {
		return nil
	}
	name := strings.TrimSpace(fmt.Sprint(m["name"]))
	if name == "" || name == "<nil>" {
		return nil
	}
	args := stringifyOpenAICompatForwardFunctionArguments(m["arguments"])
	return map[string]interface{}{"name": name, "arguments": args}
}

func stringifyOpenAICompatForwardFunctionArguments(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return "{}"
	case string:
		text := strings.TrimSpace(v)
		if text != "" && json.Valid([]byte(text)) {
			return text
		}
	default:
		data, err := json.Marshal(v)
		if err == nil && len(data) > 0 && string(data) != "null" && json.Valid(data) {
			return string(data)
		}
	}
	return "{}"
}

func sanitizeOpenAICompatForwardResponseFormatForSDK(raw interface{}) interface{} {
	m := mapFromAny(raw)
	if m == nil {
		return nil
	}
	typ := strings.TrimSpace(fmt.Sprint(m["type"]))
	switch typ {
	case "text", "json_object":
		return map[string]interface{}{"type": typ}
	case "json_schema":
		js := mapFromAny(m["json_schema"])
		if js == nil {
			return nil
		}
		name := strings.TrimSpace(fmt.Sprint(js["name"]))
		if name == "" || name == "<nil>" {
			return nil
		}
		schema, ok := js["schema"]
		if !ok || schema == nil {
			return nil
		}
		clean := map[string]interface{}{"name": name, "schema": schema}
		if desc := strings.TrimSpace(fmt.Sprint(js["description"])); desc != "" && desc != "<nil>" {
			clean["description"] = desc
		}
		if strict, ok := js["strict"].(bool); ok {
			clean["strict"] = strict
		}
		return map[string]interface{}{"type": "json_schema", "json_schema": clean}
	default:
		return nil
	}
}

func sanitizeCodeGenOpenAICompatForwardBody(cfg MaclawLLMConfig, body map[string]interface{}) {
	sanitizeOpenAICompatForwardBody(cfg, body)
}

func normalizeOpenAICompatForwardToolChoice(body map[string]interface{}) {
	if _, ok := body["tool_choice"]; !ok {
		return
	}
	if !openAICompatForwardHasTools(body) {
		delete(body, "tool_choice")
	}
}

func openAICompatForwardHasTools(body map[string]interface{}) bool {
	tools, ok := body["tools"]
	return ok && openAICompatForwardArrayLen(tools) > 0
}

func openAICompatForwardArrayLen(value interface{}) int {
	return len(openAICompatForwardSlice(value))
}

func normalizeDeepSeekFlashForwardBody(cfg MaclawLLMConfig, body map[string]interface{}) {
	if n, ok := openAICompatPositiveIntValue(body["n"]); ok && n > 1 {
		body["n"] = 1
	}
	if rf := mapFromAny(body["response_format"]); rf != nil {
		// Only the DeepSeek relay dialect rejects json_schema. Mistral's hosted
		// flash checkpoint keeps the Mistral schema, which enforces json_schema
		// natively, so the strict form survives the forward there.
		if strings.TrimSpace(fmt.Sprint(rf["type"])) == "json_schema" && !IsMistralAIAPIEndpoint(cfg) {
			body["response_format"] = map[string]interface{}{"type": "json_object"}
		}
	}
}

func openAICompatPositiveIntValue(value interface{}) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v > 0
	case int64:
		return int(v), v > 0
	case float64:
		if v == float64(int(v)) && v > 0 {
			return int(v), true
		}
	case json.Number:
		if i, err := v.Int64(); err == nil && i > 0 {
			return int(i), true
		}
	}
	return 0, false
}

func normalizeOpenAICompatForwardTools(body map[string]interface{}) {
	if tools, ok := body["tools"]; ok {
		body["tools"] = normalizeOpenAICompatForwardToolsValue(tools)
	}
	if functions, ok := body["functions"]; ok {
		body["functions"] = normalizeOpenAICompatForwardFunctionsValue(functions)
	}
}

func normalizeOpenAICompatForwardToolsValue(tools interface{}) interface{} {
	switch x := tools.(type) {
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, tool := range x {
			if m := mapFromAny(tool); m != nil {
				out[i] = normalizeOpenAICompatForwardTool(m)
			} else {
				out[i] = tool
			}
		}
		return out
	case []map[string]interface{}:
		out := make([]map[string]interface{}, len(x))
		for i, tool := range x {
			out[i] = normalizeOpenAICompatForwardTool(tool)
		}
		return out
	case []map[string]string:
		out := make([]interface{}, 0, len(x))
		for _, tool := range x {
			if m := mapFromAny(tool); m != nil {
				out = append(out, normalizeOpenAICompatForwardTool(m))
			}
		}
		return out
	default:
		items := openAICompatForwardSlice(tools)
		if len(items) == 0 {
			return tools
		}
		out := make([]interface{}, 0, len(items))
		for _, tool := range items {
			if m := mapFromAny(tool); m != nil {
				out = append(out, normalizeOpenAICompatForwardTool(m))
			}
		}
		return out
	}
}

func normalizeOpenAICompatForwardFunctionsValue(functions interface{}) interface{} {
	switch x := functions.(type) {
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, fn := range x {
			if m := mapFromAny(fn); m != nil {
				out[i] = normalizeOpenAICompatForwardFunction(m)
			} else {
				out[i] = fn
			}
		}
		return out
	case []map[string]interface{}:
		out := make([]map[string]interface{}, len(x))
		for i, fn := range x {
			out[i] = normalizeOpenAICompatForwardFunction(fn)
		}
		return out
	case []map[string]string:
		out := make([]interface{}, 0, len(x))
		for _, fn := range x {
			if m := mapFromAny(fn); m != nil {
				out = append(out, normalizeOpenAICompatForwardFunction(m))
			}
		}
		return out
	default:
		items := openAICompatForwardSlice(functions)
		if len(items) == 0 {
			return functions
		}
		out := make([]interface{}, 0, len(items))
		for _, fn := range items {
			if m := mapFromAny(fn); m != nil {
				out = append(out, normalizeOpenAICompatForwardFunction(m))
			}
		}
		return out
	}
}

func normalizeOpenAICompatForwardTool(tool map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(tool)+1)
	for k, v := range tool {
		out[k] = v
	}
	if fn := mapFromAny(out["function"]); fn != nil {
		out["function"] = normalizeOpenAICompatForwardFunction(fn)
	}
	if _, ok := out["type"]; !ok {
		out["type"] = "function"
	}
	return out
}

func normalizeOpenAICompatForwardFunction(fn map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(fn)+1)
	for k, v := range fn {
		out[k] = v
	}
	if params, ok := out["parameters"]; ok && params != nil {
		out["parameters"] = normalizeOpenAICompatForwardSchemaShape(params)
	} else {
		out["parameters"] = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
	}
	return out
}

func normalizeOpenAICompatForwardSchemaShape(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x)+2)
		for k, val := range x {
			if k == "properties" {
				out[k] = normalizeOpenAICompatForwardSchemaProperties(val)
			} else {
				out[k] = normalizeOpenAICompatForwardSchemaShape(val)
			}
		}
		typ := strings.TrimSpace(fmt.Sprint(out["type"]))
		if typ == "" || typ == "<nil>" {
			out["type"] = "object"
			typ = "object"
		}
		if typ == "object" {
			if _, ok := out["properties"]; !ok {
				out["properties"] = map[string]interface{}{}
			}
		}
		if typ == "array" {
			if _, ok := out["items"]; !ok {
				out["items"] = map[string]interface{}{"type": "string"}
			}
		}
		return out
	case map[string]string:
		out := make(map[string]interface{}, len(x)+2)
		for k, val := range x {
			out[k] = val
		}
		typ := strings.TrimSpace(fmt.Sprint(out["type"]))
		if typ == "" || typ == "<nil>" {
			out["type"] = "object"
			typ = "object"
		}
		if typ == "object" {
			if _, ok := out["properties"]; !ok {
				out["properties"] = map[string]interface{}{}
			}
		}
		if typ == "array" {
			if _, ok := out["items"]; !ok {
				out["items"] = map[string]interface{}{"type": "string"}
			}
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, val := range x {
			out[i] = normalizeOpenAICompatForwardSchemaShape(val)
		}
		return out
	case []map[string]interface{}:
		out := make([]interface{}, 0, len(x))
		for _, val := range x {
			out = append(out, normalizeOpenAICompatForwardSchemaShape(val))
		}
		return out
	default:
		return v
	}
}

func normalizeOpenAICompatForwardSchemaProperties(v interface{}) interface{} {
	props := mapFromAny(v)
	if props == nil {
		return v
	}
	out := make(map[string]interface{}, len(props))
	for name, schema := range props {
		out[name] = normalizeOpenAICompatForwardSchemaShape(schema)
	}
	return out
}

func ensureDeepSeekFlashForwardJSONResponseInstruction(body map[string]interface{}) {
	responseFormat := mapFromAny(body["response_format"])
	if responseFormat == nil || strings.TrimSpace(fmt.Sprint(responseFormat["type"])) != "json_object" {
		return
	}
	messages := openAICompatForwardMessageSlice(body["messages"])
	if len(messages) == 0 || openAICompatForwardMessagesMentionJSON(messages) {
		return
	}
	body["messages"] = prependOrMergeOpenAICompatForwardSystemMessage(messages, "Respond with a valid JSON object.")
}

func openAICompatForwardMessagesMentionJSON(messages []interface{}) bool {
	for _, message := range messages {
		m := mapFromAny(message)
		if m == nil {
			continue
		}
		if strings.Contains(strings.ToLower(openAICompatForwardTextContent(m["content"])), "json") {
			return true
		}
	}
	return false
}

func prependOrMergeOpenAICompatForwardSystemMessage(messages []interface{}, content string) []interface{} {
	if len(messages) == 0 {
		return []interface{}{map[string]interface{}{"role": "system", "content": content}}
	}
	first := mapFromAny(messages[0])
	if first != nil {
		if role, _ := first["role"].(string); role == "system" {
			patched := make(map[string]interface{}, len(first))
			for k, v := range first {
				patched[k] = v
			}
			existing := strings.TrimSpace(openAICompatForwardTextContent(first["content"]))
			if existing == "" {
				patched["content"] = content
			} else {
				patched["content"] = existing + "\n\n" + content
			}
			out := make([]interface{}, len(messages))
			copy(out, messages)
			out[0] = patched
			return out
		}
	}
	out := make([]interface{}, 0, len(messages)+1)
	out = append(out, map[string]interface{}{"role": "system", "content": content})
	out = append(out, messages...)
	return out
}

func normalizeOpenAICompatForwardTextOnlyMessages(body map[string]interface{}, fillEmptyUser, foldThinking bool) {
	raw := openAICompatForwardMessageSlice(body["messages"])
	if len(raw) == 0 {
		return
	}
	out := make([]interface{}, 0, len(raw))
	for _, msg := range raw {
		m := mapFromAny(msg)
		if m == nil {
			out = append(out, msg)
			continue
		}
		cp := make(map[string]interface{}, len(m))
		for k, v := range m {
			cp[k] = v
		}
		role, _ := cp["role"].(string)
		if role == "developer" {
			role = "system"
			cp["role"] = role
		}
		if foldThinking && role == "assistant" {
			reasoning, isString := cp["reasoning_content"].(string)
			if !isString || reasoning == "" {
				if thinking, _, _ := splitAssistantThinkingContent(cp["content"]); len(thinking) > 0 {
					if text := thinkingBlocksText(thinking); text != "" {
						cp["reasoning_content"] = text
					}
				}
			}
		}
		if !openAICompatForwardContentHasMedia(cp["content"]) {
			cp["content"] = openAICompatForwardTextContent(cp["content"])
		}
		if fillEmptyUser {
			if role, _ := cp["role"].(string); role == "user" && strings.TrimSpace(fmt.Sprint(cp["content"])) == "" {
				cp["content"] = "[No user content provided]"
			}
		}
		out = append(out, cp)
	}
	body["messages"] = out
}

// openAICompatForwardContentHasMedia reports whether forwarded content carries
// a media block (image, audio, file, video). Such content stays structured;
// text-only block lists (including internal thinking blocks) still collapse to
// a string exactly as before.
func openAICompatForwardContentHasMedia(raw interface{}) bool {
	var blocks []interface{}
	switch v := raw.(type) {
	case []interface{}:
		blocks = v
	case []map[string]interface{}:
		blocks = make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
	case []map[string]string:
		blocks = make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
	default:
		blocks = openAICompatForwardSlice(v)
	}
	for _, block := range blocks {
		m := mapFromAny(block)
		if m == nil {
			continue
		}
		if OpenAICompatForwardContentBlockIsMedia(m) {
			return true
		}
	}
	return false
}

func openAICompatForwardMessageSlice(raw interface{}) []interface{} {
	switch v := raw.(type) {
	case []interface{}:
		return v
	case []map[string]interface{}:
		out := make([]interface{}, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	case []map[string]string:
		out := make([]interface{}, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	default:
		return openAICompatForwardSlice(raw)
	}
}

func openAICompatForwardSlice(raw interface{}) []interface{} {
	switch v := raw.(type) {
	case nil:
		return nil
	case []interface{}:
		return v
	case []map[string]interface{}:
		out := make([]interface{}, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	case []map[string]string:
		out := make([]interface{}, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	default:
		data, err := json.Marshal(v)
		if err != nil || len(data) == 0 || string(data) == "null" {
			return nil
		}
		var out []interface{}
		if err := json.Unmarshal(data, &out); err != nil {
			return nil
		}
		return out
	}
}

func openAICompatForwardTextContent(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return v
	case []interface{}:
		return joinOpenAICompatForwardTextBlocks(v)
	case []map[string]interface{}:
		blocks := make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
		return joinOpenAICompatForwardTextBlocks(blocks)
	case []map[string]string:
		blocks := make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
		return joinOpenAICompatForwardTextBlocks(blocks)
	default:
		blocks := openAICompatForwardSlice(v)
		if len(blocks) == 0 {
			return fmt.Sprint(v)
		}
		return joinOpenAICompatForwardTextBlocks(blocks)
	}
}

func joinOpenAICompatForwardTextBlocks(blocks []interface{}) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		m := mapFromAny(block)
		if m == nil {
			continue
		}
		switch strings.TrimSpace(fmt.Sprint(m["type"])) {
		case "text", "input_text", "output_text":
		default:
			continue
		}
		text, _ := m["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			text, _ = m["content"].(string)
			text = strings.TrimSpace(text)
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func forwardAnthropicCompatRequest(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client, responseModel string) ([]byte, int, error) {
	if body == nil {
		body = make(map[string]interface{})
	}
	ApplyReasoningControls(cfg, body, ReasoningAPIAnthropic)
	anthropicReq := openaiToAnthropic(body, cfg.UpstreamModel())
	// Conversion rebuilds the body and drops unknown keys. Apply the member
	// overrides on the Anthropic map that the SDK sends.
	cfg.applyMemberUpstreamBody(anthropicReq)
	// Member max_tokens and budget_tokens land after the converter's own
	// fit, and JSON numbers are not ints. Fit the body that is sent.
	FitAnthropicThinkingBudget(anthropicReq)
	respBody, statusCode, err := forwardAnthropicMessageWithSDK(ctx, cfg, anthropicReq, client)
	if err != nil {
		if statusCode >= 400 {
			return openAICompatAnthropicUpstreamError(statusCode, respBody)
		}
		return nil, statusCode, err
	}
	if statusCode >= 400 {
		return openAICompatAnthropicUpstreamError(statusCode, respBody)
	}
	var respMap map[string]interface{}
	if err := json.Unmarshal(respBody, &respMap); err != nil {
		return nil, 0, fmt.Errorf("parse anthropic response: %w", err)
	}
	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = cfg.UpstreamModel()
	}
	openaiResp := anthropicToOpenAI(respMap, model)
	data, err := json.Marshal(openaiResp)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal openai response: %w", err)
	}
	return data, http.StatusOK, nil
}

func openAICompatForwardUpstreamErrorMessage(statusCode int, body []byte) string {
	msg := openAICompatForwardExtractErrorMessage(body)
	if msg == "" {
		return fmt.Sprintf("upstream error (HTTP %d): body_len=%d", statusCode, len(body))
	}
	return fmt.Sprintf("upstream error (HTTP %d): %s", statusCode, msg)
}

func openAICompatForwardExtractErrorMessage(body []byte) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	if errorObj, ok := payload["error"].(map[string]interface{}); ok {
		if msg := strings.TrimSpace(fmt.Sprint(errorObj["message"])); msg != "" && msg != "<nil>" {
			return openAICompatForwardCompactErrorMessage(msg)
		}
	}
	if msg := strings.TrimSpace(fmt.Sprint(payload["message"])); msg != "" && msg != "<nil>" {
		return openAICompatForwardCompactErrorMessage(msg)
	}
	return ""
}

func openAICompatForwardCompactErrorMessage(msg string) string {
	msg = strings.Join(strings.Fields(msg), " ")
	const limit = 300
	runes := []rune(msg)
	if len(runes) <= limit {
		return msg
	}
	return string(runes[:limit]) + "..."
}

// openaiToResponses converts an OpenAI Chat Completions request body
// to a Responses API request body.
func openaiToResponses(body map[string]interface{}, model string) map[string]interface{} {
	responsesReq := map[string]interface{}{
		"model":  model,
		"stream": false,
	}
	messages := openAICompatForwardMessageSlice(body["messages"])
	converted := convertOpenAIToResponsesInput(messages)
	responsesReq["input"] = converted.Input
	if converted.Instructions != "" {
		responsesReq["instructions"] = converted.Instructions
	}
	if tools := openAICompatForwardSlice(body["tools"]); len(tools) > 0 {
		responsesReq["tools"] = convertResponsesToolsAny(tools)
	}
	if toolChoice, ok := body["tool_choice"]; ok {
		if converted := openAICompatResponsesToolChoiceFromChatToolChoice(toolChoice); converted != nil {
			responsesReq["tool_choice"] = converted
		}
	}
	if _, ok := body["max_output_tokens"]; !ok {
		if v, ok := body["max_completion_tokens"]; ok {
			responsesReq["max_output_tokens"] = v
		} else if v, ok := body["max_tokens"]; ok {
			responsesReq["max_output_tokens"] = v
		}
	} else {
		responsesReq["max_output_tokens"] = body["max_output_tokens"]
	}
	if _, ok := body["text"]; !ok {
		if format := openAICompatResponsesTextFormatFromChatResponseFormat(body["response_format"]); format != nil {
			responsesReq["text"] = map[string]interface{}{"format": format}
		}
	} else {
		responsesReq["text"] = body["text"]
	}
	for _, key := range []string{"metadata", "store", "reasoning"} {
		if v, ok := body[key]; ok {
			responsesReq[key] = v
		}
	}
	return responsesReq
}

func openAICompatResponsesToolChoiceFromChatToolChoice(raw interface{}) interface{} {
	if s, ok := raw.(string); ok {
		choice := strings.TrimSpace(s)
		switch choice {
		case "auto", "none", "required":
			return choice
		default:
			return nil
		}
	}
	choice := mapFromAny(raw)
	if choice == nil {
		return nil
	}
	typ := strings.TrimSpace(fmt.Sprint(choice["type"]))
	if typ == "" || typ == "<nil>" {
		typ = "function"
	}
	if typ != "function" {
		return nil
	}
	fn := mapFromAny(choice["function"])
	name := strings.TrimSpace(fmt.Sprint(choice["name"]))
	if (name == "" || name == "<nil>") && fn != nil {
		name = strings.TrimSpace(fmt.Sprint(fn["name"]))
	}
	if name == "" || name == "<nil>" {
		return nil
	}
	return map[string]interface{}{"type": "function", "name": name}
}

func openAICompatResponsesTextFormatFromChatResponseFormat(raw interface{}) map[string]interface{} {
	format := mapFromAny(raw)
	if format == nil {
		return nil
	}
	typ := strings.TrimSpace(fmt.Sprint(format["type"]))
	switch typ {
	case "text", "json_object":
		return map[string]interface{}{"type": typ}
	case "json_schema":
		schema := mapFromAny(format["json_schema"])
		if schema == nil {
			return nil
		}
		name := strings.TrimSpace(fmt.Sprint(schema["name"]))
		if name == "" || name == "<nil>" {
			return nil
		}
		if _, ok := schema["schema"]; !ok {
			return nil
		}
		out := map[string]interface{}{"type": "json_schema"}
		for k, v := range schema {
			out[k] = v
		}
		return out
	default:
		return nil
	}
}

func convertResponsesToolsAny(tools []interface{}) []map[string]interface{} {
	typed := make([]map[string]interface{}, 0, len(tools))
	for _, item := range tools {
		if m := mapFromAny(item); m != nil {
			typed = append(typed, m)
		}
	}
	return convertResponsesTools(typed)
}

type responsesConvertedInput struct {
	Instructions string
	Input        []interface{}
}

func convertOpenAIToResponsesInput(messages []interface{}) responsesConvertedInput {
	var result responsesConvertedInput
	for _, m := range messages {
		mm := mapFromAny(m)
		if mm == nil {
			continue
		}
		role, _ := mm["role"].(string)
		switch role {
		case "system", "developer":
			if content := openAICompatForwardTextContent(mm["content"]); content != "" {
				if result.Instructions != "" {
					result.Instructions += "\n"
				}
				result.Instructions += content
			}
		case "user":
			result.Input = append(result.Input, map[string]interface{}{
				"type": "message",
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{"type": "input_text", "text": openAICompatForwardTextContent(mm["content"])},
				},
			})
		case "assistant":
			if text := openAICompatForwardTextContent(mm["content"]); text != "" {
				result.Input = append(result.Input, map[string]interface{}{
					"type": "message",
					"role": "assistant",
					"content": []interface{}{
						map[string]interface{}{"type": "output_text", "text": text},
					},
				})
			}
			for _, tc := range extractOpenAIToolCalls(mm) {
				result.Input = append(result.Input, map[string]interface{}{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      tc.Name,
					"arguments": tc.Arguments,
				})
			}
		case "tool":
			result.Input = append(result.Input, map[string]interface{}{
				"type":    "function_call_output",
				"call_id": stringFromMap(mm, "tool_call_id"),
				"output":  stringifyOpenAICompatForwardToolOutput(mm["content"]),
			})
		}
	}
	if result.Input == nil {
		result.Input = []interface{}{}
	}
	return result
}

func stringifyOpenAICompatForwardToolOutput(raw interface{}) string {
	switch raw.(type) {
	case nil:
		return ""
	case string, []interface{}, []map[string]interface{}, []map[string]string:
		if text := openAICompatForwardTextContent(raw); text != "" {
			return text
		}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return fmt.Sprint(raw)
	}
	return string(data)
}

func convertResponsesTools(tools []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, t := range tools {
		fn := mapFromAny(t["function"])
		if fn == nil && strings.TrimSpace(fmt.Sprint(t["type"])) == "function" {
			fn = t
		}
		if fn == nil {
			continue
		}
		tool := map[string]interface{}{"type": "function"}
		if name, ok := fn["name"]; ok {
			tool["name"] = name
		}
		if desc, ok := fn["description"]; ok {
			tool["description"] = desc
		}
		if params, ok := fn["parameters"]; ok {
			tool["parameters"] = params
		}
		if strict, ok := fn["strict"].(bool); ok {
			tool["strict"] = strict
		}
		out = append(out, tool)
	}
	return out
}

// responsesToOpenAIUsage converts Responses API usage into OpenAI-compatible
// chat completion usage while preserving prompt-cache counters.
func responsesToOpenAIUsage(raw interface{}) map[string]interface{} {
	fields := ParseLLMUsageFields(mapFromAny(raw))
	result := map[string]interface{}{
		"prompt_tokens":     float64(fields.Input),
		"completion_tokens": float64(fields.Output),
		"total_tokens":      float64(fields.Total),
	}
	if fields.Cached > 0 || fields.Written > 0 {
		result["prompt_tokens_details"] = map[string]interface{}{
			"cached_tokens": fields.Cached,
		}
	}
	if fields.Cached > 0 {
		result["cache_read_input_tokens"] = float64(fields.Cached)
	}
	if fields.Written > 0 {
		result["cache_write_input_tokens"] = float64(fields.Written)
		details := result["prompt_tokens_details"].(map[string]interface{})
		details["cache_creation_input_tokens"] = fields.Written
	}
	return result
}

// responsesToOpenAI converts a Responses API response body
// to an OpenAI Chat Completions response body.
func responsesToOpenAI(resp map[string]interface{}, model string) map[string]interface{} {
	var contentBuilder strings.Builder
	var toolCalls []interface{}
	for _, item := range openAICompatForwardSlice(resp["output"]) {
		itemMap := mapFromAny(item)
		if itemMap == nil {
			continue
		}
		itemType, _ := itemMap["type"].(string)
		switch itemType {
		case "message":
			for _, block := range openAICompatForwardSlice(itemMap["content"]) {
				blockMap := mapFromAny(block)
				if blockMap == nil {
					continue
				}
				blockType, _ := blockMap["type"].(string)
				if blockType == "output_text" {
					text, _ := blockMap["text"].(string)
					contentBuilder.WriteString(text)
				}
			}
		case "function_call":
			callID, _ := itemMap["call_id"].(string)
			if callID == "" {
				callID, _ = itemMap["id"].(string)
			}
			name, _ := itemMap["name"].(string)
			args, _ := itemMap["arguments"].(string)
			if callID != "" && name != "" {
				toolCalls = append(toolCalls, map[string]interface{}{
					"id":   callID,
					"type": "function",
					"function": map[string]interface{}{
						"name":      name,
						"arguments": args,
					},
				})
			}
		}
	}
	contentText := contentBuilder.String()
	message := map[string]interface{}{
		"role":    "assistant",
		"content": contentText,
	}
	finishReason := "stop"
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
		finishReason = "tool_calls"
	}
	usage := responsesToOpenAIUsage(resp["usage"])
	id, _ := resp["id"].(string)
	if id == "" {
		id = "chatcmpl-proxy"
	}
	return map[string]interface{}{
		"id":     id,
		"object": "chat.completion",
		"model":  model,
		"choices": []interface{}{
			map[string]interface{}{
				"index":         0,
				"message":       message,
				"finish_reason": finishReason,
			},
		},
		"usage": usage,
	}
}

func forwardResponsesCompat(ctx context.Context, cfg MaclawLLMConfig, body map[string]interface{}, client *http.Client, responseModel string) ([]byte, int, error) {
	fwd := make(map[string]interface{}, len(body))
	for k, v := range body {
		fwd[k] = v
	}
	sanitizeOpenAICompatForwardBodyForResponses(cfg, fwd)
	responsesReq := openaiToResponses(fwd, cfg.UpstreamModel())
	ApplyReasoningControls(cfg, responsesReq, ReasoningAPIResponses)
	cfg.applyMemberUpstreamBody(responsesReq)
	jsonBody, err := json.Marshal(responsesReq)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal responses request: %w", err)
	}
	upstreamURL := openAIResponsesEndpoint(cfg.URL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, 0, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", cfg.UserAgent())
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	ApplyOpenCodeSessionHeader(req, cfg)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("read response body: %w", err)
	}
	if resp.StatusCode >= 400 {
		errResp := map[string]interface{}{
			"error": map[string]interface{}{
				"message": openAICompatForwardUpstreamErrorMessage(resp.StatusCode, respBody),
				"type":    "server_error",
			},
		}
		data, _ := json.Marshal(errResp)
		return data, resp.StatusCode, nil
	}
	var respMap map[string]interface{}
	if err := json.Unmarshal(respBody, &respMap); err != nil {
		return nil, 0, fmt.Errorf("parse responses api response: %w", err)
	}
	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = cfg.UpstreamModel()
	}
	openaiResp := responsesToOpenAI(respMap, model)
	data, err := json.Marshal(openaiResp)
	if err != nil {
		return nil, 0, fmt.Errorf("marshal openai response: %w", err)
	}
	return data, http.StatusOK, nil
}

func openAIChatCompletionsEndpointForConfig(cfg MaclawLLMConfig) string {
	return openAIChatCompletionsEndpoint(NormalizeGLMCodingPlanOpenAIBaseURL(cfg.URL, cfg.UserAgent()))
}

// openAIChatCompletionsEndpoint constructs the chat/completions URL from a base URL.
// If the URL already ends with "/v1", it appends "/chat/completions" directly;
// otherwise it appends "/v1/chat/completions".
// This avoids double "/v1" when the base URL is e.g. "https://api.deepseek.com/v1".
func openAIChatCompletionsEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(trimmed, "/chat/completions") {
		return trimmed
	}
	if strings.HasSuffix(trimmed, "/paas/v4") {
		return trimmed + "/chat/completions"
	}
	return appendV1Path(baseURL, "/chat/completions")
}

// openAIResponsesEndpoint constructs the responses API URL from a base URL.
// If the URL already ends with "/v1", it appends "/responses" directly;
// otherwise it appends "/v1/responses".
func openAIResponsesEndpoint(baseURL string) string {
	return appendV1Path(baseURL, "/responses")
}

// appendV1Path appends a sub-path under /v1 to a base URL.
// If the base URL already ends with "/v1", the sub-path is appended directly;
// otherwise "/v1" is prepended to the sub-path.
// This is the shared logic behind openAIChatCompletionsEndpoint,
// openAIResponsesEndpoint, and AnthropicMessagesEndpoint.
func appendV1Path(baseURL, subPath string) string {
	trimmed := strings.TrimRight(baseURL, "/")
	if openAICompatEndpointHasVersionSuffix(trimmed) {
		return trimmed + subPath
	}
	return trimmed + "/v1" + subPath
}

func openAICompatEndpointHasVersionSuffix(endpoint string) bool {
	lastSlash := strings.LastIndex(endpoint, "/")
	if lastSlash < 0 || lastSlash == len(endpoint)-1 {
		return false
	}
	segment := strings.ToLower(endpoint[lastSlash+1:])
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	for _, r := range segment[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// sanitizeToolMessages converts tool-calling messages to plain user/assistant
// format for upstream providers that don't support the OpenAI tool calling
// protocol. Specifically:
//   - role:"tool" messages ->role:"user" with content "[Tool Result] ..."
//   - role:"assistant" messages with tool_calls ->keep as assistant, replace
//     content with a text summary of the tool calls, remove tool_calls field
//   - Consecutive converted tool results are merged into a single user message
//     to avoid violating user/assistant alternation requirements.
//   - All other messages pass through unchanged.
func sanitizeToolMessages(raw interface{}) interface{} {
	msgs := openAICompatForwardSlice(raw)
	if len(msgs) == 0 {
		return raw
	}
	out := make([]interface{}, 0, len(msgs))
	for _, m := range msgs {
		msg := mapFromAny(m)
		if msg == nil {
			out = append(out, m)
			continue
		}
		role, _ := msg["role"].(string)
		switch role {
		case "tool":
			// Convert tool result to user message
			content := openAICompatForwardTextContent(msg["content"])
			name, _ := msg["name"].(string)
			label := "[Tool Result"
			if name != "" {
				label += ": " + name
			}
			label += "] "
			newContent := label + content

			// Merge with previous user message if the last output is also
			// a user message (from a prior tool conversion), to avoid
			// consecutive user messages that some APIs reject.
			if len(out) > 0 {
				prev, ok := out[len(out)-1].(map[string]interface{})
				if ok {
					prevRole, _ := prev["role"].(string)
					if prevRole == "user" {
						prevContent, _ := prev["content"].(string)
						prev["content"] = prevContent + "\n" + newContent
						continue
					}
				}
			}
			out = append(out, map[string]interface{}{
				"role":    "user",
				"content": newContent,
			})
		case "assistant":
			toolCalls, hasToolCalls := msg["tool_calls"]
			if !hasToolCalls || toolCalls == nil {
				out = append(out, m)
				continue
			}
			// Convert assistant tool_calls to plain text
			content := openAICompatForwardTextContent(msg["content"])
			callSummary := summarizeToolCalls(toolCalls)
			if content != "" && callSummary != "" {
				content = content + "\n" + callSummary
			} else if callSummary != "" {
				content = callSummary
			}
			cleaned := make(map[string]interface{}, len(msg))
			for k, v := range msg {
				if k == "tool_calls" {
					continue
				}
				cleaned[k] = v
			}
			cleaned["content"] = content
			out = append(out, cleaned)
		default:
			out = append(out, m)
		}
	}
	return out
}

// summarizeToolCalls converts a tool_calls array into a human-readable text
// summary for providers that don't support tool calling.
func summarizeToolCalls(raw interface{}) string {
	calls := openAICompatForwardSlice(raw)
	if len(calls) == 0 {
		return ""
	}
	var b strings.Builder
	for i, c := range calls {
		call := mapFromAny(c)
		if call == nil {
			continue
		}
		fn := mapFromAny(call["function"])
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		args := stringifyOpenAICompatForwardSummaryArguments(fn["arguments"])
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[Tool Call: ")
		b.WriteString(name)
		b.WriteString("]")
		if args != "" && args != "{}" {
			// Truncate very long arguments to avoid bloating context
			if len(args) > 200 {
				args = args[:200] + "..."
			}
			b.WriteString(" ")
			b.WriteString(args)
		}
	}
	return b.String()
}

func stringifyOpenAICompatForwardSummaryArguments(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		data, err := json.Marshal(v)
		if err == nil && len(data) > 0 && string(data) != "null" {
			return string(data)
		}
		return fmt.Sprint(v)
	}
}

// OverrideOpenAIResponseModel rewrites the top-level model field in an
// OpenAI-compatible JSON response when present.
func OverrideOpenAIResponseModel(body []byte, model string) []byte {
	if strings.TrimSpace(model) == "" {
		return body
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	payload["model"] = model
	data, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return data
}
