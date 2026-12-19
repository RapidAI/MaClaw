package tensor

import (
	"math"
	"testing"
)

// TestMatMulQ8BiasAddWideKMatchesScalar checks the arm64 dequant-once wide-K
// residual path (K=2048) against a scalar dequant + dot reference across every
// M tail class (1..3 padded rows, 4-row tail, 8-row panels).
func TestMatMulQ8BiasAddWideKMatchesScalar(t *testing.T) {
	const Mmax, N, K = 103, 64, 2048
	a := make([]float32, Mmax*K)
	raw := make([]float32, N*K)
	bias := make([]float32, N)
	for i := range a {
		a[i] = float32((i*13)%23-11) * 0.031
	}
	for i := range raw {
		raw[i] = float32((i*7)%19-9) * 0.047
	}
	for i := range bias {
		bias[i] = float32(i%7)*0.02 - 0.05
	}
	w := QuantizeToQ8(raw, N, K)
	w.PrepareScales()
	nBlocks := K / q8BlockSize

	// Scalar reference: dequantize each row with the f32 scale cache, dot.
	rowBuf := make([]float32, K)
	ref := make([]float32, Mmax*N)
	for n := 0; n < N; n++ {
		dequantRowScaledScalar(rowBuf, w.Data, w.Scales[n*nBlocks:(n+1)*nBlocks], n*nBlocks*q8BlockBytes, nBlocks)
		for m := 0; m < Mmax; m++ {
			ref[m*N+n] = float32(naiveDotF64(a[m*K:(m+1)*K], rowBuf)) + bias[n]
		}
	}

	for _, M := range []int{1, 3, 7, 8, 9, 12, 15, 16, 17, 24, 28, 29, 30, 31, 32, 36, 37, 38, 40, 63, 64, 96, 100, 103} {
		out := make([]float32, M*N)
		for i := range out {
			out[i] = float32(i%5) * 0.1
		}
		MatMulQ8BiasAdd(out, a[:M*K], w, bias, M, N, K)
		for i := 0; i < M*N; i++ {
			want := ref[i] + float32(i%5)*0.1
			if math.Abs(float64(out[i]-want)) > 2e-3*(1+math.Abs(float64(want))) {
				t.Fatalf("M=%d idx %d (m=%d n=%d): got %v want %v", M, i, i/N, i%N, out[i], want)
			}
		}
	}
}

// TestMatMulQ8PanelTailMatchesScalar covers the padded 8-row tail pass of the
// encoder plain (MatMulQ8Bias) and FFN-up ReLU (MatMulQ8BiasReLU) panel paths
// for every M%8 remainder, against a scalar dequant + dot reference.
func TestMatMulQ8PanelTailMatchesScalar(t *testing.T) {
	const Mmax, N, K = 39, 61, 512
	a := make([]float32, Mmax*K)
	rawW := make([]float32, N*K)
	bias := make([]float32, N)
	for i := range a {
		a[i] = float32((i*11)%21-10) * 0.037
	}
	for i := range rawW {
		rawW[i] = float32((i*5)%17-8) * 0.053
	}
	for i := range bias {
		bias[i] = float32(i%9)*0.03 - 0.08
	}
	w := QuantizeToQ8(rawW, N, K)
	w.PrepareScales()
	nBlocks := K / q8BlockSize

	rowBuf := make([]float32, K)
	ref := make([]float32, Mmax*N)
	for n := 0; n < N; n++ {
		dequantRowScaledScalar(rowBuf, w.Data, w.Scales[n*nBlocks:(n+1)*nBlocks], n*nBlocks*q8BlockBytes, nBlocks)
		for m := 0; m < Mmax; m++ {
			ref[m*N+n] = float32(naiveDotF64(a[m*K:(m+1)*K], rowBuf)) + bias[n]
		}
	}
	check := func(t *testing.T, label string, M int, out []float32, relu bool) {
		t.Helper()
		for i := 0; i < M*N; i++ {
			want := ref[i]
			if relu && want < 0 {
				want = 0
			}
			if math.Abs(float64(out[i]-want)) > 2e-3*(1+math.Abs(float64(want))) {
				t.Fatalf("%s M=%d idx %d (m=%d n=%d): got %v want %v", label, M, i, i/N, i%N, out[i], want)
			}
		}
	}
	for M := 16; M <= 39; M++ {
		out := make([]float32, M*N)
		MatMulQ8BiasReLU(out, a[:M*K], w, bias, M, N, K)
		check(t, "relu", M, out, true)
		out2 := make([]float32, M*N)
		MatMulQ8Bias(out2, a[:M*K], w, bias, M, N, K)
		check(t, "plain", M, out2, false)
	}
}
