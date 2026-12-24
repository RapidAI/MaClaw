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
)

// Grant is the team-wide, redacted permission row stored on Hub.
type Grant struct {
	Service   string `json:"service"`
	Host      string `json:"host,omitempty"`
	Login     string `json:"login,omitempty"`
	Granted   bool   `json:"granted"`
	UpdatedAt string `json:"updated_at,omitempty"`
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
	// RefreshToken, ExpiresAt, ClientID, ClientSecret and RedirectURI carry
	// the optional OAuth refresh metadata for GitLab OAuth logins so the cloud
	// runtime can automatically renew expired tokens without manual re-sync.
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	RedirectURI  string `json:"redirect_uri,omitempty"`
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
		Granted:   true,
		UpdatedAt: strings.TrimSpace(updatedAt),
	}
}

// TokenEnv is the secret name the service's token is exported as.
func TokenEnv(service string) string {
	return gitforge.TokenEnv(strings.TrimSpace(service))
}
