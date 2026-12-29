package guiapp

// Responses API SSE streaming parser.
// Parallels doOpenAILLMRequestStream / doAnthropicLLMRequestStream for the
// OpenAI Responses API (POST /v1/responses) which uses named SSE events
// (event: + data: pairs) instead of bare data: lines.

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
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// responsesItemAccum tracks per-output-item state during SSE streaming.
type responsesItemAccum struct {
	itemType string // "message" or "function_call"
	callID   string
	name     string
	args     strings.Builder
}

// responsesSSEIdleTimeout is how long the Responses reader waits between body
// bytes. Tests shrink it; they must not call t.Parallel while it is overridden.
var responsesSSEIdleTimeout = guiSSEIdleTimeout

// sseActivityReader reports every delivered body byte. The Responses scanner
// only returns a token once an event is complete, and a keepalive comment is
// not an event.
type sseActivityReader struct {
	r      io.Reader
	onByte func()
}

func (s sseActivityReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 && s.onByte != nil {
		s.onByte()
	}
	return n, err
}

// readResponsesBodyWithLiveness reads a bounded non-SSE or error body under
// the same first-byte and idle liveness bounds as a live Responses stream. A
// proxy that sends headers and then stalls a JSON or error body must not wait
// forever when the caller has no deadline and the client has no body timeout.
func readResponsesBodyWithLiveness(body io.ReadCloser, limit int64) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 256 * 1024
	}
	idle := responsesSSEIdleTimeout
	limits := llm.TieredStreamTimeouts{FirstByte: idle, Idle: idle}
	idleBody := llm.NewTieredStreamTimeoutReader(body, limits)
	defer idleBody.Close()
	return io.ReadAll(io.LimitReader(idleBody, limit))
}

// classifyResponsesAPIHTTPError maps Responses API HTTP errors to user-facing text.
// Shared classification comes from corelib; this layer adds Responses-specific
// bare-status phrasing and attaches endpoint/model for debugging.
func classifyResponsesAPIHTTPError(statusCode int, body []byte, endpoint, model, providerName string) string {
	providerDisplay := llmProviderDisplayName(providerName)
	if friendly := classifyHubErrorBody(body); friendly != "" {
		return friendly
	}

	// Bare status with no structured body: Responses product-specific wording.
	if len(bytes.TrimSpace(body)) == 0 {
		switch statusCode {
		case http.StatusUnauthorized:
			return fmt.Sprintf("%s OAuth token 已过期，请重新登录账号 (HTTP 401)", providerDisplay)
		case http.StatusTooManyRequests:
			return fmt.Sprintf("%s 订阅额度已达上限，请稍后再试 (HTTP 429)", providerDisplay)
		case http.StatusForbidden:
			return fmt.Sprintf("%s 拒绝访问 (HTTP 403)", providerDisplay)
		}
	}
	if statusCode == http.StatusForbidden && strings.Contains(strings.ToLower(string(body)), "insufficient_quota") {
		return fmt.Sprintf("%s 订阅状态异常，请检查订阅是否有效 (HTTP 403)", providerDisplay)
	}

	base := llm.UserFacingHTTPStatusWithProvider(statusCode, body, providerDisplay)
	if base == "" {
		return fmt.Sprintf("%s Responses API 错误 (HTTP %d) [url=%s model=%s]", providerDisplay, statusCode, endpoint, model)
	}
	return fmt.Sprintf("%s [url=%s model=%s]", base, endpoint, model)
}

// doResponsesAPILLMRequest sends a non-streaming request using the Responses API
// and returns the parsed response. Follows the same pattern as doOpenAILLMRequest.
func (h *IMMessageHandler) doResponsesAPILLMRequest(cfg corelib.MaclawLLMConfig, messages []interface{}, tools []map[string]interface{}, httpClient *http.Client) (*llm.Response, error) {
	return h.doResponsesAPILLMRequestWithContext(context.Background(), cfg, messages, tools, httpClient)
}

func (h *IMMessageHandler) doResponsesAPILLMRequestWithContext(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, tools []map[string]interface{}, httpClient *http.Client) (*llm.Response, error) {
	ctx = llm.WithRequestTraceIfMissing(ctx, "im_responses")
	lease, trace, acquireErr := acquireLLMSchedulerLease(ctx)
	if acquireErr != nil {
		return nil, acquireErr
	}
	defer lease.Release()
	scheduledCtx, scheduledCancel := context.WithCancel(ctx)
	lease.SetCancel(scheduledCancel)
	defer scheduledCancel()

	req, data, endpoint, err := llm.NewResponsesAPIRequest(scheduledCtx, cfg, messages, llm.ResponsesAPIRequestOptions{
		Stream: false,
		Tools:  tools,
	})
	if err != nil {
		return nil, err
	}
	traceFields := llm.RequestTraceLogFields(req.Context())
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM] POST %s model=%s configured_model=%s wire_api=responses %s", endpoint, upstreamModel, cfg.Model, traceFields)

	startedAt := time.Now()
	resp, err := llm.DoWithGzipFallback(httpClient, req, data)
	globalLLMScheduler.ObserveResult(trace, err)
	if err != nil {
		log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, time.Since(startedAt).Round(time.Millisecond), err, traceFields)
		return nil, fmt.Errorf("[%s] %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := readResponsesBodyWithLiveness(resp.Body, 4096)
		log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses status=%d elapsed=%s body_len=%d %s", endpoint, upstreamModel, cfg.Model, resp.StatusCode, time.Since(startedAt).Round(time.Millisecond), len(body), traceFields)
		if resp.StatusCode == http.StatusInternalServerError {
			err := dumpLLMContext(resp.StatusCode, classifyResponsesAPIHTTPError(resp.StatusCode, body, endpoint, upstreamModel, cfg.ProviderName), data, h.getTempDir())
			globalLLMScheduler.ObserveResult(trace, err)
			return nil, err
		}
		err := fmt.Errorf("%s", classifyResponsesAPIHTTPError(resp.StatusCode, body, endpoint, upstreamModel, cfg.ProviderName))
		globalLLMScheduler.ObserveResult(trace, err)
		return nil, err
	}

	parsed, parseErr := llm.ParseNonStreamResponsesAPIResponse(resp)
	globalLLMScheduler.ObserveResult(trace, parseErr)
	log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses status=%d elapsed=%s parse_err=%v %s", endpoint, upstreamModel, cfg.Model, resp.StatusCode, time.Since(startedAt).Round(time.Millisecond), parseErr, traceFields)
	return parsed, parseErr
}

func (h *IMMessageHandler) doResponsesAPILLMRequestStream(
	reqCtx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	httpClient *http.Client,
	onToken llm.TokenCallback,
	metrics *llmStreamMetrics,
) (*llm.Response, error) {
	// -----------------------------------------------------------------------
	// Build HTTP request
	// -----------------------------------------------------------------------
	requestBuildStartedAt := time.Now()
	// The route deadline still bounds time-to-headers. After a 200, the body
	// has no wall-clock cap. The idle watchdog below, a stop, and an earlier
	// host deadline still abort it.
	streamCtx, cancelStream, markHeaders, headerDeadline := llm.StreamingRequestContext(reqCtx)
	defer cancelStream()
	req, data, endpoint, err := llm.NewResponsesAPIRequest(streamCtx, cfg, messages, llm.ResponsesAPIRequestOptions{
		Stream: true,
		Tools:  tools,
	})
	if err != nil {
		return nil, err
	}
	if metrics != nil {
		metrics.RequestBuildNanos += time.Since(requestBuildStartedAt).Nanoseconds()
	}
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM Stream] POST %s model=%s configured_model=%s wire_api=responses %s", endpoint, upstreamModel, cfg.Model, llm.RequestTraceLogFields(reqCtx))

	httpDoStartedAt := time.Now()
	resp, err := llm.DoWithGzipFallback(httpClient, req, data)
	if metrics != nil {
		metrics.HTTPDoNanos += time.Since(httpDoStartedAt).Nanoseconds()
	}
	if err != nil {
		return nil, fmt.Errorf("[%s] %w", endpoint, llm.NormalizeStreamSetupError(headerDeadline, err))
	}
	defer resp.Body.Close()

	// -----------------------------------------------------------------------
	// HTTP error handling
	// -----------------------------------------------------------------------
	if resp.StatusCode == http.StatusNotFound {
		body, _ := readResponsesBodyWithLiveness(resp.Body, 1024)
		return nil, fmt.Errorf("HTTP 404 (endpoint=%s, model=%s, wire_api=responses, body_len=%d)", endpoint, upstreamModel, len(body))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden {
		body, _ := readResponsesBodyWithLiveness(resp.Body, 4096)
		return nil, fmt.Errorf("%s", classifyResponsesAPIHTTPError(resp.StatusCode, body, endpoint, upstreamModel, cfg.ProviderName))
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := readResponsesBodyWithLiveness(resp.Body, 4096)
		return nil, fmt.Errorf("%s", classifyResponsesAPIHTTPError(resp.StatusCode, body, endpoint, upstreamModel, cfg.ProviderName))
	}
	// A non-200 stays on the route deadline. A JSON compatibility body is
	// also not a token stream, so it stays on the route deadline until the
	// body has been read. Only a live SSE stream releases it at headers.
	// Losing this claim means that deadline already canceled the live body.
	jsonCompatResponse := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json")
	if !jsonCompatResponse && !markHeaders() {
		return nil, fmt.Errorf("[%s] %w", endpoint, context.DeadlineExceeded)
	}

	// -----------------------------------------------------------------------
	// Token stream filters (same chain as OpenAI path)
	// -----------------------------------------------------------------------
	var filteredBufResp strings.Builder
	filteredOnTokenResp := func(delta string) {
		filteredBufResp.WriteString(delta)
		if onToken != nil {
			onToken(delta)
		}
	}
	rpfResp := newRolePrefixStreamFilter(filteredOnTokenResp)
	repfResp := newRepetitionFilter(rpfResp.Write)
	tcf := newToolCallFilter(repfResp.Write)
	// Visible lane order: think/details filter -> inline-think divert ->
	// function-call tag filter -> protocol-token filter -> periodic guard ->
	// tool-call filter. The function-call filter must see
	// <|FunctionCallBegin|>...<|FunctionCallEnd|> before the protocol filter
	// removes reserved wire tokens, or a legitimate tool call block would be
	// stripped as protocol vocabulary and its payload would leak as prose.
	// The token filter still spans event boundaries for tokens split across
	// deltas, and the guard sees the post-filter visible text.
	rawContentGuardResp := llm.NewStreamDegenerationGuard()
	contentGuardResp := llm.NewStreamDegenerationGuard()
	tcfWriteResp := tcf.Callback()
	contentFilteredResp := func(delta string) {
		if delta == "" || contentGuardResp.Halted() {
			return
		}
		if contentGuardResp.Observe(delta) {
			log.Printf("[LLM Stream Responses] degenerate repetition halted (lane=content period=%d)", contentGuardResp.PeriodRunes())
			return
		}
		tcfWriteResp(delta)
	}
	visibleProtocolResp, flushContentProtocolResp := llm.FilterModelProtocolTokens(contentFilteredResp)
	fcf := newFuncCallFilter(visibleProtocolResp)
	// Close the body when reasoning collapses. The detached stream context
	// stays up, so this halt is not reported as the caller's cancel.
	reasoningDisplayResp := newReasoningDisplayStream(onToken, func() { _ = resp.Body.Close() })
	inlineVisible, flushInlineThink := llm.DivertInlineThinkTags(fcf.Callback(), reasoningDisplayResp.ThinkCallback())
	tf := newThinkFilterWithReasoning(inlineVisible, reasoningDisplayResp.ThinkCallback())

	// -----------------------------------------------------------------------
	// Accumulators
	// -----------------------------------------------------------------------
	var contentBuf strings.Builder
	var reasoningBuf strings.Builder
	itemAccums := make(map[int]*responsesItemAccum)
	var finishReason string
	var usage *llm.Usage
	// streamErr is set by terminal in-stream error events so the post-loop
	// path can still return the partially accumulated content/reasoning
	// alongside the error instead of dropping it.
	var streamErr error
	reasoningGuardResp := llm.NewStreamDegenerationGuard()
	// emitReasoningResp forwards one already-accumulated reasoning chunk.
	// The caller appends to reasoningBuf first (or appendResponsesReasoningSummary
	// does); the guard sees the raw lane so its period matches reasoningBuf.
	emitReasoningResp := func(delta string) bool {
		if delta == "" {
			return false
		}
		if reasoningGuardResp.Observe(delta) {
			log.Printf("[LLM Stream Responses] degenerate repetition halted (lane=reasoning period=%d)", reasoningGuardResp.PeriodRunes())
			return true
		}
		reasoningDisplayResp.Write(delta)
		return reasoningDisplayResp.Halted()
	}

	// Declared before the JSON compatibility branch so its final goto postLoop
	// does not jump over variable declarations that postLoop reads.
	var (
		scanner               *bufio.Scanner
		idleFor               time.Duration
		idleTimer             *time.Timer
		lastSSEActivity       atomic.Int64
		sseTimedOut           atomic.Bool
		watchdogDone          chan struct{}
		firstSSEWaitStartedAt time.Time
	)

	// A few compatible providers accept stream=true but answer with a regular
	// JSON Response object. Reading it as SSE yields an empty successful
	// answer, so parse it under the same liveness bounds and feed it through
	// the same filter chain instead.
	if jsonCompatResponse {
		raw, readErr := readResponsesBodyWithLiveness(resp.Body, 256*1024)
		if readErr != nil {
			// A route deadline that fires while the JSON body is still being
			// read cancels the detached request context; map it back to
			// DeadlineExceeded so retry classification sees a timeout, not a
			// user stop.
			readErr = llm.NormalizeStreamSetupError(headerDeadline, readErr)
			if metrics != nil && llm.IsTieredStreamTimeoutError(readErr) {
				metrics.IdleTimeoutCount++
				metrics.IdleTimeoutAfterToken = !metrics.FirstTokenAt.IsZero()
			}
			return nil, fmt.Errorf("[%s] %w", endpoint, readErr)
		}
		// The compatibility body is complete; release the owned route
		// deadline before the local parse/filter path.
		markHeaders()
		parsed, parseErr := llm.ParseNonStreamResponsesAPIBody(raw)
		if parsed == nil || len(parsed.Choices) == 0 {
			if parseErr != nil {
				return nil, parseErr
			}
			return nil, fmt.Errorf("[%s] parse responses JSON response: missing choices", endpoint)
		}
		choice := parsed.Choices[0]
		msg := choice.Message
		reasoningHalted := false
		if msg.ReasoningContent != "" {
			if emitted := appendResponsesReasoningSummary(&reasoningBuf, msg.ReasoningContent); emitted != "" {
				reasoningHalted = emitReasoningResp(emitted)
			}
		}
		if !reasoningHalted && msg.Content != "" {
			contentBuf.WriteString(msg.Content)
			tf.Write(msg.Content)
		}
		for i, call := range msg.ToolCalls {
			acc := &responsesItemAccum{
				itemType: "function_call",
				callID:   call.ID,
				name:     call.Function.Name,
			}
			acc.args.WriteString(call.Function.Arguments)
			itemAccums[i] = acc
		}
		finishReason = choice.FinishReason
		usage = parsed.Usage
		streamErr = parseErr
		goto postLoop
	}

	// -----------------------------------------------------------------------
	// SSE idle timeout watchdog (same 60s first-byte/idle bound as the
	// corelib streams). A live stream is bounded by progress, not wall-clock
	// duration: it ends when the model finishes, the idle watchdog fires, or
	// the caller cancels. Idle means no body bytes. A comment heartbeat is ": ping\n" with no
	// blank line, so it never completes an SSE event: openai-go dispatches
	// that empty event and fails json.Unmarshal. Resetting only when Scan
	// returns would treat a live heartbeat as silence.
	// -----------------------------------------------------------------------
	idleFor = responsesSSEIdleTimeout
	lastSSEActivity.Store(time.Now().UnixNano())
	idleTimer = time.NewTimer(idleFor)
	defer idleTimer.Stop()
	watchdogDone = make(chan struct{})
	go func() {
		for {
			select {
			case <-idleTimer.C:
				// A body byte that arrived at the same instant as the timer
				// ticked must not cut a live stream: re-check the last body
				// activity before declaring silence. The watchdog owns the
				// timer so no Reset races an in-flight tick.
				last := time.Unix(0, lastSSEActivity.Load())
				if remaining := idleFor - time.Since(last); remaining > 0 {
					idleTimer.Reset(remaining)
					continue
				}
				sseTimedOut.Store(true)
				if metrics != nil {
					metrics.IdleTimeoutAfterToken = !metrics.FirstTokenAt.IsZero()
				}
				log.Printf("[LLM Stream] Responses API SSE idle timeout (%v) — aborting stalled request", idleFor)
				resp.Body.Close()
				return
			case <-watchdogDone:
				return
			case <-streamCtx.Done():
				return
			}
		}
	}()
	defer close(watchdogDone)

	scanner = bufio.NewScanner(sseActivityReader{r: resp.Body, onByte: func() {
		lastSSEActivity.Store(time.Now().UnixNano())
	}})
	scanner.Split(scanResponsesSSEEvent)
	scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)

	// -----------------------------------------------------------------------
	// SSE event loop — Responses API uses named events (event: + data: pairs).
	// Scan complete SSE events rather than individual lines: data may legally
	// span several lines, and some compatible gateways omit event: and put the
	// type in the JSON payload instead.
	// -----------------------------------------------------------------------
	firstSSEWaitStartedAt = time.Now()

	for scanner.Scan() {
		lastSSEActivity.Store(time.Now().UnixNano())
		evtType, payload, ok := parseResponsesSSEEvent(scanner.Text())
		if !ok {
			continue
		}
		if metrics != nil && metrics.FirstSSEWaitNanos == 0 {
			metrics.FirstSSEWaitNanos = time.Since(firstSSEWaitStartedAt).Nanoseconds()
		}
		if payload == "[DONE]" {
			break
		}

		switch normalizeResponsesEventType(evtType) {
		case responsesEventOutputItemAdded:
			var added struct {
				OutputIndex int                    `json:"output_index"`
				Item        map[string]interface{} `json:"item"`
			}
			if json.Unmarshal([]byte(payload), &added) != nil {
				continue
			}
			acc := &responsesItemAccum{}
			if t, _ := added.Item["type"].(string); t != "" {
				acc.itemType = t
			}
			if normalizeResponsesOutputItemKind(acc.itemType) == responsesOutputItemFunctionCall {
				if cid, _ := added.Item["call_id"].(string); cid != "" {
					acc.callID = cid
				}
				if n, _ := added.Item["name"].(string); n != "" {
					acc.name = n
				}
			}
			itemAccums[added.OutputIndex] = acc

		case responsesEventOutputTextDelta:
			var td struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal([]byte(payload), &td) != nil {
				continue
			}
			if td.Delta != "" {
				contentBuf.WriteString(td.Delta)
				// Observe the raw delta before think/protocol filters: a loop
				// made only of reserved protocol tokens leaves no visible
				// text for the post-filter guard to see, yet still burns the
				// provider output budget.
				if rawContentGuardResp.Observe(td.Delta) {
					log.Printf("[LLM Stream Responses] degenerate repetition halted (lane=content-raw period=%d)", rawContentGuardResp.PeriodRunes())
					goto postLoop
				}
				tf.Write(td.Delta)
				// Early-terminate when the periodic guard or a token filter
				// detected degeneration; the post-loop trims the assembled
				// buffers and closes the upstream body.
				if contentGuardResp.Halted() {
					goto postLoop
				}
				if repfResp.Halted() || rpfResp.Halted() {
					finishReason = "stop"
					goto postLoop
				}
			}

		case responsesEventReasoningSummaryTextDelta, responsesEventReasoningTextDelta, responsesEventReasoningContentDelta, responsesEventReasoningDelta:
			var rd struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal([]byte(payload), &rd) != nil {
				continue
			}
			if rd.Delta != "" {
				reasoningBuf.WriteString(rd.Delta)
				if emitReasoningResp(rd.Delta) {
					goto postLoop
				}
			}

		case responsesEventReasoningSummaryPartAdded:
			// Some compatible providers send the whole summary for a part in
			// one shot instead of streaming reasoning_summary_text.delta
			// events. appendResponsesReasoningSummary deduplicates against any
			// already-streamed deltas for the same summary.
			var sp struct {
				Part struct {
					Text string `json:"text"`
				} `json:"part"`
			}
			if json.Unmarshal([]byte(payload), &sp) == nil {
				if emitted := appendResponsesReasoningSummary(&reasoningBuf, sp.Part.Text); emitted != "" {
					if emitReasoningResp(emitted) {
						goto postLoop
					}
				}
			}

		case responsesEventFunctionCallArgumentsDelta:
			var ad struct {
				Delta       string `json:"delta"`
				OutputIndex int    `json:"output_index"`
			}
			if json.Unmarshal([]byte(payload), &ad) != nil {
				continue
			}
			acc := itemAccums[ad.OutputIndex]
			if acc == nil {
				continue
			}
			if ad.Delta != "" {
				acc.args.WriteString(ad.Delta)
				if acc.args.Len() > guiMaxToolArgumentsBytes {
					toolName := acc.name
					if toolName == "" {
						toolName = fmt.Sprintf("function_call_%d", ad.OutputIndex)
					}
					// Keep the partial response so already-accumulated
					// content/reasoning is not lost with the error.
					streamErr = fmt.Errorf("tool arguments too large for %s: %d bytes exceeds limit %d", toolName, acc.args.Len(), guiMaxToolArgumentsBytes)
					goto postLoop
				}
			}

		case responsesEventFunctionCallArgumentsDone:
			var done struct {
				Arguments   string `json:"arguments"`
				OutputIndex int    `json:"output_index"`
			}
			if json.Unmarshal([]byte(payload), &done) != nil {
				continue
			}
			acc := itemAccums[done.OutputIndex]
			if acc != nil && done.Arguments != "" {
				// Authoritative final value — replace accumulated deltas.
				acc.args.Reset()
				acc.args.WriteString(done.Arguments)
			}

		case responsesEventOutputItemDone:
			// Some compatible Responses endpoints send a final reasoning item
			// but no reasoning delta events. Use its display-safe summary as a
			// fallback, without duplicating a streamed summary.
			var done struct {
				Item responsesAPIReasoningOutputItem `json:"item"`
			}
			if json.Unmarshal([]byte(payload), &done) == nil {
				if emitted := appendResponsesReasoningSummary(&reasoningBuf, done.Item.DisplaySummary()); emitted != "" {
					if emitReasoningResp(emitted) {
						goto postLoop
					}
				}
			}

		case responsesEventCompleted:
			// status failed inside a completed frame is the provider denial,
			// not a finished answer. Text already streamed stays accumulated.
			if llm.ResponsesStatusFailed(payload) {
				streamErr = llm.ResponsesStreamEventError(payload)
				goto postLoop
			}
			if eventUsage := llm.ExtractResponsesAPIUsageFromEventPayload([]byte(payload)); eventUsage != nil {
				usage = eventUsage
			}
			for _, summary := range responsesCompletedReasoningSummaries([]byte(payload)) {
				if emitted := appendResponsesReasoningSummary(&reasoningBuf, summary); emitted != "" {
					if emitReasoningResp(emitted) {
						goto postLoop
					}
				}
			}
			log.Printf("[LLM Stream Responses] response.completed received; closing SSE stream without waiting for trailing DONE")
			goto postLoop

		case responsesEventFailed, responsesEventError:
			// Official error events put message and code on the frame itself.
			// response.failed nests them, and the code may be a number. A
			// failed unmarshal used to skip the event and look like success.
			// The shared text is what the coding and desktop retries recognize.
			// Already-accumulated content and reasoning stay on the response.
			streamErr = llm.ResponsesStreamEventError(payload)
			goto postLoop

		case responsesEventIncomplete:
			// Return whatever partial content we have with finish reason "length".
			finishReason = "length"
			// Stream is done after incomplete event.
			goto postLoop
		}
	}

postLoop:
	// -----------------------------------------------------------------------
	// Post-loop error checks
	// -----------------------------------------------------------------------
	if scanner != nil {
		if err := scanner.Err(); err != nil {
			// A clean end is scanner.Err() == nil. A reset or a cut after the
			// first event used to fall through with streamErr still nil, so the
			// partial was returned as a completed answer.
			readErr := fmt.Errorf("SSE stream read error: %w", err)
			if sseTimedOut.Load() {
				if metrics != nil {
					metrics.IdleTimeoutCount++
				}
				readErr = fmt.Errorf("SSE stream idle timeout (%v): no data received from %s", idleFor, endpoint)
			}
			if len(itemAccums) == 0 && contentBuf.Len() == 0 && reasoningBuf.Len() == 0 {
				return nil, readErr
			}
			if streamErr == nil {
				streamErr = readErr
			}
		}
	}
	if sseTimedOut.Load() && contentBuf.Len() == 0 && reasoningBuf.Len() == 0 && len(itemAccums) == 0 {
		if metrics != nil {
			metrics.IdleTimeoutCount++
		}
		return nil, fmt.Errorf("SSE stream idle timeout (%v): no data received from %s", idleFor, endpoint)
	}

	// -----------------------------------------------------------------------
	// Flush filters and build final response
	// -----------------------------------------------------------------------
	tf.Flush()
	flushInlineThink()
	reasoningDisplayResp.Flush()
	fcf.Flush()
	flushContentProtocolResp()
	tcf.Flush()
	repfResp.Flush()
	rpfResp.Flush()
	if repfResp.Halted() {
		log.Printf("[LLM Stream Responses] repetition filter halted: suppressed %d runes", repfResp.SuppressedRunes())
	}
	if rpfResp.Halted() {
		log.Printf("[LLM Stream Responses] role prefix filter halted: suppressed %d runes", rpfResp.SuppressedRunes())
	}

	visibleRaw, peeledRaw := sealStreamedVisible(contentBuf.String())
	filtered := filteredBufResp.String()
	visibleFiltered, peeledFiltered := sealStreamedVisible(filtered)
	// The filtered buffer is what the user saw, so it wins. Only the branch
	// that survives is stripped: the other one used to pay for a full regex
	// pass over the whole answer before being thrown away.
	content := ""
	if filtered != "" {
		content = stripXMLToolCalls(visibleFiltered)
	} else {
		content = stripXMLToolCalls(stripFunctionCalls(visibleRaw))
	}
	// A raw content guard can halt on a period that includes inline <think>
	// tags, which differs from the lane period after peeling. Only when that
	// halt is proven, trim each assembled lane's own repeated suffix too.
	rawHaltedResp := rawContentGuardResp.Halted()
	cleanFinalResp := func(s string) string {
		s = cleanGUIFinalStreamText(s)
		if rawHaltedResp {
			s = llm.TrimStreamDegenerationLooseText(s)
		}
		return s
	}
	content = cleanFinalResp(content)
	channel := cleanFinalResp(stripRolePrefixReasoningForDisplay(reasoningBuf.String()))
	reasoning := mergeSealedReasoning(channel, peeledRaw)
	reasoning = mergeSealedReasoning(reasoning, peeledFiltered)
	reasoning = cleanFinalResp(reasoning)
	msg := llm.Message{
		Role:             "assistant",
		Content:          content,
		ReasoningContent: reasoning,
		ReasoningChannel: channel,
		ThinkParked:      thinkPeelParked(peeledRaw, peeledFiltered),
	}

	// Build tool calls from function_call accumulators (ordered by index).
	if len(itemAccums) > 0 {
		maxIdx := 0
		for idx := range itemAccums {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		for i := 0; i <= maxIdx; i++ {
			acc, ok := itemAccums[i]
			if !ok || normalizeResponsesOutputItemKind(acc.itemType) != responsesOutputItemFunctionCall {
				continue
			}
			msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{
				ID:   acc.callID,
				Type: "function",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{
					Name:      acc.name,
					Arguments: acc.args.String(),
				},
			})
		}
	}

	// Fallback: parse tool calls emitted in content by compatible providers.
	if len(msg.ToolCalls) == 0 {
		if xmlCalls, malformed := parseXMLContentToolCallsDetailed(contentBuf.String()); len(xmlCalls) > 0 {
			msg.ToolCalls = append(msg.ToolCalls, xmlCalls...)
			msg.Content = ""
			finishReason = "tool_calls"
		} else if malformed {
			msg.Content = llm.MalformedContentToolCallErrorMsg
			finishReason = "stop"
		}
	}

	if finishReason == "" {
		if len(msg.ToolCalls) > 0 {
			finishReason = "tool_calls"
		} else {
			finishReason = "stop"
		}
	}

	// Detect and filter truncated tool calls caused by output token limit.
	finishReason, truncatedTools, truncatedToolArgs := filterTruncatedToolCalls(&msg, finishReason)
	// The reasoning channel only becomes the reply when the stream finished.
	// A broken stream must not dress its scratchpad up as the answer: the
	// user gets the error, and the partial thinking stays in the panel.
	if streamErr == nil {
		msg.Content = promoteParkedAnswer(msg.Content, channel, channel, msg.ToolCalls, msg.ThinkParked)
	}

	out := &llm.Response{
		Choices: []llm.Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedToolArgs}},
		Usage:   usage,
	}
	if recovered, ok := responsesReasoningStutterOutcome(out, reqCtx.Err(), reasoningDisplayResp.Halted()); ok {
		log.Printf("[LLM Stream Responses] reasoning stutter halted the completion")
		return recovered, nil
	}
	return out, streamErr
}
