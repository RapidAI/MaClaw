//go:build amd64

package tensor

func q8pFFNAvailable() bool {
	return q8pFuseAvailable() && siluQuantAsmAvailable()
}

// q8pFFNTileFill computes the rows×32 float tile of act·w + act2·w for row
// group m0 and panel p. rows==4 runs the fused AVX-512 store/add kernels
// straight into the caller's scratch with a 32-float (128-byte) row stride;
// shorter groups use the tail tile helpers and sum the two terms in the same
// order as the separate store-then-add pass.
func q8pFFNTileFill(dst *[128]float32, act, act2 *Q8Act, w *Q8Packed, m0, p, rows int) {
	if rows == 4 {
		nb := w.NB
		K := w.K
		_ = act.Q[(m0+3)*K+K-1]
		_ = act.S[(m0+3)*nb+nb-1]
		_ = act.C[(m0+3)*nb+nb-1]
		_ = act2.Q[(m0+3)*K+K-1]
		_ = act2.S[(m0+3)*nb+nb-1]
		_ = act2.C[(m0+3)*nb+nb-1]
		_ = w.QB[(p+1)*nb*1024-1]
		_ = w.SB[(p+1)*nb*32-1]
		q8pTile4x32VNNIStore(&dst[0], 128, &act.Q[m0*K], K,
			&act.C[m0*nb], &act.S[m0*nb], nb*4,
			&w.QB[p*nb*1024], &w.SB[p*nb*32], nb)
		q8pTile4x32VNNIAdd(&dst[0], 128, &act2.Q[m0*K], K,
			&act2.C[m0*nb], &act2.S[m0*nb], nb*4,
			&w.QB[p*nb*1024], &w.SB[p*nb*32], nb)
		return
	}
	var t1, t2 [128]float32
	if (rows == 1 || rows == 2) && q8pTileTailTwoAsm(&t1, &t2, act, act2, w, m0, p, rows) {
		for i := 0; i < rows*32; i++ {
			dst[i] = t1[i] + t2[i]
		}
		return
	}
	q8pTile(&t1, act, w, m0, p, rows)
	q8pTile(&t2, act2, w, m0, p, rows)
	for i := 0; i < rows*32; i++ {
		dst[i] = t1[i] + t2[i]
	}
}

// q8pFFNTile produces the finished quantized activation blocks for one unit:
// gate and up tiles, silu(gate)*up, then one two-pass quantizer call per row's
// 32-float block. The single-block quantizer call is stateless across blocks,
// so its bytes equal the full-row call used by SiLUMulQuantTwoPass.
func q8pFFNTile(dst1, dst2 *Q8Act, act, act2 *Q8Act, wg, wu *Q8Packed, m0, p, rows int) {
	var g, u, z [128]float32
	q8pFFNTileFill(&g, act, act2, wg, m0, p, rows)
	q8pFFNTileFill(&u, act, act2, wu, m0, p, rows)
	siluMulToAVX512(&z[0], &g[0], &u[0], rows*32)
	N := wg.N
	nb := N / 32
	for r := 0; r < rows; r++ {
		row := m0 + r
		o := row*N + p*32
		so := row*nb + p
		q8pQuantizeTwoPassAVX512(&dst1.Q[o], &dst1.S[so], &dst1.C[so],
			&dst2.Q[o], &dst2.S[so], &dst2.C[so], &z[r*32], 1)
	}
}
