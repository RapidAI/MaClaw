//go:build amd64

package tensor

import (
	"sync"
	"sync/atomic"
)

// q8ParallelPrebuild distributes the per-GEMM A-panel quantization of the
// K=2048 FFN down-projection across the same matmul-pool workers that then
// run the N ranges. Every worker previously quantized the whole [M,K]
// activation itself: profile of a SenseVoice encode showed
// quantizePanel8Q8UAVX512 at ~15% of the FFN-down GEMM's CPU (0.42s of 2.84s
// in the ffndown benchmark), repeated once per worker range. Splitting the
// panel build into pool jobs keeps the one-copy CPU saving (quantize drops to
// ~0.6%) without the serial critical path the opt-in q8PrebuiltAPanels pays.
//
// Only the K=2048 layout uses this: the K=512 projections quantize A in
// ~6µs per worker (~6.7% of the whole GEMM's CPU across all workers), which
// is less than the extra job round-trip the barrier costs on the critical
// path, so those stay on per-worker quantize.
var q8ParallelPrebuild = true

// SetQ8ParallelPrebuildForTest toggles the distributed panel prebuild.
func SetQ8ParallelPrebuildForTest(enabled bool) { q8ParallelPrebuild = enabled }

// q8PanelQuantJob quantizes panel range [i0,i1) of a prebuilt K=2048 container
// on the matmul pool (implements matmulRangeTask).
type q8PanelQuantJob struct {
	pre *q8PrebuiltA
	a   []float32
	M   int
}

func (j *q8PanelQuantJob) runRange(i0, i1 int) {
	q8K2048PanelsFill(j.pre.k2048, j.a, j.M, i0, i1)
}

// q8PrebuiltAParallel builds the A panels for a parallel FFN-down dispatch with
// one panel-range job per worker. Returns nil for shapes the kernels will not
// read panels for, when there is nothing to share (nw <= 1 or a single panel),
// or when the distributed prebuild is disabled. The caller owns the returned
// container and must release it with q8PrebuiltAPut.
func q8PrebuiltAParallel(a []float32, b *Q8Tensor, M, N, K int, relu, accum bool, nw int) *q8PrebuiltA {
	if !q8ParallelPrebuild || nw <= 1 {
		return nil
	}
	kind, n := q8PrebuiltKind(a, b, M, N, K, relu, accum)
	if kind != q8PrebuiltK2048 || n < 2 {
		return nil
	}
	pre := q8PrebuiltAGet(0, n, 0)
	for i := range pre.k2048 {
		pre.k2048[i] = q8APanelPool.Get().(*q8APanel8)
	}
	job := &q8PanelQuantJob{pre: pre, a: a, M: M}
	nj := n
	if nj > nw {
		nj = nw
	}
	chunk := (n + nj - 1) / nj
	ensureMatmulPool()
	var wg sync.WaitGroup
	for s := 0; s < n; s += chunk {
		e := s + chunk
		if e > n {
			e = n
		}
		wg.Add(1)
		atomic.AddInt64(&jobEnqueueN, 1)
		poolSubmit(matmulRangeJob{start: s, end: e, task: job, wg: &wg})
	}
	wg.Wait()
	return pre
}
