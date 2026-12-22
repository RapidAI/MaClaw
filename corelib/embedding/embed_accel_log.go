package embedding

// embed_accel_log.go — execution-path confirmation logs with a near-zero-cost
// hot path. Purpose: answer "did embedding actually run on the GPU (or CPU) and
// why", without slowing inference down.
//
// Default hot path cost per forward (inlineable): one atomic pointer load, a
// mode compare, two atomic adds (sequence count + CPU reason class) and one
// atomic load for first-inference check. No time.Now(), no Mutex, no defer, no
// env lookup, no string formatting and zero heap allocations. Summary output is
// produced by a single background ticker goroutine per live backend state
// (started at the end of initBackends, stopped on Close or next initBackends via
// atomic Swap + channel close) so low-traffic workloads still get summaries on
// schedule while the hot path never touches a lock or clock.
//
// While initBackends is running (startup self-checks and speed-gate probes)
// q.embedLog is nil, so probes cost one atomic load and log nothing.
//
// Env (read once per backend init):
//   - MACLAW_EMBED_ACCEL_LOG=1 (or "all"): log every inference call. Explicit
//     debugging mode with per-call synchronous log output — troubleshooting only.
//   - MACLAW_EMBED_ACCEL_LOG=0 (or "off"): silent.
//   - MACLAW_EMBED_ACCEL_LOG_SEC=<seconds>: summary window (default 30; 0 = off).

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	EmbedAccelLogEnv    = "MACLAW_EMBED_ACCEL_LOG"
	EmbedAccelLogSecEnv = "MACLAW_EMBED_ACCEL_LOG_SEC"
)

const (
	cpuWhyFloor = iota
	cpuWhyCap
	cpuWhyInactive
	cpuWhyOther
)

const (
	accelLogModeSummary = 0
	accelLogModeVerbose = 1
	accelLogModeOff     = -1
)

type embedAccelLogState struct {
	mode          int   // immutable after creation
	intervalNanos int64 // immutable after creation

	gpuSeqs atomic.Uint64
	cpuSeqs atomic.Uint64
	why     [4]atomic.Uint64

	loggedFirst atomic.Bool
	stopOnce    sync.Once
	stopCh      chan struct{}
	doneCh      chan struct{} // closed by ticker loop on exit (nil until loop started)
	sumMu       sync.Mutex    // background ticker only; never used by hot path
	winAt       time.Time
	lastGpu     uint64
	lastCpu     uint64
	lastWhy     [4]uint64
}

func newEmbedAccelLogState() *embedAccelLogState {
	s := &embedAccelLogState{
		mode:          accelLogModeSummary,
		intervalNanos: int64(30 * time.Second),
		stopCh:        make(chan struct{}),
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EmbedAccelLogEnv))) {
	case "0", "off":
		s.mode = accelLogModeOff
	case "1", "all":
		s.mode = accelLogModeVerbose
	}
	if v := strings.TrimSpace(os.Getenv(EmbedAccelLogSecEnv)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			s.intervalNanos = int64(f * float64(time.Second))
		}
	}
	return s
}

func (s *embedAccelLogState) stop() {
	s.stopOnce.Do(func() { close(s.stopCh) })
}

// stopEmbedAccelLog detaches and stops any current log state (nil-safe).
func (q *Qwen3Embedder) stopEmbedAccelLog() {
	if q == nil {
		return
	}
	if old := q.embedLog.Swap(nil); old != nil {
		old.stop()
	}
}

// startEmbedAccelLog installs a fresh log state and, in summary mode, starts its
// ticker. Any previous state is stopped first so re-init never leaks goroutines.
func (q *Qwen3Embedder) startEmbedAccelLog() {
	if q == nil {
		return
	}
	st := newEmbedAccelLogState()
	if old := q.embedLog.Swap(st); old != nil {
		old.stop()
	}
	if st.mode == accelLogModeSummary && st.intervalNanos > 0 {
		st.doneCh = make(chan struct{})
		go q.embedAccelLogLoop(st)
	}
}

func (q *Qwen3Embedder) embedAccelLogLoop(st *embedAccelLogState) {
	ticker := time.NewTicker(time.Duration(st.intervalNanos))
	defer func() {
		ticker.Stop()
		close(st.doneCh)
	}()
	for {
		select {
		case <-ticker.C:
			q.flushEmbedAccelSummary(st)
		case <-st.stopCh:
			return
		}
	}
}

func (q *Qwen3Embedder) cpuWhyClass(n int) int {
	if n > qwen3VKMaxSeqTokens || n > qwen3VKBatchRows() {
		return cpuWhyCap
	}
	if q.vkGPU.Load() != nil {
		if !q.vkSeqOnGPU(n) {
			return cpuWhyFloor
		}
		return cpuWhyOther
	}
	if q.npu.Load() != nil || q.gpu.Load() != nil {
		return cpuWhyOther
	}
	return cpuWhyInactive
}

func (q *Qwen3Embedder) noteEmbedAccelGPU(nSeq int, label string) {
	if q == nil || nSeq <= 0 {
		return
	}
	st := q.embedLog.Load()
	if st == nil {
		return
	}
	if st.mode != accelLogModeSummary {
		q.noteEmbedAccelNonDefaultGPU(st, nSeq, label)
		return
	}
	st.gpuSeqs.Add(uint64(nSeq))
	if !st.loggedFirst.Load() {
		q.logFirstEmbedAccel(st, true, label, 0)
	}
}

//go:noinline
func (q *Qwen3Embedder) noteEmbedAccelNonDefaultGPU(st *embedAccelLogState, nSeq int, label string) {
	if st.mode == accelLogModeVerbose {
		log.Printf("[qwen3-embed] call backend=%s on_gpu=true seqs=%d", label, nSeq)
	}
}

func (q *Qwen3Embedder) noteEmbedAccelCPUSingle(tokens int) {
	if q == nil {
		return
	}
	st := q.embedLog.Load()
	if st == nil {
		return
	}
	if st.mode != accelLogModeSummary {
		q.noteEmbedAccelNonDefaultCPU(st, tokens)
		return
	}
	c := q.cpuWhyClass(tokens)
	st.cpuSeqs.Add(1)
	st.why[c].Add(1)
	if !st.loggedFirst.Load() {
		q.logFirstEmbedAccel(st, false, "CPU-SIMD", c)
	}
}

//go:noinline
func (q *Qwen3Embedder) noteEmbedAccelNonDefaultCPU(st *embedAccelLogState, tokens int) {
	if st.mode == accelLogModeVerbose {
		log.Printf("[qwen3-embed] call backend=CPU-SIMD on_gpu=false reason=%s", cpuWhyName(q.cpuWhyClass(tokens)))
	}
}

func (q *Qwen3Embedder) noteEmbedAccelCPUPacked(segs []packedSegment) {
	if q == nil || len(segs) == 0 {
		return
	}
	st := q.embedLog.Load()
	if st == nil {
		return
	}
	if st.mode != accelLogModeSummary {
		if st.mode == accelLogModeVerbose {
			log.Printf("[qwen3-embed] call backend=CPU-SIMD on_gpu=false reason=packed seqs=%d", len(segs))
		}
		return
	}
	var local [4]uint64
	for i := range segs {
		local[q.cpuWhyClass(len(segs[i].ids))]++
	}
	st.cpuSeqs.Add(uint64(len(segs)))
	for c := range local {
		if local[c] > 0 {
			st.why[c].Add(local[c])
		}
	}
	if !st.loggedFirst.Load() {
		q.logFirstEmbedAccel(st, false, "CPU-SIMD", firstNonZeroWhy(local))
	}
}

//go:noinline
func (q *Qwen3Embedder) logFirstEmbedAccel(st *embedAccelLogState, onGPU bool, label string, whyClass int) {
	if !st.loggedFirst.CompareAndSwap(false, true) {
		return // another goroutine already logged first inference
	}
	if onGPU {
		log.Printf("[qwen3-embed] first inference on GPU backend=%s", label)
		return
	}
	detail := q.embedAccelCPUDetail(whyClass)
	log.Printf("[qwen3-embed] first inference on CPU-SIMD reason=%s detail=%q", cpuWhyName(whyClass), detail)
}

// flushEmbedAccelSummary runs on the background ticker goroutine only (may
// block on sumMu safely: inference never locks sumMu). Windows with zero
// sequences are skipped so idle machines do not get periodic log spam.
func (q *Qwen3Embedder) flushEmbedAccelSummary(st *embedAccelLogState) {
	st.sumMu.Lock()
	now := time.Now()
	if st.winAt.IsZero() {
		st.winAt = now
	}
	elapsed := now.Sub(st.winAt)
	if elapsed.Nanoseconds() < st.intervalNanos {
		st.sumMu.Unlock()
		return
	}
	gpuNow, cpuNow := st.gpuSeqs.Load(), st.cpuSeqs.Load()
	gpuDelta, cpuDelta := gpuNow-st.lastGpu, cpuNow-st.lastCpu
	var whyDelta [4]uint64
	for i := range whyDelta {
		cur := st.why[i].Load()
		whyDelta[i] = cur - st.lastWhy[i]
		st.lastWhy[i] = cur
	}
	st.lastGpu, st.lastCpu = gpuNow, cpuNow
	st.winAt = now
	st.sumMu.Unlock()

	if gpuDelta+cpuDelta == 0 {
		return // no traffic in this window: stay quiet
	}
	info := q.Accel()
	gpuPct := 0.0
	if total := gpuDelta + cpuDelta; total > 0 {
		gpuPct = 100 * float64(gpuDelta) / float64(total)
	}
	log.Printf("[qwen3-embed] window %s usage: pinned_backend=%s gpu_device=%q GPU seqs=%d (%.1f%%) CPU seqs=%d (below_floor=%d over_cap=%d gpu_inactive=%d other=%d)",
		elapsed.Round(time.Millisecond).String(), info.Backend, info.Device, gpuDelta, gpuPct, cpuDelta,
		whyDelta[cpuWhyFloor], whyDelta[cpuWhyCap], whyDelta[cpuWhyInactive], whyDelta[cpuWhyOther])
}

func (q *Qwen3Embedder) embedAccelCPUDetail(whyClass int) string {
	switch whyClass {
	case cpuWhyCap:
		return fmt.Sprintf("sequence over GPU token/arena cap (token cap %d, arena %d rows)", qwen3VKMaxSeqTokens, qwen3VKBatchRows())
	case cpuWhyOther:
		if q.vkGPU.Load() != nil || q.gpu.Load() != nil || q.npu.Load() != nil {
			return "host CPU route selected this sequence (e.g. prefix CPU route or opt-in per-item route)"
		}
	}
	if r := q.GPUReason(); r != "" {
		return r
	}
	if q.vkGPU.Load() != nil {
		if prof := q.vkSpeedProf.Load(); prof != nil {
			return "bucket below GPU speed/cosine floor (tier route): " + prof.describe()
		}
		return "below measured GPU speed floor (tier route)"
	}
	return "GPU backend inactive"
}

func firstNonZeroWhy(w [4]uint64) int {
	for i, n := range w {
		if n > 0 {
			return i
		}
	}
	return 0
}

func cpuWhyName(c int) string {
	switch c {
	case cpuWhyFloor:
		return "below-gpu-speed-floor"
	case cpuWhyCap:
		return "over-token-cap"
	case cpuWhyInactive:
		return "gpu-backend-inactive"
	default:
		return "cpu-route"
	}
}
