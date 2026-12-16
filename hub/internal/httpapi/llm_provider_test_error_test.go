package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMProviderTestSurfacesStructuredUpstreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"request must not carry both auth headers"}}`))
	}))
	defer upstream.Close()

	payload := map[string]any{
		"id":       "bedrock-like",
		"name":     "Bedrock Like",
		"api_url":  upstream.URL,
		"api_key":  "test-key",
		"model":    "claude-test",
		"protocol": "anthropic",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/llm/providers/test", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	TestLLMProviderHandler(nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v body=%s", err, rec.Body.String())
	}
	if resp.Success {
		t.Fatalf("success = true, want false: %s", rec.Body.String())
	}
	if !strings.Contains(resp.Error, "request must not carry both auth headers") {
		t.Fatalf("error should include upstream reason, got %q", resp.Error)
	}
	if strings.Contains(resp.Error, "body_len") {
		t.Fatalf("error should not fall back to body_len, got %q", resp.Error)
	}
}
