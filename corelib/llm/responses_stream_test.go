package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

type responsesStreamReadErrorBody struct {
	data []byte
	err  error
	done bool
}

func (r *responsesStreamReadErrorBody) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), nil
}

func (r *responsesStreamReadErrorBody) Close() error { return nil }

type responsesStreamChunkReader struct {
	r io.Reader
	n int
}

func (c *responsesStreamChunkReader) Read(p []byte) (int, error) {
	if c.n > 0 && len(p) > c.n {
		p = p[:c.n]
	}
	return c.r.Read(p)
}

type responsesStreamRoundTripper func(*http.Request) (*http.Response, error)

func (f responsesStreamRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDoResponsesAPIRequestStreamEmitsReasoningBeforeText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if got := request["stream"]; got != true {
			t.Fatalf("stream = %#v, want true", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.reasoning_summary_text.delta\n" +
			"data: {\"delta\":\"Inspect inputs. \"}\n\n" +
			"event: response.reasoning_summary_text.delta\n" +
			"data: {\"delta\":\"Plan answer.\"}\n\n" +
			"event: response.output_text.delta\n" +
			"data: {\"delta\":\"Done.\"}\n\n" +
			"event: response.completed\n" +
			"data: {\"response\":{\"id\":\"resp-stream-1\",\"output\":[{\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"Inspect inputs. Plan answer.\"}]}]}}\n\n"))
	}))
	defer srv.Close()

	var events []string
	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { events = append(events, "text:"+delta) },
		func(delta string) { events = append(events, "reasoning:"+delta) },
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if response.ResponseID != "resp-stream-1" {
		t.Fatalf("response ID = %q, want provider response.completed ID", response.ResponseID)
	}
	if got, want := strings.Join(events, "|"), "reasoning:Inspect inputs. |reasoning:Plan answer.|text:Done."; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	message := response.Choices[0].Message
	if message.ReasoningContent != "Inspect inputs. Plan answer." {
		t.Fatalf("reasoning = %q", message.ReasoningContent)
	}
	if message.Content != "Done." {
		t.Fatalf("content = %q", message.Content)
	}
}

func TestDoResponsesAPIRequestStreamReturnsToolsFromCompletedItems(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.output_item.added\n" +
			"data: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"read_file\"}}\n\n" +
			"event: response.function_call_arguments.delta\n" +
			"data: {\"output_index\":0,\"delta\":\"{\\\"path\\\":\\\"a.txt\\\"}\"}\n\n" +
			"event: response.completed\n" +
			"data: {\"response\":{}}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if response.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %q", response.Choices[0].FinishReason)
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"path":"a.txt"}` {
		t.Fatalf("tool calls = %#v", calls)
	}
}

func TestDoResponsesAPIRequestStreamRejectsConflictingResponseIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.created\n" +
			"data: {\"response\":{\"id\":\"resp-first\"}}\n\n" +
			"event: response.completed\n" +
			"data: {\"response\":{\"id\":\"resp-second\",\"output\":[]}}\n\n"))
	}))
	defer srv.Close()

	_, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "response ID changed") {
		t.Fatalf("error = %v, want conflicting provider response ID failure", err)
	}
}

func TestDoResponsesAPIRequestStreamFallsBackToCompletedOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.completed\n" +
			"data: {\"response\":{\"output\":[" +
			"{\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"Checked inputs.\"}]}," +
			"{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Final answer.\"}]}]}}\n\n"))
	}))
	defer srv.Close()

	var events []string
	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(),
		func(delta string) { events = append(events, "text:"+delta) },
		func(delta string) { events = append(events, "reasoning:"+delta) },
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got, want := strings.Join(events, "|"), "reasoning:Checked inputs.|text:Final answer."; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	if got, want := response.Choices[0].Message.Content, "Final answer."; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

func TestDoResponsesAPIRequestStreamFallsBackToCompletedToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.completed\n" +
			"data: {\"response\":{\"output\":[{\"type\":\"function_call\",\"call_id\":\"call_done\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"done.txt\\\"}\"}]}}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	choice := response.Choices[0]
	if choice.FinishReason != "tool_calls" || len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("unexpected choice: %#v", choice)
	}
	call := choice.Message.ToolCalls[0]
	if call.ID != "call_done" || call.Function.Name != "read_file" || call.Function.Arguments != `{"path":"done.txt"}` {
		t.Fatalf("tool call = %#v", call)
	}
}

func TestDoResponsesAPIRequestStreamCompletedToolDoesNotDiscardDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.output_item.added\n" +
			"data: {\"output_index\":2,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_keep\",\"name\":\"read_file\"}}\n\n" +
			"event: response.function_call_arguments.delta\n" +
			"data: {\"output_index\":2,\"delta\":\"{\\\"path\\\":\\\"full.txt\\\"}\"}\n\n" +
			"event: response.completed\n" +
			"data: {\"response\":{\"output\":[{\"type\":\"message\",\"content\":[]},{\"type\":\"reasoning\",\"summary\":[]},{\"type\":\"function_call\",\"call_id\":\"call_keep\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\"}]}}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Arguments != `{"path":"full.txt"}` {
		t.Fatalf("tool calls = %#v", calls)
	}
}

func TestDoResponsesAPIRequestStreamParsesSeparatorlessEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.output_text.delta\n" +
			"data: {\"delta\":\"One\"}\n" +
			"event: response.output_text.delta\n" +
			"data: {\"delta\":\" two\"}\n" +
			"event: response.completed\n" +
			"data: {\"response\":{}}\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got, want := response.Choices[0].Message.Content, "One two"; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

func TestDoResponsesAPIRequestStreamReturnsPartialResponseOnReadFailure(t *testing.T) {
	readErr := errors.New("connection reset")
	client := &http.Client{Transport: responsesStreamRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &responsesStreamReadErrorBody{data: []byte("event: response.output_text.delta\ndata: {\"delta\":\"partial\"}\n\n"), err: readErr},
			Request:    req,
		}, nil
	})}

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: "https://example.test", Model: "test", WireAPI: "responses"}, nil, nil, client, nil, nil)
	if !errors.Is(err, readErr) {
		t.Fatalf("error = %v, want wrapped %v", err, readErr)
	}
	if response == nil || len(response.Choices) != 1 || response.Choices[0].Message.Content != "partial" {
		t.Fatalf("partial response = %#v", response)
	}
}

var _ io.ReadCloser = (*responsesStreamReadErrorBody)(nil)

func TestDoResponsesAPIRequestStreamReturnsPartialResponseOnFailedEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.reasoning_summary_text.delta\n" +
			"data: {\"delta\":\"Thinking about inputs.\"}\n\n" +
			"event: response.output_text.delta\n" +
			"data: {\"delta\":\"partial answer\"}\n\n" +
			"event: response.failed\n" +
			"data: {\"response\":{\"id\":\"resp-failed\",\"error\":{\"message\":\"provider overloaded\",\"code\":\"overloaded\"}}}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "provider overloaded") {
		t.Fatalf("error = %v, want provider failure", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	message := response.Choices[0].Message
	if message.ReasoningContent != "Thinking about inputs." {
		t.Fatalf("reasoning = %q, want accumulated reasoning preserved", message.ReasoningContent)
	}
	if message.Content != "partial answer" {
		t.Fatalf("content = %q, want accumulated text preserved", message.Content)
	}
	if response.ResponseID != "resp-failed" {
		t.Fatalf("response ID = %q, want provider-issued ID preserved", response.ResponseID)
	}
}

func TestDoResponsesAPIRequestStreamSurfacesTopLevelErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.reasoning_summary_text.delta\n" +
			"data: {\"delta\":\"Thinking about the step.\"}\n\n" +
			"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\",\"param\":null,\"sequence_number\":1}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err == nil || strings.Contains(err.Error(), "payload_len=") || !strings.Contains(err.Error(), "The server had an error while processing your request.") {
		t.Fatalf("error = %v, want the top-level message", err)
	}
	if !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("error = %v, want the top-level code", err)
	}
	if response == nil || response.Choices[0].Message.ReasoningContent != "Thinking about the step." {
		t.Fatalf("partial response = %#v, want the reasoning kept on the parser result", response)
	}
	if response.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", response.Choices[0].Message.Content)
	}
}

func TestResponsesStreamEventErrorReadsProviderShapes(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "numeric code",
			payload: `{"type":"error","code":503,"message":"upstream unavailable"}`,
			want:    "Responses API stream failed: upstream unavailable (code=503)",
		},
		{
			name:    "error as string",
			payload: `{"type":"error","error":"overloaded"}`,
			want:    "Responses API stream failed: overloaded",
		},
		{
			name:    "response.error string",
			payload: `{"type":"response.failed","response":{"error":"try again"}}`,
			want:    "Responses API stream failed: try again",
		},
		{
			name:    "nested type replaces envelope",
			payload: `{"type":"response.failed","response":{"error":{"type":"server_error","message":"temporary upstream failure"}}}`,
			want:    "Responses API stream failed: temporary upstream failure (code=server_error)",
		},
		{
			name:    "unreadable leftover",
			payload: `not-json`,
			want:    "Responses API stream failed: payload_len=8",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := responsesStreamEventError(tc.payload)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			exported := ResponsesStreamEventError(tc.payload)
			if exported == nil || exported.Error() != err.Error() {
				t.Fatalf("exported error = %v, want %v", exported, err)
			}
		})
	}
}

func TestIsTransientResponsesStreamError(t *testing.T) {
	transient := []string{
		"Responses API stream failed: The server had an error (code=server_error)",
		"Responses API stream failed: provider overloaded (code=overloaded)",
		"Responses API stream failed: payload_len=115",
		"Responses API stream failed: rate_limit",
	}
	for _, text := range transient {
		if !IsTransientResponsesStreamError(errors.New(text)) {
			t.Fatalf("want transient: %s", text)
		}
	}
	permanent := []string{
		"Responses API stream failed: blocked by content filter (code=content_filter)",
		"Responses API stream failed: invalid_request_error",
		"Responses API stream failed: 额度已用尽",
		"Responses API stream failed: prompt is too long (code=context_length)",
		"Responses API stream failed: invalid_api_key",
	}
	for _, text := range permanent {
		err := errors.New(text)
		if IsTransientResponsesStreamError(err) {
			t.Fatalf("want terminal: %s", text)
		}
		if !IsResponsesStreamFailure(err) {
			t.Fatalf("permanent stream error left its class: %s", text)
		}
	}
	overloadedDenial := errors.New("Responses API stream failed: blocked by content filter (code=content_filter) overloaded")
	if IsTransientResponsesStreamError(overloadedDenial) || !IsResponsesStreamFailure(overloadedDenial) {
		t.Fatal("a content filter that also says overloaded stays a stream failure and stays terminal")
	}
	if IsTransientResponsesStreamError(errors.New("HTTP 503")) || IsResponsesStreamFailure(errors.New("HTTP 503")) {
		t.Fatal("an ordinary HTTP error is not this in-stream class")
	}
}

func TestResponseHasCommittedAnswer(t *testing.T) {
	if ResponseHasCommittedAnswer(nil) {
		t.Fatal("nil response is not a committed answer")
	}
	reasoning := &Response{Choices: []Choice{{Message: Message{ReasoningContent: "think"}}}}
	if ResponseHasCommittedAnswer(reasoning) {
		t.Fatal("reasoning is not a committed answer")
	}
	opened := &Response{Choices: []Choice{{Message: Message{ToolCalls: []ToolCall{{ID: "call_1", Function: ToolCallFunction{Name: "bash"}}}}}}}
	if ResponseHasCommittedAnswer(opened) {
		t.Fatal("a tool call with no arguments is not committed")
	}
	finished := &Response{Choices: []Choice{{Message: Message{ToolCalls: []ToolCall{{Function: ToolCallFunction{Arguments: "{}"}}}}}}}
	if !ResponseHasCommittedAnswer(finished) {
		t.Fatal(`"{}" is a finished call`)
	}
	answered := &Response{Choices: []Choice{{Message: Message{Content: "partial answer"}}}}
	if !ResponseHasCommittedAnswer(answered) {
		t.Fatal("assistant text is committed")
	}
}

type streamCutTimeout struct{}

func (streamCutTimeout) Error() string   { return "i/o timeout" }
func (streamCutTimeout) Timeout() bool   { return true }
func (streamCutTimeout) Temporary() bool { return true }

func TestUncommittedStreamCutCanRetry(t *testing.T) {
	if UncommittedStreamCutCanRetry(nil) {
		t.Fatal("nil error is not a resendable cut")
	}
	if !UncommittedStreamCutCanRetry(fmt.Errorf("Responses API SSE stream read error: %w", io.ErrUnexpectedEOF)) {
		t.Fatal("a truncated body should be resent")
	}
	if !UncommittedStreamCutCanRetry(errors.New("SSE stream idle timeout (4m0s): no data received")) {
		t.Fatal("an SSE idle stall should be resent")
	}
	if !UncommittedStreamCutCanRetry(errors.New("WebSocket idle timeout (4m0s): no data received")) {
		t.Fatal("a WebSocket idle stall should be resent")
	}
	if !UncommittedStreamCutCanRetry(fmt.Errorf("Responses API stream failed: server_error (code=server_error)")) {
		t.Fatal("a temporary Responses frame should be resent")
	}
	if !UncommittedStreamCutCanRetry(streamCutTimeout{}) {
		t.Fatal("a network timeout should be resent")
	}
	tiered := fmt.Errorf("Responses API SSE stream read error: %w", &TieredTimeoutError{
		Reason: StreamTimeoutIdle,
		Limit:  StreamIdleTimeoutLimit,
		Cause:  errors.New("read tcp 192.0.2.1:1->192.0.2.2:443: use of closed network connection"),
	})
	if !UncommittedStreamCutCanRetry(tiered) {
		t.Fatal("a tiered watchdog cut should be resent")
	}
	if UncommittedStreamCutCanRetry(errors.New("Responses API stream failed: blocked by content filter (code=content_filter) llm_timeout")) {
		t.Fatal("a permanent Responses frame that quotes llm_timeout must not be resent")
	}
	if UncommittedStreamCutCanRetry(errors.New("connection reset")) {
		t.Fatal("a copied connection-reset string is not this cut")
	}
	if UncommittedStreamCutCanRetry(errors.New("Responses API stream failed: blocked by content filter (code=content_filter)")) {
		t.Fatal("a content filter is not a resendable cut")
	}
	for _, code := range []string{"1011", "1012", "1013"} {
		err := errors.New("WebSocket unexpected close (code=" + code + "): websocket: close " + code)
		if !UncommittedStreamCutCanRetry(err) || !IsTransientWebSocketClose(err) {
			t.Fatalf("close %s should be resent", code)
		}
	}
	for _, code := range []string{"1006", "1008", "10111"} {
		err := errors.New("WebSocket unexpected close (code=" + code + "): websocket: close " + code)
		if UncommittedStreamCutCanRetry(err) || IsTransientWebSocketClose(err) {
			t.Fatalf("close %s is not a server retry", code)
		}
	}
	quoted := errors.New("Responses API stream failed: blocked by content filter (code=content_filter) WebSocket unexpected close (code=1011)")
	if !IsTransientWebSocketClose(quoted) {
		t.Fatal("the close phrase is present; callers reject the frame before using it")
	}
	if UncommittedStreamCutCanRetry(quoted) {
		t.Fatal("a permanent frame that quotes a close code must not be resent")
	}
}

func TestDoResponsesAPIRequestStreamReturnsPartialResponseOnOversizedToolArguments(t *testing.T) {
	oversized := strings.Repeat("x", MaxToolArgumentsBytes+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.reasoning_summary_text.delta\n" +
			"data: {\"delta\":\"Preparing write.\"}\n\n" +
			"event: response.output_item.added\n" +
			"data: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_big\",\"name\":\"write_file\"}}\n\n" +
			"event: response.function_call_arguments.delta\n" +
			"data: {\"output_index\":0,\"delta\":\"" + oversized + "\"}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "tool arguments too large") {
		t.Fatalf("error = %v, want oversized tool arguments failure", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	if got := response.Choices[0].Message.ReasoningContent; got != "Preparing write." {
		t.Fatalf("reasoning = %q, want accumulated reasoning preserved", got)
	}
}

func TestDoResponsesAPIRequestStreamHandlesReasoningSummaryPartAdded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.reasoning_summary_part.added\n" +
			"data: {\"part\":{\"type\":\"summary_text\",\"text\":\"Whole summary at once.\"}}\n\n" +
			"event: response.reasoning_summary_text.done\n" +
			"data: {\"text\":\"Whole summary at once.\"}\n\n" +
			"event: response.completed\n" +
			"data: {\"response\":{}}\n\n"))
	}))
	defer srv.Close()

	var reasoning []string
	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil,
		func(delta string) { reasoning = append(reasoning, delta) })
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	// The done event repeats the same summary; the dedup in the append helper
	// must prevent it from being emitted twice.
	if got, want := strings.Join(reasoning, "|"), "Whole summary at once."; got != want {
		t.Fatalf("reasoning events = %q, want %q", got, want)
	}
	if got := response.Choices[0].Message.ReasoningContent; got != "Whole summary at once." {
		t.Fatalf("reasoning = %q", got)
	}
}

func TestDoResponsesAPIRequestStreamAcceptsThinkingSummaryPart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.completed\n" +
			"data: {\"response\":{\"output\":[{\"type\":\"reasoning\",\"summary\":[{\"type\":\"thinking\",\"text\":\"Thought it through.\"}]}]}}\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got := response.Choices[0].Message.ReasoningContent; got != "Thought it through." {
		t.Fatalf("reasoning = %q, want thinking part captured", got)
	}
}

func TestDoResponsesAPIRequestStreamIncompleteSnapshotIsLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.incomplete\ndata: {\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"print('hi'\"}]}]}}\n\n")
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got := response.Choices[0].FinishReason; got != "length" {
		t.Fatalf("finish reason = %q, want length", got)
	}
	if got := response.Choices[0].Message.Content; got != "print('hi'" {
		t.Fatalf("content = %q", got)
	}
}

func TestDoResponsesAPIRequestStreamCompletedFailedIsNotSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"thinking step\"}\n\n")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"},\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hidden answer\"}]}]}}\n\n")
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(), nil, nil)
	if err == nil || !IsTransientResponsesStreamError(err) || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want the failed completed frame", err)
	}
	if response == nil || ResponseHasCommittedAnswer(response) {
		t.Fatalf("response = %#v, want the failure snapshot left uncommitted", response)
	}
	if got := response.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want the failed snapshot text dropped", got)
	}
	if got := response.Choices[0].Message.ReasoningContent; got != "thinking step" {
		t.Fatalf("reasoning = %q, want the delta kept", got)
	}
}

func TestResponsesStreamOutlivesRouteDeadlineAfterHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"delta\":\"hello \"}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(350 * time.Millisecond):
		}
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"delta\":\"there\"}\n\n")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"response\":{\"id\":\"resp-long\",\"status\":\"completed\"}}\n\n")
	}))
	defer server.Close()

	parent, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = WithOwnedRouteDeadline(parent, deadline)

	resp, err := DoResponsesAPIRequestStream(
		parent,
		corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("stream error = %v, want the body to finish after the route deadline", err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatal("missing response")
	}
	if got := resp.Choices[0].Message.Content; got != "hello there" {
		t.Fatalf("content = %q, want hello there", got)
	}
}

func TestResponsesStreamRouteDeadlineStillBoundsHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	parent, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = WithOwnedRouteDeadline(parent, deadline)

	started := time.Now()
	_, err := DoResponsesAPIRequestStream(
		parent,
		corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		nil,
		nil,
	)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("elapsed = %s, want the route deadline rather than an open body", elapsed)
	}
}

func TestResponsesStreamStopAbortsAfterHeaders(t *testing.T) {
	cancelParent, stopTurn := context.WithCancel(context.Background())
	defer stopTurn()
	route, cancelRoute := context.WithTimeout(cancelParent, 2*time.Second)
	defer cancelRoute()
	deadline, _ := route.Deadline()
	route = BindRouteStreamDeadline(route, deadline, cancelParent)

	headersSent := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"delta\":\"hello \"}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		close(headersSent)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	go func() {
		select {
		case <-headersSent:
		case <-time.After(time.Second):
			return
		}
		stopTurn()
	}()

	started := time.Now()
	_, err := DoResponsesAPIRequestStream(
		route,
		corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("stop after headers returned a finished stream")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("elapsed = %s, want the stop to abort the body", elapsed)
	}
}

func TestResponsesStreamWrapperCancelAbortsAfterHeaders(t *testing.T) {
	cancelParent, stopTurn := context.WithCancel(context.Background())
	defer stopTurn()
	route, cancelRoute := context.WithTimeout(cancelParent, 2*time.Second)
	defer cancelRoute()
	deadline, _ := route.Deadline()
	route = BindRouteStreamDeadline(route, deadline, cancelParent)
	wrapper, cancelWrapper := context.WithCancel(route)
	defer cancelWrapper()

	headersSent := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"delta\":\"hello \"}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		close(headersSent)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	go func() {
		select {
		case <-headersSent:
		case <-time.After(time.Second):
			return
		}
		cancelWrapper()
	}()

	started := time.Now()
	_, err := DoResponsesAPIRequestStream(
		wrapper,
		corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("wrapper cancel after headers returned a finished stream")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("elapsed = %s, want the wrapper cancel to abort the body", elapsed)
	}
	if cancelParent.Err() != nil {
		t.Fatal("wrapper cancel also stopped the turn")
	}
}

// A provider may report output_index only in the stream and let response.output
// interleave reasoning and message items. The final snapshot used to be keyed by
// slice position, so its function_call merged onto the wrong item and the tool
// call lost the name its deltas had. A nameless call is dropped by the agent
// loop, and two of those in a row end the turn as "consecutive empty responses".
func TestResponsesCompletedToolCallsUseProviderOutputIndex(t *testing.T) {
	payload := `{"type":"response.completed","response":{"output":[
		{"type":"reasoning","summary":[{"type":"summary_text","text":"plan"}]},
		{"type":"message","content":[{"type":"output_text","text":"hi"}]},
		{"type":"function_call","output_index":2,"call_id":"call_a","name":"read_file","arguments":"{\"path\":\"a.go\"}"}
	]}}`
	items := responsesCompletedStreamToolCalls(payload)
	got := items[2]
	if got == nil {
		t.Fatalf("function_call was not keyed by its output_index: %v", items)
	}
	if got.name != "read_file" || got.callID != "call_a" || !strings.Contains(got.args.String(), "a.go") {
		t.Fatalf("snapshot item = %+v args=%q", got, got.args.String())
	}
	if _, wrong := items[1]; wrong {
		t.Fatalf("snapshot landed on the message position")
	}
}

// function_call_arguments.* can arrive without output_item.added. The delta path
// then creates an item that has arguments and no name; the final snapshot has
// the name, and the backfill is what stops it reaching the loop as a nameless
// tool call.
func TestResponsesStreamBackfillsToolNameMissingFromDeltas(t *testing.T) {
	items := map[int]*responsesStreamItem{}
	deltas := &responsesStreamItem{itemType: "function_call", callID: "call_a"}
	deltas.args.WriteString(`{"path":"a.go"}`)
	items[0] = deltas

	snapshot := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_a", name: "read_file"},
	}
	backfillResponsesStreamToolNames(items, snapshot)
	if got := items[0]; got.name != "read_file" {
		t.Fatalf("name was not backfilled: %+v", got)
	}
	if got := items[0].args.String(); got != `{"path":"a.go"}` {
		t.Fatalf("backfill changed the arguments: %q", got)
	}
}

func TestResponsesStreamBackfillMatchesOnCallIDAcrossIndices(t *testing.T) {
	items := map[int]*responsesStreamItem{}
	items[0] = &responsesStreamItem{itemType: "function_call", callID: "call_b"}
	items[1] = &responsesStreamItem{itemType: "function_call", callID: "call_a"}

	// The snapshot orders the calls the other way round.
	snapshot := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_a", name: "write_file"},
		1: {itemType: "function_call", callID: "call_b", name: "read_file"},
	}
	backfillResponsesStreamToolNames(items, snapshot)
	if items[0].name != "read_file" || items[1].name != "write_file" {
		t.Fatalf("call ids were not used: %q %q", items[0].name, items[1].name)
	}
}

func TestResponsesStreamBackfillKeepsExistingNameAndIgnoresEmptySnapshot(t *testing.T) {
	items := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_a", name: "read_file"},
		1: {itemType: "function_call", callID: "call_b"},
	}
	snapshot := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_a", name: "write_file"},
		1: {itemType: "function_call", callID: "call_b"},
	}
	backfillResponsesStreamToolNames(items, snapshot)
	if items[0].name != "read_file" {
		t.Fatalf("an existing name was replaced: %q", items[0].name)
	}
	if items[1].name != "" {
		t.Fatalf("a nameless snapshot invented a name: %q", items[1].name)
	}
}

func TestResponsesStreamBackfillDoesNotBorrowNeighbourWhenCallIDMisses(t *testing.T) {
	items := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_missing"},
		1: {itemType: "function_call"},
	}
	snapshot := map[int]*responsesStreamItem{
		0: {itemType: "function_call", callID: "call_other", name: "write_file"},
		1: {itemType: "function_call", callID: "call_b", name: "read_file"},
	}
	backfillResponsesStreamToolNames(items, snapshot)
	if items[0].name != "" {
		t.Fatalf("unmatched call id borrowed the neighbour name: %q", items[0].name)
	}
	if items[1].name != "" {
		t.Fatalf("blank call id borrowed a named neighbour: %q", items[1].name)
	}
}

func TestResponsesStreamArgumentDeltaWithoutIndexDoesNotClobberNeighbour(t *testing.T) {
	items := map[int]*responsesStreamItem{
		0: {itemType: "function_call", itemID: "fc_named", callID: "call_named", name: "read_file"},
	}
	item := responsesStreamItemForEvent(items, 0, false, "fc_other")
	item.args.WriteString(`{"path":"b.go"}`)
	if items[0].name != "read_file" || items[0].args.Len() != 0 {
		t.Fatalf("missing output_index wrote onto the neighbour: %#v args=%q", items[0], items[0].args.String())
	}
	if item.itemID != "fc_other" || item.args.String() != `{"path":"b.go"}` {
		t.Fatalf("unindexed delta was not parked on its own item: %#v", item)
	}
}

func TestResponsesStreamCompletedWithoutIndexKeepsSingleCallName(t *testing.T) {
	items := map[int]*responsesStreamItem{
		3: {itemType: "function_call", itemID: "fc_1"},
	}
	items[3].args.WriteString(`{"path":"a.go"}`)
	snapshot := map[int]*responsesStreamItem{
		-1: {itemType: "function_call", itemID: "fc_1", callID: "call_1", name: "read_file"},
	}
	slot := responsesStreamSnapshotSlot(items, -1, snapshot[-1], 1)
	items[slot] = mergeResponsesStreamToolItem(items[slot], snapshot[-1])
	if items[3].name != "read_file" || items[3].callID != "call_1" {
		t.Fatalf("single call was not named from the id-matched snapshot: %#v", items[3])
	}
	if _, collided := items[-1]; collided {
		t.Fatal("snapshot occupied a second slot")
	}
}

// response.completed carries every output item of the turn in ONE event, each
// with its full argument string. With several large calls the line passes the
// old 256 KiB scan limit, and the turn failed with "bufio.Scanner: token too
// long" before any of it reached the caller. The streaming round under review
// (BR-20261123-600B21AFE72D) failed exactly that way.
func TestDoResponsesAPIRequestStreamAcceptsLargeCompletedSnapshot(t *testing.T) {
	// Three calls, each well under MaxToolArgumentsBytes, together far past the
	// old per-event limit.
	blob := strings.Repeat("x", 120*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		args := `{"path":"a.go","pad":"` + blob + `"}`
		completed := map[string]interface{}{
			"response": map[string]interface{}{
				"id": "resp-big",
				"output": []interface{}{
					map[string]interface{}{"type": "reasoning", "summary": []interface{}{map[string]interface{}{"type": "summary_text", "text": "plan"}}},
					map[string]interface{}{"type": "function_call", "output_index": 1, "call_id": "call_a", "name": "read_file", "arguments": args},
					map[string]interface{}{"type": "function_call", "output_index": 2, "call_id": "call_b", "name": "write_file", "arguments": args},
					map[string]interface{}{"type": "function_call", "output_index": 3, "call_id": "call_c", "name": "edit_file", "arguments": args},
				},
			},
		}
		payload, err := json.Marshal(completed)
		if err != nil {
			t.Fatalf("marshal completed: %v", err)
		}
		_, _ = w.Write([]byte("event: response.completed\ndata: " + string(payload) + "\n\n"))
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 3 {
		t.Fatalf("tool calls = %d, want 3", len(calls))
	}
	if calls[0].Function.Name != "read_file" || calls[1].Function.Name != "write_file" || calls[2].Function.Name != "edit_file" {
		t.Fatalf("names = %q %q %q", calls[0].Function.Name, calls[1].Function.Name, calls[2].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, blob[:64]) {
		t.Fatalf("arguments were not carried through the larger event")
	}
}

// Argument deltas for two calls can arrive interleaved (A1, B1, A2, B2).
// output_index is what keeps them apart; a missing index used to append the
// next fragment onto whichever call sat at 0.
func TestDoResponsesAPIRequestStreamKeepsInterleavedArgumentDeltas(t *testing.T) {
	body := responsesStreamEvents(
		responsesStreamEvent("response.output_item.added", map[string]interface{}{
			"output_index": 0,
			"item":         map[string]interface{}{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file"},
		}),
		responsesStreamEvent("response.output_item.added", map[string]interface{}{
			"output_index": 1,
			"item":         map[string]interface{}{"type": "function_call", "id": "fc_b", "call_id": "call_b", "name": "write_file"},
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]interface{}{
			"output_index": 0, "item_id": "fc_a", "delta": `{"path":"a.go"`,
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]interface{}{
			"output_index": 1, "item_id": "fc_b", "delta": `{"path":"b.go"`,
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]interface{}{
			"output_index": 0, "item_id": "fc_a", "delta": `,"line":1}`,
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]interface{}{
			"output_index": 1, "item_id": "fc_b", "delta": `,"content":"x"}`,
		}),
		responsesStreamEvent("response.completed", map[string]interface{}{
			"response": map[string]interface{}{"output": []interface{}{
				map[string]interface{}{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file", "arguments": `{"path":"a.go","line":1}`},
				map[string]interface{}{"type": "function_call", "id": "fc_b", "call_id": "call_b", "name": "write_file", "arguments": `{"path":"b.go","content":"x"}`},
			}},
		}),
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 2 {
		t.Fatalf("tool calls = %#v, want 2", calls)
	}
	if calls[0].ID != "call_a" || calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"path":"a.go","line":1}` {
		t.Fatalf("call A = %+v", calls[0])
	}
	if calls[1].ID != "call_b" || calls[1].Function.Name != "write_file" || calls[1].Function.Arguments != `{"path":"b.go","content":"x"}` {
		t.Fatalf("call B = %+v", calls[1])
	}
}

func responsesStreamEvent(eventType string, payload map[string]interface{}) []byte {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return []byte("event: " + eventType + "\ndata: " + string(raw) + "\n\n")
}

func responsesStreamEvents(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

// A later event can still exceed the scan limit (a snapshot of more calls than
// 4 MiB holds). That must not erase the argument deltas already accepted, and
// it must not fail the turn: the agent loop drops resp whenever err != nil.
func TestDoResponsesAPIRequestStreamKeepsDeltasWhenLaterEventExceedsScanLimit(t *testing.T) {
	body := responsesStreamEvents(
		responsesStreamEvent("response.output_item.added", map[string]interface{}{
			"output_index": 0,
			"item":         map[string]interface{}{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file"},
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]interface{}{
			"output_index": 0, "item_id": "fc_a", "delta": `{"path":"a.go"}`,
		}),
	)
	body = append(body, []byte("event: response.completed\ndata: {\"pad\":\"")...)
	body = append(body, bytes.Repeat([]byte("y"), responsesStreamMaxEventBytes)...)
	body = append(body, []byte("\"}\n\n")...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("usable prefix must not fail the turn: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	if response.Choices[0].FinishReason == "length" {
		t.Fatalf("complete arguments were marked truncated: %#v", response.Choices[0])
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"path":"a.go"}` {
		t.Fatalf("kept arguments = %#v", calls)
	}
}

// A complete event can sit in the same full scanner buffer as the oversized
// tail. Scanner asks the split function for a token before it reports
// ErrTooLong, and a zero advance drops that event. The kept call must
// survive as a truncated turn, not as an error the loop will discard.
func TestDoResponsesAPIRequestStreamKeepsCompletedEventBeforeOversizedTail(t *testing.T) {
	const maxEvent = 64 * 1024
	saved := responsesStreamMaxEventBytes
	responsesStreamMaxEventBytes = maxEvent
	t.Cleanup(func() { responsesStreamMaxEventBytes = saved })

	prefix := []byte("event: response.output_item.added\ndata: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_a\",\"call_id\":\"call_a\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}\n\nevent: response.function_call_arguments.delta\ndata: {\"pad\":\"")
	pad := maxEvent - len(prefix) - len("\"}\n\n")
	if pad < 1 {
		t.Fatalf("kept frame does not fill the scan buffer")
	}
	kept := append(append(append([]byte(nil), prefix...), bytes.Repeat([]byte("q"), pad)...), []byte("\"}\n\n")...)
	if len(kept) != maxEvent {
		t.Fatalf("kept frame len=%d, want %d", len(kept), maxEvent)
	}
	body := append(append([]byte(nil), kept...), []byte("event: response.output_text.delta\ndata: {\"delta\":\"")...)
	body = append(body, bytes.Repeat([]byte("y"), maxEvent)...)

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Split(newResponsesStreamSplitter())
	scanner.Buffer(make([]byte, 0, 64*1024), maxEvent)
	if !scanner.Scan() || !bytes.Contains(scanner.Bytes(), []byte("response.output_item.added")) {
		t.Fatalf("scanner dropped the kept event: %v", scanner.Err())
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]any{map[string]any{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("usable prefix must not fail the turn: %v body=%d", err, len(body))
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("partial response = %#v", response)
	}
	if response.Choices[0].FinishReason == "length" {
		t.Fatalf("complete arguments were marked truncated: %#v", response.Choices[0])
	}
	calls := response.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"path":"a.go"}` {
		t.Fatalf("kept call was dropped with the oversized tail: %#v", calls)
	}
}

func TestDoResponsesAPIRequestStreamOversizedEventWithNoPrefixStillFails(t *testing.T) {
	body := append([]byte("event: response.completed\ndata: {\"pad\":\""), bytes.Repeat([]byte("y"), responsesStreamMaxEventBytes)...)
	body = append(body, []byte("\"}\n\n")...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]any{map[string]any{"role": "user", "content": "test"}},
		nil, srv.Client(), nil, nil,
	)
	if response != nil || err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("response=%#v err=%v, want scan-limit failure and no payload", response, err)
	}
}

func TestDoResponsesAPIRequestStreamMarksCutArgumentsWhenTailExceedsScanLimit(t *testing.T) {
	body := responsesStreamEvents(
		responsesStreamEvent("response.output_item.added", map[string]any{
			"output_index": 0,
			"item":         map[string]any{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file"},
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]any{
			"output_index": 0, "item_id": "fc_a", "delta": `{"path":"a.go"`,
		}),
	)
	body = append(body, []byte("event: response.completed\ndata: {\"pad\":\"")...)
	body = append(body, bytes.Repeat([]byte("y"), responsesStreamMaxEventBytes)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]any{map[string]any{"role": "user", "content": "test"}},
		nil, srv.Client(), nil, nil,
	)
	if err != nil {
		t.Fatalf("cut prefix must not fail the turn: %v", err)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("response = %#v", response)
	}
	choice := response.Choices[0]
	if choice.FinishReason != "length" || len(choice.TruncatedToolNames) != 1 || choice.TruncatedToolNames[0] != "read_file" {
		t.Fatalf("cut call was not marked truncated: %#v", choice)
	}
	if len(choice.Message.ToolCalls) != 0 {
		t.Fatalf("incomplete JSON must not execute: %#v", choice.Message.ToolCalls)
	}
}

func TestDoResponsesAPIRequestStreamMarksNonObjectArgumentsCut(t *testing.T) {
	body := responsesStreamEvents(
		responsesStreamEvent("response.output_item.added", map[string]any{
			"output_index": 0,
			"item":         map[string]any{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file"},
		}),
		responsesStreamEvent("response.function_call_arguments.delta", map[string]any{
			"output_index": 0, "item_id": "fc_a", "delta": `[1,2`,
		}),
	)
	body = append(body, []byte("event: response.completed\ndata: {\"pad\":\"")...)
	body = append(body, bytes.Repeat([]byte("y"), responsesStreamMaxEventBytes)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]any{map[string]any{"role": "user", "content": "test"}},
		nil, srv.Client(), nil, nil,
	)
	if err != nil {
		t.Fatalf("cut prefix must not fail the turn: %v", err)
	}
	choice := response.Choices[0]
	if choice.FinishReason != "length" || len(choice.Message.ToolCalls) != 0 || choice.TruncatedToolNames[0] != "read_file" {
		t.Fatalf("non-object arguments executed: %#v", choice)
	}
}

func TestDoResponsesAPIRequestStreamKeepsEmptyObjectWhenTailExceedsScanLimit(t *testing.T) {
	for _, delta := range []string{"{}", ""} {
		body := responsesStreamEvents(
			responsesStreamEvent("response.output_item.added", map[string]any{
				"output_index": 0,
				"item":         map[string]any{"type": "function_call", "id": "fc_a", "call_id": "call_a", "name": "read_file"},
			}),
		)
		if delta != "" {
			body = append(body, responsesStreamEvent("response.function_call_arguments.delta", map[string]any{
				"output_index": 0, "item_id": "fc_a", "delta": delta,
			})...)
		}
		body = append(body, []byte("event: response.completed\ndata: {\"pad\":\"")...)
		body = append(body, bytes.Repeat([]byte("y"), responsesStreamMaxEventBytes)...)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write(body)
		}))
		t.Cleanup(srv.Close)
		response, err := DoResponsesAPIRequestStream(
			context.Background(),
			corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
			[]any{map[string]any{"role": "user", "content": "test"}},
			nil, srv.Client(), nil, nil,
		)
		if err != nil || response == nil || len(response.Choices) != 1 {
			t.Fatalf("delta %q: response=%#v err=%v", delta, response, err)
		}
		choice := response.Choices[0]
		if choice.FinishReason == "length" || len(choice.TruncatedToolNames) != 0 || len(choice.Message.ToolCalls) != 1 {
			t.Fatalf("delta %q was treated as cut: %#v", delta, choice)
		}
	}
}

func TestDoResponsesAPIRequestStreamKeepsEventAfterSkippedOversizedFrame(t *testing.T) {
	const maxEvent = 64 * 1024
	saved := responsesStreamMaxEventBytes
	responsesStreamMaxEventBytes = maxEvent
	t.Cleanup(func() { responsesStreamMaxEventBytes = saved })

	prefix := []byte("event: response.output_item.added\ndata: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_a\",\"call_id\":\"call_a\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}\n\n")
	body := append(append([]byte(nil), prefix...), []byte("event: response.output_text.delta\ndata: {\"delta\":\"")...)
	body = append(body, bytes.Repeat([]byte("Q"), maxEvent)...)
	body = append(body, []byte("\"}\n\nevent: response.output_item.added\ndata: {\"output_index\":1,\"item\":{\"type\":\"function_call\",\"id\":\"fc_b\",\"call_id\":\"call_b\",\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"b.go\\\"}\"}}\n\n")...)

	for _, chunk := range []int{1, 512, 4096, maxEvent} {
		response, err := doResponsesStreamChunk(body, chunk)
		if err != nil || response == nil || len(response.Choices) != 1 {
			t.Fatalf("chunk %d: response=%#v err=%v", chunk, response, err)
		}
		calls := response.Choices[0].Message.ToolCalls
		if len(calls) != 2 || calls[0].Function.Name != "read_file" || calls[1].Function.Name != "write_file" {
			t.Fatalf("chunk %d dropped the event after the skipped frame: %#v", chunk, calls)
		}
	}
}

// Official cloud turns speak this stream. Compatible models put the
// chain of thought in output_text as <think> blocks. Those blocks are
// reasoning, and the answer callback must not carry the tags.
func TestDoResponsesAPIRequestStreamPeelsInlineThinkTags(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>secret</think>Answer\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"<think>secret</think>Answer\"}]}]}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:secret|text:Answer"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "Answer", "secret")
}

func TestDoResponsesAPIRequestStreamPeelsThinkTagsSplitAcrossDeltas(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<thi\"}\n\n"+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"nk>secret</thi\"}\n\n"+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"nk>visible\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:secret|text:visible"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "visible", "secret")
}

func TestDoResponsesAPIRequestStreamFlushesUnclosedThinkTag(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>partial\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"<think>partial\"}]}]}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:partial"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "", "partial")
}

func TestDoResponsesAPIRequestStreamPeelsThinkTagsFromCompletedSnapshot(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.completed\n"+
		"data: {\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"<think>hidden</think>Final answer.\"}]}]}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:hidden|text:Final answer."; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "Final answer.", "hidden")
}

func TestDoResponsesAPIRequestStreamPeelsSeveralThinkBlocks(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>a</think>X<think>b</think>Y\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:a|text:X|reasoning:\nb|text:Y"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "XY", "a\nb")
}

func TestDoResponsesAPIRequestStreamKeepsLeadingSpaceWithoutThink(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\" hello\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	if got, want := strings.Join(events, "|"), "text: hello"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	// The live callback keeps the leading space. StripAllExtra still trims the
	// settled message, which is the pre-existing final-text contract.
	assertResponsesThinkSplit(t, response, "hello", "")
}

func TestDoResponsesAPIRequestStreamTrimsTheGapAfterAThinkBlock(t *testing.T) {
	events, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>secret</think>\\n\\nAnswer\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	if got, want := strings.Join(events, "|"), "reasoning:secret|text:Answer"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "Answer", "secret")
}

func TestDoResponsesAPIRequestStreamSeparatesAdjacentThinkBlocks(t *testing.T) {
	_, response := doResponsesThinkStream(t, ""+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>The user wants a C++ game.\\n\\nLet me check the workspace.</think><think>Let me check the workspace contents first.</think>\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	assertResponsesThinkSplit(t, response, "", "The user wants a C++ game.\n\nLet me check the workspace.\nLet me check the workspace contents first.")
	message := response.Choices[0].Message
	if !message.ThinkParked || strings.TrimSpace(message.ReasoningChannel) != "" {
		t.Fatalf("parked=%v channel=%q", message.ThinkParked, message.ReasoningChannel)
	}
}

func TestDoResponsesAPIRequestStreamParksThinkBesideTheChannel(t *testing.T) {
	_, response := doResponsesThinkStream(t, ""+
		"event: response.reasoning_summary_text.delta\n"+
		"data: {\"delta\":\"已完成。\"}\n\n"+
		"event: response.output_text.delta\n"+
		"data: {\"delta\":\"<think>The user wants a C++ game.</think>\"}\n\n"+
		"event: response.completed\n"+
		"data: {\"response\":{}}\n\n")
	assertResponsesThinkSplit(t, response, "", "已完成。\nThe user wants a C++ game.")
	message := response.Choices[0].Message
	if !message.ThinkParked || message.ReasoningChannel != "已完成。" {
		t.Fatalf("parked=%v channel=%q", message.ThinkParked, message.ReasoningChannel)
	}
}

func TestDoResponsesAPIRequestStreamPeelsThinkTagsFromJSONBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"output":[`+
			`{"type":"reasoning","summary":[{"type":"summary_text","text":"Check inputs."}]},`+
			`{"type":"message","content":[{"type":"output_text","text":"<think>x</think>shown"}]}]}`)
	}))
	defer srv.Close()

	var events []string
	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(),
		func(delta string) { events = append(events, "text:"+delta) },
		func(delta string) { events = append(events, "reasoning:"+delta) },
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got, want := strings.Join(events, "|"), "reasoning:Check inputs.\nx|text:shown"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "shown", "Check inputs.\nx")
}

func TestDoResponsesAPIRequestStreamHaltsRawThinkTagLoop(t *testing.T) {
	repeated := strings.Repeat("<think></think>", 40)
	cases := []struct {
		name string
		body string
	}{
		{
			name: "delta",
			body: func() string {
				var b strings.Builder
				for i := 0; i < 40; i++ {
					b.WriteString("event: response.output_text.delta\n")
					b.WriteString("data: {\"delta\":\"<think></think>\"}\n\n")
				}
				b.WriteString("event: response.output_text.delta\n")
				b.WriteString("data: {\"delta\":\"after-loop\"}\n\n")
				b.WriteString("event: response.completed\n")
				b.WriteString("data: {\"response\":{}}\n\n")
				return b.String()
			}(),
		},
		{
			name: "done",
			body: fmt.Sprintf("event: response.output_text.done\n"+
				"data: {\"text\":%q}\n\n"+
				"event: response.output_text.delta\n"+
				"data: {\"delta\":\"after-loop\"}\n\n"+
				"event: response.completed\n"+
				"data: {\"response\":{}}\n\n", repeated),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, response := doResponsesThinkStream(t, tc.body)
			if len(events) != 0 {
				t.Fatalf("events = %v, want none", events)
			}
			if response == nil || len(response.Choices) != 1 {
				t.Fatalf("unexpected response: %#v", response)
			}
			msg := response.Choices[0].Message
			if msg.Content != "" || msg.ReasoningContent != "" {
				t.Fatalf("halted loop leaked content=%q reasoning=%q", msg.Content, msg.ReasoningContent)
			}
		})
	}
}

func TestDoResponsesAPIRequestStreamTrimsInlineThinkLaneAfterRawHalt(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 40; i++ {
		body.WriteString("event: response.output_text.delta\n")
		body.WriteString("data: {\"delta\":\"<think>abcd</think>\"}\n\n")
	}
	body.WriteString("event: response.output_text.delta\n")
	body.WriteString("data: {\"delta\":\"after-loop\"}\n\n")
	body.WriteString("event: response.completed\n")
	body.WriteString("data: {\"response\":{\"status\":\"completed\"}}\n\n")

	events, response := doResponsesThinkStream(t, body.String())
	for _, event := range events {
		if strings.Contains(event, "after-loop") {
			t.Fatalf("halted inline-think loop kept reading: %v", event)
		}
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	msg := response.Choices[0].Message
	if msg.Content != "" {
		t.Fatalf("halted inline-think loop leaked content=%q", msg.Content)
	}
	if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
		t.Fatalf("reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
	}
}

func TestDoResponsesAPIRequestStreamJSONBodyTrimsDegenerateTail(t *testing.T) {
	content := strings.Repeat("退化片段。", 120)
	reasoning := strings.Repeat("思考片段。", 120) + "<|place_holder_mm_span_0442|>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"output":[{"type":"reasoning","summary":[{"type":"summary_text","text":%q}]},{"type":"message","content":[{"type":"output_text","text":%q}]}]}`, reasoning, content)
	}))
	defer srv.Close()

	var events []string
	response, err := DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		nil, nil, srv.Client(),
		func(delta string) { events = append(events, "text:"+delta) },
		func(delta string) { events = append(events, "reasoning:"+delta) },
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	if got, want := strings.Join(events, "|"), "reasoning:思考片段。|text:退化片段。"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	assertResponsesThinkSplit(t, response, "退化片段。", "思考片段。")
}

func doResponsesThinkStream(t *testing.T, body string) ([]string, *Response) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	var events []string
	response, err := DoResponsesAPIRequestStream(context.Background(), corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"}, nil, nil, srv.Client(),
		func(delta string) { events = append(events, "text:"+delta) },
		func(delta string) { events = append(events, "reasoning:"+delta) },
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStream: %v", err)
	}
	return events, response
}

func assertResponsesThinkSplit(t *testing.T, response *Response, content, reasoning string) {
	t.Helper()
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	message := response.Choices[0].Message
	if message.Content != content {
		t.Fatalf("content = %q, want %q", message.Content, content)
	}
	if message.ReasoningContent != reasoning {
		t.Fatalf("reasoning = %q, want %q", message.ReasoningContent, reasoning)
	}
	if strings.Contains(strings.ToLower(message.Content), "<think>") {
		t.Fatalf("content still contains a think tag: %q", message.Content)
	}
}

func doResponsesStreamChunk(body []byte, chunk int) (*Response, error) {
	return DoResponsesAPIRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: "http://responses.invalid", Model: "test", WireAPI: "responses"},
		[]any{map[string]any{"role": "user", "content": "test"}},
		nil,
		&http.Client{Transport: responsesStreamRoundTripper(func(r *http.Request) (*http.Response, error) {
			reader := &responsesStreamChunkReader{r: bytes.NewReader(body), n: chunk}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(reader),
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Request:    r,
			}, nil
		})},
		nil, nil,
	)
}
