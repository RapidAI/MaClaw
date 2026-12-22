package embedding

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// vkRowBucket is one measured band of per-sequence token lengths. Routing keys
// on the sequence's own token length (never on how many batch neighbours were
// packed with it) so the same text always picks the same backend whether
// embedded alone or inside a batch. GPU-eligible sequences in a batch are still
// packed together into arena-sized Vulkan chunks; only the CPU-bound ones run
// on the CPU pool alongside them.
type vkRowBucket struct {
	maxRows int     // inclusive upper bound on sequence tokens; 0 on last bucket = up to hard cap
	rows    int     // measured sequence token count that produced this ratio
	segLen  int     // attention context length measured (= sequence tokens)
	ratio   float64 // cpuDuration / gpuDuration (>= minRatio means GPU at least half CPU speed)
	minCos  float64 // cosine against CPU at measurement time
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

// seqOK reports whether a sequence of n tokens lands in a bucket that meets
// both the speed floor (ratio >= minRatio) and the cosine floor for its context
// length.
func (p *vkSpeedProfile) seqOK(n int) bool {
	b := p.bucketForRows(n)
	if b == nil {
		return false
	}
	return b.minCos >= vkCosFloorForSeqLen(max(b.segLen, n)) && b.ratio >= p.minRatio
}

func (p *vkSpeedProfile) anyPassingBucket() bool {
	if p == nil {
		return false
	}
	for _, b := range p.buckets {
		if b.minCos >= vkCosFloorForSeqLen(b.segLen) && b.ratio >= p.minRatio {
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
		parts = append(parts, fmt.Sprintf("%d rows(seg %d) %.2fx/cos %.5f", b.rows, b.segLen, b.ratio, b.minCos))
	}
	return strings.Join(parts, ", ")
}

// vkSeqOnGPU is the runtime per-sequence gate for Vulkan: a non-nil profile must
// say a sequence of n tokens meets the speed + cosine floors, otherwise the
// sequence runs on CPU (independently of batching). A nil profile keeps legacy
// routing (up to the hard token/row caps).
func (q *Qwen3Embedder) vkSeqOnGPU(n int) bool {
	if q == nil {
		return false
	}
	prof := q.vkSpeedProf.Load()
	if prof == nil {
		return true
	}
	return prof.seqOK(n)
}

// measureVKRowPoint measures best-of-2 packed GPU forward vs production CPU
// EmbedBatch on the same texts, using the same cosine recipe as vkProbe.
func (q *Qwen3Embedder) measureVKRowPoint(g *qwen3VKGPU, texts []string) (rows int, ratio, minCos float64, worst int, err error) {
	const runs = 2
	seqs := make([][]int, len(texts))
	for i, t := range texts {
		seqs[i] = q.Tokenize(t)
		if len(seqs[i]) == 0 || len(seqs[i]) > qwen3VKMaxSeqTokens {
			return 0, 0, 0, 0, fmt.Errorf("probe text %d token length %d out of range (cap %d)", i, len(seqs[i]), qwen3VKMaxSeqTokens)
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
			return 0, 0, 0, 0, herr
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
			return 0, 0, 0, 0, cerr
		}
		if i == 0 {
			cpuVecs = vecs
		}
	}
	if gpuDur <= 0 || len(cpuVecs) != len(hid) {
		return 0, 0, 0, 0, fmt.Errorf("probe produced no measurement")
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
			return rows, 0, 0, i, fmt.Errorf("non-finite GPU output for probe text %d", i)
		}
		n := make([]float32, q.hp.Dim)
		tensor.RMSNorm(n, hid[i], q.outputNorm, q.hp.RMSNormEps)
		c := cosineF32(n[:width], cpuVecs[i][:width])
		if math.IsNaN(c) || c < minCos {
			minCos, worst = c, i
		}
	}
	return rows, float64(cpuDur) / float64(gpuDur), minCos, worst, nil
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

// buildVKSpeedProfile assembles the row-bucket speed profile after the short
// probe passed numeric correctness. Strong GPUs (short ratio >= 1.5) get one
// bucket covering all sizes up to the hard caps at zero extra probe cost. Weak
// or borderline GPUs are measured at ~64 and ~160 total rows as well: a bucket
// is GPU-eligible iff its ratio >= minRatio (default 0.5 = GPU at least half of
// CPU speed). Every measured point must also clear the absolute numeric floor;
// a numeric failure at any length refuses the whole backend (returned as error).
func (q *Qwen3Embedder) buildVKSpeedProfile(g *qwen3VKGPU, shortRows, shortSegLen int, shortRatio, shortMinCos float64) (*vkSpeedProfile, float64, error) {
	minRatio := qwen3VKMinSpeedRatio()
	worstMinCos := shortMinCos
	if shortRatio >= vkProfileFullSpeedBelow {
		points := []vkRowBucket{{rows: max(1, shortRows), segLen: shortSegLen, ratio: shortRatio, minCos: shortMinCos}}
		return buildVKSpeedProfile(minRatio, points), worstMinCos, nil
	}

	// Measure single sequences of ~16, ~64 and ~160 tokens (each probe point is
	// one sequence so its ratio directly describes a sequence of that length).
	targets := []int{16, 64, 160}
	points := make([]vkRowBucket, 0, len(targets))
	for _, target := range targets {
		n := min(target, qwen3VKMaxSeqTokens)
		if n < 4 {
			continue
		}
		texts := q.vkBucketProbeTexts(n, 1) // one sequence
		rows, r, mc, _, err := q.measureVKRowPoint(g, texts)
		if err != nil {
			return nil, worstMinCos, err
		}
		segLen := len(q.Tokenize(texts[0]))
		if mc < worstMinCos {
			worstMinCos = mc
		}
		points = append(points, vkRowBucket{rows: rows, segLen: segLen, ratio: r, minCos: mc})
	}
	return buildVKSpeedProfile(minRatio, points), worstMinCos, nil
}
