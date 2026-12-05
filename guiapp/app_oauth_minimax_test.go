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

// A login is the moment the row is known to be current: the row's saved
// catalog gains every model the service now offers, while the model the row
// runs keeps the lead and stays selectable.
func TestSaveMiniMaxCodeLoginRefreshesTheModelCatalog(t *testing.T) {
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
			Key: "mmoat_old", Model: "MiniMax-M2.7", Models: []string{"MiniMax-M2.7"},
			Protocol: "anthropic", AuthType: "oauth",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.saveMiniMaxCodeLogin(minimaxcode.CN(), minimaxcode.Token{
		AccessToken: "mmoat_new", ExpiresIn: 1800,
	}); err != nil {
		t.Fatal(err)
	}

	var saved corelib.MaclawLLMProvider
	found := false
	for _, provider := range app.GetMaclawLLMProviders().Providers {
		if provider.Name == minimaxcode.NameCN {
			saved = provider
			found = true
			break
		}
	}
	if !found {
		t.Fatal("MiniMax Code row missing after login")
	}
	if saved.Model != "MiniMax-M2.7" {
		t.Fatalf("selected model = %q, want the model the row already ran", saved.Model)
	}
	for _, id := range minimaxcode.Models() {
		if !containsStringFold(saved.Models, id) {
			t.Fatalf("models = %v, want the catalog id %q the service now offers", saved.Models, id)
		}
	}
	if !containsStringFold(saved.Models, "MiniMax-M2.7") {
		t.Fatalf("models = %v, want the retired id kept selectable", saved.Models)
	}
	// The model the row runs leads the picker, so the picker opens on the
	// selection instead of on an id the row never used.
	if len(saved.Models) == 0 || saved.Models[0] != "MiniMax-M2.7" {
		t.Fatalf("models = %v, want the model the row runs to lead the list", saved.Models)
	}
}

// The panel offers the row's saved list merged with the delivered preset,
// so a row that was saved with a retired roster still offers the models the
// service lists today. This is the shape a row saved before the catalog
// change carries.
func TestMiniMaxCodeProviderListCarriesTheCurrentCatalog(t *testing.T) {
	for _, profile := range []minimaxcode.Profile{minimaxcode.CN(), minimaxcode.Global()} {
		app := &App{testHomeDir: t.TempDir()}
		if err := app.SaveConfig(corelib.AppConfig{
			PetEnabled:               false,
			MaclawLLMCurrentProvider: profile.Name,
			MaclawLLMProviders: []corelib.MaclawLLMProvider{{
				ID: "provider-minimax", Name: profile.Name, URL: profile.APIBase,
				Key: "mmoat_old", Model: "MiniMax-M3",
				Models:   []string{"MiniMax-M2.7", "MiniMax-M2.7-highspeed", "MiniMax-M3"},
				Protocol: "anthropic", AuthType: "oauth",
			}},
		}); err != nil {
			t.Fatal(err)
		}
		var row corelib.MaclawLLMProvider
		found := false
		for _, provider := range app.GetMaclawLLMProviders().Providers {
			if provider.Name == profile.Name {
				row = provider
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s row missing", profile.Name)
		}
		for _, id := range minimaxcode.Models() {
			if !containsStringFold(row.Models, id) {
				t.Fatalf("%s models = %v, want the current catalog id %q", profile.Name, row.Models, id)
			}
		}
		if !containsStringFold(row.Models, "MiniMax-M2.7") {
			t.Fatalf("%s models = %v, want the retired id kept selectable", profile.Name, row.Models)
		}
		if row.Model != "MiniMax-M3" {
			t.Fatalf("%s model = %q, want the model the row already ran", profile.Name, row.Model)
		}
	}
}

// The snapshot declares how long it stays current. The client may keep it
// no longer than that, and never past the ceiling.
func TestMiniMaxCatalogTTLFollowsTheSnapshot(t *testing.T) {
	if got := miniMaxCatalogTTL(0); got != miniMaxCatalogOKTTL {
		t.Fatalf("ttl = %s, want the ceiling when the snapshot declares none", got)
	}
	if got := miniMaxCatalogTTL(2 * time.Minute); got != 2*time.Minute {
		t.Fatalf("ttl = %s, want the declared lifetime", got)
	}
	if got := miniMaxCatalogTTL(time.Hour); got != miniMaxCatalogOKTTL {
		t.Fatalf("ttl = %s, want the ceiling for a longer declaration", got)
	}
	if got := miniMaxCatalogTTL(time.Second); got != miniMaxCatalogMinTTL {
		t.Fatalf("ttl = %s, want the floor for a shorter declaration", got)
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
