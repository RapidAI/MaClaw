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

// TestAttnQKTailKernelsMatchFullBlock verifies that the 16-key and 32-key QK
// tail kernels produce bit-identical scores to the 64-key kernel for every
// key they cover, across every remainder mod 64 and single/multi-block tiles.
func TestAttnQKTailKernelsMatchFullBlock(t *testing.T) {
	if !AttnKTAvailable() {
		t.Skip("no AVX-512 tiled attention on this CPU")
	}
	rng := rand.New(rand.NewSource(101))
	const headDim = 128
	scale := float32(1.0 / math.Sqrt(float64(headDim)))
	totals := make([]int, 0, 140)
	for total := 1; total <= 130; total++ {
		totals = append(totals, total)
	}
	totals = append(totals, 191, 192, 255, 256, 257, 377)
	for _, total := range totals {
		nPad := (total + 63) &^ 63
		nblk := nPad >> 6
		kt := make([]float32, headDim*nPad)
		for i := range kt {
			kt[i] = rng.Float32()*2 - 1
		}
		q := make([]float32, 4*headDim)
		for i := range q {
			q[i] = rng.Float32()*2 - 1
		}
		ldS := nPad
		full := make([]float32, 4*ldS)
		for i := range full {
			full[i] = 12345
		}
		attnQK4x64AVX512(&full[0], ldS*4, &q[0], &q[headDim], &q[2*headDim], &q[3*headDim], &kt[0], nPad*4, nblk, scale)
		nFull := total >> 6
		rem := total & 63
		if rem == 0 {
			continue
		}
		for _, tail := range []struct {
			name string
			step int
			fn   func(out []float32, s0 int)
		}{
			{"16", 16, func(out []float32, s0 int) {
				attnQK4x16AVX512(&out[s0], ldS*4, &q[0], &q[headDim], &q[2*headDim], &q[3*headDim], &kt[s0], nPad*4, scale)
			}},
			{"32", 32, func(out []float32, s0 int) {
				attnQK4x32AVX512(&out[s0], ldS*4, &q[0], &q[headDim], &q[2*headDim], &q[3*headDim], &kt[s0], nPad*4, scale)
			}},
		} {
			groups := (rem + tail.step - 1) / tail.step
			got := make([]float32, 4*ldS)
			for i := range got {
				got[i] = 12345
			}
			if nFull > 0 {
				attnQK4x64AVX512(&got[0], ldS*4, &q[0], &q[headDim], &q[2*headDim], &q[3*headDim], &kt[0], nPad*4, nFull, scale)
			}
			for g := 0; g < groups; g++ {
				tail.fn(got, nFull<<6+g*tail.step)
			}
			limit := nFull<<6 + groups*tail.step
			for r := 0; r < 4; r++ {
				for s := 0; s < limit; s++ {
					i := r*ldS + s
					if math.Float32bits(got[i]) != math.Float32bits(full[i]) {
						t.Fatalf("total=%d kernel=%s r=%d s=%d: tail %g != full %g", total, tail.name, r, s, got[i], full[i])
					}
				}
			}
		}
	}
}
