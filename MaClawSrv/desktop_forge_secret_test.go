package main

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopForgeSecretRoundTrip(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	const token = "ghp_testtokenvalue1234567890"
	if err := writeDesktopForgeSecret("ten", "user_1", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Host: "github.com", Token: token,
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	path, err := desktopForgeSecretPath("ten", "user_1", botforge.GitHub)
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("secret file mode = %v, want 0600", info.Mode().Perm())
	}
	secrets := desktopOwnerForgeSecrets("ten", "user_1")
	if secrets[botforge.TokenEnv(botforge.GitHub)] != token {
		t.Fatal("the owner's GitHub credential did not come back")
	}
	if err := deleteDesktopForgeSecret("ten", "user_1", botforge.GitHub); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if desktopOwnerForgeSecrets("ten", "user_1") != nil {
		t.Fatal("the credential survived the delete")
	}
	// A second delete is already revoked, not an error.
	if err := deleteDesktopForgeSecret("ten", "user_1", botforge.GitHub); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDesktopForgeSecretCarriesTheGitLabHost(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	if err := writeDesktopForgeSecret("ten", "user_1", botforge.GitLab, botforge.SyncRequest{
		Service: botforge.GitLab, Host: "https://gitlab.example.com", Token: "glpat-testtokenvalue123456",
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	secrets := desktopOwnerForgeSecrets("ten", "user_1")
	if secrets["GITLAB_TOKEN"] != "glpat-testtokenvalue123456" || secrets["GITLAB_HOST"] != "https://gitlab.example.com" {
		t.Fatalf("gitlab secrets = %+v", secrets)
	}
	if desktopForgeGitLabBearer("ten", "user_1") {
		t.Fatal("a personal access token must not claim the bearer header")
	}
}

func TestDesktopForgeSecretRejectsAPathEscape(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	if _, err := desktopForgeSecretPath("..", "user_1", botforge.GitHub); err == nil {
		t.Fatal("the tenant escaped the credential directory")
	}
	if _, err := desktopForgeSecretPath("ten", "..", botforge.GitHub); err == nil {
		t.Fatal("the user id escaped the credential directory")
	}
	if _, err := desktopForgeSecretPath("ten", "user_1", "svn"); err == nil {
		t.Fatal("an unknown service was accepted")
	}
	if err := writeDesktopForgeSecret("ten", "user_1", "svn", botforge.SyncRequest{Service: "svn", Token: "x"}); err == nil {
		t.Fatal("an unknown service was written")
	}
}

// The runtime is where the scope is enforced, so it refuses a scope it
// cannot compare against. A list that drops every entry would otherwise be
// stored as "the whole login" and quietly widen the team.
func TestDesktopForgeSecretRefusesAnInvalidApprovedScope(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	if err := writeDesktopForgeSecret("ten", "user_1", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Token: "ghp_testtokenvalue1234567890",
		Repos: []string{"", " "},
	}); err == nil {
		t.Fatal("a scope that drops every entry was stored as the whole login")
	}
	if err := writeDesktopForgeSecret("ten", "user_1", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Token: "ghp_testtokenvalue1234567890",
		Repos: []string{"RapidAI/MaClaw"},
	}); err != nil {
		t.Fatalf("a named scope was refused: %v", err)
	}
	file, ok := readDesktopForgeSecret("ten", "user_1", botforge.GitHub)
	if !ok || len(file.Repos) != 1 || file.Repos[0] != "RapidAI/MaClaw" {
		t.Fatalf("repos = %#v", file.Repos)
	}
}

// rememberForgeInstance binds an instance to the runtime's own tenant and
// user ids, the way a message for that instance does.
func rememberForgeInstance(t *testing.T, instanceID, srvUser, srvTenant string) {
	t.Helper()
	rememberDesktopOwner(instanceID, nil, srvUser, srvTenant)
	t.Cleanup(func() {
		desktopPrincipalByInstance.Delete(instanceID)
		desktopUserByInstance.Delete(instanceID)
	})
}

func TestDesktopSecretsForScopeInheritsTheOwnersForgeGrant(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	const token = "ghp_testtokenvalue1234567890"
	if err := writeDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Host: "github.com", Token: token,
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	rememberForgeInstance(t, "inst_forge", "user_srv", "tenant_srv")
	scope := agentruntime.Scope{
		TenantID:   "tenant_default",
		UserID:     desktop.BotDesktopUser("u_hub", "bot_one"),
		InstanceID: "inst_forge",
	}
	secrets := desktopSecretsForScope(scope)
	if secrets[botforge.TokenEnv(botforge.GitHub)] != token {
		t.Fatal("the bot did not inherit the owner's GitHub credential")
	}
	// Another owner's bot gets nothing.
	other := agentruntime.Scope{
		TenantID:   "tenant_default",
		UserID:     desktop.BotDesktopUser("u_other", "bot_one"),
		InstanceID: "inst_forge_other",
	}
	if desktopSecretsForScope(other) != nil {
		t.Fatal("a foreign owner received a credential")
	}
}

func TestDesktopSecretsForScopeKeepsTheBotsOwnCredentialOverTheForgeGrant(t *testing.T) {
	dir := t.TempDir()
	prev := desktopForgeSecretDir
	desktopForgeSecretDir = dir
	t.Cleanup(func() { desktopForgeSecretDir = prev })

	const ownerToken = "ghp_ownertokenvalue1234567"
	const botToken = "ghp_bottokenvalue12345678"
	if err := writeDesktopForgeSecret("tenant_srv", "user_srv", botforge.GitHub, botforge.SyncRequest{
		Service: botforge.GitHub, Host: "github.com", Token: ownerToken,
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	rememberForgeInstance(t, "inst_forge_own", "user_srv", "tenant_srv")
	bot := "bot_own_token"
	t.Cleanup(func() { desktopForgetRepoAuth("tenant_default", bot) })
	desktopPrepareUserTurn(bot, "", map[string]string{"bot_secret.GITHUB_TOKEN": botToken})
	scope := agentruntime.Scope{
		TenantID:   "tenant_default",
		UserID:     desktop.BotDesktopUser("u_hub", bot),
		InstanceID: "inst_forge_own",
	}
	secrets := desktopSecretsForScope(scope)
	if secrets[botforge.TokenEnv(botforge.GitHub)] != botToken {
		t.Fatal("the bot's own credential must win over the owner's grant")
	}
	if strings.Contains(secrets[botforge.TokenEnv(botforge.GitHub)], ownerToken) {
		t.Fatal("the owner's credential replaced the bot's own one")
	}
}
