//go:build amd64

package tensor

import (
	"math"
	"sync/atomic"
)

//go:noescape
func attnQK4x64AVX512(out *float32, ldSBytes int, q0, q1, q2, q3 *float32, kt *float32, ktStrideBytes int, nblk int, scale float32)

//go:noescape
func attnQK4x16AVX512(out *float32, ldSBytes int, q0, q1, q2, q3 *float32, kt *float32, ktStrideBytes int, scale float32)

//go:noescape
func attnQK4x32AVX512(out *float32, ldSBytes int, q0, q1, q2, q3 *float32, kt *float32, ktStrideBytes int, scale float32)

//go:noescape
func attnPV4x128AVX512(out *float32, outStrideBytes int, p0, p1, p2, p3 *float32, v *float32, vStrideBytes int, n int, invs *float32)

var attnKTAvail = hasAVX512

// AttnCausalTiledKV computes causal attention for head_dim 128:
// out[t, h] = softmax_{s <= off+t}(q[t,h] · k[s,kvh] / sqrt(128)) · v[s,kvh],
// for the seq query rows at positions off..off+seq-1 and all nHeads heads.
// qb/out are [seq][nHeads*128]; kb/vb are [off+seq][nKV*128]. kt is workspace
// of AttnKTScratch(off+seq, nKV) floats.
//
// The KV transpose is done once per call (parallel over KV heads and 16-dim
// blocks); attention units are (query head, equal-causal-cost row chunk) so a
// worker keeps one head's K/V in L2 while it walks consecutive 4-row tiles.
func AttnCausalTiledKV(out, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) {
	attnCausalTiledKV(out, nil, nil, qb, kb, vb, kt, seq, off, nHeads, nKV, maxWorkers)
}

// AttnCausalTiledKVQ8 is AttnCausalTiledKV with the two-pass activation
// quantizer fused into the P·V epilogue: every finished (row, head) outcome is
// quantized straight into dst1/dst2 (a head is four whole 32-float quantizer
// blocks) and the float [seq][qDim] output matrix is never written. dst1/dst2
// come from PrepQ8ActTwoPass with M = seq and K = nHeads*128 (their padded
// rows stay zeroed); dst1 and dst2 must be distinct buffers. The bytes match
// AttnCausalTiledKV followed by QuantizeQ8ActTwoPassParallel. False means this
// build, CPU or shape cannot fuse; the caller keeps the separate phases.
func AttnCausalTiledKVQ8(dst1, dst2 *Q8Act, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) bool {
	const headDim = 128
	if !q8pFuseAvailable() || dst1 == nil || dst2 == nil || dst1 == dst2 || seq <= 0 || off < 0 ||
		nHeads <= 0 || nKV <= 0 || nHeads%nKV != 0 {
		return false
	}
	kDim := nHeads * headDim
	if dst1.K != kDim || dst2.K != kDim || dst1.NB != nHeads*4 || dst2.NB != nHeads*4 ||
		dst1.M != seq || dst2.M != seq ||
		len(dst1.Q) < seq*kDim || len(dst2.Q) < seq*kDim ||
		len(dst1.S) < seq*dst1.NB || len(dst2.S) < seq*dst2.NB ||
		len(dst1.C) < seq*dst1.NB || len(dst2.C) < seq*dst2.NB {
		return false
	}
	nPad := (off + seq + 63) &^ 63
	if len(kt) < nKV*headDim*nPad {
		return false
	}
	attnCausalTiledKV(nil, dst1, dst2, qb, kb, vb, kt, seq, off, nHeads, nKV, maxWorkers)
	return true
}

// attnCausalTiledKV is the shared body. When dst1 is non-nil the output goes
// through the fused Q8 two-pass quantizer and out is unused.
func attnCausalTiledKV(out []float32, dst1, dst2 *Q8Act, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) {
	if seq <= 0 || nHeads <= 0 || nKV <= 0 || nHeads%nKV != 0 {
		return
	}
	const headDim = 128
	total := off + seq
	qStride := nHeads * headDim
	kDim := qStride
	nbQ := 0
	if dst1 != nil {
		nbQ = dst1.NB
	}
	kvDim := nKV * headDim
	group := nHeads / nKV
	nPad := (total + 63) &^ 63
	kt = kt[:nKV*headDim*nPad]
	scale := float32(1.0 / math.Sqrt(float64(headDim)))

	// Transpose kb[s][h][d] into kt[h][d][s] (s padded to nPad with zeros).
	ParallelRangesSteal(nKV*8, maxWorkers, func(u0, u1 int) {
		for u := u0; u < u1; u++ {
			h := u >> 3
			db := (u & 7) * 16
			base := h * headDim * nPad
			hbase := h * headDim
			for s := 0; s < total; s++ {
				src := kb[s*kvDim+hbase+db : s*kvDim+hbase+db+16]
				dst := base + db*nPad + s
				kt[dst] = src[0]
				kt[dst+nPad] = src[1]
				kt[dst+2*nPad] = src[2]
				kt[dst+3*nPad] = src[3]
				kt[dst+4*nPad] = src[4]
				kt[dst+5*nPad] = src[5]
				kt[dst+6*nPad] = src[6]
				kt[dst+7*nPad] = src[7]
				kt[dst+8*nPad] = src[8]
				kt[dst+9*nPad] = src[9]
				kt[dst+10*nPad] = src[10]
				kt[dst+11*nPad] = src[11]
				kt[dst+12*nPad] = src[12]
				kt[dst+13*nPad] = src[13]
				kt[dst+14*nPad] = src[14]
				kt[dst+15*nPad] = src[15]
			}
			if total < nPad {
				for j := 0; j < 16; j++ {
					row := kt[base+(db+j)*nPad+total : base+(db+j)*nPad+nPad]
					clear(row)
				}
			}
		}
	})

	workers := poolWorkers()
	if maxWorkers > 0 && maxWorkers < workers {
		workers = maxWorkers
	}
	if workers < 1 {
		workers = 1
	}

	// Split query rows into chunks of equal causal cost:
	// cum(t) = sum_{i<t} (off+i+1) = t*off + t*(t+1)/2.
	cum := func(t int) int64 {
		return int64(t)*int64(off) + int64(t)*int64(t+1)/2
	}
	// Units are (query head, equal-causal-cost row chunk). Splitting the GQA
	// query heads across units (instead of walking them inside one worker)
	// multiplies the unit count by the group size, which keeps the tail of the
	// work-stealing schedule small while every unit still walks consecutive
	// 4-row tiles of one head. 16*workers units measured best on the 12-worker
	// pool (the per-unit tail is ~1/16 of a worker's share). Grouping the query
	// heads of one KV head into a single unit (so K/V stay in L2 across the
	// group) measured 2-4% slower on seq 130-377: the kernel is compute-bound
	// and the finer chunks only add schedule overhead.
	const unitFactor = 16
	nChunks := 1
	if workers > 1 && seq >= 16 {
		nChunks = (unitFactor*workers + nHeads - 1) / nHeads
		if nChunks > seq/4 {
			nChunks = seq / 4
		}
		if nChunks < 1 {
			nChunks = 1
		}
	}
	bounds := make([]int, nChunks+1)
	bounds[nChunks] = seq
	totalW := cum(seq)
	for c := 1; c < nChunks; c++ {
		target := totalW * int64(c) / int64(nChunks)
		lo := bounds[c-1] + 1
		hi := seq - (nChunks - c)
		if lo > hi {
			bounds[c] = bounds[c-1]
			continue
		}
		l, r := lo, hi
		for l < r {
			mid := (l + r) / 2
			if cum(mid) < target {
				l = mid + 1
			} else {
				r = mid
			}
		}
		bounds[c] = l
	}

	units := nHeads * nChunks
	// One slab holds the per-invocation score scratch: the pool runs fn once
	// per worker, so each concurrent invocation claims a slot (one allocation
	// per call instead of one per worker).
	nw := 1
	if workers > 1 && units > 1 {
		nw = workers
		if nw > units {
			nw = units
		}
	}
	const scStride = 4 // rows per score tile
	slab := make([]float32, nw*scStride*nPad)
	var next, slot atomic.Int64
	worker := func() {
		si := int(slot.Add(1)-1) * scStride * nPad
		sc := slab[si : si+scStride*nPad]
		var obuf [4 * headDim]float32
		var invs [4]float32
		for {
			u := int(next.Add(1)) - 1
			if u >= units {
				return
			}
			hAll := u / nChunks
			c := u - hAll*nChunks
			r0, r1 := bounds[c], bounds[c+1]
			if r0 >= r1 {
				continue
			}
			kvh := hAll / group
			hOff := hAll * headDim
			ktBase := kt[kvh*headDim*nPad:]
			vHead := vb[kvh*headDim:]
			{
				for t0 := r0; t0 < r1; t0 += 4 {
					t1 := t0 + 4
					if t1 > r1 {
						t1 = r1
					}
					R := t1 - t0
					nMax := off + t1
					nblk := (nMax + 63) >> 6
					ldS := nblk << 6
					q0 := &qb[t0*qStride+hOff]
					q1 := q0
					q2 := q0
					q3 := q0
					if R > 1 {
						q1 = &qb[(t0+1)*qStride+hOff]
					}
					if R > 2 {
						q2 = &qb[(t0+2)*qStride+hOff]
					}
					if R > 3 {
						q3 = &qb[(t0+3)*qStride+hOff]
					}
					// Only the last partial 64-key block is trimmed. Micro
					// measurements: 64-key block ~7.2ns/key (458ns), 32-key
					// ~7.1ns/key (229ns), 16-key ~9.7ns/key (155ns, four FMA
					// chains only), so a 33..48 tail is 32+16 (384ns) better
					// than the 64-key block, 17..32 is one 32-key call, 1..16
					// one 16-key call, and 49..63 stays on the full block
					// (2x32 = 468ns is not a win).
					nFull := nMax >> 6
					rem := nMax & 63
					switch {
					case rem > 48:
						attnQK4x64AVX512(&sc[0], ldS*4, q0, q1, q2, q3, &ktBase[0], nPad*4, nblk, scale)
					case rem > 32:
						if nFull > 0 {
							attnQK4x64AVX512(&sc[0], ldS*4, q0, q1, q2, q3, &ktBase[0], nPad*4, nFull, scale)
						}
						attnQK4x32AVX512(&sc[nFull<<6], ldS*4, q0, q1, q2, q3, &ktBase[nFull<<6], nPad*4, scale)
						attnQK4x16AVX512(&sc[(nFull<<6)+32], ldS*4, q0, q1, q2, q3, &ktBase[(nFull<<6)+32], nPad*4, scale)
					case rem > 16:
						if nFull > 0 {
							attnQK4x64AVX512(&sc[0], ldS*4, q0, q1, q2, q3, &ktBase[0], nPad*4, nFull, scale)
						}
						attnQK4x32AVX512(&sc[nFull<<6], ldS*4, q0, q1, q2, q3, &ktBase[nFull<<6], nPad*4, scale)
					case rem > 0:
						if nFull > 0 {
							attnQK4x64AVX512(&sc[0], ldS*4, q0, q1, q2, q3, &ktBase[0], nPad*4, nFull, scale)
						}
						attnQK4x16AVX512(&sc[nFull<<6], ldS*4, q0, q1, q2, q3, &ktBase[nFull<<6], nPad*4, scale)
					default:
						attnQK4x64AVX512(&sc[0], ldS*4, q0, q1, q2, q3, &ktBase[0], nPad*4, nFull, scale)
					}
					for r := 0; r < R; r++ {
						n := off + t0 + r + 1
						row := sc[r*ldS : r*ldS+n]
						invs[r] = softmaxInplaceInv(row)
						// Mask the causal gap up to the tile's last row length;
						// later rows in the tile have longer key ranges.
						for s := n; s < nMax; s++ {
							sc[r*ldS+s] = 0
						}
					}
					for r := R; r < 4; r++ {
						invs[r] = 0
					}
					p0 := &sc[0]
					p1 := &sc[ldS]
					p2 := &sc[2*ldS]
					p3 := &sc[3*ldS]
					if R < 4 {
						switch R {
						case 1:
							p1, p2, p3 = p0, p0, p0
						case 2:
							p2, p3 = p1, p1
						case 3:
							p3 = p2
						}
					}
					if dst1 != nil {
						// Fused two-pass quantized epilogue: stage the R rows in
						// obuf and write each (row, head) as four 32-float blocks.
						attnPV4x128AVX512(&obuf[0], headDim*4, p0, p1, p2, p3, &vHead[0], kvDim*4, nMax, &invs[0])
						for r := 0; r < R; r++ {
							row := t0 + r
							qOff := row*kDim + hOff
							sOff := row*nbQ + hAll*4
							q8pQuantizeTwoPassAVX512(&dst1.Q[qOff], &dst1.S[sOff], &dst1.C[sOff],
								&dst2.Q[qOff], &dst2.S[sOff], &dst2.C[sOff], &obuf[r*headDim], 4)
						}
						continue
					}
					if R < 4 {
						attnPV4x128AVX512(&obuf[0], headDim*4, p0, p1, p2, p3, &vHead[0], kvDim*4, nMax, &invs[0])
						for r := 0; r < R; r++ {
							copy(out[(t0+r)*qStride+hOff:(t0+r)*qStride+hOff+headDim], obuf[r*headDim:r*headDim+headDim])
						}
						continue
					}
					attnPV4x128AVX512(&out[t0*qStride+hOff], qStride*4, p0, p1, p2, p3, &vHead[0], kvDim*4, nMax, &invs[0])
				}
			}
		}
	}
	if nw == 1 {
		worker()
		return
	}
	ParallelRangesN(nw, worker)
}
