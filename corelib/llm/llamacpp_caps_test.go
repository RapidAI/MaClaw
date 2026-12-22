package llm

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func resetLlamaCppCapsCacheForTest(t *testing.T) {
	t.Helper()
	llamaCppPropsCache = sync.Map{}
	t.Cleanup(func() { llamaCppPropsCache = sync.Map{} })
}

func TestLlamaCppPropsCapsProbeAndReasoningReplay(t *testing.T) {
	resetLlamaCppCapsCacheForTest(t)
	var propsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" {
			http.NotFound(w, r)
			return
		}
		propsHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"build_info":"b13493-test","model_path":"Muse-Glimmer.gguf","total_slots":4,"chat_template":"<|start|><atem:function_calls>","chat_template_caps":{"supports_preserve_reasoning":true}}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "glimmer_1_5"}
	if !LlamaCppStrictToolListParser(cfg) || !LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("llama.cpp /props caps were not recognized")
	}
	messages := []interface{}{
		map[string]interface{}{"role": "user", "content": "查天气"},
		map[string]interface{}{"role": "assistant", "content": "好的", "reasoning_content": "先查一下工具", "tool_calls": []interface{}{map[string]interface{}{"id": "c1", "type": "function", "function": map[string]interface{}{"name": "web_search", "arguments": `{"query":"x"}`}}}},
		map[string]interface{}{"role": "tool", "tool_call_id": "c1", "content": "result"},
	}
	body := buildOpenAIChatRequestBody(cfg, messages, OpenAIChatRequestOptions{Stream: true})
	outMsgs, _ := body["messages"].([]interface{})
	if len(outMsgs) != 3 {
		t.Fatalf("messages = %v", body["messages"])
	}
	assistant, _ := outMsgs[1].(map[string]interface{})
	if got := assistant["reasoning_content"]; got != "先查一下工具" {
		t.Fatalf("assistant reasoning_content = %v, want preserved for supports_preserve_reasoning template", got)
	}

	// Repeated calls hit the cached /props result, not the network again.
	for i := 0; i < 3; i++ {
		_ = LlamaCppStrictToolListParser(cfg)
		_ = LlamaCppPreserveReasoningContent(cfg)
	}
	if got := propsHits.Load(); got != 1 {
		t.Fatalf("/props requests = %d, want 1 cached probe", got)
	}

	if LlamaCppPreserveReasoningContent(corelib.MaclawLLMConfig{URL: srv.URL + "/v1", ThinkingMode: "disabled"}) {
		t.Fatal("explicit ThinkingMode=disabled must not replay reasoning_content")
	}
	if _, ok := llamaCppPropsProbeEligible(corelib.MaclawLLMConfig{URL: "https://hub.mypapers.top/api/llm/v1", HubManaged: true}); ok {
		t.Fatal("Hub-managed endpoint must not be probed for llama.cpp /props")
	}
}

func TestLlamaCppNonLlamaPropsNotTreatedAsStrict(t *testing.T) {
	resetLlamaCppCapsCacheForTest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	}))
	defer srv.Close()
	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "other"}
	if LlamaCppStrictToolListParser(cfg) || LlamaCppPreserveReasoningContent(cfg) {
		t.Fatal("non-llama /props JSON must not classify endpoint as llama.cpp")
	}
	body := buildOpenAIChatRequestBody(cfg, []interface{}{
		map[string]interface{}{"role": "assistant", "content": "ok", "reasoning_content": "drop me"},
	}, OpenAIChatRequestOptions{})
	msgs := body["messages"].([]interface{})
	m := msgs[0].(map[string]interface{})
	if _, exists := m["reasoning_content"]; exists {
		t.Fatalf("generic endpoint must keep stripping reasoning_content, got %v", m)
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
