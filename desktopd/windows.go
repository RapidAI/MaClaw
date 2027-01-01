package desktopd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Windows desktops are Linux containers that host PocketNT. They never share
// the owner's Linux GUI container, its published ports, or its home mounts.
// Isolation is an overlayfs mount planned here and applied by the container
// entrypoint; this package does not mount a host filesystem.

const (
	windowsKindLabel      = "maclaw.kind=windows"
	windowsImageLabel     = "maclaw.image="
	windowsIsolationLabel = "maclaw.isolation="
	windowsDisplayLabel   = "maclaw.display="
	WindowsDisplayVNC     = "vnc"
	WindowsDisplayRDP     = "rdp"
	windowsWorkUpper      = "/var/lib/maclaw/windows/upper"
	windowsWorkWork       = "/var/lib/maclaw/windows/work"
	windowsMerged         = "/opt/pocketnt"
	windowsStateDir       = "/var/lib/maclaw/windows/state"
	// windowsRootfsBase is the shared, read-only Windows image. Each bot
	// overlays it; the install tree at windowsMerged stays a separate layer.
	windowsRootfsBase = "/opt/pocketnt/rootfs-base"
	// windowsSharedDrive is the host folder published as S: in every bot.
	// PocketNT's CLI is --drive S=/shared (docs/linux.md).
	windowsSharedDrive  = "/shared"
	windowsSharedLetter = "S"
)

// WindowsDesktop is one user's PocketNT container.
type WindowsDesktop struct {
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	Container string `json:"container"`
	Image     string `json:"image"`
	Isolation string `json:"isolation"`
	Display   string `json:"display"`
	Volume    string `json:"volume"`
	Status    string `json:"status"`
	Overlay   string `json:"overlay,omitempty"`
	Drive     string `json:"drive,omitempty"`
}

type windowsView struct {
	Exists  bool
	Running bool
	Image   string
	Display string
}

// WindowsRuntime replaces docker for tests. Production leaves it nil and
// uses the service docker runner.
type WindowsRuntime interface {
	Inspect(ctx context.Context, name string) (windowsView, error)
	Run(ctx context.Context, args []string) error
	Exec(ctx context.Context, name string, argv []string) error
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
}

type dockerWindowsRuntime struct {
	run func(ctx context.Context, args ...string) (string, error)
}

func (r dockerWindowsRuntime) Inspect(ctx context.Context, name string) (windowsView, error) {
	out, err := r.run(ctx, "inspect", "--format",
		`{{.State.Running}}|{{.Config.Image}}|{{index .Config.Labels "maclaw.display"}}`, name)
	if err != nil {
		if missingObject(err) || missingObject(errors.New(out)) {
			return windowsView{}, nil
		}
		return windowsView{}, err
	}
	parts := strings.Split(strings.TrimSpace(out), "|")
	view := windowsView{Exists: true}
	if len(parts) > 0 {
		view.Running = parts[0] == "true"
	}
	if len(parts) > 1 {
		view.Image = parts[1]
	}
	if len(parts) > 2 {
		view.Display = parts[2]
	}
	return view, nil
}

func (r dockerWindowsRuntime) Run(ctx context.Context, args []string) error {
	_, err := r.run(ctx, args...)
	return err
}

func (r dockerWindowsRuntime) Exec(ctx context.Context, name string, argv []string) error {
	args := append([]string{"exec", name}, argv...)
	_, err := r.run(ctx, args...)
	return err
}

func (r dockerWindowsRuntime) Stop(ctx context.Context, name string) error {
	_, err := r.run(ctx, "stop", "-t", "20", name)
	return err
}

func (r dockerWindowsRuntime) Remove(ctx context.Context, name string) error {
	_, err := r.run(ctx, "rm", "-f", name)
	return err
}

type windowsGate struct {
	mu    sync.Mutex
	users map[string]*sync.Mutex
}

func (g *windowsGate) lock(key string) func() {
	g.mu.Lock()
	if g.users == nil {
		g.users = map[string]*sync.Mutex{}
	}
	user, ok := g.users[key]
	if !ok {
		user = &sync.Mutex{}
		g.users[key] = user
	}
	g.mu.Unlock()
	user.Lock()
	return user.Unlock
}

var windowsUsers windowsGate

func (s *Service) windowsRuntime() WindowsRuntime {
	if s != nil && s.Windows != nil {
		return s.Windows
	}
	run := defaultRun
	if s != nil && s.Run != nil {
		run = s.Run
	}
	return dockerWindowsRuntime{run: run}
}

// EnsureWindows starts or reconciles one PocketNT desktop. A running
// container with the same image is left alone. Image drift recreates it
// after a graceful stop so the per-user volume keeps Windows and files.
func (s *Service) EnsureWindows(ctx context.Context, spec desktop.WindowsSpec) (WindowsDesktop, error) {
	resolved, err := desktop.NormalizeWindowsSpec(spec)
	if err != nil {
		return WindowsDesktop{}, err
	}
	unlock := windowsUsers.lock(resolved.Key)
	defer unlock()
	// A slow release check must not hold the user lock or block creation.
	// Five seconds is the budget; after that the local current tree is used.
	if _, err := s.EnsureLatestForCreate(ctx); err != nil {
		return WindowsDesktop{}, err
	}
	rt := s.windowsRuntime()
	current, err := rt.Inspect(ctx, resolved.Container)
	if err != nil {
		return WindowsDesktop{}, err
	}
	if current.Exists && current.Running && current.Image == resolved.Spec.Image && current.Display == resolved.Spec.Display {
		return windowsDesktopOf(resolved, "running"), nil
	}
	if current.Exists {
		if err := rt.Stop(ctx, resolved.Container); err != nil && !missingObject(err) {
			return WindowsDesktop{}, err
		}
		if err := rt.Remove(ctx, resolved.Container); err != nil && !missingObject(err) {
			return WindowsDesktop{}, err
		}
	}
	args, err := desktop.WindowsRunArgs(resolved, "127.0.0.1")
	if err != nil {
		return WindowsDesktop{}, err
	}
	if err := rt.Run(ctx, args); err != nil {
		return WindowsDesktop{}, err
	}
	if err := rt.Exec(ctx, resolved.Container, WindowsOverlayApplyArgs(resolved.Key)); err != nil {
		_ = rt.Remove(ctx, resolved.Container)
		return WindowsDesktop{}, err
	}
	return windowsDesktopOf(resolved, "running"), nil
}

// ensureWindows is the HTTP Ensure path for kind=windows. It checks for a
// newer PocketNT release, then starts or reconciles the container.
func (s *Service) ensureWindows(ctx context.Context, spec Spec) error {
	_, err := s.EnsureWindows(ctx, windowsSpecOf(spec))
	return err
}

// openWindowsSession starts the PocketNT desktop and returns its noVNC view.
// It never enters the Linux Restore path.
func (s *Service) openWindowsSession(ctx context.Context, spec Spec) (Session, error) {
	got, err := s.EnsureWindows(ctx, windowsSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	return windowsSessionOf(got), nil
}

func windowsSpecOf(spec Spec) desktop.WindowsSpec {
	cpus, _ := strconv.Atoi(strings.TrimSpace(spec.CPUs))
	return desktop.WindowsSpec{
		TenantID:    spec.TenantID,
		DesktopUser: spec.UserID,
		Image:       spec.Image,
		Memory:      spec.Memory,
		CPUCount:    cpus,
		Display:     WindowsDisplayVNC,
	}
}

// windowsViewState reports the PocketNT container without opening the
// owner's Linux screen. A missing container is asleep, not an error.
func (s *Service) windowsViewState(ctx context.Context, spec Spec) (Session, error) {
	resolved, err := desktop.NormalizeWindowsSpec(windowsSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	current, err := s.windowsRuntime().Inspect(ctx, resolved.Container)
	if err != nil {
		return Session{State: DesktopUnavailable, DesktopType: desktop.BotDesktopTypeWindows}, nil
	}
	session := windowsSessionOf(windowsDesktopOf(resolved, "stopped"))
	if !current.Exists {
		session.State = DesktopAsleep
		session.Novnc = ""
		return session, nil
	}
	if current.Running {
		session.State = DesktopRunning
		return session, nil
	}
	session.State = DesktopAsleep
	session.Novnc = ""
	return session, nil
}

func windowsSessionOf(got WindowsDesktop) Session {
	return Session{
		Container:   got.Container,
		State:       got.Status,
		DesktopType: desktop.BotDesktopTypeWindows,
		Device:      desktop.BotDesktopTypeLabel(desktop.BotDesktopTypeWindows),
		DeviceName:  desktop.BotDesktopTypeName(desktop.BotDesktopTypeWindows),
		Display:     got.Display,
		Novnc:       "/v1/desktops/windows/" + got.Container,
	}
}

// StopWindows stops one PocketNT desktop and keeps its volume.
func (s *Service) StopWindows(ctx context.Context, tenantID, userID string) (WindowsDesktop, error) {
	resolved, err := desktop.NormalizeWindowsSpec(desktop.WindowsSpec{TenantID: tenantID, DesktopUser: userID})
	if err != nil {
		return WindowsDesktop{}, err
	}
	unlock := windowsUsers.lock(resolved.Key)
	defer unlock()
	rt := s.windowsRuntime()
	_ = rt.Exec(ctx, resolved.Container, WindowsOverlayCleanupArgs(resolved.Key))
	if err := rt.Stop(ctx, resolved.Container); err != nil {
		if missingObject(err) {
			return WindowsDesktop{}, fmt.Errorf("%w: windows desktop", ErrNoDesktop)
		}
		return WindowsDesktop{}, err
	}
	out := windowsDesktopOf(resolved, "stopped")
	return out, nil
}

func windowsDesktopOf(resolved desktop.WindowsResolved, status string) WindowsDesktop {
	return WindowsDesktop{
		TenantID:  resolved.Spec.TenantID,
		UserID:    resolved.Spec.DesktopUser,
		Container: resolved.Container,
		Image:     resolved.Spec.Image,
		Isolation: resolved.Spec.Isolation,
		Display:   resolved.Spec.Display,
		Volume:    resolved.Volume,
		Status:    status,
		Overlay:   planWindowsOverlay(resolved.Key).MountOptions(),
		Drive:     planWindowsOverlay(resolved.Key).DriveFlag(),
	}
}

// WindowsOverlayPlan is one bot's overlay. Lower is the shared read-only
// Windows image at rootfs-base. Upper, work, and merged stay on that bot's
// volume, so two bots never share a writable Windows tree. The container
// root and the PocketNT install are not the lower layer.
type WindowsOverlayPlan struct {
	Lower  string
	Upper  string
	Work   string
	Merge  string
	Shared string
	Letter string
}

func planWindowsOverlay(userKey string) WindowsOverlayPlan {
	if !desktop.ValidDesktopKey(userKey) {
		userKey = "invalid"
	}
	base := windowsStateDir + "/" + userKey
	return WindowsOverlayPlan{
		Lower:  windowsRootfsBase,
		Upper:  base + "/upper",
		Work:   base + "/work",
		Merge:  base + "/merged",
		Shared: windowsSharedDrive,
		Letter: windowsSharedLetter,
	}
}

func (p WindowsOverlayPlan) MountOptions() string {
	return "lowerdir=" + p.Lower + ",upperdir=" + p.Upper + ",workdir=" + p.Work
}

// DriveFlag is PocketNT's official mapping: --drive S=/shared.
func (p WindowsOverlayPlan) DriveFlag() string {
	return "--drive " + p.Letter + "=" + p.Shared
}

// WindowsOverlayApplyArgs prepares the overlay inside the container and
// mounts the shared folder as a read-only bind. The entrypoint performs the
// mount; desktopd does not mount the host. The container root is never the
// lower directory.
func WindowsOverlayApplyArgs(userKey string) []string {
	plan := planWindowsOverlay(userKey)
	script := "set -eu; install -d -m 0755 " + shellQuote(windowsWorkUpper) + " " + shellQuote(windowsWorkWork) + " " +
		shellQuote(plan.Upper) + " " + shellQuote(plan.Work) + " " + shellQuote(plan.Merge) + " " + shellQuote(plan.Shared) + "; " +
		"case " + shellQuote(plan.Lower) + " in /|/opt/pocketnt) echo refusing to overlay rootfs >&2; exit 2;; esac; " +
		"if ! mountpoint -q " + shellQuote(plan.Merge) + "; then mount -t overlay overlay -o " + shellQuote(plan.MountOptions()) + " " + shellQuote(plan.Merge) + "; fi; " +
		"if ! mountpoint -q " + shellQuote(plan.Shared) + "; then mount --bind -o ro " + shellQuote(plan.Shared) + " " + shellQuote(plan.Shared) + "; fi"
	return []string{"sh", "-c", script}
}

// WindowsOverlayCleanupArgs unmounts this bot's merged tree and the shared
// drive, then removes the mount points. Upper and work stay on the volume.
func WindowsOverlayCleanupArgs(userKey string) []string {
	plan := planWindowsOverlay(userKey)
	script := "set -eu; " +
		"if mountpoint -q " + shellQuote(plan.Shared) + "; then umount " + shellQuote(plan.Shared) + "; fi; " +
		"if mountpoint -q " + shellQuote(plan.Merge) + "; then umount " + shellQuote(plan.Merge) + "; fi; " +
		"rmdir " + shellQuote(plan.Merge) + " 2>/dev/null || true"
	return []string{"sh", "-c", script}
}

// shellQuote keeps a path from becoming another shell word. Overlay keys are
// hex, but the script is still one sh -c string.
func shellQuote(value string) string {
	return strconv.Quote(value)
}
