//go:build arm64

package tensor

// reluZero is the FFN-up ReLU epilogue. On arm64 the builtin max compiles to
// a single branchless FMAXS (NaN is preserved; -0 normalises to +0).
func reluZero(v float32) float32 { return max(v, 0) }
