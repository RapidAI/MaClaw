package desktopd

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Capabilities is what this desktop service can do right now, and what
// stands in the way of the rest.
//
// The Hub reads it to show an operator which device kinds a service can
// really serve, and this process's own admin panel shows the same document
// next to the repairs. It is a snapshot, not a promise: every field is read
// from the host at the moment it is taken.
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
	// Publish repeats the addresses this service hands out.
	Publish PublishStatus `json:"publish"`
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

// Capabilities reads this service's capabilities.
func (s *Service) Capabilities(ctx context.Context) Capabilities {
	out := Capabilities{At: time.Now().UTC().Format(time.RFC3339)}
	out.Docker = s.dockerCapability(ctx)
	out.Images = s.imageCapabilities(ctx)
	out.ADB = s.adbCapability(ctx)
	out.Binder = s.binderCapability()
	out.Isolation = IsolationCapability{Enabled: s.userIsolation()}
	out.Publish = s.PublishStatus()
	out.DesktopTypes = desktopTypeCapabilities(out)
	return out
}

// dockerCapability reads the daemon version and architecture.
func (s *Service) dockerCapability(ctx context.Context) DockerCapability {
	out := DockerCapability{}
	version, err := s.docker(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		out.Detail = err.Error()
		return out
	}
	out.OK = true
	out.Version = strings.TrimSpace(version)
	if arch, err := s.docker(ctx, "version", "--format", "{{.Server.Arch}}"); err == nil {
		out.Arch = strings.TrimSpace(arch)
	}
	return out
}

// imageCapabilities reports every image this service runs containers from.
func (s *Service) imageCapabilities(ctx context.Context) []ImageCapability {
	states := s.ImagePullStatuses()
	out := make([]ImageCapability, 0, 2)
	for _, name := range []string{DefaultImage, desktop.RedroidImage} {
		item := ImageCapability{Name: name, Present: s.imagePresent(ctx, name)}
		if source, ok := s.imageSource(name); ok {
			item.Source = source
		}
		item.State = "present"
		if !item.Present {
			item.State = "missing"
			for _, state := range states {
				if state.Image != name {
					continue
				}
				item.State = state.State
				item.Detail = state.Message
				break
			}
		}
		out = append(out, item)
	}
	return out
}

// adbCapability reads the host adb. A missing adb does not stop the Linux
// desktop; it stops every phone and tablet.
func (s *Service) adbCapability(ctx context.Context) ADBCapability {
	out := ADBCapability{}
	version, err := s.hostBinary(ctx, "adb", "version")
	if err != nil {
		out.Detail = "主机上没有 adb：" + err.Error()
		return out
	}
	out.Available = true
	for _, line := range strings.Split(version, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out.Version = line
			break
		}
	}
	return out
}

// binderCapability reports the host binderfs.
func (s *Service) binderCapability() BinderCapability {
	if hostBinderFS() {
		return BinderCapability{Available: true, Path: binderFSPath}
	}
	return BinderCapability{Detail: "主机没有 binderfs（" + binderFSPath + "），安卓容器起不来"}
}

// desktopTypeCapabilities turns the facts above into the device kinds this
// service can serve. A kind is supported only when everything it needs is
// there: a phone without adb has no picture either.
func desktopTypeCapabilities(c Capabilities) []DesktopTypeCapability {
	linux := ImageCapability{Name: DefaultImage}
	android := ImageCapability{Name: desktop.RedroidImage}
	for _, item := range c.Images {
		switch item.Name {
		case DefaultImage:
			linux = item
		case desktop.RedroidImage:
			android = item
		}
	}
	out := []DesktopTypeCapability{{Type: "linux", Supported: linux.Present}}
	if !linux.Present {
		out[0].Reason = "桌面镜像 " + DefaultImage + " 不在这台机器上"
	}
	for _, kind := range []string{desktop.BotDesktopTypeAndroidTablet, desktop.BotDesktopTypeAndroidPhone} {
		item := DesktopTypeCapability{Type: kind}
		switch {
		case !android.Present:
			item.Reason = "安卓镜像 " + desktop.RedroidImage + " 不在这台机器上"
		case !c.ADB.Available:
			item.Reason = "主机没有 adb，手机/平板的画面采集与操控用不了"
		case !c.Binder.Available:
			item.Reason = c.Binder.Detail
		default:
			item.Supported = true
		}
		out = append(out, item)
	}
	return out
}

// hostBinary runs a host binary such as adb or mount.
func (s *Service) hostBinary(ctx context.Context, args ...string) (string, error) {
	if s.RunHost != nil {
		return s.RunHost(ctx, args...)
	}
	if len(args) == 0 {
		return "", errors.New("no host command")
	}
	return defaultRunBinary(ctx, args[0], args[1:])
}
