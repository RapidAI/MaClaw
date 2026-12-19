package tensor

import (
	"math"
	"testing"
)

func naiveDotF64(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

// TestDotMatchesScalarAcrossLengths pins Dot's per-arch dispatch (NEON on
// arm64, AVX2/AVX512 on amd64, scalar fallback) to the same value over lengths
// that exercise every SIMD chunk and scalar tail.
func TestDotMatchesScalarAcrossLengths(t *testing.T) {
	lengths := []int{1, 2, 3, 4, 5, 7, 8, 15, 16, 17, 31, 32, 33, 64, 127, 128, 129, 255, 256, 257, 511, 512, 1024}
	for _, n := range lengths {
		a := make([]float32, n)
		b := make([]float32, n)
		for i := range a {
			a[i] = float32((i*37)%101-50) * 0.013
			b[i] = float32((i*53)%97-48) * 0.017
		}
		got := float64(Dot(a, b))
		want := naiveDotF64(a, b)
		tol := 2e-4 + 1e-4*math.Abs(want)
		if math.Abs(got-want) > tol {
			t.Fatalf("n=%d: Dot=%v want=%v (diff %v > tol %v)", n, got, want, math.Abs(got-want), tol)
		}
	}
}
