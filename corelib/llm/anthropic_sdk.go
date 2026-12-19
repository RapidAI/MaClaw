package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	anthropic "github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
)

type AnthropicModelListItem struct {
	ID          string
	DisplayName string
}

func ListAnthropicModelsWithSDK(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client) ([]AnthropicModelListItem, error) {
	if client == nil {
		client = http.DefaultClient
	}
	anthropicClient := anthropic.NewClient(anthropicSDKOptions(ctx, cfg, client)...)
	// The endpoint defaults to 20 models per page, which truncates a catalog
	// that now spans far more than 20 ids. One page with the documented
	// maximum keeps the whole list without paginating; a gateway that ignores
	// the query param simply returns whatever it holds.
	page, err := anthropicClient.Models.List(ctx, anthropic.ModelListParams{
		Limit: anthropic.Int(1000),
	})
	if err != nil {
		if status, raw := anthropicSDKErrorStatusAndRaw(err); raw != "" {
			return nil, fmt.Errorf("HTTP %d: body_len=%d: %w", status, len(raw), err)
		}
		return nil, err
	}
	items := make([]AnthropicModelListItem, 0, len(page.Data))
	for _, model := range page.Data {
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		items = append(items, AnthropicModelListItem{
			ID:          id,
			DisplayName: strings.TrimSpace(model.DisplayName),
		})
	}
	return items, nil
}

func anthropicSDKMessage(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client) (*Response, int, []byte, error) {
	client = HTTPClientForRequestContext(ctx, client)
	body = anthropicSDKBodyWithoutStream(body)
	cfg = bindOpenCodeSessionFromJSONBody(ctx, cfg, body)
	var response *http.Response
	anthropicClient := anthropic.NewClient(anthropicSDKOptions(ctx, cfg, client)...)
	msg, err := anthropicClient.Messages.New(
		ctx,
		anthropic.MessageNewParams{},
		anthropicopt.WithRequestBody("application/json", body),
		anthropicopt.WithResponseInto(&response),
	)
	status := http.StatusOK
	if response != nil {
		status = response.StatusCode
	}
	if err != nil {
		if apiStatus, raw := anthropicSDKErrorStatusAndRaw(err); raw != "" {
			if apiStatus > 0 {
				status = apiStatus
			}
			return nil, status, []byte(raw), err
		}
		return nil, status, nil, err
	}
	var responseBody []byte
	if msg != nil && strings.TrimSpace(msg.RawJSON()) != "" {
		responseBody = []byte(msg.RawJSON())
	}
	resp, parseErr := parseAnthropicResponseBody(responseBody)
	return resp, status, responseBody, parseErr
}

func anthropicSDKMessageStream(ctx context.Context, cfg corelib.MaclawLLMConfig, body []byte, client *http.Client, onToken TokenCallback, onReasoning TokenCallback) (*Response, int, []byte, error) {
	client = HTTPClientForRequestContext(ctx, client)
	body = anthropicSDKBodyWithoutStream(body)
	cfg = bindOpenCodeSessionFromJSONBody(ctx, cfg, body)
	// GLM-5.3-Flash keeps emitting tokens after the route deadline. The OpenAI
	// stream detaches that deadline once SSE headers arrive. This SDK call
	// used the route context for the whole body, so a live 200 was cut at
	// 10 minutes with context.DeadlineExceeded and surfaced as 请求超时.
	// After headers the body has no wall-clock cap. Idle silence, a stop,
	// and an earlier host deadline still abort it.
	streamRouteCtx, cancelRoute := anthropicStreamRouteContext(ctx, cfg)
	defer cancelRoute()
	reqCtx, cancelReq, markHeaders, headerDeadline := streamingRequestContext(streamRouteCtx)
	defer cancelReq()
	capture := &openAISDKStreamCapture{limit: 512 * 1024}
	streamClient := openAISDKClientWithCapture(client, capture)
	streamClient = httpClientWithStreamBodyDeadline(streamClient, markHeaders, DefaultTieredStreamTimeouts())
	anthropicClient := anthropic.NewClient(anthropicSDKStreamOptions(reqCtx, cfg, streamClient)...)
	stream := anthropicClient.Messages.NewStreaming(reqCtx, anthropic.MessageNewParams{}, anthropicopt.WithRequestBody("application/json", body))
	defer stream.Close()

	var rawSSE strings.Builder
	var contentTokenFilter, reasoningTokenFilter *modelProtocolTokenStreamFilter
	var visibleOut TokenCallback
	if onToken != nil {
		contentTokenFilter = newModelProtocolTokenStreamFilter(onToken)
		visibleOut = contentTokenFilter.Write
	}
	reasoningOut := onReasoning
	if onReasoning != nil {
		reasoningTokenFilter = newModelProtocolTokenStreamFilter(onReasoning)
		reasoningOut = reasoningTokenFilter.Write
	}
	contentFilter := newContentToolCallDeltaFilter(visibleOut)
	contentDegeneration := newStreamDegenerationGuard()
	reasoningDegeneration := newStreamDegenerationGuard()
	flushTokenFilters := func() {
		contentFilter.Flush()
		if contentTokenFilter != nil {
			contentTokenFilter.Flush()
		}
		if reasoningTokenFilter != nil {
			reasoningTokenFilter.Flush()
		}
	}
	for stream.Next() {
		event := stream.Current()
		raw := event.RawJSON()
		if strings.TrimSpace(raw) == "" {
			continue
		}
		rawSSE.WriteString("data: ")
		rawSSE.WriteString(raw)
		rawSSE.WriteString("\n\n")
		if emitAnthropicSDKDeltas(raw, contentFilter.Write, reasoningOut, contentDegeneration, reasoningDegeneration) {
			break
		}
	}
	if err := stream.Err(); err != nil {
		err = normalizeStreamSetupError(headerDeadline, err)
		flushTokenFilters()
		body := capture.body()
		if len(body) == 0 {
			if raw := anthropicSDKRawJSON(err); raw != "" {
				body = []byte(raw)
			}
		}
		if resp := assembleAnthropicPartialSSE(rawSSE.String()); resp != nil {
			return resp, capture.statusCode(), body, err
		}
		return nil, capture.statusCode(), body, err
	}
	flushTokenFilters()
	if raw := rawSSE.String(); strings.TrimSpace(raw) != "" {
		resp, err := parseAnthropicSSEStream(strings.NewReader(raw), nil)
		return resp, capture.statusCode(), nil, err
	}
	if raw := capture.body(); len(raw) > 0 && json.Valid(raw) {
		resp, err := parseAnthropicResponseBody(raw)
		if err == nil && len(resp.Choices) > 0 {
			if onToken != nil && resp.Choices[0].Message.Content != "" {
				onToken(resp.Choices[0].Message.Content)
			}
			if onReasoning != nil && resp.Choices[0].Message.ReasoningContent != "" {
				onReasoning(resp.Choices[0].Message.ReasoningContent)
			}
		}
		return resp, capture.statusCode(), raw, err
	}
	return &Response{Choices: []Choice{{Message: Message{Role: "assistant"}, FinishReason: "stop"}}}, capture.statusCode(), nil, nil
}

func assembleAnthropicPartialSSE(raw string) *Response {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	// Keep a visible prefix even when parse also returns a read error.
	resp, _ := parseAnthropicSSEStream(strings.NewReader(raw), nil)
	if !anthropicResponseHasVisibleDelta(resp) {
		return nil
	}
	return resp
}

func anthropicResponseHasVisibleDelta(resp *Response) bool {
	if resp == nil || len(resp.Choices) == 0 {
		return false
	}
	msg := resp.Choices[0].Message
	return strings.TrimSpace(msg.Content) != "" ||
		strings.TrimSpace(msg.ReasoningContent) != "" ||
		len(msg.ToolCalls) > 0
}

func anthropicSDKBodyWithoutStream(body []byte) []byte {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	delete(payload, "stream")
	if patched, err := json.Marshal(payload); err == nil {
		return patched
	}
	return body
}

// emitAnthropicSDKDeltas forwards one SDK event's text/thinking and reports
// whether the degeneration guard halted the stream.
func emitAnthropicSDKDeltas(raw string, onToken TokenCallback, onReasoning TokenCallback, contentGuard, reasoningGuard *streamDegenerationGuard) bool {
	// The degeneration guards must observe the live stream even when the host
	// wants no callbacks, otherwise a looping reply drains the whole upstream
	// response before the final parse notices it.
	if onToken == nil && onReasoning == nil && contentGuard == nil && reasoningGuard == nil {
		return false
	}
	var event struct {
		Type  string `json:"type"`
		Delta struct {
			Type     string `json:"type,omitempty"`
			Text     string `json:"text,omitempty"`
			Thinking string `json:"thinking,omitempty"`
		} `json:"delta,omitempty"`
		ContentBlock *struct {
			Type     string `json:"type"`
			Text     string `json:"text,omitempty"`
			Thinking string `json:"thinking,omitempty"`
		} `json:"content_block,omitempty"`
	}
	if json.Unmarshal([]byte(raw), &event) != nil {
		return false
	}
	if event.Type == "content_block_start" && event.ContentBlock != nil {
		if thinking := anthropicThinkingBlockText(event.ContentBlock.Type, event.ContentBlock.Thinking, event.ContentBlock.Text); thinking != "" {
			if reasoningGuard != nil && reasoningGuard.Observe(thinking) {
				log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningGuard.PeriodRunes())
				return true
			}
			appendAnthropicThinking(nil, onReasoning, thinking)
		}
		return false
	}
	if event.Type != "content_block_delta" {
		return false
	}
	if event.Delta.Type == "text_delta" && event.Delta.Text != "" {
		if contentGuard != nil && contentGuard.Observe(event.Delta.Text) {
			log.Printf("[LLM-stream] degenerate repetition halted (lane=content period=%d)", contentGuard.PeriodRunes())
			return true
		}
		if onToken != nil {
			onToken(event.Delta.Text)
		}
	}
	if thinking := anthropicDeltaThinkingText(event.Delta.Type, event.Delta.Thinking, event.Delta.Text); thinking != "" {
		if reasoningGuard != nil && reasoningGuard.Observe(thinking) {
			log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningGuard.PeriodRunes())
			return true
		}
		appendAnthropicThinking(nil, onReasoning, thinking)
	}
	return false
}

// httpClientWithStreamBodyDeadline lets a live Anthropic SSE body outlive the
// route deadline. markHeaders is called once response headers are in. A 200
// that loses that claim was already canceled by the route timer. Silence on
// the body is still cut by SSEIdleTimeout. Non-200 bodies do not claim the
// live stream, but their error payload is read before the SDK returns, so it
// gets the same liveness reader: a provider that sends error headers and then
// stalls cannot hold the call until the route deadline.
func httpClientWithStreamBodyDeadline(client *http.Client, markHeaders func() bool, limits TieredStreamTimeouts) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	clone := *client
	clone.Transport = streamBodyDeadlineTransport{base: client.Transport, markHeaders: markHeaders, limits: limits}
	return &clone
}

type streamBodyDeadlineTransport struct {
	base        http.RoundTripper
	markHeaders func() bool
	limits      TieredStreamTimeouts
}

func (t streamBodyDeadlineTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body = NewTieredStreamTimeoutReader(resp.Body, t.limits)
		return resp, nil
	}
	if t.markHeaders != nil && !t.markHeaders() {
		_ = resp.Body.Close()
		return nil, context.DeadlineExceeded
	}
	resp.Body = NewTieredStreamTimeoutReader(resp.Body, t.limits)
	return resp, nil
}

// anthropicStreamRouteContext bounds only the wait for stream response
// headers when the caller supplied no deadline of its own. A caller without a
// deadline would otherwise have nothing stopping a hung dial from waiting
// forever once the SDK request timeout is removed from streams. The route
// deadline is marked as owned so streamingRequestContext drops it after
// headers; an existing host deadline or owned route deadline is left alone.
func anthropicStreamRouteContext(ctx context.Context, cfg corelib.MaclawLLMConfig) (context.Context, context.CancelFunc) {
	return StreamRouteContext(ctx, time.Duration(cfg.EffectiveTimeoutSec())*time.Second)
}

func anthropicSDKOptions(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client) []anthropicopt.RequestOption {
	opts := anthropicSDKBaseOptions(ctx, cfg, client)
	// A caller deadline (caption's 6s callCtx, agent-loop timeout) already
	// bounds the request. Layering WithRequestTimeout (floored at 240s) races
	// context cancel the same way http.Client.Timeout did. A live SSE body
	// drops that deadline after headers and keeps the owned route mark.
	if ctx != nil {
		if _, ok := ctx.Deadline(); ok {
			return opts
		}
		if _, owned := OwnedRouteDeadline(ctx); owned {
			return opts
		}
	}
	if timeout := cfg.EffectiveTimeoutSec(); timeout > 0 {
		opts = append(opts, anthropicopt.WithRequestTimeout(time.Duration(timeout)*time.Second))
	}
	return opts
}

// anthropicSDKStreamOptions builds client options for a streaming request.
// The SDK's WithRequestTimeout wraps the whole attempt, body included, in
// context.WithTimeout, so it puts a wall-clock cap back on a live stream.
// Header wait is bounded by anthropicStreamRouteContext instead; an active
// body ends only on idle timeout, caller cancellation, or completion.
func anthropicSDKStreamOptions(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client) []anthropicopt.RequestOption {
	return anthropicSDKBaseOptions(ctx, cfg, client)
}

func anthropicSDKBaseOptions(ctx context.Context, cfg corelib.MaclawLLMConfig, client *http.Client) []anthropicopt.RequestOption {
	cfg = bindOpenCodeSession(ctx, cfg, nil)
	opts := []anthropicopt.RequestOption{
		anthropicopt.WithBaseURL(anthropicSDKBaseURL(cfg.URL)),
		anthropicopt.WithAPIKey(cfg.Key),
		anthropicopt.WithHTTPClient(client),
		anthropicopt.WithHeader("User-Agent", corelib.OpenCodeWireUserAgent(cfg.URL, cfg.UserAgent())),
		anthropicopt.WithMaxRetries(0),
	}
	// AWS Bedrock's /anthropic route rejects a request that carries both
	// x-api-key and Authorization: Bearer (HTTP 400). Keep x-api-key and skip
	// the Bearer header there; other gateways still need both for compatibility.
	if !corelib.IsAWSBedrockAnthropicURL(cfg.URL) {
		opts = append(opts, anthropicopt.WithAuthToken(cfg.Key))
	}
	if corelib.IsCodeGenURL(cfg.URL) {
		opts = append(opts, anthropicopt.WithHeader(corelib.CodeGenClientNameHeader, corelib.NormalizeCodeGenClientName(cfg.UserAgent())))
	}
	if name, value, ok := corelib.OpenCodeSessionHeaderForConfig(cfg); ok {
		opts = append(opts, anthropicopt.WithHeader(name, value))
	}
	for key, value := range WorkloadHintHeaderValues(cfg) {
		opts = append(opts, anthropicopt.WithHeader(key, value))
	}
	return opts
}

func anthropicSDKBaseURL(raw string) string {
	return corelib.AnthropicBaseURL(raw)
}

func anthropicSDKRawJSON(err error) string {
	type rawJSONError interface {
		RawJSON() string
	}
	if err == nil {
		return ""
	}
	if raw, ok := err.(rawJSONError); ok {
		return raw.RawJSON()
	}
	return ""
}

func anthropicSDKErrorStatusAndRaw(err error) (int, string) {
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode, strings.TrimSpace(apiErr.RawJSON())
	}
	return 0, strings.TrimSpace(anthropicSDKRawJSON(err))
}
