//go:build arm64

package tensor

// multiDot4 computes 4 dots of consecutive A rows against the same B vector.
// a layout: [4][K] row-major contiguous; b is [K]; out receives 4 results.
// On ARM64 NEON, B is loaded once per 4-wide chunk and reused across the 4 A rows.
func multiDot4(out *[4]float32, a, b []float32, K int) {
	if K >= 4 && len(a) >= 4*K && len(b) >= K {
		multiDot4NEON(out, &a[0], &b[0], K)
		return
	}
	multiDot4Scalar(out, a, b, K)
}

// multiDot8 is the 8-row micro-kernel (better B amortization when M is large).
func multiDot8(out *[8]float32, a, b []float32, K int) {
	if K >= 4 && len(a) >= 8*K && len(b) >= K {
		multiDot8NEON(out, &a[0], &b[0], K)
		return
	}
	var d0, d1 [4]float32
	multiDot4(&d0, a[:4*K], b, K)
	multiDot4(&d1, a[4*K:8*K], b, K)
	out[0], out[1], out[2], out[3] = d0[0], d0[1], d0[2], d0[3]
	out[4], out[5], out[6], out[7] = d1[0], d1[1], d1[2], d1[3]
}

//go:noescape
func multiDot4NEON(out *[4]float32, a, b *float32, K int)

//go:noescape
func multiDot8NEON(out *[8]float32, a, b *float32, K int)

// multiDot4DualB: 4 A rows × 2 B with NEON dual-B kernel.
func multiDot4DualB(out *[8]float32, a, b0, b1 []float32, K int) {
	if K >= 4 && len(a) >= 4*K && len(b0) >= K && len(b1) >= K {
		multiDot4DualBNEON(out, &a[0], &b0[0], &b1[0], K)
		return
	}
	var d0, d1 [4]float32
	multiDot4(&d0, a, b0, K)
	multiDot4(&d1, a, b1, K)
	out[0], out[1], out[2], out[3] = d0[0], d0[1], d0[2], d0[3]
	out[4], out[5], out[6], out[7] = d1[0], d1[1], d1[2], d1[3]
}

//go:noescape
func multiDot4DualBNEON(out *[8]float32, a, b0, b1 *float32, K int)

// multiDot8DualBNEON computes 8 A rows against 2 B columns in one pass.
//
//go:noescape
func multiDot8DualBNEON(out0, out1 *[8]float32, a, b0, b1 *float32, K int)

func multiDot8DualB(out0, out1 *[8]float32, a, b0, b1 []float32, K int) {
	if K >= 8 && K%8 == 0 && len(a) >= 8*K && len(b0) >= K && len(b1) >= K {
		multiDot8DualBNEON(out0, out1, &a[0], &b0[0], &b1[0], K)
		return
	}
	multiDot4DualB(out0, a[:4*K], b0, b1, K)
	multiDot4DualB(out1, a[4*K:8*K], b0, b1, K)
}

func multiDot2DualB(out *[4]float32, a, b0, b1 []float32, K int) {
	*out = [4]float32{}
	for k := 0; k < K; k++ {
		x0, x1 := a[k], a[K+k]
		out[0] += x0 * b0[k]
		out[1] += x1 * b0[k]
		out[2] += x0 * b1[k]
		out[3] += x1 * b1[k]
	}
}

// useTripleK is every width the fused NEON triple kernel covers. That kernel
// keeps each A chunk in register across three B columns. The old dual-plus-one
// reload stays for the short tail widths.
func useTripleK(K int) bool {
	return K >= 16 && K%4 == 0
}

func multiDot4TripleB(out *[12]float32, a, b0, b1, b2 []float32, K int) {
	if K >= 4 && len(a) >= 4*K && len(b0) >= K && len(b1) >= K && len(b2) >= K {
		multiDot4TripleBNEON(out, &a[0], &b0[0], &b1[0], &b2[0], K)
		return
	}
	var d8 [8]float32
	var d4 [4]float32
	multiDot4DualB(&d8, a, b0, b1, K)
	multiDot4(&d4, a, b2, K)
	out[0], out[1], out[2], out[3] = d8[0], d8[1], d8[2], d8[3]
	out[4], out[5], out[6], out[7] = d8[4], d8[5], d8[6], d8[7]
	out[8], out[9], out[10], out[11] = d4[0], d4[1], d4[2], d4[3]
}

//go:noescape
func multiDot4TripleBNEON(out *[12]float32, a, b0, b1, b2 *float32, K int)

// multiDot3TripleBNEON computes 3 A rows against 3 B columns (M-tail rows).
// out uses the multiDot4TripleB layout for rows 0..2: out[0:3], out[4:7],
// out[8:11]; the fourth-row slots are left untouched.
//
//go:noescape
func multiDot3TripleBNEON(out *[12]float32, a, b0, b1, b2 *float32, K int)

// multiDotTailTripleB computes the 3 B columns against the padded 4-row M-tail
// panel, where only rem (1..4) rows are live. rem<=3 runs the 3-row NEON
// kernel so the zero-padded row is not multiplied; rem==4 uses the 4-row
// kernel. Output layout matches multiDot4TripleB for rows 0..rem-1.
func multiDotTailTripleB(out *[12]float32, a, b0, b1, b2 []float32, K, rem int) {
	if rem <= 3 && K >= 4 && len(a) >= 3*K && len(b0) >= K && len(b1) >= K && len(b2) >= K {
		multiDot3TripleBNEON(out, &a[0], &b0[0], &b1[0], &b2[0], K)
		return
	}
	multiDot4TripleB(out, a, b0, b1, b2, K)
}

// multiDot4SixBNEON / multiDot3SixBNEON compute 4 (or 3) A rows against 6 B
// columns in one NEON pass: out0 = columns 0..2, out1 = columns 3..5, each in
// the multiDot4TripleB layout.
//
//go:noescape
func multiDot4SixBNEON(out0, out1 *[12]float32, a, b0, b1, b2, b3, b4, b5 *float32, K int)

//go:noescape
func multiDot3SixBNEON(out0, out1 *[12]float32, a, b0, b1, b2, b3, b4, b5 *float32, K int)

// multiDotTailSixB computes the padded 4-row M-tail panel (rem 1..4 live rows)
// against 6 B columns as two 3-column groups. rem<=3 runs the 3-row six-column
// NEON kernel (skipping the zero-padded row), rem==4 the 4-row one; both pair
// two triples so the 4-cycle FMA latency chain that bounds the 3-column kernel
// is amortised over twice the work.
func multiDotTailSixB(out0, out1 *[12]float32, a, b0, b1, b2, b3, b4, b5 []float32, K, rem int) {
	if K >= 4 && len(a) >= 4*K &&
		len(b0) >= K && len(b1) >= K && len(b2) >= K &&
		len(b3) >= K && len(b4) >= K && len(b5) >= K {
		if rem <= 3 {
			multiDot3SixBNEON(out0, out1, &a[0], &b0[0], &b1[0], &b2[0], &b3[0], &b4[0], &b5[0], K)
		} else {
			multiDot4SixBNEON(out0, out1, &a[0], &b0[0], &b1[0], &b2[0], &b3[0], &b4[0], &b5[0], K)
		}
		return
	}
	multiDotTailTripleB(out0, a, b0, b1, b2, K, rem)
	multiDotTailTripleB(out1, a, b3, b4, b5, K, rem)
}

// multiDotRow12BNEON computes 1 A row against 12 B columns: out[j] =
// dot(a, b_j) in the same NEON accumulator model as the 6-column tail
// kernels' row 0, flat in column order. Requires K % 8 == 0.
//
//go:noescape
func multiDotRow12BNEON(out *[12]float32, a, b0, b1, b2, b3, b4, b5, b6, b7, b8, b9, b10, b11 *float32, K int)

// multiDotRow12B runs the 1-row 12-column kernel for a single live M-tail row
// against 12 consecutive B panel columns starting at t. Returns false when
// the shape cannot use it (callers fall back to the 6-column tail kernels).
func multiDotRow12B(out *[12]float32, a, panel []float32, t, K int) bool {
	if K < 8 || K&7 != 0 || t < 0 || len(a) < K || len(panel) < (t+12)*K {
		return false
	}
	base := panel[t*K:]
	multiDotRow12BNEON(out, &a[0],
		&base[0], &base[K], &base[2*K], &base[3*K], &base[4*K], &base[5*K],
		&base[6*K], &base[7*K], &base[8*K], &base[9*K], &base[10*K], &base[11*K], K)
	return true
}

// MultiDot4TripleB is the public API for 4 A x 3 B micro-kernel.
func MultiDot4TripleB(out *[12]float32, a, b0, b1, b2 []float32, K int) {
	multiDot4TripleB(out, a, b0, b1, b2, K)
}

// multiDot8TripleBNEON computes 8 A rows against 3 B columns in one pass.
//
//go:noescape
func multiDot8TripleBNEON(out0, out1 *[12]float32, a, b0, b1, b2 *float32, K int)

func multiDot8TripleB(out0, out1 *[12]float32, a, b0, b1, b2 []float32, K int) {
	if K >= 8 && K%8 == 0 && len(a) >= 8*K && len(b0) >= K && len(b1) >= K && len(b2) >= K {
		multiDot8TripleBNEON(out0, out1, &a[0], &b0[0], &b1[0], &b2[0], K)
		return
	}
	multiDot4TripleB(out0, a[:4*K], b0, b1, b2, K)
	multiDot4TripleB(out1, a[4*K:8*K], b0, b1, b2, K)
}

// multiDot8TripleStoreNEON is the fused 8-row x 3-column NEON GEMM epilogue:
// the same 8-wide K accumulation model as multiDot8TripleBNEON, then bias add,
// epilogue (0 plain, 1 ReLU, 2 residual accumulate) and strided stores in one
// assembly call. out points at &out[m*N+n]; stride is the row stride in bytes.
//
//go:noescape
func multiDot8TripleStoreNEON(out *float32, a, b0, b1, b2 *float32, stride, K, mode int, bn0, bn1, bn2 float32)

// multiDot8TripleGroupNEON runs nTrip consecutive 8x3 triples against one
// 8-row A panel in a single call: per triple the same accumulation model and
// epilogue as multiDot8TripleStoreNEON, so the output is bit-identical to
// nTrip calls at columns n, n+3, ... against consecutive panel rows. out
// points at &out[m*N+n]; panel at the first of 3*nTrip packed B rows; bias
// at &bias[n]; stride is N*4 bytes; nTrip >= 1.
//
//go:noescape
func multiDot8TripleGroupNEON(out, a, panel, bias *float32, stride, K, nTrip, mode int)

// multiDot8TripleFused validates the shape and runs the fused NEON epilogue
// kernel. The output is bit-identical to multiDot8TripleB followed by the
// matching storeTriple4* helper (same accumulation order, bias add, rounding).
// n >= 0 and n+3 <= N already imply N > 0.
func multiDot8TripleFused(out, a, b0, b1, b2 []float32, m, n, N, K int, bn0, bn1, bn2 float32, mode int) bool {
	if K < 8 || K&7 != 0 || m < 0 || n < 0 || n+3 > N ||
		len(a) < 8*K || len(b0) < K || len(b1) < K || len(b2) < K {
		return false
	}
	if len(out) < (m+8)*N {
		return false
	}
	multiDot8TripleStoreNEON(&out[m*N+n], &a[0], &b0[0], &b1[0], &b2[0], N*4, K, mode, bn0, bn1, bn2)
	return true
}

// multiDot8TripleGroup validates a run of nTrip consecutive triples against
// one 8-row A panel and runs the multi-triple NEON kernel. panel is the first
// of the 3*nTrip packed B rows; bias is the full bias slice indexed from n.
func multiDot8TripleGroup(out, a, panel, bias []float32, m, n, N, K, nTrip, mode int) bool {
	cols := 3 * nTrip
	if K < 8 || K&7 != 0 || m < 0 || n < 0 || nTrip < 1 || n+cols > N ||
		len(a) < 8*K || len(panel) < cols*K || len(bias) < n+cols {
		return false
	}
	if len(out) < (m+8)*N {
		return false
	}
	multiDot8TripleGroupNEON(&out[m*N+n], &a[0], &panel[0], &bias[n], N*4, K, nTrip, mode)
	return true
}

func multiDot8TripleReLU(out, a, b0, b1, b2 []float32, m, n, N, K int, bn0, bn1, bn2 float32) bool {
	return multiDot8TripleFused(out, a, b0, b1, b2, m, n, N, K, bn0, bn1, bn2, tripleStoreReLU)
}

func multiDot8TriplePlain(out, a, b0, b1, b2 []float32, m, n, N, K int, bn0, bn1, bn2 float32) bool {
	return multiDot8TripleFused(out, a, b0, b1, b2, m, n, N, K, bn0, bn1, bn2, tripleStorePlain)
}

func multiDot8TripleAccum(out, a, b0, b1, b2 []float32, m, n, N, K int, bn0, bn1, bn2 float32) bool {
	return multiDot8TripleFused(out, a, b0, b1, b2, m, n, N, K, bn0, bn1, bn2, tripleStoreAccum)
}

func multiDot8TripleArgmax(bestV []float32, bestI []int, a, b0, b1, b2 []float32, n, K int, bn0, bn1, bn2 float32) bool {
	return false
}

func multiDot8DualArgmax(bestV []float32, bestI []int, a, b0, b1 []float32, n, K int, bn0, bn1 float32) bool {
	return false
}

func multiDot8DualPlain(out, a, b0, b1 []float32, m, n, N, K int, bn0, bn1 float32) bool {
	return false
}

func multiDot8DualReLU(out, a, b0, b1 []float32, m, n, N, K int, bn0, bn1 float32) bool {
	return false
}

func multiDot4Scalar(out *[4]float32, a, b []float32, K int) {
	var s0, s1, s2, s3 float32
	k := 0
	for ; k+3 < K; k += 4 {
		for i := 0; i < 4; i++ {
			bk := b[k+i]
			s0 += a[k+i] * bk
			s1 += a[K+k+i] * bk
			s2 += a[2*K+k+i] * bk
			s3 += a[3*K+k+i] * bk
		}
	}
	for ; k < K; k++ {
		bk := b[k]
		s0 += a[k] * bk
		s1 += a[K+k] * bk
		s2 += a[2*K+k] * bk
		s3 += a[3*K+k] * bk
	}
	out[0], out[1], out[2], out[3] = s0, s1, s2, s3
}
