package embedding

import "os"

// Default policy: GPU-first once Vulkan has passed the startup gate (default
// cpu/gpu ratio >= 0.5, i.e. GPU speed at least half of CPU). Offloading to the
// GPU is preferred over shaving tens of milliseconds off wall latency, because
// the point of Vulkan embedding is to leave the CPU free for other apps.
//
// The cached-prefix CPU suffix route below is therefore opt-in only
// (MACLAW_QWEN3_PREFIX_CPU_ROUTE=1). When explicitly enabled on Ryzen 7 8745HS
// + Radeon 780M with Q8P two-pass activations, cached-prefix CPU suffixes of
// 5–34 rows beat Vulkan's full-prompt forward by 2.6–3.85x in wall time at the
// cost of occupying CPU cores. The startup-gate ceiling keeps clearly faster
// GPUs on the GPU.
const (
	qwen3PrefixCPUMaxSeq       = 64
	qwen3PrefixCPUMinWorkers   = 4
	qwen3PrefixCPUMaxGateRatio = 1.25
)

func qwen3PrefixCPURouteOn() bool {
	return os.Getenv("MACLAW_QWEN3_PREFIX_CPU_ROUTE") == "1"
}

func (q *Qwen3Embedder) prefixCPURouteBackendOK() bool {
	if q == nil || !qwen3PrefixCPURouteOn() || !q.q8p || q.vkGPU.Load() == nil {
		return false
	}
	ratio := q.GPUGateInfo().Ratio
	return ratio > 0 && ratio <= qwen3PrefixCPUMaxGateRatio
}

func (q *Qwen3Embedder) preferCPUForPrefix(pre *qwen3PrefixKV, total, maxWorkers int) bool {
	return q.prefixCPURouteBackendOK() && pre != nil && pre.n > 0 &&
		total > pre.n && total-pre.n <= qwen3PrefixCPUMaxSeq && maxWorkers >= qwen3PrefixCPUMinWorkers
}
