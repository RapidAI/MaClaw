package desktopd

import (
	"bufio"
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Capabilities is what this desktop service can do right now, and what
// stands in the way of the rest.
//
// The document itself lives in corelib/desktop, so the Hub decodes exactly
// what this service sends: one schema, no second copy to drift. Publish is
// this process's own addition - the addresses it hands out.
type Capabilities struct {
	desktop.Capabilities
	// Publish repeats the addresses this service hands out.
	Publish PublishStatus `json:"publish"`
}

// The capability parts are the shared ones.
type (
	DockerCapability      = desktop.DockerCapability
	DesktopTypeCapability = desktop.DesktopTypeCapability
	ImageCapability       = desktop.ImageCapability
	ADBCapability         = desktop.ADBCapability
	BinderCapability      = desktop.BinderCapability
	IsolationCapability   = desktop.IsolationCapability
)

// Capabilities reads this service's capabilities.
func (s *Service) Capabilities(ctx context.Context) Capabilities {
	out := Capabilities{Capabilities: desktop.Capabilities{At: time.Now().UTC().Format(time.RFC3339)}}
	out.Docker = s.dockerCapability(ctx)
	out.Images = s.imageCapabilities(ctx)
	out.ADB = s.adbCapability(ctx)
	out.Binder = s.binderCapability()
	out.Isolation = IsolationCapability{Enabled: s.userIsolation()}
	out.VolumeDirectFS = s.SupportsVolumeDirectFS()
	out.HeadlessBash = s != nil && s.ToolWorkspace && s.Machines == nil
	out.Publish = s.PublishStatus()
	out.DesktopTypes = desktopTypeCapabilities(out.Capabilities)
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
	out := make([]ImageCapability, 0, 4)
	for _, name := range []string{DefaultImage, desktop.RedroidImage, desktop.WindowsImage, desktop.MacOSImage} {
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

func dockerArchIsARM64(arch string) bool {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "arm64", "aarch64":
		return true
	default:
		return false
	}
}

// macosKernelOK is the host gate for iDroid. The daemon process itself must
// be arm64, and the Linux kernel must be at least 5.13. Other operating
// systems and older kernels stay unsupported even if docker reports arm64.
func macosKernelOK() bool {
	if runtime.GOARCH != "arm64" || runtime.GOOS != "linux" {
		return false
	}
	major, minor, ok := linuxKernelVersion()
	return ok && (major > 5 || (major == 5 && minor >= 13))
}

func linuxKernelVersion() (int, int, bool) {
	f, err := os.Open("/proc/sys/kernel/osrelease")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return 0, 0, false
	}
	head, _, _ := strings.Cut(strings.TrimSpace(line), "-")
	parts := strings.Split(head, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	if majorErr != nil || minorErr != nil {
		return 0, 0, false
	}
	return major, minor, true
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
func desktopTypeCapabilities(c desktop.Capabilities) []DesktopTypeCapability {
	linux := ImageCapability{Name: DefaultImage}
	android := ImageCapability{Name: desktop.RedroidImage}
	windows := ImageCapability{Name: desktop.WindowsImage}
	macos := ImageCapability{Name: desktop.MacOSImage}
	for _, item := range c.Images {
		switch item.Name {
		case DefaultImage:
			linux = item
		case desktop.RedroidImage:
			android = item
		case desktop.WindowsImage:
			windows = item
		case desktop.MacOSImage:
			macos = item
		}
	}
	out := []DesktopTypeCapability{{Type: "linux", Supported: linux.Present}}
	if !linux.Present {
		out[0].Reason = "桌面镜像 " + DefaultImage + " 不在这台机器上"
	}
	windowsCap := DesktopTypeCapability{Type: desktop.BotDesktopTypeWindows, Supported: windows.Present}
	if !windows.Present {
		windowsCap.Reason = "Windows 镜像 " + desktop.WindowsImage + " 不在这台机器上"
	}
	out = append(out, windowsCap)
	macosCap := DesktopTypeCapability{Type: desktop.BotDesktopTypeMacOS}
	switch {
	case !dockerArchIsARM64(c.Docker.Arch) || !macosKernelOK():
		macosCap.Reason = "requires arm64 Linux host"
	case !macos.Present:
		macosCap.Reason = "macOS 镜像 " + desktop.MacOSImage + " 不在这台机器上"
	default:
		macosCap.Supported = true
	}
	out = append(out, macosCap)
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
