package desktop

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	// MacOSImage is the iDroid macOS desktop image. It is linux/arm64 only
	// and is never a substitute for maclaw-gui:2 or maclaw-win:1.
	MacOSImage = "maclaw-macos:1"
	// MacOSImageSource is the GHCR tag the ARM64 workflow publishes.
	MacOSImageSource = "ghcr.io/rapidai/maclaw-macos:1"
	// MacOSDefaultMemory is the iDroid floor. A macOS desktop with a browser
	// needs more than the Linux XFCE default.
	MacOSDefaultMemory = "8g"
	// MacOSDefaultCPUCount is the Linux Docker --cpus value.
	MacOSDefaultCPUCount = 4
	// MacOSStateDir is the per-user state mount. Disk images and overlays
	// live here, never inside the compute image.
	MacOSStateDir = "/var/lib/maclaw/macos/state"
	// MacOSComputeDir is the iDroid tree inside the container. The shared
	// lower layer lives at MacOSRootfsBase. Until that layer has a ready
	// marker, the host mount is writable so the container can download
	// firmware and run fwprep. After the container writes the marker the
	// same path is mounted read-only.
	MacOSComputeDir = "/opt/idroid"
	// MacOSRootfsBase is the shared overlay lowerdir. It is not an anonymous
	// image volume. The container owns the ready marker.
	MacOSRootfsBase = "/opt/idroid/rootfs-base"
	// MacOSRootfsReady is the atomic marker written by macos_supervisor.py
	// after firmware download and fwprep succeed. Its presence selects the
	// read-only mount. The host must not create it on an empty tree.
	MacOSRootfsReady = MacOSRootfsBase + "/.ready"
	// MacOSVNCPort is the noVNC port published for the macOS picture.
	MacOSVNCPort = "6080"
	// MacOSPlatform is required. An amd64 Docker host cannot run this image.
	MacOSPlatform = "linux/arm64"

	macosKindLabel = "maclaw.desktop_type=" + BotDesktopTypeMacOS
)

// MacOSSpec is one request to start an iDroid desktop.
type MacOSSpec struct {
	TenantID    string
	DesktopUser string
	Image       string
	Memory      string
	CPUCount    int
	Volume      string
	Network     string
	DNSServers  []string
	ComputeRoot string
	Display     string
}

// MacOSResolved is a checked spec plus the names docker will use.
type MacOSResolved struct {
	Spec      MacOSSpec
	Container string
	Volume    string
	Key       string
}

// NormalizeMacOSSpec checks a macOS desktop request and fills docker names.
// An empty image, memory, or CPU count gets the macOS default. A Linux or
// Windows image is refused.
func NormalizeMacOSSpec(spec MacOSSpec) (MacOSResolved, error) {
	spec.TenantID = strings.TrimSpace(spec.TenantID)
	spec.DesktopUser = strings.TrimSpace(spec.DesktopUser)
	if !ValidUserID(spec.TenantID) || !ValidUserID(spec.DesktopUser) {
		return MacOSResolved{}, fmt.Errorf("%w: tenant or user is invalid", ErrInvalid)
	}
	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = MacOSImage
	}
	image, err := NormalizeImage(image)
	if err != nil {
		return MacOSResolved{}, err
	}
	if image == DefaultImage || image == LegacyImage || image == WindowsImage {
		return MacOSResolved{}, fmt.Errorf("%w: this image cannot start a macos container", ErrInvalid)
	}
	memory := strings.TrimSpace(spec.Memory)
	if memory == "" {
		memory = MacOSDefaultMemory
	}
	memory, err = NormalizeMemory(memory)
	if err != nil {
		return MacOSResolved{}, err
	}
	cpus := spec.CPUCount
	if cpus == 0 {
		cpus = MacOSDefaultCPUCount
	}
	if cpus < 1 || cpus > 64 {
		return MacOSResolved{}, fmt.Errorf("%w: cpu count is invalid", ErrInvalid)
	}
	network := strings.TrimSpace(spec.Network)
	if network != "" && (strings.ContainsAny(network, " \t\r\n") || strings.HasPrefix(network, "-")) {
		return MacOSResolved{}, fmt.Errorf("%w: network is invalid", ErrInvalid)
	}
	for _, server := range spec.DNSServers {
		ip := strings.TrimSpace(server)
		if ip == "" {
			continue
		}
		if parsed := net.ParseIP(ip); parsed == nil {
			return MacOSResolved{}, fmt.Errorf("%w: dns server must be an ip address", ErrInvalid)
		}
	}
	display, err := NormalizeMacOSDisplay(spec.Display)
	if err != nil {
		return MacOSResolved{}, err
	}
	key, err := UserKey(spec.TenantID, spec.DesktopUser)
	if err != nil {
		return MacOSResolved{}, err
	}
	volume := strings.TrimSpace(spec.Volume)
	if volume == "" {
		volume = "maclaw-macos-data-" + key
	}
	if err := windowsName(volume); err != nil {
		return MacOSResolved{}, fmt.Errorf("%w: volume is invalid", ErrInvalid)
	}
	spec.Image = image
	spec.Memory = memory
	spec.CPUCount = cpus
	spec.Display = display
	return MacOSResolved{
		Spec:      spec,
		Container: "maclaw-macos-" + key,
		Volume:    volume,
		Key:       key,
	}, nil
}

// NormalizeMacOSDisplay accepts vnc. Empty is vnc, which is how a person
// reaches the iDroid picture.
func NormalizeMacOSDisplay(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "vnc":
		return "vnc", nil
	default:
		return "", fmt.Errorf("%w: display must be vnc", ErrInvalid)
	}
}

// MacOSRunArgs is the docker run argv for one iDroid desktop on ARM64 Linux.
//
// --platform linux/arm64 is required. -t is required: without a TTY, iDroid's
// early boot stalls. --env flags stay before the image name. The entrypoint
// is the image ENTRYPOINT; docker run must not stack another tini or
// maclaw-macos-entry. The state volume is the only per-bot writable store.
// rootfsReady reports whether the shared lower layer already has its marker.
// A missing marker mounts the compute tree writable so first boot can seed
// it; a present marker mounts the same tree read-only. Privileged mode stays
// refused. SYS_ADMIN, apparmor=unconfined, and seccomp=unconfined are the
// overlay exception. Memory, swap, and oom-score-adj stay in the legal range.
func MacOSRunArgs(r MacOSResolved, bind string, rootfsReady bool) ([]string, error) {
	if err := windowsName(r.Container); err != nil {
		return nil, fmt.Errorf("%w: container is invalid", ErrInvalid)
	}
	if err := windowsName(r.Volume); err != nil {
		return nil, fmt.Errorf("%w: volume is invalid", ErrInvalid)
	}
	if r.Spec.Image == "" || r.Spec.Image == DefaultImage || r.Spec.Image == LegacyImage || r.Spec.Image == WindowsImage {
		return nil, fmt.Errorf("%w: image is invalid", ErrInvalid)
	}
	display, err := NormalizeMacOSDisplay(r.Spec.Display)
	if err != nil {
		return nil, err
	}
	r.Spec.Display = display
	if r.Spec.CPUCount < 1 || r.Spec.CPUCount > 64 {
		return nil, fmt.Errorf("%w: cpu count is invalid", ErrInvalid)
	}
	memory, err := NormalizeMemory(r.Spec.Memory)
	if err != nil {
		return nil, err
	}
	bind = strings.TrimSpace(bind)
	if bind == "" {
		bind = "127.0.0.1"
	}
	if parsed := net.ParseIP(bind); parsed == nil {
		return nil, fmt.Errorf("%w: publish bind must be an ip address", ErrInvalid)
	}
	root, err := macosComputeRoot(r.Spec.ComputeRoot)
	if err != nil {
		return nil, err
	}
	if !ValidDesktopKey(r.Key) {
		return nil, fmt.Errorf("%w: user key is invalid", ErrInvalid)
	}
	computeMount := root + ":" + MacOSComputeDir
	if rootfsReady {
		computeMount += ":ro"
	}
	swap := memory
	if strings.HasSuffix(memory, "g") {
		n, convErr := strconv.Atoi(strings.TrimSuffix(memory, "g"))
		if convErr == nil && n > 0 && n <= 64 {
			swap = strconv.Itoa(n*2) + "g"
		}
	}
	args := []string{
		"run", "-d", "-t",
		"--platform", MacOSPlatform,
		"--name", r.Container,
		"--restart", "unless-stopped",
		"--memory", memory,
		"--memory-swap", swap,
		"--oom-score-adj", "500",
		"--cpus", strconv.Itoa(r.Spec.CPUCount),
		"--label", "maclaw.tenant=" + r.Spec.TenantID,
		"--label", "maclaw.user=" + r.Spec.DesktopUser,
		"--label", macosKindLabel,
		"--label", ImageLabel + "=" + r.Spec.Image,
		"--label", "maclaw.display=" + r.Spec.Display,
		"--label", "maclaw.macos.platform=" + MacOSPlatform,
		"--volume", r.Volume + ":" + MacOSStateDir,
		"--volume", computeMount,
		"--cap-add", "SYS_ADMIN",
		"--security-opt", "seccomp=unconfined",
		"--security-opt", "apparmor=unconfined",
		"--publish", bind + "::" + MacOSVNCPort + "/tcp",
	}
	if network := strings.TrimSpace(r.Spec.Network); network != "" {
		if strings.ContainsAny(network, " \t\r\n") || strings.HasPrefix(network, "-") {
			return nil, fmt.Errorf("%w: network is invalid", ErrInvalid)
		}
		args = append(args, "--network", network)
	}
	for _, server := range r.Spec.DNSServers {
		ip := strings.TrimSpace(server)
		if ip == "" {
			continue
		}
		if parsed := net.ParseIP(ip); parsed == nil {
			return nil, fmt.Errorf("%w: dns server must be an ip address", ErrInvalid)
		}
		args = append(args, "--dns", ip)
	}
	args = append(args,
		"--env", "MACLAW_MACOS_KEY="+r.Key,
		"--env", "MACLAW_MACOS_DISPLAY=:20",
		"--env", "MACLAW_DESKTOP_GEOMETRY=1280x800x24",
		"--env", "MACLAW_MACOS_VNC_PORT=5900",
		"--env", "MACLAW_MACOS_WEB_PORT="+MacOSVNCPort,
		"--env", "MACLAW_MACOS_PLATFORM="+MacOSPlatform,
	)
	if err := windowsLabel(r.Spec.TenantID); err != nil || windowsLabel(r.Spec.DesktopUser) != nil || windowsLabel(r.Spec.Image) != nil {
		return nil, fmt.Errorf("%w: label is invalid", ErrInvalid)
	}
	args = append(args, r.Spec.Image, r.Key)
	return args, nil
}

func macosComputeRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return MacOSComputeDir, nil
	}
	if !strings.HasPrefix(root, "/") || strings.Contains(root, "..") || strings.HasSuffix(root, "/") {
		return "", fmt.Errorf("%w: iDroid root must be an absolute directory", ErrInvalid)
	}
	if strings.ContainsAny(root, " \t\r\n\x00'\"\\;|&$`") {
		return "", fmt.Errorf("%w: iDroid root is invalid", ErrInvalid)
	}
	return root, nil
}
