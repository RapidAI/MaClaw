package codegenproxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// A /v1/responses compact retry changes the upstream request body. The retried
// response must not be stored under the cache key derived from the original
// request, or later identical requests would replay a reply to a different
// prompt.
func TestOpenAIResponsesCompactRetryDoesNotStorePromptCache(t *testing.T) {
	const requestBody = `{"model":"qax-codegen/Auto","temperature":0,"input":[{"role":"system","content":"large system"},{"role":"assistant","content":"an earlier answer"},{"role":"user","content":"please answer latest"}]}`

	for _, stream := range []bool{false, true} {
		name := "non-stream"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			var upstreamHits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamHits.Add(1)
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode upstream request: %v", err)
					http.Error(w, "bad json", http.StatusBadRequest)
					return
				}
				messages, _ := payload["messages"].([]any)
				if len(messages) >= 3 {
					http.Error(w, `{"error":{"message":"invalid history"}}`, http.StatusBadRequest)
					return
				}
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"retry stream ok\"}}]}\n\n"))
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n"))
					_, _ = w.Write([]byte("data: [DONE]\n\n"))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"chatcmpl-retry","choices":[{"message":{"role":"assistant","content":"retried ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`))
			}))
			defer upstream.Close()

			srv, cancel := startTestServer(t)
			defer cancel()
			srv.SetClientAPIKey("local-key")
			srv.SetUpstream(upstream.URL, "fallback-key")
			srv.SetPromptCache(llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 32, MemoryMaxBytes: 1 << 20}))

			body := requestBody
			if stream {
				body = `{"model":"qax-codegen/Auto","temperature":0,"stream":true,"input":[{"role":"system","content":"large system"},{"role":"assistant","content":"an earlier answer"},{"role":"user","content":"please answer latest"}]}`
			}
			doReq := func() (*http.Response, []byte) {
				t.Helper()
				req, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr().String()+"/v1/responses", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer local-key")
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				payload, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				return resp, payload
			}

			for attempt := 1; attempt <= 2; attempt++ {
				resp, payload := doReq()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("attempt %d status=%d body=%s", attempt, resp.StatusCode, payload)
				}
				if resp.Header.Get("X-Cache") != "MISS" {
					t.Fatalf("attempt %d X-Cache=%q, want MISS (retried response must not be cached)", attempt, resp.Header.Get("X-Cache"))
				}
				want := []byte("retried ok")
				if stream {
					want = []byte("retry stream ok")
				}
				if !bytes.Contains(payload, want) {
					t.Fatalf("attempt %d body missing %q: %s", attempt, want, payload)
				}
			}
			if got := upstreamHits.Load(); got != 4 {
				t.Fatalf("upstream hits=%d, want 4 (each request retries once and is never served from cache)", got)
			}
			hits, misses := srv.CacheHitMiss()
			if hits != 0 || misses != 2 {
				t.Fatalf("cache hits/misses=%d/%d, want 0/2", hits, misses)
			}
		})
	}
}
