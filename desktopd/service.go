// Package desktopd is the Docker desktop service. Its source lives in this
// directory so the service can be built and deployed on its own host.
// Shared desktop identity and resource rules come from corelib/desktop.
// Hub calls this process over HTTP and does not run Docker itself.
package desktopd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/pion/webrtc/v4"
)

const (
	DefaultImage   = desktop.DefaultImage
	DefaultMemory  = desktop.DefaultMemory
	DefaultCPUs    = desktop.DefaultCPUs
	DefaultShmSize = desktop.DefaultShmSize
)

var (
	ErrInvalid = desktop.ErrInvalid
	ErrDocker  = errors.New("docker request failed")
)

// Runner executes docker arguments. Tests replace it.
type Runner func(ctx context.Context, args ...string) (string, error)

// CommandRunner runs docker with an optional stdin. A non-zero exit from the
// program inside the container is an exit code with a nil error. Err is set
// only when docker itself cannot run the command.
type CommandRunner func(ctx context.Context, stdin io.Reader, args ...string) (output string, exitCode int, err error)

// Service runs one Docker host. userGates are per-user RWMutex gates: the
// exclusive side keeps a user's stop from overlapping the next start (the
// stop writes the website login, and a start in the middle would open a
// second browser), while the shared side lets concurrent screenshot, click,
// read, and status execs run without queueing behind each other. installGates
// separately serialize each user's complete apt/dpkg sequence.
type Service struct {
	// botOwners: see stopOwnerOnlyWhileBotsBusy.
	botOwners sync.Map
	botShare  botShare
	// redroidDisplays is the device class and rotation each Android bot last
	// opened or rotated to. screen_info reads it; a rotation writes it.
	redroidMu       sync.Mutex
	redroidDisplays map[string]redroidDisplay
	// redroidRefreshMu serializes panel-triggered proxy refreshes: concurrent
	// saves coalesce into at most one extra pass instead of stacking adb
	// goroutines. redroidRefreshPending marks a save that arrived mid-pass.
	redroidRefreshMu      sync.Mutex
	redroidRefreshPending bool
	Run                   Runner
	// Windows replaces docker for PocketNT lifecycle tests. Nil uses Run.
	Windows WindowsRuntime
	// MacOS is the iDroid runtime. Nil uses docker, the same way Windows does.
	MacOS MacOSRuntime
	// MacOSRoot is the host path mounted read-only at /opt/idroid-shared.
	// Empty uses that path. It must not cover the image runtime at /opt/idroid.
	MacOSRoot string
	// PocketNT replaces the GitHub release client in tests. Nil uses the
	// official everettjf/PocketNT latest release.
	PocketNT PocketNTFetcher
	// PocketNTRoot is the shared lower layer. Empty is /opt/pocketnt.
	PocketNTRoot string
	// PocketNTSmoke replaces the version smoke test. Nil runs the bundled
	// binary with --help, then cmd.exe /c ver inside that tree.
	PocketNTSmoke    func(ctx context.Context, root, version string) error
	pocketNTUpdateMu sync.Mutex
	// redroidGPU replaces host GPU detection for a new redroid container.
	// Nil reads this host. Tests inject a node so creation does not depend
	// on a real DRM device.
	redroidGPU *redroidGPUProbe
	// RunHost runs a host binary such as adb. Nil uses defaultRunBinary.
	// It is not Run: redroid adb must not be recorded as a docker argv, and
	// Linux desktop tests that stub Run must not see adb.
	RunHost Runner
	// RunHostBytes runs a host binary and returns stdout only. Nil uses
	// defaultRunBinaryBytes. Screencap must use this: RunHost is text, and
	// defaultRunBinary merges stderr then TrimSpace, which corrupts a PNG.
	RunHostBytes func(ctx context.Context, args ...string) ([]byte, string, error)
	// RunHostStream starts a host process that reads on stdin and writes
	// on stdout. The H.264 encoder uses it: the device's raw frames go
	// in and the encoded access units come out. Nil uses the real
	// process.
	RunHostStream HostStreamRunner
	// adbSerialMu guards adbSerials. One gate per adb serial keeps a GUI
	// screencap from overlapping a Computer Use screencap on that device.
	adbSerialMu sync.Mutex
	adbSerials  map[string]*adbSerialGate
	// redroidFrames holds the newest picture of each redroid display a
	// viewer asked for. The frame route serves this cached picture and
	// refreshes it behind the request, so a poll does not wait for a
	// screencap that costs more than the poll interval.
	redroidFrameMu sync.Mutex
	redroidFrames  map[string]*redroidFrameStore
	// redroidH264 holds the live H.264 encoder of every display a viewer
	// is watching. One encoder is shared by every viewer of that display,
	// so a second person does not start a second capture loop.
	redroidH264Mu sync.Mutex
	redroidH264   map[string]*redroidH264Encoder
	// h264Key derives the per display stream credential. It is the
	// desktopd key and it never leaves this process.
	h264Key string
	// RedroidFrameGap is the rest between two captures of a screen that is
	// changing. Zero (the default) photographs the device as fast as a
	// screencap allows; a positive value keeps a rest, which trades the
	// frame rate for the device's CPU.
	RedroidFrameGap time.Duration
	// FDroidCacheDir holds the verified official F-Droid APK. Empty uses
	// "data". The APK is never committed; a cache hit is hashed again.
	FDroidCacheDir string
	// FDroidHTTP replaces the official APK GET in tests. Nil uses the
	// package client, which refuses redirects off f-droid.org.
	FDroidHTTP func(ctx context.Context, url string) (*http.Response, error)
	// fdroidHook replaces the background install in tests. Nil starts
	// connectRedroidFDroid after OpenSession returns. Production must
	// leave it nil: the SHA256 gate and official URL stay in that path.
	fdroidHook func(adbPort int)
	// fdroidInstalling is the set of adb ports with an install in flight.
	// A second open of the same port does not start another download.
	fdroidMu         sync.Mutex
	fdroidInstalling map[int]struct{}
	// BrowserCacheDir holds the verified browser APK. Empty uses "data".
	// The APK is never committed; a cache hit is hashed again.
	BrowserCacheDir string
	// BrowserHTTP replaces the pinned APK GET in tests. Nil uses the
	// package client, which refuses redirects off f-droid.org.
	BrowserHTTP func(ctx context.Context, url string) (*http.Response, error)
	// browserHook replaces the background install in tests. Nil starts
	// connectRedroidBrowser after OpenSession returns. Production must
	// leave it nil: the SHA256 gate and official URL stay in that path.
	browserHook func(adbPort int)
	// browserInstalling is the set of adb ports with an install in flight.
	// A second open of the same port does not start another download.
	browserMu         sync.Mutex
	browserInstalling map[int]struct{}
	// ADBKeyboardCacheDir holds the verified ADBKeyBoard APK. Empty uses
	// "data". The APK is never committed; a cache hit is hashed again.
	ADBKeyboardCacheDir string
	// ADBKeyboardHTTP replaces the pinned APK GET in tests. Nil uses the
	// package client, which refuses redirects off f-droid.org.
	ADBKeyboardHTTP func(ctx context.Context, url string) (*http.Response, error)
	// adbKeyboardHook replaces the background install in tests. Nil starts
	// connectRedroidADBKeyboard after OpenSession returns. Production must
	// leave it nil: the SHA256 gate and official URL stay in that path.
	adbKeyboardHook func(adbPort int)
	// adbKeyboardInstalling is the set of adb ports with an IME install in
	// flight. adbKeyboardReady marks the ports whose IME is known to be the
	// current input method, which is what a text broadcast needs.
	adbKeyboardMu         sync.Mutex
	adbKeyboardInstalling map[int]struct{}
	adbKeyboardReady      map[int]time.Time
	// adbKeyboardAbsent marks the ports whose IME package is known to be
	// missing. The install runs in the background; without this answer the
	// keystroke path would probe the device for every character while it
	// waits for a download that cannot finish in that time.
	adbKeyboardAbsent map[int]time.Time
	// apkHTTPMu guards apkHTTP. The pinned APK downloads share one client,
	// rebuilt only when the egress upstream changes.
	apkHTTPMu       sync.Mutex
	apkHTTP         *http.Client
	apkHTTPUpstream string
	RunCommand      CommandRunner
	AdvertiseHost   string
	// IsolationManageHostFiles lets desktopd install its /etc modules-load.d
	// and sysctl.d drop-ins and run the reconciler's kernel baseline
	// (modprobe/sysctl repair). main.go sets it for the real service; tests
	// keep it false unless they point isolationEtcDir at a temp dir.
	IsolationManageHostFiles bool
	// MRDPLeases owns the host-side authoritative MRDP/2 lease state backed by
	// SQLite. When nil, a process-default in-memory coordinator is used.
	MRDPLeases *MRDPLeaseCoordinator
	// MRDPPool caches keep-alive clients for running containers (never wakes stopped ones).
	MRDPPool *MRDPPool
	// MRDPLeaseSyncFunc optionally receives authoritative lease updates to push
	// to a running container's maclaw-rdpd daemon.
	MRDPLeaseSyncFunc func(ctx context.Context, rec mrdp.LeaseRecord)
	// MRDPWebRTC terminates all WebRTC sessions on a single host UDP port.
	MRDPWebRTC *MRDPWebRTCGateway
	// MRDPWebRTCOnChannel optionally overrides the default DataChannel handler
	// invoked by POST /v1/mrdp/webrtc/offer.
	MRDPWebRTCOnChannel func(sessionID, label string, dc *webrtc.DataChannel)
	// RedroidUsernsHost forces --userns=host for new redroid containers
	// during a phase-3 userns-remap window. dockerd's daemon.json
	// userns-remap value is also detected automatically; this switch lets
	// the migration run before dockerd is restarted. Set from
	// DESKTOPD_REDROID_USERNS_HOST=on.
	RedroidUsernsHost bool
	// daemonJSONPath overrides /etc/docker/daemon.json in tests.
	daemonJSONPath string
	// PublishBind is the host address docker uses for the CDP and noVNC
	// ports. Empty means 127.0.0.1. Production sets it from
	// DESKTOPD_PUBLISH_BIND. It is not a recreate reason: a container that
	// already published on every interface stays that way until something
	// else replaces it. The tunnel still dials this address, and an old
	// 0.0.0.0 publish accepts that dial.
	PublishBind string
	// PublicURL is the base of the CDP and noVNC tunnel. Empty means
	// https:// plus AdvertiseHost. The gate token stays in the URL userinfo.
	PublicURL string
	// publishedPorts caches "userKey/containerPort" -> host port. OpenSession
	// fills it. The tunnel reads it and, on a miss, asks docker port again.
	// A new docker run drops the entry. The dial address is PublishBind, not
	// the address docker prints and not anything from the request path.
	publishedPorts sync.Map
	// DesktopProxyURL is injected into desktop containers as HTTP(S)_PROXY so
	// the browser and other tools egress through the forward proxy (see
	// forwardproxy.go). Empty keeps desktops on the default route. It is also
	// recorded on the container as maclaw.desktop-proxy: changing it recreates
	// the desktop so the new value takes effect. Egress, when set, supplies
	// the effective value per creation (the panel's file-backed config).
	DesktopProxyURL string
	Egress          *EgressSource
	// ProxyModes holds each desktop's egress mode (proxy/direct/smart), read
	// by the bridge listener per connection. nil disables per-user modes.
	ProxyModes *ProxyModeStore
	// Intranet marks a desktopd the user installed from the GUI. It has no
	// public name; published tunnel URLs use the hub link's loopback origin.
	Intranet bool
	// HubLink is this desktopd's own tunnel to Hub (self-registered intranet
	// desktops). nil leaves /v1/hub/link unregistered.
	HubLink *HubLink
	// ImageSources maps a local image name to the registry ref it is pulled
	// from when missing (image_source.go); ImagePullTimeout bounds that pull.
	ImageSources     map[string]string
	ImagePullTimeout time.Duration
	// pulls tracks in-flight registry pulls by image: concurrent desktop
	// requests join one pull and a failed registry is not re-hit on every
	// request (imagePullRetryAfter backoff, see image_source.go).
	pulls          imagePulls
	userGates      sync.Map
	fileGates      sync.Map // per-file locks under the shared user gate (withUserFile)
	installGates   sync.Map
	workspaceGates sync.Map
	// activity counts apt and bash still inside this process. Sleep and the
	// historical reaper both leave that user running.
	activity sync.Map
	// workspaceUse: last bash or file call per workspace container (workspace.go).
	workspaceUse sync.Map
	// wakes counts Ensure calls that have announced themselves and not yet
	// finished. The count is taken before the user lock: sleep holds that
	// lock from flush through stop, so the announcement has to be visible
	// while Ensure is still waiting.
	wakes sync.Map
	// flights collapses concurrent wakes. One Ensure runs per user. One
	// OpenSession runs per screen. Waiters take that result. A second screen
	// waits out the user's lock, then restores itself, and does not remove
	// the container.
	flights  map[string]*flightCall
	flightMu sync.Mutex
	// ComputerDir is the host root for computers/<tenant>/<userkey>/meta.json.
	// Empty skips the record, which is what tests do. Production sets it from
	// DESKTOPD_COMPUTER_DIR or DefaultComputerDir. The file has no gate token.
	// Writing it does not add a volume and does not recreate a container.
	ComputerDir string
	metaMu      sync.Mutex
	// Stage2Sleep is the stage-2 idle stop. Off by default: containers keep
	// running. On: after about five minutes, flush, sync the four volumes to
	// one generation, then docker stop. A failed sync does not stop. An
	// Ensure that arrives after flush abandons the sleep and leaves the
	// container running.
	Stage2Sleep bool
	// ToolWorkspace runs bash and file calls in a headless per-user
	// workspace while the desktop is stopped (workspace.go). Off keeps the
	// old path: those calls start the desktop. cmd/desktopd turns it on
	// unless DESKTOPD_TOOL_WORKSPACE=off.
	ToolWorkspace bool
	// EnforceWakeReason requires bot-desktop or human-wake before docker
	// start/create. cmd/desktopd turns it on. Hand-built tests leave it off
	// so old fixtures still start; wake_reason_test turns it on.
	EnforceWakeReason bool
	// WorkspaceMaxIdle is how long a headless workspace may sit unused.
	// Zero means WorkspaceIdleDefault. It is independent of the desktop
	// reaper timeout so a 20m desktop sleep does not stop the workspace.
	WorkspaceMaxIdle time.Duration
	// VolumeRoot overrides Docker volume mountpoint resolution in tests so
	// Volume-Direct FS can run on any OS without a real /var/lib/docker.
	VolumeRoot     string
	volumeMounts   sync.Map
	volumeDirtyGen sync.Map
	lastSyncedGen  sync.Map
	// VolumeSync copies the four private volumes. Nil means object storage is
	// not configured, and stage 2 must not docker stop. The bucket, account,
	// and region are not chosen here. The syncer must not log a token.
	VolumeSync func(ctx context.Context, meta SleepMeta, mounts []desktop.Mount) (VolumeSyncResult, error)
	// Now is the warm-start clock. Tests set it. Production uses time.Now.
	Now func() time.Time
	// Machines is the runtime seam. Nil uses DockerRuntime, which wraps
	// today's create, start, stop, and exec. Tests set it. Production leaves
	// it nil. The HTTP routes do not change.
	Machines Runtime
	// UserIsolation is DESKTOPD_USER_ISOLATION=on. Tests set the bool.
	// Production reads the env once. Off keeps today's bridge and argv,
	// except a container still on maclaw-desktops is recreated back.
	UserIsolation bool

	// egressProxy is the host's forward proxy. A bot that shares its
	// owner's container is given a proxy entry of its own on that proxy
	// (see botproxy.go).
	egressMu    sync.Mutex
	egressProxy *ForwardProxy
	// botProxies are the proxy entries of the bots of this host, keyed by
	// the bot's desktop user.
	botProxyMu sync.Mutex
	botProxies map[string]*botProxyEntry

	isolationMu             sync.Mutex
	isolationPending        map[string]struct{}
	isolationPendingDetail  map[string]string
	isolationRollback       map[string]struct{}
	isolationGatewayLinux   string
	isolationGatewayRedroid string
	isolationProxy          *ForwardProxy
	isolationLegacyAddr     string
	isolationLegacyOpen     bool
	isolationRuleSum        string
	isolationARP            string
	isolationIPTables       string
	isolationListenPort     string
	// isolationSweepActive is true while a background sweep is running.
	// isolationSweepDone is closed when that sweep finishes; WaitIsolationSweep
	// waits on it (tests and shutdown).
	isolationSweepActive bool
	isolationSweepDone   chan struct{}
	// isolationPreseedUncertain keeps the legacy listener open when the
	// docker ps prefill failed, so a failed listing cannot close it early.
	isolationPreseedUncertain bool
	// isolationVethSig is the last logged veth|ip|mac. A repeat lock with
	// the same signature does not log again.
	isolationVethSig map[string]string
	// isolationVethLocked is the signature of the last fully applied veth
	// lock. An unchanged signature skips the redroid link/fdb commands.
	isolationVethLocked map[string]string
	// isolationVethMu serializes veth rule installation against stale-rule
	// pruning so a freshly installed rule cannot be pruned for a veth that
	// appeared between the prune snapshot and its listing.
	isolationVethMu sync.Mutex
	// isolationLegacyMu serializes the legacy listener open/close decision.
	// Without it two concurrent callers with opposite snapshots could let
	// the stale zero drop the socket a newer pending entry needs.
	isolationLegacyMu sync.Mutex
	// isolationRetryNext is the earliest next pending retry per container.
	// isolationRetryAttempt backs off a failing container up to five minutes.
	// isolationRetryActive makes the retry single-flight.
	isolationRetryNext    map[string]time.Time
	isolationRetryAttempt map[string]int
	isolationRetryActive  bool
	// isolationEtcDir overrides /etc for tests. Empty means /etc on Linux
	// and no boot-file writes on other platforms.
	isolationEtcDir string
	// isolationModuleLoaded and isolationSysctlRead override the host
	// module and /proc/sys reads in tests.
	isolationModuleLoaded func(string) bool
	isolationSysctlRead   func(string) (string, bool)
	// isolationBaselineErr and isolationNftChainErr are the last logged
	// host-maintenance problems so a failing modprobe, sysctl, or nft
	// table/chain repair does not log every 20s.
	isolationBaselineErr string
	isolationNftChainErr string
}

// SetEgressProxy hands the host's forward proxy to the service, so a bot
// can be given a proxy entry of its own.
func (s *Service) SetEgressProxy(p *ForwardProxy) {
	if s == nil {
		return
	}
	s.egressMu.Lock()
	s.egressProxy = p
	s.egressMu.Unlock()
	// The entries of the bots of this host are opened again: their
	// browsers hold the URL of their entry.
	s.restoreBotProxies(context.Background())
}

// hostEgressProxy is the host's forward proxy, nil when this host has
// none.
func (s *Service) hostEgressProxy() *ForwardProxy {
	if s == nil {
		return nil
	}
	s.egressMu.Lock()
	defer s.egressMu.Unlock()
	return s.egressProxy
}

// configuredDesktopProxy is the URL the operator configured: the panel's
// egress file when it is the source, otherwise DESKTOPD_DESKTOP_PROXY_URL.
// It is not rewritten onto a bridge gateway.
func (s *Service) configuredDesktopProxy() string {
	if s != nil && s.Egress != nil {
		if cfg, fromPanel, err := s.Egress.Get(); err == nil && fromPanel {
			return cfg.DesktopProxyURL
		}
	}
	if s == nil {
		return ""
	}
	return s.DesktopProxyURL
}

// desktopProxy is the URL the next Linux desktop or workspace receives.
// With isolation on and a known desktops-bridge gateway, the host is that
// gateway and the scheme and port stay. An empty configured URL stays empty.
func (s *Service) desktopProxy() string {
	base := s.configuredDesktopProxy()
	if s == nil || !s.userIsolation() || strings.TrimSpace(base) == "" {
		return base
	}
	gw, _ := s.isolationGateways()
	rewritten, err := IsolationProxyURL(base, gw)
	if err != nil || rewritten == "" {
		return base
	}
	return rewritten
}

// redroidProxyURL is the URL written into Android. Flag off uses the same
// URL as the Linux desktop. Flag on uses the redroid-bridge gateway.
func (s *Service) redroidProxyURL() string {
	if s == nil || !s.userIsolation() {
		return s.desktopProxy()
	}
	base := s.configuredDesktopProxy()
	if strings.TrimSpace(base) == "" {
		return ""
	}
	_, gw := s.isolationGateways()
	rewritten, err := IsolationProxyURL(base, gw)
	if err != nil || rewritten == "" {
		return s.desktopProxy()
	}
	return rewritten
}

// Spec is the desktop Hub asks this service to create for one user.
type Spec struct {
	TenantID string
	UserID   string
	// BotID is set for an isolated bot's display. UserID is then the owner:
	// the container is the owner's, only the X display is the bot's.
	BotID   string
	Image   string
	Memory  string
	CPUs    string
	ShmSize string
	// DesktopType is empty for the Linux remote desktop. android_tablet and
	// android_phone name a per-bot redroid container. They never share the
	// owner's Linux container or its :20 / 6080 / 19020 ports. windows names
	// a PocketNT container and never shares those ports either.
	DesktopType string
	// Orientation is the requested redroid rotation. Empty is the device's
	// natural orientation. Linux sessions ignore it.
	Orientation string
	// WakeReason must be bot-desktop or human-wake whenever this call would
	// docker start or create the GUI container. Empty leaves a stopped
	// desktop asleep (Ensure no-ops when already running).
	WakeReason string
	// sweepRunningRecreate is set only by the running-container sweep, and
	// only after inspect shows the container is already running. It has no
	// json tag. createUnlocked skips the wake gate for the recreate and the
	// replacement run in that same call. create-start does not read it.
	sweepRunningRecreate bool
}

// Desktop is one user's container on this Docker host.
type Desktop struct {
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	Container string `json:"container"`
	Image     string `json:"image"`
	Memory    string `json:"memory"`
	CPUs      string `json:"cpus"`
	ShmSize   string `json:"shm_size"`
	Status    string `json:"status"`
}

func (s *Service) Create(ctx context.Context, spec Spec) (Desktop, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Desktop{}, err
	}
	var out Desktop
	err = s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
		var createErr error
		out, createErr = s.createUnlocked(ctx, spec)
		return createErr
	})
	return out, err
}

func (s *Service) createUnlocked(ctx context.Context, spec Spec) (Desktop, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Desktop{}, err
	}
	// Every create/update path keeps the CPU floor (no-op when the spec was
	// already sized by shareSpec, which is never below it).
	spec.CPUs = sharedCPUs(spec.CPUs, 1, runtime.NumCPU())
	// spec.Image stays the requested image (for example maclaw-gui:2) for the
	// whole call. The image docker actually runs may be this user's private
	// state image; that is resolved last and only used for docker run.
	name := containerName(spec.TenantID, spec.UserID)
	current, err := s.inspect(ctx, name)
	if err != nil {
		return Desktop{}, err
	}
	// Captured before rm clears Exists. A sweep may replace a container
	// that is already running. A stopped container still needs a wake
	// reason, including when the bit was set by mistake. create-start
	// below does not read the bit.
	runningRecreate := spec.sweepRunningRecreate && current.Running
	// Set only after rm. A wake that replaces a stopped desktop releases
	// the old address too, and so does a run that fails after the rm.
	// A first create does not.
	removed := false
	defer func() {
		if removed {
			s.refreshIsolationProxyModes(ctx)
		}
	}()
	if reason := s.recreateReason(current, spec); reason != "" {
		if !runningRecreate {
			if err := s.requireWakeToStart(spec, "create-recreate"); err != nil {
				return Desktop{}, err
			}
		}
		// The requested image must exist before anything is torn down: a
		// missing or unpullable image has to leave the old desktop in place.
		if err := s.installImage(ctx, spec.Image); err != nil {
			return Desktop{}, err
		}
		log.Printf("desktopd: recreating %s (%s); private volumes are kept", name, reason)
		// The profile volume survives the new container, but only after Chromium
		// has written the website login. rm -f would otherwise kill it first.
		writeCtx, cancelWrite := loginWriteContext(ctx)
		s.flushBrowser(writeCtx, name, spec.TenantID, spec.UserID)
		// rm -f kills the container at once. Stop first so pid 1 can finish
		// writing the website login into this user's profile. The stop
		// itself returns the bridge address to IPAM, before the commit
		// and the rm below, so the proxy map is reloaded there too.
		_ = s.stopContainer(writeCtx, name)
		cancelWrite()
		// The committed layer is labelled with the image the OLD container came
		// from. When the requested image changed, resolveImage below sees the
		// mismatch and sets this layer aside instead of running it.
		if err := s.keepUserLayer(ctx, name, spec, containerImage(current)); err != nil {
			return Desktop{}, err
		}
		if !privateMountsReady(current.Mounts, spec) {
			if err := s.migrateLiveFiles(ctx, name, spec); err != nil {
				return Desktop{}, err
			}
		}
		if err := s.removeRuntimeContainer(ctx, name); err != nil {
			return Desktop{}, err
		}
		current.Exists = false
		removed = true
		// Drop the freed address before resolve and run. The deferred
		// reload records whatever replaced it.
		s.refreshIsolationProxyModes(ctx)
	}
	image, err := s.resolveImage(ctx, spec)
	if err != nil {
		return Desktop{}, err
	}
	if !current.Exists {
		if !runningRecreate {
			if err := s.requireWakeToStart(spec, "create-run"); err != nil {
				return Desktop{}, err
			}
		}
		if err := s.runContainer(ctx, name, spec, image); err != nil {
			return Desktop{}, err
		}
		if image != spec.Image {
			s.refreshSupervisor(ctx, name, spec.Image)
		}
	} else {
		if _, err := s.docker(ctx, "update", "--memory", spec.Memory, "--cpus", spec.CPUs, name); err != nil {
			return Desktop{}, err
		}
		started := false
		if !current.Running {
			if err := s.requireWakeToStart(spec, "create-start"); err != nil {
				return Desktop{}, err
			}
			if _, err := s.docker(ctx, "start", name); err != nil {
				return Desktop{}, err
			}
			started = true
		}
		if s.userIsolation() && (started || s.isolationContains(name)) {
			s.ensureLinuxIsolationLocked(ctx, name, current.Networks, "desktopd:")
		}
	}
	running := spec
	running.Image = image
	s.markComputerRunning(spec)
	return desktopOf(running, name, "running"), nil
}

// desktopProxyLabel records the egress proxy URL a container was created
// with, so changing DESKTOPD_DESKTOP_PROXY_URL recreates the desktop.
const desktopProxyLabel = "maclaw.desktop-proxy"

// desktopProxyNoProxy keeps container-local traffic off the egress proxy.
// The browser additionally bypasses loopback targets on its own.
const desktopProxyNoProxy = "localhost,127.0.0.1,::1"

// containerState is what desktopd reads back from an existing desktop.
type containerState struct {
	Exists  bool
	Running bool
	Shm     string
	Mounts  string
	// Image is the maclaw.image label: the requested image this container was
	// created for. Containers created before the label existed leave it empty.
	Image string
	// ConfigImage is the image name docker run was given. For those older
	// containers it is the legacy image or this user's state image.
	ConfigImage string
	// DesktopProxy is the maclaw.desktop-proxy label: the egress proxy URL
	// this container was created with ("" before the label existed).
	DesktopProxy string
	// Networks are the Docker network names. Empty means the inspect
	// predated the field. Flag off, that is not a recreate reason.
	Networks []string
}

// containerImage is the requested image an existing container belongs to.
func containerImage(c containerState) string {
	if image := labelValue(c.Image); image != "" {
		return image
	}
	// No label: created by a desktopd that only knew the legacy image. It ran
	// either that image directly or this user's state image committed from it.
	configImage := labelValue(c.ConfigImage)
	if configImage == "" || isStateImage(configImage) {
		return desktop.LegacyImage
	}
	return configImage
}

// recreateReason decides whether an existing container must be replaced.
// Replacing keeps every private volume (/desktops, /home/desktop, /opt,
// /usr/local) and commits the container layer first; see createUnlocked.
// An empty reason means the container is reused as is.
//
// The image check compares requested image names, not image IDs. Rebuilding
// maclaw-gui:2 in place (for example a deploy that only refreshes the
// supervisor, which remote_deploy.sh also copies into running containers)
// must not restart every desktop and drop the user's installed packages.
// Moving users onto a new image is done by changing the tag.
//
// The desktop proxy label is compared against the service's configured URL:
// enabling, changing or disabling the egress proxy recreates each desktop the
// next time it is opened, and the container env always reflects the value.
func (s *Service) recreateReason(c containerState, spec Spec) string {
	if !c.Exists {
		return ""
	}
	if !privateMountsReady(c.Mounts, spec) {
		return "private volumes are not mounted"
	}
	if !packageMountsReady(c.Mounts, spec) {
		return "package volumes are not mounted"
	}
	if c.Shm != "" && !strings.EqualFold(c.Shm, spec.ShmSize) {
		return "shm size changed"
	}
	if image := containerImage(c); image != spec.Image {
		return "image changed from " + image + " to " + spec.Image
	}
	if c.DesktopProxy != s.desktopProxy() {
		return "desktop proxy changed from " + c.DesktopProxy + " to " + s.desktopProxy()
	}
	if reason := IsolationNetworkReason(s.userIsolation(), c.Networks); reason != "" {
		return reason
	}
	return ""
}

// stateImageUsable reports whether this user's committed state image may be
// run for the requested image. A state image holds the packages a user
// installed on top of one specific base image. Running a v1-based state image
// when maclaw-gui:2 is requested would silently keep the user on v1, so only a
// state image committed from the same requested image is used. State images
// committed before the label existed came from the legacy image.
func stateImageUsable(label, requested string) bool {
	label = labelValue(label)
	if label == "" {
		return requested == desktop.LegacyImage
	}
	return label == requested
}

func isStateImage(image string) bool {
	return strings.HasPrefix(image, "maclaw-desktop-user-") && strings.HasSuffix(image, ":state")
}

// labelValue treats docker's rendering of a missing label as empty.
func labelValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "<no value>" {
		return ""
	}
	return value
}

func (s *Service) Stop(ctx context.Context, tenantID, userID string) (Desktop, error) {
	return s.StopKind(ctx, tenantID, userID, "")
}

// StopKind stops one desktop of the named kind. Empty kind is the Linux
// container. windows and macos stop their own containers and keep the volume.
func (s *Service) StopKind(ctx context.Context, tenantID, userID, desktopType string) (Desktop, error) {
	if desktop.BotDesktopTypeIsWindows(desktopType) {
		stopped, err := s.StopWindows(ctx, tenantID, userID)
		if err != nil {
			return Desktop{}, err
		}
		return Desktop{
			TenantID: stopped.TenantID, UserID: stopped.UserID, Container: stopped.Container,
			Image: stopped.Image, Status: stopped.Status,
		}, nil
	}
	if desktop.BotDesktopTypeIsMacOS(desktopType) {
		stopped, err := s.StopMacOS(ctx, tenantID, userID)
		if err != nil {
			return Desktop{}, err
		}
		return Desktop{
			TenantID: stopped.TenantID, UserID: stopped.UserID, Container: stopped.Container,
			Image: stopped.Image, Status: stopped.Status,
		}, nil
	}
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID, DesktopType: desktopType})
	if err != nil {
		return Desktop{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Stop must finish the login write after its caller disconnects.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loginWriteTimeout)
	defer cancel()
	ctx = stopCtx
	if spec.BotID != "" && s.dockerRuntime() {
		// A bot display is never stopped here (stopUnlocked returns "idle"
		// without touching the container), so it must not wait for — or
		// hold — the container's user gate that every other bot's calls use.
		return s.stopUnlocked(ctx, spec)
	}
	// The container's screens are gone; their gate tokens must not open
	// /mcp for whatever runs there next.
	desktopGates.forget(spec.TenantID, spec.UserID)
	var out Desktop
	err = s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
		var stopErr error
		out, stopErr = s.runtime().Stop(ctx, spec)
		return stopErr
	})
	return out, err
}

func (s *Service) stopUnlocked(ctx context.Context, spec Spec) (Desktop, error) {
	name := containerName(spec.TenantID, spec.UserID)
	if spec.BotID != "" {
		// A bot display stops itself after its idle time (the supervisor
		// watcher), with its browser login written first. Stopping it at the
		// end of every run would cost a cold start on the next command.
		out := desktopOf(spec, name, "idle")
		out.Image, out.Memory, out.CPUs, out.ShmSize = "", "", "", ""
		return out, nil
	}
	ownerOnly, err := s.stopOwnerOnlyWhileBotsBusy(ctx, name, spec)
	if err != nil {
		return Desktop{}, err
	}
	if ownerOnly {
		out := desktopOf(spec, name, "stopped")
		out.Image, out.Memory, out.CPUs, out.ShmSize = "", "", "", ""
		return out, nil
	}
	// Best effort. A stopped container has nothing to flush, and a failed
	// flush must not leave the desktop running.
	// The caller may already have disconnected. This write still has to finish,
	// or the next session opens a second browser and the login is left behind.
	// --time stays above the supervisor flush (15s). Pid 1 is not Chromium.
	// It catches this signal, asks the browser to write the website login,
	// and only then exits. A shorter grace kills that write.
	writeCtx, cancel := loginWriteContext(ctx)
	defer cancel()
	s.flushBrowser(writeCtx, name, spec.TenantID, spec.UserID)
	if err := s.stopContainer(writeCtx, name); err != nil {
		return Desktop{}, err
	}
	s.markComputerAbsent(spec)
	out := desktopOf(spec, name, "stopped")
	out.Image, out.Memory, out.CPUs, out.ShmSize = "", "", "", ""
	return out, nil
}

// Session is the remote handle MaClawSrv uses when it is not on this machine.
// cdp_url and novnc_url are the desktopd tunnel on the public API host.
// They do not carry the container IP or the Docker published port.
// The gate token stays in the URL userinfo and is not written into meta.json.
type Session struct {
	CDP       string `json:"cdp_url"`
	Display   string `json:"display"`
	Container string `json:"container"`
	Novnc     string `json:"novnc_url,omitempty"`
	// State is running, asleep, or display_stopped. A viewer hides the
	// picture unless it is running. Empty on session opens that did not
	// look.
	State string `json:"desktop_state,omitempty"`
	// Device class of a redroid session: android_tablet or android_phone.
	// A redroid screen has no browser page, so a running phone or tablet
	// answers with these fields and an empty novnc_url; the viewer fetches
	// frames over the screen ctl instead. Empty is the Linux desktop.
	DesktopType     string `json:"desktop_type,omitempty"`
	Device          string `json:"device,omitempty"`
	DeviceName      string `json:"device_name,omitempty"`
	Orientation     string `json:"orientation,omitempty"`
	OrientationName string `json:"orientation_name,omitempty"`
	Width           int    `json:"width,omitempty"`
	Height          int    `json:"height,omitempty"`
	// RunningSeconds is the bot's cumulative desktop-open time (电脑使用时长)
	// as of this view; the view itself settles the open interval first, so
	// the figure is fresh at read time even when the desktop is down.
	RunningSeconds int64 `json:"running_seconds,omitempty"`
}

// redroidSessionShape fills the device fields of an Android session view.
func redroidSessionShape(session Session, view redroidDisplay) Session {
	session.DesktopType = view.DesktopType
	session.Device = desktop.BotDesktopTypeLabel(view.DesktopType)
	session.DeviceName = desktop.BotDesktopTypeName(view.DesktopType)
	session.Orientation = string(view.Orientation)
	session.OrientationName = desktop.BotDesktopOrientationName(view.DesktopType, string(view.Orientation))
	session.Width, session.Height = view.Width, view.Height
	session.Display = view.Serial
	session.Container = view.Container
	return session
}

func (s *Service) OpenSession(ctx context.Context, spec Spec) (Session, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Session{}, err
	}
	// A tablet or phone is its own redroid container. It must not enter the
	// Linux Restore path, which publishes the owner's CDP and noVNC ports.
	if desktop.BotDesktopTypeIsAndroid(spec.DesktopType) {
		return s.flightSession(sessionFlightKey(spec), ctx, func(ctx context.Context) (Session, error) {
			return s.openRedroidSession(ctx, spec)
		})
	}
	if desktop.BotDesktopTypeIsWindows(spec.DesktopType) {
		return s.flightSession(sessionFlightKey(spec), ctx, func(ctx context.Context) (Session, error) {
			return s.openWindowsSession(ctx, spec)
		})
	}
	if desktop.BotDesktopTypeIsMacOS(spec.DesktopType) {
		return s.flightSession(sessionFlightKey(spec), ctx, func(ctx context.Context) (Session, error) {
			return s.openMacOSSession(ctx, spec)
		})
	}
	// One screen, one Restore. A concurrent open of another screen waits, then
	// runs its own Restore. That second call finds the container and does not
	// remove it.
	return s.flightSession(sessionFlightKey(spec), ctx, func(ctx context.Context) (Session, error) {
		var session Session
		if spec.BotID != "" && s.dockerRuntime() {
			if opened, done, err := s.openBotSessionShared(ctx, spec); done {
				return opened, err
			}
		}
		err := s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
			var openErr error
			session, openErr = s.openSessionUnlocked(ctx, spec)
			return openErr
		})
		return session, err
	})
}

// botOpenExclusiveWait is how long an isolated bot's session open looks for
// a gap with no other call of its container before it opens the bot's own
// screen on the shared side of the gate instead.
var botOpenExclusiveWait = 3 * time.Second

// openBotSessionShared opens an isolated bot's screen without the exclusive
// container gate when that gate is not free within botOpenExclusiveWait and
// the container is already running. The writer side polls for a moment with
// no reader, and while sibling bots keep a bash or a screenshot in flight
// there may be no such moment: on papers 2026-11-12 06:01-06:04 two of three
// bots of one owner got "this bot's desktop is not open yet" for 1.5 min
// because their opens never found a gap. A running container needs no
// create, start or remove to add a screen; the supervisor ensure of a bot
// key serializes its own start, so it is as safe as the other shared calls.
// done=false means the caller takes the exclusive path (free gate, or a
// stopped or missing container that needs create/start).
func (s *Service) openBotSessionShared(ctx context.Context, spec Spec) (Session, bool, error) {
	key := spec.TenantID + "\x00" + spec.UserID
	value, _ := s.userGates.LoadOrStore(key, &userGate{})
	gate := value.(*userGate)
	deadline := time.Now().Add(botOpenExclusiveWait)
	for time.Now().Before(deadline) {
		if gate.TryLock() {
			defer gate.Unlock()
			session, err := s.openSessionUnlocked(ctx, spec)
			return session, true, err
		}
		if ctx.Err() != nil {
			return Session{}, true, ctx.Err()
		}
		time.Sleep(userGateRetry)
	}
	var session Session
	shared := false
	err := s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		name := containerName(spec.TenantID, spec.UserID)
		if name == "" {
			return nil
		}
		out, err := s.docker(ctx, "inspect", "--format", "{{.State.Running}}", name)
		if err != nil || strings.TrimSpace(out) != "true" {
			return nil // not running: needs the exclusive create/start path
		}
		shared = true
		var openErr error
		session, openErr = s.openSessionWith(ctx, spec, func(ctx context.Context, spec Spec) (RestoreResult, error) {
			botKey, err := specKey(spec)
			if err != nil {
				return RestoreResult{}, err
			}
			ensured, err := s.docker(ctx, s.botEnsureArgs(name, botKey, spec)...)
			if err != nil {
				return RestoreResult{}, err
			}
			return RestoreResult{Container: name, EnsureOut: ensured}, nil
		})
		return openErr
	})
	if !shared {
		return Session{}, false, nil
	}
	if err == nil {
		log.Printf("[desktopd] bot screen opened on the shared gate tenant=%s user=%s bot=%s", spec.TenantID, spec.UserID, spec.BotID)
	}
	return session, true, err
}

func (s *Service) openSessionUnlocked(ctx context.Context, spec Spec) (Session, error) {
	return s.openSessionWith(ctx, spec, s.runtime().Restore)
}

func (s *Service) openSessionWith(ctx context.Context, spec Spec, restore func(context.Context, Spec) (RestoreResult, error)) (Session, error) {
	// Fail before create when the public name is missing, so a half-configured
	// host does not start a container it cannot hand out.
	base, err := s.publicBase()
	if err != nil {
		return Session{}, err
	}
	spec, _ = normalize(spec)
	spec = s.shareSpec(spec)
	restored, err := restore(ctx, spec)
	if err != nil {
		return Session{}, err
	}
	created := Desktop{Container: restored.Container}
	ownerKey, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return Session{}, err
	}
	if spec.BotID != "" {
		s.noteBotOwner(spec)
	}
	out := restored.EnsureOut
	status, err := desktop.ParseEnsure(out)
	if err != nil {
		return Session{}, fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	if strconv.Itoa(status.CDPPort) != desktop.ProxyPort {
		return Session{}, fmt.Errorf("%w: desktop proxy port is not published", ErrDocker)
	}
	published, err := s.docker(ctx, "port", created.Container, desktop.ProxyPort+"/tcp")
	if err != nil {
		return Session{}, err
	}
	hostPort, err := publishedPort(published)
	if err != nil {
		return Session{}, err
	}
	// One tunnel per container. The owner key names it. The gate token, still
	// only in the URL userinfo, selects the screen inside that container.
	s.rememberPublished(ownerKey, desktop.ProxyPort, hostPort)
	cdpURL, err := tunnelEndpoint(base, ownerKey, "cdp", status.Token, "", "")
	if err != nil {
		return Session{}, err
	}
	session := Session{CDP: cdpURL, Display: status.Display, Container: created.Container}
	if publishedVNC, err := s.docker(ctx, "port", created.Container, desktop.VNCPort+"/tcp"); err == nil {
		if vncPort, err := publishedPort(publishedVNC); err == nil {
			s.rememberPublished(ownerKey, desktop.VNCPort, vncPort)
			if novnc, err := tunnelEndpoint(base, ownerKey, "vnc", status.Token, "vnc.html", "autoconnect=1&resize=scale"); err == nil {
				session.Novnc = novnc
			}
		}
	}
	// The screen table is what the control plane reads later. This call already
	// learned the display from ensure. The token stays in the session URL and
	// is not copied into meta.json. Opening the session is CDP and noVNC activity.
	s.noteComputerScreenRunning(spec, status.Display, true)
	s.noteComputerActivity(spec.TenantID, spec.UserID)
	s.rememberGate(spec, status.Token, status.Display)
	return session, nil
}

func (s *Service) App(ctx context.Context, tenantID, userID, display string, args []string) (string, error) {
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return "", err
	}
	if display, err = s.specDisplay(ctx, spec, display); err != nil {
		return "", err
	}
	if !desktop.ValidDisplay(display) {
		return "", fmt.Errorf("%w: %s", ErrInvalid, desktopbot.DisplayInvalidNextStep)
	}
	if len(args) == 0 || len(args) > desktop.MaxAppArgs {
		return "", fmt.Errorf("%w: app command is invalid", ErrInvalid)
	}
	for _, arg := range args {
		// A carriage return stays inside one argument. It is not a
		// shell break, and xdotool type does not treat it as Enter.
		// A newline or NUL is not an argument.
		if strings.TrimSpace(arg) == "" || strings.ContainsAny(arg, "\n\x00") {
			return "", fmt.Errorf("%w: app command is invalid", ErrInvalid)
		}
	}
	var out string
	err = s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		command, cmdErr := commandServiceArgs(containerName(spec.TenantID, spec.UserID), commandRequest{
			Op:      "click",
			Display: display,
			Args:    args,
		})
		if cmdErr != nil {
			return cmdErr
		}
		result, runErr := s.runtime().Exec(ctx, spec, ExecRequest{Kind: ExecClick, Args: command, Combined: true})
		out = result.Out
		return runErr
	})
	if err == nil {
		s.noteComputerScreenRunning(spec, display, true)
		s.noteComputerActivity(spec.TenantID, spec.UserID)
	}
	return out, err
}

// Open starts one GUI program on the user's display and returns without
// waiting for it. The argv is the program itself. It is not a shell, and
// it is not xdotool.
func (s *Service) Open(ctx context.Context, tenantID, userID, display, program string, args []string) (string, error) {
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return "", err
	}
	if display, err = s.specDisplay(ctx, spec, display); err != nil {
		return "", err
	}
	command, err := desktop.OpenExecArgs(containerName(spec.TenantID, spec.UserID), display, program, args)
	if err != nil {
		return "", err
	}
	var out string
	err = s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		var runErr error
		out, runErr = s.docker(ctx, command...)
		return runErr
	})
	if err != nil {
		return out, err
	}
	s.noteComputerScreenRunning(spec, display, true)
	s.noteComputerActivity(spec.TenantID, spec.UserID)
	if strings.TrimSpace(out) == "" {
		return desktop.OpenedText(program), nil
	}
	return out, nil
}

// Install runs the dpkg repair and apt-get sequence in the user's desktop
// container. One user's installs are serialized without blocking that user's
// screenshots or status reads. Package names are argv, not a shell command.
func (s *Service) Install(ctx context.Context, tenantID, userID string, packages []string) (string, error) {
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return "", err
	}
	names, err := desktop.PackageNames(packages)
	if err != nil {
		return "", err
	}
	// The HTTP clients and the write deadline wait one minute longer
	// than this context, so the budget sentence can be written and read.
	ctx, cancel := desktop.BoundInstall(ctx)
	defer cancel()
	var output string
	var container string
	var onDesktop bool
	release := s.holdWork(spec.TenantID, spec.UserID)
	defer release()
	err = s.withUserInstallContext(ctx, spec.TenantID, spec.UserID, func() error {
		return s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
			c, desk, cErr := s.toolContainer(ctx, spec)
			if cErr != nil {
				return cErr
			}
			container, onDesktop = c, desk
			// ensure() starts apt-mirror in the background and returns before
			// that process takes the lock. The wait either blocks until the
			// probe has written the sources, or holds the lock and writes
			// them itself. A wait failure still falls through to apt-get.
			_, _ = s.docker(ctx, desktop.AptMirrorWaitArgs(container)...)
			if stop := desktop.InstallStopError(ctx); stop != nil {
				return stop
			}
			text, runErr := desktop.RunPackageInstall(ctx, func(args []string) (string, error) {
				return s.docker(ctx, args...)
			}, container, names)
			output = text
			return runErr
		})
	})
	if err != nil {
		// A deadline kills apt-get mid-log. The tail of that log is
		// download progress, which hides the fact that the time ran out.
		// A plain cancel still drops that tail and returns the context error.
		if stop := desktop.InstallStopError(ctx); stop != nil {
			return "", stop
		}
		return tailInstall(output), err
	}
	s.noteToolUse(spec, container, onDesktop)
	return "installed: " + strings.Join(names, " ") + "\n" + tailInstall(output), nil
}

func tailInstall(text string) string {
	const limit = 8000
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[len(text)-limit:]
}

// Screenshot returns a PNG of the user's X display. It does not start the
// desktop: like App it acts on the container a session already opened.
func (s *Service) Screenshot(ctx context.Context, tenantID, userID, display string) ([]byte, error) {
	data, _, err := s.CaptureScreenshot(ctx, tenantID, userID, display, "")
	return data, err
}

// CaptureScreenshot returns the PNG and, when name is a plain .png file name,
// also copies that file to /home/desktop/Desktop before the temp capture is removed.
// The returned path is set only after the copy command exits 0.
func (s *Service) CaptureScreenshot(ctx context.Context, tenantID, userID, display, name string) ([]byte, string, error) {
	shot, saved, err := s.CaptureShot(ctx, tenantID, userID, display, name, desktop.ShotOptions{})
	return shot.Data, saved, err
}

// CaptureShot is CaptureScreenshot with scaling, a zoom region, another
// format, the pointer, or accessibility marks. The Shot says how its pixels
// map onto the screen. Plain options capture exactly like CaptureScreenshot.
func (s *Service) CaptureShot(ctx context.Context, tenantID, userID, display, name string, opts desktop.ShotOptions) (desktop.Shot, string, error) {
	opts, err := opts.Normalize()
	if err != nil {
		return desktop.Shot{}, "", fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	script, err := desktop.ShotScript(name, opts)
	if err != nil {
		return desktop.Shot{}, "", fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return desktop.Shot{}, "", err
	}
	// A phone or tablet has no X display. Computer Use and the GUI poll
	// both screencap this serial; the lock is inside the capture.
	if shot, rawPNG, ok, shotErr := s.captureAndroidShot(ctx, spec, opts); ok || shotErr != nil {
		if shotErr != nil {
			return shot, "", shotErr
		}
		saved := s.saveAndroidShot(ctx, spec, name, rawPNG)
		return shot, saved, nil
	}
	if display, err = s.specDisplay(ctx, spec, display); err != nil {
		return desktop.Shot{}, "", err
	}
	display = strings.TrimSpace(display)
	if display == "" {
		display = desktop.DefaultDisplay
	}
	if !desktop.ValidDisplay(display) {
		return desktop.Shot{}, "", fmt.Errorf("%w: %s", ErrInvalid, desktopbot.DisplayInvalidNextStep)
	}
	var out string
	err = s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		command, cmdErr := commandServiceArgs(containerName(spec.TenantID, spec.UserID), commandRequest{
			Op:      "shot",
			Display: display,
			Script:  script,
		})
		if cmdErr != nil {
			return cmdErr
		}
		result, runErr := s.runtime().Exec(ctx, spec, ExecRequest{
			Kind:     ExecShot,
			Args:     command,
			Combined: true,
		})
		out = result.Out
		return runErr
	})
	if err != nil {
		return desktop.Shot{}, "", err
	}
	shot, err := desktop.DecodeShot(out, opts)
	if err != nil {
		return desktop.Shot{}, "", fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	s.noteComputerScreenRunning(spec, display, true)
	s.noteComputerActivity(spec.TenantID, spec.UserID)
	return shot, desktop.DesktopShotPath(name), nil
}

func decodeScreenshot(out string) ([]byte, error) {
	data, err := desktop.DecodeScreenshot(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	return data, nil
}

// saveAndroidShot persists a redroid screenshot to desktop.DesktopShotPath(name)
// inside the bot's Linux workspace so callers (and deliver/delegate_files) can
// read it by path, matching the Linux X11 screenshot contract. Best-effort: a
// write error is logged and returns "" so the captured image is still returned.
func (s *Service) saveAndroidShot(ctx context.Context, spec Spec, name string, data []byte) string {
	saved := desktop.DesktopShotPath(name)
	if saved == "" || len(data) == 0 || len(data) > desktop.MaxScreenshotBytes {
		return ""
	}
	if _, handled, err := s.volumeWriteFile(ctx, spec, saved, string(data)); handled {
		if err != nil {
			log.Printf("[desktopd] save android shot %s via volume failed: %v", saved, err)
			return ""
		}
		return saved
	}
	var container string
	var onDesktop bool
	var exitCode int
	var output string
	err := s.withUserFileContext(ctx, spec.TenantID, spec.UserID, saved, func() error {
		c, desk, cErr := s.toolContainer(ctx, spec)
		if cErr != nil {
			return cErr
		}
		container, onDesktop = c, desk
		result, runErr := s.runtime().Exec(ctx, spec, ExecRequest{
			Kind:  ExecFile,
			Args:  fileServiceArgs(container, "write", saved, 0),
			Stdin: bytes.NewReader(data),
		})
		output, exitCode = result.Out, result.Exit
		return runErr
	})
	if err != nil || exitCode != 0 {
		log.Printf("[desktopd] save android shot %s failed: err=%v exit=%d out=%s", saved, err, exitCode, strings.TrimSpace(output))
		return ""
	}
	s.noteToolUse(spec, container, onDesktop)
	return saved
}

// loginWriteTimeout covers the supervisor flush and the container stop grace.
// A cancelled request must not cut that short.
const loginWriteTimeout = 60 * time.Second

func loginWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), loginWriteTimeout)
}

var userGateRetry = 20 * time.Millisecond
var userGateWriterGrace = 250 * time.Millisecond

type userGate struct {
	rw          sync.RWMutex
	mu          sync.Mutex
	hardWriters int
}

func (g *userGate) TryLock() bool { return g.rw.TryLock() }
func (g *userGate) Unlock()       { g.rw.Unlock() }
func (g *userGate) RUnlock()      { g.rw.RUnlock() }
func (g *userGate) readersAllowed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hardWriters == 0
}

func (g *userGate) setHardWriter(hard bool) {
	g.mu.Lock()
	if hard {
		g.hardWriters++
	} else {
		g.hardWriters--
	}
	g.mu.Unlock()
}

func waitGateRetry(ctx context.Context) error {
	timer := time.NewTimer(userGateRetry)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (g *userGate) Lock(ctx context.Context) error {
	started := time.Now()
	hard := false
	for {
		if err := ctx.Err(); err != nil {
			if hard {
				g.setHardWriter(false)
			}
			return err
		}
		if g.rw.TryLock() {
			if hard {
				g.setHardWriter(false)
			}
			return nil
		}
		if !hard && time.Since(started) >= userGateWriterGrace {
			g.setHardWriter(true)
			hard = true
		}
		if err := waitGateRetry(ctx); err != nil {
			if hard {
				g.setHardWriter(false)
			}
			return err
		}
	}
}

func (g *userGate) RLock(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g.readersAllowed() && g.rw.TryRLock() {
			return nil
		}
		if err := waitGateRetry(ctx); err != nil {
			return err
		}
	}
}

func lockMutexContext(ctx context.Context, lock *sync.Mutex) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if lock.TryLock() {
			return nil
		}
		if err := waitGateRetry(ctx); err != nil {
			return err
		}
	}
}

func (s *Service) userGate(tenantID, userID string) *userGate {
	key := tenantID + "\x00" + userID
	gate, _ := s.userGates.LoadOrStore(key, &userGate{})
	return gate.(*userGate)
}

func (s *Service) withUser(tenantID, userID string, fn func() error) error {
	return s.withUserContext(context.Background(), tenantID, userID, fn)
}

func (s *Service) withUserContext(ctx context.Context, tenantID, userID string, fn func() error) error {
	if s == nil {
		return fn()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gate := s.userGate(tenantID, userID)
	if err := gate.Lock(ctx); err != nil {
		return err
	}
	defer gate.Unlock()
	return fn()
}

func (s *Service) withUserRead(tenantID, userID string, fn func() error) error {
	return s.withUserReadContext(context.Background(), tenantID, userID, fn)
}

func (s *Service) withUserReadContext(ctx context.Context, tenantID, userID string, fn func() error) error {
	if s == nil {
		return fn()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gate := s.userGate(tenantID, userID)
	if err := gate.RLock(ctx); err != nil {
		return err
	}
	defer gate.RUnlock()
	return fn()
}

func (s *Service) withUserFile(tenantID, userID, filePath string, fn func() error) error {
	return s.withUserFileContext(context.Background(), tenantID, userID, filePath, fn)
}

func (s *Service) withUserFileContext(ctx context.Context, tenantID, userID, filePath string, fn func() error) error {
	if s == nil {
		return fn()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.withUserReadContext(ctx, tenantID, userID, func() error {
		lock, _ := s.fileGates.LoadOrStore(tenantID+"\x00"+userID+"\x00"+filePath, &sync.Mutex{})
		mutex := lock.(*sync.Mutex)
		if err := lockMutexContext(ctx, mutex); err != nil {
			return err
		}
		defer mutex.Unlock()
		return fn()
	})
}

func (s *Service) withUserInstall(tenantID, userID string, fn func() error) error {
	return s.withUserInstallContext(context.Background(), tenantID, userID, fn)
}

func (s *Service) withUserInstallContext(ctx context.Context, tenantID, userID string, fn func() error) error {
	if s == nil {
		return fn()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gate, _ := s.installGates.LoadOrStore(tenantID+"\x00"+userID, &sync.Mutex{})
	mutex := gate.(*sync.Mutex)
	if err := lockMutexContext(ctx, mutex); err != nil {
		return err
	}
	defer mutex.Unlock()
	return fn()
}

func (s *Service) advertiseHost() (string, error) {
	if s != nil && s.Intranet {
		return "", fmt.Errorf("%w: intranet desktop has no public host", ErrInvalid)
	}
	host := ""
	if s != nil {
		host = strings.TrimSpace(s.AdvertiseHost)
	}
	if host == "" {
		host = strings.TrimSpace(os.Getenv("DESKTOPD_ADVERTISE_HOST"))
	}
	if host == "" || strings.ContainsAny(host, " /\r\n") {
		return "", fmt.Errorf("%w: %s", ErrInvalid, desktopbot.AdvertiseHostNextStep)
	}
	return host, nil
}

// advertiseHostOrEmpty is the non-failing form for the admin panel, which
// should render even before the host is configured.
func (s *Service) advertiseHostOrEmpty() string {
	host, err := s.advertiseHost()
	if err != nil {
		return ""
	}
	return host
}

// resolveImage uses this user's private image when one exists, so packages
// installed into the container stay with that user. A new user starts from
// the shared image and never receives another user's layer.
//
// spec.Image must be the requested image. A state image committed from a
// different requested image (for example a maclaw-gui:1 layer when
// maclaw-gui:2 is requested) is not run: it is retired, and the user starts
// from the requested image. Their browser profile, home, /opt and /usr/local
// are volumes and carry over; only packages installed into the old image
// layer stay behind in the retired image.
func (s *Service) resolveImage(ctx context.Context, spec Spec) (string, error) {
	state, err := desktop.StateImage(spec.TenantID, spec.UserID)
	if err != nil {
		return "", err
	}
	if label, err := s.docker(ctx, "image", "inspect", "--format", `{{index .Config.Labels "`+desktop.ImageLabel+`"}}`, state); err == nil {
		if stateImageUsable(label, spec.Image) {
			return state, nil
		}
		s.retireStateImage(ctx, state, labelValue(label), spec.Image)
	}
	if err := s.installImage(ctx, spec.Image); err != nil {
		return "", err
	}
	return spec.Image, nil
}

// retireStateImage moves a stale state image to the :prev tag. Only one
// generation is kept (the next retirement overwrites it), so disk use stays
// bounded while an operator can still recover packages by hand. Untagging
// :state does not delete layers a container still uses. Failure is logged
// and otherwise ignored: the stale image is skipped either way.
func (s *Service) retireStateImage(ctx context.Context, state, from, requested string) {
	if from == "" {
		from = desktop.LegacyImage
	}
	prev := strings.TrimSuffix(state, ":state") + ":prev"
	log.Printf("desktopd: %s was committed from %s, not %s; keeping it as %s", state, from, requested, prev)
	if _, err := s.docker(ctx, "tag", state, prev); err != nil {
		log.Printf("desktopd: tag %s: %v", prev, err)
		return
	}
	if _, err := s.docker(ctx, "rmi", state); err != nil {
		log.Printf("desktopd: untag %s: %v", state, err)
	}
}

// keepUserLayer copies installed packages into the user's private image
// before the container is replaced. Volumes already hold logins and home files.
// migrateLiveFiles copies this user's files out of the running container
// before a private volume is mounted over them. Only this user's browser
// profile is copied, so a previously shared /desktops tree does not come along.
func (s *Service) migrateLiveFiles(ctx context.Context, name string, spec Spec) (retErr error) {
	mounts, err := desktop.PrivateMounts(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	state, err := desktop.StateImage(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	key, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if _, err := s.docker(ctx, "volume", "create", mount.Volume); err != nil {
			return err
		}
	}
	tmp := "maclaw-migrate-" + key
	args := []string{"run", "-d", "--name", tmp, "--entrypoint", "sleep"}
	var mkdir strings.Builder
	for _, mount := range mounts {
		side := "/mnt" + mount.Target
		args = append(args, "--volume", mount.Volume+":"+side)
		fmt.Fprintf(&mkdir, "mkdir -p %s; ", side)
	}
	args = append(args, state, "60")
	if ctx == nil {
		ctx = context.Background()
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	defer func() {
		if _, cleanupErr := s.docker(cleanupCtx, "rm", "-f", tmp); retErr == nil && cleanupErr != nil && !missingObject(cleanupErr) {
			retErr = cleanupErr
		}
	}()
	if _, err := s.docker(ctx, args...); err != nil {
		return err
	}
	if _, err := s.docker(ctx, "exec", tmp, "sh", "-c", mkdir.String()); err != nil {
		return err
	}
	for _, mount := range mounts {
		src := mount.Target
		dest := "/mnt" + mount.Target
		if mount.Target == "/desktops" {
			src = "/desktops/" + key
			dest = "/mnt/desktops/" + key
			if _, err := s.docker(ctx, "exec", tmp, "mkdir", "-p", dest); err != nil {
				return err
			}
		}
		if err := s.copyContainerPath(ctx, name+":"+src, tmp+":"+dest); err != nil {
			return err
		}
	}
	return nil
}

// refreshSupervisor puts the requested image's desktop_supervisor.py into a
// container that runs this user's state image. The state image was committed
// from an older container, so its supervisor can predate the image the user
// is on (and lack newer ops such as ctl). Failure is logged; the old
// supervisor keeps running the desktop.
func (s *Service) refreshSupervisor(ctx context.Context, container, base string) {
	tmp := container + "-supervisor"
	_, _ = s.docker(ctx, "rm", "-f", tmp)
	if _, err := s.docker(ctx, "create", "--name", tmp, base); err != nil {
		log.Printf("desktopd: refresh supervisor in %s: %v", container, err)
		return
	}
	defer func() { _, _ = s.docker(context.WithoutCancel(ctx), "rm", "-f", tmp) }()
	dir, err := os.MkdirTemp("", "maclaw-desktop-supervisor-")
	if err != nil {
		log.Printf("desktopd: refresh supervisor in %s: %v", container, err)
		return
	}
	defer os.RemoveAll(dir)
	local := filepath.Join(dir, "desktop_supervisor.py")
	if _, err := s.docker(ctx, "cp", tmp+":/desktop_supervisor.py", local); err != nil {
		log.Printf("desktopd: refresh supervisor in %s: %v", container, err)
		return
	}
	if _, err := s.docker(ctx, "cp", local, container+":/desktop_supervisor.py"); err != nil {
		log.Printf("desktopd: refresh supervisor in %s: %v", container, err)
	}
}

func (s *Service) copyContainerPath(ctx context.Context, from, to string) error {
	dir, err := os.MkdirTemp("", "maclaw-desktop-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if _, err := s.docker(ctx, "cp", from, dir); err != nil {
		if missingPath(err) {
			return nil
		}
		return err
	}
	_, containerPath, ok := strings.Cut(from, ":")
	if !ok || path.Base(containerPath) == "." || path.Base(containerPath) == "/" {
		return fmt.Errorf("%w: desktop copy path is invalid", ErrDocker)
	}
	// docker cp into an existing directory creates a folder named after the
	// source. Copy that folder's contents so /desktops/<key>/profile stays
	// /desktops/<key>/profile on the private volume.
	leaf := filepath.Join(dir, path.Base(containerPath))
	_, err = s.docker(ctx, "cp", leaf+string(filepath.Separator)+".", to)
	return err
}

func missingPath(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "no such") || strings.Contains(text, "could not find") || strings.Contains(text, "not found")
}

// desktopStopGrace is longer than flush_browser's 15s wait. docker stop
// sends SIGKILL when this elapses, and that drops the website login.
const desktopStopGrace = "25"

// desktopHoldCommand is pid 1. sleep alone exits on SIGTERM and the runtime
// then kills Chromium before it can write cookies. The trap flushes first.
// Every start (docker restart, host reboot, restart policy) also runs boot,
// which brings the owner's screen and the bot screens in use back up.
const desktopHoldCommand = `trap 'python3 /desktop_supervisor.py flush "$MACLAW_DESKTOP_KEY"; exit 0' TERM INT; python3 /desktop_supervisor.py boot >>/tmp/maclaw-boot.log 2>&1 & sleep infinity & wait`

func (s *Service) stopContainer(ctx context.Context, name string) error {
	return s.stopContainerGrace(ctx, name, desktopStopGrace)
}

// stopContainerGrace is the one docker stop for a container whose bridge
// address is in the proxy map. grace is the --time value: a desktop must
// outlast the browser flush, a workspace does not. dockerd returns the
// address to IPAM as the container exits. A stop this process observed
// forgets that container's addresses before the reload, so a failed
// listing cannot keep them mapped to the previous owner.
func (s *Service) stopContainerGrace(ctx context.Context, name, grace string) error {
	_, err := s.docker(ctx, "stop", "--time", grace, name)
	if err != nil && !missingObject(err) {
		// dockerd releases the sandbox as the container exits, and that
		// can already have happened when this process observes a cancel.
		// A real docker error leaves the container up, so the address
		// stays mapped.
		if ctx != nil && ctx.Err() != nil {
			s.forgetProxyHolder(name)
			s.refreshIsolationProxyModes(ctx)
		}
		return err
	}
	// Stopped, already stopped, or already gone. Drop only this
	// container's addresses before the reload. A workspace or phone that
	// shares the mode key keeps its own mapping when the listing fails.
	s.forgetProxyHolder(name)
	s.refreshIsolationProxyModes(ctx)
	return nil
}

func (s *Service) flushBrowser(ctx context.Context, name, tenantID, userID string) {
	key, err := desktop.UserKey(tenantID, userID)
	if err != nil {
		return
	}
	_, _ = s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "flush", key)
}

// keepUserLayer commits the container to this user's state image. from is
// the requested image the container was created for; it is recorded as a
// label so resolveImage can tell which base the layer belongs to.
func (s *Service) keepUserLayer(ctx context.Context, name string, spec Spec, from string) error {
	state, err := desktop.StateImage(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	if _, err := s.docker(ctx, "commit", "--change", "LABEL "+desktop.ImageLabel+"="+strconv.Quote(from), name, state); err != nil {
		return err
	}
	return nil
}

// installImage moved to image_source.go: it consults the per-image source map
// (s.ImageSources) and bounds registry pulls with ImagePullTimeout.

// runContainer starts a new desktop from image. spec.Image is the requested
// image and is recorded in the maclaw.image label; image may be this user's
// state image built on top of it.
func (s *Service) runContainer(ctx context.Context, name string, spec Spec, image string) error {
	mounts, err := desktop.UserMounts(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	key, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return err
	}
	if err := RejectRestartAlways(desktopRestartPolicy); err != nil {
		return err
	}
	bind, err := s.publishBind()
	if err != nil {
		return err
	}
	if err := s.seedPackageVolumes(ctx, spec, image); err != nil {
		return err
	}
	// The previous random host port belongs to the container we are replacing.
	s.forgetPublished(key)
	args := []string{
		"run", "-d",
		"--name", name,
		"--entrypoint", "sh",
		"--restart", desktopRestartPolicy,
		"--memory", spec.Memory,
		"--cpus", spec.CPUs,
		"--shm-size", spec.ShmSize,
		"--label", "maclaw.tenant=" + spec.TenantID,
		"--label", "maclaw.user=" + spec.UserID,
		"--label", "maclaw.memory=" + spec.Memory,
		"--label", "maclaw.cpus=" + spec.CPUs,
		"--label", "maclaw.shm=" + spec.ShmSize,
		"--label", desktop.ImageLabel + "=" + spec.Image,
		"--env", "HOME=/home/desktop",
		"--env", "MACLAW_DESKTOP_KEY=" + key,
		// The proxy env is always written — empty when no proxy is configured.
		// A committed state image inherits the container env, and a stale
		// HTTP(S)_PROXY from an earlier proxy configuration must not leak
		// into a desktop recreated after the proxy was disabled or moved.
		"--env", "HTTP_PROXY=" + s.desktopProxy(),
		"--env", "HTTPS_PROXY=" + s.desktopProxy(),
		"--env", "http_proxy=" + s.desktopProxy(),
		"--env", "https_proxy=" + s.desktopProxy(),
		"--env", "NO_PROXY=" + desktopProxyNoProxy,
		"--env", "no_proxy=" + desktopProxyNoProxy,
		"--label", desktopProxyLabel + "=" + s.desktopProxy(),
		"--publish", publishSpec(bind, desktop.ProxyPort),
		"--publish", publishSpec(bind, desktop.VNCPort),
	}
	if extra := LinuxIsolationRunArgs(s.userIsolation()); len(extra) > 0 {
		args = append(args, extra...)
	}
	args = appendUserMountArgs(args, mounts)
	// The image command is not the desktop. This process only stays up so
	// desktopd can exec the supervisor. On docker stop it flushes Chromium
	// before exiting, which keeps the website login in the same profile.
	args = append(args, image, "-c", desktopHoldCommand)
	if _, err = s.docker(ctx, args...); err != nil {
		return err
	}
	if !s.userIsolation() {
		return nil
	}
	// A lock failure leaves the container up and pending. The run itself
	// succeeded; the next sweep tries the veth again.
	if lockErr := s.lockBridgeVethSource(ctx, name, IsolationBridgeDesktops, IsolationDevDesktops); lockErr != nil {
		log.Printf("desktopd: source lock %s: %v", name, lockErr)
		s.noteIsolationPendingReason(name, true, "veth lock failed")
		return nil
	}
	s.noteIsolationPending(name, false)
	return nil
}

// inspectFormat prints running|shm|mounts|maclaw.image|config image|desktop
// proxy|network names. Mount and image names cannot contain "|"; the proxy
// URL is scheme + IP + port (validated by DesktopProxyBind), so it cannot
// either. Network names are last and space-separated. A six-field line
// from an older daemon leaves Networks empty.
const inspectFormat = `{{.State.Running}}|{{index .Config.Labels "maclaw.shm"}}|{{range .Mounts}}{{.Name}}={{.Destination}} {{end}}|{{index .Config.Labels "` + desktop.ImageLabel + `"}}|{{.Config.Image}}|{{index .Config.Labels "` + desktopProxyLabel + `"}}|{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}`

func (s *Service) inspect(ctx context.Context, name string) (containerState, error) {
	out, callErr := s.docker(ctx, "inspect", "--format", inspectFormat, name)
	if callErr != nil {
		if missingObject(callErr) || missingObject(errors.New(out)) {
			return containerState{}, nil
		}
		return containerState{}, callErr
	}
	return parseInspect(out), nil
}

func parseInspect(out string) containerState {
	parts := strings.SplitN(strings.TrimSpace(out), "|", 7)
	state := containerState{Exists: true, Running: parts[0] == "true"}
	if len(parts) > 1 {
		state.Shm = labelValue(parts[1])
	}
	if len(parts) > 2 {
		state.Mounts = parts[2]
	}
	if len(parts) > 3 {
		state.Image = labelValue(parts[3])
	}
	if len(parts) > 4 {
		state.ConfigImage = labelValue(parts[4])
	}
	if len(parts) > 5 {
		state.DesktopProxy = labelValue(parts[5])
	}
	if len(parts) > 6 {
		state.Networks = splitNetworkNames(parts[6])
	}
	return state
}

func privateMountsReady(mountText string, spec Spec) bool {
	want, err := desktop.PrivateMounts(spec.TenantID, spec.UserID)
	if err != nil || len(want) == 0 {
		return false
	}
	have := map[string]bool{}
	for _, item := range strings.Fields(mountText) {
		have[item] = true
	}
	for _, mount := range want {
		if !have[mount.Volume+"="+mount.Target] {
			return false
		}
	}
	return true
}

func (s *Service) docker(ctx context.Context, args ...string) (string, error) {
	run := s.Run
	if run == nil {
		run = defaultRun
	}
	return run(ctx, args...)
}

func defaultRun(ctx context.Context, args ...string) (string, error) {
	return defaultRunBinary(ctx, "docker", args)
}

func defaultRunBinary(ctx context.Context, name string, args []string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return "", fmt.Errorf("%w: host command is invalid", ErrInvalid)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	out := newDockerOutput(args)
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if ctx.Err() != nil {
		return text, fmt.Errorf("%w: %w", ErrDocker, ctx.Err())
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("%w: %s", ErrDocker, text)
	}
	return text, nil
}

// defaultRunBinaryBytes keeps stdout in its own buffer. stderr is text for
// the error and is never appended to stdout. The bytes are not TrimSpace'd:
// a PNG or JPEG may legally end in 0x09/0x0a/0x0d/0x20.
func defaultRunBinaryBytes(ctx context.Context, name string, args []string) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return nil, "", fmt.Errorf("%w: host command is invalid", ErrInvalid)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	raw := append([]byte(nil), stdout.Bytes()...)
	errText := strings.TrimSpace(stderr.String())
	if ctx.Err() != nil {
		return nil, errText, fmt.Errorf("%w: %w", ErrDocker, ctx.Err())
	}
	if err != nil {
		if errText == "" {
			errText = err.Error()
		}
		return nil, errText, fmt.Errorf("%w: %s", ErrDocker, errText)
	}
	return raw, errText, nil
}

func normalize(spec Spec) (Spec, error) {
	spec.TenantID = strings.TrimSpace(spec.TenantID)
	spec.UserID = strings.TrimSpace(spec.UserID)
	if owner, bot := desktop.SplitDesktopUser(spec.UserID); bot != "" {
		spec.UserID, spec.BotID = owner, bot
	} else if strings.Contains(spec.UserID, desktop.BotUserSep) {
		return Spec{}, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("bot"))
	}
	spec.BotID = strings.TrimSpace(spec.BotID)
	if spec.BotID != "" && !desktop.ValidBotID(spec.BotID) {
		return Spec{}, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("bot"))
	}
	if spec.TenantID == "" || strings.ContainsAny(spec.TenantID, "\r\n\x00") {
		return Spec{}, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("tenant"))
	}
	if !desktop.ValidUserID(spec.UserID) {
		return Spec{}, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.MissingIdentityNextStep("user"))
	}
	// Windows and macOS are their own containers, not a Linux GUI container.
	// Resource defaults below would rewrite the image to maclaw-gui:2, so
	// identity is the only check here.
	if desktop.BotDesktopTypeIsWindows(spec.DesktopType) {
		spec.DesktopType = desktop.BotDesktopTypeWindows
		return spec, nil
	}
	if desktop.BotDesktopTypeIsMacOS(spec.DesktopType) {
		spec.DesktopType = desktop.BotDesktopTypeMacOS
		return spec, nil
	}
	if choice := panelResourceChoice(); choice != nil {
		spec.Memory = choice.Memory
		spec.CPUs = choice.CPUs
		spec.ShmSize = choice.ShmSize
	}
	resources, err := desktop.NormalizeResources(spec.Image, spec.Memory, spec.CPUs, spec.ShmSize)
	if err != nil {
		return Spec{}, err
	}
	spec.Image, spec.Memory, spec.CPUs, spec.ShmSize = resources.Image, resources.Memory, resources.CPUs, resources.ShmSize
	return spec, nil
}

func containerName(tenantID, userID string) string {
	key, err := desktop.UserKey(tenantID, userID)
	if err != nil {
		return ""
	}
	return "maclaw-desktop-" + key
}

func publishedPort(out string) (string, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// docker port prints "6080/tcp -> 0.0.0.0:32768" or "[::]:32768".
		// Keep only the host port. 0 and values above 65535 are not dialable.
		_, hostport, found := strings.Cut(line, "->")
		if found {
			line = strings.TrimSpace(hostport)
		}
		_, port, err := net.SplitHostPort(line)
		if err != nil {
			index := strings.LastIndex(line, ":")
			if index < 0 || index == len(line)-1 {
				continue
			}
			port = line[index+1:]
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			continue
		}
		return strconv.Itoa(number), nil
	}
	return "", fmt.Errorf("%w: published desktop port is missing", ErrDocker)
}

func desktopOf(spec Spec, name, status string) Desktop {
	return Desktop{
		TenantID: spec.TenantID, UserID: spec.UserID, Container: name,
		Image: spec.Image, Memory: spec.Memory, CPUs: spec.CPUs, ShmSize: spec.ShmSize, Status: status,
	}
}

func missingObject(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "no such object") || strings.Contains(text, "no such container") || strings.Contains(text, "no such image")
}

// Ctl runs one desktop control request (clipboard, windows, screen, wait,
// status, accessibility) through the supervisor on the user's display. Like
// App it acts on the container a session already opened.
func (s *Service) Ctl(ctx context.Context, tenantID, userID, display string, request map[string]any) (map[string]any, error) {
	spec, err := normalize(Spec{TenantID: tenantID, UserID: userID})
	if err != nil {
		return nil, err
	}
	// A tablet or phone has no X display. Answer screen_info and a rotation
	// before specDisplay, which would otherwise require the Linux bot screen.
	if answered, ok, screenErr := s.redroidScreenCtl(ctx, spec, request); ok || screenErr != nil {
		return answered, screenErr
	}
	// The takeover and the view hold live on the bot's key, not on its
	// picture. A bot whose screen idle-stopped must still be able to end its
	// takeover: the person hands the desktop back long after the screen went
	// to sleep, and a takeover that cannot be reached keeps the bot yielding
	// 「用户正在接管」 until the takeover ceiling (2026-12-05).
	ctlOp, _ := request["op"].(string)
	ctlOp = strings.TrimSpace(ctlOp)
	if desktop.CtlOpNeedsLiveScreen(ctlOp) {
		if display, err = s.specDisplay(ctx, spec, display); err != nil {
			return nil, err
		}
	} else if spec.BotID != "" {
		if got, recordedErr := s.recordedBotDisplay(ctx, spec); recordedErr == nil {
			display = got
		}
	}
	display = strings.TrimSpace(display)
	if display == "" {
		display = desktop.DefaultDisplay
	}
	if !desktop.ValidDisplay(display) {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, desktopbot.DisplayInvalidNextStep)
	}
	// The supervisor acts on a bot display's own state only for the key
	// derived here. A key a client sent is never used.
	if request != nil {
		delete(request, "key")
		op, _ := request["op"].(string)
		if desktop.IsCtlBotOp(strings.TrimSpace(op)) {
			if spec.BotID == "" {
				return nil, fmt.Errorf("%w: %s is only for a bot desktop", ErrInvalid, op)
			}
			key, keyErr := specKey(spec)
			if keyErr != nil {
				return nil, keyErr
			}
			request["key"] = key
			switch strings.TrimSpace(op) {
			case desktop.CtlViewHold:
				return viewHolds.hold(key, request["ttl_seconds"]), nil
			case desktop.CtlViewRelease:
				return viewHolds.release(key), nil
			case desktop.CtlDemoBegin, desktop.CtlDemoNarrate, desktop.CtlDemoEnd, desktop.CtlDemoShot:
				deps := demoDeps{
					ctl: func(c context.Context, req map[string]any) (map[string]any, error) {
						return s.Ctl(c, tenantID, userID, display, req)
					},
					shot: func(c context.Context) ([]byte, error) {
						return s.Screenshot(c, tenantID, userID, display)
					},
				}
				return demoSessions.handle(ctx, key, strings.TrimSpace(op), request, deps)
			}
		}
	}
	viewKey, _ := request["key"].(string)
	viewOp, _ := request["op"].(string)
	tail, err := desktop.CtlArgs(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, strings.TrimPrefix(err.Error(), desktop.ErrInvalid.Error()+": "))
	}
	command, err := commandServiceArgs(containerName(spec.TenantID, spec.UserID), commandRequest{
		Op:      "ctl",
		Display: display,
		Body:    tail[len(tail)-1],
	})
	if err != nil {
		return nil, err
	}
	var out string
	err = s.withUserReadContext(ctx, spec.TenantID, spec.UserID, func() error {
		result, runErr := s.runtime().Exec(ctx, spec, ExecRequest{Kind: ExecCtl, Args: command, Combined: true})
		out = result.Out
		return runErr
	})
	if err != nil {
		return nil, err
	}
	s.noteComputerScreenRunning(spec, display, true)
	s.noteComputerActivity(spec.TenantID, spec.UserID)
	result, err := desktop.DecodeCtl(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	if strings.TrimSpace(viewOp) == desktop.CtlBotState && viewHolds.active(viewKey) {
		result["viewer"] = true
	}
	if strings.TrimSpace(viewOp) == desktop.CtlScreen {
		annotateLinuxScreen(result)
	}
	return result, nil
}

// annotateLinuxScreen names a Linux computer desktop and its current
// direction. A tablet or phone is answered earlier and already has these
// fields; this only fills a supervisor answer that omitted them, including an
// older image. Width and height still come from that display, so a rotation
// the X server already applied is what the bot reads next.
func annotateLinuxScreen(result map[string]any) {
	if result == nil {
		return
	}
	if name, _ := result["device_name"].(string); strings.TrimSpace(name) == "" {
		result["desktop_type"] = desktop.BotDesktopTypeLinux
		result["device"] = desktop.BotDesktopTypeLabel("")
		result["device_name"] = desktop.BotDesktopTypeName("")
	}
	if name, _ := result["orientation_name"].(string); strings.TrimSpace(name) != "" {
		return
	}
	orient, _ := result["orientation"].(string)
	orient = strings.ToLower(strings.TrimSpace(orient))
	if orient != "landscape" && orient != "portrait" {
		w, _ := result["width"].(float64)
		h, _ := result["height"].(float64)
		orient = "portrait"
		if w > h && h > 0 {
			orient = "landscape"
		}
		result["orientation"] = orient
	}
	result["orientation_name"] = desktop.BotDesktopOrientationName("", orient)
}
