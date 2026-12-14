package agentservice

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// expiringOAuthRow is an OAuth provider row inside the refresh margin, the
// shape a hub push leaves behind when the desktop's grant is about to lapse.
func expiringOAuthRow(name string, expiresAt int64) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name: name, URL: "https://api.x.ai/v1", Key: "stale-access",
		Model: "grok-4.7", Protocol: "openai", AuthType: "oauth",
		RefreshToken: "stale-refresh", TokenExpiresAt: expiresAt,
	}
}

func TestRefreshExpiringOAuthProviderTokensRefreshesExpiringRow(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = oauth.RefreshProviderTokenForTurn }()
	now := time.Now().Unix()
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			expiringOAuthRow("xAI-Grok", now+60),                                       // inside the 5-minute margin
			{Name: "DeepSeek", URL: "https://api.deepseek.com", Key: "sk", Model: "m"}, // not oauth
			expiringOAuthRow("Anthropic", now+10*3600),                                 // fresh, untouched
			expiringOAuthRow("hub-llm", now+60),                                        // official row, never refreshed here
		},
	}
	cfg.MaclawLLMProviders[3].IsHubService = true

	refreshProviderTokenForTurn = func(_ context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		provider.Key = "fresh-access"
		provider.RefreshToken = "fresh-refresh"
		provider.TokenExpiresAt = now + 3600
		return provider, true, nil
	}
	var saved []corelib.AppConfig
	updated, err := RefreshExpiringOAuthProviderTokens(context.Background(), cfg, func(next corelib.AppConfig) error {
		saved = append(saved, next)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 {
		t.Fatalf("save called %d times, want exactly one", len(saved))
	}
	rows := updated.MaclawLLMProviders
	if rows[0].Key != "fresh-access" || rows[0].RefreshToken != "fresh-refresh" || rows[0].TokenExpiresAt != now+3600 {
		t.Fatalf("expiring row = %+v", rows[0])
	}
	if rows[1].Key != "sk" || rows[1].AuthType != "" {
		t.Fatalf("api-key row touched: %+v", rows[1])
	}
	if rows[2].Key != "stale-access" {
		t.Fatalf("fresh oauth row refreshed: %+v", rows[2])
	}
	if rows[3].Key != "stale-access" {
		t.Fatalf("official hub row refreshed: %+v", rows[3])
	}
}

func TestRefreshExpiringOAuthProviderTokensKeepsTurnOnFailedRefresh(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = oauth.RefreshProviderTokenForTurn }()
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			expiringOAuthRow("xAI-Grok", time.Now().Unix()+60),
		},
	}
	refreshProviderTokenForTurn = func(context.Context, corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		return corelib.MaclawLLMProvider{}, false, errors.New("auth endpoint unreachable")
	}
	savedCalled := false
	updated, err := RefreshExpiringOAuthProviderTokens(context.Background(), cfg, func(corelib.AppConfig) error {
		savedCalled = true
		return nil
	})
	// A failed refresh is logged and swallowed: the turn proceeds on the
	// token it has and the next turn tries again.
	if err != nil {
		t.Fatalf("refresh failure must not fail the turn prep: %v", err)
	}
	if savedCalled {
		t.Fatal("save ran despite a failed refresh")
	}
	if updated.MaclawLLMProviders[0].Key != "stale-access" {
		t.Fatalf("row changed on failed refresh: %+v", updated.MaclawLLMProviders[0])
	}
}

// TestRefreshTurnOAuthTokensPersistsGrant runs the real service against a real
// store so the persisted grant survives the same merge the hub's own writes
// go through.
func TestRefreshTurnOAuthTokensPersistsGrant(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = oauth.RefreshProviderTokenForTurn }()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			expiringOAuthRow("xAI-Grok", time.Now().Unix()+60),
		},
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}

	refreshProviderTokenForTurn = func(_ context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		provider.Key = "fresh-access"
		provider.RefreshToken = "fresh-refresh"
		provider.TokenExpiresAt = time.Now().Unix() + 3600
		return provider, true, nil
	}
	updated, err := svc.RefreshTurnOAuthTokens(ctx, p, cfg)
	if err != nil {
		t.Fatalf("RefreshTurnOAuthTokens: %v", err)
	}
	if updated.MaclawLLMProviders[0].Key != "fresh-access" {
		t.Fatalf("turn config carried = %+v", updated.MaclawLLMProviders[0])
	}
	raw, err := svc.GetRawUserConfig(ctx, p)
	if err != nil {
		t.Fatalf("GetRawUserConfig: %v", err)
	}
	stored := raw.AppConfig.MaclawLLMProviders[0]
	if stored.Key != "fresh-access" || stored.RefreshToken != "fresh-refresh" || stored.TokenExpiresAt == 0 {
		t.Fatalf("persisted row = %+v", stored)
	}
	if !strings.EqualFold(stored.AuthType, "oauth") {
		t.Fatalf("persisted auth_type = %q", stored.AuthType)
	}
}

// TestControlPlaneLLMConfigRefreshesExpiringGrant pins the hook on the
// decision path: the classifier runs on every message, so an expired OAuth
// grant would turn every decision into the local fallback until the desktop
// re-pushed.
func TestControlPlaneLLMConfigRefreshesExpiringGrant(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = oauth.RefreshProviderTokenForTurn }()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	cfg := corelib.AppConfig{
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{expiringOAuthRow("xAI-Grok", time.Now().Unix()+60)},
		MaclawLLMCurrentProvider: "xAI-Grok",
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}

	refreshProviderTokenForTurn = func(_ context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		provider.Key = "fresh-access"
		provider.RefreshToken = "fresh-refresh"
		provider.TokenExpiresAt = time.Now().Unix() + 3600
		return provider, true, nil
	}
	resolved, err := svc.ControlPlaneLLMConfig(p)
	if err != nil {
		t.Fatalf("ControlPlaneLLMConfig: %v", err)
	}
	if resolved.Key != "fresh-access" {
		t.Fatalf("control-plane config key = %q, want the refreshed token", resolved.Key)
	}
}
