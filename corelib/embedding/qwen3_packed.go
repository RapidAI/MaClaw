package embedding

// corelib/embedding/qwen3_packed.go — packed CPU batch forward.
//
// EmbedBatch used to run one forward per text on the worker pool, so every
// text streamed the whole 420MB of Q8P weights through memory: a 24-text
// batch read the weights 24 times and ran only ~1.2-1.4x faster than serial
// Embed calls. The single-text forward is memory-bandwidth bound (effective
// ~13.7 GB/s against a ~17.6 GB/s streaming ceiling on Ryzen 7 8745HS), so
// packing texts into one forward — one weight read per layer for all of
// them — is the only remaining structural win on the CPU path. GEMM and
// activation quantisation are row-independent, so concatenating the rows of
// every text and running the same Q8P layer loop over the concatenation is
// exact; only RoPE (position bases) and attention (causal masks must not
// cross text boundaries) are per-segment.
//
// The layer loop therefore does QKV, Wo and the FFN over the whole
// concatenation in one dispatch each, and runs attention per segment.
// Keeping Wo/FFN global matters: per-segment projections multiplied the
// pool dispatch count by the text count, and the single packed caller
// exposes every fork/join (measured slower than the worker-pool schedule
// for short batches). The last layer is the exception: it prunes per
// segment to each segment's last row, exactly as the single-text forward
// does, because the 1-row tail kernels it selects there must be the ones
// packed uses too — a 4-row tile over the same row differs in the last
// bits. Per-row results are otherwise bit-identical to the single-text
// forward; the tests require it.
//
// The packed path needs the Q8P weights; hosts on the float Q8 fallback
// keep the worker-pool schedule. MACLAW_QWEN3_PACKED_BATCH=0 disables.
// qwen3PackedMaxRows bounds the concatenated computed rows (scratch is
// ~64KB per row); larger batches fall back to the worker-pool schedule.
// The segment-length gate below is the measured win zone: randomized
// 40-pair A/B (paired medians) on mixed 5-14-token batches gives packed
// +26.2% (12 texts, 17/20 blocks), +34.7% (24 texts, 19/20) and +33.4%
// (32 texts, 20/20). Uniform batches of 15+ tokens and single-text GEMMs
// already wide enough lose (0.85-0.93x in 4-block sweeps), and a large
// concatenation evicts the activation panels between the two-pass reads.
import (
	"fmt"
	"os"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

var qwen3PackedBatch = os.Getenv("MACLAW_QWEN3_PACKED_BATCH") != "0"

const qwen3PackedMaxRows = 256

// qwen3PackedMaxSeg is the largest computed segment the packed path takes.
const qwen3PackedMaxSeg = 16

// packedSegment is one text in a packed forward: ids tokenised once, its
// cached prefix (if any), and its offsets in the concatenated row layout.
type packedSegment struct {
	ids  []int
	pre  *qwen3PrefixKV
	p    int // cached prefix length (0 when pre == nil)
	seq  int // computed rows: len(ids)-p
	row0 int // first row in the concatenated x layout
}

// tryEmbedBatchPacked runs texts through one packed forward. The second
// return value reports whether the packed path was taken at all: false
// means "not applicable, use the worker-pool schedule", true means the
// packed forward ran and err (if any) is its result.
func (q *Qwen3Embedder) tryEmbedBatchPacked(texts []string) (results [][]float32, taken bool, err error) {
	return q.tryEmbedBatchPackedGated(texts, false)
}

func (q *Qwen3Embedder) tryEmbedBatchPackedPrefix(texts []string) (results [][]float32, taken bool, err error) {
	if !q.prefixCPURouteBackendOK() {
		return nil, false, nil
	}
	return q.tryEmbedBatchPackedGated(texts, true)
}

func (q *Qwen3Embedder) tryEmbedBatchPackedGated(texts []string, requireCachedPrefix bool) (results [][]float32, taken bool, err error) {
	if q == nil || q.tokenizer == nil {
		return nil, true, ErrEmbedderClosed
	}
	if !qwen3PackedBatch || !q.q8p || len(texts) < 2 {
		return nil, false, nil
	}
	if !requireCachedPrefix && (q.gpu.Load() != nil || q.vkGPU.Load() != nil || q.npu.Load() != nil) {
		// embedBatchGPU already had its chance in EmbedBatch; a GPU present
		// but a failed batch submit keeps the per-text path, as before.
		return nil, false, nil
	}
	defer func() {
		// Recover from a kernel panic the same way embed() does, and
		// report the packed path as taken so the caller surfaces the
		// failure instead of silently retrying per text.
		if r := recover(); r != nil {
			results, taken = nil, true
			err = fmt.Errorf("qwen3: packed batch panic: %v", r)
		}
	}()
	if q.isClosed() {
		return nil, true, ErrEmbedderClosed
	}
	if !q.inflight.acquire() {
		return nil, true, ErrEmbedderClosed
	}
	defer q.inflight.release()
	segs := make([]packedSegment, len(texts))
	totalRows, sumLen, maxLen := 0, 0, 0
	allPrefix := true
	for i, text := range texts {
		ids := q.Tokenize(text)
		if len(ids) == 0 {
			return nil, true, fmt.Errorf("qwen3: batch item %d: empty token sequence", i)
		}
		pre := q.matchPrefix(ids)
		p := 0
		if pre != nil {
			p = pre.n
		} else {
			allPrefix = false
		}
		segs[i] = packedSegment{ids: ids, pre: pre, p: p, seq: len(ids) - p, row0: totalRows}
		if segs[i].seq > qwen3PackedMaxSeg {
			return nil, false, nil
		}
		totalRows += len(ids) - p
		sumLen += len(ids)
		if len(ids) > maxLen {
			maxLen = len(ids)
		}
	}
	if requireCachedPrefix && !allPrefix {
		return nil, false, nil
	}
	if totalRows > qwen3PackedMaxRows || sumLen > 512 {
		// sumLen carries the prefix rows too: cap it so the scratch stays
		// in the pooled 512-row bucket instead of allocating unpooled
		// scratch on every call.
		return nil, false, nil
	}
	s := q.getScratch(sumLen + 8)
	defer q.putScratch(s)
	h, err := q.forwardPacked(segs, s, EmbedThreads())
	if err != nil {
		return nil, true, err
	}
	results = make([][]float32, len(segs))
	for i := range segs {
		out := make([]float32, q.dim)
		copy(out, h[i][:q.dim])
		tensor.L2Normalize(out)
		results[i] = out
	}
	return results, true, nil
}

// forwardPacked runs the transformer over all segments concatenated and
// returns the final-normed hidden state of each segment's last token,
// one fresh slice per segment (len hp.Dim). Caller must have set q.q8p.
func (q *Qwen3Embedder) forwardPacked(segs []packedSegment, s *qwen3Scratch, maxWorkers int) ([][]float32, error) {
	hp := q.hp
	totalRows := 0
	maxPos := 0
	for _, seg := range segs {
		totalRows += seg.seq
		if len(seg.ids) > maxPos {
			maxPos = len(seg.ids)
		}
	}
	if totalRows <= 0 {
		return nil, fmt.Errorf("qwen3: packed forward with no computed rows")
	}
	dim, qDim, kvDim, ffDim := hp.Dim, hp.QDim, hp.KVDim, hp.FFDim
	x := s.x[:totalRows*dim]
	for _, seg := range segs {
		for j, id := range seg.ids[seg.p:] {
			if id < 0 || id >= hp.VocabSize {
				return nil, fmt.Errorf("qwen3: token id %d out of range [%d,%d)", id, 0, hp.VocabSize)
			}
			q.tokenEmb.DequantRow(id, x[(seg.row0+j)*dim:(seg.row0+j+1)*dim])
		}
	}
	cosAll, sinAll := q.ensureRoPE(maxPos)
	half := hp.HeadDim / 2
	normed := s.normed[:totalRows*dim]
	qb := s.q[:totalRows*qDim]
	kbAll := s.k[:totalRows*kvDim]
	vbAll := s.v[:totalRows*kvDim]
	attn := s.attn[:totalRows*qDim]
	gate := s.gate[:totalRows*ffDim]
	up := s.up[:totalRows*ffDim]
	eps := hp.RMSNormEps
	act := &s.act
	qw := maxWorkers
	if !qwen3QuantParallel {
		qw = 1
	}
	mr := totalRows
	quant := func(a []float32, K int, two bool, nRows int) *tensor.Q8Act {
		if two && qwen3FusedQuant &&
			tensor.QuantizeQ8ActTwoPassParallel(act, &s.act2, a[:nRows*K], nRows, K, qw) {
			return &s.act2
		}
		tensor.QuantizeQ8ActParallel(act, a, nRows, K, qw)
		if !two {
			return nil
		}
		if tensor.QuantizeQ8ActResidualParallel(&s.act2, a[:nRows*K], act, qw) {
			return &s.act2
		}
		if cap(s.resid) < nRows*K {
			s.resid = make([]float32, nRows*K)
		}
		r := s.resid[:nRows*K]
		tensor.Q8ActResidual(r, a, act)
		return tensor.QuantizeQ8ActParallel(&s.act2, r, nRows, K, qw)
	}
	tp := qwen3Q8PTwoPass
	if tensor.Q8PFusedTwoTerm() {
		tp = qwen3TwoPass{}
	}
	rows := func(f func(r0, r1 int)) {
		if maxWorkers == 1 || mr < qwen3RowParMin {
			f(0, mr)
			return
		}
		tensor.ParallelRangesSteal(mr, maxWorkers, f)
	}
	// Per-segment attention reads its K/V from one scratch block: cached
	// prefix rows (already RoPE'd) followed by this forward's computed rows.
	kBuf := make([]float32, maxPos*kvDim)
	vBuf := make([]float32, maxPos*kvDim)
	fusedAttnQ := tp.o && qwen3FusedQuant && qwen3FusedAttnQ && hp.HeadDim == 128 &&
		tensor.AttnQ8TwoPassAvailable() && tensor.AttnKTAvailable() &&
		qwen3AttnTile && qwen3AttnTiled && !tensor.AttnTile4Available()
	for li := range q.layers {
		l := &q.layers[li]
		var a2 *tensor.Q8Act
		if tp.qkv && qwen3FusedNorm && qwen3FusedQuant &&
			tensor.RMSNormQuantTwoPass(act, &s.act2, x, l.attnNormW, mr, dim, eps, qw) {
			a2 = &s.act2
		} else {
			rows(func(r0, r1 int) {
				tensor.RMSNormRows(normed[r0*dim:], x[r0*dim:], l.attnNormW, r1-r0, dim, eps)
			})
			a2 = quant(normed, dim, tp.qkv, mr)
		}
		if a2 == nil {
			tensor.MatMulQ8PMulti([][]float32{qb, kbAll, vbAll}, act, []*tensor.Q8Packed{l.pq, l.pk, l.pv}, maxWorkers)
		} else {
			tensor.MatMulQ8PMultiTwo([][]float32{qb, kbAll, vbAll}, act, a2, []*tensor.Q8Packed{l.pq, l.pk, l.pv}, maxWorkers)
		}
		// RoPE is position-based: each segment starts at its own prefix
		// length, not at the previous segment's end.
		for _, seg := range segs {
			qbSeg := qb[seg.row0*qDim : (seg.row0+seg.seq)*qDim]
			kbSeg := kbAll[seg.row0*kvDim : (seg.row0+seg.seq)*kvDim]
			cosSeg := cosAll[seg.p*half:]
			sinSeg := sinAll[seg.p*half:]
			tensor.RMSNormRoPESeq(qbSeg, l.qNormW, cosSeg, sinSeg, seg.seq, hp.NHeads, hp.HeadDim, eps)
			tensor.RMSNormRoPESeq(kbSeg, l.kNormW, cosSeg, sinSeg, seg.seq, hp.NKVHeads, hp.HeadDim, eps)
		}
		// ffn runs the FFN (norm, gate/up, SiLU, down) over nRows rows at
		// row0, accumulating into x. The global call passes the whole
		// concatenation; the last-layer prune passes one segment's last row.
		ffn := func(row0, nRows int) {
			xSeg := x[row0*dim : (row0+nRows)*dim]
			normedSeg := normed[row0*dim : (row0+nRows)*dim]
			gateSeg := gate[row0*ffDim : (row0+nRows)*ffDim]
			upSeg := up[row0*ffDim : (row0+nRows)*ffDim]
			var a2f *tensor.Q8Act
			if tp.gu && qwen3FusedNorm && qwen3FusedQuant &&
				tensor.RMSNormQuantTwoPass(act, &s.act2, xSeg, l.ffNormW, nRows, dim, eps, qw) {
				a2f = &s.act2
			} else {
				if maxWorkers == 1 || nRows < qwen3RowParMin {
					tensor.RMSNormRows(normedSeg, xSeg, l.ffNormW, nRows, dim, eps)
				} else {
					tensor.ParallelRangesSteal(nRows, maxWorkers, func(r0, r1 int) {
						tensor.RMSNormRows(normedSeg[r0*dim:], xSeg[r0*dim:], l.ffNormW, r1-r0, dim, eps)
					})
				}
				a2f = quant(normedSeg, dim, tp.gu, nRows)
			}
			if qwen3FusedFFN && qwen3FusedQuant && tp.gu && tp.down && a2f != nil &&
				tensor.MatMulQ8PMultiTwoSilu(&s.ffnAct, &s.ffnAct2, act, a2f, l.pg, l.pu, maxWorkers) {
				tensor.MatMulQ8PTwo(xSeg, &s.ffnAct, &s.ffnAct2, l.pd, true, maxWorkers)
				return
			}
			if a2f == nil {
				tensor.MatMulQ8PMulti([][]float32{gateSeg, upSeg}, act, []*tensor.Q8Packed{l.pg, l.pu}, maxWorkers)
			} else {
				tensor.MatMulQ8PMultiTwo([][]float32{gateSeg, upSeg}, act, a2f, []*tensor.Q8Packed{l.pg, l.pu}, maxWorkers)
			}
			if tensor.SiLUMulQuantTwoPass(act, &s.act2, gateSeg, upSeg, nRows, ffDim, maxWorkers, tp.down) {
				if tp.down {
					a2f = &s.act2
				} else {
					a2f = nil
				}
			} else {
				if maxWorkers == 1 || nRows < qwen3RowParMin {
					tensor.SiLUMul(gateSeg, upSeg)
				} else {
					tensor.ParallelRangesSteal(nRows, maxWorkers, func(r0, r1 int) {
						tensor.SiLUMul(gateSeg[r0*ffDim:r1*ffDim], upSeg[r0*ffDim:r1*ffDim])
					})
				}
				a2f = quant(gateSeg, ffDim, tp.down, nRows)
			}
			if a2f == nil {
				tensor.MatMulQ8P(xSeg, act, l.pd, true, maxWorkers)
			} else {
				tensor.MatMulQ8PTwo(xSeg, act, a2f, l.pd, true, maxWorkers)
			}
		}
		lastLayer := li == len(q.layers)-1
		pruned := lastLayer && qwen3PruneLast
		// fusedDone marks segments whose Wo already ran from the fused
		// attention epilogue (their float attn rows were never written).
		fusedDone := make([]bool, len(segs))
		for si, seg := range segs {
			if seg.pre != nil {
				copy(kBuf, seg.pre.k[li])
				copy(kBuf[seg.p*kvDim:], kbAll[seg.row0*kvDim:(seg.row0+seg.seq)*kvDim])
				copy(vBuf, seg.pre.v[li])
				copy(vBuf[seg.p*kvDim:], vbAll[seg.row0*kvDim:(seg.row0+seg.seq)*kvDim])
			} else {
				copy(kBuf, kbAll[seg.row0*kvDim:(seg.row0+seg.seq)*kvDim])
				copy(vBuf, vbAll[seg.row0*kvDim:(seg.row0+seg.seq)*kvDim])
			}
			// The live row range: all of the segment, or, on the pruned
			// last layer, its last row alone — the single-text forward's
			// choice, which selects the 1-row tail kernels for Wo and FFN.
			row0, nRows, attOff := seg.row0, seg.seq, seg.p
			if pruned && seg.seq > 1 {
				row0, nRows, attOff = seg.row0+seg.seq-1, 1, seg.p+seg.seq-1
			}
			qbSeg := qb[row0*qDim : (row0+nRows)*qDim]
			attnSeg := attn[row0*qDim : (row0+nRows)*qDim]
			var a2o *tensor.Q8Act
			if fusedAttnQ && nRows >= qwen3AttnTiledMinSeq &&
				tensor.PrepQ8ActTwoPass(act, &s.act2, nRows, qDim) &&
				qwen3RunAttentionQ8(s, act, &s.act2, qbSeg, kBuf, vBuf, nRows, attOff, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers) {
				a2o = &s.act2
				if !pruned {
					// Wo must run now, before the next segment's attention
					// overwrites act/act2.
					xSeg := x[row0*dim : (row0+nRows)*dim]
					if a2o == nil {
						tensor.MatMulQ8P(xSeg, act, l.po, true, maxWorkers)
					} else {
						tensor.MatMulQ8PTwo(xSeg, act, a2o, l.po, true, maxWorkers)
					}
					fusedDone[si] = true
				}
			} else {
				// Same fallback as forwardPool: qwen3RunAttention picks the
				// tiled float kernel for seq>=64, the per-row path below it.
				// kBuf/vBuf are laid out from position 0, so off=attOff.
				qwen3RunAttention(s, attnSeg, qbSeg, kBuf, vBuf, nRows, attOff, hp.NHeads, hp.NKVHeads, hp.HeadDim, maxWorkers)
				a2o = quant(attnSeg, qDim, tp.o, nRows)
			}
			// Wo and the FFN for a pruned segment run here, on its last
			// row alone; other layers do them globally after the loop.
			if pruned && seg.seq > 1 {
				xSeg := x[row0*dim : (row0+nRows)*dim]
				if a2o == nil {
					tensor.MatMulQ8P(xSeg, act, l.po, true, maxWorkers)
				} else {
					tensor.MatMulQ8PTwo(xSeg, act, a2o, l.po, true, maxWorkers)
				}
				ffn(row0, nRows)
			}
		}
		if !pruned {
			// Non-pruned layers run Wo and the FFN over the whole
			// concatenation in one dispatch each. Under a prune,
			// one-row segments still need their Wo and FFN: they were
			// not pruned above, so run them here, one row each.
			anyFused, allFused := false, len(segs) > 0
			for _, done := range fusedDone {
				if done {
					anyFused = true
				} else {
					allFused = false
				}
			}
			if !anyFused {
				// Every segment's attention is in float: one global Wo.
				a2 := quant(attn, qDim, tp.o, mr)
				if a2 == nil {
					tensor.MatMulQ8P(x, act, l.po, true, maxWorkers)
				} else {
					tensor.MatMulQ8PTwo(x, act, a2, l.po, true, maxWorkers)
				}
			} else if !allFused {
				// Fused segments already ran Wo; the float ones run it
				// per segment (long segments are the fused ones, so
				// this loop is over the short remainder).
				for si, seg := range segs {
					if fusedDone[si] {
						continue
					}
					a2o := quant(attn[seg.row0*qDim:(seg.row0+seg.seq)*qDim], qDim, tp.o, seg.seq)
					xSeg := x[seg.row0*dim : (seg.row0+seg.seq)*dim]
					if a2o == nil {
						tensor.MatMulQ8P(xSeg, act, l.po, true, maxWorkers)
					} else {
						tensor.MatMulQ8PTwo(xSeg, act, a2o, l.po, true, maxWorkers)
					}
				}
			}
			ffn(0, mr)
		} else {
			for _, seg := range segs {
				if seg.seq == 1 {
					a2o := quant(attn[seg.row0*qDim:(seg.row0+1)*qDim], qDim, tp.o, 1)
					xSeg := x[seg.row0*dim : (seg.row0+1)*dim]
					if a2o == nil {
						tensor.MatMulQ8P(xSeg, act, l.po, true, maxWorkers)
					} else {
						tensor.MatMulQ8PTwo(xSeg, act, a2o, l.po, true, maxWorkers)
					}
					ffn(seg.row0, 1)
				}
			}
		}
	}
	outs := make([][]float32, len(segs))
	for i, seg := range segs {
		last := x[(seg.row0+seg.seq-1)*dim : (seg.row0+seg.seq)*dim]
		tmp := normed[:dim]
		tensor.RMSNorm(tmp, last, q.outputNorm, eps)
		out := make([]float32, dim)
		copy(out, tmp)
		outs[i] = out
	}
	q.noteEmbedAccelCPUPacked(segs)
	return outs, nil
}
