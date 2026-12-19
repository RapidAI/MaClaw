package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestResponsesStreamStripsProtocolTokensAndHaltsDegeneration(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString("event: response.reasoning_text.delta\ndata: {\"delta\":\"思考" + token + "结束\"}\n\n")
	body.WriteString("event: response.output_text.delta\ndata: {\"delta\":\"前文\"}\n\n")
	for i := 0; i < 160; i++ {
		body.WriteString("event: response.output_text.delta\ndata: {\"delta\":\"" + token + "\"}\n\n")
	}
	body.WriteString("event: response.output_text.delta\ndata: {\"delta\":\"后文\"}\n\n")
	body.WriteString("event: response.completed\ndata: {\"response\":{}}\n\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body.String()))
	}))
	defer srv.Close()

	var streamed, reasoning strings.Builder
	resp, err := DoResponsesAPIRequestStreamWithOptions(
		context.Background(),
		corelib.MaclawLLMConfig{URL: srv.URL, Model: "test", WireAPI: "responses"},
		[]interface{}{map[string]interface{}{"role": "user", "content": "test"}},
		nil,
		srv.Client(),
		func(delta string) { streamed.WriteString(delta) },
		func(delta string) { reasoning.WriteString(delta) },
		ResponsesAPIRequestOptions{},
	)
	if err != nil {
		t.Fatalf("DoResponsesAPIRequestStreamWithOptions: %v", err)
	}
	if strings.Contains(streamed.String(), "<|") || strings.Contains(streamed.String(), "place_holder") {
		t.Fatalf("protocol token leaked to visible stream: %q", streamed.String())
	}
	if strings.Contains(reasoning.String(), "<|") || strings.Contains(reasoning.String(), "place_holder") {
		t.Fatalf("protocol token leaked to reasoning stream: %q", reasoning.String())
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "思考结束" {
		t.Fatalf("final reasoning = %q, want 思考结束", got)
	}
}

func TestGoogleNonStreamKeepsRepeatedUnits(t *testing.T) {
	repeated := strings.Repeat("ab", 1000)
	body := `{"candidates":[{"content":{"parts":[{"text":"` + repeated + `"}]},"finishReason":"STOP"}]}`
	resp, err := ParseGoogleGenerateContent([]byte(body))
	if err != nil {
		t.Fatalf("ParseGoogleGenerateContent: %v", err)
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := resp.Choices[0].Message.Content; got != repeated {
		t.Fatalf("non-stream content was trimmed: len=%d, want %d", len(got), len(repeated))
	}
}

func TestGoogleStreamStripsProtocolTokensAndHaltsDegeneration(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"前文\"}]}}]}\n\n")
	for i := 0; i < 160; i++ {
		body.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"" + token + "\"}]}}]}\n\n")
	}
	body.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"后文\"}]},\"finishReason\":\"STOP\"}]}\n\n")

	var streamed strings.Builder
	resp, err := parseGoogleGenerateContentStream(strings.NewReader(body.String()), func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if err != nil {
		t.Fatalf("parseGoogleGenerateContentStream: %v", err)
	}
	if strings.Contains(streamed.String(), "<|") || strings.Contains(streamed.String(), "place_holder") {
		t.Fatalf("protocol token leaked to visible stream: %q", streamed.String())
	}
	if resp == nil || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if got := resp.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
}
