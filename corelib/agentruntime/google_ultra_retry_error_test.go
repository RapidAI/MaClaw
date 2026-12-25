package agentruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestGoogleUltraAllowanceIsNotRetriedAsTransient429(t *testing.T) {
	server := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(body))
		}))
	}
	call := func(t *testing.T, srv *httptest.Server) error {
		t.Helper()
		cfg := corelib.MaclawLLMConfig{URL: srv.URL, Key: "tok", Model: "gemini-4-hydrogen", Protocol: "google_interactions"}
		_, err := llm.DoGoogleInteractionsRequest(context.Background(), cfg, []interface{}{
			map[string]interface{}{"role": "user", "content": "Hi"},
		}, srv.Client(), llm.OpenAIChatRequestOptions{})
		if err == nil {
			t.Fatal("expected HTTP 429 error")
		}
		return err
	}

	allowanceBody := "{\"error\":{\"message\":\"You've reached your monthly Google AI Ultra allowance in third-party apps.\"}}"
	allowance := server(allowanceBody)
	defer allowance.Close()
	if err := call(t, allowance); IsRetryableLLMError(err) {
		t.Fatalf("monthly allowance must not be retryable: %v", err)
	}

	perMinuteBody := "{\"error\":{\"message\":\"Too many requests.\"}}"
	perMinute := server(perMinuteBody)
	defer perMinute.Close()
	if err := call(t, perMinute); !IsRetryableLLMError(err) {
		t.Fatalf("per-minute 429 must stay retryable: %v", err)
	}
}
