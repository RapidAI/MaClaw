package tensor

// MatMulQ8PMultiTwoSilu is the fused FFN gate/up block: it multiplies the
// shared two-pass activation by the gate and up weight matrices, applies
// silu(gate)*up on each 4x32 tile in L1 scratch, and quantizes the 32-column
// result block straight into the two-pass activation for the down projection.
// The float gate/up matrices never touch memory and the separate SiLU+quantize
// phase disappears.
//
// The output bytes match MatMulQ8PMultiTwo followed by SiLUMulQuantTwoPass
// exactly: the same tile kernels, the same element-wise SiLU sequence and the
// same per-block quantizer run on the same float values. False means this
// build, CPU or shape cannot use the fused path (or dst1/dst2 alias a source
// activation); the caller keeps the separate phases. act/act2 are read-only
// for the whole call and dst1/dst2 must be distinct buffers.
func MatMulQ8PMultiTwoSilu(dst1, dst2 *Q8Act, act, act2 *Q8Act, wg, wu *Q8Packed, maxWorkers int) bool {
	if !q8pFFNAvailable() || dst1 == nil || dst2 == nil || act == nil || act2 == nil ||
		wg == nil || wu == nil {
		return false
	}
	M, K := act.M, act.K
	N := wg.N
	if M <= 0 || K <= 0 || N <= 0 || N%32 != 0 || K%32 != 0 ||
		wu.N != N || wu.K != K || wg.K != K || wg.NB != K/32 || wu.NB != K/32 ||
		act.NB != K/32 || wg.I8MM || wg.Signed || wu.I8MM || wu.Signed ||
		act.X2 || act2.X2 || act2.M != M || act2.K != K || act2.NB != K/32 {
		return false
	}
	if dst1 == dst2 || dst1 == act || dst1 == act2 || dst2 == act || dst2 == act2 {
		return false
	}
	if len(act.Q) < M*K || len(act.S) < M*act.NB || len(act.C) < M*act.NB ||
		len(act2.Q) < M*K || len(act2.S) < M*act2.NB || len(act2.C) < M*act2.NB {
		return false
	}
	nb := N / 32
	prepQ8ActDims(dst1, M, N, nb)
	prepQ8ActDims(dst2, M, N, nb)
	mg := (M + 3) / 4
	units := nb * mg
	runTile := func(u int) {
		p := u / mg
		m0 := (u - p*mg) * 4
		rows := M - m0
		if rows > 4 {
			rows = 4
		}
		q8pFFNTile(dst1, dst2, act, act2, wg, wu, m0, p, rows)
	}
	if maxWorkers == 1 || !shouldParallel(M, 2*N, K) {
		for u := 0; u < units; u++ {
			runTile(u)
		}
	} else {
		nw := poolWorkers()
		if maxWorkers > 1 && nw > maxWorkers {
			nw = maxWorkers
		}
		q8pParallel(units, nw, func(us, ue int) {
			for u := us; u < ue; u++ {
				runTile(u)
			}
		})
	}
	if mp := (M + 3) &^ 3; mp > M {
		clear(dst1.Q[M*N:])
		clear(dst1.S[M*nb:])
		clear(dst1.C[M*nb:])
		clear(dst2.Q[M*N:])
		clear(dst2.S[M*nb:])
		clear(dst2.C[M*nb:])
	}
	return true
}
