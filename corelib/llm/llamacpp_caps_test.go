package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func resetLlamaCppCapsStateForTest(t *testing.T) {
	t.Helper()
	llamaCppPropsWG.Wait()
	llamaCppKnownServers = sync.Map{}
	llamaCppPropsCache = sync.Map{}
	llamaCppPropsInflight = sync.Map{}
	t.Cleanup(func() {
		llamaCppPropsWG.Wait()
		llamaCppKnownServers = sync.Map{}
		llamaCppPropsCache = sync.Map{}
		llamaCppPropsInflight = sync.Map{}
	})
}

func TestLlamaCppPassiveDiscoveryNeverProbesUnknownEndpoints(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	var propsHits atomic.Int32
	var chatHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/props" {
			propsHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"build_info":"b13493-test","chat_template_caps":{"supports_preserve_reasoning":true}}`))
			return
		}
		chatHits.Add(1)
		var req map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("non-chat request hit catch-all model handler: %v", err)
			http.Error(w, "bad body", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","model":"glimmer","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer", Protocol: "openai"}
	// Before any llama.cpp response has been seen, neither prompt-time strict
	// lookup nor request-build reasoning lookup may hit /props.
	if LlamaCppStrictToolListParser(cfg) || LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("unknown endpoint classified as llama.cpp before any response")
	}
	_ = buildOpenAIChatRequestBody(cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, OpenAIChatRequestOptions{})
	if propsHits.Load() != 0 {
		t.Fatalf("/props was probed before endpoint confirmed llama.cpp: hits=%d", propsHits.Load())
	}

	resp, err := DoOpenAIRequestWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), OpenAIChatRequestOptions{})
	if err != nil || resp == nil {
		t.Fatalf("chat request failed: %v", err)
	}
	// This mock did not emit a llama.cpp system_fingerprint: still never probed.
	if propsHits.Load() != 0 || LlamaCppStrictToolListParser(cfg) {
		t.Fatal("mock without llama.cpp fingerprint triggered /props or strict classification")
	}
	if chatHits.Load() != 1 {
		t.Fatalf("chat hits = %d", chatHits.Load())
	}
}

func TestLlamaCppFingerprintLearnedFromNonStreamAndPreservesReasoning(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	var propsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/props" {
			propsHits.Add(1)
			_, _ = w.Write([]byte(`{"build_info":"b13493-test","chat_template_caps":{"supports_preserve_reasoning":true}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"r1","model":"Muse.gguf","system_fingerprint":"b13493-f0f7823a7","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer_1_5"}
	if _, err := DoOpenAIRequestWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), OpenAIChatRequestOptions{}); err != nil {
		t.Fatal(err)
	}
	if !LlamaCppStrictToolListParser(cfg) {
		t.Fatal("endpoint not recognized after llama.cpp system_fingerprint response")
	}
	// strict lookup alone must not fetch /props
	if propsHits.Load() != 0 {
		t.Fatalf("strict lookup fetched /props unnecessarily: %d", propsHits.Load())
	}

	messages := []interface{}{
		map[string]interface{}{"role": "user", "content": "查天气"},
		map[string]interface{}{"role": "assistant", "content": "好的", "reasoning_content": "先查一下工具"},
	}
	// First call triggers the background /props fill without blocking.
	_ = buildOpenAIChatRequestBody(cfg, messages, OpenAIChatRequestOptions{Stream: true})
	waitForLlamaCppPropsCacheForTest(t, llamaCppPropsURL(cfg.URL))
	for i := 0; i < 3; i++ {
		body := buildOpenAIChatRequestBody(cfg, messages, OpenAIChatRequestOptions{Stream: true})
		assistant := body["messages"].([]interface{})[1].(map[string]interface{})
		if got := assistant["reasoning_content"]; got != "先查一下工具" {
			t.Fatalf("assistant reasoning_content = %v, want preserved after template caps cached", got)
		}
	}
	if propsHits.Load() != 1 {
		t.Fatalf("/props fetches = %d, want 1 cached fetch", propsHits.Load())
	}

	// Non-llama build fingerprint format must not match.
	if _, _, ok := llamaCppEndpointEligible(corelib.MaclawLLMConfig{URL: "https://hub.mypapers.top/api/llm/v1", HubManaged: true}); ok {
		t.Fatal("Hub-managed endpoint must be excluded")
	}
	noteLlamaCppServerFingerprint("http://other.local:8080/v1", "fp_cloudhash")
	other := corelib.MaclawLLMConfig{URL: "http://other.local:8080/v1"}
	if LlamaCppStrictToolListParser(other) {
		t.Fatal("cloud fp_ fingerprint misclassified as llama.cpp")
	}
}

func TestLlamaCppFingerprintCapturedInStreamResponse(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"r1\",\"system_fingerprint\":\"b13493-abcdef123456\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"id\":\"r1\",\"system_fingerprint\":\"b13493-abcdef123456\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer_1_5"}
	res, err := DoOpenAIRequestStreamWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
	if err != nil || res == nil {
		t.Fatalf("stream failed: res=%v err=%v", res, err)
	}
	if res.SystemFingerprint != "b13493-abcdef123456" {
		t.Fatalf("stream SystemFingerprint = %q", res.SystemFingerprint)
	}
	if !strings.HasPrefix(res.SystemFingerprint, "b13493") || !LlamaCppStrictToolListParser(cfg) {
		t.Fatal("stream response did not register llama.cpp endpoint")
	}
}

func TestLlamaCppPropsURLDerivation(t *testing.T) {
	for in, want := range map[string]string{
		"http://192.168.1.120:8080/v1":                      "http://192.168.1.120:8080/props",
		"http://192.168.1.120:8080/v1/chat/completions":     "http://192.168.1.120:8080/props",
		"http://localhost:8080/v1/":                         "http://localhost:8080/props",
		"http://host/prefix/v1/chat/completions?key=redact": "http://host/prefix/props",
	} {
		if got := llamaCppPropsURL(in); got != want {
			t.Errorf("llamaCppPropsURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func waitForLlamaCppPropsCacheForTest(t *testing.T, propsURL string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, ok := llamaCppPropsCache.Load(propsURL); ok {
			entry := raw.(llamaCppPropsCacheEntry)
			if llamaCppPropsNowFn().Before(entry.expires) && entry.caps.preserveReasoning {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for background /props caps fetch")
}

func TestLlamaCppPropsFetchNeverBlocksRequestBuild(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	gate := make(chan struct{})
	origProbe := llamaCppPropsProbeFn
	llamaCppPropsProbeFn = func(propsURL string) (llamaCppPropsCaps, error) {
		<-gate
		return llamaCppPropsCaps{preserveReasoning: true}, nil
	}
	t.Cleanup(func() { llamaCppPropsProbeFn = origProbe })

	llamaCppKnownServers.Store("http://127.0.0.1:18999", struct{}{})
	cfg := corelib.MaclawLLMConfig{URL: "http://127.0.0.1:18999/v1", Model: "glimmer"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5; i++ {
			_ = LlamaCppPreserveReasoningContent(cfg)
		}
	}()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("PreserveReasoningContent blocked the caller on background /props fetch")
	}
	close(gate)
	waitForLlamaCppPropsCacheForTest(t, "http://127.0.0.1:18999/props")
	if !LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("cached preserveReasoning cap not returned after background fill completed")
	}
}

func TestLlamaCppStreamLearnsFromFirstChunkEvenWhenStreamAborts(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	var propsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/props" {
			propsHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"build_info":"b13493-test","chat_template_caps":{"supports_preserve_reasoning":true}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"id\":\"r1\",\"system_fingerprint\":\"b13493-abcdef123456\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		fl.Flush()
		// llama.cpp aborts a failing stream with an error frame and no [DONE];
		// parseSSEStreamPrefill returns nil response on this branch.
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"upstream cut\",\"code\":500,\"type\":\"server_error\"}}\n\n"))
		fl.Flush()
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer", Protocol: "openai"}
	_, err := DoOpenAIRequestStreamWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
	if err == nil {
		t.Fatal("expected stream error from error frame")
	}
	if !LlamaCppStrictToolListParser(cfg) {
		t.Fatal("llama.cpp endpoint not learned from early SSE chunks before stream abort")
	}
	waitForLlamaCppPropsCacheForTest(t, llamaCppPropsURL(cfg.URL))
	if propsHits.Load() != 1 {
		t.Fatalf("background /props warm fetches = %d, want 1", propsHits.Load())
	}
	if !LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("preserve reasoning not ready after warm /props fetch")
	}
}

func TestLlamaCppNonStreamProjectionAndJSONFallbackKeepFingerprint(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	raw := []byte(`{"id":"r1","model":"Muse.gguf","system_fingerprint":"b13493-f0f7823a7","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	parsed, err := ParseNonStreamOpenAIResponseBody(raw)
	if err != nil || parsed == nil || parsed.SystemFingerprint != "b13493-f0f7823a7" {
		t.Fatalf("ParseNonStreamOpenAIResponseBody dropped SystemFingerprint: res=%+v err=%v", parsed, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer", Protocol: "openai"}
	_, err = DoOpenAIRequestStreamWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("JSON-fallback stream failed: %v", err)
	}
	if !LlamaCppStrictToolListParser(cfg) {
		t.Fatal("JSON fallback inside stream endpoint did not register llama.cpp")
	}
}

func TestLlamaCppPEGErrorOnHTTP500MarksStrictToolListWithoutPriorSuccess(t *testing.T) {
	for _, stream := range []bool{false, true} {
		resetLlamaCppCapsStateForTest(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/props" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"build_info":"b13493-test","chat_template_caps":{"supports_preserve_reasoning":false}}`))
				return
			}
			// Real llama-server 500 body carries no system_fingerprint.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"The model produced output that does not match the expected peg-native format","type":"server_error","code":500}}`))
		}))
		cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer", Protocol: "openai"}
		messages := []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}
		var err error
		if stream {
			_, err = DoOpenAIRequestStreamWithOptions(t.Context(), cfg, messages, nil, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
		} else {
			_, err = DoOpenAIRequestWithOptions(t.Context(), cfg, messages, nil, srv.Client(), OpenAIChatRequestOptions{})
		}
		if err == nil {
			t.Fatalf("stream=%v: expected HTTP 500 error", stream)
		}
		if !LlamaCppStrictToolListParser(cfg) {
			t.Fatalf("stream=%v: PEG format error body did not mark endpoint strict-list before any 200 response", stream)
		}
		srv.Close()
	}
}

func TestLlamaCppPEGMarkerInAssistantProseDoesNotPoisonEndpoint(t *testing.T) {
	const prose = "报错原文是 output that does not match the expected peg-native format，意思是解析失败。"

	// Non-stream 200 assistant message quoting the error text.
	resetLlamaCppCapsStateForTest(t)
	srvJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "r1", "model": "deepseek",
			"choices": []map[string]interface{}{{"index": 0, "finish_reason": "stop", "message": map[string]interface{}{"role": "assistant", "content": prose}}},
		})
	}))
	cfgJSON := corelib.MaclawLLMConfig{URL: srvJSON.URL + "/v1", Model: "deepseek", Protocol: "openai"}
	if _, err := DoOpenAIRequestWithOptions(t.Context(), cfgJSON, []interface{}{map[string]interface{}{"role": "user", "content": "解释这个报错"}}, nil, srvJSON.Client(), OpenAIChatRequestOptions{}); err != nil {
		t.Fatalf("non-stream prose request: %v", err)
	}
	if LlamaCppStrictToolListParser(cfgJSON) {
		t.Fatal("assistant prose quoting PEG error falsely marked endpoint as llama.cpp")
	}
	srvJSON.Close()

	// SSE delta.content quoting the error text, no system_fingerprint.
	resetLlamaCppCapsStateForTest(t)
	srvSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]interface{}{
			"id":      "r1",
			"choices": []map[string]interface{}{{"index": 0, "delta": map[string]interface{}{"content": prose}}},
		})
		_, _ = w.Write([]byte("data: " + string(payload) + "\n\ndata: {\"id\":\"r1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	cfgSSE := corelib.MaclawLLMConfig{URL: srvSSE.URL + "/v1", Model: "deepseek", Protocol: "openai"}
	if _, err := DoOpenAIRequestStreamWithOptions(t.Context(), cfgSSE, []interface{}{map[string]interface{}{"role": "user", "content": "解释这个报错"}}, nil, srvSSE.Client(), nil, nil, OpenAIChatRequestOptions{}); err != nil {
		t.Fatalf("stream prose request: %v", err)
	}
	if LlamaCppStrictToolListParser(cfgSSE) {
		t.Fatal("SSE assistant prose quoting PEG error falsely marked endpoint as llama.cpp")
	}
	srvSSE.Close()

	// Genuine SSE error object frame carrying PEG text and no fingerprint DOES mark it.
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"r1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"error\":{\"message\":\"The model produced output that does not match the expected peg-native format\",\"type\":\"server_error\"}}\n\n"))
	}))
	defer srvErr.Close()
	cfgErr := corelib.MaclawLLMConfig{URL: srvErr.URL + "/v1", Model: "muse", Protocol: "openai"}
	_, err := DoOpenAIRequestStreamWithOptions(t.Context(), cfgErr, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srvErr.Client(), nil, nil, OpenAIChatRequestOptions{})
	if err == nil {
		t.Fatal("expected SSE error frame to fail request")
	}
	if !LlamaCppStrictToolListParser(cfgErr) {
		t.Fatal("SSE error object with PEG marker should mark llama.cpp endpoint")
	}
}

func TestLlamaCppPropsRefreshFailureKeepsLastKnownGoodCaps(t *testing.T) {
	resetLlamaCppCapsStateForTest(t)
	propsURL := "http://127.0.0.1:18991/props"
	llamaCppKnownServers.Store("http://127.0.0.1:18991", struct{}{})
	llamaCppPropsCache.Store(propsURL, llamaCppPropsCacheEntry{
		caps:    llamaCppPropsCaps{preserveReasoning: true},
		expires: llamaCppPropsNowFn().Add(-time.Minute), // expired -> triggers refresh
	})
	origProbe := llamaCppPropsProbeFn
	llamaCppPropsProbeFn = func(string) (llamaCppPropsCaps, error) {
		return llamaCppPropsCaps{}, fmt.Errorf("simulated /props timeout")
	}
	t.Cleanup(func() { llamaCppPropsProbeFn = origProbe })

	cfg := corelib.MaclawLLMConfig{URL: "http://127.0.0.1:18991/v1", Model: "glimmer", Protocol: "openai"}
	_ = LlamaCppPreserveReasoningContent(cfg) // kicks refresh, returns stale true immediately
	llamaCppPropsWG.Wait()

	if !LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("failed /props refresh wiped last-known-good preserveReasoning cap")
	}
}
