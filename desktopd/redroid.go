package desktopd

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// redroidBootWait is how long adb connect and boot_completed may take after
// docker start. It is the shared first-boot budget: Hub, the GUI, and
// MaClawSrv wait at least this long, so a first open is not cancelled while
// boot_completed is still coming up.
const redroidBootWait = desktop.RedroidFirstBootWait

// redroidFreezerWriteTimeout is the budget for the two freezer puts that
// follow boot_completed. settings and device_config answer in well under a
// second once the system server is up; a hung adb must not eat the rest of
// the open budget, and must not be left running into the next command.
const redroidFreezerWriteTimeout = 15 * time.Second

// redroidFreezerTries is how many times one open retries a freezer put that
// has not landed yet. A row that already succeeded is not written again:
// settings and device_config publish at different times, and rewriting a
// landed row on every miss can put the image default back if that service
// is mid-refresh. A later open retries the rows that are still missing.
const redroidFreezerTries = 3

// redroidFreezerRetryGap is the pause between those tries. It is short on
// purpose: the open is already past boot_completed, so this is only waiting
// for the settings service to publish, not for Android to finish booting.
const redroidFreezerRetryGap = time.Second

// redroidFreezerWriteCancel is how a test ends the 15s write budget without
// ending the open. Production leaves it nil: context.WithTimeout is the
// deadline. The hook receives that write context's cancel before the puts
// of that budget start, so a stub can cancel from inside the hung put.
var redroidFreezerWriteCancel func(context.CancelFunc)

// redroidADBConnectTries is how many times adb connect is retried while
// adbd is still coming up. Connect is idempotent.
const redroidADBConnectTries = 30

// openRedroidSession starts one bot's redroid container and connects adb.
// It never inspects, starts, or publishes the owner's Linux desktop, and it
// never asks docker for 6080 or 19020. The returned session names the
// redroid container and the adb serial; CDP and noVNC stay empty because
// this device has no X display.
func (s *Service) openRedroidSession(ctx context.Context, spec Spec) (Session, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Session{}, err
	}
	if spec.BotID == "" {
		return Session{}, fmt.Errorf("%w: an Android desktop is always a per-bot container", ErrInvalid)
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		return Session{}, err
	}
	var session Session
	err = s.withUserContext(ctx, spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID), func() error {
		var openErr error
		session, openErr = s.openRedroidUnlocked(ctx, spec, resolved)
		return openErr
	})
	return session, err
}

func redroidSpecOf(spec Spec) desktop.RedroidSpec {
	image := strings.TrimSpace(spec.Image)
	// normalize() already filled an empty image with the Linux desktop image.
	// That image cannot boot redroid. An empty request, or that default, means
	// the redroid image. An explicit non-Linux image is kept.
	if image == "" || image == desktop.DefaultImage || image == desktop.LegacyImage {
		image = ""
	}
	return desktop.RedroidSpec{
		TenantID:    spec.TenantID,
		DesktopUser: desktop.BotDesktopUser(spec.UserID, spec.BotID),
		DesktopType: spec.DesktopType,
		Orientation: spec.Orientation,
		Image:       image,
		Memory:      spec.Memory,
		CPUs:        spec.CPUs,
		ShmSize:     spec.ShmSize,
	}
}

// redroidRunningReconnectWait bounds the first adb check on an
// already-running redroid container. If Android's netd/zygote crashed and
// left eth0 routing rules missing (so adb stays permanently offline), failing
// fast in 20s lets openRedroidUnlocked restart the wedged container and
// recover within a single open instead of hanging for redroidBootWait (3m).
var redroidRunningReconnectWait = 20 * time.Second

func (s *Service) openRedroidUnlocked(ctx context.Context, spec Spec, resolved desktop.RedroidResolved) (Session, error) {
	current, err := s.inspectRedroid(ctx, resolved.Container)
	if err != nil {
		return Session{}, err
	}
	gpu, err := s.detectRedroidGPU()
	if err != nil {
		return Session{}, fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	if reason := redroidRecreateReason(current, resolved, gpu); reason != "" {
		if err := s.requireWakeToStart(spec, "redroid-recreate"); err != nil {
			return Session{}, err
		}
		if err := s.installImage(ctx, resolved.Spec.Image); err != nil {
			return Session{}, err
		}
		log.Printf("[desktopd] recreating redroid %s (%s); data volume is kept", resolved.Container, reason)
		if err := s.stopContainer(ctx, resolved.Container); err != nil {
			return Session{}, err
		}
		if err := s.removeRuntimeContainer(ctx, resolved.Container); err != nil && !missingObject(err) {
			return Session{}, err
		}
		// Boot wait below is far longer than the proxy lookup gap. The stop
		// above already dropped the address; this reload covers an rm that
		// freed one the stop did not. A missing container is already gone.
		// A docker rm error keeps the map. A cancelled caller already reloaded it.
		s.refreshIsolationProxyModes(ctx)
		current = redroidState{}
	}
	if !current.Exists {
		if err := s.requireWakeToStart(spec, "redroid-create"); err != nil {
			return Session{}, err
		}
		if err := s.installImage(ctx, resolved.Spec.Image); err != nil {
			return Session{}, err
		}
		if err := s.ensureRedroidVolume(ctx, resolved.Volume); err != nil {
			return Session{}, err
		}
		if err := s.runRedroid(ctx, resolved); err != nil {
			return Session{}, err
		}
	} else if !current.Running {
		if err := s.requireWakeToStart(spec, "redroid-start"); err != nil {
			return Session{}, err
		}
		if _, err := s.docker(ctx, "start", resolved.Container); err != nil {
			return Session{}, err
		}
	}
	alreadyRunning := current.Exists && current.Running
	// The container is up: open (or restart) the bot's usage interval. The
	// next view or reaper pass settles it.
	s.noteBotUsage(spec, true, nil)
	connectErr := s.connectOrHealRedroid(ctx, resolved, alreadyRunning)
	if connectErr != nil {
		// The container may already be running. Do not remember an ADB-ready
		// display: ViewState must not report running until the next open
		// finishes the connect.
		s.noteRedroidADBNotReady(spec)
		return Session{}, connectErr
	}
	s.noteBotOwner(spec)
	s.rememberRedroidDisplay(spec, resolved)
	log.Printf("[desktopd] redroid ready tenant=%s user=%s bot=%s kind=%s serial=%s",
		spec.TenantID, spec.UserID, spec.BotID, resolved.Kind, desktop.RedroidADBSerial(resolved.ADBPort))
	// The device has no browser page, so the picture it publishes is
	// its H.264 stream. Hub gates that URL like a noVNC page and the
	// player streams it instead of polling frames.
	novnc := ""
	view, viewOK := s.redroidDisplayOf(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID))
	if viewOK {
		if url, err := s.redroidH264URL(view.UserKey); err == nil {
			novnc = url
		} else {
			log.Printf("[desktopd] redroid %s has no h264 url: %v", view.Serial, err)
		}
	}
	return Session{
		Display:   desktop.RedroidADBSerial(resolved.ADBPort),
		Container: resolved.Container,
		State:     "running",
		Novnc:     novnc,
	}, nil
}

// redroidState is the slice of a redroid inspect this path cares about.
// It is not containerState: that type describes a Linux desktop's mounts
// and proxy, which a redroid container does not have.
type redroidState struct {
	Exists      bool
	Running     bool
	Image       string
	Device      string
	Orientation string
	ADBPort     string
	// GPUMode and GPUNode are the labels written at create time. GPU mode
	// is a kernel argument, so a running container cannot pick up a newly
	// detected host node until it is recreated. An empty mode is a
	// container from before this bookkeeping and means guest.
	GPUMode string
	GPUNode string
}

const redroidInspectFormat = `{{.State.Running}}|{{index .Config.Labels "` + desktop.RedroidImageLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidDeviceLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidOrientationLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidADBPortLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidGPUModeLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidGPUNodeLabel + `"}}`

func (s *Service) inspectRedroid(ctx context.Context, name string) (redroidState, error) {
	out, callErr := s.docker(ctx, "inspect", "--format", redroidInspectFormat, name)
	if callErr != nil {
		if missingObject(callErr) || missingObject(fmt.Errorf("%s", out)) {
			return redroidState{}, nil
		}
		return redroidState{}, callErr
	}
	parts := strings.SplitN(strings.TrimSpace(out), "|", 7)
	state := redroidState{Exists: true, Running: parts[0] == "true"}
	if len(parts) > 1 {
		state.Image = labelValue(parts[1])
	}
	if len(parts) > 2 {
		state.Device = labelValue(parts[2])
	}
	if len(parts) > 3 {
		state.Orientation = labelValue(parts[3])
	}
	if len(parts) > 4 {
		state.ADBPort = labelValue(parts[4])
	}
	if len(parts) > 5 {
		state.GPUMode = labelValue(parts[5])
	}
	if len(parts) > 6 {
		state.GPUNode = labelValue(parts[6])
	}
	return state, nil
}

// redroidRecreateReason replaces a container whose device kind, image,
// published adb port, or GPU mode no longer matches. Orientation is applied
// live over adb, so a rotation does not recreate. GPU mode is a kernel
// argument, so a guest container cannot start using a newly detected host
// node until it is recreated; the data volume is kept. A missing container
// is created, not recreated. An empty recorded mode is the guest mode every
// container used before this label existed.
func redroidRecreateReason(current redroidState, resolved desktop.RedroidResolved, gpu redroidGPUChoice) string {
	if !current.Exists {
		return ""
	}
	if current.Device != string(resolved.Kind) {
		return "device kind changed from " + current.Device + " to " + string(resolved.Kind)
	}
	if current.Image != "" && current.Image != resolved.Spec.Image {
		return "image changed from " + current.Image + " to " + resolved.Spec.Image
	}
	if current.ADBPort != strconv.Itoa(resolved.ADBPort) {
		return "adb port changed"
	}
	if reason := redroidGPURecreateReason(current, gpu); reason != "" {
		return reason
	}
	return ""
}

// redroidGPURecreateReason reports when the container's recorded GPU spec
// cannot be what this probe would write. A missing container is not a
// recreate. Guest and host are compared on the label, not on leftover
// kernel text: a guest label with a stale node is already guest, and a
// host label whose node is blank or not a render node was never a host
// boot. An automatic probe that names a different render node than the
// one already recorded does not recreate. renderD128 and renderD129 can
// trade places between two opens when a node flickers, and deleting the
// container to follow that flicker would loop. Only an explicit node
// override (StickyNode) replaces a different recorded node.
func redroidGPURecreateReason(current redroidState, gpu redroidGPUChoice) string {
	if !current.Exists {
		return ""
	}
	recorded := redroidGPURecordedMode(current.GPUMode)
	wanted := redroidGPURecordedMode(gpu.Mode)
	recordedNode := redroidGPURecordedNode(current.GPUNode)
	wantedNode := redroidGPURecordedNode(gpu.Node)
	if recorded == wanted {
		if wanted != redroidGPUModeHost || recordedNode == wantedNode || !gpu.StickyNode {
			return ""
		}
		return "gpu node changed from " + recordedNode + " to " + wantedNode
	}
	// A probe that failed open and fell back to guest must not delete a
	// container that is already on host. The next open may see the node
	// again; recreating here and recreating back is the loop.
	if recorded == redroidGPUModeHost && wanted == redroidGPUModeGuest && !gpu.Forced {
		return ""
	}
	return "gpu mode changed from " + recorded + " to " + wanted
}

// redroidGPURecordedMode is the mode a label or a probe can be compared
// as. Anything other than host is guest: that is what a missing label, a
// blank label, and a guest boot all mean.
func redroidGPURecordedMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), redroidGPUModeHost) {
		return redroidGPUModeHost
	}
	return redroidGPUModeGuest
}

// redroidGPURecordedNode is the render node a label can be compared as.
// A missing label, docker's "<no value>", and a path that is not a
// render node are the same empty node. Guest never records one.
func redroidGPURecordedNode(node string) string {
	node = labelValue(node)
	if desktop.RedroidGPUNodePath(node) != nil {
		return ""
	}
	return node
}

func (s *Service) ensureRedroidVolume(ctx context.Context, name string) error {
	if _, err := s.docker(ctx, "volume", "inspect", name); err == nil {
		return nil
	}
	if _, err := s.docker(ctx, "volume", "create", name); err != nil {
		return err
	}
	return nil
}

func (s *Service) runRedroid(ctx context.Context, resolved desktop.RedroidResolved) error {
	bind, err := s.publishBind()
	if err != nil {
		return err
	}
	if s.userIsolation() {
		resolved.Network = IsolationBridgeRedroid
	}
	if s.redroidUsesHostUserns() {
		resolved.UsernsHost = true
	}
	// An Android container needs the host's binderfs. Without it every
	// Android process dies at once, the device never finishes booting,
	// and the bot gets no picture at all.
	binder, err := s.ensureBinderFS(ctx)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	resolved.BinderFSPath = binder
	// A redroid container has no /etc/resolv.conf of its own. Naming the
	// resolvers here gives the container one for its whole life; the
	// running container is repaired below.
	resolved.DNSServers = s.redroidDNSServers()
	choice, err := s.detectRedroidGPU()
	if err != nil {
		return fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	resolved.GPUMode = choice.Mode
	resolved.GPUNode = choice.Node
	args, err := desktop.RedroidRunArgs(resolved, bind)
	if err != nil {
		return err
	}
	if err := s.runRedroidArgs(ctx, args); err != nil {
		return err
	}
	if !s.userIsolation() {
		return nil
	}
	// The privileged veth is locked before this returns, so the open path
	// does not reach adb while the phone can still spoof a source address.
	if err := s.lockRedroidVeth(ctx, resolved.Container); err != nil {
		s.noteIsolationPendingReason(resolved.Container, true, "veth lock failed")
		return err
	}
	return nil
}

// runRedroidArgs is the only docker entry for a redroid create. It refuses
// the owner's Linux display and its published ports before docker runs.
func (s *Service) runRedroidArgs(ctx context.Context, args []string) error {
	for _, arg := range args {
		if redroidPublishesLinuxPort(arg) {
			return fmt.Errorf("%w: redroid must not publish the Linux desktop ports", ErrInvalid)
		}
	}
	_, err := s.docker(ctx, args...)
	return err
}

// linuxDesktopPorts are the owner's Linux desktop endpoints. A tablet or
// phone container must never publish or target them. 6081 is the noVNC
// websockify port inside that desktop; it is not a docker publish constant.
// DefaultDisplay already includes its colon (":20"); do not add another.
// Match the port token, not a prefix: an adb publish of :20000 contains
// the characters ":20" and must still be allowed.
var linuxDesktopPorts = []string{desktop.DefaultDisplay, ":" + desktop.VNCPort, ":6081", ":" + desktop.ProxyPort}

func redroidPublishesLinuxPort(arg string) bool {
	return redroidTextHitsLinuxPort(arg)
}

func redroidDockerTouchedLinux(joined string) bool {
	return redroidTextHitsLinuxPort(joined)
}

func redroidTextHitsLinuxPort(text string) bool {
	for _, port := range linuxDesktopPorts {
		if redroidHasPortToken(text, port) {
			return true
		}
	}
	return false
}

// redroidHasPortToken matches :6080 in 127.0.0.1:6080:5555, and rejects a
// longer port such as :20000 when the token is :20.
func redroidHasPortToken(text, port string) bool {
	for from := 0; from < len(text); {
		i := strings.Index(text[from:], port)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(port)
		if end >= len(text) || text[end] < '0' || text[end] > '9' {
			return true
		}
		from = end
	}
	return false
}

// connectRedroidADB pairs the host adb server with this bot's published
// adbd, waits until Android reports boot_completed, then writes the proxy.
// Flag-on opens do not call this: they move the veth first and write the
// proxy only after the four facts. A second open of an already-connected
// serial is a no-op.
func (s *Service) connectRedroidADB(ctx context.Context, resolved desktop.RedroidResolved) error {
	if err := s.waitRedroidBoot(ctx, resolved); err != nil {
		return err
	}
	if err := s.applyRedroidProxy(ctx, resolved.ADBPort); err != nil {
		return fmt.Errorf("%w: redroid proxy: %w", ErrDocker, err)
	}
	// The resolver list of a container that was created before the
	// resolvers were configured. A failure here must not fail the open.
	if err := s.applyRedroidDNS(ctx, resolved.Container, s.redroidDNSServers()); err != nil {
		log.Printf("[desktopd] redroid dns: %s: %v", resolved.Container, err)
	}
	// Official F-Droid is best-effort and must not sit on this return. A dial
	// timeout to f-droid.org is about 30s and would eat the caller's open
	// budget before redroid ready is logged. The install starts after the
	// caller is released; digest mismatch still never installs.
	s.scheduleRedroidFDroid(resolved.ADBPort)
	// The IME that carries CJK is best-effort for the same reason: the
	// download must not sit on this return. It also replaces the device's
	// own on-screen keyboard, which would otherwise cover the picture.
	s.scheduleRedroidADBKeyboard(resolved.ADBPort)
	// The browser is what lets the bot do a web task on the device: an
	// Android desktop has no Chromium and no CDP.
	s.scheduleRedroidBrowser(resolved.ADBPort)
	return nil
}

// waitRedroidBoot is the adb connect, boot_completed, and orientation
// sequence. It does not write the proxy and does not schedule installs.
func (s *Service) waitRedroidBoot(ctx context.Context, resolved desktop.RedroidResolved) error {
	bootCtx, cancel := context.WithTimeout(ctx, redroidBootWait)
	defer cancel()
	serial := desktop.RedroidADBSerial(resolved.ADBPort)
	var last error
	for i := 0; i < redroidADBConnectTries; i++ {
		if bootCtx.Err() != nil {
			return fmt.Errorf("%w: adb connect %s: %w", ErrDocker, serial, bootCtx.Err())
		}
		out, err := s.hostCommand(bootCtx, desktop.RedroidADBConnectArgs(resolved.ADBPort)...)
		if err == nil && redroidConnectOK(out) {
			last = nil
			break
		}
		last = err
		if last == nil {
			last = fmt.Errorf("%w: adb connect %s: %s", ErrDocker, serial, strings.TrimSpace(out))
		}
		select {
		case <-bootCtx.Done():
			return fmt.Errorf("%w: adb connect %s: %w", ErrDocker, serial, bootCtx.Err())
		case <-time.After(time.Second):
		}
	}
	if last != nil {
		return last
	}
	wait := desktop.RedroidWaitBootADBArgs(resolved.ADBPort)
	if _, err := s.hostCommand(bootCtx, wait...); err != nil {
		return fmt.Errorf("%w: redroid %s did not finish booting: %w", ErrDocker, serial, err)
	}
	for _, cmd := range desktop.RedroidSetOrientationADBArgs(resolved.ADBPort, resolved.Kind, resolved.Orient) {
		if _, err := s.hostCommand(bootCtx, cmd...); err != nil {
			return fmt.Errorf("%w: redroid orientation: %w", ErrDocker, err)
		}
	}
	// Freezer disable is best-effort. A settings service that is not up yet
	// must not fail an open that already reached boot_completed; the next
	// open writes only the rows that are still missing.
	s.applyRedroidFreezerDisable(bootCtx, resolved)
	return nil
}

// applyRedroidFreezerDisable turns the cached-apps freezer off after
// sys.boot_completed. Every open runs it, including a reused container and
// the isolation path that shares this wait. A container that was created
// before this fix still converges without a recreate. A failure is logged
// and swallowed. Each attempt has its own deadline so one hung adb cannot
// hold the open. A row that already landed is not written again; only a
// missing row is retried, and only a few times, before the next open tries
// that row again.
func (s *Service) applyRedroidFreezerDisable(ctx context.Context, resolved desktop.RedroidResolved) {
	if s == nil || resolved.ADBPort <= 0 {
		return
	}
	serial := desktop.RedroidADBSerial(resolved.ADBPort)
	pending := desktop.RedroidDisableCachedAppsFreezerADBArgs(resolved.ADBPort)
	var last error
	for attempt := 1; attempt <= redroidFreezerTries && len(pending) > 0; attempt++ {
		if ctx != nil && ctx.Err() != nil {
			log.Printf("[desktopd] redroid freezer %s: skipped, boot wait already over: %v", serial, ctx.Err())
			return
		}
		var failed [][]string
		failed, last = s.applyRedroidFreezerOnce(ctx, serial, pending)
		pending = failed
		if len(pending) == 0 {
			if attempt > 1 {
				log.Printf("[desktopd] redroid freezer %s: disabled on attempt %d", serial, attempt)
			}
			return
		}
		log.Printf("[desktopd] redroid freezer %s: attempt %d/%d left %d row(s): %v", serial, attempt, redroidFreezerTries, len(pending), last)
		// A write budget that ended is not the boot wait ending. The rows
		// that never started still have the remaining tries; only a parent
		// that is already over stops the open here.
		if attempt == redroidFreezerTries || (ctx != nil && ctx.Err() != nil) {
			break
		}
		timer := time.NewTimer(redroidFreezerRetryGap)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			log.Printf("[desktopd] redroid freezer %s: skipped, boot wait already over: %v", serial, ctx.Err())
			return
		}
	}
	log.Printf("[desktopd] redroid freezer %s: left for the next open: %v", serial, last)
}

// applyRedroidFreezerOnce runs the still-pending freezer puts under one
// short deadline. A row that succeeds is dropped from the returned list so
// the next try does not write it again. A row that fails, and every row not
// yet started when the deadline ends, stays pending: stopping the list early
// must not drop device_config after settings landed, and must not drop
// settings after device_config landed. A parent deadline that is already
// over is not turned into a fresh 15s timeout. WithTimeout on an expired
// parent stays expired, but hostCommand still calls RunHost, so the check
// happens here before either adb starts. A put that itself hits the write
// deadline stays pending too: the next try is a new 15s budget, not a
// continuation of the hung adb.
func (s *Service) applyRedroidFreezerOnce(ctx context.Context, serial string, cmds [][]string) ([][]string, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return cmds, ctx.Err()
	}
	writeCtx, cancel := context.WithTimeout(ctx, redroidFreezerWriteTimeout)
	defer cancel()
	var pending [][]string
	var errs []error
	if redroidFreezerWriteCancel != nil {
		redroidFreezerWriteCancel(cancel)
	}
	for i, cmd := range cmds {
		if err := writeCtx.Err(); err != nil {
			errs = append(errs, err)
			pending = append(pending, cmds[i:]...)
			break
		}
		// hostCommandInterruptible kills a hung adb when this 15s budget
		// ends. hostCommand only cancels the context, and adb shell on
		// Windows keeps running after that, which is the lock the next put
		// and the next open would wait behind.
		if _, err := s.hostCommandInterruptible(writeCtx, cmd...); err != nil {
			errs = append(errs, err)
			pending = append(pending, cmd)
			if writeCtx.Err() != nil {
				pending = append(pending, cmds[i+1:]...)
				break
			}
		}
	}
	if len(errs) == 0 {
		return nil, nil
	}
	return pending, fmt.Errorf("%w: redroid freezer %s: %w", ErrDocker, serial, errors.Join(errs...))
}

// redroidProxyHostPort strips the configured desktop proxy URL down to the
// bare host:port Android's global http_proxy setting expects. It reuses the
// Linux source wholesale — the panel's egress config first, the static
// env-derived field otherwise — so one Hub/panel change drives both desktop
// kinds. The URL may carry a scheme and userinfo; neither belongs in the
// Android setting. An empty or unparseable configuration clears the proxy.
func redroidProxyHostPort(rawurl string) string {
	rawurl = strings.TrimSpace(rawurl)
	if rawurl == "" {
		return ""
	}
	parse := rawurl
	if !strings.Contains(rawurl, "://") {
		// A bare host:port carries no scheme; url.Parse rejects the colon in
		// the first path segment. Linux desktops pass the raw value to
		// HTTP_PROXY where curl accepts it, so accept it here too rather than
		// silently clearing the proxy.
		parse = "http://" + rawurl
	}
	u, err := url.Parse(parse)
	if err != nil || u == nil {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if host == "" || port == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

// applyRedroidProxy writes the current egress proxy into a booted redroid
// container over adb, or clears it when no proxy is configured. Every open
// rewrites the value — boot_completed does not survive a container restart,
// and neither does the settings row when the data volume predates the proxy
// configuration, so an already-running container converges on the current
// URL without being recreated. The container itself is never removed or
// rebuilt for a proxy change.
func (s *Service) applyRedroidProxy(ctx context.Context, adbPort int) error {
	hostport := redroidProxyHostPort(s.redroidProxyURL())
	// Run every row even when one fails: stopping at the first error can leave
	// the proxy set but the exclusion list stale (or vice versa), a
	// half-configured state worse than either consistent outcome.
	var errs []error
	for _, cmd := range desktop.RedroidSetProxyADBArgs(adbPort, hostport) {
		if _, err := s.hostCommand(ctx, cmd...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// refreshRedroidProxies pushes the current egress proxy into every redroid
// container this desktopd remembers, without recreating any of them. It runs
// after the panel writes or clears the egress config: containers that have
// not been opened since the change still converge before their next user
// interaction. The writes are the same idempotent settings rows applyRedroid
// Proxy writes at boot, so a repeated refresh (panel save twice, or a refresh
// racing a session open) is safe. A container that died since it was last
// opened fails its adb write and is skipped — the error is logged, never
// propagated: a dead desktop must not block the panel save.
func (s *Service) refreshRedroidProxies() {
	if s == nil {
		return
	}
	// Coalesce concurrent panel saves: only one pass runs at a time. A save
	// that arrives mid-pass flips the pending flag and the running pass loops
	// once more, so the final state always reflects the newest config without
	// stacking adb goroutines.
	if !s.redroidRefreshMu.TryLock() {
		s.redroidMu.Lock()
		s.redroidRefreshPending = true
		s.redroidMu.Unlock()
		return
	}
	defer s.redroidRefreshMu.Unlock()
	for {
		s.refreshRedroidProxiesOnce()
		s.redroidMu.Lock()
		pending := s.redroidRefreshPending
		s.redroidRefreshPending = false
		s.redroidMu.Unlock()
		if !pending {
			return
		}
	}
}

func (s *Service) refreshRedroidProxiesOnce() {
	s.redroidMu.Lock()
	ports := make([]int, 0, len(s.redroidDisplays))
	for _, view := range s.redroidDisplays {
		if view.ADBPort > 0 {
			ports = append(ports, view.ADBPort)
		}
	}
	s.redroidMu.Unlock()
	if len(ports) == 0 {
		return
	}
	for _, port := range ports {
		// Each container gets its own budget: one hung adb must not starve
		// the rest of the fleet out of the shared timeout.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		serial := desktop.RedroidADBSerial(port)
		connect := desktop.RedroidADBConnectArgs(port)
		out, err := s.hostCommand(ctx, connect...)
		if err != nil || !redroidConnectOK(out) {
			if err != nil {
				log.Printf("[desktopd] redroid proxy refresh: adb connect %s failed (container likely gone): %v", serial, err)
			} else {
				log.Printf("[desktopd] redroid proxy refresh: adb connect %s refused: %s", serial, strings.TrimSpace(out))
			}
			cancel()
			continue
		}
		if err := s.applyRedroidProxy(ctx, port); err != nil {
			log.Printf("[desktopd] redroid proxy refresh: %s: %v", serial, err)
		}
		cancel()
	}
}

func redroidConnectOK(out string) bool {
	text := strings.ToLower(strings.TrimSpace(out))
	return strings.Contains(text, "connected to") || strings.Contains(text, "already connected")
}

// redroidDisplay is the device class and rotation a bot can read. It is
// updated when the container opens and again after a rotation, so a later
// screen_info does not have to wait on adb.
type redroidDisplay struct {
	// TenantID and DesktopUser name the display. The H.264 stream
	// publishes it under a derived key, so the stream route can find the
	// device again.
	TenantID    string
	DesktopUser string
	// UserKey is the published identity of this display.
	UserKey     string
	DesktopType string
	Kind        desktop.RedroidDeviceKind
	Orientation desktop.RedroidOrientation
	Width       int
	Height      int
	Serial      string
	Container   string
	ADBPort     int
	// ADBReady is set only after connectRedroidADB finishes. A running
	// container whose adb connect failed or was cancelled is not a session.
	ADBReady bool
}

func redroidDisplayKey(tenantID, desktopUser string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(desktopUser)
}

func (s *Service) rememberRedroidDisplay(spec Spec, resolved desktop.RedroidResolved) {
	if s == nil {
		return
	}
	w, h := desktop.RedroidFrame(resolved.Kind, resolved.Orient)
	s.redroidMu.Lock()
	if s.redroidDisplays == nil {
		s.redroidDisplays = map[string]redroidDisplay{}
	}
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	userKey, _ := desktop.UserKey(spec.TenantID, desktopUser)
	s.redroidDisplays[redroidDisplayKey(spec.TenantID, desktopUser)] = redroidDisplay{
		TenantID:    spec.TenantID,
		DesktopUser: desktopUser,
		UserKey:     userKey,
		DesktopType: resolved.Spec.DesktopType,
		Kind:        resolved.Kind,
		Orientation: resolved.Orient,
		Width:       w,
		Height:      h,
		Serial:      desktop.RedroidADBSerial(resolved.ADBPort),
		Container:   resolved.Container,
		ADBPort:     resolved.ADBPort,
		ADBReady:    true,
	}
	s.redroidMu.Unlock()
}

// ensureRedroidADB retries connectRedroidADB when a frame finds the
// container up but the last connect failed or was cancelled. A stopped
// container is left for OpenSession. Success remembers the display so the
// next ViewState can report running.
func (s *Service) ensureRedroidADB(ctx context.Context, spec Spec) error {
	if s == nil {
		return fmt.Errorf("%w: desktop service is missing", ErrInvalid)
	}
	spec, err := normalize(spec)
	if err != nil {
		return err
	}
	if !desktop.BotDesktopTypeIsAndroid(spec.DesktopType) && spec.BotID == "" {
		return fmt.Errorf("%w: adb retry is only for a phone or tablet", ErrInvalid)
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		return err
	}
	current, err := s.inspectRedroid(ctx, resolved.Container)
	if err != nil {
		return err
	}
	if !current.Exists || !current.Running {
		return ErrDesktopAsleep
	}
	if orient, orientErr := desktop.NormalizeRedroidOrientation(resolved.Kind, current.Orientation); orientErr == nil {
		if rotated, rotateErr := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
			TenantID: spec.TenantID, DesktopUser: desktop.BotDesktopUser(spec.UserID, spec.BotID),
			DesktopType: resolved.Spec.DesktopType, Orientation: string(orient),
		}); rotateErr == nil {
			resolved = rotated
		}
	}
	if err := s.connectOrHealRedroid(ctx, resolved, true); err != nil {
		s.noteRedroidADBNotReady(spec)
		return err
	}
	s.noteBotOwner(spec)
	s.rememberRedroidDisplay(spec, resolved)
	return nil
}

// connectOrHealRedroid connects adb (or completes user-isolation setup) for a
// redroid container. When alreadyRunning is true, the first attempt is bounded
// by redroidRunningReconnectWait (20s): if an already-running container's
// Android netd/adbd wedged (e.g. missing eth0 ip rules leaving adb offline),
// it disconnects the stale adb transport, restarts the container, and retries
// with the full redroidBootWait budget.
func (s *Service) connectOrHealRedroid(ctx context.Context, resolved desktop.RedroidResolved, alreadyRunning bool) error {
	connectOnce := func(connectCtx context.Context) error {
		if s.userIsolation() {
			return s.finishRedroidIsolation(connectCtx, resolved)
		}
		return s.connectRedroidADB(connectCtx, resolved)
	}
	if !alreadyRunning || redroidRunningReconnectWait <= 0 {
		return connectOnce(ctx)
	}
	fastCtx, cancelFast := context.WithTimeout(ctx, redroidRunningReconnectWait)
	err := connectOnce(fastCtx)
	cancelFast()
	if err == nil || ctx.Err() != nil || errors.Is(err, ErrInvalid) || errors.Is(err, ErrWakeDenied) {
		return err
	}
	serial := desktop.RedroidADBSerial(resolved.ADBPort)
	log.Printf("[desktopd] redroid %s is already running but adb %s is unresponsive (%v); restarting container to self-heal",
		resolved.Container, serial, err)
	discCtx, cancelDisc := context.WithTimeout(ctx, 5*time.Second)
	_, _ = s.hostCommand(discCtx, "adb", "disconnect", serial)
	cancelDisc()
	if _, restartErr := s.docker(ctx, "restart", resolved.Container); restartErr != nil {
		return fmt.Errorf("%w: restart wedged redroid %s: %w", ErrDocker, resolved.Container, restartErr)
	}
	return connectOnce(ctx)
}

// noteRedroidADBNotReady clears the ready bit after connectRedroidADB fails
// or is cancelled. A later ViewState of the still-running container must
// not look like a session Hub can skip opening.
func (s *Service) noteRedroidADBNotReady(spec Spec) {
	if s == nil {
		return
	}
	key := redroidDisplayKey(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID))
	s.redroidMu.Lock()
	defer s.redroidMu.Unlock()
	view, ok := s.redroidDisplays[key]
	if !ok {
		return
	}
	view.ADBReady = false
	s.redroidDisplays[key] = view
}

func (s *Service) redroidDisplayOf(tenantID, desktopUser string) (redroidDisplay, bool) {
	if s == nil {
		return redroidDisplay{}, false
	}
	s.redroidMu.Lock()
	defer s.redroidMu.Unlock()
	view, ok := s.redroidDisplays[redroidDisplayKey(tenantID, desktopUser)]
	return view, ok
}

// redroidDisplayByUserKey finds a display by the key it is published
// under. The H.264 stream route carries that key and nothing else, so the
// device is found without the tenant and the bot travelling in the path.
func (s *Service) redroidDisplayByUserKey(userKey string) (redroidDisplay, bool) {
	if s == nil || strings.TrimSpace(userKey) == "" {
		return redroidDisplay{}, false
	}
	s.redroidMu.Lock()
	defer s.redroidMu.Unlock()
	for _, view := range s.redroidDisplays {
		if view.UserKey == userKey {
			return view, true
		}
	}
	return redroidDisplay{}, false
}

// redroidScreenCtl answers screen_info, and a rotation, for one bot's redroid
// container. Linux displays never reach here: they have no remembered redroid
// display, and the supervisor still answers their screen op.
func (s *Service) redroidScreenCtl(ctx context.Context, spec Spec, request map[string]any) (map[string]any, bool, error) {
	if spec.BotID == "" || request == nil {
		return nil, false, nil
	}
	op, _ := request["op"].(string)
	switch strings.TrimSpace(op) {
	case desktop.CtlQRScan:
		return s.redroidQRScan(ctx, spec, request)
	case desktop.CtlAndroidInput:
		return s.redroidInputCtl(ctx, spec, request)
	case desktop.CtlAndroidApp:
		return s.redroidAppCtl(ctx, spec, request)
	}
	if strings.TrimSpace(op) != desktop.CtlScreen {
		return nil, false, nil
	}
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	view, ok := s.redroidDisplayOf(spec.TenantID, desktopUser)
	if !ok || !desktop.BotDesktopTypeIsAndroid(view.DesktopType) {
		kind, _ := request["desktop_type"].(string)
		if !desktop.BotDesktopTypeIsAndroid(kind) {
			return nil, false, nil
		}
		device, deviceOK := desktop.RedroidDeviceKindForDesktopType(kind)
		if !deviceOK {
			return nil, false, nil
		}
		known, _ := request["known_orientation"].(string)
		orient, err := desktop.NormalizeRedroidOrientation(device, known)
		if err != nil {
			orient = desktop.RedroidProfile(device).Natural
		}
		resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
			TenantID: spec.TenantID, DesktopUser: desktopUser,
			DesktopType: kind, Orientation: string(orient),
		})
		if err != nil {
			return nil, true, err
		}
		s.rememberRedroidDisplay(spec, resolved)
		// Geometry recovered from the request is not an adb session.
		s.noteRedroidADBNotReady(spec)
		view, _ = s.redroidDisplayOf(spec.TenantID, desktopUser)
	}
	// A frame of a container that is up but whose adb connect failed must
	// retry the connect. Skipping here leaves the viewer on a stale picture.
	// An info read stays local. A stopped container is not started here.
	if !s.redroidADBReady(spec, view) {
		capture, _ := request["capture"].(bool)
		if capture {
			retry := spec
			if retry.DesktopType == "" {
				retry.DesktopType = view.DesktopType
			}
			if retry.Orientation == "" {
				retry.Orientation = string(view.Orientation)
			}
			if err := s.ensureRedroidADB(ctx, retry); err != nil {
				return nil, true, err
			}
			view, _ = s.redroidDisplayOf(spec.TenantID, desktopUser)
		}
	}
	want := strings.TrimSpace(fmt.Sprint(request["orientation"]))
	if want == "" || want == "<nil>" {
		return s.redroidScreenAnswer(ctx, spec, view, request)
	}
	orient, err := desktop.NormalizeRedroidOrientation(view.Kind, want)
	if err != nil {
		return nil, true, err
	}
	if orient == view.Orientation {
		return s.redroidScreenAnswer(ctx, spec, view, request)
	}
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: spec.TenantID, DesktopUser: desktopUser,
		DesktopType: view.DesktopType, Orientation: string(orient),
	})
	if err != nil {
		return nil, true, err
	}
	if err := s.connectRedroidADB(ctx, resolved); err != nil {
		// adb did not apply the rotation. Keep the previous orientation so
		// the next screen read does not claim a direction the device is not in.
		return nil, true, err
	}
	// The label is what the next open reapplies. A failed label write must
	// not hide the rotation that adb already applied.
	if _, err := s.docker(ctx, "container", "update", "--label-add",
		desktop.RedroidOrientationLabel+"="+string(orient), resolved.Container); err != nil {
		log.Printf("[desktopd] redroid orientation label %s: %v", resolved.Container, err)
	}
	s.rememberRedroidDisplay(spec, resolved)
	view, _ = s.redroidDisplayOf(spec.TenantID, desktopUser)
	return s.redroidScreenAnswer(ctx, spec, view, request)
}

// redroidScreenAnswer is the op=screen answer for one redroid display. A
// request with capture asks for the current frame too: the human viewer of a
// phone or tablet has no browser page, so it polls this instead. A failed
// capture is the caller's error even though the device facts are known —
// the viewer must not keep showing a stale frame as if it were live.
func (s *Service) redroidScreenAnswer(ctx context.Context, spec Spec, view redroidDisplay, request map[string]any) (map[string]any, bool, error) {
	result := s.redroidScreenResult(view)
	capture, _ := request["capture"].(bool)
	if !capture {
		return result, true, nil
	}
	quality, err := redroidViewerJPEGQualityOf(request)
	if err != nil {
		return nil, true, err
	}
	// The picture comes from the device cache: the first poll of an
	// unwatched screen waits for one capture, every later poll is
	// answered at once and the next capture runs behind it.
	frame, err := s.redroidViewerFrame(ctx, spec, view, quality)
	if err != nil {
		return nil, true, err
	}
	// The picture the viewer gets is the JPEG of the capture. This
	// route crosses the internet to the viewer's device, so the smaller
	// picture arrives sooner.
	result["mime"] = "image/jpeg"
	result["frame_state"] = redroidFrameState(frame)
	result["frame_token"] = frame.token
	result["captured_at_ms"] = frame.at.UnixMilli()
	result["age_ms"] = time.Since(frame.at).Milliseconds()
	result["capture_ms"] = frame.capture.Milliseconds()
	// The viewer holds the picture of the token it sent and the screen
	// did not change. The bytes are not sent again: a still screen
	// costs a few hundred bytes per poll instead of a whole picture.
	if token, _ := request["frame_token"].(string); token != "" && token == frame.token {
		result["unchanged"] = true
		return result, true, nil
	}
	result["image_base64"] = base64.StdEncoding.EncodeToString(frame.jpeg)
	return result, true, nil
}

// androidInputTextPattern is what `adb shell input text` accepts without
// the device shell parsing anything: adb joins the argv with spaces and the
// Android shell re-parses the line, so every shell metacharacter (`; | & '
// ( ) < > [ ] { } * ? ~ ^ ! # $ " \`) is rejected outright — a semicolon
// would run a second command inside the bot's container, and a lone quote
// breaks the line. What survives is letters, digits and inert punctuation:
// enough for passwords, usernames and plain text. A space travels as %s,
// the one escape `input text` itself defines.
//
// This is the fast path only. Text that does not fit it — CJK, and every
// character the device shell would refuse — rides the ADBKeyBoard IME
// instead, where the text is base64 and the device shell only ever sees
// the base64 alphabet.
const androidInputTextPattern = `^[A-Za-z0-9.,:_@%+=-]+$`

var androidInputTextRE = regexp.MustCompile(androidInputTextPattern)

const (
	// androidInputTextMaxRunes is the longest text one request may carry.
	// The IME channel can carry a paragraph; the Hub route reads at most
	// 8 KiB of request body, so this leaves room for the JSON around it.
	androidInputTextMaxRunes = 2000
	// androidInputTextMaxBytes is the longest text one request may carry
	// in bytes.
	androidInputTextMaxBytes = 4000
	// androidInputTextFastMaxBytes is the longest escaped text the
	// `input text` channel takes. The device shell re-parses that line.
	androidInputTextFastMaxBytes = 200
)

// validateAndroidInputText rejects a text no channel can carry.
func validateAndroidInputText(text string) error {
	if text == "" {
		return fmt.Errorf("%w: text must not be empty", ErrInvalid)
	}
	if strings.ContainsRune(text, 0) {
		return fmt.Errorf("%w: text must not contain NUL", ErrInvalid)
	}
	if len([]rune(text)) > androidInputTextMaxRunes || len(text) > androidInputTextMaxBytes {
		return fmt.Errorf("%w: text must be at most %d characters", ErrInvalid, androidInputTextMaxRunes)
	}
	return nil
}

// androidInputKeyMax bounds a keyevent code. The public framework range
// starts at 0 (KEYCODE_UNKNOWN) and tops out well below this.
const androidInputKeyMax = 500

// redroidInputCtl injects one human touch (tap, swipe, text, keyevent) into
// a phone or tablet bot over adb. The viewer sends device coordinates it
// read from the frame answer, so none are rescaled here. A stopped screen
// fails the adb call like any other host command.
func (s *Service) redroidInputCtl(ctx context.Context, spec Spec, request map[string]any) (map[string]any, bool, error) {
	view, ok, err := s.ensureRedroidCtlView(ctx, spec, request)
	if err != nil || !ok {
		return nil, ok, err
	}
	action, _ := request["action"].(string)
	var adbArgs []string
	switch strings.TrimSpace(action) {
	case "tap":
		x, err1 := androidInputCoord(request["x"])
		y, err2 := androidInputCoord(request["y"])
		if err1 != nil || err2 != nil {
			return nil, true, fmt.Errorf("%w: tap needs integer x and y", ErrInvalid)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "tap",
			strconv.Itoa(x), strconv.Itoa(y))
	case "swipe":
		x1, err1 := androidInputCoord(request["x1"])
		y1, err2 := androidInputCoord(request["y1"])
		x2, err3 := androidInputCoord(request["x2"])
		y2, err4 := androidInputCoord(request["y2"])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, true, fmt.Errorf("%w: swipe needs integer x1 y1 x2 y2", ErrInvalid)
		}
		duration := 300
		if d, ok := request["duration_ms"].(float64); ok && d >= 0 && d <= 10000 {
			duration = int(d)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "swipe",
			strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(duration))
	case "text":
		text, _ := request["text"].(string)
		if err := validateAndroidInputText(text); err != nil {
			return nil, true, err
		}
		// The IME carries the text in one broadcast: one adb round trip
		// and one commit, whatever the length is. `input text` costs a
		// shell round trip per character, and the per-character cost is
		// the device's current input method: the stock Latin IME spends
		// tens of milliseconds on every character, so a page of text
		// takes seconds. The broadcast carries CJK and every character
		// the device shell would refuse to parse as well.
		//
		// The request cap (2000 runes, 4000 bytes) keeps the base64
		// payload under the length the device's commit takes; a longer
		// text would arrive truncated.
		ready, readyErr := s.adbKeyboardTextReady(ctx, view.ADBPort)
		if readyErr == nil && ready {
			broadcast, err := desktop.ADBKeyboardTextBroadcastADBArgs(view.ADBPort, text)
			if err != nil {
				return nil, true, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			adbArgs = broadcast
			break
		}
		// The IME is not ready. ASCII still rides `input text`; a text
		// the device shell could not parse waits for the install. A space
		// travels as %s, the one escape `input text` defines; the
		// pattern then validates the escaped form.
		escaped := strings.ReplaceAll(text, " ", "%s")
		if len(escaped) <= androidInputTextFastMaxBytes && androidInputTextRE.MatchString(escaped) {
			adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "text", escaped)
			break
		}
		if readyErr != nil {
			return nil, true, readyErr
		}
		return nil, true, fmt.Errorf("%w: android text input needs the ADBKeyBoard IME, which is still being installed on this device", ErrInvalid)
	case "key":
		code, err := androidInputCoord(request["code"])
		if err != nil || code > androidInputKeyMax {
			return nil, true, fmt.Errorf("%w: key needs a keyevent code in [0, %d]", ErrInvalid, androidInputKeyMax)
		}
		adbArgs = desktop.RedroidADBArgs(view.ADBPort, "shell", "input", "keyevent",
			strconv.Itoa(code))
	default:
		return nil, true, fmt.Errorf("%w: android input action must be tap, swipe, text or key", ErrInvalid)
	}
	if _, err := s.hostCommand(ctx, adbArgs...); err != nil {
		return nil, true, err
	}
	// A person touched the device. The picture is wanted right away, so
	// the still-screen backoff of the frame refresh is forgotten.
	if store := s.redroidFrameStoreFor(
		redroidDisplayKey(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID)),
		view.ADBPort,
	); store != nil {
		store.markActive()
	}
	return map[string]any{"ok": true, "desktop_type": view.DesktopType, "action": strings.TrimSpace(action)}, true, nil
}

// ensureRedroidCtlView resolves this bot's redroid display for android_input /
// android_app ctl requests. If desktopd restarted and lost the in-memory view
// map, it recovers the spec from request["desktop_type"] and reconnects adb so
// Android device ops do not fall through to the Linux supervisor.
func (s *Service) ensureRedroidCtlView(ctx context.Context, spec Spec, request map[string]any) (redroidDisplay, bool, error) {
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	view, ok := s.redroidDisplayOf(spec.TenantID, desktopUser)
	if !ok || !desktop.BotDesktopTypeIsAndroid(view.DesktopType) {
		kind, _ := request["desktop_type"].(string)
		if !desktop.BotDesktopTypeIsAndroid(kind) {
			return redroidDisplay{}, false, nil
		}
		resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
			TenantID: spec.TenantID, DesktopUser: desktopUser, DesktopType: kind,
		})
		if err != nil {
			return redroidDisplay{}, true, err
		}
		s.rememberRedroidDisplay(spec, resolved)
		s.noteRedroidADBNotReady(spec)
		view, ok = s.redroidDisplayOf(spec.TenantID, desktopUser)
		if !ok {
			return redroidDisplay{}, true, fmt.Errorf("%w: android adb is not ready", ErrInvalid)
		}
	}
	if !s.redroidADBReady(spec, view) {
		retry := spec
		if retry.DesktopType == "" {
			retry.DesktopType = view.DesktopType
		}
		if retry.Orientation == "" {
			retry.Orientation = string(view.Orientation)
		}
		if err := s.ensureRedroidADB(ctx, retry); err != nil {
			return redroidDisplay{}, true, err
		}
		view, ok = s.redroidDisplayOf(spec.TenantID, desktopUser)
		if !ok {
			return redroidDisplay{}, true, fmt.Errorf("%w: android adb is not ready", ErrInvalid)
		}
	}
	return view, true, nil
}

// redroidAppCtl installs, launches, stops, or lists Android apps on one bot's
// redroid container over adb. For install, the APK is copied out of the user's
// Linux tool container (where bash builds live) into a host temp file and
// installed via `adb -s <serial> install -r`.
func (s *Service) redroidAppCtl(ctx context.Context, spec Spec, request map[string]any) (map[string]any, bool, error) {
	view, ok, err := s.ensureRedroidCtlView(ctx, spec, request)
	if err != nil || !ok {
		return nil, ok, err
	}
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	action, _ := request["action"].(string)
	action = strings.ToLower(strings.TrimSpace(action))
	markActive := func() {
		if store := s.redroidFrameStoreFor(
			redroidDisplayKey(spec.TenantID, desktopUser),
			view.ADBPort,
		); store != nil {
			store.markActive()
		}
	}
	switch action {
	case desktop.AndroidAppInstall:
		rawPath, _ := request["path"].(string)
		cleanPath, err := desktop.ValidateAndroidAPKPath(rawPath)
		if err != nil {
			return nil, true, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		container, _, err := s.toolContainer(ctx, spec)
		if err != nil {
			return nil, true, err
		}
		tmpDir, err := os.MkdirTemp("", "maclaw-android-apk-*")
		if err != nil {
			return nil, true, fmt.Errorf("create temp apk dir: %w", err)
		}
		defer os.RemoveAll(tmpDir)
		hostAPK := filepath.Join(tmpDir, "app.apk")
		if _, err := s.docker(ctx, "cp", "-L", container+":"+cleanPath, hostAPK); err != nil {
			if strings.Contains(err.Error(), "Could not find the file") || strings.Contains(err.Error(), "No such file") {
				return nil, true, fmt.Errorf("%w: apk not found in container at %s", ErrInvalid, cleanPath)
			}
			return nil, true, fmt.Errorf("copy apk from container %s: %w", cleanPath, err)
		}
		if info, statErr := os.Stat(hostAPK); statErr == nil && info.IsDir() {
			return nil, true, fmt.Errorf("%w: %s is a directory, not an .apk file", ErrInvalid, cleanPath)
		}
		installArgs, err := desktop.AndroidAppInstallADBArgs(view.ADBPort, hostAPK)
		if err != nil {
			return nil, true, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		out, err := s.hostCommand(ctx, installArgs...)
		if err != nil {
			// Surface deterministic APK/package-manager rejections (e.g.
			// INSTALL_FAILED_UPDATE_INCOMPATIBLE, INSTALL_FAILED_NO_MATCHING_ABIS)
			// as ErrInvalid (HTTP 400) so the caller sees the real reason
			// instead of a generic HTTP 502 "docker request failed".
			if failErr := adbInstallOutputError(out); failErr != nil {
				return nil, true, fmt.Errorf("%w: adb install %s: %v", ErrInvalid, cleanPath, failErr)
			}
			if failErr := adbInstallOutputError(err.Error()); failErr != nil {
				return nil, true, fmt.Errorf("%w: adb install %s: %v", ErrInvalid, cleanPath, failErr)
			}
			return nil, true, fmt.Errorf("adb install %s: %w", cleanPath, err)
		}
		if failErr := adbInstallOutputError(out); failErr != nil {
			return nil, true, fmt.Errorf("%w: adb install %s: %v", ErrInvalid, cleanPath, failErr)
		}
		result := map[string]any{
			"ok":           true,
			"desktop_type": view.DesktopType,
			"action":       action,
			"path":         cleanPath,
			"output":       strings.TrimSpace(out),
		}
		if pkg, _ := request["package"].(string); strings.TrimSpace(pkg) != "" {
			act, _ := request["activity"].(string)
			launchArgs, lErr := desktop.AndroidAppLaunchADBArgs(view.ADBPort, pkg, act)
			if lErr != nil {
				return nil, true, fmt.Errorf("%w: %v", ErrInvalid, lErr)
			}
			launchOut, lErr := s.hostCommand(ctx, launchArgs...)
			if lErr != nil {
				if failErr := adbLaunchOutputError(launchOut); failErr != nil {
					return nil, true, fmt.Errorf("%w: apk installed, but launch %s failed: %v", ErrInvalid, pkg, failErr)
				}
				if failErr := adbLaunchOutputError(lErr.Error()); failErr != nil {
					return nil, true, fmt.Errorf("%w: apk installed, but launch %s failed: %v", ErrInvalid, pkg, failErr)
				}
				return nil, true, fmt.Errorf("apk installed, but launch %s failed: %w", pkg, lErr)
			}
			if failErr := adbLaunchOutputError(launchOut); failErr != nil {
				return nil, true, fmt.Errorf("%w: apk installed, but launch %s failed: %v", ErrInvalid, pkg, failErr)
			}
			result["package"] = strings.TrimSpace(pkg)
			result["launched"] = true
			result["launch_output"] = strings.TrimSpace(launchOut)
		}
		markActive()
		return result, true, nil

	case desktop.AndroidAppLaunch:
		pkg, _ := request["package"].(string)
		act, _ := request["activity"].(string)
		adbArgs, err := desktop.AndroidAppLaunchADBArgs(view.ADBPort, pkg, act)
		if err != nil {
			return nil, true, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		out, err := s.hostCommand(ctx, adbArgs...)
		if err != nil {
			if failErr := adbLaunchOutputError(out); failErr != nil {
				return nil, true, fmt.Errorf("%w: %v", ErrInvalid, failErr)
			}
			if failErr := adbLaunchOutputError(err.Error()); failErr != nil {
				return nil, true, fmt.Errorf("%w: %v", ErrInvalid, failErr)
			}
			return nil, true, err
		}
		if failErr := adbLaunchOutputError(out); failErr != nil {
			return nil, true, fmt.Errorf("%w: %v", ErrInvalid, failErr)
		}
		markActive()
		return map[string]any{
			"ok":           true,
			"desktop_type": view.DesktopType,
			"action":       action,
			"package":      strings.TrimSpace(pkg),
			"output":       strings.TrimSpace(out),
		}, true, nil

	case desktop.AndroidAppStop:
		pkg, _ := request["package"].(string)
		adbArgs, err := desktop.AndroidAppStopADBArgs(view.ADBPort, pkg)
		if err != nil {
			return nil, true, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if _, err := s.hostCommand(ctx, adbArgs...); err != nil {
			return nil, true, err
		}
		markActive()
		return map[string]any{
			"ok":           true,
			"desktop_type": view.DesktopType,
			"action":       action,
			"package":      strings.TrimSpace(pkg),
		}, true, nil

	case desktop.AndroidAppList:
		out, err := s.hostCommand(ctx, desktop.AndroidAppListADBArgs(view.ADBPort)...)
		if err != nil {
			return nil, true, err
		}
		var pkgs []string
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "package:") {
				if name := strings.TrimSpace(strings.TrimPrefix(line, "package:")); name != "" {
					pkgs = append(pkgs, name)
				}
			}
		}
		sort.Strings(pkgs)
		return map[string]any{
			"ok":           true,
			"desktop_type": view.DesktopType,
			"action":       action,
			"packages":     pkgs,
		}, true, nil

	default:
		return nil, true, fmt.Errorf("%w: android_app action must be install, launch, stop or list", ErrInvalid)
	}
}

// adbInstallOutputError catches `adb install -r` failures that exit 0 on some
// adb builds while printing `Failure [INSTALL_FAILED_...]`.
func adbInstallOutputError(out string) error {
	trimmed := strings.TrimSpace(out)
	if !strings.Contains(trimmed, "Failure") {
		return nil
	}
	if strings.Contains(trimmed, "INSTALL_FAILED_NO_MATCHING_ABIS") {
		return fmt.Errorf("%s (hint: build a universal or x86_64 APK, e.g. flutter build apk without restricting to arm64-only)", trimmed)
	}
	if strings.Contains(trimmed, "INSTALL_FAILED_UPDATE_INCOMPATIBLE") {
		return fmt.Errorf("%s (hint: existing installation has a different signature; uninstall the old package first or sign with the same keystore)", trimmed)
	}
	return errors.New(trimmed)
}

// adbLaunchOutputError catches `monkey` / `am start` failures that exit 0
// when the package is not installed or has no LAUNCHER activity.
func adbLaunchOutputError(out string) error {
	trimmed := strings.TrimSpace(out)
	if strings.Contains(trimmed, "No activities found") ||
		strings.Contains(trimmed, "monkey aborted") ||
		strings.Contains(trimmed, "Error type") ||
		strings.Contains(trimmed, "Error: Activity") {
		return errors.New(trimmed)
	}
	return nil
}

// captureAndroidShot is the Computer Use screenshot of a phone or tablet.
// It uses the same per-serial screencap as the GUI poll, so the two cannot
// overlap on one adb device. A Linux desktop is not answered here.
func (s *Service) captureAndroidShot(ctx context.Context, spec Spec, opts desktop.ShotOptions) (desktop.Shot, []byte, bool, error) {
	if spec.BotID == "" {
		return desktop.Shot{}, nil, false, nil
	}
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	view, ok := s.redroidDisplayOf(spec.TenantID, desktopUser)
	if !ok || !desktop.BotDesktopTypeIsAndroid(view.DesktopType) {
		return desktop.Shot{}, nil, false, nil
	}
	if !s.redroidADBReady(spec, view) {
		retry := spec
		if retry.DesktopType == "" {
			retry.DesktopType = view.DesktopType
		}
		if retry.Orientation == "" {
			retry.Orientation = string(view.Orientation)
		}
		if err := s.ensureRedroidADB(ctx, retry); err != nil {
			return desktop.Shot{}, nil, true, err
		}
		view, ok = s.redroidDisplayOf(spec.TenantID, desktopUser)
		if !ok {
			return desktop.Shot{}, nil, true, fmt.Errorf("%w: android adb is not ready", ErrInvalid)
		}
	}
	png, err := s.captureRedroidScreen(ctx, view.ADBPort)
	if err != nil {
		return desktop.Shot{}, nil, true, err
	}
	// Computer Use and the GUI poll share one screencap. Keep the PNG so a
	// later JPEG encode cannot TrimSpace or mix stderr into these bytes.
	// A caller that asked for jpeg still gets a medium JPEG in the 70–80 band.
	frame := png
	mime := "image/png"
	if opts.Format == "jpeg" || opts.Format == "jpg" {
		quality := opts.Quality
		if quality == 0 {
			quality = redroidViewerJPEGQuality
		}
		encoded, encErr := redroidViewerJPEG(png, quality)
		if encErr != nil {
			return desktop.Shot{}, nil, true, encErr
		}
		frame, mime = encoded, "image/jpeg"
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(frame))
	if err != nil {
		return desktop.Shot{}, nil, true, fmt.Errorf("%w: android screencap: %v", ErrDocker, err)
	}
	s.noteComputerActivity(spec.TenantID, spec.UserID)
	regionW, regionH := view.Width, view.Height
	if regionW <= 0 {
		regionW = cfg.Width
	}
	if regionH <= 0 {
		regionH = cfg.Height
	}
	return desktop.Shot{
		Data: frame, MIME: mime,
		ScreenWidth: view.Width, ScreenHeight: view.Height,
		ImageWidth: cfg.Width, ImageHeight: cfg.Height,
		Region: desktop.ShotRegion{Width: regionW, Height: regionH},
		Scale:  1,
	}, png, true, nil
}

// androidInputCoord reads one integer screen coordinate. JSON numbers
// arrive as float64; a coordinate the viewer computed is an exact pixel.
func androidInputCoord(value any) (int, error) {
	switch v := value.(type) {
	case float64:
		if v < 0 || v != float64(int(v)) || v > 1<<31-1 {
			return 0, fmt.Errorf("%w: coordinate must be a whole pixel", ErrInvalid)
		}
		return int(v), nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%w: coordinate must be a whole pixel", ErrInvalid)
		}
		return n, nil
	}
	return 0, fmt.Errorf("%w: coordinate must be a whole pixel", ErrInvalid)
}

// redroidQRScan answers an Android scan request without touching the Linux
// display. direction=to_android writes the GUI frame into the virtual camera.
// direction=to_gui returns one screencap so another device can scan the bot.
func (s *Service) redroidQRScan(ctx context.Context, spec Spec, request map[string]any) (map[string]any, bool, error) {
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	view, ok := s.redroidDisplayOf(spec.TenantID, desktopUser)
	if !ok || view.ADBPort <= 0 || strings.TrimSpace(view.Container) == "" {
		return nil, true, fmt.Errorf("%w: android desktop is not running", ErrInvalid)
	}
	direction, _ := request["direction"].(string)
	switch strings.TrimSpace(direction) {
	case "to_android":
		frame, _ := request["frame_jpeg"].(string)
		raw, err := decodeQRScanFrame(frame)
		if err != nil {
			return nil, true, err
		}
		if err := s.pushRedroidCameraFrame(ctx, view.Container, raw); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "direction": "to_android", "bytes": len(raw)}, true, nil
	case "to_gui":
		png, err := s.captureRedroidScreen(ctx, view.ADBPort)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{
			"ok": true, "direction": "to_gui", "mime": "image/png",
			"image_base64": base64.StdEncoding.EncodeToString(png),
		}, true, nil
	default:
		return nil, true, fmt.Errorf("%w: qr scan direction must be to_android or to_gui", ErrInvalid)
	}
}

func decodeQRScanFrame(frame string) ([]byte, error) {
	frame = strings.TrimSpace(frame)
	if i := strings.Index(frame, ","); i >= 0 && strings.Contains(strings.ToLower(frame[:i]), "base64") {
		frame = frame[i+1:]
	}
	raw, err := base64.StdEncoding.DecodeString(frame)
	if err != nil || len(raw) < 3 || raw[0] != 0xff || raw[1] != 0xd8 {
		return nil, fmt.Errorf("%w: qr scan frame must be a JPEG", ErrInvalid)
	}
	const maxFrame = 2 << 20
	if len(raw) > maxFrame {
		return nil, fmt.Errorf("%w: qr scan frame is larger than %d bytes", ErrInvalid, maxFrame)
	}
	return raw, nil
}

func (s *Service) pushRedroidCameraFrame(ctx context.Context, container string, jpeg []byte) error {
	dir, err := os.MkdirTemp("", "maclaw-qr-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "frame.jpg")
	if err := os.WriteFile(src, jpeg, 0o600); err != nil {
		return err
	}
	args, err := desktop.RedroidVirtualCameraPushArgs(container, src)
	if err != nil {
		return err
	}
	_, err = s.docker(ctx, args...)
	return err
}

func (s *Service) captureRedroidScreen(ctx context.Context, hostPort int) ([]byte, error) {
	return s.captureRedroidScreenAs(ctx, hostPort, false)
}

// captureRedroidScreenAs is one screencap of a device. Every capture is
// bounded: a hung adb must not hold the device lock, and the viewer with
// it, for the whole request. A background capture waits behind a person or
// a Computer Use shot instead of taking the device from them.
func (s *Service) captureRedroidScreenAs(ctx context.Context, hostPort int, background bool) ([]byte, error) {
	// A nil context is replaced here, before the lock and before the
	// timeout: both need a real context, and context.WithTimeout panics
	// on a nil parent.
	if ctx == nil {
		ctx = context.Background()
	}
	if hostPort <= 0 {
		return nil, fmt.Errorf("%w: android adb port is missing", ErrInvalid)
	}
	serial := desktop.RedroidADBSerial(hostPort)
	// One screencap at a time per serial. The GUI poll and a Computer Use
	// shot both land here; overlapping exec-out on one adb device splits
	// the PNG.
	unlock, err := s.lockADBSerialAs(ctx, serial, background)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// A background capture is bounded short: it must not hold the
	// device, and the viewer with it, for the whole request. A capture
	// a person or the bot's own work waits for gets the generous bound,
	// because a loaded host needs seconds for a screencap.
	timeout := redroidInteractiveCaptureTimeout
	if background {
		timeout = redroidCaptureTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, stderr, err := s.hostCommandBytes(ctx, desktop.RedroidScreencapArgs(hostPort)...)
	if err != nil {
		return nil, err
	}
	// stderr never joins the picture. Trailing whitespace is a legal PNG
	// byte, so this buffer is not TrimSpace'd.
	if !desktop.IsPNG(raw) {
		note := strings.TrimSpace(stderr)
		if note != "" && len(note) > 180 {
			note = note[:180]
		}
		if note != "" {
			return nil, fmt.Errorf("%w: android screencap is not a PNG: %s", ErrDocker, note)
		}
		return nil, fmt.Errorf("%w: android screencap is not a PNG", ErrDocker)
	}
	return raw, nil
}

// redroidViewerJPEGQuality is the live-view JPEG quality when the caller
// omits one. 75 sits in the 70–80 band: small enough to poll a 1920×1200
// tablet, sharp enough to tap.
const redroidViewerJPEGQuality = 75

// redroidViewerJPEGQualityOf reads the Hub frame request. An omitted
// format is jpeg; an omitted quality is redroidViewerJPEGQuality. A
// quality outside 70–80, or a format other than jpeg, is refused so the
// viewer cannot fall back to a 1920×1200 PNG: the PNG of an animating
// phone screen is an 878 KB picture against a 163 KB JPEG (measured on
// the production phone), and this route crosses the internet to the
// viewer.
func redroidViewerJPEGQualityOf(request map[string]any) (int, error) {
	format := ""
	if request != nil {
		format, _ = request["format"].(string)
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "jpg" {
		format = "jpeg"
	}
	if format != "" && format != "jpeg" {
		return 0, fmt.Errorf("%w: viewer frame format must be jpeg", ErrInvalid)
	}
	if request == nil || request["quality"] == nil {
		return redroidViewerJPEGQuality, nil
	}
	var quality int
	switch q := request["quality"].(type) {
	case float64:
		quality = int(q)
	case int:
		quality = q
	case int64:
		quality = int(q)
	default:
		return 0, fmt.Errorf("%w: viewer jpeg quality must be 70-80", ErrInvalid)
	}
	if quality < 70 || quality > 80 {
		return 0, fmt.Errorf("%w: viewer jpeg quality must be 70-80", ErrInvalid)
	}
	return quality, nil
}

// redroidViewerJPEG turns a verified screencap PNG into the frame the
// 电脑-tab polls. The PNG signature is checked again here so a caller
// that skipped capture cannot emit a JPEG from arbitrary bytes.
func redroidViewerJPEG(raw []byte, quality int) ([]byte, error) {
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, fmt.Errorf("%w: android screencap is not a PNG", ErrDocker)
	}
	if quality < 70 || quality > 80 {
		return nil, fmt.Errorf("%w: viewer jpeg quality must be 70-80", ErrInvalid)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: android screencap png: %v", ErrDocker, err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("%w: android viewer jpeg: %v", ErrDocker, err)
	}
	return buf.Bytes(), nil
}

func (s *Service) redroidScreenResult(view redroidDisplay) map[string]any {
	return map[string]any{
		"ok":               true,
		"desktop_type":     view.DesktopType,
		"device":           desktop.BotDesktopTypeLabel(view.DesktopType),
		"device_name":      desktop.BotDesktopTypeName(view.DesktopType),
		"orientation":      string(view.Orientation),
		"orientation_name": desktop.BotDesktopOrientationName(view.DesktopType, string(view.Orientation)),
		"width":            view.Width,
		"height":           view.Height,
		"scale":            1.0,
		"display":          view.Serial,
	}
}

// hostCommand runs a host binary (adb). It is not docker: Run stays the
// docker runner so Linux desktop tests keep seeing only docker argv.
// Text only. A PNG or JPEG must use hostCommandBytes: this path may
// merge stderr and TrimSpace.
func (s *Service) hostCommand(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("%w: host command is empty", ErrInvalid)
	}
	if s != nil && s.RunHost != nil {
		return s.RunHost(ctx, args...)
	}
	return defaultRunBinary(ctx, args[0], args[1:])
}

// hostCommandInterruptible runs one host binary and kills it when ctx ends.
// hostCommand cannot do that: a test replaces RunHost, and that replacement
// is a function, not a process. A wheel that has already given the finger up
// still has to get the device back, or the next notch and the frame poll
// wait behind an adb shell that ignored the cancelled context.
func (s *Service) hostCommandInterruptible(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("%w: host command is empty", ErrInvalid)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s != nil && s.RunHost != nil {
		return runHostUntilContext(ctx, s.RunHost, args...)
	}
	return defaultRunBinaryInterruptible(ctx, args[0], args[1:])
}

// runHostUntilContext runs a stubbed host command on the caller's context
// and abandons it when that context ends. The stub is not a process, so it
// cannot be killed; leaving it running would keep the device lock. The
// caller gets ctx.Err and can release the device. The stub still sees the
// cancel and is expected to return.
func runHostUntilContext(ctx context.Context, run func(context.Context, ...string) (string, error), args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type hostResult struct {
		text string
		err  error
	}
	done := make(chan hostResult, 1)
	go func() {
		text, err := run(ctx, args...)
		done <- hostResult{text: text, err: err}
	}()
	select {
	case result := <-done:
		return result.text, result.err
	case <-ctx.Done():
		// A stub that already finished wins. The freezer puts share this
		// path: a settings row that landed in the same instant the 15s
		// budget ended must not be retried as a failure. The result channel
		// is buffered, so a send that happened before this case is taken
		// is still here. A stub that is still running is abandoned.
		// Production does not use this path; defaultRunBinaryInterruptible
		// kills the process.
		select {
		case result := <-done:
			return result.text, result.err
		default:
			return "", ctx.Err()
		}
	}
}

// defaultRunBinaryInterruptible starts a host binary and kills the process
// when ctx ends, including a child that survived CommandContext. Production
// adb is that child often enough that a timed-out swipe must not keep the
// device. The returned error is ctx.Err once the process is gone.
func defaultRunBinaryInterruptible(ctx context.Context, name string, args []string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n\x00") {
		return "", fmt.Errorf("%w: host command is invalid", ErrInvalid)
	}
	cmd := exec.Command(name, args...)
	out := newDockerOutput(args)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("%w: %s", ErrDocker, err.Error())
	}
	waited := make(chan error, 1)
	go func() {
		waited <- cmd.Wait()
	}()
	select {
	case err := <-waited:
		text := strings.TrimSpace(out.String())
		if err != nil {
			if text == "" {
				text = err.Error()
			}
			return text, fmt.Errorf("%w: %s", ErrDocker, text)
		}
		return text, nil
	case <-ctx.Done():
		killHostProcess(cmd)
		<-waited
		return strings.TrimSpace(out.String()), fmt.Errorf("%w: %w", ErrDocker, ctx.Err())
	}
}

// killHostProcess stops a host binary and the children it started. adb
// shell on Windows does not die with the parent, so Kill on the parent
// alone leaves the device lock held by a process nobody is waiting for.
func killHostProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := killHostProcessTree(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
	}
}

// hostCommandBytes runs a host binary and returns stdout untouched.
// stderr is the second result and is never appended to stdout.
func (s *Service) hostCommandBytes(ctx context.Context, args ...string) ([]byte, string, error) {
	if len(args) == 0 {
		return nil, "", fmt.Errorf("%w: host command is empty", ErrInvalid)
	}
	if s != nil && s.RunHostBytes != nil {
		return s.RunHostBytes(ctx, args...)
	}
	// A test that only stubs the text runner still has to supply the
	// picture. Those bytes are not TrimSpace'd here. Production leaves
	// both hooks nil and uses the binary runner.
	if s != nil && s.RunHost != nil {
		text, err := s.RunHost(ctx, args...)
		return []byte(text), "", err
	}
	return defaultRunBinaryBytes(ctx, args[0], args[1:])
}

// lockADBSerial serializes host adb work for one device. GUI frame polls
// and Computer Use screenshots share the serial, so they must not exec-out
// screencap at the same time. A different serial is not blocked.
func (s *Service) lockADBSerial(ctx context.Context, serial string) (func(), error) {
	return s.lockADBSerialAs(ctx, serial, false)
}

// lockADBSerialAs serializes host adb work for one device. A background
// capture (the frame refresh behind a viewer poll) waits while an
// interactive request is queued: the picture is worth a moment of delay,
// a tap is not.
func (s *Service) lockADBSerialAs(ctx context.Context, serial string, background bool) (func(), error) {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil, fmt.Errorf("%w: android adb serial is missing", ErrInvalid)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return func() {}, nil
	}
	s.adbSerialMu.Lock()
	if s.adbSerials == nil {
		s.adbSerials = map[string]*adbSerialGate{}
	}
	gate := s.adbSerials[serial]
	if gate == nil {
		gate = &adbSerialGate{}
		s.adbSerials[serial] = gate
	}
	s.adbSerialMu.Unlock()
	if err := gate.acquire(ctx, background); err != nil {
		return nil, err
	}
	return gate.release, nil
}

// adbGatePoll is how often a waiter looks at the gate again.
const adbGatePoll = 5 * time.Millisecond

// adbSerialGate serializes the adb work of one device. The GUI frame poll,
// the background frame refresh and a Computer Use shot share the serial, so
// they must not exec-out screencap at the same time. A background waiter
// never takes the device while an interactive request is queued.
type adbSerialGate struct {
	mu          sync.Mutex
	held        bool
	interactive int
	background  int
}

// acquire takes the device and returns the release func. A background
// waiter waits while an interactive request is queued; an interactive
// waiter takes the device as soon as it is free.
func (g *adbSerialGate) acquire(ctx context.Context, background bool) error {
	g.mu.Lock()
	if background {
		g.background++
	} else {
		g.interactive++
	}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		if background {
			g.background--
		} else {
			g.interactive--
		}
		g.mu.Unlock()
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if !g.held && (!background || g.interactive == 0) {
			g.held = true
			g.mu.Unlock()
			return nil
		}
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(adbGatePoll):
		}
	}
}

func (g *adbSerialGate) release() {
	g.mu.Lock()
	g.held = false
	g.mu.Unlock()
}
