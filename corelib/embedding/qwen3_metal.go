package embedding

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// Metal GPU backend selection (darwin only). Metal is on by default
// (HWAccelPreferred default true); MACLAW_QWEN3_METAL=0 disables it. Adoption
// requires numeric self-check plus not being very slow (absolute per-sequence
// GPU ms budget, MACLAW_QWEN3_METAL_MAX_MS override; =0 disables speed gate).
// Once adopted, Metal serves all Embed/Batch/pooled calls; a runtime GPU error
// permanently falls back to the CPU for this embedder.

const (
	qwen3MetalSelfCheckMinCos       = 0.9999
	qwen3MetalPooledSelfCheckMinCos = 0.999 // matches TestVulkanPooledMatchesCPU pooled floor
)

// packMetalQ8 lays concatenated Q8_0 matrices out as int8 qs [K][N] and f32
// scales [N][K/32]. Four consecutive columns at one k are adjacent, which is
// what the Metal matmul loads with a char4. qa/sa are the free tails of the
// arena; the returned counts are the bytes and floats consumed.
func packMetalQ8(qa []byte, sa []float32, ts ...*tensor.Q8Tensor) (qBytes, sFloats int, err error) {
	if len(ts) == 0 || ts[0] == nil {
		return 0, 0, fmt.Errorf("metal: no weights")
	}
	K := ts[0].Cols
	totalN := 0
	for _, t := range ts {
		if t == nil || t.Cols != K || K%32 != 0 || len(t.Data) < t.Rows*t.Cols/32*34 {
			return 0, 0, fmt.Errorf("metal: bad weight shape")
		}
		totalN += t.Rows
	}
	nb := K / 32
	if len(qa) < totalN*K || len(sa) < totalN*nb {
		return 0, 0, fmt.Errorf("metal: short weight buffer")
	}
	n := 0
	for _, t := range ts {
		tNB := t.Cols / 32
		for r := 0; r < t.Rows; r++ {
			for b := 0; b < tNB; b++ {
				blk := t.Data[(r*tNB+b)*34 : (r*tNB+b+1)*34]
				sa[n*nb+b] = f16ToF32(binary.LittleEndian.Uint16(blk))
				for k := 0; k < 32; k++ {
					qa[(b*32+k)*totalN+n] = blk[2+k]
				}
			}
			n++
		}
	}
	return totalN * K, totalN * nb, nil
}

func f16ToF32(h uint16) float32 {
	sign := uint32(h>>15) << 31
	exp := uint32(h>>10) & 0x1f
	man := uint32(h) & 0x3ff
	switch {
	case exp == 0:
		if man == 0 {
			return math.Float32frombits(sign)
		}
		f := float32(man) / 1024 / 16384 // subnormal: man × 2^-24
		if sign != 0 {
			return -f
		}
		return f
	case exp == 31:
		return math.Float32frombits(sign | 0x7f800000 | man<<13)
	}
	return math.Float32frombits(sign | (exp+112)<<23 | man<<13)
}

// metalSelfCheck runs the Metal backend over several probe texts, packed into
// one forward, and requires every vector to match the CPU path. It returns the
// first failure with enough context to diagnose it.
func (q *Qwen3Embedder) metalSelfCheck(g *qwen3GPU) error {
	texts := []string{
		"Metal self-check: send this file to zhangsan",
		"查询 api2 服务器状态",
	}
	seqs := make([][]int, len(texts))
	for i, t := range texts {
		seqs[i] = q.Tokenize(t)
		if len(seqs[i]) == 0 {
			return fmt.Errorf("empty probe text %d", i)
		}
	}
	got := make([][]float32, len(seqs))
	for i := range got {
		got[i] = make([]float32, q.hp.Dim)
	}
	if err := g.forward(q, seqs, got); err != nil {
		return err
	}
	minCos, worst := 1.0, 0
	for i, ids := range seqs {
		if !allFinite(got[i]) {
			return fmt.Errorf("non-finite GPU output for probe text %d", i)
		}
		// forwardPool/forwardFrom returns slices aliasing scratch; read them
		// BEFORE putScratch hands the buffer back to the pool.
		c, err := func() (float64, error) {
			s := q.getScratch(len(ids) + 8)
			defer q.putScratch(s)
			ref, err := q.forwardFrom(ids, nil, nil, s, EmbedThreads())
			if err != nil {
				return 0, err
			}
			// forwardFrom already applies the output norm, so normalise only
			// the GPU side; results are independent of CPU worker count.
			gn := make([]float32, q.hp.Dim)
			tensor.RMSNorm(gn, got[i], q.outputNorm, q.hp.RMSNormEps)
			return qwen3MetalCos(gn, ref[:q.hp.Dim]), nil
		}()
		if err != nil {
			return err
		}
		if math.IsNaN(c) || c < minCos {
			minCos, worst = c, i
		}
	}
	if os.Getenv("MACLAW_QWEN3_METAL_SKIP") != "" {
		return nil // timing experiments only; output is not trustworthy
	}
	if !(minCos >= qwen3MetalSelfCheckMinCos) {
		return fmt.Errorf("worst cos %.6f < %.4f (probe text %d)", minCos, qwen3MetalSelfCheckMinCos, worst)
	}
	return nil
}

// qwen3MetalBatchRows caps the rows packed into one GPU forward by EmbedBatch.
var qwen3MetalBatchRows = func() int {
	if v, err := strconv.Atoi(os.Getenv("MACLAW_QWEN3_METAL_BATCH_ROWS")); err == nil && v > 0 {
		return v
	}
	return 2048
}()

// initGPU brings the Metal backend up on macOS. It reports whether the backend
// was adopted, so the device chain (device_select.go) knows to stop here.
func (q *Qwen3Embedder) initGPU() bool {
	if runtime.GOOS != "darwin" {
		q.setGPUReason("metal backend is only supported on macOS (this OS is " + runtime.GOOS + ")")
		return false
	}
	if os.Getenv("MACLAW_QWEN3_METAL") == "0" {
		q.setGPUReason("disabled by MACLAW_QWEN3_METAL=0")
		return false
	}
	if !HWAccelPreferred() {
		q.setGPUReason("hardware acceleration off")
		return false
	}
	f16 := os.Getenv("MACLAW_QWEN3_METAL_F16") == "1"
	g, err := newQwen3GPU(q)
	if err != nil && f16 {
		// A half kernel that fails to compile must not take Metal down with it.
		log.Printf("qwen3: Metal f16 compile failed (%v); using float32", err)
		g, err = newQwen3GPUFloat(q)
		f16 = false
	}
	if err != nil {
		q.setGPUReason(err.Error())
		return false
	}
	// Correctness gate: the candidate backend must reproduce the CPU vectors
	// before it is allowed to serve requests. Every probe text is compared (not
	// just one) because the GPU packs its sequences, so a broken segment or mask
	// can corrupt some inputs while leaving others correct; the run also
	// exercises several sequence lengths.
	err = q.metalSelfCheck(g)
	if err != nil && f16 {
		g.release()
		log.Printf("qwen3: Metal f16 self-check failed (%v); using float32", err)
		g, err = newQwen3GPUFloat(q)
		if err == nil {
			err = q.metalSelfCheck(g)
		}
	}
	if err != nil {
		if g != nil {
			g.release()
		}
		q.setGPUReason("self-check: " + err.Error())
		log.Printf("qwen3: Metal disabled — %s", q.GPUReason())
		return false
	}
	if st, serr := q.measureMetalSpeed(g); os.Getenv("MACLAW_QWEN3_METAL_SKIP") != "" {
		// Timing experiments with skipped kernels: skip speed and pooled gates.
	} else if serr != nil {
		g.release()
		q.setGPUReason("speed probe: " + serr.Error())
		log.Printf("qwen3: Metal disabled — %s", q.GPUReason())
		return false
	} else {
		log.Printf("qwen3: Metal speed check: %.1f ms/sequence (budget %.1f ms), cpu %.1f ms, ratio %.2fx",
			st.gpuPerSeqMs, st.budget, st.cpuMs, st.ratio)
		if !st.ok {
			g.release()
			reason := fmt.Sprintf("very slow metal gpu: %.1f ms/sequence exceeds budget %.1f ms (set MACLAW_QWEN3_METAL_MAX_MS=0 to override)", st.gpuPerSeqMs, st.budget)
			q.setGPUReason(reason)
			log.Printf("qwen3: Metal disabled — %s", reason)
			return false
		}
	}
	g.pooledOK = false
	if qwen3MetalPooledOn && os.Getenv("MACLAW_QWEN3_METAL_SKIP") == "" {
		if perr := q.metalPooledSelfCheck(g); perr != nil {
			log.Printf("qwen3: Metal pooled self-check failed (%v); using CPU for pooled embeddings only", perr)
		} else {
			g.pooledOK = true
		}
	}
	q.setGPUReason("")
	q.gpu.Store(g)
	log.Printf("qwen3: Metal GPU backend active (%s, %d MB weights)", g.dev.Name, g.WeightBytes>>20)
	return true
}

// qwen3MetalMaxGPUMs is the per-sequence GPU ms ceiling that separates usable
// Metal devices from very slow ones. Default 150 + 1.5*segLen ms (generous:
// Apple Silicon is typically 5-25 ms/seq here; only sub-second-per-prompt GPUs
// are refused). MACLAW_QWEN3_METAL_MAX_MS sets a flat ms ceiling; =0 disables
// the speed gate entirely so any numeric-passing Metal device is used.
func qwen3MetalMaxGPUMs(segLen int) float64 {
	if v := strings.TrimSpace(os.Getenv("MACLAW_QWEN3_METAL_MAX_MS")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return f
		}
	}
	return 150.0 + 1.5*float64(max(1, segLen))
}

func metalSpeedAcceptable(gpuMs float64, segLen int) bool {
	budget := qwen3MetalMaxGPUMs(segLen)
	if budget <= 0 {
		return true
	}
	return gpuMs > 0 && gpuMs <= budget
}

type metalSpeedStats struct {
	gpuPerSeqMs, budget, cpuMs, ratio float64
	segLen                            int
	ok                                bool
}

// measureMetalSpeed times best-of-2 Metal forward and CPU EmbedBatch on the
// probe texts. Must run before q.gpu.Store so EmbedBatch runs on CPU only.
func (q *Qwen3Embedder) measureMetalSpeed(g *qwen3GPU) (metalSpeedStats, error) {
	var st metalSpeedStats
	texts := []string{
		"Metal self-check: send this file to zhangsan",
		"查询 api2 服务器状态",
	}
	seqs := make([][]int, len(texts))
	for i, t := range texts {
		seqs[i] = q.Tokenize(t)
		if len(seqs[i]) == 0 {
			return st, fmt.Errorf("empty speed probe text %d", i)
		}
		if len(seqs[i]) > st.segLen {
			st.segLen = len(seqs[i])
		}
	}
	got := make([][]float32, len(seqs))
	for i := range got {
		got[i] = make([]float32, q.hp.Dim)
	}
	var gpuDur, cpuDur time.Duration
	for i := 0; i < 2; i++ {
		t0 := time.Now()
		ferr := g.forward(q, seqs, got)
		d := time.Since(t0)
		if ferr != nil {
			return st, ferr
		}
		if i == 0 || d < gpuDur {
			gpuDur = d
		}
	}
	for i := 0; i < 2; i++ {
		t0 := time.Now()
		_, cerr := q.EmbedBatch(texts)
		d := time.Since(t0)
		if cerr != nil {
			return st, cerr
		}
		if i == 0 || d < cpuDur {
			cpuDur = d
		}
	}
	if gpuDur <= 0 || len(seqs) == 0 {
		return st, fmt.Errorf("metal speed probe produced no timing")
	}
	st.gpuPerSeqMs = float64(gpuDur) / float64(time.Millisecond) / float64(len(seqs))
	st.cpuMs = float64(cpuDur) / float64(time.Millisecond)
	st.ratio = float64(cpuDur) / float64(gpuDur)
	st.budget = qwen3MetalMaxGPUMs(st.segLen)
	st.ok = metalSpeedAcceptable(st.gpuPerSeqMs, st.segLen)
	return st, nil
}

// qwen3MetalPooledOn controls Metal GPU mean-pooling by default (on); set
// MACLAW_QWEN3_METAL_POOLED=0 before start to opt back into CPU pooled only.
var qwen3MetalPooledOn = os.Getenv("MACLAW_QWEN3_METAL_POOLED") != "0"

// qwen3MetalPoolRows derives full-width output-normed last-token and mean-pooled
// vectors from pre-output-norm rows x (rows*dim, row-major). Pure helper shared
// with darwin forwardPooled so the pooling math is unit-testable on any OS.
func qwen3MetalPoolRows(x []float32, rows, dim int, outputNorm []float32, eps float32, last, mean []float32) {
	clear(mean[:dim])
	if rows <= 0 || dim <= 0 {
		return
	}
	rn := make([]float32, dim)
	for r := 0; r < rows; r++ {
		row := x[r*dim : (r+1)*dim]
		tensor.RMSNorm(rn, row, outputNorm, eps)
		for i := 0; i < dim; i++ {
			mean[i] += rn[i]
		}
	}
	inv := 1 / float32(rows)
	for i := 0; i < dim; i++ {
		mean[i] *= inv
	}
	copy(last[:dim], rn) // rn holds the last row's RMSNorm output
}

// callMetalSafe converts a Metal forward error or panic into an error value.
func callMetalSafe(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn()
}

// pooledMetalGPU runs EmbedPooledWithRole's last+mean pass on Metal when the
// device passed the pooled self-check. ok=false means caller runs CPU pooled;
// only a real forward error/panic retires Metal for plain forwards too.
func (q *Qwen3Embedder) pooledMetalGPU(g *qwen3GPU, ids []int) (last, mean []float32, ok bool) {
	if g == nil || !g.pooledOK || len(ids) == 0 {
		return nil, nil, false
	}
	dim := q.hp.Dim
	hidL := make([]float32, dim)
	hidM := make([]float32, dim)
	if err := callMetalSafe(func() error { return g.forwardPooled(q, ids, hidL, hidM) }); err != nil {
		if q.gpu.CompareAndSwap(g, nil) {
			log.Printf("qwen3: Metal pooled forward failed, falling back to CPU: %v", err)
		}
		return nil, nil, false
	}
	q.noteEmbedAccelGPU(1, "METAL-GPU")
	return q.finishVector(hidL), q.finishVector(hidM), true
}

// metalPooledSelfCheck verifies Metal forwardPooled last+mean vectors against
// the CPU pooled reference on every probe text (cos >= 0.999, matching the
// Vulkan pooled test floor so fast-math MSL drift does not disable Metal pooled
// on working GPUs).
func (q *Qwen3Embedder) metalPooledSelfCheck(g *qwen3GPU) error {
	texts := []string{
		"Metal self-check: send this file to zhangsan",
		"查询 api2 服务器状态",
	}
	dim := q.hp.Dim
	for _, text := range texts {
		ids := q.Tokenize(text)
		if len(ids) == 0 {
			return fmt.Errorf("empty pooled probe text")
		}
		hidL, hidM := make([]float32, dim), make([]float32, dim)
		if err := g.forwardPooled(q, ids, hidL, hidM); err != nil {
			return err
		}
		gl, gm := q.finishVector(hidL), q.finishVector(hidM)
		rl, rm, err := func() ([]float32, []float32, error) {
			s := q.getScratch(len(ids) + 8)
			defer q.putScratch(s)
			sum := make([]float32, dim)
			h, err := q.forwardPool(ids, nil, nil, s, EmbedThreads(), sum, nil)
			if err != nil {
				return nil, nil, err
			}
			inv := 1 / float32(len(ids))
			for i := range sum {
				sum[i] *= inv
			}
			return q.finishVector(h), q.finishVector(sum), nil
		}()
		if err != nil {
			return err
		}
		if !allFinite(gl) || !allFinite(gm) {
			return fmt.Errorf("non-finite pooled GPU output (%d tokens)", len(ids))
		}
		if cl, cm := qwen3MetalCos(gl, rl), qwen3MetalCos(gm, rm); math.IsNaN(cl) || math.IsNaN(cm) || cl < qwen3MetalPooledSelfCheckMinCos || cm < qwen3MetalPooledSelfCheckMinCos {
			return fmt.Errorf("pooled cos last=%.6f mean=%.6f < %.4f (%d tokens)", cl, cm, qwen3MetalPooledSelfCheckMinCos, len(ids))
		}
		if same := qwen3MetalCos(gm, gl); same > 0.9995 {
			return fmt.Errorf("pooled mean and last identical (cos %.6f); pooling did not run", same)
		}
	}
	return nil
}

func qwen3MetalCos(a, b []float32) float64 {
	var d, na, nb float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return d / math.Sqrt(na*nb)
}

// GPUBackend reports whether a GPU backend (Metal or Vulkan) is active and, if
// not, why.
func (q *Qwen3Embedder) GPUBackend() (active bool, reason string) {
	if q.vkGPU.Load() != nil {
		return true, ""
	}
	return q.gpu.Load() != nil, q.GPUReason()
}

// GPUMemoryBytes reports the GPU buffer footprint (weights, activations) for
// whichever backend is active.
func (q *Qwen3Embedder) GPUMemoryBytes() (weights, acts int) {
	if g := q.vkGPU.Load(); g != nil {
		return g.WeightBytes, g.ActBytes()
	}
	if g := q.gpu.Load(); g != nil {
		return g.WeightBytes, g.ActBytes()
	}
	return 0, 0
}

// embedGPU embeds tokenised sequences on the adopted hardware backend. ok=false
// means no backend is in use (or one just failed and was disabled); the caller
// runs the CPU. NPU, Metal and Vulkan expose the same forward(q, seqs, outs)
// contract, so the backend choice is a single pointer check — the order here
// mirrors the device chain, which only ever adopts one of them.
func (q *Qwen3Embedder) embedGPU(seqs [][]int) (vecs [][]float32, ok bool) {
	var hid [][]float32
	if ng := q.npu.Load(); ng != nil {
		hid = makeHiddenRows(len(seqs), q.hp.Dim)
		if err := ng.forward(q, seqs, hid); err != nil {
			if q.npu.CompareAndSwap(ng, nil) {
				q.setNPUReason("runtime failure: " + err.Error())
				log.Printf("qwen3: NPU backend failed, falling back to CPU: %v", err)
			}
			return nil, false
		}
		q.noteEmbedAccelGPU(len(seqs), "NPU")
		return q.poolVectors(hid), true
	}
	if vg := q.vkGPU.Load(); vg != nil {
		// Only sequences above the token/arena cap (or opted-in tier CPU
		// route, MACLAW_QWEN3_TIER_CPU_ROUTE=1) go back to CPU. Default is
		// GPU for every length within both caps once Vulkan is active.
		for _, s := range seqs {
			if len(s) == 0 || len(s) > qwen3VKMaxSeqTokens || len(s) > qwen3VKBatchRows() || !q.vkSeqOnGPU(len(s)) {
				return nil, false
			}
		}
		hid = makeHiddenRows(len(seqs), q.hp.Dim)
		if !q.runVulkan("Vulkan forward", vg, func() error { return vg.forward(q, seqs, hid) }) {
			return nil, false
		}
		q.noteEmbedAccelGPU(len(seqs), "VULKAN-GPU")
		return q.poolVectors(hid), true
	}
	g := q.gpu.Load()
	if g == nil {
		return nil, false
	}
	hid = makeHiddenRows(len(seqs), q.hp.Dim)
	if err := callMetalSafe(func() error { return g.forward(q, seqs, hid) }); err != nil {
		if q.gpu.CompareAndSwap(g, nil) {
			log.Printf("qwen3: Metal backend failed, falling back to CPU: %v", err)
		}
		return nil, false
	}
	q.noteEmbedAccelGPU(len(seqs), "METAL-GPU")
	return q.poolVectors(hid), true
}

// makeHiddenRows allocates one flat slab for n hidden rows instead of n+1
// separate allocations: default GPU-first routing runs embedGPU on every
// short query, so allocation count on this path matters.
func makeHiddenRows(n, dim int) [][]float32 {
	hid := make([][]float32, n)
	if n == 0 || dim <= 0 {
		return hid
	}
	slab := make([]float32, n*dim)
	for i := range hid {
		hid[i] = slab[i*dim : (i+1)*dim : (i+1)*dim] // cap row capacity: append cannot spill into next row
	}
	return hid
}

// poolVectors applies the output RMSNorm, MRL truncation, and L2 normalisation
// to the last hidden row of each sequence. The RMSNorm scratch slice is reused
// across rows because RMSNorm overwrites all of it and finishVector copies into
// a fresh slice per vector (returned vectors never alias one another).
func (q *Qwen3Embedder) poolVectors(hid [][]float32) [][]float32 {
	vecs := make([][]float32, len(hid))
	if len(hid) == 0 {
		return vecs
	}
	n := make([]float32, q.hp.Dim)
	for i, h := range hid {
		tensor.RMSNorm(n, h, q.outputNorm, q.hp.RMSNormEps)
		vecs[i] = q.finishVector(n)
	}
	return vecs
}

// embedBatchGPU packs texts into GPU forwards of up to qwen3MetalBatchRows rows.
func (q *Qwen3Embedder) embedBatchGPU(texts []string) (res [][]float32, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			res, ok = nil, false
		}
	}()
	if q == nil || q.tokenizer == nil || !q.inflight.acquire() {
		return nil, false
	}
	defer q.inflight.release()
	ids := make([][]int, len(texts))
	for i, t := range texts {
		ids[i] = q.Tokenize(t)
		if len(ids[i]) == 0 {
			return nil, false // let the CPU path report the error
		}
	}
	// Keep the packed activation footprint bounded (Vulkan reserves buffers for
	// the peak row count; Metal shares system memory with the mapped weights).
	maxRows := qwen3MetalBatchRows
	if q.vkGPU.Load() != nil && maxRows > qwen3VKBatchRows() {
		maxRows = qwen3VKBatchRows()
	}
	res = make([][]float32, len(texts))
	// Texts longer than the hard cap (or in a below-floor bucket when tier CPU
	// routing is opted in) go to CPU; the rest go to GPU — one CPU-bound text
	// never pushes the rest of the batch off the GPU. CPU work overlaps GPU
	// chunks on a bounded share of the CPU thread budget.
	vkActive := q.vkGPU.Load() != nil
	pending := make([]int, 0, len(ids))
	var cpuIdx []int
	for i := range ids {
		// Per-sequence rule shared with single Embed(): by default every
		// sequence within the numeric token cap goes to GPU (CPU only when
		// over cap or when opt-in tier CPU routing is enabled).
		if vkActive && (len(ids[i]) > qwen3VKMaxSeqTokens || !q.vkSeqOnGPU(len(ids[i]))) {
			cpuIdx = append(cpuIdx, i)
			continue
		}
		pending = append(pending, i)
	}
	var gpuChunks [][][]int
	var gpuIdx [][]int
	for p := 0; p < len(pending); {
		first := p
		rows := 0
		for p < len(pending) && (p == first || rows+len(ids[pending[p]]) <= maxRows) {
			rows += len(ids[pending[p]])
			p++
		}
		batch := pending[first:p]
		seqs := make([][]int, len(batch))
		for k, idx := range batch {
			seqs[k] = ids[idx]
		}
		gpuChunks = append(gpuChunks, seqs)
		gpuIdx = append(gpuIdx, batch)
	}
	var cpuErrs []error
	var cpuWG sync.WaitGroup
	if len(cpuIdx) > 0 {
		cpuWG.Add(1)
		go func() {
			defer cpuWG.Done()
			cpuErrs = q.computeCPUBatchItems(ids, cpuIdx, res)
		}()
	}
	gpuOK := true
	for c, seqs := range gpuChunks {
		v, ok := q.embedGPU(seqs)
		if !ok {
			gpuOK = false
			break
		}
		for k, idx := range gpuIdx[c] {
			res[idx] = v[k]
		}
	}
	cpuWG.Wait()
	if !gpuOK {
		return nil, false
	}
	for _, idx := range cpuIdx {
		if cpuErrs[idx] != nil {
			return nil, false
		}
	}
	return res, true
}

type cpuPackedGroup struct {
	segs   []packedSegment
	idxs   []int // original batch item indices parallel to segs
	rows   int   // sum of computed rows (sum of seg.seq)
	sumLen int   // sum of full token lengths (for pooled scratch sizing)
}

// computeCPUBatchItems embeds the CPU-routed items (already tokenised in ids)
// into res[idx]. Short suffixes (<= qwen3PackedMaxSeg computed rows) go through
// the packed CPU forward so a group reads the 472 MB weights once per layer
// instead of once per item; longer suffixes run embedLongCPUTokens on a bounded
// worker pool. The two CPU tracks run concurrently, and both overlap the
// caller's GPU chunks. Falls back to per-item CPU forwards on any packed error.
func (q *Qwen3Embedder) computeCPUBatchItems(ids [][]int, idxs []int, res [][]float32) []error {
	errs := make([]error, len(ids))
	budget := max(1, EmbedThreads())
	half := max(1, budget/2)
	groups, singles := q.planCPUBatchItems(ids, idxs)

	var trackWG sync.WaitGroup
	if len(groups) > 0 {
		trackWG.Add(1)
		go func() {
			defer trackWG.Done()
			for gi := range groups {
				q.runPackedCPUGroup(&groups[gi], half, ids, res, errs)
			}
		}()
	}
	if len(singles) > 0 {
		workers := min(len(singles), half)
		perText := max(1, half/workers)
		jobs := make(chan int, len(singles))
		for _, idx := range singles {
			jobs <- idx
		}
		close(jobs)
		trackWG.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer trackWG.Done()
				for idx := range jobs {
					v, err := q.embedLongCPUTokens(ids[idx], perText)
					if err != nil {
						errs[idx] = err
						continue
					}
					res[idx] = v
				}
			}()
		}
	}
	trackWG.Wait()
	return errs
}

func (q *Qwen3Embedder) planCPUBatchItems(ids [][]int, idxs []int) (groups []cpuPackedGroup, singles []int) {
	var cur cpuPackedGroup
	flush := func() {
		if len(cur.segs) == 0 {
			return
		}
		if len(cur.segs) >= 2 {
			groups = append(groups, cur)
		} else {
			singles = append(singles, cur.idxs[0])
		}
		cur = cpuPackedGroup{}
	}
	for _, idx := range idxs {
		var pre *qwen3PrefixKV
		p := 0
		if q.q8p && qwen3PackedBatch {
			pre = q.matchPrefix(ids[idx])
			if pre != nil {
				p = pre.n
			}
		}
		seq := len(ids[idx]) - p
		if !(q.q8p && qwen3PackedBatch && seq > 0 && seq <= qwen3PackedMaxSeg) {
			singles = append(singles, idx)
			continue
		}
		if len(cur.segs) > 0 && (cur.rows+seq > qwen3PackedMaxRows || cur.sumLen+len(ids[idx]) > 512) {
			flush()
		}
		seg := packedSegment{ids: ids[idx], pre: pre, p: p, seq: seq, row0: cur.rows}
		cur.segs = append(cur.segs, seg)
		cur.idxs = append(cur.idxs, idx)
		cur.rows += seq
		cur.sumLen += len(ids[idx])
	}
	flush()
	return groups, singles
}

func (q *Qwen3Embedder) runPackedCPUGroup(g *cpuPackedGroup, workers int, ids [][]int, res [][]float32, errs []error) {
	h, err := q.forwardPackedSafe(g.segs, q.getScratch(g.sumLen+8), workers)
	if err == nil && len(h) == len(g.segs) {
		for k, idx := range g.idxs {
			out := make([]float32, q.dim)
			copy(out, h[k][:q.dim])
			tensor.L2Normalize(out)
			res[idx] = out
		}
		return
	}
	// Packed forward failed: fall back per item so one bad group never drops
	// vectors and still produces each item's own correct error if any.
	for _, idx := range g.idxs {
		v, ferr := q.embedLongCPUTokens(ids[idx], max(1, workers/2))
		if ferr != nil {
			errs[idx] = ferr
			continue
		}
		res[idx] = v
	}
}

func (q *Qwen3Embedder) forwardPackedSafe(segs []packedSegment, s *qwen3Scratch, workers int) (h [][]float32, err error) {
	defer q.putScratch(s)
	defer func() {
		if r := recover(); r != nil {
			h, err = nil, fmt.Errorf("qwen3: packed CPU forward panic: %v", r)
		}
	}()
	return q.forwardPacked(segs, s, workers)
}

// embedLongCPUTokens runs the CPU last-token path on an already-tokenised long
// sequence. Same forwardPool + L2-normalise recipe as embed(), with per-call
// panic recovery so one bad sequence fails its own slot instead of the batch.
func (q *Qwen3Embedder) embedLongCPUTokens(ids []int, maxWorkers int) (vec []float32, err error) {
	defer func() {
		if r := recover(); r != nil {
			vec, err = nil, fmt.Errorf("qwen3: long-text CPU embed panic: %v", r)
		}
	}()
	if len(ids) == 0 {
		return nil, fmt.Errorf("qwen3: empty token sequence")
	}
	pre := q.matchPrefix(ids)
	s := q.getScratch(len(ids) + 8)
	defer q.putScratch(s)
	h, err := q.forwardPool(ids, pre, nil, s, maxWorkers, nil, context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]float32, q.dim)
	copy(out, h[:q.dim])
	tensor.L2Normalize(out)
	return out, nil
}
