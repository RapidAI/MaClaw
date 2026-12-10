package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

// scopedGrantScope binds a bot to an owner whose team-wide grant approves a
// named repository range. The list lives with the owner's credential, which
// the bot cannot write.
func scopedGrantScope(t *testing.T, bot, instanceID string, repos []string) agentruntime.Scope {
	t.Helper()
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	const token = "ghp_teamgrantvalue1234567"
	if err := writeDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Host: "https://github.com", Token: token, Repos: repos,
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

// A bot may not grant itself a repository the person did not approve. This
// is the widening the team grant used to allow.
func TestDesktopRepoGrantRefusesARepositoryOutsideTheApprovedScope(t *testing.T) {
	bot := "bot_scope_refuse"
	scope := scopedGrantScope(t, bot, "inst_scope_refuse", []string{"RapidAI/MaClaw"})

	_, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "grant", "host": "github", "repos": "RapidAI/RapidOCR"},
	})
	if err == nil || !strings.Contains(err.Error(), "团队授权范围") {
		t.Fatalf("a repository outside the approved scope was granted: %v", err)
	}
}

// The approved repository is still grantable, so the scope narrows the team
// without breaking the work the person approved.
func TestDesktopRepoGrantKeepsTheApprovedRepository(t *testing.T) {
	bot := "bot_scope_keep"
	scope := scopedGrantScope(t, bot, "inst_scope_keep", []string{"RapidAI/MaClaw"})

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "grant", "host": "github", "repos": "RapidAI/MaClaw"},
	})
	if err != nil || !strings.Contains(text, "RapidAI/MaClaw") {
		t.Fatalf("grant: %s %v", text, err)
	}
}

// "All" means the range the person approved, not the whole login.
func TestDesktopRepoGrantAllClampsToTheApprovedScope(t *testing.T) {
	bot := "bot_scope_all"
	scope := scopedGrantScope(t, bot, "inst_scope_all", []string{"RapidAI/MaClaw"})

	text, err := desktopRepoCall(context.Background(), agentservice.RepoCall{
		TenantID: scope.TenantID, UserID: "u_hub", BotID: bot, InstanceID: scope.InstanceID,
		Args: map[string]interface{}{"action": "grant", "host": "github", "repos": "*"},
	})
	if err != nil {
		t.Fatalf("grant all: %v", err)
	}
	if !strings.Contains(text, "RapidAI/MaClaw") {
		t.Fatalf("grant all did not use the approved range: %s", text)
	}
	if strings.Contains(text, "all visible repositories") {
		t.Fatalf("grant all reached beyond the approved range: %s", text)
	}
}

// The admit gate is the real fence: a saved grant that was widened by a bot
// still cannot reach a repository the person did not approve.
func TestDesktopRepoAdmitRefusesARepositoryOutsideTheApprovedScope(t *testing.T) {
	bot := "bot_scope_admit"
	scope := scopedGrantScope(t, bot, "inst_scope_admit", []string{"RapidAI/MaClaw"})
	desktopPrepareUserTurn(bot, "", nil)
	t.Cleanup(func() { desktopForgetRepoAuth(scope.TenantID, bot) })
	// The bot widened its own saved choice to every visible repository.
	desktopSetRepoGrant(bot, gitforge.GitHub, true, nil)

	denied, err := gitforge.Parse("RapidAI/RapidOCR", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := desktopRepoAdmit(scope, denied); err == nil || !strings.Contains(err.Error(), "团队授权范围") {
		t.Fatalf("a widened grant reached a repository the person did not approve: %v", err)
	}
	allowed, err := gitforge.Parse("RapidAI/MaClaw", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := desktopRepoAdmit(scope, allowed); err != nil {
		t.Fatalf("the approved repository was refused: %v", err)
	}
}

// The repository list a bot may choose from only names what the person
// approved, so the model never proposes something out of range.
func TestDesktopRepoReposOnlyOffersTheApprovedRepositories(t *testing.T) {
	bot := "bot_scope_repos"
	scope := scopedGrantScope(t, bot, "inst_scope_repos", []string{"RapidAI/MaClaw"})

	prev := desktopRepoHTTP
	desktopRepoHTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := "{}"
		switch r.URL.Path {
		case "/user":
			body = `{"login":"znsoftm"}`
		case "/user/orgs":
			body = `[{"login":"RapidAI"}]`
		case "/user/repos":
			body = `[{"full_name":"RapidAI/MaClaw"},{"full_name":"RapidAI/RapidOCR"}]`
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
	if !strings.Contains(text, "RapidAI/MaClaw") {
		t.Fatalf("the approved repository is missing from the list: %s", text)
	}
	if strings.Contains(text, "RapidAI/RapidOCR") {
		t.Fatalf("a repository outside the approved scope was offered: %s", text)
	}
}

// A team grant that exists but cannot be read must close the range, not open
// it: a security gate that fails open is not a gate.
func TestDesktopOwnerForgeScopeClosesOnABrokenGrant(t *testing.T) {
	bot := "bot_scope_broken"
	scope := scopedGrantScope(t, bot, "inst_scope_broken", []string{"RapidAI/MaClaw"})
	tenant, user := desktopOwnerForgeAccount(scope)
	path, err := desktopForgeSecretPath(tenant, user, botforge.GitHub)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	approved := desktopOwnerForgeScope(scope, botforge.GitHub)
	if !approved.granted {
		t.Fatal("a broken grant must still count as a grant")
	}
	if !approved.broken {
		t.Fatal("a grant that cannot be read must be reported as broken")
	}
	if approved.allows("RapidAI/MaClaw") {
		t.Fatal("a broken grant opened the range")
	}
	repo, err := gitforge.Parse("RapidAI/MaClaw", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := desktopRepoAdmit(scope, repo); err == nil || !strings.Contains(err.Error(), "读不出来") {
		t.Fatalf("a broken grant let a repository through: %v", err)
	}
}

// A service without a team grant keeps the bot's own choice: the owner
// never approved a range, so there is nothing to enforce.
func TestDesktopOwnerForgeScopeIsOpenWithoutATeamGrant(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID: "tenant_default",
		UserID:   desktop.BotDesktopUser("u_hub", "bot_scope_missing"),
	}
	approved := desktopOwnerForgeScope(scope, botforge.GitHub)
	if approved.granted || approved.broken || approved.all {
		t.Fatalf("scope = %+v, want no team scope", approved)
	}
	if !approved.allows("RapidAI/RapidOCR") {
		t.Fatal("a bot without a team grant was refused")
	}
}

// Without a team grant there is no team scope: the bot's own device-code
// choice decides, as before.
func TestDesktopRepoAdmitKeepsWorkingWithoutATeamGrant(t *testing.T) {
	bot := "bot_scope_none"
	scope := agentruntime.Scope{
		TenantID: "tenant_default",
		UserID:   desktop.BotDesktopUser("u_hub", bot),
	}
	repo, err := gitforge.Parse("RapidAI/RapidOCR", gitforge.GitHub, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := desktopRepoAdmit(scope, repo); err != nil {
		t.Fatalf("a bot without a team grant was refused: %v", err)
	}
}
