package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestProbeVisionReadsTheImageAnswer(t *testing.T) {
	var sawImage bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sawImage = strings.Contains(string(body), "image_url")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"red"}}]}`))
	}))
	defer server.Close()
	supported, known := ProbeVision(context.Background(), corelib.MaclawLLMConfig{
		URL: server.URL + "/v1", Key: "k", Model: "see", Protocol: "openai",
	})
	if !sawImage || !supported || !known {
		t.Fatalf("saw=%v supported=%v known=%v", sawImage, supported, known)
	}
}

func TestProbeVisionSendsImageForDeepSeekFlashConfigs(t *testing.T) {
	// The probe must measure the real upstream response for every model name.
	// Request building used to flatten image blocks for deepseek-flash models,
	// so the probe saw only text, got "no image", and cached a false negative.
	var sawImage atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sawImage.Store(strings.Contains(string(body), "image_url"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"red"}}]}`))
	}))
	defer server.Close()
	for _, cfg := range []corelib.MaclawLLMConfig{
		{URL: server.URL + "/v1", Key: "k", Model: "deepseek-v4-flash", Protocol: "openai"},
		{URL: server.URL + "/v1", Key: "k", Model: "vendor/deepseek-v4-flash", ProviderName: "CodeGen", Protocol: "openai"},
	} {
		sawImage.Store(false)
		supported, known := ProbeVision(context.Background(), cfg)
		if !sawImage.Load() || !supported || !known {
			t.Fatalf("cfg=%+v sawImage=%v supported=%v known=%v", cfg, sawImage.Load(), supported, known)
		}
	}
}

func TestProbeVisionSkipsNonProbeableProtocols(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"red"}}]}`))
	}))
	defer server.Close()
	for _, protocol := range []string{"google", "gemini", "google_interactions", "acp"} {
		supported, known := ProbeVision(context.Background(), corelib.MaclawLLMConfig{
			URL: server.URL + "/v1", Key: "k", Model: "m", Protocol: protocol,
		})
		if supported || known {
			t.Fatalf("protocol %q probe = supported:%v known:%v, want unknown without a request", protocol, supported, known)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("httptest requests = %d, want 0 for non-probeable protocols", got)
	}
}

func TestProbeVisionRecordsAnExplicitImageRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"This model does not support image input"}}`, http.StatusBadRequest)
	}))
	defer server.Close()
	supported, known := ProbeVision(context.Background(), corelib.MaclawLLMConfig{
		URL: server.URL + "/v1", Key: "k", Model: "text", Protocol: "openai",
	})
	if supported || !known {
		t.Fatalf("supported=%v known=%v", supported, known)
	}
}

func TestImageInputRejectedIgnoresOtherFailures(t *testing.T) {
	if ImageInputRejected(&HTTPStatusError{StatusCode: 400, Body: []byte(`{"error":"bad model"}`)}) {
		t.Fatal("a request error that does not refuse images is not a capability answer")
	}
	if !ImageInputRejected(&HTTPStatusError{StatusCode: 422, Body: []byte(`image input is unsupported`)}) {
		t.Fatal("expected an image refusal")
	}
	if ImageInputRejected(&HTTPStatusError{StatusCode: 401, Body: []byte(`image unsupported`)}) {
		t.Fatal("auth failures are not a capability answer")
	}
}

func TestProviderVisionDecisionProbesNewModelsOnLegacyProvider(t *testing.T) {
	legacy := corelib.MaclawLLMProvider{Model: "see", SupportsVision: true}
	sees, known, probe := corelib.ProviderVisionDecision(legacy, "see")
	if !sees || !known || probe {
		t.Fatalf("legacy configured model = %v %v %v", sees, known, probe)
	}
	// A different model on a legacy provider has no verdict yet; it must be
	// probe-eligible instead of inheriting the provider boolean.
	sees, known, probe = corelib.ProviderVisionDecision(legacy, "new-model")
	if sees || known || !probe {
		t.Fatalf("legacy provider new model = %v %v %v", sees, known, probe)
	}
	// Hub service models resolve server-side and keep the legacy answer.
	hub := corelib.MaclawLLMProvider{Name: "hub-llm", Model: "auto", IsHubService: true, ConnectionTestPassed: true}
	sees, known, probe = corelib.ProviderVisionDecision(hub, "auto")
	if sees || !known || probe {
		t.Fatalf("hub legacy model = %v %v %v, want legacy verdict", sees, known, probe)
	}
}

func TestProviderVisionDecisionOverrideBeatsDetection(t *testing.T) {
	probed := corelib.MaclawLLMProvider{
		Model: "see", VisionModels: []string{"see"}, VisionTestedModels: []string{"see"},
		VisionByModel: []corelib.ModelVision{{Model: "see", Override: "auto"}},
	}
	sees, known, probe := corelib.ProviderVisionDecision(probed, "see")
	if !sees || !known || probe {
		t.Fatalf("detected vision = %v %v %v", sees, known, probe)
	}
	off := probed
	off.VisionByModel = []corelib.ModelVision{{Model: "see", Override: "off"}}
	sees, known, probe = corelib.ProviderVisionDecision(off, "see")
	if sees || !known || probe {
		t.Fatalf("override off = %v %v %v", sees, known, probe)
	}
	// A second model on the same provider is its own decision.
	other, known, probe := corelib.ProviderVisionDecision(probed, "qwen4-max-preview")
	if other || known || !probe {
		t.Fatalf("another unprobed model = %v %v %v", other, known, probe)
	}
	unknown := corelib.MaclawLLMProvider{Model: "see", VisionByModel: []corelib.ModelVision{{Model: "see", Override: "auto"}}}
	sees, known, probe = corelib.ProviderVisionDecision(unknown, "see")
	if sees || known || !probe {
		t.Fatalf("unprobed auto = %v %v %v", sees, known, probe)
	}
	legacy := corelib.MaclawLLMProvider{Model: "see"}
	sees, known, probe = corelib.ProviderVisionDecision(legacy, "see")
	if sees || !known || probe {
		t.Fatalf("legacy untested = %v %v %v", sees, known, probe)
	}
}
