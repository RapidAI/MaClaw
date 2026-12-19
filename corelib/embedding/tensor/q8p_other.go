//go:build !amd64 && !arm64

package tensor

// Q8PAvailable reports whether the assembly Q8P kernel is usable.
func Q8PAvailable() bool { return false }

// Q8PISAName is "off" when no Q8P asm is built.
func Q8PISAName() string { return "off" }

func q8pTileAsm(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p int) bool { return false }

func q8pTileTailAsm(out *[128]float32, act *Q8Act, w *Q8Packed, m0, p, rows int) bool {
	return false
}

func q8pTileTailTwoAsm(dst1, dst2 *[128]float32, a1, a2 *Q8Act, w *Q8Packed, m0, p, rows int) bool {
	return false
}

func quantizeQ8ActAsm(dst *Q8Act, a []float32, M, K int) bool { return false }

func quantizeQ8ResidualAsm(dst *Q8Act, a []float32, src *Q8Act) bool { return false }

func q8pAdd32Asm(dst, src []float32) bool { return false }

func q8pEpi32Asm(dst, src, bias []float32, relu, accum bool) bool { return false }

func attnWSum128Asm(out, w, v []float32, rows, stride int, scale float32) bool { return false }

func attnDots128Asm(out, q, k []float32, n, stride int, scale float32) bool { return false }

func quantizeQ8ActX2Asm(dst *Q8Act, a []float32, M, K int) bool { return false }

func q8pTileStoreAsm(out []float32, act *Q8Act, w *Q8Packed, m0, p, N int) bool { return false }

func q8pTileAddAsm(out []float32, act *Q8Act, w *Q8Packed, m0, p, N int) bool { return false }
