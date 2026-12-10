package mailbox

import (
	"encoding/json"
	"testing"
	"time"
)

// oauthProbeBlob is a browser login in the shape the runtime stores it.
func oauthProbeBlob(t *testing.T, provider, access, refresh string, expiry time.Time) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"kind":          AuthOAuth,
		"provider":      provider,
		"access_token":  access,
		"refresh_token": refresh,
		"expiry":        expiry.UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestOAuthSecretExpiryReportsTheDeadline(t *testing.T) {
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	blob := oauthProbeBlob(t, ProviderGmail, "access-token", "refresh-token", now.Add(time.Hour))
	expiry, ok := OAuthSecretExpiry(blob)
	if !ok {
		t.Fatal("a browser login must report its deadline")
	}
	if !expiry.Equal(now.Add(time.Hour)) {
		t.Fatalf("expiry = %v", expiry)
	}
	if _, ok := OAuthSecretExpiry("plain-password"); ok {
		t.Fatal("a password is not a browser login")
	}
}

func TestOAuthSecretExpired(t *testing.T) {
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	expired := oauthProbeBlob(t, ProviderGmail, "access-token", "refresh-token", now.Add(-time.Minute))
	valid := oauthProbeBlob(t, ProviderGmail, "access-token", "refresh-token", now.Add(time.Hour))
	if !OAuthSecretExpired(expired, now) {
		t.Fatal("a login that ran out must be renewed")
	}
	if OAuthSecretExpired(valid, now) {
		t.Fatal("a login that is still valid must not be renewed")
	}
	if OAuthSecretExpired("plain-password", now) {
		t.Fatal("a password is never renewed as a browser login")
	}
}
