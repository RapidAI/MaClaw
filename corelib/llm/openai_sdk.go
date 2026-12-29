package llm

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/windsurf"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
)

func openAISDKChatRaw(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client) ([]byte, int, error) {
	client = WrapAssistantHTTPClient(HTTPClientForRequestContext(ctx, client), cfg)
	if !json.Valid(body) {
		return nil, 0, fmt.Errorf("parse openai request body: invalid JSON")
	}
	// Zen free models only answer as an event stream. A non-stream caller
	// still needs one JSON chat completion, so collect that stream here.
	if corelib.OpenCodeZenAgentModel(corelib.OpenCodeWireModel(cfg.URL, cfg.Key, openAIBodyModel(body))) && openAIBodyStream(body) {
		resp, status, raw, err := openAIHTTPChatStream(ctx, cfg, body, client, nil, nil)
		if resp == nil {
			return raw, status, err
		}
		encoded, merr := json.Marshal(resp)
		if merr != nil {
			return raw, status, merr
		}
		return encoded, status, err
	}
	var responseBody []byte
	var response *http.Response
	// The SDK's raw-body adapter is inside this request owner boundary. Keep the
	// client's redirect policy intact for ordinary callers, while the adapter
	// itself only prevents transport-level body replay after it replaces the
	// exact JSON payload.
	// Agent Share request bodies are gzip-compressed at the wire layer, beneath
	// the tool-surface receipt gate: the gate must verify the canonical JSON
	// body, so only the bytes it releases may be gzip-encoded (see
	// wrapAgentShareGzipTransport).
	agentShareEndpoint := BuildOpenAIChatCompletionsEndpoint(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(cfg.URL, cfg.UserAgent()))
	client = wrapAgentShareGzipTransport(client, agentShareEndpoint)
	rawClient := openAISDKClientWithRawBody(client, body, nil)
	cfg = bindOpenCodeSessionFromJSONBody(ctx, cfg, body)
	cfg.URL = corelib.OpenCodeUpstreamBaseFor(cfg.URL, openAIBodyModel(body), cfg.Key)
	opts := openAISDKOptions(cfg, rawClient)
	openaiClient := openai.NewClient(opts...)
	var err error
	_, err = openaiClient.Chat.Completions.New(
		ctx,
		openai.ChatCompletionNewParams{},
		option.WithResponseBodyInto(&responseBody),
		option.WithResponseInto(&response),
	)
	// The zero status means no HTTP response. Defaulting that to 200 makes a
	// canceled call look like an empty success and then a JSON parse error.
	status := 0
	if response != nil {
		status = response.StatusCode
	} else if err == nil {
		status = http.StatusOK
	}
	if err != nil {
		if apiErr := openAISDKError(err); apiErr != nil {
			status = apiErr.StatusCode
			if len(responseBody) == 0 && strings.TrimSpace(apiErr.RawJSON()) != "" {
				responseBody = []byte(apiErr.RawJSON())
			}
		}
		if len(responseBody) == 0 {
			if raw := extractJSONObjectFromText(err.Error()); len(raw) > 0 {
				responseBody = raw
			}
		}
		if len(responseBody) == 0 && status == http.StatusTooManyRequests {
			hdr := response
			if hdr == nil {
				if apiErr := openAISDKError(err); apiErr != nil {
					hdr = apiErr.Response
				}
			}
			responseBody = retryAfterHeaderBody(hdr, time.Now())
		}
		return responseBody, status, err
	}
	return responseBody, status, nil
}

func openAISDKChatStream(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client, onToken TokenCallback, onReasoning TokenCallback) (*Response, int, []byte, error) {
	client = HTTPClientForRequestContext(ctx, client)
	if !json.Valid(body) {
		return nil, 0, nil, fmt.Errorf("parse openai stream request body: invalid JSON")
	}
	resp, status, raw, err := openAIHTTPChatStream(ctx, cfg, body, client, onToken, onReasoning)
	if resp != nil {
		noteLlamaCppServerFingerprint(cfg.URL, resp.SystemFingerprint)
	}
	return resp, status, raw, err
}

var agentShareReqGzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

const agentShareMinGzipBodyBytes = 1024

func agentShareEndpointPath(endpoint string) bool {
	return strings.Contains(endpoint, "/api/v1/agent-share/")
}

// gzipAgentShareBody compresses one uncompressed Agent Share JSON body. Small
// or incompressible bodies are returned unchanged.
func gzipAgentShareBody(body []byte) ([]byte, bool) {
	if len(body) < agentShareMinGzipBodyBytes {
		return body, false
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 3)
	gz := agentShareReqGzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, werr := gz.Write(body)
	cerr := gz.Close()
	gz.Reset(io.Discard)
	agentShareReqGzipPool.Put(gz)
	if werr != nil || cerr != nil || buf.Len() >= len(body) {
		return body, false
	}
	return buf.Bytes(), true
}

// agentShareGzipTransport compresses an uncompressed Agent Share JSON request
// body with gzip on its way to the network.
//
// It is the Agent Share wire encoder, the same class as Qoder's COSY encoder:
// it must sit UNDER the tool-surface receipt gate (corelib.ToolSurfaceWireGate).
// The gate verifies the canonical JSON body and releases the bytes it verified;
// this transport then compresses exactly those bytes. Installing the encoder
// above the gate makes the gate parse gzip bytes and reject a well-formed tool
// surface as "surface_integrity_failure: invalid outbound request JSON".
type agentShareGzipTransport struct {
	next http.RoundTripper
}

func (t *agentShareGzipTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	if req == nil || req.URL == nil || req.Body == nil || req.Method != http.MethodPost ||
		!agentShareEndpointPath(req.URL.Path) ||
		strings.TrimSpace(req.Header.Get("Content-Encoding")) != "" {
		return next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	compressed, ok := gzipAgentShareBody(body)
	if !ok {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		return next.RoundTrip(req)
	}
	wire := req.Clone(req.Context())
	wire.Body = io.NopCloser(bytes.NewReader(compressed))
	wire.ContentLength = int64(len(compressed))
	// Keep the body non-rewindable: a transparent transport retry must return
	// to the request owner for a fresh tool surface and receipt.
	wire.GetBody = nil
	wire.Header.Set("Content-Encoding", "gzip")
	return next.RoundTrip(wire)
}

// wrapAgentShareGzipTransport returns a client whose Agent Share POST bodies
// are gzip-compressed at the wire layer.
//
//   - With a tool-surface gate on the client, the compressor is nested
//     underneath it: the gate verifies JSON, the compressor encodes the bytes
//     the gate released. Mutating the gate's next hop matches the established
//     provider-encoder pattern (corelib/qoder) and is safe because production
//     chat attempts build a request-local gate per attempt.
//   - Without a gate (probes, summaries), the compressor wraps the transport
//     directly: nothing inspects the JSON above it.
func wrapAgentShareGzipTransport(client *http.Client, endpoint string) *http.Client {
	if !agentShareEndpointPath(endpoint) {
		return client
	}
	if client == nil {
		client = http.DefaultClient
	}
	if gate, ok := client.Transport.(corelib.ToolSurfaceWireGate); ok {
		if _, nested := gate.ToolSurfaceNext().(*agentShareGzipTransport); !nested {
			prev := gate.ToolSurfaceNext()
			if prev == nil {
				prev = http.DefaultTransport
			}
			gate.SetToolSurfaceNext(&agentShareGzipTransport{next: prev})
		}
		return client
	}
	clone := *client
	base := clone.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	if _, wrapped := base.(*agentShareGzipTransport); wrapped {
		clone.Transport = base
		return &clone
	}
	clone.Transport = &agentShareGzipTransport{next: base}
	return &clone
}

func openAIHTTPChatStream(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client, onToken TokenCallback, onReasoning TokenCallback) (*Response, int, []byte, error) {
	client = WrapAssistantHTTPClient(HTTPClientForRequestContext(ctx, client), cfg)
	cfg = bindOpenCodeSessionFromJSONBody(ctx, cfg, body)
	cfg.URL = corelib.OpenCodeUpstreamBaseFor(cfg.URL, openAIBodyModel(body), cfg.Key)
	if resp, status, raw, err, handled := openCodeFreeDirect(ctx, cfg, body, client, onToken, onReasoning); handled {
		return resp, status, raw, err
	}
	endpoint := BuildOpenAIChatCompletionsEndpoint(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(cfg.URL, cfg.UserAgent()))
	// A caller with no deadline of its own (the desktop chat loop) still needs
	// the wait for response headers bounded even when its HTTP client has no
	// header timeout. The owned route deadline is dropped once SSE headers
	// arrive, so the live body still has no wall-clock cap. Caller
	// cancellation is preserved, including a stop after the deadline.
	routeCtx, cancelRoute := StreamRouteContext(ctx, time.Duration(cfg.EffectiveTimeoutSec())*time.Second)
	defer cancelRoute()
	reqCtx, cancelReq, markHeaders, headerDeadline := streamingRequestContext(routeCtx)
	defer cancelReq()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", cfg.UserAgent())
	req.Header.Set("Cache-Control", "no-cache")
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	ApplyProviderAuthHeaders(req, cfg)
	ApplyWorkloadHintHeaders(req, cfg)
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	corelib.ApplyOpenCodeSessionHeader(req, cfg)

	// Agent Share request bodies are gzip-compressed beneath the tool-surface
	// receipt gate; the gate verifies JSON, the encoder below it compresses the
	// bytes the gate released.
	client = wrapAgentShareGzipTransport(client, endpoint)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, nil, normalizeStreamSetupError(headerDeadline, err)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if status != http.StatusOK {
		raw, _ := readAllWithStreamLiveness(resp.Body, 512*1024)
		noteLlamaCppServerPayload(cfg.URL, raw, true)
		if resp, ferr := openCodeFreeClientFallback(ctx, cfg, body, status, raw); ferr != nil || resp != nil {
			if ferr != nil {
				var httpErr *HTTPStatusError
				if errors.As(ferr, &httpErr) {
					return nil, httpErr.StatusCode, httpErr.Body, ferr
				}
				return nil, 0, raw, ferr
			}
			openCodeFreeDeliverTokens(resp, onToken)
			return resp, http.StatusOK, nil, nil
		}
		// Preserve the bounded response body for callers that can classify
		// provider-specific errors (for example, hub entitlement failures).
		// HTTPStatusError.Error intentionally exposes only status and length.
		return nil, status, raw, newHTTPStatusError(status, raw)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		raw, readErr := readAllWithStreamLiveness(resp.Body, 512*1024)
		if readErr != nil {
			return nil, status, raw, normalizeStreamSetupError(headerDeadline, readErr)
		}
		noteLlamaCppServerPayload(cfg.URL, raw, false)
		if json.Valid(raw) {
			result, err := ParseNonStreamOpenAIResponseBody(raw)
			if err != nil {
				return nil, status, raw, err
			}
			if len(result.Choices) > 0 {
				msg := result.Choices[0].Message
				if onToken != nil && msg.Content != "" {
					onToken(msg.Content)
				}
				if onReasoning != nil && msg.ReasoningContent != "" {
					onReasoning(msg.ReasoningContent)
				}
			}
			return result, status, nil, nil
		}
		return nil, status, raw, fmt.Errorf("parse openai stream response: expected SSE event stream or JSON body (body_len=%d)", len(raw))
	}
	// Only a live event stream outlives the route deadline. Error and JSON
	// bodies are not token streams, so they are read under the same
	// first-byte/idle liveness tiers instead of a wall-clock cap.
	// Losing the claim means the route timer already canceled this request.
	if !markHeaders() {
		return nil, status, nil, context.DeadlineExceeded
	}
	idleBody := NewTieredStreamTimeoutReader(resp.Body, DefaultTieredStreamTimeouts())
	defer idleBody.Close()
	result, err := parseSSEStreamWithReasoningHold(newLlamaCppStreamObserver(idleBody, cfg.URL), onToken, onReasoning, corelib.QwenChatTemplatePrefillsThink(cfg))
	if err != nil {
		// parseSSEStreamWithReasoning retains a safe partial response when the
		// transport breaks after SSE deltas. Propagate it so callers do not
		// retry and duplicate visible output or tool calls.
		return result, status, nil, err
	}
	return result, status, nil, nil
}

func openAISDKChatStreamUnused(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client, onToken TokenCallback, onReasoning TokenCallback) (*Response, int, []byte, error) {
	// This compatibility implementation is currently dormant, but it still
	// constructs a real SDK client. Preserve the owner-scoped redirect/replay
	// policy before wrapping that client with the raw-body adapter, so enabling
	// this path cannot reintroduce a hidden successor request.
	client = HTTPClientForRequestContext(ctx, client)
	capture := &openAISDKStreamCapture{limit: 512 * 1024}
	streamClient := openAISDKClientWithRawBody(client, body, capture)
	cfg = bindOpenCodeSessionFromJSONBody(ctx, cfg, body)
	openaiClient := openai.NewClient(openAISDKOptions(cfg, streamClient)...)
	stream := openaiClient.Chat.Completions.NewStreaming(ctx, openai.ChatCompletionNewParams{})

	var contentBuf, reasoningBuf strings.Builder
	var finishReason string
	var usage *Usage
	contentFilter := newContentToolCallDeltaFilter(onToken)

	type toolCallAcc struct {
		ID      string
		Type    string
		Name    string
		ArgsBuf strings.Builder
	}
	toolCalls := map[int]*toolCallAcc{}
	legacyFunctionCall := &toolCallAcc{Type: "function"}
	legacyFunctionCallSeen := false

	for stream.Next() {
		chunk := stream.Current()
		shouldStopAfterChunk := false
		if parsed := openAISDKChunkUsage(chunk.RawJSON()); llmUsageHasCounts(parsed) {
			usage = parsed
		} else if parsed := usageFromPositiveCounts(int64(chunk.Usage.PromptTokens), int64(chunk.Usage.CompletionTokens), int64(chunk.Usage.TotalTokens)); llmUsageHasCounts(parsed) {
			usage = parsed
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		delta := choice.Delta
		extraContent, extraReasoning := openAISDKChunkDeltaText(chunk.RawJSON())
		if delta.Content != "" {
			contentBuf.WriteString(delta.Content)
			contentFilter.Write(delta.Content)
		} else if extraContent != "" {
			// The SDK only keeps a string content field. Hy and other
			// gateways send the answer as a list of blocks; those tokens
			// still count in usage and used to disappear here.
			contentBuf.WriteString(extraContent)
			contentFilter.Write(extraContent)
		}
		if extraReasoning != "" {
			reasoningBuf.WriteString(extraReasoning)
			if onReasoning != nil {
				onReasoning(extraReasoning)
			}
		}
		if choice.FinishReason != "" {
			finishReason = choice.FinishReason
			if finishReason == "function_call" {
				finishReason = "tool_calls"
			}
			shouldStopAfterChunk = true
		}
		if legacy := openAISDKChunkLegacyFunctionCall(chunk.RawJSON()); legacy != nil {
			legacyFunctionCallSeen = true
			if legacy.Name != "" {
				if legacyFunctionCall.Name == "" {
					legacyFunctionCall.Name = legacy.Name
				} else {
					legacyFunctionCall.Name += legacy.Name
				}
			}
			if legacy.Arguments != "" {
				legacyFunctionCall.ArgsBuf.WriteString(legacy.Arguments)
				if legacyFunctionCall.ArgsBuf.Len() > maxToolArgumentsBytes {
					_ = stream.Close()
					return nil, http.StatusOK, nil, fmt.Errorf("tool arguments too large for %s: %d bytes", legacyFunctionCall.Name, legacyFunctionCall.ArgsBuf.Len())
				}
			}
		}
		for _, tc := range delta.ToolCalls {
			idx := int(tc.Index)
			acc := toolCalls[idx]
			if acc == nil {
				acc = &toolCallAcc{}
				toolCalls[idx] = acc
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Type != "" {
				acc.Type = tc.Type
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.ArgsBuf.WriteString(tc.Function.Arguments)
				if acc.ArgsBuf.Len() > maxToolArgumentsBytes {
					_ = stream.Close()
					return nil, http.StatusOK, nil, fmt.Errorf("tool arguments too large for %s: %d bytes", acc.Name, acc.ArgsBuf.Len())
				}
			}
		}
		if shouldStopAfterChunk {
			_ = stream.Close()
			break
		}
	}
	if err := stream.Err(); err != nil {
		if apiErr := openAISDKError(err); apiErr != nil {
			body := []byte(apiErr.RawJSON())
			return nil, apiErr.StatusCode, body, err
		}
		return nil, 0, nil, err
	}
	contentFilter.Flush()

	// Diagnostic: log stream metrics for truncation investigation
	{
		var tcArgSizes []string
		for idx := 0; idx <= len(toolCalls); idx++ {
			if acc, ok := toolCalls[idx]; ok {
				tcArgSizes = append(tcArgSizes, fmt.Sprintf("%s=%d", acc.Name, acc.ArgsBuf.Len()))
			}
		}
		if len(tcArgSizes) > 0 {
			log.Printf("[LLM-stream-diag] SDK stream done: finish_reason=%q content=%d reasoning=%d tool_calls=%d tool_args=[%s]",
				finishReason, contentBuf.Len(), reasoningBuf.Len(), len(toolCalls), strings.Join(tcArgSizes, ", "))
		}
	}
	if raw := bytes.TrimSpace(capture.body()); len(raw) > 0 && !json.Valid(raw) && !bytes.Contains(raw, []byte("data:")) {
		return nil, capture.statusCode(), capture.body(), fmt.Errorf("parse openai stream response: expected SSE event stream or JSON body (body_len=%d)", len(raw))
	}
	if !capture.isEventStream() {
		if contentType := strings.ToLower(strings.TrimSpace(capture.responseContentType())); contentType != "" && !strings.Contains(contentType, "json") {
			return nil, capture.statusCode(), capture.body(), fmt.Errorf("parse openai stream response: expected SSE event stream or JSON body (body_len=%d)", len(capture.body()))
		}
		if raw := capture.body(); len(raw) > 0 && json.Valid(raw) {
			result, err := ParseNonStreamOpenAIResponseBody(raw)
			if err != nil {
				return nil, capture.statusCode(), raw, err
			}
			if onToken != nil && len(result.Choices) > 0 && result.Choices[0].Message.Content != "" {
				onToken(result.Choices[0].Message.Content)
			}
			if onReasoning != nil && len(result.Choices) > 0 && result.Choices[0].Message.ReasoningContent != "" {
				onReasoning(result.Choices[0].Message.ReasoningContent)
			}
			return result, capture.statusCode(), nil, nil
		} else if len(raw) > 0 {
			return nil, capture.statusCode(), raw, fmt.Errorf("parse openai stream response: expected SSE event stream or JSON body (body_len=%d)", len(raw))
		}
	}

	msg := finishOpenAISDKStreamMessage(contentBuf.String(), reasoningBuf.String())
	if len(toolCalls) > 0 {
		maxIdx := 0
		for idx := range toolCalls {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		for i := 0; i <= maxIdx; i++ {
			acc := toolCalls[i]
			if acc == nil {
				continue
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				ID:   acc.ID,
				Type: normalizeToolCallType(acc.Type),
				Function: ToolCallFunction{
					Name:      acc.Name,
					Arguments: acc.ArgsBuf.String(),
				},
			})
		}
	}
	if len(toolCalls) == 0 && legacyFunctionCallSeen {
		if call, ok := normalizePlainContentToolCallWithID("", legacyFunctionCall.Type, legacyFunctionCall.Name, json.RawMessage(legacyFunctionCall.ArgsBuf.String())); ok {
			msg.ToolCalls = append(msg.ToolCalls, call)
			msg.Content = ""
			finishReason = "tool_calls"
		}
	}
	if finish, changed := adoptLeakedToolCalls(&msg, contentBuf.String()); changed {
		finishReason = finish
	}
	if msg.Content == "" && msg.ReasoningContent == "" && len(msg.ToolCalls) == 0 && finishReason == "" && usage == nil {
		return nil, capture.statusCode(), capture.body(), fmt.Errorf("parse openai stream response: empty stream response (body_len=%d)", len(capture.body()))
	}
	var truncatedTools []string
	if capture.isEventStream() {
		if parsed, err := ParseSSEToResponse(capture.body()); err == nil && parsed != nil {
			if len(parsed.Choices) > 0 {
				parsedChoice := parsed.Choices[0]
				if msg.ReasoningContent == "" {
					msg.ReasoningContent = parsedChoice.Message.ReasoningContent
				}
				if msg.Content == "" {
					msg.Content = parsedChoice.Message.Content
				}
				truncatedTools = parsedChoice.TruncatedToolNames
				if len(truncatedTools) > 0 {
					msg.ToolCalls = parsedChoice.Message.ToolCalls
					if parsedChoice.FinishReason != "" {
						finishReason = parsedChoice.FinishReason
					}
				} else if len(msg.ToolCalls) == 0 && len(parsedChoice.Message.ToolCalls) > 0 {
					msg.ToolCalls = parsedChoice.Message.ToolCalls
				}
				if finishReason == "" {
					finishReason = parsedChoice.FinishReason
				}
			}
			if llmUsageHasCounts(parsed.Usage) {
				usage = parsed.Usage
			}
		}
	}
	var truncatedToolArgs map[string]string
	if len(truncatedTools) == 0 {
		finishReason, truncatedTools, truncatedToolArgs = filterStreamTruncatedToolCalls(&msg, finishReason)
	}
	return &Response{Choices: []Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedToolArgs}}, Usage: usage}, http.StatusOK, nil, nil
}

func openAISDKChunkLegacyFunctionCall(raw string) *sseFunctionCallDelta {
	var payload struct {
		Choices []struct {
			Delta struct {
				FunctionCall *sseFunctionCallDelta `json:"function_call"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &payload) != nil || len(payload.Choices) == 0 {
		return nil
	}
	return payload.Choices[0].Delta.FunctionCall
}

// finishOpenAISDKStreamMessage keeps a think-wrapped answer. StripAllExtra
// deletes a <think> block. The SSE parser moves that block onto the reasoning
// channel first; this SDK assembly has to do the same, or a model that writes
// the whole completion inside the block returns an empty body.
func finishOpenAISDKStreamMessage(rawContent, reasoning string) Message {
	visibleContent, taggedReasoning := splitOpenAIThinkingTags(cleanDegenerationBeforeInlineThinkPeel(rawContent))
	if rawContentHasLiteralThinkTag(rawContent) {
		visibleContent = strings.TrimPrefix(visibleContent, "\\")
	}
	msg := Message{
		Role:             "assistant",
		Content:          StripAllExtra(visibleContent),
		ReasoningContent: StripModelProtocolTokens(StripLeakedReasoningProtocol(mergeOpenAIReasoningText(reasoning, taggedReasoning))),
	}
	noteInlineThinkPark(&msg, reasoning, taggedReasoning)
	return msg
}

// openAISDKChunkDeltaText reads content and reasoning from one SSE chunk.
// String fields stay strings. A list or object is folded the same way a
// non-stream message is, instead of failing the chunk decode.
func openAISDKChunkDeltaText(raw string) (content, reasoning string) {
	var payload struct {
		Choices []struct {
			Delta struct {
				Content          json.RawMessage `json:"content"`
				ReasoningContent json.RawMessage `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				Thinking         json.RawMessage `json:"thinking"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &payload) != nil || len(payload.Choices) == 0 {
		return "", ""
	}
	delta := payload.Choices[0].Delta
	visible, think := openAIFlexibleParts(delta.Content)
	reasoning = openAIReasoningText(
		openAIFlexibleText(delta.ReasoningContent),
		openAIFlexibleText(delta.Reasoning),
		openAIFlexibleText(delta.Thinking),
	)
	// A short text block must not discard a thinking block in the same
	// content array. The document often lives in that thinking block.
	if think != "" {
		reasoning = mergeOpenAIReasoningText(reasoning, think)
	}
	return visible, reasoning
}

func openAISDKChunkUsage(raw string) *Usage {
	var payload struct {
		Usage *Usage `json:"usage"`
	}
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &payload) != nil {
		return nil
	}
	return payload.Usage
}

func llmUsageHasCounts(u *Usage) bool {
	if u == nil {
		return false
	}
	return u.InputReported || u.OutputReported ||
		u.PromptTokens > 0 || u.CompletionTokens > 0 || u.TotalTokens > 0 ||
		u.CachedInputTokens > 0 || u.CacheWriteTokens > 0
}

// WrapAssistantHTTPClient applies the provider body rewrites the interactive
// assistant uses before a chat call leaves the process. Callers that only
// share the proxy pool still need this wrap: WorkBuddy, Trae, LobsterAI,
// Qoder, and Devin do not accept a plain OpenAI chat body.
func WrapAssistantHTTPClient(client *http.Client, cfg corelib.MaclawLLMConfig) *http.Client {
	if client == nil {
		client = &http.Client{Transport: http.DefaultTransport}
	}
	if workbuddy.Matches(cfg) {
		client = workbuddy.WrapClient(client)
	}
	if devecocode.Matches(cfg.ProviderName, cfg.URL) {
		client = devecocode.WrapClient(client)
	}
	if trae.Matches(cfg.ProviderName, cfg.URL) {
		client = trae.WrapClient(client)
	}
	if lobsterai.Matches(cfg.ProviderName, cfg.URL) {
		client = lobsterai.WrapClient(client)
	}
	if qoder.Matches(cfg) {
		client = qoder.WrapClientForConfig(client, cfg)
	}
	if windsurf.MatchesProvider(cfg.ProviderName, cfg.URL) {
		client = windsurf.WrapClient(client)
	}
	return client
}

func openAISDKOptions(cfg corelib.MaclawLLMConfig, client *http.Client) []option.RequestOption {
	opts := []option.RequestOption{
		option.WithBaseURL(openAISDKBaseURL(cfg)),
		option.WithAPIKey(cfg.Key),
		option.WithHTTPClient(client),
		option.WithHeader("User-Agent", corelib.OpenCodeWireUserAgent(cfg.URL, cfg.UserAgent())),
		option.WithMaxRetries(0),
	}
	if corelib.IsCodeGenURL(cfg.URL) {
		opts = append(opts, option.WithHeader(corelib.CodeGenClientNameHeader, corelib.NormalizeCodeGenClientName(cfg.UserAgent())))
	}
	if name, value, ok := corelib.OpenCodeSessionHeaderForConfig(cfg); ok {
		opts = append(opts, option.WithHeader(name, value))
		if corelib.IsOpenCodeURL(cfg.URL) {
			opts = append(opts,
				option.WithHeader(corelib.OpenCodeSessionIDHeader, value),
				option.WithHeader(corelib.OpenCodeRequestHeader, corelib.OpenCodeClientRequestID(value, "request")),
				option.WithHeader(corelib.OpenCodeProjectHeader, corelib.OpenCodeProjectGlobal),
			)
		}
	}
	if corelib.IsOpenCodeURL(cfg.URL) {
		opts = append(opts, option.WithHeader("x-opencode-client", "cli"))
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ProviderName), "xAI-Grok") &&
		strings.EqualFold(strings.TrimSpace(cfg.AuthType), "oauth") {
		opts = append(opts, option.WithHeader("X-XAI-Token-Auth", "xai-grok-cli"))
	}
	if workbuddy.Matches(cfg) {
		hdr := make(http.Header)
		workbuddy.ApplyHeaders(hdr, cfg)
		for key, values := range hdr {
			for _, value := range values {
				opts = append(opts, option.WithHeader(key, value))
			}
		}
	}
	if devecocode.Matches(cfg.ProviderName, cfg.URL) {
		hdr := make(http.Header)
		devecocode.ApplyHeaders(hdr, cfg)
		for key, values := range hdr {
			for _, value := range values {
				opts = append(opts, option.WithHeader(key, value))
			}
		}
	}
	if trae.Matches(cfg.ProviderName, cfg.URL) && (cfg.TraeMachineID != "" || cfg.TraeDeviceID != "") {
		opts = append(opts,
			option.WithHeader("X-Machine-Id", cfg.TraeMachineID),
			option.WithHeader("X-Device-Id", cfg.TraeDeviceID))
	}
	if timeout := cfg.EffectiveTimeoutSec(); timeout > 0 {
		opts = append(opts, option.WithRequestTimeout(time.Duration(timeout)*time.Second))
	}
	opts = append(opts, option.WithHeader("Cache-Control", "no-cache"))
	return opts
}

func openAIBodyModel(body []byte) string {
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Model)
}

func openAIBodyStream(body []byte) bool {
	var payload struct {
		Stream bool `json:"stream"`
	}
	return json.Unmarshal(body, &payload) == nil && payload.Stream
}

func openAISDKBaseURL(cfg corelib.MaclawLLMConfig) string {
	base := corelib.NormalizeGLMCodingPlanOpenAIBaseURL(strings.TrimSpace(cfg.URL), cfg.UserAgent())
	base = strings.TrimRight(base, "/")
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, "/chat/completions") {
		base = strings.TrimRight(base[:len(base)-len("/chat/completions")], "/")
	}
	if base == "" {
		return "https://api.openai.com/v1"
	}
	if parsed, err := url.Parse(base); err == nil && strings.Trim(parsed.Path, "/") == "" {
		return base + "/v1"
	}
	return base
}

func openAISDKError(err error) *openai.Error {
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return nil
}

type openAISDKStreamCapture struct {
	mu          sync.Mutex
	limit       int
	status      int
	contentType string
	buf         strings.Builder
}

func (c *openAISDKStreamCapture) captureResponse(resp *http.Response) {
	if resp == nil {
		return
	}
	c.mu.Lock()
	c.status = resp.StatusCode
	c.contentType = resp.Header.Get("Content-Type")
	c.mu.Unlock()
}

func (c *openAISDKStreamCapture) write(p []byte) {
	if c == nil || len(p) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limit <= 0 || c.buf.Len() >= c.limit {
		return
	}
	remaining := c.limit - c.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
	}
	_, _ = c.buf.Write(p)
}

func (c *openAISDKStreamCapture) body() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []byte(c.buf.String())
}

func (c *openAISDKStreamCapture) statusCode() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == 0 {
		return http.StatusOK
	}
	return c.status
}

func (c *openAISDKStreamCapture) responseContentType() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.contentType
}

func (c *openAISDKStreamCapture) isEventStream() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Contains(strings.ToLower(c.contentType), "text/event-stream")
}

type openAISDKCaptureTransport struct {
	base    http.RoundTripper
	capture *openAISDKStreamCapture
}

func (t openAISDKCaptureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	t.capture.captureResponse(resp)
	resp.Body = &openAISDKCaptureBody{ReadCloser: resp.Body, capture: t.capture}
	return resp, nil
}

type openAISDKRawBodyTransport struct {
	base    http.RoundTripper
	body    []byte
	capture *openAISDKStreamCapture
}

func (t openAISDKRawBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	body := append([]byte(nil), t.body...)
	req.Body = io.NopCloser(bytes.NewReader(body))
	// The raw-body adapter normally retains the SDK's redirect compatibility.
	// At a request-owner boundary, however, a GetBody hook would allow net/http
	// to replay the exact payload without returning to RunLoop for a fresh
	// surface/manifest/receipt. The final receipt wrapper independently clears
	// this hook at its wire boundary; doing the same here keeps this adapter safe
	// when it is the outer wrapper around that receipt transport.
	if TransparentRequestRetriesDisabled(req.Context()) {
		req.GetBody = nil
	} else {
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil || t.capture == nil {
		return resp, err
	}
	t.capture.captureResponse(resp)
	resp.Body = &openAISDKCaptureBody{ReadCloser: resp.Body, capture: t.capture}
	return resp, nil
}

type openAISDKCaptureBody struct {
	io.ReadCloser
	capture *openAISDKStreamCapture
}

func (b *openAISDKCaptureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.capture.write(p[:n])
	}
	return n, err
}

func openAISDKClientWithCapture(client *http.Client, capture *openAISDKStreamCapture) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	clone := *client
	clone.Transport = openAISDKCaptureTransport{base: client.Transport, capture: capture}
	return &clone
}

func openAISDKClientWithRawBody(client *http.Client, body []byte, capture *openAISDKStreamCapture) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	clone := *client
	clone.Transport = openAISDKRawBodyTransport{base: client.Transport, body: body, capture: capture}
	return &clone
}
