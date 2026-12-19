package tensor

import (
	"sync"
	"sync/atomic"
)

// Fused SiLU(gate)*up -> two-pass int8 activation quantization.
//
// The separate pipeline (SiLUMul writing the float gate, then QuantizeQ8Act
// and QuantizeQ8ActResidual rereading it twice) moves ~32 MB per layer through
// L3/DRAM for Qwen3-Embedding-0.6B's FFN. Here each row is computed into a
// per-worker L1-resident buffer and quantized from there, so the float product
// is never written to the layer buffers at all. The quantized bytes are the
// same as the separate calls because the same kernels run on the same floats.

var siluRowBufPool = sync.Pool{
	New: func() any {
		b := make([]float32, 0, 4096)
		return &b
	},
}

func getSiluRowBuf(n int) *[]float32 {
	bp := siluRowBufPool.Get().(*[]float32)
	if cap(*bp) < n {
		*bp = make([]float32, n)
	}
	*bp = (*bp)[:n]
	return bp
}

// SiLUMulQuantTwoPass runs the fused FFN activation + activation quantization
// for M rows of K floats. It fills dst1 and, when two is set, dst2 (the
// residual pass); dst1/dst2 metadata and Mpad padding rows match the separate
// quantizers. gate and up are read-only. False means this build has no fused
// AVX-512 kernel and the caller must keep the separate phases.
func SiLUMulQuantTwoPass(dst1, dst2 *Q8Act, gate, up []float32, M, K, maxWorkers int, two bool) bool {
	if !siluQuantAsmAvailable() || dst1 == nil || M <= 0 || K <= 0 || K%32 != 0 ||
		len(gate) < M*K || len(up) < M*K {
		return false
	}
	if two && dst2 == nil {
		return false
	}
	nb := K / 32
	mp := (M + 3) &^ 3
	prep := func(d *Q8Act) {
		d.M, d.Mpad, d.K, d.NB = M, mp, K, nb
		if cap(d.Q) < mp*K {
			d.Q = make([]int8, mp*K)
		}
		d.Q = d.Q[:mp*K]
		if cap(d.S) < mp*nb {
			d.S = make([]float32, mp*nb)
			d.C = make([]int32, mp*nb)
		}
		d.S = d.S[:mp*nb]
		d.C = d.C[:mp*nb]
		d.X2 = false
	}
	prep(dst1)
	if two {
		prep(dst2)
	}
	nw := maxWorkers
	if nw <= 0 || nw > poolWorkers() {
		nw = poolWorkers()
	}
	if nw > M {
		nw = M
	}
	if nw < 1 {
		nw = 1
	}
	runRow := func(row int, buf []float32) {
		g := gate[row*K : (row+1)*K]
		u := up[row*K : (row+1)*K]
		q := dst1.Q[row*K : (row+1)*K]
		s := dst1.S[row*nb : (row+1)*nb]
		c := dst1.C[row*nb : (row+1)*nb]
		if two {
			q2 := dst2.Q[row*K : (row+1)*K]
			s2 := dst2.S[row*nb : (row+1)*nb]
			c2 := dst2.C[row*nb : (row+1)*nb]
			siluQuantRowAsm(buf, g, u, nb, q, s, c, q2, s2, c2, true)
			return
		}
		siluQuantRowAsm(buf, g, u, nb, q, s, c, nil, nil, nil, false)
	}
	if nw == 1 {
		bp := getSiluRowBuf(K)
		buf := *bp
		for row := 0; row < M; row++ {
			runRow(row, buf)
		}
		*bp = buf[:0]
		siluRowBufPool.Put(bp)
	} else {
		var next atomic.Int64
		ParallelRangesN(nw, func() {
			bp := getSiluRowBuf(K)
			buf := *bp
			for {
				row := int(next.Add(1)) - 1
				if row >= M {
					break
				}
				runRow(row, buf)
			}
			*bp = buf[:0]
			siluRowBufPool.Put(bp)
		})
	}
	if mp > M {
		clear(dst1.Q[M*K:])
		clear(dst1.S[M*nb:])
		clear(dst1.C[M*nb:])
		if two {
			clear(dst2.Q[M*K:])
			clear(dst2.S[M*nb:])
			clear(dst2.C[M*nb:])
		}
	}
	return true
}
