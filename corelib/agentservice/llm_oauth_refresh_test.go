package agentservice

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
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
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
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
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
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
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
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
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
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

func TestCoreAgentCallbacksRefreshLLMAuthAdoptsStoreRotation(t *testing.T) {
	var _ agent.LLMAuthRefresh = (*coreAgentCallbacks)(nil)

	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	exec := &CoreAgentExecutor{}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, exec)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	exec.SetService(svc)

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	initialCfg := corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: "MiniMax Code", URL: "https://api.minimax.example/anthropic", Key: "old-access-token",
			Model: "DeepSeek-Flash", Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "minimax-refresh", TokenExpiresAt: time.Now().Unix() + 3600,
		}},
		MaclawLLMCurrentProvider: "MiniMax Code",
	}
	if _, err := svc.UpdateUserConfig(ctx, p, initialCfg); err != nil {
		t.Fatalf("UpdateUserConfig initial: %v", err)
	}

	// Simulate an in-flight long-running turn holding the old access token.
	cb := &coreAgentCallbacks{
		executor:  exec,
		principal: p,
		llmCfg: corelib.MaclawLLMConfig{
			ProviderName: "MiniMax Code",
			URL:          "https://api.minimax.example/anthropic",
			Key:          "old-access-token",
			Model:        "DeepSeek-Flash",
			Protocol:     "anthropic",
			AuthType:     "oauth",
		},
	}

	// Desktop client rotates MiniMax Code token and pushes the fresh pair to maclawsrv.
	rotatedCfg := initialCfg
	rotatedCfg.MaclawLLMProviders = []corelib.MaclawLLMProvider{{
		Name: "MiniMax Code", URL: "https://api.minimax.example/anthropic", Key: "desktop-pushed-fresh-token",
		Model: "DeepSeek-Flash", Protocol: "anthropic", AuthType: "oauth",
		RefreshToken: "minimax-refresh-2", TokenExpiresAt: time.Now().Unix() + 28800,
	}}
	if _, err := svc.UpdateUserConfig(ctx, p, rotatedCfg); err != nil {
		t.Fatalf("UpdateUserConfig rotated: %v", err)
	}

	next, ok := cb.RefreshLLMAuth(ctx)
	if !ok {
		t.Fatalf("expected RefreshLLMAuth to adopt desktop-pushed token")
	}
	if next.Key != "desktop-pushed-fresh-token" || cb.llmCfg.Key != "desktop-pushed-fresh-token" {
		t.Fatalf("unexpected rotated key: next=%q cb=%q", next.Key, cb.llmCfg.Key)
	}
}

func TestCoreAgentCallbacksRefreshLLMAuthForceRefreshesOAuth(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	exec := &CoreAgentExecutor{}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, exec)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	exec.SetService(svc)

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	// TokenExpiresAt is still 1h in the future (e.g. clock skew / early server revocation).
	cfg := corelib.AppConfig{
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{expiringOAuthRow("xAI-Grok", time.Now().Unix()+3600)},
		MaclawLLMCurrentProvider: "xAI-Grok",
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}

	called := 0
	refreshProviderTokenForTurn = func(_ context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		called++
		provider.Key = "reactive-fresh-access"
		provider.RefreshToken = "reactive-fresh-refresh"
		provider.TokenExpiresAt = time.Now().Unix() + 7200
		return provider, true, nil
	}

	cb := &coreAgentCallbacks{
		executor:  exec,
		principal: p,
		llmCfg: corelib.MaclawLLMConfig{
			ProviderName: "xAI-Grok",
			URL:          "https://api.x.ai/v1",
			Key:          "stale-access",
			Model:        "grok-4.7",
			Protocol:     "openai",
			AuthType:     "oauth",
		},
	}

	next, ok := cb.RefreshLLMAuth(ctx)
	if !ok || called != 1 {
		t.Fatalf("expected reactive force refresh: ok=%v called=%d", ok, called)
	}
	if next.Key != "reactive-fresh-access" {
		t.Fatalf("next.Key = %q, want reactive-fresh-access", next.Key)
	}
	reloaded, err := svc.getOrLoadRawUserConfig(p.TenantID, p.UserID)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.AppConfig.MaclawLLMProviders[0].Key != "reactive-fresh-access" {
		t.Fatalf("expected refreshed key persisted, got %q", reloaded.AppConfig.MaclawLLMProviders[0].Key)
	}
}

func TestReloadOrRefreshLLMAuthDoubleCheckedLockPreventsDoubleSpend(t *testing.T) {
	defer func() { refreshProviderTokenForTurn = refreshAllOAuthProviderToken }()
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
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: "MiniMax Code", URL: "https://api.minimax.example/anthropic", Key: "expired-access",
			Model: "DeepSeek-Flash", Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "single-use-rt-1", TokenExpiresAt: time.Now().Unix() - 10,
		}},
		MaclawLLMCurrentProvider: "MiniMax Code",
	}
	if _, err := svc.UpdateUserConfig(ctx, p, cfg); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}

	calls := 0
	entered := make(chan struct{})
	release := make(chan struct{})
	refreshProviderTokenForTurn = func(_ context.Context, provider corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool, error) {
		calls++
		if calls == 1 {
			close(entered)
			<-release
		}
		provider.Key = "rotated-minimax-access"
		provider.RefreshToken = "single-use-rt-2"
		provider.TokenExpiresAt = time.Now().Unix() + 28800
		return provider, true, nil
	}

	stale := corelib.MaclawLLMConfig{
		ProviderName: "MiniMax Code",
		URL:          "https://api.minimax.example/anthropic",
		Key:          "expired-access",
		Model:        "DeepSeek-Flash",
		Protocol:     "anthropic",
		AuthType:     "oauth",
	}

	type res struct {
		cfg corelib.MaclawLLMConfig
		ok  bool
	}
	ch1 := make(chan res, 1)
	ch2 := make(chan res, 1)
	go func() {
		c, ok := svc.ReloadOrRefreshLLMAuth(ctx, p, stale, nil, nil)
		ch1 <- res{c, ok}
	}()
	<-entered
	go func() {
		c, ok := svc.ReloadOrRefreshLLMAuth(ctx, p, stale, nil, nil)
		ch2 <- res{c, ok}
	}()
	time.Sleep(30 * time.Millisecond)
	close(release)

	r1, r2 := <-ch1, <-ch2
	if !r1.ok || !r2.ok {
		t.Fatalf("expected both concurrent callers to recover: r1=%+v r2=%+v", r1, r2)
	}
	if r1.cfg.Key != "rotated-minimax-access" || r2.cfg.Key != "rotated-minimax-access" {
		t.Fatalf("unexpected keys: r1=%q r2=%q", r1.cfg.Key, r2.cfg.Key)
	}
	if calls != 1 {
		t.Fatalf("expected single upstream refresh call under double-checked lock, got %d", calls)
	}
}
