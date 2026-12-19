package embedding

// threads.go — adaptive worker count for one Qwen3 forward pass.
//
// The embedding kernels are memory-bound once the Q8P int8 tiles are in play:
// adding threads past the memory-bandwidth knee buys almost no latency but
// costs a lot of total CPU. On low-end machines that shows up as a permanently
// busy CPU (fan spin, battery drain) for a latency gain no user can feel, so
// the default width is derived from the CPU rather than "all logical cores".

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// EmbedThreadsEnv overrides the adaptive worker count (0 or unset = adaptive).
const EmbedThreadsEnv = "MACLAW_EMBED_THREADS"

var (
	embedThreadsOnce sync.Once
	embedThreads     int
)

// EmbedThreads is the worker count one Qwen3 forward should use.
//
// Measured on Ryzen 7 8745HS (8C/16T, AVX-512) with Qwen3-Embedding-0.6B Q8_0,
// 26-token (short) and 377-token (long) inputs, 5 interleaved rounds, median
// latency per embed (MACLAW_EMBED_THREADS pins the count):
//
//	threads   short      long
//	4         46.9ms    641.7ms
//	6         45.1ms    516.7ms
//	8         38.9ms    522.8ms
//	12        35.5ms    433.0ms
//	16        34.2ms    427.9ms
//
// The int8 kernels used to flatten at 4 threads; with row-parallel quantize
// and attention phases, every phase scales further and SMT siblings help hide
// the L2/memory latency of the Q8P tiles. 12 threads (the worker-pool width)
// is the knee: 16 buys only ~1% more because the pool itself is capped there.
// The int8 path therefore uses the logical CPU count, capped at the pool
// width (12), while the float path (Q8P off) stays on physical cores with its
// own cap. GOMAXPROCS remains a hard ceiling.
func EmbedThreads() int {
	embedThreadsOnce.Do(func() {
		embedThreads = resolveEmbedThreads(
			os.Getenv(EmbedThreadsEnv),
			tensor.Q8PISAName(),
			physicalCores(),
			runtime.NumCPU(),
			runtime.GOMAXPROCS(0),
		)
	})
	return embedThreads
}

// resolveEmbedThreads is the pure policy behind EmbedThreads (tests call it
// directly with synthetic CPU shapes).
func resolveEmbedThreads(env, isa string, phys, logical, maxprocs int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(env)); err == nil && n > 0 {
		return n
	}
	cap := embedThreadCap(isa)
	// Physical cores are the real compute width; fall back to logical when the
	// platform cannot report them (phys <= 0).
	width := phys
	if embedThreadUsesSMT(isa) {
		// SMT siblings hide memory/L2 latency in the row-parallel phases.
		width = logical
	}
	if width <= 0 {
		width = logical
	}
	if width <= 0 {
		width = 1
	}
	if maxprocs > 0 && width > maxprocs {
		width = maxprocs
	}
	if width > cap {
		width = cap
	}
	if width < 1 {
		width = 1
	}
	return width
}

// embedThreadUsesSMT reports whether an ISA's kernels are latency-bound
// enough to profit from SMT siblings (the int8 paths are; the float path is
// compute-bound).
func embedThreadUsesSMT(isa string) bool {
	switch isa {
	case "avx512", "avxvnni", "avx2", "i8mm", "sdot":
		return true
	}
	return false
}

// embedThreadCap is the per-ISA latency/cost knee from the table above.
func embedThreadCap(isa string) int {
	switch isa {
	case "avx512", "avxvnni", "avx2", "i8mm", "sdot":
		// Matches the worker-pool width (12); more workers only queue.
		return 12
	case "off":
		// No int8 GEMM: the float kernels are compute-bound and keep paying
		// off across more cores.
		return 8
	default:
		return 4
	}
}

// PhysicalCores reports the physical core count the platform could determine
// (0 when unknown). Exposed for diagnostics: it is the basis for EmbedThreads.
func PhysicalCores() int { return physicalCores() }
