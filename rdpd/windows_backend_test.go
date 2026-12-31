//go:build windows

package rdpd

import (
	"testing"
)

func TestWindowsBackendInterfacesAndKeyMap(t *testing.T) {
	var _ CaptureBackend = (*WindowsCaptureBackend)(nil)
	var _ InputBackend = (*WindowsInputBackend)(nil)

	if vk, ext := winMapCodeToVK("KeyA"); vk != 'A' || ext {
		t.Fatalf("expected KeyA -> ('A', false), got (%v, %v)", vk, ext)
	}
	if vk, ext := winMapCodeToVK("ArrowLeft"); vk != 0x25 || !ext {
		t.Fatalf("expected ArrowLeft -> (0x25, true), got (%v, %v)", vk, ext)
	}
	if vk, ext := winMapCodeToVK("Enter"); vk != 0x0D || ext {
		t.Fatalf("expected Enter -> (0x0D, false), got (%v, %v)", vk, ext)
	}
	if down, up := winMouseFlags(2); down != winMouseRightDown || up != winMouseRightUp {
		t.Fatalf("unexpected right mouse flags: %x %x", down, up)
	}
}
