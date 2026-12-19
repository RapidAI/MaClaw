//go:build !arm64

package tensor

func lnAffineNEONAsm(dst, src, w, b []float32, dim int, mean, invStd float32) bool {
	return false
}
