//go:build windows

package guiapp

import (
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

func windowsEditionName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue("EditionID")
	if err != nil {
		val, _, _ = k.GetStringValue("ProductName")
	}
	return strings.TrimSpace(val)
}

func interactiveSessionCount() int {
	mod := syscall.NewLazyDLL("wtsapi32.dll")
	proc := mod.NewProc("WTSEnumerateSessionsW")
	var count uint32
	var ptr uintptr
	r1, _, _ := proc.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if r1 == 0 || count == 0 {
		return 1
	}
	defer syscall.NewLazyDLL("wtsapi32.dll").NewProc("WTSFreeMemory").Call(ptr)
	active := 0
	type session struct {
		SessionID uint32
		_         uint32
		State     uint32
	}
	for i := uint32(0); i < count; i++ {
		item := (*session)(unsafe.Pointer(ptr + uintptr(i)*unsafe.Sizeof(session{})))
		if item.State == 0 {
			active++
		}
	}
	if active < 1 {
		return 1
	}
	return active
}

func osUserName() string {
	if name := os.Getenv("USERNAME"); name != "" {
		return name
	}
	return os.Getenv("USER")
}
