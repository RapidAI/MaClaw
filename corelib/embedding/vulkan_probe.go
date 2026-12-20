package embedding

// vulkan_probe.go — the process-level cache for the Vulkan startup verdict.
//
// The Vulkan backend is chosen at load time: a device is created, ~440 MB of
// weights are uploaded, the forward is timed on the GPU and on the CPU, and
// the GPU is adopted only if it is both numerically correct and at least
// qwen3VKMinSpeedRatio() times as fast as the CPU.
//
// Measured on the reference machine (Ryzen 7 8745HS, AMD Radeon 780M
// integrated GPU, Qwen3-Embedding-0.6B Q8_0) the probe costs ~440 ms:
//
//	device creation       77 ms
//	shader compilation    0.5 ms  (the SPIR-V ships precompiled)
//	weight upload        162 ms  (66 ms buffer allocation and map,
//	                               95 ms the repacking loop)
//	activation arena      11 ms
//	timed rounds         157 ms  (2x GPU forward 55 ms, 2x CPU forward 17 ms)
//	release               36 ms
//
// What it buys is an answer about the MACHINE — is this GPU faster than this
// CPU for this model — not about the embedder. A GPU that lost that race
// stays behind for every embedder the process builds, and each of them used
// to pay the whole probe again to learn the same thing. The verdict is
// therefore kept for the process, the way the NPU probe verdict is kept
// (npu_probe.go). The acceleration toggle, which is how a user retries
// after a driver update, drops it again (ResetVulkanProbe).
//
// Only a REFUSAL is cached. An accepted backend owns a device and a weight
// arena that belong to the embedder that probed for it, so a second
// embedder still probes for its own.

import (
	"fmt"
	"sync"
)

// vulkanVerdict is the cached answer for one model.
type vulkanVerdict struct {
	// reason explains the refusal.
	reason string
	// gate carries the measured numbers of the probe, so the diagnostics and
	// the About badge keep working for a refusal that was served from the
	// cache (the gate's Backend field is what marks a GPU as present).
	gate GPUGate
}

var (
	// vkProbeMu serialises the probe: two embedders built at the same time
	// must not each upload 440 MB of weights to their own device.
	vkProbeMu sync.Mutex
	// vkProbeCache holds the refusals, keyed by the model they were
	// measured for.
	vkProbeCache = map[string]vulkanVerdict{}
	// vkProbeRuns counts the probes that actually ran.
	vkProbeRuns int
)

// vulkanModelKey identifies the model a verdict was measured for. The speed
// ratio the gate measures depends on the model, so a different model must
// not inherit another model's verdict. The speed threshold is part of the key
// too: it is read from the environment (MACLAW_QWEN3_VULKAN_MIN_RATIO), and a
// verdict measured against one threshold says nothing about another.
func vulkanModelKey(q *Qwen3Embedder) string {
	hp := q.hp
	return fmt.Sprintf("d%d/l%d/h%d/kv%d/f%d/w%d/r%g", hp.Dim, hp.NLayers, hp.NHeads, hp.NKVHeads,
		hp.FFDim, qwen3VKWeightBytes(q), qwen3VKMinSpeedRatio())
}

// ResetVulkanProbe drops the cached Vulkan verdict so the next probe runs
// again. Hosts call it when the environment changed — the acceleration
// toggle being switched back on, or a driver update the user expects to be
// picked up.
func ResetVulkanProbe() {
	vkProbeMu.Lock()
	vkProbeCache = map[string]vulkanVerdict{}
	vkProbeMu.Unlock()
}

// VulkanProbeAttempts returns how many times the Vulkan probe actually ran
// in this process. 1 means every later embedder reused the verdict.
func VulkanProbeAttempts() int {
	vkProbeMu.Lock()
	defer vkProbeMu.Unlock()
	return vkProbeRuns
}
