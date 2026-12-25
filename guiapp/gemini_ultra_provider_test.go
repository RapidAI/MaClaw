package guiapp

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

func findGeminiUltraProvider(t *testing.T, app *App) corelib.MaclawLLMProvider {
	t.Helper()
	data := app.GetMaclawLLMProviders()
	for _, p := range data.Providers {
		if p.Name == googleaiultra.Name {
			return p
		}
	}
	t.Fatalf("gemini ultra provider missing from %#v", data.Providers)
	return corelib.MaclawLLMProvider{}
}

func TestGeminiUltraProviderMetadataAndNormalization(t *testing.T) {
	p := geminiUltraProvider()
	if p.Name != googleaiultra.Name || p.Protocol != googleaiultra.Protocol || p.AuthType != "oauth" {
		t.Fatalf("unexpected geminiUltraProvider defaults: %#v", p)
	}
	if credentialStoreProviderID(p) != googleaiultra.StoreID {
		t.Fatalf("expected store ID %q, got %q", googleaiultra.StoreID, credentialStoreProviderID(p))
	}
	if p.MaxOutputTokens != googleaiultra.MaxOutputTokens {
		t.Fatalf("expected MaxOutputTokens %d, got %d", googleaiultra.MaxOutputTokens, p.MaxOutputTokens)
	}
	if !p.SupportsVision || len(p.VisionModels) != len(googleaiultra.DefaultModels()) {
		t.Fatalf("expected every Ultra model to declare image input: %#v", p)
	}

	edited := p
	edited.Model = "gemini-4-carbon"
	edited.OAuthClientID = "user-client-id.apps.googleusercontent.com"
	edited.OAuthClientSecret = "user-secret"
	edited.URL = "https://stale.example.com"
	edited.Protocol = "openai"
	edited.SupportsVision = false
	edited.VisionModels = nil
	edited.VisionTestedModels = nil

	norm := normalizeGeminiUltraProvider(edited, p)
	if norm.URL != googleaiultra.APIBase || norm.Protocol != googleaiultra.Protocol || norm.AuthType != "oauth" {
		t.Fatalf("normalization failed to restore protocol/url: %#v", norm)
	}
	if norm.Model != "gemini-4-carbon" || norm.OAuthClientID != "user-client-id.apps.googleusercontent.com" || norm.OAuthClientSecret != "user-secret" {
		t.Fatalf("normalization dropped user fields: %#v", norm)
	}
	if len(norm.VisionModels) != len(googleaiultra.DefaultModels()) {
		t.Fatalf("normalization should seed default vision models: %#v", norm.VisionModels)
	}

	probed := edited
	probed.VisionModels = nil
	probed.VisionTestedModels = []string{"gemini-4-carbon"}
	if got := normalizeGeminiUltraProvider(probed, p); len(got.VisionModels) != 0 {
		t.Fatalf("a saved probe result must stay authoritative, got %#v", got.VisionModels)
	}
}

func TestGeminiUltraStartUsesBuiltinClient(t *testing.T) {
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("MACLAW_DATA_DIR", t.TempDir())

	prevOpen := geminiUltraOpenBrowser
	geminiUltraOpenBrowser = func(string) error { return nil }
	defer func() { geminiUltraOpenBrowser = prevOpen }()

	app := NewApp()
	info, err := app.StartGeminiUltraOAuth("", "")
	if err != nil {
		t.Fatalf("StartGeminiUltraOAuth with built-in client: %v", err)
	}
	defer app.CancelGeminiUltraOAuth()

	authURL, err := url.Parse(info.AuthURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	query := authURL.Query()
	if query.Get("client_id") != googleaiultra.DefaultClientID {
		t.Fatalf("expected built-in client_id, got %q", query.Get("client_id"))
	}
	if strings.Contains(info.AuthURL, googleaiultra.DefaultClientSecret) {
		t.Fatalf("auth URL must not carry the client secret")
	}
	if query.Get("scope") != googleaiultra.Scope {
		t.Fatalf("unexpected scope: %q", query.Get("scope"))
	}
	if query.Get("nonce") == "" || query.Get("state") == "" {
		t.Fatalf("auth URL missing state/nonce: %v", query)
	}
}

func TestGeminiUltraStartDoesNotPairProviderSecretWithOtherClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	prevOpen := geminiUltraOpenBrowser
	geminiUltraOpenBrowser = func(string) error { return nil }
	defer func() { geminiUltraOpenBrowser = prevOpen }()

	app := NewApp()
	p := geminiUltraProvider()
	p.OAuthClientID = "provider-client.apps.googleusercontent.com"
	p.OAuthClientSecret = "provider-secret"
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	info, err := app.StartGeminiUltraOAuth("other-client.apps.googleusercontent.com", "")
	if err != nil {
		t.Fatalf("StartGeminiUltraOAuth: %v", err)
	}
	defer app.CancelGeminiUltraOAuth()
	authURL, err := url.Parse(info.AuthURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	if got := authURL.Query().Get("client_id"); got != "other-client.apps.googleusercontent.com" {
		t.Fatalf("expected explicit client id, got %q", got)
	}
	app.oauthMu.Lock()
	flow := app.geminiUltraLogin
	app.oauthMu.Unlock()
	if flow == nil || flow.login == nil {
		t.Fatalf("missing active login flow")
	}
	if flow.login.ClientSecret != "" {
		t.Fatalf("another client's saved secret must not pair with the explicit id, got %q", flow.login.ClientSecret)
	}
}

func TestGeminiUltraStartIgnoresSecretWithoutClientID(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	prevOpen := geminiUltraOpenBrowser
	geminiUltraOpenBrowser = func(string) error { return nil }
	defer func() { geminiUltraOpenBrowser = prevOpen }()

	app := NewApp()
	info, err := app.StartGeminiUltraOAuth("", "orphan-secret")
	if err != nil {
		t.Fatalf("StartGeminiUltraOAuth: %v", err)
	}
	defer app.CancelGeminiUltraOAuth()
	authURL, err := url.Parse(info.AuthURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	if got := authURL.Query().Get("client_id"); got != googleaiultra.DefaultClientID {
		t.Fatalf("expected built-in client id, got %q", got)
	}
	app.oauthMu.Lock()
	flow := app.geminiUltraLogin
	app.oauthMu.Unlock()
	if flow == nil || flow.login == nil {
		t.Fatalf("missing active login flow")
	}
	if flow.login.ClientSecret != googleaiultra.DefaultClientSecret {
		t.Fatalf("orphan secret must not replace the built-in client secret")
	}
}

func TestGeminiUltraStartIgnoresSavedProviderClientWhenFieldsCleared(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	prevOpen := geminiUltraOpenBrowser
	geminiUltraOpenBrowser = func(string) error { return nil }
	defer func() { geminiUltraOpenBrowser = prevOpen }()

	app := NewApp()
	p := geminiUltraProvider()
	p.OAuthClientID = "saved-client.apps.googleusercontent.com"
	p.OAuthClientSecret = "saved-secret"
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	// The settings dialog passes its current fields; clearing them to blank
	// asks for the built-in client and must not fall back to the saved row.
	info, err := app.StartGeminiUltraOAuth("", "")
	if err != nil {
		t.Fatalf("StartGeminiUltraOAuth: %v", err)
	}
	defer app.CancelGeminiUltraOAuth()
	authURL, err := url.Parse(info.AuthURL)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	if got := authURL.Query().Get("client_id"); got != googleaiultra.DefaultClientID {
		t.Fatalf("cleared fields must use the built-in client, got %q", got)
	}
	app.oauthMu.Lock()
	flow := app.geminiUltraLogin
	app.oauthMu.Unlock()
	if flow == nil || flow.login == nil {
		t.Fatalf("missing active login flow")
	}
	if flow.login.ClientSecret != googleaiultra.DefaultClientSecret {
		t.Fatalf("built-in client secret not selected for blank fields")
	}
}

func TestGeminiUltraRefreshClientPrefersStoredLoginClient(t *testing.T) {
	provider := corelib.MaclawLLMProvider{
		OAuthClientID:     "provider-client.apps.googleusercontent.com",
		OAuthClientSecret: "provider-secret",
	}
	stored := &oauth.StoredCredential{
		ClientID:     "login-client.apps.googleusercontent.com",
		ClientSecret: "login-secret",
	}
	id, secret := geminiUltraRefreshClient(stored, provider)
	if id != "login-client.apps.googleusercontent.com" || secret != "login-secret" {
		t.Fatalf("stored login client must win: %q / %q", id, secret)
	}
	publicStored := &oauth.StoredCredential{ClientID: "public-client.apps.googleusercontent.com"}
	id, secret = geminiUltraRefreshClient(publicStored, provider)
	if id != "public-client.apps.googleusercontent.com" || secret != "" {
		t.Fatalf("stored public client must not borrow the provider secret: %q / %q", id, secret)
	}
	id, secret = geminiUltraRefreshClient(&oauth.StoredCredential{}, provider)
	if id != "provider-client.apps.googleusercontent.com" || secret != "provider-secret" {
		t.Fatalf("legacy store row should fall back to provider: %q / %q", id, secret)
	}
	id, secret = geminiUltraRefreshClient(nil, provider)
	if id != "provider-client.apps.googleusercontent.com" || secret != "provider-secret" {
		t.Fatalf("nil store should fall back to provider: %q / %q", id, secret)
	}
}

func TestGeminiUltraSavePersistsCredentialAndCustomClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	app := NewApp()
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(tmp, "credentials.json"))

	keyPEM, err := googleaiultra.GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	p := geminiUltraProvider()
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	if err := app.saveGeminiUltraLogin(&googleaiultra.TokenResult{
		AccessToken:  "at-ultra",
		RefreshToken: "rt-ultra",
		ExpiresIn:    3600,
		DPoPKeyPEM:   keyPEM,
		DPoPNonce:    "nonce-abc",
		ClientID:     "my-client.apps.googleusercontent.com",
		ClientSecret: "my-secret",
		Scope:        googleaiultra.Scope,
	}); err != nil {
		t.Fatalf("saveGeminiUltraLogin: %v", err)
	}

	stored, err := app.credentialStore.Read(googleaiultra.StoreID)
	if err != nil || stored == nil {
		t.Fatalf("credential store read failed: cred=%v err=%v", stored, err)
	}
	if stored.DPoPPrivateKey != keyPEM || stored.DPoPNonce != "nonce-abc" ||
		stored.ClientID != "my-client.apps.googleusercontent.com" || stored.ClientSecret != "my-secret" ||
		stored.Scopes != googleaiultra.Scope {
		t.Fatalf("unexpected stored cred: %#v", stored)
	}

	saved := findGeminiUltraProvider(t, app)
	if saved.Key != "at-ultra" || saved.OAuthClientID != "my-client.apps.googleusercontent.com" ||
		saved.OAuthClientSecret != "my-secret" {
		t.Fatalf("unexpected saved provider: %#v", saved)
	}
	if !saved.SupportsVision {
		t.Fatalf("saved provider lost its vision declaration: %#v", saved)
	}
}

func TestGeminiUltraSaveDoesNotPersistBuiltinClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	app := NewApp()
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(tmp, "credentials.json"))

	keyPEM, err := googleaiultra.GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	p := geminiUltraProvider()
	// Simulate an older build that froze the built-in pair into the row.
	p.OAuthClientID = googleaiultra.DefaultClientID
	p.OAuthClientSecret = googleaiultra.DefaultClientSecret
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	if err := app.saveGeminiUltraLogin(&googleaiultra.TokenResult{
		AccessToken:  "at-default",
		RefreshToken: "rt-default",
		ExpiresIn:    3600,
		DPoPKeyPEM:   keyPEM,
		ClientID:     googleaiultra.DefaultClientID,
		ClientSecret: googleaiultra.DefaultClientSecret,
		Scope:        googleaiultra.Scope,
	}); err != nil {
		t.Fatalf("saveGeminiUltraLogin: %v", err)
	}

	saved := findGeminiUltraProvider(t, app)
	if saved.OAuthClientID != "" || saved.OAuthClientSecret != "" {
		t.Fatalf("built-in client must not be persisted to the provider row: %#v", saved)
	}
	stored, err := app.credentialStore.Read(googleaiultra.StoreID)
	if err != nil || stored == nil {
		t.Fatalf("credential store read failed: cred=%v err=%v", stored, err)
	}
	if stored.ClientID != googleaiultra.DefaultClientID || stored.ClientSecret != googleaiultra.DefaultClientSecret {
		t.Fatalf("stored credential must keep the resolved client for refresh: %#v", stored)
	}
}

func TestGeminiUltraSaveDoesNotPersistEnvClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "env-client.apps.googleusercontent.com")
	t.Setenv(googleaiultra.EnvClientSecret, "env-secret")

	app := NewApp()
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(tmp, "credentials.json"))

	keyPEM, err := googleaiultra.GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	p := geminiUltraProvider()
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	if err := app.saveGeminiUltraLogin(&googleaiultra.TokenResult{
		AccessToken:  "at-env",
		RefreshToken: "rt-env",
		ExpiresIn:    3600,
		DPoPKeyPEM:   keyPEM,
		ClientID:     "env-client.apps.googleusercontent.com",
		ClientSecret: "env-secret",
		Scope:        googleaiultra.Scope,
	}); err != nil {
		t.Fatalf("saveGeminiUltraLogin: %v", err)
	}

	saved := findGeminiUltraProvider(t, app)
	if saved.OAuthClientID != "" || saved.OAuthClientSecret != "" {
		t.Fatalf("env client must not be frozen into the provider row: %#v", saved)
	}
	stored, err := app.credentialStore.Read(googleaiultra.StoreID)
	if err != nil || stored == nil {
		t.Fatalf("credential store read failed: cred=%v err=%v", stored, err)
	}
	if stored.ClientID != "env-client.apps.googleusercontent.com" || stored.ClientSecret != "env-secret" {
		t.Fatalf("stored credential must keep the resolved env client: %#v", stored)
	}
}

func TestGeminiUltraSaveKeepsExplicitSecretForEnvClientID(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "env-client.apps.googleusercontent.com")
	t.Setenv(googleaiultra.EnvClientSecret, "")

	if !geminiUltraClientFromEnv("env-client.apps.googleusercontent.com", "") {
		t.Fatalf("an env client id with no env secret must count as env-supplied when the secret is also empty")
	}
	if geminiUltraClientFromEnv("env-client.apps.googleusercontent.com", "typed-secret") {
		t.Fatalf("an explicit secret must not be classified as env-supplied")
	}

	app := NewApp()
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(tmp, "credentials.json"))

	keyPEM, err := googleaiultra.GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	p := geminiUltraProvider()
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	if err := app.saveGeminiUltraLogin(&googleaiultra.TokenResult{
		AccessToken:  "at-env-secret",
		RefreshToken: "rt-env-secret",
		ExpiresIn:    3600,
		DPoPKeyPEM:   keyPEM,
		ClientID:     "env-client.apps.googleusercontent.com",
		ClientSecret: "typed-secret",
		Scope:        googleaiultra.Scope,
	}); err != nil {
		t.Fatalf("saveGeminiUltraLogin: %v", err)
	}

	saved := findGeminiUltraProvider(t, app)
	if saved.OAuthClientID != "env-client.apps.googleusercontent.com" || saved.OAuthClientSecret != "typed-secret" {
		t.Fatalf("the explicit secret must be persisted with the env client id: %#v", saved)
	}
}

func TestGeminiUltraSaveEnvClientClearsStaleProviderClient(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("MACLAW_DATA_DIR", tmp)
	t.Setenv(googleaiultra.EnvClientID, "env-client.apps.googleusercontent.com")
	t.Setenv(googleaiultra.EnvClientSecret, "env-secret")

	app := NewApp()
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(tmp, "credentials.json"))

	keyPEM, err := googleaiultra.GenerateDPoPKey()
	if err != nil {
		t.Fatalf("GenerateDPoPKey: %v", err)
	}
	p := geminiUltraProvider()
	// An earlier login persisted a custom client into the row. Logging in
	// again from blank fields with the env client must not leave that custom
	// pair behind, or the dialog would show it and reuse it next time.
	p.OAuthClientID = "stale-client.apps.googleusercontent.com"
	p.OAuthClientSecret = "stale-secret"
	if err := app.SaveMaclawLLMProviders([]corelib.MaclawLLMProvider{p}, p.Name); err != nil {
		t.Fatalf("SaveMaclawLLMProviders: %v", err)
	}
	if err := app.saveGeminiUltraLogin(&googleaiultra.TokenResult{
		AccessToken:  "at-env-2",
		RefreshToken: "rt-env-2",
		ExpiresIn:    3600,
		DPoPKeyPEM:   keyPEM,
		ClientID:     "env-client.apps.googleusercontent.com",
		ClientSecret: "env-secret",
		Scope:        googleaiultra.Scope,
	}); err != nil {
		t.Fatalf("saveGeminiUltraLogin: %v", err)
	}

	saved := findGeminiUltraProvider(t, app)
	if saved.OAuthClientID != "" || saved.OAuthClientSecret != "" {
		t.Fatalf("env login must clear the stale custom client: %#v", saved)
	}
	stored, err := app.credentialStore.Read(googleaiultra.StoreID)
	if err != nil || stored == nil {
		t.Fatalf("credential store read failed: cred=%v err=%v", stored, err)
	}
	if stored.ClientID != "env-client.apps.googleusercontent.com" || stored.ClientSecret != "env-secret" {
		t.Fatalf("stored credential must keep the resolved env client: %#v", stored)
	}
}
