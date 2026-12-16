package desktopd

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"

	"golang.org/x/crypto/bcrypt"
)

//go:embed admin.html
var adminPage []byte

// The admin UI is a small operator panel served from the desktopd process
// itself. First use creates the admin account (setup), after which the panel
// shows the API tokens Hub authenticates with and can add or remove extra
// ones. It is meant for the Docker host's loopback interface or an SSH
// tunnel — the deploy script keeps DESKTOPD_ADDR on 127.0.0.1 and the public
// reverse proxy forwards only /v1/*.

const (
	adminSessionCookie = "desktopd_admin_session"
	adminSessionTTL    = 24 * time.Hour
	adminCSRFHeader    = "X-Desktopd-Admin"
)

type adminCredentials struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
	CreatedAt    string `json:"created_at"`
}

// AdminToken is one API key the /v1/* bearer check accepts. The token is
// stored in clear text on purpose: the panel's job is to show it again, and
// the primary DESKTOPD_TOKEN already lives in clear text in the .env file.
type AdminToken struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Token     string `json:"token"`
	CreatedAt string `json:"created_at"`
}

type adminTokenFile struct {
	Tokens []AdminToken `json:"tokens"`
}

type adminSession struct {
	expires time.Time
}

type adminServer struct {
	svc       *Service
	primary   string
	stateDir  string
	page      []byte
	proxyKeys *ProxyKeySource
	egress    *EgressSource
	mu        sync.Mutex
	sessions  map[string]time.Time
	failures  map[string]*failures
	// writeMu serialises state-file mutations so two concurrent panel
	// requests cannot lose each other's changes. It is taken *after* the
	// session check, never while mu is held.
	writeMu sync.Mutex
	// tokens cache avoids re-reading api_tokens.json on every /v1 request;
	// invalidated by size+mtime comparison.
	cacheMu   sync.Mutex
	cacheSize int64
	cacheMod  time.Time
	cacheTok  []AdminToken
	// allowRemoteSetup relaxes setup's loopback-only rule, for operators who
	// must run the one-time setup over the network. Default is local only so
	// an exposed panel cannot be claimed by the first remote visitor.
	allowRemoteSetup bool
}

type failures struct {
	count    int
	blocked  time.Time
	lastFail time.Time
}

func newAdminServer(svc *Service, primary, stateDir string, page []byte, proxyKeys *ProxyKeySource, egress *EgressSource) *adminServer {
	return &adminServer{
		svc:       svc,
		primary:   primary,
		stateDir:  stateDir,
		page:      page,
		proxyKeys: proxyKeys,
		egress:    egress,
		sessions:  map[string]time.Time{},
		failures:  map[string]*failures{},
		// First-run setup is local-only by default: an exposed panel must
		// not be claimable by the first remote visitor. Operators who need
		// one remote setup window enable DESKTOPD_ALLOW_REMOTE_SETUP.
		allowRemoteSetup: strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_ALLOW_REMOTE_SETUP")), "1"),
	}
}

// ServeHTTP routes /admin and /admin/*.
func (a *adminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin")
	switch {
	case path == "" || path == "/" || path == "/index.html":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(a.page)
	case path == "/api/state":
		a.handleState(w, r)
	case path == "/api/setup":
		a.handleSetup(w, r)
	case path == "/api/login":
		a.handleLogin(w, r)
	case path == "/api/logout":
		a.handleLogout(w, r)
	case path == "/api/overview":
		a.withSession(w, r, a.handleOverview)
	case path == "/api/repair":
		a.withSession(w, r, a.handleRepair)
	case path == "/api/resources":
		a.withSession(w, r, a.handleResources)
	case path == "/api/tokens":
		a.withSession(w, r, a.handleTokens)
	case strings.HasPrefix(path, "/api/tokens/"):
		a.withSession(w, r, a.handleTokenDelete)
	case path == "/api/proxy-token":
		a.withSession(w, r, a.handleProxyToken)
	case path == "/api/egress-proxy":
		a.withSession(w, r, a.handleEgressProxy)
	case path == "/api/egress-proxy/test":
		a.withSession(w, r, a.handleEgressProxyTest)
	case path == "/api/hub-link":
		a.withSession(w, r, a.handleHubLink)
	case path == "/api/hub-link/disconnect":
		a.withSession(w, r, a.handleHubLinkDisconnect)
	case path == "/api/hub-link/connect":
		a.withSession(w, r, a.handleHubLinkConnect)
	case path == "/api/hub-link/direct":
		a.withSession(w, r, a.handleHubLinkDirect)
	default:
		http.NotFound(w, r)
	}
}

// ---------------------------------------------------------------------------
// state helpers

func (a *adminServer) credentials() (*adminCredentials, error) {
	raw, err := os.ReadFile(filepath.Join(a.stateDir, "admin.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var creds adminCredentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, err
	}
	if creds.Username == "" || creds.PasswordHash == "" {
		return nil, nil
	}
	return &creds, nil
}

func (a *adminServer) saveCredentials(creds *adminCredentials) error {
	raw, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	return a.writeStateFile("admin.json", raw)
}

func (a *adminServer) tokens() ([]AdminToken, error) {
	path := filepath.Join(a.stateDir, "api_tokens.json")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	a.cacheMu.Lock()
	if a.cacheTok != nil && a.cacheSize == info.Size() && a.cacheMod.Equal(info.ModTime()) {
		tokens := a.cacheTok
		a.cacheMu.Unlock()
		return tokens, nil
	}
	a.cacheMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file adminTokenFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	a.cacheMu.Lock()
	a.cacheTok = file.Tokens
	a.cacheSize = info.Size()
	a.cacheMod = info.ModTime()
	a.cacheMu.Unlock()
	return file.Tokens, nil
}

func (a *adminServer) saveTokens(tokens []AdminToken) error {
	if tokens == nil {
		tokens = []AdminToken{}
	}
	raw, err := json.MarshalIndent(adminTokenFile{Tokens: tokens}, "", "  ")
	if err != nil {
		return err
	}
	if err := a.writeStateFile("api_tokens.json", raw); err != nil {
		return err
	}
	// Keep the cache exact rather than invalidating it: the next stat may
	// still report the old mtime granularity on coarse filesystems.
	a.cacheMu.Lock()
	a.cacheTok = tokens
	if info, err := os.Stat(filepath.Join(a.stateDir, "api_tokens.json")); err == nil {
		a.cacheSize = info.Size()
		a.cacheMod = info.ModTime()
	}
	a.cacheMu.Unlock()
	return nil
}

// PutHubKey stores the extra key Hub uses after enrollment. A previous
// hub- key is replaced. The primary DESKTOPD_TOKEN is left untouched.
func (a *adminServer) PutHubKey(label, token string) error {
	label = strings.TrimSpace(label)
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(label, "hub-") || label == "hub-" {
		return fmt.Errorf("%w: hub key label", ErrInvalid)
	}
	if len(token) < 16 || len(token) > 128 || !validTokenCharset(token) {
		return fmt.Errorf("%w: hub key", ErrInvalid)
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	existing, err := a.tokens()
	if err != nil {
		return err
	}
	kept := make([]AdminToken, 0, len(existing)+1)
	for _, item := range existing {
		if strings.HasPrefix(item.Label, "hub-") {
			continue
		}
		kept = append(kept, item)
	}
	id, err := randomHex(8)
	if err != nil {
		return err
	}
	kept = append(kept, AdminToken{
		ID: id, Label: label, Token: token, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	return a.saveTokens(kept)
}

// HubKey returns the extra key stored for this node. A missing key is
// os.ErrNotExist. The primary DESKTOPD_TOKEN is not returned here.
func (a *adminServer) HubKey(label string) (string, error) {
	label = strings.TrimSpace(label)
	tokens, err := a.tokens()
	if err != nil {
		return "", err
	}
	for _, item := range tokens {
		if item.Label == label {
			token := strings.TrimSpace(item.Token)
			if token != "" {
				return token, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// DropHubKeys removes every hub- key. Panel-issued keys stay.
func (a *adminServer) DropHubKeys() error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	existing, err := a.tokens()
	if err != nil {
		return err
	}
	kept := make([]AdminToken, 0, len(existing))
	for _, item := range existing {
		if strings.HasPrefix(item.Label, "hub-") {
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == len(existing) {
		return nil
	}
	return a.saveTokens(kept)
}

func (a *adminServer) writeStateFile(name string, raw []byte) error {
	return writeStateFile(a.stateDir, name, raw)
}

// writeStateFile atomically writes a state JSON file: tmp + rename inside the
// state directory, 0600, directory created on demand.
func writeStateFile(dir, name string, raw []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// validTokenCharset restricts operator-issued keys to printable ASCII with no
// whitespace. The token travels in an Authorization header, where control or
// non-ASCII bytes would make Hub's request impossible to send.
func validTokenCharset(token string) bool {
	for _, ch := range token {
		if ch < 0x21 || ch > 0x7e {
			return false
		}
	}
	return len(token) > 0
}

func randomHex(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ---------------------------------------------------------------------------
// sessions

// requestIsHTTPS reports whether the browser reached the panel over TLS,
// either directly or through the TLS-terminating nginx vhost that sets
// X-Forwarded-Proto. Session cookies are marked Secure only in that case so
// plain loopback/SSH-tunnel access over http://127.0.0.1 keeps working.
func requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.Index(proto, ","); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func (a *adminServer) newSession(w http.ResponseWriter, r *http.Request) {
	token, err := randomHex(32)
	if err != nil {
		return
	}
	a.mu.Lock()
	a.sessions[token] = time.Now().Add(adminSessionTTL)
	for key, expires := range a.sessions {
		if time.Now().After(expires) {
			delete(a.sessions, key)
		}
	}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookie,
		Value:    token,
		Path:     "/admin",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(adminSessionTTL),
	})
}

func (a *adminServer) sessionValid(r *http.Request) bool {
	cookie, err := r.Cookie(adminSessionCookie)
	if err != nil || cookie.Value == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	expires, ok := a.sessions[cookie.Value]
	if !ok || time.Now().After(expires) {
		delete(a.sessions, cookie.Value)
		return false
	}
	return true
}

func (a *adminServer) endSession(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(adminSessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name: adminSessionCookie, Value: "", Path: "/admin", HttpOnly: true,
		Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

func (a *adminServer) withSession(w http.ResponseWriter, r *http.Request, next func(http.ResponseWriter, *http.Request)) {
	if !a.sessionValid(r) {
		writeErr(w, http.StatusUnauthorized, "admin login required")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(adminCSRFHeader) != "1" {
		writeErr(w, http.StatusForbidden, "missing admin header")
		return
	}
	next(w, r)
}

// ---------------------------------------------------------------------------
// handlers

func (a *adminServer) hubLinkView() map[string]any {
	link := a.svc.HubLink
	if link == nil {
		return map[string]any{"enabled": false}
	}
	st := link.Status()
	return map[string]any{
		"enabled":     true,
		"enrolled":    st.Enrolled,
		"hub_url":     st.HubURL,
		"node_id":     st.NodeID,
		"online":      st.Online,
		"error":       st.Error,
		"since":       st.Since,
		"srv_addr":    st.SrvAddr,
		"direct_base": st.DirectBase,
		"self":        strings.TrimSpace(link.Self),
	}
}

// srvAdminFromPanel reads the srv admin secret. A path on this machine
// (the design's file) is read here and is not sent back to the browser.
// A pasted secret is kept as itself, including one that happens to contain
// a slash, unless that exact name is a file on this machine.
func srvAdminFromPanel(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	path, isFile := srvAdminPath(raw)
	if !isFile {
		return raw, nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", errors.New("srv 管理密钥文件打不开")
	}
	if info.Size() > 4096 {
		return "", errors.New("srv 管理密钥文件太大")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("srv 管理密钥文件打不开")
	}
	secret := strings.TrimSpace(string(body))
	if secret == "" {
		return "", errors.New("srv 管理密钥文件是空的")
	}
	return secret, nil
}

// srvAdminPath reports a panel value that names a file. A slash inside a
// pasted secret is not enough: the value has to be a path, or an existing file.
func srvAdminPath(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	path := raw
	home := path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`)
	if home {
		dir, err := os.UserHomeDir()
		if err != nil {
			return path, true
		}
		path = filepath.Join(dir, strings.TrimLeft(path[1:], `/\`))
		return path, true
	}
	if !srvAdminPathShaped(raw) {
		info, err := os.Stat(raw)
		if err != nil || info.IsDir() {
			return "", false
		}
		return raw, true
	}
	return path, true
}

func srvAdminPathShaped(raw string) bool {
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, `.\`) || strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, `..\`) || strings.HasPrefix(raw, "~") {
		return true
	}
	return len(raw) >= 3 && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/')
}

func (a *adminServer) handleHubLink(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		writeJSON(w, http.StatusOK, a.hubLinkView())
	case http.MethodPost:
		if a.svc.HubLink == nil {
			writeErr(w, http.StatusNotFound, "hub link is disabled")
			return
		}
		var in struct {
			HubURL     string `json:"hub_url"`
			Code       string `json:"code"`
			DirectBase string `json:"direct_base"`
			HasSrv     bool   `json:"has_srv"`
			SrvAddr    string `json:"srv_addr"`
			SrvAdmin   string `json:"srv_admin_secret"`
		}
		if !decodeBody(w, r, &in) {
			return
		}
		if _, err := normalizeDirectBase(in.DirectBase); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		secret, secretErr := srvAdminFromPanel(in.SrvAdmin)
		if secretErr != nil {
			writeErr(w, http.StatusBadRequest, secretErr.Error())
			return
		}
		if _, err := a.svc.HubLink.EnrollWith(r.Context(), HubLinkEnroll{
			HubURL: in.HubURL, Code: in.Code, DirectBase: in.DirectBase,
			HasSrv: in.HasSrv, SrvAddr: in.SrvAddr, SrvAdmin: secret,
		}); err != nil {
			if errors.Is(err, ErrInvalid) {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, a.hubLinkView())
	case http.MethodDelete:
		if a.svc.HubLink == nil {
			writeJSON(w, http.StatusOK, a.hubLinkView())
			return
		}
		if err := a.svc.HubLink.Leave(); err != nil {
			writeErr(w, http.StatusInternalServerError, "hub link state could not be removed")
			return
		}
		writeJSON(w, http.StatusOK, a.hubLinkView())
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *adminServer) handleHubLinkDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if a.svc == nil || a.svc.HubLink == nil {
		writeErr(w, http.StatusNotFound, "hub link is disabled")
		return
	}
	var in struct {
		DirectBase string `json:"direct_base"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	hubSaved, err := a.svc.HubLink.SaveDirectBase(r.Context(), in.DirectBase)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			msg := err.Error()
			if i := strings.LastIndex(msg, ": "); i >= 0 {
				msg = msg[i+2:]
			}
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		writeErr(w, http.StatusInternalServerError, "内网访问地址没有保存")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "hub_saved": hubSaved, "direct_base": a.svc.HubLink.Status().DirectBase,
	})
}

func (a *adminServer) handleHubLinkDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if a.svc.HubLink != nil {
		a.svc.HubLink.Disconnect()
	}
	writeJSON(w, http.StatusOK, a.hubLinkView())
}

func (a *adminServer) handleHubLinkConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if a.svc.HubLink == nil {
		writeErr(w, http.StatusNotFound, "hub link is disabled")
		return
	}
	if _, err := a.svc.HubLink.Reconnect(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.hubLinkView())
}

func (a *adminServer) handleState(w http.ResponseWriter, r *http.Request) {
	creds, err := a.credentials()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "admin state is unreadable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup": creds == nil,
		"logged_in":   a.sessionValid(r),
	})
}

func (a *adminServer) handleSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// First-run admin setup is local-only: the deploy story is loopback or
	// an SSH tunnel, and the first visitor to an exposed panel must not be
	// able to claim the account the operator still needs to create.
	// isLoopbackRemote also rejects a loopback peer whose forwarding headers
	// name a public client (a local reverse proxy fronting the panel).
	if !a.allowRemoteSetup && !isLoopbackRemote(r) {
		writeErr(w, http.StatusForbidden, "admin setup is allowed from the server itself only; use loopback or an SSH tunnel")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeMessage(w, r, "invalid setup request", &in) {
		return
	}
	// Serialise the whole exists-check + write so two simultaneous first
	// requests cannot both pass.
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	creds, err := a.credentials()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "admin state is unreadable")
		return
	}
	if creds != nil {
		writeErr(w, http.StatusConflict, "admin account already exists")
		return
	}
	// bcrypt refuses a password longer than 72 bytes. A wider check used to
	// accept it here and then fail inside the hash with 500.
	if len(in.Password) < 8 || len(in.Password) > 72 {
		writeErr(w, http.StatusBadRequest, "password must be 8-72 bytes")
		return
	}
	hash, err := hashAdminPassword(in.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "password hashing failed")
		return
	}
	created := &adminCredentials{
		Username:     strings.TrimSpace(in.Username),
		PasswordHash: hash,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if created.Username == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return
	}
	if err := a.saveCredentials(created); err != nil {
		writeErr(w, http.StatusInternalServerError, "admin state is not writable")
		return
	}
	a.newSession(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *adminServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ip := clientIP(r)
	if !a.allowLogin(ip) {
		writeErr(w, http.StatusTooManyRequests, "too many failed logins; try again later")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeMessage(w, r, "invalid login request", &in) {
		return
	}
	creds, err := a.credentials()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "admin state is unreadable")
		return
	}
	if creds == nil {
		writeErr(w, http.StatusPreconditionRequired, "admin setup required")
		return
	}
	// A real bcrypt comparison runs for every attempt against the stored
	// hash, so the response time does not reveal which half failed.
	hashErr := bcrypt.CompareHashAndPassword([]byte(creds.PasswordHash), []byte(in.Password))
	userOK := subtle.ConstantTimeCompare([]byte(creds.Username), []byte(strings.TrimSpace(in.Username))) == 1
	if hashErr != nil || !userOK {
		a.recordFailure(ip)
		// One real bcrypt comparison always ran, so the response time does
		// not reveal which half failed.
		writeErr(w, http.StatusUnauthorized, "wrong username or password")
		return
	}
	a.newSession(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *adminServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	a.endSession(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type overviewDesktop struct {
	Container string `json:"container"`
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	Status    string `json:"status"`
}

func resourceSaveError(err error) (int, string) {
	if !errors.Is(err, desktop.ErrInvalid) {
		return http.StatusInternalServerError, "桌面大小没有保存"
	}
	switch {
	case strings.Contains(err.Error(), "cpus"):
		return http.StatusBadRequest, "CPU 要写成大于 0 的数字，例如 2"
	case strings.Contains(err.Error(), "shm"):
		return http.StatusBadRequest, "共享内存要带单位，例如 1g"
	default:
		return http.StatusBadRequest, "内存要带单位，例如 4g"
	}
}

func (a *adminServer) handleResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Memory  string `json:"memory"`
		CPUs    string `json:"cpus"`
		ShmSize string `json:"shm_size"`
		Restore bool   `json:"restore_auto"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid desktop size")
		return
	}
	if in.Restore {
		if a.svc != nil && a.svc.HubLink != nil {
			if err := a.svc.HubLink.PushResources(r.Context(), "", "", "", true); err != nil && !errors.Is(err, errHubResourcesGone) {
				writeErr(w, http.StatusBadGateway, err.Error())
				return
			}
		}
		a.writeMu.Lock()
		err := ClearPanelResources(a.stateDir)
		a.writeMu.Unlock()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "desktop size was not cleared")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "source": "auto"})
		return
	}
	if strings.TrimSpace(in.Memory) == "" || strings.TrimSpace(in.CPUs) == "" || strings.TrimSpace(in.ShmSize) == "" {
		writeErr(w, http.StatusBadRequest, "请填写内存、CPU 和共享内存，例如 4g、2、1g")
		return
	}
	a.writeMu.Lock()
	fitted, err := SavePanelResources(a.stateDir, in.Memory, in.CPUs, in.ShmSize)
	a.writeMu.Unlock()
	if err != nil {
		status, message := resourceSaveError(err)
		writeErr(w, status, message)
		return
	}
	hubSaved := true
	if a.svc != nil && a.svc.HubLink != nil {
		if err := a.svc.HubLink.PushResources(r.Context(), fitted.Memory, fitted.CPUs, fitted.ShmSize, false); err != nil {
			hubSaved = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "source": "panel", "hub_saved": hubSaved,
		"memory": fitted.Memory, "cpus": fitted.CPUs, "shm_size": fitted.ShmSize,
	})
}

// handleRepair applies one maintenance action to this desktop service:
// it rebuilds a missing desktop image, or mounts the host binderfs the
// Android containers need. It never removes an image that is there and
// never touches a running container.
func (a *adminServer) handleRepair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Target string `json:"target"`
		Image  string `json:"image"`
	}
	if !decodeMessage(w, r, "invalid repair request", &in) {
		return
	}
	out, err := a.svc.Repair(r.Context(), in.Target, in.Image)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *adminServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	tokens, err := a.tokens()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "api tokens are unreadable")
		return
	}
	shownMemory, shownCPUs, shownShm, resourceSource := shownDesktopResources()
	out := map[string]any{
		"advertise_host":   a.svc.advertiseHostOrEmpty(),
		"primary_token":    a.primary,
		"image":            DefaultImage,
		"image_sources":    a.svc.ImagePullStatuses(),
		"memory":           shownMemory,
		"cpus":             shownCPUs,
		"shm_size":         shownShm,
		"resources_source": resourceSource,
		"tokens":           tokens,
		"desktops":         a.desktops(r),
		// Forward-proxy display state comes straight from the process env:
		// the panel shows this configuration, it does not own it.
		"proxy": strings.EqualFold(strings.TrimSpace(os.Getenv("DESKTOPD_PROXY")), "1"),
		"proxy_addr": func() string {
			if addr := strings.TrimSpace(os.Getenv("DESKTOPD_PROXY_ADDR")); addr != "" {
				return addr
			}
			return DefaultForwardProxyAddr
		}(),
		"desktop_proxy": a.svc.DesktopProxyURL,
		// capabilities are what this machine can do right now: the
		// device kinds a bot can have here, the images it needs, and
		// the host prerequisites that are missing.
		"capabilities": a.svc.Capabilities(r.Context()),
	}
	out["docker_ok"], out["docker_version"] = a.dockerProbe(r)
	// The proxy key is displayed like the primary token: clear text on
	// purpose, since .env already holds it that way.
	if a.proxyKeys != nil {
		if key, fromPanel, err := a.proxyKeys.Get(); err == nil {
			out["proxy_token"] = key
			if fromPanel {
				out["proxy_token_source"] = "panel"
			} else {
				out["proxy_token_source"] = "env"
			}
		}
	}
	// The consumer egress config (which upstream to chain through, which URL
	// desktop containers get). Host and key decompose the stored URL so the
	// panel never makes the operator assemble a URL by hand.
	if a.egress != nil {
		if cfg, fromPanel, err := a.egress.Get(); err == nil {
			out["egress_upstream"] = cfg.Upstream
			out["egress_desktop_url"] = cfg.DesktopProxyURL
			if host, key, parseErr := splitUpstreamCredentials(cfg.Upstream); parseErr == nil {
				out["egress_upstream_host"] = host
				out["egress_upstream_key"] = key
			}
			if fromPanel {
				out["egress_source"] = "panel"
			} else {
				out["egress_source"] = "env"
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// splitUpstreamCredentials decomposes a composed proxy URL into its host part
// (scheme://host:port) and embedded key, for the panel's two inputs. The user
// name is always "docker"; a URL without credentials yields an empty key.
func splitUpstreamCredentials(raw string) (host, key string, err error) {
	u, err := parseUpstreamURL(raw)
	if err != nil {
		return "", "", err
	}
	host = u.Scheme + "://" + u.Host
	if u.User != nil {
		key, _ = u.User.Password()
	}
	return host, key, nil
}

// composeUpstreamURL builds the stored proxy URL from the panel's two inputs:
// host (optionally carrying an explicit scheme, defaulting to https) and the
// optional apikey. url.URL percent-encodes the userinfo, so keys with
// characters like "/" or "+" stay safe in proxy URLs.
// composeUpstreamURL builds the stored proxy URL from the panel's two inputs:
// host (optionally carrying its own http(s):// scheme, defaulting to https)
// and the optional apikey. url.UserPassword percent-encodes the userinfo, so
// keys with reserved characters like "/" stay safe in proxy URLs, while "+"
// and "=" are legal userinfo characters and need no escaping.
func composeUpstreamURL(host, key string) (string, error) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return "", fmt.Errorf("upstream host is required")
	}
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		// Any other scheme prefix is a typo (ftp://, socks5://...) and must
		// not be silently mangled into a hostname.
		if i := strings.Index(trimmed, "://"); i > 0 {
			return "", fmt.Errorf("upstream host %q uses unsupported scheme %q: use http(s):// or a bare host", trimmed, trimmed[:i])
		}
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return "", fmt.Errorf("upstream host %q does not parse as a host name", host)
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	if key != "" {
		u.User = url.UserPassword("docker", key)
	} else {
		u.User = url.User("docker")
	}
	return u.String(), nil
}

// egressProbeURLs mirror the desktop app's proxy test: a connectivity check
// that only answers through a working outbound proxy, plus an egress-IP
// tracer to show which machine the traffic left from.
var (
	egressProbeURL     = "https://www.google.com/generate_204"
	egressTraceURL     = "https://1.1.1.1/cdn-cgi/trace"
	testEgressUpstream = func(rawURL string) (latencyMS int64, egressIP string, err error) {
		u, err := parseUpstreamURL(rawURL)
		if err != nil {
			return 0, "", err
		}
		transport := &http.Transport{
			Proxy:                 http.ProxyURL(u),
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		}
		client := &http.Client{Timeout: 20 * time.Second, Transport: transport}
		defer transport.CloseIdleConnections()
		started := time.Now()
		resp, err := client.Get(egressProbeURL)
		if err != nil {
			return 0, "", err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			return int64(time.Since(started) / time.Millisecond), "", fmt.Errorf("通过代理访问 %s 得到 HTTP %d", egressProbeURL, resp.StatusCode)
		}
		latency := int64(time.Since(started) / time.Millisecond)
		traceResp, err := client.Get(egressTraceURL)
		if err != nil {
			return latency, "", nil // the probe succeeded; the trace is extra
		}
		defer traceResp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(traceResp.Body, 4<<10))
		if err != nil {
			return latency, "", nil
		}
		for _, line := range strings.Split(string(body), "\n") {
			if ip, found := strings.CutPrefix(strings.TrimSpace(line), "ip="); found && net.ParseIP(ip) != nil {
				return latency, ip, nil
			}
		}
		return latency, "", nil
	}
)

// dockerProxyDropIn is where the dockerd egress drop-in lives; the panel's
// egress sync writes the same file remote_deploy.sh manages.
const dockerProxyDropIn = "/etc/systemd/system/docker.service.d/maclaw-proxy.conf"

// dockerProxyNoProxyDefault matches remote_deploy.sh's list: Tencent's
// metadata and internal mirrors must stay off the proxy.
const dockerProxyNoProxyDefault = "localhost,127.0.0.1,::1,*.tencentyun.com,.tencentyun.com,mirror.ccs.tencentyun.com,mirrors.tencentyun.com,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"

// applyDockerProxy rewrites the dockerd systemd drop-in and restarts docker
// when the content changed. An empty upstream means the env state has no
// pull proxy: the drop-in is removed rather than filled with empty values.
// It runs real systemctl; tests replace it.
var applyDockerProxy = func(upstream, noProxy string) (restarted bool, err error) {
	if _, lookupErr := exec.LookPath("systemctl"); lookupErr != nil {
		return false, fmt.Errorf("no systemd on this host; configure dockerd env manually")
	}
	restart := func() (bool, error) {
		if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
			return false, fmt.Errorf("daemon-reload: %v: %s", err, out)
		}
		if out, err := exec.Command("systemctl", "restart", "docker").CombinedOutput(); err != nil {
			return false, fmt.Errorf("restart docker: %v: %s", err, out)
		}
		return true, nil
	}
	if upstream == "" {
		if _, statErr := os.Stat(dockerProxyDropIn); statErr != nil {
			if os.IsNotExist(statErr) {
				return false, nil
			}
			return false, statErr
		}
		if err := os.Remove(dockerProxyDropIn); err != nil {
			return false, err
		}
		return restart()
	}
	desired := "[Service]\n" +
		"Environment=\"HTTP_PROXY=" + upstream + "\"\n" +
		"Environment=\"HTTPS_PROXY=" + upstream + "\"\n" +
		"Environment=\"NO_PROXY=" + noProxy + "\"\n"
	if current, readErr := os.ReadFile(dockerProxyDropIn); readErr == nil && string(current) == desired {
		return false, nil
	}
	if err := writeStateFile(filepath.Dir(dockerProxyDropIn), filepath.Base(dockerProxyDropIn), []byte(desired)); err != nil {
		return false, err
	}
	return restart()
}

// handleEgressProxy replaces (POST) or clears (DELETE) the panel's consumer
// egress config: which upstream proxy to chain through and which URL desktop
// containers receive. Both resolve per use, so a change takes effect without
// a restart; sync_dockerd additionally rewrites the dockerd drop-in, which
// restarts docker and cuts open desktop sessions.
func (a *adminServer) handleEgressProxy(w http.ResponseWriter, r *http.Request) {
	if a.egress == nil {
		writeErr(w, http.StatusInternalServerError, "egress management is disabled (no state directory)")
		return
	}
	switch r.Method {
	case http.MethodPost:
		var in struct {
			Upstream        string `json:"upstream"`
			UpstreamHost    string `json:"upstream_host"`
			UpstreamKey     string `json:"upstream_key"`
			DesktopProxyURL string `json:"desktop_proxy_url"`
			SyncDocker      bool   `json:"sync_dockerd"`
		}
		if !decodeMessage(w, r, "invalid egress request", &in) {
			return
		}
		upstream := strings.TrimSpace(in.Upstream)
		// The panel's simplified form sends host + key and never a URL.
		if host := strings.TrimSpace(in.UpstreamHost); host != "" {
			composed, err := composeUpstreamURL(host, strings.TrimSpace(in.UpstreamKey))
			if err != nil {
				writeErr(w, http.StatusBadRequest, redactEgressMessage(err.Error(), in.UpstreamKey))
				return
			}
			upstream = composed
		}
		cfg := EgressConfig{Upstream: upstream, DesktopProxyURL: strings.TrimSpace(in.DesktopProxyURL)}
		// Validate before touching the store; normalizeEgressConfig's errors
		// are input errors and map to 400. They can echo the composed URL,
		// which carries the key, so the message is redacted.
		if _, err := normalizeEgressConfig(cfg); err != nil {
			writeErr(w, http.StatusBadRequest, redactEgressMessage(err.Error(), in.UpstreamKey))
			return
		}
		if a.rejectLiveIsolationProxy(w, cfg.DesktopProxyURL) {
			return
		}
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		if err := a.egress.Set(cfg); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.refreshRedroidProxiesAsync()
		out := map[string]any{"ok": true}
		if in.SyncDocker {
			restarted, err := applyDockerProxy(cfg.Upstream, dockerProxyNoProxyDefault)
			if err != nil {
				// The file change is already live for the chain and the
				// desktops; dockerd keeps its old env until this is fixed.
				out["docker_error"] = err.Error()
			}
			out["docker_restarted"] = restarted
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodDelete:
		if a.rejectLiveIsolationProxy(w, "") {
			return
		}
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		if err := a.egress.Clear(); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.refreshRedroidProxiesAsync()
		// Restoring the env state also restores the dockerd drop-in, so the
		// pull path follows the same fallback as the chain and the desktops.
		envFallback, _, err := a.egress.Get()
		out := map[string]any{"ok": true}
		if err == nil && envFallback.Upstream != "" {
			restarted, applyErr := applyDockerProxy(envFallback.Upstream, dockerProxyNoProxyDefault)
			out["docker_restarted"] = restarted
			if applyErr != nil {
				out["docker_error"] = applyErr.Error()
			}
		}
		writeJSON(w, http.StatusOK, out)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// rejectLiveIsolationProxy refuses a port change, or clearing the URL, while
// isolation listeners are bound. A host-only change keeps the port and is
// allowed. The check uses the configured URL, not the gateway rewrite.
func (a *adminServer) rejectLiveIsolationProxy(w http.ResponseWriter, next string) bool {
	if a == nil || a.svc == nil || !a.svc.UserIsolation {
		return false
	}
	if !isolationLiveProxyPortRejected(a.svc.configuredDesktopProxy(), next) {
		return false
	}
	writeErr(w, http.StatusBadRequest, "isolation proxy port cannot change while listeners are bound")
	return true
}

// refreshRedroidProxiesAsync pushes the just-written egress config into every
// remembered redroid container in the background: adb writes take seconds and
// the panel save must not block on them, while the writeMu lock is already
// released by the time the goroutine reads the config. The refresh itself is
// idempotent — the same settings rows the boot path writes — so a double save
// or a save racing a session open converges rather than conflicts.
func (a *adminServer) refreshRedroidProxiesAsync() {
	if a.svc == nil {
		return
	}
	go a.svc.refreshRedroidProxies()
}

// redactEgressMessage keeps the apikey out of panel-visible errors: the
// composed URL embeds it as userinfo, and parse failures echo that URL.
func redactEgressMessage(msg, key string) string {
	for _, variant := range []string{key, url.QueryEscape(key)} {
		if variant != "" {
			msg = strings.ReplaceAll(msg, variant, "***")
		}
	}
	return msg
}

// egressTestInput is the shape both the egress save and its test take: the
// simplified panel form (host + apikey) with the desktop URL along for
// validation.
type egressTestInput struct {
	UpstreamHost string `json:"upstream_host"`
	UpstreamKey  string `json:"upstream_key"`
}

// composeUpstreamFromInput validates the simplified form and returns the
// stored proxy URL. Input errors map to 400; the message is redacted.
func composeUpstreamFromInput(w http.ResponseWriter, in egressTestInput) string {
	if strings.TrimSpace(in.UpstreamHost) == "" {
		writeErr(w, http.StatusBadRequest, "upstream host is required")
		return ""
	}
	composed, err := composeUpstreamURL(strings.TrimSpace(in.UpstreamHost), strings.TrimSpace(in.UpstreamKey))
	if err != nil {
		writeErr(w, http.StatusBadRequest, redactEgressMessage(err.Error(), in.UpstreamKey))
		return ""
	}
	return composed
}

// handleEgressProxyTest verifies the panel's upstream host + key by actually
// connecting through them: a connectivity probe plus an egress-IP lookup, so
// the operator sees which machine the traffic would leave from.
func (a *adminServer) handleEgressProxyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in egressTestInput
	if !decodeMessage(w, r, "invalid egress request", &in) {
		return
	}
	composed := composeUpstreamFromInput(w, in)
	if composed == "" {
		return
	}
	latency, egressIP, err := testEgressUpstream(composed)
	result := map[string]any{"latency_ms": latency}
	if egressIP != "" {
		result["egress_ip"] = egressIP
	}
	if err != nil {
		result["ok"] = false
		result["message"] = redactEgressMessage(err.Error(), strings.TrimSpace(in.UpstreamKey))
	} else {
		result["ok"] = true
		result["message"] = "ok"
	}
	writeJSON(w, http.StatusOK, result)
}

// handleProxyToken replaces (POST) or clears (DELETE) the panel-set proxy
// key. A POST with an empty token generates one; both take effect on the
// next proxied connection without a restart.
func (a *adminServer) handleProxyToken(w http.ResponseWriter, r *http.Request) {
	if a.proxyKeys == nil {
		writeErr(w, http.StatusInternalServerError, "proxy key management is disabled (no state directory)")
		return
	}
	switch r.Method {
	case http.MethodPost:
		var in struct {
			Token string `json:"token"`
		}
		if !decodeMessage(w, r, "invalid proxy token request", &in) {
			return
		}
		token := strings.TrimSpace(in.Token)
		if token == "" {
			generated, err := randomHex(24)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "token generation failed")
				return
			}
			token = generated
		}
		if !validTokenCharset(token) {
			// Validate the input before touching the store or the lock.
			writeErr(w, http.StatusBadRequest, "token must be printable ASCII without whitespace")
			return
		}
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		if err := a.proxyKeys.Set(token); err != nil {
			// Set re-validates; a failure here is storage, not input.
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
	case http.MethodDelete:
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		if err := a.proxyKeys.Clear(); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *adminServer) handleTokens(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tokens, err := a.tokens()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "api tokens are unreadable")
			return
		}
		if tokens == nil {
			tokens = []AdminToken{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
	case http.MethodPost:
		var in struct {
			Label string `json:"label"`
			Token string `json:"token"`
		}
		if !decodeMessage(w, r, "invalid token request", &in) {
			return
		}
		a.writeMu.Lock()
		defer a.writeMu.Unlock()
		label := strings.TrimSpace(in.Label)
		if label == "" {
			writeErr(w, http.StatusBadRequest, "label is required")
			return
		}
		token := strings.TrimSpace(in.Token)
		if token == "" {
			generated, err := randomHex(24)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "token generation failed")
				return
			}
			token = generated
		}
		if len(token) < 16 || len(token) > 128 || !validTokenCharset(token) {
			writeErr(w, http.StatusBadRequest, "token must be 16-128 printable ASCII characters without whitespace")
			return
		}
		existing, err := a.tokens()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "api tokens are unreadable")
			return
		}
		for _, item := range existing {
			if item.Token == token {
				writeErr(w, http.StatusConflict, "this token already exists")
				return
			}
		}
		id, err := randomHex(8)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "token generation failed")
			return
		}
		entry := AdminToken{ID: id, Label: label, Token: token, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		// existing may be the shared cache slice returned by tokens(); copy
		// before appending so a concurrent reader never sees a write into
		// its spare capacity.
		updated := make([]AdminToken, 0, len(existing)+1)
		updated = append(updated, existing...)
		updated = append(updated, entry)
		if err := a.saveTokens(updated); err != nil {
			writeErr(w, http.StatusInternalServerError, "api tokens are not writable")
			return
		}
		writeJSON(w, http.StatusCreated, entry)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *adminServer) handleTokenDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/admin"), "/api/tokens/")
	id = strings.Trim(id, "/")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "token id is required")
		return
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	existing, err := a.tokens()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "api tokens are unreadable")
		return
	}
	kept := existing[:0:0]
	found := false
	for _, item := range existing {
		if item.ID == id {
			found = true
			continue
		}
		kept = append(kept, item)
	}
	if !found {
		writeErr(w, http.StatusNotFound, "token not found")
		return
	}
	if err := a.saveTokens(kept); err != nil {
		writeErr(w, http.StatusInternalServerError, "api tokens are not writable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// tokenAccepted reports whether a /v1/* bearer credential is the primary env
// token or one issued through the admin panel.
func (a *adminServer) tokenAccepted(token string) bool {
	if token == "" {
		return false
	}
	if a.primary != "" && subtle.ConstantTimeCompare([]byte(token), []byte(a.primary)) == 1 {
		return true
	}
	tokens, err := a.tokens()
	if err != nil {
		return false
	}
	for _, item := range tokens {
		if subtle.ConstantTimeCompare([]byte(token), []byte(item.Token)) == 1 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// docker introspection for the overview

// dockerProbe shells out once and reports both availability and version.
func (a *adminServer) dockerProbe(r *http.Request) (bool, string) {
	version, err := a.svc.docker(r.Context(), "version", "--format", "{{.Server.Version}}")
	return err == nil, strings.TrimSpace(version)
}

func (a *adminServer) desktops(r *http.Request) []overviewDesktop {
	out, err := a.svc.docker(r.Context(), "ps", "--filter", "label=maclaw.tenant", "--format", "{{.Names}}\\t{{.Label \"maclaw.tenant\"}}\\t{{.Label \"maclaw.user\"}}\\t{{.Status}}")
	if err != nil {
		return []overviewDesktop{}
	}
	desktops := []overviewDesktop{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 4 {
			continue
		}
		desktops = append(desktops, overviewDesktop{
			Container: fields[0], TenantID: fields[1], UserID: fields[2], Status: fields[3],
		})
	}
	return desktops
}

// ---------------------------------------------------------------------------
// login throttling

// remoteHost returns the peer host of the TCP connection, unbracketed so
// loopback checks cover ::1.
func remoteHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	return strings.Trim(host, "[]")
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(host), "[]"))
	return ip != nil && ip.IsLoopback()
}

// parseIPLiteral normalises one address from a forwarding header: optional
// quotes, brackets and port. A value that is not an IP literal (for example
// the "unknown" token some proxies send) is rejected so callers fail closed.
func parseIPLiteral(raw string) (string, bool) {
	raw = strings.Trim(strings.TrimSpace(raw), `"`)
	if raw == "" {
		return "", false
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.Trim(raw, "[]")
	ip := net.ParseIP(raw)
	if ip == nil {
		return "", false
	}
	return ip.String(), true
}

// forwardedClientIPs lists the client addresses named by proxy headers, hop
// by hop: X-Real-IP, then X-Forwarded-For entries, then Forwarded for=
// parameters. ok is false when a header is present but its address cannot be
// parsed, which callers treat as an untrusted remote client.
func forwardedClientIPs(r *http.Request) (ips []string, ok bool) {
	ok = true
	if raw := strings.TrimSpace(r.Header.Get("X-Real-IP")); raw != "" {
		ip, valid := parseIPLiteral(raw)
		if !valid {
			return nil, false
		}
		ips = append(ips, ip)
	}
	for _, raw := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			ip, valid := parseIPLiteral(part)
			if !valid {
				return nil, false
			}
			ips = append(ips, ip)
		}
	}
	for _, raw := range r.Header.Values("Forwarded") {
		seen := false
		for _, element := range strings.Split(raw, ",") {
			for _, param := range strings.Split(element, ";") {
				name, value, hasValue := strings.Cut(strings.TrimSpace(param), "=")
				if !hasValue || !strings.EqualFold(strings.TrimSpace(name), "for") {
					continue
				}
				seen = true
				ip, valid := parseIPLiteral(value)
				if !valid {
					return nil, false
				}
				ips = append(ips, ip)
			}
		}
		if !seen {
			return nil, false
		}
	}
	return ips, true
}

// clientIP extracts the peer host for login throttling. A non-loopback peer
// is always its own address: forwarding headers from an arbitrary peer are
// not trusted. Only when the peer is a loopback proxy (the nginx vhost or an
// SSH tunnel) do the forwarding headers take precedence, so every visitor no
// longer collapses into the single 127.0.0.1 bucket.
func clientIP(r *http.Request) string {
	host := remoteHost(r)
	if !isLoopbackHost(host) {
		return host
	}
	if ip, ok := parseIPLiteral(r.Header.Get("X-Real-IP")); ok {
		return ip
	}
	ips, ok := forwardedClientIPs(r)
	if !ok || len(ips) == 0 {
		return host
	}
	// The last hop is the address the trusted local proxy saw. Earlier
	// entries can be supplied by the client itself ($proxy_add_x_forwarded_for
	// appends the real peer), so a spoofed first entry must not choose the
	// throttling bucket.
	return ips[len(ips)-1]
}

// isLoopbackRemote reports whether the request reaches the server locally or
// through an SSH tunnel (which presents the server's own loopback as the
// peer). Forwarding headers must also name only loopback clients: a local
// reverse proxy turns a public request into RemoteAddr 127.0.0.1, so the peer
// alone cannot prove the visitor is local. Used to gate first-run admin setup.
func isLoopbackRemote(r *http.Request) bool {
	host := remoteHost(r)
	if host == "" || !isLoopbackHost(host) {
		return false
	}
	ips, ok := forwardedClientIPs(r)
	if !ok {
		return false
	}
	for _, ip := range ips {
		if !isLoopbackHost(ip) {
			return false
		}
	}
	return true
}

func (a *adminServer) allowLogin(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.failures[ip]
	if !ok {
		return true
	}
	if time.Now().After(entry.blocked) && time.Since(entry.lastFail) > 5*time.Minute {
		delete(a.failures, ip)
		return true
	}
	if !entry.blocked.IsZero() && time.Now().Before(entry.blocked) {
		return false
	}
	return entry.count < 10
}

func (a *adminServer) recordFailure(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.failures[ip]
	if !ok {
		entry = &failures{}
		a.failures[ip] = entry
	}
	entry.count++
	entry.lastFail = time.Now()
	if entry.count >= 10 {
		entry.blocked = time.Now().Add(5 * time.Minute)
		entry.count = 0
	}
}

// ---------------------------------------------------------------------------
// password hashing

func hashAdminPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("password is too short")
	}
	if len(password) > 72 {
		return "", errors.New("password is too long")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}
