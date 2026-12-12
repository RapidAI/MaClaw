//go:build amd64

package kokoro

// fmaMask8[k] holds eight float32 lanes: the first 8-k are +0.0 and the last
// k are +1.0. The assembly kernels multiply an overlapped final 8-wide chunk
// by masks[n&7] so partial tails can be accumulated without scalar code.
// Referenced from dot_strided_amd64.s.
var fmaMask8 = [8][8]float32{
	{0, 0, 0, 0, 0, 0, 0, 0},
	{0, 0, 0, 0, 0, 0, 0, 1},
	{0, 0, 0, 0, 0, 0, 1, 1},
	{0, 0, 0, 0, 0, 1, 1, 1},
	{0, 0, 0, 0, 1, 1, 1, 1},
	{0, 0, 0, 1, 1, 1, 1, 1},
	{0, 0, 1, 1, 1, 1, 1, 1},
	{0, 1, 1, 1, 1, 1, 1, 1},
}

//go:noescape
func dotStridedFMA(x []float32, xStride int, w []float32, wStride int, taps, n int) float32

//go:noescape
func dotStridedFMA2(x []float32, xStride int, w []float32, wStride int, taps, n int) (r0, r1 float32)

// dotStridedFMA4x2 computes four output channels at two adjacent output
// positions; x rows are shared across channels, weight rows across positions.
// Requires n >= 8.
//
//go:noescape
func dotStridedFMA4x2(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3, r4, r5, r6, r7 float32)

// dotStridedFMA4 computes one output position for four output channels,
// sharing each x row across all four weight rows. Requires n >= 8.
//
//go:noescape
func dotStridedFMA4(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3 float32)

// dotStridedFMA4x4 computes four output channels at four adjacent positions.
// Returns are grouped by channel: result 4*oc+p is channel oc, position p.
// Requires AVX-512VL and n >= 16 with n divisible by 16. Position p starts
// p*n elements after position 0, matching the stride-1 conv.
//
//go:noescape
func dotStridedFMA4x4(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int) (r0, r1, r2, r3, r4, r5, r6, r7, r8, r9, r10, r11, r12, r13, r14, r15 float32)

// dotVNNI4x8 dots four positions by eight channels along n int8 elements.
// n must be a positive multiple of 16. posStride is the byte distance from
// position p to p+1, tapStride the byte distance from tap t to t+1; the two
// are independent, so a dilated conv passes tapStride = dilation * posStride.
// w is eight channels packed per four input bytes (see packVNNI8). VPDPBUSD
// reads those weight bytes as unsigned and the activations as signed.
// dst holds 32 int32s, position-major: dst[p*8+c].
//
//go:noescape
func dotVNNI4x8(x *int8, posStride, tapStride int, w *int8, wStride int, taps, n int, dst *int32)

// correctVNNISigned turns an unsigned-weight dot into a signed-weight dot.
// The kernel saw weights stored as uint8(w+128); sums[p] is the sum of the
// signed activation bytes at position p over every tap and every k. The same
// sum applies to all eight channels. dot_s = dot_u - 128*sums[p].
func correctVNNISigned(dst []int32, sums *[4]int32) {
	for p := 0; p < 4; p++ {
		bias := 128 * sums[p]
		row := dst[p*8 : p*8+8]
		for c := range row {
			row[c] -= bias
		}
	}
}

// kokoroDot4x4 selects the 256-bit EVEX 4-position kernel. KOKORO_DISABLE_AVX512=1
// keeps the AVX2 4x2 kernel. Off when YMM16–YMM31 are unavailable.
var kokoroDot4x4 = cpuSupportsKokoroAVX512VL() && !envBool("KOKORO_DISABLE_AVX512")

// transpose8x8F32AVX2 transposes one 8x8 float32 block between strided
// buffers. Strides are in float32 elements.
//
//go:noescape
func transpose8x8F32AVX2(src []float32, srcStride int, dst []float32, dstStride int)

// scatterTimeMajor8x8 writes out[c*inT+t] = timeMajor[t*outC+c] + bias[c].
// timeMajor is the GEMM output of a 1x1 conv. The scalar scatter loads that
// buffer with stride outC; blocked 8x8 copies are the same values.
// Returns false when the block is too small for the caller to use the scalar loop.
func scatterTimeMajor8x8(out, timeMajor, bias []float32, inT, outC int) bool {
	// transpose8x8F32AVX2 is AVX2. A CPU without it would fault on the
	// blocked copy, so the scalar scatter has to stay in that case.
	if !useKokoroSIMD() || inT < 8 || outC < 8 {
		return false
	}
	tFull := inT &^ 7
	cFull := outC &^ 7
	for t := 0; t < tFull; t += 8 {
		row := timeMajor[t*outC:]
		for c := 0; c < cFull; c += 8 {
			transpose8x8F32AVX2(row[c:], outC, out[c*inT+t:], inT)
		}
	}
	for oc := 0; oc < outC; oc++ {
		dst := out[oc*inT : (oc+1)*inT]
		if oc < cFull {
			for tt := tFull; tt < inT; tt++ {
				dst[tt] = timeMajor[tt*outC+oc]
			}
		} else {
			for tt := 0; tt < inT; tt++ {
				dst[tt] = timeMajor[tt*outC+oc]
			}
		}
		if bias != nil {
			addNumberInplace32(dst, bias[oc])
		}
	}
	return true
}

//go:noescape
func leakyReLUInplace32AVX2(x []float32, slope float32)

//go:noescape
func normScaleInto32AVX2(dst, x []float32, mean, scale, beta float32)

// normScaleScaledInto32AVX2 writes dst[i] = (x[i]-mean)*scale + beta and
// scaled[i] = a*dst[i] in a single pass. Requires AVX2+FMA.
//
//go:noescape
func normScaleScaledInto32AVX2(dst, scaled, x []float32, mean, scale, beta, a float32)

// squareInplace32AVX2 squares each element of x in place. Requires AVX2.
//
//go:noescape
func squareInplace32AVX2(x []float32)

//go:noescape
func axpyInplace32AVX2(dst, x []float32, a float32)

func normScaleScaledInto(dst, scaled, x []float32, mean, scale, beta, a float32) {
	if useKokoroStridedFMA() {
		normScaleScaledInto32AVX2(dst, scaled, x, mean, scale, beta, a)
		return
	}
	for i, v := range x {
		d := (v-mean)*scale + beta
		dst[i] = d
		scaled[i] = a * d
	}
}

func squareInplace(x []float32) {
	if useKokoroStridedFMA() {
		squareInplace32AVX2(x)
		return
	}
	for i, v := range x {
		x[i] = v * v
	}
}

// useKokoroStridedFMA reports whether the fused multi-tap FMA kernels can run
// on this CPU. It shares the fused-conv FMA kill switch so deployments can
// fall back to the per-tap vek path without a separate knob.
func useKokoroStridedFMA() bool { return useKokoroFusedConvFMA() }

func leakyReLUInplace(x []float32, slope float32) {
	if useKokoroSIMD() {
		leakyReLUInplace32AVX2(x, slope)
		return
	}
	for i, v := range x {
		x[i] = leakyReLU(v, slope)
	}
}

func normScaleInto(dst, x []float32, mean, scale, beta float32) {
	if useKokoroStridedFMA() {
		normScaleInto32AVX2(dst, x, mean, scale, beta)
		return
	}
	for i, v := range x {
		dst[i] = (v-mean)*scale + beta
	}
}

func axpyInplace(dst, x []float32, a float32) {
	if useKokoroStridedFMA() {
		axpyInplace32AVX2(dst, x, a)
		return
	}
	for i, v := range x {
		dst[i] += a * v
	}
}

//go:noescape
func dotStridedConv4x2G(x []float32, xStride int, w []float32, wStride int, wOcStride int, taps, n int, xPosStride int, out []float32, outOcStride int, outPosStride int, bias []float32, res []float32)

var zeroBias4 = [4]float32{}

// conv4x2G evaluates two adjacent output positions for four output channels
// and stores bias(+residual)+dot results directly into out. bias may be nil
// (treated as zeros); res may be nil or empty (skipped).
func conv4x2G(x []float32, xStride int, w []float32, wStride, wOcStride int, taps, n, xPosStride int, out []float32, outOcStride, outPosStride int, bias []float32, res []float32) {
	if bias == nil {
		bias = zeroBias4[:]
	}
	dotStridedConv4x2G(x, xStride, w, wStride, wOcStride, taps, n, xPosStride, out, outOcStride, outPosStride, bias, res)
}

//go:noescape
func idftAccum4(sum []float64, re, im []float32, cos, sin float64, doubled uint64)

// idftAccum adds float64(re)*cos - float64(im)*sin into sum, doubling the
// term when doubled is set. The vector body matches that expression per lane.
func idftAccum(sum []float64, re, im []float32, cos, sin float64, doubled bool) {
	n := len(sum)
	if n == 0 {
		return
	}
	n4 := n &^ 3
	if n4 > 0 {
		flag := uint64(0)
		if doubled {
			flag = 1
		}
		idftAccum4(sum[:n4], re, im, cos, sin, flag)
	}
	for t := n4; t < n; t++ {
		term := float64(re[t])*cos - float64(im[t])*sin
		if doubled {
			term *= 2
		}
		sum[t] += term
	}
}
