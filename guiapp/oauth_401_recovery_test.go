package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

func TestDoSimpleLLMRequestRefreshesOAuthOn401AndRetries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if r.Header.Get("Authorization") != "Bearer tok-fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"unauthorized"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "ok-after-refresh"}},
			},
			"attempt": n,
		})
	}))
	defer srv.Close()

	var refreshCalls atomic.Int32
	setSimpleLLMAuthRefresher(func(_ context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		refreshCalls.Add(1)
		cfg.Key = "tok-fresh"
		return cfg, true
	})
	defer setSimpleLLMAuthRefresher(nil)

	cfg := corelib.MaclawLLMConfig{
		URL:          srv.URL,
		Key:          "tok-stale",
		Model:        "test-model",
		Protocol:     "openai",
		AuthType:     "oauth",
		ProviderName: "WorkBuddy 国内版",
	}
	msgs := []interface{}{map[string]string{"role": "user", "content": "hi"}}
	resp, err := doSimpleLLMRequest(context.Background(), cfg, msgs, srv.Client(), 5*time.Second)
	if err != nil {
		t.Fatalf("doSimpleLLMRequest error = %v, want nil", err)
	}
	if resp == nil || resp.Content != "ok-after-refresh" {
		t.Fatalf("resp = %+v, want ok-after-refresh", resp)
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("refreshCalls = %d, want 1", refreshCalls.Load())
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
}

func TestDoSimpleLLMRequestStaticAPIKey401DoesNotRefresh(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	var refreshCalls atomic.Int32
	setSimpleLLMAuthRefresher(func(_ context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		refreshCalls.Add(1)
		cfg.Key = "sk-rotated"
		return cfg, true
	})
	defer setSimpleLLMAuthRefresher(nil)

	cfg := corelib.MaclawLLMConfig{
		URL:      srv.URL,
		Key:      "sk-static-bad",
		Model:    "test-model",
		Protocol: "openai",
		AuthType: "api_key",
	}
	msgs := []interface{}{map[string]string{"role": "user", "content": "hi"}}
	if _, err := doSimpleLLMRequest(context.Background(), cfg, msgs, srv.Client(), 5*time.Second); err == nil {
		t.Fatal("expected error for static API key 401")
	}
	if refreshCalls.Load() != 0 {
		t.Fatalf("refreshCalls = %d, want 0", refreshCalls.Load())
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1", attempts.Load())
	}
}

func TestPingWithOAuth401RetrySkipsNonOAuth(t *testing.T) {
	app := &App{}
	var probeCalls int
	got := app.pingWithOAuth401Retry(corelib.MaclawLLMConfig{
		Key:      "sk-static",
		AuthType: "api_key",
	}, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
		probeCalls++
		return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
	})
	if probeCalls != 1 {
		t.Fatalf("probeCalls = %d, want 1", probeCalls)
	}
	if got.Online || got.Error != "authentication failed" {
		t.Fatalf("status = %+v, want offline authentication failed", got)
	}
}

func TestResetOAuthKeepAliveTransientFailuresPreservesPermanent(t *testing.T) {
	resetOAuthKeepAliveForTest()
	defer resetOAuthKeepAliveForTest()

	now := time.Now()
	transientFP := oauthRefreshTokenFingerprint("rt-transient")
	permanentFP := oauthRefreshTokenFingerprint("rt-permanent")

	oauthKeepAliveRecordResult("workbuddy-cn", "WorkBuddy 国内版", transientFP, errors.New("dial tcp: lookup copilot.tencent.com: no such host"), now)
	oauthKeepAliveRecordResult("kimi-code", "Kimi Code", permanentFP, errors.New("invalid_grant: refresh token expired"), now)

	if !oauthKeepAliveShouldSkip("workbuddy-cn", transientFP, now.Add(30*time.Second)) {
		t.Fatal("expected transient failure to be in backoff before reconnect")
	}
	if !oauthKeepAliveShouldSkip("kimi-code", permanentFP, now.Add(time.Hour)) {
		t.Fatal("expected permanent failure to be skipped before reconnect")
	}

	resetOAuthKeepAliveTransientFailures()

	if oauthKeepAliveShouldSkip("workbuddy-cn", transientFP, now.Add(30*time.Second)) {
		t.Fatal("expected transient failure backoff to clear on reconnect")
	}
	if !oauthKeepAliveShouldSkip("kimi-code", permanentFP, now.Add(time.Hour)) {
		t.Fatal("expected permanent failure to stay skipped after reconnect")
	}
}

func newWorkBuddyTestAppWithStore(t *testing.T, storedToken, refreshToken, domain string) *App {
	t.Helper()
	home := t.TempDir()
	store := oauth.NewFileCredentialStore(home + "/credentials.json")
	if err := store.Modify(workbuddy.StoreChina, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:           "oauth",
			AccessToken:    storedToken,
			RawAccessToken: storedToken,
			RefreshToken:   refreshToken,
			ExpiresAt:      time.Now().Add(time.Hour).Unix(),
			UserID:         "wb-user-1",
			EnterpriseID:   "wb-ent-1",
			Domain:         domain,
		}, nil
	}); err != nil {
		t.Fatalf("seed credential store: %v", err)
	}
	app := &App{
		testHomeDir:     home,
		credentialStore: store,
	}
	profile := workbuddy.ChinaProfile()
	cfg := corelib.AppConfig{
		MaclawLLMCurrentProvider: profile.Name,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{
				ID:           "wb-cn-id",
				Name:         profile.Name,
				URL:          profile.ChatURL,
				Key:          "tok-stale-in-config",
				Model:        profile.DefaultModel,
				Protocol:     "openai",
				AuthType:     "oauth",
				RefreshToken: refreshToken,
			},
		},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return app
}

func TestPingWithOAuth401RetryAdoptsRotatedTokenAndReprobes(t *testing.T) {
	app := newWorkBuddyTestAppWithStore(t, "tok-fresh-from-store", "wb-rt-new", "dept-fresh")
	profile := workbuddy.ChinaProfile()

	var seenKeys []string
	var seenDomains []string
	got := app.pingWithOAuth401Retry(corelib.MaclawLLMConfig{
		ProviderID:   "wb-cn-id",
		ProviderName: profile.Name,
		URL:          profile.ChatURL,
		Key:          "tok-stale",
		AuthType:     "oauth",
	}, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
		seenKeys = append(seenKeys, cfg.Key)
		seenDomains = append(seenDomains, cfg.WorkBuddyDomain)
		if cfg.Key != "tok-fresh-from-store" {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
		}
		return MaclawLLMStatus{Online: true, Configured: true}, false
	})

	if !got.Online {
		t.Fatalf("status = %+v, want Online=true after refresh retry", got)
	}
	if len(seenKeys) != 2 || seenKeys[0] != "tok-stale" || seenKeys[1] != "tok-fresh-from-store" {
		t.Fatalf("seenKeys = %v, want [tok-stale tok-fresh-from-store]", seenKeys)
	}
	if seenDomains[1] != "dept-fresh" {
		t.Fatalf("reattached WorkBuddyDomain = %q, want dept-fresh", seenDomains[1])
	}
}

func TestRefreshLLMConfigAfterAuthErrorCtx_ResolvesByURLWhenProviderIDEmpty(t *testing.T) {
	app := newWorkBuddyTestAppWithStore(t, "tok-fresh-by-url", "wb-rt-url", "dept-url")
	profile := workbuddy.ChinaProfile()

	updated, rotated := app.refreshLLMConfigAfterAuthErrorCtx(context.Background(), corelib.MaclawLLMConfig{
		URL:      profile.ChatURL,
		Key:      "tok-stale",
		AuthType: "oauth",
	})
	if !rotated {
		t.Fatalf("rotated = false, want true (updated=%+v)", updated)
	}
	if updated.Key != "tok-fresh-by-url" {
		t.Fatalf("updated.Key = %q, want tok-fresh-by-url", updated.Key)
	}
	if updated.WorkBuddyDomain != "dept-url" || updated.WorkBuddyRefreshToken != "wb-rt-url" {
		t.Fatalf("vendor headers not reattached: domain=%q rt=%q", updated.WorkBuddyDomain, updated.WorkBuddyRefreshToken)
	}
}

func TestEnsureOAuthTokenViaStoreForced_SkipsRefreshWhenTokenAlreadyRotated(t *testing.T) {
	// Store already holds tok-already-rotated with an EMPTY refresh token:
	// if forced refresh were attempted, it would fail with "refresh_token is empty".
	// Passing failedAccessToken="tok-old" in context must short-circuit cleanly
	// inside Modify's lock without calling upstream refresh.
	app := newWorkBuddyTestAppWithStore(t, "tok-already-rotated", "", "dept-1")
	profile := workbuddy.ChinaProfile()
	provider := corelib.MaclawLLMProvider{
		ID:       "wb-cn-id",
		Name:     profile.Name,
		URL:      profile.ChatURL,
		Key:      "tok-old",
		AuthType: "oauth",
	}
	ctx := withFailedOAuthAccessToken(context.Background(), "tok-old")
	if err := app.ensureOAuthTokenViaStoreForced(ctx, provider, 0); err != nil {
		t.Fatalf("ensureOAuthTokenViaStoreForced error = %v, want nil (already rotated past tok-old)", err)
	}
}
