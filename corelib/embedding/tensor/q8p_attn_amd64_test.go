//go:build amd64

package tensor

import (
	"math/rand"
	"testing"
)

// TestAttnCausalTiledKVQ8MatchesSeparate compares the fused quantized epilogue
// against AttnCausalTiledKV followed by the whole-matrix two-pass quantizer:
// the two activation terms must be bit-identical for every shape, prefix
// offset and worker count.
func TestAttnCausalTiledKVQ8MatchesSeparate(t *testing.T) {
	if !AttnKTAvailable() || !AttnQ8TwoPassAvailable() {
		t.Skip("AVX-512 tiled attention or fused quantizer unavailable on this CPU")
	}
	rng := rand.New(rand.NewSource(23))
	cases := []struct {
		nHeads, nKV, seq, off int
	}{
		{4, 2, 1, 0},
		{4, 2, 3, 5},
		{4, 2, 17, 9},
		{4, 2, 64, 0},
		{4, 2, 65, 12},
		{2, 2, 130, 37},
		{4, 1, 71, 3},
		{16, 8, 70, 5},
	}
	const headDim = 128
	for _, c := range cases {
		total := c.off + c.seq
		qStride := c.nHeads * headDim
		kvDim := c.nKV * headDim
		qb := make([]float32, c.seq*qStride)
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
		out := make([]float32, c.seq*qStride)
		kt := make([]float32, AttnKTScratch(total, c.nKV))
		AttnCausalTiledKV(out, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, 4)
		var w1, w2 Q8Act
		if !QuantizeQ8ActTwoPassParallel(&w1, &w2, out, c.seq, qStride, 1) {
			t.Fatal("reference two-pass quantize refused")
		}
		for _, nw := range []int{1, 4} {
			var g1, g2 Q8Act
			if !PrepQ8ActTwoPass(&g1, &g2, c.seq, qStride) {
				t.Fatal("PrepQ8ActTwoPass refused")
			}
			for i := range kt {
				kt[i] = -12345
			}
			if !AttnCausalTiledKVQ8(&g1, &g2, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, nw) {
				t.Fatalf("shape %+v nw=%d: fused attention refused", c, nw)
			}
			if !equalI8(g1.Q, w1.Q) || !equalI8(g2.Q, w2.Q) ||
				!equalF32(g1.S, w1.S) || !equalF32(g2.S, w2.S) ||
				!equalI32(g1.C, w1.C) || !equalI32(g2.C, w2.C) {
				t.Fatalf("shape %+v nw=%d: fused bytes differ from separate phases", c, nw)
			}
			if AttnCausalTiledKVQ8(&g1, &g1, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, nw) {
				t.Fatalf("shape %+v nw=%d: aliased destinations accepted", c, nw)
			}
			var x1, x2 Q8Act
			if !PrepQ8ActTwoPass(&x1, &x2, c.seq+1, qStride) {
				t.Fatal("PrepQ8ActTwoPass refused")
			}
			if AttnCausalTiledKVQ8(&x1, &x2, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, nw) {
				t.Fatalf("shape %+v nw=%d: M != seq accepted", c, nw)
			}
		}
	}
}
