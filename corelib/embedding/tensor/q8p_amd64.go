//go:build amd64

package tensor

import (
	"os"
	"strings"
)

// Q8P ISA selection (MACLAW_Q8P_ISA=avx512|avxvnni|avx2|off). Empty = best
// available. MACLAW_Q8P=0 forces off (same as ISA=off).
const (
	q8pISAOff = iota
	q8pISAAVX2
	q8pISAAVXVNNI
	q8pISAAVX512
)

var (
	q8pISA    = resolveQ8PISA()
	enableQ8P = q8pISA != q8pISAOff
)

func resolveQ8PISA() int {
	if os.Getenv("MACLAW_Q8P") == "0" {
		return q8pISAOff
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MACLAW_Q8P_ISA"))) {
	case "off", "0", "none":
		return q8pISAOff
	case "avx512":
		if hasAVX512VNNI {
			return q8pISAAVX512
		}
		return q8pISAOff
	case "avxvnni":
		if hasAVXVNNI {
			return q8pISAAVXVNNI
		}
		return q8pISAOff
	case "avx2":
		if hasAVX2andFMA {
			return q8pISAAVX2
		}
		return q8pISAOff
	}
	// Auto: AVX-512 VNNI > AVX-VNNI > AVX2.
	if hasAVX512VNNI {
		return q8pISAAVX512
	}
	if hasAVXVNNI {
		return q8pISAAVXVNNI
	}
	if hasAVX2andFMA {
		return q8pISAAVX2
	}
	return q8pISAOff
}

// Q8PAvailable reports whether an assembly Q8P kernel is usable.
func Q8PAvailable() bool { return enableQ8P }

// Q8PISAName returns the active ISA ("avx512", "avxvnni", "avx2", or "off").
func Q8PISAName() string {
	switch q8pISA {
	case q8pISAAVX512:
		return "avx512"
	case q8pISAAVXVNNI:
		return "avxvnni"
	case q8pISAAVX2:
		return "avx2"
	default:
		return "off"
	}
}

// forceQ8PISAForTest overrides ISA selection after init (tests only).
func forceQ8PISAForTest(name string) {
	os.Setenv("MACLAW_Q8P_ISA", name)
	if name == "off" || name == "0" || name == "none" {
		os.Setenv("MACLAW_Q8P", "0")
	} else {
		os.Unsetenv("MACLAW_Q8P")
	}
	q8pISA = resolveQ8PISA()
	enableQ8P = q8pISA != q8pISAOff
}

//go:noescape
func q8pTile4x32VNNI(out *float32, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb int)

//go:noescape
func q8pTile4x32AVXVNNI(out *float32, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb int)

//go:noescape
func q8pTile4x32AVX2(out *float32, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb int)

func q8pTileAsm(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p int) bool {
	if !enableQ8P {
		return false
	}
	nb := w.NB
	K := w.K
	_ = act.Q[(m0+3)*K+K-1]
	_ = act.S[(m0+3)*nb+nb-1]
	_ = act.C[(m0+3)*nb+nb-1]
	_ = w.QB[(p+1)*nb*1024-1]
	_ = w.SB[(p+1)*nb*32-1]
	aq, ac, as := &act.Q[m0*K], &act.C[m0*nb], &act.S[m0*nb]
	qb, sb := &w.QB[p*nb*1024], &w.SB[p*nb*32]
	nbStride := nb * 4
	switch q8pISA {
	case q8pISAAVX512:
		q8pTile4x32VNNI(&out[0], aq, K, ac, as, nbStride, qb, sb, nb)
	case q8pISAAVXVNNI:
		q8pTile4x32AVXVNNI(&out[0], aq, K, ac, as, nbStride, qb, sb, nb)
	case q8pISAAVX2:
		q8pTile4x32AVX2(&out[0], aq, K, ac, as, nbStride, qb, sb, nb)
	default:
		return false
	}
	return true
}

//go:noescape
func q8pTileRowsVNNI(out *float32, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb, rows int)

func q8pTileTailAsm(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p, rows int) bool {
	if q8pISA != q8pISAAVX512 || rows <= 0 || rows >= 4 || act.X2 || w.I8MM || w.Signed {
		return false
	}
	nb := w.NB
	K := w.K
	last := m0 + rows - 1
	_ = act.Q[last*K+K-1]
	_ = act.S[last*nb+nb-1]
	_ = act.C[last*nb+nb-1]
	_ = w.QB[(p+1)*nb*1024-1]
	_ = w.SB[(p+1)*nb*32-1]
	q8pTileRowsVNNI(&out[0], &act.Q[m0*K], K, &act.C[m0*nb], &act.S[m0*nb], nb*4, &w.QB[p*nb*1024], &w.SB[p*nb*32], nb, rows)
	return true
}

//go:noescape
func q8pTileRowsTwoVNNI(out1, out2 *float32, aq1 *int8, ac1 *int32, as1 *float32, aq2 *int8, ac2 *int32, as2 *float32, kStride, nbStride int, qb *byte, sb *float32, nb, rows int)

// q8pTileTailTwoAsm writes both activations of a 1- or 2-row group in one
// weight sweep. False keeps the two separate tile calls.
func q8pTileTailTwoAsm(dst1, dst2 *[128]float32, a1, a2 *Q8Act, w *Q8Packed, m0, p, rows int) bool {
	if q8pISA != q8pISAAVX512 || (rows != 1 && rows != 2) || a1.X2 || a2.X2 || w.I8MM || w.Signed {
		return false
	}
	if a2.M != a1.M || a2.K != a1.K || a1.K != w.K {
		return false
	}
	nb := w.NB
	K := w.K
	last := m0 + rows - 1
	_ = a1.Q[last*K+K-1]
	_ = a1.S[last*nb+nb-1]
	_ = a1.C[last*nb+nb-1]
	_ = a2.Q[last*K+K-1]
	_ = a2.S[last*nb+nb-1]
	_ = a2.C[last*nb+nb-1]
	_ = w.QB[(p+1)*nb*1024-1]
	_ = w.SB[(p+1)*nb*32-1]
	q8pTileRowsTwoVNNI(&dst1[0], &dst2[0],
		&a1.Q[m0*K], &a1.C[m0*nb], &a1.S[m0*nb],
		&a2.Q[m0*K], &a2.C[m0*nb], &a2.S[m0*nb],
		K, nb*4, &w.QB[p*nb*1024], &w.SB[p*nb*32], nb, rows)
	return true
}

//go:noescape
func q8pAdd32AVX2(dst, src *float32)

//go:noescape
func q8pAdd32AVX512(dst, src *float32)

//go:noescape
func q8pTile4x32VNNIStore(out *float32, outStrideBytes int, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb int)

//go:noescape
func q8pTile4x32VNNIAdd(out *float32, outStrideBytes int, aq *int8, kStride int, ac *int32, as *float32, nbStride int, qb *byte, sb *float32, nb int)

// q8pTileFusable reports whether the fused 4-row store/add kernels apply.
func q8pTileFusable(act *Q8Act, w *Q8Packed, m0 int) bool {
	return q8pISA == q8pISAAVX512 && enableQ8P && act != nil && w != nil &&
		act.M-m0 >= 4 && !act.X2 && !w.I8MM && !w.Signed
}

// q8pTileStoreAsm writes a 4-row tile straight into out (plain overwrite).
func q8pTileStoreAsm(out []float32, act *Q8Act, w *Q8Packed, m0, p, N int) bool {
	if !q8pTileFusable(act, w, m0) {
		return false
	}
	nb, K := w.NB, w.K
	_ = out[(m0+3)*N+p*32+31]
	_ = act.Q[(m0+3)*K+K-1]
	_ = act.S[(m0+3)*nb+nb-1]
	_ = act.C[(m0+3)*nb+nb-1]
	_ = w.QB[(p+1)*nb*1024-1]
	_ = w.SB[(p+1)*nb*32-1]
	q8pTile4x32VNNIStore(&out[m0*N+p*32], N*4, &act.Q[m0*K], K,
		&act.C[m0*nb], &act.S[m0*nb], nb*4, &w.QB[p*nb*1024], &w.SB[p*nb*32], nb)
	return true
}

// q8pTileAddAsm adds a 4-row tile into out (second pass / residual accum).
func q8pTileAddAsm(out []float32, act *Q8Act, w *Q8Packed, m0, p, N int) bool {
	if !q8pTileFusable(act, w, m0) {
		return false
	}
	nb, K := w.NB, w.K
	_ = out[(m0+3)*N+p*32+31]
	_ = act.Q[(m0+3)*K+K-1]
	_ = act.S[(m0+3)*nb+nb-1]
	_ = act.C[(m0+3)*nb+nb-1]
	_ = w.QB[(p+1)*nb*1024-1]
	_ = w.SB[(p+1)*nb*32-1]
	q8pTile4x32VNNIAdd(&out[m0*N+p*32], N*4, &act.Q[m0*K], K,
		&act.C[m0*nb], &act.S[m0*nb], nb*4, &w.QB[p*nb*1024], &w.SB[p*nb*32], nb)
	return true
}

//go:noescape
func q8pEpi32AVX2(dst, src, bias *float32, mode int)

//go:noescape
func q8pEpi32AVX512(dst, src, bias *float32, mode int)

// q8pEpi32Asm runs the 32-wide bias/ReLU/accumulate store. mode bit0 = relu,
// bit1 = accum (dst+src); bias is always non-nil here (q8pWrite32 handles the
// nil-bias arms itself).
func q8pEpi32Asm(dst, src, bias []float32, relu, accum bool) bool {
	if !hasAVX2andFMA || len(dst) < 32 || len(src) < 32 || len(bias) < 32 {
		return false
	}
	_ = dst[31]
	_ = src[31]
	_ = bias[31]
	mode := 0
	if relu {
		mode |= 1
	}
	if accum {
		mode |= 2
	}
	if hasAVX512 {
		q8pEpi32AVX512(&dst[0], &src[0], &bias[0], mode)
	} else {
		q8pEpi32AVX2(&dst[0], &src[0], &bias[0], mode)
	}
	return true
}

func q8pAdd32Asm(dst, src []float32) bool {
	if !hasAVX2andFMA {
		return false
	}
	if hasAVX512 {
		q8pAdd32AVX512(&dst[0], &src[0])
		return true
	}
	q8pAdd32AVX2(&dst[0], &src[0])
	return true
}

//go:noescape
func q8pQuantizeResidualAVX512(q *int8, s *float32, c *int32, a *float32, qIn *int8, sIn *float32, nBlocks int)

//go:noescape
func q8pQuantizeResidualAVX2(q *int8, s *float32, c *int32, a *float32, qIn *int8, sIn *float32, nBlocks int)

func quantizeQ8ResidualAsm(dst *Q8Act, a []float32, src *Q8Act) bool {
	if !enableQ8P {
		return false
	}
	nb := dst.M * dst.NB
	if nb == 0 {
		return true
	}
	_ = a[nb*32-1]
	_ = src.Q[nb*32-1]
	_ = src.S[nb-1]
	_ = dst.Q[nb*32-1]
	_ = dst.S[nb-1]
	_ = dst.C[nb-1]
	switch q8pISA {
	case q8pISAAVX512:
		q8pQuantizeResidualAVX512(&dst.Q[0], &dst.S[0], &dst.C[0], &a[0], &src.Q[0], &src.S[0], nb)
	case q8pISAAVXVNNI, q8pISAAVX2:
		q8pQuantizeResidualAVX2(&dst.Q[0], &dst.S[0], &dst.C[0], &a[0], &src.Q[0], &src.S[0], nb)
	default:
		return false
	}
	return true
}

//go:noescape
func q8pQuantizeAVX512(q *int8, s *float32, c *int32, a *float32, nBlocks int)

//go:noescape
func q8pQuantizeAVX2(q *int8, s *float32, c *int32, a *float32, nBlocks int)

func quantizeQ8ActAsm(dst *Q8Act, a []float32, M, K int) bool {
	nb := M * (K / 32)
	if !enableQ8P || nb == 0 {
		return false
	}
	_ = a[nb*32-1]
	_ = dst.Q[nb*32-1]
	_ = dst.S[nb-1]
	_ = dst.C[nb-1]
	switch q8pISA {
	case q8pISAAVX512:
		q8pQuantizeAVX512(&dst.Q[0], &dst.S[0], &dst.C[0], &a[0], nb)
	case q8pISAAVXVNNI, q8pISAAVX2:
		q8pQuantizeAVX2(&dst.Q[0], &dst.S[0], &dst.C[0], &a[0], nb)
	default:
		return false
	}
	return true
}

//go:noescape
func attnWSum128AVX512(out *float32, w *float32, v *float32, rows, strideBytes int, scale float32)

func attnWSum128Asm(out, w, v []float32, rows, stride int, scale float32) bool {
	if !hasAVX512 || rows <= 0 {
		return false
	}
	_ = out[127]
	_ = w[rows-1]
	_ = v[(rows-1)*stride+127]
	attnWSum128AVX512(&out[0], &w[0], &v[0], rows, stride*4, scale)
	return true
}

//go:noescape
func attnDots128AVX512(out *float32, q *float32, k *float32, n, strideBytes int, scale float32)

func attnDots128Asm(out, q, k []float32, n, stride int, scale float32) bool {
	if n <= 0 {
		return true
	}
	// AVX2's four-pass dot was slower than vek for the short heads this
	// model actually runs, so only AVX-512 replaces the per-key call.
	if !hasAVX512 {
		return false
	}
	_ = out[n-1]
	_ = q[127]
	_ = k[(n-1)*stride+127]
	attnDots128AVX512(&out[0], &q[0], &k[0], n, stride*4, scale)
	return true
}

func quantizeQ8ActX2Asm(dst *Q8Act, a []float32, M, K int) bool { return false }
