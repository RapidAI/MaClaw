package guiapp

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

func TestSaveMiniMaxCodeLoginClearsTheCatalogCache(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	resetMiniMaxCatalogCacheForTest()
	t.Cleanup(resetMiniMaxCatalogCacheForTest)

	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_old", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	storeMiniMaxCatalogCache(minimaxcode.APIBaseCN, "mmoat_old", miniMaxCodeStaticModelItems(), time.Minute)
	if _, ok := loadMiniMaxCatalogCache(minimaxcode.APIBaseCN, "mmoat_old"); !ok {
		t.Fatal("catalog cache was not stored")
	}
	if err := app.saveMiniMaxCodeLogin(minimaxcode.CN(), minimaxcode.Token{
		AccessToken: "mmoat_new", ExpiresIn: 1800,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadMiniMaxCatalogCache(minimaxcode.APIBaseCN, "mmoat_old"); ok {
		t.Fatal("login kept the previous catalog cache")
	}
}

func TestSaveMiniMaxCodeLoginReplacesThePreviousGrant(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)

	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_old", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "mmort_old", TokenExpiresAt: time.Now().Add(time.Hour).Unix(),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Modify(minimaxcode.StoreIDCN, func(*oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type: "oauth", AccessToken: "mmoat_old", RefreshToken: "mmort_old",
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		}, nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := app.saveMiniMaxCodeLogin(minimaxcode.CN(), minimaxcode.Token{
		AccessToken: "mmoat_new", ExpiresIn: 1800,
	}); err != nil {
		t.Fatal(err)
	}

	data := app.GetMaclawLLMProviders()
	var saved corelib.MaclawLLMProvider
	found := false
	for _, provider := range data.Providers {
		if provider.Name == minimaxcode.NameCN && provider.Key == "mmoat_new" {
			saved = provider
			found = true
			break
		}
	}
	if !found || saved.RefreshToken != "" {
		t.Fatalf("config grant = %#v found=%v, want the new access token and no previous refresh token", saved, found)
	}
	if saved.TokenExpiresAt <= time.Now().Unix() {
		t.Fatalf("expiry = %d", saved.TokenExpiresAt)
	}
	stored, err := store.Read(minimaxcode.StoreIDCN)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.AccessToken != "mmoat_new" || stored.RefreshToken != "" {
		t.Fatalf("stored grant = %#v", stored)
	}
	if saved.OAuthIssuedAt == 0 || stored.IssuedAt != saved.OAuthIssuedAt {
		t.Fatalf("issued at config %d store %d", saved.OAuthIssuedAt, stored.IssuedAt)
	}

	if err := app.saveMiniMaxCodeLogin(minimaxcode.CN(), minimaxcode.Token{
		AccessToken: "mmoat_newer", RefreshToken: "mmort_newer", ExpiresIn: 1800,
	}); err != nil {
		t.Fatal(err)
	}
	data = app.GetMaclawLLMProviders()
	found = false
	for _, provider := range data.Providers {
		if provider.Name == minimaxcode.NameCN && provider.Key == "mmoat_newer" {
			saved = provider
			found = true
			break
		}
	}
	if !found || saved.RefreshToken != "mmort_newer" {
		t.Fatalf("rotated grant = %#v found=%v", saved, found)
	}
	stored, err = store.Read(minimaxcode.StoreIDCN)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.RefreshToken != "mmort_newer" || stored.AccessToken != "mmoat_newer" {
		t.Fatalf("stored rotation = %#v", stored)
	}
}

// A store write can fail after the provider record already holds the new
// login. The leftover row still has the previous refresh token. The next
// read has to keep the new grant and copy it back, instead of refreshing
// with the token the login just replaced.
func TestSaveMiniMaxCodeLoginReplacesAStaleStoreGrant(t *testing.T) {
	resetCloudMiniMaxTokenSyncForTest()
	t.Cleanup(resetCloudMiniMaxTokenSyncForTest)
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", "http://127.0.0.1:1")

	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: minimaxcode.NameCN,
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID: "provider-minimax", Name: minimaxcode.NameCN, URL: minimaxcode.APIBaseCN,
			Key: "mmoat_old", Model: minimaxcode.DefaultModel, Protocol: "anthropic", AuthType: "oauth",
			RefreshToken: "mmort_old", TokenExpiresAt: time.Now().Add(time.Hour).Unix(),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.saveMiniMaxCodeLogin(minimaxcode.CN(), minimaxcode.Token{
		AccessToken: "mmoat_new", ExpiresIn: 1800,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Modify(minimaxcode.StoreIDCN, func(*oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type: "oauth", AccessToken: "mmoat_old", RefreshToken: "mmort_old",
			ExpiresAt: time.Now().Add(time.Hour).Unix(), IssuedAt: 1,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}

	data := app.GetMaclawLLMProviders()
	var saved corelib.MaclawLLMProvider
	for _, provider := range data.Providers {
		if provider.Name == minimaxcode.NameCN {
			saved = provider
			break
		}
	}
	if saved.Key != "mmoat_new" || saved.RefreshToken != "" {
		t.Fatalf("visible grant = %#v, want the new login rather than the leftover store row", saved)
	}
	if got := app.resolveProviderKeyFromStore(saved); got != "mmoat_new" {
		t.Fatalf("runtime key = %q", got)
	}
	if err := app.ensureOAuthTokenForProvider(maclawLLMProviderIDForRead(saved)); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Read(minimaxcode.StoreIDCN)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.AccessToken != "mmoat_new" || stored.RefreshToken != "" {
		t.Fatalf("store after ensure = %#v, want the new grant and no previous refresh token", stored)
	}
}

func TestMiniMaxStoreGrantWinsWhenItIsNewerThanConfig(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	store := oauth.NewFileCredentialStore(filepath.Join(app.testHomeDir, "credentials.json"))
	app.credentialStore = store
	if err := store.Modify(minimaxcode.StoreIDCN, func(*oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type: "oauth", AccessToken: "mmoat_store", RefreshToken: "mmort_store",
			ExpiresAt: time.Now().Add(time.Hour).Unix(), IssuedAt: 2_000,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	config := corelib.MaclawLLMProvider{
		Name: minimaxcode.NameCN, AuthType: "oauth", URL: minimaxcode.APIBaseCN,
		Key: "mmoat_config", RefreshToken: "mmort_config", OAuthIssuedAt: 1_000,
		TokenExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	got := app.applyStoredOAuthCredential(config)
	if got.Key != "mmoat_store" || got.RefreshToken != "mmort_store" {
		t.Fatalf("apply = %#v, want the newer store grant", got)
	}
	if key := app.resolveProviderKeyFromStore(config); key != "mmoat_store" {
		t.Fatalf("runtime key = %q", key)
	}
}
