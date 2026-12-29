package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

const desktopEnvStateFile = "desktop-env.json"

// DesktopEnvStatus is what the tools page shows. It never includes a secret.
type DesktopEnvStatus struct {
	Enabled    bool   `json:"enabled"`
	Status     string `json:"status"`
	HubURL     string `json:"hub_url,omitempty"`
	DefaultHub string `json:"default_hub,omitempty"`
	// Account is the email or phone this person knows the signed-in account
	// by. The internal user id is not shown here: the person cannot read it.
	Account     string `json:"account,omitempty"`
	NodeID      string `json:"node_id,omitempty"`
	Online      bool   `json:"online"`
	Occupied    bool   `json:"occupied"`
	Holder      string `json:"holder,omitempty"`
	Queue       int    `json:"queue"`
	Mode        string `json:"mode"`
	OS          string `json:"os"`
	Edition     string `json:"edition,omitempty"`
	Sessions    int    `json:"sessions"`
	Error       string `json:"error,omitempty"`
	FrameURL    string `json:"frame_url,omitempty"`
	Gap         string `json:"gap,omitempty"`
	SessionUser string `json:"session_user,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	AttachMode  string `json:"attach_mode,omitempty"`
	QueueReason string `json:"queue_reason,omitempty"`
	// Simulator fields describe a booted iOS Simulator on this Mac. They are
	// empty of secrets. Reason is the tools-page explanation when the target
	// cannot be used. sim_* names are what the computer tab already reads.
	Simulator        string `json:"simulator,omitempty"`
	SimUDID          string `json:"sim_udid,omitempty"`
	SimReady         bool   `json:"sim_ready"`
	SimReason        string `json:"sim_reason,omitempty"`
	SimulatorOK      bool   `json:"simulator_ok"`
	SimulatorUDID    string `json:"simulator_udid,omitempty"`
	SimulatorName    string `json:"simulator_name,omitempty"`
	SimulatorRuntime string `json:"simulator_runtime,omitempty"`
	SimulatorReason  string `json:"simulator_reason,omitempty"`
	// SimulatorDevices lists every booted iOS Simulator. A single entry is
	// also copied into SimulatorUDID. SimulatorShutdown names devices that
	// exist but are not running; inspect never boots them.
	SimulatorDevices  []DesktopEnvSimDevice `json:"simulator_devices,omitempty"`
	SimulatorShutdown []string              `json:"simulator_shutdown,omitempty"`
	SimGesture        bool                  `json:"sim_gesture"`
	SimulatorGesture  bool                  `json:"simulator_gesture"`
	// ClaimAccount is the account the last registration named.
	ClaimAccount string `json:"claim_account,omitempty"`
	// VerifyRequired is true when the hub asked for a verification code
	// before it issues enrollment codes.
	VerifyRequired bool `json:"verify_required,omitempty"`
	// VerifySentTo is the masked address the verification code went to.
	VerifySentTo string `json:"verify_sent_to,omitempty"`
	// MachineName is the name this computer carries on the hub.
	MachineName string `json:"machine_name,omitempty"`
	// AuthRequired is true when a bot waits for the person on this
	// computer to authorize something it cannot do by itself.
	AuthRequired bool `json:"auth_required,omitempty"`
	// AuthRequestID identifies that request.
	AuthRequestID string `json:"auth_request_id,omitempty"`
	// AuthTitle is the headline the person reads.
	AuthTitle string `json:"auth_title,omitempty"`
	// AuthReason is the reason the bot gave.
	AuthReason string `json:"auth_reason,omitempty"`
	// AuthDevice is the computer the request arrived on.
	AuthDevice string `json:"auth_device,omitempty"`
	// AuthRequestedAt is when the request arrived.
	AuthRequestedAt string `json:"auth_requested_at,omitempty"`
	// Devices lists every computer this process registered. One entry is
	// one node on the hub.
	Devices []DesktopEnvDevice `json:"devices,omitempty"`
}

// DesktopEnvDevice is one computer this GUI registered on the hub.
type DesktopEnvDevice struct {
	// Device is what the computer drives: "macos" or "ios_simulator".
	Device string `json:"device"`
	// NodeID is the hub node of this computer.
	NodeID string `json:"node_id"`
	// Name is the machine name the owner sees.
	Name string `json:"name"`
	// Online is true while the tunnel of this computer is up.
	Online bool `json:"online"`
	// Active is true while a bot holds this computer.
	Active bool `json:"active"`
	// Simulator is the booted iOS Simulator this computer drives.
	Simulator string `json:"simulator,omitempty"`
}

// DesktopEnvSimDevice is one booted iOS Simulator the computer tab can pick.
type DesktopEnvSimDevice struct {
	UDID    string `json:"udid"`
	Name    string `json:"name"`
	Runtime string `json:"runtime,omitempty"`
}

type desktopEnvPrefs struct {
	Enabled bool   `json:"enabled"`
	HubURL  string `json:"hub_url,omitempty"`
}

// desktopEnvService is the GUI-hosted desktopd. It serves only this machine,
// reverse-registers to Hub, and reuses Computer Use capture and input. One
// process can register several computers: each has its own credentials,
// its own local port and its own hub tunnel.
type desktopEnvService struct {
	app *App
	mu  sync.Mutex
	// stateMu serializes the state file. The snapshot is taken while it
	// is held, so an enroll that copied the old prefs cannot write them
	// back over a disable that already landed.
	stateMu sync.Mutex
	// ln is the listener the iOS Simulator code builds its viewer URLs
	// from. It follows the simulator computer when one is registered and
	// the primary computer otherwise; device code reads its own address
	// from the device.
	ln       net.Listener
	devices  map[string]*desktopEnvDevice
	lock     *desktopenv.Locker
	sessions *desktopSessionBook
	policy   desktopenv.PlatformPolicy
	input    guiautomation.InputSimulator
	simRun   iosSimRunner
	simGOOS  string
	tickets  map[string]frameTicket
	// liveFrames are the viewer pages' last frame and generation, keyed by
	// ticket and page id, so each answer can carry only changed tiles.
	liveFrames map[string]*desktopEnvLiveState
	prefs    desktopEnvPrefs
	status   string
	errText  string
	since    time.Time
	// machineName is this computer's name on the hub.
	machineName string
	// hostGOOS is the platform of this machine. It is a seam for the tests.
	hostGOOS string
	// claim is the registration that waits for a verification code.
	claim desktopEnvClaimState
	// retired are nodes the hub still has after a newer registration of
	// the same computer replaced them. The new computer is kept; these
	// are removed when the hub accepts the delete.
	retired    []desktopEnvRetiredNode
	retiredTry time.Time
	// authMu guards authRequests.
	authMu sync.Mutex
	// authRequests are the authorizations bots asked the person for.
	authRequests map[string]*desktopEnvAuthRequest
}

func (a *App) desktopEnv() *desktopEnvService {
	if a == nil {
		return nil
	}
	a.desktopEnvOnce.Do(func() {
		policy := detectDesktopEnvPolicy()
		svc := &desktopEnvService{
			app:      a,
			lock:     desktopenv.NewLocker(policy),
			sessions: newDesktopSessionBook(platformSessionHost()),
			policy:   policy,
			input:    guiautomation.NewInputSimulator(),
			status:   desktopenv.StatusOffline,
			devices:  map[string]*desktopEnvDevice{},
		}
		svc.load()
		a.desktopEnvSvc = svc
	})
	return a.desktopEnvSvc
}

// startDesktopEnv brings every registered computer back at process start.
// desktopEnv() is lazy otherwise: after a restart the edge tunnel stayed down
// until something called GetDesktopEnvStatus, so the Hub saw the node offline
// and every desktop handoff answered 502 (a black 电脑 tab).
func (a *App) startDesktopEnv() {
	if a == nil {
		return
	}
	go func() {
		_ = a.desktopEnv()
	}()
}

// GetDesktopEnvStatus is the tools-page snapshot.
func (a *App) GetDesktopEnvStatus() DesktopEnvStatus {
	svc := a.desktopEnv()
	if svc == nil {
		sim := inspectIOSSimulator(context.Background(), runtime.GOOS, nil)
		return DesktopEnvStatus{
			Status:          desktopenv.StatusOffline,
			Mode:            desktopenv.ModeQueue,
			OS:              runtime.GOOS,
			SimulatorReason: simulatorNote(sim),
		}
	}
	svc.kickRetiredRetry()
	return svc.snapshot()
}

// SetDesktopEnvEnabled turns the built-in desktopd on or off.
// Turning it off unregisters every computer and releases every occupancy.
func (a *App) SetDesktopEnvEnabled(enabled bool, hubURL, code string) (DesktopEnvStatus, error) {
	svc := a.desktopEnv()
	if svc == nil {
		return DesktopEnvStatus{}, errors.New("desktop environment is unavailable")
	}
	if !enabled {
		if err := svc.disable(context.Background()); err != nil {
			return svc.snapshot(), err
		}
		return svc.snapshot(), nil
	}
	if err := svc.enable(context.Background(), hubURL, code); err != nil {
		return svc.snapshot(), err
	}
	return svc.snapshot(), nil
}

// RegisterDesktopEnv registers this computer with a hub as a private
// computer of the named account, the way a private bot registers. The hub
// issues one enrollment code per computer, so a macOS console and an iOS
// Simulator become two computers with two node ids.
func (a *App) RegisterDesktopEnv(hubURL, account string, devices []string) (DesktopEnvStatus, error) {
	svc := a.desktopEnv()
	if svc == nil {
		return DesktopEnvStatus{}, errors.New("desktop environment is unavailable")
	}
	if err := svc.register(context.Background(), hubURL, account, devices); err != nil {
		return svc.snapshot(), err
	}
	return svc.snapshot(), nil
}

// VerifyDesktopEnvRegistration finishes a registration the hub asked a
// verification code for. The code proves the account may be named.
func (a *App) VerifyDesktopEnvRegistration(code string) (DesktopEnvStatus, error) {
	svc := a.desktopEnv()
	if svc == nil {
		return DesktopEnvStatus{}, errors.New("desktop environment is unavailable")
	}
	if err := svc.verifyRegistration(context.Background(), code); err != nil {
		return svc.snapshot(), err
	}
	return svc.snapshot(), nil
}

// ResolveDesktopEnvAuth answers an authorization a bot asked the person
// on this computer for. The person does the privileged action
// themselves; the GUI only carries the answer back to the bot.
func (a *App) ResolveDesktopEnvAuth(requestID string, granted bool) (DesktopEnvStatus, error) {
	svc := a.desktopEnv()
	if svc == nil {
		return DesktopEnvStatus{}, errors.New("desktop environment is unavailable")
	}
	if err := svc.resolveAuthRequest(requestID, granted); err != nil {
		return svc.snapshot(), err
	}
	return svc.snapshot(), nil
}

func (s *desktopEnvService) snapshot() DesktopEnvStatus {
	if s == nil {
		return DesktopEnvStatus{Status: desktopenv.StatusOffline}
	}
	signed := s.signedInAccount()
	account := signed.id
	session := s.heldSession(account, "")
	host, hostHeld := s.hostOccupant(account)
	seat, mode, reason, seated := osSession{}, "", "", false
	if s.sessions != nil {
		seat, mode, reason, seated = s.sessions.status()
	}
	sim := s.iosSim()
	s.mu.Lock()
	hub := strings.TrimSpace(s.prefs.HubURL)
	if hub == "" {
		hub = s.defaultHub()
	}
	enabled := s.prefs.Enabled
	status := s.status
	errText := s.errText
	retiredLeft := len(s.retired) > 0
	claim := s.claim
	primaryAddr, primaryNode := "", ""
	if primary := s.primaryDeviceLocked(); primary != nil {
		primaryAddr = primary.addr()
		primaryNode = primary.state.Creds.NodeID
	}
	devices := make([]DesktopEnvDevice, 0, len(s.devices))
	online := false
	for _, dev := range s.deviceListLocked() {
		devOnline := dev.link != nil && dev.link.online()
		if devOnline {
			online = true
		}
		devices = append(devices, DesktopEnvDevice{
			Device:    dev.kind,
			NodeID:    dev.state.Creds.NodeID,
			Name:      dev.state.Name,
			Online:    devOnline,
			Active:    s.deviceActiveLocked(dev),
			Simulator: dev.state.Simulator,
		})
	}
	s.mu.Unlock()
	// A later registration clears the stored sentence. The old node is
	// still on the hub until a delete is accepted, so the page keeps
	// saying so. A newer failure is more specific and stays in front.
	if errText == "" && retiredLeft {
		errText = errDesktopEnvPreviousRegistration.Error()
	}
	queueAccount, queueUser, queueSession := account, session.User, session.ID
	if hostHeld {
		queueAccount, queueUser, queueSession = host.Account, host.User, host.Session
	}
	out := DesktopEnvStatus{
		Enabled:           enabled,
		Status:            status,
		HubURL:            hub,
		DefaultHub:        s.defaultHub(),
		Account:           signed.contact(),
		NodeID:            primaryNode,
		Online:            online,
		Occupied:          hostHeld,
		Holder:            host.BotID,
		Queue:             s.lock.QueueDepth(queueAccount, queueUser, queueSession),
		Mode:              s.policy.Mode(),
		OS:                s.policy.OS,
		Edition:           s.policy.Edition,
		Sessions:          s.policy.InteractiveSessions,
		Error:             errText,
		Gap:               desktopEnvGap(s.policy, seated && seat.ID != "", mode, reason),
		SessionUser:       seat.User,
		SessionID:         seat.ID,
		AttachMode:        mode,
		QueueReason:       reason,
		Simulator:         sim.Name,
		SimUDID:           sim.UDID,
		SimReady:          sim.Available,
		SimReason:         simulatorNote(sim),
		SimulatorOK:       sim.Available,
		SimulatorUDID:     sim.UDID,
		SimulatorName:     sim.Name,
		SimulatorRuntime:  sim.Runtime,
		SimulatorReason:   simulatorNote(sim),
		SimulatorGesture:  sim.Gesture,
		SimulatorDevices:  simDevicesJSON(sim.Devices),
		SimulatorShutdown: sim.Shutdown,
		SimGesture:        sim.Gesture,
		ClaimAccount:      claim.Account,
		VerifyRequired:    claim.Pending,
		VerifySentTo:      claim.SentTo,
		MachineName:       s.machineNameOf(),
		Devices:           devices,
	}
	if req := s.pendingAuthRequest(); req != nil {
		out.AuthRequired = true
		out.AuthRequestID = req.ID
		out.AuthTitle = req.Title
		out.AuthReason = req.Reason
		out.AuthDevice = req.Device
		out.AuthRequestedAt = req.CreatedAt.Format(time.RFC3339)
	}
	if online {
		out.Status = desktopenv.StatusOnline
		if hostHeld {
			out.Status = desktopenv.StatusOccupied
		}
	} else if out.Status == desktopenv.StatusOnline || out.Status == desktopenv.StatusOccupied {
		// Enrollment stores "online" and never takes it back. The tools
		// page was still green after the tunnel dropped, while the
		// computer row said offline.
		out.Status = desktopenv.StatusOffline
	}
	if primaryAddr != "" {
		out.FrameURL = "http://" + primaryAddr + "/v1/desktops/frame.jpg"
	}
	return out
}

// hostOccupant is the bot driving this machine's own screen. The simulator
// is the other computer: counting its hold here marks the screen taken and
// leaves the tools page with nobody to name.
func (s *desktopEnvService) hostOccupant(account string) (desktopenv.Hold, bool) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false
	}
	var other desktopenv.Hold
	otherOK := false
	for _, hold := range s.lock.Holds() {
		if hold.User == iosSimSessionUser {
			continue
		}
		if account != "" && hold.Account == account {
			return hold, true
		}
		if !otherOK {
			other = hold
			otherOK = true
		}
	}
	return other, otherOK
}

// deviceActiveLocked reports whether a bot holds this computer right now.
func (s *desktopEnvService) deviceActiveLocked(dev *desktopEnvDevice) bool {
	if s == nil || dev == nil || s.lock == nil {
		return false
	}
	for _, hold := range s.lock.Holds() {
		if dev.kind == iosSimTargetKind {
			if hold.User == iosSimSessionUser {
				return true
			}
			continue
		}
		if hold.User != iosSimSessionUser {
			return true
		}
	}
	return false
}

func (s *desktopEnvService) defaultHub() string {
	if s == nil || s.app == nil {
		return ""
	}
	return strings.TrimRight(s.app.PeekRemoteHubURLTrimmed(), "/")
}

// account is the internal id the session lock uses. The tools page shows
// signedInAccount.contact instead: a person knows the email or phone, not this id.
func (s *desktopEnvService) account() string {
	return s.signedInAccount().id
}

func (s *desktopEnvService) statePath() string {
	base := ""
	if s != nil && s.app != nil {
		base = s.app.GetDataDir()
	}
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, desktopEnvStateFile)
}

// load reads the state file. A file from before multi-computer
// registration held one computer; it becomes this computer's own screen.
func (s *desktopEnvService) load() {
	raw, err := os.ReadFile(s.statePath())
	if err != nil {
		return
	}
	var stored struct {
		Prefs   desktopEnvPrefs                  `json:"prefs"`
		Devices map[string]desktopEnvDeviceState `json:"devices"`
		Claim   desktopEnvClaimState             `json:"claim"`
		Retired []desktopEnvRetiredNode          `json:"retired"`
		Creds   edgelink.Credentials             `json:"creds"`
		Token   string                           `json:"token"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return
	}
	devices := map[string]desktopEnvDeviceState{}
	for kind, state := range stored.Devices {
		if state.Device == "" {
			state.Device = kind
		}
		devices[kind] = state
	}
	if len(devices) == 0 && strings.TrimSpace(stored.Creds.NodeID) != "" {
		devices[desktopEnvDeviceMacOS] = desktopEnvDeviceState{
			Device: desktopEnvDeviceMacOS,
			Token:  stored.Token,
			Creds:  stored.Creds,
		}
	}
	names := map[string]string{}
	for kind := range devices {
		names[kind] = s.deviceName(kind)
	}
	s.mu.Lock()
	s.prefs = stored.Prefs
	s.claim = stored.Claim
	s.retired = stored.Retired
	if len(s.retired) > 0 {
		s.errText = errDesktopEnvPreviousRegistration.Error()
	}
	for kind, state := range devices {
		dev := s.deviceLocked(kind)
		dev.state = state
		if strings.TrimSpace(dev.state.Name) == "" {
			dev.state.Name = names[kind]
		}
	}
	enabled := s.prefs.Enabled
	retired := len(s.retired)
	s.mu.Unlock()
	if retired > 0 && !testing.Testing() {
		go s.retryRetiredNodes(context.Background())
	}
	if !enabled {
		return
	}
	for _, dev := range s.deviceList() {
		if !dev.enrolled() {
			continue
		}
		go func(d *desktopEnvDevice) {
			_ = s.reconnectDevice(context.Background(), d)
		}(dev)
	}
}

// writeState keeps every registered computer. One entry is one node.
func (s *desktopEnvService) writeState() error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.mu.Lock()
	payload := struct {
		Prefs   desktopEnvPrefs                  `json:"prefs"`
		Devices map[string]desktopEnvDeviceState `json:"devices"`
		Claim   desktopEnvClaimState             `json:"claim,omitempty"`
		Retired []desktopEnvRetiredNode          `json:"retired,omitempty"`
	}{Prefs: s.prefs, Devices: map[string]desktopEnvDeviceState{}, Claim: s.claim, Retired: append([]desktopEnvRetiredNode(nil), s.retired...)}
	for kind, dev := range s.devices {
		if dev == nil {
			continue
		}
		if dev.state.Creds.NodeID == "" && dev.state.Token == "" {
			continue
		}
		payload.Devices[kind] = dev.state
	}
	path := s.statePath()
	s.mu.Unlock()
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
