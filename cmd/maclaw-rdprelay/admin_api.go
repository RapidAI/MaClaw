package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
)

type ipRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
	limit   int
	window  time.Duration
}

type rateBucket struct {
	count int
	reset time.Time
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{
		buckets: make(map[string]*rateBucket),
		limit:   limit,
		window:  window,
	}
}

func (l *ipRateLimiter) Allow(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || ip == "" {
		ip = r.RemoteAddr
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		for k, b := range l.buckets {
			if now.After(b.reset) {
				delete(l.buckets, k)
			}
		}
	}
	b := l.buckets[ip]
	if b == nil || now.After(b.reset) {
		l.buckets[ip] = &rateBucket{count: 1, reset: now.Add(l.window)}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	return true
}

type adminAPI struct {
	store         *ConfigStore
	engine        *rdprelay.Engine
	nonceGuard    *rdprelay.NonceGuard
	limiter       *ipRateLimiter
	masterKeyPath string
}

func newAdminAPI(store *ConfigStore, engine *rdprelay.Engine, masterKeyPath string) *adminAPI {
	return &adminAPI{
		store:         store,
		engine:        engine,
		nonceGuard:    rdprelay.NewNonceGuard(60 * time.Second),
		limiter:       newIPRateLimiter(20, time.Minute),
		masterKeyPath: masterKeyPath,
	}
}

func (a *adminAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/relay/verify", a.withAuth(a.handleVerify))
	mux.HandleFunc("POST /api/v1/relay/rotate-password", a.withAuth(a.handleRotatePassword))
	mux.HandleFunc("POST /api/v1/relay/kick", a.withAuth(a.handleKick))
	mux.HandleFunc("GET /api/v1/relay/stats", a.withAuth(a.handleStats))
}

func (a *adminAPI) withAuth(next func(http.ResponseWriter, *http.Request, []byte, rdprelay.DerivedKeys)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.limiter.Allow(r) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "code": "ERR_RATE_LIMITED"})
			return
		}
		ts := r.Header.Get(rdprelay.HeaderRelayTimestamp)
		nonce := r.Header.Get(rdprelay.HeaderRelayNonce)
		sig := r.Header.Get(rdprelay.HeaderRelayAuth)
		if !a.nonceGuard.Accept(ts, nonce, time.Now()) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": rdprelay.ErrCodeUnauthorized})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "ERR_BAD_REQUEST"})
			return
		}
		keys, _, err := a.store.Keys("")
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "code": rdprelay.ErrCodeUnauthorized})
			return
		}
		expected := rdprelay.AdminMAC(keys.Admin, r.Method, r.URL.Path, ts, nonce, body)
		if !rdprelay.EqualMAC(sig, expected) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": rdprelay.ErrCodeUnauthorized})
			return
		}
		next(w, r, body, keys)
	}
}

func (a *adminAPI) handleVerify(w http.ResponseWriter, _ *http.Request, _ []byte, _ rdprelay.DerivedKeys) {
	st := a.store.State()
	stats := a.engine.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"relay_node_id":    st.NodeID,
		"kdf_salt":         st.KDFSalt,
		"password_version": st.PasswordVersion,
		"tls_cert_sha256":  st.TLSCertSHA256,
		"version":          stats.Version,
		"proto":            "mrdp3",
		"active_rooms":     stats.ActiveRooms,
		"max_rooms":        stats.MaxRooms,
	})
}

func (a *adminAPI) handleRotatePassword(w http.ResponseWriter, _ *http.Request, body []byte, oldKeys rdprelay.DerivedKeys) {
	var req struct {
		ExpectedPwdVer int    `json:"expected_pwd_ver"`
		CiphertextB64  string `json:"ciphertext_b64"`
		NonceB64       string `json:"nonce_b64"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.CiphertextB64 == "" || req.NonceB64 == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "ERR_BAD_REQUEST"})
		return
	}
	ct, err := base64.StdEncoding.DecodeString(req.CiphertextB64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "ERR_BAD_REQUEST"})
		return
	}
	nonce, err := base64.StdEncoding.DecodeString(req.NonceB64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "ERR_BAD_REQUEST"})
		return
	}
	plain, err := rdprelay.DecryptWithKey(oldKeys.Rotate, ct, nonce)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": rdprelay.ErrCodeUnauthorized})
		return
	}
	newPwd := strings.TrimSpace(string(plain))
	newVer, newKeys, err := a.store.RotatePassword(newPwd, req.ExpectedPwdVer)
	if err != nil {
		status := http.StatusBadRequest
		code := err.Error()
		if errors.Is(err, errors.New(rdprelay.ErrCodeVersionConflict)) || strings.Contains(code, rdprelay.ErrCodeVersionConflict) {
			status = http.StatusConflict
			code = rdprelay.ErrCodeVersionConflict
		} else if strings.Contains(code, rdprelay.ErrCodeWeakPassword) {
			code = rdprelay.ErrCodeWeakPassword
		}
		writeJSON(w, status, map[string]any{"ok": false, "code": code})
		return
	}
	if a.masterKeyPath != "" {
		_ = writeMasterKeyFile(a.masterKeyPath, newKeys.Master)
	}
	log.Printf("[rdprelay-admin] password rotated new_ver=%d", newVer)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"password_version": newVer,
	})
}

func (a *adminAPI) handleKick(w http.ResponseWriter, _ *http.Request, body []byte, _ rdprelay.DerivedKeys) {
	var req struct {
		RoomID    string `json:"room_id"`
		GrantID   string `json:"grant_id"`
		MinPwdVer int    `json:"min_pwd_ver"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	kicked := 0
	if req.RoomID != "" && a.engine.KickRoom(req.RoomID) {
		kicked++
	}
	if req.GrantID != "" {
		kicked += a.engine.KickGrant(req.GrantID)
	}
	if req.MinPwdVer > 0 {
		kicked += a.engine.KickBelowPasswordVersion(req.MinPwdVer)
	}
	log.Printf("[rdprelay-admin] kick room=%s grant=%s min_pwd_ver=%d kicked=%d", req.RoomID, req.GrantID, req.MinPwdVer, kicked)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kicked": kicked})
}

func (a *adminAPI) handleStats(w http.ResponseWriter, _ *http.Request, _ []byte, _ rdprelay.DerivedKeys) {
	writeJSON(w, http.StatusOK, a.engine.Stats())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
