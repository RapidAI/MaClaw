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
	macosVNCPort     = desktop.MacOSNoVNCPort
	macosReadyWait   = 45 * time.Second
	// macosRootfsLockStale is how long a crashed seed may hold the lock file
	// before another start treats it as abandoned. The file is not deleted
	// while a live locker still holds it.
	macosRootfsLockStale = 30 * time.Minute
)

// macosRootfsLockWait bounds a live seed held by another desktopd.
var macosRootfsLockWait = 2 * time.Minute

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

type dockerMacOSRuntime struct {
	run func(context.Context, ...string) (string, error)
}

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
	ready, releaseSeed, err := s.ensureMacOSRootfs(ctx, resolved.Spec.Image)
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
		_ = rt.Exec(ctx, resolved.Container, MacOSOverlayCleanupArgs(resolved.Key))
		if err := rt.Stop(ctx, resolved.Container); err != nil && !missingObject(err) {
			return MacOSDesktop{}, err
		}
		if err := rt.Remove(ctx, resolved.Container); err != nil && !missingObject(err) {
			return MacOSDesktop{}, err
		}
	}
	resolved.Spec.ComputeRoot = s.macosRoot()
	args, err := desktop.MacOSRunArgs(resolved, "127.0.0.1", ready)
	if err != nil {
		return MacOSDesktop{}, err
	}
	if err := rt.Run(ctx, args); err != nil {
		return MacOSDesktop{}, err
	}
	// maclaw-macos-entry mounts the writable overlay before entrypoint.sh.
	// A second exec after docker run races that mount and can hide launchd.
	return macosDesktopOf(resolved, "running"), nil
}

func (s *Service) ensureMacOS(ctx context.Context, spec Spec) error {
	_, err := s.EnsureMacOS(ctx, s.macosSpecOf(spec))
	return err
}

// openMacOSSession starts the iDroid desktop and returns its noVNC view.
// It never enters the Linux Restore path.
func (s *Service) openMacOSSession(ctx context.Context, spec Spec) (Session, error) {
	got, err := s.EnsureMacOS(ctx, s.macosSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	session := macosSessionOf(got)
	port, err := s.macosRuntime().Port(ctx, got.Container, desktop.MacOSNoVNCPort+"/tcp")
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
	// DESKTOPD_MACOS_ROOT names a host directory. Empty means the host
	// default, which is then mounted read-only at the container path.
	return desktop.MacOSComputeDir
}

// ensureMacOSRootfs reports whether the shared lower layer is already seeded.
// The shared mount is always read-only, so firmware preparation cannot run
// inside the bot container. A missing marker is prepared here, under the
// seed lock, by the upstream fwprep chain. The marker is written only after
// both volume markers and a DeviceTree.*.im4p exist. A lock file left by a
// crashed seed is reclaimed when it is stale and nobody still holds it.
func (s *Service) ensureMacOSRootfs(ctx context.Context, image string) (bool, func(), error) {
	root := s.macosRoot()
	ready := filepath.Join(root, filepath.FromSlash(macosRootfsReady))
	if macosRootfsMarkerReady(ready) {
		return true, nil, nil
	}
	if err := os.MkdirAll(filepath.Dir(ready), 0o755); err != nil {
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
	if strings.TrimSpace(image) == "" {
		image = desktop.MacOSImage
	}
	if err := s.prepareMacOSFirmware(ctx, root, image); err != nil {
		release()
		return false, nil, err
	}
	release()
	return true, nil, nil
}

func macosRootfsMarkerReady(ready string) bool {
	info, err := os.Stat(ready)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// firmwareDockerRun is only a test seam. Production leaves it nil so an
// empty Run and MacOS pair still goes through docker(), which selects
// defaultRun. Tests replace it and restore it; a leftover stub would skip
// docker, and a cleared seam must not.
var (
	firmwareDockerRun Runner
	firmwareDockerMu  sync.Mutex
)

func loadFirmwareDockerRun() Runner {
	firmwareDockerMu.Lock()
	defer firmwareDockerMu.Unlock()
	return firmwareDockerRun
}

func restoreFirmwareDockerRun(run Runner) {
	firmwareDockerMu.Lock()
	firmwareDockerRun = run
	firmwareDockerMu.Unlock()
}

// prepareMacOSFirmware runs the upstream firmware chain once. A local
// *.ipsw already in the firmware directory is installed with -local-ipsw.
// Otherwise fetch-firmware.py writes that directory and fwprep install
// -firmware consumes it directly; do not search for the downloaded ipsw.
// fwprep lives at /usr/local/bin/fwprep inside the image.
// Production leaves both Run and MacOS nil and uses defaultRun (docker).
// Only a nil Service has no runtime; treating the production nil pair as
// unconfigured skips the seed and never writes the ready marker.
func (s *Service) prepareMacOSFirmware(ctx context.Context, root, image string) error {
	if s == nil {
		return fmt.Errorf("%w: macos firmware runtime is not configured", ErrDocker)
	}
	base := filepath.Join(root, "rootfs-base")
	if err := os.MkdirAll(filepath.Join(base, "firmware"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(base, "root"), 0o755); err != nil {
		return err
	}
	// Absolute container paths under the shared mount. Relative names land
	// on the image workdir and can hide entrypoint.sh. The image ENTRYPOINT
	// is left in place; this one-shot prep is the only --entrypoint override.
	firmware := "/opt/idroid-shared/rootfs-base/firmware"
	guest := "/opt/idroid-shared/rootfs-base/root"
	shared := "/opt/idroid-shared/rootfs-base"
	script := macosFirmwarePrepScript(firmware, guest, shared)
	// One parent mount. Nested firmware/root volumes hide files written
	// through the parent and make fetch-firmware.py's output invisible to
	// the install step that follows.
	args := []string{
		"run", "--rm",
		"--platform", desktop.MacOSPlatform,
		"--volume", base+":"+shared,
		"--env", "IDROID_DEVICE=" + desktop.MacOSDevice,
		"--entrypoint", "sh",
		image, "-c", script,
	}
	var err error
	if s.MacOS != nil {
		err = s.MacOS.Run(ctx, args)
	} else if s.Run == nil {
		if run := loadFirmwareDockerRun(); run != nil {
			// Snapshot the test seam so restoring it cannot clear the call.
			_, err = run(ctx, args...)
		} else {
			_, err = s.docker(ctx, args...)
		}
	} else {
		_, err = s.docker(ctx, args...)
	}
	if err != nil {
		return fmt.Errorf("%w: macos firmware prep: %v", ErrDocker, err)
	}
	return macosFirmwareArtifactsReady(root)
}

func macosFirmwarePrepScript(firmware, guest, shared string) string {
	ready := shared + "/.ready"
	return "set -eu; " +
		"tmp=" + shellQuote(ready) + ".tmp.$$; " +
		"trap 'rm -f \"$tmp\"' EXIT; " +
		"fw=/usr/local/bin/fwprep; ik=/usr/local/bin/ikernel; " +
		"fetch=/opt/idroid/docker/fetch-firmware.py; " +
		"test -x \"$fw\"; test -x \"$ik\"; test -f \"$fetch\"; " +
		"test -d /opt/idroid/docker; test ! -d /opt/idroid/docker/rootfs-base; " +
		"mkdir -p " + shellQuote(firmware) + " " + shellQuote(guest) + " " + shellQuote(shared) + "; " +
		"ipsw=$(find " + shellQuote(firmware) + " -maxdepth 1 -type f -name '*.ipsw' | head -n 1 || true); " +
		"if [ -n \"$ipsw\" ]; then " +
		"\"$fw\" install -local-ipsw -firmware " + shellQuote(firmware) + " -root " + shellQuote(guest) + " -ikernel \"$ik\" -device \"$IDROID_DEVICE\" < \"$ipsw\"; " +
		"else " +
		"python3 \"$fetch\" --device \"$IDROID_DEVICE\" --out " + shellQuote(firmware) + "; " +
		"\"$fw\" install -firmware " + shellQuote(firmware) + " -root " + shellQuote(guest) + " -ikernel \"$ik\" -device \"$IDROID_DEVICE\"; " +
		"fi; " +
		"test -f " + shellQuote(guest+"/.system-volume") + "; " +
		"test -f " + shellQuote(guest+"/private/var/.data-volume") + "; " +
		"test -d " + shellQuote(guest+"/System") + "; " +
		"tree=$(find " + shellQuote(firmware) + " -maxdepth 1 -type f -name 'DeviceTree.*.im4p' -size +0c | head -n 1); " +
		"test -n \"$tree\"; " +
		"test -s \"$tree\"; " +
		"cp -f \"$tree\" " + shellQuote(firmware) + "/; " +
		"printf '%s\n' \"$(date -u +%Y-%m-%dT%H:%M:%S.%NZ)\" > \"$tmp\"; " +
		"sync \"$tmp\"; " +
		"mv -f \"$tmp\" " + shellQuote(ready)
}

func macosFirmwareArtifactsReady(root string) error {
	base := filepath.Join(root, "rootfs-base")
	guest := filepath.Join(base, "root")
	for _, rel := range []string{
		filepath.Join(guest, ".system-volume"),
		filepath.Join(guest, "private", "var", ".data-volume"),
	} {
		info, err := os.Stat(rel)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: firmware prep missing volume marker %s", ErrDocker, rel)
		}
	}
	system, err := os.Stat(filepath.Join(guest, "System"))
	if err != nil || !system.IsDir() {
		return fmt.Errorf("%w: firmware prep missing System directory", ErrDocker)
	}
	firmware, err := filepath.Glob(filepath.Join(base, "firmware", "DeviceTree.*.im4p"))
	if err != nil || len(firmware) == 0 {
		return fmt.Errorf("%w: firmware prep missing DeviceTree", ErrDocker)
	}
	readyTree := false
	for _, path := range firmware {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			readyTree = true
			break
		}
	}
	if !readyTree {
		return fmt.Errorf("%w: firmware prep missing DeviceTree", ErrDocker)
	}
	ready := filepath.Join(base, ".ready")
	info, err := os.Stat(ready)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%w: firmware prep missing ready marker", ErrDocker)
	}
	return nil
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
	if err := waitMacOSRootfsFileLock(lock, macosRootfsLockWait); err != nil {
		_ = lock.Close()
		return nil, err
	}
	macosRootfsMu.Lock()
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

func waitMacOSRootfsFileLock(lock *os.File, budget time.Duration) error {
	if budget <= 0 {
		budget = time.Second
	}
	deadline := time.Now().Add(budget)
	for {
		held, err := tryLockMacOSRootfsFile(lock)
		if err != nil {
			return err
		}
		if held {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: shared rootfs lock timed out after %s", ErrDocker, budget)
		}
		time.Sleep(50 * time.Millisecond)
	}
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

func (s *Service) macosSpecOf(spec Spec) desktop.MacOSSpec {
	return desktop.MacOSSpec{
		TenantID: spec.TenantID, DesktopUser: spec.UserID,
		Image: spec.Image, Memory: spec.Memory,
		ComputeRoot: s.macosRoot(),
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
	resolved, err := desktop.NormalizeMacOSSpec(s.macosSpecOf(spec))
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
	if port, err := s.macosRuntime().Port(ctx, resolved.Container, desktop.MacOSNoVNCPort+"/tcp"); err == nil && port != "" {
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

// MacOSOverlayApplyArgs builds one bot overlay on the shared lower layer.
// EnsureMacOS does not run it after docker run; maclaw-macos-entry mounts
// before entrypoint.sh. Tests and manual recovery still use this script.
// lowerdir is only the shared root, never the merge point itself.
func MacOSOverlayApplyArgs(userKey string) []string {
	if !desktop.ValidDesktopKey(userKey) {
		return []string{"sh", "-c", "echo refusing invalid key >&2; exit 2"}
	}
	data := macosStateDir + "/" + userKey
	lower := desktop.MacOSSharedDir + "/rootfs-base/root"
	guest := data + "/mac/root"
	upper := data + "/overlay/upper"
	work := data + "/overlay/work"
	firmwareDir := data + "/mac/firmware"
	merge := guest
	opts := "lowerdir=" + shellQuote(lower) + ",upperdir=" + shellQuote(upper) + ",workdir=" + shellQuote(work)
	script := "set -eu; " +
		"case " + shellQuote(merge) + " in /|/opt|/opt/idroid|/opt/idroid-shared|" + shellQuote(lower) + ") echo refusing to overlay image runtime >&2; exit 2;; esac; " +
		"test -d " + shellQuote(lower) + "; " +
		"tree=$(find " + shellQuote(desktop.MacOSSharedDir+"/rootfs-base/firmware") + " -maxdepth 1 -type f -name 'DeviceTree.*.im4p' -size +0c | head -n 1); " +
		"test -n \"$tree\"; " +
		"test -s \"$tree\"; " +
		"mkdir -p " + shellQuote(firmwareDir) + " " + shellQuote(guest) + " " + shellQuote(upper) + "; " +
		"cp -f \"$tree\" " + shellQuote(firmwareDir) + "/; " +
		"reuse=0; " +
		"if mountpoint -q " + shellQuote(merge) + "; then " +
		"src=$(findmnt -n -o FSTYPE,SOURCE,OPTIONS --target " + shellQuote(merge) + " || true); " +
		"case \"$src\" in overlay*'" + opts + "'*) reuse=1;; *) umount " + shellQuote(merge) + " || umount -l " + shellQuote(merge) + ";; esac; " +
		"fi; " +
		"if [ \"$reuse\" -eq 0 ]; then rm -rf " + shellQuote(work) + "; mkdir -p " + shellQuote(work) + "; " +
		"mount -t overlay overlay -o " + opts + " " + shellQuote(merge) + "; fi; " +
		"if touch " + shellQuote(lower) + "/.maclaw-lower-write-probe 2>/dev/null; then echo lowerdir is writable >&2; exit 3; fi"
	return []string{"sh", "-c", script}
}

// MacOSOverlayCleanupArgs unmounts this bot's merged tree. The state volume
// is left in place.
func MacOSOverlayCleanupArgs(userKey string) []string {
	if !desktop.ValidDesktopKey(userKey) {
		return []string{"sh", "-c", "exit 0"}
	}
	merge := macosStateDir + "/" + userKey + "/mac/root"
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
		// iDroid publishes noVNC, not an X11 socket. A restart can move the
		// host port, so readiness is the container-local listener, never a
		// cached published port.
		_, err := s.docker(deadline, "exec", container, "sh", "-c", "ss -ltn | grep -Eq '(^|[[:space:]])(\\*|0\\.0\\.0\\.0|\\[::\\]|127\\.0\\.0\\.1|\\[::1\\]):6080([[:space:]]|$)'")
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
