//go:build amd64

package tensor

import (
	"math"
	"math/rand"
	"testing"
)

func TestQ8PISADispatch(t *testing.T) {
	t.Logf("auto ISA=%s available=%v avx512vnni=%v avxvnni=%v avx2=%v",
		Q8PISAName(), Q8PAvailable(), hasAVX512VNNI, hasAVXVNNI, hasAVX2andFMA)
	// CI boxes vary in ISA (the noembedding job runs on AVX2-only runners),
	// so this only asserts consistency between the detector and the
	// dispatcher, not a specific ISA.
	if !Q8PAvailable() && !hasAVX512VNNI && !hasAVXVNNI && !hasAVX2andFMA {
		return // no asm on this box: auto must stay off
	}
	if !Q8PAvailable() {
		t.Fatalf("auto ISA %s reported unavailable", Q8PISAName())
	}
	switch Q8PISAName() {
	case "avx512":
		if !hasAVX512VNNI {
			t.Fatal("avx512 selected without hasAVX512VNNI")
		}
	case "avxvnni":
		if !hasAVXVNNI {
			t.Fatal("avxvnni selected without hasAVXVNNI")
		}
	case "avx2":
		if !hasAVX2andFMA {
			t.Fatal("avx2 selected without hasAVX2andFMA")
		}
	default:
		t.Fatalf("unknown auto ISA %q", Q8PISAName())
	}
}

func TestQ8PForcedISAQuantizeAndTile(t *testing.T) {
	defer forceQ8PISAForTest("") // restore auto
	isas := []string{}
	if hasAVX512VNNI {
		isas = append(isas, "avx512")
	}
	if hasAVXVNNI {
		isas = append(isas, "avxvnni")
	}
	if hasAVX2andFMA {
		isas = append(isas, "avx2")
	}
	rng := rand.New(rand.NewSource(42))
	for _, isa := range isas {
		t.Run(isa, func(t *testing.T) {
			forceQ8PISAForTest(isa)
			if Q8PISAName() != isa {
				t.Fatalf("got ISA %s want %s", Q8PISAName(), isa)
			}
			if !Q8PAvailable() {
				t.Fatal("unavailable")
			}
			// Quantizer vs Go reference (bit-exact)
			M, K := 9, 1024
			a := make([]float32, M*K)
			for i := range a {
				a[i] = float32(rng.NormFloat64() * math.Exp(rng.NormFloat64()*2))
			}
			for i := 0; i < 64; i++ {
				a[i] = 0
				a[64+i/2] = 1e-39
			}
			nb := K / 32
			qg := make([]int8, M*K)
			sg := make([]float32, M*nb)
			cg := make([]int32, M*nb)
			quantizeQ8ActGo(qg, sg, cg, a, M, K)
			act := QuantizeQ8Act(nil, a, M, K)
			for i := range qg {
				if qg[i] != act.Q[i] {
					t.Fatalf("q[%d] go=%d asm=%d", i, qg[i], act.Q[i])
				}
			}
			for i := range sg {
				if sg[i] != act.S[i] || cg[i] != act.C[i] {
					t.Fatalf("block %d s %g/%g c %d/%d", i, sg[i], act.S[i], cg[i], act.C[i])
				}
			}
			// Tile vs Go reference
			for _, K := range []int{32, 1024, 3072} {
				w := PackQ8P(q8pRandWeights(rng, 64, K))
				Mm := 7
				aa := make([]float32, Mm*K)
				for i := range aa {
					aa[i] = float32(rng.NormFloat64())
				}
				act2 := QuantizeQ8Act(nil, aa, Mm, K)
				for p := 0; p < 2; p++ {
					for m0 := 0; m0 < Mm; m0 += 4 {
						var g, s [128]float32
						q8pTileGo(&g, act2, w, m0, p)
						if !q8pTileAsm(&s, act2, w, m0, p) {
							t.Fatal("asm unavailable")
						}
						for i := range g {
							if d := math.Abs(float64(g[i] - s[i])); d > 1e-5*(1+math.Abs(float64(g[i]))) {
								t.Fatalf("K=%d p=%d m0=%d i=%d go=%g asm=%g", K, p, m0, i, g[i], s[i])
							}
						}
					}
				}
			}
		})
	}
}

// TestQ8PAVX2NoSaturation: |w|=|a|=127 proves the AVX2 sign-trick path does
// not saturate. Naive VPMADDUBSW(u8=w+128, s8=a) would compute 2·255·127=64770
// > 32767; abs(w)×sign(w)·a stays ≤ 2·127·127=32258.
func TestQ8PAVX2NoSaturation(t *testing.T) {
	if !hasAVX2andFMA {
		t.Skip("no AVX2")
	}
	defer forceQ8PISAForTest("")
	forceQ8PISAForTest("avx2")
	N, K := 32, 32
	wf := make([]float32, N*K)
	for i := range wf {
		wf[i] = 127
	}
	wt := QuantizeToQ8(wf, N, K)
	wt.PrepareScales()
	w := PackQ8P(wt)
	// Confirm packed bytes hit the u8 extremes (w=±127 → u8 255 or 1).
	var sawHi bool
	for _, b := range w.QB {
		if b == 255 {
			sawHi = true
			break
		}
	}
	if !sawHi {
		t.Fatal("expected u8=255 from w=+127")
	}
	a := make([]float32, 4*K)
	for i := range a {
		a[i] = 127
	}
	act := QuantizeQ8Act(nil, a, 4, K)
	var g, s [128]float32
	q8pTileGo(&g, act, w, 0, 0)
	if !q8pTileAsm(&s, act, w, 0, 0) {
		t.Fatal("asm")
	}
	for i := range g {
		if d := math.Abs(float64(g[i] - s[i])); d > 1e-4*(1+math.Abs(float64(g[i]))) {
			t.Fatalf("i=%d go=%g asm=%g (saturation?)", i, g[i], s[i])
		}
	}
	if g[0] == 0 {
		t.Fatal("zero output")
	}
	t.Logf("extreme tile out[0]=%g (go==avx2), |w|=|a|=127", g[0])
}

func TestQuantizeQ8ActResidualMatchesTwoStep(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("no Q8P asm")
	}
	defer forceQ8PISAForTest("")
	var isas []string
	if hasAVX512VNNI {
		isas = append(isas, "avx512")
	}
	if hasAVX2andFMA {
		isas = append(isas, "avx2")
	}
	rng := rand.New(rand.NewSource(7))
	shapes := [][2]int{{1, 32}, {9, 1024}, {32, 3072}, {7, 64}}
	for _, isa := range isas {
		t.Run(isa, func(t *testing.T) {
			forceQ8PISAForTest(isa)
			for _, sh := range shapes {
				M, K := sh[0], sh[1]
				a := make([]float32, M*K)
				for i := range a {
					a[i] = float32(rng.NormFloat64() * math.Exp(rng.NormFloat64()))
				}
				for i := 0; i < 32 && i < len(a); i++ {
					a[i] = 0
				}
				src := QuantizeQ8Act(nil, a, M, K)
				resid := make([]float32, M*K)
				Q8ActResidual(resid, a, src)
				want := QuantizeQ8Act(nil, resid, M, K)
				var got Q8Act
				if !QuantizeQ8ActResidual(&got, a, src) {
					t.Fatal("fused residual unavailable")
				}
				if got.M != want.M || got.Mpad != want.Mpad || got.K != want.K || len(got.Q) != len(want.Q) {
					t.Fatalf("M=%d K=%d shape got M=%d mp=%d K=%d qlen=%d want M=%d mp=%d qlen=%d",
						M, K, got.M, got.Mpad, got.K, len(got.Q), want.M, want.Mpad, len(want.Q))
				}
				for i := range want.Q {
					if got.Q[i] != want.Q[i] {
						t.Fatalf("isa=%s M=%d K=%d Q[%d]=%d want %d", isa, M, K, i, got.Q[i], want.Q[i])
					}
				}
				for i := range want.S {
					if got.S[i] != want.S[i] || got.C[i] != want.C[i] {
						t.Fatalf("isa=%s M=%d K=%d scale[%d]=%g/%d want %g/%d", isa, M, K, i, got.S[i], got.C[i], want.S[i], want.C[i])
					}
				}
			}
		})
	}
}

// The AVX-512 kernel sums the 128-wide dot as 16 lanes folded by a tree
// (VEXTRACTF64X4 + VPERMILPS), while Dot sums sequentially. The two
// association orders differ in the last float32 bits, so the bound is
// 1e-4 absolute instead of exact equality: after the 1/sqrt(128) scale the
// values are order 1, so 1e-4 stays far under the softmax noise floor.
func TestAttnDots128MatchesFloatDot(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	scale := float32(1 / math.Sqrt(128))
	for _, tc := range []struct{ n, stride, off int }{
		{1, 128, 0}, {7, 1024, 0}, {26, 1024, 0}, {128, 1024, 0},
		{26, 1024, 1}, {9, 128, 3},
	} {
		n, stride, off := tc.n, tc.stride, tc.off
		qpad := make([]float32, 128+off)
		kpad := make([]float32, (n-1)*stride+128+off)
		q := qpad[off:]
		k := kpad[off:]
		for i := range q {
			q[i] = float32(rng.NormFloat64())
		}
		for i := range k {
			k[i] = float32(rng.NormFloat64())
		}
		got := make([]float32, n)
		AttnDots128(got, q, k, n, stride, scale)
		for s := 0; s < n; s++ {
			var d float64
			base := s * stride
			for i := 0; i < 128; i++ {
				d += float64(q[i]) * float64(k[base+i])
			}
			want := float64(scale) * d
			ref := float64(Dot(q, k[base:base+128]) * scale)
			if math.Abs(float64(got[s])-want) > 1e-4 || math.Abs(float64(got[s])-ref) > 1e-4 {
				t.Fatalf("n=%d stride=%d off=%d s=%d got=%g want=%g dot=%g", n, stride, off, s, got[s], want, ref)
			}
		}
	}
}

func TestQ8PAdd32ScalarFallback(t *testing.T) {
	saved := hasAVX2andFMA
	hasAVX2andFMA = false
	t.Cleanup(func() { hasAVX2andFMA = saved })
	dst := make([]float32, 33)
	src := make([]float32, 33)
	for i := range dst {
		dst[i] = float32(i)*0.5 - 4
		src[i] = float32(10-i) * 0.25
	}
	row := dst[1:33]
	s := src[1:33]
	want := make([]float32, 32)
	for i := range want {
		want[i] = row[i] + s[i]
	}
	q8pAdd32(row, s)
	for i := range want {
		if row[i] != want[i] {
			t.Fatalf("[%d] got %v want %v", i, row[i], want[i])
		}
	}
}

// TestQ8PTileIsIdenticalAcrossISAs pins the invariant behind the
// MACLAW_Q8P_ISA switch: the three kernels must write the same float, not
// just a close one. The int32 dot is exact in all of them, so the float
// epilogue (scale multiply and the accumulate) has to use the same order
// too, otherwise the same machine would embed differently depending on
// which ISA the CPU offers.
func TestQ8PTileIsIdenticalAcrossISAs(t *testing.T) {
	if !Q8PAvailable() {
		t.Skip("no Q8P asm")
	}
	defer forceQ8PISAForTest("")
	var isas []string
	if hasAVX512VNNI {
		isas = append(isas, "avx512")
	}
	if hasAVXVNNI {
		isas = append(isas, "avxvnni")
	}
	if hasAVX2andFMA {
		isas = append(isas, "avx2")
	}
	if len(isas) < 2 {
		t.Skip("only one ISA on this CPU")
	}
	rng := rand.New(rand.NewSource(11))
	for _, spec := range [][4]int{{64, 64, 8, 0}, {128, 1024, 8, 1}, {256, 512, 12, 2}} {
		N, K, M, p := spec[0], spec[1], spec[2], spec[3]
		w := PackQ8P(q8pRandWeights(rng, N, K))
		act := QuantizeQ8Act(nil, randF32(rng, M*K, 1), M, K)
		forceQ8PISAForTest(isas[0])
		var base [128]float32
		q8pTile(&base, act, w, 0, p, 4)
		for _, isa := range isas[1:] {
			forceQ8PISAForTest(isa)
			var got [128]float32
			q8pTile(&got, act, w, 0, p, 4)
			for i := range base {
				if got[i] != base[i] {
					t.Fatalf("isa=%s N=%d K=%d M=%d p=%d [%d]: got %v want %v", isa, N, K, M, p, i, got[i], base[i])
				}
			}
		}
	}
}
