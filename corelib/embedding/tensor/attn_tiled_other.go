//go:build !amd64

package tensor

const attnKTAvail = false

// AttnCausalTiledKV has no kernel on this arch; callers check AttnKTAvailable.
func AttnCausalTiledKV(out, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) {
	panic("attn tiled: amd64 AVX-512 only")
}

// AttnCausalTiledKVQ8 has no kernel on this arch; callers check
// AttnQ8TwoPassAvailable and keep the separate attention/quantize phases.
func AttnCausalTiledKVQ8(dst1, dst2 *Q8Act, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) bool {
	return false
}
