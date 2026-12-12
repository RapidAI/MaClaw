//go:build amd64

package kokoro

import (
	"testing"
)

func refDotTaps(x []float32, xStride int, w []float32, wStride, taps, n int, xBase, wBase int) float32 {
	sum := float32(0)
	for t := 0; t < taps; t++ {
		xs := xBase + t*xStride
		ws := wBase + t*wStride
		for i := 0; i < n; i++ {
			sum += x[xs+i] * w[ws+i]
		}
	}
	return sum
}

func TestDotStridedFMA(t *testing.T) {
	if !useKokoroStridedFMA() {
		t.Skip("strided FMA kernels unavailable on this CPU")
	}
	for _, n := range []int{1, 7, 8, 16, 31, 32, 33, 64, 130} {
		for _, taps := range []int{1, 2, 3, 7, 11} {
			xStride := n * 2 // dilated layout
			wStride := n
			x := make([]float32, taps*xStride+n)
			w := make([]float32, taps*wStride+n)
			for i := range x {
				x[i] = float32((i%13)-6) * 0.021
			}
			for i := range w {
				w[i] = float32((i%7)-3) * 0.017
			}
			want := refDotTaps(x, xStride, w, wStride, taps, n, 0, 0)
			got := dotStridedFMA(x, xStride, w, wStride, taps, n)
			if !closeEnough(got, want) {
				t.Fatalf("n=%d taps=%d: got=%v want=%v", n, taps, got, want)
			}
		}
	}
}

func TestDotStridedFMANegativeStride(t *testing.T) {
	if !useKokoroStridedFMA() {
		t.Skip("strided FMA kernels unavailable on this CPU")
	}
	const n = 40
	const taps = 5
	wStride := -96 // elements, negative like the conv-transpose path
	w := make([]float32, (taps-1)*96+n)
	for i := range w {
		w[i] = float32((i%9)-4) * 0.013
	}
	x := make([]float32, taps*n)
	for i := range x {
		x[i] = float32((i%11)-5) * 0.019
	}
	wBase := (taps - 1) * 96
	want := refDotTaps(x, n, w, wStride, taps, n, 0, wBase)
	got := dotStridedFMA(x, n, w[wBase:], wStride, taps, n)
	if !closeEnough(got, want) {
		t.Fatalf("negative stride: got=%v want=%v", got, want)
	}
}

func TestDotStridedFMA2(t *testing.T) {
	if !useKokoroStridedFMA() {
		t.Skip("strided FMA kernels unavailable on this CPU")
	}
	for _, n := range []int{1, 5, 8, 16, 32, 37, 128} {
		for _, taps := range []int{1, 3, 11} {
			xStride := 3 * n
			x := make([]float32, taps*xStride+2*n)
			w := make([]float32, taps*n)
			for i := range x {
				x[i] = float32((i%17)-8) * 0.011
			}
			for i := range w {
				w[i] = float32((i%5)-2) * 0.023
			}
			want0 := refDotTaps(x, xStride, w, n, taps, n, 0, 0)
			want1 := refDotTaps(x, xStride, w, n, taps, n, n, 0)
			got0, got1 := dotStridedFMA2(x, xStride, w, n, taps, n)
			if !closeEnough(got0, want0) || !closeEnough(got1, want1) {
				t.Fatalf("n=%d taps=%d: got=(%v,%v) want=(%v,%v)", n, taps, got0, got1, want0, want1)
			}
		}
	}
}

func TestLeakyReLUInplace(t *testing.T) {
	x := make([]float32, 67)
	for i := range x {
		x[i] = float32(i-33) * 0.25
	}
	want := make([]float32, len(x))
	for i, v := range x {
		want[i] = leakyReLU(v, 0.1)
	}
	leakyReLUInplace(x, 0.1)
	requireSliceClose(t, x, want)
}

func TestNormScaleInto(t *testing.T) {
	x := make([]float32, 41)
	for i := range x {
		x[i] = float32((i%19)-9) * 0.05
	}
	dst := make([]float32, len(x))
	normScaleInto(dst, x, 0.3, 1.7, -0.2)
	for i, v := range x {
		want := (v-0.3)*1.7 - 0.2
		if !closeEnough(dst[i], want) {
			t.Fatalf("at %d got=%v want=%v", i, dst[i], want)
		}
	}
}

func TestConvTranspose1DStridedFMA(t *testing.T) {
	if !useKokoroStridedFMA() {
		t.Skip("strided FMA kernels unavailable on this CPU")
	}
	const inC = 16
	const inT = 9
	const outC = 4
	const kernel = 6
	const stride = 4
	const padding = 1
	outT := (inT-1)*stride - 2*padding + kernel
	x := make([]float32, inC*inT)
	for i := range x {
		x[i] = float32((i%23)-11) * 0.009
	}
	w := make([]float32, inC*outC*kernel)
	for i := range w {
		w[i] = float32((i%7)-3) * 0.021
	}
	b := []float32{0.1, -0.05, 0.02, 0.3}
	wT := make([]float32, kernel*outC*inC)
	transposeConvTranspose1DWeight(wT, w, inC, outC, kernel)
	got := make([]float32, outC*outT)
	if err := convTranspose1DSIMDTransposedWeight(got, x, wT, b, inC, inT, outC, kernel, stride, padding, outT); err != nil {
		t.Fatal(err)
	}
	want := make([]float32, outC*outT)
	if err := ConvTranspose1D(want, x, w, b, inC, inT, outC, kernel, stride, padding, 0, 1); err != nil {
		t.Fatal(err)
	}
	requireSliceClose(t, got, want)

	// Long enough that the input is larger than the weights, so the workers
	// split time instead of channels.
	{
		const inC, inT, outC, kernel, stride, padding = 32, 800, 16, 12, 6, 3
		outT := (inT-1)*stride - 2*padding + kernel
		x := make([]float32, inC*inT)
		w := make([]float32, inC*outC*kernel)
		for i := range x {
			x[i] = float32((i%23)-11) * 0.009
		}
		for i := range w {
			w[i] = float32((i%7)-3) * 0.021
		}
		b := make([]float32, outC)
		wT := make([]float32, kernel*outC*inC)
		transposeConvTranspose1DWeight(wT, w, inC, outC, kernel)
		got := make([]float32, outC*outT)
		if err := convTranspose1DSIMDTransposedWeight(got, x, wT, b, inC, inT, outC, kernel, stride, padding, outT); err != nil {
			t.Fatal(err)
		}
		want := make([]float32, outC*outT)
		if err := ConvTranspose1D(want, x, w, b, inC, inT, outC, kernel, stride, padding, 0, 1); err != nil {
			t.Fatal(err)
		}
		requireSliceClose(t, got, want)
	}

	saved := kokoroConvTransposePair
	kokoroConvTransposePair = true
	t.Cleanup(func() { kokoroConvTransposePair = saved })
	for _, tc := range []struct {
		inC, inT, outC, kernel, stride, padding int
	}{
		{16, 9, 4, 6, 4, 1},
		{32, 5, 8, 20, 10, 5},
		{16, 7, 6, 3, 2, 1},
	} {
		outT := (tc.inT-1)*tc.stride - 2*tc.padding + tc.kernel
		x := make([]float32, tc.inC*tc.inT)
		w := make([]float32, tc.inC*tc.outC*tc.kernel)
		for i := range x {
			x[i] = float32((i%23)-11) * 0.009
		}
		for i := range w {
			w[i] = float32((i%7)-3) * 0.021
		}
		b := make([]float32, tc.outC)
		for i := range b {
			b[i] = float32(i+1) * 0.01
		}
		wT := make([]float32, tc.kernel*tc.outC*tc.inC)
		transposeConvTranspose1DWeight(wT, w, tc.inC, tc.outC, tc.kernel)
		got := make([]float32, tc.outC*outT)
		if err := convTranspose1DSIMDTransposedWeight(got, x, wT, b, tc.inC, tc.inT, tc.outC, tc.kernel, tc.stride, tc.padding, outT); err != nil {
			t.Fatal(err)
		}
		want := make([]float32, tc.outC*outT)
		if err := ConvTranspose1D(want, x, w, b, tc.inC, tc.inT, tc.outC, tc.kernel, tc.stride, tc.padding, 0, 1); err != nil {
			t.Fatal(err)
		}
		requireSliceClose(t, got, want)
	}
}

func TestAxpyInplace(t *testing.T) {
	dst := make([]float32, 53)
	x := make([]float32, 53)
	for i := range dst {
		dst[i] = float32(i) * 0.1
		x[i] = float32((i%9)-4) * 0.03
	}
	want := make([]float32, len(dst))
	for i := range dst {
		want[i] = dst[i] + -1.7*x[i]
	}
	axpyInplace(dst, x, -1.7)
	requireSliceClose(t, dst, want)
}

func refConv4x2G(x []float32, xStride int, w []float32, wStride, wOcStride, taps, n, xPosStride int, bias, res []float32, resStride, oc, p int) float32 {
	sum := float32(0)
	if bias != nil {
		sum = bias[oc]
	}
	for k := 0; k < taps; k++ {
		xo := k*xStride + p*xPosStride
		wo := oc*wOcStride + k*wStride
		for i := 0; i < n; i++ {
			sum += x[xo+i] * w[wo+i]
		}
	}
	if res != nil {
		sum += res[oc*resStride+p]
	}
	return sum
}

func TestConv4x2GConv1DLike(t *testing.T) {
	// conv1d-like: 4 oc, 2 adjacent positions, xStride=2n (dilation 2),
	// bias+residual, out position stride 1.
	const n = 40
	const taps = 5
	const pairs = 60
	const outT = 256
	xStride := 2 * n
	rows := pairs*2*2 + taps*2 + 4
	x := make([]float32, rows*n)
	w := make([]float32, 4*taps*n)
	bias := []float32{0.1, -0.2, 0.3, 0.05}
	res := make([]float32, 4*outT)
	out := make([]float32, 4*outT)
	for i := range x {
		x[i] = float32((i%29)-14) * 0.006
	}
	for i := range w {
		w[i] = float32((i%13)-6) * 0.011
	}
	for i := range res {
		res[i] = float32((i%7)-3) * 0.003
	}
	for ot := 0; ot+1 < pairs*2; ot += 2 {
		conv4x2G(x[ot*xStride:], xStride, w, n, taps*n, taps, n, n,
			out[ot:], outT, 1, bias, res[ot:])
	}
	for oc := 0; oc < 4; oc++ {
		for p := 0; p < 2; p++ {
			for ot := 0; ot+1 < pairs*2; ot += 2 {
				got := out[oc*outT+ot+p]
				want := refConv4x2G(x[ot*xStride:], xStride, w, n, taps*n, taps, n, n, bias, res[ot:], outT, oc, p)
				if !closeEnough(got, want) {
					t.Fatalf("oc=%d p=%d ot=%d got=%v want=%v", oc, p, ot, got, want)
				}
			}
		}
	}
}

func TestConv4x2GTransposeLike(t *testing.T) {
	// convtranspose-like: tap weight stride negative, paired positions
	// `stride` apart (same residue class), out position stride = stride.
	const n = 16
	const stride = 4
	const outC = 4
	const kernel = 9
	const inT = 30
	const outT = 100
	H := (kernel + stride) / stride
	inputT := make([]float32, (inT+2*H)*n)
	for i := range inputT {
		inputT[i] = float32((i%17)-8) * 0.007
	}
	weightT := make([]float32, kernel*outC*n)
	for i := range weightT {
		weightT[i] = float32((i%11)-5) * 0.009
	}
	bias := []float32{0.2, -0.1, 0.4, 0.0}
	out := make([]float32, outC*outT)
	ktab := make([]int, stride)
	for k0 := 0; k0 < stride; k0++ {
		ktab[k0] = (kernel-1-k0)/stride + 1
	}
	pairStride := 2 * stride
	for ot := 0; ot+stride < outT; ot += pairStride {
		base := ot
		k0 := base % stride
		K := ktab[k0]
		it0 := (base - k0) / stride
		kMax := k0 + (K-1)*stride
		xBase := inputT[(it0-(K-1)+H)*n:]
		wBase := weightT[(kMax*outC+0)*n:]
		conv4x2G(xBase, n, wBase, -stride*outC*n, n, K, n, n,
			out[ot:], outT, stride, bias, nil)
	}
	for ot := 0; ot+stride < outT; ot += pairStride {
		for p := 0; p < 2; p++ {
			for oc := 0; oc < outC; oc++ {
				base := ot + p*stride
				k0 := base % stride
				K := ktab[k0]
				it0 := (base - k0) / stride
				kMax := k0 + (K-1)*stride
				var want float32 = bias[oc]
				for j := 0; j < K; j++ {
					it := it0 - (K - 1) + j
					k := kMax - j*stride
					for i := 0; i < n; i++ {
						want += inputT[(it+H)*n+i] * weightT[(k*outC+oc)*n+i]
					}
				}
				got := out[oc*outT+base]
				if !closeEnough(got, want) {
					t.Fatalf("oc=%d base=%d got=%v want=%v", oc, base, got, want)
				}
			}
		}
	}
}

func TestConv1DMultiStride(t *testing.T) {
	// Covers stride>1 through the fused path, including the
	// generator noise_convs.0 shape (inC=22, k=12, stride=6).
	cases := []struct {
		inC, outC, T, k, stride, pad, dil int
	}{
		{22, 32, 600, 12, 6, 3, 1},
		{22, 32, 600, 12, 6, 3, 2},
		{64, 32, 400, 4, 2, 1, 1},
		{64, 32, 400, 7, 3, 3, 1},
		{128, 16, 300, 3, 2, 2, 2},
		{16, 8, 200, 5, 4, 2, 1},
	}
	for _, c := range cases {
		outT := (c.T+2*c.pad-c.dil*(c.k-1)-1)/c.stride + 1
		if outT < 1 {
			continue
		}
		x := make([]float32, c.inC*c.T)
		w := make([]float32, c.outC*c.inC*c.k)
		bias := make([]float32, c.outC)
		for i := range x {
			x[i] = float32((i%31)-15) * 0.01
		}
		for i := range w {
			w[i] = float32((i%17)-8) * 0.01
		}
		for i := range bias {
			bias[i] = float32((i%5)-2) * 0.05
		}
		weightT := make([]float32, c.outC*c.k*c.inC)
		transposeConv1DWeight(weightT, w, c.inC, c.outC, c.k)
		got := make([]float32, c.outC*outT)
		if err := conv1DSIMDTransposedWeight(got, x, weightT, bias, nil, c.inC, c.T, c.outC, c.k, c.stride, c.pad, c.dil, outT); err != nil {
			t.Fatal(err)
		}
		want := make([]float32, c.outC*outT)
		if err := conv1DParallel(want, x, w, bias, c.inC, c.T, c.outC, c.k, c.stride, c.pad, c.dil, 1, outT); err != nil {
			t.Fatal(err)
		}
		for i := range got {
			diff := got[i] - want[i]
			if diff < 0 {
				diff = -diff
			}
			if diff > 2e-3 {
				t.Fatalf("case %+v at %d got=%v want=%v", c, i, got[i], want[i])
			}
		}
	}
}

func TestDotVNNI4x8MatchesScalar(t *testing.T) {
	if !cpuSupportsKokoroVNNI256() {
		t.Skip("AVX-512 VNNI unavailable")
	}
	// posMul and tapMul stay independent: a dilated conv keeps adjacent
	// positions one row apart and steps taps by dilation rows.
	for _, n := range []int{16, 32, 48, 128} {
		for _, taps := range []int{1, 3, 7} {
			for _, posMul := range []int{1, 3} {
				for _, tapMul := range []int{1, 3} {
					checkDotVNNI4x8(t, n, taps, n*posMul, n*tapMul)
				}
			}
		}
	}
}

func TestDotVNNI4x8ZeroInputs(t *testing.T) {
	if !cpuSupportsKokoroVNNI256() {
		t.Skip("AVX-512 VNNI unavailable")
	}
	x := make([]int8, 64)
	w := make([]int8, 64)
	dst := make([]int32, 32)
	for i := range dst {
		dst[i] = 7
	}
	dotVNNI4x8(&x[0], 16, 16, &w[0], 0, 0, 16, &dst[0])
	for i, v := range dst {
		if v != 0 {
			t.Fatalf("taps=0 lane %d = %d", i, v)
		}
	}
	for i := range dst {
		dst[i] = 7
	}
	dotVNNI4x8(&x[0], 16, 16, &w[0], 0, 3, 0, &dst[0])
	for i, v := range dst {
		if v != 0 {
			t.Fatalf("n=0 lane %d = %d", i, v)
		}
	}
}

func TestDotVNNI4x8SignedCorrection(t *testing.T) {
	if !cpuSupportsKokoroVNNI256() {
		t.Skip("AVX-512 VNNI unavailable")
	}
	for _, n := range []int{16, 128} {
		for _, taps := range []int{1, 7} {
			for _, tapMul := range []int{1, 3} {
				posStride := n
				tapStride := n * tapMul
				x := make([]int8, 3*posStride+(taps-1)*tapStride+n)
				w := make([]int8, taps*8*n)
				for i := range x {
					x[i] = int8((i % 19) - 9)
				}
				for i := range w {
					w[i] = int8((i % 17) - 8)
				}
				// Extremes sit in lane 0 so a wrong bias (127 vs 128) cannot hide.
				x[0] = -128
				x[1] = 127
				w[0] = -128
				w[1] = 127
				dst := make([]int32, 32)
				dotVNNI4x8(&x[0], posStride, tapStride, &packVNNI8Shifted(w, taps, n)[0], (n/4)*32, taps, n, &dst[0])
				sums := sumVNNIRows(x, posStride, tapStride, taps, n)
				correctVNNISigned(dst, &sums)
				want := refVNNI4x8Signed(x, posStride, tapStride, w, taps, n)
				for p := 0; p < 4; p++ {
					for c := 0; c < 8; c++ {
						if dst[p*8+c] != want[p][c] {
							t.Fatalf("n=%d taps=%d tapMul=%d pos=%d ch=%d got=%d want=%d", n, taps, tapMul, p, c, dst[p*8+c], want[p][c])
						}
					}
				}
			}
		}
	}
}

func checkDotVNNI4x8(t *testing.T, n, taps, posStride, tapStride int) {
	t.Helper()
	x := make([]int8, 3*posStride+(taps-1)*tapStride+n)
	w := make([]int8, taps*8*n)
	for i := range x {
		x[i] = int8((i % 19) - 9)
	}
	for i := range w {
		w[i] = int8((i % 11) - 5)
	}
	dst := make([]int32, 32)
	dotVNNI4x8(&x[0], posStride, tapStride, &packVNNI8(w, taps, n)[0], (n/4)*32, taps, n, &dst[0])
	want := refVNNI4x8(x, posStride, tapStride, w, taps, n)
	for p := 0; p < 4; p++ {
		for c := 0; c < 8; c++ {
			if dst[p*8+c] != want[p][c] {
				t.Fatalf("n=%d taps=%d posStride=%d tapStride=%d pos=%d ch=%d got=%d want=%d", n, taps, posStride, tapStride, p, c, dst[p*8+c], want[p][c])
			}
		}
	}
}

func packVNNI8(w []int8, taps, n int) []int8 {
	pack := make([]int8, taps*(n/4)*32)
	for t := 0; t < taps; t++ {
		for g := 0; g < n/4; g++ {
			for c := 0; c < 8; c++ {
				for e := 0; e < 4; e++ {
					pack[(t*(n/4)+g)*32+c*4+e] = w[(t*8+c)*n+g*4+e]
				}
			}
		}
	}
	return pack
}

// packVNNI8Shifted stores uint8(w+128) in the VNNI layout. The low 8 bits of
// w+128 are the unsigned byte VPDPBUSD reads.
func packVNNI8Shifted(w []int8, taps, n int) []int8 {
	shifted := make([]int8, len(w))
	for i, v := range w {
		shifted[i] = int8(int(v) + 128)
	}
	return packVNNI8(shifted, taps, n)
}

func sumVNNIRows(x []int8, posStride, tapStride, taps, n int) [4]int32 {
	var sums [4]int32
	for p := 0; p < 4; p++ {
		var s int32
		for t := 0; t < taps; t++ {
			base := p*posStride + t*tapStride
			for k := 0; k < n; k++ {
				s += int32(x[base+k])
			}
		}
		sums[p] = s
	}
	return sums
}

func refVNNI4x8Signed(x []int8, posStride, tapStride int, w []int8, taps, n int) [4][8]int32 {
	var acc [4][8]int32
	for t := 0; t < taps; t++ {
		for p := 0; p < 4; p++ {
			base := p*posStride + t*tapStride
			for c := 0; c < 8; c++ {
				var s int32
				wb := (t*8 + c) * n
				for k := 0; k < n; k++ {
					s += int32(x[base+k]) * int32(w[wb+k])
				}
				acc[p][c] += s
			}
		}
	}
	return acc
}

func refVNNI4x8(x []int8, posStride, tapStride int, w []int8, taps, n int) [4][8]int32 {
	var acc [4][8]int32
	for t := 0; t < taps; t++ {
		for p := 0; p < 4; p++ {
			base := p*posStride + t*tapStride
			for c := 0; c < 8; c++ {
				var s int32
				wb := (t*8 + c) * n
				for k := 0; k < n; k++ {
					// VPDPBUSD: unsigned weight byte times signed activation.
					s += int32(x[base+k]) * int32(uint8(w[wb+k]))
				}
				acc[p][c] += s
			}
		}
	}
	return acc
}

func TestDotStridedFMA4x4Matches4x2(t *testing.T) {
	if !cpuSupportsKokoroAVX512VL() {
		t.Skip("AVX-512VL unavailable")
	}
	for _, n := range []int{16, 32, 48, 64, 128, 256} {
		for _, taps := range []int{1, 3, 7} {
			for _, xMul := range []int{1, 3} {
				xStride := n * xMul
				x := make([]float32, 4*n+(taps-1)*xStride+n)
				w := make([]float32, 4*taps*n)
				for i := range x {
					x[i] = float32((i%19)-9) * 0.013
				}
				for i := range w {
					w[i] = float32((i%11)-5) * 0.017
				}
				g0, g1, g2, g3, g4, g5, g6, g7, g8, g9, g10, g11, g12, g13, g14, g15 := dotStridedFMA4x4(x, xStride, w, n, taps*n, taps, n)
				got := []float32{g0, g1, g2, g3, g4, g5, g6, g7, g8, g9, g10, g11, g12, g13, g14, g15}
				a0, a1, a2, a3, a4, a5, a6, a7 := dotStridedFMA4x2(x, xStride, w, n, taps*n, taps, n)
				b0, b1, b2, b3, b4, b5, b6, b7 := dotStridedFMA4x2(x[2*n:], xStride, w, n, taps*n, taps, n)
				want := []float32{
					a0, a1, b0, b1,
					a2, a3, b2, b3,
					a4, a5, b4, b5,
					a6, a7, b6, b7,
				}
				for i := range got {
					// The 4x4 kernel keeps the same 8-lane partition per
					// (channel, position) and the same reduction tree as
					// the 4x2 one, so the two must be bit-identical.
					if got[i] != want[i] {
						t.Fatalf("n=%d taps=%d xMul=%d lane %d got=%v want=%v", n, taps, xMul, i, got[i], want[i])
					}
				}
			}
		}
	}
}

func TestDotStridedFMA4x4NegativeStrideMatchesFMA4(t *testing.T) {
	if !kokoroDot4x4 {
		t.Skip("4x4 off")
	}
	for _, tc := range []struct{ n, taps, stride, outC int }{
		{256, 2, 6, 128},
		{512, 2, 10, 256},
		{128, 3, 4, 128},
	} {
		n, taps := tc.n, tc.taps
		wStride := -tc.stride * tc.outC * n
		x := make([]float32, (4+taps)*n)
		w := make([]float32, (taps-1)*(-wStride)+4*n)
		for i := range x {
			x[i] = float32((i%19)-9) * 0.01
		}
		for i := range w {
			w[i] = float32((i%11)-5) * 0.02
		}
		wRow := w[(taps-1)*(-wStride):]
		var want [16]float32
		for p := 0; p < 4; p++ {
			r0, r1, r2, r3 := dotStridedFMA4(x[p*n:], n, wRow, wStride, n, taps, n)
			want[p] = r0
			want[4+p] = r1
			want[8+p] = r2
			want[12+p] = r3
		}
		g0, g1, g2, g3, g4, g5, g6, g7, g8, g9, g10, g11, g12, g13, g14, g15 := dotStridedFMA4x4(x, n, wRow, wStride, n, taps, n)
		got := [...]float32{g0, g1, g2, g3, g4, g5, g6, g7, g8, g9, g10, g11, g12, g13, g14, g15}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("n=%d taps=%d lane %d got %v want %v", n, taps, i, got[i], want[i])
			}
		}
	}
}

// TestSquareInplaceMatchesScalar pins the AVX2 square against the scalar
// loop. The kernel is a plain multiply, so the two must be bit-identical.
func TestSquareInplaceMatchesScalar(t *testing.T) {
	for _, n := range []int{0, 1, 7, 8, 9, 15, 16, 33, 64} {
		x := make([]float32, n)
		for i := range x {
			x[i] = float32((i%17)-8) * 0.125
		}
		want := make([]float32, n)
		for i, v := range x {
			want[i] = v * v
		}
		squareInplace(x)
		for i := range want {
			if x[i] != want[i] {
				t.Fatalf("n=%d at %d got=%v want=%v", n, i, x[i], want[i])
			}
		}
	}
}

// TestNormScaleScaledIntoMatchesScalar pins the fused AVX2+FMA body against
// the scalar fallback. The kernel computes (x-mean)*scale+beta under one
// FMA, while the fallback rounds the multiply and the add separately, so
// the two differ in the last float32 bits. closeEnough (1e-4) is the bound
// here for the same reason TestNormScaleInto uses it.
func TestNormScaleScaledIntoMatchesScalar(t *testing.T) {
	const mean, scale, beta, a = 0.3, 1.7, -0.2, 0.9
	for _, n := range []int{0, 1, 7, 8, 9, 15, 16, 33, 64} {
		x := make([]float32, n)
		for i := range x {
			x[i] = float32((i%23)-11) * 0.05
		}
		dst := make([]float32, n)
		scaled := make([]float32, n)
		wantDst := make([]float32, n)
		wantScaled := make([]float32, n)
		for i, v := range x {
			d := (v-mean)*scale + beta
			wantDst[i] = d
			wantScaled[i] = a * d
		}
		normScaleScaledInto(dst, scaled, x, mean, scale, beta, a)
		requireSliceClose(t, dst, wantDst)
		requireSliceClose(t, scaled, wantScaled)
	}
}
