package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

// teamGrantScope binds a bot to an owner whose team-wide grant exists, so
// the grant resolves through the instance principal the way it does in
// production.
func teamGrantScope(t *testing.T, bot, instanceID string) agentruntime.Scope {
	t.Helper()
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	const token = "ghp_teamgrantvalue1234567"
	if err := writeDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: token,
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	rememberForgeInstance(t, instanceID, "user_srv", "tenant_srv")
	return agentruntime.Scope{
		TenantID:   "tenant_default",
		UserID:     desktop.BotDesktopUser("u_hub", bot),
		InstanceID: instanceID,
	}
}

func TestDesktopRepoConnectUsesTheTeamGrantWithoutADeviceLogin(t *testing.T) {
	bot := "bot_team_connect"
	scope := teamGrantScope(t, bot, "inst_team_connect")

	desktopRepoAuthReset()
	t.Cleanup(desktopRepoAuthReset)
	prevStart, prevPoll := desktopRepoStartDevice, desktopRepoPollDevice
	t.Cleanup(func() {
		desktopRepoStartDevice = prevStart
		desktopRepoPollDevice = prevPoll
	})
	desktopRepoStartDevice = func(context.Context, string, string, string) (string, string, int, error) {
		t.Fatal("the team grant must not start a device-code login")
		return "", "", 0, nil
	}

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "connect", "host": "github"},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !strings.Contains(text, "整个团队") || !strings.Contains(text, "grant") {
		t.Fatalf("team grant text: %s", text)
	}
	if strings.Contains(text, "github.com/login/device") {
		t.Fatalf("connect asked for a device login: %s", text)
	}
	// The team grant replaces the login, not the repository choice: the bot
	// still has to list and pick its repositories.
	if !desktopRepoMustPick(bot, gitforge.GitHub) {
		t.Fatal("the bot may reach every repository without a choice")
	}
}

func TestDesktopRepoGrantUsesTheTeamToken(t *testing.T) {
	bot := "bot_team_grant"
	scope := teamGrantScope(t, bot, "inst_team_grant")

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "grant", "host": "github", "repos": "acme/app"},
	})
	if err != nil || !strings.Contains(text, "acme/app") {
		t.Fatalf("grant: %s %v", text, err)
	}
	allowed, err := gitforge.Parse("acme/app", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	denied, err := gitforge.Parse("secret/app", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := desktopRepoAdmit(scope, allowed); err != nil {
		t.Fatalf("the chosen repository was refused: %v", err)
	}
	if err := desktopRepoAdmit(scope, denied); err == nil || !strings.Contains(err.Error(), "不在这个 MBot 的授权范围里") {
		t.Fatalf("an unchosen repository was allowed: %v", err)
	}
}

func TestDesktopRepoReposUsesTheTeamToken(t *testing.T) {
	bot := "bot_team_repos"
	scope := teamGrantScope(t, bot, "inst_team_repos")

	prev := desktopRepoHTTP
	desktopRepoHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := "{}"
		switch r.URL.Path {
		case "/user":
			body = `{"login":"znsoftm"}`
		case "/user/orgs":
			body = `[{"login":"acme"}]`
		case "/user/repos":
			body = `[{"full_name":"acme/app"}]`
		default:
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	t.Cleanup(func() { desktopRepoHTTP = prev })

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "repos", "host": "github"},
	})
	if err != nil {
		t.Fatalf("repos: %v", err)
	}
	if !strings.Contains(text, "acme/app") {
		t.Fatalf("repos did not use the team credential: %s", text)
	}
}

func TestDesktopRepoTeamGrantStillNeedsARepositoryChoice(t *testing.T) {
	bot := "bot_team_scope"
	scope := teamGrantScope(t, bot, "inst_team_scope")

	prev := desktopRepoHTTP
	desktopRepoHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatal("the bot reached the forge before a repository was chosen")
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})}
	t.Cleanup(func() { desktopRepoHTTP = prev })

	_, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "issues", "host": "github", "repo": "acme/app"},
	})
	if err == nil || !strings.Contains(err.Error(), "还没有选定仓库") {
		t.Fatalf("the team grant reached every repository: %v", err)
	}
}

func TestDesktopRepoConnectWithScopesDoesNotStartADeviceLogin(t *testing.T) {
	bot := "bot_team_scopes"
	scope := teamGrantScope(t, bot, "inst_team_scopes")

	desktopRepoAuthReset()
	t.Cleanup(desktopRepoAuthReset)
	prevStart := desktopRepoStartDevice
	t.Cleanup(func() { desktopRepoStartDevice = prevStart })
	desktopRepoStartDevice = func(context.Context, string, string, string) (string, string, int, error) {
		t.Fatal("the team grant must not start a device-code login")
		return "", "", 0, nil
	}

	// An explicit scope request must not restart a login either: the team
	// grant already carries the owner's credential.
	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "connect", "host": "github", "scopes": "repo"},
	})
	if err != nil {
		t.Fatalf("connect with scopes: %v", err)
	}
	if !strings.Contains(text, "整个团队") {
		t.Fatalf("an explicit scope request did not use the team grant: %s", text)
	}
}

func TestDesktopRepoConnectKeepsTheBotsOwnAuthorizationOverTheTeamGrant(t *testing.T) {
	bot := "bot_team_own"
	scope := teamGrantScope(t, bot, "inst_team_own")
	t.Cleanup(func() { desktopForgetRepoAuth(scope.TenantID, bot) })
	desktopPrepareUserTurn(bot, "", map[string]string{"bot_secret.GITHUB_TOKEN": "ghp_botownvalue12345678"})

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "connect", "host": "github"},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if strings.Contains(text, "整个团队") {
		t.Fatalf("the team grant spoke for a bot that has its own authorization: %s", text)
	}
}

func TestDesktopRepoConnectWithMissingWorkflowScopeStartsReauth(t *testing.T) {
	bot := "bot_team_missing_workflow"
	scope := teamGrantScope(t, bot, "inst_team_missing_workflow")

	desktopRepoAuthReset()
	t.Cleanup(desktopRepoAuthReset)
	prevHTTP := desktopRepoHTTP
	prevStart, prevPoll := desktopRepoStartDevice, desktopRepoPollDevice
	t.Cleanup(func() {
		desktopRepoHTTP = prevHTTP
		desktopRepoStartDevice = prevStart
		desktopRepoPollDevice = prevPoll
	})
	desktopRepoHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Set("X-OAuth-Scopes", "read:user, repo")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"login":"znsoftm"}`)), Header: h}, nil
	})}
	gotScopes := ""
	desktopRepoStartDevice = func(_ context.Context, _ string, scopes string, _ string) (string, string, int, error) {
		gotScopes = scopes
		return "ABCD-EFGH", "device-1", 1, nil
	}
	desktopRepoPollDevice = func(context.Context, string, string, string, int) (string, error) {
		return "", context.Canceled
	}

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "connect", "host": "github", "scopes": "workflow"},
	})
	if err != nil {
		t.Fatalf("connect with missing workflow scope: %v", err)
	}
	if !strings.Contains(text, "github.com/login/device?user_code=ABCD-EFGH") {
		t.Fatalf("expected device auth link, got: %s", text)
	}
	for _, want := range []string{"workflow", "read:user", "repo"} {
		if !strings.Contains(gotScopes, want) {
			t.Fatalf("expected requested scopes to contain %q, got %q", want, gotScopes)
		}
	}

	// Re-calling connect with the same scopes in a different order must reuse
	// the existing pending device link instead of cancelling it.
	if !sameScopeSet("workflow read:user repo", "read:user repo workflow") {
		t.Fatal("sameScopeSet must be order-insensitive")
	}
	text2, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "connect", "host": "github", "scopes": "read:user repo workflow"},
	})
	if err != nil || !strings.Contains(text2, "ABCD-EFGH") {
		t.Fatalf("expected reused device link, got text=%q err=%v", text2, err)
	}
}
