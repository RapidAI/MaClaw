package embedding

import (
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// vkRowBucket is one measured band of per-sequence token lengths. Buckets drive
// the startup adoption gate, and drive per-sequence routing only when
// MACLAW_QWEN3_TIER_CPU_ROUTE=1 is opted in; keys are the sequence's own token
// length (never batch neighbours) so routing never depends on batch packing.
type vkRowBucket struct {
	maxRows int     // inclusive upper bound on sequence tokens; 0 on last bucket = up to hard cap
	rows    int     // measured sequence token count that produced this ratio
	segLen  int     // attention context length measured (= sequence tokens)
	ratio   float64 // cpuDuration / gpuDuration (>= minRatio means GPU at least half CPU speed)
	minCos  float64 // cosine against CPU at measurement time
	gpuMs   float64 // measured GPU wall time per sequence in ms (0 = unmeasured, ratio-only)
}

// vkCosFloorForSeqLen matches the per-sequence accuracy tiers in
// TestVulkanAttentionMultiTileBoundaries: fast-exp attention drift grows with
// attention context length (tokens per sequence), independent of how many
// sequences are packed together for speed.
func vkCosFloorForSeqLen(n int) float64 {
	if n <= 32 {
		return qwen3VKSelfCheckMinCos // 0.999
	}
	if n <= 64 {
		return 0.998
	}
	return 0.99
}

type vkSpeedProfile struct {
	minRatio float64 // speed threshold this profile was built for (default 0.5)
	buckets  []vkRowBucket
}

// vkProfileFullSpeedBelow is the short-probe speed ratio above which a GPU is
// clearly ahead of CPU even on tiny inputs and needs no multi-length profile.
const vkProfileFullSpeedBelow = 1.5

func buildVKSpeedProfile(minRatio float64, points []vkRowBucket) *vkSpeedProfile {
	sorted := append([]vkRowBucket(nil), points...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].rows < sorted[j].rows })
	out := &vkSpeedProfile{minRatio: minRatio, buckets: make([]vkRowBucket, 0, len(sorted))}
	for i := range sorted {
		if i > 0 && sorted[i].rows <= out.buckets[len(out.buckets)-1].rows {
			// Collapse near-identical row counts conservatively.
			b := &out.buckets[len(out.buckets)-1]
			b.ratio = min(b.ratio, sorted[i].ratio)
			b.minCos = min(b.minCos, sorted[i].minCos)
			b.segLen = max(b.segLen, sorted[i].segLen)
			b.gpuMs = max(b.gpuMs, sorted[i].gpuMs)
			continue
		}
		sorted[i].maxRows = 0
		out.buckets = append(out.buckets, sorted[i])
	}
	for i := 0; i+1 < len(out.buckets); i++ {
		out.buckets[i].maxRows = (out.buckets[i].rows + out.buckets[i+1].rows) / 2
	}
	return out
}

func (p *vkSpeedProfile) bucketForRows(rows int) *vkRowBucket {
	if p == nil || len(p.buckets) == 0 {
		return nil
	}
	if rows < 1 {
		rows = 1
	}
	for i := range p.buckets {
		b := &p.buckets[i]
		if b.maxRows == 0 || rows <= b.maxRows {
			return b
		}
	}
	return &p.buckets[len(p.buckets)-1]
}

// qwen3VKMinSpeedRatioExplicit returns minRatio only when the operator/test
// explicitly set a valid MACLAW_QWEN3_VULKAN_MIN_RATIO in the environment.
func qwen3VKMinSpeedRatioExplicit() (float64, bool) {
	if v := strings.TrimSpace(os.Getenv("MACLAW_QWEN3_VULKAN_MIN_RATIO")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return f, true
		}
	}
	return 0, false
}

// qwen3VKMinRatioKey distinguishes default budget mode from explicit-ratio mode
// in the cached probe verdict key (both can have minRatio = 0.5).
func qwen3VKMinRatioKey() string {
	if f, ok := qwen3VKMinSpeedRatioExplicit(); ok {
		return "e" + strconv.FormatFloat(f, 'g', -1, 64)
	}
	return "d"
}

// qwen3VKAbsMaxGPUMs is the per-sequence absolute GPU latency budget (ms) for
// a measured bucket: a bucket is speed-eligible iff its per-sequence GPU time
// fits this budget. This works in both directions — a legacy GPU that only
// beats a crawling CPU on ratio (e.g. ~0.5s per sequence) is refused, while a
// fast GPU under a very strong CPU (low cpu/gpu ratio) is still adopted.
// MACLAW_QWEN3_VULKAN_ABS_MAX_MS overrides it with a flat ms ceiling (>0);
// =0 disables the budget and falls back to ratio >= minRatio only.
func qwen3VKAbsMaxGPUMs(segLen int) float64 {
	if v := strings.TrimSpace(os.Getenv("MACLAW_QWEN3_VULKAN_ABS_MAX_MS")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			return f
		}
	}
	return 80.0 + 0.8*float64(max(1, segLen))
}

// bucketSpeedOK reports whether bucket b clears the speed side of the gate,
// never letting a failed-point sentinel (negative ratio) through. When
// MACLAW_QWEN3_VULKAN_MIN_RATIO is explicitly set it wins with pure-ratio
// semantics (0 = any non-sentinel bucket; 999 = refuse). Otherwise (default)
// measured buckets must meet the absolute GPU latency budget, and unmeasured
// synthetic buckets (gpuMs == 0) fall back to minRatio.
func (p *vkSpeedProfile) bucketSpeedOK(b *vkRowBucket) bool {
	if b.ratio < 0 {
		return false
	}
	if minR, ok := qwen3VKMinSpeedRatioExplicit(); ok {
		return b.ratio >= minR
	}
	budget := qwen3VKAbsMaxGPUMs(b.segLen)
	if budget > 0 && b.gpuMs > 0 {
		return b.gpuMs <= budget
	}
	return b.ratio >= p.minRatio
}

// seqOK reports whether a sequence of n tokens lands in a bucket that meets
// the speed floor (relative ratio or absolute GPU ms budget) and the cosine
// floor for its context length.
func (p *vkSpeedProfile) seqOK(n int) bool {
	b := p.bucketForRows(n)
	if b == nil {
		return false
	}
	return b.minCos >= vkCosFloorForSeqLen(max(b.segLen, n)) && p.bucketSpeedOK(b)
}

func (p *vkSpeedProfile) anyPassingBucket() bool {
	if p == nil {
		return false
	}
	for i := range p.buckets {
		b := &p.buckets[i]
		if b.minCos >= vkCosFloorForSeqLen(b.segLen) && p.bucketSpeedOK(b) {
			return true
		}
	}
	return false
}

func (p *vkSpeedProfile) describe() string {
	if p == nil || len(p.buckets) == 0 {
		return "unmeasured"
	}
	parts := make([]string, 0, len(p.buckets))
	for _, b := range p.buckets {
		if b.ratio < 0 {
			parts = append(parts, fmt.Sprintf("%d rows(seg %d) CPU fallback", b.rows, b.segLen))
		} else if b.gpuMs > 0 {
			parts = append(parts, fmt.Sprintf("%d rows(seg %d) %.2fx/%.1fms/cos %.5f", b.rows, b.segLen, b.ratio, b.gpuMs, b.minCos))
		} else {
			parts = append(parts, fmt.Sprintf("%d rows(seg %d) %.2fx/cos %.5f", b.rows, b.segLen, b.ratio, b.minCos))
		}
	}
	return strings.Join(parts, ", ")
}

// qwen3VKTierCPURouteOn opts back into per-bucket CPU offload of short prompts
// (MACLAW_QWEN3_TIER_CPU_ROUTE=1). Default false: once Vulkan passes its startup
// adoption gate, every sequence within the numeric token cap runs on GPU so the
// CPU stays free instead of bouncing short queries back and forth.
var qwen3VKTierCPURouteOn = os.Getenv("MACLAW_QWEN3_TIER_CPU_ROUTE") == "1"

// vkSeqOnGPU is the runtime per-sequence GPU routing policy. Default: true for
// every sequence once Vulkan is active (callers separately enforce the numeric
// token cap qwen3VKMaxSeqTokens and runtime-failure CPU fallback). When
// qwen3VKTierCPURouteOn is enabled it consults the measured bucket speed
// (relative ratio or absolute GPU ms budget) + cosine floors instead.
func (q *Qwen3Embedder) vkSeqOnGPU(n int) bool {
	if q == nil {
		return false
	}
	if !qwen3VKTierCPURouteOn {
		return true
	}
	prof := q.vkSpeedProf.Load()
	if prof == nil {
		return true
	}
	return prof.seqOK(n)
}

// measureVKRowPoint measures best-of-2 packed GPU forward vs production CPU
// EmbedBatch on the same texts, using the same cosine recipe as vkProbe. Returns
// ratio and per-sequence GPU wall time in ms (gpuMs).
func (q *Qwen3Embedder) measureVKRowPoint(g *qwen3VKGPU, texts []string) (rows int, ratio, gpuMs, minCos float64, worst int, err error) {
	const runs = 2
	seqs := make([][]int, len(texts))
	for i, t := range texts {
		seqs[i] = q.Tokenize(t)
		if len(seqs[i]) == 0 || len(seqs[i]) > qwen3VKMaxSeqTokens {
			return 0, 0, 0, 0, 0, fmt.Errorf("probe text %d token length %d out of range (cap %d)", i, len(seqs[i]), qwen3VKMaxSeqTokens)
		}
		rows += len(seqs[i])
	}
	hid := make([][]float32, len(seqs))
	for i := range hid {
		hid[i] = make([]float32, q.hp.Dim)
	}
	var cpuDur, gpuDur time.Duration
	var cpuVecs [][]float32
	for i := 0; i < runs; i++ {
		t0 := time.Now()
		if herr := g.forward(q, seqs, hid); herr != nil {
			return rows, 0, 0, 0, 0, herr
		}
		if d := time.Since(t0); gpuDur == 0 || d < gpuDur {
			gpuDur = d
		}
		t1 := time.Now()
		vecs, cerr := q.EmbedBatch(texts)
		if d := time.Since(t1); cpuDur == 0 || d < cpuDur {
			cpuDur = d
		}
		if cerr != nil {
			return rows, 0, 0, 0, 0, cerr
		}
		if i == 0 {
			cpuVecs = vecs
		}
	}
	if gpuDur <= 0 || len(cpuVecs) != len(hid) {
		return 0, 0, 0, 0, 0, fmt.Errorf("probe produced no measurement")
	}
	if qwen3VKProbeHook != nil {
		for k := range hid {
			qwen3VKProbeHook(hid[k])
		}
	}
	width := q.dim
	if width <= 0 || width > q.hp.Dim {
		width = q.hp.Dim
	}
	minCos, worst = 1, 0
	for i := range hid {
		if !allFinite(hid[i]) {
			return rows, 0, 0, 0, i, fmt.Errorf("non-finite GPU output for probe text %d", i)
		}
		n := make([]float32, q.hp.Dim)
		tensor.RMSNorm(n, hid[i], q.outputNorm, q.hp.RMSNormEps)
		c := cosineF32(n[:width], cpuVecs[i][:width])
		if math.IsNaN(c) || c < minCos {
			minCos, worst = c, i
		}
	}
	gpuPerSeqMs := float64(gpuDur) / float64(time.Millisecond) / float64(len(seqs))
	return rows, float64(cpuDur) / float64(gpuDur), gpuPerSeqMs, minCos, worst, nil
}

// vkBucketProbeTexts builds two segments of roughly perSeg tokens each with
// varied natural phrasing, checking token counts with the model tokenizer so
// segment lengths are guaranteed to stay under the per-sequence cap.
func (q *Qwen3Embedder) vkBucketProbeTexts(perSeg, count int) []string {
	pieces := []string{
		"请核对服务器当前的配置与最近运行状态，并整理关键指标。",
		"Check the gateway latency and error budget for the last hour. ",
		"把上周的订单数据按地区汇总一下，标出异常波动的原因。",
	}
	seg := func(target int, salt int) string {
		s := ""
		for i := 0; i < 300; i++ {
			if len(q.Tokenize(s)) >= target {
				break
			}
			s += pieces[(i+salt)%len(pieces)]
		}
		return s
	}
	out := make([]string, count)
	for i := range out {
		out[i] = seg(perSeg, i)
	}
	return out
}

// vkProbeLengthPointFn measures one single-sequence point near targetTokens and
// returns (measuredRows, ratio, minCos, err). It is a test seam so profile
// assembly logic can be tested without a GPU or tokenizer.
var vkProbeLengthPointFn func(q *Qwen3Embedder, g *qwen3VKGPU, targetTokens int) (int, float64, float64, float64, error)

func init() {
	vkProbeLengthPointFn = func(q *Qwen3Embedder, g *qwen3VKGPU, targetTokens int) (int, float64, float64, float64, error) {
		texts := q.vkBucketProbeTexts(targetTokens, 1) // one sequence
		rows, r, gm, mc, _, err := q.measureVKRowPoint(g, texts)
		return rows, r, gm, mc, err
	}
}

// buildVKSpeedProfile assembles the per-sequence length-bucket speed profile
// after the short probe passed numeric correctness. Strong GPUs (short ratio
// >= 1.5) get one bucket covering all lengths up to the hard caps at zero extra
// probe cost. Weak or borderline GPUs are measured on single sequences near 16,
// 64 and 160 tokens (deduplicated when clamped by a custom token cap). A measured
// bucket passes the speed gate iff its per-sequence GPU time fits the absolute
// budget (qwen3VKAbsMaxGPUMs; ratio-independent so neither a very slow CPU nor a
// very fast CPU distorts adoption) — or ratio >= minRatio when the budget is
// disabled (ABS_MAX_MS=0) or gpuMs was not measured — and its cosine meets the
// context-length floor. If an optional extra
// point fails (e.g. transient forward timeout at 160 tokens), that length band
// is pinned to CPU with a negative-ratio sentinel rather than discarding the
// whole backend. Only a completely empty target set (tiny custom cap < 4)
// falls back to the short-probe point; this helper returns nil error on those
// handled degradations.
func (q *Qwen3Embedder) buildVKSpeedProfile(g *qwen3VKGPU, shortRows, shortSegLen int, shortRatio, shortMinCos, shortGPUMs float64) (*vkSpeedProfile, float64, error) {
	minRatio := qwen3VKMinSpeedRatio()
	worstMinCos := shortMinCos
	if shortRatio >= vkProfileFullSpeedBelow {
		points := []vkRowBucket{{rows: max(1, shortRows), segLen: shortSegLen, ratio: shortRatio, minCos: shortMinCos, gpuMs: shortGPUMs}}
		return buildVKSpeedProfile(minRatio, points), worstMinCos, nil
	}

	targets := []int{16, 64, 160}
	points := make([]vkRowBucket, 0, len(targets))
	seenN := make(map[int]bool, len(targets))
	for _, target := range targets {
		n := min(target, qwen3VKMaxSeqTokens)
		if n < 4 || seenN[n] {
			continue
		}
		seenN[n] = true
		rows, r, gm, mc, err := vkProbeLengthPointFn(q, g, n)
		bRows := rows
		if bRows <= 0 {
			bRows = n
		}
		if err != nil {
			log.Printf("qwen3: Vulkan speed-profile point near %d tokens failed (%v); pinning that band to CPU", bRows, err)
			points = append(points, vkRowBucket{rows: bRows, segLen: bRows, ratio: -1, minCos: 0})
			continue
		}
		if mc < worstMinCos {
			worstMinCos = mc
		}
		points = append(points, vkRowBucket{rows: bRows, segLen: bRows, ratio: r, minCos: mc, gpuMs: gm})
	}
	if len(points) == 0 {
		points = append(points, vkRowBucket{rows: max(1, shortRows), segLen: shortSegLen, ratio: shortRatio, minCos: shortMinCos, gpuMs: shortGPUMs})
	}
	return buildVKSpeedProfile(minRatio, points), worstMinCos, nil
}
