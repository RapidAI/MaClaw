package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestMatMulQ8PMultiTwoSiluMatchesSeparate pins the fused FFN block (gate/up
// GEMM + SiLU + two-pass quantize) bit for bit against MatMulQ8PMultiTwo
// followed by SiLUMulQuantTwoPass, across row tails, panel counts, worker
// counts, and pre-dirtied destination buffers (padding rows must be cleared).
func TestMatMulQ8PMultiTwoSiluMatchesSeparate(t *testing.T) {
	if !q8pFFNAvailable() {
		t.Skip("fused FFN path unavailable")
	}
	rng := rand.New(rand.NewSource(97))
	sameAct := func(tag string, want, got *Q8Act) {
		t.Helper()
		if want.M != got.M || want.Mpad != got.Mpad || want.K != got.K || want.NB != got.NB || want.X2 != got.X2 {
			t.Fatalf("%s: shape mismatch want M=%d Mpad=%d K=%d NB=%d X2=%v got M=%d Mpad=%d K=%d NB=%d X2=%v",
				tag, want.M, want.Mpad, want.K, want.NB, want.X2, got.M, got.Mpad, got.K, got.NB, got.X2)
		}
		if len(got.Q) != len(want.Q) || len(got.S) != len(want.S) || len(got.C) != len(want.C) {
			t.Fatalf("%s: slice length mismatch", tag)
		}
		for i := range want.Q {
			if want.Q[i] != got.Q[i] {
				t.Fatalf("%s: Q[%d]=%d want %d", tag, i, got.Q[i], want.Q[i])
			}
		}
		for i := range want.S {
			if math.Float32bits(want.S[i]) != math.Float32bits(got.S[i]) || want.C[i] != got.C[i] {
				t.Fatalf("%s: block %d scale/correction mismatch", tag, i)
			}
		}
	}
	shapes := []struct{ M, N, K int }{
		{1, 64, 64}, {2, 64, 64}, {3, 64, 64}, {4, 64, 64},
		{5, 64, 64}, {7, 64, 64}, {8, 64, 64}, {13, 128, 64},
		{26, 96, 128}, {9, 256, 1024}, {26, 3072, 1024},
	}
	for _, sh := range shapes {
		M, N, K := sh.M, sh.N, sh.K
		wg := PackQ8P(q8pRandWeights(rng, N, K))
		wu := PackQ8P(q8pRandWeights(rng, N, K))
		x := make([]float32, M*K)
		for i := range x {
			x[i] = float32(rng.NormFloat64())
		}
		var a1, a2 Q8Act
		if !QuantizeQ8ActTwoPassParallel(&a1, &a2, x, M, K, 1) {
			t.Fatal("two-pass quantizer unavailable")
		}
		a1copy := append([]int8(nil), a1.Q...)
		a2copy := append([]int8(nil), a2.Q...)
		gate := make([]float32, M*N)
		up := make([]float32, M*N)
		MatMulQ8PMultiTwo([][]float32{gate, up}, &a1, &a2, []*Q8Packed{wg, wu}, 1)
		want1, want2 := &Q8Act{}, &Q8Act{}
		if !SiLUMulQuantTwoPass(want1, want2, gate, up, M, N, 1, true) {
			t.Fatal("SiLUMulQuantTwoPass unavailable")
		}
		for _, nw := range []int{1, 4, 12} {
			if N == 3072 && nw == 4 {
				continue
			}
			nb := N / 32
			d1 := &Q8Act{Q: make([]int8, (M+7)*N), S: make([]float32, (M+7)*nb), C: make([]int32, (M+7)*nb)}
			d2 := &Q8Act{Q: make([]int8, (M+7)*N), S: make([]float32, (M+7)*nb), C: make([]int32, (M+7)*nb)}
			for i := range d1.Q {
				d1.Q[i] = 0x5a
				d2.Q[i] = -7
			}
			for i := range d1.S {
				d1.S[i], d2.S[i] = 3, -3
				d1.C[i], d2.C[i] = 11, -11
			}
			if !MatMulQ8PMultiTwoSilu(d1, d2, &a1, &a2, wg, wu, nw) {
				t.Fatalf("fused path rejected M=%d N=%d K=%d nw=%d", M, N, K, nw)
			}
			sameAct("fused1", want1, d1)
			sameAct("fused2", want2, d2)
			for i := range a1.Q {
				if a1.Q[i] != a1copy[i] || a2.Q[i] != a2copy[i] {
					t.Fatalf("M=%d N=%d K=%d nw=%d: input activations modified at %d", M, N, K, nw, i)
				}
			}
		}
	}
}

func TestMatMulQ8PMultiTwoSiluRejectsBadShapes(t *testing.T) {
	if !q8pFFNAvailable() {
		t.Skip("fused FFN path unavailable")
	}
	rng := rand.New(rand.NewSource(5))
	wg := PackQ8P(q8pRandWeights(rng, 64, 64))
	wu := PackQ8P(q8pRandWeights(rng, 96, 64))
	var a1, a2 Q8Act
	x := make([]float32, 4*64)
	if !QuantizeQ8ActTwoPassParallel(&a1, &a2, x, 4, 64, 1) {
		t.Fatal("two-pass quantizer unavailable")
	}
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &a1, &a2, wg, wu, 1) {
		t.Fatal("mismatched N accepted")
	}
	if MatMulQ8PMultiTwoSilu(nil, &Q8Act{}, &a1, &a2, wg, wg, 1) {
		t.Fatal("nil dst accepted")
	}
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &a1, nil, wg, wg, 1) {
		t.Fatal("nil act2 accepted")
	}
	// Valid shapes (N=64, K=64) with aliased or mis-sized arguments.
	same := &Q8Act{}
	if MatMulQ8PMultiTwoSilu(same, same, &a1, &a2, wg, wg, 1) {
		t.Fatal("aliased destinations accepted")
	}
	if MatMulQ8PMultiTwoSilu(&a1, &Q8Act{}, &a1, &a2, wg, wg, 1) {
		t.Fatal("destination aliasing the source activation accepted")
	}
	badRows := a2
	badRows.M = 3
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &a1, &badRows, wg, wg, 1) {
		t.Fatal("mismatched act2 rows accepted")
	}
	shortA := a1
	shortA.Q = a1.Q[:len(a1.Q)-1]
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &shortA, &a2, wg, wg, 1) {
		t.Fatal("truncated activation slice accepted")
	}
	badK := *wg
	badK.K = 96
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &a1, &a2, &badK, wg, 1) {
		t.Fatal("gate K mismatch accepted")
	}
	badK = *wg
	badK.K = 96
	if MatMulQ8PMultiTwoSilu(&Q8Act{}, &Q8Act{}, &a1, &a2, wg, &badK, 1) {
		t.Fatal("up K mismatch accepted")
	}
}
