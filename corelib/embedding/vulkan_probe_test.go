package embedding

import (
	"testing"
)

// TestVulkanVerdictCachedPerProcess proves the Vulkan probe is a machine-level
// fact, not an embedder-level one: the second embedder of a process inherits
// the refusal instead of paying the ~440 ms probe again, and the cached
// refusal still marks the GPU as present so the acceleration toggle stays
// usable (the hosts key that switch off GPUAvailable).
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
		// Accepted: an adopted backend owns its device and its weight arena,
		// so the next embedder probes for its own.
		if after != mid+1 {
			t.Errorf("the second embedder ran %d probes after an accepted backend, want %d", after-mid, 1)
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
