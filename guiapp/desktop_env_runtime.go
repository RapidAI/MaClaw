package guiapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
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
	"github.com/RapidAI/CodeClaw/corelib/remote"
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
	already := s.prefs.Enabled && s.creds.NodeSecret != "" && strings.EqualFold(s.creds.HubURL, hub)
	s.status = desktopenv.StatusRegistering
	s.errText = ""
	s.prefs.HubURL = hub
	s.mu.Unlock()
	if err := s.listen(); err != nil {
		s.setError(err)
		return err
	}
	if already && code == "" {
		s.mu.Lock()
		s.prefs.Enabled = true
		s.mu.Unlock()
		if err := s.writeState(); err != nil {
			return err
		}
		return s.reconnect(ctx)
	}
	if code == "" {
		err := errors.New("enrollment code is required")
		s.setError(err)
		return err
	}
	if err := s.enroll(ctx, hub, code); err != nil {
		s.stopListen()
		s.setError(err)
		return err
	}
	return nil
}

func (s *desktopEnvService) disable(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	nodeID := s.creds.NodeID
	hub := s.creds.HubURL
	secret := s.creds.NodeSecret
	link := s.link
	s.link = nil
	holds := s.lock.ReleaseAll()
	if s.sessions != nil {
		s.sessions.clear()
	}
	s.mu.Unlock()
	if link != nil {
		link.stop()
	}
	_ = holds
	if nodeID != "" && hub != "" {
		if err := s.unregister(ctx, hub, nodeID, secret); err != nil {
			if link != nil {
				s.mu.Lock()
				s.link = link
				s.mu.Unlock()
				link.start(context.Background())
			}
			s.setError(err)
			return err
		}
	}
	s.mu.Lock()
	s.prefs.Enabled = false
	s.status = desktopenv.StatusOffline
	s.errText = ""
	s.creds = edgelink.Credentials{}
	s.token = ""
	s.mu.Unlock()
	if err := s.writeState(); err != nil {
		return err
	}
	s.stopListen()
	return nil
}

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

func (s *desktopEnvService) listen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/desktops/session", s.handleSession)
	mux.HandleFunc("/v1/desktops/view", s.handleView)
	mux.HandleFunc("/v1/desktops/screenshot", s.handleScreenshot)
	mux.HandleFunc("/v1/desktops/frame.jpg", s.handleFrame)
	mux.HandleFunc("/v1/desktops/app", s.handleApp)
	mux.HandleFunc("/v1/desktops/ctl", s.handleCtl)
	mux.HandleFunc("/v1/desktops/stop", s.handleStop)
	mux.HandleFunc("/v1/desktops/bot-release", s.handleBotRelease)
	mux.HandleFunc("/v1/desktops/bot-prune", s.handleBotPrune)
	mux.HandleFunc("/v1/desktops/tunnel/", s.handleTunnel)
	mux.HandleFunc("/v1/desktops/frame/", s.handleFrameTicket)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"kind":"gui-desktopd"}`))
	})
	s.ln = ln
	s.server = &http.Server{Handler: s.auth(mux), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.server.Serve(ln) }()
	return nil
}

func (s *desktopEnvService) stopListen() {
	s.mu.Lock()
	srv := s.server
	ln := s.ln
	s.server = nil
	s.ln = nil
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

func (s *desktopEnvService) auth(next http.Handler) http.Handler {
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
		token := s.token
		s.mu.Unlock()
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *desktopEnvService) enroll(ctx context.Context, hub, code string) error {
	key, err := randomDesktopToken()
	if err != nil {
		return err
	}
	account := s.account()
	if account == "" {
		return errors.New("this GUI is not signed in to a MaClaw account")
	}
	body := map[string]any{
		"code":         code,
		"account":      account,
		"tenant_id":    s.tenant(),
		"desktopd_key": key,
		"version":      "gui-desktopd",
		"has_desktopd": true,
	}
	var out edgelink.Credentials
	if err := s.postJSON(ctx, hub+"/api/v1/edge/desktop-env/enroll", body, &out); err != nil {
		return err
	}
	if out.NodeID == "" || out.NodeSecret == "" {
		return errors.New("enrollment response is missing a secret")
	}
	out.HubURL = hub
	s.mu.Lock()
	s.token = key
	s.creds = out
	s.prefs.Enabled = true
	s.prefs.HubURL = hub
	s.status = desktopenv.StatusOnline
	s.errText = ""
	s.mu.Unlock()
	if err := s.writeState(); err != nil {
		return err
	}
	return s.reconnect(ctx)
}

func (s *desktopEnvService) reconnect(ctx context.Context) error {
	if err := s.listen(); err != nil {
		return err
	}
	s.mu.Lock()
	creds := s.creds
	addr := ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	if s.link != nil {
		s.link.stop()
		s.link = nil
	}
	s.mu.Unlock()
	if creds.NodeSecret == "" || addr == "" {
		return errors.New("desktop environment is not enrolled")
	}
	runner := newEdgelinkRunner(creds, map[string]string{edgelink.TargetDesktopd: addr})
	s.mu.Lock()
	s.link = runner
	s.prefs.Enabled = true
	s.mu.Unlock()
	runner.start(ctx)
	return nil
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

func (s *desktopEnvService) handleSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TenantID string `json:"tenant_id"`
		UserID   string `json:"user_id"`
		BotID    string `json:"bot_id"`
		Target   string `json:"target"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if desktopEnvTarget(in.Target, r) == iosSimTargetKind {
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
	addr := ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	token := s.token
	s.mu.Unlock()
	novnc := ""
	if granted && addr != "" {
		ticket := s.mintFrameTicket()
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + ticket + "/vnc.html?autoconnect=1"
	}
	_ = token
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
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if desktopEnvTarget(in.Target, r) == iosSimTargetKind {
		s.writeIOSSimView(w, account, botID)
		return
	}
	session := s.heldSession(account, botID)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	s.mu.Lock()
	addr := ""
	if s.ln != nil {
		addr = s.ln.Addr().String()
	}
	token := s.token
	s.mu.Unlock()
	novnc := ""
	if held && addr != "" {
		novnc = "http://127.0.0.1:" + portOf(addr) + "/v1/desktops/frame/" + s.mintFrameTicket() + "/vnc.html?autoconnect=1&view_only=1"
	}
	_ = token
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

func (s *desktopEnvService) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	if desktopEnvTarget(r.URL.Query().Get("target"), r) == iosSimTargetKind {
		s.writeIOSSimPNG(w, r, "")
		return
	}
	if !s.screenshotAllowed(r) {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	png, err := remote.NativeScreenshot()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(png)
	if err != nil {
		http.Error(w, "screenshot decode failed", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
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
	account, botID := s.sessionIdentity(firstNonEmpty(in.UserID, r.URL.Query().Get("user_id")), firstNonEmpty(in.BotID, r.URL.Query().Get("bot_id")), r.Header.Get("X-Bot-Id"))
	if desktopEnvTarget(in.Target, r) == iosSimTargetKind {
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

func (s *desktopEnvService) screenshotAllowed(r *http.Request) bool {
	userID, botID := "", ""
	if r.Body != nil && r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			return false
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var in struct {
			UserID string `json:"user_id"`
			BotID  string `json:"bot_id"`
		}
		_ = json.Unmarshal(raw, &in)
		userID, botID = in.UserID, in.BotID
	}
	if q := r.URL.Query(); userID == "" {
		userID = q.Get("user_id")
	}
	if botID == "" {
		botID = r.URL.Query().Get("bot_id")
	}
	account, bot := s.sessionIdentity(userID, botID, r.Header.Get("X-Bot-Id"))
	if bot == "" {
		return s.frameTicketHolds(r)
	}
	session := s.heldSession(account, bot)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	return held && holder.BotID == bot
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

func (s *desktopEnvService) handleCtl(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Request map[string]any `json:"request"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
	op, _ := in.Request["op"].(string)
	switch op {
	case "takeover_begin", "input_grant":
		writeDesktopJSON(w, map[string]any{"ok": true, "input_granted": true})
	case "takeover_end":
		writeDesktopJSON(w, map[string]any{"ok": true, "input_granted": false})
	default:
		writeDesktopJSON(w, map[string]any{"ok": true, "op": op})
	}
}

type frameTicket struct {
	Until  time.Time
	BotID  string
	Target string
	UDID   string
}

func (s *desktopEnvService) mintFrameTicket() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	ticket := hex.EncodeToString(buf[:])
	s.rememberFrameTicket(ticket, frameTicket{})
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

func (s *desktopEnvService) handleFrameTicket(w http.ResponseWriter, r *http.Request) {
	item, ok := s.frameTicketItem(r)
	if ok && item.Target == iosSimTargetKind {
		switch {
		case strings.HasSuffix(r.URL.Path, "/input"):
			s.writeIOSSimTicketInput(w, r, item)
		case strings.HasSuffix(r.URL.Path, "vnc.html"):
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(iosSimViewerHTML()))
		default:
			s.writeIOSSimPNG(w, r, item.UDID)
		}
		return
	}
	s.handleScreenshot(w, r)
}

func (s *desktopEnvService) tunnelAuth(r *http.Request) bool {
	s.mu.Lock()
	token := s.token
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
