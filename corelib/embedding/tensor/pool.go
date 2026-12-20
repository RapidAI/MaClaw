package tensor

import (
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
)

// Persistent worker pool for matmul parallel sections.
// Avoids spawning/joining NumCPU goroutines on every MatMul call
// (~70 layers × 4 matmuls × 16 spawns was a measurable cost).
//
// Jobs travel through a bounded lock-free MPMC ring instead of a Go channel,
// and workers poll the ring for a short budget before parking. A channel
// parks every worker at each phase boundary: on the Ryzen 7 8745HS a 12-way
// dispatch cost 2.9 µs with hot workers but 13.6 µs after a 14 µs serial gap,
// and a Qwen3 layer runs ~10 dispatches with serial stages in between.
// Completion follows the same spin-then-park rule instead of sync.WaitGroup,
// whose Wait parks the caller immediately.

type matmulRangeJob struct {
	start, end int
	fn         func(start, end int)
	run        func()
	task       matmulRangeTask
	asyncTask  AsyncTask
	wg         *sync.WaitGroup
	grp        *poolGroup
}

type matmulRangeTask interface {
	runRange(start, end int)
}

// AsyncTask is one non-partitioned unit of work submitted to the matmul pool.
// It lets hot callers reuse a structured task instead of allocating a closure.
type AsyncTask interface {
	RunAsyncTask()
}

// poolGroup counts outstanding jobs and lets the submitter spin briefly
// before parking on the completion channel.
type poolGroup struct {
	n       atomic.Int64
	waiters atomic.Int32
	ch      chan struct{}
}

func newPoolGroup() *poolGroup {
	return &poolGroup{ch: make(chan struct{}, 1)}
}

func (g *poolGroup) add(n int) { g.n.Add(int64(n)) }

func (g *poolGroup) done() {
	if g.n.Add(-1) == 0 && g.waiters.Load() != 0 {
		select {
		case g.ch <- struct{}{}:
		default:
		}
	}
}

// Spin budgets, in cpuPause iterations (~15 ns each on the 8745HS, so both
// are ~45 µs). The worker budget is how long an idle worker keeps polling
// between phases; the wait budget is how long the submitting goroutine polls
// for the last job before parking itself. 3000/3000 beat 1200 and 2000 on
// short text by ~2% in an interleaved A/B and tied on long text.
//
// Re-measured on the 16-worker pool: a smaller worker budget is worse, so
// the spinning idle workers are not stealing throughput from the threads
// that work (interleaved ABBA, paired medians against 3000, one 258-token
// and one 50-token embed per block):
//
//	budget   long      short
//	1000     +3.03%    +1.91%
//	200      +3.81%    +8.70%
//
// Parking sooner costs more in dispatch latency than the spinning costs in
// shared execution slots.
const (
	poolSpinBudget = 3000
	poolWaitSpin   = 3000
)

func (g *poolGroup) wait() {
	for i := 0; i < poolWaitSpin; i++ {
		if g.n.Load() == 0 {
			return
		}
		cpuPause()
	}
	g.waiters.Store(1)
	if g.n.Load() == 0 {
		g.waiters.Store(0)
		return
	}
	<-g.ch
	g.waiters.Store(0)
}

// poolQueueSize must be a power of two and exceed the largest dispatch burst
// (poolSize-1 ≤ 15) with headroom for concurrent submitters.
const (
	poolQueueSize = 64
	poolQueueMask = poolQueueSize - 1
	// poolMaxSize bounds the spawned pool workers; poolWidth is the
	// parallelism the matmul path asks for. The pool holds more workers
	// than the width so a batch of texts can give every text more than one
	// kernel thread without those threads queueing behind the width: a
	// queued batch of 16 texts at three threads each submits 32 jobs, and a
	// 12-worker pool can only run 12 of them at a time.
	//
	// Measured on Ryzen 7 8745HS (8C/16T) with Qwen3-Embedding-0.6B Q8_0,
	// interleaved ABBA blocks of the queued batch (17 mixed 20..160-word
	// texts) across two builds, one with 12 spawned workers and one with
	// 16: the 16-worker pool won 6 of 8 paired blocks, paired median -3.1%
	// and overall median 1540.5ms -> 1467.0ms (-4.8%). The default width
	// stays 12, so the extra workers are parked unless a batch needs them.
	//
	// The width is also the whole pipeline's sweet spot on this CPU.
	// Measured 2026-12-21 with the same model, single-text embed and
	// 24-text batch, paired A/B inside one process with the arm order
	// randomized per block:
	//
	//   width 8   short +10.5% (15 of 96 pairs faster), batch +0.6%
	//   width 12  the default
	//   width 16  short +2.8% (16 of 40 pairs) with the whole forward at
	//              16, +1.5% (24 of 48) with only the matmul at 16
	//
	// 16 threads look better for one matmul in isolation (the same
	// 26x1024x3072 tile runs 50us at 16 workers against 75us at 12: with
	// every core doubled the SMT siblings balance, while 12 workers
	// leave 4 cores with one thread and 4 with two), but the forward does
	// not take it: widening only the matmul still lost 1.5%, so the loss
	// is not in the other phases either. The idle workers spin while they
	// wait (they burn about 40% of the CPU of a single-text embed), and
	// this host's run-to-run drift is larger than the effect: an earlier
	// 20-pair run of the same A/B came out with the opposite sign (-7.0%),
	// so only the larger randomized runs are quoted here.
	//
	// What a dispatch costs, measured in the same process: a hot one
	// (the workers are still spinning) is 1.75us at 4 workers and 3.52us
	// at 12; a cold one (the workers parked, so the wake goes through
	// the scheduler) is 14.7us and 33.0us. A single-text embed dispatches
	// 221 times and runs 2431 worker jobs; the workers park 352 times in
	// that embed, and the submitter never parks (its wait budget is
	// enough) and spends 2.05ms per embed waiting for the last job.
	//
	// The queue is polled on every spin iteration on purpose. Polling
	// every 4th/8th/16th iteration cuts the dispatch cost (12 workers:
	// 2.62us -> 2.15 -> 1.72 -> 1.54us) because the worker stops
	// fighting the producer for the queue's cache line, but the
	// end-to-end forward gets 3.8-4.1% SLOWER (44 paired blocks, arm
	// order randomized per block): the dispatch is not the cost that
	// matters, the latency of SEEING the job is.
	//
	// The poll also starts with a tail/head pre-check, and that stays too.
	// Dropping it (pop() alone, two fewer contended cache-line loads per
	// iteration) was measured with the arm order randomized per block: 48
	// paired blocks gave -0.99% on a 24-text batch (30 of 48 pairs
	// faster) and -0.30% on a single text (25 of 48), and a second,
	// batch-only run of 40 blocks came out at +0.27% (19 of 40 faster).
	// The sign flips between runs, so the effect is noise: the spin cost
	// is real but it is not what the forward waits on.
	//
	// Note for the next measurement: this host's time.Now() cannot
	// resolve intervals below about 100us (400 trivial deltas read 0,
	// and a 20000-iteration busy loop reads 0.00us), so every number
	// above is an aggregate over many iterations.
	poolMaxSize = 16
	poolWidth   = 12
)

type poolCell struct {
	seq atomic.Uint64
	job matmulRangeJob
}

// poolQueue is a Vyukov bounded MPMC queue: the producer claims a cell by
// bumping head, writes the job, then publishes it by storing seq = pos+1.
// A consumer claims the cell by bumping tail and retires it by storing
// seq = pos+poolQueueSize. Slot ownership keeps writers and readers of a cell
// disjoint, and the seq atomics order the job fields.
type poolQueue struct {
	_     [64]byte
	cells [poolQueueSize]poolCell
	head  atomic.Uint64
	_     [56]byte
	tail  atomic.Uint64
	_     [56]byte
}

func (q *poolQueue) init() {
	for i := range q.cells {
		q.cells[i].seq.Store(uint64(i))
	}
}

func (q *poolQueue) push(j matmulRangeJob) {
	for {
		pos := q.head.Load()
		c := &q.cells[pos&poolQueueMask]
		d := int64(c.seq.Load()) - int64(pos)
		if d == 0 {
			if q.head.CompareAndSwap(pos, pos+1) {
				c.job = j
				c.seq.Store(pos + 1)
				poolWakeOne()
				return
			}
			continue
		}
		if d < 0 {
			// Full: let workers drain before retrying.
			cpuPause()
		}
	}
}

func (q *poolQueue) pop() (matmulRangeJob, bool) {
	pos := q.tail.Load()
	c := &q.cells[pos&poolQueueMask]
	if int64(c.seq.Load()) != int64(pos+1) {
		return matmulRangeJob{}, false
	}
	if !q.tail.CompareAndSwap(pos, pos+1) {
		return matmulRangeJob{}, false
	}
	j := c.job
	c.seq.Store(pos + poolQueueSize)
	return j, true
}

type poolWorker struct {
	wake chan struct{}
}

var (
	poolOnce    sync.Once
	jobQueue    poolQueue
	poolSize    int32
	poolInited  int32
	jobEnqueueN int64
	workers     [poolMaxSize]poolWorker
	parkedMask  atomic.Uint64
)

// JobEnqueueCount is the number of jobs submitted to the process-wide matmul pool.
func JobEnqueueCount() int64 { return atomic.LoadInt64(&jobEnqueueN) }

// ResetJobEnqueueCount zeros the enqueue counter (tests).
func ResetJobEnqueueCount() { atomic.StoreInt64(&jobEnqueueN, 0) }

// poolWakeOne hands a freshly pushed job to one parked worker, if any. Each
// push wakes at most one worker: jobs and workers are interchangeable, and a
// parked worker re-checks the queue after registering itself, so no wakeup
// can be lost.
func poolWakeOne() {
	for {
		m := parkedMask.Load()
		if m == 0 {
			return
		}
		i := bits.TrailingZeros64(m)
		if parkedMask.CompareAndSwap(m, m&^(uint64(1)<<uint(i))) {
			select {
			case workers[i].wake <- struct{}{}:
			default:
			}
			return
		}
	}
}

func poolClearParked(bit uint64) {
	for {
		m := parkedMask.Load()
		if m&bit == 0 || parkedMask.CompareAndSwap(m, m&^bit) {
			return
		}
	}
}

func poolRun(j matmulRangeJob) {
	if j.task != nil {
		j.task.runRange(j.start, j.end)
	} else if j.asyncTask != nil {
		j.asyncTask.RunAsyncTask()
	} else if j.run != nil {
		j.run()
	} else {
		j.fn(j.start, j.end)
	}
	if j.grp != nil {
		j.grp.done()
	} else if j.wg != nil {
		j.wg.Done()
	}
}

func poolWorkerLoop(idx int) {
	w := &workers[idx]
	bit := uint64(1) << uint(idx)
	spin := poolSpinBudget
	for {
		if jobQueue.tail.Load() != jobQueue.head.Load() {
			if j, ok := jobQueue.pop(); ok {
				poolRun(j)
				spin = 0
				continue
			}
		}
		if spin < poolSpinBudget {
			spin++
			cpuPause()
			continue
		}
		// Publish the parked bit, re-check for work, then block.
		for {
			m := parkedMask.Load()
			if parkedMask.CompareAndSwap(m, m|bit) {
				break
			}
		}
		if jobQueue.tail.Load() != jobQueue.head.Load() {
			if j, ok := jobQueue.pop(); ok {
				poolClearParked(bit)
				poolRun(j)
				spin = 0
				continue
			}
		}
		<-w.wake
		poolClearParked(bit)
		spin = 0
	}
}

func ensureMatmulPool() {
	poolOnce.Do(func() {
		// Respect GOMAXPROCS: callers use it to cap actual CPU parallelism
		// (including reproducible single-core inference). Spawning NumCPU jobs
		// when GOMAXPROCS=1 only adds queueing/context-switch overhead.
		n := runtime.GOMAXPROCS(0)
		// Cap workers: too many thrash L3 on encoder mats; CTC (N≈25k) still
		// benefits up to ~12 on 16-thread CPUs.
		if n > poolMaxSize {
			n = poolMaxSize
		}
		if n < 1 {
			n = 1
		}
		jobQueue.init()
		atomic.StoreInt32(&poolSize, int32(n))
		for i := 0; i < n; i++ {
			workers[i].wake = make(chan struct{}, 1)
			idx := i
			go poolWorkerLoop(idx)
		}
		atomic.StoreInt32(&poolInited, 1)
	})
}

// poolSubmit publishes one job. Safe to call from any goroutine after (or
// before) pool init; the pool is initialized lazily on first use.
func poolSubmit(j matmulRangeJob) {
	ensureMatmulPool()
	jobQueue.push(j)
}

// PoolWorkers is the matmul pool width.
func PoolWorkers() int { return poolWorkers() }

// PoolJobCapacity reports how many jobs the pool queue holds at once. A
// batch of texts that gives every text more than one kernel thread submits
// one job per extra thread and waits for it, so the batch's per-text width
// must stay inside this capacity: more outstanding jobs than the ring can
// hold make the submitter spin on a full queue.
func PoolJobCapacity() int { return poolQueueSize }

func poolWorkers() int {
	ensureMatmulPool()
	ps := int(atomic.LoadInt32(&poolSize))
	n := int(atomic.LoadInt32(&matMulMaxParallel))
	if n > 0 {
		if n > ps {
			return ps
		}
		return n
	}
	if ps > poolWidth {
		return poolWidth
	}
	return ps
}

// matMulWorkersFor limits only small encoder projections. For these shapes the
// 12-way pool's dispatch and cache traffic can outweigh its extra compute lanes;
// SenseVoice command-length audio commonly reaches M=5..8 here. Very wide CTC
// argmax (N≈25k) retains the full pool even for short utterances.
func matMulWorkersFor(M, N, K int) int {
	nw := poolWorkers()
	if M >= 2 && M <= 8 && N >= 512 && N <= 4096 && K >= 256 && nw > 8 {
		return 8
	}
	return nw
}

// ParallelRanges splits [0, total) into up to nw contiguous ranges and runs
// fn(start,end) on the matmul worker pool. fn must be safe for concurrent
// disjoint ranges. Prefer this over spawning goroutines per call site
// (e.g. attention heads across ~70 SANM layers).
func ParallelRanges(total int, fn func(start, end int)) {
	parallelRanges(total, fn)
}

// ParallelRangesCapped is ParallelRanges with a per-call worker cap
// (0 or negative = pool width).
func ParallelRangesCapped(total, maxWorkers int, fn func(start, end int)) {
	parallelRangesWithWorkers(total, workerCap(maxWorkers), fn)
}

// ParallelRangesSteal runs fn over disjoint contiguous ranges of [0,total) on
// up to nw worker-pool goroutines, but the ranges are claimed from a small
// atomic work queue (chunk = max(1, total/(nw*64))) instead of a static equal
// split. On SMT CPUs (12 pool workers on 8 physical cores) the sibling worker
// shares the execution units and runs noticeably slower than a solo core's
// worker, so a static split leaves the solo cores idle while it finishes its
// share. Work stealing lets the faster workers claim more of the row/block
// units. Per-unit results are independent, so the output is unchanged.
func ParallelRangesSteal(total, maxWorkers int, fn func(r0, r1 int)) {
	nw := rangeWorkers(total, workerCap(maxWorkers))
	if nw <= 0 {
		return
	}
	if nw == 1 {
		fn(0, total)
		return
	}
	chunk := total / (nw * 64)
	if chunk < 1 {
		chunk = 1
	}
	var next atomic.Int64
	ParallelRangesN(nw, func() {
		for {
			e := int(next.Add(int64(chunk)))
			s := e - chunk
			if s >= total {
				return
			}
			if e > total {
				e = total
			}
			fn(s, e)
		}
	})
}

// RunAsyncTask submits a reusable structured task. The caller owns wg and must
// wait before returning its task to a pool or mutating its fields.
func RunAsyncTask(task AsyncTask, wg *sync.WaitGroup) {
	wg.Add(1)
	poolSubmit(matmulRangeJob{asyncTask: task, wg: wg})
}

// RunAsync submits fn to the matmul worker pool and returns a wait func.
// Prefer this over bare `go fn()` in the encoder (reuses pool goroutines;
// ~70 SANM layers × go would otherwise thrash the runtime).
func RunAsync(fn func()) (wait func()) {
	grp := newPoolGroup()
	grp.add(1)
	poolSubmit(matmulRangeJob{run: fn, grp: grp})
	return grp.wait
}

// parallelRanges splits [0, total) into up to nw contiguous ranges and runs
// fn(start,end) on the pool. fn must be safe for concurrent disjoint ranges.
//
// For large totals (matmul N-partition), prefer chunks ≥32 so workers are not
// starved of B columns. Small totals (heads=4) keep full parallel width.
func parallelRanges(total int, fn func(start, end int)) {
	parallelRangesWithWorkers(total, poolWorkers(), fn)
}

func parallelRangesForMatMul(M, N, K int, fn func(start, end int)) {
	parallelRangesWithWorkers(N, matMulWorkersFor(M, N, K), fn)
}

func parallelRangesWithWorkers(total, nw int, fn func(start, end int)) {
	nw = rangeWorkers(total, nw)
	if nw <= 0 {
		return
	}
	if nw == 1 {
		fn(0, total)
		return
	}
	if nw > poolWidth {
		nw = poolWidth
	}
	grp := newPoolGroup()
	chunk := (total + nw - 1) / nw
	var jobs [poolMaxSize]matmulRangeJob
	n := 0
	for w := 0; w < nw; w++ {
		s := w * chunk
		e := s + chunk
		if e > total {
			e = total
		}
		if s >= e {
			break
		}
		jobs[n] = matmulRangeJob{start: s, end: e, fn: fn, grp: grp}
		n++
	}
	if n == 0 {
		return
	}
	grp.add(n)
	for i := 0; i < n; i++ {
		atomic.AddInt64(&jobEnqueueN, 1)
		poolSubmit(jobs[i])
	}
	grp.wait()
}

func rangeWorkers(total, nw int) int {
	if total <= 0 {
		return 0
	}
	if nw > total {
		nw = total
	}
	// Wide partitions only: avoid N=512 → 12×42-col slices (A reload thrash).
	// Keep minChunk=32: fatter floors (64/256) cut workers to ≤8 and regressed
	// e2e ~126ms → ~190ms+ on 8745HS (parallelism loss > L3 thrash savings).
	if total >= 384 {
		const minChunk = 32
		if maxUseful := (total + minChunk - 1) / minChunk; nw > maxUseful {
			nw = maxUseful
		}
	}
	if nw <= 1 {
		return 1
	}
	return nw
}

// flopThreshold: below this, serial is faster than pool dispatch.
// ~1e6 ≈ M=8×N=256×K=512 — small encoder tiles stay serial; CTC/FFN still parallel.
const flopThreshold int64 = 1_000_000

func shouldParallel(M, N, K int) bool {
	if poolWorkers() <= 1 {
		return false
	}
	if N <= 1 {
		return false
	}
	flops := int64(M) * int64(N) * int64(K)
	return flops >= flopThreshold
}
