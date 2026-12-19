//go:build arm64

package tensor

import (
	"fmt"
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
		// Row 0 and row 4 are different dot products: each must match its own
		// reluZero(d + bias) result.
		want0 := reluZero(d0[0] + bn[0])
		want4 := reluZero(d1[0] + bn[0])
		compareFusedBits(t, "relu-nan", K, N, 0, 0, got, ref)
		if !sameBits(got[0], want0) || !sameBits(got[4*N], want4) {
			t.Fatalf("ReLU NaN mismatch: row0 %x want %x, row4 %x want %x",
				math.Float32bits(got[0]), math.Float32bits(want0),
				math.Float32bits(got[4*N]), math.Float32bits(want4))
		}
		// A negative pre-ReLU value collapses to +0, never -0.
		if pre := d0[2] + bn[2]; pre < 0 && math.Float32bits(got[2]) != 0 {
			t.Fatalf("negative ReLU produced %x (pre=%g)", math.Float32bits(got[2]), pre)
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

// TestMultiDot8TripleGroupNEON_BitExact pins the multi-triple NEON kernel to
// nTrip consecutive multiDot8TripleB + storeTriple4* calls bit-for-bit,
// including strided row addresses and untouched neighbouring output elements.
func TestMultiDot8TripleGroupNEON_BitExact(t *testing.T) {
	const M = 16
	for _, K := range []int{8, 16, 64, 512, 2048} {
		for _, N := range []int{64, 512, 1536, 2048} {
			for _, m := range []int{0, 8} {
				for _, n := range []int{0, 3, N - 9} {
					for _, nTrip := range []int{1, 2, 3} {
						cols := 3 * nTrip
						out, a, _, _, _, _ := tripleFusedTestData(M, N, K, m*N+n+nTrip*K)
						panel := make([]float32, cols*K)
						for i := range panel {
							panel[i] = float32(math.Cos(float64(i*5+nTrip+K)*0.031)) * 0.85
						}
						bias := make([]float32, N)
						for i := range bias {
							bias[i] = float32(math.Sin(float64(i+nTrip)*0.23)) * 0.75
						}
						modes := []struct {
							name  string
							mode  int
							store func(out []float32, m, n, N int, d *[12]float32, bn0, bn1, bn2 float32)
						}{
							{"plain", tripleStorePlain, storeTriple4Plain},
							{"relu", tripleStoreReLU, storeTriple4ReLU},
							{"accum", tripleStoreAccum, storeTriple4Accum},
						}
						for _, md := range modes {
							ref := append([]float32(nil), out...)
							for j := 0; j < nTrip; j++ {
								var d0, d1 [12]float32
								b0 := panel[3*j*K : (3*j+1)*K]
								b1 := panel[(3*j+1)*K : (3*j+2)*K]
								b2 := panel[(3*j+2)*K : (3*j+3)*K]
								multiDot8TripleB(&d0, &d1, a, b0, b1, b2, K)
								nn := n + 3*j
								md.store(ref, m, nn, N, &d0, bias[nn], bias[nn+1], bias[nn+2])
								md.store(ref, m+4, nn, N, &d1, bias[nn], bias[nn+1], bias[nn+2])
							}
							got := append([]float32(nil), out...)
							if !multiDot8TripleGroup(got, a, panel, bias, m, n, N, K, nTrip, md.mode) {
								t.Fatalf("%s declined K=%d N=%d m=%d n=%d nTrip=%d", md.name, K, N, m, n, nTrip)
							}
							compareFusedBits(t, fmt.Sprintf("%s/nTrip=%d", md.name, nTrip), K, N, m, n, got, ref)
						}
					}
				}
			}
		}
	}
}

func TestMultiDot8TripleGroupNEON_Guards(t *testing.T) {
	const K, N = 16, 32
	a := make([]float32, 8*K)
	panel := make([]float32, 9*K)
	bias := make([]float32, N)
	out := make([]float32, 16*N)
	cases := []struct {
		name                string
		out, a, panel, bias []float32
		m, n, N, K, nTrip   int
	}{
		{"K<8", out, a, panel, bias, 0, 0, N, 4, 1},
		{"K%8!=0", out, a, panel, bias, 0, 0, N, 12, 1},
		{"nTrip 0", out, a, panel, bias, 0, 0, N, K, 0},
		{"nTrip<0", out, a, panel, bias, 0, 0, N, K, -1},
		{"short a", out, a[:8*K-1], panel, bias, 0, 0, N, K, 1},
		{"short panel", out, a, panel[:3*K-1], bias, 0, 0, N, K, 1},
		{"short panel 3 trips", out, a, panel[:8*K], bias, 0, 0, N, K, 3},
		{"short bias", out, a, panel, bias[:N-1], 0, N - 3, N, K, 1},
		{"n+cols>N", out, a, panel, bias, 0, N - 8, N, K, 3},
		{"negative n", out, a, panel, bias, 0, -1, N, K, 1},
		{"short out", out[:15*N], a, panel, bias, 8, 0, N, K, 1},
	}
	for _, c := range cases {
		if multiDot8TripleGroup(c.out, c.a, c.panel, c.bias, c.m, c.n, c.N, c.K, c.nTrip, tripleStorePlain) {
			t.Fatalf("%s: accepted", c.name)
		}
	}
	if !multiDot8TripleGroup(out, a, panel, bias, 8, 3, N, K, 3, tripleStorePlain) {
		t.Fatal("rejected valid shape")
	}
}
