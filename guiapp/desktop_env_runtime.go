package guiapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

func detectDesktopEnvPolicy() desktopenv.PlatformPolicy {
	policy := desktopenv.PlatformPolicy{OS: runtime.GOOS, InteractiveSessions: 1}
	if runtime.GOOS == "windows" {
		policy.Edition = windowsEditionName()
	}
	if n := interactiveSessionCount(); n > 1 {
		policy.InteractiveSessions = n
	}
	return policy
}

// enable turns the desktop environment on. A pasted enrollment code is the
// fallback for a hub this GUI cannot claim on; without one the account is
// claimed the way a private bot registers.
func (s *desktopEnvService) enable(ctx context.Context, hubURL, code string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	hubURL = strings.TrimSpace(hubURL)
	if hubURL == "" {
		hubURL = s.defaultHub()
	}
	hub, err := edgelink.NormalizeHubURL(hubURL)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	s.mu.Lock()
	already := s.enabledForHubLocked(hub)
	s.status = desktopenv.StatusRegistering
	s.errText = ""
	s.prefs.HubURL = hub
	s.mu.Unlock()
	if err := s.listen(); err != nil {
		s.setError(err)
		return err
	}
	if code != "" {
		// A pasted code enrolls one computer: this computer's own
		// screen. A second computer needs its own code.
		if err := s.enrollDevice(ctx, hub, s.account(), code, desktopEnvDeviceMacOS); err != nil {
			s.setError(err)
			return err
		}
		return nil
	}
	if already {
		s.mu.Lock()
		s.prefs.Enabled = true
		s.mu.Unlock()
		if err := s.writeState(); err != nil {
			return err
		}
		return s.reconnectAll(ctx)
	}
	if !s.sameHub(hub) {
		// Only the hub this GUI is registered with can issue a
		// registration code. Another hub needs a pasted code.
		err := desktopenv.ErrCodeRequired
		s.setError(err)
		return err
	}
	if err := s.claimAndEnroll(ctx, hub, s.registrationAccount(""), s.defaultDevices()); err != nil {
		s.setError(err)
		return err
	}
	return nil
}

// disable unregisters every computer this process registered and releases
// every occupancy.
func (s *desktopEnvService) disable(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	devs := s.deviceListLocked()
	holds := s.lock.ReleaseAll()
	if s.sessions != nil {
		s.sessions.clear()
	}
	s.mu.Unlock()
	_ = holds
	for _, dev := range devs {
		s.mu.Lock()
		link := dev.link
		dev.link = nil
		s.mu.Unlock()
		if link != nil {
			link.stop()
		}
	}
	var firstErr error
	for _, dev := range devs {
		s.mu.Lock()
		creds := dev.state.Creds
		addr := dev.addr()
		s.mu.Unlock()
		if creds.NodeID == "" || creds.HubURL == "" {
			continue
		}
		if err := s.unregister(ctx, creds.HubURL, creds.NodeID, creds.NodeSecret); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			// The computer stays registered: keep its tunnel up so the
			// operator can try again.
			runner := newEdgelinkRunner(creds, map[string]string{edgelink.TargetDesktopd: addr})
			s.mu.Lock()
			dev.link = runner
			s.mu.Unlock()
			runner.start(context.Background())
		}
	}
	if firstErr != nil {
		s.setError(firstErr)
		return firstErr
	}
	for _, dev := range devs {
		s.stopDeviceListen(dev)
	}
	s.mu.Lock()
	s.prefs.Enabled = false
	s.status = desktopenv.StatusOffline
	s.errText = ""
	s.devices = map[string]*desktopEnvDevice{}
	s.ln = nil
	s.claim = desktopEnvClaimState{}
	s.mu.Unlock()
	if err := s.writeState(); err != nil {
		return err
	}
	return nil
}

// setError keeps the last failure for the tools page.
func (s *desktopEnvService) setError(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	s.errText = err.Error()
	if s.status == desktopenv.StatusRegistering {
		s.status = desktopenv.StatusOffline
	}
	s.mu.Unlock()
}

// enrollDevice spends one enrollment code on one computer. The computer
// gets its own credentials, its own local port and its own hub tunnel.
func (s *desktopEnvService) enrollDevice(ctx context.Context, hub, account, code, kind string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	kind = desktopEnvDeviceKind(kind)
	key, err := randomDesktopToken()
	if err != nil {
		return err
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = s.account()
	}
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	simulator := ""
	if kind == iosSimTargetKind {
		simulator = s.iosSim().UDID
	}
	name := s.deviceName(kind)
	body := map[string]any{
		"code":         code,
		"account":      account,
		"tenant_id":    s.tenant(),
		"desktopd_key": key,
		"version":      "gui-desktopd",
		"has_desktopd": true,
		"name":         name,
		// The device kind must match the kind the code was issued for.
		"device": s.hubDeviceKind(kind),
		// The host OS lets Hub tell a Windows computer from a Linux one.
		// The device kind is empty for both when they drive their own screen.
		"platform": runtime.GOOS,
	}
	var out edgelink.Credentials
	if err := s.postJSON(ctx, hub+"/api/v1/edge/desktop-env/enroll", body, &out); err != nil {
		return err
	}
	if out.NodeID == "" || out.NodeSecret == "" {
		return errors.New("enrollment response is missing a secret")
	}
	out.HubURL = hub
	return s.saveEnrolledDevice(ctx, hub, account, kind, name, simulator, key, out)
}

// enrollDeviceDirect registers one computer of the account this GUI is
// signed in to. The client registers itself: it carries no registration
// code, and the hub issues and spends the one-time code itself. Nobody has
// to hand out a code for a computer the person owns.
//
// A hub that will not register this computer for the named account answers
// with DESKTOP_ENV_ACCOUNT, and a hub that has no such endpoint answers
// with 404. Both are not the end of the registration: the caller then goes
// the way the hub asks for.
func (s *desktopEnvService) enrollDeviceDirect(ctx context.Context, hub, account, kind string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	kind = desktopEnvDeviceKind(kind)
	key, err := randomDesktopToken()
	if err != nil {
		return err
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = s.account()
	}
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	simulator := ""
	if kind == iosSimTargetKind {
		simulator = s.iosSim().UDID
	}
	name := s.deviceName(kind)
	body := map[string]any{
		"account":      account,
		"name":         name,
		"device":       s.hubDeviceKind(kind),
		"desktopd_key": key,
		"version":      "gui-desktopd",
		// The host OS lets Hub tell a Windows computer from a Linux one.
		"platform": runtime.GOOS,
	}
	out := struct {
		edgelink.Credentials
		Account string `json:"account"`
	}{}
	status, err := s.app.desktopBotExchange(ctx, http.MethodPost, "/api/v1/bots/desktop-env/enroll", body, &out, 30*time.Second, nil)
	if err != nil {
		switch {
		case status == http.StatusForbidden:
			return fmt.Errorf("%w: %w", errDesktopEnvAccountRefused, err)
		case status == http.StatusNotFound && !desktopEnvErrorCodeIs(err, "EDGE_DISABLED"):
			return fmt.Errorf("%w: %w", errDesktopEnvNoDirectRegister, err)
		}
		return err
	}
	if out.NodeID == "" || out.NodeSecret == "" {
		return errors.New("enrollment response is missing a secret")
	}
	out.HubURL = hub
	registered := strings.TrimSpace(out.Account)
	if registered == "" {
		registered = account
	}
	return s.saveEnrolledDevice(ctx, hub, registered, kind, name, simulator, key, out.Credentials)
}

// saveEnrolledDevice remembers one registered computer and brings it back.
// One computer is one node: a second registration of the same computer
// replaces the old node instead of leaving it behind.
func (s *desktopEnvService) saveEnrolledDevice(ctx context.Context, hub, account, kind, name, simulator, key string, creds edgelink.Credentials) error {
	dev := s.device(kind)
	s.mu.Lock()
	previous := dev.state.Creds
	s.mu.Unlock()
	if previous.NodeID != "" && strings.EqualFold(previous.HubURL, hub) {
		// One computer is one node. A second enrollment of the same
		// computer replaces the old node instead of leaving it behind.
		if err := s.unregister(ctx, previous.HubURL, previous.NodeID, previous.NodeSecret); err != nil {
			return err
		}
	}
	s.mu.Lock()
	dev.state = desktopEnvDeviceState{
		Device:    kind,
		Name:      name,
		Simulator: simulator,
		Token:     key,
		Creds:     creds,
	}
	s.prefs.Enabled = true
	s.prefs.HubURL = hub
	s.status = desktopenv.StatusOnline
	s.errText = ""
	if account != "" {
		s.claim = desktopEnvClaimState{Account: account}
	}
	s.mu.Unlock()
	if err := s.writeState(); err != nil {
		return err
	}
	return s.reconnectDevice(ctx, dev)
}

// reconnectDevice brings one computer back: its own local port and its own
// tunnel.
func (s *desktopEnvService) reconnectDevice(ctx context.Context, dev *desktopEnvDevice) error {
	if s == nil || dev == nil {
		return errors.New("desktop environment is not enrolled")
	}
	if err := s.listenDevice(dev); err != nil {
		return err
	}
	s.mu.Lock()
	creds := dev.state.Creds
	addr := dev.addr()
	if dev.link != nil {
		dev.link.stop()
		dev.link = nil
	}
	s.mu.Unlock()
	if creds.NodeSecret == "" || addr == "" {
		return errors.New("desktop environment is not enrolled")
	}
	runner := newEdgelinkRunner(creds, map[string]string{edgelink.TargetDesktopd: addr})
	s.mu.Lock()
	dev.link = runner
	s.prefs.Enabled = true
	s.mu.Unlock()
	runner.start(ctx)
	return nil
}

// reconnectAll brings every registered computer back.
func (s *desktopEnvService) reconnectAll(ctx context.Context) error {
	var firstErr error
	for _, dev := range s.deviceList() {
		if !dev.enrolled() {
			continue
		}
		if err := s.reconnectDevice(ctx, dev); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// enabledForHubLocked reports whether a computer of that hub is already
// registered.
func (s *desktopEnvService) enabledForHubLocked(hub string) bool {
	for _, dev := range s.deviceListLocked() {
		if dev.state.Creds.NodeSecret == "" {
			continue
		}
		if strings.EqualFold(dev.state.Creds.HubURL, hub) {
			return true
		}
	}
	return false
}

// sameHub reports whether this is the hub the GUI itself is registered
// with. Only that hub can issue a registration code.
func (s *desktopEnvService) sameHub(hub string) bool {
	def := s.defaultHub()
	if def == "" || hub == "" {
		return false
	}
	return strings.EqualFold(strings.TrimRight(def, "/"), strings.TrimRight(hub, "/"))
}

// defaultDevices are the computers this process already registered. A fresh
// process registers its own screen.
func (s *desktopEnvService) defaultDevices() []string {
	out := []string{}
	for _, dev := range s.deviceList() {
		if dev.enrolled() {
			out = append(out, dev.kind)
		}
	}
	if len(out) == 0 {
		out = append(out, desktopEnvDeviceMacOS)
	}
	return out
}

func (s *desktopEnvService) unregister(ctx context.Context, hub, nodeID, secret string) error {
	if s == nil || s.app == nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(hub, "/")+"/api/v1/self-desktop-env/"+nodeID, nil)
	if err != nil {
		return err
	}
	if cfg, loadErr := s.app.LoadConfig(); loadErr == nil {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cfg.RemoteMachineToken))
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("unregister failed: %s", resp.Status)
	}
	_ = secret
	return nil
}

func (s *desktopEnvService) postJSON(ctx context.Context, url string, body any, dest any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(payload))
		var shaped struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(payload, &shaped) == nil && shaped.Message != "" {
			msg = shaped.Message
		}
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("%s", msg)
	}
	if dest == nil {
		return nil
	}
	return json.Unmarshal(payload, dest)
}

func (s *desktopEnvService) tenant() string {
	if s == nil || s.app == nil {
		return ""
	}
	cfg, err := s.app.LoadConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.RemoteTenantID)
}

func randomDesktopToken() (string, error) {
	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// handleEnsure answers the hub's "is this desktop up" call. The hub asks
// before every session, so a computer that does not answer cannot hold a
// bot's screen. A registered computer is its own desktop: there is no
// container to start, so the screen is up as soon as the machine answers.
// The iOS Simulator is up only while its runtime is. The answer starts
// nothing and holds nothing.
func (s *desktopEnvService) handleEnsure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dev := s.deviceOf(r)
	kind := desktopEnvTargetHost
	status := "running"
	if dev != nil && dev.serves() == iosSimTargetKind {
		kind = iosSimTargetKind
		if check := s.iosSim(); !check.Available {
			status = "asleep"
		}
	}
	writeDesktopJSON(w, map[string]any{
		"status":       status,
		"display":      ":gui",
		"desktop_type": kind,
	})
}

// handleSession opens a desktop session on the computer the request
// arrived on. A computer serves one device, so a request for another
// device is refused with a clear reason.
func (s *desktopEnvService) handleSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TenantID string `json:"tenant_id"`
		UserID   string `json:"user_id"`
		BotID    string `json:"bot_id"`
		Target   string `json:"target"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	dev := s.deviceOf(r)
	if err := dev.refuses(desktopEnvRequestTarget(desktopEnvTarget(in.Target, r))); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimSession(w, account, botID)
		return
	}
	if botID == "" {
		botID = "viewer"
	}
	attach, hold, granted, err := s.prepare(r.Context(), account, "", botID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	session := interactiveSession{User: attach.Session.User, ID: attach.Session.ID}
	if !granted {
		if current, ok := s.lock.Holder(account, session.User, session.ID); ok {
			hold = current
		}
	}
	s.mu.Lock()
	addr := dev.addr()
	s.mu.Unlock()
	novnc := ""
	if granted && addr != "" {
		ticket := s.mintFrameTicket(dev)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html"
	}
	writeDesktopJSON(w, map[string]any{
		"cdp_url":       "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/cdp",
		"display":       ":gui",
		"novnc_url":     novnc,
		"desktop_state": stateOf(granted),
		"desktop_type":  "host",
		"occupied":      !granted,
		"holder":        hold.BotID,
		"queue":         s.lock.QueueDepth(account, session.User, session.ID),
		"attach_mode":   attach.Mode,
		"os_user":       attach.Session.User,
		"os_session":    attach.Session.ID,
	})
}

func (s *desktopEnvService) handleView(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID string `json:"user_id"`
		BotID  string `json:"bot_id"`
		Target string `json:"target"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	dev := s.deviceOf(r)
	if err := dev.refuses(desktopEnvRequestTarget(desktopEnvTarget(in.Target, r))); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimView(w, account, botID)
		return
	}
	session := s.heldSession(account, botID)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	s.mu.Lock()
	addr := dev.addr()
	s.mu.Unlock()
	novnc := ""
	if held && addr != "" {
		ticket := s.mintFrameTicket(dev)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html?view_only=1"
	}
	writeDesktopJSON(w, map[string]any{
		"display":       ":gui",
		"novnc_url":     novnc,
		"desktop_state": stateOf(held),
		"desktop_type":  "host",
		"occupied":      held,
		"holder":        holder.BotID,
		"queue":         s.lock.QueueDepth(account, session.User, session.ID),
	})
}

// handleScreenshot photographs this computer. The response carries the
// geometry headers the hub reads: the screen size, the picture size, the
// screen rectangle the picture covers and the scale between them. A
// retina screen therefore reports a scale of 2, and the coordinates the
// bot sends later land where it looked.
func (s *desktopEnvService) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	dev := s.deviceOf(r)
	if err := dev.refuses(desktopEnvRequestTarget(desktopEnvTarget(r.URL.Query().Get("target"), r))); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimPNG(w, r, "")
		return
	}
	opts, userID, botID, err := desktopEnvScreenshotRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !s.screenshotAllowedFor(r, userID, botID) {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	shot, err := desktopEnvCaptureShot(s)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	shot, err = desktopEnvShotOptions(shot, opts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for name, value := range desktop.ShotHeaderValues(shot.toDesktopShot()) {
		w.Header().Set(name, value)
	}
	w.Header().Set("Content-Type", shot.MIME)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(shot.Data)
}

func (s *desktopEnvService) handleFrame(w http.ResponseWriter, r *http.Request) {
	s.handleScreenshot(w, r)
}

func (s *desktopEnvService) handleApp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Args   []string `json:"args"`
		UserID string   `json:"user_id"`
		BotID  string   `json:"bot_id"`
		Target string   `json:"target"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid app request", http.StatusBadRequest)
		return
	}
	dev := s.deviceOf(r)
	if err := dev.refuses(desktopEnvRequestTarget(desktopEnvTarget(in.Target, r))); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimGesture(w, r, account, botID, in.Args)
		return
	}
	session := s.heldSession(account, botID)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	if !held || holder.BotID != botID {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	if err := applyDesktopInput(s.input, in.Args); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeDesktopJSON(w, map[string]string{"output": "ok"})
}

// screenshotAllowedFor reports whether the request may photograph this
// computer. A request that names the bot must be the bot that holds the
// session; a request that names no bot is the person looking at their
// own computer through a frame ticket.
func (s *desktopEnvService) screenshotAllowedFor(r *http.Request, userID, botID string) bool {
	account, bot := s.sessionIdentity(userID, botID, r.Header.Get("X-Bot-Id"))
	if bot == "" {
		return s.frameTicketHolds(r)
	}
	session := s.heldSession(account, bot)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	return held && holder.BotID == bot
}

// desktopEnvScreenshotRequest reads the picture request: who asks for it
// and how they want it. The options are the ones the hub sends when the
// caller asked for a smaller picture, a crop or another format.
func desktopEnvScreenshotRequest(r *http.Request) (desktop.ShotOptions, string, string, error) {
	var in struct {
		UserID string `json:"user_id"`
		BotID  string `json:"bot_id"`
		desktop.ShotOptions
	}
	if r != nil && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			return desktop.ShotOptions{}, "", "", errors.New("the screenshot request could not be read")
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return desktop.ShotOptions{}, "", "", errors.New("the screenshot request is not JSON")
			}
		}
	}
	opts, err := in.ShotOptions.Normalize()
	if err != nil {
		return desktop.ShotOptions{}, "", "", err
	}
	userID := in.UserID
	if userID == "" && r != nil {
		userID = r.URL.Query().Get("user_id")
	}
	botID := in.BotID
	if botID == "" && r != nil {
		botID = r.URL.Query().Get("bot_id")
	}
	return opts, userID, botID, nil
}

func (s *desktopEnvService) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		TenantID string `json:"tenant_id"`
		UserID   string `json:"user_id"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	_, botID := desktop.SplitDesktopUser(in.UserID)
	released := false
	if botID != "" {
		_, released = s.releaseBot(botID)
	} else {
		holds := s.releaseAll()
		released = len(holds) > 0
	}
	writeDesktopJSON(w, map[string]any{
		"container": "",
		"status":    "idle",
		"released":  released,
	})
}

func (s *desktopEnvService) handleBotRelease(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		TenantID string `json:"tenant_id"`
		UserID   string `json:"user_id"`
		BotID    string `json:"bot_id"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid release", http.StatusBadRequest)
		return
	}
	_, botID := desktop.SplitDesktopUser(in.UserID)
	if botID == "" {
		botID = strings.TrimSpace(in.BotID)
	}
	if botID == "" || !desktop.ValidBotID(botID) {
		http.Error(w, "bot id is required", http.StatusBadRequest)
		return
	}
	_, released := s.releaseBot(botID)
	writeDesktopJSON(w, map[string]any{"released": released, "bot_id": botID})
}

func (s *desktopEnvService) handleBotPrune(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		TenantID string   `json:"tenant_id"`
		UserID   string   `json:"user_id"`
		Keep     []string `json:"keep_bots"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid prune", http.StatusBadRequest)
		return
	}
	keep := map[string]struct{}{}
	for _, id := range in.Keep {
		id = strings.TrimSpace(id)
		if desktop.ValidBotID(id) {
			keep[id] = struct{}{}
		}
	}
	released := []string{}
	for _, botID := range s.heldBotIDs() {
		if _, ok := keep[botID]; ok {
			continue
		}
		if _, ok := s.releaseBot(botID); ok {
			released = append(released, botID)
		}
	}
	writeDesktopJSON(w, map[string]any{"released": released})
}

// handleAuthRequired answers a bot that asks the person on this computer
// for an authorization it cannot give itself: an administrator prompt, a
// UAC prompt. The request waits in the panel for the person, and the bot
// waits here for the answer. A person who is not there does not hold the
// bot forever: the request stays open, and the answer comes when they
// answer it.
func (s *desktopEnvService) handleAuthRequired(w http.ResponseWriter, r *http.Request, request map[string]any) {
	botID := desktopEnvAuthText(request, "bot_id")
	if botID == "" {
		botID = s.authBotID()
	}
	title := desktopEnvAuthText(request, "title")
	reason := desktopEnvAuthText(request, "reason")
	if reason == "" {
		reason = desktopEnvAuthText(request, "message")
	}
	device := ""
	if dev := s.deviceOf(r); dev != nil {
		device = dev.kind
	}
	req := s.beginAuthRequest(botID, title, reason, device)
	if req == nil {
		writeDesktopJSON(w, map[string]any{"ok": false, "error": "the desktop environment is unavailable"})
		return
	}
	granted, answered := s.waitAuthRequest(req, desktopEnvAuthWait)
	if !answered {
		// The person is not here yet. The request stays open, so the bot
		// may ask again and get the same request id back.
		writeDesktopJSON(w, map[string]any{
			"ok":         true,
			"authorized": false,
			"pending":    true,
			"state":      desktopEnvAuthPending,
			"request_id": req.ID,
		})
		return
	}
	if !granted {
		writeDesktopJSON(w, map[string]any{
			"ok":         false,
			"authorized": false,
			"state":      desktopEnvAuthDenied,
			"request_id": req.ID,
			"error":      "the person on this computer declined the authorization",
		})
		return
	}
	writeDesktopJSON(w, map[string]any{
		"ok":         true,
		"authorized": true,
		"state":      desktopEnvAuthGranted,
		"request_id": req.ID,
	})
}

// authBotID is the bot that holds this computer now. A control request
// that names no bot belongs to the bot that is on the screen.
func (s *desktopEnvService) authBotID() string {
	if s == nil || s.lock == nil {
		return ""
	}
	holder, held := s.lock.Holder(s.account(), "", "")
	if !held {
		holder, _ = s.lock.HolderOf()
	}
	return holder.BotID
}

type frameTicket struct {
	Until  time.Time
	BotID  string
	Target string
	UDID   string
	// Device is the computer the ticket was minted on. A frame never
	// travels to another computer.
	Device string
}

// mintFrameTicket is a viewer ticket for one computer.
func (s *desktopEnvService) mintFrameTicket(dev *desktopEnvDevice) string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	ticket := hex.EncodeToString(buf[:])
	kind := ""
	if dev != nil {
		kind = dev.kind
	}
	s.rememberFrameTicket(ticket, frameTicket{Device: kind})
	return ticket
}

func (s *desktopEnvService) rememberFrameTicket(ticket string, item frameTicket) {
	if s == nil || ticket == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tickets == nil {
		s.tickets = map[string]frameTicket{}
	}
	now := time.Now()
	for key, existing := range s.tickets {
		if !now.Before(existing.Until) {
			delete(s.tickets, key)
		}
	}
	if item.Until.IsZero() {
		item.Until = now.Add(2 * time.Minute)
	}
	if item.BotID == "" && item.Target == "" {
		holder, held := s.lock.Holder(s.account(), "", "")
		if !held {
			holder, _ = s.lock.HolderOf()
		}
		item.BotID = holder.BotID
	}
	s.tickets[ticket] = item
}

func (s *desktopEnvService) mintFrameTicketFor(target, udid, botID string) string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	ticket := hex.EncodeToString(buf[:])
	s.rememberFrameTicket(ticket, frameTicket{BotID: strings.TrimSpace(botID), Target: target, UDID: udid})
	return ticket
}

func (s *desktopEnvService) frameTicketHolds(r *http.Request) bool {
	if r == nil || r.URL == nil || !strings.HasPrefix(r.URL.Path, "/v1/desktops/frame/") {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 {
		return false
	}
	s.mu.Lock()
	item, ok := s.tickets[parts[3]]
	s.mu.Unlock()
	if !ok || !time.Now().Before(item.Until) || item.BotID == "" {
		return false
	}
	if item.Target == iosSimTargetKind {
		return s.simHeldBot(item.BotID, item.UDID)
	}
	holder, held := s.lock.HolderOf()
	return held && holder.BotID == item.BotID
}

func (s *desktopEnvService) frameTicketOK(r *http.Request) bool {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 {
		return false
	}
	ticket := parts[3]
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.tickets[ticket]
	return ok && time.Now().Before(item.Until)
}

// handleFrameTicket serves a viewer ticket. A ticket never travels to
// another computer.
func (s *desktopEnvService) handleFrameTicket(w http.ResponseWriter, r *http.Request) {
	dev := s.deviceOf(r)
	item, ok := s.frameTicketItem(r)
	if ok && item.Device != "" && dev != nil && item.Device != dev.kind {
		http.Error(w, "this frame belongs to another computer", http.StatusConflict)
		return
	}
	if ok && item.Target == iosSimTargetKind {
		switch {
		case strings.HasSuffix(r.URL.Path, "/input"):
			s.writeIOSSimTicketInput(w, r, item)
		case desktopEnvViewerPage(r.URL.Path):
			writeDesktopEnvViewer(w, iosSimViewerHTML())
		default:
			s.writeIOSSimPNG(w, r, item.UDID)
		}
		return
	}
	if desktopEnvViewerPage(r.URL.Path) {
		writeDesktopEnvViewer(w, desktopEnvHostViewerHTML())
		return
	}
	s.handleScreenshot(w, r)
}

func (s *desktopEnvService) tunnelAuth(r *http.Request) bool {
	dev := s.deviceOf(r)
	s.mu.Lock()
	token := ""
	if dev != nil {
		token = dev.state.Token
	}
	s.mu.Unlock()
	if token == "" {
		return false
	}
	if user, pass, ok := r.BasicAuth(); ok && user == "desktop" && subtle.ConstantTimeCompare([]byte(pass), []byte(token)) == 1 {
		return true
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	for _, part := range parts {
		if subtle.ConstantTimeCompare([]byte(part), []byte(token)) == 1 {
			return true
		}
	}
	return false
}

func (s *desktopEnvService) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "vnc.html") || strings.Contains(r.URL.Path, "/vnc/") {
		s.handleFrame(w, r)
		return
	}
	writeDesktopJSON(w, map[string]any{"ok": true, "kind": "gui-desktopd"})
}

func writeDesktopJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func stateOf(granted bool) string {
	if granted {
		return "running"
	}
	return "occupied"
}

func (s *desktopEnvService) releaseBot(botID string) (desktopenv.Hold, bool) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false
	}
	return s.lock.Release(strings.TrimSpace(botID))
}

func (s *desktopEnvService) releaseAll() []desktopenv.Hold {
	if s == nil || s.lock == nil {
		return nil
	}
	holds := s.lock.ReleaseAll()
	if s.sessions != nil {
		s.sessions.clear()
	}
	return holds
}

func (s *desktopEnvService) heldBotIDs() []string {
	if s == nil || s.lock == nil {
		return nil
	}
	holds := s.lock.Holds()
	ids := make([]string, 0, len(holds))
	for _, hold := range holds {
		ids = append(ids, hold.BotID)
	}
	return ids
}

func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "0"
	}
	return port
}

type interactiveSession struct {
	User string
	ID   string
}

func currentInteractiveSession() interactiveSession {
	user := osUserName()
	if user == "" {
		user = "console"
	}
	return interactiveSession{User: user, ID: "console-" + user}
}

// sessionIdentity reads the bot the way desktopd does: user_id may be
// owner::desk::bot. A separate bot_id or X-Bot-Id is only the fallback.
// The account is this GUI's signed-in user, not the desktop owner string.
func (s *desktopEnvService) sessionIdentity(userID, botID, headerBot string) (string, string) {
	owner, splitBot := desktop.SplitDesktopUser(userID)
	if splitBot != "" {
		botID = splitBot
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		botID = strings.TrimSpace(headerBot)
	}
	account := s.account()
	if account == "" {
		account = strings.TrimSpace(owner)
		if account == "" {
			account = strings.TrimSpace(userID)
		}
	}
	return account, botID
}

func applyDesktopInput(input guiautomation.InputSimulator, args []string) error {
	if input == nil {
		return guiautomation.ErrUnsupportedPlatform
	}
	if len(args) == 0 {
		return errors.New("empty input")
	}
	switch args[0] {
	case "click":
		x, y := atoiArg(args, 1), atoiArg(args, 2)
		return input.Click(x, y)
	case "type":
		return input.Type(strings.Join(args[1:], " "))
	case "key":
		return input.KeyCombo(args[1:]...)
	case "scroll":
		return input.Scroll(atoiArg(args, 1), atoiArg(args, 2), 0, atoiArg(args, 3))
	default:
		if len(args) >= 4 && args[0] == "mousemove" {
			return input.Click(atoiArg(args, 2), atoiArg(args, 3))
		}
		return fmt.Errorf("unsupported input %q", args[0])
	}
}

func atoiArg(args []string, i int) int {
	if i >= len(args) {
		return 0
	}
	n := 0
	sign := 1
	for _, r := range args[i] {
		if r == '-' && n == 0 {
			sign = -1
			continue
		}
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return sign * n
}
