package llmservice

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func TestBuildServiceGroupCacheKeyUsesSharedNormalization(t *testing.T) {
	base := map[string]any{
		"model": "gpt-4",
		"messages": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "hello"},
			}},
		},
	}
	noisy := map[string]any{
		"model":       "gpt-4",
		"stream":      true,
		"user":        "user-1",
		"metadata":    map[string]any{"trace_id": "abc"},
		"temperature": 0,
		"top_p":       1,
		"n":           1,
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "hello", "cache_control": map[string]any{"type": "ephemeral"}},
				},
			},
		},
	}
	if a, b := buildServiceGroupCacheKey("g1", "gpt-4", base), buildServiceGroupCacheKey("g1", "gpt-4", noisy); a == "" || a != b {
		t.Fatalf("equivalent requests diverged: %q vs %q", a, b)
	}
	if got := buildServiceGroupCacheKey("g1", "gpt-4", map[string]any{"model": "gpt-4", "messages": []any{}, "temperature": 0.7}); got != "" {
		t.Fatalf("non-deterministic request got cache key %q, want bypass", got)
	}
	if got := buildServiceGroupCacheKey("g1", "gpt-4", map[string]any{"model": "gpt-4", "messages": []any{}, "logprobs": true}); got != "" {
		t.Fatalf("logprobs request got cache key %q, want bypass", got)
	}
	otherGroup := buildServiceGroupCacheKey("g2", "gpt-4", base)
	if otherGroup == "" || otherGroup == buildServiceGroupCacheKey("g1", "gpt-4", base) {
		t.Fatalf("service group must scope the key: %q", otherGroup)
	}
	otherModel := buildServiceGroupCacheKey("g1", "gpt-4o", base)
	if otherModel == "" || otherModel == buildServiceGroupCacheKey("g1", "gpt-4", base) {
		t.Fatalf("model must scope the key: %q", otherModel)
	}
}

func TestHandleProxyRequestSkipsStoringNonCacheableResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	svc := NewService(&mockSystemSettings{})
	if err := svc.SaveRegistry(context.Background(), &Registry{
		Providers: []llmpool.ProviderConfig{{ID: "live", Name: "Live", APIURL: upstream.URL}},
		ServiceGroups: []llmpool.ServiceGroup{{
			ID: "g1", Name: "G1",
			Models: []llmpool.ModelConfig{{Name: "gpt-4", ProviderConfigs: []llmpool.ModelProviderConfig{{ProviderID: "live"}}}},
		}},
	}); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	body := map[string]any{"model": "gpt-4", "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
	cache := llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 10})
	cfg := &ProxyConfig{Service: svc, AuthChecker: NewAuthorizationChecker(&mockAuthRepo{}), Cache: cache, HTTPClient: upstream.Client()}
	resp, err := HandleProxyRequest(context.Background(), cfg, &ProxyRequest{Body: body})
	if err != nil {
		t.Fatalf("HandleProxyRequest() error = %v", err)
	}
	if resp.CacheHit {
		t.Fatalf("resp = %#v, want live dispatch", resp)
	}
	key := buildServiceGroupCacheKey("g1", "gpt-4", body)
	if entry, err := cache.Get(context.Background(), key); err != nil || entry != nil {
		t.Fatalf("tool-call response should not be cached: entry=%#v err=%v", entry, err)
	}
}

func TestHandleProxyRequestCacheHitWhenRouteLogicalModelDiffers(t *testing.T) {
	var upstreamHits int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"cached answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`))
	}))
	defer upstream.Close()

	svc := NewService(&mockSystemSettings{})
	if err := svc.SaveRegistry(context.Background(), &Registry{
		Providers: []llmpool.ProviderConfig{{ID: "live", Name: "Live", APIURL: upstream.URL}},
		ServiceGroups: []llmpool.ServiceGroup{{
			ID: "g1", Name: "G1",
			Models: []llmpool.ModelConfig{{
				Name: "gpt-4",
				// A route whose upstream model is an official tier makes
				// proxyRouteDispatch resolve logicalModel="official-mid" while
				// the request-level model stays "gpt-4".
				ProviderConfigs: []llmpool.ModelProviderConfig{{ProviderID: "live", Model: "official-mid"}},
			}},
		}},
	}); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	cache := llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 10})
	cfg := &ProxyConfig{Service: svc, AuthChecker: NewAuthorizationChecker(&mockAuthRepo{}), Cache: cache, HTTPClient: upstream.Client()}
	call := func() *ProxyResponse {
		body := map[string]any{"model": "gpt-4", "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
		resp, err := HandleProxyRequest(context.Background(), cfg, &ProxyRequest{Body: body})
		if err != nil {
			t.Fatalf("HandleProxyRequest() error = %v", err)
		}
		return resp
	}
	if first := call(); first.CacheHit {
		t.Fatalf("first request resp = %#v, want live dispatch", first)
	}
	storedKey := buildServiceGroupCacheKey("g1", "gpt-4", map[string]any{"model": "gpt-4", "messages": []any{map[string]any{"role": "user", "content": "hello"}}})
	entry, getErr := cache.Get(context.Background(), storedKey)
	if getErr != nil || entry == nil {
		t.Fatalf("cache entry after first request = %#v err=%v", entry, getErr)
	}
	if entry.ExpiresAt == nil || !entry.ExpiresAt.After(time.Now().UTC()) {
		t.Fatalf("cache entry expires_at = %v, want future TTL", entry.ExpiresAt)
	}
	if second := call(); !second.CacheHit {
		t.Fatalf("second identical request resp = %#v, want cache hit", second)
	}
	if got := atomic.LoadInt32(&upstreamHits); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}
}

func TestHandleProxyRequestDropsInvalidCachedPayload(t *testing.T) {
	var upstreamHits int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-live","choices":[{"index":0,"message":{"role":"assistant","content":"live answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer upstream.Close()

	svc := NewService(&mockSystemSettings{})
	if err := svc.SaveRegistry(context.Background(), &Registry{
		Providers: []llmpool.ProviderConfig{{ID: "live", Name: "Live", APIURL: upstream.URL}},
		ServiceGroups: []llmpool.ServiceGroup{{
			ID: "g1", Name: "G1",
			Models: []llmpool.ModelConfig{{Name: "gpt-4", ProviderConfigs: []llmpool.ModelProviderConfig{{ProviderID: "live"}}}},
		}},
	}); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	body := map[string]any{"model": "gpt-4", "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
	key := buildServiceGroupCacheKey("g1", "gpt-4", body)
	cache := llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 10})
	cfg := &ProxyConfig{Service: svc, AuthChecker: NewAuthorizationChecker(&mockAuthRepo{}), Cache: cache, HTTPClient: upstream.Client()}
	for _, payload := range []string{
		`{"error":{"message":"upstream rejected"}}`,
		`{"choices":[{"message":{"content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
	} {
		if err := cache.Put(context.Background(), &llmpool.CacheEntry{CacheKey: key, ProviderID: "live", Model: "gpt-4", Payload: []byte(payload)}); err != nil {
			t.Fatalf("cache put: %v", err)
		}
		resp, err := HandleProxyRequest(context.Background(), cfg, &ProxyRequest{Body: body})
		if err != nil {
			t.Fatalf("HandleProxyRequest() error = %v", err)
		}
		if resp.CacheHit {
			t.Fatalf("poisoned entry served as hit: %#v", resp)
		}
		if !bytes.Contains(resp.Body, []byte("live answer")) {
			t.Fatalf("body = %s, want live answer", resp.Body)
		}
	}
	if got := atomic.LoadInt32(&upstreamHits); got != 2 {
		t.Fatalf("upstream hits = %d, want 2", got)
	}
}

func TestProxyRequestStreamingSurvivesStreamFieldRemoval(t *testing.T) {
	req := &ProxyRequest{Body: map[string]any{"stream": true}}
	if !proxyRequestStreaming(req) {
		t.Fatal("proxyRequestStreaming() = false before strip")
	}
	req.requestedStream = req.Body["stream"].(bool)
	delete(req.Body, "stream")
	if !proxyRequestStreaming(req) {
		t.Fatal("proxyRequestStreaming() = false after HandleProxyRequest strips stream")
	}
	if proxyRequestStreaming(&ProxyRequest{Body: map[string]any{}}) {
		t.Fatal("proxyRequestStreaming() = true without a stream flag")
	}
}
