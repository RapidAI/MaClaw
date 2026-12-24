package guiapp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// botForgeService describes one code-forge service the desktop can connect
// and hand over to the MBot team.
type botForgeService struct {
	id   string
	name string
	// host is the fallback origin shown when no local credential is stored.
	host string
}

// botForgeServices is the fixed service list of the settings section. GitHub
// lives on github.com; GitLab may be a self-hosted instance, so its host
// comes from the stored credential.
func botForgeServices() []botForgeService {
	return []botForgeService{
		{id: botforge.GitHub, name: "GitHub", host: "https://github.com"},
		{id: botforge.GitLab, name: "GitLab", host: oauth.GitLabDefaultOrigin},
	}
}

// botForgeServiceName is the display label of one forge service.
func botForgeServiceName(service string) string {
	for _, svc := range botForgeServices() {
		if svc.id == service {
			return svc.name
		}
	}
	return service
}

// botForgeCredential reads the desktop's own credential for one forge
// service. nil when the account is not connected on this machine.
func (a *App) botForgeCredential(service string) *oauth.StoredCredential {
	if a == nil || a.credentialStore == nil {
		return nil
	}
	switch service {
	case botforge.GitHub:
		return a.loadGitHubCredential()
	case botforge.GitLab:
		cred, err := a.credentialStore.Read(oauth.GitLabAccountProviderID)
		if err != nil || cred == nil || strings.TrimSpace(cred.AccessToken) == "" {
			return nil
		}
		return cred
	}
	return nil
}

// botForgeHost is the origin the runtime will talk to. GitLab keeps the
// origin of the connected instance; GitHub is always github.com.
func botForgeHost(service string, cred *oauth.StoredCredential) string {
	if service == botforge.GitLab && cred != nil {
		if origin := strings.TrimSpace(cred.BaseURL); origin != "" {
			return origin
		}
	}
	for _, svc := range botForgeServices() {
		if svc.id == service {
			return svc.host
		}
	}
	return ""
}

// BotForgePermissionList is the MBot permission-page view for the code
// forges. Local account rows come from this GUI; the granted bit is Hub's
// team-wide permission row. No secret is included.
func (a *App) BotForgePermissionList() ([]map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	var view botforge.View
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/forge-permissions", nil, &view, 20*time.Second); err != nil {
		return nil, err
	}
	grants := map[string]botforge.Grant{}
	for _, grant := range view.Items {
		grants[strings.TrimSpace(grant.Service)] = grant
	}
	services := botForgeServices()
	rows := make([]map[string]interface{}, 0, len(services))
	for _, svc := range services {
		grant := grants[svc.id]
		cred := a.botForgeCredential(svc.id)
		login := ""
		if cred != nil {
			login = strings.TrimSpace(cred.Login)
			if login == "" {
				login = strings.TrimSpace(cred.DisplayName)
			}
		}
		host := botForgeHost(svc.id, cred)
		if cred == nil && strings.TrimSpace(grant.Host) != "" {
			// The local account is gone but the cloud grant survives: keep the
			// granted host visible so the person can still revoke it.
			host = strings.TrimSpace(grant.Host)
		}
		rows = append(rows, map[string]interface{}{
			"service":    svc.id,
			"name":       svc.name,
			"host":       host,
			"login":      login,
			"connected":  cred != nil,
			"granted":    grant.Granted,
			"updated_at": grant.UpdatedAt,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		ni, _ := rows[i]["name"].(string)
		nj, _ := rows[j]["name"].(string)
		return ni < nj
	})
	return rows, nil
}

// SetBotForgePermission grants or revokes one forge credential for the whole
// MBot team. Granting copies the already saved credential to the cloud
// runtime once, so no bot has to walk its own device-code login again.
func (a *App) SetBotForgePermission(service string, granted bool) ([]map[string]interface{}, error) {
	if a == nil {
		return nil, errDesktopBotUnavailable
	}
	service = strings.TrimSpace(service)
	if !botforge.ValidService(service) {
		return nil, errors.New("代码托管服务无效")
	}
	path := "/api/v1/forge-permissions/" + url.PathEscape(service)
	if !granted {
		if err := a.desktopBotCall(context.Background(), http.MethodDelete, path, nil, nil, 30*time.Second); err != nil {
			return nil, err
		}
		return a.BotForgePermissionList()
	}
	cred := a.botForgeCredential(service)
	if cred == nil {
		return nil, errors.New("还没有连接 " + botForgeServiceName(service) + "，请先登录并连接：[前往 GitHub / GitLab 连接](maclaw://nav/github)")
	}
	isGitLabOAuth := service == botforge.GitLab && strings.EqualFold(strings.TrimSpace(cred.Type), "oauth")
	sync := botforge.SyncRequest{
		Service: service,
		Host:    botForgeHost(service, cred),
		Login:   strings.TrimSpace(cred.Login),
		Token:   strings.TrimSpace(cred.AccessToken),
		// The desktop stores a personal access token for GitLab, which the
		// runtime sends in the PRIVATE-TOKEN header, not as a bearer token.
		// An OAuth credential uses the bearer header instead, so the flag
		// follows the credential this desktop really holds.
		GitLabBearer: isGitLabOAuth,
	}
	if isGitLabOAuth {
		sync.RefreshToken = strings.TrimSpace(cred.RefreshToken)
		sync.ExpiresAt = cred.ExpiresAt
	}
	var view botforge.View
	if err := a.desktopBotCall(context.Background(), http.MethodPut, path, sync, &view, 40*time.Second); err != nil {
		return nil, err
	}
	if strings.TrimSpace(view.Warning) != "" {
		return nil, errors.New(view.Warning)
	}
	return a.BotForgePermissionList()
}
