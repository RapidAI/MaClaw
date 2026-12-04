package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	Account    string `json:"account,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	Online     bool   `json:"online"`
	Occupied   bool   `json:"occupied"`
	Holder     string `json:"holder,omitempty"`
	Queue      int    `json:"queue"`
	Mode       string `json:"mode"`
	OS         string `json:"os"`
	Edition    string `json:"edition,omitempty"`
	Sessions   int    `json:"sessions"`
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
	SimGesture       bool                  `json:"sim_gesture"`
	SimulatorGesture bool                  `json:"simulator_gesture"`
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
// reverse-registers to Hub, and reuses Computer Use capture and input.
type desktopEnvService struct {
	app      *App
	mu       sync.Mutex
	ln       net.Listener
	server   *http.Server
	link     *edgelinkRunner
	lock     *desktopenv.Locker
	sessions *desktopSessionBook
	policy   desktopenv.PlatformPolicy
	input    guiautomation.InputSimulator
	simRun   iosSimRunner
	simGOOS  string
	token    string
	tickets  map[string]frameTicket
	creds    edgelink.Credentials
	prefs    desktopEnvPrefs
	status   string
	errText  string
	since    time.Time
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
		}
		svc.load()
		a.desktopEnvSvc = svc
	})
	return a.desktopEnvSvc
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
	return svc.snapshot()
}

// SetDesktopEnvEnabled turns the built-in desktopd on or off.
// Turning it off unregisters and releases every occupancy.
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

func (s *desktopEnvService) snapshot() DesktopEnvStatus {
	if s == nil {
		return DesktopEnvStatus{Status: desktopenv.StatusOffline}
	}
	account := s.account()
	session := s.heldSession(account, "")
	holder, _ := s.lock.Holder(account, session.User, session.ID)
	seat, mode, reason, seated := osSession{}, "", "", false
	if s.sessions != nil {
		seat, mode, reason, seated = s.sessions.status()
	}
	sim := s.iosSim()
	s.mu.Lock()
	defer s.mu.Unlock()
	hub := strings.TrimSpace(s.prefs.HubURL)
	if hub == "" {
		hub = s.defaultHub()
	}
	out := DesktopEnvStatus{
		Enabled:    s.prefs.Enabled,
		Status:     s.status,
		HubURL:     hub,
		DefaultHub: s.defaultHub(),
		Account:    s.account(),
		NodeID:     s.creds.NodeID,
		Online:     s.link != nil && s.link.online(),
		Occupied:   s.lock.Occupied(),
		Holder:     holder.BotID,
		Queue:      s.lock.QueueDepth(account, session.User, session.ID),
		Mode:       s.policy.Mode(),
		OS:         s.policy.OS,
		Edition:    s.policy.Edition,
		Sessions:   s.policy.InteractiveSessions,
		Error:            s.errText,
		Gap:              desktopEnvGap(s.policy, seated && seat.ID != "", mode, reason),
		SessionUser:      seat.User,
		SessionID:        seat.ID,
		AttachMode:       mode,
		QueueReason:      reason,
		Simulator:        sim.Name,
		SimUDID:          sim.UDID,
		SimReady:         sim.Available,
		SimReason:        simulatorNote(sim),
		SimulatorOK:      sim.Available,
		SimulatorUDID:    sim.UDID,
		SimulatorName:    sim.Name,
		SimulatorRuntime: sim.Runtime,
		SimulatorReason:   simulatorNote(sim),
		SimulatorGesture:  sim.Gesture,
		SimulatorDevices:  simDevicesJSON(sim.Devices),
		SimulatorShutdown: sim.Shutdown,
		SimGesture:        sim.Gesture,
	}
	if s.link != nil && s.link.online() && s.lock.Occupied() {
		out.Status = desktopenv.StatusOccupied
		out.Online = true
	} else if s.link != nil && s.link.online() {
		out.Status = desktopenv.StatusOnline
		out.Online = true
	}
	if s.ln != nil {
		out.FrameURL = "http://" + s.ln.Addr().String() + "/v1/desktops/frame.jpg"
	}
	return out
}

func (s *desktopEnvService) defaultHub() string {
	if s == nil || s.app == nil {
		return ""
	}
	return strings.TrimRight(s.app.PeekRemoteHubURLTrimmed(), "/")
}

func (s *desktopEnvService) account() string {
	if s == nil || s.app == nil {
		return ""
	}
	cfg, err := s.app.LoadConfig()
	if err != nil {
		return ""
	}
	if id := strings.TrimSpace(cfg.RemoteUserID); id != "" {
		return id
	}
	return strings.TrimSpace(cfg.RemoteEmail)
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

func (s *desktopEnvService) load() {
	raw, err := os.ReadFile(s.statePath())
	if err != nil {
		return
	}
	var stored struct {
		Prefs desktopEnvPrefs      `json:"prefs"`
		Creds edgelink.Credentials `json:"creds"`
		Token string               `json:"token"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return
	}
	s.prefs = stored.Prefs
	s.creds = stored.Creds
	s.token = stored.Token
	if s.prefs.Enabled && s.creds.NodeSecret != "" {
		go func() {
			_ = s.reconnect(context.Background())
		}()
	}
}

func (s *desktopEnvService) writeState() error {
	s.mu.Lock()
	payload := struct {
		Prefs desktopEnvPrefs      `json:"prefs"`
		Creds edgelink.Credentials `json:"creds"`
		Token string               `json:"token"`
	}{Prefs: s.prefs, Creds: s.creds, Token: s.token}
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
