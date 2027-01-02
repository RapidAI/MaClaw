//go:build windows

package guiautomation

import (
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestClipboardDelayedRenderingCallbackAndRestore(t *testing.T) {
	if err := ensureClipOwnerClass(); err != nil {
		t.Fatalf("ensureClipOwnerClass: %v", err)
	}
	done := make(chan string, 1)
	errCh := make(chan error, 1)
	ready := make(chan uintptr, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		inst, _, _ := procGetModuleHandleW.Call(0)
		hwnd, _, _ := procCreateWindowExW.Call(
			0, uintptr(unsafe.Pointer(clipClassNameUTF16)), 0, 0,
			0, 0, 0, 0, hwndMessage, 0, inst, 0,
		)
		if hwnd == 0 {
			errCh <- ErrPasteChordUnavailable
			return
		}
		defer procDestroyWindow.Call(hwnd)

		st := &clipPasteState{text: "马卡龙简历测试"}
		clipStateMu.Lock()
		clipStates[hwnd] = st
		clipStateMu.Unlock()
		defer func() {
			clipStateMu.Lock()
			delete(clipStates, hwnd)
			clipStateMu.Unlock()
		}()

		if !openClipboardFor(hwnd) {
			errCh <- ErrClipboardUnchanged
			return
		}
		prev, hadText := clipboardReadText()
		procEmptyClipboard.Call()
		procSetClipboardData.Call(cfUnicodeText, 0)
		closeClipboard()

		ready <- hwnd
		procSetTimer.Call(hwnd, 1, 1500, 0)
		var msg clipWinMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0, 0)
			if int32(r) <= 0 || msg.Message == wmAppClipDone || msg.Message == wmTimer {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
		procKillTimer.Call(hwnd, 1)

		if owner, _, _ := procGetClipboardOwner.Call(); owner == hwnd {
			if openClipboardFor(hwnd) {
				procEmptyClipboard.Call()
				if hadText {
					_ = clipboardSetText(prev)
				}
				closeClipboard()
			}
		}
		clipStateMu.Lock()
		rendered := st.rendered
		clipStateMu.Unlock()
		if !rendered {
			errCh <- ErrClipboardUnchanged
			return
		}
		errCh <- nil
	}()

	select {
	case <-ready:
	case err := <-errCh:
		t.Fatalf("owner setup failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for clipboard owner")
	}

	// Simulate target app (e.g. Word) reading CF_UNICODETEXT on another goroutine.
	go func() {
		if openClipboard() {
			txt, _ := clipboardReadText()
			closeClipboard()
			done <- txt
		}
	}()

	select {
	case got := <-done:
		if got != "马卡龙简历测试" {
			t.Fatalf("target read %q, want 马卡龙简历测试", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for target clipboard read")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("owner thread err: %v", err)
	}
}
