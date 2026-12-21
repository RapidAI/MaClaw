//go:build !windows

package guiapp

// totalPhysicalMemoryBytes returns false on non-Windows platforms where the
// caller falls back to the conservative desktop default soft heap limit.
func totalPhysicalMemoryBytes() (uint64, bool) {
	return 0, false
}
