package tensor

// q8p.go — Q8_0 × Q8_0 (int8 activation) GEMM for repacked weights.
//
// Activations are quantized per 32-wide block to int8 (Q8_0 style: d =
// amax/127, q = round(x/d)); weights keep their Q8_0 int8 values but are
// repacked at load time into a VNNI-friendly, column-interleaved layout
// (32 output columns per panel, 4 consecutive K bytes per column, values
// stored as u8 = w+128). One VPDPBUSD then computes 16 columns × 4 K for one
// row; the +128 offset is removed by starting each block's int32 accumulator
// at −128·Σq_a (precomputed per activation block). Each 32-K block's int32
// dot is converted to float and scaled by d_a·d_w, so the arithmetic is the
// same as llama.cpp's Q8_0×Q8_0 dot (only the activation rounding differs
// from the float path).
//
// Layout (pair p = columns 32p..32p+31, block b, step j = K sub-group of 4):
//
//	QB[((p*NB+b)*8+j)*128 + n*4 + e] = uint8(W[32p+n][32b+4j+e] + 128)
//	SB[(p*NB+b)*32 + n]              = d_w(32p+n, b)
//
// The register-blocked tile is 4 rows × 32 columns. amd64 dispatch
// (MACLAW_Q8P_ISA): AVX-512 VNNI > AVX-VNNI (VEX) > AVX2 (VPMADDUBSW sign-
// trick) > off. q8pTileGo is the portable reference used by tests/fallback.
// arm64 uses a signed s8 weight layout + SDOT (see q8p_arm64*).

import (
	"encoding/binary"
	"math"
	"os"
	"sync"
	"sync/atomic"
)

// Q8Packed is a Q8_0 weight matrix [N rows (outputs) × K] repacked for
// MatMulQ8P. N and K must be multiples of 32.
//
// On amd64, QB stores u8 = w+128 and the tile uses −128·Σq correction
// (VPDPBUSD). On arm64, QB stores plain s8 (Signed=true) for SDOT; no
// correction term. q8pTileGo handles both.
type Q8Packed struct {
	N, K, NB int
	QB       []byte
	SB       []float32
	Signed   bool // true: QB is s8 (arm64 SDOT); false: u8=w+128 (amd64)
	I8MM     bool // QB in the SMMLA layout (q8p_x2.go); activations must be X2
}

// q8pPackSigned is set by the arm64 build; amd64 keeps the u8 offset layout.
var q8pPackSigned = false

// Q8PSupported reports whether a [N×K] Q8_0 matrix can be packed.
func Q8PSupported(N, K int) bool { return N > 0 && K > 0 && N%32 == 0 && K%32 == 0 }

// PackQ8P repacks a Q8_0 tensor (Rows=N outputs, Cols=K). Returns nil when
// the shape is unsupported.
func PackQ8P(t *Q8Tensor) *Q8Packed {
	N, K := t.Rows, t.Cols
	if !Q8PSupported(N, K) || len(t.Data) < N*K/32*q8BlockBytes {
		return nil
	}
	return packQ8PTo(t, make([]byte, N*K), make([]float32, N*(K/32)))
}

func packQ8PTo(t *Q8Tensor, qb []byte, sb []float32) *Q8Packed {
	N, K := t.Rows, t.Cols
	if len(t.Data) < N*K/32*q8BlockBytes {
		return nil
	}
	nb := K / 32
	p := &Q8Packed{N: N, K: K, NB: nb, QB: qb[:N*K], SB: sb[:N*nb], Signed: q8pPackSigned || q8pX2, I8MM: q8pX2}
	// Hoisted out of the copy: p is a pointer and the byte stores may
	// alias it, so the compiler has to reload these fields per byte.
	signed, i8mm := p.Signed, p.I8MM
	packRows := func(lo, hi int) {
		for n := lo; n < hi; n++ {
			pair, nn := n/32, n%32
			for b := 0; b < nb; b++ {
				blk := t.Data[(n*nb+b)*q8BlockBytes : (n*nb+b+1)*q8BlockBytes]
				p.SB[(pair*nb+b)*32+nn] = float16to32(uint16(blk[0]) | uint16(blk[1])<<8)
				base := (pair*nb + b) * 8 * 128
				if i8mm {
					packI8MMBlock(p.QB, base, nn, blk)
					continue
				}
				for j := 0; j < 8; j++ {
					o := base + j*128 + nn*4
					if signed {
						copy(p.QB[o:o+4], blk[2+j*4:2+j*4+4]) // plain s8 for SDOT
					} else {
						p.QB[o] = blk[2+j*4] + 128 // int8 → u8 offset
						p.QB[o+1] = blk[2+j*4+1] + 128
						p.QB[o+2] = blk[2+j*4+2] + 128
						p.QB[o+3] = blk[2+j*4+3] + 128
					}
				}
			}
		}
	}
	// The copy is a byte transpose: the source rows are strided by nb
	// blocks, the destination chunks by 128 bytes. Splitting the rows on
	// panel boundaries (32 rows) hands every worker its own destination
	// chunks - no false sharing - and gives it a sequential run over the
	// source. The model load spends most of its time in this copy, so it
	// runs on the worker pool.
	//
	// The panel-gather copy below does the same transpose with a
	// contiguous destination write and is much faster; it needs whole
	// 32-row panels and the non-SMMLA layout, so the row-at-a-time path
	// stays for the other cases.
	if !i8mm && N%32 == 0 && K%32 == 0 {
		packQ8PPanels(t, qb, sb, signed)
		return p
	}
	pairs := N / 32
	if pairs >= q8pPackMinPairs {
		ParallelRanges(pairs, func(lo, hi int) { packRows(lo*32, hi*32) })
	} else {
		packRows(0, N)
	}
	return p
}

// packQ8PPanels packs the Q8_0 weights into the VNNI panel layout, one
// 32-row panel at a time.
//
// The panel layout stores, for each 32-row panel and each K block, eight
// 128-byte chunks (one per 4-byte group of the block), and inside a chunk
// the 32 rows' 4-byte groups sit next to each other. Writing it row by row
// therefore scatters 32 four-byte stores across 8 chunks for every source
// block - each store lands on its own cache line and the destination lines
// are revisited once per row.
//
// Gathering a panel into a stack buffer first turns that into one
// contiguous 1KB store per (panel, block): the 32 source rows are read once
// (they sit next to each other in the source), and the destination is
// written exactly once, in order. The packed bytes are identical to the
// row-at-a-time copy (TestPackQ8PPanelMatchesRowPack).
//
// Measured on the worker pool: 54-71% faster than the row-at-a-time copy on
// 2048x1024 and 1024x3072 matrices, 41-54% on the real Qwen3-Embedding-0.6B
// layer weights. The end-to-end model load gains much less than that: the
// pack phase is ~100ms of a ~600ms load, and the rest of the load is
// dominated by the Vulkan probe and by faulting in the 600MB of mmap'd
// weights, so a cross-process A/B of the whole load shows the pack phase
// dropping from ~115ms to ~101ms and the load from ~178ms to ~167ms.
//
// Variants that were measured and are NOT faster: staging the source per
// row (61-106% slower), tiling the source in blocks of 2/4/8/16 blocks
// (52-133% slower), writing the destination directly without the staging
// buffer (26-28% slower) and grouping eight rows into 32-byte destination
// stores (20-58% slower).
//
// The arm64 SMMLA layout (i8mm) has its own interleaving and keeps the
// row-at-a-time path; a row count that is not a multiple of 32 has no
// whole panel to gather and keeps it as well.
func packQ8PPanels(t *Q8Tensor, qb []byte, sb []float32, signed bool) {
	N, K := t.Rows, t.Cols
	nb := K / 32
	packPanels := func(lo, hi int) {
		// The buffers live inside the closure: ParallelRanges runs the
		// ranges concurrently, so a shared buffer would be a data race.
		var buf [1024]byte
		var sbuf [32]float32
		for pair := lo; pair < hi; pair++ {
			n0 := pair * 32
			for b := 0; b < nb; b++ {
				for nn := 0; nn < 32; nn++ {
					n := n0 + nn
					blk := t.Data[(n*nb+b)*q8BlockBytes : (n*nb+b+1)*q8BlockBytes]
					// float16to32Fast is bit-identical to float16to32 for
					// every one of the 65536 half-precision patterns.
					sbuf[nn] = float16to32Fast(uint16(blk[0]) | uint16(blk[1])<<8)
					for j := 0; j < 4; j++ {
						// One 8-byte load covers two 4-byte groups; on
						// amd64 the int8 values carry a +128 offset, which
						// is an XOR of 0x80 per byte.
						v := binary.LittleEndian.Uint64(blk[2+j*8 : 2+j*8+8])
						if !signed {
							v ^= 0x8080808080808080
						}
						o := j*256 + nn*4
						binary.LittleEndian.PutUint32(buf[o:o+4], uint32(v))
						binary.LittleEndian.PutUint32(buf[o+128:o+132], uint32(v>>32))
					}
				}
				copy(qb[(pair*nb+b)*1024:(pair*nb+b+1)*1024], buf[:])
				copy(sb[(pair*nb+b)*32:(pair*nb+b+1)*32], sbuf[:])
			}
		}
	}
	if pairs := N / 32; pairs >= q8pPackMinPairs {
		ParallelRanges(pairs, packPanels)
	} else {
		packPanels(0, N/32)
	}
}

// q8pPackMinPairs is the number of 32-row panels a matrix needs before the
// pack copy is worth splitting across the pool: below it the dispatch costs
// more than the copy.
const q8pPackMinPairs = 4

// Q8Act is a block-quantized activation matrix (rows padded to a multiple of
// 4 with zeros so the 4-row tile never reads garbage).
type Q8Act struct {
	M, Mpad, K, NB int
	Q              []int8
	S              []float32 // [Mpad][NB] block scales
	C              []int32   // [Mpad][NB] −128·Σq (VNNI u8 offset correction)
	// X2 (q8p_x2.go): Q/Q2 in the row-pair SMMLA layout, S = d/256,
	// S4 the row-pair duplicated scales.
	X2 bool
	Q2 []int8
	S4 []float32
}

// QuantizeQ8Act quantizes a[M×K] into dst (grown as needed) and returns it.
func QuantizeQ8Act(dst *Q8Act, a []float32, M, K int) *Q8Act {
	if dst == nil {
		dst = &Q8Act{}
	}
	nb := K / 32
	mp := (M + 3) &^ 3
	dst.M, dst.Mpad, dst.K, dst.NB = M, mp, K, nb
	if cap(dst.Q) < mp*K {
		dst.Q = make([]int8, mp*K)
	}
	dst.Q = dst.Q[:mp*K]
	if cap(dst.S) < mp*nb {
		dst.S = make([]float32, mp*nb)
		dst.C = make([]int32, mp*nb)
	}
	dst.S = dst.S[:mp*nb]
	dst.C = dst.C[:mp*nb]
	dst.X2 = false
	if q8pX2 {
		quantizeQ8ActX2(dst, a, M, K)
		return dst
	}
	if !quantizeQ8ActAsm(dst, a, M, K) {
		quantizeQ8ActGo(dst.Q, dst.S, dst.C, a, M, K)
	}
	if mp > M {
		clear(dst.Q[M*K:])
		clear(dst.S[M*nb:])
		clear(dst.C[M*nb:])
	}
	return dst
}

// q8pQuantParallelMinBlocks is the smallest row-block count worth handing to
// the worker pool: one 32-float block quantizes in a few dozen cycles, so
// below this the fork/join costs more than the blocks it splits.
const q8pQuantParallelMinBlocks = 256

// QuantizeQ8ActParallel is QuantizeQ8Act with the rows split across up to
// maxWorkers pool workers. Quantization is row-independent (per-row block
// scales and offsets), so every output byte matches the serial call. The X2
// (SMMLA) layout pairs rows and quantizes whole matrices in its own parallel
// kernel; small matrices stay serial.
func QuantizeQ8ActParallel(dst *Q8Act, a []float32, M, K, maxWorkers int) *Q8Act {
	if dst == nil {
		dst = &Q8Act{}
	}
	nb := K / 32
	if maxWorkers == 1 || M < 4 || q8pX2 || !enableQ8P || M*nb < q8pQuantParallelMinBlocks {
		return QuantizeQ8Act(dst, a, M, K)
	}
	mp := (M + 3) &^ 3
	dst.M, dst.Mpad, dst.K, dst.NB = M, mp, K, nb
	if cap(dst.Q) < mp*K {
		dst.Q = make([]int8, mp*K)
	}
	dst.Q = dst.Q[:mp*K]
	if cap(dst.S) < mp*nb {
		dst.S = make([]float32, mp*nb)
		dst.C = make([]int32, mp*nb)
	}
	dst.S = dst.S[:mp*nb]
	dst.C = dst.C[:mp*nb]
	dst.X2 = false
	ParallelRangesSteal(M, maxWorkers, func(r0, r1 int) {
		m := r1 - r0
		aa := a[r0*K : r1*K]
		qq := dst.Q[r0*K : r1*K]
		ss := dst.S[r0*nb : r1*nb]
		cc := dst.C[r0*nb : r1*nb]
		part := Q8Act{M: m, K: K, NB: nb, Q: qq, S: ss, C: cc}
		if !quantizeQ8ActAsm(&part, aa, m, K) {
			quantizeQ8ActGo(qq, ss, cc, aa, m, K)
		}
	})
	if mp > M {
		clear(dst.Q[M*K:])
		clear(dst.S[M*nb:])
		clear(dst.C[M*nb:])
	}
	return dst
}

// q8pResidualAsmAvailable reports whether the fused residual quantizer is a
// real kernel on this build (amd64 ISAs only; arm64 reports false and the
// caller keeps its two-step fallback).
func q8pResidualAsmAvailable() bool {
	if !enableQ8P {
		return false
	}
	switch Q8PISAName() {
	case "avx512", "avxvnni", "avx2":
		return true
	}
	return false
}

// QuantizeQ8ActResidualParallel is QuantizeQ8ActResidual with the rows split
// across up to maxWorkers pool workers; bytes match the serial call. False
// keeps the caller's fallback, exactly like the serial helper.
func QuantizeQ8ActResidualParallel(dst *Q8Act, a []float32, src *Q8Act, maxWorkers int) bool {
	if dst == nil || src == nil || src.X2 || src.M <= 0 || src.K <= 0 || src.K%32 != 0 {
		return false
	}
	M, K := src.M, src.K
	nb := K / 32
	if len(a) < M*K || len(src.Q) < M*K || len(src.S) < M*nb {
		return false
	}
	if !q8pResidualAsmAvailable() {
		return false
	}
	mp := (M + 3) &^ 3
	dst.M, dst.Mpad, dst.K, dst.NB = M, mp, K, nb
	if cap(dst.Q) < mp*K {
		dst.Q = make([]int8, mp*K)
	}
	dst.Q = dst.Q[:mp*K]
	if cap(dst.S) < mp*nb {
		dst.S = make([]float32, mp*nb)
		dst.C = make([]int32, mp*nb)
	}
	dst.S = dst.S[:mp*nb]
	dst.C = dst.C[:mp*nb]
	dst.X2 = false
	if maxWorkers == 1 || M*nb < q8pQuantParallelMinBlocks {
		if !quantizeQ8ResidualAsm(dst, a[:M*K], src) {
			return false
		}
	} else {
		ParallelRangesSteal(M, maxWorkers, func(r0, r1 int) {
			m := r1 - r0
			aa := a[r0*K : r1*K]
			qq := dst.Q[r0*K : r1*K]
			ss := dst.S[r0*nb : r1*nb]
			cc := dst.C[r0*nb : r1*nb]
			srcPart := Q8Act{M: m, K: K, NB: nb,
				Q: src.Q[r0*K : r1*K], S: src.S[r0*nb : r1*nb], C: src.C[r0*nb : r1*nb]}
			part := Q8Act{M: m, K: K, NB: nb, Q: qq, S: ss, C: cc}
			if !quantizeQ8ResidualAsm(&part, aa, &srcPart) {
				// Support was checked above, so this cannot fail per range.
				panic("q8p: residual quantizer rejected a valid row range")
			}
		})
	}
	if mp > M {
		clear(dst.Q[M*K:])
		clear(dst.S[M*nb:])
		clear(dst.C[M*nb:])
	}
	return true
}

func quantizeQ8ActGo(q []int8, s []float32, c []int32, a []float32, M, K int) {
	nb := K / 32
	for i := 0; i < M*nb; i++ {
		x := a[i*32 : i*32+32 : i*32+32]
		var amax float32
		for _, v := range x {
			if v < 0 {
				v = -v
			}
			if v > amax {
				amax = v
			}
		}
		d := amax / 127
		id := 127 / max(amax, float32(1e-30)) // floor keeps 127/amax finite (matches asm)
		qq := q[i*32 : i*32+32 : i*32+32]
		var sum int32
		for k, v := range x {
			r := int32(math.RoundToEven(float64(v * id)))
			qq[k] = int8(r)
			sum += r
		}
		s[i] = d
		c[i] = -128 * sum
	}
}

// q8pTileGo computes the 4×32 tile out[m*32+n] = Σ_b sa[m,b]·sw[n,b]·Σ_k qa·qw
// for rows m0..m0+3 of act and column pair p of w (portable reference).
// Handles both u8-offset (amd64, uses C) and signed s8 (arm64, C ignored) layouts.
func q8pTileGo(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p int) {
	if w.I8MM {
		q8pTileGoX2(out, act, w, m0, p)
		return
	}
	nb := w.NB
	K := w.K
	for i := range out {
		out[i] = 0
	}
	signed := w.Signed
	for b := 0; b < nb; b++ {
		qb := w.QB[(p*nb+b)*1024 : (p*nb+b+1)*1024]
		sb := w.SB[(p*nb+b)*32 : (p*nb+b+1)*32]
		for m := 0; m < 4; m++ {
			row := m0 + m
			aq := act.Q[row*K+b*32 : row*K+b*32+32]
			sa := act.S[row*nb+b]
			c := act.C[row*nb+b]
			for n := 0; n < 32; n++ {
				var acc int32
				if !signed {
					acc = c
				}
				for j := 0; j < 8; j++ {
					o := j*128 + n*4
					for e := 0; e < 4; e++ {
						if signed {
							acc += int32(int8(qb[o+e])) * int32(aq[j*4+e])
						} else {
							acc += int32(qb[o+e]) * int32(aq[j*4+e])
						}
					}
				}
				out[m*32+n] += float32(acc) * (sa * sb[n])
			}
		}
	}
}

func q8pTile(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p, rows int) {
	if w.I8MM != act.X2 {
		panic("q8p: activation/weight layout mismatch (X2 vs I8MM)")
	}
	// A short suffix is rarely a multiple of 4. The 4-row kernel still
	// dots the padded rows; the tail kernel does only the live ones and
	// matches those lanes bit for bit. Full groups stay on the 4-row kernel.
	if rows < 4 && q8pTileTailAsm(out, act, w, m0, p, rows) {
		return
	}
	if q8pTileAsm(out, act, w, m0, p) {
		return
	}
	q8pTileGo(out, act, w, m0, p)
}

// MatMulQ8P computes out[m*N+n] (=, or += when accum) Σ_k act[m,k]·W[n,k]
// for the act.M real rows. maxWorkers==1 runs serially on the caller.
func MatMulQ8P(out []float32, act *Q8Act, w *Q8Packed, accum bool, maxWorkers int) {
	q8pMatMul(out, act, nil, w, nil, accum, false, maxWorkers)
}

// MatMulQ8PTwo writes the same floats as MatMulQ8P(out, a1, accum) followed
// by MatMulQ8P(out, a2, accum=true). Each 32-column panel is finished for
// both activations before the next panel, so the second term rereads that
// panel while it is still in this core's cache. Per element the order is
// still the first term, then the add of the second — the same association
// as the two calls.
func MatMulQ8PTwo(out []float32, a1, a2 *Q8Act, w *Q8Packed, accum bool, maxWorkers int) {
	if a2 == nil {
		q8pMatMul(out, a1, nil, w, nil, accum, false, maxWorkers)
		return
	}
	q8pMatMul(out, a1, a2, w, nil, accum, false, maxWorkers)
}

// q8pMatMul is MatMulQ8P with the bias / ReLU epilogue folded into the
// 32-wide store. A second pass over the output row used to reread every
// SenseVoice projection (QKV, out, both FFN GEMMs, ~70 layers). The float
// association matches that pass: (stored + bias), then ReLU, and accum is
// (dst + gemm) + bias. bias == nil and relu == false is the plain store.
//
// act2, when set, is a second activation added after the first term of the
// same panel (plain add: no second bias, no second ReLU). That is the
// two-pass Qwen schedule. A shape mismatch falls back to two full calls.
func q8pMatMul(out []float32, act, act2 *Q8Act, w *Q8Packed, bias []float32, accum, relu bool, maxWorkers int) {
	if act2 != nil && (act2.M != act.M || act2.K != act.K || act.K != w.K) {
		q8pMatMul(out, act, nil, w, bias, accum, relu, maxWorkers)
		q8pMatMul(out, act2, nil, w, nil, true, false, maxWorkers)
		return
	}
	N := w.N
	pairs := N / 32
	M := act.M
	if q8pFlattenEnabled() {
		// Work units are (column panel, 4-row group) pairs so every worker
		// gets an equal share even when the panel count is not a multiple
		// of the worker count. Each unit finishes both activation terms for
		// its output tile, so the per-element association is unchanged.
		mg := (M + 3) / 4
		units := pairs * mg
		// The store and add tile kernels are instruction-identical apart
		// from the epilogue (Store writes the float rows, Add reads them
		// back and adds), so the Add-heavy split in a CPU profile is call
		// count, not a slower kernel: a projection that accumulates into a
		// residual (the attention output projection and the FFN down
		// projection) runs Add for both activation terms, so a profile of
		// an encoder layer shows about twice as much time in Add as in
		// Store even though the two kernels cost the same per call.
		//
		// The two terms are deliberately not fused into a single tile
		// kernel, and the 4x32 shape is deliberate too. Measured on the
		// reference machine (Ryzen 7 8745HS, 8C/16T, AVX-512 VNNI) with
		// the shapes the model runs:
		//
		//   4x32 tile, this kernel      208-231 Gint8MAC/s per core
		//   4x32 tile, epilogue removed 275 Gint8MAC/s per core
		//
		// (The second line is a probe build of the same tile with the
		// per-K-block float epilogue deleted; it is not shipped.) The gap
		// between the two lines is that epilogue: 8 VCVTDQ2PS,
		// 8 VMULPS and 8 VFMADD231PS per 32-K block, three float ops per
		// 16 output elements per block. The float pipes and the VNNI pipe
		// are the same pipes, so the epilogue takes about a quarter of
		// the kernel (208.5 against 274.8 Gint8MAC/s per core in one
		// process, 2026-12-21). It cannot be hoisted out of the K loop:
		// every 32-K block carries its own weight scale (sb) and
		// activation scale (sa), the product sa*sb is rounded in float32
		// before it multiplies the block sum, and any other order
		// changes the result.
		//
		// An earlier note here put the epilogue-free tile at ~403
		// Gint8MAC/s per core, above this CPU's VNNI ceiling (the same
		// note put the tight VNNI loop at 298), so that figure was never
		// a measurement. The two numbers above replace it.
		//
		// The tile shape follows from the same counts. A wider tile
		// (8 rows x 32 columns) needs 16 zmm of int32 accumulators and
		// 16 of float accumulators, which does not fit beside the weights
		// and the epilogue temps in the 32 registers. A narrower one
		// (4 rows x 16 columns) fits, but every activation byte is
		// broadcast into 16 columns, so halving the columns doubles the
		// broadcast loads and the epilogue per MAC. The 4x32 tile is the
		// only shape that keeps both ratios at their minimum.
		//
		// Fusing the two activation terms into one kernel would need a
		// second set of int32 and float accumulators (40 zmm together
		// with the weights and the epilogue temps), and it would also
		// change the float association: today the first term's blocks
		// are summed and added to the output before the second term's
		// blocks are summed, while a fused kernel would add the two block
		// sums pairwise.
		//
		// The epilogue is bound by its vector ALU instructions, not by
		// the four VBROADCASTSS that broadcast the activation scales: a
		// probe replacing each broadcast plus two VMULPS with two
		// VMULPS.BCST (the 32-bit memory-broadcast operand) is
		// bit-identical but measured a +0.17% paired median (6 of 16
		// ABBA blocks won) on a 4x32x1024 tile. The 24 float ops per
		// block (8 VCVTDQ2PS, 8 VMULPS, 8 VFMADD231PS) are the floor
		// the block-scale association allows.
		runTile := func(u int) {
			var tile, tile2 [128]float32
			p := u / mg
			m0 := (u - p*mg) * 4
			rows := M - m0
			if rows > 4 {
				rows = 4
			}
			var bcol []float32
			if bias != nil {
				bcol = bias[p*32 : p*32+32 : p*32+32]
			}
			base := p * 32
			if act2 != nil && (rows == 1 || rows == 2) && q8pTileTailTwoAsm(&tile, &tile2, act, act2, w, m0, p, rows) {
				q8pWriteTile(out, &tile, m0, rows, N, base, bcol, accum, relu)
				q8pWriteTile(out, &tile2, m0, rows, N, base, nil, true, false)
				return
			}
			if bcol == nil && !relu && rows == 4 {
				if accum {
					if q8pTileAddAsm(out, act, w, m0, p, N) {
						if act2 != nil && !q8pTileAddAsm(out, act2, w, m0, p, N) {
							q8pTile(&tile, act2, w, m0, p, rows)
							q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
						}
						return
					}
				} else if q8pTileStoreAsm(out, act, w, m0, p, N) {
					if act2 != nil && !q8pTileAddAsm(out, act2, w, m0, p, N) {
						q8pTile(&tile, act2, w, m0, p, rows)
						q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
					}
					return
				}
			}
			q8pTile(&tile, act, w, m0, p, rows)
			q8pWriteTile(out, &tile, m0, rows, N, base, bcol, accum, relu)
			if act2 != nil {
				if rows == 4 && q8pTileAddAsm(out, act2, w, m0, p, N) {
					return
				}
				q8pTile(&tile, act2, w, m0, p, rows)
				q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
			}
		}
		if maxWorkers == 1 || !shouldParallel(M, N, w.K) {
			for u := 0; u < units; u++ {
				runTile(u)
			}
			return
		}
		nw := poolWorkers()
		if maxWorkers > 1 && nw > maxWorkers {
			nw = maxWorkers
		}
		q8pParallel(units, nw, func(us, ue int) {
			for u := us; u < ue; u++ {
				runTile(u)
			}
		})
		return
	}
	run := func(ps, pe int) {
		var tile, tile2 [128]float32
		for p := ps; p < pe; p++ {
			var bcol []float32
			if bias != nil {
				bcol = bias[p*32 : p*32+32 : p*32+32]
			}
			base := p * 32
			// All rows of this panel, then the second term, before the next
			// panel. One K sweep of both terms was faster on a single Q
			// matrix and slower on gate/up, so the two sweeps stay.
			// A 1- or 2-row tail is the exception: both terms share that sweep.
			fusedTail := false
			for m0 := 0; m0 < M; m0 += 4 {
				rows := M - m0
				if rows > 4 {
					rows = 4
				}
				if act2 != nil && (rows == 1 || rows == 2) && q8pTileTailTwoAsm(&tile, &tile2, act, act2, w, m0, p, rows) {
					q8pWriteTile(out, &tile, m0, rows, N, base, bcol, accum, relu)
					q8pWriteTile(out, &tile2, m0, rows, N, base, nil, true, false)
					fusedTail = true
					continue
				}
				if bcol == nil && !relu && rows == 4 {
					if accum {
						if q8pTileAddAsm(out, act, w, m0, p, N) {
							continue
						}
					} else if q8pTileStoreAsm(out, act, w, m0, p, N) {
						continue
					}
				}
				q8pTile(&tile, act, w, m0, p, rows)
				q8pWriteTile(out, &tile, m0, rows, N, base, bcol, accum, relu)
			}
			if act2 != nil {
				for m0 := 0; m0 < M; m0 += 4 {
					rows := M - m0
					if rows > 4 {
						rows = 4
					}
					if fusedTail && rows < 4 {
						continue
					}
					if rows == 4 && q8pTileAddAsm(out, act2, w, m0, p, N) {
						continue
					}
					q8pTile(&tile, act2, w, m0, p, rows)
					q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
				}
			}
		}
	}
	if maxWorkers == 1 || !shouldParallel(M, N, w.K) {
		run(0, pairs)
		return
	}
	nw := poolWorkers()
	if maxWorkers > 1 && nw > maxWorkers {
		nw = maxWorkers
	}
	q8pParallel(pairs, nw, run)
}

// q8pWrite32 stores one 32-column tile. The no-epilogue arms stay a copy or
// an in-place add, so plain MatMulQ8P does not grow a bias branch per element.
func q8pWrite32(dst, src, bias []float32, accum, relu bool) {
	switch {
	case bias == nil && !relu:
		if accum {
			// One bounds check, then a fixed 32-wide add. The slice form
			// compiled to a scalar ADDSS plus a check per element.
			q8pAdd32(dst, src)
			return
		}
		copy(dst, src)
		return
	case bias == nil:
		for i := 0; i < 32; i++ {
			v := src[i]
			if accum {
				v = dst[i] + src[i]
			}
			if v < 0 {
				v = 0
			}
			dst[i] = v
		}
	case q8pEpi32Asm(dst, src, bias, relu, accum):
		// Vectorized 32-wide epilogue (AVX-512/AVX2 or NEON). Same per-element
		// association as the scalar arms below; the asm test pins it bit for bit.
		return
	case !relu:
		for i := 0; i < 32; i++ {
			if accum {
				dst[i] = dst[i] + src[i] + bias[i]
			} else {
				dst[i] = src[i] + bias[i]
			}
		}
	default:
		for i := 0; i < 32; i++ {
			v := src[i] + bias[i]
			if accum {
				v = dst[i] + src[i] + bias[i]
			}
			if v < 0 {
				v = 0
			}
			dst[i] = v
		}
	}
}

// q8pAdd32 is dst[i] += src[i] for 32 floats. Callers pass a full tile row.
// The fallback stays an indexed slice loop: a [32]float32 cast is not
// guaranteed 32-byte aligned, and an aligned vector load would fault.
func q8pAdd32(dst, src []float32) {
	_ = dst[31]
	_ = src[31]
	if q8pAdd32Asm(dst, src) {
		return
	}
	for i := 0; i < 32; i += 8 {
		dst[i] += src[i]
		dst[i+1] += src[i+1]
		dst[i+2] += src[i+2]
		dst[i+3] += src[i+3]
		dst[i+4] += src[i+4]
		dst[i+5] += src[i+5]
		dst[i+6] += src[i+6]
		dst[i+7] += src[i+7]
	}
}

// q8pActPool reuses the quantized activation buffer across encoder layers.
var q8pActPool = sync.Pool{New: func() any { return &Q8Act{} }}

// MatMulQ8PBias is the int8-activation GEMM with bias / ReLU folded into the
// 32-wide store. out[m,n] = dot(quant(A[m]), W[n]) + bias[n], then ReLU when
// relu is set. accum adds that result into out. Returns false when w is
// missing or the shape does not match, so the caller keeps the float-activation
// kernel.
//
// Per-block Q8_0 scales are not a Hexagon NNAPI fully-connected layout, and
// a per-layer NPU launch is slower than SMMLA at SenseVoice shapes (M≈100,
// K≤2048). This kernel is the acceleration Snapdragon and Oryon cores run.
func MatMulQ8PBias(out, a []float32, w *Q8Packed, bias []float32, M, N, K int, relu, accum bool) bool {
	if w == nil || !Q8PAvailable() || w.N != N || w.K != K || M <= 0 || N <= 0 || K <= 0 {
		return false
	}
	if len(a) < M*K || len(out) < M*N || (bias != nil && len(bias) < N) {
		return false
	}
	act := q8pActPool.Get().(*Q8Act)
	QuantizeQ8Act(act, a, M, K)
	// Bias and ReLU fold into the tile store. A follow-up sweep re-read the
	// whole projection after the GEMM had already left those rows.
	q8pMatMul(out, act, nil, w, bias, accum, relu, 0)
	q8pActPool.Put(act)
	return true
}

// QuantizeQ8ActResidual quantizes a − dequant(src) straight into dst.
// The bytes match Q8ActResidual into a buffer and then QuantizeQ8Act.
// False means this build has no fused kernel; the caller keeps those two steps.
func QuantizeQ8ActResidual(dst *Q8Act, a []float32, src *Q8Act) bool {
	if dst == nil || src == nil || src.X2 || src.M <= 0 || src.K <= 0 || src.K%32 != 0 {
		return false
	}
	M, K := src.M, src.K
	nb := K / 32
	if len(a) < M*K || len(src.Q) < M*K || len(src.S) < M*nb {
		return false
	}
	mp := (M + 3) &^ 3
	dst.M, dst.Mpad, dst.K, dst.NB = M, mp, K, nb
	if cap(dst.Q) < mp*K {
		dst.Q = make([]int8, mp*K)
	}
	dst.Q = dst.Q[:mp*K]
	if cap(dst.S) < mp*nb {
		dst.S = make([]float32, mp*nb)
		dst.C = make([]int32, mp*nb)
	}
	dst.S = dst.S[:mp*nb]
	dst.C = dst.C[:mp*nb]
	dst.X2 = false
	if !quantizeQ8ResidualAsm(dst, a, src) {
		return false
	}
	if mp > M {
		clear(dst.Q[M*K:])
		clear(dst.S[M*nb:])
		clear(dst.C[M*nb:])
	}
	return true
}

// Q8ActResidual writes a − dequant(act) into r (len ≥ act.M*act.K): the
// rounding error of the int8 activation, which a second Q8P pass can add
// back (two-term "int8+int8" activations ≈ 15-bit precision at 2× cost).
func Q8ActResidual(r, a []float32, act *Q8Act) {
	if act.X2 { // already two-term: nothing left for a second pass
		clear(r[:act.M*act.K])
		return
	}
	K, nb := act.K, act.NB
	for i := 0; i < act.M*nb; i++ {
		d := act.S[i]
		x := a[i*32 : i*32+32 : i*32+32]
		q := act.Q[i*32 : i*32+32 : i*32+32]
		o := r[i*32 : i*32+32 : i*32+32]
		for k := range x {
			o[k] = x[k] - float32(q[k])*d
		}
	}
	_ = K
}

// SoftmaxWeightedSum128 is SoftmaxWeightedSumStrided for dim == 128 with an
// AVX-512 strided FMA accumulation (GQA V rows are strided by nKV·128, which
// the existing dim-128 path only handles with scalar Go). Other dims and
// non-AVX-512 CPUs use SoftmaxWeightedSumStrided unchanged.
func SoftmaxWeightedSum128(out, scores, values []float32, rows, stride, dim int) {
	if dim != 128 || rows <= 0 {
		SoftmaxWeightedSumStrided(out, scores, values, rows, stride, dim)
		return
	}
	scores = scores[:rows]
	inv := softmaxInplaceInv(scores)
	if inv == 0 {
		clear(out[:dim])
		return
	}
	if !attnWSum128Asm(out, scores, values, rows, stride, inv) {
		weightedSumStridedScaled(out, scores, values, rows, stride, dim, inv)
	}
}

// AttnDots128 writes out[s] = scale·dot(q[:128], k[s*stride:s*stride+128])
// for s < n (NEON on arm64; tensor.Dot elsewhere, unchanged results).
func AttnDots128(out, q, k []float32, n, stride int, scale float32) {
	if attnDots128Asm(out, q, k, n, stride, scale) {
		return
	}
	for s := 0; s < n; s++ {
		out[s] = Dot(q[:128], k[s*stride:s*stride+128]) * scale
	}
}

// q8pWriteTile stores one 4×32 tile into rows m0..m0+rows of out.
func q8pWriteTile(out []float32, tile *[128]float32, m0, rows, N, col int, bias []float32, accum, relu bool) {
	for m := 0; m < rows; m++ {
		row := (m0 + m) * N
		dst := out[row+col : row+col+32 : row+col+32]
		src := tile[m*32 : m*32+32 : m*32+32]
		q8pWrite32(dst, src, bias, accum, relu)
	}
}

// MatMulQ8PMulti runs several MatMulQ8P products that share one activation
// (Q/K/V, gate/up) as a single parallel dispatch over all their column
// pairs: one fork/join instead of len(ws). accum is false for all outputs.
func MatMulQ8PMulti(outs [][]float32, act *Q8Act, ws []*Q8Packed, maxWorkers int) {
	matMulQ8PMulti(outs, act, nil, ws, maxWorkers)
}

// MatMulQ8PMultiTwo is MatMulQ8PMulti with a second activation added into
// every output. Each panel is finished for both terms before the next, and
// the floats match MatMulQ8PTwo on each matrix.
func MatMulQ8PMultiTwo(outs [][]float32, a1, a2 *Q8Act, ws []*Q8Packed, maxWorkers int) {
	if a2 == nil {
		matMulQ8PMulti(outs, a1, nil, ws, maxWorkers)
		return
	}
	matMulQ8PMulti(outs, a1, a2, ws, maxWorkers)
}

func matMulQ8PMulti(outs [][]float32, act, act2 *Q8Act, ws []*Q8Packed, maxWorkers int) {
	var starts [9]int
	if len(ws) > 8 || len(ws) != len(outs) || (act2 != nil && (act2.M != act.M || act2.K != act.K)) {
		for i := range ws {
			if act2 != nil {
				MatMulQ8PTwo(outs[i], act, act2, ws[i], false, maxWorkers)
			} else {
				MatMulQ8P(outs[i], act, ws[i], false, maxWorkers)
			}
		}
		return
	}
	total := 0
	flops := 0
	for i, w := range ws {
		starts[i] = total
		total += w.N / 32
		flops += w.N
	}
	starts[len(ws)] = total
	M := act.M
	if q8pFlattenEnabled() {
		// Equal-work partition over (matrix, panel, 4-row group) units: the
		// panel counts of Q/K/V or gate/up rarely divide the worker count,
		// and with panels as the only unit the last worker idled while the
		// others carried one extra panel each.
		mg := (M + 3) / 4
		var uprefix [9]int
		for i, w := range ws {
			uprefix[i+1] = uprefix[i] + (w.N/32)*mg
		}
		units := uprefix[len(ws)]
		runTile := func(u int) {
			var tile, tile2 [128]float32
			i := 0
			for u >= uprefix[i+1] {
				i++
			}
			w, out := ws[i], outs[i]
			local := u - uprefix[i]
			N := w.N
			p := local / mg
			m0 := (local - p*mg) * 4
			rows := min(M-m0, 4)
			base := p * 32
			if act2 != nil && (rows == 1 || rows == 2) && q8pTileTailTwoAsm(&tile, &tile2, act, act2, w, m0, p, rows) {
				q8pWriteTile(out, &tile, m0, rows, N, base, nil, false, false)
				q8pWriteTile(out, &tile2, m0, rows, N, base, nil, true, false)
				return
			}
			if rows == 4 && q8pTileStoreAsm(out, act, w, m0, p, N) {
				if act2 != nil && !q8pTileAddAsm(out, act2, w, m0, p, N) {
					q8pTile(&tile, act2, w, m0, p, rows)
					q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
				}
				return
			}
			q8pTile(&tile, act, w, m0, p, rows)
			q8pWriteTile(out, &tile, m0, rows, N, base, nil, false, false)
			if act2 != nil {
				if rows == 4 && q8pTileAddAsm(out, act2, w, m0, p, N) {
					return
				}
				q8pTile(&tile, act2, w, m0, p, rows)
				q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
			}
		}
		if maxWorkers == 1 || !shouldParallel(M, flops, ws[0].K) {
			for u := 0; u < units; u++ {
				runTile(u)
			}
			return
		}
		nw := poolWorkers()
		if maxWorkers > 1 && nw > maxWorkers {
			nw = maxWorkers
		}
		q8pParallel(units, nw, func(us, ue int) {
			for u := us; u < ue; u++ {
				runTile(u)
			}
		})
		return
	}
	run := func(ps, pe int) {
		var tile, tile2 [128]float32
		for gp := ps; gp < pe; gp++ {
			i := 0
			for gp >= starts[i+1] {
				i++
			}
			w, out, p := ws[i], outs[i], gp-starts[i]
			N := w.N
			base := p * 32
			fusedTail := false
			for m0 := 0; m0 < M; m0 += 4 {
				rows := min(M-m0, 4)
				if act2 != nil && (rows == 1 || rows == 2) && q8pTileTailTwoAsm(&tile, &tile2, act, act2, w, m0, p, rows) {
					q8pWriteTile(out, &tile, m0, rows, N, base, nil, false, false)
					q8pWriteTile(out, &tile2, m0, rows, N, base, nil, true, false)
					fusedTail = true
					continue
				}
				if rows == 4 && q8pTileStoreAsm(out, act, w, m0, p, N) {
					continue
				}
				q8pTile(&tile, act, w, m0, p, rows)
				q8pWriteTile(out, &tile, m0, rows, N, base, nil, false, false)
			}
			if act2 != nil {
				for m0 := 0; m0 < M; m0 += 4 {
					rows := min(M-m0, 4)
					if fusedTail && rows < 4 {
						continue
					}
					if rows == 4 && q8pTileAddAsm(out, act2, w, m0, p, N) {
						continue
					}
					q8pTile(&tile, act2, w, m0, p, rows)
					q8pWriteTile(out, &tile, m0, rows, N, base, nil, true, false)
				}
			}
		}
	}
	if maxWorkers == 1 || !shouldParallel(M, flops, ws[0].K) {
		run(0, total)
		return
	}
	nw := poolWorkers()
	if maxWorkers > 1 && nw > maxWorkers {
		nw = maxWorkers
	}
	q8pParallel(total, nw, run)
}

// Q8PSelfTestTile runs the 4×32 tile (asm if available, else Go) and the Go
// reference, returning the max relative error. Used by cross-arch check tools.
func Q8PSelfTestTile(w *Q8Packed, act *Q8Act, m0, p int) float64 {
	var g, s [128]float32
	q8pTileGo(&g, act, w, m0, p)
	q8pTile(&s, act, w, m0, p, 4)
	var maxRel float64
	for i := range g {
		d := math.Abs(float64(g[i] - s[i]))
		rel := d / (1 + math.Abs(float64(g[i])))
		if rel > maxRel {
			maxRel = rel
		}
	}
	return maxRel
}

// q8pFlat switches the q8p GEMM dispatch to equal-work (panel, 4-row group)
// units. The panel-only schedule is kept as an opt-out diagnostic knob
// (MACLAW_Q8P_FLAT=0).
var q8pFlat = os.Getenv("MACLAW_Q8P_FLAT") != "0"

func q8pFlattenEnabled() bool { return q8pFlat }

// q8pDynamic: work-stealing chunk scheduling instead of one equal static range
// per worker. On heterogeneous CPUs (Apple P+E cores) equal ranges leave the
// fast cores idle waiting for the slow ones; the same effect shows up on SMT
// CPUs (12 pool workers on 8 physical cores), where the sibling worker runs
// slower and a static split waits for it while solo cores idle. MACLAW_Q8P_DYNAMIC=0
// disables it.
var q8pDynamic = q8pDynamicDefault()

// q8pChunkSize picks how many consecutive flat units one steal claims.
// Consecutive units in every flat schedule are the row groups of one
// 32-column panel (u = panel*mg + rowGroup), so a chunk of several units
// keeps that panel's weights in L1/L2 across the row groups instead of
// re-reading them from L3 for every unit. Short inputs fell to chunk=1 under
// total/(nw*64) and re-read each 32-96 KiB weight panel from L3 for every
// row group; raising a small chunk to 4 cut short-text median latency by
// ~10% in an interleaved same-process A/B with byte-identical output. The
// total/(nw*4) cap keeps at least four chunks per worker so the split stays
// balanced (chunk 5+ measured slower again).
func q8pChunkSize(total, nw int) int {
	chunk := total / (nw * 64)
	if chunk < 1 {
		chunk = 1
	}
	if mc := total / (nw * 4); chunk < 4 && chunk < mc {
		chunk = min(4, mc)
	}
	return chunk
}

func q8pParallel(total, nw int, run func(ps, pe int)) {
	if !q8pDynamic || nw <= 1 || total < 2*nw {
		parallelRangesWithWorkers(total, nw, run)
		return
	}
	// q8pChunkSize keeps the schedule tail under one chunk while giving
	// short inputs a few row groups per steal so a weight panel stays in
	// L1/L2 across them.
	chunk := q8pChunkSize(total, nw)
	var next atomic.Int64
	ParallelRangesN(nw, func() {
		for {
			e := int(next.Add(int64(chunk)))
			s := e - chunk
			if s >= total {
				return
			}
			run(s, min(e, total))
		}
	})
}

func q8pDynamicDefault() bool {
	return os.Getenv("MACLAW_Q8P_DYNAMIC") != "0"
}

// ParallelRangesN runs fn on nw pool workers (the caller runs one) and waits.
func ParallelRangesN(nw int, fn func()) {
	if nw <= 1 {
		fn()
		return
	}
	grp := newPoolGroup()
	grp.add(nw - 1)
	for i := 1; i < nw; i++ {
		atomic.AddInt64(&jobEnqueueN, 1)
		poolSubmit(matmulRangeJob{run: fn, grp: grp})
	}
	fn()
	grp.wait()
}

// Q8PQuantSelfTest quantizes a[M×K] with the dispatched quantizer and the Go
// reference and returns the number of differing q values and scales (both
// should be 0). Used by cross-arch check tools.
func Q8PQuantSelfTest(a []float32, M, K int) (qDiff, sDiff int) {
	act := QuantizeQ8Act(nil, a, M, K)
	if act.X2 {
		ref := &Q8Act{M: act.M, Mpad: act.Mpad, K: K, NB: act.NB,
			Q: make([]int8, len(act.Q)), Q2: make([]int8, len(act.Q2)), S: make([]float32, len(act.S))}
		quantizeQ8ActX2Go(ref, a, M, K)
		for i := range ref.Q {
			if ref.Q[i] != act.Q[i] || ref.Q2[i] != act.Q2[i] {
				qDiff++
			}
		}
		for i := 0; i < M*act.NB; i++ {
			if ref.S[i] != act.S[i] {
				sDiff++
			}
		}
		return
	}
	nb := K / 32
	q := make([]int8, M*K)
	s := make([]float32, M*nb)
	c := make([]int32, M*nb)
	quantizeQ8ActGo(q, s, c, a, M, K)
	for i := range q {
		if q[i] != act.Q[i] {
			qDiff++
		}
	}
	for i := range s {
		if s[i] != act.S[i] {
			sDiff++
		}
	}
	return
}
