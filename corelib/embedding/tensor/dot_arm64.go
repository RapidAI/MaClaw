//go:build arm64

package tensor

// dotF32NEON computes sum(a[i]*b[i]) over n elements with ARM64 NEON.
//
//go:noescape
func dotF32NEON(a, b *float32, n int) float32

// dotAccel returns the ARM64 NEON dot product when the kernel applies.
// vek32.Dot is scalar on arm64, so every hot plain dot flows through here.
func dotAccel(a, b []float32) (float32, bool) {
	if len(a) >= 4 && len(b) >= len(a) {
		return dotF32NEON(&a[0], &b[0], len(a)), true
	}
	return 0, false
}
