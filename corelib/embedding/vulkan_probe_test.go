package embedding

import (
	"errors"
	"testing"
)

var errInjectedVKLoss = errors.New("injected runtime device loss")

// TestVulkanVerdictCachedPerProcess proves the Vulkan gate verdict is a
// machine-level fact, not an embedder-level one: the second embedder of a
// process inherits either the refusal or the acceptance instead of paying the
// ~440 ms timing probe again (only device/weight creation is per-embedder), and
// a cached refusal still marks the GPU as present so the acceleration toggle
// stays usable (the hosts key that switch off GPUAvailable).
func TestVulkanVerdictCachedPerProcess(t *testing.T) {
	path := vkTestModel(t)
	ResetVulkanProbe()
	before := VulkanProbeAttempts()

	q1, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q1.Close()
	mid := VulkanProbeAttempts()
	if mid != before+1 {
		t.Fatalf("the first embedder ran %d probes, want exactly 1", mid-before)
	}
	reason1 := q1.GPUReason()
	gate1 := q1.GPUGateInfo()

	q2, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q2.Close()
	after := VulkanProbeAttempts()

	if q1.vkGPU.Load() == nil {
		// Refused: the verdict is a machine fact and must be reused.
		if after != mid {
			t.Errorf("the second embedder re-probed the Vulkan backend (%d -> %d probes)", mid, after)
		}
		if q2.GPUReason() != reason1 {
			t.Errorf("reason = %q, want the cached %q", q2.GPUReason(), reason1)
		}
		if gate1.Backend != "" && q2.GPUGateInfo().Backend == "" {
			t.Error("the cached refusal lost the GPU-present marker")
		}
	} else {
		// Accepted: the verdict is a machine fact too (no second timing probe),
		// while the second embedder still builds its own device and weight arena.
		if after != mid {
			t.Errorf("the second embedder re-probed after an accepted verdict (%d -> %d probes), want cached gate", mid, after)
		}
		if q2.vkGPU.Load() == nil {
			t.Errorf("second embedder on cached acceptance has no Vulkan backend: %s", q2.GPUReason())
		}
		if got := q2.GPUGateInfo().Ratio; got != gate1.Ratio {
			t.Errorf("cached gate ratio = %.3f, want %.3f from the first probe", got, gate1.Ratio)
		}
	}

	// ResetVulkanProbe is the escape hatch the acceleration toggle uses:
	// dropping the verdict must make the next embedder probe again.
	ResetVulkanProbe()
	q3, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	defer q3.Close()
	if got := VulkanProbeAttempts(); got != after+1 {
		t.Errorf("after ResetVulkanProbe the probe count is %d, want %d", got, after+1)
	}
}

// TestVulkanAcceptanceVerdictReusedAcrossEmbedders: once a machine accepts
// Vulkan, later embedders (and idle reloads) reuse that machine verdict without
// re-running the timed probe — so a noisy second measurement cannot silently
// drop a working GPU to CPU — while each embedder still gets its own device and
// weight arena. A runtime failure evicts the cached acceptance and forces a
// fresh probe for the next embedder.
func TestVulkanAcceptanceVerdictReusedAcrossEmbedders(t *testing.T) {
	path := vkTestModel(t)
	t.Setenv("MACLAW_EMBED_DEVICE", "vulkan")
	t.Setenv("MACLAW_QWEN3_VULKAN_MIN_RATIO", "0.1") // accept on iGPU without asserting speed gate
	ResetVulkanProbe()
	t.Cleanup(ResetVulkanProbe)

	q1, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load q1: %v", err)
	}
	defer q1.Close()
	if q1.vkGPU.Load() == nil {
		t.Skipf("Vulkan device unavailable: %s", q1.GPUReason())
	}
	attempts1 := VulkanProbeAttempts()
	gate1 := q1.GPUGateInfo()

	q2, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load q2: %v", err)
	}
	defer q2.Close()
	if q2.vkGPU.Load() == nil {
		t.Fatalf("second embedder must still adopt Vulkan from cached acceptance: %s", q2.GPUReason())
	}
	if q2.vkGPU.Load() == q1.vkGPU.Load() {
		t.Fatal("embedders must own distinct GPU instances, not share a pointer")
	}
	if got := VulkanProbeAttempts(); got != attempts1 {
		t.Fatalf("cached acceptance still ran the timed probe (%d -> %d attempts)", attempts1, got)
	}
	if g2 := q2.GPUGateInfo(); !g2.Accepted || g2.Ratio != gate1.Ratio || g2.Backend != BackendVulkan {
		t.Fatalf("cached GPUGate = %+v, want accepted with ratio %.3f", g2, gate1.Ratio)
	}

	// Simulate a runtime failure on q2: the cached acceptance is invalidated so
	// the next embedder re-measures instead of blindly adopting a dead GPU.
	if ok := q2.runVulkan("test injection", q2.vkGPU.Load(), func() error { return errInjectedVKLoss }); ok {
		t.Fatal("injected failure must return ok=false")
	}
	if q2.vkGPU.Load() != nil {
		t.Fatal("q2 must have retired Vulkan after the injected failure")
	}
	q3, err := NewQwen3Embedder(path, 0)
	if err != nil {
		t.Fatalf("load q3: %v", err)
	}
	defer q3.Close()
	if got := VulkanProbeAttempts(); got != attempts1+1 {
		t.Fatalf("after runtime failure the next load must probe fresh once, got %d attempts (want %d)", got, attempts1+1)
	}
}
