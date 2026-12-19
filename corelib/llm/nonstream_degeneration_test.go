package llm

import (
	"strconv"
	"strings"
	"testing"
)

func nonStreamQuote(s string) string {
	return strconv.Quote(s)
}

func TestNonStreamResponsesTrimDegenerateTails(t *testing.T) {
	content := strings.Repeat("重复片段。", 120)
	reasoning := strings.Repeat("思考片段。", 120)
	const wantContent = "重复片段。"
	const wantReasoning = "思考片段。"

	t.Run("openai", func(t *testing.T) {
		body := `{"choices":[{"message":{"role":"assistant","content":` + nonStreamQuote(content) +
			`,"reasoning_content":` + nonStreamQuote(reasoning+"<|place_holder_mm_span_0442|>") +
			`},"finish_reason":"stop"}]}`
		resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
		if err != nil {
			t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != wantContent {
			t.Fatalf("content = %q, want %q", msg.Content, wantContent)
		}
		if msg.ReasoningContent != wantReasoning {
			t.Fatalf("reasoning = %q, want %q", msg.ReasoningContent, wantReasoning)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		body := `{"id":"msg_1","content":[{"type":"thinking","thinking":` + nonStreamQuote(reasoning) +
			`,"signature":"sig"},{"type":"text","text":` + nonStreamQuote(content) +
			`}],"stop_reason":"end_turn"}`
		resp, err := parseAnthropicResponseBody([]byte(body))
		if err != nil {
			t.Fatalf("parseAnthropicResponseBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != wantContent {
			t.Fatalf("content = %q, want %q", msg.Content, wantContent)
		}
		if msg.ReasoningContent != wantReasoning {
			t.Fatalf("reasoning = %q, want %q", msg.ReasoningContent, wantReasoning)
		}
	})

	t.Run("responses", func(t *testing.T) {
		body := `{"id":"resp_1","status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":` + nonStreamQuote(reasoning) +
			`}]},{"type":"message","content":[{"type":"output_text","text":` + nonStreamQuote(content) +
			`}]}]}`
		resp, err := ParseNonStreamResponsesAPIBody([]byte(body))
		if err != nil {
			t.Fatalf("ParseNonStreamResponsesAPIBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != wantContent {
			t.Fatalf("content = %q, want %q", msg.Content, wantContent)
		}
		if msg.ReasoningContent != wantReasoning {
			t.Fatalf("reasoning = %q, want %q", msg.ReasoningContent, wantReasoning)
		}
	})

	t.Run("batch-sse", func(t *testing.T) {
		var body strings.Builder
		for i := 0; i < 120; i++ {
			body.WriteString(`data: {"choices":[{"delta":{"content":"重复片段。","reasoning_content":"思考片段。"}}]}` + "\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		resp, err := ParseSSEToResponse([]byte(body.String()))
		if err != nil {
			t.Fatalf("ParseSSEToResponse: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != wantContent {
			t.Fatalf("content = %q, want %q", msg.Content, wantContent)
		}
		if msg.ReasoningContent != wantReasoning {
			t.Fatalf("reasoning = %q, want %q", msg.ReasoningContent, wantReasoning)
		}
	})
}

func TestNonStreamTaggedLoopTrimmedBeforeInlineThinkPeel(t *testing.T) {
	taggedLoop := strings.Repeat("<think>abcd</think>", 40)
	alternatingLoop := strings.Repeat("abcd<think>x</think>", 40)

	t.Run("openai-tagged-loop", func(t *testing.T) {
		body := `{"choices":[{"message":{"role":"assistant","content":` + nonStreamQuote(taggedLoop) + `},"finish_reason":"stop"}]}`
		resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
		if err != nil {
			t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != "" {
			t.Fatalf("content = %q, want empty visible answer", msg.Content)
		}
		if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
			t.Fatalf("reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
		}
	})

	t.Run("openai-alternating-loop", func(t *testing.T) {
		body := `{"choices":[{"message":{"role":"assistant","content":` + nonStreamQuote(alternatingLoop) + `},"finish_reason":"stop"}]}`
		resp, err := ParseNonStreamOpenAIResponseBody([]byte(body))
		if err != nil {
			t.Fatalf("ParseNonStreamOpenAIResponseBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != "abcd" {
			t.Fatalf("content = %q, want one trimmed unit %q", msg.Content, "abcd")
		}
	})

	t.Run("responses-tagged-loop", func(t *testing.T) {
		body := `{"id":"resp_1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":` + nonStreamQuote(taggedLoop) + `}]}]}`
		resp, err := ParseNonStreamResponsesAPIBody([]byte(body))
		if err != nil {
			t.Fatalf("ParseNonStreamResponsesAPIBody: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != "" {
			t.Fatalf("content = %q, want empty visible answer", msg.Content)
		}
		if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
			t.Fatalf("reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
		}
	})

	t.Run("batch-sse-tagged-loop", func(t *testing.T) {
		var body strings.Builder
		for i := 0; i < 40; i++ {
			body.WriteString(`data: {"choices":[{"delta":{"content":"<think>abcd</think>"}}]}` + "\n\n")
		}
		body.WriteString("data: [DONE]\n\n")
		resp, err := ParseSSEToResponse([]byte(body.String()))
		if err != nil {
			t.Fatalf("ParseSSEToResponse: %v", err)
		}
		msg := resp.Choices[0].Message
		if msg.Content != "" {
			t.Fatalf("content = %q, want empty visible answer", msg.Content)
		}
		if got := strings.TrimSpace(msg.ReasoningContent); got != "abcd" {
			t.Fatalf("reasoning = %q, want one trimmed unit %q", msg.ReasoningContent, "abcd")
		}
	})
}
