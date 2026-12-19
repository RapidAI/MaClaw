//go:build arm64

package tensor

import "unsafe"

// q8MultiDot4 fuses Q8 dequant of one B row with 4 dots against consecutive A rows.
// a is [4][K] contiguous, K = nBlocks*32. Avoids materializing the dequant buffer.
func q8MultiDot4(out *[4]float32, a []float32, data []byte, row, nBlocks, K int) {
	if nBlocks > 0 && len(a) >= 4*K {
		rowOff := row * nBlocks * q8BlockBytes
		q8MultiDot4NEON(out, &a[0], K, &data[0], rowOff, nBlocks)
		return
	}
	q8MultiDot4Scalar(out, a, data, row, nBlocks, K)
}

// q8ScaledRowReady reports whether t has prepared f32 scales and data for row.
func q8ScaledRowReady(t *Q8Tensor, row, nBlocks int) bool {
	if nBlocks <= 0 || row < 0 {
		return false
	}
	return len(t.Scales) >= (row+1)*nBlocks && len(t.Data) >= (row+1)*nBlocks*q8BlockBytes
}

// q8PanelAccumEligible reports whether the arm64 dequant-once panel path
// should replace the fused Q8 residual-accumulate path. Scoped to wide K
// (FFN-down K=2048): the fused 16-row loop re-dequantizes every B row once per
// A panel (7x at ~103 frames), while a 6-column float panel dequantizes each
// row once and runs the triple/dual NEON kernels across all A rows.
func q8PanelAccumEligible(M, N, K, nBlocks int) bool {
	return M >= 8 && N >= 16 && K > 1024 && K%q8BlockSize == 0 && K == nBlocks*q8BlockSize
}

func q8MultiDot4T(out *[4]float32, a []float32, t *Q8Tensor, row, nBlocks, K int) {
	if K >= 4 && K >= nBlocks*q8BlockSize && len(a) >= 4*K && q8ScaledRowReady(t, row, nBlocks) {
		buf, pooled := getQ8DequantBuf(K)
		dequantRowScaledASM(buf, t.Data, &t.Scales[row*nBlocks], row*nBlocks*q8BlockBytes, nBlocks)
		multiDot4NEON(out, &a[0], &buf[0], K)
		putQ8DequantBuf(buf, pooled)
		return
	}
	q8MultiDot4(out, a, t.Data, row, nBlocks, K)
}

// q8MultiDot8 fuses Q8 dequant with 8 dots.
func q8MultiDot8(out *[8]float32, a []float32, data []byte, row, nBlocks, K int) {
	if nBlocks > 0 && len(a) >= 8*K {
		rowOff := row * nBlocks * q8BlockBytes
		q8MultiDot8NEON(out, &a[0], K, &data[0], rowOff, nBlocks)
		return
	}
	var d0, d1 [4]float32
	q8MultiDot4(&d0, a[:4*K], data, row, nBlocks, K)
	q8MultiDot4(&d1, a[4*K:8*K], data, row, nBlocks, K)
	out[0], out[1], out[2], out[3] = d0[0], d0[1], d0[2], d0[3]
	out[4], out[5], out[6], out[7] = d1[0], d1[1], d1[2], d1[3]
}

func q8MultiDot8T(out *[8]float32, a []float32, t *Q8Tensor, row, nBlocks, K int) {
	if K >= 4 && K >= nBlocks*q8BlockSize && len(a) >= 8*K && q8ScaledRowReady(t, row, nBlocks) {
		buf, pooled := getQ8DequantBuf(K)
		dequantRowScaledASM(buf, t.Data, &t.Scales[row*nBlocks], row*nBlocks*q8BlockBytes, nBlocks)
		multiDot8NEON(out, &a[0], &buf[0], K)
		putQ8DequantBuf(buf, pooled)
		return
	}
	q8MultiDot8(out, a, t.Data, row, nBlocks, K)
}

//go:noescape
func q8MultiDot4NEON(out *[4]float32, a *float32, K int, data *byte, rowOff, nBlocks int)

//go:noescape
func q8MultiDot8NEON(out *[8]float32, a *float32, K int, data *byte, rowOff, nBlocks int)

func q8MultiDot4Scalar(out *[4]float32, a []float32, data []byte, row, nBlocks, K int) {
	buf, bufPool := getQ8DequantBuf(K)
	dequantRowInto(data, row, nBlocks, buf)
	multiDot4(out, a, buf, K)
	putQ8DequantBuf(buf, bufPool)
}

// q8DualMultiDot4: dequant two B rows then dual F32 multiDot (NEON fused dual later).
func q8DualMultiDot4(out *[8]float32, a []float32, data []byte, row0, row1, nBlocks, K int) {
	buf, bufPool := getQ8DequantBuf(2 * K)
	dequantRowInto(data, row0, nBlocks, buf[:K])
	dequantRowInto(data, row1, nBlocks, buf[K:2*K])
	multiDot4DualB(out, a, buf[:K], buf[K:2*K], K)
	putQ8DequantBuf(buf, bufPool)
}

func q8DualMultiDot4T(out *[8]float32, a []float32, t *Q8Tensor, row0, row1, nBlocks, K int) {
	if K >= 4 && K >= nBlocks*q8BlockSize && len(a) >= 4*K && q8ScaledRowReady(t, row0, nBlocks) && q8ScaledRowReady(t, row1, nBlocks) {
		buf, pooled := getQ8DequantBuf(2 * K)
		dequantRowScaledASM(buf[:K], t.Data, &t.Scales[row0*nBlocks], row0*nBlocks*q8BlockBytes, nBlocks)
		dequantRowScaledASM(buf[K:2*K], t.Data, &t.Scales[row1*nBlocks], row1*nBlocks*q8BlockBytes, nBlocks)
		multiDot4DualBNEON(out, &a[0], &buf[0], &buf[K], K)
		putQ8DequantBuf(buf, pooled)
		return
	}
	q8DualMultiDot4(out, a, t.Data, row0, row1, nBlocks, K)
}

func q8DualMultiDot2T(out *[4]float32, a []float32, t *Q8Tensor, row0, row1, nBlocks, K int) {
	s0, s1 := DotQ8RowDualScaled(a[:K], t, row0, row1)
	t0, t1 := DotQ8RowDualScaled(a[K:2*K], t, row0, row1)
	out[0], out[1], out[2], out[3] = s0, t0, s1, t1
}

func q8DualMultiDot8(out0, out1 *[8]float32, a []float32, data []byte, row0, row1, nBlocks, K int) {
	q8DualMultiDot4(out0, a[:4*K], data, row0, row1, nBlocks, K)
	q8DualMultiDot4(out1, a[4*K:8*K], data, row0, row1, nBlocks, K)
}

func q8DualMultiDot8T(out0, out1 *[8]float32, a []float32, t *Q8Tensor, row0, row1, nBlocks, K int) {
	if K >= 8 && K%8 == 0 && K >= nBlocks*q8BlockSize && len(a) >= 8*K && q8ScaledRowReady(t, row0, nBlocks) && q8ScaledRowReady(t, row1, nBlocks) {
		// Dequant both B rows once and reuse them for the 8-row A panel.
		buf, pooled := getQ8DequantBuf(2 * K)
		dequantRowScaledASM(buf[:K], t.Data, &t.Scales[row0*nBlocks], row0*nBlocks*q8BlockBytes, nBlocks)
		dequantRowScaledASM(buf[K:2*K], t.Data, &t.Scales[row1*nBlocks], row1*nBlocks*q8BlockBytes, nBlocks)
		multiDot8DualBNEON(out0, out1, &a[0], &buf[0], &buf[K], K)
		putQ8DequantBuf(buf, pooled)
		return
	}
	q8DualMultiDot8(out0, out1, a, t.Data, row0, row1, nBlocks, K)
}

// q8DualMultiDot16T dequantizes two scaled B rows once and applies them to
// two 8-row A panels (16 A rows total, FFN-down 16-row outer loop).
func q8DualMultiDot16T(out00, out01, out10, out11 *[8]float32, a0, a1 []float32, t *Q8Tensor, row0, row1, nBlocks, K int) bool {
	if K < 8 || K%8 != 0 || K < nBlocks*q8BlockSize || len(a0) < 8*K || len(a1) < 8*K ||
		!q8ScaledRowReady(t, row0, nBlocks) || !q8ScaledRowReady(t, row1, nBlocks) {
		return false
	}
	buf, pooled := getQ8DequantBuf(2 * K)
	dequantRowScaledASM(buf[:K], t.Data, &t.Scales[row0*nBlocks], row0*nBlocks*q8BlockBytes, nBlocks)
	dequantRowScaledASM(buf[K:2*K], t.Data, &t.Scales[row1*nBlocks], row1*nBlocks*q8BlockBytes, nBlocks)
	multiDot8DualBNEON(out00, out01, &a0[0], &buf[0], &buf[K], K)
	multiDot8DualBNEON(out10, out11, &a1[0], &buf[0], &buf[K], K)
	putQ8DequantBuf(buf, pooled)
	return true
}

func dualOutGemmDual8(gate, up, a []float32, wG, wU *Q8Tensor, M, N, K, ns, ne, nBlocks int) int {
	return 0
}

func packedQKVGemmaShort(q, k, v, a []float32, wq, wk, wv *Q8Tensor, seq, maxWorkers int) bool {
	return false
}

func packedDualOutGemmaShort(gate, up, a []float32, wG, wU *Q8Tensor, seq, maxWorkers int) bool {
	return false
}

func rmsResidualGemmaShort(x, a, y []float32, b *Q8Tensor, wRMS []float32, seq, N, K int, eps float32, maxWorkers int) bool {
	return false
}

func q8DualMultiDot3T(out *[8]float32, a []float32, t *Q8Tensor, row0, row1, nBlocks, K int) bool {
	return false
}

func q8QuadMultiDot3(out *[12]float32, a []float32, t *Q8Tensor, row0, nBlocks, K int) bool {
	return false
}

func q8TryDual8AccumN512(out, a []float32, t *Q8Tensor, m, n, nBlocks, K int, bn0, bn1 float32) bool {
	return false
}

func tryFusedAccumVNNI(out, a []float32, b *Q8Tensor, bias []float32, M, ns, ne, nBlocks int) bool {
	return false
}

func tryGemmaFusedPlain(out, a []float32, b *Q8Tensor, M, N, K, ns, ne int) bool {
	return false
}

func q8DualOut4T(outG, outU *[8]float32, a []float32, wG, wU *Q8Tensor, row0, row1, nBlocks, K int) bool {
	return false
}

func dualOutVNNIM4(gate, up, a []float32, wG, wU *Q8Tensor, N, ns, ne, nBlocks int) bool {
	return false
}

func gemmaDualOutM3N24(gate, up, a []float32, wG, wU *Q8Tensor, N, ns, ne int) bool {
	return false
}

func q8TripleMultiDot4T(out *[12]float32, a []float32, t *Q8Tensor, row0, row1, row2, nBlocks, K int) {
	var d8 [8]float32
	var d4 [4]float32
	q8DualMultiDot4T(&d8, a, t, row0, row1, nBlocks, K)
	q8MultiDot4T(&d4, a, t, row2, nBlocks, K)
	out[0], out[1], out[2], out[3] = d8[0], d8[1], d8[2], d8[3]
	out[4], out[5], out[6], out[7] = d8[4], d8[5], d8[6], d8[7]
	out[8], out[9], out[10], out[11] = d4[0], d4[1], d4[2], d4[3]
}

func q8TripleMultiDot8T(out0, out1 *[12]float32, a []float32, t *Q8Tensor, row0, row1, row2, nBlocks, K int) {
	q8TripleMultiDot4T(out0, a[:4*K], t, row0, row1, row2, nBlocks, K)
	q8TripleMultiDot4T(out1, a[4*K:8*K], t, row0, row1, row2, nBlocks, K)
}

func dotQ8RowDual(a []float32, data []byte, row0, row1, nBlocks int) (float32, float32) {
	return DotQ8Row(a, data, row0, nBlocks), DotQ8Row(a, data, row1, nBlocks)
}

// dotQ8RowScaledNEON computes the dot product of a with one Q8 row using
// prepared f32 block scales.
//
//go:noescape
func dotQ8RowScaledNEON(a []float32, data []byte, scales *float32, rowOff, nBlocks int) float32

// dotQ8RowScaledDualNEON dots a against two Q8 rows, loading a once per block.
//
//go:noescape
func dotQ8RowScaledDualNEON(out *[2]float32, a *float32, data *byte, scales0, scales1 *float32, rowOff0, rowOff1, nBlocks int)

func dotQ8RowScaled(a []float32, data []byte, scales *float32, rowOff, nBlocks int) float32 {
	if nBlocks > 0 && scales != nil && len(a) >= nBlocks*q8BlockSize &&
		rowOff >= 0 && rowOff+nBlocks*q8BlockBytes <= len(data) {
		return dotQ8RowScaledNEON(a, data, scales, rowOff, nBlocks)
	}
	return dotQ8RowScaledScalar(a, data, unsafe.Slice(scales, nBlocks), rowOff, nBlocks)
}

func dotQ8RowDualScaled(a []float32, data []byte, scales []float32, row0, row1, nBlocks int) (float32, float32) {
	if nBlocks > 0 && row0 >= 0 && row1 >= 0 && len(a) >= nBlocks*q8BlockSize {
		need := (row0 + 1) * nBlocks
		if (row1+1)*nBlocks > need {
			need = (row1 + 1) * nBlocks
		}
		rowBytes := nBlocks * q8BlockBytes
		off0, off1 := row0*rowBytes, row1*rowBytes
		if len(scales) >= need && off0+rowBytes <= len(data) && off1+rowBytes <= len(data) {
			var out [2]float32
			dotQ8RowScaledDualNEON(&out, &a[0], &data[0],
				&scales[row0*nBlocks], &scales[row1*nBlocks], off0, off1, nBlocks)
			return out[0], out[1]
		}
	}
	s0 := dotQ8RowScaledScalar(a, data, scales[row0*nBlocks:(row0+1)*nBlocks], row0*nBlocks*q8BlockBytes, nBlocks)
	s1 := dotQ8RowScaledScalar(a, data, scales[row1*nBlocks:(row1+1)*nBlocks], row1*nBlocks*q8BlockBytes, nBlocks)
	return s0, s1
}

func dotQ8RowScaledScalar(a []float32, data []byte, scales []float32, rowOff, nBlocks int) float32 {
	var sum float32
	for b := 0; b < nBlocks; b++ {
		scale := scales[b]
		base := b * q8BlockSize
		qOff := rowOff + b*q8BlockBytes + 2
		var blockSum float32
		for i := 0; i < q8BlockSize; i++ {
			blockSum += float32(int8(data[qOff+i])) * a[base+i]
		}
		sum += scale * blockSum
	}
	return sum
}
