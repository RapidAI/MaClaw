//go:build amd64

package tensor

import (
	"math"
	"testing"
)

// TestQ8ReLUKeepsNaN pins the ReLU epilogue of every AVX-512 FFN-up kernel to
// the Go reference `if v < 0 { v = 0 }`: NaN stays NaN and -0 stays -0. The
// kernels used VMAXSS with the value as Intel's first source, which returns
// the second source (+0) when the value is NaN — a NaN bias produced 0.
// Finite outputs are unchanged (the non-NaN columns are compared bitwise).
func TestQ8ReLUKeepsNaN(t *testing.T) {
	if !hasAVX512VNNI || !hasAVX512 {
		t.Skip("no AVX-512/VNNI")
	}
	const M, N, K = 16, 2048, 512
	a, bData, bias := q8K512TestData(M, N, K)
	b := QuantizeToQ8(bData, N, K)

	checkQ8 := func(t *testing.T, name string, run func(out, bias []float32) bool) {
		t.Helper()
		ctrl := make([]float32, M*N)
		if !run(ctrl, bias) {
			t.Fatalf("%s: control not handled", name)
		}
		for _, col := range []int{0, 1} {
			if math.IsNaN(float64(ctrl[col])) || math.IsNaN(float64(ctrl[(M-1)*N+col])) {
				t.Fatalf("%s: control col %d unexpectedly NaN", name, col)
			}
		}
		nanBias := append([]float32(nil), bias...)
		nanBias[0] = float32(math.NaN())
		got := make([]float32, M*N)
		if !run(got, nanBias) {
			t.Fatalf("%s: NaN run not handled", name)
		}
		for m := 0; m < M; m++ {
			if !math.IsNaN(float64(got[m*N])) {
				t.Fatalf("%s: row %d col 0 = %v, want NaN", name, m, got[m*N])
			}
			for n := 1; n < N; n++ {
				if math.Float32bits(got[m*N+n]) != math.Float32bits(ctrl[m*N+n]) {
					t.Fatalf("%s: row %d col %d changed: got %v want %v", name, m, n, got[m*N+n], ctrl[m*N+n])
				}
			}
		}
	}

	t.Run("zmm-dual8", func(t *testing.T) {
		checkQ8(t, "zmm-dual8", func(out, bi []float32) bool {
			return tryFusedK512ZmmVNNI(out, a, b, bi, M, N, K, 0, N, true, false, nil)
		})
	})
	t.Run("zmm-dual8-rowtail", func(t *testing.T) {
		// M=17: 16 rows on the dual8 kernel, then the 1-row q8zRowDual tail.
		a17 := make([]float32, 17*K)
		copy(a17, a)
		copy(a17[16*K:], a[:K])
		ctrl := make([]float32, 17*N)
		if !tryFusedK512ZmmVNNI(ctrl, a17, b, bias, 17, N, K, 0, N, true, false, nil) {
			t.Fatal("control not handled")
		}
		nanBias := append([]float32(nil), bias...)
		nanBias[0] = float32(math.NaN())
		got := make([]float32, 17*N)
		if !tryFusedK512ZmmVNNI(got, a17, b, nanBias, 17, N, K, 0, N, true, false, nil) {
			t.Fatal("NaN run not handled")
		}
		for m := 0; m < 17; m++ {
			if !math.IsNaN(float64(got[m*N])) {
				t.Fatalf("row %d col 0 = %v, want NaN", m, got[m*N])
			}
			for n := 1; n < N; n++ {
				if math.Float32bits(got[m*N+n]) != math.Float32bits(ctrl[m*N+n]) {
					t.Fatalf("row %d col %d changed", m, n)
				}
			}
		}
	})
	t.Run("ymm-perblock", func(t *testing.T) {
		checkQ8(t, "ymm-perblock", func(out, bi []float32) bool {
			return tryFusedK512VNNI(out, a, b, bi, M, N, K, 0, N, true, false)
		})
	})
	t.Run("q8r-rowscale", func(t *testing.T) {
		checkQ8(t, "q8r-rowscale", func(out, bi []float32) bool {
			return tryFusedK512RowVNNI(out, a, b, bi, M, N, K, 0, N, true, false)
		})
	})
	t.Run("4x4", func(t *testing.T) {
		SetQ8ZK5124x4ForTest(true)
		defer SetQ8ZK5124x4ForTest(false)
		checkQ8(t, "4x4", func(out, bi []float32) bool {
			return tryFusedK512Zmm4x4(out, a, b, bi, M, N, K, 0, N, true, false, nil)
		})
	})

	// Float AVX-512 FFN-up kernels (f32 weights path): columns n..n+1 (dual) /
	// n..n+2 (triple) carry the bias argument.
	checkFloat := func(t *testing.T, name string, cols int, run func(out []float32, bn0 float32) bool) {
		t.Helper()
		const rows = 8
		ctrl := make([]float32, rows*N)
		if !run(ctrl, 0.5) {
			t.Fatalf("%s: control not handled", name)
		}
		got := make([]float32, rows*N)
		if !run(got, float32(math.NaN())) {
			t.Fatalf("%s: NaN run not handled", name)
		}
		for m := 0; m < rows; m++ {
			for n := 0; n < cols; n++ {
				if !math.IsNaN(float64(got[m*N+n])) {
					t.Fatalf("%s: row %d col %d = %v, want NaN", name, m, n, got[m*N+n])
				}
			}
			for n := cols; n < N; n++ {
				if math.Float32bits(got[m*N+n]) != math.Float32bits(ctrl[m*N+n]) {
					t.Fatalf("%s: row %d col %d changed", name, m, n)
				}
			}
		}
	}
	b0, b1, b2 := bData[:K], bData[K:2*K], bData[2*K:3*K]
	t.Run("float-triple", func(t *testing.T) {
		checkFloat(t, "float-triple", 1, func(out []float32, bn0 float32) bool {
			return multiDot8TripleReLU(out, a, b0, b1, b2, 0, 0, N, K, bn0, 0.25, -0.25)
		})
	})
	t.Run("float-dual", func(t *testing.T) {
		checkFloat(t, "float-dual", 1, func(out []float32, bn0 float32) bool {
			return multiDot8DualReLU(out, a, b0, b1, 0, 0, N, K, bn0, 0.25)
		})
	})
}
