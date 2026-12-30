// corelib/embedding/qwen3.go — Pure Go Qwen3-Embedding model (GGUF, Q8_0).
//
// Architecture (Qwen3-Embedding-0.6B: 28 layers, hidden 1024, GQA 16q/8kv,
// head_dim 128, FFN 3072, RoPE θ=1e6):
//
//	x = token_embd[ids]                       (no √dim scaling, unlike Gemma)
//	per layer:
//	  h = RMSNorm(x)·attn_norm
//	  q,k,v = h·Wq, h·Wk, h·Wv                 (q is 16×128 = 2048 wide ≠ hidden)
//	  q,k  = RoPE_neox(RMSNorm_head(q|k)·q_norm|k_norm)
//	  x   += CausalGQA(q,k,v)·Wo               (decoder: causal mask)
//	  x   += (SiLU(RMSNorm(x)·ffn_norm·Wg) ⊙ (…·Wu))·Wd
//	out = RMSNorm(x[last])·output_norm → MRL truncate → L2 normalise
//
// Pooling is last-token: the tokenizer appends <|endoftext|> and the hidden
// state of that token is the embedding. Queries take the instruct prefix
// "Instruct: {task}\nQuery: " (see qwen3_prompt.go); documents take none.
//
// Only kernels that already exist for EmbeddingGemma are used (Q8_0 MatMul,
// RMSNorm, fused per-head RMSNorm+RoPE, SiLU⊙, SIMD dot / softmax-weighted
// sum); the Gemma-shape fused kernels (dim 768 / ffn 1152) are not applicable.
package embedding

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib/embedding/gguf"
	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// Qwen3ModelFilename is the conventional local filename of the official
// Qwen/Qwen3-Embedding-0.6B-GGUF Q8_0 build.
const Qwen3ModelFilename = "Qwen3-Embedding-0.6B-Q8_0.gguf"

// qwen3MaxTokens caps the sequence (incl. EOS); the model supports 32k but
// attention scratch grows quadratically and intent/knowledge texts are short.
const qwen3MaxTokens = 8192

// Qwen3HParams holds Qwen3 hyperparameters read from GGUF.
type Qwen3HParams struct {
	Dim        int // embedding_length (1024)
	NLayers    int
	NHeads     int
	NKVHeads   int
	HeadDim    int // attention.key_length (128)
	QDim       int // NHeads*HeadDim (2048)
	KVDim      int // NKVHeads*HeadDim (1024)
	FFDim      int
	VocabSize  int
	MaxSeqLen  int
	RMSNormEps float32
	RopeTheta  float32
}

type qwen3Layer struct {
	attnNormW, qNormW, kNormW, ffNormW []float32
	wq, wk, wv, wo                     tensor.Q8Tensor
	wGate, wUp, wDown                  tensor.Q8Tensor
	// wDown split along K (columns) into chunks the fast existing kernels
	// cover: the K=3072 FFN-down shape otherwise falls through to the generic
	// AVX2 fused loop, which profiled ~40× slower per MAC than the K=2048
	// AVX-512 N64 kernel and the K=1024 dequant-once path. Pure block copies
	// (no requantisation), summed after the matmuls.
	downParts []tensor.Q8Tensor
	downK0    []int
	// Q8P repacked weights (int8-activation GEMM, tensor/q8p.go); nil when
	// the kernel is unavailable (CPU ISA / MACLAW_Q8P_ISA / MACLAW_Q8P=0) or
	// MACLAW_QWEN3_Q8P=0, in which case the float-activation path above runs.
	// Activations: MACLAW_QWEN3_Q8P_2PASS unset → ISA-aware (avx512/avxvnni
	// two-pass; avx2/sdot single-pass). Use =none or =all to override.
	pq, pk, pv, po, pg, pu, pd *tensor.Q8Packed
}

// Qwen3Embedder is a pure Go Qwen3 text embedding model.
type Qwen3Embedder struct {
	hp         Qwen3HParams
	layers     []qwen3Layer
	tokenEmb   tensor.Q8Tensor
	outputNorm []float32
	tokenizer  *BPETokenizer
	dim        int
	modelName  string
	mu         sync.Mutex
	mmap       *gguf.MmapFile
	inflight   inflightGuard // Close waits for in-flight calls (inflight_guard.go)
	pools      [5]sync.Pool  // scratch by bucket (16/64/256/512/other-unpooled)
	ropeMu     sync.Mutex
	ropeCos    []float32 // [ropeLen*half], grown on demand, read-only once published
	ropeSin    []float32
	ropeLen    int

	// Instruct-prefix KV cache (qwen3_prefix_kv.go).
	prefixMu    sync.RWMutex
	prefixes    []*qwen3PrefixKV // immutable once published; bounded by qwen3MaxPrefixes
	prefixBuild sync.Mutex       // single-flight prefix computation

	q8p         bool             // layers carry Q8P packed weights (forwardFrom uses MatMulQ8P)
	q8pArena    *tensor.Q8PArena // off-heap storage of the packed weights (freed by Close)
	q8pFallback string           // why Q8P was wanted but not used; see Q8PFallbackReason

	// Metal GPU backend (qwen3_metal.go); nil = CPU path.
	gpu atomic.Pointer[qwen3GPU]
	// gpuReason explains why no GPU backend is in use. Written during load and
	// by the hardware-acceleration toggle, read by diagnostics from other
	// goroutines, so it is mutex-guarded.
	gpuMu      sync.Mutex
	gpuReason  string
	gpuGate    GPUGate
	closeMu    sync.Mutex
	closedFlag bool
	accelMu    sync.Mutex // serialises ApplyAccel
	// accelOn is the last hardware-acceleration preference applied on this
	// instance (by initBackends at load or by ApplyAccel). Lets ApplyAccel(true)
	// tell a redundant "apply on" on a fresh instance apart from a real off->on.
	accelOn atomic.Bool

	// Vulkan GPU backend (qwen3_vulkan.go); nil = not in use. Only one of gpu
	// and vkGPU is ever non-nil (Metal is darwin-only, Vulkan is win/linux).
	vkGPU            atomic.Pointer[qwen3VKGPU]
	vkSpeedProf      atomic.Pointer[vkSpeedProfile] // per-sequence speed profile; nil = allow up to hard caps
	vkLowMemRejected atomic.Bool
	vkRecovering     atomic.Bool
	lastVKRetryUnix  atomic.Int64
	embedLog         atomic.Pointer[embedAccelLogState]

	// NPU backend (device_select.go); nil unless a provider was registered, the
	// hardware was present and the numeric self-check passed. It sits ahead of
	// gpu/vkGPU in the device chain, so at most one of the three is non-nil.
	npu   atomic.Pointer[qwen3NPUDevice]
	npuMu sync.Mutex
	// npuReason explains why no NPU backend is in use (read by diagnostics).
	npuReason string
}

type qwen3Scratch struct {
	seqCap                         int
	x, normed, q, k, v, attn, proj []float32
	gate, up                       []float32
	scores                         []float32
	act, act2                      tensor.Q8Act // Q8P quantized activations (reused per matmul input)
	ffnAct, ffnAct2                tensor.Q8Act // Q8P FFN output activations (fused gate/up+SiLU block)
	resid                          []float32    // Q8P two-pass residual scratch (lazily grown)
	kt                             []float32    // transposed-K attention workspace (lazily grown)
}

// NewQwen3Embedder loads a Qwen3 embedding GGUF. dim<=0 or dim>hidden keeps
// the full width; smaller values apply MRL truncation.
func NewQwen3Embedder(modelPath string, dim int) (*Qwen3Embedder, error) {
	waitMmapCloses()
	mf, err := gguf.OpenMmap(modelPath)
	if err != nil {
		return nil, fmt.Errorf("qwen3: open mmap: %w", err)
	}
	// tokenizer.ggml.token_type is materialised as an int32 metadata array.
	tokenTypes := gguf.GetMetaI32Arr(mf.Meta, "tokenizer.ggml.token_type")
	_ = gguf.LastF32Array()
	arch := gguf.GetMetaStr(mf.Meta, "general.architecture")
	if arch != "qwen3" {
		mf.CloseMmap()
		return nil, fmt.Errorf("qwen3: unsupported architecture %q", arch)
	}
	p := arch + "."
	modelName := strings.TrimSpace(gguf.GetMetaStr(mf.Meta, "general.name"))
	if modelName == "" {
		modelName = "qwen3-embedding"
	}
	hp := Qwen3HParams{
		Dim:        gguf.GetMetaI32(mf.Meta, p+"embedding_length", 1024),
		NLayers:    gguf.GetMetaI32(mf.Meta, p+"block_count", 28),
		NHeads:     gguf.GetMetaI32(mf.Meta, p+"attention.head_count", 16),
		NKVHeads:   gguf.GetMetaI32(mf.Meta, p+"attention.head_count_kv", 8),
		FFDim:      gguf.GetMetaI32(mf.Meta, p+"feed_forward_length", 3072),
		MaxSeqLen:  gguf.GetMetaI32(mf.Meta, p+"context_length", 32768),
		RMSNormEps: gguf.GetMetaF32(mf.Meta, p+"attention.layer_norm_rms_epsilon", 1e-6),
		RopeTheta:  gguf.GetMetaF32(mf.Meta, p+"rope.freq_base", 1e6),
	}
	hp.HeadDim = gguf.GetMetaI32(mf.Meta, p+"attention.key_length", hp.Dim/hp.NHeads)
	hp.QDim = hp.NHeads * hp.HeadDim
	hp.KVDim = hp.NKVHeads * hp.HeadDim
	if hp.MaxSeqLen <= 0 || hp.MaxSeqLen > qwen3MaxTokens {
		hp.MaxSeqLen = qwen3MaxTokens
	}
	if hp.NKVHeads <= 0 || hp.NHeads%hp.NKVHeads != 0 || hp.HeadDim%2 != 0 {
		mf.CloseMmap()
		return nil, fmt.Errorf("qwen3: bad head config %d/%d/%d", hp.NHeads, hp.NKVHeads, hp.HeadDim)
	}
	if pt := gguf.GetMetaInt(mf.Meta, p+"pooling_type", 3); pt != 3 {
		mf.CloseMmap()
		return nil, fmt.Errorf("qwen3: pooling_type %d not supported (want 3 = last token)", pt)
	}
	if dim <= 0 || dim > hp.Dim {
		dim = hp.Dim
	}

	q := &Qwen3Embedder{hp: hp, dim: dim, modelName: modelName, mmap: mf}
	if err := q.loadWeights(mf); err != nil {
		mf.CloseMmap()
		return nil, err
	}

	tokens := gguf.GetMetaStrArr(mf.Meta, "tokenizer.ggml.tokens")
	merges := gguf.GetMetaStrArr(mf.Meta, "tokenizer.ggml.merges")
	if len(tokens) == 0 || len(merges) == 0 {
		mf.CloseMmap()
		return nil, fmt.Errorf("qwen3: GGUF lacks tokenizer.ggml.tokens/merges")
	}
	if m := gguf.GetMetaStr(mf.Meta, "tokenizer.ggml.model"); m != "gpt2" {
		mf.CloseMmap()
		return nil, fmt.Errorf("qwen3: tokenizer model %q not supported (want gpt2 byte-level BPE)", m)
	}
	eos := gguf.GetMetaInt(mf.Meta, "tokenizer.ggml.eos_token_id", 151643)
	bos := gguf.GetMetaInt(mf.Meta, "tokenizer.ggml.bos_token_id", eos)
	addEOS := gguf.GetMetaBool(mf.Meta, "tokenizer.ggml.add_eos_token", true)
	addBOS := gguf.GetMetaBool(mf.Meta, "tokenizer.ggml.add_bos_token", false)
	q.tokenizer = NewBPETokenizer(tokens, merges, tokenTypes, bos, eos, addBOS, addEOS)
	q.ensureRoPE(64)
	// One ordered chain decides the backend: NPU, then the platform GPU, then
	// CPU SIMD (device_select.go).
	q.initBackends()
	return q, nil
}

func (q *Qwen3Embedder) loadWeights(mf *gguf.MmapFile) error {
	hp := &q.hp
	raw, ti, err := mf.TensorRawBytes("token_embd.weight")
	if err != nil {
		return fmt.Errorf("qwen3: %w", err)
	}
	if ti.Type != gguf.TypeQ8_0 {
		return fmt.Errorf("qwen3: token_embd.weight is type %d, need Q8_0", ti.Type)
	}
	hp.VocabSize = int(ti.NumElements()) / hp.Dim
	q.tokenEmb = tensor.Q8Tensor{Data: raw, Rows: hp.VocabSize, Cols: hp.Dim}
	// The f32 scale cache is read by the float fallback and by the Q8P
	// self-check only: the packed path takes the f16 scales straight from
	// the raw blocks. Building the cache for every tensor here cost more
	// than the pack itself, so it is built where it is used.
	if q.outputNorm, err = mf.TensorF32("output_norm.weight"); err != nil {
		return fmt.Errorf("qwen3: %w", err)
	}
	q.layers = make([]qwen3Layer, hp.NLayers)
	for i := range q.layers {
		l := &q.layers[i]
		pf := fmt.Sprintf("blk.%d.", i)
		for _, nw := range []struct {
			dst  *[]float32
			name string
			n    int
		}{
			{&l.attnNormW, "attn_norm.weight", hp.Dim},
			{&l.qNormW, "attn_q_norm.weight", hp.HeadDim},
			{&l.kNormW, "attn_k_norm.weight", hp.HeadDim},
			{&l.ffNormW, "ffn_norm.weight", hp.Dim},
		} {
			v, err := mf.TensorF32(pf + nw.name)
			if err != nil {
				return fmt.Errorf("qwen3: %w", err)
			}
			if len(v) != nw.n {
				return fmt.Errorf("qwen3: %s%s has %d elems, want %d", pf, nw.name, len(v), nw.n)
			}
			*nw.dst = v
		}
		for _, mw := range []struct {
			dst        *tensor.Q8Tensor
			name       string
			rows, cols int
		}{
			{&l.wq, "attn_q.weight", hp.QDim, hp.Dim},
			{&l.wk, "attn_k.weight", hp.KVDim, hp.Dim},
			{&l.wv, "attn_v.weight", hp.KVDim, hp.Dim},
			{&l.wo, "attn_output.weight", hp.Dim, hp.QDim},
			{&l.wGate, "ffn_gate.weight", hp.FFDim, hp.Dim},
			{&l.wUp, "ffn_up.weight", hp.FFDim, hp.Dim},
			{&l.wDown, "ffn_down.weight", hp.Dim, hp.FFDim},
		} {
			t, err := readQ8Tensor(mf, pf+mw.name, mw.rows, mw.cols)
			if err != nil {
				return fmt.Errorf("qwen3: %w", err)
			}
			if len(t.Data) != mw.rows*mw.cols/32*34 {
				return fmt.Errorf("qwen3: %s%s size mismatch", pf, mw.name)
			}
			*mw.dst = t
		}
	}
	if qwen3UseQ8P(hp) {
		if err := q.packQ8P(mf); err != nil {
			// Degrade, never fail the load: the float Q8 path needs nothing
			// the failed pack touched (scales/pages are only dropped after a
			// fully successful, self-checked pack).
			q.q8pFallback = err.Error()
			log.Printf("[qwen3] Q8P disabled, using float path: %v", err)
		} else {
			return nil
		}
	}
	// The float path reads the f32 scale cache of every tensor.
	q.tokenEmb.PrepareScales()
	for i := range q.layers {
		l := &q.layers[i]
		for _, t := range []*tensor.Q8Tensor{&l.wq, &l.wk, &l.wv, &l.wo, &l.wGate, &l.wUp, &l.wDown} {
			t.PrepareScales()
		}
	}
	for i := range q.layers {
		l := &q.layers[i]
		l.downParts, l.downK0 = splitQ8Cols(&l.wDown, qwen3DownChunks(hp.FFDim))
		ts := []*tensor.Q8Tensor{&l.wq, &l.wk, &l.wv, &l.wo, &l.wGate, &l.wUp}
		if len(l.downParts) == 0 {
			ts = append(ts, &l.wDown)
		}
		for _, t := range ts {
			t.FaultIn()
		}
	}
	return nil
}

// qwen3Q8PTwoPass selects the matmul classes whose activations use two int8
// terms (MACLAW_QWEN3_Q8P_2PASS). Default when unset is ISA-aware: two-pass
// on avx512/avxvnni (≈ float accuracy, faster than float); single-pass on
// avx2/arm64-sdot (where two-pass is slower than float). Opt into single-
// pass with "none"/"0"; force two-pass with "all"; or list qkv,o,gu,down.
var qwen3Q8PTwoPass = parseQwen3TwoPass(os.Getenv("MACLAW_QWEN3_Q8P_2PASS"))

type qwen3TwoPass struct{ qkv, o, gu, down bool }

func parseQwen3TwoPass(v string) qwen3TwoPass {
	v = strings.TrimSpace(v)
	if v == "" {
		// ISA-aware default (section 13 / 15): two-pass where it is faster
		// than float and matches float accuracy; single-pass on AVX2 / arm64
		// SDOT where two-pass is slower than float. Override with
		// MACLAW_QWEN3_Q8P_2PASS=all|none|qkv,o,gu,down.
		switch tensor.Q8PISAName() {
		case "avx2":
			return qwen3TwoPass{} // single-pass
		default: // avx512, avxvnni, sdot, i8mm (fused X2: forwardFrom skips the residual pass), off
			// sdot: single-pass int8 activations measured min cos 0.9992
			// vs float on Apple M4 (846 texts); two-pass is ≥0.999998.
			return qwen3TwoPass{true, true, true, true}
		}
	}

	if v == "none" || v == "0" {
		return qwen3TwoPass{}
	}
	var t qwen3TwoPass
	for _, f := range strings.Split(v, ",") {
		switch strings.TrimSpace(f) {
		case "qkv":
			t.qkv = true
		case "o":
			t.o = true
		case "gu":
			t.gu = true
		case "down":
			t.down = true
		case "all":
			t = qwen3TwoPass{true, true, true, true}
		case "none", "0":
			t = qwen3TwoPass{}
		}
	}
	return t
}

// qwen3UseQ8P reports whether the Q8P int8-activation kernel applies
// (amd64 AVX-512 VNNI, supported shapes, MACLAW_QWEN3_Q8P != "0").
func qwen3UseQ8P(hp *Qwen3HParams) bool {
	if !tensor.Q8PAvailable() || os.Getenv("MACLAW_QWEN3_Q8P") == "0" {
		return false
	}
	for _, nk := range [][2]int{{hp.QDim, hp.Dim}, {hp.KVDim, hp.Dim}, {hp.Dim, hp.QDim}, {hp.FFDim, hp.Dim}, {hp.Dim, hp.FFDim}} {
		if !tensor.Q8PSupported(nk[0], nk[1]) {
			return false
		}
	}
	return true
}

// qwen3DownChunks returns the K split for the FFN-down matmul: 2048-wide
// chunks (AVX-512 N64 kernel) plus a remainder, or nil when K needs no split.
func qwen3DownChunks(k int) []int {
	if k <= 2048 || k%32 != 0 {
		return nil
	}
	var c []int
	for k >= 2048 {
		c = append(c, 2048)
		k -= 2048
	}
	if k > 0 {
		c = append(c, k)
	}
	return c
}

// splitQ8Cols copies Q8_0 blocks of t into column chunks (heap-owned, scales
// prepared). Values are bit-identical to the source blocks.
func splitQ8Cols(t *tensor.Q8Tensor, widths []int) ([]tensor.Q8Tensor, []int) {
	if len(widths) < 2 {
		return nil, nil
	}
	const bb = 34
	srcBlocks := t.Cols / 32
	parts := make([]tensor.Q8Tensor, len(widths))
	k0s := make([]int, len(widths))
	k0 := 0
	for pi, w := range widths {
		nb := w / 32
		b0 := k0 / 32
		data := make([]byte, t.Rows*nb*bb)
		for r := 0; r < t.Rows; r++ {
			src := t.Data[(r*srcBlocks+b0)*bb : (r*srcBlocks+b0+nb)*bb]
			copy(data[r*nb*bb:(r+1)*nb*bb], src)
		}
		parts[pi] = tensor.Q8Tensor{Data: data, Rows: t.Rows, Cols: w}
		parts[pi].PrepareScales()
		k0s[pi] = k0
		k0 += w
	}
	return parts, k0s
}

// ensureRoPE makes the shared cos/sin tables cover at least n positions.
// Tables only grow; a published slice is never written again, so readers
// holding an older (shorter) slice stay valid.
func (q *Qwen3Embedder) ensureRoPE(n int) ([]float32, []float32) {
	q.ropeMu.Lock()
	defer q.ropeMu.Unlock()
	if n <= q.ropeLen {
		return q.ropeCos, q.ropeSin
	}
	if n < 2*q.ropeLen {
		n = 2 * q.ropeLen
	}
	half := q.hp.HeadDim / 2
	cos := make([]float32, n*half)
	sin := make([]float32, n*half)
	for i := 0; i < half; i++ {
		// HF Qwen3: inv_freq = θ^(-2i/d), computed in float32 then angle = pos*inv_freq
		freq := 1.0 / math.Pow(float64(q.hp.RopeTheta), float64(2*i)/float64(q.hp.HeadDim))
		for pos := 0; pos < n; pos++ {
			a := float64(pos) * freq
			cos[pos*half+i] = float32(math.Cos(a))
			sin[pos*half+i] = float32(math.Sin(a))
		}
	}
	q.ropeCos, q.ropeSin, q.ropeLen = cos, sin, n
	return cos, sin
}

func qwen3Bucket(seq int) (int, int) {
	switch {
	case seq <= 16:
		return 16, 0
	case seq <= 64:
		return 64, 1
	case seq <= 256:
		return 256, 2
	case seq <= 512:
		return 512, 3
	default:
		return seq, -1
	}
}

func (q *Qwen3Embedder) getScratch(seq int) *qwen3Scratch {
	S, idx := qwen3Bucket(seq)
	if idx >= 0 {
		if v := q.pools[idx].Get(); v != nil {
			return v.(*qwen3Scratch)
		}
	}
	hp := q.hp
	s := &qwen3Scratch{seqCap: S}
	s.x = make([]float32, S*hp.Dim)
	s.normed = make([]float32, S*hp.Dim)
	s.q = make([]float32, S*hp.QDim)
	s.k = make([]float32, S*hp.KVDim)
	s.v = make([]float32, S*hp.KVDim)
	s.attn = make([]float32, S*hp.QDim)
	s.proj = make([]float32, S*hp.Dim)
	s.gate = make([]float32, S*hp.FFDim)
	s.up = make([]float32, S*hp.FFDim)
	s.scores = make([]float32, S)
	return s
}

func (q *Qwen3Embedder) putScratch(s *qwen3Scratch) {
	if s == nil {
		return
	}
	if _, idx := qwen3Bucket(s.seqCap); idx >= 0 {
		q.pools[idx].Put(s)
	}
}

// Tokenize returns the token ids Embed would feed the model (incl. EOS).
func (q *Qwen3Embedder) Tokenize(text string) []int {
	ids := q.tokenizer.Encode(text)
	if len(ids) > q.hp.MaxSeqLen {
		last := ids[len(ids)-1]
		ids = ids[:q.hp.MaxSeqLen]
		if q.tokenizer.addEOS {
			ids[len(ids)-1] = last // keep the pooled EOS token
		}
	}
	return ids
}

// Embed returns the L2-normalised embedding of text (no prompt applied).
// Matrix multiplies parallelise internally, up to EmbedThreads() (adaptive:
// the int8 path scales to the worker-pool width of 12 threads, see
// threads.go).
func (q *Qwen3Embedder) Embed(text string) ([]float32, error) {
	return q.embed(context.Background(), text, EmbedThreads())
}

// EmbedWithRoleContext is EmbedWithRole that stops between transformer layers
// when ctx ends. A search deadline can abandon the forward; Embed itself stays
// unbounded for callers that have no context.
func (q *Qwen3Embedder) EmbedWithRoleContext(ctx context.Context, text string, role Role) ([]float32, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if q.prefixCacheEnabledForBackend() {
		q.ensurePrefix(role)
	}
	return q.embed(ctx, ApplyQwen3Prompt(text, role), EmbedThreads())
}

// EmbedConcurrent is Embed with single-threaded kernels, for callers that
// parallelise across texts (EmbedBatch).
func (q *Qwen3Embedder) EmbedConcurrent(text string) ([]float32, error) {
	return q.embed(context.Background(), text, 1)
}

func (q *Qwen3Embedder) embed(ctx context.Context, text string, maxWorkers int) (vec []float32, err error) {
	// Degrade, never crash: a kernel/tokenizer panic (bad file content that
	// passed the loader, an ISA quirk) becomes an error for this call. This
	// also covers EmbedBatch workers, where a panic would kill the process.
	defer func() {
		if r := recover(); r != nil {
			vec, err = nil, fmt.Errorf("qwen3: embed panic: %v", r)
		}
	}()
	if q == nil || q.tokenizer == nil {
		return nil, ErrEmbedderClosed
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !q.inflight.acquire() {
		return nil, ErrEmbedderClosed
	}
	defer q.inflight.release()
	q.maybeTriggerVulkanRecovery()
	ids := q.Tokenize(text)
	if len(ids) == 0 {
		return nil, fmt.Errorf("qwen3: empty token sequence")
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	pre := q.matchPrefix(ids)
	if !q.preferCPUForPrefix(pre, len(ids), maxWorkers) {
		if v, ok := q.embedGPU([][]int{ids}); ok {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return v[0], nil
		}
	}
	s := q.getScratch(len(ids) + 8) // +8: room for the 8-row matmul padding after a prefix
	defer q.putScratch(s)
	h, err := q.forwardPool(ids, pre, nil, s, maxWorkers, nil, ctx)
	if err != nil {
		return nil, err
	}
	out := make([]float32, q.dim)
	copy(out, h[:q.dim])
	tensor.L2Normalize(out)
	return out, nil
}

// EmbedBatch embeds texts in parallel (up to min(NumCPU, GOMAXPROCS, 16)
// texts in flight unless MACLAW_QWEN3_BATCH_WORKERS overrides; see
// qwen3BatchWorkers and qwen3BatchPlan). Batches of short texts take the
// packed CPU forward first (qwen3_packed.go: one weight read per layer for
// all texts, gated to totalRows<=256 and segments<=16 computed rows);
// everything else uses the worker-pool schedule below. A batch smaller than the worker
// budget splits that budget across its texts in proportion to their length
// (qwen3BatchThreads; at least qwen3SmallWidth threads each, capped at the
// kernel pool width). Larger batches run one text per worker with
// qwen3QueuedWidth kernel threads each and dispatch the longest texts first
// (qwen3BatchOrder) to shorten the batch tail.
func (q *Qwen3Embedder) EmbedBatch(texts []string) ([][]float32, error) {
	results := make([][]float32, len(texts))
	if len(texts) <= 1 {
		for i, t := range texts {
			v, err := q.Embed(t)
			if err != nil {
				return nil, fmt.Errorf("qwen3: batch item %d: %w", i, err)
			}
			results[i] = v
		}
		return results, nil
	}
	// Opt-in latency route (MACLAW_QWEN3_PREFIX_CPU_ROUTE=1): short cached-prefix
	// batches on the packed CPU path. Default is GPU-first to leave CPU free.
	if res, taken, err := q.tryEmbedBatchPackedPrefix(texts); taken {
		return res, err
	}
	// Both GPU backends share embedBatchGPU, which packs many texts into one
	// forward. Dispatch on either: a Vulkan batch that fell through here would
	// issue one submit per text instead of a handful.
	if q.gpu.Load() != nil || q.vkGPU.Load() != nil || q.npu.Load() != nil {
		if res, ok := q.embedBatchGPU(texts); ok {
			return res, nil
		}
	}
	// Packed CPU forward: one weight read per layer for all texts (see
	// qwen3_packed.go). Falls back to the worker-pool schedule when the
	// Q8P path is unavailable or the concatenation exceeds its cap.
	if res, taken, err := q.tryEmbedBatchPacked(texts); taken {
		return res, err
	}
	budget := qwen3BatchWorkers()
	workers, perText := qwen3BatchPlan(len(texts), budget)
	var threads []int
	if len(texts) < budget {
		// Small batch: every text starts at once and the budget is split by
		// length. Queued batches keep the uniform per-text width instead, so
		// the tail wave can still use two threads per remaining text.
		threads = qwen3BatchThreads(texts, perText, min(EmbedThreads(), tensor.PoolWorkers()))
	}
	order := qwen3BatchOrder(texts, workers)
	errs := make([]error, len(texts))
	next := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				pt := perText
				if threads != nil {
					pt = threads[i]
				}
				if pt == 1 {
					results[i], errs[i] = q.EmbedConcurrent(texts[i])
				} else {
					results[i], errs[i] = q.embed(context.Background(), texts[i], pt)
				}
			}
		}()
	}
	if order == nil {
		for i := range texts {
			next <- i
		}
	} else {
		for _, i := range order {
			next <- i
		}
	}
	close(next)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("qwen3: batch item %d: %w", i, err)
		}
	}
	return results, nil
}

// Dim returns the output embedding dimension.
func (q *Qwen3Embedder) Dim() int {
	if q == nil {
		return 0
	}
	return q.dim
}

// HParams returns the model hyperparameters.
func (q *Qwen3Embedder) HParams() Qwen3HParams { return q.hp }

// Close waits for in-flight calls, makes later calls fail with
// ErrEmbedderClosed, then releases the mmap.
// setGPUReason records why a GPU backend is or is not in use.
func (q *Qwen3Embedder) setGPUReason(reason string) {
	q.gpuMu.Lock()
	q.gpuReason = reason
	q.gpuMu.Unlock()
}

// isClosed reports whether Close has begun tearing the embedder down.
func (q *Qwen3Embedder) isClosed() bool {
	if q == nil {
		return true
	}
	q.closeMu.Lock()
	defer q.closeMu.Unlock()
	return q.closedFlag
}

// GPUReason returns the last recorded GPU-backend reason (thread-safe).
func (q *Qwen3Embedder) GPUReason() string {
	if q == nil {
		return ""
	}
	q.gpuMu.Lock()
	defer q.gpuMu.Unlock()
	return q.gpuReason
}

// IsCPUFallback reports true when no hardware accelerator (Vulkan, GPU, or NPU)
// is currently active and embedding inference runs on CPU-SIMD.
func (q *Qwen3Embedder) IsCPUFallback() bool {
	if q == nil {
		return false
	}
	return q.vkGPU.Load() == nil && q.gpu.Load() == nil && q.npu.Load() == nil
}

// closeMu serialises Close: a second concurrent caller must wait for the first
// to finish tearing down, not proceed on the strength of inflight.close()
// returning false ("already closed") while the first is still waiting for
// in-flight forwards. Proceeding early released the device (and the mmap)
// underneath a running forward.
func (q *Qwen3Embedder) Close() {
	q.closeMu.Lock()
	defer q.closeMu.Unlock()
	if q.closedFlag {
		return
	}
	q.closedFlag = true
	q.stopEmbedAccelLog()
	q.inflight.close()
	q.mu.Lock()
	mf := q.mmap
	q.mmap = nil
	arena := q.q8pArena
	q.q8pArena = nil
	q.mu.Unlock()
	if g := q.npu.Swap(nil); g != nil {
		g.release() // in-flight forwards have drained (inflight.close waits)
	}
	if g := q.gpu.Swap(nil); g != nil {
		g.release()
	}
	if g := q.vkGPU.Swap(nil); g != nil {
		g.shutdown() // lock-aware: waits for any forward still holding g.mu
	}
	enqueueMmapClose(mf)
	// In-flight calls have drained (inflight.close waits) and later calls
	// fail before touching weights, so the packed weights can go now.
	arena.Free()
}

// forward runs the transformer over all of ids (no prefix cache) and returns
// the final-normed hidden state of the last token (aliases scratch).
func (q *Qwen3Embedder) forward(ids []int, s *qwen3Scratch, maxWorkers int) ([]float32, error) {
	return q.forwardFrom(ids, nil, nil, s, maxWorkers)
}

// forwardFrom runs the transformer over ids. With pre != nil, ids[:pre.n]
// must equal pre.ids: those positions are not recomputed — every layer's
// attention reads their cached (k_norm+RoPE'd) keys and values — and only the
// suffix rows ids[pre.n:] go through the network. Because attention is causal,
// prefix states never depend on later tokens, so this is the same function as
// the full forward (up to float reassociation in the matmul kernels).
// With capture != nil (and pre == nil), each layer's K/V rows are copied into
// capture. Returns the final-normed hidden state of the last token (aliases
// scratch; caller copies). s must hold len(ids)+8 rows.
func (q *Qwen3Embedder) forwardFrom(ids []int, pre, capture *qwen3PrefixKV, s *qwen3Scratch, maxWorkers int) ([]float32, error) {
	return q.forwardPool(ids, pre, capture, s, maxWorkers, nil, nil)
}

// forwardPool is forwardFrom that, when rowSum != nil (len dim), also adds the
// final-normed hidden state of every computed row (ids[P:]) into rowSum for
// mean pooling. rowSum != nil disables the last-layer prune (all rows must
// reach the output norm); rowSum == nil is exactly the forwardFrom path, so
// the retrieval / Layer 2 last-token vector is unchanged byte for byte.
func (q *Qwen3Embedder) forwardPool(ids []int, pre, capture *qwen3PrefixKV, s *qwen3Scratch, maxWorkers int, rowSum []float32, ctx context.Context) ([]float32, error) {
	hp := q.hp
	P := 0
	if pre != nil {
		P = pre.n
	}
	total := len(ids)
	seq := total - P // rows computed here
	if seq <= 0 {
		return nil, fmt.Errorf("qwen3: empty suffix after cached prefix")
	}
	dim, qDim, kvDim, ffDim := hp.Dim, hp.QDim, hp.KVDim, hp.FFDim
	x := s.x[:seq*dim]
	for i, id := range ids[P:] {
		if id < 0 || id >= hp.VocabSize {
			return nil, fmt.Errorf("qwen3: token id %d out of range [0,%d)", id, hp.VocabSize)
		}
		q.tokenEmb.DequantRow(id, x[i*dim:(i+1)*dim])
	}
	cosAll, sinAll := q.ensureRoPE(total)
	half := hp.HeadDim / 2
	cosT, sinT := cosAll[P*half:], sinAll[P*half:] // suffix row r sits at position P+r
	normed := s.normed[:seq*dim]
	qb := s.q[:seq*qDim]
	// K/V hold all total positions: [0,P) from the cache, [P,total) computed.
	kAll := s.k[:total*kvDim]
	vAll := s.v[:total*kvDim]
	kb := s.k[P*kvDim : total*kvDim]
	vb := s.v[P*kvDim : total*kvDim]
	attn := s.attn[:seq*qDim]
	proj := s.proj[:seq*dim]
	gate := s.gate[:seq*ffDim]
	up := s.up[:seq*ffDim]
	eps := hp.RMSNormEps
	if q.q8p {
		act := &s.act
		// Rows are quantized on the worker pool: the quantizer is
		// row-independent, so the bytes match the serial call while the
		// per-layer quantize phases run in parallel.
		qw := maxWorkers
		if !qwen3QuantParallel {
			qw = 1
		}
		// quant quantizes a[seq×K] into act and, when the matmul class is
		// configured for two-pass activations, its residual into act2.
		// mr is the number of rows still live: seq, except after the last
		// layer's attention, where only the final (pooled) row is needed.
		mr := seq
		quant := func(a []float32, K int, two bool) *tensor.Q8Act {
			seq := mr
			// A single read of a yields both int8 terms when the fused
			// kernel exists; the bytes match the two separate quantizers.
			if two && qwen3FusedQuant &&
				tensor.QuantizeQ8ActTwoPassParallel(act, &s.act2, a[:seq*K], seq, K, qw) {
				return &s.act2
			}
			tensor.QuantizeQ8ActParallel(act, a, seq, K, qw)
			if !two {
				return nil
			}
			// One pass writes the second-term int8. The two-step residual
			// stays for ISAs without that kernel; both produce the same bytes.
			if tensor.QuantizeQ8ActResidualParallel(&s.act2, a[:seq*K], act, qw) {
				return &s.act2
			}
			if cap(s.resid) < seq*K {
				s.resid = make([]float32, seq*K)
			}
			r := s.resid[:seq*K]
			tensor.Q8ActResidual(r, a, act)
			return tensor.QuantizeQ8ActParallel(&s.act2, r, seq, K, qw)
		}
		mm := func(out []float32, a2 *tensor.Q8Act, w *tensor.Q8Packed, accum bool) {
			if a2 == nil {
				tensor.MatMulQ8P(out, act, w, accum, maxWorkers)
				return
			}
			// Both terms of one 32-column panel before the next panel, so
			// the residual rereads weights that are still in this core's
			// cache. The add order matches the two separate calls.
			tensor.MatMulQ8PTwo(out, act, a2, w, accum, maxWorkers)
		}
		tp := qwen3Q8PTwoPass
		if tensor.Q8PFusedTwoTerm() {
			tp = qwen3TwoPass{} // X2 activations are already two-term
		}
		// Row-parallel element-wise ops for long sequences (per-row results
		// are identical to the serial loop).
		rows := func(f func(r0, r1 int)) {
			if maxWorkers == 1 || mr < qwen3RowParMin {
				f(0, mr)
				return
			}
			tensor.ParallelRangesSteal(mr, maxWorkers, f)
		}
		half := hp.HeadDim / 2
		// Long query runs write the attention output straight as two-pass
		// activations when the tiled kernel's fused epilogue exists: the float
		// attention matrix and the separate quantize phase disappear. The short
		// per-row path keeps the separate quantizer (measured slower inline).
		fusedAttnQ := tp.o && qwen3FusedQuant && qwen3FusedAttnQ && hp.HeadDim == 128 &&
			seq >= qwen3AttnTiledMinSeq &&
			tensor.AttnQ8TwoPassAvailable() && tensor.AttnKTAvailable() &&
			qwen3AttnTile && qwen3AttnTiled && !tensor.AttnTile4Available()
		for li := range q.layers {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			l := &q.layers[li]
			var a2 *tensor.Q8Act
			// RMSNorm followed by the two-pass quantizer: the normalized
			// rows never touch the normed buffer; bytes are unchanged.
			if tp.qkv && qwen3FusedNorm && qwen3FusedQuant &&
				tensor.RMSNormQuantTwoPass(act, &s.act2, x, l.attnNormW, mr, dim, eps, qw) {
				a2 = &s.act2
			} else {
				rows(func(r0, r1 int) {
					tensor.RMSNormRows(normed[r0*dim:], x[r0*dim:], l.attnNormW, r1-r0, dim, eps)
				})
				a2 = quant(normed, dim, tp.qkv)
			}
			if a2 == nil {
				tensor.MatMulQ8PMulti([][]float32{qb, kb, vb}, act, []*tensor.Q8Packed{l.pq, l.pk, l.pv}, maxWorkers)
			} else {
				tensor.MatMulQ8PMultiTwo([][]float32{qb, kb, vb}, act, a2, []*tensor.Q8Packed{l.pq, l.pk, l.pv}, maxWorkers)
			}
			rows(func(r0, r1 int) {
				tensor.RMSNormRoPESeq(qb[r0*qDim:], l.qNormW, cosT[r0*half:], sinT[r0*half:], r1-r0, hp.NHeads, hp.HeadDim, eps)
				tensor.RMSNormRoPESeq(kb[r0*kvDim:], l.kNormW, cosT[r0*half:], sinT[r0*half:], r1-r0, hp.NKVHeads, hp.HeadDim, eps)
			})
			if pre != nil {
				copy(kAll[:P*kvDim], pre.k[li])
				copy(vAll[:P*kvDim], pre.v[li])
			}
			if capture != nil {
				capture.k[li] = append([]float32(nil), kb...)
				capture.v[li] = append([]float32(nil), vb...)
			}
			xl, attnL, normedL, gateL, upL := x, attn, normed, gate, up
			pruneLast := li == len(q.layers)-1 && seq > 1 && qwen3PruneLast && rowSum == nil
			var a2o *tensor.Q8Act
			if fusedAttnQ && !pruneLast &&
				tensor.PrepQ8ActTwoPass(act, &s.act2, seq, qDim) &&
				qwen3RunAttentionQ8(s, act, &s.act2, qb, kAll, vAll, seq, P, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers) {
				a2o = &s.act2
			}
			if a2o == nil {
				if pruneLast {
					// Last layer: K/V of every row are done; only the final row
					// feeds the pooled embedding, so attention, Wo and the FFN
					// run on that row alone (per-row results are unchanged).
					t := seq - 1
					qwen3RunAttention(s, attn[:qDim], qb[t*qDim:], kAll, vAll, 1, P+t, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers)
					mr = 1
					xl = x[t*dim : seq*dim]
					attnL, normedL, gateL, upL = attn[:qDim], normed[:dim], gate[:ffDim], up[:ffDim]
				} else {
					qwen3RunAttention(s, attn, qb, kAll, vAll, seq, P, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers)
				}
			}
			x, attn, normed, gate, up := xl, attnL, normedL, gateL, upL
			if a2o == nil {
				a2o = quant(attn, qDim, tp.o)
			}
			a2 = a2o
			mm(x, a2, l.po, true) // x += attn·Wo
			if tp.gu && qwen3FusedNorm && qwen3FusedQuant &&
				tensor.RMSNormQuantTwoPass(act, &s.act2, x, l.ffNormW, mr, dim, eps, qw) {
				a2 = &s.act2
			} else {
				rows(func(r0, r1 int) {
					tensor.RMSNormRows(normed[r0*dim:], x[r0*dim:], l.ffNormW, r1-r0, dim, eps)
				})
				a2 = quant(normed, dim, tp.gu)
			}
			if qwen3FusedFFN && qwen3FusedQuant && tp.gu && tp.down && a2 != nil &&
				tensor.MatMulQ8PMultiTwoSilu(&s.ffnAct, &s.ffnAct2, act, a2, l.pg, l.pu, maxWorkers) {
				// The gate/up GEMM drained into the down projection's
				// activations: the float gate/up buffers stay untouched and
				// the separate SiLU+quantize phase is skipped. Its output
				// activations live in their own buffers because act/s.act2
				// were the GEMM inputs.
				tensor.MatMulQ8PTwo(x, &s.ffnAct, &s.ffnAct2, l.pd, true, maxWorkers)
			} else {
				if a2 == nil {
					tensor.MatMulQ8PMulti([][]float32{gate, up}, act, []*tensor.Q8Packed{l.pg, l.pu}, maxWorkers)
				} else {
					tensor.MatMulQ8PMultiTwo([][]float32{gate, up}, act, a2, []*tensor.Q8Packed{l.pg, l.pu}, maxWorkers)
				}
				// Fuse SiLU(g)*up with the activation quantization: the float
				// product stays in an L1 row buffer instead of being written to the
				// FFN gate buffer and reread by both quantization passes.
				if tensor.SiLUMulQuantTwoPass(act, &s.act2, gate, up, mr, ffDim, maxWorkers, tp.down) {
					if tp.down {
						a2 = &s.act2
					} else {
						a2 = nil
					}
				} else {
					rows(func(r0, r1 int) {
						tensor.SiLUMul(gate[r0*ffDim:r1*ffDim], up[r0*ffDim:r1*ffDim])
					})
					a2 = quant(gate, ffDim, tp.down)
				}
				mm(x, a2, l.pd, true) // x += (silu(g)⊙u)·Wd
			}
		}
		if rowSum != nil {
			q.addNormedRows(rowSum, x, seq, normed[:dim], eps)
		}
		last := x[(seq-1)*dim : seq*dim]
		out := normed[:dim]
		tensor.RMSNorm(out, last, q.outputNorm, eps)
		q.noteEmbedAccelCPUSingle(len(ids))
		return out, nil
	}
	// MatMulQ8N has a slow generic path for 4 <= M < 8 rows (the dequant-
	// once kernels need M >= 8); pad such sequences to 8 zero rows. Pad rows
	// of every matmul input stay exactly zero and are never read back.
	mr := qwen3MatMulRows(seq)
	if mr > seq {
		clear(s.normed[seq*dim : mr*dim])
		clear(s.attn[seq*qDim : mr*qDim])
	}
	normedM := s.normed[:mr*dim]
	qbM := s.q[:mr*qDim]
	kbM, vbM := s.k[P*kvDim:(P+mr)*kvDim], s.v[P*kvDim:(P+mr)*kvDim]
	attnM, projM := s.attn[:mr*qDim], s.proj[:mr*dim]
	gateM, upM := s.gate[:mr*ffDim], s.up[:mr*ffDim]
	for li := range q.layers {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		l := &q.layers[li]
		tensor.RMSNormRows(normed, x, l.attnNormW, seq, dim, eps)
		tensor.MatMulQ8N(qbM, normedM, &l.wq, mr, qDim, dim, maxWorkers)
		tensor.MatMulQ8N(kbM, normedM, &l.wk, mr, kvDim, dim, maxWorkers)
		tensor.MatMulQ8N(vbM, normedM, &l.wv, mr, kvDim, dim, maxWorkers)
		tensor.RMSNormRoPESeq(qb, l.qNormW, cosT, sinT, seq, hp.NHeads, hp.HeadDim, eps)
		tensor.RMSNormRoPESeq(kb, l.kNormW, cosT, sinT, seq, hp.NKVHeads, hp.HeadDim, eps)
		if pre != nil {
			copy(kAll[:P*kvDim], pre.k[li])
			copy(vAll[:P*kvDim], pre.v[li])
		}
		if capture != nil {
			capture.k[li] = append([]float32(nil), kb...)
			capture.v[li] = append([]float32(nil), vb...)
		}
		qwen3RunAttention(s, attn, qb, kAll, vAll, seq, P, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers)
		tensor.MatMulQ8N(projM, attnM, &l.wo, mr, dim, qDim, maxWorkers)
		tensor.Add(x, x, proj)
		tensor.RMSNormRows(normed, x, l.ffNormW, seq, dim, eps)
		tensor.MatMulQ8N(gateM, normedM, &l.wGate, mr, ffDim, dim, maxWorkers)
		tensor.MatMulQ8N(upM, normedM, &l.wUp, mr, ffDim, dim, maxWorkers)
		tensor.SiLUMul(gate, up)
		if len(l.downParts) == 0 {
			tensor.MatMulQ8N(projM, gateM, &l.wDown, mr, dim, ffDim, maxWorkers)
			tensor.Add(x, x, proj)
			continue
		}
		// K-split down projection: copy each column chunk of gate into the
		// (now free) up buffer, matmul against the matching weight chunk, and
		// accumulate into the residual.
		off := 0
		for pi := range l.downParts {
			w := l.downParts[pi].Cols
			k0 := l.downK0[pi]
			a := s.up[off : off+mr*w]
			for r := 0; r < seq; r++ {
				copy(a[r*w:(r+1)*w], gate[r*ffDim+k0:r*ffDim+k0+w])
			}
			clear(a[seq*w:])
			off += mr * w
			tensor.MatMulQ8N(projM, a, &l.downParts[pi], mr, dim, w, maxWorkers)
			tensor.Add(x, x, proj)
		}
	}
	if rowSum != nil {
		q.addNormedRows(rowSum, x, seq, normed[:dim], eps)
	}
	last := x[(seq-1)*dim : seq*dim]
	out := normed[:dim]
	tensor.RMSNorm(out, last, q.outputNorm, eps)
	q.noteEmbedAccelCPUSingle(len(ids))
	return out, nil
}

// qwen3PadRows enables the M padding below (tests flip it to compare).
var qwen3PadRows = true

// qwen3MatMulRows returns the row count to feed MatMulQ8N for a sequence of
// seq tokens: 4..7 are padded to 8 so the fast dequant-once kernels apply.
func qwen3MatMulRows(seq int) int {
	if qwen3PadRows && seq >= 4 && seq < 8 {
		return 8
	}
	return seq
}

// attnWorkers resolves the attention unit count against the per-call worker
// cap (0 = pool width). Attention fans out over (head, row-block) units, so it
// needs the same cap the matmuls use to keep total CPU bounded.
func attnWorkers(maxWorkers int) int {
	nw := tensor.PoolWorkers()
	if maxWorkers > 0 && maxWorkers < nw {
		return maxWorkers
	}
	return nw
}

// qwen3RunAttention picks the transposed-K tiled kernel for long query runs
// and the per-row/tile path otherwise.
func qwen3RunAttention(s *qwen3Scratch, out, qb, kb, vb []float32, seq, off, nHeads, nKV, headDim, maxWorkers int) {
	if headDim == 128 && qwen3AttnTile && qwen3AttnTiled && seq >= qwen3AttnTiledMinSeq && tensor.AttnKTAvailable() {
		need := tensor.AttnKTScratch(off+seq, nKV)
		if need > 0 {
			if cap(s.kt) < need {
				s.kt = make([]float32, need)
			}
			tensor.AttnCausalTiledKV(out, qb, kb, vb, s.kt[:need], seq, off, nHeads, nKV, maxWorkers)
			return
		}
	}
	qwen3CausalAttention(out, qb, kb, vb, s.scores, seq, off, nHeads, nKV, headDim, maxWorkers)
}

// qwen3RunAttentionQ8 writes the attention output straight as the two-pass
// Q8P activations dst1 + dst2 instead of a float [seq][qDim] matrix: the tiled
// kernel quantizes in its P·V epilogue, so the float attention matrix and the
// separate quantize phase disappear. dst1/dst2 come from
// tensor.PrepQ8ActTwoPass with K = nHeads*headDim. Only the tiled long-query
// path fuses; the short per-row path measured slower inline and keeps the
// separate quantizer. False means this build, CPU or shape cannot fuse; the
// caller runs qwen3RunAttention and quantizes separately.
func qwen3RunAttentionQ8(s *qwen3Scratch, dst1, dst2 *tensor.Q8Act, qb, kb, vb []float32, seq, off, nHeads, nKV, headDim, maxWorkers int) bool {
	if headDim != 128 || !qwen3AttnTile || !qwen3AttnTiled || seq < qwen3AttnTiledMinSeq ||
		!tensor.AttnKTAvailable() || !tensor.AttnQ8TwoPassAvailable() {
		return false
	}
	need := tensor.AttnKTScratch(off+seq, nKV)
	if need <= 0 {
		return false
	}
	if cap(s.kt) < need {
		s.kt = make([]float32, need)
	}
	return tensor.AttnCausalTiledKVQ8(dst1, dst2, qb, kb, vb, s.kt[:need], seq, off, nHeads, nKV, maxWorkers)
}

// qwen3CausalAttention: for the seq query rows at positions off..off+seq-1,
// out[t, h] = softmax_{s<=off+t}(q[t,h]·k[s,kvh]/√d) · v[s,kvh], where kb/vb
// hold all off+seq positions (off > 0 when a cached prefix precedes the rows).
// scores is scratch of len >= off+seq (used by the serial path).
func qwen3CausalAttention(out, qb, kb, vb, scores []float32, seq, off, nHeads, nKV, headDim, maxWorkers int) {
	qStride := nHeads * headDim
	kvStride := nKV * headDim
	group := nHeads / nKV
	scale := float32(1.0 / math.Sqrt(float64(headDim)))
	rowsT := func(h, t0, t1 int, sc []float32) {
		kOff := (h / group) * headDim
		hOff := h * headDim
		vBase := vb[kOff:]
		for t := t0; t < t1; t++ {
			qv := qb[t*qStride+hOff : t*qStride+hOff+headDim]
			n := off + t + 1
			if headDim == 128 {
				tensor.AttnDots128(sc[:n], qv, kb[kOff:], n, kvStride, scale)
			} else {
				for s := 0; s < n; s++ {
					sc[s] = tensor.Dot(qv, kb[s*kvStride+kOff:s*kvStride+kOff+headDim]) * scale
				}
			}
			tensor.SoftmaxWeightedSum128(out[t*qStride+hOff:t*qStride+hOff+headDim], sc[:n], vBase, n, kvStride, headDim)
		}
	}
	if headDim == 128 && qwen3AttnTile && tensor.AttnTile4Available() {
		// 4-query tiles (tensor/attn_tile.go); units = (head, 4-row block).
		nTB := (seq + 3) / 4
		units := nHeads * nTB
		unit := func(u int, sc []float32) {
			b := nTB - 1 - u/nHeads // largest (latest) blocks first
			h := u % nHeads
			t0, t1 := b*4, min(b*4+4, seq)
			var nk [4]int
			for t := t0; t < t1; t++ {
				nk[t-t0] = off + t + 1
			}
			kOff := (h / group) * headDim
			hOff := h * headDim
			tensor.AttnCausal4(out[t0*qStride+hOff:], qStride, qb[t0*qStride+hOff:], qStride,
				kb[kOff:], vb[kOff:], kvStride, nk[:t1-t0], scale, sc)
		}
		need := tensor.AttnScratch4(off + seq)
		if maxWorkers == 1 || seq < 32 {
			scPtr := getQwen3AttnScratch(need)
			sc := (*scPtr)[:need]
			for u := 0; u < units; u++ {
				unit(u, sc)
			}
			putQwen3AttnScratch(scPtr)
			return
		}
		var next atomic.Int64
		tensor.ParallelRangesN(min(attnWorkers(maxWorkers), units), func() {
			scPtr := getQwen3AttnScratch(need)
			defer putQwen3AttnScratch(scPtr)
			sc := (*scPtr)[:need]
			for {
				u := int(next.Add(1)) - 1
				if u >= units {
					return
				}
				unit(u, sc)
			}
		})
		return
	}
	if maxWorkers == 1 || seq < 8 || (seq < 32 && !qwen3ShortAttnPar) {
		for h := 0; h < nHeads; h++ {
			rowsT(h, 0, seq, scores)
		}
		return
	}
	if qwen3AttnPool || seq < 32 {
		// (head, 16-row block) units handed out dynamically on the matmul
		// pool: balances causal row cost and P/E core speed. Short sequences
		// run their heads here too: one head is a few microseconds, so the
		// fork/join is paid once per layer and the old serial head loop used
		// to dominate short embeddings.
		const tb = 16
		nTB := (seq + tb - 1) / tb
		units := nHeads * nTB
		nw := min(attnWorkers(maxWorkers), units)
		var next atomic.Int64
		tensor.ParallelRangesN(nw, func() {
			scPtr := getQwen3AttnScratch(off + seq)
			defer putQwen3AttnScratch(scPtr)
			sc := (*scPtr)[:off+seq]
			for {
				u := int(next.Add(1)) - 1
				if u >= units {
					return
				}
				// Largest (latest) row blocks first.
				b := nTB - 1 - u/nHeads
				h := u % nHeads
				rowsT(h, b*tb, min(b*tb+tb, seq), sc)
			}
		})
		return
	}
	if !qwen3ShortAttnPar {
		// Legacy path for A/B: one goroutine per head, not capped by
		// maxWorkers.
		var wg sync.WaitGroup
		for h := 0; h < nHeads; h++ {
			wg.Add(1)
			go func(h int) {
				defer wg.Done()
				scPtr := getQwen3AttnScratch(off + seq)
				defer putQwen3AttnScratch(scPtr)
				rowsT(h, 0, seq, (*scPtr)[:off+seq])
			}(h)
		}
		wg.Wait()
		return
	}
	nw := min(attnWorkers(maxWorkers), nHeads)
	var next atomic.Int64
	tensor.ParallelRangesN(nw, func() {
		scPtr := getQwen3AttnScratch(off + seq)
		defer putQwen3AttnScratch(scPtr)
		sc := (*scPtr)[:off+seq]
		for {
			h := int(next.Add(1)) - 1
			if h >= nHeads {
				return
			}
			rowsT(h, 0, seq, sc)
		}
	})
}

var qwen3AttnScratchPool sync.Pool

func getQwen3AttnScratch(need int) *[]float32 {
	if v := qwen3AttnScratchPool.Get(); v != nil {
		p := v.(*[]float32)
		if cap(*p) >= need {
			*p = (*p)[:need]
			return p
		}
	}
	buf := make([]float32, need)
	return &buf
}

func putQwen3AttnScratch(p *[]float32) {
	if p == nil || cap(*p) > 65536 {
		return
	}
	qwen3AttnScratchPool.Put(p)
}

// qwen3RowParMin is the row count from which the element-wise phases
// (RMSNorm, RoPE, SiLU-mul) fan out over the worker pool in Q8P mode.
var qwen3RowParMin = 16

// qwen3ShortAttnPar runs short-sequence attention heads on the worker pool
// (MACLAW_QWEN3_ATTN_PAR=0 keeps the old serial head loop).
var qwen3ShortAttnPar = os.Getenv("MACLAW_QWEN3_ATTN_PAR") != "0"

// qwen3QuantParallel runs the activation quantizers on the worker pool
// (MACLAW_QWEN3_QUANT_PARALLEL=0 keeps them on the caller for A/B).
var qwen3QuantParallel = os.Getenv("MACLAW_QWEN3_QUANT_PARALLEL") != "0"

// qwen3FusedQuant produces both two-pass activation terms from one read of the
// float activation (MACLAW_QWEN3_FUSE_QUANT=0 keeps the two passes for A/B).
var qwen3FusedQuant = os.Getenv("MACLAW_QWEN3_FUSE_QUANT") != "0"

// qwen3FusedNorm folds the QKV / gate-up RMSNorm into that quantizer so the
// normalized rows are not written to the normed buffer
// (MACLAW_QWEN3_FUSE_NORM=0 keeps the separate phases for A/B). It needs the
// fused quantizer, so MACLAW_QWEN3_FUSE_QUANT=0 disables both.
var qwen3FusedNorm = os.Getenv("MACLAW_QWEN3_FUSE_NORM") != "0"

// qwen3FusedFFN folds the gate/up projections, SiLU(g)*u and the two-pass
// activation quantization into one dispatch that writes the down-projection
// activations straight from the 4x32 tiles
// (MACLAW_QWEN3_FUSE_FFN=0 keeps the separate phases for A/B). It needs the
// fused quantizer, so MACLAW_QWEN3_FUSE_QUANT=0 disables both.
var qwen3FusedFFN = os.Getenv("MACLAW_QWEN3_FUSE_FFN") != "0"

// qwen3FusedAttnQ folds the attention output's two-pass activation
// quantization into the attention epilogue, so the float [seq][qDim]
// attention buffer and the separate quantize phase disappear
// (MACLAW_QWEN3_FUSE_ATTNQ=0 keeps the separate phases for A/B). It needs the
// fused quantizer.
var qwen3FusedAttnQ = os.Getenv("MACLAW_QWEN3_FUSE_ATTNQ") != "0"

// qwen3PruneLast: compute the last layer's attention output / FFN only for
// the pooled final row (exact). MACLAW_QWEN3_PRUNE_LAST=0 disables.
var qwen3PruneLast = os.Getenv("MACLAW_QWEN3_PRUNE_LAST") != "0"

// qwen3AttnTiled: amd64 AVX-512 transposed-K tiled attention for long query
// runs (MACLAW_QWEN3_ATTN_TILED=0 disables). Short runs keep the per-row path.
var qwen3AttnTiled = os.Getenv("MACLAW_QWEN3_ATTN_TILED") != "0"
var qwen3AttnTiledMinSeq = 64

// qwen3AttnTile: 4-query tiled attention where a kernel exists (arm64);
// MACLAW_QWEN3_ATTN_TILE=0 disables.
var qwen3AttnTile = os.Getenv("MACLAW_QWEN3_ATTN_TILE") != "0"

// qwen3AttnPool: dynamic pooled attention (default on; set
// MACLAW_QWEN3_ATTN_POOL=0 to keep the per-head goroutine path for A/B).
var qwen3AttnPool = func() bool {
	return os.Getenv("MACLAW_QWEN3_ATTN_POOL") != "0"
}()

// qwen3BatchMaxWorkers caps EmbedBatch text-level parallelism. A batch that
// fills the budget runs one text per worker, so the logical CPU count (SMT
// siblings included) is the width that feeds every pipeline; past 16 the
// gain disappears. Each batch text then runs with the kernel-thread width
// qwen3BatchPlan picks (weighted for small batches, qwen3QueuedWidth threads
// for queued batches).
const qwen3BatchMaxWorkers = 16

// qwen3BatchWorkers: EmbedBatch text-level parallelism. MACLAW_QWEN3_BATCH_WORKERS
// overrides; default min(NumCPU, GOMAXPROCS, 16). Batches that fill the budget
// run one text per worker; smaller batches share the budget per text
// (qwen3BatchPlan).
//
// Measured on Ryzen 7 8745HS (8C/16T, AVX-512) with Qwen3-Embedding-0.6B Q8_0,
// interleaved ABBA blocks, 24 short texts (456 tokens) and 16 medium texts
// (2124 tokens), median EmbedBatch latency (MACLAW_QWEN3_BATCH_WORKERS pins
// the text count):
//
//	workers   short      medium
//	8         623.7ms    2794.3ms
//	12        533.5ms    2736.3ms
//	16        472.6ms    2179.8ms
//	20        477.2ms    -
//
// The old min(NumCPU, 8) cap left SMT siblings idle while each
// single-threaded text forward was latency-bound on the Q8P tiles. Apple
// Silicon already used the 16 cap for the same reason (E-cores add ~10%
// throughput: M4 4P+6E, 8 workers 20.6 → 10 workers 22.8 items/s); it is
// now the shared default. GOMAXPROCS is a hard ceiling, matching
// EmbedThreads.
//
// Batches smaller than the budget used to run only len(texts) single-threaded
// forwards and left the remaining threads idle. On the same host, ABBA blocks
// with per-text workers from qwen3BatchPlan (24 short / 132-token medium
// texts, variable lengths; bit-identical output): 2 texts p=8 -62%/-76%,
// 4 texts p=4 -46%/-61%, 8 texts p=2 -36%/-31%, 12 texts p=2 -20%/-15%,
// 15 texts p=2 -16%/-7%.
//
// Queued batches (texts >= budget) give every text more than one kernel
// thread (qwen3QueuedWidth) so the tail wave (fewer texts left than workers)
// can use the idle CPUs. Measured against the one-thread-per-text schedule:
// 24 equal 60-word texts -10.5%/-12.5%, 24 mixed short texts -8.8%, 16 mixed
// medium texts -19.7%, 64 mixed short texts -0.4%, 16 equal short texts
// +1.3% (neutral).
func qwen3BatchWorkers() int {
	return resolveQwen3BatchWorkers(
		os.Getenv("MACLAW_QWEN3_BATCH_WORKERS"),
		runtime.NumCPU(),
		runtime.GOMAXPROCS(0),
	)
}

// qwen3BatchPlan splits the EmbedBatch worker budget across a batch of texts.
// A batch that fills the budget runs one text per worker with
// qwen3QueuedWidth kernel threads each; a smaller batch cannot occupy the
// cores that way (each text forward is latency-bound on the Q8P tiles), so
// each text gets ceil(budget/texts) kernel threads instead, never fewer than
// qwen3SmallWidth. Returning the plan as a pure function keeps it testable
// without a model.
func qwen3BatchPlan(texts, budget int) (workers, perText int) {
	if texts <= 0 {
		return 0, 1
	}
	if budget < 1 {
		budget = 1
	}
	if texts >= budget {
		// A queued batch runs one text per worker. More than one kernel
		// thread per text lets the tail wave (fewer texts left than
		// workers) use the CPUs that would otherwise sit idle, and
		// shortens the critical text (see qwen3QueuedWidth).
		return budget, qwen3QueuedPerText(budget)
	}
	// A smaller batch cannot occupy the cores that way (each text forward
	// is latency-bound on the Q8P tiles), so each text gets
	// ceil(budget/texts) kernel threads instead - never fewer than
	// qwen3SmallWidth, which is where the even split stops paying off.
	pt := (budget-1)/texts + 1
	if pt < qwen3SmallWidth && budget >= qwen3SmallWidth {
		pt = qwen3SmallWidth
	}
	return texts, pt
}

// qwen3SmallWidth is the smallest per-text kernel width a small batch uses.
// A batch that fits the worker budget splits the budget across its texts,
// which leaves two threads per text once the batch reaches half the budget.
// Two threads is where the split stops paying off: the forward phases are
// latency-bound on the Q8P tiles, and a third thread shortens the critical
// text.
//
// Measured on Ryzen 7 8745HS (8C/16T) with Qwen3-Embedding-0.6B Q8_0,
// interleaved rounds of the small-batch schedule (every text starts at once,
// mixed 20..160-word texts) against the two-thread split:
//
//	texts   budget   width 3       width 4
//	8       16       -10.0% (8/8)  -15.5% (7/8)
//	12      16        -9.5% (8/8)   -6.7% (8/8)
//	15      16        -5.9% (4/8)   -9.0% (4/8)
//	4       8        -22.6% (5/6)  -27.0% (6/6)
//	6       8        -13.1% (4/6)  -11.9% (4/6)
//
// Three threads is the shipped floor: four measured a little better in
// five of the seven shapes but worse in one, and the queued batch prefers
// three, so one width serves both schedules. A batch that gets a bigger share
// of the budget than that keeps its share: two texts out of sixteen measured
// +10% (width 10) and +52% (width 12) against the even split.
//
// Re-measured across the shapes between the two ends (20 paired samples per
// shape, 6 to 12 texts): width 4 against width 3 ranged from -3.95% to
// +1.92% with no consistent direction, so the floor stays three - the
// earlier four-threads edge at eight texts did not reproduce.
const qwen3SmallWidth = 3

// qwen3QueuedWidth is the kernel width a queued batch gives each of its
// texts: the text's forward runs on the calling goroutine plus (width-1)
// pool workers, so a wider split shortens the critical text and balances
// the per-phase work better.
//
// Measured on Ryzen 7 8745HS (8C/16T) with Qwen3-Embedding-0.6B Q8_0,
// interleaved rounds of a queued batch (one text per worker, 17 texts)
// against the two-thread schedule: median latency and the rounds the
// wider schedule won.
//
//	width   GOMAXPROCS=16               GOMAXPROCS=8
//	2       baseline                     baseline
//	3       -2.2% / -4.4% (6/8 rounds)   -1.4% / -3.9% (5-6/8 rounds)
//	4       -0.5% / -6.4% (5-6/8)       -0.3% / -3.8% (4-6/8)
//
// (mixed 20..160-word texts / equal 60-word texts.) Three threads is the
// consistent winner; four is a wash against it, so the width stops at
// three. On a 4-CPU budget the wider width is neutral (-1.3% / +2.1%).
// The vectors are unchanged: the width only splits the same per-phase work
// over more threads.
//
// Re-measured after the matmul pool grew from 12 to 16 workers (the pool
// holds the jobs the extra threads submit): width 3 against width 2 is
// -4.57% paired median (6 of 8 blocks), and width 4 against width 3 is a
// wash (-0.55% in one design, +2.64% in another - the sign flips with the
// noise). Three threads stands.
//
// The whole batch shape (concurrent texts x per-text width) was swept
// again on a 16-text batch of 50-token texts, six interleaved ABBA rounds
// in one process, paired medians against the shipped 16x3:
//
//	shape   paired median
//	16x3     baseline
//	16x1     +0.12%
//	8x6      +1.32%
//	12x4     +2.06%
//	4x12     +6.37%
//	2x12    +10.30%
//
// Fewer concurrent texts with a wider per-text split lose: the total
// work is the same, the machine is saturated either way, and the narrow
// shape leaves cores idle while one text waits for its own chunks.
const qwen3QueuedWidth = 3

// qwen3QueuedPerText is the per-text kernel width of a queued batch (one
// text per worker). It stays inside the pool's job queue capacity: every
// text submits (width-1) jobs and waits for them, so a batch of `budget`
// texts must not ask for more outstanding jobs than the queue can hold.
func qwen3QueuedPerText(budget int) int {
	if budget < 2 {
		return 1
	}
	pt := qwen3QueuedWidth
	if max := tensor.PoolJobCapacity() / budget; max < pt {
		pt = max
	}
	if pt < 2 {
		// A batch wider than the queue capacity keeps the two-thread
		// schedule: the ring drains as the workers pick jobs up, so the
		// extra width costs a little queueing but no deadlock.
		pt = 2
	}
	return pt
}

// qwen3BatchThreads splits a small batch's thread budget (texts*perText, the
// same total as the equal split) across its texts in proportion to their
// length, so a long text is not starved by an equal share while short texts
// finish early. Each text keeps at least one thread and at most maxPer (the
// kernel worker-pool width); leftover slots go to the largest weight per
// thread, and minimum-one allocations over budget trim the least valuable
// threads first. Returns nil when the batch already runs one thread per text.
//
// Measured on Ryzen 7 8745HS with Qwen3-Embedding-0.6B Q8_0 (EmbedBatch
// weighted vs the equal split, interleaved ABBA blocks, bit-identical output):
// a 4-text 15/180/15/15-word batch -49.7%, an 8-text mixed-length batch
// -40.8%, a 2-text skewed pair -20.4%; equal-length batches are unchanged.
func qwen3BatchThreads(texts []string, perText, maxPer int) []int {
	n := len(texts)
	if n <= 1 || perText <= 1 {
		return nil
	}
	if maxPer < 1 {
		maxPer = 1
	}
	// A share above maxPer is capped below anyway; clamping the budget to
	// n*maxPer keeps the arithmetic bounded for an oversized override.
	if perText > maxPer {
		perText = maxPer
	}
	total := n * perText
	w := make([]int64, n)
	var sum int64
	for i, t := range texts {
		wi := int64(len(t))
		if wi < 1 {
			wi = 1
		}
		w[i] = wi
		sum += wi
	}
	ps := make([]int, n)
	used := 0
	for i := range ps {
		p := int(int64(total) * w[i] / sum)
		if p < 1 {
			p = 1
		}
		if p > maxPer {
			p = maxPer
		}
		ps[i] = p
		used += p
	}
	// Minimum-one shares can overshoot the budget on a very skewed batch:
	// trim the threads with the smallest weight per thread first.
	for used > total {
		worst := -1
		for i := range ps {
			if ps[i] <= 1 {
				continue
			}
			if worst < 0 || w[i]*int64(ps[worst]) < w[worst]*int64(ps[i]) {
				worst = i
			}
		}
		if worst < 0 {
			break
		}
		ps[worst]--
		used--
	}
	// Floor division leaves slots unused: give them to the text with the
	// largest weight per thread that is still below the per-text cap.
	for used < total {
		best := -1
		for i := range ps {
			if ps[i] >= maxPer {
				continue
			}
			if best < 0 || w[i]*int64(ps[best]) > w[best]*int64(ps[i]) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		ps[best]++
		used++
	}
	return ps
}

// qwen3BatchOrder returns the dispatch order for a batch larger than the
// worker budget: longest texts first, so a long text never starts in the last
// round and stretches the tail. It returns nil when the whole batch fits the
// budget (every text starts at once and ordering cannot change wall time).
//
// Measured on Ryzen 7 8745HS with Qwen3-Embedding-0.6B Q8_0, interleaved ABBA
// blocks on 20..160-word texts, bit-identical output: mixed lengths 32 texts
// -5.5%, 64 texts -9.4%; ascending lengths 32 texts -11.5%.
func qwen3BatchOrder(texts []string, workers int) []int {
	if len(texts) <= 1 || workers >= len(texts) {
		return nil
	}
	order := make([]int, len(texts))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return len(texts[order[a]]) > len(texts[order[b]])
	})
	return order
}

// resolveQwen3BatchWorkers is the pure policy behind qwen3BatchWorkers
// (tests call it directly with synthetic CPU shapes).
func resolveQwen3BatchWorkers(env string, numCPU, maxprocs int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(env)); err == nil && v > 0 {
		return v
	}
	width := numCPU
	if maxprocs > 0 && width > maxprocs {
		width = maxprocs
	}
	if width > qwen3BatchMaxWorkers {
		width = qwen3BatchMaxWorkers
	}
	if width < 1 {
		width = 1
	}
	return width
}

// addNormedRows adds RMSNorm(x_r)·outputNorm of rows 0..seq-1 into sum (tmp: dim scratch).
func (q *Qwen3Embedder) addNormedRows(sum, x []float32, seq int, tmp []float32, eps float32) {
	dim := q.hp.Dim
	for r := 0; r < seq; r++ {
		tensor.RMSNorm(tmp, x[r*dim:(r+1)*dim], q.outputNorm, eps)
		for i, v := range tmp {
			sum[i] += v
		}
	}
}
