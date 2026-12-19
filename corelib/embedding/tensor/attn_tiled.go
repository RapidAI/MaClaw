package tensor

// attn_tiled.go — transposed-K tiled causal attention (head_dim 128).
//
// AttnCausalTiledKV is the amd64 AVX-512 path: K is transposed once per layer
// into a [nKV][128][nPad] workspace so Q·K runs as an outer product with no
// horizontal reduction, and P·V processes four query rows per V load. The
// portable fallback stays in qwen3CausalAttention / AttnCausal4.
//
// AttnKTAvailable reports whether this build has the kernel.
func AttnKTAvailable() bool { return attnKTAvail }

// AttnKTScratch returns the float32 workspace length AttnCausalTiledKV needs
// for nMax keys and nKV KV heads (head_dim 128, key rows padded to 64).
func AttnKTScratch(nMax, nKV int) int {
	if nMax <= 0 || nKV <= 0 {
		return 0
	}
	nPad := (nMax + 63) &^ 63
	return nKV * 128 * nPad
}
