package llm

import "testing"

// Hub's OpenAI-compatible endpoint writes an SSE comment as the first byte
// of a streamed answer. A control-plane call reads the whole body and parses
// it as one completion, so the body it sees starts with ": ping" and the
// old "data:"-prefix test read it as JSON: every decision that provider made
// failed to parse, and the caller fell back to "this message is a new task".
func TestParseNonStreamOpenAIResponseBodyReadsCommentPrefixedSSE(t *testing.T) {
	body := ": ping\n" +
		"data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"kind\\\":\\\"stop\\\"}\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n"
	resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
	if err != nil {
		t.Fatalf("parse comment-prefixed SSE: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	if got, want := resp.Choices[0].Message.Content, `{"kind":"stop"}`; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
}

// The same body with leading blank lines and an event field first is still a
// stream.
func TestParseNonStreamOpenAIResponseBodyReadsEventPrefixedSSE(t *testing.T) {
	body := "\r\n\r\nevent: message\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n"
	resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
	if err != nil {
		t.Fatalf("parse event-prefixed SSE: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "ok" {
		t.Fatalf("content = %q, want %q", got, "ok")
	}
}

// A plain JSON answer stays JSON.
func TestParseNonStreamOpenAIResponseBodyKeepsJSON(t *testing.T) {
	body := `{"id":"chatcmpl-2","choices":[{"index":0,"message":{"role":"assistant","content":"plain"},"finish_reason":"stop"}]}`
	resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
	if err != nil {
		t.Fatalf("parse JSON: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "plain" {
		t.Fatalf("content = %q, want %q", got, "plain")
	}
}

// A body that is neither JSON nor an SSE stream still reports the parse
// failure instead of pretending it read an answer.
func TestParseNonStreamOpenAIResponseBodyRejectsBrokenBody(t *testing.T) {
	if _, err := ParseNonStreamOpenAIResponseBody([]byte("<html>gateway error</html>")); err == nil {
		t.Fatal("broken body parsed without an error")
	}
}
