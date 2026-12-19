package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestDoLLMRequestWithToolsStreamStripsProtocolTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"思考<｜begin\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"▁of▁sentence｜>完成\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"前文<｜begin\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"▁of▁sentence｜>正文<|place_holder_mm_\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"span_0442|>结尾\"},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer srv.Close()

	var tokens []string
	response, err := doLLMRequestWithToolsStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "deepseek-v4-flash"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(token string) { tokens = append(tokens, token) },
	)
	if err != nil {
		t.Fatalf("doLLMRequestWithToolsStream: %v", err)
	}
	if got := strings.Join(tokens, ""); strings.Contains(got, "<") || strings.Contains(got, "place_holder") {
		t.Fatalf("visible/reasoning stream leaked a protocol token: %q", got)
	}
	reasoning, visible := "", ""
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "\x01") {
			reasoning += strings.TrimPrefix(tok, "\x01")
		} else {
			visible += tok
		}
	}
	if visible != "前文正文结尾" {
		t.Fatalf("visible stream = %q, want 前文正文结尾", visible)
	}
	if reasoning != "思考完成" {
		t.Fatalf("reasoning stream = %q, want 思考完成", reasoning)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	msg := response.Choices[0].Message
	if msg.Content != "前文正文结尾" {
		t.Fatalf("final content = %q, want 前文正文结尾", msg.Content)
	}
	if msg.ReasoningContent != "思考完成" {
		t.Fatalf("final reasoning = %q, want 思考完成", msg.ReasoningContent)
	}
}

func TestDoLLMRequestWithToolsStreamHaltsDegenerateProtocolLoop(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"前文\"}}]}\n\n")
	for i := 0; i < 160; i++ {
		body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"" + token + "\"}}]}\n\n")
	}
	body.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"后文\"},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body.String()))
	}))
	defer srv.Close()

	var tokens []string
	response, err := doLLMRequestWithToolsStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "deepseek-v4-flash"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(token string) { tokens = append(tokens, token) },
	)
	if err != nil {
		t.Fatalf("doLLMRequestWithToolsStream: %v", err)
	}
	if got := strings.Join(tokens, ""); strings.Contains(got, "<|") || strings.Contains(got, "place_holder") {
		t.Fatalf("visible stream leaked a protocol token: %q", got)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	if got := response.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
}

func TestDoLLMRequestWithToolsStreamHaltsDegenerateAnthropicLoop(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_test\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"glm-5.3\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n")
	body.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"前文\"}}\n\n")
	for i := 0; i < 160; i++ {
		body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + token + "\"}}\n\n")
	}
	body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"后文\"}}\n\n")
	body.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
	body.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body.String()))
	}))
	defer srv.Close()

	var tokens []string
	response, err := doLLMRequestWithToolsStream(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "glm-5.3", Protocol: "anthropic", Key: "test-key"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(token string) { tokens = append(tokens, token) },
	)
	if err != nil {
		t.Fatalf("doLLMRequestWithToolsStream: %v", err)
	}
	if got := strings.Join(tokens, ""); strings.Contains(got, "<|") || strings.Contains(got, "place_holder") {
		t.Fatalf("visible stream leaked a protocol token: %q", got)
	}
	if response == nil || len(response.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", response)
	}
	if got := response.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
}
