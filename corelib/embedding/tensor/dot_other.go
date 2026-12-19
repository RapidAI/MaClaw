//go:build !arm64

package tensor

func dotAccel(a, b []float32) (float32, bool) { return 0, false }
