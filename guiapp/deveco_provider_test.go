package guiapp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

func TestDevEcoProviderIsTheAccountLogin(t *testing.T) {
	provider, ok := findProviderByName(defaultMaclawLLMProviders(), devecocode.Name)
	if !ok {
		t.Fatal("providers missing DevEco Code")
	}
	if provider.AuthType != "oauth" || provider.URL != devecocode.APIBase || provider.Model != devecocode.DefaultModel || provider.Protocol != "openai" {
		t.Fatalf("DevEco Code = %#v", provider)
	}
	if provider.ContextLength != devecocode.ContextLength {
		t.Fatalf("context length = %d", provider.ContextLength)
	}
	if len(provider.Models) != len(devecocode.DefaultModels()) || provider.Models[0] != devecocode.DefaultModel {
		t.Fatalf("models = %#v", provider.Models)
	}
	if credentialStoreProviderID(provider) != devecocode.StoreID {
		t.Fatalf("store id = %q", credentialStoreProviderID(provider))
	}

	normalized := normalizeMaclawLLMProviders([]corelib.MaclawLLMProvider{{
		Name:      devecocode.Name,
		URL:       "https://evil.example/v1",
		AuthType:  "api_key",
		AgentType: "claude code 2.0",
		WireAPI:   "responses",
	}})
	if len(normalized) != 1 {
		t.Fatalf("normalized = %#v", normalized)
	}
	got := normalized[0]
	if got.AuthType != "oauth" || got.URL != devecocode.APIBase || got.Model != devecocode.DefaultModel || got.Protocol != "openai" {
		t.Fatalf("normalized = %#v", got)
	}
	if got.AgentType != "" || got.WireAPI != "" {
		t.Fatalf("identity leaked: %#v", got)
	}
	if len(got.Models) == 0 || got.Models[0] != devecocode.DefaultModel {
		t.Fatalf("models = %#v", got.Models)
	}
	if got.ContextLength != devecocode.ContextLength {
		t.Fatalf("context length = %d", got.ContextLength)
	}
}

func TestSaveDevEcoLoginStoresJWTAsRefreshCredential(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: devecocode.Name,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: devecocode.Name, URL: devecocode.APIBase, AuthType: "oauth",
			Protocol: "openai", Model: devecocode.DefaultModel,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	jwt := "header.payload.signature"
	expires := time.Now().Add(30 * time.Minute).Unix()
	if err := app.saveDevEcoLogin(devecocode.Token{
		AccessToken:  "deveco-access",
		RefreshToken: "server-refresh",
		JWTToken:     jwt,
		UserID:       "user-1",
		UserName:     "Huawei User",
		ExpiresAt:    expires,
	}); err != nil {
		t.Fatal(err)
	}
	saved, ok := findProviderByName(app.GetMaclawLLMProviders().Providers, devecocode.Name)
	if !ok {
		t.Fatal("DevEco Code row missing after login")
	}
	if saved.ConnectionTestPassed {
		t.Fatal("login marked the chat probe as passed")
	}
	if saved.Key != "deveco-access" || saved.OAuthAccessToken != "deveco-access" {
		t.Fatalf("token = key %q oauth %q", saved.Key, saved.OAuthAccessToken)
	}
	if saved.RefreshToken != jwt {
		t.Fatalf("refresh credential = %q, want the JWT", saved.RefreshToken)
	}
	if saved.TokenExpiresAt != expires {
		t.Fatalf("expires = %d, want %d", saved.TokenExpiresAt, expires)
	}
	if saved.URL != devecocode.APIBase || saved.Protocol != "openai" || saved.AuthType != "oauth" {
		t.Fatalf("provider config = %#v", saved)
	}
	cred, err := store.Read(devecocode.StoreID)
	if err != nil || cred == nil {
		t.Fatalf("credential store read = %v, %v", cred, err)
	}
	if cred.AccessToken != "deveco-access" || cred.RefreshToken != jwt {
		t.Fatalf("stored credential = %#v", cred)
	}
	if cred.UserID != "user-1" || cred.Email != "Huawei User" {
		t.Fatalf("stored identity = %#v", cred)
	}
}

func TestWaitDevEcoOAuthSavesTheExchangedToken(t *testing.T) {
	oldWait, oldExchange, oldOutcome := devEcoWaitCallback, devEcoExchange, devEcoLoginOutcome
	t.Cleanup(func() {
		devEcoWaitCallback, devEcoExchange, devEcoLoginOutcome = oldWait, oldExchange, oldOutcome
	})
	devEcoWaitCallback = func(context.Context, *devecocode.Login) (devecocode.CallbackData, error) {
		return devecocode.CallbackData{TempToken: "temp-token", SiteID: "1"}, nil
	}
	devEcoExchange = func(context.Context, string) (devecocode.Token, error) {
		return devecocode.Token{
			AccessToken: "deveco-access", JWTToken: "header.payload.signature",
			ExpiresAt: 1_900_000_000,
		}, nil
	}
	devEcoLoginOutcome = func(*App) (string, error) { return "DevEco Code 登录成功", nil }

	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: devecocode.Name,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: devecocode.Name, URL: devecocode.APIBase, AuthType: "oauth",
			Protocol: "openai", Model: devecocode.DefaultModel,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	parent, finish, claim := app.beginOAuthFlow(time.Minute)
	app.oauthMu.Lock()
	gen := app.oauthGeneration
	app.devecoOwnedGen = gen
	app.devecoLogin = &devecoLoginFlow{
		ctx: parent, generation: gen, finish: finish, claim: claim,
		login: &devecocode.Login{},
	}
	app.oauthMu.Unlock()

	got, err := app.WaitDevEcoOAuth()
	if err != nil {
		t.Fatal(err)
	}
	if got != "DevEco Code 登录成功" {
		t.Fatalf("login toast = %q", got)
	}
	saved, ok := findProviderByName(app.GetMaclawLLMProviders().Providers, devecocode.Name)
	if !ok {
		t.Fatal("DevEco Code row missing after login")
	}
	if saved.Key != "deveco-access" || saved.RefreshToken != "header.payload.signature" {
		t.Fatalf("saved credential = key %q refresh %q", saved.Key, saved.RefreshToken)
	}
}

func TestCancelDevEcoOAuthDropsStoredFlow(t *testing.T) {
	app := &App{}
	ctx, cancel := context.WithCancel(context.Background())
	app.oauthGeneration = 1
	app.oauthCancel = cancel
	app.devecoOwnedGen = 1
	app.devecoLogin = &devecoLoginFlow{ctx: ctx, generation: 1, finish: cancel, login: &devecocode.Login{}}

	app.CancelDevEcoOAuth()

	if app.devecoLogin != nil {
		t.Error("devecoLogin not cleared")
	}
	if app.devecoOwnedGen != 0 {
		t.Errorf("devecoOwnedGen = %d, want 0", app.devecoOwnedGen)
	}
	if ctx.Err() == nil {
		t.Error("flow context not cancelled")
	}
}

func TestFetchProviderModelsDevEcoFallsBackToBuiltInCatalog(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	items, err := app.fetchProviderModels(devecocode.APIBase, "", "openai", "", devecocode.Name, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(devecocode.FallbackModelSpecs()) {
		t.Fatalf("fallback models = %#v", items)
	}
	if items[0].ID != devecocode.DefaultModel {
		t.Fatalf("first fallback model = %#v", items[0])
	}
	for _, item := range items {
		if item.ID == "Qwen2.5-VL-72B" {
			t.Fatalf("default-blacklisted model leaked into fallback: %#v", items)
		}
	}
}

func TestWaitDevEcoOAuthWithoutStartFails(t *testing.T) {
	app := &App{}
	if _, err := app.WaitDevEcoOAuth(); err == nil || !strings.Contains(err.Error(), "没有正在进行的 DevEco Code 登录") {
		t.Fatalf("WaitDevEcoOAuth err = %v", err)
	}
}
