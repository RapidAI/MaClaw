//go:build arm64

package tensor

import (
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
	for _, n := range []int{4, 7, 16, 512, 513} {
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
