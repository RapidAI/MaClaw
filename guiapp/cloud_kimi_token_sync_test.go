package guiapp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// stubCloudKimiDelivery replaces the Hub-facing calls the sync loop makes and
// returns the recorded pushes. The returned restore func must be deferred.
func stubCloudKimiDelivery(t *testing.T, rows []CloudAgentRow) (*[]cloudKimiDelivery, func()) {
	t.Helper()
	originalList, originalPush := cloudKimiListAgents, cloudKimiPushToken
	pushes := &[]cloudKimiDelivery{}
	cloudKimiListAgents = func(*App) (CloudAgentList, error) {
		return CloudAgentList{Instances: rows}, nil
	}
	cloudKimiPushToken = func(_ *App, id string, in CloudLLMTokenSet) error {
		*pushes = append(*pushes, cloudKimiDelivery{ID: id, Token: in})
		return nil
	}
	return pushes, func() {
		cloudKimiListAgents, cloudKimiPushToken = originalList, originalPush
	}
}

type cloudKimiDelivery struct {
	ID    string
	Token CloudLLMTokenSet
}

func cloudKimiTestProvider(key, refresh string, expiresAt int64) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		ID: "provider-kimi", Name: "Kimi Code", URL: "https://api.kimi.com/coding/v1",
		Key: key, Model: "kimi-for-coding", Protocol: "openai", AuthType: "oauth",
		RefreshToken: refresh, TokenExpiresAt: expiresAt,
	}
}

func TestCloudKimiRefreshBackoff(t *testing.T) {
	resetCloudKimiTokenSyncForTest()
	t.Cleanup(resetCloudKimiTokenSyncForTest)
	if cloudKimiRefreshBackedOff() {
		t.Fatal("fresh state must not be backed off")
	}
	noteCloudKimiRefreshResult(errors.New("dead login"))
	if !cloudKimiRefreshBackedOff() {
		t.Fatal("refresh failure must set the backoff")
	}
	noteCloudKimiRefreshResult(nil)
	if cloudKimiRefreshBackedOff() {
		t.Fatal("refresh success must clear the backoff")
	}
}

func TestFindKimiCodeProviderPrefersUsableLogin(t *testing.T) {
	providers := []corelib.MaclawLLMProvider{
		// An empty preset row must not shadow the real login.
		{Name: "Kimi Code", URL: "https://api.kimi.com/coding/v1", AuthType: "oauth"},
		// A custom row pointed at the coding API is a managed login too.
		{Name: "My Kimi", URL: "https://api.kimi.com/coding/v1", AuthType: "oauth", RefreshToken: "refresh-x"},
		{Name: "My Relay", URL: "https://relay.example/v1", AuthType: "oauth", RefreshToken: "other"},
	}
	provider, ok := findKimiCodeProvider(providers)
	if !ok || provider.Name != "My Kimi" || provider.RefreshToken != "refresh-x" {
		t.Fatalf("provider = %#v ok=%v", provider, ok)
	}
	// An API-key row on the same endpoint is not a managed login.
	if _, ok := findKimiCodeProvider([]corelib.MaclawLLMProvider{{
		Name: "Kimi", URL: "https://api.kimi.com/coding/v1", AuthType: "apikey",
	}}); ok {
		t.Fatal("API-key Kimi row must not be treated as a managed login")
	}
}

func TestCloudKimiTokenSyncSkipsHubWhenThereIsNoLogin(t *testing.T) {
	resetCloudKimiTokenSyncForTest()
	t.Cleanup(resetCloudKimiTokenSyncForTest)
	hits := 0
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer hub.Close()
	listed := 0
	originalList := cloudKimiListAgents
	cloudKimiListAgents = func(*App) (CloudAgentList, error) {
		listed++
		return CloudAgentList{}, nil
	}
	t.Cleanup(func() { cloudKimiListAgents = originalList })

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
	app.syncCloudKimiToken()
	if listed != 0 || hits != 0 {
		t.Fatalf("listed=%d hubHits=%d, want no Hub call without a Kimi login", listed, hits)
	}
}

func TestCloudKimiTokenSyncDeliversCurrentPair(t *testing.T) {
	resetCloudKimiTokenSyncForTest()
	t.Cleanup(resetCloudKimiTokenSyncForTest)
	expires := time.Now().Add(10 * time.Minute).Unix()
	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: "Kimi Code",
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{cloudKimiTestProvider("token-1", "refresh-1", expires)},
	}); err != nil {
		t.Fatal(err)
	}
	pushes, restore := stubCloudKimiDelivery(t, []CloudAgentRow{
		{ID: "cag-1", LLMMode: "custom", LLMLabel: "Kimi Code"},
		{ID: "cag-official", LLMMode: "official", LLMLabel: "Kimi Code"},
		{ID: "cag-other", LLMMode: "custom", LLMLabel: "Other"},
	})
	defer restore()

	app.syncCloudKimiToken()
	if len(*pushes) != 1 || (*pushes)[0].ID != "cag-1" {
		t.Fatalf("pushes = %#v, want only the custom Kimi instance", *pushes)
	}
	token := (*pushes)[0].Token
	if token.Key != "token-1" || token.RefreshToken != "refresh-1" || token.TokenExpiresAt != expires {
		t.Fatalf("delivered token = %#v", token)
	}

	// The same pair is not delivered twice.
	app.syncCloudKimiToken()
	if len(*pushes) != 1 {
		t.Fatalf("pushes after second sync = %#v, want dedupe", *pushes)
	}

	// A rotated local pair is delivered on the next pass. The refresh path
	// persists through saveMaclawLLMProviders, not the full settings save
	// (which deliberately restores backend-owned credentials from disk).
	data := app.GetMaclawLLMProviders()
	if err := app.SaveMaclawLLMProviders(
		[]corelib.MaclawLLMProvider{cloudKimiTestProvider("token-2", "refresh-2", expires+900)},
		data.Current,
	); err != nil {
		t.Fatal(err)
	}
	app.syncCloudKimiToken()
	if len(*pushes) != 2 || (*pushes)[1].Token.Key != "token-2" || (*pushes)[1].Token.RefreshToken != "refresh-2" {
		t.Fatalf("pushes after rotation = %#v", *pushes)
	}
}

func TestCloudKimiTokenSyncRefreshesExpiredLogin(t *testing.T) {
	resetCloudKimiTokenSyncForTest()
	t.Cleanup(resetCloudKimiTokenSyncForTest)
	t.Setenv("KIMI_CODE_DEVICE_ID_FILE", t.TempDir()+"/device-id")
	calls := 0
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh-token","refresh_token":"rotated-refresh","expires_in":900}`))
	}))
	defer auth.Close()
	t.Setenv("KIMI_CODE_OAUTH_HOST", auth.URL)

	app := &App{testHomeDir: t.TempDir()}
	if err := app.SaveConfig(corelib.AppConfig{
		PetEnabled:               false,
		MaclawLLMCurrentProvider: "Kimi Code",
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			cloudKimiTestProvider("old-token", "refresh-1", time.Now().Add(-time.Minute).Unix()),
		},
	}); err != nil {
		t.Fatal(err)
	}
	pushes, restore := stubCloudKimiDelivery(t, []CloudAgentRow{
		{ID: "cag-1", LLMMode: "custom", LLMLabel: "Kimi Code"},
	})
	defer restore()

	app.syncCloudKimiToken()
	if calls != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls)
	}
	if len(*pushes) != 1 {
		t.Fatalf("pushes = %#v", *pushes)
	}
	if token := (*pushes)[0].Token; token.Key != "fresh-token" || token.RefreshToken != "rotated-refresh" {
		t.Fatalf("delivered token = %#v", token)
	}
	// The rotated pair is persisted locally so the next local request uses it.
	data := app.GetMaclawLLMProviders()
	provider, ok := findKimiCodeProvider(data.Providers)
	if !ok {
		t.Fatal("Kimi Code provider missing after refresh")
	}
	if provider.Key != "fresh-token" || provider.RefreshToken != "rotated-refresh" {
		t.Fatalf("persisted pair = %q/%q", provider.Key, provider.RefreshToken)
	}
	if provider.TokenExpiresAt <= time.Now().Unix() {
		t.Fatalf("persisted expiry = %d, want a future deadline", provider.TokenExpiresAt)
	}
}
