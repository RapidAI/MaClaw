package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// desktopForgeSecretDir is the 0700 directory that keeps the owner's forge
// credentials for the whole MBot team. A team-wide grant copies the desktop's
// GitHub/GitLab login here once, so no bot has to run its own device-code
// login again. Empty disables the disk copy.
var desktopForgeSecretDir string

// forgeSecretFile is one owner's credential for one forge service.
type forgeSecretFile struct {
	Service string `json:"service"`
	Host    string `json:"host,omitempty"`
	Token   string `json:"token"`
	// GitLabBearer marks an OAuth token. A personal access token uses the
	// PRIVATE-TOKEN header instead, so the header style travels with the
	// credential.
	GitLabBearer bool `json:"gitlab_bearer,omitempty"`
	// Repos is the repository scope the person approved for the whole
	// team. It lives with the owner's credential, which no bot can write,
	// so a bot cannot widen its own range. An empty list approves every
	// repository this credential can see.
	Repos []string `json:"repos,omitempty"`
}

// forgeSecretSegment reports whether value can be one path segment. The
// credential path is built from it, so a traversal attempt never reaches the
// filesystem.
func forgeSecretSegment(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 80 || value == "." || value == ".." {
		return false
	}
	if strings.Contains(value, "..") {
		return false
	}
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == '-':
		default:
			return false
		}
	}
	return true
}

// desktopForgeSecretPath is the 0600 file that holds one owner credential for
// one forge service.
func desktopForgeSecretPath(tenant, user, service string) (string, error) {
	root := strings.TrimSpace(desktopForgeSecretDir)
	if root == "" {
		return "", os.ErrNotExist
	}
	tenant = strings.TrimSpace(tenant)
	if tenant == "" {
		tenant = "_"
	}
	user = strings.TrimSpace(user)
	service = strings.TrimSpace(service)
	if !forgeSecretSegment(tenant) || !forgeSecretSegment(user) || !botforge.ValidService(service) {
		return "", os.ErrInvalid
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(abs, tenant, user, service+".json")
	rel, err := filepath.Rel(abs, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", os.ErrInvalid
	}
	return path, nil
}

// writeDesktopForgeSecret stores one owner credential as a 0600 file. The
// token is not part of the returned error.
func writeDesktopForgeSecret(tenant, user, service string, sync botforge.SyncRequest) error {
	service = strings.TrimSpace(service)
	token := strings.TrimSpace(sync.Token)
	if !botforge.ValidService(service) || token == "" {
		return os.ErrInvalid
	}
	// The runtime is where the scope is enforced, so it checks the scope
	// itself: a list that drops every entry would otherwise be stored as
	// "the whole login" and quietly widen the team.
	for _, repo := range sync.Repos {
		if !botforge.ValidRepoScope(repo) {
			return os.ErrInvalid
		}
	}
	path, err := desktopForgeSecretPath(tenant, user, service)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(forgeSecretFile{
		Service:      service,
		Host:         strings.TrimSpace(sync.Host),
		Token:        token,
		GitLabBearer: sync.GitLabBearer,
		Repos:        botforge.NormalizeRepos(sync.Repos),
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// deleteDesktopForgeSecret removes one owner credential. A missing file is
// already revoked, so it is not an error.
func deleteDesktopForgeSecret(tenant, user, service string) error {
	path, err := desktopForgeSecretPath(tenant, user, service)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// readDesktopForgeSecret reads one owner credential.
func readDesktopForgeSecret(tenant, user, service string) (forgeSecretFile, bool) {
	path, err := desktopForgeSecretPath(tenant, user, service)
	if err != nil {
		return forgeSecretFile{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return forgeSecretFile{}, false
	}
	file, ok := parseForgeSecretFile(raw)
	if !ok {
		return forgeSecretFile{}, false
	}
	return file, true
}

// parseForgeSecretFile reads one stored credential. A file that cannot be
// parsed is not a usable credential.
func parseForgeSecretFile(raw []byte) (forgeSecretFile, bool) {
	if len(raw) == 0 {
		return forgeSecretFile{}, false
	}
	var file forgeSecretFile
	if json.Unmarshal(raw, &file) != nil {
		return forgeSecretFile{}, false
	}
	if strings.TrimSpace(file.Token) == "" {
		return forgeSecretFile{}, false
	}
	return file, true
}

// desktopOwnerForgeSecrets returns the owner's granted forge credentials in
// the shape the runtime uses: GITHUB_TOKEN, GITLAB_TOKEN and GITLAB_HOST.
// A missing grant is not an error.
func desktopOwnerForgeSecrets(tenant, user string) map[string]string {
	out := map[string]string{}
	if file, ok := readDesktopForgeSecret(tenant, user, botforge.GitHub); ok {
		out[botforge.TokenEnv(botforge.GitHub)] = file.Token
	}
	if file, ok := readDesktopForgeSecret(tenant, user, botforge.GitLab); ok {
		out[botforge.TokenEnv(botforge.GitLab)] = file.Token
		if host := strings.TrimSpace(file.Host); host != "" {
			out["GITLAB_HOST"] = host
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// desktopForgeGitLabBearer reports whether the owner's granted GitLab
// credential is an OAuth token. A personal access token is not.
func desktopForgeGitLabBearer(tenant, user string) bool {
	file, ok := readDesktopForgeSecret(tenant, user, botforge.GitLab)
	return ok && file.GitLabBearer
}

// desktopRepoServiceToken returns the credential one bot may use for a
// forge service and whether it came from the owner's team-wide grant. The
// bot's own authorization wins; the team grant only fills the gap, so a
// bot never has to walk a device-code login again.
func desktopRepoServiceToken(scope agentruntime.Scope, service string) (string, bool) {
	if token := desktopRepoTokenOf(desktopRepoBot(scope), service); token != "" {
		return token, false
	}
	tenant, user := desktopOwnerForgeAccount(scope)
	file, ok := readDesktopForgeSecret(tenant, user, service)
	if !ok {
		return "", false
	}
	token := strings.TrimSpace(file.Token)
	if token == "" {
		return "", false
	}
	return token, true
}

// desktopOwnerForgeAccount is the owner whose team-wide grant applies to
// this scope, in the runtime's own tenant and user ids. The credential is
// filed under those ids — the same ids the mailbox grant uses — and the
// instance principal is the authority for them: a desktop bot's scope carries
// the Hub-side ids instead, and the grant belongs to the person, not to one
// bot.
func desktopOwnerForgeAccount(scope agentruntime.Scope) (string, string) {
	if account, ok := desktopInstancePrincipal(scope.InstanceID); ok && account.UserID != "" {
		return account.TenantID, account.UserID
	}
	owner, _ := desktop.SplitDesktopUser(scope.UserID)
	owner = strings.TrimSpace(owner)
	return scope.TenantID, owner
}
