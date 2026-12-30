package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/gitforge"
)

// ─────────────────────────────────────────────────────────────────────────────
// GitLab account — Personal Access Token connection. GitLab has no device
// flow and OAuth apps must be registered per instance, so the desktop keeps
// a PAT the user mints in the browser. The token is validated against
// /api/v4/user and stored under the "gitlab" provider alongside its origin
// (gitlab.com or a self-hosted host).
// ─────────────────────────────────────────────────────────────────────────────

// GitLabAccountProviderID is the credential store provider id for the
// GitLab connection.
const GitLabAccountProviderID = "gitlab"

// GitLabDefaultOrigin is used when the user leaves the origin field empty.
const GitLabDefaultOrigin = "https://gitlab.com"

// GitLabUser is the subset of GET /api/v4/user surfaced in the settings UI.
// email comes back for the token's own user when the token has read_user.
type GitLabUser struct {
	Username  string `json:"username"`
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
	WebURL    string `json:"web_url"`
}

// GitLabTokenInfo is the subset of GET /api/v4/personal_access_tokens/self
// used to report the PAT's scopes and expiry in the UI.
type GitLabTokenInfo struct {
	Name      string   `json:"name"`
	Scopes    []string `json:"scopes"`
	ExpiresAt string   `json:"expires_at"`
	Active    bool     `json:"active"`
	Revoked   bool     `json:"revoked"`
}

// GitLabProject is one project visible to the connected account.
type GitLabProject struct {
	PathWithNamespace string `json:"path_with_namespace"`
	Description       string `json:"description"`
	WebURL            string `json:"web_url"`
	Visibility        string `json:"visibility"`
	DefaultBranch     string `json:"default_branch"`
	LastActivityAt    string `json:"last_activity_at"`
}

// NormalizeGitLabOrigin reduces the accepted origin forms to
// "https://<host>". Empty input falls back to gitlab.com. Only site roots
// are accepted — GitLab's API paths are derived from the origin, so a
// pasted project URL would silently hit the wrong endpoints.
func NormalizeGitLabOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = GitLabDefaultOrigin
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "ssh://") || strings.Contains(lower, "git@") {
		return "", fmt.Errorf("GitLab 地址只接受 HTTPS（内网地址可使用 HTTP），例如 https://gitlab.com")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || parsed.User != nil || parsed.Host == "" {
		return "", fmt.Errorf("GitLab 地址只接受 HTTPS（内网地址可使用 HTTP），例如 https://gitlab.com")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && !(scheme == "http" && gitforge.IsIntranetHost(parsed.Hostname())) {
		return "", fmt.Errorf("GitLab 地址只接受 HTTPS（内网地址可使用 HTTP），例如 https://gitlab.com")
	}
	if path := strings.Trim(parsed.Path, "/"); path != "" {
		return "", fmt.Errorf("GitLab 地址只填站点地址（例如 https://gitlab.example.com），不要带仓库或页面路径")
	}
	return scheme + "://" + parsed.Host, nil
}

// GitLabOAuthToken is the response payload from POST <origin>/oauth/token.
type GitLabOAuthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	CreatedAt    int64  `json:"created_at"`
	Scope        string `json:"scope"`
}

// ExpiresAtUnix returns the absolute expiry timestamp in Unix seconds, or 0
// when the server did not report an expiry.
func (t GitLabOAuthToken) ExpiresAtUnix(now time.Time) int64 {
	if t.ExpiresIn <= 0 {
		return 0
	}
	if t.CreatedAt > 0 {
		return t.CreatedAt + t.ExpiresIn
	}
	return now.Unix() + t.ExpiresIn
}

// RefreshGitLabOAuthToken exchanges a GitLab OAuth refresh_token for a fresh
// access_token + rotated refresh_token at POST <origin>/oauth/token.
// httpClient may be nil (uses DoNoFollow).
func RefreshGitLabOAuthToken(ctx context.Context, httpClient *http.Client, origin, refreshToken, clientID, clientSecret, redirectURI string) (GitLabOAuthToken, error) {
	normOrigin, err := NormalizeGitLabOrigin(origin)
	if err != nil {
		return GitLabOAuthToken{}, err
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: refresh_token is empty")
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	if v := strings.TrimSpace(clientID); v != "" {
		form.Set("client_id", v)
	}
	if v := strings.TrimSpace(clientSecret); v != "" {
		form.Set("client_secret", v)
	}
	if v := strings.TrimSpace(redirectURI); v != "" {
		form.Set("redirect_uri", v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, normOrigin+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "MaClaw/1.0")

	var resp *http.Response
	if httpClient != nil {
		resp, err = httpClient.Do(req)
	} else {
		resp, err = DoNoFollow(req)
	}
	if err != nil {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: read response: %w", err)
	}
	var out GitLabOAuthToken
	if resp.StatusCode != http.StatusOK {
		return GitLabOAuthToken{}, gitLabHTTPError(resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: parse response: %w", err)
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return GitLabOAuthToken{}, fmt.Errorf("gitlab oauth refresh: empty access_token in response")
	}
	return out, nil
}

// gitLabAPI does one authenticated api/v4 request and returns the body.
// A 401 is reported as a revoked token; other failures keep GitLab's message.
func gitLabAPI(ctx context.Context, origin, token, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", origin+"/api/v4/"+strings.TrimPrefix(path, "/"), nil)
	if err != nil {
		return nil, fmt.Errorf("gitlab api: create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "MaClaw/1.0")

	resp, err := DoNoFollow(req)
	if err != nil {
		return nil, fmt.Errorf("gitlab api: request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, fmt.Errorf("gitlab api: read response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("gitlab api: token is invalid or revoked (HTTP %d)", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, gitLabHTTPError(resp.StatusCode, body)
	}
	return body, nil
}

// gitLabHTTPError keeps GitLab's own message where possible; a bare status
// hides the difference between an insufficient scope and a server error.
func gitLabHTTPError(status int, body []byte) error {
	var payload struct {
		Message any    `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil {
		switch message := payload.Message.(type) {
		case string:
			if strings.TrimSpace(message) != "" {
				return fmt.Errorf("gitlab api: HTTP %d: %s", status, strings.TrimSpace(message))
			}
		case map[string]any:
			for _, value := range message {
				if list, ok := value.([]any); ok && len(list) > 0 {
					if first, ok := list[0].(string); ok && strings.TrimSpace(first) != "" {
						return fmt.Errorf("gitlab api: HTTP %d: %s", status, strings.TrimSpace(first))
					}
				}
			}
		}
		if strings.TrimSpace(payload.Error) != "" {
			return fmt.Errorf("gitlab api: HTTP %d: %s", status, strings.TrimSpace(payload.Error))
		}
	}
	return fmt.Errorf("gitlab api: HTTP %d", status)
}

// FetchGitLabUser returns the account the PAT belongs to.
func FetchGitLabUser(ctx context.Context, origin, token string) (*GitLabUser, error) {
	body, err := gitLabAPI(ctx, origin, token, "user")
	if err != nil {
		return nil, err
	}
	var user GitLabUser
	if err := json.Unmarshal(body, &user); err != nil {
		return nil, fmt.Errorf("gitlab /user: parse response: %w", err)
	}
	if user.Username == "" {
		return nil, fmt.Errorf("gitlab /user: missing username in response")
	}
	return &user, nil
}

// FetchGitLabTokenInfo reads the PAT's own record for scopes and expiry.
// The endpoint needs an api or read_api scope, so callers treat errors as
// "scope unknown", not as a dead token.
func FetchGitLabTokenInfo(ctx context.Context, origin, token string) (*GitLabTokenInfo, error) {
	body, err := gitLabAPI(ctx, origin, token, "personal_access_tokens/self")
	if err != nil {
		return nil, err
	}
	var info GitLabTokenInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("gitlab token info: parse response: %w", err)
	}
	return &info, nil
}

// FetchGitLabProjects lists projects the token is a member of, ordered by
// recent activity. The GitLab API caps a page at 100 rows. simple=true is
// deliberately not used: that limited response omits visibility, and the
// picker would otherwise mislabel every public project as private.
func FetchGitLabProjects(ctx context.Context, origin, token string, limit int) ([]GitLabProject, error) {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	path := fmt.Sprintf("projects?membership=true&per_page=%d&order_by=updated_at", limit)
	body, err := gitLabAPI(ctx, strings.TrimSuffix(origin, "/"), token, path)
	if err != nil {
		return nil, err
	}
	var rows []GitLabProject
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("gitlab projects: parse response: %w", err)
	}
	out := rows[:0]
	for _, row := range rows {
		if strings.TrimSpace(row.PathWithNamespace) == "" {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// gitLabScopeMatch returns true when scopeList is empty (scope unknown — stay
// optimistic so the real API call surfaces any refusal) or any token matches.
func gitLabScopeMatch(scopeList string, match func(string) bool) bool {
	scopeList = strings.TrimSpace(scopeList)
	if scopeList == "" {
		return true
	}
	for _, part := range strings.FieldsFunc(scopeList, func(r rune) bool {
		return r == ',' || r == ' '
	}) {
		if match(part) {
			return true
		}
	}
	return false
}

// GitLabScopesHaveRepo reports the token can clone and push over HTTPS:
// api covers everything, write_repository covers pushes, and a stored empty
// scope list means the scope could not be read — treated as OK because the
// srv-side clone will surface a real permission error anyway.
func GitLabScopesHaveRepo(scopeList string) bool {
	return gitLabScopeMatch(scopeList, func(part string) bool {
		return part == "api" || part == "write_repository"
	})
}

// GitLabTokenPageURL is where the user mints a PAT. GitLab 16+ hosts it
// under /-/user_settings; an older self-hosted instance renders a redirect
// or a 404 the user can navigate from. The name/scopes query params prefill
// the creation form (GitLab 15.5+); an older instance ignores them.
// Full features (repos, MR, Issues, CI/CD pipelines, variables/secrets) need api.
func GitLabTokenPageURL(origin string) string {
	return strings.TrimSuffix(origin, "/") + "/-/user_settings/personal_access_tokens?name=MaClaw&scopes=api,read_user,read_repository,write_repository"
}

// ─────────────────────────────────────────────────────────────────────────────
// Project creation — namespace listing, name-availability probing, and
// create. These are the write-capable counterparts of FetchGitLabProjects,
// used by the cloud-agent / virtual-repository "create and bind" flows.
// Creating a project via the API needs the api scope; write_repository alone
// only covers clone and push.
// ─────────────────────────────────────────────────────────────────────────────

// GitLabNamespace is one namespace the token can see (GET /api/v4/namespaces):
// kind "user" is the account's personal namespace, "group" is a group the
// account belongs to. Creating inside a group additionally requires the
// group role that grants project creation; the create call surfaces the
// provider's refusal when it is missing.
type GitLabNamespace struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	FullPath string `json:"full_path"`
	Kind     string `json:"kind"`
}

// FetchGitLabNamespaces lists the personal namespace and groups the token
// can target for project creation.
func FetchGitLabNamespaces(ctx context.Context, origin, token string, limit int) ([]GitLabNamespace, error) {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	body, err := gitLabAPI(ctx, strings.TrimSuffix(origin, "/"), token, fmt.Sprintf("namespaces?per_page=%d", limit))
	if err != nil {
		return nil, err
	}
	var rows []GitLabNamespace
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("gitlab namespaces: parse response: %w", err)
	}
	out := rows[:0]
	for _, row := range rows {
		if strings.TrimSpace(row.FullPath) == "" || row.ID <= 0 {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

// gitLabAPIPost is the write counterpart of gitLabAPI: one authenticated
// POST with a JSON payload. Status mapping matches gitLabAPI (401 revoked,
// otherwise GitLab's own message), so callers add only their 2xx handling.
func gitLabAPIPost(ctx context.Context, origin, token, path string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("gitlab api: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", origin+"/api/v4/"+strings.TrimPrefix(path, "/"), bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("gitlab api: create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "MaClaw/1.0")

	resp, err := DoNoFollow(req)
	if err != nil {
		return nil, fmt.Errorf("gitlab api: request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, fmt.Errorf("gitlab api: read response: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("gitlab api: token is invalid or revoked (HTTP %d)", resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// GitLab answers 201 Created on a successful POST, so the whole 2xx
		// band is accepted here and the caller parses its own shape.
		return nil, gitLabHTTPError(resp.StatusCode, body)
	}
	return body, nil
}

// GitLabProjectNameStatus probes whether the full project path (for example
// "group/name") can still be created: HTTP 200 means it exists (taken), 404
// means the path is free. Anything else is an error, so a failed probe never
// reads as "available".
func GitLabProjectNameStatus(ctx context.Context, origin, token, fullPath string) (available bool, reason string, err error) {
	fullPath = strings.TrimSpace(fullPath)
	if fullPath == "" || strings.ContainsAny(fullPath, " ") {
		return false, "归属或仓库名格式无效", nil
	}
	probe := strings.TrimSuffix(origin, "/") + "/api/v4/projects/" + url.PathEscape(fullPath)
	req, err := http.NewRequestWithContext(ctx, "GET", probe, nil)
	if err != nil {
		return false, "", fmt.Errorf("gitlab project status: create request: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "MaClaw/1.0")

	resp, err := DoNoFollow(req)
	if err != nil {
		return false, "", fmt.Errorf("gitlab project status: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, "", fmt.Errorf("gitlab project status: read response: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return false, "该仓库已存在", nil
	case http.StatusNotFound:
		return true, "", nil
	case http.StatusUnauthorized:
		return false, "", fmt.Errorf("gitlab project status: token is invalid or revoked (HTTP %d)", resp.StatusCode)
	default:
		return false, "", gitLabHTTPError(resp.StatusCode, body)
	}
}

// GitLabCreatedProject is the subset of the create-project response the
// callers surface after a successful POST. DefaultBranch is empty for a
// repository without an initial commit.
type GitLabCreatedProject struct {
	PathWithNamespace string `json:"path_with_namespace"`
	WebURL            string `json:"web_url"`
	HTTPURLToRepo     string `json:"http_url_to_repo"`
	DefaultBranch     string `json:"default_branch"`
	Visibility        string `json:"visibility"`
}

// CreateGitLabProject creates a project in the namespace selected by the
// user (namespace_id comes from FetchGitLabNamespaces; the personal
// namespace is one of those rows). initReadme seeds an initial README commit
// so the fresh repository has a real default branch for the first push.
func CreateGitLabProject(ctx context.Context, origin, token, name, path string, namespaceID int64, private, initReadme bool) (*GitLabCreatedProject, error) {
	origin = strings.TrimSuffix(strings.TrimSpace(origin), "/")
	name = strings.TrimSpace(name)
	path = strings.TrimSpace(path)
	if name == "" || path == "" {
		return nil, fmt.Errorf("gitlab create project: 仓库名不能为空")
	}
	if namespaceID <= 0 {
		return nil, fmt.Errorf("gitlab create project: 缺少归属空间")
	}
	visibility := "public"
	if private {
		visibility = "private"
	}
	payload := map[string]any{
		"name":         name,
		"path":         path,
		"namespace_id": namespaceID,
		"visibility":   visibility,
	}
	if initReadme {
		payload["initialize_with_readme"] = true
	}
	body, err := gitLabAPIPost(ctx, origin, token, "projects", payload)
	if err != nil {
		if strings.Contains(err.Error(), "already been taken") || strings.Contains(err.Error(), "already exists") {
			return nil, fmt.Errorf("gitlab create project: 仓库名已被占用")
		}
		return nil, err
	}
	var created GitLabCreatedProject
	if err := json.Unmarshal(body, &created); err != nil {
		return nil, fmt.Errorf("gitlab create project: parse response: %w", err)
	}
	if created.PathWithNamespace == "" {
		created.PathWithNamespace = path
	}
	if created.HTTPURLToRepo == "" {
		created.HTTPURLToRepo = origin + "/" + created.PathWithNamespace + ".git"
	}
	return &created, nil
}

// GitLabScopesHaveCreate reports the token can create projects via the API:
// only the api scope grants POST /projects — write_repository covers clone
// and push but not creation. A stored empty scope list means the scope could
// not be read and stays optimistic, like GitLabScopesHaveRepo; the create
// call surfaces a real permission error anyway.
func GitLabScopesHaveCreate(scopeList string) bool {
	return GitLabScopesHaveAPI(scopeList)
}

// GitLabScopesHaveAPI reports the token carries full api access (required for
// MRs, issues, pipelines, CI/CD variables/secrets, webhooks and project
// settings). An empty stored scope list stays optimistic because older tokens
// without read_api cannot introspect themselves.
func GitLabScopesHaveAPI(scopeList string) bool {
	return gitLabScopeMatch(scopeList, func(part string) bool {
		return part == "api"
	})
}
