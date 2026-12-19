//go:build arm64

package tensor

import (
	"fmt"
	"math"
	"testing"
)

func sameBits(a, b float32) bool {
	return math.Float32bits(a) == math.Float32bits(b)
}

// TestSoftmaxInplaceInvASM_BitExact pins the arm64 NEON softmax to the scalar
// path: softmaxExp4NEON is bit-identical per element to fastExp, and the Go
// sum pass keeps the scalar grouping order, so scores and 1/sum match exactly.
func TestSoftmaxInplaceInvASM_BitExact(t *testing.T) {
	for _, n := range []int{4, 7, 8, 15, 16, 97, 107, 512} {
		src := make([]float32, n)
		for i := range src {
			src[i] = float32(math.Sin(float64(i)*0.37))*4 - float32(i%7)*0.5
		}
		a := append([]float32(nil), src...)
		b := append([]float32(nil), src...)
		invA := softmaxInplaceInvASM(a)
		invB := softmaxInplaceInvScalar(b)
		if !sameBits(invA, invB) {
			t.Fatalf("n=%d inv: got %x want %x", n, math.Float32bits(invA), math.Float32bits(invB))
		}
		for i := range a {
			if !sameBits(a[i], b[i]) {
				t.Fatalf("n=%d idx %d: got %g want %g", n, i, a[i], b[i])
			}
		}
	}
}

// TestFSMNElementwiseNEON_BitExact verifies the arm64 NEON fmadd/mul/add
// kernels reproduce the scalar Go expressions bit-for-bit (same FMA rounding).
func TestFSMNElementwiseNEON_BitExact(t *testing.T) {
	for _, n := range []int{4, 7, 16, 20, 36, 512, 513} {
		mk := func(seed int) []float32 {
			s := make([]float32, n)
			for i := range s {
				s[i] = float32((i*7+seed)%23-11) * 0.13
			}
			return s
		}
		a0, a1, a2, a3, b := mk(1), mk(2), mk(3), mk(4), mk(5)
		o0, o1, o2, o3 := mk(6), mk(7), mk(8), mk(9)
		r0 := append([]float32(nil), o0...)
		r1 := append([]float32(nil), o1...)

		// FmaddInto / FmaddPlusOneInto
		FmaddInto(o0, a0, b)
		for i := range r0 {
			r0[i] += a0[i] * b[i]
		}
		FmaddPlusOneInto(o1, a0, b)
		for i := range r1 {
			r1[i] += a0[i]*b[i] + a0[i]
		}
		// Mul2/Fmadd2/FmaddPlusOne2 on fresh copies
		m0, m1 := append([]float32(nil), o2...), append([]float32(nil), o3...)
		s0, s1 := append([]float32(nil), o2...), append([]float32(nil), o3...)
		Mul2Into(m0, m1, a0, a1, b)
		for i := range s0 {
			s0[i], s1[i] = a0[i]*b[i], a1[i]*b[i]
		}
		Fmadd2Into(m0, m1, a0, a1, b)
		for i := range s0 {
			s0[i] += a0[i] * b[i]
			s1[i] += a1[i] * b[i]
		}
		FmaddPlusOne2Into(m0, m1, a0, a1, b)
		for i := range s0 {
			bp1 := b[i] + 1
			s0[i] += a0[i] * bp1
			s1[i] += a1[i] * bp1
		}
		// Mul4/Fmadd4/FmaddPlusOne4
		q0, q1, q2, q3 := append([]float32(nil), o0...), append([]float32(nil), o1...), append([]float32(nil), o2...), append([]float32(nil), o3...)
		p0, p1, p2, p3 := append([]float32(nil), o0...), append([]float32(nil), o1...), append([]float32(nil), o2...), append([]float32(nil), o3...)
		Mul4Into(q0, q1, q2, q3, a0, a1, a2, a3, b)
		for i := range p0 {
			p0[i], p1[i], p2[i], p3[i] = a0[i]*b[i], a1[i]*b[i], a2[i]*b[i], a3[i]*b[i]
		}
		Fmadd4Into(q0, q1, q2, q3, a0, a1, a2, a3, b)
		for i := range p0 {
			p0[i] += a0[i] * b[i]
			p1[i] += a1[i] * b[i]
			p2[i] += a2[i] * b[i]
			p3[i] += a3[i] * b[i]
		}
		FmaddPlusOne4Into(q0, q1, q2, q3, a0, a1, a2, a3, b)
		for i := range p0 {
			bp1 := b[i] + 1
			p0[i] += a0[i] * bp1
			p1[i] += a1[i] * bp1
			p2[i] += a2[i] * bp1
			p3[i] += a3[i] * bp1
		}
		// AddInto / Add2Into
		d0, d1 := append([]float32(nil), o0...), append([]float32(nil), o1...)
		AddInto(d0, a0)
		Add2Into(d1, a0, a1)
		e0, e1 := append([]float32(nil), o0...), append([]float32(nil), o1...)
		for i := range e0 {
			e0[i] += a0[i]
			e1[i] += a0[i] + a1[i]
		}
		for i := 0; i < n; i++ {
			if !sameBits(o0[i], r0[i]) || !sameBits(o1[i], r1[i]) {
				t.Fatalf("n=%d fmadd idx %d", n, i)
			}
			if !sameBits(m0[i], s0[i]) || !sameBits(m1[i], s1[i]) {
				t.Fatalf("n=%d fmadd2 idx %d", n, i)
			}
			if !sameBits(q0[i], p0[i]) || !sameBits(q1[i], p1[i]) || !sameBits(q2[i], p2[i]) || !sameBits(q3[i], p3[i]) {
				t.Fatalf("n=%d fmadd4 idx %d", n, i)
			}
			if !sameBits(d0[i], e0[i]) || !sameBits(d1[i], e1[i]) {
				t.Fatalf("n=%d add idx %d", n, i)
			}
		}
	}
}

// TestLayerNormAffineNEON_BitExact checks the NEON affine pass against the
// scalar loop (FSUBS, FMULS, FMADDS) for the 512/560 shapes and short tails.
func TestLayerNormAffineNEON_BitExact(t *testing.T) {
	for _, dim := range []int{16, 37, 100, 512, 560} {
		src := make([]float32, dim)
		w := make([]float32, dim)
		b := make([]float32, dim)
		for i := range src {
			src[i] = float32(i%17)*0.11 - 0.83
			w[i] = 0.9 + float32(i%7)*0.03
			b[i] = float32(i%5)*0.02 - 0.03
		}
		got := make([]float32, dim)
		want := make([]float32, dim)
		mean, invStd := float32(0.0123), float32(1.732)
		lnAffineNEONAsm(got, src, w, b, dim, mean, invStd)
		lnAffineNScalar(want, src, w, b, dim, mean, invStd)
		for i := range got {
			if !sameBits(got[i], want[i]) {
				t.Fatalf("dim=%d idx %d: got %g want %g", dim, i, got[i], want[i])
			}
		}
		// Full LayerNormBias512 path matches scalar stats + scalar affine.
		if dim == 512 {
			dst := make([]float32, 512)
			dstRef := make([]float32, 512)
			LayerNormBias512(dst, src, w, b)
			const invDim = float32(1.0 / 512.0)
			sum, sumsq := sumSumsq512Scalar(src)
			m := sum * invDim
			v := sumsq*invDim - m*m
			if v < 0 {
				v = 0
			}
			lnAffine512Scalar(dstRef, src, w, b, m, invSqrt32LN(v+1e-5))
			for i := range dst {
				if !sameBits(dst[i], dstRef[i]) {
					t.Fatalf("LayerNormBias512 idx %d: got %g want %g", i, dst[i], dstRef[i])
				}
			}
		}
	}
}

// TestMultiDot4TripleBNEON_BitExact pins the 4-row x 3-col Q8 panel kernel
// to the NEON accumulator model: four independent 4-float lanes per dot
// (FMA in K order), pairwise horizontal reduction, then scalar tail with
// separate multiply and add. Covers K%8 == 4 and K%4 != 0 tails.
func TestMultiDot4TripleBNEON_BitExact(t *testing.T) {
	for _, K := range []int{4, 5, 6, 7, 8, 9, 11, 12, 13, 16, 20, 36, 512, 513} {
		a := make([]float32, 4*K)
		var bs [3][]float32
		for i := range a {
			a[i] = float32(int(i%17)-8) * 0.1875
		}
		for j := 0; j < 3; j++ {
			bs[j] = make([]float32, K)
			for i := range bs[j] {
				bs[j][i] = float32(int((i+3*j)%19)-9) * (0.0625 + float32(j)*0.03125)
			}
		}
		var got [12]float32
		multiDot4TripleBNEON(&got, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], K)
		for j := 0; j < 3; j++ {
			for r := 0; r < 4; r++ {
				var l0, l1, l2, l3 float32
				k := 0
				for ; k+3 < K; k += 4 {
					base := r*K + k
					l0 += a[base] * bs[j][k]
					l1 += a[base+1] * bs[j][k+1]
					l2 += a[base+2] * bs[j][k+2]
					l3 += a[base+3] * bs[j][k+3]
				}
				want := (l0 + l1) + (l2 + l3)
				for ; k < K; k++ {
					p := a[r*K+k] * bs[j][k]
					want = float32(float64(want) + float64(p))
				}
				if !sameBits(got[j*4+r], want) {
					t.Fatalf("K=%d B%d row%d: got %x (%g) want %x (%g)", K, j, r,
						math.Float32bits(got[j*4+r]), got[j*4+r], math.Float32bits(want), want)
				}
			}
		}
	}
}

// TestMultiDot3TripleBNEON_BitExact pins the 3-row x 3-col Q8 tail kernel to
// the same NEON accumulator model as the 4-row kernel (FMA in K order,
// pairwise horizontal reduction, scalar multiply-then-add tail), checks that
// the unused fourth-row slots stay untouched, and checks multiDotTailTripleB
// for every rem 1..4 against the same model.
func TestMultiDot3TripleBNEON_BitExact(t *testing.T) {
	const sentinel = 0x7FC00001 // quiet NaN payload; must survive when unused
	for _, K := range []int{4, 5, 6, 7, 8, 9, 11, 12, 13, 16, 20, 36, 512, 513} {
		a := make([]float32, 4*K)
		var bs [3][]float32
		for i := range a {
			a[i] = float32(int(i%17)-8) * 0.1875
		}
		for j := 0; j < 3; j++ {
			bs[j] = make([]float32, K)
			for i := range bs[j] {
				bs[j][i] = float32(int((i+3*j)%19)-9) * (0.0625 + float32(j)*0.03125)
			}
		}
		want := func(row, j int) float32 {
			var l0, l1, l2, l3 float32
			k := 0
			for ; k+3 < K; k += 4 {
				base := row*K + k
				l0 += a[base] * bs[j][k]
				l1 += a[base+1] * bs[j][k+1]
				l2 += a[base+2] * bs[j][k+2]
				l3 += a[base+3] * bs[j][k+3]
			}
			v := (l0 + l1) + (l2 + l3)
			for ; k < K; k++ {
				p := a[row*K+k] * bs[j][k]
				v = float32(float64(v) + float64(p))
			}
			return v
		}

		var got [12]float32
		for i := range got {
			got[i] = math.Float32frombits(sentinel)
		}
		multiDot3TripleBNEON(&got, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], K)
		for j := 0; j < 3; j++ {
			for r := 0; r < 3; r++ {
				if w := want(r, j); !sameBits(got[j*4+r], w) {
					t.Fatalf("3row K=%d B%d row%d: got %x (%g) want %x (%g)", K, j, r,
						math.Float32bits(got[j*4+r]), got[j*4+r], math.Float32bits(w), w)
				}
			}
			if math.Float32bits(got[j*4+3]) != sentinel {
				t.Fatalf("3row K=%d B%d wrote unused row slot: %x", K, j, math.Float32bits(got[j*4+3]))
			}
		}

		for rem := 1; rem <= 4; rem++ {
			for i := range got {
				got[i] = math.Float32frombits(sentinel)
			}
			multiDotTailTripleB(&got, a, bs[0], bs[1], bs[2], K, rem)
			for j := 0; j < 3; j++ {
				for r := 0; r < rem; r++ {
					if w := want(r, j); !sameBits(got[j*4+r], w) {
						t.Fatalf("tail rem=%d K=%d B%d row%d: got %x want %x", rem, K, j, r,
							math.Float32bits(got[j*4+r]), math.Float32bits(w))
					}
				}
				if rem <= 3 && math.Float32bits(got[j*4+3]) != sentinel {
					t.Fatalf("tail rem=%d K=%d B%d wrote unused row slot", rem, K, j)
				}
			}
		}
	}
}

// TestMultiDotSixBNEON_BitExact pins the six-column tail kernels (4-row and
// 3-row) and multiDotTailSixB to the same NEON accumulator model as the
// 3-column kernels, and checks the untouched fourth-row slots.
func TestMultiDotSixBNEON_BitExact(t *testing.T) {
	const sentinel = 0x7FC00001
	for _, K := range []int{4, 5, 6, 7, 8, 9, 11, 12, 13, 16, 20, 36, 512, 513} {
		a := make([]float32, 4*K)
		var bs [6][]float32
		for i := range a {
			a[i] = float32(int(i%17)-8) * 0.1875
		}
		for j := 0; j < 6; j++ {
			bs[j] = make([]float32, K)
			for i := range bs[j] {
				bs[j][i] = float32(int((i+3*j)%19)-9) * (0.0625 + float32(j)*0.03125)
			}
		}
		want := func(row, j int) float32 {
			var l0, l1, l2, l3 float32
			k := 0
			for ; k+3 < K; k += 4 {
				base := row*K + k
				l0 += a[base] * bs[j][k]
				l1 += a[base+1] * bs[j][k+1]
				l2 += a[base+2] * bs[j][k+2]
				l3 += a[base+3] * bs[j][k+3]
			}
			v := (l0 + l1) + (l2 + l3)
			for ; k < K; k++ {
				p := a[row*K+k] * bs[j][k]
				v = float32(float64(v) + float64(p))
			}
			return v
		}
		checkOut := func(tag string, out0, out1 *[12]float32, rowsLive int) {
			for j := 0; j < 6; j++ {
				out := out0
				jj := j
				if j >= 3 {
					out = out1
					jj = j - 3
				}
				for r := 0; r < rowsLive; r++ {
					if w := want(r, j); !sameBits(out[jj*4+r], w) {
						t.Fatalf("%s K=%d col%d row%d: got %x (%g) want %x (%g)", tag, K, j, r,
							math.Float32bits(out[jj*4+r]), out[jj*4+r], math.Float32bits(w), w)
					}
				}
				if rowsLive <= 3 && math.Float32bits(out[jj*4+3]) != sentinel {
					t.Fatalf("%s K=%d col%d wrote unused row slot", tag, K, j)
				}
			}
		}
		var o0, o1 [12]float32
		fill := func() {
			for i := range o0 {
				o0[i] = math.Float32frombits(sentinel)
				o1[i] = math.Float32frombits(sentinel)
			}
		}
		fill()
		multiDot4SixBNEON(&o0, &o1, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], &bs[3][0], &bs[4][0], &bs[5][0], K)
		checkOut("4six", &o0, &o1, 4)

		fill()
		multiDot3SixBNEON(&o0, &o1, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], &bs[3][0], &bs[4][0], &bs[5][0], K)
		checkOut("3six", &o0, &o1, 3)

		for rem := 1; rem <= 4; rem++ {
			fill()
			multiDotTailSixB(&o0, &o1, a, bs[0], bs[1], bs[2], bs[3], bs[4], bs[5], K, rem)
			checkOut(fmt.Sprintf("tailsix rem=%d", rem), &o0, &o1, rem)
		}
	}
}

// TestDequantRowScaledNEON_BitExact pins the scaled dequant NEON kernel to
// dequantRowScaledScalar for a range of block counts (odd/even, K512/K2048
// panels), a non-zero row offset and the int8 range edges.
func TestDequantRowScaledNEON_BitExact(t *testing.T) {
	for _, nBlocks := range []int{1, 2, 3, 4, 5, 7, 8, 9, 15, 16, 17, 63, 64} {
		rowBytes := nBlocks * q8BlockBytes
		data := make([]byte, 2*rowBytes)
		for i := range data {
			data[i] = byte((i*37)%251 - 125)
		}
		data[2] = 0x80            // int8 -128 in the first block
		data[rowBytes-1] = 0x7F   // int8 127 at the end of row 0
		data[rowBytes+2] = 0x7F   // int8 127 in the first block of row 1
		data[2*rowBytes-1] = 0x80 // int8 -128 at the end of row 1
		scales := make([]float32, 2*nBlocks)
		for i := range scales {
			scales[i] = float32(i%5-2)*0.375 + 0.0625
		}
		for _, row := range []int{0, 1} {
			rowOff := row * rowBytes
			sc := scales[row*nBlocks : (row+1)*nBlocks]
			got := make([]float32, nBlocks*q8BlockSize)
			want := make([]float32, nBlocks*q8BlockSize)
			dequantRowScaledASM(got, data, &sc[0], rowOff, nBlocks)
			dequantRowScaledScalar(want, data, sc, rowOff, nBlocks)
			for i := range want {
				if !sameBits(got[i], want[i]) {
					t.Fatalf("row=%d nBlocks=%d idx %d: got %x (%g) want %x (%g)", row, nBlocks, i,
						math.Float32bits(got[i]), got[i], math.Float32bits(want[i]), want[i])
				}
			}
		}
	}
}

// TestWsumBatched8Add128DualNEON_BitExact pins the 8-row x 128-lane dual
// weighted-sum NEON kernel to two fused multiply-adds per element, in the
// order o += va*wa[t]; o += vb*wb[t] (same rounding as the scalar Go model),
// and checks every row/weight pairing across the full 128-float row.
func TestWsumBatched8Add128DualNEON_BitExact(t *testing.T) {
	const dim = 128
	o := make([][]float32, 8)
	want := make([][]float32, 8)
	for q := 0; q < 8; q++ {
		o[q] = make([]float32, dim)
		want[q] = make([]float32, dim)
		for i := 0; i < dim; i++ {
			v := float32(math.Sin(float64(q*3+i)*0.17)) * 2.3
			o[q][i] = v
			want[q][i] = v
		}
	}
	va := make([]float32, dim)
	vb := make([]float32, dim)
	for i := 0; i < dim; i++ {
		va[i] = float32(math.Sin(float64(i)*0.31)) + float32(i%5)*0.17
		vb[i] = float32(math.Cos(float64(i)*0.23)) - float32(i%7)*0.11
	}
	var wa, wb [8]float32
	for q := 0; q < 8; q++ {
		wa[q] = float32(0.13+float64(q)*0.071) * float32(1-2*(q%2))
		wb[q] = float32(-0.09+float64(q)*0.053) * float32(2*(q%3)-1)
	}
	wsumBatched8Add128DualNEON(&o[0][0], &o[1][0], &o[2][0], &o[3][0],
		&o[4][0], &o[5][0], &o[6][0], &o[7][0], &va[0], &vb[0], &wa[0], &wb[0])
	for q := 0; q < 8; q++ {
		for i := 0; i < dim; i++ {
			want[q][i] += va[i] * wa[q]
			want[q][i] += vb[i] * wb[q]
			if !sameBits(o[q][i], want[q][i]) {
				t.Fatalf("row %d idx %d: got %x (%g) want %x (%g)", q, i,
					math.Float32bits(o[q][i]), o[q][i],
					math.Float32bits(want[q][i]), want[q][i])
			}
		}
	}
}

// TestMultiDotRow12BNEON_BitExact pins the 1-row x 12-column NEON tail kernel
// to the same NEON accumulator model as the 6-column tail kernels' row 0 and
// to their row-0 values, covers multiDotRow12B's panel slice arithmetic, and
// checks that unsupported shapes decline the kernel.
func TestMultiDotRow12BNEON_BitExact(t *testing.T) {
	for _, K := range []int{8, 16, 24, 64, 512, 2048} {
		a := make([]float32, 4*K)
		for i := range a {
			a[i] = float32(math.Sin(float64(i)*0.13))*1.7 + float32(i%7)*0.11
		}
		var bs [12][]float32
		for j := 0; j < 12; j++ {
			bs[j] = make([]float32, K)
			for i := range bs[j] {
				bs[j][i] = float32(math.Cos(float64(i*3+j)*0.07)) * 0.9
			}
		}
		want := func(j int) float32 {
			var l0, l1, l2, l3 float32
			for k := 0; k < K; k += 4 {
				l0 += a[k] * bs[j][k]
				l1 += a[k+1] * bs[j][k+1]
				l2 += a[k+2] * bs[j][k+2]
				l3 += a[k+3] * bs[j][k+3]
			}
			return (l0 + l1) + (l2 + l3)
		}
		var p0, p1, q0, q1 [12]float32
		multiDot3SixBNEON(&p0, &p1, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], &bs[3][0], &bs[4][0], &bs[5][0], K)
		multiDot3SixBNEON(&q0, &q1, &a[0], &bs[6][0], &bs[7][0], &bs[8][0], &bs[9][0], &bs[10][0], &bs[11][0], K)
		var got [12]float32
		multiDotRow12BNEON(&got, &a[0], &bs[0][0], &bs[1][0], &bs[2][0], &bs[3][0], &bs[4][0], &bs[5][0],
			&bs[6][0], &bs[7][0], &bs[8][0], &bs[9][0], &bs[10][0], &bs[11][0], K)
		for j := 0; j < 12; j++ {
			if w := want(j); !sameBits(got[j], w) {
				t.Fatalf("row12 K=%d col%d: got %x (%g) want %x (%g)", K, j, math.Float32bits(got[j]), got[j], math.Float32bits(w), w)
			}
			var ref float32
			switch {
			case j < 3:
				ref = p0[j*4]
			case j < 6:
				ref = p1[(j-3)*4]
			case j < 9:
				ref = q0[(j-6)*4]
			default:
				ref = q1[(j-9)*4]
			}
			if !sameBits(got[j], ref) {
				t.Fatalf("row12 K=%d col%d: got %x six3 row0 %x", K, j, math.Float32bits(got[j]), math.Float32bits(ref))
			}
		}
		// multiDotRow12B: 16-column panel, 12 columns starting at t=4.
		const nt = 16
		panel := make([]float32, nt*K)
		for j := 0; j < 12; j++ {
			copy(panel[(4+j)*K:(5+j)*K], bs[j])
		}
		var gotB [12]float32
		if !multiDotRow12B(&gotB, a, panel, 4, K) {
			t.Fatalf("multiDotRow12B rejected K=%d", K)
		}
		for j := 0; j < 12; j++ {
			if !sameBits(gotB[j], got[j]) {
				t.Fatalf("row12B K=%d col%d: got %x want %x", K, j, math.Float32bits(gotB[j]), math.Float32bits(got[j]))
			}
		}
	}
	var sink [12]float32
	for _, K := range []int{4, 12, 20} {
		if multiDotRow12B(&sink, make([]float32, 4*K), make([]float32, 12*K), 0, K) {
			t.Fatalf("multiDotRow12B accepted unsupported K=%d", K)
		}
	}
}
