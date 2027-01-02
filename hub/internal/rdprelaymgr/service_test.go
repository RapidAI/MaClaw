package rdprelaymgr

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/rdprelay"
	_ "modernc.org/sqlite"
)

type fakeRelayServer struct {
	mu      sync.Mutex
	nodeID  string
	salt    string
	pwd     string
	pwdVer  int
	kicked  int
	srv     *httptest.Server
}

func newFakeRelayServer(t *testing.T, nodeID, initialPwd string) *fakeRelayServer {
	t.Helper()
	salt, _ := rdprelay.GenerateSalt()
	f := &fakeRelayServer{nodeID: nodeID, salt: salt, pwd: initialPwd, pwdVer: 1}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":            true,
			"relay_node_id": f.nodeID,
			"version":       "1.0.0",
			"proto":         "mrdp3",
			"kdf_salt":      f.salt,
			"active_rooms":  1,
			"max_rooms":     32,
		})
	})
	mux.HandleFunc("POST /api/v1/relay/verify", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		pwd := f.pwd
		ver := f.pwdVer
		f.mu.Unlock()
		keys, _ := rdprelay.DeriveAllKeys(pwd, f.salt)
		sig := r.Header.Get(rdprelay.HeaderRelayAuth)
		ts := r.Header.Get(rdprelay.HeaderRelayTimestamp)
		nonce := r.Header.Get(rdprelay.HeaderRelayNonce)
		body := []byte("{}")
		if !rdprelay.EqualMAC(sig, rdprelay.AdminMAC(keys.Admin, "POST", "/api/v1/relay/verify", ts, nonce, body)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "password_version": ver, "active_rooms": 1, "max_rooms": 32})
	})
	mux.HandleFunc("POST /api/v1/relay/rotate-password", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req struct {
			ExpectedPwdVer int    `json:"expected_pwd_ver"`
			CiphertextB64  string `json:"ciphertext_b64"`
			NonceB64       string `json:"nonce_b64"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ExpectedPwdVer != f.pwdVer {
			w.WriteHeader(http.StatusConflict)
			return
		}
		keys, _ := rdprelay.DeriveAllKeys(f.pwd, f.salt)
		ct, _ := base64.StdEncoding.DecodeString(req.CiphertextB64)
		nonce, _ := base64.StdEncoding.DecodeString(req.NonceB64)
		plain, err := rdprelay.DecryptWithKey(keys.Rotate, ct, nonce)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.pwd = strings.TrimSpace(string(plain))
		f.pwdVer++
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "password_version": f.pwdVer})
	})
	mux.HandleFunc("POST /api/v1/relay/kick", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.kicked++
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestRelayLifecycleSharingRotateAndPlan(t *testing.T) {
	t.Setenv("MACLAW_ALLOW_PRIVATE_RELAY_CIDR", "127.0.0.0/8")
	dbPath := filepath.Join(t.TempDir(), "hub.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	svc, err := New(db, []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	fake := newFakeRelayServer(t, "node_abc123", "InitialPass123!")

	// Wrong password must fail.
	if _, err := svc.RegisterPrivate(ctx, "t1", "u1", fake.srv.URL, "My Relay", "WrongPass9999!"); err == nil {
		t.Fatal("expected auth failure on wrong password")
	}

	// User 1 registers private relay -> becomes owner.
	v1, err := svc.RegisterPrivate(ctx, "t1", "u1", fake.srv.URL, "My Relay", "InitialPass123!")
	if err != nil {
		t.Fatalf("RegisterPrivate u1: %v", err)
	}
	if v1.MyRole != RoleOwner || !v1.IsPrimary || v1.BindingCount != 1 {
		t.Fatalf("unexpected u1 view: %+v", v1)
	}

	// User 2 joins same physical relay using the same register password -> member.
	v2, err := svc.RegisterPrivate(ctx, "t1", "u2", fake.srv.URL, "Shared Relay", "InitialPass123!")
	if err != nil {
		t.Fatalf("RegisterPrivate u2: %v", err)
	}
	if v2.ID != v1.ID || v2.MyRole != RoleMember || v2.BindingCount != 2 {
		t.Fatalf("expected shared member view, got %+v", v2)
	}

	// Member cannot reveal? Wait: design allows bound member to reveal & share, cannot rotate.
	pwd, err := svc.RevealPassword(ctx, "t1", "u2", v1.ID, false)
	if err != nil || pwd != "InitialPass123!" {
		t.Fatalf("member RevealPassword failed: %q err=%v", pwd, err)
	}
	if _, err := svc.RotatePassword(ctx, "t1", "u2", v1.ID, "HijackPass12345!", false, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for member rotate, got %v", err)
	}

	// Session planning prioritizes private relay then Hub built-in fallback.
	plan, err := svc.PlanSession(ctx, "t1", "g1", rdprelay.PermOperate, "u1", "u2", "m2", "https://hub.example.com")
	if err != nil {
		t.Fatalf("PlanSession: %v", err)
	}
	if len(plan.Candidates) != 2 || plan.Candidates[0].Mode != "private_relay" || plan.Candidates[1].Mode != PublicModeHubBuiltin {
		t.Fatalf("unexpected plan candidates: %+v", plan.Candidates)
	}
	if !strings.HasSuffix(plan.Candidates[0].RelayURL, "/v1/relay") {
		t.Fatalf("expected external relay URL to include /v1/relay, got %s", plan.Candidates[0].RelayURL)
	}
	if !strings.HasSuffix(plan.Candidates[1].RelayURL, "/api/v1/rdp-relay") {
		t.Fatalf("expected builtin relay URL to include /api/v1/rdp-relay, got %s", plan.Candidates[1].RelayURL)
	}
	if _, err := svc.ProbeForUser(ctx, "t1", "stranger", v1.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for unbound user probe, got %v", err)
	}

	// Owner rotates password and revokes other members.
	ver, err := svc.RotatePassword(ctx, "t1", "u1", v1.ID, "RotatedPass456!", true, false)
	if err != nil || ver != 2 {
		t.Fatalf("RotatePassword: ver=%d err=%v", ver, err)
	}
	fake.mu.Lock()
	kicked := fake.kicked
	fake.mu.Unlock()
	if kicked != 1 {
		t.Fatalf("expected remote kick after revoke_other_members, got %d", kicked)
	}

	// Admin list shows only owner remaining.
	_, _, privs, _, err := svc.ListAdmin(ctx, "t1")
	if err != nil || len(privs) != 1 || len(privs[0].Bindings) != 1 || privs[0].Bindings[0].UserID != "u1" {
		t.Fatalf("unexpected admin private list: %+v err=%v", privs, err)
	}
}
