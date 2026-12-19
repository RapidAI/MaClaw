//go:build arm64

package tensor

import (
	"math"
	"testing"
)

func tripleFusedTestData(M, N, K, seed int) (out, a, b0, b1, b2 []float32, bn [3]float32) {
	out = make([]float32, M*N)
	for i := range out {
		out[i] = float32(math.Sin(float64(i+seed)*0.017))*2.5 + float32((i%13)-6)*0.125
	}
	a = make([]float32, 8*K)
	for i := range a {
		a[i] = float32(math.Sin(float64(i+seed)*0.13))*1.7 + float32(i%7)*0.11
	}
	mk := func(j int) []float32 {
		b := make([]float32, K)
		for i := range b {
			b[i] = float32(math.Cos(float64(i*3+j+seed)*0.07)) * 0.9
		}
		return b
	}
	b0, b1, b2 = mk(0), mk(1), mk(2)
	bn = [3]float32{0.25, -0.5, 0.125}
	return
}

func compareFusedBits(t *testing.T, tag string, K, N, m, n int, got, ref []float32) {
	t.Helper()
	for i := range ref {
		if !sameBits(got[i], ref[i]) {
			t.Fatalf("%s K=%d N=%d m=%d n=%d idx %d: got %x (%g) want %x (%g)",
				tag, K, N, m, n, i, math.Float32bits(got[i]), got[i], math.Float32bits(ref[i]), ref[i])
		}
	}
}

// TestMultiDot8TripleFusedNEON_BitExact pins the fused arm64 GEMM epilogue
// (multiDot8TripleStoreNEON through multiDot8TriplePlain/ReLU/Accum) to
// multiDot8TripleB + storeTriple4Plain/ReLU/Accum bit-for-bit, including the
// strided row addresses and untouched neighbouring output elements.
func TestMultiDot8TripleFusedNEON_BitExact(t *testing.T) {
	const M = 16
	for _, K := range []int{8, 16, 64, 512, 2048} {
		for _, N := range []int{64, 512, 1536, 2048} {
			for _, m := range []int{0, 8} {
				for _, n := range []int{0, 3, N - 3} {
					out, a, b0, b1, b2, bn := tripleFusedTestData(M, N, K, m*N+n+K)
					var d0, d1 [12]float32
					multiDot8TripleB(&d0, &d1, a, b0, b1, b2, K)

					ref := append([]float32(nil), out...)
					storeTriple4Plain(ref, m, n, N, &d0, bn[0], bn[1], bn[2])
					storeTriple4Plain(ref, m+4, n, N, &d1, bn[0], bn[1], bn[2])
					got := append([]float32(nil), out...)
					if !multiDot8TriplePlain(got, a, b0, b1, b2, m, n, N, K, bn[0], bn[1], bn[2]) {
						t.Fatalf("plain declined K=%d N=%d m=%d n=%d", K, N, m, n)
					}
					compareFusedBits(t, "plain", K, N, m, n, got, ref)

					ref = append([]float32(nil), out...)
					storeTriple4ReLU(ref, m, n, N, &d0, bn[0], bn[1], bn[2])
					storeTriple4ReLU(ref, m+4, n, N, &d1, bn[0], bn[1], bn[2])
					got = append([]float32(nil), out...)
					if !multiDot8TripleReLU(got, a, b0, b1, b2, m, n, N, K, bn[0], bn[1], bn[2]) {
						t.Fatalf("relu declined K=%d N=%d m=%d n=%d", K, N, m, n)
					}
					compareFusedBits(t, "relu", K, N, m, n, got, ref)

					ref = append([]float32(nil), out...)
					storeTriple4Accum(ref, m, n, N, &d0, bn[0], bn[1], bn[2])
					storeTriple4Accum(ref, m+4, n, N, &d1, bn[0], bn[1], bn[2])
					got = append([]float32(nil), out...)
					if !multiDot8TripleAccum(got, a, b0, b1, b2, m, n, N, K, bn[0], bn[1], bn[2]) {
						t.Fatalf("accum declined K=%d N=%d m=%d n=%d", K, N, m, n)
					}
					compareFusedBits(t, "accum", K, N, m, n, got, ref)
				}
			}
		}
	}
}

// TestMultiDot8TripleFusedNEON_ReLUNaN pins the fused ReLU epilogue to the Go
// reluZero(max(v, 0)) semantics: NaN propagates through d+bias, negative
// values collapse to +0 (never -0), and infinite inputs survive.
func TestMultiDot8TripleFusedNEON_ReLUNaN(t *testing.T) {
	const K, N, M = 64, 32, 8
	baseOut, a, b0, b1, b2, _ := tripleFusedTestData(M, N, K, 7)
	for _, bn := range [][3]float32{
		{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))},
		{0, float32(math.NaN()), -1e30},
		{-1e30, 1e-30, float32(math.Copysign(0, -1))},
	} {
		var d0, d1 [12]float32
		multiDot8TripleB(&d0, &d1, a, b0, b1, b2, K)
		ref := append([]float32(nil), baseOut...)
		storeTriple4ReLU(ref, 0, 0, N, &d0, bn[0], bn[1], bn[2])
		storeTriple4ReLU(ref, 4, 0, N, &d1, bn[0], bn[1], bn[2])
		got := append([]float32(nil), baseOut...)
		if !multiDot8TripleReLU(got, a, b0, b1, b2, 0, 0, N, K, bn[0], bn[1], bn[2]) {
			t.Fatal("relu declined")
		}
		want := reluZero(d0[0] + bn[0])
		compareFusedBits(t, "relu-nan", K, N, 0, 0, got, ref)
		if !sameBits(got[0], want) || !sameBits(got[4*N], want) {
			t.Fatalf("ReLU NaN mismatch: got=%x/%x want=%x", math.Float32bits(got[0]), math.Float32bits(got[4*N]), math.Float32bits(want))
		}
		if math.Float32bits(got[2]) != 0 {
			t.Fatalf("negative ReLU produced -0 or non-zero: %x", math.Float32bits(got[2]))
		}
	}
}

func TestMultiDot8TripleFusedNEON_Guards(t *testing.T) {
	const K, N = 16, 16
	a := make([]float32, 8*K)
	b := make([]float32, K)
	out := make([]float32, 16*N)
	cases := []struct {
		name       string
		out        []float32
		a          []float32
		b          []float32
		m, n, N, K int
	}{
		{"K<8", out, a, b, 0, 0, N, 4},
		{"K%8!=0", out, a, b, 0, 0, N, 12},
		{"short a", out, a[:8*K-1], b, 0, 0, N, K},
		{"short b", out, a, b[:K-1], 0, 0, N, K},
		{"n+3>N", out, a, b, 0, N - 2, N, K},
		{"short out", out[:15*N], a, b, 8, 0, N, K},
		{"negative n", out, a, b, 0, -1, N, K},
	}
	for _, c := range cases {
		if multiDot8TriplePlain(c.out, c.a, c.b, c.b, c.b, c.m, c.n, c.N, c.K, 0, 0, 0) {
			t.Fatalf("%s: accepted", c.name)
		}
		if multiDot8TripleReLU(c.out, c.a, c.b, c.b, c.b, c.m, c.n, c.N, c.K, 0, 0, 0) {
			t.Fatalf("%s: relu accepted", c.name)
		}
		if multiDot8TripleAccum(c.out, c.a, c.b, c.b, c.b, c.m, c.n, c.N, c.K, 0, 0, 0) {
			t.Fatalf("%s: accum accepted", c.name)
		}
	}
	if !multiDot8TriplePlain(out, a, b, b, b, 8, 0, N, K, 0, 0, 0) {
		t.Fatal("rejected valid shape")
	}
}
