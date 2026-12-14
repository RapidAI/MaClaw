package guiapp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

type cloudMiniMaxDelivery struct {
	ID    string
	Token CloudLLMTokenSet
}

func stubCloudMiniMaxDelivery(t *testing.T, rows []CloudAgentRow) (*[]cloudMiniMaxDelivery, func()) {
	t.Helper()
	originalList, originalPush := cloudMiniMaxListAgents, cloudMiniMaxPushToken
	pushes := &[]cloudMiniMaxDelivery{}
	cloudMiniMaxListAgents = func(*App) (CloudAgentList, error) {
		return CloudAgentList{Instances: rows}, nil
	}
	cloudMiniMaxPushToken = func(_ *App, id string, in CloudLLMTokenSet) error {
		*pushes = append(*pushes, cloudMiniMaxDelivery{ID: id, Token: in})
		return nil
	}
	return pushes, func() {
		cloudMiniMaxListAgents, cloudMiniMaxPushToken = originalList, originalPush
	}
}

func TestFindMiniMaxCodeLoginsOnePerSite(t *testing.T) {
	got := findMiniMaxCodeLogins([]corelib.MaclawLLMProvider{
		{Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN, AuthType: "oauth"},
		{Name: "My MiniMax", URL: minimaxcode.APIBaseCN, AuthType: "oauth", RefreshToken: "mmort_cn"},
		{Name: minimaxcode.NameGlobal, URL: minimaxcode.APIBaseGlobal, AuthType: "oauth", RefreshToken: "mmort_io"},
		{Name: "MiniMax", URL: "https://api.minimaxi.com/v1", AuthType: "apikey", RefreshToken: "api-key-refresh"},
	})
	if len(got) != 2 {
		t.Fatalf("logins = %#v, want one row per site", got)
	}
	if got[0].RefreshToken != "mmort_cn" || got[1].RefreshToken != "mmort_io" {
		t.Fatalf("logins = %#v", got)
	}
}

func TestCloudMiniMaxTokenSyncSkipsHubWhenThereIsNoLogin(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	hits := 0
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer hub.Close()
	listed := 0
	originalList := cloudMiniMaxListAgents
	cloudMiniMaxListAgents = func(*App) (CloudAgentList, error) {
		listed++
		return CloudAgentList{}, nil
	}
	t.Cleanup(func() { cloudMiniMaxListAgents = originalList })

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		RemoteHubURL:             hub.URL,
		RemoteViewerToken:        "viewer-token",
		MaclawLLMCurrentProvider: "OpenAI",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: "OpenAI", URL: "https://api.openai.com/v1", Model: "gpt-4o",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	app.syncCloudMiniMaxToken()
	if listed != 0 || hits != 0 {
		t.Fatalf("listed=%d hubHits=%d, want no Hub call without a MiniMax login", listed, hits)
	}
}

func TestCloudMiniMaxTokenSyncDoesNotRotateAFreshLogin(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fresh login refreshed %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer auth.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", auth.URL)

	expires := time.Now().Add(30 * time.Minute).Unix()
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_live", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "mmort_live", TokenExpiresAt: expires,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	pushes, restore := stubCloudMiniMaxDelivery(t, []CloudAgentRow{
		{ID: "cag-1", LLMMode: "custom", LLMLabel: minimaxcode.NameCN},
		{ID: "cag-official", LLMMode: "official", LLMLabel: minimaxcode.NameCN},
	})
	defer restore()

	app.syncCloudMiniMaxToken()
	if len(*pushes) != 1 || (*pushes)[0].ID != "cag-1" {
		t.Fatalf("pushes = %#v", *pushes)
	}
	token := (*pushes)[0].Token
	if token.Key != "mmoat_live" || token.RefreshToken != "" || token.TokenExpiresAt != expires {
		t.Fatalf("delivered token = %#v", token)
	}
	app.syncCloudMiniMaxToken()
	if len(*pushes) != 1 {
		t.Fatalf("pushes after second sync = %#v, want dedupe", *pushes)
	}
}

func TestCloudMiniMaxTokenSyncRefreshesInsideTheMargin(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	calls := 0
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"mmoat_next","refresh_token":"mmort_next","expires_in":900}`))
	}))
	defer auth.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", auth.URL)

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_old", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "mmort_old", TokenExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	pushes, restore := stubCloudMiniMaxDelivery(t, []CloudAgentRow{
		{ID: "cag-1", LLMMode: "custom", LLMLabel: minimaxcode.NameCN},
	})
	defer restore()

	app.syncCloudMiniMaxToken()
	if calls != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls)
	}
	if len(*pushes) != 1 {
		t.Fatalf("pushes = %#v", *pushes)
	}
	if token := (*pushes)[0].Token; token.Key != "mmoat_next" || token.RefreshToken != "" {
		t.Fatalf("delivered token = %#v", token)
	}
	data := app.GetMaclawLLMProviders()
	var persisted corelib.MaclawLLMProvider
	found := false
	for _, provider := range data.Providers {
		if provider.ID == "provider-minimax" || provider.Name == minimaxcode.NameCN && provider.RefreshToken != "" {
			persisted = provider
			found = true
			if provider.RefreshToken == "mmort_next" {
				break
			}
		}
	}
	if !found || persisted.Key != "mmoat_next" || persisted.RefreshToken != "mmort_next" {
		t.Fatalf("persisted pair = %#v found=%v", persisted, found)
	}
	if persisted.TokenExpiresAt <= time.Now().Unix() {
		t.Fatalf("persisted expiry = %d, want a future deadline", persisted.TokenExpiresAt)
	}
}

func TestCloudMiniMaxTokenSyncLeavesAnUnusedLoginAlone(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unused login refreshed %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer auth.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", auth.URL)

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_live", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "mmort_live", TokenExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	pushes, restore := stubCloudMiniMaxDelivery(t, []CloudAgentRow{
		{ID: "cag-official", LLMMode: "official", LLMLabel: minimaxcode.NameCN},
		{ID: "cag-other", LLMMode: "custom", LLMLabel: "Kimi Code"},
	})
	defer restore()

	app.syncCloudMiniMaxToken()
	if len(*pushes) != 0 {
		t.Fatalf("pushes = %#v, want none", *pushes)
	}
}

func TestCloudMiniMaxTokenSyncRefreshesTheOtherSiteDuringBackoff(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	calls := map[string]int{}
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		token := r.Form.Get("refresh_token")
		calls[token]++
		if token == "mmort_cn" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"mmoat_io","refresh_token":"mmort_io_next","expires_in":900}`))
	}))
	defer auth.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", auth.URL)

	app := &App{testHomeDir: t.TempDir()}
	cnExpiry := time.Now().Add(2 * time.Minute).Unix()
	globalExpiry := time.Now().Add(30 * time.Minute).Unix()
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{
				ID: "provider-cn", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
				Key: "mmoat_cn", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
				RefreshToken: "mmort_cn", TokenExpiresAt: cnExpiry,
			},
			{
				ID: "provider-io", Name: minimaxcode.NameGlobal, URL: minimaxcode.APIBaseGlobal,
				Key: "mmoat_io_old", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
				RefreshToken: "mmort_io", TokenExpiresAt: globalExpiry,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Production refreshes through the credential store. Seed it the way
	// startup migration does, so the stored expiry — not a later config
	// write — decides which site is inside the five-minute margin.
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	seedCredential := func(id, access, refresh string, expires int64) {
		t.Helper()
		if err := store.Modify(id, func(*oauth.StoredCredential) (*oauth.StoredCredential, error) {
			return &oauth.StoredCredential{
				Type: "oauth", AccessToken: access, RefreshToken: refresh, ExpiresAt: expires,
			}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedCredential(minimaxcode.StoreIDCN, "mmoat_cn", "mmort_cn", cnExpiry)
	seedCredential(minimaxcode.StoreIDGlobal, "mmoat_io_old", "mmort_io", globalExpiry)
	_, restore := stubCloudMiniMaxDelivery(t, []CloudAgentRow{
		{ID: "cag-cn", LLMMode: "custom", LLMLabel: minimaxcode.NameCN},
		{ID: "cag-io", LLMMode: "custom", LLMLabel: minimaxcode.NameGlobal},
	})
	defer restore()

	app.syncCloudMiniMaxToken()
	if calls["mmort_cn"] != 1 || calls["mmort_io"] != 0 {
		t.Fatalf("first pass = %#v, want only the expiring CN login", calls)
	}

	if err := store.Modify(minimaxcode.StoreIDGlobal, func(old *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		if old == nil {
			return nil, errors.New("missing global credential")
		}
		next := *old
		next.ExpiresAt = time.Now().Add(2 * time.Minute).Unix()
		return &next, nil
	}); err != nil {
		t.Fatal(err)
	}
	app.syncCloudMiniMaxToken()
	if calls["mmort_cn"] != 1 || calls["mmort_io"] != 1 {
		t.Fatalf("second pass = %#v, want Global refreshed while CN stays backed off", calls)
	}
}
