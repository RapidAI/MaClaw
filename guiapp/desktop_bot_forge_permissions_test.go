package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// botForgeSecretToken is the fake credential the tests store. It must never
// show up in a failure message, so no assertion prints it.
const botForgeSecretToken = "gho_test_secret_value"

// botForgeTestApp returns an App with a private credential store and a fake
// Hub exchange that only answers the forge-permissions routes.
func botForgeTestApp(t *testing.T, fn func(method, path string, body any, dest any) (int, error)) *App {
	t.Helper()
	prev := desktopBotExchangeOverride
	t.Cleanup(func() { desktopBotExchangeOverride = prev })
	desktopBotExchangeOverride = func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		return fn(method, path, body, dest)
	}
	app := &App{}
	app.credentialStore = oauth.NewFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	return app
}

// botForgeSeed stores one credential in the app's credential store.
func botForgeSeed(t *testing.T, app *App, providerID string, cred *oauth.StoredCredential) {
	t.Helper()
	if err := app.credentialStore.Modify(providerID, func(*oauth.StoredCredential) (*oauth.StoredCredential, error) {
		return cred, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// botForgeAnswer fills the destination the way a real Hub reply does.
func botForgeAnswer(t *testing.T, dest any, view botforge.View) {
	t.Helper()
	if dest == nil {
		return
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		t.Fatal(err)
	}
}

// The list merges what this desktop has connected with what the Hub already
// granted to the team: a service without a local account is still listed so
// the person can see why the switch cannot be turned on.
func TestBotForgePermissionListMergesLocalCredentialsWithHubGrants(t *testing.T) {
	app := botForgeTestApp(t, func(method, path string, _ any, dest any) (int, error) {
		if method != http.MethodGet || path != "/api/v1/forge-permissions" {
			return http.StatusNotFound, fmt.Errorf("unexpected request %s %s", method, path)
		}
		botForgeAnswer(t, dest, botforge.View{Items: []botforge.Grant{{
			Service:   botforge.GitHub,
			Host:      "https://github.com",
			Login:     "znsoftm",
			Granted:   true,
			UpdatedAt: "2026-12-10T02:00:00Z",
		}}})
		return http.StatusOK, nil
	})
	botForgeSeed(t, app, oauth.GitHubAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoftm", DisplayName: "ZN Soft",
	})

	rows, err := app.BotForgePermissionList()
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want one per forge service", len(rows))
	}
	// Sorted by display name: GitHub before GitLab.
	if rows[0]["service"] != botforge.GitHub || rows[1]["service"] != botforge.GitLab {
		t.Fatalf("service order = %v, %v", rows[0]["service"], rows[1]["service"])
	}
	gh := rows[0]
	if connected, _ := gh["connected"].(bool); !connected {
		t.Fatal("the connected GitHub account must be reported as connected")
	}
	if granted, _ := gh["granted"].(bool); !granted {
		t.Fatal("the Hub grant must be reported as granted")
	}
	if gh["login"] != "znsoftm" {
		t.Fatalf("login = %v", gh["login"])
	}
	if gh["host"] != "https://github.com" {
		t.Fatalf("host = %v", gh["host"])
	}
	if gh["updated_at"] != "2026-12-10T02:00:00Z" {
		t.Fatalf("updated_at = %v", gh["updated_at"])
	}
	gl := rows[1]
	if connected, _ := gl["connected"].(bool); connected {
		t.Fatal("GitLab is not connected on this desktop")
	}
	if granted, _ := gl["granted"].(bool); granted {
		t.Fatal("GitLab has no Hub grant")
	}
	if gl["host"] != oauth.GitLabDefaultOrigin {
		t.Fatalf("host = %v, want the default GitLab origin", gl["host"])
	}
}

// Granting hands the already saved credential to the Hub once, so no bot has
// to log in again.
func TestSetBotForgePermissionSendsSyncRequestToHub(t *testing.T) {
	var putPath string
	var putBody botforge.SyncRequest
	granted := false
	app := botForgeTestApp(t, func(method, path string, body any, dest any) (int, error) {
		switch {
		case method == http.MethodPut:
			sync, ok := body.(botforge.SyncRequest)
			if !ok {
				return http.StatusBadRequest, fmt.Errorf("PUT body is %T, want botforge.SyncRequest", body)
			}
			putPath, putBody = path, sync
			granted = true
			botForgeAnswer(t, dest, botforge.View{Items: []botforge.Grant{{
				Service: botforge.GitHub, Host: "https://github.com", Login: "znsoftm", Granted: true,
			}}})
			return http.StatusOK, nil
		case method == http.MethodGet && path == "/api/v1/forge-permissions":
			items := []botforge.Grant{}
			if granted {
				items = append(items, botforge.Grant{Service: botforge.GitHub, Host: "https://github.com", Login: "znsoftm", Granted: true})
			}
			botForgeAnswer(t, dest, botforge.View{Items: items})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request %s %s", method, path)
	})
	botForgeSeed(t, app, oauth.GitHubAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoftm", Scopes: "read:user, repo",
	})

	rows, err := app.SetBotForgePermission(botforge.GitHub, true, "*")
	if err != nil {
		t.Fatalf("grant failed: %v", err)
	}
	if putPath != "/api/v1/forge-permissions/github" {
		t.Fatalf("PUT path = %v", putPath)
	}
	if putBody.Service != botforge.GitHub || putBody.Host != "https://github.com" || putBody.Login != "znsoftm" {
		t.Fatalf("sync request = %+v", putBody)
	}
	if putBody.Token != botForgeSecretToken {
		t.Fatal("the sync request must carry the stored credential")
	}
	if putBody.GitLabBearer {
		t.Fatal("a GitHub credential is not a GitLab bearer token")
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want the refreshed list", len(rows))
	}
	if isGranted, _ := rows[0]["granted"].(bool); !isGranted {
		t.Fatal("the refreshed list must show the grant")
	}
}

// Revoking is a delete on the same path and never sends a credential.
func TestSetBotForgePermissionRevokesWithDelete(t *testing.T) {
	var deleted string
	var putSeen bool
	app := botForgeTestApp(t, func(method, path string, _ any, dest any) (int, error) {
		switch {
		case method == http.MethodDelete:
			deleted = path
			return http.StatusOK, nil
		case method == http.MethodPut:
			putSeen = true
			return http.StatusOK, nil
		case method == http.MethodGet:
			botForgeAnswer(t, dest, botforge.View{})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request %s %s", method, path)
	})

	if _, err := app.SetBotForgePermission(botforge.GitLab, false, ""); err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	if deleted != "/api/v1/forge-permissions/gitlab" {
		t.Fatalf("DELETE path = %v", deleted)
	}
	if putSeen {
		t.Fatal("revoking must not send a credential to the Hub")
	}
}

// A service without a local account cannot be granted: the person has to
// connect it first.
func TestSetBotForgePermissionRefusesWithoutLocalCredential(t *testing.T) {
	var putSeen bool
	app := botForgeTestApp(t, func(method, path string, _ any, dest any) (int, error) {
		if method == http.MethodPut {
			putSeen = true
			return http.StatusOK, nil
		}
		botForgeAnswer(t, dest, botforge.View{})
		return http.StatusOK, nil
	})
	botForgeSeed(t, app, oauth.GitLabAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoft2", BaseURL: oauth.GitLabDefaultOrigin,
	})

	_, err := app.SetBotForgePermission(botforge.GitHub, true, "*")
	if err == nil {
		t.Fatal("granting a service that is not connected must fail")
	}
	if putSeen {
		t.Fatal("no credential may be sent when the account is not connected")
	}
	if !strings.Contains(err.Error(), "还没有连接") || !strings.Contains(err.Error(), "GitHub") {
		t.Fatalf("error = %q, want a Chinese hint naming the service", err.Error())
	}
	if strings.Contains(err.Error(), botForgeSecretToken) {
		t.Fatal("the error message must not contain a credential")
	}
}

// GitLab hands over its own origin, and a personal access token is never a
// bearer token.
func TestSetBotForgePermissionKeepsTheGitLabOriginAndRefusesBearer(t *testing.T) {
	var putBody botforge.SyncRequest
	app := botForgeTestApp(t, func(method, path string, body any, dest any) (int, error) {
		switch {
		case method == http.MethodPut:
			sync, ok := body.(botforge.SyncRequest)
			if !ok {
				return http.StatusBadRequest, fmt.Errorf("PUT body is %T, want botforge.SyncRequest", body)
			}
			putBody = sync
			botForgeAnswer(t, dest, botforge.View{})
			return http.StatusOK, nil
		case method == http.MethodGet:
			botForgeAnswer(t, dest, botforge.View{})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request %s %s", method, path)
	})
	botForgeSeed(t, app, oauth.GitLabAccountProviderID, &oauth.StoredCredential{
		Type: "token", AccessToken: botForgeSecretToken, Login: "znsoft2", BaseURL: "https://gitlab.example.com",
	})

	if _, err := app.SetBotForgePermission(botforge.GitLab, true, "*"); err != nil {
		t.Fatalf("grant failed: %v", err)
	}
	if putBody.Host != "https://gitlab.example.com" {
		t.Fatalf("host = %v, want the connected instance origin", putBody.Host)
	}
	if putBody.GitLabBearer {
		t.Fatal("a personal access token is not a bearer token")
	}
}

// An OAuth GitLab credential uses the bearer header, so the flag has to
// follow the credential the desktop really holds.
func TestSetBotForgePermissionMarksAnOAuthGitLabCredentialAsBearer(t *testing.T) {
	var putBody botforge.SyncRequest
	app := botForgeTestApp(t, func(method, path string, body any, dest any) (int, error) {
		switch {
		case method == http.MethodPut:
			sync, ok := body.(botforge.SyncRequest)
			if !ok {
				return http.StatusBadRequest, fmt.Errorf("PUT body is %T, want botforge.SyncRequest", body)
			}
			putBody = sync
			botForgeAnswer(t, dest, botforge.View{})
			return http.StatusOK, nil
		case method == http.MethodGet:
			botForgeAnswer(t, dest, botforge.View{})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request %s %s", method, path)
	})
	botForgeSeed(t, app, oauth.GitLabAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoft2", BaseURL: "https://gitlab.example.com",
	})

	if _, err := app.SetBotForgePermission(botforge.GitLab, true, "*"); err != nil {
		t.Fatalf("grant failed: %v", err)
	}
	if !putBody.GitLabBearer {
		t.Fatal("an OAuth GitLab credential must be relayed as a bearer token")
	}
}

// A Hub warning is an error, exactly like the mailbox permission.
func TestSetBotForgePermissionSurfacesTheHubWarning(t *testing.T) {
	app := botForgeTestApp(t, func(method, _ string, _ any, dest any) (int, error) {
		if method == http.MethodPut {
			botForgeAnswer(t, dest, botforge.View{Warning: "该凭据已被撤销"})
			return http.StatusOK, nil
		}
		botForgeAnswer(t, dest, botforge.View{})
		return http.StatusOK, nil
	})
	botForgeSeed(t, app, oauth.GitHubAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoftm",
	})

	_, err := app.SetBotForgePermission(botforge.GitHub, true, "*")
	if err == nil {
		t.Fatal("a Hub warning must fail the grant")
	}
	if err.Error() != "该凭据已被撤销" {
		t.Fatalf("error = %q, want Hub's own warning", err.Error())
	}
}

// The person approves the repository range the team may work in, so it
// travels with the grant and comes back on the list.
func TestSetBotForgePermissionSendsTheApprovedRepositoryScope(t *testing.T) {
	var putBody botforge.SyncRequest
	app := botForgeTestApp(t, func(method, _ string, body any, dest any) (int, error) {
		switch {
		case method == http.MethodPut:
			sync, ok := body.(botforge.SyncRequest)
			if !ok {
				return http.StatusBadRequest, fmt.Errorf("PUT body is %T, want botforge.SyncRequest", body)
			}
			putBody = sync
			botForgeAnswer(t, dest, botforge.View{Items: []botforge.Grant{{
				Service: botforge.GitHub, Host: "https://github.com", Login: "znsoftm", Granted: true,
				Repos: []string{"RapidAI/MaClaw"},
			}}})
			return http.StatusOK, nil
		case method == http.MethodGet:
			botForgeAnswer(t, dest, botforge.View{Items: []botforge.Grant{{
				Service: botforge.GitHub, Host: "https://github.com", Login: "znsoftm", Granted: true,
				Repos: []string{"RapidAI/MaClaw"},
			}}})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request")
	})
	botForgeSeed(t, app, oauth.GitHubAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoftm",
	})

	rows, err := app.SetBotForgePermission(botforge.GitHub, true, "RapidAI/MaClaw, RapidAI/RapidOCR")
	if err != nil {
		t.Fatalf("grant failed: %v", err)
	}
	if len(putBody.Repos) != 2 || putBody.Repos[0] != "RapidAI/MaClaw" || putBody.Repos[1] != "RapidAI/RapidOCR" {
		t.Fatalf("repos = %#v", putBody.Repos)
	}
	if rows[0]["repos"] != "RapidAI/MaClaw" {
		t.Fatalf("repos = %v, want the stored scope", rows[0]["repos"])
	}
}

// A grant without a named repository approves the whole login, and the
// settings page says so.
func TestBotForgePermissionListShowsTheWholeLoginForAnEmptyScope(t *testing.T) {
	app := botForgeTestApp(t, func(method, _ string, _ any, dest any) (int, error) {
		if method == http.MethodGet {
			botForgeAnswer(t, dest, botforge.View{Items: []botforge.Grant{{
				Service: botforge.GitHub, Host: "https://github.com", Login: "znsoftm", Granted: true,
			}}})
			return http.StatusOK, nil
		}
		return http.StatusNotFound, fmt.Errorf("unexpected request")
	})
	botForgeSeed(t, app, oauth.GitHubAccountProviderID, &oauth.StoredCredential{
		Type: "oauth", AccessToken: botForgeSecretToken, Login: "znsoftm",
	})

	rows, err := app.BotForgePermissionList()
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if rows[0]["repos"] != botforge.RepoScopeAll {
		t.Fatalf("repos = %v, want the every-repository marker", rows[0]["repos"])
	}
}

// An unknown service never reaches the Hub.
func TestSetBotForgePermissionRejectsAnUnknownService(t *testing.T) {
	var called bool
	app := botForgeTestApp(t, func(method, path string, _ any, _ any) (int, error) {
		called = true
		return http.StatusOK, nil
	})
	if _, err := app.SetBotForgePermission("bitbucket", true, "*"); err == nil {
		t.Fatal("an unknown service must be refused")
	}
	if called {
		t.Fatal("an unknown service must not reach the Hub")
	}
}
