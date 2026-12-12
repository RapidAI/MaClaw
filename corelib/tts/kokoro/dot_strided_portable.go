//go:build !amd64

package kokoro

import "unsafe"

// dotStridedFMA4x2Scalar is the pure-Go body of dotStridedFMA4x2. arm64
// uses it only when the fused assembly switch is off; otherwise the NEON
// kernel runs.

// kokoroDot4x4 is the amd64 AVX-512VL 4-position kernel. Other architectures
// stay on their 2-position dot.
const kokoroDot4x4 = false

func dotStridedFMA4x4(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3, r4, r5, r6, r7, r8, r9, r10, r11, r12, r13, r14, r15 float32) {
	panic("dotStridedFMA4x4 is amd64 only")
}
func dotStridedFMA4x2Scalar(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3, r4, r5, r6, r7 float32) {
	w0 := unsafe.Pointer(unsafe.SliceData(w))
	for t := 0; t < taps; t++ {
		xo := t * xStride
		wo := t * wStride
		for i := 0; i < n; i++ {
			xa := x[xo+i]
			xb := x[xo+n+i]
			r0 += xa * wAt(w0, wo+i)
			r1 += xb * wAt(w0, wo+i)
			r2 += xa * wAt(w0, wo+wOcStride+i)
			r3 += xb * wAt(w0, wo+wOcStride+i)
			r4 += xa * wAt(w0, wo+2*wOcStride+i)
			r5 += xb * wAt(w0, wo+2*wOcStride+i)
			r6 += xa * wAt(w0, wo+3*wOcStride+i)
			r7 += xb * wAt(w0, wo+3*wOcStride+i)
		}
	}
	return r0, r1, r2, r3, r4, r5, r6, r7
}

// dotStridedFMA4Scalar is the pure-Go body of dotStridedFMA4.
func dotStridedFMA4Scalar(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3 float32) {
	w0 := unsafe.Pointer(unsafe.SliceData(w))
	for t := 0; t < taps; t++ {
		xo := t * xStride
		wo := t * wStride
		for i := 0; i < n; i++ {
			xv := x[xo+i]
			r0 += xv * wAt(w0, wo+i)
			r1 += xv * wAt(w0, wo+wOcStride+i)
			r2 += xv * wAt(w0, wo+2*wOcStride+i)
			r3 += xv * wAt(w0, wo+3*wOcStride+i)
		}
	}
	return r0, r1, r2, r3
}

// transpose8x8F32AVX2 transposes one 8x8 float32 block between strided
// buffers. Strides are in float32 elements.
func scatterTimeMajor8x8(out, timeMajor, bias []float32, inT, outC int) bool {
	return false
}

func transpose8x8F32AVX2(src []float32, srcStride int, dst []float32, dstStride int) {
	for i := 0; i < 8; i++ {
		for j := 0; j < 8; j++ {
			dst[j*dstStride+i] = src[i*srcStride+j]
		}
	}
}

// normScaleScaledInto writes dst[i] = (x[i]-mean)*scale + beta and
// scaled[i] = a*dst[i] in a single pass.
func normScaleScaledInto(dst, scaled, x []float32, mean, scale, beta, a float32) {
	for i, v := range x {
		d := (v-mean)*scale + beta
		dst[i] = d
		scaled[i] = a * d
	}
}

// squareInplace squares each element of x in place.
func squareInplace(x []float32) {
	for i, v := range x {
		x[i] = v * v
	}
}

// conv4x2G evaluates two adjacent output positions for four output channels
// and stores bias(+residual)+dot results directly into out. Pure-Go version;
// the amd64 build replaces it with the AVX2+FMA kernel in dot_strided_amd64.s.
// wStride may be negative (callers walk taps backwards from the slice start),
// so w is addressed with pointer arithmetic like the assembly kernel does.
func conv4x2G(x []float32, xStride int, w []float32, wStride, wOcStride int, taps, n, xPosStride int, out []float32, outOcStride, outPosStride int, bias []float32, res []float32) {
	w0 := unsafe.Pointer(unsafe.SliceData(w))
	for oc := 0; oc < 4; oc++ {
		for p := 0; p < 2; p++ {
			sum := float32(0)
			if bias != nil {
				sum = bias[oc]
			}
			wo := oc * wOcStride
			for t := 0; t < taps; t++ {
				xo := t*xStride + p*xPosStride
				woff := wo + t*wStride
				wp := unsafe.Add(w0, woff*4)
				for i := 0; i < n; i++ {
					sum += x[xo+i] * *(*float32)(unsafe.Add(wp, i*4))
				}
			}
			if res != nil {
				sum += res[oc*outOcStride+p*outPosStride]
			}
			out[oc*outOcStride+p*outPosStride] = sum
		}
	}
}

// wAt reads w[i] relative to the slice start; i may be negative because the
// strided conv kernels walk weight taps with a negative stride.
func wAt(w0 unsafe.Pointer, i int) float32 { return *(*float32)(unsafe.Add(w0, i*4)) }

func idftAccum(sum []float64, re, im []float32, cos, sin float64, doubled bool) {
	for t := range sum {
		term := float64(re[t])*cos - float64(im[t])*sin
		if doubled {
			term *= 2
		}
		sum[t] += term
	}
}

func istft20Across(out, den, reFull, imFull, win []float32, frames, nFFT, hop int) bool {
	return false
}
