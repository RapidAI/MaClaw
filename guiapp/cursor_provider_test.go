package guiapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/cursorcode"
)

func TestCursorProviderIsTheAccountLogin(t *testing.T) {
	provider, ok := findProviderByName(defaultMaclawLLMProviders(), cursorcode.Name)
	if !ok {
		t.Fatal("providers missing Cursor")
	}
	if provider.AuthType != "oauth" || provider.URL != cursorcode.APIBase || provider.Model != cursorcode.DefaultModel || provider.Protocol != cursorcode.Protocol {
		t.Fatalf("Cursor = %#v", provider)
	}
	if credentialStoreProviderID(provider) != cursorcode.StoreID {
		t.Fatalf("store id = %q", credentialStoreProviderID(provider))
	}

	normalized := normalizeMaclawLLMProviders([]corelib.MaclawLLMProvider{{
		Name:      cursorcode.Name,
		URL:       "https://evil.example/v1",
		AuthType:  "api_key",
		AgentType: "claude code 2.0",
		WireAPI:   "responses",
	}})
	if len(normalized) != 1 {
		t.Fatalf("normalized = %#v", normalized)
	}
	got := normalized[0]
	if got.AuthType != "oauth" || got.URL != cursorcode.APIBase || got.Model != cursorcode.DefaultModel || got.Protocol != cursorcode.Protocol {
		t.Fatalf("normalized = %#v", got)
	}
	if got.AgentType != "" || got.WireAPI != "" {
		t.Fatalf("identity leaked: %#v", got)
	}
	if len(got.Models) != 1 || got.Models[0] != cursorcode.DefaultModel {
		t.Fatalf("models = %#v", got.Models)
	}
}

func TestWaitCursorOAuthReportsTheLoginWithoutACapabilityProbe(t *testing.T) {
	previous := pollCursorLogin
	pollCursorLogin = func(context.Context, *cursorcode.Login) (cursorcode.Token, error) {
		return cursorcode.Token{AccessToken: "cursor-access", RefreshToken: "cursor-refresh", ExpiresAt: 1_900_000_000}, nil
	}
	t.Cleanup(func() { pollCursorLogin = previous })

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: cursorcode.Name,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: cursorcode.Name, URL: cursorcode.APIBase, AuthType: "oauth",
			Protocol: cursorcode.Protocol, Model: cursorcode.DefaultModel,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	parent, finish, claim := app.beginOAuthFlow(time.Minute)
	app.oauthMu.Lock()
	gen := app.oauthGeneration
	app.cursorOwnedGen = gen
	app.cursorLogin = &cursorLoginFlow{
		ctx: parent, generation: gen, finish: finish, claim: claim,
		login: &cursorcode.Login{UUID: "u", Verifier: "v"},
	}
	app.oauthMu.Unlock()

	got, err := app.WaitCursorOAuth()
	if err != nil {
		t.Fatal(err)
	}
	if got != "Cursor 登录成功" || strings.Contains(got, "检测失败") {
		t.Fatalf("login toast = %q", got)
	}
	saved, ok := findProviderByName(app.GetMaclawLLMProviders().Providers, cursorcode.Name)
	if !ok {
		t.Fatal("Cursor row missing after login")
	}
	if saved.ConnectionTestPassed {
		t.Fatal("login marked the chat probe as passed")
	}
	if saved.OAuthAccessToken != "cursor-access" || saved.Key != "cursor-access" {
		t.Fatalf("token = key %q oauth %q", saved.Key, saved.OAuthAccessToken)
	}
}
