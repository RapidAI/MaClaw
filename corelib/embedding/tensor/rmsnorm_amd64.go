//go:build amd64

package tensor

import "math"

//go:noescape
func sumSqAVX512(x *float32, n int) float32

//go:noescape
func scaleMulAVX512(out, x, w *float32, n int, scale float32)

//go:noescape
func rmsNormRopeRow128AVX512(x, w, cos, sin *float32, nHeads int, eps float32)

// rmsNormAsm: AVX-512 RMSNorm in two sweeps over L1-resident rows, replacing
// the portable Dot + two vek broadcasts/multiplies.
func rmsNormAsm(out, x, weight []float32, eps float32) bool {
	n := len(x)
	if !hasAVX512 || n == 0 || n%16 != 0 || len(out) < n || len(weight) < n {
		return false
	}
	ss := sumSqAVX512(&x[0], n)
	scale := 1.0 / float32(math.Sqrt(float64(ss/float32(n)+eps)))
	scaleMulAVX512(&out[0], &x[0], &weight[0], n, scale)
	return true
}

// rmsNormRopeSeq128AVX512 fuses per-head RMSNorm and RoPE for headDim 128:
// each head is loaded once, normalized in registers and rotated in place.
func rmsNormRopeSeq128AVX512(x, weight, cosTable, sinTable []float32, seq, nHeads int, eps float32) bool {
	if !hasAVX512 || seq <= 0 || nHeads <= 0 || len(weight) < 128 ||
		len(cosTable) < seq*64 || len(sinTable) < seq*64 || len(x) < seq*nHeads*128 {
		return false
	}
	stride := nHeads * 128
	for s := 0; s < seq; s++ {
		base := s * stride
		rmsNormRopeRow128AVX512(&x[base], &weight[0], &cosTable[s*64], &sinTable[s*64], nHeads, eps)
	}
	return true
}
