//go:build amd64

package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestAttnCausalTiledKVMatchesRowPath compares AttnCausalTiledKV against the
// per-row AttnDots128 + SoftmaxWeightedSum128 path for assorted sequence
// lengths, cached-prefix offsets, head layouts and worker counts.
func TestAttnCausalTiledKVMatchesRowPath(t *testing.T) {
	if !AttnKTAvailable() {
		t.Skip("no AVX-512 tiled attention on this CPU")
	}
	rng := rand.New(rand.NewSource(7))
	cases := []struct {
		nHeads, nKV, seq, off int
	}{
		{4, 2, 1, 0},
		{4, 2, 3, 5},
		{4, 2, 5, 0},
		{4, 2, 17, 9},
		{4, 2, 64, 0},
		{4, 2, 65, 12},
		{2, 2, 130, 37},
		{4, 1, 71, 3},
	}
	const headDim = 128
	for _, c := range cases {
		total := c.off + c.seq
		qStride := c.nHeads * headDim
		kvDim := c.nKV * headDim
		scale := float32(1.0 / math.Sqrt(float64(headDim)))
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
		want := make([]float32, c.seq*qStride)
		group := c.nHeads / c.nKV
		sc := make([]float32, total)
		for h := 0; h < c.nHeads; h++ {
			kOff := (h / group) * headDim
			hOff := h * headDim
			for tt := 0; tt < c.seq; tt++ {
				n := c.off + tt + 1
				AttnDots128(sc[:n], qb[tt*qStride+hOff:tt*qStride+hOff+headDim], kb[kOff:], n, kvDim, scale)
				SoftmaxWeightedSum128(want[tt*qStride+hOff:tt*qStride+hOff+headDim], sc[:n], vb[kOff:], n, kvDim, headDim)
			}
		}
		kt := make([]float32, AttnKTScratch(total, c.nKV))
		got1 := make([]float32, len(want))
		AttnCausalTiledKV(got1, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, 1)
		got4 := make([]float32, len(want))
		for i := range kt {
			kt[i] = -12345
		}
		AttnCausalTiledKV(got4, qb, kb, vb, kt, c.seq, c.off, c.nHeads, c.nKV, 4)
		var dot, na, nb float64
		var maxDiff float64
		for i := range want {
			a, b := float64(got1[i]), float64(want[i])
			dot += a * b
			na += a * a
			nb += b * b
			if d := math.Abs(float64(got1[i] - got4[i])); d > 0 {
				t.Fatalf("shape %+v: workers=1/4 differ by %g at %d", c, d, i)
			}
			if d := math.Abs(a - b); d > maxDiff {
				maxDiff = d
			}
		}
		cos := dot / (math.Sqrt(na) * math.Sqrt(nb))
		if cos < 0.999999 {
			t.Fatalf("shape %+v: cos %.8f < 0.999999 (maxDiff %g)", c, cos, maxDiff)
		}
		if maxDiff > 2e-4 {
			t.Fatalf("shape %+v: maxDiff %g > 2e-4 (cos %.9f)", c, maxDiff, cos)
		}
		t.Logf("shape %+v: cos=%.9f maxDiff=%.2e", c, cos, maxDiff)
	}
}
