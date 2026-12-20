package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestFloat16To32FastIsExact pins the invariant the panel pack relies on:
// float16to32Fast must be bit-identical to float16to32 for every one of the
// 65536 half-precision patterns, because the panel path uses the fast
// variant where the row-at-a-time path used the exact one.
func TestFloat16To32FastIsExact(t *testing.T) {
	for h := 0; h < 1<<16; h++ {
		a := math.Float32bits(float16to32(uint16(h)))
		b := math.Float32bits(float16to32Fast(uint16(h)))
		if a != b {
			t.Fatalf("h=%04x slow=%08x fast=%08x", h, a, b)
		}
	}
}

// packQ8PRowsRef is the row-at-a-time pack the panel-gather copy replaced.
// It stays as the reference the panel path is checked against.
func packQ8PRowsRef(t *Q8Tensor, qb []byte, sb []float32) {
	N, K := t.Rows, t.Cols
	nb := K / 32
	for n := 0; n < N; n++ {
		pair, nn := n/32, n%32
		for b := 0; b < nb; b++ {
			blk := t.Data[(n*nb+b)*q8BlockBytes : (n*nb+b+1)*q8BlockBytes]
			sb[(pair*nb+b)*32+nn] = float16to32(uint16(blk[0]) | uint16(blk[1])<<8)
			base := (pair*nb + b) * 8 * 128
			for j := 0; j < 8; j++ {
				o := base + j*128 + nn*4
				if q8pPackSigned {
					copy(qb[o:o+4], blk[2+j*4:2+j*4+4])
				} else {
					qb[o] = blk[2+j*4] + 128
					qb[o+1] = blk[2+j*4+1] + 128
					qb[o+2] = blk[2+j*4+2] + 128
					qb[o+3] = blk[2+j*4+3] + 128
				}
			}
		}
	}
}

// TestPackQ8PPanelMatchesRowPack pins the panel-gather pack against the
// row-at-a-time copy it replaced: the packed weights must be byte-identical,
// including the block scales.
func TestPackQ8PPanelMatchesRowPack(t *testing.T) {
	rng := rand.New(rand.NewSource(20261221))
	for _, spec := range []struct{ N, K int }{
		{32, 32}, {64, 64}, {1024, 1024}, {2048, 1024}, {1024, 3072}, {3072, 1024}, {96, 96},
	} {
		nb := spec.K / 32
		wt := q8pRandWeights(rng, spec.N, spec.K)
		qbRef := make([]byte, spec.N*spec.K)
		sbRef := make([]float32, spec.N*nb)
		packQ8PRowsRef(wt, qbRef, sbRef)

		qbNew := make([]byte, spec.N*spec.K)
		sbNew := make([]float32, spec.N*nb)
		packQ8PPanels(wt, qbNew, sbNew, q8pPackSigned)

		for i := range qbRef {
			if qbRef[i] != qbNew[i] {
				t.Fatalf("%dx%d: QB byte %d differs ref=%d new=%d", spec.N, spec.K, i, qbRef[i], qbNew[i])
			}
		}
		for i := range sbRef {
			if math.Float32bits(sbRef[i]) != math.Float32bits(sbNew[i]) {
				t.Fatalf("%dx%d: SB[%d] differs ref=%v new=%v", spec.N, spec.K, i, sbRef[i], sbNew[i])
			}
		}
	}
}

// TestPackQ8PPanelSignedLayout checks the arm64 SDOT layout (plain s8, no
// +128 offset) through the panel path as well.
func TestPackQ8PPanelSignedLayout(t *testing.T) {
	old := q8pPackSigned
	q8pPackSigned = true
	defer func() { q8pPackSigned = old }()
	rng := rand.New(rand.NewSource(20261222))
	for _, spec := range []struct{ N, K int }{{64, 64}, {1024, 1024}, {1024, 3072}} {
		nb := spec.K / 32
		wt := q8pRandWeights(rng, spec.N, spec.K)
		qbRef := make([]byte, spec.N*spec.K)
		sbRef := make([]float32, spec.N*nb)
		packQ8PRowsRef(wt, qbRef, sbRef)
		qbNew := make([]byte, spec.N*spec.K)
		sbNew := make([]float32, spec.N*nb)
		packQ8PPanels(wt, qbNew, sbNew, true)
		for i := range qbRef {
			if qbRef[i] != qbNew[i] {
				t.Fatalf("signed %dx%d: QB byte %d differs ref=%d new=%d", spec.N, spec.K, i, qbRef[i], qbNew[i])
			}
		}
	}
}
