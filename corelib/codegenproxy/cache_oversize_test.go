package codegenproxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// A cache-eligible non-streaming response larger than the cache limit must be
// forwarded to the client intact and simply skipped for storage.
func TestOpenAIChatPromptCacheOversizeResponsePassesThroughIntact(t *testing.T) {
	const oversize = 2*1024*1024 + 1024
	upstreamBody := []byte(`{"id":"chatcmpl-big","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"` +
		strings.Repeat("x", oversize) +
		`"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":9,"total_tokens":16}}`)
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(upstreamBody)
	}))
	defer upstream.Close()

	srv, cancel := startTestServer(t)
	defer cancel()
	srv.SetClientAPIKey("local-key")
	srv.SetUpstream(upstream.URL, "fallback-key")
	srv.SetPromptCache(llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 8, MemoryMaxBytes: 1 << 20}))

	doReq := func() ([]byte, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost,
			"http://"+srv.Addr().String()+"/v1/chat/completions",
			strings.NewReader(`{"model":"qax-codegen/Auto","messages":[{"role":"user","content":"please return a huge answer"}],"temperature":0}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer local-key")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			sample := body
			if len(sample) > 256 {
				sample = sample[:256]
			}
			t.Fatalf("status=%d body=%s", resp.StatusCode, sample)
		}
		return body, resp.Header.Get("X-Cache")
	}

	first, cacheHeader := doReq()
	if !bytes.Equal(first, upstreamBody) {
		t.Fatalf("oversized response was altered: got %d bytes, want %d bytes", len(first), len(upstreamBody))
	}
	if cacheHeader != "MISS" {
		t.Fatalf("first X-Cache=%q, want MISS", cacheHeader)
	}
	second, cacheHeader := doReq()
	if !bytes.Equal(second, upstreamBody) {
		t.Fatalf("second oversized response was altered: got %d bytes, want %d bytes", len(second), len(upstreamBody))
	}
	if cacheHeader != "MISS" {
		t.Fatalf("oversized response should not be cached: X-Cache=%q", cacheHeader)
	}
	if got := upstreamHits.Load(); got != 2 {
		t.Fatalf("upstream hits=%d, want 2", got)
	}
}
