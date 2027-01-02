package rdprelaymgr

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
	"github.com/google/uuid"
)

const (
	ScopePrivate = "private"
	ScopePublic  = "public"

	RoleOwner  = "owner"
	RoleMember = "member"

	PublicModeHubBuiltin = "hub_builtin"
	PublicModeExternal   = "external_relay"

	SettingPublicRelayMode = "rdp_public_relay_mode"

	MaxPrivateRelaysPerUser = 5
	ProbeTimeout            = 5 * time.Second
	SessionRetentionDays    = 30
)

var (
	ErrNotFound     = errors.New("rdp relay not found")
	ErrForbidden    = errors.New("forbidden")
	ErrInvalidURL   = errors.New("invalid relay endpoint url")
	ErrLimitReached = errors.New("private relay binding limit reached")
)

// RelayView is the sanitized API view of a registered relay (never exposes plaintext password).
type RelayView struct {
	ID              string         `json:"id"`
	Scope           string         `json:"scope"`
	Name            string         `json:"name"`
	EndpointURL     string         `json:"endpoint_url"`
	EndpointHost    string         `json:"endpoint_host"`
	RelayNodeID     string         `json:"relay_node_id"`
	TLSCertSHA256   string         `json:"tls_cert_sha256,omitempty"`
	OwnerUserID     string         `json:"owner_user_id,omitempty"`
	PasswordMasked  string         `json:"password_masked"`
	HasPassword     bool           `json:"has_password"`
	PasswordVersion int            `json:"password_version"`
	IsDefaultPublic bool           `json:"is_default_public"`
	Priority        int            `json:"priority"`
	Enabled         bool           `json:"enabled"`
	HealthStatus    string         `json:"health_status"`
	LastRTTMS       int64          `json:"last_rtt_ms"`
	ActiveRooms     int            `json:"active_rooms"`
	MaxRooms        int            `json:"max_rooms"`
	RelayVersion    string         `json:"relay_version,omitempty"`
	LastCheckedAt   int64          `json:"last_checked_at"`
	LastErrorCode   string         `json:"last_error_code,omitempty"`
	BindingCount    int            `json:"binding_count"`
	MyRole          string         `json:"my_role,omitempty"`
	IsPrimary       bool           `json:"is_primary,omitempty"`
	Bindings        []BindingView  `json:"bindings,omitempty"`
	CreatedAt       int64          `json:"created_at"`
	UpdatedAt       int64          `json:"updated_at"`
}

// BindingView represents one user bound to a private relay.
type BindingView struct {
	UserID    string `json:"user_id"`
	Role      string `json:"role"`
	IsPrimary bool   `json:"is_primary"`
	BoundAt   int64  `json:"bound_at"`
}

// RouteCandidate is one ordered transport candidate returned for a remote-control session.
type RouteCandidate struct {
	AttemptIdx    int    `json:"attempt_idx"`
	Mode          string `json:"mode"` // private_relay | public_relay | hub_builtin
	RelayID       string `json:"relay_id,omitempty"`
	RelayName     string `json:"relay_name,omitempty"`
	RelayURL      string `json:"relay_url,omitempty"`
	TLSCertSHA256 string `json:"tls_cert_sha256,omitempty"`
	RoomID        string `json:"room_id"`
	ViewerTicket  string `json:"viewer_ticket,omitempty"`
	HostTicket    string `json:"host_ticket,omitempty"`
	Permission    string `json:"permission"`
}

// SessionPlan is returned by POST /api/remote-control/grants/{id}/relay-session.
type SessionPlan struct {
	SessionID  string           `json:"session_id"`
	GrantID    string           `json:"grant_id"`
	Permission string           `json:"permission"`
	Candidates []RouteCandidate `json:"candidates"`
}

type cachedRelayKeys struct {
	pwdVer int
	keys   rdprelay.DerivedKeys
}

// Service manages registered public/private RDP relays, envelope-encrypted
// register passwords, multi-user bindings, health probes, and MRDP/3 tickets.
type Service struct {
	db            *sql.DB
	masterKey     []byte
	builtinEngine *rdprelay.Engine
	builtinSecret []byte

	rotateMu sync.Mutex
	keyLocks map[string]*sync.Mutex

	keyCacheMu sync.RWMutex
	keyCache   map[string]cachedRelayKeys

	allowPrivateCIDRs []*net.IPNet
}

func (s *Service) derivedKeysCached(relayID string, pwdVer int, pwd, salt string) (rdprelay.DerivedKeys, error) {
	if relayID != "" && pwdVer > 0 {
		s.keyCacheMu.RLock()
		if entry, ok := s.keyCache[relayID]; ok && entry.pwdVer == pwdVer && len(entry.keys.Ticket) == 32 {
			s.keyCacheMu.RUnlock()
			return entry.keys, nil
		}
		s.keyCacheMu.RUnlock()
	}
	keys, err := rdprelay.DeriveAllKeys(pwd, salt)
	if err != nil {
		return rdprelay.DerivedKeys{}, err
	}
	if relayID != "" && pwdVer > 0 {
		s.keyCacheMu.Lock()
		if s.keyCache == nil {
			s.keyCache = make(map[string]cachedRelayKeys)
		}
		s.keyCache[relayID] = cachedRelayKeys{pwdVer: pwdVer, keys: keys}
		s.keyCacheMu.Unlock()
	}
	return keys, nil
}

func (s *Service) invalidateKeyCache(relayID string) {
	s.keyCacheMu.Lock()
	delete(s.keyCache, relayID)
	s.keyCacheMu.Unlock()
}

// New creates a Service backed by db (relational SQLite tables, zero JSON blobs).
func New(db *sql.DB, masterKey []byte) (*Service, error) {
	if db == nil {
		return nil, errors.New("rdprelaymgr: nil db")
	}
	if len(masterKey) != 32 {
		sum := sha256.Sum256(masterKey)
		if len(masterKey) == 0 {
			// Fall back to process env or random ephemeral key (logged loudly).
			if raw := strings.TrimSpace(os.Getenv("MACLAW_RELAY_MASTER_KEY")); raw != "" {
				sum = sha256.Sum256([]byte(raw))
			} else {
				var buf [32]byte
				_, _ = rand.Read(buf[:])
				sum = buf
				log.Printf("[rdprelaymgr] warning: MACLAW_RELAY_MASTER_KEY not set; using ephemeral key")
			}
		}
		masterKey = sum[:]
	}
	builtinSecret := make([]byte, 32)
	_, _ = rand.Read(builtinSecret)

	s := &Service{
		db:            db,
		masterKey:     masterKey,
		builtinSecret: builtinSecret,
		keyLocks:      make(map[string]*sync.Mutex),
	}
	if raw := strings.TrimSpace(os.Getenv("MACLAW_ALLOW_PRIVATE_RELAY_CIDR")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if _, ipNet, err := net.ParseCIDR(strings.TrimSpace(part)); err == nil {
				s.allowPrivateCIDRs = append(s.allowPrivateCIDRs, ipNet)
			}
		}
	}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	s.builtinEngine = rdprelay.NewEngine(rdprelay.Config{
		NodeID:   "hub-builtin",
		Version:  "builtin",
		MaxRooms: 32,
		KeysProvider: func() ([]byte, int, error) {
			return s.builtinSecret, 1, nil
		},
	})
	return s, nil
}

// BuiltinEngine returns the shared corelib/rdprelay.Engine mounted on Hub.
func (s *Service) BuiltinEngine() *rdprelay.Engine { return s.builtinEngine }

func (s *Service) relayLock(id string) *sync.Mutex {
	s.rotateMu.Lock()
	defer s.rotateMu.Unlock()
	m := s.keyLocks[id]
	if m == nil {
		m = &sync.Mutex{}
		s.keyLocks[id] = m
	}
	return m
}

func (s *Service) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS rdp_relays (
			id                      TEXT PRIMARY KEY,
			tenant_id               TEXT NOT NULL DEFAULT '',
			scope                   TEXT NOT NULL,
			name                    TEXT NOT NULL DEFAULT '',
			endpoint_url            TEXT NOT NULL,
			endpoint_host           TEXT NOT NULL,
			relay_node_id           TEXT NOT NULL,
			kdf_salt                TEXT NOT NULL,
			tls_cert_sha256         TEXT NOT NULL DEFAULT '',
			owner_user_id           TEXT NOT NULL DEFAULT '',
			register_password_enc   BLOB NOT NULL,
			register_password_nonce BLOB NOT NULL,
			register_password_hash  TEXT NOT NULL,
			register_password_salt  TEXT NOT NULL,
			password_version        INTEGER NOT NULL DEFAULT 1,
			is_default_public       INTEGER NOT NULL DEFAULT 0,
			priority                INTEGER NOT NULL DEFAULT 100,
			enabled                 INTEGER NOT NULL DEFAULT 1,
			health_status           TEXT NOT NULL DEFAULT 'unknown',
			last_rtt_ms             INTEGER NOT NULL DEFAULT 0,
			active_rooms            INTEGER NOT NULL DEFAULT 0,
			max_rooms               INTEGER NOT NULL DEFAULT 32,
			relay_version           TEXT NOT NULL DEFAULT '',
			last_checked_at         INTEGER NOT NULL DEFAULT 0,
			last_error_code         TEXT NOT NULL DEFAULT '',
			created_at              INTEGER NOT NULL,
			updated_at              INTEGER NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relays_tenant_node ON rdp_relays(tenant_id, relay_node_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relays_tenant_endpoint ON rdp_relays(tenant_id, scope, endpoint_host)`,
		`CREATE INDEX IF NOT EXISTS idx_rdp_relays_scope_enabled ON rdp_relays(tenant_id, scope, enabled, priority)`,
		`CREATE INDEX IF NOT EXISTS idx_rdp_relays_owner ON rdp_relays(tenant_id, owner_user_id)`,
		`CREATE TABLE IF NOT EXISTS rdp_relay_user_bindings (
			id         TEXT PRIMARY KEY,
			tenant_id  TEXT NOT NULL DEFAULT '',
			relay_id   TEXT NOT NULL,
			user_id    TEXT NOT NULL,
			role       TEXT NOT NULL DEFAULT 'member',
			is_primary INTEGER NOT NULL DEFAULT 1,
			bound_at   INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			FOREIGN KEY (relay_id) REFERENCES rdp_relays(id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relay_bindings_relay_user ON rdp_relay_user_bindings(tenant_id, relay_id, user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_rdp_relay_bindings_user_primary ON rdp_relay_user_bindings(tenant_id, user_id, is_primary)`,
		`CREATE TABLE IF NOT EXISTS rdp_relay_sessions (
			room_id              TEXT PRIMARY KEY,
			tenant_id            TEXT NOT NULL DEFAULT '',
			grant_id             TEXT NOT NULL,
			relay_id             TEXT NOT NULL DEFAULT '',
			transport_mode       TEXT NOT NULL,
			controller_user_id   TEXT NOT NULL,
			target_user_id       TEXT NOT NULL,
			target_machine_id    TEXT NOT NULL,
			fallback_reason_code TEXT NOT NULL DEFAULT '',
			status               TEXT NOT NULL DEFAULT 'issued',
			created_at           INTEGER NOT NULL,
			closed_at            INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_rdp_relay_sessions_relay ON rdp_relay_sessions(tenant_id, relay_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_rdp_relay_sessions_created ON rdp_relay_sessions(created_at)`,
		`CREATE TABLE IF NOT EXISTS rdp_relay_settings (
			tenant_id TEXT NOT NULL DEFAULT '',
			key       TEXT NOT NULL,
			value     TEXT NOT NULL,
			PRIMARY KEY (tenant_id, key)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("rdprelaymgr migrate: %w", err)
		}
	}
	return nil
}

// StartBackgroundLoop runs periodic 60s health probes and daily session pruning.
func (s *Service) StartBackgroundLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		pruneTicker := time.NewTicker(24 * time.Hour)
		defer pruneTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.probeAllEnabled(ctx)
			case <-pruneTicker.C:
				s.PruneOldSessions(ctx)
			}
		}
	}()
}

// PruneOldSessions removes finished/stale session rows older than SessionRetentionDays.
func (s *Service) PruneOldSessions(ctx context.Context) {
	cutoff := time.Now().Add(-SessionRetentionDays * 24 * time.Hour).UnixMilli()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM rdp_relay_sessions WHERE created_at < ?`, cutoff)
}

func (s *Service) probeAllEnabled(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, tenant_id FROM rdp_relays WHERE enabled = 1`)
	if err != nil {
		return
	}
	type pair struct{ id, tenant string }
	var items []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.tenant); err == nil {
			items = append(items, p)
		}
	}
	_ = rows.Close()
	for _, p := range items {
		_, _ = s.Probe(ctx, p.tenant, p.id)
	}
}

func (s *Service) normalizeURL(raw string) (baseURL, host string, err error) {
	uStr := strings.TrimSpace(raw)
	if uStr == "" {
		return "", "", ErrInvalidURL
	}
	if !strings.Contains(uStr, "://") {
		uStr = "https://" + uStr
	}
	u, err := url.Parse(uStr)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", ErrInvalidURL
	}
	u.Path = ""
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	u.User = nil
	return strings.TrimRight(u.String(), "/"), strings.ToLower(u.Host), nil
}

func (s *Service) isBlockedIP(ip net.IP) bool {
	for _, allowed := range s.allowPrivateCIDRs {
		if allowed.Contains(ip) {
			return false
		}
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.IsPrivate() {
		return true
	}
	return false
}

func (s *Service) httpClient(pinnedCertSHA256 string) *http.Client {
	dialer := &net.Dialer{Timeout: ProbeTimeout}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	pin := strings.ToLower(strings.TrimSpace(pinnedCertSHA256))
	if pin != "" {
		tlsCfg.InsecureSkipVerify = true // verified manually via SHA-256 fingerprint pin
		tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("rdprelay: no peer certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != pin {
				return errors.New("rdprelay: tls certificate fingerprint mismatch")
			}
			return nil
		}
	}
	tr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("%s: resolve failed", rdprelay.ErrCodeUnreachable)
			}
			for _, ipAddr := range ips {
				if s.isBlockedIP(ipAddr.IP) {
					return nil, fmt.Errorf("%s: target address blocked by SSRF policy", rdprelay.ErrCodeUnreachable)
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   ProbeTimeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type remoteHealth struct {
	OK            bool   `json:"ok"`
	RelayNodeID   string `json:"relay_node_id"`
	Version       string `json:"version"`
	Proto         string `json:"proto"`
	KDFSalt       string `json:"kdf_salt"`
	TLSCertSHA256 string `json:"tls_cert_sha256"`
	ActiveRooms   int    `json:"active_rooms"`
	MaxRooms      int    `json:"max_rooms"`
}

func (s *Service) fetchHealthTOFU(ctx context.Context, baseURL string) (remoteHealth, string, int64, error) {
	start := time.Now()
	// First attempt normal system CA verification.
	client := s.httpClient("")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return remoteHealth{}, "", 0, err
	}
	resp, err := client.Do(req)
	usedPin := ""
	if err != nil && strings.HasPrefix(baseURL, "https://") && strings.Contains(err.Error(), "x509:") {
		// Fallback to TOFU for self-signed IP-only servers: capture real peer cert fingerprint.
		var capturedPin string
		tofuTr := s.httpClient("").Transport.(*http.Transport).Clone()
		tofuTr.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("no peer cert")
				}
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				capturedPin = hex.EncodeToString(sum[:])
				return nil
			},
		}
		tofuClient := &http.Client{
			Timeout:   ProbeTimeout,
			Transport: tofuTr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
		resp, err = tofuClient.Do(req2)
		if err == nil {
			usedPin = capturedPin
		}
	}
	if err != nil {
		return remoteHealth{}, "", 0, fmt.Errorf("%s: %v", rdprelay.ErrCodeUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return remoteHealth{}, "", 0, fmt.Errorf("%s: status %d", rdprelay.ErrCodeUnreachable, resp.StatusCode)
	}
	var h remoteHealth
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&h); err != nil || !h.OK || h.RelayNodeID == "" || h.KDFSalt == "" {
		return remoteHealth{}, "", 0, fmt.Errorf("%s: invalid health response", rdprelay.ErrCodeUnreachable)
	}
	if usedPin != "" && h.TLSCertSHA256 != "" && !strings.EqualFold(usedPin, h.TLSCertSHA256) {
		return remoteHealth{}, "", 0, fmt.Errorf("%s: certificate fingerprint mismatch", rdprelay.ErrCodeUnauthorized)
	}
	return h, usedPin, time.Since(start).Milliseconds(), nil
}

func (s *Service) signedAdminCall(ctx context.Context, baseURL, pin, method, path string, adminKey []byte, body any, dest any) (int, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return 0, err
		}
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := strings.ReplaceAll(uuid.NewString(), "-", "")
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(rdprelay.HeaderRelayTimestamp, ts)
	req.Header.Set(rdprelay.HeaderRelayNonce, nonce)
	req.Header.Set(rdprelay.HeaderRelayAuth, rdprelay.AdminMAC(adminKey, method, path, ts, nonce, raw))
	resp, err := s.httpClient(pin).Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s: %v", rdprelay.ErrCodeUnreachable, err)
	}
	defer resp.Body.Close()
	if dest != nil && resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(dest)
	}
	return resp.StatusCode, nil
}

func maskPassword(p string) string {
	t := strings.TrimSpace(p)
	if len(t) <= 6 {
		return "••••••"
	}
	if len(t) <= 10 {
		return t[:2] + "••••" + t[len(t)-2:]
	}
	return t[:5] + "••••••" + t[len(t)-4:]
}

func (s *Service) encryptPassword(pwd string) ([]byte, []byte, string, string, error) {
	ct, nonce, err := rdprelay.EncryptWithKey(s.masterKey, []byte(pwd))
	if err != nil {
		return nil, nil, "", "", err
	}
	salt, err := rdprelay.GenerateSalt()
	if err != nil {
		return nil, nil, "", "", err
	}
	return ct, nonce, rdprelay.HashPassword(pwd, salt), salt, nil
}

func (s *Service) decryptPassword(ct, nonce []byte) (string, error) {
	plain, err := rdprelay.DecryptWithKey(s.masterKey, ct, nonce)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// RegisterPrivate registers a new private relay or joins an existing one shared by password.
func (s *Service) RegisterPrivate(ctx context.Context, tenantID, userID, rawURL, name, registerPassword string) (RelayView, error) {
	if err := rdprelay.ValidatePassword(registerPassword); err != nil {
		return RelayView{}, err
	}
	baseURL, host, err := s.normalizeURL(rawURL)
	if err != nil {
		return RelayView{}, err
	}
	health, pin, rtt, err := s.fetchHealthTOFU(ctx, baseURL)
	if err != nil {
		return RelayView{}, err
	}
	keys, err := rdprelay.DeriveAllKeys(registerPassword, health.KDFSalt)
	if err != nil {
		return RelayView{}, err
	}
	var verifyResp struct {
		OK              bool `json:"ok"`
		PasswordVersion int  `json:"password_version"`
		MaxRooms        int  `json:"max_rooms"`
		ActiveRooms     int  `json:"active_rooms"`
	}
	status, err := s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/verify", keys.Admin, map[string]any{}, &verifyResp)
	if err != nil {
		return RelayView{}, err
	}
	if status != http.StatusOK || !verifyResp.OK {
		return RelayView{}, errors.New(rdprelay.ErrCodeUnauthorized)
	}
	if strings.TrimSpace(name) == "" {
		name = "Relay (" + host + ")"
	}
	now := time.Now().UnixMilli()

	// Check if physical node already registered.
	var existingID, existingScope, existingOwner string
	err = s.db.QueryRowContext(ctx, `SELECT id, scope, owner_user_id FROM rdp_relays WHERE tenant_id = ? AND relay_node_id = ?`,
		tenantID, health.RelayNodeID).Scan(&existingID, &existingScope, &existingOwner)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RelayView{}, err
	}
	if existingID != "" {
		if existingScope == ScopePublic {
			return RelayView{}, errors.New(rdprelay.ErrCodeAlreadyPublic)
		}
		// Ensure binding count limit for user.
		var alreadyBound int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
			tenantID, existingID, userID).Scan(&alreadyBound)
		if alreadyBound == 0 {
			var totalBound int
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND user_id = ?`,
				tenantID, userID).Scan(&totalBound)
			if totalBound >= MaxPrivateRelaysPerUser {
				return RelayView{}, ErrLimitReached
			}
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return RelayView{}, err
		}
		defer tx.Rollback()
		// Owner updating endpoint URL (e.g., new Elastic IP / domain).
		if existingOwner == userID {
			_, _ = tx.ExecContext(ctx, `UPDATE rdp_relays SET endpoint_url = ?, endpoint_host = ?, tls_cert_sha256 = ?, health_status = 'online', last_rtt_ms = ?, last_checked_at = ?, updated_at = ? WHERE id = ?`,
				baseURL, host, pin, rtt, now, now, existingID)
		}
		_, _ = tx.ExecContext(ctx, `UPDATE rdp_relay_user_bindings SET is_primary = 0 WHERE tenant_id = ? AND user_id = ?`, tenantID, userID)
		role := RoleMember
		if existingOwner == userID {
			role = RoleOwner
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO rdp_relay_user_bindings (id, tenant_id, relay_id, user_id, role, is_primary, bound_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(tenant_id, relay_id, user_id) DO UPDATE SET is_primary = 1, updated_at = excluded.updated_at`,
			"rb_"+uuid.NewString(), tenantID, existingID, userID, role, now, now)
		if err != nil {
			return RelayView{}, err
		}
		if err := tx.Commit(); err != nil {
			return RelayView{}, err
		}
		return s.getRelayViewForUser(ctx, tenantID, userID, existingID)
	}

	// New private relay.
	var totalBound int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND user_id = ?`,
		tenantID, userID).Scan(&totalBound)
	if totalBound >= MaxPrivateRelaysPerUser {
		return RelayView{}, ErrLimitReached
	}
	ct, nonce, hash, salt, err := s.encryptPassword(registerPassword)
	if err != nil {
		return RelayView{}, err
	}
	relayID := "rdpr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RelayView{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO rdp_relays (
		id, tenant_id, scope, name, endpoint_url, endpoint_host, relay_node_id, kdf_salt, tls_cert_sha256, owner_user_id,
		register_password_enc, register_password_nonce, register_password_hash, register_password_salt,
		password_version, is_default_public, priority, enabled, health_status, last_rtt_ms, active_rooms, max_rooms, relay_version, last_checked_at, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 100, 1, 'online', ?, ?, ?, ?, ?, ?, ?)`,
		relayID, tenantID, ScopePrivate, strings.TrimSpace(name), baseURL, host, health.RelayNodeID, health.KDFSalt, pin, userID,
		ct, nonce, hash, salt, verifyResp.PasswordVersion, rtt, verifyResp.ActiveRooms, verifyResp.MaxRooms, health.Version, now, now, now)
	if err != nil {
		return RelayView{}, err
	}
	_, _ = tx.ExecContext(ctx, `UPDATE rdp_relay_user_bindings SET is_primary = 0 WHERE tenant_id = ? AND user_id = ?`, tenantID, userID)
	_, err = tx.ExecContext(ctx, `INSERT INTO rdp_relay_user_bindings (id, tenant_id, relay_id, user_id, role, is_primary, bound_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?)`,
		"rb_"+uuid.NewString(), tenantID, relayID, userID, RoleOwner, now, now)
	if err != nil {
		return RelayView{}, err
	}
	if err := tx.Commit(); err != nil {
		return RelayView{}, err
	}
	return s.getRelayViewForUser(ctx, tenantID, userID, relayID)
}

// RegisterPublic allows a Hub admin to register a public external relay.
func (s *Service) RegisterPublic(ctx context.Context, tenantID, adminUserID, rawURL, name, registerPassword string, priority int) (RelayView, error) {
	if err := rdprelay.ValidatePassword(registerPassword); err != nil {
		return RelayView{}, err
	}
	baseURL, host, err := s.normalizeURL(rawURL)
	if err != nil {
		return RelayView{}, err
	}
	health, pin, rtt, err := s.fetchHealthTOFU(ctx, baseURL)
	if err != nil {
		return RelayView{}, err
	}
	keys, err := rdprelay.DeriveAllKeys(registerPassword, health.KDFSalt)
	if err != nil {
		return RelayView{}, err
	}
	var verifyResp struct {
		OK              bool `json:"ok"`
		PasswordVersion int  `json:"password_version"`
		MaxRooms        int  `json:"max_rooms"`
		ActiveRooms     int  `json:"active_rooms"`
	}
	status, err := s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/verify", keys.Admin, map[string]any{}, &verifyResp)
	if err != nil {
		return RelayView{}, err
	}
	if status != http.StatusOK || !verifyResp.OK {
		return RelayView{}, errors.New(rdprelay.ErrCodeUnauthorized)
	}
	if strings.TrimSpace(name) == "" {
		name = "Public Relay (" + host + ")"
	}
	if priority <= 0 {
		priority = 100
	}
	ct, nonce, hash, salt, err := s.encryptPassword(registerPassword)
	if err != nil {
		return RelayView{}, err
	}
	relayID := "rdpr_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	now := time.Now().UnixMilli()
	_, err = s.db.ExecContext(ctx, `INSERT INTO rdp_relays (
		id, tenant_id, scope, name, endpoint_url, endpoint_host, relay_node_id, kdf_salt, tls_cert_sha256, owner_user_id,
		register_password_enc, register_password_nonce, register_password_hash, register_password_salt,
		password_version, is_default_public, priority, enabled, health_status, last_rtt_ms, active_rooms, max_rooms, relay_version, last_checked_at, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 1, 'online', ?, ?, ?, ?, ?, ?, ?)`,
		relayID, tenantID, ScopePublic, strings.TrimSpace(name), baseURL, host, health.RelayNodeID, health.KDFSalt, pin, adminUserID,
		ct, nonce, hash, salt, verifyResp.PasswordVersion, priority, rtt, verifyResp.ActiveRooms, verifyResp.MaxRooms, health.Version, now, now, now)
	if err != nil {
		return RelayView{}, err
	}
	return s.getRelayViewAdmin(ctx, tenantID, relayID)
}

// GetPublicMode returns PublicModeHubBuiltin or PublicModeExternal.
func (s *Service) GetPublicMode(ctx context.Context, tenantID string) string {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM rdp_relay_settings WHERE tenant_id = ? AND key = ?`, tenantID, SettingPublicRelayMode).Scan(&val)
	if err != nil || (val != PublicModeExternal && val != PublicModeHubBuiltin) {
		return PublicModeHubBuiltin
	}
	return val
}

// SetDefaultPublic sets either hub_builtin (relayID == "") or an external public relay as default.
func (s *Service) SetDefaultPublic(ctx context.Context, tenantID, mode, relayID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.ExecContext(ctx, `UPDATE rdp_relays SET is_default_public = 0 WHERE tenant_id = ? AND scope = ?`, tenantID, ScopePublic)
	if mode == PublicModeExternal && strings.TrimSpace(relayID) != "" {
		res, err := tx.ExecContext(ctx, `UPDATE rdp_relays SET is_default_public = 1, enabled = 1, updated_at = ? WHERE tenant_id = ? AND id = ? AND scope = ?`,
			time.Now().UnixMilli(), tenantID, relayID, ScopePublic)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
	} else {
		mode = PublicModeHubBuiltin
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO rdp_relay_settings (tenant_id, key, value) VALUES (?, ?, ?)
		ON CONFLICT(tenant_id, key) DO UPDATE SET value = excluded.value`, tenantID, SettingPublicRelayMode, mode)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ListForUser returns the private relays bound to userID plus current public channel info.
func (s *Service) ListForUser(ctx context.Context, tenantID, userID string) ([]RelayView, string, string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id FROM rdp_relays r
		JOIN rdp_relay_user_bindings b ON b.relay_id = r.id AND b.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND b.user_id = ?
		ORDER BY b.is_primary DESC, b.bound_at ASC`, tenantID, userID)
	if err != nil {
		return nil, "", "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	out := make([]RelayView, 0, len(ids))
	for _, id := range ids {
		if v, err := s.getRelayViewForUser(ctx, tenantID, userID, id); err == nil {
			out = append(out, v)
		}
	}
	pubMode := s.GetPublicMode(ctx, tenantID)
	pubLabel := "Hub 默认通道"
	if pubMode == PublicModeExternal {
		var name string
		if err := s.db.QueryRowContext(ctx, `SELECT name FROM rdp_relays WHERE tenant_id = ? AND scope = ? AND is_default_public = 1 LIMIT 1`,
			tenantID, ScopePublic).Scan(&name); err == nil && name != "" {
			pubLabel = name
		}
	}
	return out, pubMode, pubLabel, nil
}

// ListAdmin returns full public & private relay lists with bound users.
func (s *Service) ListAdmin(ctx context.Context, tenantID string) (pubMode string, publicList []RelayView, privateList []RelayView, activeSessions int, err error) {
	pubMode = s.GetPublicMode(ctx, tenantID)
	rows, err := s.db.QueryContext(ctx, `SELECT id, scope FROM rdp_relays WHERE tenant_id = ? ORDER BY priority ASC, created_at ASC`, tenantID)
	if err != nil {
		return pubMode, nil, nil, 0, err
	}
	type pair struct{ id, scope string }
	var items []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.scope); err == nil {
			items = append(items, p)
		}
	}
	_ = rows.Close()
	publicList = make([]RelayView, 0)
	privateList = make([]RelayView, 0)
	for _, p := range items {
		v, err := s.getRelayViewAdmin(ctx, tenantID, p.id)
		if err != nil {
			continue
		}
		activeSessions += v.ActiveRooms
		if p.scope == ScopePublic {
			publicList = append(publicList, v)
		} else {
			privateList = append(privateList, v)
		}
	}
	activeSessions += s.builtinEngine.Stats().ActiveRooms
	return pubMode, publicList, privateList, activeSessions, nil
}

func (s *Service) getRelayViewForUser(ctx context.Context, tenantID, userID, relayID string) (RelayView, error) {
	v, err := s.getRelayViewAdmin(ctx, tenantID, relayID)
	if err != nil {
		return RelayView{}, err
	}
	v.Bindings = nil // do not expose other users' IDs to non-admin clients
	var role string
	var isPrimary int
	err = s.db.QueryRowContext(ctx, `SELECT role, is_primary FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
		tenantID, relayID, userID).Scan(&role, &isPrimary)
	if err != nil {
		return RelayView{}, ErrForbidden
	}
	v.MyRole = role
	v.IsPrimary = isPrimary == 1
	return v, nil
}

func (s *Service) getRelayViewAdmin(ctx context.Context, tenantID, relayID string) (RelayView, error) {
	var v RelayView
	var ct, nonce []byte
	var isDef, enabled int
	err := s.db.QueryRowContext(ctx, `SELECT id, scope, name, endpoint_url, endpoint_host, relay_node_id, tls_cert_sha256, owner_user_id,
		register_password_enc, register_password_nonce, password_version, is_default_public, priority, enabled,
		health_status, last_rtt_ms, active_rooms, max_rooms, relay_version, last_checked_at, last_error_code, created_at, updated_at
		FROM rdp_relays WHERE tenant_id = ? AND id = ?`, tenantID, relayID).
		Scan(&v.ID, &v.Scope, &v.Name, &v.EndpointURL, &v.EndpointHost, &v.RelayNodeID, &v.TLSCertSHA256, &v.OwnerUserID,
			&ct, &nonce, &v.PasswordVersion, &isDef, &v.Priority, &enabled,
			&v.HealthStatus, &v.LastRTTMS, &v.ActiveRooms, &v.MaxRooms, &v.RelayVersion, &v.LastCheckedAt, &v.LastErrorCode, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RelayView{}, ErrNotFound
	}
	if err != nil {
		return RelayView{}, err
	}
	v.IsDefaultPublic = isDef == 1
	v.Enabled = enabled == 1
	v.HasPassword = len(ct) > 0
	if plain, err := s.decryptPassword(ct, nonce); err == nil {
		v.PasswordMasked = maskPassword(plain)
	}
	bRows, err := s.db.QueryContext(ctx, `SELECT user_id, role, is_primary, bound_at FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? ORDER BY bound_at ASC`,
		tenantID, relayID)
	if err == nil {
		for bRows.Next() {
			var b BindingView
			var prim int
			if err := bRows.Scan(&b.UserID, &b.Role, &prim, &b.BoundAt); err == nil {
				b.IsPrimary = prim == 1
				v.Bindings = append(v.Bindings, b)
			}
		}
		_ = bRows.Close()
	}
	v.BindingCount = len(v.Bindings)
	return v, nil
}

// RevealPassword decrypts and returns the plaintext register password.
// When asAdmin is false, the caller must be bound to the private relay.
func (s *Service) RevealPassword(ctx context.Context, tenantID, userID, relayID string, asAdmin bool) (string, error) {
	if !asAdmin {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
			tenantID, relayID, userID).Scan(&exists); err != nil || exists == 0 {
			return "", ErrForbidden
		}
	}
	var ct, nonce []byte
	err := s.db.QueryRowContext(ctx, `SELECT register_password_enc, register_password_nonce FROM rdp_relays WHERE tenant_id = ? AND id = ?`,
		tenantID, relayID).Scan(&ct, &nonce)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	pwd, err := s.decryptPassword(ct, nonce)
	if err == nil {
		log.Printf("[rdprelaymgr] password revealed relay=%s actor=%s admin=%v", relayID, userID, asAdmin)
	}
	return pwd, err
}

// RotatePassword updates the register password on the remote rdprelay node first,
// then commits the new encrypted password in SQLite. Optional revokeOtherMembers
// removes member bindings and kicks active sessions signed with older pwd_ver.
func (s *Service) RotatePassword(ctx context.Context, tenantID, actorUserID, relayID, newPassword string, revokeOtherMembers, asAdmin bool) (int, error) {
	if err := rdprelay.ValidatePassword(newPassword); err != nil {
		return 0, err
	}
	lock := s.relayLock(relayID)
	lock.Lock()
	defer lock.Unlock()

	var baseURL, pin, salt, ownerID string
	var ct, nonce []byte
	var pwdVer int
	err := s.db.QueryRowContext(ctx, `SELECT endpoint_url, tls_cert_sha256, kdf_salt, owner_user_id, register_password_enc, register_password_nonce, password_version
		FROM rdp_relays WHERE tenant_id = ? AND id = ?`, tenantID, relayID).
		Scan(&baseURL, &pin, &salt, &ownerID, &ct, &nonce, &pwdVer)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if !asAdmin && ownerID != actorUserID {
		return 0, ErrForbidden
	}
	oldPwd, err := s.decryptPassword(ct, nonce)
	if err != nil {
		return 0, err
	}
	oldKeys, err := s.derivedKeysCached(relayID, pwdVer, oldPwd, salt)
	if err != nil {
		return 0, err
	}
	encNew, encNonce, err := rdprelay.EncryptWithKey(oldKeys.Rotate, []byte(newPassword))
	if err != nil {
		return 0, err
	}
	var rotResp struct {
		OK              bool `json:"ok"`
		PasswordVersion int  `json:"password_version"`
	}
	status, err := s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/rotate-password", oldKeys.Admin, map[string]any{
		"expected_pwd_ver": pwdVer,
		"ciphertext_b64":   base64.StdEncoding.EncodeToString(encNew),
		"nonce_b64":        base64.StdEncoding.EncodeToString(encNonce),
	}, &rotResp)
	if err != nil {
		return 0, err
	}
	if status == http.StatusConflict {
		return 0, errors.New(rdprelay.ErrCodeVersionConflict)
	}
	if status != http.StatusOK || !rotResp.OK {
		return 0, errors.New(rdprelay.ErrCodeUnauthorized)
	}

	newCT, newNonce, newHash, newSalt, err := s.encryptPassword(newPassword)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE rdp_relays SET register_password_enc = ?, register_password_nonce = ?, register_password_hash = ?, register_password_salt = ?, password_version = ?, updated_at = ? WHERE id = ?`,
		newCT, newNonce, newHash, newSalt, rotResp.PasswordVersion, time.Now().UnixMilli(), relayID)
	if err != nil {
		return 0, err
	}
	if revokeOtherMembers {
		_, _ = tx.ExecContext(ctx, `DELETE FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND role = ?`, tenantID, relayID, RoleMember)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if revokeOtherMembers {
		s.invalidateKeyCache(relayID)
		if newKeys, err := s.derivedKeysCached(relayID, rotResp.PasswordVersion, newPassword, salt); err == nil {
			_, _ = s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/kick", newKeys.Admin, map[string]any{
				"min_pwd_ver": rotResp.PasswordVersion,
			}, nil)
		}
	} else {
		s.invalidateKeyCache(relayID)
	}
	return rotResp.PasswordVersion, nil
}

// Resync re-verifies a relay whose password or self-signed cert was manually reset.
func (s *Service) Resync(ctx context.Context, tenantID, actorUserID, relayID, currentPassword string, asAdmin bool) (RelayView, error) {
	if err := rdprelay.ValidatePassword(currentPassword); err != nil {
		return RelayView{}, err
	}
	var baseURL, ownerID string
	err := s.db.QueryRowContext(ctx, `SELECT endpoint_url, owner_user_id FROM rdp_relays WHERE tenant_id = ? AND id = ?`,
		tenantID, relayID).Scan(&baseURL, &ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return RelayView{}, ErrNotFound
	}
	if err != nil {
		return RelayView{}, err
	}
	if !asAdmin && ownerID != actorUserID {
		return RelayView{}, ErrForbidden
	}
	health, pin, rtt, err := s.fetchHealthTOFU(ctx, baseURL)
	if err != nil {
		return RelayView{}, err
	}
	keys, err := rdprelay.DeriveAllKeys(currentPassword, health.KDFSalt)
	if err != nil {
		return RelayView{}, err
	}
	var verifyResp struct {
		OK              bool `json:"ok"`
		PasswordVersion int  `json:"password_version"`
		MaxRooms        int  `json:"max_rooms"`
		ActiveRooms     int  `json:"active_rooms"`
	}
	status, err := s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/verify", keys.Admin, map[string]any{}, &verifyResp)
	if err != nil || status != http.StatusOK || !verifyResp.OK {
		if err != nil {
			return RelayView{}, err
		}
		return RelayView{}, errors.New(rdprelay.ErrCodeUnauthorized)
	}
	ct, nonce, hash, salt, err := s.encryptPassword(currentPassword)
	if err != nil {
		return RelayView{}, err
	}
	now := time.Now().UnixMilli()
	_, err = s.db.ExecContext(ctx, `UPDATE rdp_relays SET kdf_salt = ?, tls_cert_sha256 = ?, register_password_enc = ?, register_password_nonce = ?, register_password_hash = ?, register_password_salt = ?, password_version = ?, health_status = 'online', last_rtt_ms = ?, active_rooms = ?, max_rooms = ?, last_error_code = '', last_checked_at = ?, updated_at = ? WHERE id = ?`,
		health.KDFSalt, pin, ct, nonce, hash, salt, verifyResp.PasswordVersion, rtt, verifyResp.ActiveRooms, verifyResp.MaxRooms, now, now, relayID)
	if err != nil {
		return RelayView{}, err
	}
	if asAdmin {
		return s.getRelayViewAdmin(ctx, tenantID, relayID)
	}
	return s.getRelayViewForUser(ctx, tenantID, actorUserID, relayID)
}

// SetPrimary marks relayID as userID's active primary private relay.
func (s *Service) SetPrimary(ctx context.Context, tenantID, userID, relayID string) error {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
		tenantID, relayID, userID).Scan(&exists); err != nil || exists == 0 {
		return ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.ExecContext(ctx, `UPDATE rdp_relay_user_bindings SET is_primary = 0 WHERE tenant_id = ? AND user_id = ?`, tenantID, userID)
	_, err = tx.ExecContext(ctx, `UPDATE rdp_relay_user_bindings SET is_primary = 1, updated_at = ? WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
		time.Now().UnixMilli(), tenantID, relayID, userID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// UnbindUser removes userID's binding from relayID. If the owner unbinds and
// deleteIfOwner is true, the relay is removed; otherwise ownership transfers to
// the earliest remaining member (or the relay is deleted if none remain).
func (s *Service) UnbindUser(ctx context.Context, tenantID, userID, relayID string, deleteIfOwner bool) error {
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT role FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
		tenantID, relayID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role != RoleOwner {
		_, err = s.db.ExecContext(ctx, `DELETE FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
			tenantID, relayID, userID)
		return err
	}
	if deleteIfOwner {
		return s.DeleteRelay(ctx, tenantID, relayID)
	}
	var nextUser string
	err = s.db.QueryRowContext(ctx, `SELECT user_id FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id != ? ORDER BY bound_at ASC LIMIT 1`,
		tenantID, relayID, userID).Scan(&nextUser)
	if errors.Is(err, sql.ErrNoRows) {
		return s.DeleteRelay(ctx, tenantID, relayID)
	}
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.ExecContext(ctx, `DELETE FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`, tenantID, relayID, userID)
	_, _ = tx.ExecContext(ctx, `UPDATE rdp_relay_user_bindings SET role = ? WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`, RoleOwner, tenantID, relayID, nextUser)
	_, _ = tx.ExecContext(ctx, `UPDATE rdp_relays SET owner_user_id = ?, updated_at = ? WHERE tenant_id = ? AND id = ?`, nextUser, time.Now().UnixMilli(), tenantID, relayID)
	return tx.Commit()
}

// UpdateRelay updates name, enabled flag, and priority.
func (s *Service) UpdateRelay(ctx context.Context, tenantID, relayID, name string, enabled *bool, priority *int) (RelayView, error) {
	now := time.Now().UnixMilli()
	if strings.TrimSpace(name) != "" {
		_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET name = ?, updated_at = ? WHERE tenant_id = ? AND id = ?`, strings.TrimSpace(name), now, tenantID, relayID)
	}
	if enabled != nil {
		en := 0
		if *enabled {
			en = 1
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET enabled = ?, updated_at = ? WHERE tenant_id = ? AND id = ?`, en, now, tenantID, relayID)
	}
	if priority != nil {
		_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET priority = ?, updated_at = ? WHERE tenant_id = ? AND id = ?`, *priority, now, tenantID, relayID)
	}
	return s.getRelayViewAdmin(ctx, tenantID, relayID)
}

// DeleteRelay removes a relay record and its bindings. If the deleted relay was
// the default public relay and no other enabled public relays remain, the public
// mode automatically resets back to hub_builtin.
func (s *Service) DeleteRelay(ctx context.Context, tenantID, relayID string) error {
	s.invalidateKeyCache(relayID)
	var scope string
	var isDef int
	_ = s.db.QueryRowContext(ctx, `SELECT scope, is_default_public FROM rdp_relays WHERE tenant_id = ? AND id = ?`, tenantID, relayID).Scan(&scope, &isDef)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ?`, tenantID, relayID)
	res, err := s.db.ExecContext(ctx, `DELETE FROM rdp_relays WHERE tenant_id = ? AND id = ?`, tenantID, relayID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if scope == ScopePublic && isDef == 1 {
		var remaining int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relays WHERE tenant_id = ? AND scope = ? AND enabled = 1`, tenantID, ScopePublic).Scan(&remaining)
		if remaining == 0 {
			_, _ = s.db.ExecContext(ctx, `INSERT INTO rdp_relay_settings (tenant_id, key, value) VALUES (?, ?, ?)
				ON CONFLICT(tenant_id, key) DO UPDATE SET value = excluded.value`, tenantID, SettingPublicRelayMode, PublicModeHubBuiltin)
		}
	}
	return nil
}

// AdminUnbindUser removes a user binding from a private relay. If the unbound
// user is the owner, ownership transfers to the earliest remaining member (or
// the relay is removed if no members remain), preventing orphaned owner_user_id.
func (s *Service) AdminUnbindUser(ctx context.Context, tenantID, relayID, userID string) error {
	return s.UnbindUser(ctx, tenantID, userID, relayID, false)
}

// ProbeForUser verifies userID is bound to relayID before probing and returns
// the user-scoped view (without exposing other bound users' IDs).
func (s *Service) ProbeForUser(ctx context.Context, tenantID, userID, relayID string) (RelayView, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rdp_relay_user_bindings WHERE tenant_id = ? AND relay_id = ? AND user_id = ?`,
		tenantID, relayID, userID).Scan(&exists); err != nil || exists == 0 {
		return RelayView{}, ErrForbidden
	}
	if _, err := s.Probe(ctx, tenantID, relayID); err != nil {
		return RelayView{}, err
	}
	return s.getRelayViewForUser(ctx, tenantID, userID, relayID)
}

// Probe checks a relay's /healthz and updates its stored health metrics.
func (s *Service) Probe(ctx context.Context, tenantID, relayID string) (RelayView, error) {
	var baseURL, pin string
	err := s.db.QueryRowContext(ctx, `SELECT endpoint_url, tls_cert_sha256 FROM rdp_relays WHERE tenant_id = ? AND id = ?`,
		tenantID, relayID).Scan(&baseURL, &pin)
	if errors.Is(err, sql.ErrNoRows) {
		return RelayView{}, ErrNotFound
	}
	if err != nil {
		return RelayView{}, err
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return RelayView{}, err
	}
	now := time.Now().UnixMilli()
	resp, err := s.httpClient(pin).Do(req)
	if err != nil {
		_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET health_status = 'offline', last_error_code = ?, last_checked_at = ?, updated_at = ? WHERE id = ?`,
			rdprelay.ErrCodeUnreachable, now, now, relayID)
		return s.getRelayViewAdmin(ctx, tenantID, relayID)
	}
	defer resp.Body.Close()
	rtt := time.Since(start).Milliseconds()
	var h remoteHealth
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&h) != nil || !h.OK {
		_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET health_status = 'offline', last_rtt_ms = ?, last_error_code = ?, last_checked_at = ?, updated_at = ? WHERE id = ?`,
			rtt, rdprelay.ErrCodeUnreachable, now, now, relayID)
		return s.getRelayViewAdmin(ctx, tenantID, relayID)
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relays SET health_status = 'online', last_rtt_ms = ?, active_rooms = ?, max_rooms = ?, relay_version = ?, last_error_code = '', last_checked_at = ?, updated_at = ? WHERE id = ?`,
		rtt, h.ActiveRooms, h.MaxRooms, h.Version, now, now, relayID)
	return s.getRelayViewAdmin(ctx, tenantID, relayID)
}

// PlanSession builds the ordered fallback route list and signs short-lived tickets
// for a remote-control grant (private relay -> public relay -> Hub built-in).
func (s *Service) PlanSession(ctx context.Context, tenantID, grantID, permission, controllerUserID, targetUserID, targetMachineID, hubOrigin string) (SessionPlan, error) {
	if permission != rdprelay.PermOperate {
		permission = rdprelay.PermView
	}
	sessionID := "rs_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	candidates := make([]RouteCandidate, 0, 4)
	seen := make(map[string]bool)
	exp := time.Now().Add(rdprelay.DefaultTicketTTL).UnixMilli()

	addExternal := func(relayID, mode string) {
		if relayID == "" || seen[relayID] {
			return
		}
		var name, baseURL, pin, salt string
		var ct, nonce []byte
		var pwdVer, enabled int
		var health string
		err := s.db.QueryRowContext(ctx, `SELECT name, endpoint_url, tls_cert_sha256, kdf_salt, register_password_enc, register_password_nonce, password_version, enabled, health_status
			FROM rdp_relays WHERE tenant_id = ? AND id = ?`, tenantID, relayID).
			Scan(&name, &baseURL, &pin, &salt, &ct, &nonce, &pwdVer, &enabled, &health)
		if err != nil || enabled == 0 || health == "offline" {
			return
		}
		pwd, err := s.decryptPassword(ct, nonce)
		if err != nil {
			return
		}
		keys, err := s.derivedKeysCached(relayID, pwdVer, pwd, salt)
		if err != nil {
			return
		}
		roomID := "rm_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		viewerRole := rdprelay.RoleViewer
		if permission != rdprelay.PermOperate {
			viewerRole = rdprelay.RoleObserver
		}
		hostTok, err := rdprelay.SignTicket(keys.Ticket, rdprelay.RelayTicket{
			RoomID: roomID, GrantID: grantID, Role: rdprelay.RoleHost, Permission: permission, PwdVer: pwdVer, ExpUnixMS: exp,
		})
		if err != nil {
			return
		}
		viewTok, err := rdprelay.SignTicket(keys.Ticket, rdprelay.RelayTicket{
			RoomID: roomID, GrantID: grantID, Role: viewerRole, Permission: permission, PwdVer: pwdVer, ExpUnixMS: exp,
		})
		if err != nil {
			return
		}
		seen[relayID] = true
		candidates = append(candidates, RouteCandidate{
			AttemptIdx:    len(candidates),
			Mode:          mode,
			RelayID:       relayID,
			RelayName:     name,
			RelayURL:      strings.TrimRight(baseURL, "/") + "/v1/relay",
			TLSCertSHA256: pin,
			RoomID:        roomID,
			ViewerTicket:  viewTok,
			HostTicket:    hostTok,
			Permission:    permission,
		})
	}

	// 1. Controller's primary private relay.
	var ctrlRelay string
	if err := s.db.QueryRowContext(ctx, `SELECT relay_id FROM rdp_relay_user_bindings WHERE tenant_id = ? AND user_id = ? AND is_primary = 1 LIMIT 1`,
		tenantID, controllerUserID).Scan(&ctrlRelay); err == nil {
		addExternal(ctrlRelay, "private_relay")
	}
	// 2. Target user's primary private relay (if different).
	if targetUserID != "" && targetUserID != controllerUserID {
		var tgtRelay string
		if err := s.db.QueryRowContext(ctx, `SELECT relay_id FROM rdp_relay_user_bindings WHERE tenant_id = ? AND user_id = ? AND is_primary = 1 LIMIT 1`,
			tenantID, targetUserID).Scan(&tgtRelay); err == nil {
			addExternal(tgtRelay, "private_relay")
		}
	}
	// 3. Public external relays (when configured).
	if s.GetPublicMode(ctx, tenantID) == PublicModeExternal {
		rows, err := s.db.QueryContext(ctx, `SELECT id FROM rdp_relays WHERE tenant_id = ? AND scope = ? AND enabled = 1 ORDER BY is_default_public DESC, priority ASC`,
			tenantID, ScopePublic)
		if err == nil {
			var pubIDs []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err == nil {
					pubIDs = append(pubIDs, id)
				}
			}
			_ = rows.Close()
			for _, id := range pubIDs {
				addExternal(id, "public_relay")
			}
		}
	}
	// 4. Hub built-in MRDP/3 relay fallback (always appended last).
	if strings.TrimSpace(hubOrigin) != "" {
		roomID := "rm_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		viewerRole := rdprelay.RoleViewer
		if permission != rdprelay.PermOperate {
			viewerRole = rdprelay.RoleObserver
		}
		hostTok, _ := rdprelay.SignTicket(s.builtinSecret, rdprelay.RelayTicket{
			RoomID: roomID, GrantID: grantID, Role: rdprelay.RoleHost, Permission: permission, PwdVer: 1, ExpUnixMS: exp,
		})
		viewTok, _ := rdprelay.SignTicket(s.builtinSecret, rdprelay.RelayTicket{
			RoomID: roomID, GrantID: grantID, Role: viewerRole, Permission: permission, PwdVer: 1, ExpUnixMS: exp,
		})
		candidates = append(candidates, RouteCandidate{
			AttemptIdx:   len(candidates),
			Mode:         PublicModeHubBuiltin,
			RelayName:    "Hub 默认通道",
			RelayURL:     strings.TrimRight(hubOrigin, "/") + "/api/v1/rdp-relay",
			RoomID:       roomID,
			ViewerTicket: viewTok,
			HostTicket:   hostTok,
			Permission:   permission,
		})
	}

	// Persist initial session row for observability.
	if len(candidates) > 0 {
		first := candidates[0]
		_, _ = s.db.ExecContext(ctx, `INSERT INTO rdp_relay_sessions (room_id, tenant_id, grant_id, relay_id, transport_mode, controller_user_id, target_user_id, target_machine_id, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'issued', ?)`,
			first.RoomID, tenantID, grantID, first.RelayID, first.Mode, controllerUserID, targetUserID, targetMachineID, time.Now().UnixMilli())
	}

	log.Printf("[rdprelaymgr] session planned session=%s grant=%s perm=%s candidates=%d", sessionID, grantID, permission, len(candidates))
	return SessionPlan{
		SessionID:  sessionID,
		GrantID:    grantID,
		Permission: permission,
		Candidates: candidates,
	}, nil
}

// KickGrant disconnects active rooms for grantID on the built-in Hub relay engine.
func (s *Service) KickGrant(grantID string) {
	if s.builtinEngine != nil {
		s.builtinEngine.KickGrant(grantID)
	}
}

// KickGrantRemote disconnects active rooms for grantID on both the Hub built-in
// engine and any external rdprelay nodes associated with recent sessions.
func (s *Service) KickGrantRemote(ctx context.Context, grantID string) {
	if strings.TrimSpace(grantID) == "" {
		return
	}
	s.KickGrant(grantID)
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT relay_id FROM rdp_relay_sessions WHERE grant_id = ? AND relay_id != '' AND status != 'failed'`, grantID)
	if err != nil {
		return
	}
	var relayIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && id != "" {
			relayIDs = append(relayIDs, id)
		}
	}
	_ = rows.Close()
	for _, relayID := range relayIDs {
		var baseURL, pin, salt string
		var ct, nonce []byte
		var pwdVer int
		if err := s.db.QueryRowContext(ctx, `SELECT endpoint_url, tls_cert_sha256, kdf_salt, register_password_enc, register_password_nonce, password_version FROM rdp_relays WHERE id = ?`, relayID).
			Scan(&baseURL, &pin, &salt, &ct, &nonce, &pwdVer); err != nil {
			continue
		}
		pwd, err := s.decryptPassword(ct, nonce)
		if err != nil {
			continue
		}
		keys, err := s.derivedKeysCached(relayID, pwdVer, pwd, salt)
		if err != nil {
			continue
		}
		_, _ = s.signedAdminCall(ctx, baseURL, pin, http.MethodPost, "/api/v1/relay/kick", keys.Admin, map[string]any{
			"grant_id": grantID,
		}, nil)
	}
	log.Printf("[rdprelaymgr] kick grant=%s external_relays=%d", grantID, len(relayIDs))
	_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relay_sessions SET status = 'closed', closed_at = ? WHERE grant_id = ? AND status IN ('issued', 'active')`,
		time.Now().UnixMilli(), grantID)
}

// PlanUserPrivateCandidate resolves userID's primary private relay and signs
// short-lived host & viewer tickets locally without exposing register_password or K_ticket.
// Used both by local PlanSession and by HubBus cross-Hub KindRCRelayPlan requests.
func (s *Service) PlanUserPrivateCandidate(ctx context.Context, tenantID, userID, grantID, permission string) (RouteCandidate, bool, error) {
	if permission != rdprelay.PermOperate {
		permission = rdprelay.PermView
	}
	var relayID, name, baseURL, pin, salt, health string
	var ct, nonce []byte
	var pwdVer, enabled int
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.name, r.endpoint_url, r.tls_cert_sha256, r.kdf_salt, r.register_password_enc, r.register_password_nonce, r.password_version, r.enabled, r.health_status
		FROM rdp_relays r
		JOIN rdp_relay_user_bindings b ON b.relay_id = r.id AND b.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND b.user_id = ? AND b.is_primary = 1 AND r.enabled = 1 AND r.health_status != 'offline'
		LIMIT 1`, tenantID, userID).
		Scan(&relayID, &name, &baseURL, &pin, &salt, &ct, &nonce, &pwdVer, &enabled, &health)
	if errors.Is(err, sql.ErrNoRows) {
		return RouteCandidate{}, false, nil
	}
	if err != nil {
		return RouteCandidate{}, false, err
	}
	pwd, err := s.decryptPassword(ct, nonce)
	if err != nil {
		return RouteCandidate{}, false, err
	}
	keys, err := s.derivedKeysCached(relayID, pwdVer, pwd, salt)
	if err != nil {
		return RouteCandidate{}, false, err
	}
	roomID := "rm_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	exp := time.Now().Add(rdprelay.DefaultTicketTTL).UnixMilli()
	viewerRole := rdprelay.RoleViewer
	if permission != rdprelay.PermOperate {
		viewerRole = rdprelay.RoleObserver
	}
	hostTok, err := rdprelay.SignTicket(keys.Ticket, rdprelay.RelayTicket{
		RoomID: roomID, GrantID: grantID, Role: rdprelay.RoleHost, Permission: permission, PwdVer: pwdVer, ExpUnixMS: exp,
	})
	if err != nil {
		return RouteCandidate{}, false, err
	}
	viewTok, err := rdprelay.SignTicket(keys.Ticket, rdprelay.RelayTicket{
		RoomID: roomID, GrantID: grantID, Role: viewerRole, Permission: permission, PwdVer: pwdVer, ExpUnixMS: exp,
	})
	if err != nil {
		return RouteCandidate{}, false, err
	}
	return RouteCandidate{
		Mode:          "private_relay",
		RelayID:       relayID,
		RelayName:     name,
		RelayURL:      strings.TrimRight(baseURL, "/") + "/v1/relay",
		TLSCertSHA256: pin,
		RoomID:        roomID,
		ViewerTicket:  viewTok,
		HostTicket:    hostTok,
		Permission:    permission,
	}, true, nil
}

// RecordFallback records a structured fallback reason code on a relay session row.
func (s *Service) RecordFallback(ctx context.Context, roomID, reasonCode string) {
	if strings.TrimSpace(roomID) == "" || strings.TrimSpace(reasonCode) == "" {
		return
	}
	log.Printf("[rdprelaymgr] fallback recorded room=%s reason=%s", roomID, reasonCode)
	_, _ = s.db.ExecContext(ctx, `UPDATE rdp_relay_sessions SET fallback_reason_code = ?, status = 'failed', closed_at = ? WHERE room_id = ?`,
		strings.TrimSpace(reasonCode), time.Now().UnixMilli(), strings.TrimSpace(roomID))
}
