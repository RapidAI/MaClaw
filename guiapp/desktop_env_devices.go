package guiapp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

const (
	// desktopEnvDeviceMacOS is the computer's own screen.
	desktopEnvDeviceMacOS = "macos"
	// desktopEnvTargetHost names the macOS console of a registered computer.
	desktopEnvTargetHost = "host"
	// desktopEnvNameLimit is the longest name a computer may carry.
	desktopEnvNameLimit = 80
)

// desktopEnvDeviceState is one registered computer as the state file keeps
// it: the hub credentials, the local auth token and the name the owner sees
// on the hub.
type desktopEnvDeviceState struct {
	Device    string               `json:"device"`
	Name      string               `json:"name,omitempty"`
	Account   string               `json:"account,omitempty"`
	Simulator string               `json:"simulator,omitempty"`
	Token     string               `json:"token,omitempty"`
	Creds     edgelink.Credentials `json:"creds"`
}

// desktopEnvDevice is one computer registration this process serves. Every
// registration (hub + device kind) has its own credentials, its own local
// port and its own hub tunnel, so one GUI process can serve multiple hubs
// simultaneously while sharing the single physical screen seat lock.
type desktopEnvDevice struct {
	key   string
	kind  string
	state desktopEnvDeviceState

	ln     net.Listener
	server *http.Server
	link   *edgelinkRunner
}

// regKey is the stable map key for this device registration.
func (d *desktopEnvDevice) regKey() string {
	if d == nil {
		return ""
	}
	if d.key != "" {
		return d.key
	}
	return desktopEnvDeviceKind(d.kind)
}

// nodeID returns the Hub-assigned node ID for this registration.
func (d *desktopEnvDevice) nodeID() string {
	if d == nil {
		return ""
	}
	return strings.TrimSpace(d.state.Creds.NodeID)
}

// hubURL returns the normalized Hub URL for this registration.
func (d *desktopEnvDevice) hubURL() string {
	if d == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(d.state.Creds.HubURL), "/")
}

// serves is the device kind this computer answers for.
func (d *desktopEnvDevice) serves() string {
	if d == nil {
		return desktopEnvTargetHost
	}
	if d.kind == iosSimTargetKind {
		return iosSimTargetKind
	}
	return desktopEnvTargetHost
}

// addr is the local address this computer listens on.
func (d *desktopEnvDevice) addr() string {
	if d == nil || d.ln == nil {
		return ""
	}
	return d.ln.Addr().String()
}

// enrolled reports whether the hub knows this computer.
func (d *desktopEnvDevice) enrolled() bool {
	return d != nil && d.state.Creds.NodeID != "" && d.state.Creds.NodeSecret != ""
}

// refuses reports the request this computer cannot serve. A registered
// computer serves exactly one device.
func (d *desktopEnvDevice) refuses(requested string) error {
	if d == nil || requested == "" {
		return nil
	}
	if requested == d.serves() {
		return nil
	}
	return fmt.Errorf("this computer serves %s, not %s", desktopEnvDeviceLabel(d.serves()), requested)
}

// desktopEnvDeviceLabel names a device the way a person reads it.
func desktopEnvDeviceLabel(kind string) string {
	switch kind {
	case iosSimTargetKind:
		return "the iOS Simulator"
	case desktopEnvTargetHost:
		return "the macOS console"
	}
	return kind
}

// desktopEnvDeviceKind canonicalizes a device kind. An empty kind is the
// computer's own screen.
func desktopEnvDeviceKind(kind string) string {
	kind = desktop.NormalizeDeviceKind(kind)
	if kind == "" {
		return desktopEnvDeviceMacOS
	}
	return kind
}

// hostPlatform is the platform of this machine. It is a seam for the tests.
func (s *desktopEnvService) hostPlatform() string {
	if s == nil {
		return runtime.GOOS
	}
	s.mu.Lock()
	goos := s.hostGOOS
	s.mu.Unlock()
	if goos == "" {
		return runtime.GOOS
	}
	return goos
}

// hubDeviceKind is the device kind the hub knows one computer by. The own
// screen of a machine that is not a Mac carries no kind: the hub reads an
// empty device kind as "this machine's own screen".
func (s *desktopEnvService) hubDeviceKind(kind string) string {
	return desktopEnvHubKind(s.hostPlatform(), kind)
}

// desktopEnvClaimDevices are the device kinds the hub issues enrollment
// codes for. A computer without a kind is the empty list the hub reads as
// "this machine's own screen"; its code comes back under an empty key.
func desktopEnvClaimDevices(goos string, kinds []string) []string {
	out := []string{}
	for _, kind := range kinds {
		hubKind := desktopEnvHubKind(goos, kind)
		if hubKind == "" {
			continue
		}
		seen := false
		for _, item := range out {
			if item == hubKind {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, hubKind)
		}
	}
	return out
}

// desktopEnvHubKind is the hub device kind of a computer kind on a machine
// with this platform: the own screen of a machine that is not a Mac has no
// kind.
func desktopEnvHubKind(goos, kind string) string {
	if desktopEnvDeviceKind(kind) == desktopEnvDeviceMacOS && goos != "darwin" {
		return ""
	}
	return desktopEnvDeviceKind(kind)
}

// desktopEnvRequestTarget reads the target a session request names. An empty
// target means "whatever this computer is".
func desktopEnvRequestTarget(raw string) string {
	target := strings.ToLower(strings.TrimSpace(raw))
	switch target {
	case "":
		return ""
	case "host", "macos", "desktop", "screen":
		return desktopEnvTargetHost
	case iosSimTargetKind, "ios", "simulator", "ios_sim":
		return iosSimTargetKind
	}
	return target
}

// device returns the computer of a kind. A new kind starts out empty: the
// caller fills in its credentials.
func (s *desktopEnvService) device(kind string) *desktopEnvDevice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deviceLocked(kind)
}

func (s *desktopEnvService) deviceLocked(kind string) *desktopEnvDevice {
	if s.devices == nil {
		s.devices = map[string]*desktopEnvDevice{}
	}
	kind = desktopEnvDeviceKind(kind)
	if dev, ok := s.devices[kind]; ok && dev != nil {
		return dev
	}
	dev := &desktopEnvDevice{key: kind, kind: kind}
	s.devices[kind] = dev
	return dev
}

// deviceForHubLocked returns (or creates) the registration slot for a given
// (hubURL, deviceKind). The default/first Hub uses the legacy plain kind key
// (e.g. "macos") for backwards compatibility; additional Hubs use
// "<hubURL>|<kind>" so multiple Hubs coexist without overwriting each other.
func (s *desktopEnvService) deviceForHubLocked(hub, kind string) *desktopEnvDevice {
	if s.devices == nil {
		s.devices = map[string]*desktopEnvDevice{}
	}
	kind = desktopEnvDeviceKind(kind)
	normHub := strings.TrimRight(strings.TrimSpace(hub), "/")
	if normHub != "" {
		// Reuse an existing registration already pointing to this exact hub + kind.
		for _, dev := range s.devices {
			if dev != nil && desktopEnvDeviceKind(dev.kind) == kind && edgelink.SameHubURL(dev.state.Creds.HubURL, normHub) {
				return dev
			}
		}
		// If the plain kind slot is empty or unassigned to another hub, use it.
		if existing, ok := s.devices[kind]; !ok || existing == nil || existing.state.Creds.HubURL == "" {
			if existing == nil {
				existing = &desktopEnvDevice{key: kind, kind: kind}
				s.devices[kind] = existing
			}
			return existing
		}
		// Otherwise allocate a dedicated multi-Hub slot.
		regKey := strings.ToLower(normHub) + "|" + kind
		if dev, ok := s.devices[regKey]; ok && dev != nil {
			return dev
		}
		dev := &desktopEnvDevice{key: regKey, kind: kind}
		s.devices[regKey] = dev
		return dev
	}
	return s.deviceLocked(kind)
}

func (s *desktopEnvService) deviceForHub(hub, kind string) *desktopEnvDevice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deviceForHubLocked(hub, kind)
}

// deviceList returns every computer in a stable order.
func (s *desktopEnvService) deviceList() []*desktopEnvDevice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deviceListLocked()
}

func (s *desktopEnvService) deviceListLocked() []*desktopEnvDevice {
	out := make([]*desktopEnvDevice, 0, len(s.devices))
	for _, dev := range s.devices {
		if dev != nil {
			out = append(out, dev)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].kind != out[j].kind {
			return out[i].kind < out[j].kind
		}
		return out[i].regKey() < out[j].regKey()
	})
	return out
}

// primaryDevice is the computer the tools page talks about first: the macOS
// console when it is registered, else the first registered computer.
func (s *desktopEnvService) primaryDevice() *desktopEnvDevice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.primaryDeviceLocked()
}

func (s *desktopEnvService) primaryDeviceLocked() *desktopEnvDevice {
	if dev, ok := s.devices[desktopEnvDeviceMacOS]; ok && dev != nil {
		return dev
	}
	list := s.deviceListLocked()
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

// listenDevice opens this computer's own local port.
func (s *desktopEnvService) listenDevice(dev *desktopEnvDevice) error {
	if s == nil || dev == nil {
		return errors.New("desktop environment is unavailable")
	}
	s.mu.Lock()
	if dev.ln != nil {
		s.mu.Unlock()
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.mu.Unlock()
		return err
	}
	srv := &http.Server{Handler: s.authFor(dev, s.deviceMux(dev)), ReadHeaderTimeout: 10 * time.Second}
	dev.ln = ln
	dev.server = srv
	s.syncServiceListenerLocked()
	s.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
	return nil
}

// stopDeviceListen closes this computer's local port.
func (s *desktopEnvService) stopDeviceListen(dev *desktopEnvDevice) {
	if s == nil || dev == nil {
		return
	}
	s.mu.Lock()
	srv := dev.server
	ln := dev.ln
	dev.server = nil
	dev.ln = nil
	s.syncServiceListenerLocked()
	s.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

// listen opens the local port of every registered computer.
func (s *desktopEnvService) listen() error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	devs := s.deviceList()
	if len(devs) == 0 {
		devs = []*desktopEnvDevice{s.device(desktopEnvDeviceMacOS)}
	}
	for _, dev := range devs {
		if err := s.listenDevice(dev); err != nil {
			return err
		}
	}
	return nil
}

// stopListen closes every local port.
func (s *desktopEnvService) stopListen() {
	for _, dev := range s.deviceList() {
		s.stopDeviceListen(dev)
	}
}

// syncServiceListenerLocked keeps the service-level listener handle on the
// computer the iOS Simulator code builds its viewer URLs from: the simulator
// computer when one is registered, otherwise the primary computer.
func (s *desktopEnvService) syncServiceListenerLocked() {
	if dev, ok := s.devices[iosSimTargetKind]; ok && dev != nil && dev.ln != nil {
		s.ln = dev.ln
		return
	}
	if dev := s.primaryDeviceLocked(); dev != nil {
		s.ln = dev.ln
		return
	}
	s.ln = nil
}

// deviceMux binds every route to one computer. A request that arrives on a
// port belongs to that computer alone.
func (s *desktopEnvService) deviceMux(dev *desktopEnvDevice) *http.ServeMux {
	mux := http.NewServeMux()
	wrap := func(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			fn(w, r.WithContext(context.WithValue(r.Context(), desktopEnvDeviceKey{}, dev)))
		}
	}
	mux.HandleFunc("/v1/desktops/ensure", wrap(s.handleEnsure))
	mux.HandleFunc("/v1/desktops/session", wrap(s.handleSession))
	mux.HandleFunc("/v1/desktops/view", wrap(s.handleView))
	mux.HandleFunc("/v1/desktops/screenshot", wrap(s.handleScreenshot))
	mux.HandleFunc("/v1/desktops/frame.jpg", wrap(s.handleFrame))
	mux.HandleFunc("/v1/desktops/app", wrap(s.handleApp))
	mux.HandleFunc("/v1/desktops/open", wrap(s.handleOpen))
	mux.HandleFunc("/v1/desktops/ctl", wrap(s.handleCtl))
	mux.HandleFunc("/v1/desktops/stop", wrap(s.handleStop))
	mux.HandleFunc("/v1/desktops/bot-release", wrap(s.handleBotRelease))
	mux.HandleFunc("/v1/desktops/bot-prune", wrap(s.handleBotPrune))
	mux.HandleFunc("/v1/desktops/tunnel/", wrap(s.handleTunnel))
	mux.HandleFunc("/v1/desktops/frame/", wrap(s.handleFrameTicket))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"kind":"gui-desktopd"}`))
	})
	// The Hub probes a node's desktopd at /v1/health (desktopdHealth) and
	// takes ok:true plus a short version from it. Without this route the
	// GUI node answered 404 and the Hub logged "probe empty" for it.
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"kind":"gui-desktopd","version":"gui-desktopd"}`))
	})
	return mux
}

// authFor guards one computer's port with that computer's own token.
func (s *desktopEnvService) authFor(dev *desktopEnvDevice, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/v1/desktops/frame/") {
			if strings.HasPrefix(r.URL.Path, "/v1/desktops/frame/") && !s.frameTicketOK(r) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		s.mu.Lock()
		token := ""
		if dev != nil {
			token = dev.state.Token
		}
		s.mu.Unlock()
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type desktopEnvDeviceKey struct{}

// deviceOf is the computer a request arrived on.
func (s *desktopEnvService) deviceOf(r *http.Request) *desktopEnvDevice {
	if r != nil {
		if dev, ok := r.Context().Value(desktopEnvDeviceKey{}).(*desktopEnvDevice); ok && dev != nil {
			return dev
		}
	}
	return s.primaryDevice()
}

// machineNameOf is this computer's name. It is read once and kept.
func (s *desktopEnvService) machineNameOf() string {
	if s == nil {
		return desktopEnvMachineName()
	}
	s.mu.Lock()
	name := s.machineName
	s.mu.Unlock()
	if name != "" {
		return name
	}
	name = desktopEnvMachineName()
	s.mu.Lock()
	if s.machineName == "" {
		s.machineName = name
	}
	name = s.machineName
	s.mu.Unlock()
	return name
}

// deviceName is the name the owner sees for one computer on the hub. It is
// the machine name; the simulator computer carries its kind so the two are
// told apart at a glance.
func (s *desktopEnvService) deviceName(kind string) string {
	machine := s.machineNameOf()
	if machine == "" {
		machine = "This Computer"
	}
	if desktopEnvDeviceKind(kind) == iosSimTargetKind {
		return desktopEnvTrimName(machine + " · iOS 模拟器")
	}
	return desktopEnvTrimName(machine)
}

// desktopEnvMachineName is this computer's name. macOS reports the system
// computer name; every other platform falls back to the host name.
func desktopEnvMachineName() string {
	if runtime.GOOS == "darwin" {
		if name := desktopEnvComputerName(); name != "" {
			return name
		}
	}
	if name, err := os.Hostname(); err == nil {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}

// desktopEnvComputerName asks macOS for the system computer name.
func desktopEnvComputerName() string {
	for _, key := range []string{"ComputerName", "LocalHostName"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		raw, err := desktopEnvNameRun(ctx, "scutil", "--get", key)
		cancel()
		if err != nil {
			continue
		}
		if name := strings.TrimSpace(string(raw)); name != "" {
			return name
		}
	}
	return ""
}

// desktopEnvNameRun is the seam of the macOS name lookup.
var desktopEnvNameRun = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return out, nil
}

// desktopEnvTrimName keeps a computer name inside the hub's length limit.
func desktopEnvTrimName(name string) string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) <= desktopEnvNameLimit {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:desktopEnvNameLimit]))
}
