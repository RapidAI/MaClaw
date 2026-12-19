//go:build amd64

package tensor

import (
	"math"
	"testing"
)

// TestQ8ParallelPrebuildPanelsMatchSerial checks the distributed panel build
// fills the same bytes as the serial builder for the K=2048 u8 layout,
// including the zero-padded tail panel (M=17 → 3 panels), and that K=512
// shapes stay on the per-worker quantize path (the barrier costs more than the
// ~6µs/worker redundancy it would save there).
func TestQ8ParallelPrebuildPanelsMatchSerial(t *testing.T) {
	if !hasAVX512VNNI {
		t.Skip("no VNNI")
	}
	old := q8ParallelPrebuild
	defer SetQ8ParallelPrebuildForTest(old)
	const M = 17
	for _, tc := range []struct {
		name        string
		K, N        int
		relu, accum bool
		wantPre     bool
	}{
		{"k512", 512, 1536, false, false, false},
		{"k2048", 2048, 512, false, true, true},
	} {
		a := make([]float32, M*tc.K)
		for i := range a {
			a[i] = float32((i%13)-6) * 0.07
		}
		b := &Q8Tensor{Rows: tc.N, Cols: tc.K, Scales: make([]float32, tc.N*(tc.K/q8BlockSize))}
		kind, n := q8PrebuiltKind(a, b, M, tc.N, tc.K, tc.relu, tc.accum)
		if kind == q8PrebuiltNone || n != (M+7)/8 {
			t.Fatalf("%s: kind=%d n=%d", tc.name, kind, n)
		}
		SetQ8ParallelPrebuildForTest(false)
		if pre := q8PrebuiltAParallel(a, b, M, tc.N, tc.K, tc.relu, tc.accum, 4); pre != nil {
			q8PrebuiltAPut(pre)
			t.Fatalf("%s: disabled prebuild returned panels", tc.name)
		}
		SetQ8ParallelPrebuildForTest(true)
		pre := q8PrebuiltAParallel(a, b, M, tc.N, tc.K, tc.relu, tc.accum, 4)
		if !tc.wantPre {
			if pre != nil {
				q8PrebuiltAPut(pre)
				t.Fatalf("%s: distributed prebuild should stay off for this layout", tc.name)
			}
			continue
		}
		if pre == nil {
			t.Fatalf("%s: distributed prebuild returned nil", tc.name)
		}
		want := q8K2048PanelsFor(a, M)
		if len(pre.k2048) != len(want) {
			t.Fatalf("%s: panels %d want %d", tc.name, len(pre.k2048), len(want))
		}
		for i := range want {
			if *pre.k2048[i] != *want[i] {
				t.Fatalf("%s: panel %d differs", tc.name, i)
			}
			q8APanelPool.Put(want[i])
		}
		q8PrebuiltAPut(pre)
	}
}

// TestQ8ParallelPrebuildMatchesPerWorkerQuantize verifies the distributed
// prebuild path is bit-identical to the per-worker quantize path for the three
// SenseVoice GEMM shapes, full and partial-tail row counts, and that turning
// it off still produces the same results.
func TestQ8ParallelPrebuildMatchesPerWorkerQuantize(t *testing.T) {
	if !hasAVX512VNNI {
		t.Skip("no VNNI")
	}
	old := q8ParallelPrebuild
	defer SetQ8ParallelPrebuildForTest(old)
	rng := uint32(777)
	next := func() float32 {
		rng = rng*1664525 + 1013904223
		return float32(rng>>8)/float32(1<<24)*2 - 1
	}
	shapes := []struct {
		name      string
		M         int
		N, K      int
		relu, add bool
	}{
		{"qkv", 97, 1536, 512, false, false},
		{"ffnup", 97, 2048, 512, true, false},
		{"ffndown", 97, 512, 2048, false, true},
		{"qkv_tail9", 9, 1536, 512, false, false},
		{"ffnup_tail17", 17, 2048, 512, true, false},
		{"ffndown_tail17", 17, 512, 2048, false, true},
		{"qkv_short8", 8, 1536, 512, false, false},
	}
	for _, sh := range shapes {
		for trial := 0; trial < 2; trial++ {
			M, N, K := sh.M, sh.N, sh.K
			a := make([]float32, M*K)
			for i := range a {
				a[i] = next() * 0.5
			}
			bdata := make([]float32, N*K)
			for i := range bdata {
				bdata[i] = next() * 0.3
			}
			w := QuantizeToQ8(bdata, N, K)
			bias := make([]float32, N)
			for i := range bias {
				bias[i] = next() * 0.05
			}
			mul := func(out []float32) {
				switch {
				case sh.add:
					MatMulQ8BiasAdd(out, a, w, bias, M, N, K)
				case sh.relu:
					MatMulQ8BiasReLU(out, a, w, bias, M, N, K)
				default:
					MatMulQ8Bias(out, a, w, bias, M, N, K)
				}
			}
			mkOut := func() []float32 {
				out := make([]float32, M*N)
				if sh.add {
					for i := range out {
						out[i] = float32((i*7)%23) * 0.01
					}
				}
				return out
			}
			SetQ8ParallelPrebuildForTest(false)
			ref := mkOut()
			mul(ref)
			SetQ8ParallelPrebuildForTest(true)
			got := mkOut()
			mul(got)
			for i := range ref {
				if math.Float32bits(ref[i]) != math.Float32bits(got[i]) {
					t.Fatalf("%s trial %d M=%d: [%d] prebuild %v vs per-worker %v", sh.name, trial, M, i, got[i], ref[i])
				}
			}
		}
	}
}
