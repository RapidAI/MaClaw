// Package botforge carries the redacted grant view and the privileged
// synchronization payload for the code-forge accounts an owner lets the MBot
// team use. The token appears only in SyncRequest, never in Grant or View.
//
// This is the code-forge twin of the mailbox permission: the owner's desktop
// already holds a GitHub or GitLab credential, and granting it here copies
// that credential to the cloud runtime once instead of asking every bot to
// walk its own device-code login again.
package botforge

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

const (
	// GitHub and GitLab are the two forge services a desktop can connect.
	GitHub = gitforge.GitHub
	GitLab = gitforge.GitLab

	// RepoScopeAll is the approved-scope entry that covers every
	// repository the owner's credential can see.
	RepoScopeAll = "*"

	// MaxRepoScopeEntries caps how many repositories one approval names.
	MaxRepoScopeEntries = 200
	// maxRepoScopePath caps the length of one approved repository path.
	maxRepoScopePath = 200
)

// Grant is the team-wide, redacted permission row stored on Hub.
type Grant struct {
	Service string `json:"service"`
	Host    string `json:"host,omitempty"`
	Login   string `json:"login,omitempty"`
	// Repos is the owner-approved repository scope for the service. An
	// empty list means the person approved every repository this credential
	// can see; a list narrows the team to those repositories.
	Repos     []string `json:"repos,omitempty"`
	Granted   bool     `json:"granted"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// SyncRequest is the privileged upsert body. It is intentionally shared by the
// GUI->Hub and Hub->MaClawSrv hops so neither hop invents a second secret
// envelope. The token crosses the wire only inside this body.
type SyncRequest struct {
	Service string `json:"service"`
	Host    string `json:"host,omitempty"`
	Login   string `json:"login,omitempty"`
	Token   string `json:"token"`
	// GitLabBearer marks an OAuth token. A personal access token uses the
	// PRIVATE-TOKEN header instead, so the flag decides how the runtime
	// talks to the GitLab API.
	GitLabBearer bool `json:"gitlab_bearer,omitempty"`
	// Repos is the owner-approved repository scope for the service. It
	// travels with the credential so the runtime can refuse a bot that
	// tries to work outside the range the person approved. An empty list
	// approves every repository the credential can see.
	Repos []string `json:"repos,omitempty"`
}

// View is the redacted settings payload.
type View struct {
	Items   []Grant `json:"items"`
	Warning string  `json:"warning,omitempty"`
}

// ValidService reports whether service is a forge service the runtime knows.
func ValidService(service string) bool {
	switch strings.TrimSpace(service) {
	case GitHub, GitLab:
		return true
	default:
		return false
	}
}

// GrantOf is the redacted row for one granted credential.
func GrantOf(sync SyncRequest, updatedAt string) Grant {
	return Grant{
		Service:   strings.TrimSpace(sync.Service),
		Host:      strings.TrimSpace(sync.Host),
		Login:     strings.TrimSpace(sync.Login),
		Repos:     NormalizeRepos(sync.Repos),
		Granted:   true,
		UpdatedAt: strings.TrimSpace(updatedAt),
	}
}

// NormalizeRepos returns the canonical form of an owner-approved repository
// scope: trimmed, without empty or duplicate entries, in the order the
// person typed them. An empty list stays empty, because an empty approval
// means the whole login is approved.
func NormalizeRepos(repos []string) []string {
	out := make([]string, 0, len(repos))
	seen := map[string]bool{}
	for _, repo := range repos {
		repo = strings.TrimSpace(repo)
		if repo == "" {
			continue
		}
		key := strings.ToLower(repo)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, repo)
		if len(out) >= MaxRepoScopeEntries {
			break
		}
	}
	return out
}

// ValidRepoScope reports whether one entry of an approved repository scope
// is usable: the "every repository" marker or a plain owner/name path.
func ValidRepoScope(repo string) bool {
	repo = strings.TrimSpace(repo)
	if repo == RepoScopeAll {
		return true
	}
	if repo == "" || len(repo) > maxRepoScopePath {
		return false
	}
	for _, part := range strings.Split(repo, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// RepoScopeAllowsAll reports whether an approved scope covers every
// repository the credential can see. An empty scope says the person
// approved the whole login.
func RepoScopeAllowsAll(repos []string) bool {
	for _, repo := range repos {
		if strings.TrimSpace(repo) == RepoScopeAll {
			return true
		}
	}
	return len(repos) == 0
}

// RepoScopeAllows reports whether one repository is inside the approved
// scope. The comparison ignores case because GitHub and GitLab do.
func RepoScopeAllows(repos []string, path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	if RepoScopeAllowsAll(repos) {
		return true
	}
	key := strings.ToLower(path)
	for _, repo := range repos {
		repo = strings.TrimSpace(repo)
		if repo == RepoScopeAll {
			return true
		}
		if strings.ToLower(repo) == key {
			return true
		}
	}
	return false
}

// TokenEnv is the secret name the service's token is exported as.
func TokenEnv(service string) string {
	return gitforge.TokenEnv(strings.TrimSpace(service))
}
