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
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"testing"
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
		// screen. A second computer needs its own code. For a cross-Hub
		// target, prefer the signed-in email/phone over the signed-in Hub's
		// internal user ID (which does not exist on another Hub).
		acct := s.account()
		if !s.sameHub(hub) {
			signed := s.signedInAccount()
			acct = firstNonEmpty(signed.email, signed.phone, acct)
		}
		if err := s.enrollDevice(ctx, hub, acct, code, desktopEnvDeviceMacOS); err != nil {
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
	clearHostMbotOccupants(holds)
	if s.sessions != nil {
		s.sessions.clear()
	}
	s.mu.Unlock()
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
	kept := map[string]*desktopEnvDevice{}
	for _, dev := range devs {
		s.mu.Lock()
		creds := dev.state.Creds
		addr := dev.addr()
		s.mu.Unlock()
		if creds.NodeID == "" || creds.HubURL == "" {
			s.stopDeviceListen(dev)
			continue
		}
		if err := s.unregister(ctx, creds.HubURL, creds.NodeID, creds.NodeSecret); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			// This computer is still on the hub. A computer that did
			// unregister is not: keeping its credentials would bring a
			// deleted node back the next time this process starts.
			runner := newEdgelinkRunner(creds, map[string]string{edgelink.TargetDesktopd: addr})
			s.mu.Lock()
			dev.link = runner
			s.mu.Unlock()
			runner.start(context.Background())
			kept[dev.kind] = dev
			continue
		}
		s.stopDeviceListen(dev)
	}
	if firstErr != nil {
		s.mu.Lock()
		s.devices = kept
		s.prefs.Enabled = len(kept) > 0
		if len(kept) > 0 {
			s.status = desktopenv.StatusOnline
		} else {
			s.status = desktopenv.StatusOffline
			s.ln = nil
		}
		s.syncServiceListenerLocked()
		s.mu.Unlock()
		s.setError(firstErr)
		if err := s.writeState(); err != nil {
			return err
		}
		return firstErr
	}
	for _, dev := range devs {
		s.stopDeviceListen(dev)
	}
	s.mu.Lock()
	s.prefs.Enabled = false
	s.status = desktopenv.StatusOffline
	s.errText = ""
	if len(s.retired) > 0 {
		s.errText = errDesktopEnvPreviousRegistration.Error()
	}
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
		if !s.sameHub(hub) {
			signed := s.signedInAccount()
			account = firstNonEmpty(signed.email, signed.phone, s.account())
		} else {
			account = s.account()
		}
	}
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	simulator := ""
	if kind == iosSimTargetKind {
		simulator = s.iosSim().UDID
	}
	name := s.deviceName(kind)
	// Only send this GUI's tenant_id when enrolling against the same Hub it is
	// signed in to; another Hub has its own tenant namespace.
	tenantID := ""
	if s.sameHub(hub) {
		tenantID = s.tenant()
	}
	body := map[string]any{
		"code":         strings.TrimSpace(code),
		"account":      account,
		"tenant_id":    tenantID,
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
	return s.saveEnrolledDevice(ctx, hub, account, kind, name, simulator, key, out, true)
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
		if !s.sameHub(hub) {
			signed := s.signedInAccount()
			account = firstNonEmpty(signed.email, signed.phone, s.account())
		} else {
			account = s.account()
		}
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
	return s.saveEnrolledDevice(ctx, hub, registered, kind, name, simulator, key, out.Credentials, false)
}

// saveEnrolledDevice remembers one registered computer and brings it back.
// One computer is one node: a second registration of the same computer
// replaces the old node instead of leaving it behind.
func (s *desktopEnvService) saveEnrolledDevice(ctx context.Context, hub, account, kind, name, simulator, key string, creds edgelink.Credentials, spendCode bool) error {
	dev := s.deviceForHub(hub, kind)
	hubKind := ""
	if spendCode {
		hubKind = s.hubDeviceKind(kind)
	}
	s.mu.Lock()
	previous := dev.state.Creds
	// The hub has already spent the code and returned this secret. Drop
	// that code before the snapshot is written, so a restart cannot send
	// it again. A direct registration did not spend a claim code.
	// Store the secret before dropping the previous node: a failed
	// unregister used to throw the new secret away, and the next try
	// sent the spent code.
	if spendCode {
		delete(s.claim.Codes, hubKind)
	}
	dev.state = desktopEnvDeviceState{
		Device:    kind,
		Name:      name,
		Account:   strings.TrimSpace(account),
		Simulator: simulator,
		Token:     key,
		Creds:     creds,
	}
	s.prefs.Enabled = true
	if strings.TrimSpace(s.prefs.HubURL) == "" || len(s.devices) <= 1 {
		s.prefs.HubURL = hub
	}
	s.status = desktopenv.StatusOnline
	s.errText = ""
	if account != "" && (len(s.devices) <= 1 || s.sameHub(hub) || len(s.claim.Codes) > 0 || s.claim.Pending) {
		// Codes still to spend belong to an enroll that has not finished.
		// Replacing the claim here drops them when a later computer fails.
		// A code that was just spent stays pending until this snapshot is
		// on disk: a failed write has to be retried without asking the hub
		// for another one.
		if len(s.claim.Codes) > 0 || (spendCode && s.claim.Pending) {
			s.claim.Account = account
		} else {
			s.claim = desktopEnvClaimState{Account: account}
		}
	}
	s.mu.Unlock()
	if err := s.writeState(); err != nil {
		return err
	}
	if previous.NodeID != "" && previous.NodeID != creds.NodeID && strings.EqualFold(firstNonEmpty(previous.HubURL, hub), hub) {
		// One computer is one node. The new node is already stored, so a
		// failure here leaves the old node on the hub instead of dropping
		// the computer that just registered. The old node is remembered
		// and removed when the hub accepts the delete.
		oldHub := firstNonEmpty(previous.HubURL, hub)
		if err := s.unregister(ctx, oldHub, previous.NodeID, previous.NodeSecret); err != nil {
			s.rememberRetired(desktopEnvRetiredNode{Hub: oldHub, NodeID: previous.NodeID, Secret: previous.NodeSecret})
		}
	}
	return s.reconnectDevice(ctx, dev)
}

// errDesktopEnvPreviousRegistration is the tools-page sentence for a node
// the hub still lists after this computer registered a replacement.
var errDesktopEnvPreviousRegistration = errors.New("the previous registration of this computer is still on the hub")

// desktopEnvRetiredNode is a hub registration this computer no longer uses.
type desktopEnvRetiredNode struct {
	Hub    string `json:"hub"`
	NodeID string `json:"node_id"`
	Secret string `json:"secret,omitempty"`
}

// rememberRetired keeps a node the hub did not delete, and says so on the
// tools page. A later try removes it.
func (s *desktopEnvService) rememberRetired(node desktopEnvRetiredNode) {
	if s == nil {
		return
	}
	node.Hub = strings.TrimRight(strings.TrimSpace(node.Hub), "/")
	node.NodeID = strings.TrimSpace(node.NodeID)
	if node.Hub == "" || node.NodeID == "" {
		return
	}
	s.mu.Lock()
	for _, item := range s.retired {
		if item.NodeID == node.NodeID && strings.EqualFold(item.Hub, node.Hub) {
			s.retiredTry = time.Now()
			s.mu.Unlock()
			s.setError(errDesktopEnvPreviousRegistration)
			return
		}
	}
	s.retired = append(s.retired, node)
	s.retiredTry = time.Now()
	s.mu.Unlock()
	s.setError(errDesktopEnvPreviousRegistration)
	_ = s.writeState()
}

// retryRetiredNodes deletes the nodes the hub still has. A node the hub
// has already forgotten is done. The tools-page sentence stays while any
// remain.
func (s *desktopEnvService) retryRetiredNodes(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	pending := append([]desktopEnvRetiredNode(nil), s.retired...)
	s.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	removed := map[string]bool{}
	for _, node := range pending {
		if err := s.unregister(ctx, node.Hub, node.NodeID, node.Secret); err != nil {
			continue
		}
		removed[node.NodeID+"\x00"+strings.ToLower(node.Hub)] = true
	}
	if len(removed) == 0 {
		return
	}
	s.mu.Lock()
	kept := make([]desktopEnvRetiredNode, 0, len(s.retired))
	for _, node := range s.retired {
		if removed[node.NodeID+"\x00"+strings.ToLower(strings.TrimRight(node.Hub, "/"))] {
			continue
		}
		kept = append(kept, node)
	}
	s.retired = kept
	if len(s.retired) == 0 && s.errText == errDesktopEnvPreviousRegistration.Error() {
		s.errText = ""
	}
	s.mu.Unlock()
	_ = s.writeState()
}

// kickRetiredRetry tries again, at most once a minute, while a retired
// node is still on the hub. The tools page polls often; the hub does not
// need a delete on every poll.
func (s *desktopEnvService) kickRetiredRetry() {
	if s == nil || testing.Testing() {
		return
	}
	s.mu.Lock()
	due := len(s.retired) > 0 && time.Since(s.retiredTry) >= time.Minute
	if due {
		s.retiredTry = time.Now()
	}
	s.mu.Unlock()
	if !due {
		return
	}
	go s.retryRetiredNodes(context.Background())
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
	runner.onChange = func(up bool) {
		if !up {
			s.scheduleNodeDisconnectCleanup(dev)
		}
	}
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
		if edgelink.SameHubURL(dev.state.Creds.HubURL, hub) {
			return true
		}
	}
	return false
}

// sameHub reports whether this is the hub the GUI itself is registered
// with. Only that hub can issue a registration code. The default port
// written on one side is still that hub.
func (s *desktopEnvService) sameHub(hub string) bool {
	def := s.defaultHub()
	if def == "" || strings.TrimSpace(hub) == "" {
		return false
	}
	return edgelink.SameHubURL(def, hub)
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
	authed := false
	if cfg, loadErr := s.app.LoadConfig(); loadErr == nil {
		// The hub names a machine by its bearer token together with the
		// machine id header. Without X-Machine-ID it takes the bearer as a
		// viewer token and answers 401 for a machine token, so unregistering
		// this computer's own node could never succeed. Only the hub this
		// GUI is signed in to issued that token; another hub gets none.
		if token := strings.TrimSpace(cfg.RemoteMachineToken); token != "" && edgelink.SameHubURL(cfg.RemoteHubURL, hub) {
			req.Header.Set("Authorization", "Bearer "+token)
			if machineID := strings.TrimSpace(groupDiscussionAgentID(cfg)); machineID != "" {
				req.Header.Set("X-Machine-ID", machineID)
			}
			authed = true
		}
	}
	// Cross-Hub unregister: never send the signed-in Hub's machine token to
	// another Hub. Authenticate as the node itself using its own NodeSecret.
	if !authed && strings.TrimSpace(secret) != "" && strings.TrimSpace(nodeID) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(secret))
		req.Header.Set("X-Node-Id", strings.TrimSpace(nodeID))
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
	account, rawBotID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimSession(w, account, rawBotID)
		return
	}
	if rawBotID == "" {
		rawBotID = "viewer"
	}
	botID := scopedBotID(dev, account, rawBotID)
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
	workspaceDir := ""
	if granted && addr != "" {
		ticket := s.hostViewTicket(dev, botID)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html"
		workspaceDir = s.botWorkspaceDir(dev, account, rawBotID)
	}
	// Do not leak another Hub's bot ID when occupied cross-Hub.
	visibleHolder := ""
	if s.holdBelongsToDevice(hold, dev) {
		visibleHolder = unscopedBotID(hold.BotID)
	}
	writeDesktopJSON(w, map[string]any{
		// This screen has no browser. A fake CDP URL used to make Hub
		// treat the session as a Linux desktop with a tunnel.
		"cdp_url":       "",
		"display":       ":gui",
		"novnc_url":     novnc,
		"desktop_state":        stateOf(granted),
		"desktop_type":         "host",
		"session_capabilities": desktop.SessionCapabilitiesForDesktop("host", "gui", ":gui"),
		"occupied":             !granted,
		"holder":        visibleHolder,
		"queue":         s.lock.QueueDepth(account, session.User, session.ID),
		"attach_mode":   attach.Mode,
		"os_user":       attach.Session.User,
		"os_session":    attach.Session.ID,
		"workspace_dir": workspaceDir,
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
	account, rawBotID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if dev.serves() == iosSimTargetKind {
		s.writeIOSSimView(w, account, rawBotID)
		return
	}
	botID := scopedBotID(dev, account, rawBotID)
	session := s.heldSession(account, botID)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	s.mu.Lock()
	addr := dev.addr()
	s.mu.Unlock()
	// Cross-Hub / cross-user privacy isolation: only publish a viewer page
	// when the current hold belongs to this Hub registration (and same account
	// if specified). Otherwise answer occupied with no picture URL.
	sameOwnerHold := held && s.holdBelongsToDevice(holder, dev) && (account == "" || holder.Account == "" || holder.Account == account)
	novnc := ""
	if sameOwnerHold && addr != "" {
		ticket := s.hostViewTicket(dev, holder.BotID)
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/view.html?view_only=1"
	}
	visibleHolder := ""
	if sameOwnerHold {
		visibleHolder = unscopedBotID(holder.BotID)
	}
	writeDesktopJSON(w, map[string]any{
		"display":       ":gui",
		"novnc_url":     novnc,
		"desktop_state": stateOf(sameOwnerHold),
		"desktop_type":  "host",
		"occupied":      held,
		"holder":        visibleHolder,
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
		log.Printf("[desktop-env] screenshot denied (not holder): user=%q bot=%q remote=%s", userID, botID, r.RemoteAddr)
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	shot, err := desktopEnvCaptureShot(s)
	if err != nil {
		log.Printf("[desktop-env] screenshot capture failed: user=%q bot=%q err=%v", userID, botID, err)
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
	s.slideFrameTicket(r)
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
	// Host steps arrive as computer_step. This route used to turn an
	// xdotool mousemove line into a click on this machine.
	http.Error(w, "this computer does not run xdotool argv", http.StatusConflict)
}

// desktopEnvStartProgram starts one program by name. The name and args
// have already passed OpenArgv. It is not a shell command line.
var desktopEnvStartProgram = func(program string, args []string) error {
	cmd := exec.Command(program, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	// The window stays up after this call returns. Wait reaps it so the
	// process handle does not leak, without hiding the window.
	go func() { _ = cmd.Wait() }()
	return nil
}

// handleOpen starts one program on this computer. The bot id is the suffix
// of user_id after ::desk::. The body has no bot_id field.
func (s *desktopEnvService) handleOpen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Program string   `json:"program"`
		Args    []string `json:"args"`
		UserID  string   `json:"user_id"`
		Display string   `json:"display"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid open request", http.StatusBadRequest)
		return
	}
	dev := s.deviceOf(r)
	if dev != nil && dev.serves() == iosSimTargetKind {
		writeDesktopJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": "the iOS Simulator is not this computer's screen"})
		return
	}
	display := strings.TrimSpace(in.Display)
	if display != "" && display != ":gui" {
		writeDesktopJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": "this computer's screen is display :gui"})
		return
	}
	argv, err := desktop.OpenArgv(in.Program, in.Args)
	if err != nil {
		writeDesktopJSONStatus(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	account, rawBotID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), "", r.Header.Get("X-Bot-Id"))
	botID := scopedBotID(dev, account, rawBotID)
	session := s.heldSession(account, botID)
	var holder desktopenv.Hold
	held := false
	if s.lock != nil {
		holder, held = s.lock.Holder(account, session.User, session.ID)
	}
	if !held || (holder.BotID != botID && holder.BotID != rawBotID) || rawBotID == "" {
		log.Printf("[desktop-env] open denied (not holder): program=%q raw_bot=%q scoped_bot=%q held=%t holder=%q", in.Program, rawBotID, botID, held, holder.BotID)
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	if msg := desktopScreenInputGate.blocksMbot(holder.BotID); msg != "" {
		log.Printf("[desktop-env] open blocked by screen gate: program=%q holder=%q reason=%q", in.Program, holder.BotID, msg)
		writeDesktopJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": msg})
		return
	}
	s.noteBotActivity(holder.BotID)
	if err := desktopEnvStartProgram(argv[0], argv[1:]); err != nil {
		log.Printf("[desktop-env] open start failed: program=%q holder=%q err=%v", argv[0], holder.BotID, err)
		writeDesktopJSONStatus(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeDesktopJSON(w, map[string]string{"output": desktop.OpenedText(argv[0])})
}

// screenshotAllowedFor reports whether the request may photograph this
// computer. A request that names the bot must be the bot that holds the
// session; a request that names no bot is the person looking at their
// own computer through a frame ticket.
func (s *desktopEnvService) screenshotAllowedFor(r *http.Request, userID, botID string) bool {
	account, rawBot := s.sessionIdentity(userID, botID, r.Header.Get("X-Bot-Id"))
	if rawBot == "" {
		return s.frameTicketHolds(r)
	}
	bot := scopedBotID(s.deviceOf(r), account, rawBot)
	session := s.heldSession(account, bot)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	return held && (holder.BotID == bot || holder.BotID == rawBot)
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
	account, rawBotID := s.sessionIdentity(in.UserID, "", r.Header.Get("X-Bot-Id"))
	released := false
	if rawBotID != "" {
		scoped := scopedBotID(s.deviceOf(r), account, rawBotID)
		_, released = s.releaseBot(scoped)
		if !released && scoped != rawBotID {
			_, released = s.releaseBot(rawBotID)
		}
		log.Printf("[desktop-env] stop bot: raw_bot=%q scoped_bot=%q released=%t", rawBotID, scoped, released)
	} else {
		holds := s.releaseDevice(s.deviceOf(r))
		released = len(holds) > 0
		log.Printf("[desktop-env] stop device: released_holds=%d", len(holds))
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
	account, _ := s.sessionIdentity(in.UserID, botID, r.Header.Get("X-Bot-Id"))
	_, released := s.releaseBot(scopedBotID(s.deviceOf(r), account, botID))
	if !released {
		_, released = s.releaseBot(botID)
	}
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
	dev := s.deviceOf(r)
	released := []string{}
	var holds []desktopenv.Hold
	if s != nil && s.lock != nil {
		holds = s.lock.Holds()
	}
	for _, hold := range holds {
		if !s.holdBelongsToDevice(hold, dev) {
			continue
		}
		raw := unscopedBotID(hold.BotID)
		if _, ok := keep[hold.BotID]; ok {
			continue
		}
		if _, ok := keep[raw]; ok {
			continue
		}
		if _, ok := s.releaseBot(hold.BotID); ok {
			released = append(released, raw)
			log.Printf("[desktop-env] prune released bot: scoped_bot=%q raw_bot=%q", hold.BotID, raw)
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
	title := desktopEnvAuthText(request, "title")
	reason := desktopEnvAuthText(request, "reason")
	if reason == "" {
		reason = desktopEnvAuthText(request, "message")
	}
	device := ""
	if dev := s.deviceOf(r); dev != nil {
		device = dev.kind
	}
	botID := desktopEnvAuthText(request, "bot_id")
	if botID == "" {
		botID = s.authBotID(device)
	}
	req := s.openAuthRequest(desktopEnvAuthText(request, "request_id"), botID, title, reason, device)
	if req == nil {
		writeDesktopJSON(w, map[string]any{"ok": false, "error": "the desktop environment is unavailable"})
		return
	}
	granted, answered := s.waitAuthRequest(req, desktopEnvAuthWait)
	if answered {
		s.markAuthDelivered(req.ID)
	}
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
// that names no bot belongs to the bot on that computer. HolderOf walks
// the hold map in random order, so a simulator hold must not be named as
// the bot of the host screen.
func (s *desktopEnvService) authBotID(device string) string {
	if s == nil || s.lock == nil {
		return ""
	}
	if device == iosSimTargetKind {
		for _, hold := range s.lock.Holds() {
			if hold.User == iosSimSessionUser && hold.BotID != "" {
				return hold.BotID
			}
		}
		return ""
	}
	if holder, held := s.hostConsoleHolder(); held {
		return holder.BotID
	}
	return ""
}

// frameTicketTTL is how long a viewer address stays valid after the last
// picture or keystroke. An open page keeps asking, so the address lasts
// as long as the screen is held. An address nobody uses dies on its own.
const frameTicketTTL = 2 * time.Minute

type frameTicket struct {
	Until  time.Time
	BotID  string
	Target string
	UDID   string
	// Device is the computer the ticket was minted on. A frame never
	// travels to another computer.
	Device string
	// NodeID binds the ticket to the originating Hub registration so a
	// ticket from Hub A can never view or drive Hub B's session.
	NodeID string
}

// hostViewTicket returns the viewer ticket already issued for this bot on
// this computer while it is still live. Reusing it keeps the published
// novnc_url byte-identical across Hub polls: a changed raw URL is re-gated
// into a new handoff path, which reloads the viewer page (a flash of the
// loading hint) even though the person is only watching.
func (s *desktopEnvService) hostViewTicket(dev *desktopEnvDevice, botID string) string {
	botID = strings.TrimSpace(botID)
	kind := ""
	nodeID := ""
	if dev != nil {
		kind = dev.kind
		nodeID = dev.nodeID()
	}
	now := time.Now()
	s.mu.Lock()
	for ticket, item := range s.tickets {
		if item.Device == kind && item.NodeID == nodeID && item.BotID == botID && item.Target == "" && now.Before(item.Until) {
			item.Until = now.Add(frameTicketTTL)
			s.tickets[ticket] = item
			s.mu.Unlock()
			return ticket
		}
	}
	s.mu.Unlock()
	return s.mintFrameTicket(dev, botID)
}

// mintFrameTicket is a viewer ticket for one computer.
func (s *desktopEnvService) mintFrameTicket(dev *desktopEnvDevice, botID string) string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	ticket := hex.EncodeToString(buf[:])
	kind := ""
	nodeID := ""
	if dev != nil {
		kind = dev.kind
		nodeID = dev.nodeID()
	}
	s.rememberFrameTicket(ticket, frameTicket{Device: kind, NodeID: nodeID, BotID: strings.TrimSpace(botID)})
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
		item.Until = now.Add(frameTicketTTL)
	}
	if item.BotID == "" && item.Target == "" {
		// HolderOf returns whichever hold the map yields first. With a
		// console bot and a simulator bot that stamps the viewer ticket
		// on the wrong computer.
		if holder, held := s.hostConsoleHolder(); held {
			item.BotID = holder.BotID
		}
	}
	s.tickets[ticket] = item
}

func (s *desktopEnvService) simViewTicket(udid, botID string) string {
	botID = strings.TrimSpace(botID)
	now := time.Now()
	s.mu.Lock()
	for ticket, item := range s.tickets {
		if item.Target == iosSimTargetKind && item.UDID == udid && item.BotID == botID && now.Before(item.Until) {
			item.Until = now.Add(frameTicketTTL)
			s.tickets[ticket] = item
			s.mu.Unlock()
			return ticket
		}
	}
	s.mu.Unlock()
	return s.mintFrameTicketFor(iosSimTargetKind, udid, botID)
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
	hold, held := s.lock.BotHold(item.BotID)
	return held && hold.User != iosSimSessionUser
}

// hostConsoleHolder is a bot driving this machine's own screen. A
// simulator hold is not that screen.
func (s *desktopEnvService) hostConsoleHolder() (desktopenv.Hold, bool) {
	if s == nil || s.lock == nil {
		return desktopenv.Hold{}, false
	}
	for _, hold := range s.lock.Holds() {
		if hold.BotID == "" || hold.User == iosSimSessionUser {
			continue
		}
		return hold, true
	}
	return desktopenv.Hold{}, false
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

// slideFrameTicket keeps an address that just showed the picture or took
// a keystroke. A refused request does not: once the bot has let go, polling
// the old address must not keep it alive.
func (s *desktopEnvService) slideFrameTicket(r *http.Request) {
	if s == nil || r == nil || r.URL == nil {
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "frame" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.tickets[parts[3]]
	if !ok || !time.Now().Before(item.Until) {
		return
	}
	item.Until = time.Now().Add(frameTicketTTL)
	s.tickets[parts[3]] = item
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
	if ok && item.NodeID != "" && dev != nil && dev.nodeID() != "" && item.NodeID != dev.nodeID() {
		http.Error(w, "this frame belongs to another hub", http.StatusConflict)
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
	if strings.HasSuffix(r.URL.Path, "/stream") {
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.serveHostTicketStream(w, r, item)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/input") {
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.writeHostTicketInput(w, r, item)
		return
	}
	if desktopEnvViewerPage(r.URL.Path) {
		writeDesktopEnvViewer(w, desktopEnvHostViewerHTML())
		return
	}
	if strings.HasSuffix(r.URL.Path, "/live") {
		s.handleViewerLive(w, r)
		return
	}
	s.handleScreenshot(w, r)
}

// writeHostTicketInput applies a click from the viewer page. The ticket
// belongs to the bot that holds this screen; once that bot lets go, the
// page can still show the last picture but it cannot keep typing.
func (s *desktopEnvService) writeHostTicketInput(w http.ResponseWriter, r *http.Request, item frameTicket) {
	hold, held := desktopenv.Hold{}, false
	if s != nil && s.lock != nil {
		hold, held = s.lock.BotHold(item.BotID)
	}
	if !held || hold.User == iosSimSessionUser {
		log.Printf("[desktop-env] http input denied (session not held): ticket_bot=%q held=%t hold_user=%q", item.BotID, held, hold.User)
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	if s.botActivelyDriving(item.BotID) {
		log.Printf("[desktop-env] http input denied (bot_active): ticket_bot=%q", item.BotID)
		http.Error(w, "bot is actively using this desktop", http.StatusConflict)
		return
	}
	var in struct {
		Action  string  `json:"action"`
		Text    string  `json:"text"`
		Key     string  `json:"key"`
		X       int     `json:"x"`
		Y       int     `json:"y"`
		X2      int     `json:"x2"`
		Y2      int     `json:"y2"`
		DX      int     `json:"dx"`
		DY      int     `json:"dy"`
		Scale   float64 `json:"scale"`
		OriginX int     `json:"origin_x"`
		OriginY int     `json:"origin_y"`
	}
	if r == nil || json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	args, err := buildHostViewerInputArgs(in.Action, in.Text, in.Key, in.X, in.Y, in.X2, in.Y2, in.DX, in.DY, in.Scale, in.OriginX, in.OriginY)
	if err != nil {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	if err := applyDesktopInput(s.input, args); err != nil {
		log.Printf("[desktop-env] http input failed: ticket_bot=%q action=%q pt=(%d,%d) scale=%.3f origin=(%d,%d) err=%v",
			item.BotID, in.Action, in.X, in.Y, in.Scale, in.OriginX, in.OriginY, err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	s.slideFrameTicket(r)
	writeDesktopJSON(w, map[string]string{"output": "ok"})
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
	writeDesktopJSONStatus(w, http.StatusOK, v)
}

func writeDesktopJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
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
	hold, ok := s.lock.Release(strings.TrimSpace(botID))
	if !ok {
		return hold, false
	}
	desktopScreenInputGate.clearMbot(botID)
	s.clearBotActivity(botID)
	desktopEnvDropA11y(botID)
	s.forgetSessionIfFree(hold)
	return hold, true
}

// releaseDevice drops the bots on one computer. The other computer in
// this process keeps its hold. A stop does not hand the seat to the next
// waiter.
func (s *desktopEnvService) releaseDevice(dev *desktopEnvDevice) []desktopenv.Hold {
	if s == nil || s.lock == nil {
		return nil
	}
	if dev == nil {
		return s.releaseAll()
	}
	sim := dev.kind == iosSimTargetKind
	holds := s.lock.ReleaseWhere(func(user string) bool {
		return (user == iosSimSessionUser) == sim
	})
	clearHostMbotOccupants(holds)
	if !sim {
		for _, hold := range holds {
			s.forgetSessionIfFree(hold)
		}
	}
	return holds
}

// forgetSessionIfFree drops the book entry for a seat nobody holds anymore.
// The book is what the next prepare reads; leaving it set queues every
// later bot behind a console that is already free.
func (s *desktopEnvService) forgetSessionIfFree(hold desktopenv.Hold) {
	if s == nil || s.sessions == nil || hold.Session == "" || hold.User == iosSimSessionUser {
		return
	}
	if _, still := s.lock.Holder(hold.Account, hold.User, hold.Session); still {
		return
	}
	s.sessions.release(hold.Session)
}

func (s *desktopEnvService) releaseAll() []desktopenv.Hold {
	if s == nil || s.lock == nil {
		return nil
	}
	holds := s.lock.ReleaseAll()
	clearHostMbotOccupants(holds)
	if s.sessions != nil {
		s.sessions.clear()
	}
	return holds
}

// clearHostMbotOccupants drops screen occupants whose seats were just
// released. A leftover mbot: marker makes the next grant give the seat
// back immediately.
func clearHostMbotOccupants(holds []desktopenv.Hold) {
	for _, hold := range holds {
		if hold.User == iosSimSessionUser {
			continue
		}
		desktopScreenInputGate.clearMbot(hold.BotID)
		clearBotActivityGlobal(hold.BotID)
		desktopEnvDropA11y(hold.BotID)
	}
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
	return skydiveBeforeDesktopInject(func() error {
		return applyDesktopInputUnlocked(input, args)
	})
}

func applyDesktopInputUnlocked(input guiautomation.InputSimulator, args []string) error {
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
	case "right_click":
		return input.RightClick(atoiArg(args, 1), atoiArg(args, 2))
	case "double_click":
		return input.DoubleClick(atoiArg(args, 1), atoiArg(args, 2))
	case "move":
		return input.Move(atoiArg(args, 1), atoiArg(args, 2))
	case "drag":
		return input.DragDrop(atoiArg(args, 1), atoiArg(args, 2), atoiArg(args, 3), atoiArg(args, 4))
	case "type":
		return input.Type(strings.Join(args[1:], " "))
	case "key":
		return input.KeyCombo(args[1:]...)
	case "scroll":
		dx := 0
		if len(args) > 4 {
			dx = atoiArg(args, 4)
		}
		return input.Scroll(atoiArg(args, 1), atoiArg(args, 2), dx, atoiArg(args, 3))
	default:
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
