package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteOpenAIChatCompletionAsSSE(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"id":"chatcmpl-123","object":"chat.completion","created":1700000000,"model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"Hello from OAuth"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`
	writeOpenAIChatCompletionAsSSE(rec, []byte(body))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	out := rec.Body.String()
	if !strings.Contains(out, `"chat.completion.chunk"`) || !strings.Contains(out, `"Hello from OAuth"`) || !strings.Contains(out, `"finish_reason":"stop"`) || !strings.Contains(out, `data: [DONE]`) {
		t.Fatalf("unexpected SSE output: %s", out)
	}
}
