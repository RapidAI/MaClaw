package tensor

// Epilogue modes shared by the arm64 fused triple-store kernels and their q8
// panel callers. The values are part of the assembly contract: 0 plain bias
// add, 1 biased ReLU with reluZero semantics, 2 residual accumulate
// (out += dot + bias, two roundings).
const (
	tripleStorePlain = iota
	tripleStoreReLU
	tripleStoreAccum
)
