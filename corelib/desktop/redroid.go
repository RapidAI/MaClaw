package desktop

import (
	"fmt"
	"net"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Redroid Android desktops.
//
// A bot whose desktop_type is android_tablet or android_phone runs its own
// redroid container instead of an X display inside the owner's Linux desktop
// container. This file builds the docker and adb argv for that container the
// same way the rest of this package builds argv for the Linux desktop: it
// never runs Docker itself. desktopd executes the returned argv with its
// docker runner.
//
// Layout decisions mirror the Linux desktop path:
//   - one container per bot: name is maclaw-redroid-<botkey>, so a tablet bot
//     and a phone bot of the same owner never share a screen or a volume;
//   - one host ADB port per bot: redroid always serves adbd on container
//     5555; the published host port is derived from the bot key so two bots
//     cannot collide;
//   - one private data volume per bot: maclaw-redroid-<botkey> mounted at
//     /data keeps app installs, logins, and QR-link state across restarts;
//   - device profile (resolution + dpi) is fixed by desktop_type at create
//     time; orientation switches at runtime through adb wm size / density /
//     user_rotation instead of recreating the container.

// RedroidImage is the local name desktopd runs, the same way the Linux
// desktop runs maclaw-gui:2 rather than the registry ref it was pulled from.
// A missing local image is pulled from RedroidImageSource and tagged with
// this name. A present local image is not pulled over. An explicit replace
// keeps the previous local image as RedroidImagePrev for one generation and
// also pins maclaw-redroid:12-<id12>. Neither pin is started automatically.
const RedroidImage = "maclaw-redroid:12"

// RedroidImageSource is the public 64-bit-only Android 12 image. It is the
// registry ref, not the name containers are created from. Pin a digest with
// DESKTOPD_REDROID_IMAGE_SOURCE when the floating tag must not move.
const RedroidImageSource = "redroid/redroid:12.0.0_64only-latest"

// RedroidImagePrev is the one-generation backup of RedroidImage. Replacing
// the local image tags the old one here and then drops the current name, so
// an operator can still recover the previous Android image by hand.
const RedroidImagePrev = "maclaw-redroid:12-prev"

// RedroidADBContainerPort is the adbd port inside every redroid container.
// It is always published to a per-bot host port.
const RedroidADBContainerPort = 5555

// RedroidBinderFSPath is where the host's binderfs is bound inside an
// Android container. Android's own init mounts its binderfs over this path
// and creates the binder, hwbinder and vndbinder devices there; a container
// without the bind never finishes booting.
const RedroidBinderFSPath = "/dev/binderfs"

// Redroid container label keys. They record the same bookkeeping the Linux
// containers carry so inspect-based reconciliation can tell a redroid
// container from a Linux desktop container on the same host.
const (
	RedroidImageLabel       = "maclaw.redroid.image"
	RedroidDeviceLabel      = "maclaw.redroid.device"
	RedroidOrientationLabel = "maclaw.redroid.orientation"
	RedroidADBPortLabel     = "maclaw.redroid.adb_port"
	// RedroidGPUModeLabel records the androidboot.redroid_gpu_mode a
	// container was created with. GPU mode is a kernel argument, so a
	// running container cannot pick up a newly detected host node until
	// it is recreated. An empty label is a container from before this
	// bookkeeping and means guest.
	RedroidGPUModeLabel = "maclaw.redroid.gpu_mode"
	// RedroidGPUNodeLabel records the host render node passed to a host
	// mode container. Guest mode leaves it empty.
	RedroidGPUNodeLabel = "maclaw.redroid.gpu_node"
)

// RedroidDeviceKind is the hardware class a redroid container emulates. It
// maps one-to-one onto BotDesktopType*: a tablet bot gets the tablet profile
// and a phone bot gets the phone profile.
type RedroidDeviceKind string

const (
	RedroidDeviceTablet RedroidDeviceKind = "tablet"
	RedroidDevicePhone  RedroidDeviceKind = "phone"
)

// RedroidOrientation is the runtime screen rotation of a redroid container.
type RedroidOrientation string

const (
	// RedroidPortrait swaps the device profile into height > width and sets
	// Android user_rotation 0. This is the natural phone orientation.
	RedroidPortrait RedroidOrientation = "portrait"
	// RedroidLandscape is width > height with user_rotation 1. This is the
	// natural tablet orientation.
	RedroidLandscape RedroidOrientation = "landscape"
)

// RedroidDeviceProfile is the fixed display geometry of one device kind.
// Width and Height are the profile's native (portrait for a phone,
// landscape for a tablet) frame; Orientation applies the swap at runtime.
type RedroidDeviceProfile struct {
	// Width and Height are the boot resolution androidboot.redroid_* seeds
	// the container with: the device's natural orientation.
	Width  int
	Height int
	// DPI is the logical density used both at boot and after a rotation.
	DPI int
	// Natural is the orientation this profile boots in.
	Natural RedroidOrientation
}

var (
	// redroidTabletProfile is a 10" class Android tablet. It boots
	// landscape so a tablet bot opens on a wide screen.
	redroidTabletProfile = RedroidDeviceProfile{
		Width: 1920, Height: 1200, DPI: 240,
		Natural: RedroidLandscape,
	}
	// redroidPhoneProfile is a ~6.1" Android phone. It boots portrait.
	redroidPhoneProfile = RedroidDeviceProfile{
		Width: 1080, Height: 2400, DPI: 420,
		Natural: RedroidPortrait,
	}
)

// RedroidDeviceKindForStored maps a stored desktop type onto a device kind
// for an orientation write. Linux and unknown kinds use the phone profile
// only as the natural-orientation fallback; callers still refuse an unknown
// orientation string.
func RedroidDeviceKindForStored(desktopType string) RedroidDeviceKind {
	if kind, ok := RedroidDeviceKindForDesktopType(desktopType); ok {
		return kind
	}
	return RedroidDevicePhone
}

// RedroidDeviceKindForDesktopType maps a bot desktop type to its device
// kind. The Linux type and any unknown kind report false.
func RedroidDeviceKindForDesktopType(desktopType string) (RedroidDeviceKind, bool) {
	switch strings.TrimSpace(desktopType) {
	case BotDesktopTypeAndroidTablet:
		return RedroidDeviceTablet, true
	case BotDesktopTypeAndroidPhone:
		return RedroidDevicePhone, true
	}
	return "", false
}

// RedroidDeviceKindForDesktopUser resolves the device kind a desktop_user
// string implies. It exists so callers that only keep the bot id can still
// pick a profile: the kind is taken from an explicit desktopType whenever
// one is stored, so this helper is only the fallback that treats a bot as a
// phone (the smaller, more conservative profile).
func RedroidProfile(kind RedroidDeviceKind) RedroidDeviceProfile {
	if kind == RedroidDeviceTablet {
		return redroidTabletProfile
	}
	return redroidPhoneProfile
}

// RedroidProfileForDesktopType returns the profile for a bot desktop type.
func RedroidProfileForDesktopType(desktopType string) (RedroidDeviceProfile, bool) {
	kind, ok := RedroidDeviceKindForDesktopType(desktopType)
	if !ok {
		return RedroidDeviceProfile{}, false
	}
	return RedroidProfile(kind), true
}

// RedroidFrame is the width and height a device kind shows in one orientation.
func RedroidFrame(kind RedroidDeviceKind, orientation RedroidOrientation) (int, int) {
	return redroidOrientationGeometry(RedroidProfile(kind), orientation)
}

// RedroidOrientationOfRotation maps a SurfaceFlinger user_rotation (0/1/2/3)
// back onto portrait or landscape for the device's natural frame. 0 and 2
// keep that frame; 1 and 3 swap it.
func RedroidOrientationOfRotation(kind RedroidDeviceKind, rotation int) RedroidOrientation {
	natural := RedroidProfile(kind).Natural
	if rotation%2 == 0 {
		return natural
	}
	if natural == RedroidPortrait {
		return RedroidLandscape
	}
	return RedroidPortrait
}

// NormalizeRedroidOrientation canonicalizes a requested orientation. Empty
// means the device profile's natural orientation.
func NormalizeRedroidOrientation(kind RedroidDeviceKind, raw string) (RedroidOrientation, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "natural":
		return RedroidProfile(kind).Natural, nil
	case string(RedroidPortrait):
		return RedroidPortrait, nil
	case string(RedroidLandscape):
		return RedroidLandscape, nil
	}
	return "", fmt.Errorf("%w: orientation must be portrait or landscape", ErrInvalid)
}

// RedroidContainerName is the docker container name of one bot's redroid
// instance. The bot key already encodes tenant + owner + bot, so two bots of
// one owner get distinct containers and a bot never shares its owner's
// Linux container name space either.
func RedroidContainerName(tenantID, desktopUser string) (string, error) {
	key, err := DesktopKey(tenantID, desktopUser)
	if err != nil {
		return "", err
	}
	return "maclaw-redroid-" + key, nil
}

// RedroidDataVolume is the private /data volume of one bot's container.
func RedroidDataVolume(tenantID, desktopUser string) (string, error) {
	key, err := DesktopKey(tenantID, desktopUser)
	if err != nil {
		return "", err
	}
	return "maclaw-redroid-data-" + key, nil
}

// RedroidADBHostPort is the host port published for one bot's adbd. It is
// deterministic from the bot key so desktopd can find the port without
// asking docker port, and it stays inside the IANA dynamic range to avoid
// colliding with the Linux desktop's fixed ports (6080/19020).
//
// Range: 20000–59999 gives 40000 slots; keys are 64-bit so collisions
// between two bots of one tenant are a 1-in-40000 birthday event — two
// orders below realistic bot counts. Callers still verify the port is free
// before docker run because another tenant's bot can hold it.
const (
	redroidADBPortBase  = 20000
	redroidADBPortRange = 40000
)

func RedroidADBHostPort(tenantID, desktopUser string) (int, error) {
	key, err := DesktopKey(tenantID, desktopUser)
	if err != nil {
		return 0, err
	}
	// The key is hex; take the last 8 digits as a 32-bit base.
	v, err := strconv.ParseUint(key[len(key)-8:], 16, 32)
	if err != nil {
		return 0, fmt.Errorf("%w: bot key is invalid", ErrInvalid)
	}
	return redroidADBPortBase + int(v%redroidADBPortRange), nil
}

// RedroidADBSerial is the adb device serial for a published host port.
func RedroidADBSerial(hostPort int) string {
	return "127.0.0.1:" + strconv.Itoa(hostPort)
}

// RedroidFirstBootWait is how long a first redroid start may spend in adb
// connect and boot_completed. desktopd's redroidBootWait matches this value.
const RedroidFirstBootWait = 3 * time.Minute

// RedroidOpenBudget is how long Hub, the GUI, and MaClawSrv wait on one open.
// It is the boot wait plus slack, so a caller does not cancel adb connect in
// the last moments of boot_completed and start the container again.
const RedroidOpenBudget = RedroidFirstBootWait + time.Minute

// RedroidSpec describes one redroid container a desktopd worker brings up.
// Fields match Spec for the Linux path where they overlap so the same
// resource normalization applies.
type RedroidSpec struct {
	TenantID string
	// DesktopUser is the owner or owner::desk::bot id this container serves.
	// A redroid desktop is always a per-bot (isolated) container.
	DesktopUser string
	// DesktopType is android_tablet or android_phone. It fixes the device
	// profile; NormalizeRedroidSpec refuses a non-Android kind.
	DesktopType string
	// Orientation is the requested runtime rotation; empty is the device's
	// natural orientation.
	Orientation string
	Image       string
	Memory      string
	CPUs        string
	ShmSize     string
}

// RedroidResolved is the validated spec plus derived container, port, and
// device profile a docker run argv is built from.
type RedroidResolved struct {
	Spec      RedroidSpec
	Kind      RedroidDeviceKind
	Profile   RedroidDeviceProfile
	Orient    RedroidOrientation
	Container string
	ADBPort   int
	Volume    string
	// BootWidth and BootHeight are the resolution the container boots with:
	// the profile's natural frame. Orientation is applied live over adb once
	// Android is up — androidboot.redroid_* are read once at first boot, so
	// they must describe the natural orientation, not the requested one.
	BootWidth  int
	BootHeight int
	// Network is the Docker network. Empty keeps today's default bridge
	// and does not pass --network. UsernsHost is phase 3 and stays false
	// in phase 1: redroid is not given --userns=host yet.
	Network    string
	UsernsHost bool
	// BinderFSPath is the host's binderfs instance bound into the
	// container. Linux 5.0 and newer have binderfs instead of the old
	// /dev/binder node, and Android's init mounts its own binderfs over
	// /dev/binderfs and creates the binder devices there. Without this
	// bind the device never finishes booting and no picture appears.
	// Empty means the host has no binderfs: an Android container cannot
	// run without binder.
	BinderFSPath string
	// DNSServers are the resolvers the container is created with. A
	// redroid container has no /etc/resolv.conf of its own, so without
	// them nothing inside it can resolve a name. Empty keeps docker's
	// default. Only IPv4 literals are accepted: docker takes one address
	// per --dns, and an address with a port would change the argv.
	DNSServers []string
	// GPUMode is androidboot.redroid_gpu_mode. Empty and guest are software
	// rendering. host names the host render node in GPUNode, passes it as
	// --device <node>:<node>, and sets androidboot.redroid_gpu_node to
	// that same path. The mode is a kernel argument, so a running container
	// keeps the mode it was created with until it is recreated.
	GPUMode string
	// GPUNode is the host DRM render node a host-mode container opens.
	// Guest mode ignores it.
	GPUNode string
}

// NormalizeRedroidSpec validates a redroid spec and derives every field the
// docker argv needs. It reuses the Linux desktop's resource normalizers so a
// redroid container obeys the same memory/cpu/shm limits.
func NormalizeRedroidSpec(spec RedroidSpec) (RedroidResolved, error) {
	dt, err := NormalizeDesktopType(spec.DesktopType)
	if err != nil {
		return RedroidResolved{}, err
	}
	kind, ok := RedroidDeviceKindForDesktopType(dt)
	if !ok {
		return RedroidResolved{}, fmt.Errorf("%w: desktop_type must be an Android kind", ErrInvalid)
	}
	owner, bot := SplitDesktopUser(spec.DesktopUser)
	if owner == "" || !ValidUserID(owner) {
		return RedroidResolved{}, fmt.Errorf("%w: user is required", ErrInvalid)
	}
	if bot == "" {
		return RedroidResolved{}, fmt.Errorf("%w: an Android desktop is always a per-bot container", ErrInvalid)
	}
	res, err := NormalizeResources(spec.Image, spec.Memory, spec.CPUs, spec.ShmSize)
	if err != nil {
		return RedroidResolved{}, err
	}
	// An empty image means the caller did not override; it does not mean the
	// Linux default image. NormalizeResources would map it to maclaw-gui, so
	// detect the empty input and substitute the redroid image.
	if strings.TrimSpace(spec.Image) == "" {
		res.Image = RedroidImage
	}
	profile := RedroidProfile(kind)
	orient, err := NormalizeRedroidOrientation(kind, spec.Orientation)
	if err != nil {
		return RedroidResolved{}, err
	}
	name, err := RedroidContainerName(spec.TenantID, spec.DesktopUser)
	if err != nil {
		return RedroidResolved{}, err
	}
	volume, err := RedroidDataVolume(spec.TenantID, spec.DesktopUser)
	if err != nil {
		return RedroidResolved{}, err
	}
	port, err := RedroidADBHostPort(spec.TenantID, spec.DesktopUser)
	if err != nil {
		return RedroidResolved{}, err
	}
	norm := RedroidSpec{
		TenantID:    strings.TrimSpace(spec.TenantID),
		DesktopUser: owner + BotUserSep + bot,
		DesktopType: dt,
		Orientation: string(orient),
		Image:       res.Image,
		Memory:      res.Memory,
		CPUs:        res.CPUs,
		ShmSize:     res.ShmSize,
	}
	return RedroidResolved{
		Spec:       norm,
		Kind:       kind,
		Profile:    profile,
		Orient:     orient,
		Container:  name,
		ADBPort:    port,
		Volume:     volume,
		BootWidth:  profile.Width,
		BootHeight: profile.Height,
	}, nil
}

// RedroidRunArgs is the docker run argv that starts one bot's redroid
// container. bind is the host address the ADB port publishes on (desktopd's
// publishBind equivalent); an empty bind publishes on 127.0.0.1 so the bot's
// adbd is never reachable off the host.
//
// The container runs privileged because redroid needs binder/ashmem/binderfs
// and its own /data partition. The extra androidboot.redroid_* kernel cmdline
// arguments are appended after the image name exactly as redroid documents.
func RedroidRunArgs(r RedroidResolved, bind string) ([]string, error) {
	if strings.TrimSpace(r.Container) == "" || strings.ContainsAny(r.Container, " \t\r\n\x00") || strings.HasPrefix(r.Container, "-") {
		return nil, fmt.Errorf("%w: container is invalid", ErrInvalid)
	}
	bind = strings.TrimSpace(bind)
	if bind == "" {
		bind = "127.0.0.1"
	}
	args := []string{
		"run", "-d",
		"--name", r.Container,
		"--privileged",
		"--restart", "unless-stopped",
		"--memory", r.Spec.Memory,
		"--cpus", r.Spec.CPUs,
		"--shm-size", r.Spec.ShmSize,
		"--label", "maclaw.tenant=" + r.Spec.TenantID,
		"--label", "maclaw.user=" + r.Spec.DesktopUser,
		"--label", "maclaw.desktop_kind=redroid",
		"--label", RedroidImageLabel + "=" + r.Spec.Image,
		"--label", RedroidDeviceLabel + "=" + string(r.Kind),
		"--label", RedroidOrientationLabel + "=" + string(r.Orient),
		"--label", RedroidADBPortLabel + "=" + strconv.Itoa(r.ADBPort),
		"--label", RedroidGPUModeLabel + "=" + redroidGPUModeLabel(r.GPUMode),
		"--label", RedroidGPUNodeLabel + "=" + redroidGPUNodeLabel(r.GPUMode, r.GPUNode),
		"--volume", r.Volume + ":/data",
		"--publish", bind + ":" + strconv.Itoa(r.ADBPort) + ":" + strconv.Itoa(RedroidADBContainerPort) + "/tcp",
	}
	if netName := strings.TrimSpace(r.Network); netName != "" {
		args = append(args,
			"--network", netName,
			"--sysctl", "net.ipv6.conf.all.disable_ipv6=1",
			"--sysctl", "net.ipv6.conf.default.disable_ipv6=1",
		)
	}
	if r.UsernsHost {
		args = append(args, "--userns", "host")
	}
	for _, server := range r.DNSServers {
		ip := strings.TrimSpace(server)
		if ip == "" {
			continue
		}
		parsed := net.ParseIP(ip)
		if parsed == nil || parsed.To4() == nil {
			return nil, fmt.Errorf("%w: dns server must be an ipv4 address", ErrInvalid)
		}
		args = append(args, "--dns", ip)
	}
	if path := strings.TrimSpace(r.BinderFSPath); path != "" {
		// A mount option is one comma separated list: a path with a
		// comma or a space would change what docker mounts.
		if strings.ContainsAny(path, ", \t\r\n") || strings.HasPrefix(path, "-") {
			return nil, fmt.Errorf("%w: binderfs path is invalid", ErrInvalid)
		}
		args = append(args, "--mount", "type=bind,source="+path+",target="+RedroidBinderFSPath)
	}
	// The render node has to be a device inside the container at the same
	// path redroid opens. A kernel argument that names it is not enough:
	// docker does not pass /dev/dri through unless it is listed here.
	// host:host keeps a non-default node such as renderD129 from landing
	// on renderD128. Guest mode names no device.
	if node := redroidGPUNodeLabel(r.GPUMode, r.GPUNode); node != "" {
		if err := redroidGPUNodePath(node); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalid, err.Error())
		}
		args = append(args, "--device", node+":"+node)
	}
	args = append(args, r.Spec.Image,
		"androidboot.redroid_width="+strconv.Itoa(r.BootWidth),
		"androidboot.redroid_height="+strconv.Itoa(r.BootHeight),
		"androidboot.redroid_dpi="+strconv.Itoa(r.Profile.DPI),
		"androidboot.redroid_fps=30",
		"androidboot.redroid_gpu_mode="+redroidGPUModeLabel(r.GPUMode),
		// redroid exposes this device as the front camera. A QR scan frame
		// written there is what an Android app's camera scanner reads.
		"androidboot.redroid_virtual_camera=1",
	)
	if node := redroidGPUNodeLabel(r.GPUMode, r.GPUNode); node != "" {
		args = append(args, "androidboot.redroid_gpu_node="+node)
	}
	return args, nil
}

// redroidGPUModeLabel is the mode written into both the kernel argument
// and the inspect label. An empty field is guest, which is what every
// container booted with before host detection existed.
func redroidGPUModeLabel(mode string) string {
	switch strings.TrimSpace(mode) {
	case "", "guest":
		return "guest"
	case "host":
		return "host"
	default:
		return strings.TrimSpace(mode)
	}
}

// redroidGPUNodeLabel is the render node recorded for host mode. Guest
// mode never names a node, even if a caller left one on the spec.
func redroidGPUNodeLabel(mode, node string) string {
	if redroidGPUModeLabel(mode) != "host" {
		return ""
	}
	return strings.TrimSpace(node)
}

func redroidGPUNodePath(node string) error {
	return RedroidGPUNodePath(node)
}

// RedroidGPUNodePath accepts only a canonical /dev/dri/renderD128-or-later
// path. Intel and AMD integrated GPUs and other DRM devices all publish
// render nodes under this name; the number is the DRM minor, not a vendor
// id. A dot segment, a parent segment, a leading zero, a sign, a NUL, or a
// comma would change the docker --device argument.
func RedroidGPUNodePath(node string) error {
	const dri = "/dev/dri/"
	if node == "" || strings.ContainsRune(node, 0) || strings.Contains(node, "..") || path.Clean(node) != node || !strings.HasPrefix(node, dri) {
		return fmt.Errorf("host render node must be an absolute path under /dev/dri")
	}
	name := strings.TrimPrefix(node, dri)
	const prefix = "renderD"
	if !strings.HasPrefix(name, prefix) || strings.ContainsAny(name, `/\ ,`+"\t\r\n") || strings.HasPrefix(name, "-") {
		return fmt.Errorf("host render node must name a renderD device")
	}
	suffix := name[len(prefix):]
	if suffix == "" || suffix[0] < '1' || suffix[0] > '9' {
		return fmt.Errorf("host render node must be renderD128 or later")
	}
	for _, c := range suffix {
		if c < '0' || c > '9' {
			return fmt.Errorf("host render node must be renderD128 or later")
		}
	}
	n, err := strconv.Atoi(suffix)
	if err != nil || n < 128 || strconv.Itoa(n) != suffix {
		return fmt.Errorf("host render node must be renderD128 or later")
	}
	return nil
}

// RedroidADBArgs prefixes an adb argv with the device serial for one bot's
// published port. The returned slice starts with "adb" so callers run it
// directly on the host.
func RedroidADBArgs(hostPort int, adbArgs ...string) []string {
	out := make([]string, 0, len(adbArgs)+3)
	out = append(out, "adb", "-s", RedroidADBSerial(hostPort))
	return append(out, adbArgs...)
}

// RedroidADBConnectArgs is the adb connect argv that pairs the host adb
// server with one bot's published adbd. Connect is idempotent; a second call
// on an already-connected serial is a no-op.
func RedroidADBConnectArgs(hostPort int) []string {
	return []string{"adb", "connect", RedroidADBSerial(hostPort)}
}

// RedroidADBDisconnectArgs drops one bot's adb session.
func RedroidADBDisconnectArgs(hostPort int) []string {
	return []string{"adb", "disconnect", RedroidADBSerial(hostPort)}
}

// RedroidVirtualCameraPath is the device file redroid publishes as the
// virtual camera when androidboot.redroid_virtual_camera=1 is set. A JPEG
// written here becomes the next camera frame an app scanner reads.
const RedroidVirtualCameraPath = "/dev/video100"

// RedroidVirtualCameraPushArgs copies one JPEG into the bot container at
// RedroidVirtualCameraPath. src is a host path desktopd already wrote.
func RedroidVirtualCameraPushArgs(container, src string) ([]string, error) {
	container = strings.TrimSpace(container)
	src = strings.TrimSpace(src)
	if container == "" || strings.ContainsAny(container, " \t\r\n") || strings.HasPrefix(container, "-") {
		return nil, fmt.Errorf("%w: container is invalid", ErrInvalid)
	}
	if src == "" || strings.ContainsAny(src, "\r\n") {
		return nil, fmt.Errorf("%w: camera frame path is invalid", ErrInvalid)
	}
	return []string{"cp", src, container + ":" + RedroidVirtualCameraPath}, nil
}

// RedroidScreencapArgs captures the Android screen as a PNG on stdout.
// That PNG is what the GUI shows when another device must scan the bot.
func RedroidScreencapArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "exec-out", "screencap", "-p")
}

// RedroidScreencapRawArgs captures the Android screen as raw pixels on
// stdout: a 16 byte header followed by the RGBA bytes. The device does no
// PNG encoding on this path, which is the only reason it is fast enough
// for a video stream.
func RedroidScreencapRawArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "exec-out", "screencap")
}

// redroidOrientationGeometry returns the width/height the display must be
// set to for an orientation, given the device profile's natural frame. A
// portrait orientation is the smaller edge first; landscape is the larger
// edge first.
func redroidOrientationGeometry(p RedroidDeviceProfile, o RedroidOrientation) (int, int) {
	short, long := p.Width, p.Height
	if p.Width > p.Height {
		short, long = p.Height, p.Width
	}
	if o == RedroidPortrait {
		return short, long
	}
	return long, short
}

// redroidRotationValue maps an orientation to the SurfaceFlinger
// user_rotation value Android applies to the natural frame: 0 keeps the
// natural orientation, 1 rotates 90°.
func redroidRotationValue(p RedroidDeviceProfile, o RedroidOrientation) int {
	if o == p.Natural {
		return 0
	}
	return 1
}

// RedroidSetOrientationADBArgs is the ordered adb argv list that switches a
// running redroid container to an orientation without recreating it:
//
//  1. wm size WxH            — resize the logical display; Android layout,
//     screenshots, and the streamed frame all follow this surface;
//  2. wm density DPI         — keep the device profile's density so text
//     and hit targets stay the device kind's size;
//  3. settings put system accelerometer_rotation 0 — pin rotation control
//     to user_rotation so a later sensor event cannot flip the screen back;
//  4. settings put system user_rotation <0|1> — tell SurfaceFlinger the
//     actual rotation; 0 applies the natural frame, 1 rotates it 90°.
//
// Order matters: size and density land before user_rotation so Android
// applies one consistent configuration instead of rotating the old frame.
func RedroidSetOrientationADBArgs(hostPort int, kind RedroidDeviceKind, orientation RedroidOrientation) [][]string {
	p := RedroidProfile(kind)
	w, h := redroidOrientationGeometry(p, orientation)
	rot := strconv.Itoa(redroidRotationValue(p, orientation))
	size := strconv.Itoa(w) + "x" + strconv.Itoa(h)
	return [][]string{
		RedroidADBArgs(hostPort, "shell", "wm", "size", size),
		RedroidADBArgs(hostPort, "shell", "wm", "density", strconv.Itoa(p.DPI)),
		RedroidADBArgs(hostPort, "shell", "settings", "put", "system", "accelerometer_rotation", "0"),
		RedroidADBArgs(hostPort, "shell", "settings", "put", "system", "user_rotation", rot),
	}
}

// RedroidWaitBootADBArgs polls one bot's sys.boot_completed over adb. A 1 is
// the gate before wm size / app launch / QR screen capture are safe.
func RedroidWaitBootADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "wait-for-device", "shell",
		"while [ -z \"$(getprop sys.boot_completed)\" ]; do sleep 1; done")
}

// RedroidOrientationADBArgs reads the current rotation (0/1/2/3) for tests
// and for the reconcile path that re-applies a stored orientation after a
// container restart.
func RedroidOrientationADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "settings", "get", "system", "user_rotation")
}

// RedroidProxyNoProxy mirrors desktopd's desktopProxyNoProxy for the Android
// global proxy exclusion list. Container-local traffic must stay off the
// egress proxy; the constant lives here so both sides read one contract.
const RedroidProxyNoProxy = "localhost,127.0.0.1,::1"

// RedroidSetProxyADBArgs is the ordered adb argv list that points a booted
// redroid container at the desktop egress proxy, or clears it when hostport
// is empty:
//
//  1. settings put global http_proxy host:port — Android's global proxy the
//     system browser and most apps honor. The documented way to clear it is
//     the magic value ":0"; settings delete would also remove the row, but
//     ":0" is what Google's adb documentation prescribes and what a
//     provisioned device resets to.
//  2. settings put global global_http_proxy_exclusion_list <list> — the
//     comma-separated bypass Android applies before dialing the proxy. It is
//     written on both paths so a stale exclusion never survives a reconfigure.
//
// hostport must already be bare host:port (no scheme, no userinfo); the
// caller strips those. An empty hostport selects the clearing form.
func RedroidSetProxyADBArgs(hostPort int, hostport string) [][]string {
	proxy := strings.TrimSpace(hostport)
	if proxy == "" {
		proxy = ":0"
	}
	return [][]string{
		RedroidADBArgs(hostPort, "shell", "settings", "put", "global", "http_proxy", proxy),
		RedroidADBArgs(hostPort, "shell", "settings", "put", "global", "global_http_proxy_exclusion_list", RedroidProxyNoProxy),
	}
}

// RedroidCachedAppsFreezerSetting is the global settings key that keeps
// ActivityManager from freezing cached apps. "disabled" is the permanent
// off switch; "enabled" is the image default.
const RedroidCachedAppsFreezerSetting = "cached_apps_freezer"

// RedroidCachedAppsFreezerDisabled is the value that turns the freezer off.
const RedroidCachedAppsFreezerDisabled = "disabled"

// RedroidUseFreezerSetting is the activity_manager device_config flag that
// must also be false. The global setting alone does not stop a later
// device-config refresh from turning the freezer back on.
const RedroidUseFreezerSetting = "use_freezer"

// RedroidDisableCachedAppsFreezerADBArgs turns the cached-apps freezer off
// on one already-booted redroid. Both writes are idempotent puts, so a
// second open of a container that already has them is a no-op on the device.
//
// The pair exists because every redroid on this host bind-mounts the same
// binderfs. Cached-app freezer tracks binder peers by PID; those PIDs are
// not unique across container PID namespaces, so one container can freeze
// a system service that belongs to another. Disabling the freezer removes
// that cross-container freeze. Callers run this only after
// sys.boot_completed is set: settings and device_config are not up before
// that, and a failure here must not fail the open.
func RedroidDisableCachedAppsFreezerADBArgs(hostPort int) [][]string {
	return [][]string{
		RedroidADBArgs(hostPort, "shell", "settings", "put", "global", RedroidCachedAppsFreezerSetting, RedroidCachedAppsFreezerDisabled),
		RedroidADBArgs(hostPort, "shell", "device_config", "put", "activity_manager", RedroidUseFreezerSetting, "false"),
	}
}

// RedroidDisplaySizeADBArgs reads the logical display size Android is using.
// "Physical size: WxH" is the boot frame; "Override size: WxH" is what a
// rotation set. Callers prefer the override when it is present.
func RedroidDisplaySizeADBArgs(hostPort int) []string {
	return RedroidADBArgs(hostPort, "shell", "wm", "size")
}

var redroidADBSerialPattern = regexp.MustCompile(`^[0-9.]+:[0-9]{1,5}$`)

// ValidRedroidADBSerial matches the host:port serial adb emits.
func ValidRedroidADBSerial(serial string) bool {
	return redroidADBSerialPattern.MatchString(strings.TrimSpace(serial))
}
