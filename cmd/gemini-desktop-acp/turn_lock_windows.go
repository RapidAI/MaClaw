//go:build windows

package main

import (
	"context"
	"fmt"
	"syscall"
	"unsafe"
)

// defaultTurnLockName is a per-Windows-session named mutex. Every process that
// drives the Gemini for Windows window (MaClaw's ACP child, a bot's MCP server,
// a manual CLI run) acquires it around a turn, so only one of them writes into
// the shared desktop window at a time.
const defaultTurnLockName = `Local\MaClaw.GeminiDesktopACP.Turn`

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW        = kernel32.NewProc("CreateMutexW")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procReleaseMutex        = kernel32.NewProc("ReleaseMutex")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
)

const (
	waitObject0   = 0x00000000
	waitAbandoned = 0x00000080
	waitTimeout   = 0x00000102
)

// acquireTurnLock blocks until the named mutex is owned or ctx ends. The
// returned function releases it. A short wait slice keeps ctx cancellation
// responsive.
func acquireTurnLock(ctx context.Context, name string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name == "" {
		return func() {}, nil
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handleRaw, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if handleRaw == 0 {
		return nil, fmt.Errorf("CreateMutexW %q: %v", name, callErr)
	}
	handle := syscall.Handle(handleRaw)
	for {
		res, _, waitErr := procWaitForSingleObject.Call(uintptr(handle), 150)
		switch uint32(res) {
		case waitObject0, waitAbandoned:
			released := false
			return func() {
				if released {
					return
				}
				released = true
				_, _, _ = procReleaseMutex.Call(uintptr(handle))
				_, _, _ = procCloseHandle.Call(uintptr(handle))
			}, nil
		case waitTimeout:
			if err := ctx.Err(); err != nil {
				_, _, _ = procCloseHandle.Call(uintptr(handle))
				return nil, err
			}
		default:
			_, _, _ = procCloseHandle.Call(uintptr(handle))
			return nil, fmt.Errorf("WaitForSingleObject %q: %v", name, waitErr)
		}
	}
}
