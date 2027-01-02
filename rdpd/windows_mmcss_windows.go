//go:build windows

package rdpd

import (
	"syscall"
	"unsafe"
)

var (
	modAvrt                          = syscall.NewLazyDLL("avrt.dll")
	procAvSetMmThreadCharacteristics = modAvrt.NewProc("AvSetMmThreadCharacteristicsW")
	procAvRevertMmThreadChar         = modAvrt.NewProc("AvRevertMmThreadCharacteristics")
)

// boostThreadMMCSS raises the calling OS-locked thread to Windows Multimedia
// Class Scheduler priority ("Games" or "Capture") to minimize frame jitter.
// Returns a revert function that must be deferred on the same OS thread.
func boostThreadMMCSS(taskName string) func() {
	if procAvSetMmThreadCharacteristics.Find() != nil {
		return func() {}
	}
	namePtr, err := syscall.UTF16PtrFromString(taskName)
	if err != nil {
		return func() {}
	}
	var taskIndex uint32
	handle, _, _ := procAvSetMmThreadCharacteristics.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(&taskIndex)),
	)
	if handle == 0 {
		return func() {}
	}
	return func() {
		if procAvRevertMmThreadChar.Find() == nil {
			_, _, _ = procAvRevertMmThreadChar.Call(handle)
		}
	}
}
