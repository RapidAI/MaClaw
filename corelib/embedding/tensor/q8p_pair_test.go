package tensor

import (
	"math/rand"
	"testing"
)

// TestQ8PTwoMatchesSplitCalls: finishing both terms inside one 32-column
// panel must match two full MatMulQ8P calls, bit for bit, including a
// partial row tile and a parallel dispatch.
func TestQ8PTwoMatchesSplitCalls(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(3))
	for _, nk := range [][2]int{{64, 64}, {2048, 1024}, {1024, 3072}} {
		N, K := nk[0], nk[1]
		w := PackQ8P(q8pRandWeights(rng, N, K))
		for _, M := range []int{1, 2, 5, 6, 7, 32} {
			if M*K > 8*1024*1024 {
				continue
			}
			a1 := randF32(rng, M*K, 1)
			a2 := randF32(rng, M*K, 0.04)
			act1 := QuantizeQ8Act(nil, a1, M, K)
			act2 := QuantizeQ8Act(nil, a2, M, K)
			for _, workers := range []int{1, 4} {
				for _, accum := range []bool{false, true} {
					seed := randF32(rng, M*N, 0.1)
					got := append([]float32(nil), seed...)
					want := append([]float32(nil), seed...)
					MatMulQ8P(want, act1, w, accum, workers)
					MatMulQ8P(want, act2, w, true, workers)
					MatMulQ8PTwo(got, act1, act2, w, accum, workers)
					for i := range want {
						if got[i] != want[i] {
							t.Fatalf("M=%d N=%d K=%d W=%d accum=%v [%d]: got %v want %v", M, N, K, workers, accum, i, got[i], want[i])
						}
					}
				}
			}
		}
	}
}

// TestQ8PMultiTwoMatchesSplitCalls: Q/K/V in one dispatch must match
// MatMulQ8PTwo on each matrix.
func TestQ8PMultiTwoMatchesSplitCalls(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(5))
	const M, K = 13, 1024
	ns := []int{2048, 1024, 1024}
	ws := make([]*Q8Packed, len(ns))
	for i, N := range ns {
		ws[i] = PackQ8P(q8pRandWeights(rng, N, K))
	}
	act1 := QuantizeQ8Act(nil, randF32(rng, M*K, 1), M, K)
	act2 := QuantizeQ8Act(nil, randF32(rng, M*K, 0.04), M, K)
	got := make([][]float32, len(ns))
	want := make([][]float32, len(ns))
	for i, N := range ns {
		got[i] = make([]float32, M*N)
		want[i] = make([]float32, M*N)
		MatMulQ8PTwo(want[i], act1, act2, ws[i], false, 4)
	}
	MatMulQ8PMultiTwo(got, act1, act2, ws, 4)
	for i := range ns {
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Fatalf("matrix %d [%d]: got %v want %v", i, j, got[i][j], want[i][j])
			}
		}
	}
}

func TestQ8PTailTileMatchesFull(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(9))
	for _, spec := range []struct{ N, K, M, m0, p int }{
		{64, 64, 8, 0, 0},
		{64, 64, 8, 4, 1},
		{128, 1024, 8, 0, 2},
		{128, 3072, 8, 4, 0},
	} {
		w := PackQ8P(q8pRandWeights(rng, spec.N, spec.K))
		act := QuantizeQ8Act(nil, randF32(rng, spec.M*spec.K, 1), spec.M, spec.K)
		var full [128]float32
		q8pTile(&full, act, w, spec.m0, spec.p, 4)
		for _, rows := range []int{1, 2, 3} {
			var tail [128]float32
			q8pTile(&tail, act, w, spec.m0, spec.p, rows)
			n := rows * 32
			for i := 0; i < n; i++ {
				if tail[i] != full[i] {
					t.Fatalf("N=%d K=%d m0=%d p=%d rows=%d [%d]: got %v want %v", spec.N, spec.K, spec.m0, spec.p, rows, i, tail[i], full[i])
				}
			}
		}
	}
}

func TestQ8PAdd32MatchesScalar(t *testing.T) {
	baseDst := make([]float32, 80)
	baseSrc := make([]float32, 80)
	for i := range baseDst {
		baseDst[i] = float32(i)*0.25 - 8
		baseSrc[i] = float32(40-i) * -0.5
	}
	for _, off := range []int{0, 1, 3, 7} {
		dst := make([]float32, 32)
		copy(dst, baseDst[off:off+32])
		src := baseSrc[off : off+32]
		want := make([]float32, 32)
		for i := range want {
			want[i] = dst[i] + src[i]
		}
		// Shift the live row so the pointer is not 16-byte aligned.
		buf := make([]float32, 33)
		copy(buf[1:], dst)
		row := buf[1:33]
		q8pAdd32(row, src)
		for i := range want {
			if row[i] != want[i] {
				t.Fatalf("off %d [%d]: got %v want %v", off, i, row[i], want[i])
			}
		}
	}
}

func randF32(rng *rand.Rand, n int, scale float64) []float32 {
	a := make([]float32, n)
	for i := range a {
		a[i] = float32(rng.NormFloat64() * scale)
	}
	return a
}
