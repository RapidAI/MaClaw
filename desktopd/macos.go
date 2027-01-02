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

const (
	macosStateDir    = desktop.MacOSStateDir
	macosComputeDir  = desktop.MacOSComputeDir
	macosRootfsBase  = desktop.MacOSRootfsBase
	macosRootfsReady = desktop.MacOSRootfsReady
	macosVNCPort     = desktop.MacOSVNCPort
	macosReadyWait   = 45 * time.Second
	// macosRootfsLockStale is how long a crashed seed may hold the lock file
	// before another start treats it as abandoned. The file is not deleted
	// while a live locker still holds it.
	macosRootfsLockStale = 30 * time.Minute
)

// MacOSDesktop is one iDroid container after Ensure or Stop.
type MacOSDesktop struct {
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	Container string `json:"container"`
	Image     string `json:"image"`
	Volume    string `json:"volume"`
	Status    string `json:"status"`
	Key       string `json:"key,omitempty"`
}

// MacOSInspect is what docker reports about one macOS container.
type MacOSInspect struct {
	Exists  bool
	Running bool
	Image   string
	Display string
}

// MacOSRuntime is the docker surface EnsureMacOS uses. Tests replace it.
type MacOSRuntime interface {
	Inspect(ctx context.Context, name string) (MacOSInspect, error)
	Run(ctx context.Context, args []string) error
	Exec(ctx context.Context, name string, args []string) error
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	Port(ctx context.Context, name, containerPort string) (string, error)
}

type dockerMacOSRuntime struct{ run func(context.Context, ...string) (string, error) }

func (r dockerMacOSRuntime) Inspect(ctx context.Context, name string) (MacOSInspect, error) {
	out, err := r.run(ctx, "inspect", "--format", "{{.State.Running}}|{{.Config.Image}}|{{index .Config.Labels \"maclaw.display\"}}", name)
	if err != nil {
		if missingObject(err) {
			return MacOSInspect{}, nil
		}
		return MacOSInspect{}, err
	}
	parts := strings.Split(strings.TrimSpace(out), "|")
	got := MacOSInspect{Exists: true}
	if len(parts) > 0 {
		got.Running = parts[0] == "true"
	}
	if len(parts) > 1 {
		got.Image = parts[1]
	}
	if len(parts) > 2 {
		got.Display = parts[2]
	}
	return got, nil
}

func (r dockerMacOSRuntime) Run(ctx context.Context, args []string) error {
	_, err := r.run(ctx, args...)
	return err
}

func (r dockerMacOSRuntime) Exec(ctx context.Context, name string, args []string) error {
	cmd := append([]string{"exec", name}, args...)
	_, err := r.run(ctx, cmd...)
	return err
}

func (r dockerMacOSRuntime) Stop(ctx context.Context, name string) error {
	_, err := r.run(ctx, "stop", "-t", "20", name)
	return err
}

func (r dockerMacOSRuntime) Remove(ctx context.Context, name string) error {
	_, err := r.run(ctx, "rm", "-f", name)
	return err
}

func (r dockerMacOSRuntime) Port(ctx context.Context, name, containerPort string) (string, error) {
	return r.run(ctx, "port", name, containerPort)
}

type macosGate struct{ mu sync.Mutex }

func (g *macosGate) lock(key string) func() {
	g.mu.Lock()
	return g.mu.Unlock
}

var macosUsers macosGate

// macosRootfsMu serializes the first seed of the shared lower layer. The
// lock file next to the tree is the durable marker that a seed is in
// progress; this mutex is what concurrent Ensure calls in one process wait on.
var macosRootfsMu sync.Mutex

func (s *Service) macosRuntime() MacOSRuntime {
	if s != nil && s.MacOS != nil {
		return s.MacOS
	}
	run := defaultRun
	if s != nil && s.Run != nil {
		run = s.Run
	}
	return dockerMacOSRuntime{run: run}
}

// EnsureMacOS starts or reconciles one iDroid desktop. A running container
// with the same image is left alone. Image drift recreates it after a
// graceful stop so the per-user state volume keeps the disk and files.
func (s *Service) EnsureMacOS(ctx context.Context, spec desktop.MacOSSpec) (MacOSDesktop, error) {
	resolved, err := desktop.NormalizeMacOSSpec(spec)
	if err != nil {
		return MacOSDesktop{}, err
	}
	unlock := macosUsers.lock(resolved.Key)
	defer unlock()
	ready, releaseSeed, err := s.ensureMacOSRootfs()
	if err != nil {
		return MacOSDesktop{}, err
	}
	if releaseSeed != nil {
		defer releaseSeed()
	}
	rt := s.macosRuntime()
	current, err := rt.Inspect(ctx, resolved.Container)
	if err != nil {
		return MacOSDesktop{}, err
	}
	if current.Exists && current.Running && current.Image == resolved.Spec.Image && current.Display == resolved.Spec.Display {
		// A running container is not recreated, but the published port is
		// resolved again so a Docker restart cannot leave the viewer on the
		// previous host port.
		return macosDesktopOf(resolved, "running"), nil
	}
	if current.Exists {
		if err := rt.Stop(ctx, resolved.Container); err != nil && !missingObject(err) {
			return MacOSDesktop{}, err
		}
		if err := rt.Remove(ctx, resolved.Container); err != nil && !missingObject(err) {
			return MacOSDesktop{}, err
		}
	}
	args, err := desktop.MacOSRunArgs(resolved, "127.0.0.1", ready)
	if err != nil {
		return MacOSDesktop{}, err
	}
	if err := rt.Run(ctx, args); err != nil {
		return MacOSDesktop{}, err
	}
	if err := rt.Exec(ctx, resolved.Container, MacOSOverlayApplyArgs(resolved.Key)); err != nil {
		_ = rt.Remove(ctx, resolved.Container)
		return MacOSDesktop{}, err
	}
	return macosDesktopOf(resolved, "running"), nil
}

func (s *Service) ensureMacOS(ctx context.Context, spec Spec) error {
	_, err := s.EnsureMacOS(ctx, macosSpecOf(spec))
	return err
}

// openMacOSSession starts the iDroid desktop and returns its noVNC view.
// It never enters the Linux Restore path.
func (s *Service) openMacOSSession(ctx context.Context, spec Spec) (Session, error) {
	got, err := s.EnsureMacOS(ctx, macosSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	session := macosSessionOf(got)
	port, err := s.macosRuntime().Port(ctx, got.Container, macosVNCPort+"/tcp")
	if err != nil {
		return Session{}, err
	}
	host, published, err := splitPublished(strings.TrimSpace(port))
	if err != nil {
		return Session{}, err
	}
	session.Novnc = "http://" + host + ":" + published + "/vnc.html?autoconnect=1&resize=scale"
	return session, nil
}

func (s *Service) macosRoot() string {
	if s != nil && strings.TrimSpace(s.MacOSRoot) != "" {
		return s.MacOSRoot
	}
	return desktop.MacOSComputeDir
}

// ensureMacOSRootfs reports whether the shared lower layer is already seeded.
// The host never writes .ready. An empty tree is not a finished firmware
// download, and a marker written here would make the next container mount
// that empty tree read-only before fwprep can unpack it.
//
// A missing marker keeps the compute mount writable. The returned release
// holds the seed lock until this start returns, so two first boots cannot
// download into the same tree. The container writes the marker with a temp
// file plus rename only after firmware download and fwprep both succeed. A
// lock file left by a crashed seed is reclaimed when it is stale and nobody
// still holds it.
func (s *Service) ensureMacOSRootfs() (bool, func(), error) {
	root := s.macosRoot()
	base := filepath.Join(root, "rootfs-base")
	ready := filepath.Join(base, ".ready")
	if macosRootfsMarkerReady(ready) {
		return true, nil, nil
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return false, nil, err
	}
	release, err := acquireMacOSRootfsLock(root)
	if err != nil {
		return false, nil, err
	}
	if macosRootfsMarkerReady(ready) {
		release()
		return true, nil, nil
	}
	return false, release, nil
}

func macosRootfsMarkerReady(ready string) bool {
	info, err := os.Stat(ready)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func acquireMacOSRootfsLock(root string) (func(), error) {
	lockPath := filepath.Join(root, ".rootfs.lock")
	if err := reclaimStaleMacOSRootfsLock(lockPath); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	macosRootfsMu.Lock()
	if err := lockMacOSRootfsFile(lock); err != nil {
		macosRootfsMu.Unlock()
		_ = lock.Close()
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := lock.Truncate(0); err != nil {
		_ = unlockMacOSRootfsFile(lock)
		macosRootfsMu.Unlock()
		_ = lock.Close()
		return nil, err
	}
	if err := writeMacOSLockStamp(lock, now); err != nil {
		_ = unlockMacOSRootfsFile(lock)
		macosRootfsMu.Unlock()
		_ = lock.Close()
		return nil, err
	}
	if err := lock.Sync(); err != nil {
		_ = unlockMacOSRootfsFile(lock)
		macosRootfsMu.Unlock()
		_ = lock.Close()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = unlockMacOSRootfsFile(lock)
			macosRootfsMu.Unlock()
			_ = lock.Close()
		})
	}, nil
}

func writeMacOSLockStamp(lock *os.File, stamp string) error {
	if _, err := lock.Seek(0, 0); err != nil {
		return err
	}
	_, err := lock.WriteString(stamp + "\n")
	return err
}

func reclaimStaleMacOSRootfsLock(lockPath string) error {
	info, err := os.Stat(lockPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if time.Since(info.ModTime()) < macosRootfsLockStale {
		return nil
	}
	probe, err := os.OpenFile(lockPath, os.O_RDWR, 0o644)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer probe.Close()
	held, err := tryLockMacOSRootfsFile(probe)
	if err != nil || !held {
		// A live seed still holds the lock, or this OS cannot probe it.
		// Leave the file alone.
		return err
	}
	defer func() { _ = unlockMacOSRootfsFile(probe) }()
	return os.Remove(lockPath)
}

func macosSpecOf(spec Spec) desktop.MacOSSpec {
	return desktop.MacOSSpec{
		TenantID: spec.TenantID, DesktopUser: spec.UserID,
		Image: spec.Image, Memory: spec.Memory,
	}
}

func macosDesktopOf(r desktop.MacOSResolved, status string) MacOSDesktop {
	return MacOSDesktop{
		TenantID: r.Spec.TenantID, UserID: r.Spec.DesktopUser,
		Container: r.Container, Image: r.Spec.Image, Volume: r.Volume,
		Status: status, Key: r.Key,
	}
}

func macosSessionOf(got MacOSDesktop) Session {
	return Session{
		Container: got.Container, State: got.Status,
		DesktopType: desktop.BotDesktopTypeMacOS,
		Device:      desktop.BotDesktopTypeLabel(desktop.BotDesktopTypeMacOS),
		DeviceName:  desktop.BotDesktopTypeName(desktop.BotDesktopTypeMacOS),
		Display:     "vnc",
		Novnc:       "/v1/desktops/macos/" + got.Container + "/vnc.html?autoconnect=1&resize=scale",
	}
}

// StopMacOS stops the iDroid container and keeps the state volume.
func (s *Service) StopMacOS(ctx context.Context, tenantID, userID string) (MacOSDesktop, error) {
	resolved, err := desktop.NormalizeMacOSSpec(desktop.MacOSSpec{TenantID: tenantID, DesktopUser: userID})
	if err != nil {
		return MacOSDesktop{}, err
	}
	rt := s.macosRuntime()
	_ = rt.Exec(ctx, resolved.Container, MacOSOverlayCleanupArgs(resolved.Key))
	if err := rt.Stop(ctx, resolved.Container); err != nil && !missingObject(err) {
		return MacOSDesktop{}, err
	}
	if err := rt.Remove(ctx, resolved.Container); err != nil && !missingObject(err) {
		return MacOSDesktop{}, err
	}
	return macosDesktopOf(resolved, "stopped"), nil
}

func (s *Service) macosViewState(ctx context.Context, spec Spec) (Session, error) {
	resolved, err := desktop.NormalizeMacOSSpec(macosSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	current, err := s.macosRuntime().Inspect(ctx, resolved.Container)
	if err != nil {
		return Session{State: DesktopUnavailable, DesktopType: desktop.BotDesktopTypeMacOS}, nil
	}
	session := macosSessionOf(macosDesktopOf(resolved, "stopped"))
	if !current.Exists || !current.Running {
		session.State = DesktopAsleep
		session.Novnc = ""
		return session, nil
	}
	session.State = DesktopRunning
	if port, err := s.macosRuntime().Port(ctx, resolved.Container, desktop.MacOSVNCPort+"/tcp"); err == nil && port != "" {
		session.Display = port
	}
	return session, nil
}

// MacOSBash runs one shell command inside the iDroid container.
func (s *Service) MacOSBash(ctx context.Context, tenantID, userID, command string) (string, error) {
	resolved, err := desktop.NormalizeMacOSSpec(desktop.MacOSSpec{TenantID: tenantID, DesktopUser: userID})
	if err != nil {
		return "", err
	}
	command = strings.TrimSpace(command)
	if command == "" || strings.Contains(command, "\x00") {
		return "", fmt.Errorf("%w: command is invalid", ErrInvalid)
	}
	out, err := s.docker(ctx, "exec", resolved.Container, "sh", "-c", command)
	if err != nil {
		return out, err
	}
	return out, nil
}

// MacOSInstall is not an apt path. iDroid software is installed inside the
// guest, not by the Linux host package manager.
func (s *Service) MacOSInstall(context.Context, string, string, []string) (string, error) {
	return "", fmt.Errorf("%w: macos software is installed inside the guest, not by apt", ErrInvalid)
}

// MacOSOverlayApplyArgs mounts the per-user state over the read-only compute
// tree. The compute directory is never the overlay target.
func MacOSOverlayApplyArgs(userKey string) []string {
	if !desktop.ValidDesktopKey(userKey) {
		return []string{"sh", "-c", "echo refusing invalid key >&2; exit 2"}
	}
	base := macosStateDir + "/" + userKey
	lower := macosRootfsBase
	upper := base + "/upper"
	work := base + "/work"
	merge := base + "/merged"
	script := "set -eu; " +
		"case " + shellQuote(lower) + " in /|/opt) echo refusing to overlay rootfs >&2; exit 2;; esac; " +
		"mkdir -p " + shellQuote(upper) + " " + shellQuote(work) + " " + shellQuote(merge) + "; " +
		"mountpoint -q " + shellQuote(merge) + " || mount -t overlay overlay -o lowerdir=" + shellQuote(lower) + ",upperdir=" + shellQuote(upper) + ",workdir=" + shellQuote(work) + " " + shellQuote(merge)
	return []string{"sh", "-c", script}
}

// MacOSOverlayCleanupArgs unmounts this bot's merged tree. The state volume
// is left in place.
func MacOSOverlayCleanupArgs(userKey string) []string {
	if !desktop.ValidDesktopKey(userKey) {
		return []string{"sh", "-c", "exit 0"}
	}
	merge := macosStateDir + "/" + userKey + "/merged"
	// A crashed guest can leave a busy mount. Lazy detach lets the next
	// boot recreate upper/work without stacking a second overlay, then the
	// empty mount point is removed. upper and work stay on the state volume.
	script := "set -eu; " +
		"if mountpoint -q " + shellQuote(merge) + "; then umount " + shellQuote(merge) + " || umount -l " + shellQuote(merge) + "; fi; " +
		"rmdir " + shellQuote(merge) + " 2>/dev/null || true"
	return []string{"sh", "-c", script}
}

// registerMacOSViewRoutes proxies one iDroid container's published viewer.
// The hop is always 127.0.0.1 plus the port Docker assigned. Auth matches
// the other /v1/desktops routes and is checked before any proxy dial.
func registerMacOSViewRoutes(mux *http.ServeMux, svc *Service, authOK func(*http.Request) bool) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		serveMacOSView(w, r, svc, authOK)
	}
	mux.Handle("/v1/desktops/macos/", http.HandlerFunc(handler))
	mux.Handle("/v1/desktops/macos", http.HandlerFunc(handler))
}

func serveMacOSView(w http.ResponseWriter, r *http.Request, svc *Service, authOK func(*http.Request) bool) {
	if authOK == nil || !authOK(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	raw := strings.TrimPrefix(r.URL.Path, "/v1/desktops/macos/")
	container, rest := splitMacOSViewPath(raw)
	bare := raw != "" && !strings.HasSuffix(raw, "/") && rest == ""
	if err := macosContainerName(container); err != nil || strings.Contains(rest, "..") || strings.Contains(rest, `\`) {
		writeErr(w, http.StatusBadRequest, "invalid macos view")
		return
	}
	if svc == nil {
		writeErr(w, http.StatusBadGateway, "macos view unavailable")
		return
	}
	published, err := svc.macosRuntime().Port(r.Context(), container, macosVNCPort+"/tcp")
	if err != nil || strings.TrimSpace(published) == "" {
		if err != nil && missingObject(err) {
			writeErr(w, http.StatusNotFound, "macos container not found")
			return
		}
		writeErr(w, http.StatusBadGateway, "macos view port is not published")
		return
	}
	_, hostPort, err := splitPublished(published)
	if err != nil || !validLoopbackPort(hostPort) {
		writeErr(w, http.StatusBadGateway, "macos view port is not published")
		return
	}
	upstreamHost := net.JoinHostPort("127.0.0.1", hostPort)
	target := &url.URL{Scheme: "http", Host: upstreamHost}
	if rest == "" && bare {
		targetPath := "/v1/desktops/macos/" + container + "/vnc.html"
		if r.URL.RawQuery != "" {
			targetPath += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, targetPath, http.StatusFound)
		return
	}
	if rest == "" {
		rest = "vnc.html"
	}
	proxy := &httputil.ReverseProxy{
		Transport: macosViewTransport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/" + rest
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = upstreamHost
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
			// ReverseProxy drops hop-by-hop Upgrade unless the director
			// copies it. noVNC and the H.264 mux both need that handshake.
			if upgrade := r.Header.Get("Upgrade"); upgrade != "" {
				pr.Out.Header.Set("Upgrade", upgrade)
				pr.Out.Header.Set("Connection", "Upgrade")
			}
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeErr(w, http.StatusBadGateway, "macos view unavailable")
		},
	}
	proxy.ServeHTTP(w, r)
}

var macosViewTransport http.RoundTripper = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	ForceAttemptHTTP2:     false,
	MaxIdleConns:          32,
	IdleConnTimeout:       30 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
}

func splitMacOSViewPath(raw string) (container, rest string) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "/")
	container, rest, _ = strings.Cut(raw, "/")
	return container, strings.TrimPrefix(rest, "/")
}

func macosContainerName(name string) error {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, "maclaw-macos-") {
		return fmt.Errorf("%w: macos container", ErrInvalid)
	}
	if !desktop.ValidDesktopKey(strings.TrimPrefix(name, "maclaw-macos-")) {
		return fmt.Errorf("%w: macos container", ErrInvalid)
	}
	return nil
}

func validLoopbackPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func splitPublished(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, "\n"); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	host, port, ok := strings.Cut(raw, ":")
	if !ok || host == "" || port == "" {
		return "", "", fmt.Errorf("%w: published port %q", ErrDocker, raw)
	}
	return host, port, nil
}

func (s *Service) waitMacOSReady(ctx context.Context, container string) error {
	deadline, cancel := context.WithTimeout(ctx, macosReadyWait)
	defer cancel()
	var last error
	for {
		_, err := s.docker(deadline, "exec", container, "sh", "-c", "test -S /tmp/.X11-unix/X20")
		if err == nil {
			return nil
		}
		last = err
		if errors.Is(deadline.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: macos display not ready: %v", ErrDocker, last)
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("%w: macos display not ready: %v", ErrDocker, last)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
