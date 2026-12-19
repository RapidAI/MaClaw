//go:build arm64

package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestQ8PEpi32NEONMatchesScalar pins the NEON 32-float epilogue against the
// Go reference bit for bit, including NaN, ±Inf and signed zeros.
func TestQ8PEpi32NEONMatchesScalar(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	modes := []struct {
		relu, accum bool
	}{{false, false}, {true, false}, {false, true}, {true, true}}
	for _, md := range modes {
		for trial := 0; trial < 20; trial++ {
			dst0 := q8pRand32(rng)
			src := q8pRand32(rng)
			bias := q8pRand32(rng)
			dst0[0] = float32(math.Copysign(0, -1))
			src[1] = float32(math.NaN())
			dst0[2] = float32(math.NaN())
			src[3] = float32(math.Inf(-1))
			src[4] = float32(math.Inf(1))
			bias[5] = float32(math.NaN())
			bias[6] = float32(math.Copysign(0, -1))
			src[7] = 0
			bias[8] = -1
			got := append([]float32(nil), dst0...)
			ref := append([]float32(nil), dst0...)
			mode := 0
			if md.relu {
				mode |= 1
			}
			if md.accum {
				mode |= 2
			}
			q8pEpi32NEON(&got[0], &src[0], &bias[0], mode)
			q8pSplitEpilogue(ref, src, bias, md.accum, md.relu)
			for i := range ref {
				if !q8pSameF32(got[i], ref[i]) {
					t.Fatalf("neon relu=%v accum=%v trial=%d [%d] got %v ref %v", md.relu, md.accum, trial, i, got[i], ref[i])
				}
			}
		}
	}
}
