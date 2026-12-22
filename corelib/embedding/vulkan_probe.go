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
// Both REFUSALS and ACCEPTANCES of the gate are cached for the process. Only
// the verdict is shared: an adopted backend still builds its own device, weight
// arena and activation buffers on every new embedder (or idle reload), because
// those belong to the embedder that owns them. Reusing the gate verdict on a
// reload avoids re-uploading and re-timing every 30 minutes just to get a noisy
// second measurement that can flip an already-working GPU back to CPU. A
// runtime failure on an accepted backend drops the cached acceptance
// (runVulkan) so the next embedder measures the machine afresh.

import (
	"fmt"
	"os"
	"runtime"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
	"github.com/RapidAI/CodeClaw/corelib/vk"
)

// vulkanVerdict is the cached answer for one model.
type vulkanVerdict struct {
	// accepted is true when the gate adopted Vulkan. gate is then the verdict
	// reused by later embedders (which still build their own device/weights).
	accepted bool
	// reason explains a refusal (empty when accepted).
	reason string
	// gate carries the measured numbers of the probe, so the diagnostics and
	// the About badge keep working when served from the cache (the gate's
	// Backend field is what marks a GPU as present).
	gate GPUGate
	// profile is the immutable row-bucket speed profile measured with an
	// accepted verdict (nil for a single-bucket strong-GPU verdict or refusal).
	profile *vkSpeedProfile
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

// vulkanModelKey identifies the model and kernel/shape configuration a verdict
// was measured for. Besides model hyperparameters and the speed threshold
// (MACLAW_QWEN3_VULKAN_MIN_RATIO), it includes token/arena caps, GPU kernel
// selectors and CPU ISA selectors: all of these change the measured CPU or GPU
// speed or the measured bucket lengths, so a verdict measured under one set
// must never be reused under another in the same process (tests, diagnostics).
func vulkanModelKey(q *Qwen3Embedder) string {
	hp := q.hp
	return fmt.Sprintf("d%d/l%d/h%d/kv%d/f%d/w%d/r%g/t%d/b%d/i%t/s%d/a%s/c%s/%v",
		hp.Dim, hp.NLayers, hp.NHeads, hp.NKVHeads, hp.FFDim, qwen3VKWeightBytes(q), qwen3VKMinSpeedRatio(),
		qwen3VKMaxSeqTokens, qwen3VKBatchRows(), os.Getenv("MACLAW_VK_INT8_DOT") != "0",
		qwen3VKSinglePassMask, os.Getenv("MACLAW_QWEN3_VULKAN_ABS_MAX_MS"), tensor.Q8PISAName(), qwen3Q8PTwoPass)
}

// ResetVulkanProbe drops the cached Vulkan verdict so the next probe runs
// again. Hosts call it when the environment changed — the acceleration
// toggle being switched back on, or a driver update the user expects to be
// picked up.
func ResetVulkanProbe() {
	vkProbeMu.Lock()
	vkProbeCache = map[string]vulkanVerdict{}
	vkProbeMu.Unlock()
	ResetVulkanHardwareProbe()
}

// vulkanHwProbeMinHeap asks only that at least one physical device has a
// host-visible heap big enough for a ~470 MB weight upload plus activations
// (filters out tiny-BAR-only discrete heaps without loading a model).
const vulkanHwProbeMinHeap = 512 << 20

var (
	vkHwMu        sync.Mutex
	vkHwProbed    bool
	vkHwAvailable bool
	vkHwDevice    string
	// vkHwProbeFn is a test seam; nil selects defaultVulkanHardwareProbe.
	vkHwProbeFn func() (string, error)
)

// ProbeVulkanHardware reports whether this machine exposes a usable Vulkan
// physical device large enough to hold the embedding weights, without loading a
// model or running the speed gate. Cached once per process (cleared with
// ResetVulkanProbe). Used by hosts to report GPUAvailable before a model exists.
func ProbeVulkanHardware() (available bool, deviceName string) {
	vkHwMu.Lock()
	defer vkHwMu.Unlock()
	if vkHwProbed {
		return vkHwAvailable, vkHwDevice
	}
	fn := vkHwProbeFn
	if fn == nil {
		fn = defaultVulkanHardwareProbe
	}
	name, err := fn()
	vkHwProbed = true
	vkHwAvailable = err == nil
	vkHwDevice = name
	return vkHwAvailable, vkHwDevice
}

// ResetVulkanHardwareProbe clears only the cached physical-device presence.
func ResetVulkanHardwareProbe() {
	vkHwMu.Lock()
	vkHwProbed = false
	vkHwAvailable = false
	vkHwDevice = ""
	vkHwMu.Unlock()
}

// SetVulkanHardwareProbeForTest overrides the physical-device probe and clears
// its cache. Passing nil restores the real probe. Tests only.
func SetVulkanHardwareProbeForTest(fn func() (string, error)) {
	vkHwMu.Lock()
	vkHwProbeFn = fn
	vkHwProbed = false
	vkHwAvailable = false
	vkHwDevice = ""
	vkHwMu.Unlock()
}

func defaultVulkanHardwareProbe() (string, error) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		return "", fmt.Errorf("vulkan backend is only supported on Windows and Linux (this OS is %s)", runtime.GOOS)
	}
	dev, err := vk.NewDeviceWithMinHeap(vulkanHwProbeMinHeap)
	if err != nil {
		return "", err
	}
	defer dev.Close()
	return dev.Info.Name, nil
}

// VulkanProbeAttempts returns how many times the Vulkan probe actually ran
// in this process. 1 means every later embedder reused the verdict.
func VulkanProbeAttempts() int {
	vkProbeMu.Lock()
	defer vkProbeMu.Unlock()
	return vkProbeRuns
}
