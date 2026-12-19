package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestSiLUMulQuantTwoPassMatchesSeparate pins the fused SiLU+quantize kernel
// bit for bit against SiLUMul followed by QuantizeQ8Act[Residual]Parallel, and
// checks the float inputs are left untouched.
func TestSiLUMulQuantTwoPassMatchesSeparate(t *testing.T) {
	if !siluQuantAsmAvailable() {
		t.Skip("fused SiLU+quantize kernel unavailable")
	}
	rng := rand.New(rand.NewSource(41))
	sameAct := func(tag string, want, got *Q8Act) {
		t.Helper()
		if want.M != got.M || want.Mpad != got.Mpad || want.K != got.K || want.NB != got.NB {
			t.Fatalf("%s: shape mismatch", tag)
		}
		for i := range want.Q {
			if want.Q[i] != got.Q[i] {
				t.Fatalf("%s: Q[%d]=%d want %d", tag, i, got.Q[i], want.Q[i])
			}
		}
		for i := range want.S {
			if math.Float32bits(want.S[i]) != math.Float32bits(got.S[i]) || want.C[i] != got.C[i] {
				t.Fatalf("%s: block %d scale/corr mismatch", tag, i)
			}
		}
	}
	for _, sh := range []struct{ M, K int }{{1, 64}, {2, 128}, {3, 1024}, {5, 3072}, {13, 128}, {32, 1024}} {
		gate := make([]float32, sh.M*sh.K)
		up := make([]float32, sh.M*sh.K)
		for i := range gate {
			gate[i] = rng.Float32()*8 - 4
			up[i] = rng.Float32()*4 - 2
		}
		gorig := append([]float32(nil), gate...)
		uorig := append([]float32(nil), up...)
		for _, two := range []bool{false, true} {
			// reference
			gref := append([]float32(nil), gate...)
			SiLUMul(gref, up)
			want1 := QuantizeQ8ActParallel(nil, gref, sh.M, sh.K, 1)
			var want2 *Q8Act
			if two {
				want2 = &Q8Act{}
				if !QuantizeQ8ActResidual(want2, gref, want1) {
					t.Fatalf("residual unsupported")
				}
			}
			for _, nw := range []int{1, 4, 12} {
				d1 := &Q8Act{}
				d2 := &Q8Act{}
				ok := SiLUMulQuantTwoPass(d1, d2, gate, up, sh.M, sh.K, nw, two)
				if !ok {
					t.Fatalf("fused path rejected M=%d K=%d", sh.M, sh.K)
				}
				sameAct("fused", want1, d1)
				if two {
					sameAct("fused2", want2, d2)
				}
				for i := range gate {
					if gate[i] != gorig[i] || up[i] != uorig[i] {
						t.Fatalf("inputs modified at %d", i)
					}
				}
			}
		}
	}
}
