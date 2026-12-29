package llm

// Google Interactions API (v1beta/interactions:createPerUserQuota) client
// adapter used by Gemini Ultra OAuth logins.
//
// Mirrors pi's google-interactions provider (earendil-works/pi v1.11.0):
//   - Bearer-only inference (DPoP is used only at the OAuth token endpoint)
//   - Stateless steps: every request sends store:false and the full typed
//     transcript (user_input / thought / function_call / function_result /
//     model_output)
//   - Always streaming on the wire; the response is SSE closed by
//     interaction.completed. The non-streaming helper aggregates the same SSE.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
)

const (
	googleInteractionsErrorLimit   = 1 << 20
	googleInteractionsSuccessLimit = 8 << 20
	googleInteractionsScanBytes    = 4 << 20

	// googleInteractionsSkipThoughtSignature is the sentinel Google documents
	// for replaying function calls the model did not sign.
	googleInteractionsSkipThoughtSignature = "skip_thought_signature_validator"
)

// BuildGoogleInteractionsEndpoint returns the :createPerUserQuota URL for rawURL.
func BuildGoogleInteractionsEndpoint(rawURL string) string {
	return googleaiultra.InteractionsEndpoint(rawURL)
}

// BuildGoogleInteractionsRequestData returns the endpoint and JSON body for
// one :createPerUserQuota request. The wire request always streams; callers use
// this for request logging and error context before entering the streaming
// helper.
func BuildGoogleInteractionsRequestData(cfg corelib.MaclawLLMConfig, messages []interface{}, opts OpenAIChatRequestOptions) (string, []byte, error) {
	if err := refuseCursorChat(cfg); err != nil {
		return "", nil, err
	}
	payload, err := BuildGoogleInteractionsRequestBody(cfg, messages, opts)
	if err != nil {
		return "", nil, err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", nil, err
	}
	return googleaiultra.InteractionsEndpoint(cfg.URL), data, nil
}

// BuildGoogleInteractionsRequestBody converts OpenAI-style messages and tools
// into a Google Interactions request payload for :createPerUserQuota.
func BuildGoogleInteractionsRequestBody(cfg corelib.MaclawLLMConfig, messages []interface{}, opts OpenAIChatRequestOptions) (map[string]interface{}, error) {
	model := strings.TrimSpace(cfg.UpstreamModel())
	if model == "" {
		model = googleaiultra.DefaultModel
	}
	// Strip orphaned tool_calls / tool messages before converting to
	// Interactions steps; the API rejects unpaired function_result entries
	// with HTTP 400 "Invalid input received." Preserve positional ID-less
	// tool pairs used by synthetic callers/tests.
	if hasToolCallOrResultIDs(messages) {
		messages = sanitizeOrphanedToolCalls(messages, false)
	}

	var systemParts []string
	steps := make([]interface{}, 0, len(messages))
	callNames := map[string]string{}

	for _, raw := range messages {
		m := toStringInterfaceMap(raw)
		if m == nil {
			continue
		}
		switch strings.ToLower(stringField(m, "role")) {
		case "system", "developer":
			if text := strings.TrimSpace(extractInteractionText(m["content"])); text != "" {
				systemParts = append(systemParts, text)
			}
		case "user":
			content := buildInteractionContentParts(m["content"])
			if len(content) == 0 {
				continue
			}
			steps = append(steps, map[string]interface{}{
				"type":    "user_input",
				"content": content,
			})
		case "assistant", "model":
			steps = appendInteractionAssistantSteps(steps, m, callNames)
		case "tool", "function":
			if step := interactionToolResultStep(m, callNames); step != nil {
				steps = append(steps, step)
			}
		default:
			if content := buildInteractionContentParts(m["content"]); len(content) > 0 {
				steps = append(steps, map[string]interface{}{
					"type":    "user_input",
					"content": content,
				})
			}
		}
	}

	if len(steps) == 0 {
		return nil, fmt.Errorf("google interactions request has no input messages")
	}

	body := map[string]interface{}{
		"model":  model,
		"store":  false,
		"stream": true,
		"input":  steps,
	}
	if len(systemParts) > 0 {
		body["system_instruction"] = strings.Join(systemParts, "\n\n")
	}
	tools := buildInteractionTools(opts.Tools)
	if len(tools) > 0 {
		body["tools"] = tools
	}

	genCfg := map[string]interface{}{}
	// Gemini 4 Ultra models cannot turn thinking off; the helper clamps the
	// requested effort to a level the selected model supports.
	if level := strings.TrimSpace(corelib.GoogleInteractionsThinkingLevel(cfg)); level != "" {
		genCfg["thinking_level"] = level
		genCfg["thinking_summaries"] = "auto"
	}
	maxOutput := cfg.MaxOutputTokens
	if maxOutput <= 0 {
		maxOutput = googleaiultra.MaxOutputTokens
	}
	if maxOutput > 0 {
		genCfg["max_output_tokens"] = maxOutput
	}
	if len(tools) > 0 {
		if choice := normalizeInteractionToolChoice(opts.ToolChoice); choice != "" {
			genCfg["tool_choice"] = choice
		}
	}
	if len(genCfg) > 0 {
		body["generation_config"] = genCfg
	}
	// Member extra_body / drop_fields apply to every protocol body builder.
	// The member output ceiling is a property of the bytes we send, so it is
	// applied again after the merge (extra_body can replace generation_config).
	corelib.FinishMemberUpstreamBody(cfg, body)
	clampGoogleInteractionsMaxOutputTokens(body, cfg.MemberOutputTokenCap)
	return body, nil
}

// hasToolCallOrResultIDs reports whether any message carries an OpenAI-style
// tool call ID or tool_call_id. sanitizeOrphanedToolCalls only pairs on
// tool_call_id, so checking call_id here would falsely drop legacy/synthetic
// tool results that only set call_id.
func hasToolCallOrResultIDs(messages []interface{}) bool {
	for _, raw := range messages {
		m := toStringInterfaceMap(raw)
		if m == nil {
			continue
		}
		if len(extractToolCallIDs(m)) > 0 {
			return true
		}
		if strings.TrimSpace(stringField(m, "tool_call_id")) != "" {
			return true
		}
	}
	return false
}

// clampGoogleInteractionsMaxOutputTokens keeps generation_config.max_output_tokens
// inside the member output ceiling after extra_body has been merged. Absent
// fields stay absent and the cap does not raise a smaller budget.
func clampGoogleInteractionsMaxOutputTokens(body map[string]interface{}, memberCap int64) {
	if body == nil || memberCap <= 0 {
		return
	}
	genCfg := toStringInterfaceMap(body["generation_config"])
	if genCfg == nil {
		return
	}
	raw, ok := genCfg["max_output_tokens"]
	if !ok {
		return
	}
	number, ok := googleNumber(raw)
	if !ok || number <= float64(memberCap) {
		return
	}
	genCfg["max_output_tokens"] = memberCap
}

func appendInteractionAssistantSteps(steps []interface{}, m map[string]interface{}, callNames map[string]string) []interface{} {
	signed := false
	reasoning := stringField(m, "reasoning_content")
	signature := strings.TrimSpace(stringField(m, "thought_signature"))
	// A signed thought can exist without a visible summary (Gemini signs
	// thought steps even when summaries are empty). It still has to be
	// replayed so the following function calls stay signed.
	if signature != "" || strings.TrimSpace(reasoning) != "" {
		thought := map[string]interface{}{"type": "thought"}
		if signature != "" {
			thought["signature"] = signature
			signed = true
		}
		if strings.TrimSpace(reasoning) != "" {
			thought["summary"] = []interface{}{
				map[string]interface{}{"type": "text", "text": reasoning},
			}
		}
		steps = append(steps, thought)
	}

	if text := extractInteractionText(m["content"]); strings.TrimSpace(text) != "" {
		steps = append(steps, map[string]interface{}{
			"type": "model_output",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": text},
			},
		})
	}

	for _, tc := range interactionToolCallMaps(m["tool_calls"]) {
		fn := toStringInterfaceMap(tc["function"])
		name := strings.TrimSpace(stringField(fn, "name"))
		if name == "" {
			continue
		}
		// Gemini rejects function calls of the current turn without a signed
		// thought step before them. Google's sentinel skips that check.
		if !signed {
			steps = append(steps, map[string]interface{}{
				"type":      "thought",
				"signature": googleInteractionsSkipThoughtSignature,
			})
			signed = true
		}
		call := map[string]interface{}{
			"type":      "function_call",
			"name":      name,
			"arguments": parseInteractionArgs(fn["arguments"]),
		}
		if callID := strings.TrimSpace(stringField(tc, "id")); callID != "" {
			call["id"] = callID
			callNames[callID] = name
		}
		steps = append(steps, call)
	}
	return steps
}

func interactionToolResultStep(m map[string]interface{}, callNames map[string]string) map[string]interface{} {
	callID := strings.TrimSpace(stringField(m, "tool_call_id"))
	if callID == "" {
		callID = strings.TrimSpace(stringField(m, "call_id"))
	}
	name := strings.TrimSpace(stringField(m, "name"))
	if callID != "" {
		declaredName, declared := callNames[callID]
		if !declared {
			// A function_result whose call_id was never emitted (e.g., because
			// the preceding function_call was skipped for an empty name) is
			// rejected by the API with HTTP 400 "Invalid input received."
			return nil
		}
		if name == "" {
			name = declaredName
		}
	}
	step := map[string]interface{}{
		"type":   "function_result",
		"result": interactionToolResultValue(m["content"]),
	}
	if callID != "" {
		step["call_id"] = callID
	}
	if name != "" {
		step["name"] = name
	}
	if isErr, ok := m["is_error"].(bool); ok && isErr {
		step["is_error"] = true
	}
	return step
}

// interactionToolResultValue keeps plain text tool results as one string and
// only uses the content-part array form when the result carries images, the
// same shape pi sends for function_result.
func interactionToolResultValue(raw interface{}) interface{} {
	if raw == nil {
		return ""
	}
	if text, ok := raw.(string); ok {
		return text
	}
	if block, ok := raw.(map[string]interface{}); ok {
		raw = []interface{}{block}
	}
	items := toInterfaceSlice(raw)
	if len(items) == 0 {
		return extractInteractionText(raw)
	}
	var textParts []string
	var images []interface{}
	for _, item := range items {
		if text, ok := item.(string); ok {
			if text != "" {
				textParts = append(textParts, text)
			}
			continue
		}
		block := toStringInterfaceMap(item)
		if block == nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(stringField(block, "type"))) {
		case "image", "image_url", "input_image":
			if part := interactionImagePart(block); part != nil {
				images = append(images, part)
			}
		default:
			if text, ok := block["text"].(string); ok && text != "" {
				textParts = append(textParts, text)
			}
		}
	}
	text := strings.Join(textParts, "\n")
	if len(images) == 0 {
		return text
	}
	parts := make([]interface{}, 0, len(images)+1)
	if text != "" {
		parts = append(parts, map[string]interface{}{"type": "text", "text": text})
	}
	parts = append(parts, images...)
	return parts
}

func interactionToolCallMaps(raw interface{}) []map[string]interface{} {
	switch calls := raw.(type) {
	case []map[string]interface{}:
		return calls
	default:
		items := toInterfaceSlice(raw)
		if len(items) == 0 {
			return nil
		}
		out := make([]map[string]interface{}, 0, len(items))
		for _, item := range items {
			if tc := toStringInterfaceMap(item); tc != nil {
				out = append(out, tc)
			}
		}
		return out
	}
}

func extractInteractionText(raw interface{}) string {
	switch v := raw.(type) {
	case string:
		return v
	case map[string]interface{}:
		if text, ok := v["text"].(string); ok {
			return text
		}
		return ""
	default:
		items := toInterfaceSlice(raw)
		if len(items) == 0 {
			return ""
		}
		var parts []string
		for _, item := range items {
			if text, ok := item.(string); ok {
				if text != "" {
					parts = append(parts, text)
				}
				continue
			}
			m := toStringInterfaceMap(item)
			if m == nil {
				continue
			}
			if text, ok := m["text"].(string); ok && text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	}
}

func buildInteractionContentParts(raw interface{}) []interface{} {
	if raw == nil {
		return nil
	}
	if text, ok := raw.(string); ok {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []interface{}{map[string]interface{}{"type": "text", "text": text}}
	}
	if block, ok := raw.(map[string]interface{}); ok {
		raw = []interface{}{block}
	}
	items := toInterfaceSlice(raw)
	if len(items) == 0 {
		if text := extractInteractionText(raw); strings.TrimSpace(text) != "" {
			return []interface{}{map[string]interface{}{"type": "text", "text": text}}
		}
		return nil
	}
	var out []interface{}
	for _, item := range items {
		if text, ok := item.(string); ok {
			if strings.TrimSpace(text) != "" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			}
			continue
		}
		block := toStringInterfaceMap(item)
		if block == nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(stringField(block, "type"))) {
		case "image", "image_url", "input_image":
			if part := interactionImagePart(block); part != nil {
				out = append(out, part)
			}
		case "", "text", "input_text", "output_text":
			if text, ok := block["text"].(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			}
		default:
			if text, ok := block["text"].(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, map[string]interface{}{"type": "text", "text": text})
			} else if part := interactionImagePart(block); part != nil {
				out = append(out, part)
			}
		}
	}
	return out
}

// interactionImagePart converts an OpenAI/Anthropic image block into an
// Interactions image content part. Google accepts inline base64 data; other
// URL forms are dropped rather than sending a shape the API rejects.
func interactionImagePart(block map[string]interface{}) map[string]interface{} {
	if block == nil {
		return nil
	}
	if blockType := strings.ToLower(strings.TrimSpace(stringField(block, "type"))); blockType == "image_url" || blockType == "input_image" {
		url := ""
		switch raw := block["image_url"].(type) {
		case string:
			url = raw
		case map[string]interface{}:
			url = stringField(raw, "url")
		}
		return interactionImageFromURL(url)
	}
	if strings.EqualFold(stringField(block, "type"), "image") {
		if source := toStringInterfaceMap(block["source"]); source != nil {
			if strings.EqualFold(stringField(source, "type"), "base64") {
				data := strings.TrimSpace(stringField(source, "data"))
				if data == "" {
					return nil
				}
				mime := strings.TrimSpace(stringField(source, "media_type"))
				if mime == "" {
					mime = "image/png"
				}
				return map[string]interface{}{"type": "image", "mime_type": mime, "data": data}
			}
			if rawURL := strings.TrimSpace(stringField(source, "url")); rawURL != "" {
				return interactionImageFromURL(rawURL)
			}
		}
		data := strings.TrimSpace(stringField(block, "data"))
		if data == "" {
			return nil
		}
		mime := strings.TrimSpace(stringField(block, "mime_type"))
		if mime == "" {
			mime = "image/png"
		}
		return map[string]interface{}{"type": "image", "mime_type": mime, "data": data}
	}
	return nil
}

func interactionImageFromURL(rawURL string) map[string]interface{} {
	trimmed := strings.TrimSpace(rawURL)
	if len(trimmed) < 5 || !strings.EqualFold(trimmed[:5], "data:") {
		return nil
	}
	meta, data, ok := strings.Cut(trimmed[5:], ",")
	if !ok {
		return nil
	}
	data = strings.TrimSpace(data)
	if data == "" {
		return nil
	}
	mime := meta
	if idx := strings.Index(mime, ";"); idx >= 0 {
		mime = mime[:idx]
	}
	mime = strings.ToLower(strings.TrimSpace(mime))
	if mime == "" || !strings.Contains(mime, "/") {
		mime = "image/png"
	}
	return map[string]interface{}{"type": "image", "mime_type": mime, "data": data}
}

func buildInteractionTools(tools []map[string]interface{}) []interface{} {
	var out []interface{}
	for _, tool := range tools {
		fn := toStringInterfaceMap(tool["function"])
		if fn == nil {
			fn = tool
		}
		name := strings.TrimSpace(stringField(fn, "name"))
		if name == "" {
			continue
		}
		decl := map[string]interface{}{"type": "function", "name": name}
		if desc := stringField(fn, "description"); strings.TrimSpace(desc) != "" {
			decl["description"] = desc
		}
		params := fn["parameters"]
		if params == nil {
			params = fn["input_schema"]
		}
		if params == nil {
			params = tool["input_schema"]
		}
		if params != nil {
			decl["parameters"] = cloneToolDefinitionValue(corelib.SanitizeCodeGenOpenAIToolSchemaValue(params))
		}
		out = append(out, decl)
	}
	return out
}

func normalizeInteractionToolChoice(choice interface{}) string {
	switch v := choice.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "auto":
			return "auto"
		case "none":
			return "none"
		case "any", "required":
			return "any"
		}
	case map[string]interface{}:
		switch strings.ToLower(strings.TrimSpace(stringField(v, "type"))) {
		case "function", "any":
			return "any"
		case "auto":
			return "auto"
		case "none":
			return "none"
		}
	}
	return ""
}

func parseInteractionArgs(raw interface{}) map[string]interface{} {
	if m, ok := raw.(map[string]interface{}); ok && m != nil {
		return m
	}
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return map[string]interface{}{}
	}
	var out map[string]interface{}
	if err := json.Unmarshal([]byte(s), &out); err != nil || out == nil {
		return map[string]interface{}{}
	}
	return out
}

// setGoogleInteractionsAuthHeaders sends the OAuth access token as a plain
// Bearer token. The DPoP proof is only for the token endpoint.
func setGoogleInteractionsAuthHeaders(req *http.Request, cfg corelib.MaclawLLMConfig) error {
	token := strings.TrimSpace(cfg.Key)
	if token == "" {
		return fmt.Errorf("gemini ultra oauth access token is empty")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// newGoogleInteractionsRequest builds one :createPerUserQuota POST. Inference
// carries only the OAuth Bearer token; the DPoP proof is for the token endpoint.
func newGoogleInteractionsRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, endpoint string, payload []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if ua := strings.TrimSpace(cfg.UserAgent()); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if err := setGoogleInteractionsAuthHeaders(req, cfg); err != nil {
		return nil, err
	}
	return req, nil
}

func googleInteractionsHTTPStatusError(resp *http.Response, modelID string) error {
	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, googleInteractionsErrorLimit))
	_ = resp.Body.Close()
	if err := googleInteractionsHTTPErrorFor(resp.StatusCode, resp.Header.Get("Retry-After"), errBody, modelID); err != nil {
		return err
	}
	return fmt.Errorf("gemini ultra HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
}

func doGoogleInteractionsHTTP(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client, endpoint string, payload []byte) (*http.Response, error) {
	// HTTPClientForRequestContext keeps the owner-scoped redirect guard: a
	// context with transparent retries disabled must not let a 307 replay the
	// POST body to another URL.
	client = HTTPClientForRequestContext(ctx, client)
	req, err := newGoogleInteractionsRequest(ctx, cfg, endpoint, payload)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, googleInteractionsHTTPStatusError(resp, cfg.UpstreamModel())
	}
	return resp, nil
}

// DoGoogleInteractionsRequest executes a :createPerUserQuota call and returns
// the aggregated response. The wire request is still streaming; SSE events are
// collected into one Response, with a JSON-body fallback for proxies/tests.
func DoGoogleInteractionsRequest(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	client *http.Client,
	opts OpenAIChatRequestOptions,
) (*Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts.Stream = false
	endpoint, payload, err := BuildGoogleInteractionsRequestData(cfg, messages, opts)
	if err != nil {
		return nil, err
	}
	resp, err := doGoogleInteractionsHTTP(ctx, cfg, client, endpoint, payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseGoogleInteractionsResponseBody(resp, nil, nil)
}

// DoGoogleInteractionsRequestStream executes a streaming SSE
// :createPerUserQuota call and forwards text/reasoning deltas as they arrive.
func DoGoogleInteractionsRequestStream(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	client *http.Client,
	onToken TokenCallback,
	onReasoning TokenCallback,
	opts OpenAIChatRequestOptions,
) (*Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts.Stream = true
	endpoint, payload, err := BuildGoogleInteractionsRequestData(cfg, messages, opts)
	if err != nil {
		return nil, err
	}
	traceFields := RequestTraceLogFields(ctx)
	log.Printf("[LLM-stream] POST %s model=%s configured_model=%s protocol=google_interactions %s", endpoint, cfg.UpstreamModel(), cfg.Model, traceFields)
	startedAt := time.Now()
	// Bound only the wait for response headers when the caller has no deadline
	// of its own; the owned route deadline is dropped once headers arrive so a
	// live stream has no wall-clock cap.
	routeCtx, cancelRoute := StreamRouteContext(ctx, time.Duration(cfg.EffectiveTimeoutSec())*time.Second)
	defer cancelRoute()
	reqCtx, cancelReq, markHeaders, headerDeadline := streamingRequestContext(routeCtx)
	defer cancelReq()
	req, err := newGoogleInteractionsRequest(reqCtx, cfg, endpoint, payload)
	if err != nil {
		return nil, err
	}
	streamClient := httpClientWithStreamBodyDeadline(HTTPClientForRequestContext(ctx, client), markHeaders, DefaultTieredStreamTimeouts())
	resp, err := streamClient.Do(req)
	if err != nil {
		err = normalizeStreamSetupError(headerDeadline, err)
		log.Printf("[LLM-stream] done %s model=%s protocol=google_interactions status=error elapsed=%s err=%v %s", endpoint, cfg.UpstreamModel(), time.Since(startedAt).Round(time.Millisecond), err, traceFields)
		return nil, fmt.Errorf("[%s] %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readAllWithStreamLiveness(resp.Body, googleInteractionsErrorLimit)
		log.Printf("[LLM-stream] done %s model=%s protocol=google_interactions status=%d elapsed=%s body_len=%d %s", endpoint, cfg.UpstreamModel(), resp.StatusCode, time.Since(startedAt).Round(time.Millisecond), len(errBody), traceFields)
		if err := googleInteractionsHTTPErrorFor(resp.StatusCode, resp.Header.Get("Retry-After"), errBody, cfg.UpstreamModel()); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("[%s] HTTP %d", endpoint, resp.StatusCode)
	}
	parsed, idSource, err := parseGoogleInteractionsResponseBodyWithSource(resp, onToken, onReasoning)
	hasResponseID := parsed != nil && strings.TrimSpace(parsed.ResponseID) != ""
	log.Printf("[LLM-stream] done %s model=%s protocol=google_interactions status=%d elapsed=%s has_response_id=%t response_id_source=%s err=%v %s", endpoint, cfg.UpstreamModel(), resp.StatusCode, time.Since(startedAt).Round(time.Millisecond), hasResponseID, idSource, err, traceFields)
	if err != nil {
		return parsed, fmt.Errorf("[%s] %w", endpoint, err)
	}
	return parsed, nil
}

func googleInteractionsHeaderResponseID(h http.Header) string {
	if h == nil {
		return ""
	}
	for _, key := range []string{
		"X-Goog-Request-Id",
		"X-Request-Id",
		"Request-Id",
	} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			return v
		}
	}
	return ""
}

// resolveGoogleInteractionsResponseID picks the strongest provider-issued
// correlation identifier available for a concrete response and reports its
// source ("interaction", "event", "header", "call", or "none") for diagnostics.
func resolveGoogleInteractionsResponseID(interactionID, fallbackEventID string, headers http.Header, firstWireCallID string) (string, string) {
	if id := strings.TrimSpace(interactionID); id != "" {
		return id, "interaction"
	}
	if id := strings.TrimSpace(fallbackEventID); id != "" {
		return id, "event"
	}
	if id := googleInteractionsHeaderResponseID(headers); id != "" {
		return id, "header"
	}
	if id := strings.TrimSpace(firstWireCallID); id != "" {
		return "interactions-call:" + id, "call"
	}
	return "", "none"
}

func parseGoogleInteractionsResponseBody(resp *http.Response, onToken, onReasoning TokenCallback) (*Response, error) {
	parsed, _, err := parseGoogleInteractionsResponseBodyWithSource(resp, onToken, onReasoning)
	return parsed, err
}

func parseGoogleInteractionsResponseBodyWithSource(resp *http.Response, onToken, onReasoning TokenCallback) (*Response, string, error) {
	contentType := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.Contains(contentType, "application/json") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, googleInteractionsSuccessLimit))
		if err != nil {
			return nil, "none", err
		}
		parsed, idSource, err := parseGoogleInteractionsJSON(raw, resp.Header)
		if err != nil {
			return nil, idSource, err
		}
		deliverInteractionMessageCallbacks(parsed, onToken, onReasoning)
		return parsed, idSource, nil
	}
	if strings.Contains(contentType, "text/event-stream") {
		return parseGoogleInteractionsSSE(resp.Body, resp.Header, onToken, onReasoning)
	}
	reader := bufio.NewReader(resp.Body)
	for {
		b, err := reader.Peek(1)
		if err != nil {
			if err == io.EOF {
				return nil, "none", fmt.Errorf("gemini ultra response is empty")
			}
			return nil, "none", err
		}
		ch := b[0]
		if ch == ' ' || ch == '\n' || ch == '\r' || ch == '\t' {
			_, _ = reader.ReadByte()
			continue
		}
		if ch == '{' {
			raw, readErr := io.ReadAll(io.LimitReader(reader, googleInteractionsSuccessLimit))
			if readErr != nil {
				return nil, "none", readErr
			}
			parsed, idSource, parseErr := parseGoogleInteractionsJSON(raw, resp.Header)
			if parseErr != nil {
				return nil, idSource, parseErr
			}
			deliverInteractionMessageCallbacks(parsed, onToken, onReasoning)
			return parsed, idSource, nil
		}
		break
	}
	return parseGoogleInteractionsSSE(reader, resp.Header, onToken, onReasoning)
}

// deliverInteractionMessageCallbacks emits an aggregated JSON fallback through
// the same token callbacks a live SSE stream uses, so a caller that only
// renders streamed deltas does not lose the answer.
func deliverInteractionMessageCallbacks(resp *Response, onToken, onReasoning TokenCallback) {
	if resp == nil || len(resp.Choices) == 0 {
		return
	}
	msg := resp.Choices[0].Message
	if onReasoning != nil && msg.ReasoningContent != "" {
		onReasoning(msg.ReasoningContent)
	}
	if onToken != nil && msg.Content != "" {
		onToken(msg.Content)
	}
}

type interactionStreamBlock struct {
	kind      string // thought, model_output, function_call
	text      strings.Builder
	signature string
	callID    string
	name      string
	args      strings.Builder // arguments_delta fragments
	// initialArgs is step.start.arguments. Google sends an empty object there
	// even when the real arguments follow as arguments_delta, so it is only a
	// fallback for a call that streams no deltas at all.
	initialArgs string
}

func parseGoogleInteractionsSSE(body io.Reader, headers http.Header, onToken, onReasoning TokenCallback) (*Response, string, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), googleInteractionsScanBytes)

	var (
		blocks          []*interactionStreamBlock
		open            = map[int]*interactionStreamBlock{}
		responseID      string
		fallbackEventID string
		status          string
		completed       bool
		usage           *Usage
		eventName       string
		sseFrameID      string
		dataLines       []string
	)

	recordInteractionID := func(candidate string) error {
		id := strings.TrimSpace(candidate)
		if id == "" {
			return nil
		}
		if responseID == "" {
			responseID = id
			return nil
		}
		if responseID != id {
			return fmt.Errorf("Google Interactions stream response ID changed: %q -> %q", responseID, id)
		}
		return nil
	}

	handleEvent := func(evt map[string]interface{}, sseEvent, frameID string) error {
		eventType := strings.ToLower(strings.TrimSpace(stringField(evt, "event_type")))
		if eventType == "" {
			eventType = strings.ToLower(strings.TrimSpace(stringField(evt, "type")))
		}
		if eventType == "" {
			eventType = strings.ToLower(strings.TrimSpace(sseEvent))
		}
		if interaction := toStringInterfaceMap(evt["interaction"]); interaction != nil {
			if err := recordInteractionID(stringField(interaction, "id")); err != nil {
				return err
			}
		}
		if err := recordInteractionID(stringField(evt, "interaction_id")); err != nil {
			return err
		}
		if err := recordInteractionID(stringField(evt, "response_id")); err != nil {
			return err
		}
		if strings.HasPrefix(eventType, "interaction.") {
			if err := recordInteractionID(stringField(evt, "id")); err != nil {
				return err
			}
		}
		if eventID := strings.TrimSpace(stringField(evt, "event_id")); eventID != "" {
			fallbackEventID = eventID
		} else if trimmedFrameID := strings.TrimSpace(frameID); trimmedFrameID != "" {
			fallbackEventID = trimmedFrameID
		}
		switch eventType {
		case "step.start":
			index := intFromAny(evt["index"])
			step := toStringInterfaceMap(evt["step"])
			if step == nil {
				return nil
			}
			switch strings.ToLower(strings.TrimSpace(stringField(step, "type"))) {
			case "thought":
				b := &interactionStreamBlock{kind: "thought", signature: stringField(step, "signature")}
				blocks = append(blocks, b)
				open[index] = b
			case "model_output":
				b := &interactionStreamBlock{kind: "model_output"}
				blocks = append(blocks, b)
				open[index] = b
			case "function_call":
				b := &interactionStreamBlock{
					kind:   "function_call",
					callID: strings.TrimSpace(stringField(step, "id")),
					name:   stringField(step, "name"),
				}
				if args, ok := step["arguments"]; ok && args != nil {
					switch v := args.(type) {
					case string:
						b.initialArgs = strings.TrimSpace(v)
					default:
						if encoded, err := json.Marshal(v); err == nil {
							b.initialArgs = string(encoded)
						}
					}
				}
				blocks = append(blocks, b)
				open[index] = b
			}
		case "step.delta":
			index := intFromAny(evt["index"])
			block := open[index]
			if block == nil {
				return nil
			}
			delta := toStringInterfaceMap(evt["delta"])
			if delta == nil {
				return nil
			}
			switch strings.ToLower(strings.TrimSpace(stringField(delta, "type"))) {
			case "text":
				if block.kind != "model_output" {
					return nil
				}
				if text := stringField(delta, "text"); text != "" {
					block.text.WriteString(text)
					if onToken != nil {
						onToken(text)
					}
				}
			case "thought_summary":
				if block.kind != "thought" {
					return nil
				}
				content := toStringInterfaceMap(delta["content"])
				if content == nil || !strings.EqualFold(stringField(content, "type"), "text") {
					return nil
				}
				if text := stringField(content, "text"); text != "" {
					block.text.WriteString(text)
					if onReasoning != nil {
						onReasoning(text)
					}
				}
			case "thought_signature":
				if block.kind == "thought" {
					block.signature += stringField(delta, "signature")
				}
			case "arguments_delta":
				if block.kind != "function_call" {
					return nil
				}
				if raw, ok := delta["arguments"]; ok && raw != nil {
					switch v := raw.(type) {
					case string:
						block.args.WriteString(v)
					default:
						if encoded, err := json.Marshal(v); err == nil {
							block.args.Write(encoded)
						}
					}
				}
			}
		case "step.stop":
			delete(open, intFromAny(evt["index"]))
		case "interaction.completed":
			interaction := toStringInterfaceMap(evt["interaction"])
			if interaction != nil {
				status = strings.ToLower(strings.TrimSpace(stringField(interaction, "status")))
				usage = interactionUsageFromMap(toStringInterfaceMap(interaction["usage"]))
			}
			completed = true
		case "error":
			msg := "Google stream error"
			if errObj := toStringInterfaceMap(evt["error"]); errObj != nil {
				if m := strings.TrimSpace(stringField(errObj, "message")); m != "" {
					msg = m
				}
			}
			return fmt.Errorf("gemini ultra stream error: %s", msg)
		}
		return nil
	}

	// Standard SSE framing: an event ends at a blank line, data fields may
	// span several lines (joined with a newline), and a frame without data only
	// resets the event name. Matching the SSE spec matters because Google
	// can split one JSON event across multiple data: lines.
	flushFrame := func() error {
		sseEvent := eventName
		frameID := sseFrameID
		eventName = ""
		sseFrameID = ""
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		// Google sends `event: done` / `data: [DONE]` after
		// interaction.completed; keepalive/comment frames are not JSON.
		if payload == "" || payload == "[DONE]" {
			return nil
		}
		var evt map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &evt); err != nil {
			return nil
		}
		return handleEvent(evt, sseEvent, frameID)
	}

scanLoop:
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flushFrame(); err != nil {
				return nil, "none", err
			}
			if completed {
				break scanLoop
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			eventName = strings.TrimSpace(value)
		case "id":
			sseFrameID = strings.TrimSpace(value)
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, "none", err
	}
	if !completed && len(dataLines) > 0 {
		// A final frame that closes without a trailing blank line still counts.
		if err := flushFrame(); err != nil {
			return nil, "none", err
		}
	}
	if !completed {
		return nil, "none", fmt.Errorf("Google stream ended before interaction.completed")
	}
	finishReason, err := mapGoogleInteractionStatus(status)
	if err != nil {
		return nil, "none", err
	}

	var textBuf, reasonBuf strings.Builder
	var thoughtSignature string
	var firstWireCallID string
	toolCalls := make([]ToolCall, 0)
	for _, block := range blocks {
		switch block.kind {
		case "thought":
			reasonBuf.WriteString(block.text.String())
			if sig := strings.TrimSpace(block.signature); sig != "" {
				// Message holds one reasoning lane, so keep the latest signed
				// thought: it is the one Google binds to following calls.
				thoughtSignature = sig
			}
		case "model_output":
			textBuf.WriteString(block.text.String())
		case "function_call":
			name := strings.TrimSpace(block.name)
			if name == "" {
				continue
			}
			id := strings.TrimSpace(block.callID)
			if id != "" && firstWireCallID == "" {
				firstWireCallID = id
			}
			if id == "" {
				id = fmt.Sprintf("call_%d", len(toolCalls)+1)
			}
			args := strings.TrimSpace(block.args.String())
			if args == "" {
				// No deltas arrived: the complete arguments were in step.start.
				args = strings.TrimSpace(block.initialArgs)
			}
			if args == "" || !json.Valid([]byte(args)) {
				args = "{}"
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:   id,
				Type: "function",
				Function: ToolCallFunction{
					Name:      name,
					Arguments: args,
				},
			})
		}
	}
	if len(toolCalls) > 0 && finishReason == "stop" {
		finishReason = "tool_calls"
	}
	// Stateless Interactions requests (store:false) may omit interaction.id.
	// Fall back only to other provider-issued wire correlation values for this
	// concrete response: SSE event_id/id, HTTP correlation headers, or a
	// provider-issued function_call step.id (never synthetic call_%d IDs or
	// local loop state).
	resolvedResponseID, idSource := resolveGoogleInteractionsResponseID(responseID, fallbackEventID, headers, firstWireCallID)
	return &Response{
		ResponseID: resolvedResponseID,
		Choices: []Choice{{
			Message: Message{
				Role:             "assistant",
				Content:          textBuf.String(),
				ReasoningContent: reasonBuf.String(),
				ThoughtSignature: thoughtSignature,
				ToolCalls:        toolCalls,
			},
			FinishReason: finishReason,
		}},
		Usage: usage,
	}, idSource, nil
}

func mapGoogleInteractionStatus(status string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return "stop", nil
	case "requires_action":
		return "tool_calls", nil
	case "incomplete":
		return "length", nil
	default:
		return "", fmt.Errorf("Interaction ended with status %s", strings.TrimSpace(status))
	}
}

// parseGoogleInteractionsJSON handles a buffered JSON interaction response
// (the non-SSE fallback for proxies/tests): {id,status,outputs|steps,usage}.
func parseGoogleInteractionsJSON(raw []byte, headers http.Header) (*Response, string, error) {
	var obj map[string]interface{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, "none", fmt.Errorf("gemini ultra decode response: %w", err)
	}
	var responseID, fallbackEventID string
	recordInteractionID := func(candidate string) error {
		id := strings.TrimSpace(candidate)
		if id == "" {
			return nil
		}
		if responseID == "" {
			responseID = id
			return nil
		}
		if responseID != id {
			return fmt.Errorf("Google Interactions response ID changed: %q -> %q", responseID, id)
		}
		return nil
	}
	// Capture outer envelope correlation IDs before unwrapping `interaction`.
	for _, key := range []string{"id", "interaction_id", "response_id"} {
		if err := recordInteractionID(stringField(obj, key)); err != nil {
			return nil, "none", err
		}
	}
	if eventID := strings.TrimSpace(stringField(obj, "event_id")); eventID != "" {
		fallbackEventID = eventID
	}
	if inner := toStringInterfaceMap(obj["interaction"]); inner != nil {
		obj = inner
		for _, key := range []string{"id", "interaction_id", "response_id"} {
			if err := recordInteractionID(stringField(obj, key)); err != nil {
				return nil, "none", err
			}
		}
		if eventID := strings.TrimSpace(stringField(obj, "event_id")); eventID != "" && fallbackEventID == "" {
			fallbackEventID = eventID
		}
	}
	status := strings.ToLower(strings.TrimSpace(stringField(obj, "status")))
	usage := interactionUsageFromMap(toStringInterfaceMap(obj["usage"]))

	var (
		textBuf          strings.Builder
		reasonBuf        strings.Builder
		thoughtSignature string
		firstWireCallID  string
		toolCalls        []ToolCall
	)
	steps := toInterfaceSlice(obj["steps"])
	if len(steps) == 0 {
		steps = toInterfaceSlice(obj["outputs"])
	}
	for _, rawStep := range steps {
		step := toStringInterfaceMap(rawStep)
		if step == nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(stringField(step, "type"))) {
		case "thought":
			if text := extractInteractionStepText(step["summary"]); text != "" {
				reasonBuf.WriteString(text)
			} else {
				reasonBuf.WriteString(stringField(step, "thought"))
			}
			if sig := strings.TrimSpace(stringField(step, "signature")); sig != "" {
				thoughtSignature = sig
			}
		case "model_output", "text":
			if text := extractInteractionStepText(step["content"]); text != "" {
				textBuf.WriteString(text)
			} else if text, ok := step["text"].(string); ok {
				textBuf.WriteString(text)
			}
		case "function_call":
			name := strings.TrimSpace(stringField(step, "name"))
			if name == "" {
				continue
			}
			wireCallID := strings.TrimSpace(stringField(step, "id"))
			if wireCallID != "" && firstWireCallID == "" {
				firstWireCallID = wireCallID
			}
			id := wireCallID
			if id == "" {
				id = fmt.Sprintf("call_%d", len(toolCalls)+1)
			}
			argsBytes, err := json.Marshal(parseInteractionArgs(step["arguments"]))
			if err != nil {
				argsBytes = []byte("{}")
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:       id,
				Type:     "function",
				Function: ToolCallFunction{Name: name, Arguments: string(argsBytes)},
			})
		}
	}

	finishReason := "tool_calls"
	if len(toolCalls) == 0 {
		finishReason = "stop"
	}
	if status != "" {
		mapped, err := mapGoogleInteractionStatus(status)
		if err != nil {
			return nil, "none", err
		}
		finishReason = mapped
		if len(toolCalls) > 0 && finishReason == "stop" {
			finishReason = "tool_calls"
		}
	}
	resolvedResponseID, idSource := resolveGoogleInteractionsResponseID(responseID, fallbackEventID, headers, firstWireCallID)
	return &Response{
		ResponseID: resolvedResponseID,
		Choices: []Choice{{
			Message: Message{
				Role:             "assistant",
				Content:          textBuf.String(),
				ReasoningContent: reasonBuf.String(),
				ThoughtSignature: thoughtSignature,
				ToolCalls:        toolCalls,
			},
			FinishReason: finishReason,
		}},
		Usage: usage,
	}, idSource, nil
}

func extractInteractionStepText(raw interface{}) string {
	switch v := raw.(type) {
	case string:
		return v
	default:
		return extractInteractionText(raw)
	}
}

func interactionUsageFromMap(u map[string]interface{}) *Usage {
	if len(u) == 0 {
		return nil
	}
	inputTotal, inputOK := interactionInt(u["total_input_tokens"])
	outputTotal, outputOK := interactionInt(u["total_output_tokens"])
	thought, thoughtOK := interactionInt(u["total_thought_tokens"])
	cached, cachedOK := interactionInt(u["total_cached_tokens"])
	total, totalOK := interactionInt(u["total_tokens"])
	if !inputOK && !outputOK && !totalOK && !cachedOK && !thoughtOK {
		return nil
	}
	// Interactions reports total_input_tokens inclusive of total_cached_tokens
	// (total_tokens = input + output + thought, with cached inside input).
	// Usage.PromptTokens in this repo is the inclusive input: cost calculation
	// subtracts CachedInputTokens on its own, and Stat flags cached > input as
	// an anomaly. Subtracting cached here would undercount input twice.
	input := inputTotal
	if input < 0 {
		input = 0
	}
	output := outputTotal + thought
	usage := usageFromFields(corelib.LLMUsageFields{
		Input:          int64(input),
		Output:         int64(output),
		Total:          int64(total),
		Cached:         int64(cached),
		InputObserved:  inputOK,
		OutputObserved: outputOK || thoughtOK,
		TotalObserved:  totalOK,
		CachedObserved: cachedOK,
	})
	return &usage
}

func interactionInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}

func intFromAny(v interface{}) int {
	n, _ := interactionInt(v)
	return n
}
