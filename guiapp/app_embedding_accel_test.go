package guiapp

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

type accelTestEmbedder struct {
	appEmbeddingTestEmbedder
	applied []bool
}

func (e *accelTestEmbedder) Accel() embedding.AccelInfo {
	return embedding.AccelInfo{Backend: embedding.BackendCPUSIMD, Device: "q8p:test:2pass", Reason: "qwen3 runs on CPU SIMD"}
}
func (e *accelTestEmbedder) ApplyAccel(v bool) { e.applied = append(e.applied, v) }

// The HW-accel paths used to assert *embedding.GemmaEmbedder, which never
// matches once Qwen3 is the single model: the badge then showed global NPU
// detection and the toggle silently did nothing. They now use the
// embedding.AccelEmbedder interface.
func TestEmbedAccelUsesLiveInstanceViaInterface(t *testing.T) {
	var _ embedding.AccelEmbedder = (*embedding.Qwen3Embedder)(nil)
	emb := &accelTestEmbedder{}
	app := &App{}
	got, err := app.sharedEmbeddingEmbedder("m.gguf", func(string) (embedding.Embedder, error) { return emb, nil })
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	lazy, ok := got.(*embedding.LazyEmbedder)
	if !ok || !lazy.Loaded() {
		t.Fatalf("shared embedder = %T loaded=%v", got, ok && lazy.Loaded())
	}
	if len(emb.applied) != 1 {
		t.Fatalf("ApplyAccel must run on load for any AccelEmbedder, calls=%v", emb.applied)
	}
	if info := app.GetEmbedAccelInfo(); info.Device != "q8p:test:2pass" {
		t.Fatalf("badge must come from the live instance, got %+v", info)
	}
}

func TestSharedEmbedderLogsReadyBackendForDiagnostics(t *testing.T) {
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevOut)

	app := &App{}
	emb := &accelTestEmbedder{}
	if _, err := app.sharedEmbeddingEmbedder("m.gguf", func(string) (embedding.Embedder, error) { return emb, nil }); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := buf.String(); !strings.Contains(got, "[embedding-accel] shared embedder ready: backend=") {
		t.Fatalf("expected ready backend summary log, got %q", got)
	}
}

func TestLogEmbedAccelStatusWritesLiveBackendAndWeightsLoaded(t *testing.T) {
	var buf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevOut)

	app := &App{}
	emb := &accelTestEmbedder{}
	if _, err := app.sharedEmbeddingEmbedder("m.gguf", func(string) (embedding.Embedder, error) { return emb, nil }); err != nil {
		t.Fatalf("load: %v", err)
	}
	buf.Reset()
	app.logEmbedAccelStatus("diagnostics-cleared")
	got := buf.String()
	if !strings.Contains(got, "[embedding-accel] diagnostics-cleared: backend=") || !strings.Contains(got, "weights_loaded=true") {
		t.Fatalf("unexpected restated embedder status log: %q", got)
	}
}

func TestGetEmbedAccelInfoReportsVulkanBeforeModelLoad(t *testing.T) {
	embedding.SetVulkanHardwareProbeForTest(func() (string, error) { return "Fake Radeon GPU", nil })
	t.Cleanup(func() { embedding.SetVulkanHardwareProbeForTest(nil) })
	embedding.SetDetectOverrideForTest(embedding.AccelInfo{
		Backend: embedding.BackendCPUSIMD, NPUPresent: false, GPUAvailable: false, Reason: "no NPU/XDNA",
	})
	defer embedding.SetDetectOverrideForTest(embedding.AccelInfo{
		Backend: embedding.BackendCPUSIMD, Reason: "restored",
	})

	app := &App{} // intentEmbedder is nil: model not loaded yet
	info := app.GetEmbedAccelInfo()
	if !info.GPUAvailable {
		t.Fatalf("GPUAvailable = false on a Vulkan machine before model load: %+v", info)
	}
	if info.Backend != embedding.BackendCPUSIMD {
		t.Fatalf("Backend = %q, want cpu-simd until a model actually adopts the GPU", info.Backend)
	}
	if info.Device != "Fake Radeon GPU" {
		t.Fatalf("Device = %q, want physical device name from hardware probe", info.Device)
	}
	if len(info.Chain) == 0 {
		t.Fatalf("Chain must be populated before model load, got %+v", info)
	}
	if strings.Contains(info.Reason, "NPU/XDNA") {
		t.Fatalf("unloaded Reason must not blame NPU-only detect string: %q", info.Reason)
	}
}

type unloadedNPUAccelTestEmbedder struct {
	appEmbeddingTestEmbedder
}

func (e *unloadedNPUAccelTestEmbedder) Accel() embedding.AccelInfo {
	return embedding.AccelInfo{Backend: embedding.BackendCPUSIMD, Device: "Intel iGPU", Reason: "no NPU/XDNA"}
}
func (e *unloadedNPUAccelTestEmbedder) ApplyAccel(bool) {}

func TestGetEmbedAccelInfoNilAppHasChainAndNeutralReason(t *testing.T) {
	var app *App
	info := app.GetEmbedAccelInfo()
	if info.Backend == "" || len(info.Chain) == 0 {
		t.Fatalf("nil App fallback must return Backend and non-empty Chain: %+v", info)
	}
	if info.Backend != embedding.BackendAMDNPU && strings.Contains(info.Reason, "NPU/XDNA") {
		t.Fatalf("nil App unloaded reason must not say no NPU/XDNA: %q", info.Reason)
	}
}

func TestGetEmbedAccelInfoNormalizesUnloadedLazyFallback(t *testing.T) {
	app := &App{intentEmbedder: &unloadedNPUAccelTestEmbedder{}}
	info := app.GetEmbedAccelInfo()
	if len(info.Chain) == 0 {
		t.Fatalf("LazyEmbedder-style unloaded Chain=[] must be filled: %+v", info)
	}
	if strings.Contains(info.Reason, "NPU/XDNA") {
		t.Fatalf("unloaded Lazy reason must not report no NPU/XDNA: %q", info.Reason)
	}
	if info.Backend != embedding.BackendCPUSIMD {
		t.Fatalf("unloaded backend must stay cpu-simd, got %q", info.Backend)
	}
}
