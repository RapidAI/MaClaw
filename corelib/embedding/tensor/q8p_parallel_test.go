package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestQuantizeQ8ActParallelMatchesSerial pins byte-for-byte parity between the
// row-parallel activation quantizers (serial, residual and two-pass residual)
// and their serial forms across row counts, M%4 padding tails and worker caps.
func TestQuantizeQ8ActParallelMatchesSerial(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("Q8P kernel unavailable")
	}
	rng := rand.New(rand.NewSource(3))
	sameAct := func(t *testing.T, tag string, want, got *Q8Act) {
		t.Helper()
		if want.M != got.M || want.Mpad != got.Mpad || want.K != got.K || want.NB != got.NB {
			t.Fatalf("%s: shape mismatch %+v vs %+v", tag, want, got)
		}
		if len(want.Q) != len(got.Q) || len(want.S) != len(got.S) || len(want.C) != len(got.C) {
			t.Fatalf("%s: scratch length mismatch", tag)
		}
		for i := range want.Q {
			if want.Q[i] != got.Q[i] {
				t.Fatalf("%s: Q[%d] = %d, want %d", tag, i, got.Q[i], want.Q[i])
			}
		}
		for i := range want.S {
			if math.Float32bits(want.S[i]) != math.Float32bits(got.S[i]) || want.C[i] != got.C[i] {
				t.Fatalf("%s: block %d scale/corr mismatch", tag, i)
			}
		}
	}
	for _, sh := range []struct{ M, K int }{{1, 64}, {3, 64}, {4, 64}, {5, 128}, {8, 64}, {17, 1024}, {64, 1024}} {
		a := make([]float32, sh.M*sh.K)
		for i := range a {
			a[i] = rng.Float32()*4 - 2
		}
		serial := QuantizeQ8Act(nil, a, sh.M, sh.K)
		for _, w := range []int{1, 2, 4, 12} {
			got := QuantizeQ8ActParallel(nil, a, sh.M, sh.K, w)
			sameAct(t, "quant", serial, got)
		}
		residSerial := &Q8Act{}
		okSerial := QuantizeQ8ActResidual(residSerial, a, serial)
		for _, w := range []int{1, 2, 4, 12} {
			got := &Q8Act{}
			ok := QuantizeQ8ActResidualParallel(got, a, serial, w)
			if ok != okSerial {
				t.Fatalf("M=%d K=%d w=%d: residual supported=%v, serial=%v", sh.M, sh.K, w, ok, okSerial)
			}
			if !ok {
				continue
			}
			sameAct(t, "residual", residSerial, got)
		}
	}
}

// TestQ8PFlattenedScheduleMatchesSerial pins the equal-work (panel, row-group)
// GEMM dispatch bit for bit against the serial run across M tails, panel
// counts that do not divide the worker count, bias/ReLU arms and both
// activation terms.
func TestQ8PFlattenedScheduleMatchesSerial(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("Q8P kernel unavailable")
	}
	rng := rand.New(rand.NewSource(29))
	mkWeight := func(N, K int) *Q8Packed {
		q8 := &Q8Tensor{Rows: N, Cols: K, Data: make([]byte, N*(K/32)*q8BlockBytes)}
		for n := 0; n < N; n++ {
			for b := 0; b < K/32; b++ {
				blk := q8.Data[(n*(K/32)+b)*q8BlockBytes : (n*(K/32)+b+1)*q8BlockBytes]
				d := float16to32(uint16(rng.Intn(0x3c00) + 0x3000))
				bits := math.Float32bits(d)
				blk[0] = byte(bits)
				blk[1] = byte(bits >> 8)
				for k := 0; k < 32; k++ {
					blk[2+k] = byte(int8(rng.Intn(255) - 127))
				}
			}
		}
		w := PackQ8P(q8)
		if w == nil {
			t.Fatal("pack failed")
		}
		return w
	}
	mkAct := func(M, K int) []float32 {
		a := make([]float32, M*K)
		for i := range a {
			a[i] = rng.Float32()*4 - 2
		}
		return a
	}
	same := func(tag string, want, got []float32) {
		t.Helper()
		if len(want) != len(got) {
			t.Fatalf("%s: length mismatch", tag)
		}
		for i := range want {
			if math.Float32bits(want[i]) != math.Float32bits(got[i]) {
				t.Fatalf("%s: idx %d = %v, want %v", tag, i, got[i], want[i])
			}
		}
	}
	workers := []int{2, 3, 5, 12}
	for _, sh := range []struct{ M, N, K int }{
		{1, 160, 64}, {2, 160, 128}, {3, 160, 64}, {5, 224, 64}, {13, 160, 128}, {17, 320, 256},
	} {
		w := mkWeight(sh.N, sh.K)
		a := mkAct(sh.M, sh.K)
		act := QuantizeQ8Act(nil, a, sh.M, sh.K)
		act2 := &Q8Act{}
		var act2p *Q8Act
		if QuantizeQ8ActResidual(act2, a, act) {
			act2p = act2
		}
		bias := make([]float32, sh.N)
		for i := range bias {
			bias[i] = rng.Float32() - 0.5
		}
		// One-pass, both accum arms, and bias/ReLU epilogue.
		for _, accum := range []bool{false, true} {
			pre := make([]float32, sh.M*sh.N)
			if accum {
				for i := range pre {
					pre[i] = rng.Float32()*2 - 1
				}
			}
			want := append([]float32(nil), pre...)
			q8pMatMul(want, act, nil, w, nil, accum, false, 1)
			for _, nw := range workers {
				got := append([]float32(nil), pre...)
				q8pMatMul(got, act, nil, w, nil, accum, false, nw)
				same("one-pass", want, got)
			}
			// bias / ReLU arm (act2 == nil in production).
			for _, relu := range []bool{false, true} {
				wb := append([]float32(nil), pre...)
				gb := append([]float32(nil), pre...)
				q8pMatMul(wb, act, nil, w, bias, accum, relu, 1)
				for _, nw := range workers {
					copy(gb, pre)
					q8pMatMul(gb, act, nil, w, bias, accum, relu, nw)
					same("bias", wb, gb)
				}
			}
		}
		// Two-term path (two-pass activation contract).
		if act2p != nil {
			for _, accum := range []bool{false, true} {
				want := make([]float32, sh.M*sh.N)
				got := make([]float32, sh.M*sh.N)
				pre := make([]float32, sh.M*sh.N)
				if accum {
					for i := range pre {
						pre[i] = rng.Float32()*2 - 1
					}
				}
				copy(want, pre)
				copy(got, pre)
				q8pMatMul(want, act, act2, w, nil, accum, false, 1)
				for _, nw := range workers {
					copy(got, pre)
					q8pMatMul(got, act, act2, w, nil, accum, false, nw)
					same("two", want, got)
				}
			}
		}
	}
	// Multiple matrices in one dispatch: panel counts 160, 96, 64 are not
	// multiples of the worker counts.
	ws := []*Q8Packed{mkWeight(160, 128), mkWeight(96, 128), mkWeight(64, 128)}
	const M, N0, N1, N2, K = 13, 160, 96, 64, 128
	a := mkAct(M, K)
	act := QuantizeQ8Act(nil, a, M, K)
	act2 := &Q8Act{}
	two := QuantizeQ8ActResidual(act2, a, act)
	var a2 *Q8Act
	if two {
		a2 = act2
	}
	for _, twoTerm := range []bool{false, true} {
		if twoTerm && a2 == nil {
			continue
		}
		want := [][]float32{make([]float32, M*N0), make([]float32, M*N1), make([]float32, M*N2)}
		got := [][]float32{make([]float32, M*N0), make([]float32, M*N1), make([]float32, M*N2)}
		if twoTerm {
			MatMulQ8PMultiTwo(want, act, a2, ws, 1)
		} else {
			MatMulQ8PMulti(want, act, ws, 1)
		}
		for _, nw := range workers {
			if twoTerm {
				MatMulQ8PMultiTwo(got, act, a2, ws, nw)
			} else {
				MatMulQ8PMulti(got, act, ws, nw)
			}
			for i := range want {
				same("multi", want[i], got[i])
			}
		}
	}
}
