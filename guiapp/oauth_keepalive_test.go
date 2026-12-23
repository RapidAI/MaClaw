package guiapp

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

func TestOAuthKeepAlive_RefreshesExpiringSkipsFreshAndZeroExpiry(t *testing.T) {
	resetOAuthKeepAliveForTest()
	defer resetOAuthKeepAliveForTest()

	tmpDir := t.TempDir()
	store := oauth.NewFileCredentialStore(filepath.Join(tmpDir, "credentials.json"))
	now := time.Now().Unix()

	// Expiring soon (5 min left < 15 min keep-alive margin) -> MUST refresh.
	if err := store.Modify("openai", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "old-openai-access",
			RefreshToken: "openai-rt-1",
			ExpiresAt:    now + 300,
		}, nil
	}); err != nil {
		t.Fatalf("seed openai: %v", err)
	}

	// Fresh (2 hours left) -> MUST NOT refresh.
	if err := store.Modify("anthropic", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "fresh-anthropic",
			RefreshToken: "anthropic-rt-1",
			ExpiresAt:    now + 7200,
		}, nil
	}); err != nil {
		t.Fatalf("seed anthropic: %v", err)
	}

	// Zero expiry -> MUST NOT proactively refresh (avoids burning rotating tokens).
	if err := store.Modify("xai-grok", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "no-exp-xai",
			RefreshToken: "xai-rt-1",
			ExpiresAt:    0,
		}, nil
	}); err != nil {
		t.Fatalf("seed xai: %v", err)
	}

	app := &App{
		testHomeDir:     tmpDir,
		credentialStore: store,
	}
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "OpenAI", AuthType: "oauth", URL: "https://api.openai.com/v1", Key: "old-openai-access", RefreshToken: "openai-rt-1", TokenExpiresAt: now + 300},
			{Name: "Anthropic", AuthType: "oauth", URL: "https://api.anthropic.com", Key: "fresh-anthropic", RefreshToken: "anthropic-rt-1", TokenExpiresAt: now + 7200},
			{Name: "xAI-Grok", AuthType: "oauth", URL: "https://api.x.ai/v1", Key: "no-exp-xai", RefreshToken: "xai-rt-1", TokenExpiresAt: 0},
		},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	var mu sync.Mutex
	refreshed := []string{}
	origFn := oauthKeepAliveRefreshFn
	oauthKeepAliveRefreshFn = func(_ *App, _ context.Context, p corelib.MaclawLLMProvider, _ int, margin time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		if margin != oauthKeepAliveRefreshMargin {
			t.Errorf("expected margin %v, got %v", oauthKeepAliveRefreshMargin, margin)
		}
		refreshed = append(refreshed, p.Name)
		return nil
	}
	defer func() { oauthKeepAliveRefreshFn = origFn }()

	app.refreshExpiringOAuthProvidersOnce(context.Background())

	if len(refreshed) != 1 || refreshed[0] != "OpenAI" {
		t.Fatalf("expected only OpenAI to be refreshed, got %v", refreshed)
	}
}

func TestOAuthKeepAlive_PermanentFailureStopsUntilRelogin(t *testing.T) {
	resetOAuthKeepAliveForTest()
	defer resetOAuthKeepAliveForTest()

	tmpDir := t.TempDir()
	store := oauth.NewFileCredentialStore(filepath.Join(tmpDir, "credentials.json"))
	now := time.Now().Unix()

	if err := store.Modify("openai", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "expired-access",
			RefreshToken: "dead-rt",
			ExpiresAt:    now - 60,
		}, nil
	}); err != nil {
		t.Fatalf("seed openai: %v", err)
	}

	app := &App{
		testHomeDir:     tmpDir,
		credentialStore: store,
	}
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "OpenAI", AuthType: "oauth", URL: "https://api.openai.com/v1", Key: "expired-access", RefreshToken: "dead-rt", TokenExpiresAt: now - 60},
		},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	calls := 0
	origFn := oauthKeepAliveRefreshFn
	oauthKeepAliveRefreshFn = func(_ *App, _ context.Context, _ corelib.MaclawLLMProvider, _ int, _ time.Duration) error {
		calls++
		if calls == 1 {
			return errors.New("token refresh failed (HTTP 400): invalid_grant: refresh token revoked")
		}
		return nil
	}
	defer func() { oauthKeepAliveRefreshFn = origFn }()

	// First sweep fails permanently.
	app.refreshExpiringOAuthProvidersOnce(context.Background())
	// Second sweep must skip the dead refresh token.
	app.refreshExpiringOAuthProvidersOnce(context.Background())
	if calls != 1 {
		t.Fatalf("expected permanent failure to stop retrying, got %d calls", calls)
	}

	// Simulate user re-login with a new refresh token.
	if err := store.Modify("openai", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "new-expiring-access",
			RefreshToken: "fresh-rt-2",
			ExpiresAt:    now + 60,
		}, nil
	}); err != nil {
		t.Fatalf("re-login openai: %v", err)
	}

	// Next sweep must resume because refresh token fingerprint changed.
	app.refreshExpiringOAuthProvidersOnce(context.Background())
	if calls != 2 {
		t.Fatalf("expected keep-alive to resume after re-login, got %d calls", calls)
	}
}

func TestOAuthKeepAlive_ShortTTLAndLegacyCopilot(t *testing.T) {
	resetOAuthKeepAliveForTest()
	defer resetOAuthKeepAliveForTest()

	tmpDir := t.TempDir()
	store := oauth.NewFileCredentialStore(filepath.Join(tmpDir, "credentials.json"))
	now := time.Now().Unix()

	// Kimi Code with 10 min left (> 6 min short-TTL margin) -> MUST NOT thrash.
	if err := store.Modify("kimi-code", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "kimi-access",
			RefreshToken: "kimi-rt",
			ExpiresAt:    now + 600,
		}, nil
	}); err != nil {
		t.Fatalf("seed kimi-code: %v", err)
	}

	// Legacy GitHub Copilot store row (RefreshToken empty, GitHub token in AccessToken)
	// with 5 min left (< 8 min medium-TTL margin) -> MUST refresh.
	if err := store.Modify("github-copilot", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:           "oauth",
			AccessToken:    "gho_long_lived_github_token",
			RawAccessToken: "short_copilot_token",
			ExpiresAt:      now + 300,
		}, nil
	}); err != nil {
		t.Fatalf("seed github-copilot: %v", err)
	}

	app := &App{
		testHomeDir:     tmpDir,
		credentialStore: store,
	}
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "Kimi Code", AuthType: "oauth", URL: "https://api.kimi.com/coding/v1", Key: "kimi-access", RefreshToken: "kimi-rt", TokenExpiresAt: now + 600},
			{Name: "GitHub Copilot", AuthType: "oauth", URL: "https://api.githubcopilot.com", Key: "short_copilot_token", OAuthAccessToken: "gho_long_lived_github_token", TokenExpiresAt: now + 300},
		},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	var mu sync.Mutex
	refreshed := map[string]time.Duration{}
	origFn := oauthKeepAliveRefreshFn
	oauthKeepAliveRefreshFn = func(_ *App, _ context.Context, p corelib.MaclawLLMProvider, _ int, margin time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		refreshed[p.Name] = margin
		return nil
	}
	defer func() { oauthKeepAliveRefreshFn = origFn }()

	app.refreshExpiringOAuthProvidersOnce(context.Background())

	if _, ok := refreshed["Kimi Code"]; ok {
		t.Fatalf("Kimi Code with 10m left must not refresh under 6m short-TTL margin")
	}
	if gotMargin, ok := refreshed["GitHub Copilot"]; !ok {
		t.Fatalf("expected legacy GitHub Copilot credential to be refreshed")
	} else if gotMargin != oauthKeepAliveMediumTTLRefreshMargin {
		t.Fatalf("GitHub Copilot margin = %v, want %v", gotMargin, oauthKeepAliveMediumTTLRefreshMargin)
	}
}
