package guiapp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib"
)

func responsesStreamTestCfg(url string) corelib.MaclawLLMConfig {
	return corelib.MaclawLLMConfig{
		URL:      url,
		Key:      "test-key",
		Model:    "test-model",
		Protocol: "openai",
		WireAPI:  "responses",
	}
}

func TestResponsesAPIStreamStripsProtocolTokensAcrossDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"<|place_holder_mm_\"}\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"span_0442|>正文\"}\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"<｜begin▁of▁sentence｜>继续\"}\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, "data: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); got != "正文继续" {
		t.Fatalf("streamed = %q, want 正文继续", got)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "正文继续" {
		t.Fatalf("content = %q, want 正文继续", got)
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Fatalf("finish_reason = %q, want stop", got)
	}
}

func TestResponsesAPIStreamHaltsPeriodicDegenerationAndTrimsTail(t *testing.T) {
	const totalDeltas = 150
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < totalDeltas; i++ {
			if _, err := fmt.Fprint(w, "event: response.output_text.delta\n"); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, "data: {\"delta\":\"退化片段。\"}\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, "data: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("degeneration did not halt the stream early: elapsed=%s", elapsed)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "退化片段。" {
		t.Fatalf("content = %q, want one trimmed period", got)
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Fatalf("finish_reason = %q, want stop", got)
	}
	if got := utf8.RuneCountInString(streamed.String()); got >= totalDeltas*utf8.RuneCountInString("退化片段。") {
		t.Fatalf("stream forwarded the whole degenerate loop: %d runes", got)
	}
	if got := utf8.RuneCountInString(strings.TrimPrefix(streamed.String(), "\x01")); got > 700 {
		t.Fatalf("streamed prefix is not bounded: %d runes", got)
	}
}

func TestResponsesAPIStreamHaltsDegenerateReasoningAndStripsProtocolTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"<|place_holder_mm_\"}\n")
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"span_0442|>思考片段。\"}\n")
		for i := 0; i < 150; i++ {
			if _, err := fmt.Fprint(w, "event: response.reasoning_summary_text.delta\n"); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, "data: {\"delta\":\"思考片段。\"}\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, "data: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("reasoning degeneration did not halt the stream early: elapsed=%s", elapsed)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if got := msg.ReasoningContent; got != "思考片段。" {
		t.Fatalf("reasoning = %q, want one trimmed period", got)
	}
	if strings.Contains(msg.ReasoningContent, "<|") || strings.Contains(msg.Content, "<|") {
		t.Fatalf("protocol token leaked into response: %#v", msg)
	}
	panel := streamed.String()
	if strings.Contains(panel, "<|place_holder_mm_") || strings.Contains(panel, "span_0442|>") {
		t.Fatalf("protocol token leaked into reasoning panel: %q", panel)
	}
	if got := utf8.RuneCountInString(panel); got > 700 {
		t.Fatalf("reasoning panel is not bounded: %d runes", got)
	}
}

func TestResponsesAPIStreamKeepsFunctionCallBlocksHiddenAfterProtocolFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"hello<|FunctionCall\"}\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\n")
		_, _ = fmt.Fprint(w, "data: {\"delta\":\"Begin|>hidden-payload<|FunctionCallEnd|>\"}\n")
		_, _ = fmt.Fprint(w, "event: response.completed\n")
		_, _ = fmt.Fprint(w, "data: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); got != "hello" {
		t.Fatalf("streamed = %q, want hello; function-call block leaked after protocol filter moved", got)
	}
	content := resp.Choices[0].Message.Content
	if strings.Contains(content, "FunctionCall") || strings.Contains(content, "hidden-payload") {
		t.Fatalf("function-call block leaked into content: %q", content)
	}
}

func TestResponsesWSStreamKeepsFunctionCallBlocksHiddenAfterProtocolFilter(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		frames := []string{
			"{\"type\":\"response.output_text.delta\",\"delta\":\"hello<|FunctionCall\"}",
			"{\"type\":\"response.output_text.delta\",\"delta\":\"Begin|>hidden-payload<|FunctionCallEnd|>\"}",
			"{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}",
		}
		for _, frame := range frames {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	cfg := responsesStreamTestCfg(srv.URL)
	cfg.WireAPI = "responses_ws"
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if got := streamed.String(); got != "hello" {
		t.Fatalf("WS streamed = %q, want hello; function-call block leaked after protocol filter moved", got)
	}
	content := resp.Choices[0].Message.Content
	if strings.Contains(content, "FunctionCall") || strings.Contains(content, "hidden-payload") {
		t.Fatalf("WS function-call block leaked into content: %q", content)
	}
}

func TestResponsesAPIStreamHaltsHiddenProtocolTokenLoop(t *testing.T) {
	const totalDeltas = 150
	token := "<|place_holder_mm_span_0442|>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < totalDeltas; i++ {
			if _, err := fmt.Fprint(w, "event: response.output_text.delta\n"); err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "data: {\"delta\":%q}\n", token); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("hidden protocol-token loop did not halt the stream early: elapsed=%s", elapsed)
	}
	if got := streamed.String(); got != "" {
		t.Fatalf("hidden protocol tokens reached the visible stream: %q", got)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("hidden protocol tokens leaked into content: %q", got)
	}
}

func TestResponsesWSStreamHaltsHiddenProtocolTokenLoop(t *testing.T) {
	const totalDeltas = 150
	token := "<|place_holder_mm_span_0442|>"
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		frame := "{\"type\":\"response.output_text.delta\",\"delta\":\"" + token + "\"}"
		for i := 0; i < totalDeltas; i++ {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				return
			}
		}
		time.Sleep(2 * time.Second)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}"))
	}))
	defer srv.Close()

	cfg := responsesStreamTestCfg(srv.URL)
	cfg.WireAPI = "responses_ws"
	var streamed strings.Builder
	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("hidden protocol-token loop did not halt the WS stream early: elapsed=%s", elapsed)
	}
	if got := streamed.String(); got != "" {
		t.Fatalf("hidden WS protocol tokens reached the visible stream: %q", got)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("hidden WS protocol tokens leaked into content: %q", got)
	}
}

func TestResponsesAPIStreamTrimsInlineThinkLaneAfterRawHalt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < 40; i++ {
			if _, err := fmt.Fprint(w, "event: response.output_text.delta\n"); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, "data: {\"delta\":\"<think>abcd</think>\"}\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"delta\":\"after-loop\"}\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"response\":{\"status\":\"completed\"}}\n")
	}))
	defer srv.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesAPILLMRequestStream(
		context.Background(),
		responsesStreamTestCfg(srv.URL),
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesAPILLMRequestStream returned error: %v", err)
	}
	if strings.Contains(streamed.String(), "after-loop") {
		t.Fatalf("halted inline-think loop kept streaming: %q", streamed.String())
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "" {
		t.Fatalf("halted inline-think loop leaked content=%q", msg.Content)
	}
	if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
		t.Fatalf("reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
	}
}

func TestResponsesWSStreamTrimsInlineThinkLaneAfterRawHalt(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		for i := 0; i < 40; i++ {
			frame := "{\"type\":\"response.output_text.delta\",\"delta\":\"<think>abcd</think>\"}"
			if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
				return
			}
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte("{\"type\":\"response.output_text.delta\",\"delta\":\"after-loop\"}"))
		_ = conn.WriteMessage(websocket.TextMessage, []byte("{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}"))
	}))
	defer srv.Close()

	cfg := responsesStreamTestCfg(srv.URL)
	cfg.WireAPI = "responses_ws"
	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if strings.Contains(streamed.String(), "after-loop") {
		t.Fatalf("halted WS inline-think loop kept streaming: %q", streamed.String())
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "" {
		t.Fatalf("halted WS inline-think loop leaked content=%q", msg.Content)
	}
	if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
		t.Fatalf("WS reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
	}
}

func TestLocalLLMCacheParseStoredResponseSanitizesDirtyReplay(t *testing.T) {
	body := fmt.Sprintf(
		"{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":%q,\"reasoning_content\":\"<｜begin▁of▁sentence｜>思考\"},\"finish_reason\":\"stop\"}]}",
		strings.Repeat("退化片段。", 120),
	)
	resp, err := localLLMCacheParseStoredResponse([]byte(body))
	if err != nil {
		t.Fatalf("localLLMCacheParseStoredResponse: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if msg.Content != "退化片段。" {
		t.Fatalf("cached content = %q, want one trimmed period", msg.Content)
	}
	if msg.ReasoningContent != "思考" {
		t.Fatalf("cached reasoning = %q, want protocol token stripped", msg.ReasoningContent)
	}
}

func TestLocalLLMCacheParseResponseSanitizesFreshAndSharedReads(t *testing.T) {
	body := fmt.Sprintf(
		"{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":%q,\"reasoning_content\":\"<|begin▁of▁sentence|>思考\"},\"finish_reason\":\"stop\"}]}",
		strings.Repeat("退化片段。", 120),
	)
	resp, err := localLLMCacheParseResponse([]byte(body))
	if err != nil {
		t.Fatalf("localLLMCacheParseResponse: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	msg := resp.Choices[0].Message
	if msg.Content != "退化片段。" {
		t.Fatalf("fresh/shared cached content = %q, want one trimmed period", msg.Content)
	}
	if msg.ReasoningContent != "思考" {
		t.Fatalf("fresh/shared cached reasoning = %q, want protocol token stripped", msg.ReasoningContent)
	}
}

func TestDoLLMRequestStreamStripsProtocolTokensOnOpenAIPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"<|place_holder_mm_\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"span_0442|>可读正文\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"<｜begin▁of▁sentence｜>\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"思考完成\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doLLMRequestStream(
		context.Background(),
		streamTestConfig(server.URL),
		llmEndpointCategoryMainStream,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		func(delta string) { streamed.WriteString(delta) },
		&llmStreamMetrics{},
	)
	if err != nil {
		t.Fatalf("doLLMRequestStream: %v", err)
	}
	if strings.Contains(streamed.String(), "<|") || strings.Contains(streamed.String(), "<｜") {
		t.Fatalf("streamed leaked protocol token: %q", streamed.String())
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "可读正文" {
		t.Fatalf("content = %q, want 可读正文", msg.Content)
	}
	if strings.Contains(msg.ReasoningContent, "<｜") || !strings.Contains(msg.ReasoningContent, "思考完成") {
		t.Fatalf("reasoning = %q, want cleaned reasoning", msg.ReasoningContent)
	}
}

func TestDoLLMRequestStreamTrimsTagDilutedVisibleLoopTail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := "data: {\"choices\":[{\"delta\":{\"content\":\"abcd<think>x</think>\"}}]}\n\n"
		for i := 0; i < 40; i++ {
			_, _ = fmt.Fprint(w, chunk)
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"after-loop\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var streamed strings.Builder
	resp, err := (&IMMessageHandler{}).doLLMRequestStream(
		context.Background(),
		streamTestConfig(server.URL),
		llmEndpointCategoryMainStream,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		server.Client(),
		func(delta string) { streamed.WriteString(delta) },
		&llmStreamMetrics{},
	)
	if err != nil {
		t.Fatalf("doLLMRequestStream: %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	msg := resp.Choices[0].Message
	if msg.Content != "abcd" {
		t.Fatalf("content = %q, want one trimmed unit %q", msg.Content, "abcd")
	}
	if strings.Contains(streamed.String(), "after-loop") || strings.Contains(msg.Content, "after-loop") {
		t.Fatalf("halted loop kept reading: streamed=%q content=%q", streamed.String(), msg.Content)
	}
}

func TestResponsesWSStreamStripsProtocolTokensAndHaltsDegeneration(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		writeFrame := func(frame string) bool {
			return conn.WriteMessage(websocket.TextMessage, []byte(frame)) == nil
		}
		if !writeFrame("{\"type\":\"response.output_text.delta\",\"delta\":\"<|place_holder_mm_\"}") {
			return
		}
		if !writeFrame("{\"type\":\"response.output_text.delta\",\"delta\":\"span_0442|>开头\"}") {
			return
		}
		for i := 0; i < 150; i++ {
			if !writeFrame("{\"type\":\"response.output_text.delta\",\"delta\":\"退化片段。\"}") {
				return
			}
		}
		time.Sleep(2 * time.Second)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("{\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}"))
	}))
	defer srv.Close()

	cfg := responsesStreamTestCfg(srv.URL)
	cfg.WireAPI = "responses_ws"
	var streamed strings.Builder
	started := time.Now()
	resp, err := (&IMMessageHandler{}).doResponsesWSLLMRequestStream(
		context.Background(),
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		nil,
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("doResponsesWSLLMRequestStream returned error: %v", err)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("WS degeneration did not halt early: elapsed=%s", elapsed)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices len = %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "开头退化片段。" {
		t.Fatalf("content = %q, want 开头退化片段。", got)
	}
	if strings.Contains(streamed.String(), "<|place_holder_mm_") || strings.Contains(streamed.String(), "span_0442|>") {
		t.Fatalf("WS stream leaked protocol token: %q", streamed.String())
	}
}
