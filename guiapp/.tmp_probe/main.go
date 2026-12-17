//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

var procCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

func main() {
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		fmt.Printf("CoInitializeEx: %v\n", err)
		return
	}
	defer ole.CoUninitialize()

	clsid := ole.NewGUID("{00021401-0000-0000-C000-000000000046}")
	iid := ole.NewGUID("{000214F9-0000-0000-C000-000000000046}")
	var link unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(clsid)), 0, 1,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&link)))
	fmt.Printf("CoCreateInstance hr=0x%08x\n", hr)

	vtable := *(*uintptr)(link)
	call := func(index int, args ...uintptr) uintptr {
		method := *(*uintptr)(unsafe.Pointer(vtable + uintptr(index)*8))
		hr, _, _ := syscall.SyscallN(method, append([]uintptr{uintptr(link)}, args...)...)
		return hr
	}
	for _, path := range []string{
		`D:\workprj\aicoder\guiapp\guiapp.exe`, // inside the workspace
		`C:\Windows\notepad.exe`,               // outside the workspace
	} {
		ptr, _ := windows.UTF16PtrFromString(path)
		fmt.Printf("SetPath hr=0x%08x path=%s\n", call(26, uintptr(unsafe.Pointer(ptr))), path)
	}
	call(2)
}
