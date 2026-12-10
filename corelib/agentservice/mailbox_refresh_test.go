package agentservice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// oauthSecretBlob is a browser login in the shape the runtime stores it.
func oauthSecretBlob(t *testing.T, token string, expiry time.Time) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"kind":          mailbox.AuthOAuth,
		"provider":      mailbox.ProviderGmail,
		"access_token":  token,
		"refresh_token": "refresh-token-value",
		"expiry":        expiry.UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// expiredOAuthSecret is a browser login whose access token has run out.
func expiredOAuthSecret(t *testing.T, token string) string {
	t.Helper()
	return oauthSecretBlob(t, token, time.Now().Add(-time.Hour))
}

func writeMailboxSecretFileForTest(t *testing.T, dir, tenant, user, id, side, secret string) string {
	t.Helper()
	path := filepath.Join(dir, tenant, user, id, side)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A team-wide mailbox grant is a snapshot of the person's login. When the
// access token runs out the runtime renews it from the stored refresh token
// and writes the replacement back, so the team's mail access keeps working.
func TestRefreshExpiredMailboxSecretsRenewsAndWritesBack(t *testing.T) {
	dir := t.TempDir()
	old := expiredOAuthSecret(t, "old-access-token")
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound, old)
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideOutbound, old)

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	var seen []string
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		seen = append(seen, secret)
		return "new-access-token", "new-access-token", nil
	}

	renewed, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if renewed != 1 {
		t.Fatalf("renewed = %d, want 1", renewed)
	}
	if len(seen) != 1 {
		t.Fatalf("the login was renewed %d times", len(seen))
	}
	for _, side := range []string{mailbox.SideInbound, mailbox.SideOutbound} {
		raw, err := os.ReadFile(filepath.Join(dir, "tenant_a", "user_a", "mb1", side))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "new-access-token" {
			t.Fatalf("%s = %q, want the renewed login", side, string(raw))
		}
	}
}

// A login that is still valid is left alone, and a password login is not a
// browser login at all.
func TestRefreshExpiredMailboxSecretsLeavesAValidLoginAlone(t *testing.T) {
	dir := t.TempDir()
	valid := oauthSecretBlob(t, "valid-access-token", time.Now().Add(time.Hour))
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound, valid)
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb2", mailbox.SideInbound, "plain-password")

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		t.Fatal("a login that did not run out was renewed")
		return "", "", nil
	}

	renewed, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if renewed != 0 {
		t.Fatalf("renewed = %d, want 0", renewed)
	}
}

// A missing store is not an error: the runtime starts before any mailbox
// was granted.
func TestRefreshExpiredMailboxSecretsIgnoresAMissingStore(t *testing.T) {
	renewed, err := RefreshExpiredMailboxSecrets(context.Background(), filepath.Join(t.TempDir(), "missing"), time.Now())
	if err != nil || renewed != 0 {
		t.Fatalf("renewed = %d, err = %v", renewed, err)
	}
}

// A renewal only touches the side it was read from: a receive-only account
// must not grow an outbound credential, and an account whose other side
// holds a different secret must not lose it.
func TestRefreshExpiredMailboxSecretsLeavesTheOtherSideAlone(t *testing.T) {
	dir := t.TempDir()
	old := expiredOAuthSecret(t, "old-access-token")
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound, old)
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideOutbound, "another-secret")

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		return "renewed", "renewed", nil
	}

	renewed, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if renewed != 1 {
		t.Fatalf("renewed = %d, want 1", renewed)
	}
	out, err := os.ReadFile(filepath.Join(dir, "tenant_a", "user_a", "mb1", mailbox.SideOutbound))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "another-secret" {
		t.Fatalf("the other side was overwritten: %s", strings.TrimSpace(string(out)))
	}
}

// A receive-only account stays receive-only after a renewal.
func TestRefreshExpiredMailboxSecretsDoesNotCreateTheMissingSide(t *testing.T) {
	dir := t.TempDir()
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound, expiredOAuthSecret(t, "old-access-token"))

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		return "renewed", "renewed", nil
	}

	if _, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tenant_a", "user_a", "mb1", mailbox.SideOutbound)); err == nil {
		t.Fatal("the renewal created an outbound credential for a receive-only account")
	}
}

// One account that cannot be renewed must not keep the other accounts from
// being renewed.
func TestRefreshExpiredMailboxSecretsKeepsGoingAfterAFailedRenewal(t *testing.T) {
	dir := t.TempDir()
	broken := expiredOAuthSecret(t, "old-access-token")
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb_broken", mailbox.SideInbound, broken)
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb_ok", mailbox.SideInbound, expiredOAuthSecret(t, "other-access-token"))

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		if secret == broken {
			return "", "", context.DeadlineExceeded
		}
		return "renewed", "renewed", nil
	}

	renewed, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now())
	if err == nil {
		t.Fatal("the failed renewal was not reported")
	}
	if !strings.Contains(err.Error(), "mb_broken") {
		t.Fatalf("err = %v, want the failing account named", err)
	}
	if renewed != 1 {
		t.Fatalf("renewed = %d, want the other account renewed", renewed)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "tenant_a", "user_a", "mb_ok", mailbox.SideInbound))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "renewed" {
		t.Fatalf("the healthy account was not renewed: %s", strings.TrimSpace(string(raw)))
	}
}

// A renewal that fails is reported instead of being swallowed: the operator
// has to know that the team's mail access is about to stop.
func TestRefreshExpiredMailboxSecretsReportsAFailedRenewal(t *testing.T) {
	dir := t.TempDir()
	old := expiredOAuthSecret(t, "old-access-token")
	writeMailboxSecretFileForTest(t, dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound, old)

	prev := mailboxRefreshSecret
	t.Cleanup(func() { mailboxRefreshSecret = prev })
	mailboxRefreshSecret = func(ctx context.Context, secret string, latest func() (string, error), now time.Time) (string, string, error) {
		return "", "", context.DeadlineExceeded
	}

	if _, err := RefreshExpiredMailboxSecrets(context.Background(), dir, time.Now()); err == nil {
		t.Fatal("a failed renewal was not reported")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "tenant_a", "user_a", "mb1", mailbox.SideInbound))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != old {
		t.Fatalf("the stored login changed although the renewal failed: %s", strings.TrimSpace(string(raw)))
	}
}
