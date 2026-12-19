//go:build amd64

package tensor

import (
	"math"
	"math/rand"
	"testing"
)

func TestRMSNormAVX512MatchesFormula(t *testing.T) {
	if !hasAVX512 {
		t.Skip("AVX-512 unavailable")
	}
	rng := rand.New(rand.NewSource(7))
	dims := []int{16, 64, 128, 256, 768, 1024}
	for _, dim := range dims {
		x0 := make([]float32, dim)
		w := make([]float32, dim)
		for i := range x0 {
			x0[i] = rng.Float32()*4 - 2
			w[i] = 0.5 + rng.Float32()*1.5
		}
		const eps = float32(1e-6)
		// out-of-place
		x := append([]float32(nil), x0...)
		out := make([]float32, dim)
		if !rmsNormAsm(out, x, w, eps) {
			t.Fatalf("dim=%d: asm not selected", dim)
		}
		for i := range out {
			if x[i] != x0[i] {
				t.Fatalf("dim=%d: input modified", dim)
			}
		}
		checkRMS(t, dim, x0, w, out, eps, "out-of-place")
		// in-place
		in := append([]float32(nil), x0...)
		if !rmsNormAsm(in, in, w, eps) {
			t.Fatalf("dim=%d: in-place asm not selected", dim)
		}
		checkRMS(t, dim, x0, w, in, eps, "in-place")
	}
}

func checkRMS(t *testing.T, dim int, x, w, out []float32, eps float32, tag string) {
	t.Helper()
	var ss float64
	for _, v := range x {
		ss += float64(v) * float64(v)
	}
	scale := 1 / math.Sqrt(ss/float64(dim)+float64(eps))
	for i := range out {
		want := float32(float64(x[i]) * scale * float64(w[i]))
		if d := math.Abs(float64(out[i] - want)); d > 1e-4*(1+math.Abs(float64(want))) {
			t.Fatalf("%s dim=%d idx=%d: got %v want %v (diff %g)", tag, dim, i, out[i], want, d)
		}
	}
}

func TestRMSNormRoPESeq128MatchesScalar(t *testing.T) {
	if !hasAVX512 {
		t.Skip("AVX-512 unavailable")
	}
	rng := rand.New(rand.NewSource(13))
	const headDim = 128
	const half = 64
	for _, tc := range []struct {
		seq, nHeads int
	}{{1, 16}, {5, 8}, {17, 16}, {33, 8}} {
		stride := tc.nHeads * headDim
		x0 := make([]float32, tc.seq*stride)
		for i := range x0 {
			x0[i] = rng.Float32()*4 - 2
		}
		w := make([]float32, headDim)
		w2 := make([]float32, headDim)
		for i := range w {
			w[i] = 0.5 + rng.Float32()
			w2[i] = 0.5 + rng.Float32()
		}
		cosT := make([]float32, tc.seq*half)
		sinT := make([]float32, tc.seq*half)
		for i := range cosT {
			ang := rng.Float64() * 6.283
			cosT[i] = float32(math.Cos(ang))
			sinT[i] = float32(math.Sin(ang))
		}
		const eps = float32(1e-6)
		x := append([]float32(nil), x0...)
		if !rmsNormRopeSeq128AVX512(x, w, cosT, sinT, tc.seq, tc.nHeads, eps) {
			t.Fatalf("fused kernel not selected")
		}
		// reference without the fused fast path
		ref := append([]float32(nil), x0...)
		for s := 0; s < tc.seq; s++ {
			base := s * stride
			var ss float64
			for h := 0; h < tc.nHeads; h++ {
				off := base + h*headDim
				for i := 0; i < headDim; i++ {
					ss += float64(ref[off+i]) * float64(ref[off+i])
				}
			}
			// per-head normalization uses each head's own RMS; recompute properly below
			_ = ss
			for h := 0; h < tc.nHeads; h++ {
				off := base + h*headDim
				var hss float64
				for i := 0; i < headDim; i++ {
					hss += float64(ref[off+i]) * float64(ref[off+i])
				}
				scale := 1 / math.Sqrt(hss/headDim+float64(eps))
				var tmp [headDim]float64
				for i := 0; i < headDim; i++ {
					tmp[i] = float64(ref[off+i]) * scale * float64(w[i])
				}
				for i := 0; i < half; i++ {
					c := float64(cosT[s*half+i])
					sn := float64(sinT[s*half+i])
					ref[off+i] = float32(tmp[i]*c - tmp[i+half]*sn)
					ref[off+i+half] = float32(tmp[i]*sn + tmp[i+half]*c)
				}
			}
		}
		for i := range x {
			if d := math.Abs(float64(x[i] - ref[i])); d > 1e-4*(1+math.Abs(float64(ref[i]))) {
				t.Fatalf("seq=%d nHeads=%d idx=%d: got %v want %v (diff %g)", tc.seq, tc.nHeads, i, x[i], ref[i], d)
			}
		}
		_ = w2
	}
}
