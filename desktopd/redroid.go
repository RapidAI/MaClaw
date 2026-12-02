package desktopd

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// redroidBootWait is how long adb connect and boot_completed may take after
// docker start. redroid's first boot is slower than a later start; the
// caller context can still cancel earlier.
const redroidBootWait = 3 * time.Minute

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

func (s *Service) openRedroidUnlocked(ctx context.Context, spec Spec, resolved desktop.RedroidResolved) (Session, error) {
	current, err := s.inspectRedroid(ctx, resolved.Container)
	if err != nil {
		return Session{}, err
	}
	if reason := redroidRecreateReason(current, resolved); reason != "" {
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
		if _, err := s.docker(ctx, "rm", "-f", resolved.Container); err != nil && !missingObject(err) {
			return Session{}, err
		}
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
	if err := s.connectRedroidADB(ctx, resolved); err != nil {
		return Session{}, err
	}
	s.noteBotOwner(spec)
	s.rememberRedroidDisplay(spec, resolved)
	log.Printf("[desktopd] redroid ready tenant=%s user=%s bot=%s kind=%s serial=%s",
		spec.TenantID, spec.UserID, spec.BotID, resolved.Kind, desktop.RedroidADBSerial(resolved.ADBPort))
	return Session{
		Display:   desktop.RedroidADBSerial(resolved.ADBPort),
		Container: resolved.Container,
		State:     "running",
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
}

const redroidInspectFormat = `{{.State.Running}}|{{index .Config.Labels "` + desktop.RedroidImageLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidDeviceLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidOrientationLabel + `"}}|{{index .Config.Labels "` + desktop.RedroidADBPortLabel + `"}}`

func (s *Service) inspectRedroid(ctx context.Context, name string) (redroidState, error) {
	out, callErr := s.docker(ctx, "inspect", "--format", redroidInspectFormat, name)
	if callErr != nil {
		if missingObject(callErr) || missingObject(fmt.Errorf("%s", out)) {
			return redroidState{}, nil
		}
		return redroidState{}, callErr
	}
	parts := strings.SplitN(strings.TrimSpace(out), "|", 5)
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
	return state, nil
}

// redroidRecreateReason replaces a container whose device kind, image, or
// published adb port no longer matches. Orientation is applied live over
// adb, so a rotation does not recreate. A missing container is created, not
// recreated.
func redroidRecreateReason(current redroidState, resolved desktop.RedroidResolved) string {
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
	return ""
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
	args, err := desktop.RedroidRunArgs(resolved, bind)
	if err != nil {
		return err
	}
	return s.runRedroidArgs(ctx, args)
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
// adbd, waits until Android reports boot_completed, then applies the stored
// orientation. A second open of an already-connected serial is a no-op.
func (s *Service) connectRedroidADB(ctx context.Context, resolved desktop.RedroidResolved) error {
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
	return nil
}

func redroidConnectOK(out string) bool {
	text := strings.ToLower(strings.TrimSpace(out))
	return strings.Contains(text, "connected to") || strings.Contains(text, "already connected")
}

// redroidDisplay is the device class and rotation a bot can read. It is
// updated when the container opens and again after a rotation, so a later
// screen_info does not have to wait on adb.
type redroidDisplay struct {
	DesktopType string
	Kind        desktop.RedroidDeviceKind
	Orientation desktop.RedroidOrientation
	Width       int
	Height      int
	Serial      string
	Container   string
	ADBPort     int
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
	s.redroidDisplays[redroidDisplayKey(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID))] = redroidDisplay{
		DesktopType: resolved.Spec.DesktopType,
		Kind:        resolved.Kind,
		Orientation: resolved.Orient,
		Width:       w,
		Height:      h,
		Serial:      desktop.RedroidADBSerial(resolved.ADBPort),
		Container:   resolved.Container,
		ADBPort:     resolved.ADBPort,
	}
	s.redroidMu.Unlock()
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

// redroidScreenCtl answers screen_info, and a rotation, for one bot's redroid
// container. Linux displays never reach here: they have no remembered redroid
// display, and the supervisor still answers their screen op.
func (s *Service) redroidScreenCtl(ctx context.Context, spec Spec, request map[string]any) (map[string]any, bool, error) {
	if spec.BotID == "" || request == nil {
		return nil, false, nil
	}
	op, _ := request["op"].(string)
	if strings.TrimSpace(op) == desktop.CtlQRScan {
		return s.redroidQRScan(ctx, spec, request)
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
		view, _ = s.redroidDisplayOf(spec.TenantID, desktopUser)
	}
	want := strings.TrimSpace(fmt.Sprint(request["orientation"]))
	if want == "" || want == "<nil>" {
		return s.redroidScreenResult(view), true, nil
	}
	orient, err := desktop.NormalizeRedroidOrientation(view.Kind, want)
	if err != nil {
		return nil, true, err
	}
	if orient == view.Orientation {
		return s.redroidScreenResult(view), true, nil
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
	return s.redroidScreenResult(view), true, nil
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
	out, err := s.hostCommand(ctx, desktop.RedroidScreencapArgs(hostPort)...)
	if err != nil {
		return nil, err
	}
	raw := []byte(out)
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, fmt.Errorf("%w: android screencap is not a PNG", ErrDocker)
	}
	return raw, nil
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
func (s *Service) hostCommand(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("%w: host command is empty", ErrInvalid)
	}
	if s != nil && s.RunHost != nil {
		return s.RunHost(ctx, args...)
	}
	return defaultRunBinary(ctx, args[0], args[1:])
}
