//go:build !arm64 && !amd64

package tensor

func rmsNormAsm(out, x, weight []float32, eps float32) bool { return false }

func rmsNormRopeSeq128AVX512(x, weight, cosTable, sinTable []float32, seq, nHeads int, eps float32) bool {
	return false
}
