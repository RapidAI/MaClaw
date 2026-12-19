package tensor

import (
	"math"
	"math/rand"
	"testing"
)

func sameQ8ActBytes(t *testing.T, tag string, want, got *Q8Act) {
	t.Helper()
	if want.M != got.M || want.Mpad != got.Mpad || want.K != got.K || want.NB != got.NB || want.X2 != got.X2 {
		t.Fatalf("%s: shape mismatch want %+v got M=%d Mpad=%d K=%d NB=%d X2=%v",
			tag, want, got.M, got.Mpad, got.K, got.NB, got.X2)
	}
	if len(want.Q) != len(got.Q) || len(want.S) != len(got.S) || len(want.C) != len(got.C) {
		t.Fatalf("%s: slice length mismatch", tag)
	}
	for i := range want.Q {
		if want.Q[i] != got.Q[i] {
			t.Fatalf("%s: Q[%d]=%d want %d", tag, i, got.Q[i], want.Q[i])
		}
	}
	for i := range want.S {
		if math.Float32bits(want.S[i]) != math.Float32bits(got.S[i]) || want.C[i] != got.C[i] {
			t.Fatalf("%s: block %d scale/corr mismatch got (%v,%d) want (%v,%d)",
				tag, i, got.S[i], got.C[i], want.S[i], want.C[i])
		}
	}
}

func fuseTestInputs(rng *rand.Rand, M, K int) []float32 {
	a := make([]float32, M*K)
	for i := range a {
		a[i] = rng.Float32()*8 - 4
	}
	// Edge rows: exact zeros, tiny values below the 1e-30 floor, and large values.
	if M >= 4 {
		for k := 0; k < K; k++ {
			a[K+k] = 0
			a[2*K+k] = rng.Float32()*1e-33 - 5e-34
			a[3*K+k] = (rng.Float32()*2 - 1) * 1e9
		}
	}
	return a
}

func TestQuantizeQ8ActTwoPassMatchesSeparate(t *testing.T) {
	if !q8pFuseAvailable() {
		t.Skip("fused two-pass quantizer unavailable")
	}
	rng := rand.New(rand.NewSource(97))
	shapes := []struct{ M, K int }{
		{1, 32}, {2, 64}, {3, 1024}, {5, 1024}, {7, 128}, {8, 128},
		{13, 1024}, {32, 1024}, {17, 3072},
	}
	for _, sh := range shapes {
		a := fuseTestInputs(rng, sh.M, sh.K)
		aorig := append([]float32(nil), a...)
		want1 := QuantizeQ8ActParallel(nil, a, sh.M, sh.K, 1)
		want2 := &Q8Act{}
		if !QuantizeQ8ActResidualParallel(want2, a, want1, 1) {
			t.Fatalf("residual reference unsupported for M=%d K=%d", sh.M, sh.K)
		}
		for _, nw := range []int{1, 4, 12} {
			d1, d2 := &Q8Act{}, &Q8Act{}
			// Dirty capacities so pad-row zeroing and reuse are exercised.
			d1.Q = make([]int8, ((sh.M+3)&^3)*sh.K+64)
			d1.S = make([]float32, ((sh.M+3)&^3)*(sh.K/32)+8)
			d1.C = make([]int32, ((sh.M+3)&^3)*(sh.K/32)+8)
			for i := range d1.Q {
				d1.Q[i] = 7
			}
			for i := range d1.S {
				d1.S[i] = 9
				d1.C[i] = 9
			}
			d2.Q = append([]int8(nil), d1.Q...)
			d2.S = append([]float32(nil), d1.S...)
			d2.C = append([]int32(nil), d1.C...)
			if !QuantizeQ8ActTwoPassParallel(d1, d2, a, sh.M, sh.K, nw) {
				t.Fatalf("fused quantizer rejected M=%d K=%d", sh.M, sh.K)
			}
			sameQ8ActBytes(t, "term1", want1, d1)
			sameQ8ActBytes(t, "term2", want2, d2)
			for i := range a {
				if a[i] != aorig[i] {
					t.Fatalf("input modified at %d", i)
				}
			}
		}
	}
}

func TestRMSNormQuantTwoPassMatchesSeparate(t *testing.T) {
	if !q8pFuseAvailable() {
		t.Skip("fused RMSNorm+quantize kernel unavailable")
	}
	rng := rand.New(rand.NewSource(1234))
	shapes := []struct{ M, K int }{
		{1, 32}, {2, 64}, {3, 1024}, {4, 128}, {5, 1024}, {8, 1024},
		{13, 1024}, {32, 1024}, {9, 3072},
	}
	const eps = float32(1e-6)
	for _, sh := range shapes {
		x := fuseTestInputs(rng, sh.M, sh.K)
		w := make([]float32, sh.K)
		for i := range w {
			w[i] = rng.Float32()*2 - 0.5
		}
		xorig := append([]float32(nil), x...)
		worig := append([]float32(nil), w...)
		normed := make([]float32, sh.M*sh.K)
		RMSNormRows(normed, x, w, sh.M, sh.K, eps)
		want1 := QuantizeQ8ActParallel(nil, normed, sh.M, sh.K, 1)
		want2 := &Q8Act{}
		if !QuantizeQ8ActResidualParallel(want2, normed, want1, 1) {
			t.Fatalf("residual reference unsupported for M=%d K=%d", sh.M, sh.K)
		}
		for _, nw := range []int{1, 4, 12} {
			d1, d2 := &Q8Act{}, &Q8Act{}
			if !RMSNormQuantTwoPass(d1, d2, x, w, sh.M, sh.K, eps, nw) {
				t.Fatalf("fused RMSNorm+quantize rejected M=%d K=%d", sh.M, sh.K)
			}
			sameQ8ActBytes(t, "norm term1", want1, d1)
			sameQ8ActBytes(t, "norm term2", want2, d2)
			for i := range x {
				if x[i] != xorig[i] {
					t.Fatalf("x modified at %d", i)
				}
			}
			for i := range w {
				if w[i] != worig[i] {
					t.Fatalf("weight modified at %d", i)
				}
			}
		}
	}
}

func TestQuantizeQ8ActTwoPassRejectsBadShapes(t *testing.T) {
	d1, d2 := &Q8Act{}, &Q8Act{}
	a := make([]float32, 128)
	if QuantizeQ8ActTwoPassParallel(d1, d2, a, 2, 33, 1) {
		t.Fatal("accepted K not a multiple of 32")
	}
	if QuantizeQ8ActTwoPassParallel(d1, d2, a[:32], 2, 64, 1) {
		t.Fatal("accepted short activation slice")
	}
	if QuantizeQ8ActTwoPassParallel(d1, nil, a, 2, 64, 1) {
		t.Fatal("accepted nil dst2")
	}
	if QuantizeQ8ActTwoPassParallel(d1, d1, a, 2, 64, 1) {
		t.Fatal("accepted aliased destinations")
	}
	if RMSNormQuantTwoPass(d1, d2, a[:32], a[:64], 2, 64, 1e-6, 1) {
		t.Fatal("accepted short x")
	}
	if RMSNormQuantTwoPass(d1, d2, a, a[:32], 2, 64, 1e-6, 1) {
		t.Fatal("accepted short weight")
	}
	if RMSNormQuantTwoPass(d1, d1, a, a[:64], 2, 64, 1e-6, 1) {
		t.Fatal("accepted aliased destinations")
	}
}
