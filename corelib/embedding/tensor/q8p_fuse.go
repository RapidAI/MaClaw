package tensor

// Fused activation pipelines around the Q8P two-pass quantizers.
//
// QuantizeQ8ActTwoPassParallel produces both int8 terms (and their block
// scales / VNNI corrections) from ONE read of the float activation: the
// residual is computed from the int32 quantized values still in registers.
// RMSNormQuantTwoPass goes one step further and folds the activation RMSNorm
// into that block loop, so the normalized float row is never written to
// memory for the QKV and gate/up projections.
//
// Both produce the exact bytes of the separate phases: same kernels on the
// same float values, same block arithmetic and reduction order.

func prepQ8ActDims(d *Q8Act, M, K, nb int) {
	mp := (M + 3) &^ 3
	d.M, d.Mpad, d.K, d.NB = M, mp, K, nb
	if cap(d.Q) < mp*K {
		d.Q = make([]int8, mp*K)
	}
	d.Q = d.Q[:mp*K]
	if cap(d.S) < mp*nb {
		d.S = make([]float32, mp*nb)
	}
	d.S = d.S[:mp*nb]
	if cap(d.C) < mp*nb {
		d.C = make([]int32, mp*nb)
	}
	d.C = d.C[:mp*nb]
	d.X2 = false
}

// QuantizeQ8ActTwoPassParallel quantizes a[M×K] into dst1 and its residual
// a − dequant(dst1) into dst2 in one pass over a. Rows split across up to
// maxWorkers pool workers; the output bytes match
// QuantizeQ8ActParallel followed by QuantizeQ8ActResidualParallel. dst1 and
// dst2 must be distinct buffers. False means this build has no fused kernel
// (or dst1 aliases dst2) and the caller keeps two passes.
func QuantizeQ8ActTwoPassParallel(dst1, dst2 *Q8Act, a []float32, M, K, maxWorkers int) bool {
	if !q8pFuseAvailable() || dst1 == nil || dst2 == nil || dst1 == dst2 || M <= 0 || K <= 0 || K%32 != 0 ||
		len(a) < M*K {
		return false
	}
	nb := K / 32
	mp := (M + 3) &^ 3
	prepQ8ActDims(dst1, M, K, nb)
	prepQ8ActDims(dst2, M, K, nb)
	if maxWorkers == 1 || M < 4 || M*nb < q8pQuantParallelMinBlocks {
		quantTwoPassRowAsm(dst1.Q[:M*K], dst1.S[:M*nb], dst1.C[:M*nb],
			dst2.Q[:M*K], dst2.S[:M*nb], dst2.C[:M*nb], a[:M*K], M*nb)
	} else {
		ParallelRangesSteal(M, maxWorkers, func(r0, r1 int) {
			m := r1 - r0
			quantTwoPassRowAsm(dst1.Q[r0*K:r1*K], dst1.S[r0*nb:r1*nb], dst1.C[r0*nb:r1*nb],
				dst2.Q[r0*K:r1*K], dst2.S[r0*nb:r1*nb], dst2.C[r0*nb:r1*nb],
				a[r0*K:r1*K], m*nb)
		})
	}
	if mp > M {
		clear(dst1.Q[M*K:])
		clear(dst1.S[M*nb:])
		clear(dst1.C[M*nb:])
		clear(dst2.Q[M*K:])
		clear(dst2.S[M*nb:])
		clear(dst2.C[M*nb:])
	}
	return true
}

// RMSNormQuantTwoPass computes out = RMSNorm(x)·weight for M rows of K and
// quantizes out into dst1 plus its residual into dst2, block by block, without
// materializing the normalized float rows. x and weight are read-only and
// dst1/dst2 must be distinct buffers. The quantized bytes match RMSNormRows
// followed by the two quantizers. False means this build has no fused kernel
// (or dst1 aliases dst2); the caller keeps the phases.
func RMSNormQuantTwoPass(dst1, dst2 *Q8Act, x, weight []float32, M, K int, eps float32, maxWorkers int) bool {
	if !q8pFuseAvailable() || dst1 == nil || dst2 == nil || dst1 == dst2 || M <= 0 || K <= 0 || K%32 != 0 || K%16 != 0 ||
		len(x) < M*K || len(weight) < K {
		return false
	}
	nb := K / 32
	mp := (M + 3) &^ 3
	prepQ8ActDims(dst1, M, K, nb)
	prepQ8ActDims(dst2, M, K, nb)
	runRange := func(r0, r1 int) {
		for r := r0; r < r1; r++ {
			rmsNormQuantRowCall(
				dst1.Q[r*K:(r+1)*K], dst1.S[r*nb:(r+1)*nb], dst1.C[r*nb:(r+1)*nb],
				dst2.Q[r*K:(r+1)*K], dst2.S[r*nb:(r+1)*nb], dst2.C[r*nb:(r+1)*nb],
				x[r*K:(r+1)*K], weight, nb, eps)
		}
	}
	if maxWorkers == 1 || M < 4 || M*nb < q8pQuantParallelMinBlocks {
		runRange(0, M)
	} else {
		ParallelRangesSteal(M, maxWorkers, runRange)
	}
	if mp > M {
		clear(dst1.Q[M*K:])
		clear(dst1.S[M*nb:])
		clear(dst1.C[M*nb:])
		clear(dst2.Q[M*K:])
		clear(dst2.S[M*nb:])
		clear(dst2.C[M*nb:])
	}
	return true
}
