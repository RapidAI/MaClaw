package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
)

func newRawClientIPRequest(method, target, remoteAddr string, headers map[string]string, body string) *http.Request {
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func TestGossipRateLimitKeyIgnoresClientControlledHeaders(t *testing.T) {
	rl := newGossipRateLimiter(2, time.Minute)
	handler := gossipRateLimitMiddleware(rl, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Varying X-Machine-ID and X-Forwarded-For must not create fresh buckets:
	// the peer is not a trusted proxy, so only RemoteAddr counts.
	for i, machineID := range []string{"machine-a", "machine-b"} {
		req := newRawClientIPRequest(http.MethodPost, "/api/gossip/publish", "203.0.113.50:5000", map[string]string{
			"X-Machine-ID":    machineID,
			"X-Forwarded-For": fmt.Sprintf("198.51.100.%d", i+1),
		}, "")
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request #%d status = %d, want 200; body=%s", i+1, rec.Code, rec.Body.String())
		}
	}

	blocked := newRawClientIPRequest(http.MethodPost, "/api/gossip/publish", "203.0.113.50:5000", map[string]string{
		"X-Machine-ID":    "machine-c",
		"X-Forwarded-For": "198.51.100.99",
	}, "")
	rec := httptest.NewRecorder()
	handler(rec, blocked)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}

	otherIP := newRawClientIPRequest(http.MethodPost, "/api/gossip/publish", "203.0.113.51:5000", map[string]string{"X-Machine-ID": "machine-a"}, "")
	otherRec := httptest.NewRecorder()
	handler(otherRec, otherIP)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("different IP status = %d, want 200; body=%s", otherRec.Code, otherRec.Body.String())
	}
}

func TestAdminLoginRateLimitedByIP(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	body := `{"username":"admin","password":"wrong"}`
	for i := 0; i < 20; i++ {
		req := newRawClientIPRequest(http.MethodPost, "/api/admin/login", "203.0.113.60:5000", map[string]string{
			"Content-Type":    "application/json",
			"X-Machine-ID":    fmt.Sprintf("spoofed-%d", i),
			"X-Forwarded-For": fmt.Sprintf("198.51.100.%d", i+1),
		}, body)
		rec := httptest.NewRecorder()
		svc.handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request #%d unexpectedly rate limited: %s", i+1, rec.Body.String())
		}
	}
	limited := newRawClientIPRequest(http.MethodPost, "/api/admin/login", "203.0.113.60:5000", map[string]string{
		"Content-Type": "application/json",
		"X-Machine-ID": "another",
	}, body)
	rec := httptest.NewRecorder()
	svc.handler.ServeHTTP(rec, limited)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("21st login status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminSetupRateLimitedByIP(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	for i := 0; i < 20; i++ {
		rec := doJSONRequest(t, svc.handler, http.MethodPost, "/api/admin/setup", map[string]any{"username": "admin", "password": "StrongPassword123!"}, "")
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request #%d unexpectedly rate limited: %s", i+1, rec.Body.String())
		}
	}
	rec := doJSONRequest(t, svc.handler, http.MethodPost, "/api/admin/setup", map[string]any{"username": "admin", "password": "StrongPassword123!"}, "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("21st setup status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAccountEndpointsRateLimitedByIP(t *testing.T) {
	newEnv := func(t *testing.T, email string) (*hubCenterHTTPTestServices, string) {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		smStore, err := skillmarket.NewStore(db, db)
		if err != nil {
			t.Fatal(err)
		}
		userSvc := skillmarket.NewUserService(smStore, nil)
		authSvc := skillmarket.NewAuthService(smStore, nil, "")
		user, err := userSvc.EnsureAccount(context.Background(), email)
		if err != nil {
			t.Fatal(err)
		}
		sess, err := authSvc.CreateSessionForUser(context.Background(), user.ID, user.Email)
		if err != nil {
			t.Fatal(err)
		}
		handlers := NewSkillMarketHandlers(SkillMarketConfig{
			Store:   smStore,
			UserSvc: userSvc,
			AuthSvc: authSvc,
			DataDir: t.TempDir(),
		})
		svc := newHubCenterHTTPTestServices(t)
		svc.handler = NewRouter(svc.admins, svc.hubs, svc.entry, nil, nil, svc.store.FailureLogs, nil, nil, handlers, svc.store.System, svc.store.News, nil)
		return svc, sess.Token
	}

	t.Run("ensure", func(t *testing.T) {
		svc, token := newEnv(t, "rate-enum@example.test")
		for i := 0; i < 60; i++ {
			rec := doJSONRequest(t, svc.handler, http.MethodPost, "/api/v1/account/ensure", map[string]any{
				"email": "rate-enum@example.test",
			}, token)
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("request #%d unexpectedly rate limited: %s", i+1, rec.Body.String())
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("request #%d status = %d, want 200; body=%s", i+1, rec.Code, rec.Body.String())
			}
		}
		rec := doJSONRequest(t, svc.handler, http.MethodPost, "/api/v1/account/ensure", map[string]any{
			"email": "rate-enum@example.test",
		}, token)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("61st ensure status = %d, want 429; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("get", func(t *testing.T) {
		svc, token := newEnv(t, "missing@example.test")
		for i := 0; i < 60; i++ {
			rec := doJSONRequest(t, svc.handler, http.MethodGet, "/api/v1/account/missing@example.test", nil, token)
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("request #%d unexpectedly rate limited: %s", i+1, rec.Body.String())
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("request #%d status = %d, want 200; body=%s", i+1, rec.Code, rec.Body.String())
			}
		}
		rec := doJSONRequest(t, svc.handler, http.MethodGet, "/api/v1/account/missing@example.test", nil, token)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("61st get status = %d, want 429; body=%s", rec.Code, rec.Body.String())
		}
	})
}
