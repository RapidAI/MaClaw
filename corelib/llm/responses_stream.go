package llm

// Streaming support for the OpenAI Responses API.  The Responses API uses
// named SSE events (rather than chat-completions' choices[].delta format), so
// it lives beside the non-streaming Responses parser instead of the chat
// stream implementation.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// responsesStreamMaxEventBytes bounds one SSE event. It must not be sized to a
// single tool call: response.completed carries every output item of the turn,
// each with its full argument string, in one event. Several calls at the
// MaxToolArgumentsBytes cap (180 KiB) plus reasoning text pass 256 KiB, and
// bufio.Scanner then fails the whole turn with "token too long". Google's
// stream reader already allows 4 MiB for the same reason. 4 MiB covers about
// twenty max-sized calls in one snapshot; a larger event is not scanned into
// one token. The split function emits every complete event already in the
// buffer before it reports that limit, so a later oversized event cannot
// erase them. The oversized frame itself is skipped, not the rest of the
// stream: a zero advance on a full buffer is ErrTooLong and drops every
// event still waiting behind that frame. A skipped frame is a truncated
// turn, not a failed one: pairing the prefix with an error makes the agent
// loop drop the calls it just kept. Tests shrink this before the scanner
// is created.
var responsesStreamMaxEventBytes = 4 << 20

var responsesResponseKeyBytes = []byte(`"response"`)

type responsesCompletedEnvelope struct {
	Status   string               `json:"status"`
	Usage    *Usage               `json:"usage,omitempty"`
	Response responsesAPIResponse `json:"response"`
}
type responsesStreamItem struct {
	itemType string
	itemID   string
	callID   string
	name     string
	args     strings.Builder
}

// DoResponsesAPIRequestStream sends a streaming Responses API request. Text
// and display-safe reasoning summaries are delivered separately so callers
// can render reasoning while the turn is still active.  Providers must never
// expose private chain-of-thought through this API; only the summaries they
// explicitly emit are forwarded. Inline <think> blocks inside output text are
// the same leak: they are peeled into the reasoning callback, matching the
// chat-completions stream, so the answer bubble never shows the raw thought.
func DoResponsesAPIRequestStream(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onText TokenCallback,
	onReasoning TokenCallback,
) (*Response, error) {
	return DoResponsesAPIRequestStreamWithOptions(ctx, cfg, messages, tools, client, onText, onReasoning, ResponsesAPIRequestOptions{Stream: true, Tools: tools})
}

// DoResponsesAPIRequestStreamWithOptions preserves owner-selected invocation
// controls at the same final serialization path as the non-streaming builder.
func DoResponsesAPIRequestStreamWithOptions(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	onText TokenCallback,
	onReasoning TokenCallback,
	opts ResponsesAPIRequestOptions,
) (*Response, error) {
	client = HTTPClientForRequestContext(ctx, client)
	opts.Stream = true
	opts.Tools = tools
	// The route deadline still bounds time-to-headers. Once an event stream
	// starts, it has no wall-clock cap. Idle silence, a stop, and an earlier
	// host deadline still abort it. A JSON body is not a token stream and is
	// read under the same first-byte/idle liveness tiers instead of a
	// wall-clock cap.
	// Bound only the wait for response headers when the caller has no deadline
	// of its own; the owned route deadline is dropped once headers arrive so a
	// live stream has no wall-clock cap.
	routeCtx, cancelRoute := StreamRouteContext(ctx, time.Duration(cfg.EffectiveTimeoutSec())*time.Second)
	defer cancelRoute()
	reqCtx, cancelReq, markHeaders, headerDeadline := streamingRequestContext(routeCtx)
	defer cancelReq()
	req, data, endpoint, err := NewResponsesAPIRequest(reqCtx, cfg, messages, opts)
	if err != nil {
		return nil, err
	}

	resp, err := DoWithGzipFallback(client, req, data)
	if err != nil {
		return nil, normalizeStreamSetupError(headerDeadline, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := readAllWithStreamLiveness(resp.Body, 256*1024)
		return nil, &HTTPStatusError{StatusCode: resp.StatusCode, Body: append([]byte(nil), body...)}
	}

	// A few compatible providers accept stream=true but still return a regular
	// Response object. Preserve compatibility and surface its safe summary.
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		raw, readErr := readAllWithStreamLiveness(resp.Body, 256*1024)
		if readErr != nil {
			return nil, normalizeStreamSetupError(headerDeadline, readErr)
		}
		parsed, parseErr := ParseNonStreamResponsesAPIBody(raw)
		if parseErr == nil && len(parsed.Choices) > 0 {
			// A provider that ignores stream=true still returns one complete
			// body; apply the shared final degeneration floor so a repeated
			// loop cannot replay as the answer or reasoning.
			for i := range parsed.Choices {
				msg := &parsed.Choices[i].Message
				msg.Content = CleanStreamDegenerationText(msg.Content)
				msg.ReasoningContent = CleanStreamDegenerationText(msg.ReasoningContent)
				msg.ReasoningChannel = CleanStreamDegenerationText(msg.ReasoningChannel)
			}
			msg := parsed.Choices[0].Message
			if msg.ReasoningContent != "" && onReasoning != nil {
				onReasoning(msg.ReasoningContent)
			}
			if msg.Content != "" && onText != nil {
				onText(msg.Content)
			}
		}
		return parsed, parseErr
	}
	// Losing the claim means the route timer already canceled this request.
	if !markHeaders() {
		return nil, context.DeadlineExceeded
	}
	idleBody := NewTieredStreamTimeoutReader(resp.Body, DefaultTieredStreamTimeouts())
	defer idleBody.Close()

	var textBuf strings.Builder
	var visibleBuf strings.Builder
	var reasoningBuf strings.Builder
	var taggedReasoningBuf strings.Builder
	items := make(map[int]*responsesStreamItem)
	var usage *Usage
	finishReason := ""
	// Responses stream events carry the provider-issued response object inside
	// their lifecycle envelope. Keep that ID on the assembled internal response
	// just as ParseNonStreamResponsesAPIBody does. It is provider evidence, not
	// a locally generated request/loop identifier; callers that need stronger
	// correlation still have to validate their transport lifecycle separately.
	responseID := ""
	seenEvent := false

	var contentTokenFilter, reasoningTokenFilter *modelProtocolTokenStreamFilter
	visibleTextOut := onText
	if onText != nil {
		contentTokenFilter = newModelProtocolTokenStreamFilter(onText)
		visibleTextOut = contentTokenFilter.Write
	}
	reasoningTextOut := onReasoning
	if onReasoning != nil {
		reasoningTokenFilter = newModelProtocolTokenStreamFilter(onReasoning)
		reasoningTextOut = reasoningTokenFilter.Write
	}
	contentDegeneration := newStreamDegenerationGuard()
	reasoningDegeneration := newStreamDegenerationGuard()
	// The visible/reasoning guards run after the inline <think> splitter. A
	// loop made only of <think> tags is swallowed by that splitter and never
	// reaches either lane, so the raw output_text delta gets its own guard and
	// halts the upstream read before it can spend the output budget.
	rawContentDegeneration := newStreamDegenerationGuard()
	degenerationHalted := false
	haltRawContentDegeneration := func() {
		if degenerationHalted {
			return
		}
		period := rawContentDegeneration.PeriodRunes()
		trimStreamDegenerationSuffix(&visibleBuf, period)
		trimStreamDegenerationSuffix(&taggedReasoningBuf, period)
		trimStreamDegenerationSuffix(&reasoningBuf, period)
		degenerationHalted = true
		log.Printf("[LLM-stream] degenerate repetition halted (lane=content-raw period=%d)", period)
	}
	emitReasoningSummary := func(summary string) {
		if degenerationHalted {
			return
		}
		delta := appendResponsesStreamReasoning(&reasoningBuf, summary)
		if delta == "" {
			return
		}
		if reasoningDegeneration.Observe(delta) {
			trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
			degenerationHalted = true
			log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
			return
		}
		if reasoningTextOut != nil {
			reasoningTextOut(delta)
		}
	}
	emitReasoningDelta := func(delta string) {
		if delta == "" || degenerationHalted {
			return
		}
		reasoningBuf.WriteString(delta)
		if reasoningDegeneration.Observe(delta) {
			trimStreamDegenerationSuffix(&reasoningBuf, reasoningDegeneration.PeriodRunes())
			degenerationHalted = true
			log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
			return
		}
		if reasoningTextOut != nil {
			reasoningTextOut(delta)
		}
	}
	// textBuf keeps the raw snapshot so a later done/completed frame can
	// dedupe against what already streamed. visibleBuf is what callers see:
	// <think> blocks are reasoning, not answer text. Leading whitespace is
	// dropped only on the answer that follows a think block, so a normal
	// first delta keeps the spaces the model sent. Official reasoning
	// summaries call emitReasoningDelta directly and do not set this flag.
	trimLeadingVisible := false
	thinkSplit := newOpenAIThinkTagStreamFilter(func(delta string) {
		if delta == "" || degenerationHalted {
			return
		}
		if trimLeadingVisible && visibleBuf.Len() == 0 {
			delta = strings.TrimLeft(delta, " \t\r\n")
			if delta == "" {
				return
			}
		}
		visibleBuf.WriteString(delta)
		if contentDegeneration.Observe(delta) {
			trimStreamDegenerationSuffix(&visibleBuf, contentDegeneration.PeriodRunes())
			degenerationHalted = true
			log.Printf("[LLM-stream] degenerate repetition halted (lane=content period=%d)", contentDegeneration.PeriodRunes())
			return
		}
		if visibleTextOut != nil {
			visibleTextOut(delta)
		}
	}, func(delta string) {
		trimLeadingVisible = true
		if delta == "" || degenerationHalted {
			return
		}
		// Official summaries stay in reasoningBuf. A think peel is a separate
		// lane so an empty answer can promote the channel without the scratchpad.
		taggedReasoningBuf.WriteString(delta)
		if reasoningDegeneration.Observe(delta) {
			trimStreamDegenerationSuffix(&taggedReasoningBuf, reasoningDegeneration.PeriodRunes())
			degenerationHalted = true
			log.Printf("[LLM-stream] degenerate repetition halted (lane=reasoning period=%d)", reasoningDegeneration.PeriodRunes())
			return
		}
		if reasoningTextOut != nil {
			reasoningTextOut(delta)
		}
	})
	finishResponsesStream := func() *Response {
		thinkSplit.Flush()
		if contentTokenFilter != nil {
			contentTokenFilter.Flush()
		}
		if reasoningTokenFilter != nil {
			reasoningTokenFilter.Flush()
		}
		// The raw content guard can halt on a period that includes inline
		// <think> tags; that period does not divide the lane it peeled into.
		// With a halt already proven, trim each assembled lane's own repeated
		// suffix so the final response keeps one unit instead of the loop tail.
		if rawContentDegeneration.Halted() {
			trimDegenerateSuffixLoose(&visibleBuf)
			trimDegenerateSuffixLoose(&taggedReasoningBuf)
		}
		if degenerationHalted && finishReason == "" {
			finishReason = "stop"
		}
		return responsesStreamPartialResponse(responseID, visibleBuf.String(), reasoningBuf.String(), taggedReasoningBuf.String(), items, usage, finishReason)
	}
	emitTextSummary := func(text string) {
		if degenerationHalted {
			return
		}
		delta := appendResponsesStreamText(&textBuf, text)
		if delta != "" {
			if rawContentDegeneration.Observe(delta) {
				haltRawContentDegeneration()
				return
			}
			thinkSplit.Write(delta)
		}
	}

	scanner := bufio.NewScanner(idleBody)
	scanner.Split(newResponsesStreamSplitter())
	// One byte past the event window so a full buffer still reaches the
	// splitter. At equality Scanner returns ErrTooLong before skipOversized.
	scanner.Buffer(make([]byte, 0, 64*1024), responsesStreamMaxEventBytes+1)
	var oversizedEvent error
	for scanner.Scan() {
		eventType, payload, ok := parseResponsesAPIStreamEvent(scanner.Text())
		if !ok {
			continue
		}
		if eventType == responsesStreamEventTooLarge {
			// The split function already returned every complete event before
			// this frame and will keep scanning after it. One frame that
			// cannot fit is a cut, not a transport failure, and it does not
			// end the stream: the next event may be the closed tool call.
			// Returning the prefix with an error makes the agent loop discard
			// the calls this scan just kept. A stream that never delivered an
			// event still fails below.
			oversizedEvent = fmt.Errorf("Responses API SSE event exceeds %d bytes", responsesStreamMaxEventBytes)
			continue
		}
		seenEvent = true
		if payload == "[DONE]" {
			break
		}
		payloadBytes := []byte(payload)
		if eventResponseID := responsesStreamResponseIDBytes(payloadBytes); eventResponseID != "" {
			if responseID == "" {
				responseID = eventResponseID
			} else if responseID != eventResponseID {
				// One SSE request must not silently merge two provider response
				// identities. Returning an error is safer than binding tool calls
				// from an ambiguous wire stream to either response.
				return nil, fmt.Errorf("Responses API stream response ID changed: %q -> %q", responseID, eventResponseID)
			}
		}

		trimmedEventType := strings.TrimSpace(eventType)
		switch trimmedEventType {
		case "response.output_item.added":
			var added struct {
				OutputIndex *int   `json:"output_index"`
				ItemID      string `json:"item_id"`
				Item        struct {
					Type      string `json:"type"`
					ID        string `json:"id"`
					CallID    string `json:"call_id"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"item"`
			}
			if json.Unmarshal(payloadBytes, &added) != nil {
				continue
			}
			item := &responsesStreamItem{
				itemType: added.Item.Type,
				itemID:   firstResponsesStreamText(added.ItemID, added.Item.ID),
				callID:   added.Item.CallID,
				name:     added.Item.Name,
			}
			if added.Item.Arguments != "" {
				if len(added.Item.Arguments) > MaxToolArgumentsBytes {
					return finishResponsesStream(), responsesStreamToolArgumentsTooLarge(item.name, len(added.Item.Arguments))
				}
				item.args.WriteString(added.Item.Arguments)
			}
			// A later added event can reuse output_index 0 when the provider
			// omitted it. Do not write that name onto the neighbour that
			// already lives at 0 unless the item id says they are the same call.
			outIdx := 0
			indexPresent := added.OutputIndex != nil
			if indexPresent {
				outIdx = *added.OutputIndex
			}
			placeResponsesStreamItem(items, outIdx, indexPresent, item)

		case "response.output_text.delta":
			var delta struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal(payloadBytes, &delta) == nil && delta.Delta != "" {
				textBuf.WriteString(delta.Delta)
				if rawContentDegeneration.Observe(delta.Delta) {
					haltRawContentDegeneration()
				} else {
					thinkSplit.Write(delta.Delta)
				}
			}
		case "response.output_text.done":
			var done struct {
				Text  string `json:"text"`
				Delta string `json:"delta"`
			}
			if json.Unmarshal(payloadBytes, &done) == nil {
				emitTextSummary(firstResponsesStreamText(done.Text, done.Delta))
			}

		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning_content.delta", "response.reasoning.delta":
			var delta struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal(payloadBytes, &delta) == nil {
				emitReasoningDelta(delta.Delta)
			}
		case "response.reasoning_summary_text.done", "response.reasoning_text.done", "response.reasoning_content.done", "response.reasoning.done":
			var done struct {
				Text  string `json:"text"`
				Delta string `json:"delta"`
			}
			if json.Unmarshal(payloadBytes, &done) == nil {
				emitReasoningSummary(firstResponsesStreamText(done.Text, done.Delta))
			}
		case "response.reasoning_summary_part.added":
			// Some providers deliver a whole summary part at once instead of
			// streaming deltas. Feed it through the same summary path; the
			// append helper dedupes against already-accumulated deltas.
			var added struct {
				Part struct {
					Text string `json:"text"`
				} `json:"part"`
			}
			if json.Unmarshal(payloadBytes, &added) == nil {
				emitReasoningSummary(added.Part.Text)
			}

		case "response.function_call_arguments.delta":
			var delta struct {
				Delta       string `json:"delta"`
				ItemID      string `json:"item_id"`
				OutputIndex *int   `json:"output_index"`
			}
			if json.Unmarshal(payloadBytes, &delta) != nil || delta.Delta == "" {
				continue
			}
			outIdx := 0
			indexPresent := delta.OutputIndex != nil
			if indexPresent {
				outIdx = *delta.OutputIndex
			}
			item := responsesStreamItemForEvent(items, outIdx, indexPresent, delta.ItemID)
			item.itemType = firstResponsesStreamText(item.itemType, "function_call")
			item.itemID = firstResponsesStreamText(item.itemID, delta.ItemID)
			item.args.WriteString(delta.Delta)
			if item.args.Len() > MaxToolArgumentsBytes {
				return finishResponsesStream(), fmt.Errorf("tool arguments too large for %s: %d bytes exceeds limit %d", item.name, item.args.Len(), MaxToolArgumentsBytes)
			}

		case "response.function_call_arguments.done":
			var done struct {
				Arguments   string `json:"arguments"`
				ItemID      string `json:"item_id"`
				OutputIndex *int   `json:"output_index"`
			}
			if json.Unmarshal(payloadBytes, &done) == nil && done.Arguments != "" {
				outIdx := 0
				indexPresent := done.OutputIndex != nil
				if indexPresent {
					outIdx = *done.OutputIndex
				}
				item := responsesStreamItemForEvent(items, outIdx, indexPresent, done.ItemID)
				item.itemType = firstResponsesStreamText(item.itemType, "function_call")
				item.itemID = firstResponsesStreamText(item.itemID, done.ItemID)
				if len(done.Arguments) > MaxToolArgumentsBytes {
					return finishResponsesStream(), responsesStreamToolArgumentsTooLarge(item.name, len(done.Arguments))
				}
				mergeResponsesStreamToolArguments(item, done.Arguments)
			}

		case "response.output_item.done":
			var done struct {
				OutputIndex *int                   `json:"output_index"`
				ItemID      string                 `json:"item_id"`
				Item        responsesAPIOutputItem `json:"item"`
			}
			if json.Unmarshal(payloadBytes, &done) == nil {
				emitReasoningSummary(responsesStreamDisplaySummary(done.Item))
				if done.Item.Type == "message" {
					emitTextSummary(responsesStreamMessageText(done.Item))
				}
				if done.Item.Type == "function_call" {
					outIdx := 0
					indexPresent := done.OutputIndex != nil
					if indexPresent {
						outIdx = *done.OutputIndex
					}
					itemID := firstResponsesStreamText(done.ItemID, done.Item.ID)
					item := responsesStreamItemForEvent(items, outIdx, indexPresent, itemID)
					item.itemType = firstResponsesStreamText(item.itemType, done.Item.Type)
					item.itemID = firstResponsesStreamText(item.itemID, itemID)
					item.callID = firstResponsesStreamText(item.callID, done.Item.CallID)
					item.name = firstResponsesStreamText(item.name, done.Item.Name)
					if done.Item.Arguments != "" {
						if len(done.Item.Arguments) > MaxToolArgumentsBytes {
							return finishResponsesStream(), responsesStreamToolArgumentsTooLarge(item.name, len(done.Item.Arguments))
						}
						mergeResponsesStreamToolArguments(item, done.Item.Arguments)
					}
				}
			}

		case "response.completed", "response.incomplete":
			// Parse the final snapshot once instead of unmarshaling the up-to-4MiB
			// payload separately for status, usage, reasoning, text, and tool calls.
			var completed responsesCompletedEnvelope
			completedOK := json.Unmarshal(payloadBytes, &completed) == nil
			// A gateway can label the final frame response.completed while
			// response.status is failed. That is the same denial as
			// response.failed. Do not fold its snapshot in: text that exists
			// only inside the failure object has not been shown, and copying
			// it would block the retry.
			if trimmedEventType == "response.completed" && completedOK && (strings.EqualFold(strings.TrimSpace(completed.Status), "failed") || strings.EqualFold(strings.TrimSpace(completed.Response.Status), "failed")) {
				return finishResponsesStream(), responsesStreamEventError(payload)
			}
			// Incomplete is the same final snapshot as completed, cut by the
			// output cap. Read its text before marking length; a body that
			// never sent deltas still has the partial program here.
			if trimmedEventType == "response.incomplete" {
				finishReason = "length"
			}
			if completedOK {
				if completed.Response.Usage != nil {
					usage = completed.Response.Usage
				} else if completed.Usage != nil {
					usage = completed.Usage
				}
				output := completed.Response.Output
				for _, item := range output {
					if summary := responsesStreamDisplaySummary(item); summary != "" {
						emitReasoningSummary(summary)
					}
				}
				for _, item := range output {
					if content := responsesStreamMessageText(item); content != "" {
						emitTextSummary(content)
					}
				}
				snapshot := responsesCompletedToolCallsFromOutput(output)
				for outputIndex, item := range snapshot {
					if item.args.Len() > MaxToolArgumentsBytes {
						return finishResponsesStream(), responsesStreamToolArgumentsTooLarge(item.name, item.args.Len())
					}
					outputIndex = responsesStreamSnapshotSlot(items, outputIndex, item, len(snapshot))
					items[outputIndex] = mergeResponsesStreamToolItem(items[outputIndex], item)
				}
				// A provider can send function_call_arguments.* without the matching
				// output_item.added. The delta path then had to create an item with
				// arguments but no name, and every such item reaches the loop as a
				// nameless tool call, which the loop drops as a broken batch. The
				// final snapshot still names them, so fill those names back in.
				backfillResponsesStreamToolNames(items, snapshot)
			}
			goto completed
		case "response.failed", "error":
			// Keep whatever text/reasoning/tool calls were accumulated before
			// the failure, mirroring the scanner read-error path below, so an
			// interrupted turn does not silently lose its reasoning trace.
			return finishResponsesStream(), responsesStreamEventError(payload)
		}
		if degenerationHalted {
			break
		}
	}

completed:
	if err := scanner.Err(); err != nil {
		if textBuf.Len() > 0 || reasoningBuf.Len() > 0 || len(items) > 0 {
			return finishResponsesStream(), fmt.Errorf("Responses API SSE stream read error: %w", err)
		}
		return nil, fmt.Errorf("Responses API SSE stream read error: %w", err)
	}
	if oversizedEvent != nil && !seenEvent {
		return nil, oversizedEvent
	}
	if oversizedEvent != nil && finishReason == "" && responsesStreamArgsCut(items) {
		// A frame was skipped. Mark length only when a call's arguments are
		// not a complete JSON object: filterStreamTruncatedToolCalls treats
		// every empty-argument call as truncated under length, and a call
		// that already closed must still execute. Events after the skipped
		// frame are already in this response.
		finishReason = "length"
	}
	if !seenEvent {
		return nil, fmt.Errorf("Responses API stream contained no SSE events from %s", endpoint)
	}

	return finishResponsesStream(), nil
}

func responsesStreamResponseID(payload string) string {
	return responsesStreamResponseIDBytes([]byte(payload))
}

func responsesStreamResponseIDBytes(payload []byte) string {
	// Delta frames (output_text.delta, reasoning*.delta, function_call_arguments.delta)
	// carry no "response" envelope; skip json.Unmarshal on those high-frequency events.
	if !bytes.Contains(payload, responsesResponseKeyBytes) {
		return ""
	}
	var event struct {
		Response struct {
			ID string `json:"id"`
		} `json:"response"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return ""
	}
	return strings.TrimSpace(event.Response.ID)
}

func responsesStreamPartialResponse(responseID, text, channel, tagged string, items map[int]*responsesStreamItem, usage *Usage, finishReason string) *Response {
	msg := Message{
		Role:             "assistant",
		Content:          CleanStreamDegenerationText(StripAllExtra(text)),
		ReasoningContent: CleanStreamDegenerationText(StripModelProtocolTokens(StripLeakedReasoningProtocol(mergeOpenAIReasoningText(channel, tagged)))),
	}
	noteInlineThinkPark(&msg, channel, tagged)
	indices := make([]int, 0, len(items))
	for index := range items {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		item := items[index]
		if strings.EqualFold(strings.TrimSpace(item.itemType), "function_call") {
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: item.callID, Type: "function", Function: ToolCallFunction{Name: item.name, Arguments: item.args.String()}})
		}
	}
	if finishReason == "" {
		finishReason = "stop"
		if len(msg.ToolCalls) > 0 {
			finishReason = "tool_calls"
		}
	}
	finishReason, truncatedTools, truncatedArgs := filterStreamTruncatedToolCalls(&msg, finishReason)
	return &Response{ResponseID: strings.TrimSpace(responseID), Choices: []Choice{{Message: msg, FinishReason: finishReason, TruncatedToolNames: truncatedTools, TruncatedToolArgs: truncatedArgs}}, Usage: usage}
}

func responsesStreamDisplaySummary(item responsesAPIOutputItem) string {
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
			if part.Text != "" {
				out.WriteString(part.Text)
			} else {
				out.WriteString(part.Content)
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func responsesStreamMessageText(item responsesAPIOutputItem) string {
	if !strings.EqualFold(strings.TrimSpace(item.Type), "message") {
		return ""
	}
	var out strings.Builder
	for _, part := range item.Content {
		switch part.Type {
		case "output_text", "text", "input_text":
			if part.Text != "" {
				out.WriteString(part.Text)
			} else {
				out.WriteString(part.Content)
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func responsesCompletedStreamReasoning(payload string) []string {
	var completed struct {
		Response struct {
			Output []responsesAPIOutputItem `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(payload), &completed) != nil {
		return nil
	}
	var summaries []string
	for _, item := range completed.Response.Output {
		if summary := responsesStreamDisplaySummary(item); summary != "" {
			summaries = append(summaries, summary)
		}
	}
	return summaries
}

func responsesCompletedStreamText(payload string) []string {
	text := make([]string, 0)
	for _, item := range responsesCompletedStreamOutput(payload) {
		if content := responsesStreamMessageText(item); content != "" {
			text = append(text, content)
		}
	}
	return text
}

func responsesCompletedStreamToolCalls(payload string) map[int]*responsesStreamItem {
	return responsesCompletedToolCallsFromOutput(responsesCompletedStreamOutput(payload))
}

func responsesCompletedToolCallsFromOutput(output []responsesAPIOutputItem) map[int]*responsesStreamItem {
	items := make(map[int]*responsesStreamItem)
	for position, item := range output {
		if !strings.EqualFold(strings.TrimSpace(item.Type), "function_call") {
			continue
		}
		streamItem := &responsesStreamItem{itemType: item.Type, itemID: item.ID, callID: item.CallID, name: item.Name}
		streamItem.args.WriteString(item.Arguments)
		// The provider's own output_index is the index the delta events used.
		// Without it, slice position is the only candidate, but every reasoning
		// or message item before this one offsets it.
		index := position
		if item.OutputIndex != nil {
			index = *item.OutputIndex
		} else if strings.TrimSpace(item.ID) != "" {
			// A missing output_index must not occupy a sibling's provider index.
			// The merge step relocates this item by id.
			index = -1 - position
		}
		items[index] = streamItem
	}
	return items
}

// backfillResponsesStreamToolNames gives a tool item the name the final
// snapshot carries when the stream never named it. It matches on item id,
// then call id, because those are the provider's own identities. Position is
// only a fallback when both sides have exactly one item and both omit ids:
// a known id that the snapshot does not contain must not borrow the neighbour
// sitting at the same index. An item that already has a name keeps it, and a
// snapshot without a name never clears one.
func backfillResponsesStreamToolNames(items map[int]*responsesStreamItem, snapshot map[int]*responsesStreamItem) {
	if len(items) == 0 || len(snapshot) == 0 {
		return
	}
	byCallID := make(map[string]*responsesStreamItem, len(snapshot))
	byItemID := make(map[string]*responsesStreamItem, len(snapshot))
	for _, item := range snapshot {
		if item == nil {
			continue
		}
		if id := strings.TrimSpace(item.callID); id != "" {
			byCallID[id] = item
		}
		if id := strings.TrimSpace(item.itemID); id != "" {
			byItemID[id] = item
		}
	}
	for index, item := range items {
		if item == nil || strings.TrimSpace(item.name) != "" {
			continue
		}
		var named *responsesStreamItem
		if id := strings.TrimSpace(item.itemID); id != "" {
			named = byItemID[id]
		}
		if named == nil {
			if id := strings.TrimSpace(item.callID); id != "" {
				named = byCallID[id]
			}
		}
		// Position is only safe when both sides have exactly one unnamed item.
		// Several nameless calls must not borrow the neighbour at the same index.
		if named == nil && strings.TrimSpace(item.callID) == "" && strings.TrimSpace(item.itemID) == "" && responsesStreamUnnamedCount(items) == 1 && responsesStreamUnnamedCount(snapshot) == 1 {
			if candidate := snapshot[index]; candidate != nil && strings.TrimSpace(candidate.callID) == "" && strings.TrimSpace(candidate.itemID) == "" {
				named = candidate
			}
		}
		if named == nil {
			continue
		}
		if name := strings.TrimSpace(named.name); name != "" {
			item.name = name
		}
		if item.callID == "" {
			item.callID = named.callID
		}
		if item.itemID == "" {
			item.itemID = named.itemID
		}
	}
}

// mergeResponsesStreamToolItem folds a completed snapshot into the item built
// from earlier deltas. Identity fields fill only when the live item is blank:
// a compatible provider may omit them from earlier events. Already-received
// delta arguments are kept when the snapshot is shorter or stale.
func mergeResponsesStreamToolItem(existing, completed *responsesStreamItem) *responsesStreamItem {
	if existing == nil {
		return completed
	}
	if completed == nil {
		return existing
	}
	existing.itemType = firstResponsesStreamText(existing.itemType, completed.itemType)
	existing.itemID = firstResponsesStreamText(existing.itemID, completed.itemID)
	existing.callID = firstResponsesStreamText(existing.callID, completed.callID)
	existing.name = firstResponsesStreamText(existing.name, completed.name)
	mergeResponsesStreamToolArguments(existing, completed.args.String())
	return existing
}

// placeResponsesStreamItem stores an added item without letting a missing
// output_index (the zero value) overwrite a different call already at 0.
func placeResponsesStreamItem(items map[int]*responsesStreamItem, outputIndex int, indexPresent bool, incoming *responsesStreamItem) {
	if incoming == nil {
		return
	}
	if idx, existing := responsesStreamFindByItemID(items, incoming.itemID); existing != nil {
		items[idx] = mergeResponsesStreamToolItem(existing, incoming)
		return
	}
	if !indexPresent {
		if idx, existing := responsesStreamUniqueUnkeyed(items); existing != nil {
			items[idx] = mergeResponsesStreamToolItem(existing, incoming)
			return
		}
		items[responsesStreamUnusedIndex(items)] = incoming
		return
	}
	current := items[outputIndex]
	if current != nil && !responsesStreamSameIdentity(current, incoming) {
		items[responsesStreamUnusedIndex(items)] = incoming
		return
	}
	items[outputIndex] = mergeResponsesStreamToolItem(current, incoming)
}

// responsesStreamItemForEvent returns the accumulator for an argument event.
// A missing output_index must not create or extend the item at index 0 when
// that slot already belongs to another call. Events that also omit item_id
// share the single unkeyed accumulator; they cannot be demultiplexed.
func responsesStreamItemForEvent(items map[int]*responsesStreamItem, outputIndex int, indexPresent bool, itemID string) *responsesStreamItem {
	if _, existing := responsesStreamFindByItemID(items, itemID); existing != nil {
		existing.itemID = firstResponsesStreamText(existing.itemID, itemID)
		return existing
	}
	if indexPresent {
		current := items[outputIndex]
		if current != nil && strings.TrimSpace(itemID) != "" && strings.TrimSpace(current.itemID) != "" && strings.TrimSpace(current.itemID) != strings.TrimSpace(itemID) {
			created := &responsesStreamItem{itemID: strings.TrimSpace(itemID)}
			items[responsesStreamUnusedIndex(items)] = created
			return created
		}
		if current == nil {
			current = &responsesStreamItem{}
			items[outputIndex] = current
		}
		return current
	}
	if _, existing := responsesStreamUniqueUnkeyed(items); existing != nil {
		return existing
	}
	created := &responsesStreamItem{itemID: strings.TrimSpace(itemID)}
	items[responsesStreamUnusedIndex(items)] = created
	return created
}

// responsesStreamSnapshotSlot is the live slot a completed item belongs to.
// Item id wins over a slice position that only coincides with another call.
func responsesStreamSnapshotSlot(items map[int]*responsesStreamItem, index int, incoming *responsesStreamItem, snapshotCalls int) int {
	if incoming == nil {
		return index
	}
	if idx, existing := responsesStreamFindByItemID(items, incoming.itemID); existing != nil {
		return idx
	}
	if idx, existing := responsesStreamFindByCallID(items, incoming.callID); existing != nil {
		return idx
	}
	// One live call and one snapshot call are the same call even when the
	// provider omitted both indexes. Two calls must not share that guess.
	if snapshotCalls == 1 {
		if count, idx, _ := responsesStreamFunctionCalls(items); count == 1 {
			return idx
		}
	}
	current := items[index]
	if current == nil {
		return index
	}
	if id := strings.TrimSpace(incoming.itemID); id != "" && strings.TrimSpace(current.itemID) == id {
		return index
	}
	if id := strings.TrimSpace(incoming.callID); id != "" && strings.TrimSpace(current.callID) == id {
		return index
	}
	// Two id-less items share a slot only when the stream has a single call.
	if strings.TrimSpace(incoming.itemID) == "" && strings.TrimSpace(incoming.callID) == "" && strings.TrimSpace(current.itemID) == "" && strings.TrimSpace(current.callID) == "" && len(items) == 1 {
		return index
	}
	return responsesStreamUnusedIndex(items)
}

func responsesStreamFindByItemID(items map[int]*responsesStreamItem, itemID string) (int, *responsesStreamItem) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return 0, nil
	}
	for index, item := range items {
		if item != nil && strings.TrimSpace(item.itemID) == itemID {
			return index, item
		}
	}
	return 0, nil
}

func responsesStreamFindByCallID(items map[int]*responsesStreamItem, callID string) (int, *responsesStreamItem) {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return 0, nil
	}
	for index, item := range items {
		if item != nil && strings.TrimSpace(item.callID) == callID {
			return index, item
		}
	}
	return 0, nil
}

func responsesStreamSameIdentity(current, incoming *responsesStreamItem) bool {
	if current == nil || incoming == nil {
		return false
	}
	if id := strings.TrimSpace(incoming.itemID); id != "" && strings.TrimSpace(current.itemID) != "" {
		return strings.TrimSpace(current.itemID) == id
	}
	if id := strings.TrimSpace(incoming.callID); id != "" && strings.TrimSpace(current.callID) != "" {
		return strings.TrimSpace(current.callID) == id
	}
	return strings.TrimSpace(current.itemID) == "" && strings.TrimSpace(incoming.itemID) == "" && strings.TrimSpace(current.callID) == "" && strings.TrimSpace(incoming.callID) == ""
}

func responsesStreamUniqueUnkeyed(items map[int]*responsesStreamItem) (int, *responsesStreamItem) {
	foundIndex := 0
	var found *responsesStreamItem
	for index, item := range items {
		if item == nil || strings.TrimSpace(item.itemID) != "" || strings.TrimSpace(item.callID) != "" {
			continue
		}
		if found != nil {
			return 0, nil
		}
		foundIndex = index
		found = item
	}
	return foundIndex, found
}

func responsesStreamFunctionCalls(items map[int]*responsesStreamItem) (int, int, *responsesStreamItem) {
	count := 0
	index := 0
	var found *responsesStreamItem
	for i, item := range items {
		itemType := strings.TrimSpace(item.itemType)
		if item == nil || (itemType != "" && !strings.EqualFold(itemType, "function_call")) {
			continue
		}
		count++
		index = i
		found = item
	}
	return count, index, found
}

func responsesStreamUnnamedCount(items map[int]*responsesStreamItem) int {
	count := 0
	for _, item := range items {
		if item != nil && strings.TrimSpace(item.name) == "" {
			count++
		}
	}
	return count
}

func responsesStreamUnusedIndex(items map[int]*responsesStreamItem) int {
	index := 0
	for {
		if _, taken := items[index]; !taken {
			return index
		}
		index++
	}
}

// mergeResponsesStreamToolArguments accepts a final provider snapshot only
// when it extends the accumulated deltas. Compatible endpoints sometimes send
// a stale or truncated value in *.done / response.completed.
func mergeResponsesStreamToolArguments(item *responsesStreamItem, candidate string) {
	if item == nil || candidate == "" {
		return
	}
	current := item.args.String()
	if current != "" && !strings.HasPrefix(candidate, current) {
		return
	}
	item.args.Reset()
	item.args.WriteString(candidate)
}

func responsesCompletedStreamOutput(payload string) []responsesAPIOutputItem {
	var completed struct {
		Response struct {
			Output []responsesAPIOutputItem `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(payload), &completed) != nil {
		return nil
	}
	return completed.Response.Output
}

func appendResponsesStreamReasoning(buf *strings.Builder, summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	existing := buf.String()
	if existing == "" {
		buf.WriteString(summary)
		return summary
	}
	if strings.Contains(existing, summary) {
		return ""
	}
	if strings.HasPrefix(summary, existing) {
		delta := summary[len(existing):]
		buf.WriteString(delta)
		return delta
	}
	buf.WriteByte('\n')
	buf.WriteString(summary)
	return "\n" + summary
}

func appendResponsesStreamText(buf *strings.Builder, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	existing := buf.String()
	if existing == "" {
		buf.WriteString(text)
		return text
	}
	if strings.Contains(existing, text) {
		return ""
	}
	if strings.HasPrefix(text, existing) {
		delta := text[len(existing):]
		buf.WriteString(delta)
		return delta
	}
	if strings.HasSuffix(existing, text) {
		return ""
	}
	buf.WriteByte('\n')
	buf.WriteString(text)
	return "\n" + text
}

// responsesStreamArgsCut reports a function call whose arguments are not a
// complete JSON object. An oversized tail may have cut that object. json.Valid
// is not enough: an array, number, or string is valid JSON but not a call's
// argument object, and treating it as closed lets the agent execute a cut
// call. Empty arguments stay unmarked here so a finished no-arg call is not
// forced through length truncation.
func responsesStreamArgsCut(items map[int]*responsesStreamItem) bool {
	for _, item := range items {
		if item == nil || !strings.EqualFold(strings.TrimSpace(item.itemType), "function_call") {
			continue
		}
		if !responsesStreamArgsObject(item.args.String()) {
			return true
		}
	}
	return false
}

func responsesStreamArgsObject(args string) bool {
	args = strings.TrimSpace(args)
	if args == "" {
		return true
	}
	var object map[string]json.RawMessage
	return json.Unmarshal([]byte(args), &object) == nil
}

func responsesStreamToolArgumentsTooLarge(name string, size int) error {
	if strings.TrimSpace(name) == "" {
		name = "function_call"
	}
	return fmt.Errorf("tool arguments too large for %s: %d bytes exceeds limit %d", name, size, MaxToolArgumentsBytes)
}

func firstResponsesStreamText(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

// responsesStreamFailedPrefix is the stable text the retry classifier
// matches. Keep it on every in-stream failure, including the leftover that
// still has no readable message.
const responsesStreamFailedPrefix = "Responses API stream failed:"

func responsesStreamEventError(payload string) error {
	fields := extractLLMErrorFields([]byte(payload))
	mergeResponsesStreamFailureFields(&fields, payload)
	message := strings.TrimSpace(fields.Message)
	code := strings.TrimSpace(fields.Code)
	// A nested class such as server_error is the code when the envelope
	// itself only said "error" or "response.failed".
	if code == "" && !responsesStreamEnvelopeType(fields.Type) {
		code = strings.TrimSpace(fields.Type)
	}
	if message == "" {
		message = code
	}
	if message == "" {
		return fmt.Errorf("%s payload_len=%d", responsesStreamFailedPrefix, len(payload))
	}
	if code != "" && code != message {
		return fmt.Errorf("%s %s (code=%s)", responsesStreamFailedPrefix, message, code)
	}
	return fmt.Errorf("%s %s", responsesStreamFailedPrefix, message)
}

// mergeResponsesStreamFailureFields fills blanks from response.error.
// response.failed nests the provider error there. The top-level extractor
// already reads a top-level message, a numeric code, and error-as-string.
func mergeResponsesStreamFailureFields(fields *llmErrorFields, payload string) {
	if fields == nil {
		return
	}
	var event struct {
		Response struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(payload), &event) != nil {
		return
	}
	raw := bytes.TrimSpace(event.Response.Error)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil && fields.Message == "" {
			fields.Message = strings.TrimSpace(text)
		}
		return
	}
	nested := extractLLMErrorFields(raw)
	if fields.Message == "" {
		fields.Message = nested.Message
	}
	if fields.Code == "" {
		fields.Code = nested.Code
	}
	if nested.Type != "" && responsesStreamEnvelopeType(fields.Type) {
		fields.Type = nested.Type
	}
}

func responsesStreamEnvelopeType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "", "error", "response.failed":
		return true
	default:
		return false
	}
}

// responsesStatusFailed reports a Responses object whose status is failed.
// The status sits on the object itself for a JSON body, and under response
// for an SSE or WebSocket frame.
func responsesStatusFailed(payload string) bool {
	var event struct {
		Status   string `json:"status"`
		Response struct {
			Status string `json:"status"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(payload), &event) != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(event.Status), "failed") ||
		strings.EqualFold(strings.TrimSpace(event.Response.Status), "failed")
}

// ResponsesStatusFailed reports a Responses object whose status is failed.
func ResponsesStatusFailed(payload string) bool {
	return responsesStatusFailed(payload)
}

// responsesStreamPermanentMarkers are in-stream denials that another send of
// the same prompt will not fix. Comparison is against the lowercased error
// text, so the Chinese phrases stay as written.
var responsesStreamPermanentMarkers = []string{
	"content_filter",
	"content_policy",
	"content policy",
	"content-policy",
	"blocked by content",
	"content management",
	"sensitive content",
	"内容审核",
	"内容过滤",
	"敏感内容",
	"invalid_request",
	"context_length",
	"context window",
	"maximum context",
	"prompt is too long",
	"insufficient_quota",
	"billing",
	"credits",
	"payment",
	"authentication",
	"invalid_api_key",
	"unauthorized",
	"permission_error",
	"model_not_found",
	"model_not_available",
	"code=14018",
}

// ResponsesStreamEventError formats an official Responses error or
// response.failed frame. Desktop HTTP and WebSocket parsers share it with
// the coding stream so one classifier covers every wire.
func ResponsesStreamEventError(payload string) error {
	return responsesStreamEventError(payload)
}

// IsResponsesStreamFailure reports an error produced from that frame,
// including a permanent denial. A classifier that also scans for
// "overloaded" or "429" must stop here instead of falling through.
func IsResponsesStreamFailure(err error) bool {
	return err != nil && strings.Contains(err.Error(), responsesStreamFailedPrefix)
}

// ResponseHasCommittedAnswer reports assistant text or a tool call whose
// arguments already arrived. An opened call with an empty argument string
// is not committed: the provider stopped before that call closed, and a
// retry does not execute it twice. "{}" is a finished call with no fields.
func ResponseHasCommittedAnswer(resp *Response) bool {
	if resp == nil {
		return false
	}
	for _, choice := range resp.Choices {
		if strings.TrimSpace(choice.Message.Content) != "" {
			return true
		}
		for _, call := range choice.Message.ToolCalls {
			if strings.TrimSpace(call.Function.Arguments) != "" {
				return true
			}
		}
	}
	return false
}

// IsTransientResponsesStreamError reports an in-stream Responses failure the
// same task can wait out. Content policy, context length, authentication,
// billing, and quota stay terminal. Anything else with this prefix, including
// the payload_len leftover, is transient: a shape the parser still misses
// must not stop the step.
func IsTransientResponsesStreamError(err error) bool {
	if !IsResponsesStreamFailure(err) {
		return false
	}
	text := err.Error()
	if IsQuotaExhaustedText(text) {
		return false
	}
	lower := strings.ToLower(text)
	for _, marker := range responsesStreamPermanentMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}

// UncommittedStreamCutCanRetry reports a failure the same task can resend
// when the partial has no assistant text and no finished tool call. Reasoning
// and an opened call with an empty argument string are display. A copied
// "connection reset" string is not this cut. A Responses frame is classified
// only by its own predicate, so a permanent denial cannot become a resend by
// quoting a close code.
func UncommittedStreamCutCanRetry(err error) bool {
	if err == nil {
		return false
	}
	if IsResponsesStreamFailure(err) {
		return IsTransientResponsesStreamError(err)
	}
	// A stream liveness watchdog cut (first-byte or idle) closes the body
	// itself, so the surfaced read error is a closed-network error that
	// does not report Timeout(). With no committed answer the same request
	// can be sent again after backoff.
	if IsTieredStreamTimeoutError(err) || IsTieredTimeoutText(err.Error()) {
		return true
	}
	if IsUnexpectedStreamEOF(err) || IsStreamIdleStall(err) || IsTransientWebSocketClose(err) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// IsTransientWebSocketClose reports a provider close that asks for the same
// request again. 1011 is an internal server error, 1012 a service restart,
// and 1013 try-again-later. The text is the one responsesWSReadFailure
// writes: "WebSocket unexpected close (code=N)". A policy close (1008), an
// abnormal closure (1006), and a copied "connection reset" string are not
// this close.
func IsTransientWebSocketClose(err error) bool {
	if err == nil {
		return false
	}
	return transientWebSocketCloseCode(err.Error())
}

func transientWebSocketCloseCode(s string) bool {
	const marker = "WebSocket unexpected close (code="
	i := strings.Index(s, marker)
	if i < 0 {
		return false
	}
	rest := s[i+len(marker):]
	end := strings.IndexByte(rest, ')')
	if end <= 0 {
		return false
	}
	switch rest[:end] {
	case "1011", "1012", "1013":
		return true
	default:
		return false
	}
}

// responsesStreamEventTooLarge is a synthetic event type. The splitter emits
// it once for an SSE frame that cannot fit, skips to that frame's blank line,
// and keeps scanning. The caller records the cut and still accepts later events.
const responsesStreamEventTooLarge = "maclaw.responses_stream_event_too_large"

// responsesStreamTooLargeToken is the frame Scan returns for a skipped event.
// It is not a provider event.
var responsesStreamTooLargeToken = []byte("event: " + responsesStreamEventTooLarge + "\ndata: {}")

// responsesStreamSplitter skips one SSE event that does not fit in the scanner
// buffer, then resumes after its blank line. A stateless split cannot: taking
// the whole buffer drops every later event, and a zero advance on a full
// buffer is ErrTooLong. One splitter per request, so concurrent streams do
// not share the skip flag.
type responsesStreamSplitter struct {
	skipping bool
}

func newResponsesStreamSplitter() bufio.SplitFunc {
	return (&responsesStreamSplitter{}).split
}

func (s *responsesStreamSplitter) split(data []byte, atEOF bool) (int, []byte, error) {
	if s.skipping {
		return s.skipOversized(data, atEOF)
	}
	return s.nextEvent(data, atEOF)
}

func (s *responsesStreamSplitter) nextEvent(data []byte, atEOF bool) (int, []byte, error) {
	if advance, token, ok := responsesStreamDelimitedEvent(data); ok {
		// The scanner buffer can hold a delimited event that is still past
		// the frame cap. Treat that the same as an undelimited overflow:
		// one sentinel, then the next event.
		if len(token) <= responsesStreamMaxEventBytes {
			return advance, token, nil
		}
		return advance, append([]byte(nil), responsesStreamTooLargeToken...), nil
	}
	if len(data) >= responsesStreamMaxEventBytes {
		s.skipping = true
		advance, token, err := s.skipOversized(data, atEOF)
		if token == nil && err == nil {
			return advance, append([]byte(nil), responsesStreamTooLargeToken...), nil
		}
		return advance, token, err
	}
	if atEOF && len(data) > 0 {
		return len(data), bytes.TrimRight(data, "\r\n"), nil
	}
	return 0, nil, nil
}

func (s *responsesStreamSplitter) skipOversized(data []byte, atEOF bool) (int, []byte, error) {
	if advance, ok := responsesStreamBlankLineEnd(data); ok {
		s.skipping = false
		return advance, nil, nil
	}
	if atEOF {
		s.skipping = false
		return len(data), nil, nil
	}
	if len(data) >= responsesStreamMaxEventBytes {
		return responsesStreamDiscardKeepingBreak(data), nil, nil
	}
	return 0, nil, nil
}

func responsesStreamDelimitedEvent(data []byte) (advance int, token []byte, ok bool) {
	if i := bytes.Index(data, []byte("\r\n\r\n")); i >= 0 {
		return i + 4, bytes.TrimRight(data[:i], "\r\n"), true
	}
	if i := bytes.Index(data, []byte("\n\n")); i >= 0 {
		return i + 2, bytes.TrimRight(data[:i], "\r\n"), true
	}
	// Some gateways omit the blank line. The next event field is then the
	// boundary. Do not use this while skipping an oversized payload: that
	// payload can contain the same bytes.
	if len(data) > 1 {
		if i := bytes.Index(data[1:], []byte("\r\nevent:")); i >= 0 {
			boundary := i + 1
			return boundary + 2, bytes.TrimRight(data[:boundary], "\r\n"), true
		}
		if i := bytes.Index(data[1:], []byte("\nevent:")); i >= 0 {
			boundary := i + 1
			return boundary + 1, bytes.TrimRight(data[:boundary], "\r\n"), true
		}
	}
	return 0, nil, false
}

func responsesStreamBlankLineEnd(data []byte) (int, bool) {
	if i := bytes.Index(data, []byte("\r\n\r\n")); i >= 0 {
		return i + 4, true
	}
	if i := bytes.Index(data, []byte("\n\n")); i >= 0 {
		return i + 2, true
	}
	return 0, false
}

// responsesStreamDiscardKeepingBreak drops a full window of an oversized
// event but keeps a trailing CR/LF. The blank line that ends the event can
// be split across two reads; discarding that byte would miss it.
func responsesStreamDiscardKeepingBreak(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	advance := len(data)
	if data[advance-1] == '\n' {
		advance--
		if advance > 0 && data[advance-1] == '\r' {
			advance--
		}
	} else if data[advance-1] == '\r' {
		advance--
	}
	if advance == 0 {
		return 1
	}
	return advance
}

func parseResponsesAPIStreamEvent(frame string) (eventType, payload string, ok bool) {
	var lines []string
	for _, line := range strings.Split(frame, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if len(lines) == 0 {
		return "", "", false
	}
	payload = strings.Join(lines, "\n")
	if eventType == "" && payload != "[DONE]" {
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(payload), &envelope) == nil {
			eventType = envelope.Type
		}
	}
	return strings.TrimSpace(eventType), strings.TrimSpace(payload), true
}
