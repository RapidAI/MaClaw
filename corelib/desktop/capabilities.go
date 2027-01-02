package desktop

// Capabilities is what one desktop service can do right now, and what
// stands in the way of the rest.
//
// The service produces this document (GET /v1/capabilities) and pushes it
// to the Hub. The Hub reads it to show an operator which device kinds a
// service can really serve, and the service's own admin panel shows the
// same document next to the repairs. It is a snapshot, not a promise:
// every field is read from the host at the moment it is taken.
//
// The schema lives here so both sides speak one document: a second copy in
// the Hub would drift from the one the service sends.
type Capabilities struct {
	// Docker is the daemon the containers run on.
	Docker DockerCapability `json:"docker"`
	// DesktopTypes are the device kinds a bot can have here, with the
	// reason one of them is not available.
	DesktopTypes []DesktopTypeCapability `json:"desktop_types"`
	// Images are the desktop images this service needs.
	Images []ImageCapability `json:"images"`
	// ADB is the host adb that drives the Android containers.
	ADB ADBCapability `json:"adb"`
	// Binder is the host binderfs the Android containers need.
	Binder BinderCapability `json:"binder"`
	// Isolation is the per-user network isolation state.
	Isolation IsolationCapability `json:"isolation"`
	// VolumeDirectFS reports whether this desktopd can serve persistent volume
	// file operations directly without starting a container.
	VolumeDirectFS bool `json:"volume_direct_fs,omitempty"`
	// HeadlessBash reports whether this desktopd runs bash in a headless
	// workspace container while the GUI desktop sleeps.
	HeadlessBash bool `json:"headless_bash,omitempty"`
	// At is when this snapshot was taken.
	At string `json:"at"`
}

// DockerCapability is the Docker daemon this service runs its containers on.
type DockerCapability struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Arch    string `json:"arch,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// DesktopTypeCapability is one device kind and whether it can run here.
type DesktopTypeCapability struct {
	// Type is the bot desktop type: linux, android_tablet or
	// android_phone.
	Type string `json:"type"`
	// Supported reports whether a bot of this kind gets a picture now.
	Supported bool `json:"supported"`
	// Reason names what is missing when it cannot.
	Reason string `json:"reason,omitempty"`
}

// ImageCapability is one desktop image this service needs.
type ImageCapability struct {
	Name    string `json:"name"`
	Source  string `json:"source,omitempty"`
	Present bool   `json:"present"`
	// State is present, missing, pulling or failed.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// ADBCapability is the host adb that drives the Android containers. Without
// it a phone still boots but its screen cannot be read or touched.
type ADBCapability struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// BinderCapability is the host binderfs the Android containers need.
type BinderCapability struct {
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// IsolationCapability is the per-user network isolation state.
type IsolationCapability struct {
	Enabled bool `json:"enabled"`
}
