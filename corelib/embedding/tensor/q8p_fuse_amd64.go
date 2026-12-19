//go:build amd64

package tensor

import "math"

//go:noescape
func q8pQuantizeTwoPassAVX512(q1 *int8, s1 *float32, c1 *int32, q2 *int8, s2 *float32, c2 *int32, a *float32, nBlocks int)

//go:noescape
func rmsNormQuantRowAVX512(q1 *int8, s1 *float32, c1 *int32, q2 *int8, s2 *float32, c2 *int32, x *float32, w *float32, nBlocks int, scale float32)

func q8pFuseAvailable() bool {
	return hasAVX512 && enableQ8P && q8pISA == q8pISAAVX512 && !q8pX2
}

func quantTwoPassRowAsm(q1 []int8, s1 []float32, c1 []int32,
	q2 []int8, s2 []float32, c2 []int32, a []float32, nb int) {
	_ = q1[nb*32-1]
	_ = q2[nb*32-1]
	_ = s1[nb-1]
	_ = s2[nb-1]
	_ = c1[nb-1]
	_ = c2[nb-1]
	_ = a[nb*32-1]
	q8pQuantizeTwoPassAVX512(&q1[0], &s1[0], &c1[0], &q2[0], &s2[0], &c2[0], &a[0], nb)
}

// rmsNormQuantRowCall computes the same float scale rmsNormAsm does (float64
// sqrt, float32 round trip) and runs the fused normalize+quantize block loop.
func rmsNormQuantRowCall(q1 []int8, s1 []float32, c1 []int32,
	q2 []int8, s2 []float32, c2 []int32, xRow, weight []float32, nb int, eps float32) {
	n := len(xRow)
	ss := sumSqAVX512(&xRow[0], n)
	scale := 1.0 / float32(math.Sqrt(float64(ss/float32(n)+eps)))
	_ = q1[nb*32-1]
	_ = q2[nb*32-1]
	_ = s1[nb-1]
	_ = s2[nb-1]
	_ = c1[nb-1]
	_ = c2[nb-1]
	_ = weight[nb*32-1]
	rmsNormQuantRowAVX512(&q1[0], &s1[0], &c1[0], &q2[0], &s2[0], &c2[0], &xRow[0], &weight[0], nb, scale)
}
