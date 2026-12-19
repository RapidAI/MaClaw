//go:build amd64

package tensor

import (
	"math/rand"
	"testing"
)

// BenchmarkQKDotTile4 compares the attention Q·K inner loop shapes at
// headDim=256: 4 independent dots (old gqaHead loop) vs one multiDot4
// (B loaded once). On AVX2-only machines Dot resolves to dot256AVX2.
func BenchmarkQKDotTile4(b *testing.B) {
	const K = 256
	rng := rand.New(rand.NewSource(7))
	q := make([]float32, 4*K)
	kv := make([]float32, 512*K)
	for i := range q {
		q[i] = rng.Float32()*2 - 1
	}
	for i := range kv {
		kv[i] = rng.Float32()*2 - 1
	}
	var d4 [4]float32
	b.Run("old_4x_dot256AVX2", func(b *testing.B) {
		var s float32
		for i := 0; i < b.N; i++ {
			for r := 0; r < 512; r++ {
				for t := 0; t < 4; t++ {
					s += dot256AVX2(&q[t*K], &kv[r*K])
				}
			}
		}
		_ = s
	})
	b.Run("old_4x_dot256AVX512", func(b *testing.B) {
		var s float32
		for i := 0; i < b.N; i++ {
			for r := 0; r < 512; r++ {
				for t := 0; t < 4; t++ {
					s += dot256AVX512(&q[t*K], &kv[r*K])
				}
			}
		}
		_ = s
	})
	b.Run("multiDot4", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for r := 0; r < 512; r++ {
				multiDot4(&d4, q, kv[r*K:(r+1)*K], K)
			}
		}
	})
}

