package corelib

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var errTestLeaderFailed = errors.New("leader failed")

func TestLLMPromptCacheableRejectsLogprobsRequests(t *testing.T) {
	opts := LLMPromptCacheOptions{Enabled: true, NormalizeDeterministicParams: true}
	body := func(extra map[string]any) map[string]any {
		out := map[string]any{
			"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	if d := LLMPromptCacheable(body(map[string]any{"logprobs": true}), opts); d.Cacheable || d.Reason != "logprobs" {
		t.Fatalf("logprobs=true decision = %+v, want bypass logprobs", d)
	}
	if d := LLMPromptCacheable(body(map[string]any{"top_logprobs": 3}), opts); d.Cacheable || d.Reason != "logprobs" {
		t.Fatalf("top_logprobs=3 decision = %+v, want bypass logprobs", d)
	}
	if d := LLMPromptCacheable(body(map[string]any{"logprobs": false, "top_logprobs": 0}), opts); !d.Cacheable {
		t.Fatalf("default logprobs noise should stay cacheable: %+v", d)
	}
}

func TestLLMPromptCacheKeyIgnoresAnthropicCacheControl(t *testing.T) {
	opts := LLMPromptCacheOptions{
		Enabled:                      true,
		NormalizeDeterministicParams: true,
		IgnoreModelField:             true,
		IgnoreUserField:              true,
		IgnoreMetadataField:          true,
	}
	messages := []any{
		map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "hello"},
			},
		},
	}
	withHint := map[string]any{
		"model":    "claude-test",
		"messages": messages,
		"system": []any{
			map[string]any{"type": "text", "text": "stable system prompt", "cache_control": map[string]any{"type": "ephemeral"}},
		},
		"tools": []any{
			map[string]any{"name": "ping", "description": "ping", "input_schema": map[string]any{"type": "object"}, "cache_control": map[string]any{"type": "ephemeral"}},
		},
	}
	withoutHint := map[string]any{
		"model":    "claude-test",
		"messages": messages,
		"system": []any{
			map[string]any{"type": "text", "text": "stable system prompt"},
		},
		"tools": []any{
			map[string]any{"name": "ping", "description": "ping", "input_schema": map[string]any{"type": "object"}},
		},
	}
	keyHint, _, err := LLMPromptCacheKey("scope", "claude-test", withHint, opts)
	if err != nil {
		t.Fatalf("keyHint: %v", err)
	}
	keyPlain, _, err := LLMPromptCacheKey("scope", "claude-test", withoutHint, opts)
	if err != nil {
		t.Fatalf("keyPlain: %v", err)
	}
	if keyHint != keyPlain {
		t.Fatalf("cache_control changed the cache key: %q vs %q", keyHint, keyPlain)
	}
	normalized := NormalizeLLMPromptCacheBody(withHint, opts)
	raw, err := json.Marshal(normalized)
	if err != nil {
		t.Fatalf("marshal normalized body: %v", err)
	}
	if strings.Contains(string(raw), "cache_control") {
		t.Fatalf("normalized body still contains cache_control: %s", raw)
	}
}

func TestLLMPromptResponseCacheSingleflightWaiterRefillsAfterLeaderError(t *testing.T) {
	cfg := DefaultLLMPromptCacheConfig().WithDefaults()
	cfg.TTLSeconds = 60
	cfg.SingleflightWaitTimeoutMS = 1000
	cache := NewLLMPromptResponseCache(t.TempDir())
	entered := make(chan struct{})
	joined := make(chan struct{})
	release := make(chan struct{})
	cache.waiterHook = func() { close(joined) }
	leaderDone := make(chan error, 1)
	go func() {
		_, _, _, err := cache.DoSingleflightWithSharedStore(context.Background(), "key", cfg, func() ([]byte, bool, error) {
			close(entered)
			<-release
			return nil, false, errTestLeaderFailed
		})
		leaderDone <- err
	}()
	<-entered
	waiterDone := make(chan struct {
		body   string
		shared bool
		err    error
	}, 1)
	go func() {
		body, shared, _, err := cache.DoSingleflightWithSharedStore(context.Background(), "key", cfg, func() ([]byte, bool, error) {
			return []byte("own-fill"), true, nil
		})
		waiterDone <- struct {
			body   string
			shared bool
			err    error
		}{body: string(body), shared: shared, err: err}
	}()
	<-joined
	close(release)
	if err := <-leaderDone; err == nil {
		t.Fatal("leader error = nil, want sentinel error")
	}
	got := <-waiterDone
	if got.err != nil || got.body != "own-fill" || got.shared {
		t.Fatalf("waiter = %q shared=%v err=%v, want own-fill/false/nil", got.body, got.shared, got.err)
	}
	if cached, ok := cache.Get("key", cfg); !ok || string(cached) != "own-fill" {
		t.Fatalf("cache after waiter refill = %q/%v, want own-fill/true", cached, ok)
	}
}

func TestLLMPromptCacheKeyCollapsesTextContentRepresentations(t *testing.T) {
	opts := LLMPromptCacheOptions{Enabled: true, NormalizeDeterministicParams: true}
	plain := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "hello"}},
		"system":   "stable system",
	}
	blocks := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "hello"},
		}}},
		"system": []any{map[string]any{"type": "text", "text": "stable system"}},
	}
	keyPlain, _, err := LLMPromptCacheKey("m", "m", plain, opts)
	if err != nil {
		t.Fatalf("keyPlain: %v", err)
	}
	keyBlocks, _, err := LLMPromptCacheKey("m", "m", blocks, opts)
	if err != nil {
		t.Fatalf("keyBlocks: %v", err)
	}
	if keyPlain != keyBlocks {
		t.Fatalf("single text-block representation changed the key: %q vs %q", keyPlain, keyBlocks)
	}
	multiPart := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "hello"},
			map[string]any{"type": "text", "text": "world"},
		}}},
	}
	keyMulti, _, err := LLMPromptCacheKey("m", "m", multiPart, opts)
	if err != nil {
		t.Fatalf("keyMulti: %v", err)
	}
	if keyMulti == keyPlain {
		t.Fatalf("multi-part content collapsed into single text key: %q", keyMulti)
	}
	withImage := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
		}}},
	}
	keyImage, _, err := LLMPromptCacheKey("m", "m", withImage, opts)
	if err != nil {
		t.Fatalf("keyImage: %v", err)
	}
	if keyImage == keyPlain {
		t.Fatalf("image part collapsed into text key: %q", keyImage)
	}
}
