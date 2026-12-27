//go:build windows

package guiapp

import "testing"

func TestSkydiveWindowsURISchemeRegistered(t *testing.T) {
	if !skydiveWindowsURISchemeRegistered("ms-settings:") {
		t.Fatal("expected ms-settings: to be registered on Windows")
	}
	if skydiveWindowsURISchemeRegistered("maclaw-nonexistent-scheme-xyz:") {
		t.Fatal("expected nonexistent URI scheme not to be registered")
	}
	if skydiveWindowsURISchemeRegistered("") || skydiveWindowsURISchemeRegistered(":") {
		t.Fatal("expected empty URI scheme not to be registered")
	}
}
