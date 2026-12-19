package guiapp

import (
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
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestResponsesAPIStreamParksEscapedThink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"&lt;think&gt;The user wants a C++ game.&lt;/think&gt;已完成。"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream: %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "已完成。" {
		t.Fatalf("response = %#v", resp)
	}
	if !strings.Contains(resp.Choices[0].Message.ReasoningContent, "The user wants a C++ game.") {
		t.Fatalf("reasoning = %q", resp.Choices[0].Message.ReasoningContent)
	}
	got := streamed.String()
	if strings.Contains(got, "&lt;think&gt;") || strings.Contains(got, "The user wants") && !strings.Contains(got, "\x01The user wants") {
		t.Fatalf("stream published the scratchpad as the answer: %q", got)
	}
}

func TestResponsesAPIStreamConvertsPlainToolCallAndSuppressesTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"checking\nTOOL"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"_CALL\n{\"function\":\"ssh_execute_command\",\"args\":{\"host\":\"example.com\",\"username\":\"root\",\"password\":\"secret-value\",\"command\":\"df -h\"}}"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL,
		Key:      "test-key",
		Model:    "test-model",
		Protocol: "openai",
		WireAPI:  "responses",
	}
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "check disk"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); strings.Contains(got, "TOOL_CALL") || strings.Contains(got, "secret-value") {
		t.Fatalf("stream leaked plain tool call: %q", got)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if choice.Message.Content != "" {
		t.Fatalf("content = %q, want empty after tool conversion", choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls len = %d, want 1", len(choice.Message.ToolCalls))
	}
	call := choice.Message.ToolCalls[0]
	if call.Function.Name != "ssh" {
		t.Fatalf("tool name = %q, want ssh", call.Function.Name)
	}
	for _, want := range []string{`"action":"connect"`, `"host":"example.com"`, `"user":"root"`, `"initial_command":"df -h"`} {
		if !strings.Contains(call.Function.Arguments, want) {
			t.Fatalf("tool arguments = %s, want to contain %s", call.Function.Arguments, want)
		}
	}
}

func TestResponsesAPIStreamConvertsLineOrientedGlobAndSuppressesTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"正在定位第16页源文件并修复。\n terc3 glob_"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"file_search_tool\npath\nC:\\tmp\\book\nglob_pattern\n**/*.{html,md,json}<|eos|>"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL,
		Key:      "test-key",
		Model:    "test-model",
		Protocol: "openai",
		WireAPI:  "responses",
	}
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "公式渲染不对"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); strings.Contains(got, "glob_file_search_tool") || strings.Contains(got, "terc3") || strings.Contains(got, "<|eos|>") {
		t.Fatalf("stream leaked line-oriented glob call: %q", got)
	}
	if !strings.Contains(streamed.String(), "正在定位第16页源文件并修复。") {
		t.Fatalf("prose before leaked tool was dropped: %q", streamed.String())
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if choice.Message.Content != "" {
		t.Fatalf("content = %q, want empty after tool conversion", choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls len = %d, want 1; content=%q", len(choice.Message.ToolCalls), choice.Message.Content)
	}
	call := choice.Message.ToolCalls[0]
	if call.Function.Name != "glob_file_search_tool" {
		t.Fatalf("tool name = %q", call.Function.Name)
	}
	if !strings.Contains(call.Function.Arguments, `"path":"C:\\tmp\\book"`) {
		t.Fatalf("path missing: %s", call.Function.Arguments)
	}
	if !strings.Contains(call.Function.Arguments, `"glob_pattern":"**/*.{html,md,json}"`) {
		t.Fatalf("glob_pattern missing: %s", call.Function.Arguments)
	}
}

func TestResponsesAPIStreamConvertsBareJSONToolCallsAndSuppressesTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"{\"tool_calls\":[{\"function\":{\"name\":\"bash\","}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"\"arguments\":\"{\\\"command\\\":\\\"dir\\\"}\"}}]}"}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL,
		Key:      "test-key",
		Model:    "test-model",
		Protocol: "openai",
		WireAPI:  "responses",
	}
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "run dir"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); got != "" {
		t.Fatalf("stream leaked bare JSON tool call: %q", got)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	choice := resp.Choices[0]
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if choice.Message.Content != "" {
		t.Fatalf("content = %q, want empty after tool conversion", choice.Message.Content)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls len = %d, want 1", len(choice.Message.ToolCalls))
	}
	call := choice.Message.ToolCalls[0]
	if call.Function.Name != "bash" {
		t.Fatalf("tool name = %q, want bash", call.Function.Name)
	}
	if call.Function.Arguments != `{"command":"dir"}` {
		t.Fatalf("tool arguments = %s, want command dir", call.Function.Arguments)
	}
}

func TestResponsesAPIStreamForwardsReasoningSummaryToThinkingChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"First inspect the request. "}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"Then return the answer."}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"Done."}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "First inspect the request. Then return the answer."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := resp.Choices[0].Message.Content; got != "Done." {
		t.Fatalf("content = %q, want Done.", got)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01First inspect the request. Then return the answer.") {
		t.Fatalf("reasoning summary was not sent to thinking channel: %q", got)
	}
}

func TestResponsesAPIStreamUsesFinalReasoningItemWhenDeltasAreAbsent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_item.done\n")
		_, _ = fmt.Fprint(w, `data: {"item":{"type":"reasoning","summary":[{"type":"summary_text","text":"Use the final summary."}]}}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, `data: {"delta":"Done."}`+"\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, `data: {"response":{"status":"completed"}}`+"\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Use the final summary."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Use the final summary.") {
		t.Fatalf("final reasoning summary was not sent to thinking channel: %q", got)
	}
}

func TestResponsesAPIStreamHandlesMultilineAndUntypedReasoningEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// The first event intentionally spans data lines and uses CRLF. The
		// second has no event field and relies on the payload type fallback.
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\r\ndata: {\"delta\":\"First \",\r\ndata: \"provider\":\"test\"}\r\n\r\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.reasoning.delta\",\"delta\":\"Then answer.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"Done.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "First Then answer."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01First Then answer.") {
		t.Fatalf("reasoning was not sent to thinking channel: %q", got)
	}
}

func TestResponsesAPIStreamDoesNotDuplicateFinalReasoningSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"Streamed summary.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.done\ndata: {\"item\":{\"type\":\"reasoning_summary\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"Streamed summary."+"\"}]}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Streamed summary."; got != want {
		t.Fatalf("reasoning_content = %q, want one copy of %q", got, want)
	}
}

func TestResponsesAPIStreamCompletesPartialReasoningSummaryFromFinalItem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"First \"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.done\ndata: {\"item\":{\"type\":\"reasoning_summary\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"First answer."+"\"}]}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "First answer."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01First answer.") {
		t.Fatalf("completed reasoning summary was not streamed: %q", got)
	}
}

func TestResponsesAPIStreamUsesCompletedResponseReasoningSummaryFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"Completed summary."+"\"}]}]}}\n\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Completed summary."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Completed summary.") {
		t.Fatalf("completed response summary was not streamed: %q", got)
	}
}

func TestResponsesAPIStreamFailedEventReturnsPartialResponseWithReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"thinking step\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"partial answer\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.failed\ndata: {\"response\":{\"error\":{\"message\":\"boom\",\"code\":\"server_error\"}}}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: boom") || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want Responses API stream failed", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "thinking step" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
	if got := resp.Choices[0].Message.Content; got != "partial answer" {
		t.Fatalf("content = %q, want accumulated partial content", got)
	}
}

func TestResponsesAPIStreamTopLevelErrorEventKeepsReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking step\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\",\"param\":null,\"sequence_number\":1}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: The server had an error while processing your request.") || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want the top-level server_error", err)
	}
	if strings.Contains(err.Error(), "payload_len=") {
		t.Fatalf("err = %v, top-level message was dropped", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "thinking step" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content = %q, want no assistant text", got)
	}
}

// A finished stream may carry no answer text at all: some models answer on
// the reasoning channel only. That answer still has to reach the bubble. The
// promotion is withheld when the stream broke, not when the model answered
// quietly — a finished stream still gets its reasoning-only answer promoted.
func TestResponsesAPIStreamFinishedStreamPromotesReasoningOnlyAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"the only answer\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("err = %v, want a finished stream", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v, want one choice", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "the only answer" {
		t.Fatalf("content = %q, want the reasoning answer promoted", got)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type responsesStreamPrefixThenErr struct {
	rest []byte
	err  error
}

func (r *responsesStreamPrefixThenErr) Read(p []byte) (int, error) {
	if len(r.rest) == 0 {
		return 0, r.err
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func TestResponsesAPIStreamCompletedFailedStatusIsNotSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"thinking step\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"},\"output\":[{\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"failed summary\"}]}]}}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "code=server_error") {
		t.Fatalf("err = %v, want the failed completed frame", err)
	}
	if resp == nil || resp.Choices[0].Message.ReasoningContent != "thinking step" {
		t.Fatalf("partial reasoning dropped: %#v", resp)
	}
	if resp.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", resp.Choices[0].Message.Content)
	}
	if strings.Contains(resp.Choices[0].Message.ReasoningContent, "failed summary") {
		t.Fatalf("reasoning = %q, want the failed snapshot summary left out", resp.Choices[0].Message.ReasoningContent)
	}
}

func TestResponsesAPIStreamReadErrorAfterReasoningIsNotSuccess(t *testing.T) {
	const event = "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"thinking step\"}\n\n"
	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Proto:      "HTTP/1.1",
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(&responsesStreamPrefixThenErr{
				rest: []byte(event),
				err:  io.ErrUnexpectedEOF,
			}),
			Request: r,
		}, nil
	})}
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		client,
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "SSE stream read error") || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("err = %v, want the cut reported", err)
	}
	if resp == nil || resp.Choices[0].Message.ReasoningContent != "thinking step" {
		t.Fatalf("partial reasoning dropped: %#v", resp)
	}
	if resp.Choices[0].Message.Content != "" {
		t.Fatalf("content = %q, want no assistant text", resp.Choices[0].Message.Content)
	}
}

func TestResponsesAPIStreamFailedNumericCodeIsNotSwallowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.failed\ndata: {\"response\":{\"error\":{\"message\":\"upstream unavailable\",\"code\":503}}}\n\n")
	}))
	defer srv.Close()

	_, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "Responses API stream failed: upstream unavailable (code=503)") {
		t.Fatalf("err = %v, want numeric code 503", err)
	}
}

func TestResponsesAPIStreamToolArgumentsTooLargeReturnsPartialResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"thinking before huge args\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.added\ndata: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"bash\"}}\n\n")
		_, _ = fmt.Fprintf(w, "event: response.function_call_arguments.delta\ndata: {\"output_index\":0,\"delta\":%q}\n\n", strings.Repeat("x", guiMaxToolArgumentsBytes+1))
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "tool arguments too large for bash") {
		t.Fatalf("err = %v, want tool arguments too large", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("partial response was dropped with the error: %#v", resp)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "thinking before huge args" {
		t.Fatalf("reasoning_content = %q, want accumulated partial reasoning", got)
	}
	// The oversized args are not valid JSON, so the post-loop truncation
	// filter moves the partial call to TruncatedToolNames; either way it must
	// not be silently dropped with the error.
	choice := resp.Choices[0]
	if len(choice.Message.ToolCalls) == 0 && len(choice.TruncatedToolNames) == 0 {
		t.Fatalf("partial tool call was dropped: choice=%+v", choice)
	}
}

func TestResponsesAPIStreamReasoningSummaryPartAdded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_part.added\ndata: {\"part\":{\"type\":\"summary_text\",\"text\":\"Whole summary in one part.\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"Done.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Whole summary in one part."; got != want {
		t.Fatalf("reasoning_content = %q, want %q", got, want)
	}
	if got := streamed.String(); !strings.Contains(got, "\x01Whole summary in one part.") {
		t.Fatalf("summary part was not sent to thinking channel: %q", got)
	}
}

func TestResponsesAPIStreamReasoningSummaryPartAddedDoesNotDuplicateDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"delta\":\"Streamed summary.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_part.added\ndata: {\"part\":{\"type\":\"summary_text\",\"text\":\"Streamed summary.\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got, want := resp.Choices[0].Message.ReasoningContent, "Streamed summary."; got != want {
		t.Fatalf("reasoning_content = %q, want one copy of %q", got, want)
	}
}

func TestResponsesAPIStreamCommentHeartbeatResetsIdleTimer(t *testing.T) {
	previous := responsesSSEIdleTimeout
	responsesSSEIdleTimeout = 200 * time.Millisecond
	t.Cleanup(func() { responsesSSEIdleTimeout = previous })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		flusher.Flush()
		// Longer than the idle bound, but each comment arrives well inside it.
		// The comment has no blank line, so it is not an SSE event.
		deadline := time.Now().Add(700 * time.Millisecond)
		for time.Now().Before(deadline) {
			if _, err := fmt.Fprint(w, ": ping\n"); err != nil {
				return
			}
			flusher.Flush()
			time.Sleep(40 * time.Millisecond)
		}
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"ok\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := resp.Choices[0].Message.Content; got != "ok" {
		t.Fatalf("content = %q, want ok", got)
	}
}

func TestResponsesAPIStreamOutlivesRouteDeadlineAfterHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"hello \"}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(350 * time.Millisecond):
		}
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"there\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	parent, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = llm.WithOwnedRouteDeadline(parent, deadline)

	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		parent,
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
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

func responsesStutterDelta() string {
	raw, err := json.Marshal(map[string]string{"delta": strings.Repeat(".\n", reasoningStutterHaltCount)})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestResponsesAPIStreamReasoningStutterAbortsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "event: response.reasoning_summary_text.delta\ndata: %s\n\n", responsesStutterDelta())
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"should-not-bind\"}\n\n")
			_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n\n")
			flusher.Flush()
		}
	}))
	defer srv.Close()

	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed = %s, want the reasoning stutter to abort the body", elapsed)
	}
	if err != nil {
		t.Fatalf("stream error = %v, want an empty stop", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) != 0 {
		t.Fatalf("chant kept as the answer: %#v", msg)
	}
	if resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish_reason = %q, want stop", resp.Choices[0].FinishReason)
	}
}

func TestResponsesAPIStreamReasoningStutterKeepsParsedToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: response.output_item.added\ndata: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"bash\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.function_call_arguments.done\ndata: {\"output_index\":0,\"arguments\":\"{}\"}\n\n")
		_, _ = fmt.Fprintf(w, "event: response.reasoning_summary_text.delta\ndata: %s\n\n", responsesStutterDelta())
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"should-not-bind\"}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()

	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed = %s, want the reasoning stutter to abort the body", elapsed)
	}
	if err != nil {
		t.Fatalf("stream error = %v, want the parsed tool call", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
	msg := resp.Choices[0].Message
	if strings.Contains(msg.Content, "should-not-bind") || strings.Contains(msg.ReasoningContent, "should-not-bind") {
		t.Fatalf("later text bound after the halt: %#v", msg)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "bash" || msg.ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool call = %#v", msg.ToolCalls)
	}
}

func TestResponsesAPIStreamJSONCompatFeedsFiltersAndParsesToolCalls(t *testing.T) {
	body := `{"id":"resp_json","status":"completed","output":[` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"JSON answer"}]},` +
		`{"type":"reasoning","summary":[{"type":"summary_text","text":"JSON thoughts"}]},` +
		`{"type":"function_call","call_id":"call_json","name":"ssh","arguments":"{\"host\":\"example.com\"}"}` +
		`],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream: %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("response = %#v", resp)
	}
	choice := resp.Choices[0]
	if got := choice.Message.Content; got != "JSON answer" {
		t.Fatalf("content = %q, want JSON answer", got)
	}
	if got := streamed.String(); !strings.Contains(got, "JSON answer") || strings.Contains(got, "resp_json") {
		t.Fatalf("streamed = %q, want the parsed visible answer only", got)
	}
	if !strings.Contains(choice.Message.ReasoningContent, "JSON thoughts") {
		t.Fatalf("reasoning = %q, want JSON thoughts", choice.Message.ReasoningContent)
	}
	if choice.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", choice.FinishReason)
	}
	if len(choice.Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls = %#v", choice.Message.ToolCalls)
	}
	call := choice.Message.ToolCalls[0]
	if call.ID != "call_json" || call.Function.Name != "ssh" || !strings.Contains(call.Function.Arguments, `"host":"example.com"`) {
		t.Fatalf("tool call = %#v", call)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 7 {
		t.Fatalf("usage = %#v, want total_tokens 7", resp.Usage)
	}
}

func TestResponsesAPIStreamJSONCompatStalledBodyIdleTimeout(t *testing.T) {
	prior := responsesSSEIdleTimeout
	responsesSSEIdleTimeout = 80 * time.Millisecond
	t.Cleanup(func() { responsesSSEIdleTimeout = prior })

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"output":[`)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.CloseClientConnections()
		srv.Close()
	}()

	started := time.Now()
	_, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "llm_timeout") {
		t.Fatalf("err = %v, want llm_timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("elapsed = %s, want the liveness idle timeout rather than an indefinite wait", elapsed)
	}
}

func TestResponsesAPIStreamJSONCompatRouteDeadlineIsTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"output":[`)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.CloseClientConnections()
		srv.Close()
	}()

	parent, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	deadline, _ := parent.Deadline()
	parent = llm.WithOwnedRouteDeadline(parent, deadline)

	started := time.Now()
	_, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		parent,
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
	if got := llm.ClassifyLLMError(err); got != llm.LLMErrorStreamTimeout {
		t.Fatalf("class = %q (err=%v), want stream_timeout", got, err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed = %s, want the route deadline", elapsed)
	}
}

func TestResponsesAPIStreamErrorBodyStalledUsesLiveness(t *testing.T) {
	prior := responsesSSEIdleTimeout
	responsesSSEIdleTimeout = 80 * time.Millisecond
	t.Cleanup(func() { responsesSSEIdleTimeout = prior })

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"error":"partial`)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.CloseClientConnections()
		srv.Close()
	}()

	started := time.Now()
	_, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Key: "test-key", Model: "test-model", Protocol: "openai", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("stalled HTTP 500 body returned no error")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("elapsed = %s, want the liveness idle timeout rather than an indefinite wait", elapsed)
	}
}
