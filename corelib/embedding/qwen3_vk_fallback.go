package embedding

import (
	"fmt"
	"log"
)

// runVulkan runs one Vulkan forward with a hard fallback boundary. A returned
// error or a panic retires the backend for this embedder so the caller's CPU
// path serves this and every later call, and releases its weights, arena,
// pipelines and device rather than leaking them. It also records GPUReason and
// GPUGate.Reason while keeping GPUGate.Backend (so GPUAvailable stays true and
// the hardware-acceleration switch remains usable for a retry).
func (q *Qwen3Embedder) runVulkan(scope string, vg *qwen3VKGPU, fn func() error) bool {
	if vg == nil {
		return false
	}
	cause := callVulkan(fn)
	if cause == nil {
		return true
	}
	if q.vkGPU.CompareAndSwap(vg, nil) {
		reason := "runtime failure: " + cause.Error()
		q.setGPUReason(reason)
		if gate := q.GPUGateInfo(); gate.Backend == BackendVulkan {
			gate.Reason = reason
			q.setGPUGate(gate)
		}
		// Drop a cached acceptance so the next embedder/reload measures the
		// machine afresh instead of adopting a device that just failed at runtime.
		key := vulkanModelKey(q)
		vkProbeMu.Lock()
		if v, ok := vkProbeCache[key]; ok && v.accepted {
			delete(vkProbeCache, key)
		}
		vkProbeMu.Unlock()
		// shutdown (not release) waits on g.mu for any concurrent forward that
		// started on vg before the CAS. A late caller that already loaded vg
		// fails ensureRows on capRows == 0 before touching any released buffer.
		vg.shutdown()
		log.Printf("qwen3: %s failed, retired and released Vulkan backend (CPU fallback): %v", scope, cause)
	}
	return false
}

func callVulkan(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn()
}
