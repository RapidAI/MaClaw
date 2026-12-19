//go:build !amd64

package tensor

const attnKTAvail = false

// AttnCausalTiledKV has no kernel on this arch; callers check AttnKTAvailable.
func AttnCausalTiledKV(out, qb, kb, vb, kt []float32, seq, off, nHeads, nKV, maxWorkers int) {
	panic("attn tiled: amd64 AVX-512 only")
}
