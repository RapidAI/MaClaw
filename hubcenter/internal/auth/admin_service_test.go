package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()

	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               t.TempDir() + `\hubcenter-test.db`,
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	t.Cleanup(func() {
		_ = provider.Close()
	})

	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	return sqlite.NewStore(provider)
}

func TestAdminServiceSetupLoginAndReset(t *testing.T) {
	st := newTestStore(t)
	svc := NewAdminService(st.Admins, st.System, st.AdminAudit)
	ctx := context.Background()

	if err := svc.SetupInitialAdmin(ctx, "admin", "pass123456", "admin@example.com"); err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}

	if _, admin, err := svc.Login(ctx, "admin", "pass123456"); err != nil {
		t.Fatalf("Login: %v", err)
	} else if admin == nil || admin.Email != "admin@example.com" {
		t.Fatalf("unexpected admin: %+v", admin)
	}

	if err := svc.ResetAdminCredentials(ctx, "owner", "reset123456"); err != nil {
		t.Fatalf("ResetAdminCredentials: %v", err)
	}

	if _, _, err := svc.Login(ctx, "admin", "pass123456"); !errors.Is(err, ErrInvalidAdminCredentials) {
		t.Fatalf("expected old credentials to fail, got %v", err)
	}

	if _, admin, err := svc.Login(ctx, "owner", "reset123456"); err != nil {
		t.Fatalf("login with reset credentials: %v", err)
	} else if admin == nil || admin.Email != "owner@local.admin" {
		t.Fatalf("unexpected reset admin: %+v", admin)
	}
}

func TestAdminServiceSetupRequiresEmail(t *testing.T) {
	st := newTestStore(t)
	svc := NewAdminService(st.Admins, st.System, st.AdminAudit)
	ctx := context.Background()

	if err := svc.SetupInitialAdmin(ctx, "admin", "pass123456", ""); err == nil {
		t.Fatal("expected setup to require admin email")
	}
}

func TestAdminServiceTokenSurvivesServiceRestart(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	first := NewAdminService(st.Admins, st.System, st.AdminAudit)
	if err := first.SetupInitialAdmin(ctx, "admin", "pass123456", "admin@example.com"); err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}

	token, _, err := first.Login(ctx, "admin", "pass123456")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	second := NewAdminService(st.Admins, st.System, st.AdminAudit)
	admin, err := second.Authenticate(ctx, token)
	if err != nil {
		t.Fatalf("Authenticate after restart: %v", err)
	}
	if admin == nil || admin.Username != "admin" {
		t.Fatalf("unexpected admin after restart: %+v", admin)
	}
}

// reissueAdminTokenAt re-signs an existing valid token with a different
// issued_at value so expiry checks can be tested deterministically.
func reissueAdminTokenAt(t *testing.T, svc *AdminService, ctx context.Context, token string, issuedAt int64) string {
	t.Helper()

	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		t.Fatalf("unexpected token shape")
	}
	raw, err := hex.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode token payload: %v", err)
	}
	var payload signedAdminTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal token payload: %v", err)
	}
	payload.IssuedAt = issuedAt
	newRaw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal token payload: %v", err)
	}
	encoded := hex.EncodeToString(newRaw)
	secret, err := svc.tokenSecret(ctx)
	if err != nil {
		t.Fatalf("token secret: %v", err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + hex.EncodeToString(mac.Sum(nil))
}

func TestAdminServiceTokenExpiry(t *testing.T) {
	st := newTestStore(t)
	svc := NewAdminService(st.Admins, st.System, st.AdminAudit)
	ctx := context.Background()

	if err := svc.SetupInitialAdmin(ctx, "admin", "pass123456", "admin@example.com"); err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}
	token, _, err := svc.Login(ctx, "admin", "pass123456")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	now := time.Now().Unix()
	tests := []struct {
		name      string
		issuedAt  int64
		wantValid bool
	}{
		{name: "fresh token", issuedAt: now, wantValid: true},
		{name: "within clock skew", issuedAt: now + 30, wantValid: true},
		{name: "near ttl boundary", issuedAt: now - int64(adminTokenTTL/time.Second) + 60, wantValid: true},
		{name: "expired token", issuedAt: now - int64(adminTokenTTL/time.Second) - 1, wantValid: false},
		{name: "far future issued_at", issuedAt: now + 120, wantValid: false},
		{name: "missing issued_at", issuedAt: 0, wantValid: false},
	}
	base := time.Unix(1_800_000_000, 0)
	if adminTokenExpired(&signedAdminTokenPayload{IssuedAt: base.Unix() - int64(adminTokenTTL/time.Second)}, base) {
		t.Fatal("token exactly at TTL boundary should still be accepted")
	}
	if !adminTokenExpired(&signedAdminTokenPayload{IssuedAt: base.Unix() - int64(adminTokenTTL/time.Second) - 1}, base) {
		t.Fatal("token just past TTL boundary should be expired")
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := reissueAdminTokenAt(t, svc, ctx, token, tt.issuedAt)
			admin, err := svc.Authenticate(ctx, candidate)
			if tt.wantValid {
				if err != nil {
					t.Fatalf("Authenticate() error = %v, want nil", err)
				}
				if admin == nil || admin.Username != "admin" {
					t.Fatalf("unexpected admin: %+v", admin)
				}
				return
			}
			if !errors.Is(err, ErrInvalidAdminCredentials) {
				t.Fatalf("Authenticate() error = %v, want ErrInvalidAdminCredentials", err)
			}
			if admin != nil {
				t.Fatalf("expected nil admin, got %+v", admin)
			}
		})
	}
}

func TestAdminServiceChangePassword(t *testing.T) {
	st := newTestStore(t)
	svc := NewAdminService(st.Admins, st.System, st.AdminAudit)
	ctx := context.Background()

	if err := svc.SetupInitialAdmin(ctx, "admin", "pass123456", "admin@example.com"); err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}
	oldToken, _, err := svc.Login(ctx, "admin", "pass123456")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}

	newToken, admin, err := svc.ChangePassword(ctx, "admin", "pass123456", "newpass123456")
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if newToken == "" || admin == nil {
		t.Fatalf("expected updated token and admin, got token=%q admin=%+v", newToken, admin)
	}
	if _, err := svc.Authenticate(ctx, oldToken); !errors.Is(err, ErrInvalidAdminCredentials) {
		t.Fatalf("expected old token to be invalidated, got %v", err)
	}
	if _, _, err := svc.Login(ctx, "admin", "pass123456"); !errors.Is(err, ErrInvalidAdminCredentials) {
		t.Fatalf("expected old password to fail, got %v", err)
	}
	if _, _, err := svc.Login(ctx, "admin", "newpass123456"); err != nil {
		t.Fatalf("expected new password to work, got %v", err)
	}
}
