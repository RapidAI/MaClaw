//go:build windows

package rdpd

// WindowsNativeConfig configures the DXGI + SendInput + UIA physical-host backend.
// Default mode runs in the interactive user session (Session 1+) to avoid Session 0
// black screens; optional elevated service mode spawns a worker via CreateProcessAsUser.
type WindowsNativeConfig struct {
	PipeName     string // \\.\pipe\maclaw-rdpd-<userSID>
	ElevatedMode bool
}
