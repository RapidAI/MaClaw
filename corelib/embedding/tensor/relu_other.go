//go:build !arm64

package tensor

// reluZero keeps the scalar reference `if v < 0 { v = 0 }` semantics on the
// other architectures (NaN stays NaN, -0 stays -0).
func reluZero(v float32) float32 {
	if v < 0 {
		return 0
	}
	return v
}
