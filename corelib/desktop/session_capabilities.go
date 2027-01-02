package desktop

import "strings"

// SessionCapabilities describes which runtime operations a bound desktop
// session supports. Linux container desktops support container bash, file
// writes, trajectory persistence, and X11 tidy scripts; host personal
// computers (display=":gui" / host_kind="gui" / desktop_type="host") and
// Android containers do not expose those container endpoints.
type SessionCapabilities struct {
	SupportsBash           bool `json:"supports_bash"`
	SupportsContainerFile  bool `json:"supports_container_file"`
	SupportsTrajectory     bool `json:"supports_trajectory"`
	SupportsTidy           bool `json:"supports_tidy"`
	SupportsVolumeDirectFS bool `json:"supports_volume_direct_fs"`
	SupportsHeadlessBash   bool `json:"supports_headless_bash"`
}

// DefaultLinuxSessionCapabilities returns the full container desktop capability set.
// SupportsVolumeDirectFS stays false by default so older desktopd nodes keep
// backward compatibility until they explicitly advertise it.
func DefaultLinuxSessionCapabilities() SessionCapabilities {
	return SessionCapabilities{
		SupportsBash:          true,
		SupportsContainerFile: true,
		SupportsTrajectory:    true,
		SupportsTidy:          true,
		SupportsHeadlessBash:  true,
	}
}

// SessionCapabilitiesForDesktop derives default capabilities from the session's
// desktop_type, host_kind, and display when the remote node did not advertise an
// explicit session_capabilities object (backward-compatible with older nodes).
func SessionCapabilitiesForDesktop(desktopType, hostKind, display string) SessionCapabilities {
	dt := strings.ToLower(strings.TrimSpace(desktopType))
	hk := strings.ToLower(strings.TrimSpace(hostKind))
	disp := strings.TrimSpace(display)
	if hk == "gui" || dt == "host" || disp == ":gui" {
		return SessionCapabilities{}
	}
	if BotDesktopTypeIsAndroid(dt) || ValidRedroidADBSerial(disp) {
		return SessionCapabilities{}
	}
	return DefaultLinuxSessionCapabilities()
}
