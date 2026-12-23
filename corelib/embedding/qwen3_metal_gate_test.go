package embedding

import "testing"

func TestMetalSpeedAcceptableVerySlowGate(t *testing.T) {
	t.Setenv("MACLAW_QWEN3_METAL_MAX_MS", "")
	// Default budget at segLen 16 is 174 ms: Apple Silicon (~10-25ms) and modest
	// GPUs well within budget pass; sub-second crawling GPUs are refused.
	if !metalSpeedAcceptable(12, 16) || !metalSpeedAcceptable(80, 16) {
		t.Fatal("normal fast/moderate Metal GPU must be accepted")
	}
	if metalSpeedAcceptable(175, 16) {
		t.Fatal("175ms at segLen 16 must exceed default 174ms budget")
	}
	if metalSpeedAcceptable(480, 13) {
		t.Fatal("480ms/seq legacy GPU must be refused as very slow")
	}
	if metalSpeedAcceptable(0, 16) {
		t.Fatal("zero/unmeasured gpuMs must not pass budget gate")
	}

	// Custom flat ceiling override.
	t.Setenv("MACLAW_QWEN3_METAL_MAX_MS", "500")
	if !metalSpeedAcceptable(480, 13) || metalSpeedAcceptable(510, 13) {
		t.Fatal("MACLAW_QWEN3_METAL_MAX_MS=500 flat ceiling not respected")
	}

	// =0 disables the speed gate so even a slow numeric-passing GPU is used.
	t.Setenv("MACLAW_QWEN3_METAL_MAX_MS", "0")
	if !metalSpeedAcceptable(900, 13) {
		t.Fatal("MACLAW_QWEN3_METAL_MAX_MS=0 must disable speed gate")
	}
	// Invalid env falls back to default formula.
	t.Setenv("MACLAW_QWEN3_METAL_MAX_MS", "bad")
	if qwen3MetalMaxGPUMs(16) != 174 {
		t.Fatalf("invalid env should fall back to default 174, got %v", qwen3MetalMaxGPUMs(16))
	}
}
