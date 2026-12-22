package embedding

import (
	"errors"
	"fmt"
	"log"
)

// Teardown scheduling seams: production runs teardown on a goroutine so a
// sick driver (vkDeviceWaitIdle inside Device.Close) can never hold up the CPU
// fallback result. Tests override these for deterministic synchronous runs.
var (
	vkTeardownRunFn = func(f func()) { go f() }
	vkShutdownRunFn = func(g *qwen3VKGPU) { g.shutdown() }
)

// runVulkan runs one Vulkan forward with a hard fallback boundary. A returned
// error or a panic retires the backend for this embedder so the caller's CPU
// path serves this and every later call without waiting for driver teardown —
// except errVKRouteLimit (input length/arena-bound refusal), which simply sends
// this call to CPU and leaves the healthy backend serving later calls.
// It records GPUReason and GPUGate.Reason while keeping GPUGate.Backend (so
// GPUAvailable stays true and the hardware-acceleration switch remains usable
// for a retry), then releases weights, arena, pipelines and device asynchronously.
// It also caches a process-lifetime refusal verdict in vkProbeCache so a later
// embedder rebuild (e.g. LazyEmbedder after 30min idle unload) stays on CPU
// instead of re-uploading weights and re-probing the failing GPU behind the
// operator's back. Only an explicit toggle retry (ResetVulkanProbe) re-probes.
func (q *Qwen3Embedder) runVulkan(scope string, vg *qwen3VKGPU, fn func() error) bool {
	if vg == nil {
		return false
	}
	cause := callVulkan(fn)
	if cause == nil {
		return true
	}
	if errors.Is(cause, errVKRouteLimit) {
		return false
	}
	if q.vkGPU.CompareAndSwap(vg, nil) {
		reason := "runtime failure: " + cause.Error()
		q.setGPUReason(reason)
		if gate := q.GPUGateInfo(); gate.Backend == BackendVulkan {
			gate.Reason = reason
			q.setGPUGate(gate)
		}
		// Pin this model to CPU for the rest of the process: later embedder
		// instances (idle reload, memory-store reload) reuse the negative cache
		// entry and decline before newQwen3VKGPU / probe. Manual off->on toggle
		// calls ResetVulkanProbe and therefore still retries explicitly.
		key := vulkanModelKey(q)
		gate := q.GPUGateInfo()
		if gate.Backend == "" {
			gate.Backend = BackendVulkan
		}
		gate.Accepted = false
		gate.Reason = reason
		vkProbeMu.Lock()
		vkProbeCache[key] = vulkanVerdict{accepted: false, reason: reason, gate: gate}
		vkProbeMu.Unlock()
		// shutdown (not release) takes g.mu after any concurrent forward that
		// started before the CAS. A late caller that already loaded vg fails
		// ensureRows on capRows == 0 before touching any released buffer. Only
		// the CAS winner schedules this teardown, and Close/ApplyAccel no longer
		// see vg in q.vkGPU, so release runs exactly once for vg.
		vkTeardownRunFn(func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("qwen3: Vulkan backend teardown panic recovered: %v", r)
				}
			}()
			vkShutdownRunFn(vg)
		})
		log.Printf("qwen3: %s failed, retired Vulkan backend (releasing async, CPU fallback): %v", scope, cause)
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
