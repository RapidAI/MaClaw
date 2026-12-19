//go:build !amd64 && !arm64

package tensor

// cpuPause is a no-op on architectures without an assembler hint here; the
// polling loops still back off through the scheduler's atomic loads.
func cpuPause() {}
