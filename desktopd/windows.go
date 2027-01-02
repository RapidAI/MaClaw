package desktopd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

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
	WindowsDisplayVNC        = "vnc"
	WindowsDisplayRDP        = "rdp"
	DesktopWindowsInstalling = "windows_installing"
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
	// PublishedPort is the host port Docker assigned to containerPort/tcp.
	// Each Windows container gets its own port; 6080 is only the container side.
	PublishedPort(ctx context.Context, name, containerPort string) (string, error)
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

func (r dockerWindowsRuntime) PublishedPort(ctx context.Context, name, containerPort string) (string, error) {
	if err := windowsContainerName(name); err != nil {
		return "", err
	}
	out, err := r.run(ctx, "port", name, containerPort+"/tcp")
	if err != nil {
		return "", err
	}
	return publishedPort(out)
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

var (
	windowsUsers     windowsGate
	windowsSetupDone sync.Map // container -> true once .maclaw-setup-accepted is observed
)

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
	if strings.TrimSpace(spec.PocketNTRoot) == "" {
		if root := s.pocketNTRoot(); strings.HasPrefix(root, "/") {
			spec.PocketNTRoot = root
		}
	}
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
	// The overlay lowerdir is this directory. Creating it before docker run
	// keeps a fresh host from failing the mount when the updater has not
	// populated the Windows image yet.
	if err := os.MkdirAll(filepath.Join(s.pocketNTRoot(), "rootfs-base"), 0o755); err != nil {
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
		windowsSetupDone.Delete(resolved.Container)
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
	winSpec := windowsSpecOf(spec)
	got, err := s.EnsureWindows(ctx, winSpec)
	if err != nil {
		return Session{}, err
	}
	session := windowsSessionOf(got)
	if resolved, normErr := desktop.NormalizeWindowsSpec(winSpec); normErr == nil && windowsSetupPending(ctx, s.windowsRuntime(), resolved) {
		session.State = DesktopWindowsInstalling
		session.Novnc = ""
	}
	return session, nil
}

func windowsSpecOf(spec Spec) desktop.WindowsSpec {
	cpus, _ := strconv.Atoi(strings.TrimSpace(spec.CPUs))
	user := spec.UserID
	if spec.BotID != "" {
		user = desktop.BotDesktopUser(spec.UserID, spec.BotID)
	}
	return desktop.WindowsSpec{
		TenantID:    spec.TenantID,
		DesktopUser: user,
		Image:       spec.Image,
		Memory:      spec.Memory,
		CPUCount:    cpus,
		Display:     WindowsDisplayVNC,
	}
}

func windowsSetupPending(ctx context.Context, rt WindowsRuntime, resolved desktop.WindowsResolved) bool {
	if rt == nil {
		return false
	}
	if _, ok := windowsSetupDone.Load(resolved.Container); ok {
		return false
	}
	marker := windowsStateDir + "/" + resolved.Key + "/.maclaw-setup-accepted"
	rootfs := windowsStateDir + "/" + resolved.Key + "/merged/rootfs/Windows"
	if rt.Exec(ctx, resolved.Container, []string{"sh", "-c", "test -f " + shellQuote(marker) + " || test -d " + shellQuote(rootfs)}) != nil {
		return true
	}
	windowsSetupDone.Store(resolved.Container, true)
	return false
}

func (s *Service) windowsExecOutput(ctx context.Context, name string, argv []string) (string, error) {
	run := defaultRun
	if s != nil && s.Run != nil {
		run = s.Run
	}
	args := append([]string{"exec", name}, argv...)
	return run(ctx, args...)
}

// WindowsBash runs one command inside this bot's PocketNT Windows container
// via cmd.exe instead of the Linux desktop container.
func (s *Service) WindowsBash(ctx context.Context, tenantID, userID, command string) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("%w: command is empty", ErrInvalid)
	}
	spec := windowsSpecOf(Spec{TenantID: tenantID, UserID: userID, DesktopType: desktop.BotDesktopTypeWindows})
	got, err := s.EnsureWindows(ctx, spec)
	if err != nil {
		return "", err
	}
	resolved, err := desktop.NormalizeWindowsSpec(spec)
	if err != nil {
		return "", err
	}
	rootfs := windowsStateDir + "/" + resolved.Key + "/merged/rootfs"
	argv := []string{"/opt/pocketnt/current/pocketnt", "--root", rootfs, "--no-console", "cmd.exe", "/c", command}
	return s.windowsExecOutput(ctx, got.Container, argv)
}

// WindowsInstall installs Windows packages inside this bot's PocketNT container.
func (s *Service) WindowsInstall(ctx context.Context, tenantID, userID string, packages []string) (string, error) {
	if len(packages) == 0 {
		return "", fmt.Errorf("%w: packages are required", ErrInvalid)
	}
	var out strings.Builder
	for _, raw := range packages {
		pkg := strings.TrimSpace(raw)
		if pkg == "" || strings.ContainsAny(pkg, " \t\r\n&|;<>`^\"'") {
			return out.String(), fmt.Errorf("%w: invalid package name %q", ErrInvalid, raw)
		}
		cmd := "winget install --id " + pkg + " --accept-package-agreements --accept-source-agreements --silent"
		text, err := s.WindowsBash(ctx, tenantID, userID, cmd)
		out.WriteString(text)
		if text != "" && !strings.HasSuffix(text, "\n") {
			out.WriteByte('\n')
		}
		if err != nil {
			return out.String(), err
		}
	}
	return out.String(), nil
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
		windowsSetupDone.Delete(resolved.Container)
		session.State = DesktopAsleep
		session.Novnc = ""
		return session, nil
	}
	if current.Running {
		if windowsSetupPending(ctx, s.windowsRuntime(), resolved) {
			session.State = DesktopWindowsInstalling
			session.Novnc = ""
			return session, nil
		}
		session.State = DesktopRunning
		return session, nil
	}
	windowsSetupDone.Delete(resolved.Container)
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
		Novnc:       "/v1/desktops/windows/" + got.Container + "/vnc.html?autoconnect=1&resize=scale",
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
	windowsSetupDone.Delete(resolved.Container)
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
		"if [ ! -d " + shellQuote(plan.Lower) + " ]; then echo host is missing read-only rootfs-base >&2; exit 2; fi; " +
		"mount_or_ready() { target=$1; shift; if mountpoint -q \"$target\"; then return 0; fi; \"$@\" || mountpoint -q \"$target\"; }; " +
		"mount_or_ready " + shellQuote(plan.Merge) + " mount -t overlay overlay -o " + shellQuote(plan.MountOptions()) + " " + shellQuote(plan.Merge) + "; " +
		"mount_or_ready " + shellQuote(plan.Shared) + " mount --bind -o ro " + shellQuote(plan.Shared) + " " + shellQuote(plan.Shared)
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


// registerWindowsViewRoutes proxies one Windows container's published noVNC
// port. WindowsView.Novnc is /v1/desktops/windows/<container>/..., and the
// container name is maclaw-win-<key>, not the bare key. Docker assigns a
// different host port to each container's 6080/tcp, so the hop cannot be a
// fixed 127.0.0.1:6080. Auth matches the other /v1/desktops routes: a valid
// token is enough, including through a public reverse proxy.
func registerWindowsViewRoutes(mux *http.ServeMux, svc *Service, authOK func(*http.Request) bool) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		serveWindowsView(w, r, svc, authOK)
	}
	// One subtree covers the bare container URL, its trailing slash,
	// vnc.html, and the websockify upgrade. The handler sees the original
	// path so a missing slash can redirect before relative links lose the
	// container name.
	// A trailing-slash pattern is the subtree, including a container URL that
	// itself ends in a slash. Wildcard patterns do not match that form, and
	// registering both conflicts. The handler tells a bare URL from a slash.
	mux.Handle("/v1/desktops/windows/", http.HandlerFunc(handler))
	mux.Handle("/v1/desktops/windows", http.HandlerFunc(handler))
}

func serveWindowsView(w http.ResponseWriter, r *http.Request, svc *Service, authOK func(*http.Request) bool) {
	if !authOK(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	raw := strings.TrimPrefix(r.URL.Path, "/v1/desktops/windows/")
	container, rest := splitWindowsViewPath(raw)
	bare := raw != "" && !strings.HasSuffix(raw, "/")
	if err := windowsContainerName(container); err != nil || strings.Contains(rest, "..") || strings.Contains(rest, `\`) {
		writeErr(w, http.StatusBadRequest, "invalid windows view")
		return
	}
	if svc == nil {
		writeErr(w, http.StatusBadGateway, "windows view unavailable")
		return
	}
	hostPort, err := svc.windowsRuntime().PublishedPort(r.Context(), container, desktop.WindowsVNCPort)
	if err != nil || hostPort == "" {
		if err != nil && missingObject(err) {
			writeErr(w, http.StatusNotFound, "windows container not found")
			return
		}
		writeErr(w, http.StatusBadGateway, "windows view port is not published")
		return
	}
	upstreamHost := net.JoinHostPort("127.0.0.1", hostPort)
	target := &url.URL{Scheme: "http", Host: upstreamHost}
	// A browser opening the container URL itself resolves relative app/ and
	// websockify links against /v1/desktops/windows/, dropping the container
	// name. Send it to the slashed vnc.html before any body is proxied.
	// /vnc.html and /websockify already name the container and stay put.
	if rest == "" && bare {
		targetPath := "/v1/desktops/windows/" + container + "/vnc.html"
		if r.URL.RawQuery != "" {
			targetPath += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, targetPath, http.StatusFound)
		return
	}
	if rest == "" {
		rest = "vnc.html"
	}
	upstreamPath := "/" + rest
	proxy := &httputil.ReverseProxy{
		Transport: windowsViewTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = upstreamHost
			// Upstream is loopback noVNC. Drop a caller-supplied hop chain
			// and keep only the client address ReverseProxy appended.
			clientHost, _, splitErr := net.SplitHostPort(r.RemoteAddr)
			if splitErr != nil {
				clientHost = r.RemoteAddr
			}
			pr.Out.Header.Set("X-Forwarded-For", clientHost)
			pr.Out.Header.Set("X-Forwarded-Host", r.Host)
			if r.TLS != nil {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			} else {
				pr.Out.Header.Set("X-Forwarded-Proto", "http")
			}
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeErr(w, http.StatusBadGateway, "windows view unavailable")
		},
	}
	proxy.ServeHTTP(w, r)
}

// windowsViewTransport is shared. Cloning DefaultTransport per request leaks
// idle connections because the clone is never closed. This hop is always
// loopback and must not inherit HTTP_PROXY.
var windowsViewTransport http.RoundTripper = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	ForceAttemptHTTP2:     false,
	MaxIdleConns:          32,
	IdleConnTimeout:       30 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
}

func splitWindowsViewPath(raw string) (container, rest string) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "/")
	container, rest, _ = strings.Cut(raw, "/")
	return container, strings.TrimPrefix(rest, "/")
}

func windowsContainerName(name string) error {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, "maclaw-win-") {
		return fmt.Errorf("%w: windows container", ErrInvalid)
	}
	if !desktop.ValidDesktopKey(strings.TrimPrefix(name, "maclaw-win-")) {
		return fmt.Errorf("%w: windows container", ErrInvalid)
	}
	return nil
}
