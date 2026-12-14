package tensor

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
)

// Qwen3-Embedding-0.6B GEMM shapes: Q, O, gate/up, down.
func qwen3Q8PShapes() [][2]int {
	return [][2]int{
		{2048, 1024}, // Q
		{1024, 2048}, // O
		{3072, 1024}, // gate / up
		{1024, 3072}, // down
	}
}

// BenchmarkQ8PQwenTwo compares two full passes over the matrix with both
// terms finished inside each 32-column panel. split is the old schedule.
func BenchmarkQ8PQwenTwo(b *testing.B) {
	if !Q8PAvailable() {
		b.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(1))
	for _, nk := range qwen3Q8PShapes() {
		N, K := nk[0], nk[1]
		w := PackQ8P(q8pRandWeights(rng, N, K))
		for _, M := range []int{8, 32} {
			act := QuantizeQ8Act(nil, randF32(rng, M*K, 1), M, K)
			act2 := QuantizeQ8Act(nil, randF32(rng, M*K, 0.04), M, K)
			out := make([]float32, M*N)
			for _, workers := range []int{1, 4} {
				b.Run(fmt.Sprintf("split_M%d_N%d_K%d_W%d", M, N, K, workers), func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						MatMulQ8P(out, act, w, false, workers)
						MatMulQ8P(out, act2, w, true, workers)
					}
				})
				b.Run(fmt.Sprintf("panel_M%d_N%d_K%d_W%d", M, N, K, workers), func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						MatMulQ8PTwo(out, act, act2, w, false, workers)
					}
				})
			}
		}
	}
}

// BenchmarkQ8PQKVTwo is the Q/K/V pair the two-pass forward actually runs:
// three matrices, one shared activation, four workers.
func BenchmarkQ8PQKVTwo(b *testing.B) {
	if !Q8PAvailable() {
		b.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(2))
	const M, K = 32, 1024
	ns := []int{2048, 1024, 1024}
	ws := make([]*Q8Packed, len(ns))
	outs := make([][]float32, len(ns))
	for i, N := range ns {
		ws[i] = PackQ8P(q8pRandWeights(rng, N, K))
		outs[i] = make([]float32, M*N)
	}
	act := QuantizeQ8Act(nil, randF32(rng, M*K, 1), M, K)
	act2 := QuantizeQ8Act(nil, randF32(rng, M*K, 0.04), M, K)
	b.Run("split", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for j := range ws {
				MatMulQ8P(outs[j], act, ws[j], false, 4)
				MatMulQ8P(outs[j], act2, ws[j], true, 4)
			}
		}
	})
	b.Run("panel", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			MatMulQ8PMultiTwo(outs, act, act2, ws, 4)
		}
	})
}

// BenchmarkQ8PGUTwo is gate+up the way the two-pass forward runs them.
func BenchmarkQ8PGUTwo(b *testing.B) {
	if !Q8PAvailable() {
		b.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(4))
	const M, K, N = 32, 1024, 3072
	ws := []*Q8Packed{
		PackQ8P(q8pRandWeights(rng, N, K)),
		PackQ8P(q8pRandWeights(rng, N, K)),
	}
	outs := [][]float32{make([]float32, M*N), make([]float32, M*N)}
	act := QuantizeQ8Act(nil, randF32(rng, M*K, 1), M, K)
	act2 := QuantizeQ8Act(nil, randF32(rng, M*K, 0.04), M, K)
	b.Run("split", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for j := range ws {
				MatMulQ8P(outs[j], act, ws[j], false, 4)
				MatMulQ8P(outs[j], act2, ws[j], true, 4)
			}
		}
	})
	b.Run("panel", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			MatMulQ8PMultiTwo(outs, act, act2, ws, 4)
		}
	})
}

func BenchmarkAttnDots128(b *testing.B) {
	rng := rand.New(rand.NewSource(1))
	scale := float32(1 / math.Sqrt(128))
	for _, n := range []int{26, 128, 339} {
		const stride = 1024
		q := randF32(rng, 128, 1)
		k := randF32(rng, (n-1)*stride+128, 1)
		out := make([]float32, n)
		b.Run(fmt.Sprintf("asm_n%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				AttnDots128(out, q, k, n, stride, scale)
			}
		})
		b.Run(fmt.Sprintf("go_n%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				for s := 0; s < n; s++ {
					out[s] = Dot(q, k[s*stride:s*stride+128]) * scale
				}
			}
		})
	}
}

func BenchmarkQ8PAdd32(b *testing.B) {
	dst := make([]float32, 64)
	src := make([]float32, 64)
	for i := range src {
		src[i] = float32(i) * 0.01
		dst[i] = float32(i)
	}
	d := dst[1:33]
	s := src[1:33]
	b.Run("vec", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			q8pAdd32(d, s)
		}
	})
	b.Run("scalar", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for j := 0; j < 32; j++ {
				d[j] += s[j]
			}
		}
	})
}

func BenchmarkQ8ResidualQuant(b *testing.B) {
	if !Q8PAvailable() {
		b.Skip("no Q8P asm")
	}
	rng := rand.New(rand.NewSource(1))
	for _, K := range []int{1024, 3072} {
		const M = 32
		a := randF32(rng, M*K, 1)
		src := QuantizeQ8Act(nil, a, M, K)
		resid := make([]float32, M*K)
		dst := &Q8Act{}
		b.Run(fmt.Sprintf("two_K%d", K), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				Q8ActResidual(resid, a, src)
				QuantizeQ8Act(dst, resid, M, K)
			}
		})
		b.Run(fmt.Sprintf("fused_K%d", K), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if !QuantizeQ8ActResidual(dst, a, src) {
					b.Fatal("fused residual unavailable")
				}
			}
		})
	}
}

func BenchmarkQ8PQwen(b *testing.B) {
	if !Q8PAvailable() {
		b.Skip("no Q8P asm")
	}
	b.Logf("isa=%s", Q8PISAName())
	rng := rand.New(rand.NewSource(1))
	for _, nk := range qwen3Q8PShapes() {
		N, K := nk[0], nk[1]
		w := PackQ8P(q8pRandWeights(rng, N, K))
		for _, M := range []int{1, 8, 32, 128} {
			a := make([]float32, M*K)
			for i := range a {
				a[i] = float32(rng.NormFloat64())
			}
			out := make([]float32, M*N)
			act := QuantizeQ8Act(nil, a, M, K)
			b.Run(fmt.Sprintf("M%d_N%d_K%d", M, N, K), func(b *testing.B) {
				b.ReportAllocs()
				// Weight bytes dominate; SetBytes makes the ISA comparison readable.
				b.SetBytes(int64(N*K + M*K))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					MatMulQ8P(out, act, w, false, 1)
				}
			})
		}
	}
}
