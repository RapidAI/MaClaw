package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// newDesktopBotOAuthTestApp builds an App whose config carries one OAuth
// managed login (xAI-Grok, grant materialized in the credential store) and one
// plain API-key provider, the shape the MBot model dialog saves from.
func newDesktopBotOAuthTestApp(t *testing.T) *App {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	store := oauth.NewFileCredentialStore(filepath.Join(tmpHome, "credentials.json"))
	if err := store.Modify("xai-grok", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "fresh-access",
			RefreshToken: "fresh-refresh",
			ExpiresAt:    1730003600,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	app := &App{testHomeDir: tmpHome, credentialStore: store}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "stale-access", Model: "grok-4.7", AuthType: "oauth", RefreshToken: "stale-refresh", TokenExpiresAt: 1730000000},
			{Name: "DeepSeek", URL: "https://api.deepseek.com/v1", Key: "sk-ds", Model: "deepseek-chat"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestHydrateDesktopBotLLMOAuthFillsOnlyManagedRoles(t *testing.T) {
	app := newDesktopBotOAuthTestApp(t)
	in := DesktopBotLLMInput{
		Mode: "custom",
		Roles: &DesktopBotLLMRolesInput{
			Foreground:  DesktopBotLLMRoleInput{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "whatever-the-frontend-had", Model: "grok-4.7", Protocol: "openai", WireAPI: "responses"},
			Background:  DesktopBotLLMRoleInput{Official: true, Model: "auto"},
			ComputerUse: DesktopBotLLMRoleInput{Name: "DeepSeek", URL: "https://api.deepseek.com/v1", Key: "sk-ds", Model: "deepseek-chat"},
			Grounder:    DesktopBotLLMRoleInput{Unused: true},
		},
	}
	out := app.hydrateDesktopBotLLMOAuth(in)
	fg := out.Roles.Foreground
	if fg.AuthType != "oauth" || fg.RefreshToken != "fresh-refresh" || fg.TokenExpiresAt != 1730003600 {
		t.Fatalf("oauth grant not hydrated: %+v", fg)
	}
	// The rotated access token rides as the key; the frontend's stale copy
	// must not win.
	if fg.Key != "fresh-access" {
		t.Fatalf("foreground key = %q, want the store's fresh token", fg.Key)
	}
	bg := out.Roles.Background
	if bg.AuthType != "" || bg.RefreshToken != "" {
		t.Fatalf("official role carried an oauth grant: %+v", bg)
	}
	cu := out.Roles.ComputerUse
	if cu.AuthType != "" || cu.RefreshToken != "" || cu.Key != "sk-ds" {
		t.Fatalf("api-key role was touched: %+v", cu)
	}
	if out.Roles.Grounder.RefreshToken != "" {
		t.Fatalf("unused grounder carried a grant: %+v", out.Roles.Grounder)
	}
}

// TestSyncDesktopBotOAuthTokensRepushesRotatedGrant runs the delivery loop
// against a fake hub: the first run re-saves the bot model settings with the
// store's fresh grant, the second run is a no-op (dedupe ledger).
func TestSyncDesktopBotOAuthTokensRepushesRotatedGrant(t *testing.T) {
	app := newDesktopBotOAuthTestApp(t)
	resetDesktopBotOAuthSyncForTest()
	defer func() { desktopBotExchangeOverride = nil }()

	var puts []DesktopBotLLMInput
	desktopBotExchangeOverride = func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		switch {
		case method == http.MethodGet && path == "/api/v1/bots/llm":
			view := DesktopBotLLM{
				Mode: "custom",
				Roles: &DesktopBotLLMRoles{
					Foreground: DesktopBotLLMRole{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Model: "grok-4.7", Protocol: "openai", WireAPI: "responses", KeySet: true},
					Background: DesktopBotLLMRole{Official: true, Model: "auto"},
				},
				Choice: "custom",
			}
			raw, err := json.Marshal(view)
			if err != nil {
				return 0, err
			}
			if err := json.Unmarshal(raw, dest); err != nil {
				return 0, err
			}
			return http.StatusOK, nil
		case method == http.MethodPut && path == "/api/v1/bots/llm":
			in, ok := body.(DesktopBotLLMInput)
			if !ok {
				return 0, errors.New("unexpected put body type")
			}
			puts = append(puts, in)
			raw, err := json.Marshal(in)
			if err != nil {
				return 0, err
			}
			if err := json.Unmarshal(raw, dest); err != nil {
				return 0, err
			}
			return http.StatusOK, nil
		default:
			return http.StatusNotFound, errors.New("unexpected call " + method + " " + path)
		}
	}

	app.syncDesktopBotOAuthTokens()
	if len(puts) != 1 {
		t.Fatalf("rotated grant did not re-push, puts = %d", len(puts))
	}
	saved := puts[0]
	if saved.Roles == nil || saved.Roles.Foreground.AuthType != "oauth" ||
		saved.Roles.Foreground.RefreshToken != "fresh-refresh" ||
		saved.Roles.Foreground.TokenExpiresAt != 1730003600 ||
		saved.Roles.Foreground.Key != "fresh-access" {
		t.Fatalf("re-pushed foreground = %+v", saved.Roles.Foreground)
	}
	// The official background role must not grow a grant, and the save stays
	// in custom mode.
	if saved.Mode != "custom" || saved.Roles.Background.AuthType != "" {
		t.Fatalf("re-pushed save = %+v", saved)
	}

	app.syncDesktopBotOAuthTokens()
	if len(puts) != 1 {
		t.Fatalf("unchanged grant pushed again, puts = %d", len(puts))
	}

	// A rotated refresh token on the desktop changes the signature and must
	// push again.
	if err := app.credentialStore.Modify("xai-grok", func(old *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		next := *old
		next.RefreshToken = "rotated-refresh"
		next.AccessToken = "rotated-access"
		return &next, nil
	}); err != nil {
		t.Fatal(err)
	}
	app.syncDesktopBotOAuthTokens()
	if len(puts) != 2 {
		t.Fatalf("rotated refresh token did not re-push, puts = %d", len(puts))
	}
	if !strings.Contains(puts[1].Roles.Foreground.RefreshToken, "rotated") {
		t.Fatalf("second push carried = %+v", puts[1].Roles.Foreground)
	}
}

func TestSyncDesktopBotOAuthTokensHandlesStoreOnlyRefreshAndLocalRoles(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	store := oauth.NewFileCredentialStore(filepath.Join(tmpHome, "credentials.json"))
	if err := store.Modify("xai-grok", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return &oauth.StoredCredential{
			Type:         "oauth",
			AccessToken:  "store-access",
			RefreshToken: "store-refresh",
			ExpiresAt:    1730009999,
		}, nil
	}); err != nil {
		t.Fatal(err)
	}
	app := &App{testHomeDir: tmpHome, credentialStore: store}
	// Config row has NO refresh token — it lives only in credentials.json.
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{
			{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "stale-access", Model: "grok-4.7", AuthType: "oauth"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	resetDesktopBotOAuthSyncForTest()
	defer func() { desktopBotExchangeOverride = nil }()

	var puts []DesktopBotLLMInput
	desktopBotExchangeOverride = func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		switch {
		case method == http.MethodGet && path == "/api/v1/bots/llm":
			view := DesktopBotLLM{
				Mode: "default",
				LocalRoles: &DesktopBotLLMRoles{
					Foreground:  DesktopBotLLMRole{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Model: "grok-4.7", Protocol: "openai", KeySet: true},
					Background:  DesktopBotLLMRole{Official: true, Model: "auto"},
					ComputerUse: DesktopBotLLMRole{Official: true, Model: "auto"},
					Grounder:    DesktopBotLLMRole{Official: true, Model: "auto"},
				},
				Choice: "default",
			}
			raw, err := json.Marshal(view)
			if err != nil {
				return 0, err
			}
			if err := json.Unmarshal(raw, dest); err != nil {
				return 0, err
			}
			return http.StatusOK, nil
		case method == http.MethodPut && path == "/api/v1/bots/llm":
			in, ok := body.(DesktopBotLLMInput)
			if !ok {
				return 0, errors.New("unexpected put body type")
			}
			puts = append(puts, in)
			raw, err := json.Marshal(in)
			if err != nil {
				return 0, err
			}
			if err := json.Unmarshal(raw, dest); err != nil {
				return 0, err
			}
			return http.StatusOK, nil
		default:
			return http.StatusNotFound, errors.New("unexpected call " + method + " " + path)
		}
	}

	app.syncDesktopBotOAuthTokens()
	if len(puts) != 1 {
		t.Fatalf("expected 1 push for store-only refresh + local_roles, got %d", len(puts))
	}
	if puts[0].Mode != "default" || puts[0].LocalRoles == nil {
		t.Fatalf("unexpected push payload: %+v", puts[0])
	}
	fg := puts[0].LocalRoles.Foreground
	if fg.AuthType != "oauth" || fg.Key != "store-access" || fg.RefreshToken != "store-refresh" || fg.TokenExpiresAt != 1730009999 {
		t.Fatalf("local_roles foreground = %+v", fg)
	}
}
