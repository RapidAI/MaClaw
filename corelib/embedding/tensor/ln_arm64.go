//go:build arm64

package tensor

//go:noescape
func lnAffineNEON(dst, src, w, b *float32, n16 int, mean, invStd float32)

// lnAffineNEONAsm runs the NEON affine kernel over the 16-float chunks and
// finishes the <16 element tail in Go with the scalar expression (same FMA).
func lnAffineNEONAsm(dst, src, w, b []float32, dim int, mean, invStd float32) bool {
	if dim < 16 || len(dst) < dim || len(src) < dim || len(w) < dim || len(b) < dim {
		return false
	}
	n16 := dim >> 4
	lnAffineNEON(&dst[0], &src[0], &w[0], &b[0], n16, mean, invStd)
	for i := n16 * 16; i < dim; i++ {
		dst[i] = (src[i]-mean)*invStd*w[i] + b[i]
	}
	return true
}
