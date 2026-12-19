package embedding

import (
	"math"
	"math/rand"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

// TestQwen3RunAttentionTiledMatchesRowPath checks the amd64 transposed-K
// tiled attention path against the per-row fallback at the qwen3 integration
// layer, and pins worker-count determinism.
func TestQwen3RunAttentionTiledMatchesRowPath(t *testing.T) {
	if !tensor.AttnKTAvailable() {
		t.Skip("transposed-K tiled attention unavailable on this CPU")
	}
	oldTiled, oldMin := qwen3AttnTiled, qwen3AttnTiledMinSeq
	defer func() { qwen3AttnTiled, qwen3AttnTiledMinSeq = oldTiled, oldMin }()
	qwen3AttnTiled, qwen3AttnTiledMinSeq = true, 64

	rng := rand.New(rand.NewSource(5))
	const nHeads, nKV, headDim = 4, 2, 128
	const seq, off = 100, 7
	total := off + seq
	qStride := nHeads * headDim
	kvDim := nKV * headDim
	qb := make([]float32, seq*qStride)
	kb := make([]float32, total*kvDim)
	vb := make([]float32, total*kvDim)
	for i := range qb {
		qb[i] = rng.Float32()*2 - 1
	}
	for i := range kb {
		kb[i] = rng.Float32()*2 - 1
	}
	for i := range vb {
		vb[i] = rng.Float32()*2 - 1
	}
	want := make([]float32, seq*qStride)
	qwen3CausalAttention(want, qb, kb, vb, make([]float32, total), seq, off, nHeads, nKV, headDim, 1)

	run := func(mw int) []float32 {
		s := &qwen3Scratch{scores: make([]float32, total)}
		got := make([]float32, seq*qStride)
		qwen3RunAttention(s, got, qb, kb, vb, seq, off, nHeads, nKV, headDim, mw)
		return got
	}
	got1, got4 := run(1), run(4)
	var dot, na, nb float64
	for i := range want {
		if math.Float32bits(got1[i]) != math.Float32bits(got4[i]) {
			t.Fatalf("workers=1/4 differ at %d: %v vs %v", i, got1[i], got4[i])
		}
		a, b := float64(got1[i]), float64(want[i])
		dot += a * b
		na += a * a
		nb += b * b
	}
	cos := dot / (math.Sqrt(na) * math.Sqrt(nb))
	if cos < 0.999999 {
		t.Fatalf("cos %.8f < 0.999999", cos)
	}
	t.Logf("cos=%.9f", cos)
}
