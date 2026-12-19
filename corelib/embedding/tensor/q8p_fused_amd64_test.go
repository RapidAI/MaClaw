//go:build amd64

package tensor

import (
	"math"
	"math/rand"
	"testing"
)

// TestQ8PTileFusedWriteBack pins the fused store/add tile kernels bit for bit
// against the staged [128]float32 tile + q8pWrite32 path.
func TestQ8PTileFusedWriteBack(t *testing.T) {
	if !hasAVX512 || !Q8PAvailable() {
		t.Skip("AVX-512 Q8P kernel unavailable")
	}
	rng := rand.New(rand.NewSource(11))
	const M, N, K = 8, 64, 128
	a := make([]float32, M*K)
	for i := range a {
		a[i] = rng.Float32()*4 - 2
	}
	act := QuantizeQ8Act(nil, a, M, K)
	q8 := &Q8Tensor{Rows: N, Cols: K, Data: make([]byte, N*(K/32)*q8BlockBytes)}
	for n := 0; n < N; n++ {
		for b := 0; b < K/32; b++ {
			blk := q8.Data[(n*(K/32)+b)*q8BlockBytes : (n*(K/32)+b+1)*q8BlockBytes]
			d := float16to32(uint16(0x3c00)) // 1.0 scale
			blk[0] = byte(math.Float32bits(d))
			blk[1] = byte(math.Float32bits(d) >> 8)
			for k := 0; k < 32; k++ {
				blk[2+k] = byte(int8(rng.Intn(255) - 127))
			}
		}
	}
	w := PackQ8P(q8)
	if w == nil {
		t.Fatal("pack failed")
	}
	for p := 0; p < N/32; p++ {
		for _, m0 := range []int{0, 4} {
			// store arm
			base := make([]float32, M*N)
			got := make([]float32, M*N)
			var tile [128]float32
			q8pTile(&tile, act, w, m0, p, 4)
			q8pWriteTile(base, &tile, m0, 4, N, p*32, nil, false, false)
			if !q8pTileStoreAsm(got, act, w, m0, p, N) {
				t.Fatalf("store kernel not selected (p=%d m0=%d)", p, m0)
			}
			for i := range base {
				if math.Float32bits(base[i]) != math.Float32bits(got[i]) {
					t.Fatalf("store mismatch p=%d m0=%d idx=%d: %v vs %v", p, m0, i, base[i], got[i])
				}
			}
			// add arm
			pre := make([]float32, M*N)
			addBase := make([]float32, M*N)
			addGot := make([]float32, M*N)
			for i := range pre {
				pre[i] = rng.Float32()*8 - 4
			}
			copy(addBase, pre)
			copy(addGot, pre)
			q8pTile(&tile, act, w, m0, p, 4)
			q8pWriteTile(addBase, &tile, m0, 4, N, p*32, nil, true, false)
			if !q8pTileAddAsm(addGot, act, w, m0, p, N) {
				t.Fatalf("add kernel not selected (p=%d m0=%d)", p, m0)
			}
			for i := range addBase {
				if math.Float32bits(addBase[i]) != math.Float32bits(addGot[i]) {
					t.Fatalf("add mismatch p=%d m0=%d idx=%d: %v vs %v", p, m0, i, addBase[i], addGot[i])
				}
			}
		}
	}
}
