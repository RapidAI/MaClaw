//go:build windows

package guiapp

import (
	"syscall"
	"unsafe"
)

type memStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var procAppGlobalMemoryStatusEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// totalPhysicalMemoryBytes returns total physical RAM via GlobalMemoryStatusEx.
func totalPhysicalMemoryBytes() (uint64, bool) {
	if procAppGlobalMemoryStatusEx.Find() != nil {
		return 0, false
	}
	var st memStatusEx
	st.Length = uint32(unsafe.Sizeof(st))
	r, _, _ := procAppGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 || st.TotalPhys == 0 {
		return 0, false
	}
	return st.TotalPhys, true
}
