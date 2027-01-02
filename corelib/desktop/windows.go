package desktop

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	// WindowsImage is the Windows desktop image. It is not maclaw-gui:2:
	// that image is a Linux XFCE desktop and cannot start as a Windows
	// container.
	WindowsImage = "maclaw-win:1"
	// WindowsDefaultMemory is the process-isolation floor. A Windows
	// desktop with a browser needs more than the Linux XFCE default.
	WindowsDefaultMemory = "4g"
	// WindowsDefaultCPUCount is the Linux Docker --cpus value. The
	// container is Linux, so the Windows-only --cpu-count flag is not used.
	WindowsDefaultCPUCount = 2
	// WindowsWorkDir is the profile directory the image expects. A Linux
	// home path is not a valid Windows container mount target.
	WindowsWorkDir = `C:\Users\MaClaw`
	// WindowsStateDir is the per-user state mount inside the PocketNT
	// container. Overlay upper/work live here, never on the shared lower.
	WindowsStateDir = "/var/lib/maclaw/windows/state"
	// WindowsRDPPort is the container port published for a person who has
	// to sign in. It is not the Linux noVNC port.
	WindowsRDPPort = "3389"
	// WindowsVNCPort is the noVNC port a Linux-hosted PocketNT desktop
	// publishes. It is the same port the Linux desktop already uses, on a
	// different container.
	WindowsVNCPort = "6080"
	// WindowsPocketNTDir is the read-only PocketNT tree inside the
	// container. The host copy is mounted here; the image must not bake
	// the Windows rootfs into this path.
	WindowsPocketNTDir = "/opt/pocketnt"

	// WindowsIsolationProcess shares the host kernel. It is the default
	// because Hyper-V isolation needs a hypervisor the host may not have.
	WindowsIsolationProcess = "process"
	// WindowsIsolationHyperV runs the container in its own utility VM.
	WindowsIsolationHyperV = "hyperv"

	windowsKindLabel = "maclaw.desktop_kind=windows"
)

// WindowsSpec is the identity a Windows container is built from. It does
// not carry Linux shm, display, or capability fields: those flags are
// rejected by the Windows docker engine.
type WindowsSpec struct {
	TenantID    string
	DesktopUser string
	Image       string
	Memory      string
	CPUCount    int
	Isolation   string
	Network     string
	DNSServers  []string
	Volume      string
	RDPPort     int
	// Display is vnc or rdp. Empty is vnc: PocketNT on Linux publishes
	// noVNC, not a Windows RDP listener.
	Display string
	// PocketNTRoot is the host directory mounted read-only at
	// /opt/pocketnt. Empty uses that same path on the host.
	PocketNTRoot string
}

// WindowsResolved is a spec that has already passed validation. RunArgs
// reads only this type, so a caller cannot skip the checks.
type WindowsResolved struct {
	Spec      WindowsSpec
	Container string
	Volume    string
	RDPPort   int
	Key       string
}

// NormalizeWindowsSpec checks a Windows desktop request and fills the
// names docker will use. An empty image, memory, CPU count, or isolation
// gets the Windows default; a Linux default is not silently reused.
func NormalizeWindowsSpec(spec WindowsSpec) (WindowsResolved, error) {
	spec.TenantID = strings.TrimSpace(spec.TenantID)
	spec.DesktopUser = strings.TrimSpace(spec.DesktopUser)
	if !ValidUserID(spec.TenantID) || !ValidUserID(spec.DesktopUser) {
		return WindowsResolved{}, fmt.Errorf("%w: tenant or user is invalid", ErrInvalid)
	}
	image := strings.TrimSpace(spec.Image)
	if image == "" {
		image = WindowsImage
	}
	image, err := NormalizeImage(image)
	if err != nil {
		return WindowsResolved{}, err
	}
	if image == DefaultImage || image == LegacyImage {
		return WindowsResolved{}, fmt.Errorf("%w: linux desktop image cannot start a windows container", ErrInvalid)
	}
	memory := strings.TrimSpace(spec.Memory)
	if memory == "" {
		memory = WindowsDefaultMemory
	}
	memory, err = NormalizeMemory(memory)
	if err != nil {
		return WindowsResolved{}, err
	}
	cpus := spec.CPUCount
	if cpus == 0 {
		cpus = WindowsDefaultCPUCount
	}
	if cpus < 1 || cpus > 64 {
		return WindowsResolved{}, fmt.Errorf("%w: cpu count is invalid", ErrInvalid)
	}
	isolation, err := NormalizeWindowsIsolation(spec.Isolation)
	if err != nil {
		return WindowsResolved{}, err
	}
	network := strings.TrimSpace(spec.Network)
	if network != "" && (strings.ContainsAny(network, " \t\r\n") || strings.HasPrefix(network, "-")) {
		return WindowsResolved{}, fmt.Errorf("%w: network is invalid", ErrInvalid)
	}
	for _, server := range spec.DNSServers {
		ip := strings.TrimSpace(server)
		if ip == "" {
			continue
		}
		if parsed := net.ParseIP(ip); parsed == nil {
			return WindowsResolved{}, fmt.Errorf("%w: dns server must be an ip address", ErrInvalid)
		}
	}
	key, err := UserKey(spec.TenantID, spec.DesktopUser)
	if err != nil {
		return WindowsResolved{}, err
	}
	container := "maclaw-win-" + key
	volume := strings.TrimSpace(spec.Volume)
	if volume == "" {
		volume = "maclaw-win-data-" + key
	}
	if err := windowsName(volume); err != nil {
		return WindowsResolved{}, fmt.Errorf("%w: volume is invalid", ErrInvalid)
	}
	display, err := NormalizeWindowsDisplay(spec.Display)
	if err != nil {
		return WindowsResolved{}, err
	}
	port := spec.RDPPort
	if port == 0 && display == "rdp" {
		port = 3389
	}
	if port < 0 || port > 65535 {
		return WindowsResolved{}, fmt.Errorf("%w: rdp port is invalid", ErrInvalid)
	}
	spec.Image = image
	spec.Memory = memory
	spec.CPUCount = cpus
	spec.Isolation = isolation
	spec.Display = display
	return WindowsResolved{Spec: spec, Container: container, Volume: volume, RDPPort: port, Key: key}, nil
}

// NormalizeWindowsDisplay accepts vnc or rdp. Empty is vnc, which is how a
// person reaches PocketNT when it runs inside a Linux container.
func NormalizeWindowsDisplay(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "vnc":
		return "vnc", nil
	case "rdp":
		return "rdp", nil
	default:
		return "", fmt.Errorf("%w: display must be vnc or rdp", ErrInvalid)
	}
}

// NormalizeWindowsIsolation accepts process or hyperv. Empty is process,
// which is what a host without a hypervisor can still run.
func NormalizeWindowsIsolation(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", WindowsIsolationProcess:
		return WindowsIsolationProcess, nil
	case WindowsIsolationHyperV:
		return WindowsIsolationHyperV, nil
	default:
		return "", fmt.Errorf("%w: isolation must be process or hyperv", ErrInvalid)
	}
}

// WindowsRunArgs is the docker run argv for one PocketNT desktop.
// bind is the host address the published port listens on. An empty bind
// stays on 127.0.0.1 so the desktop is not reachable off the host.
//
// The container is Linux Docker, not a Windows Server container. --cpus
// is the Linux resource flag; --isolation and --cpu-count are Windows-only
// and are not emitted. Omitting --security-opt selects Docker's default
// seccomp profile. Passing seccomp=default makes dockerd open a local file
// named "default" and fail. Dockerfile.windows already sets
// ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/maclaw-windows-entry"],
// so those tokens are not repeated after the image name. The key is the
// only container argument.
//
// Every --env precedes the image name. Docker treats flags after the image
// as the container command, which is how the previous order delivered the
// environment pairs to the entrypoint instead of to the runtime.
// Privileged mode, an unconfined seccomp profile, and ptrace stay refused.
// SYS_ADMIN is added so the supervisor can mount the per-user overlay.
// Ubuntu 24.04's docker-default AppArmor profile still denies that mount
// (cannot mount overlay read-only) while enforced. apparmor=unconfined
// lifts only that profile. The default seccomp profile stays on: this is
// not --privileged, seccomp=unconfined, or SYS_PTRACE.
// The host PocketNT tree is mounted read-only at /opt/pocketnt.
func WindowsRunArgs(r WindowsResolved, bind string) ([]string, error) {
	if err := windowsName(r.Container); err != nil {
		return nil, fmt.Errorf("%w: container is invalid", ErrInvalid)
	}
	if err := windowsName(r.Volume); err != nil {
		return nil, fmt.Errorf("%w: volume is invalid", ErrInvalid)
	}
	if r.Spec.Image == "" || r.Spec.Image == DefaultImage || r.Spec.Image == LegacyImage {
		return nil, fmt.Errorf("%w: image is invalid", ErrInvalid)
	}
	isolation, err := NormalizeWindowsIsolation(r.Spec.Isolation)
	if err != nil {
		return nil, err
	}
	display, err := NormalizeWindowsDisplay(r.Spec.Display)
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
	if r.RDPPort < 0 || r.RDPPort > 65535 || (display == "rdp" && r.RDPPort == 0) {
		return nil, fmt.Errorf("%w: rdp port is invalid", ErrInvalid)
	}
	bind = strings.TrimSpace(bind)
	if bind == "" {
		bind = "127.0.0.1"
	}
	if parsed := net.ParseIP(bind); parsed == nil {
		return nil, fmt.Errorf("%w: publish bind must be an ip address", ErrInvalid)
	}
	root, err := windowsPocketNTRoot(r.Spec.PocketNTRoot)
	if err != nil {
		return nil, err
	}
	args := []string{
		"run", "-d",
		"--name", r.Container,
		"--restart", "unless-stopped",
		"--memory", memory,
		"--cpus", strconv.Itoa(r.Spec.CPUCount),
		"--label", "maclaw.tenant=" + r.Spec.TenantID,
		"--label", "maclaw.user=" + r.Spec.DesktopUser,
		"--label", windowsKindLabel,
		"--label", ImageLabel + "=" + r.Spec.Image,
		"--label", "maclaw.windows.isolation=" + isolation,
		"--label", "maclaw.windows.rdp_port=" + strconv.Itoa(r.RDPPort),
		"--label", "maclaw.display=" + r.Spec.Display,
		"--volume", r.Volume + ":" + WindowsStateDir,
		"--volume", root + ":" + WindowsPocketNTDir + ":ro",
		// SYS_ADMIN is the overlay mount capability. docker-default on
		// Ubuntu 24.04 still denies mount -t overlay unless AppArmor is
		// unconfined for this container. Do not pass --privileged,
		// seccomp=unconfined, or SYS_PTRACE. Leaving seccomp unset keeps
		// Docker's default seccomp profile; seccomp=default is a file
		// path, not a profile name.
		"--cap-add", "SYS_ADMIN",
		"--security-opt", "apparmor=unconfined",
	}
	if r.Spec.Display == "rdp" {
		args = append(args, "--publish", bind+":"+strconv.Itoa(r.RDPPort)+":"+WindowsRDPPort+"/tcp")
	} else if r.RDPPort > 0 {
		args = append(args, "--publish", bind+":"+strconv.Itoa(r.RDPPort)+":"+WindowsVNCPort+"/tcp")
	} else {
		// Leave the host port empty so Docker assigns a unique ephemeral
		// port per Windows container instead of colliding on 3389.
		args = append(args, "--publish", bind+"::"+WindowsVNCPort+"/tcp")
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
	if !ValidDesktopKey(r.Key) {
		return nil, fmt.Errorf("%w: user key is invalid", ErrInvalid)
	}
	// The supervisor reads these names. Passing only the key leaves display,
	// geometry, and published ports at image defaults, which drift from the
	// ports docker actually publishes. These flags must stay before the
	// image name or Docker forwards them to the entrypoint as arguments.
	args = append(args,
		"--env", "MACLAW_WINDOWS_KEY="+r.Key,
		"--env", "MACLAW_WINDOWS_DISPLAY=:20",
		"--env", "MACLAW_DESKTOP_GEOMETRY=1280x800x24",
		"--env", "MACLAW_WINDOWS_VNC_PORT=5900",
		"--env", "MACLAW_WINDOWS_WEB_PORT="+WindowsVNCPort,
		"--env", "MACLAW_WINDOWS_EDGE_CDP_PORT=18020",
		"--env", "MACLAW_WINDOWS_EDGE_CDP_ADDRESS=127.0.0.1",
	)
	if err := windowsLabel(r.Spec.TenantID); err != nil || windowsLabel(r.Spec.DesktopUser) != nil || windowsLabel(r.Spec.Image) != nil || windowsLabel(r.Spec.Display) != nil {
		return nil, fmt.Errorf("%w: label is invalid", ErrInvalid)
	}
	args = append(args, r.Spec.Image, r.Key)
	return args, nil
}

// windowsPocketNTRoot is the host directory mounted read-only at
// /opt/pocketnt. A relative path, a parent segment, or a shell
// metacharacter is refused so the mount cannot escape or split.
func windowsPocketNTRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return WindowsPocketNTDir, nil
	}
	if !strings.HasPrefix(root, "/") || strings.Contains(root, "..") || strings.HasSuffix(root, "/") {
		return "", fmt.Errorf("%w: PocketNT root must be an absolute directory", ErrInvalid)
	}
	if strings.ContainsAny(root, " \t\r\n\x00'\"\\;|&$`") {
		return "", fmt.Errorf("%w: PocketNT root is invalid", ErrInvalid)
	}
	return root, nil
}

func windowsName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\r\n\x00:/\\") || strings.HasPrefix(name, "-") {
		return fmt.Errorf("%w: name is invalid", ErrInvalid)
	}
	return nil
}

func windowsLabel(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t\r\n\x00=") {
		return fmt.Errorf("%w: label is invalid", ErrInvalid)
	}
	return nil
}
