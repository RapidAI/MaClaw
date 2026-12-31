//go:build darwin

package rdpd

// DarwinNativeConfig configures the ScreenCaptureKit + CGEvent + AX physical-host backend.
// Must run as a LaunchAgent inside <Brand>.app/Contents/Helpers/maclaw-rdpd so TCC
// Screen Recording and Accessibility grants survive app upgrades.
type DarwinNativeConfig struct {
	SocketPath string // ~/.maclaw/run/rdpd.sock (0600)
}
