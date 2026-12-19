package tensor

import (
	"math/rand"
	"testing"
)

// TestQuantizeQ8ActSpanMatchesWhole pins the contract the fused attention
// epilogue relies on: quantizing 128-float head spans one at a time produces
// the same two-pass bytes as quantizing the whole matrix (the quantizer is
// block-independent and a head is four whole blocks).
func TestQuantizeQ8ActSpanMatchesWhole(t *testing.T) {
	if !AttnQ8TwoPassAvailable() {
		t.Skip("fused two-pass attention quantizer unavailable on this CPU")
	}
	rng := rand.New(rand.NewSource(21))
	const K = 2048
	const heads = K / 128
	for _, M := range []int{1, 3, 26, 64} {
		a := make([]float32, M*K)
		for i := range a {
			a[i] = rng.Float32()*4 - 2
		}
		var w1, w2 Q8Act
		if !QuantizeQ8ActTwoPassParallel(&w1, &w2, a, M, K, 4) {
			t.Fatal("whole-matrix two-pass quantize refused")
		}
		var s1, s2 Q8Act
		if !PrepQ8ActTwoPass(&s1, &s2, M, K) {
			t.Fatal("PrepQ8ActTwoPass refused")
		}
		if PrepQ8ActTwoPass(&s1, &s1, M, K) {
			t.Fatal("PrepQ8ActTwoPass accepted aliased destinations")
		}
		nb := K / 32
		for row := 0; row < M; row++ {
			for h := 0; h < heads; h++ {
				off := row*K + h*128
				qOff, sOff := row*K+h*128, row*nb+h*4
				quantTwoPassRowAsm(
					s1.Q[qOff:qOff+128], s1.S[sOff:sOff+4], s1.C[sOff:sOff+4],
					s2.Q[qOff:qOff+128], s2.S[sOff:sOff+4], s2.C[sOff:sOff+4],
					a[off:off+128], 4)
			}
		}
		if !equalI8(w1.Q, s1.Q) || !equalI8(w2.Q, s2.Q) {
			t.Fatalf("M=%d: int8 bytes differ from whole-matrix quantize", M)
		}
		if !equalF32(w1.S, s1.S) || !equalF32(w2.S, s2.S) ||
			!equalI32(w1.C, s1.C) || !equalI32(w2.C, s2.C) {
			t.Fatalf("M=%d: scales or corrections differ", M)
		}
		// Both paths must leave the padded rows zeroed.
		for i := M * K; i < len(w1.Q); i++ {
			if s1.Q[i] != 0 || s2.Q[i] != 0 {
				t.Fatalf("M=%d: padded row byte %d not zero", M, i)
			}
		}
	}
}

func equalI8(a, b []int8) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalF32(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalI32(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
