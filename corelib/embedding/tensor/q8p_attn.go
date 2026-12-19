package tensor

// Attention-output two-pass quantization.
//
// The Qwen3 attention output is consumed only by the output-projection matmul
// as two-pass Q8P activations. Instead of writing a [seq][qDim] float matrix
// and quantizing it in a separate parallel phase, the tiled attention kernel
// writes each finished (row, head) 128-float vector straight into dst1/dst2:
// a head is four whole 32-float quantizer blocks and the quantizer is
// block-independent, so the bytes are identical to quantizing the full matrix
// afterwards (QuantizeQ8ActTwoPassParallel).

// AttnQ8TwoPassAvailable reports whether the fused attention quantizer exists
// on this build/CPU (amd64 AVX-512 fused two-pass quantizer, Q8P active).
func AttnQ8TwoPassAvailable() bool { return q8pFuseAvailable() }

// PrepQ8ActTwoPass prepares dst1/dst2 (which must be distinct) for M rows of
// K columns (K % 32 == 0) and clears the padded rows, leaving the same buffer
// state that QuantizeQ8ActTwoPassParallel leaves behind. False when the fused
// quantizer is unavailable or dst1 aliases dst2.
func PrepQ8ActTwoPass(dst1, dst2 *Q8Act, M, K int) bool {
	if !q8pFuseAvailable() || dst1 == nil || dst2 == nil || dst1 == dst2 || M <= 0 || K <= 0 || K%32 != 0 {
		return false
	}
	nb := K / 32
	mp := (M + 3) &^ 3
	prepQ8ActDims(dst1, M, K, nb)
	prepQ8ActDims(dst2, M, K, nb)
	if mp > M {
		clear(dst1.Q[M*K:])
		clear(dst1.S[M*nb:])
		clear(dst1.C[M*nb:])
		clear(dst2.Q[M*K:])
		clear(dst2.S[M*nb:])
		clear(dst2.C[M*nb:])
	}
	return true
}
