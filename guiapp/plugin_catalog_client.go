package guiapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
)

// pluginCatalogDo performs one catalog HTTP call and does not follow redirects.
// Tests replace it. Production uses the process proxy settings via the default client.
var pluginCatalogDo = func(req *http.Request) (*http.Response, error) {
	client := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client.Do(req)
}

type enterprisePluginVersion struct {
	ID                  string
	Name                string
	PackageURL          string
	Checksum            string
	Signature           string
	ApprovedPermissions string
	Found               bool
}

func listGoPluginCatalogRows(cfg corelib.AppConfig) ([]GoPluginCatalogRow, error) {
	order := []string{}
	byID := map[string]GoPluginCatalogRow{}
	add := func(row GoPluginCatalogRow) {
		if row.ID == "" {
			return
		}
		if prev, ok := byID[row.ID]; ok {
			if row.EnterpriseAuthorized {
				if prev.Owned {
					row.Owned = true
				}
				byID[row.ID] = row
			}
			return
		}
		order = append(order, row.ID)
		byID[row.ID] = row
	}
	if strings.TrimSpace(cfg.RemoteHubURL) != "" {
		rows, err := listEnterprisePluginRows(cfg)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row)
		}
	}
	if strings.TrimSpace(cfg.SkillMarketSessionBaseURL) != "" && strings.TrimSpace(cfg.SkillMarketSessionToken) != "" {
		rows, err := listHubCenterPluginRows(cfg)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			add(row)
		}
	}
	out := make([]GoPluginCatalogRow, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

func listEnterprisePluginRows(cfg corelib.AppConfig) ([]GoPluginCatalogRow, error) {
	body, err := pluginCatalogGET(strings.TrimRight(cfg.RemoteHubURL, "/")+"/api/capabilities?type=plugin", cfg.RemoteViewerToken)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Items []struct {
			ID                string `json:"id"`
			DisplayName       string `json:"display_name"`
			CapabilityID      string `json:"capability_id"`
			CurrentVersionKey string `json:"current_version_key"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil, err
	}
	rows := make([]GoPluginCatalogRow, 0, len(listed.Items))
	for _, item := range listed.Items {
		ver, err := readEnterprisePluginVersion(cfg, item.ID, item.CurrentVersionKey)
		if err != nil || !ver.Found || strings.TrimSpace(ver.PackageURL) == "" {
			continue
		}
		name := item.DisplayName
		if name == "" {
			name = item.CapabilityID
		}
		approved, _ := plugin.ParseApprovedPermissions(ver.ApprovedPermissions)
		rows = append(rows, GoPluginCatalogRow{
			ID:                   item.ID,
			Name:                 name,
			EnterpriseAuthorized: true,
			ApprovedPermissions:  approved,
		})
	}
	return rows, nil
}

func readEnterprisePluginVersion(cfg corelib.AppConfig, id, currentKey string) (enterprisePluginVersion, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.TrimSpace(cfg.RemoteHubURL) == "" {
		return enterprisePluginVersion{}, nil
	}
	endpoint := strings.TrimRight(cfg.RemoteHubURL, "/") + "/api/capabilities/" + url.PathEscape(id) + "/versions"
	body, err := pluginCatalogGET(endpoint, cfg.RemoteViewerToken)
	if err != nil {
		return enterprisePluginVersion{}, err
	}
	var listed struct {
		Items []struct {
			VersionKey          string          `json:"version_key"`
			PackageURL          string          `json:"package_url"`
			PackageChecksum     string          `json:"package_checksum"`
			PackageSignature    string          `json:"package_signature"`
			ApprovedPermissions json.RawMessage `json:"approved_permissions"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return enterprisePluginVersion{}, err
	}
	if len(listed.Items) == 0 {
		return enterprisePluginVersion{}, nil
	}
	pick := listed.Items[0]
	for _, item := range listed.Items {
		if currentKey != "" && item.VersionKey == currentKey {
			pick = item
			break
		}
	}
	approved := ""
	if len(pick.ApprovedPermissions) > 0 && string(pick.ApprovedPermissions) != "null" {
		approved = string(pick.ApprovedPermissions)
	}
	if strings.TrimSpace(pick.PackageURL) == "" {
		return enterprisePluginVersion{ID: id}, nil
	}
	return enterprisePluginVersion{
		ID:                  id,
		PackageURL:          pick.PackageURL,
		Checksum:            pick.PackageChecksum,
		Signature:           pick.PackageSignature,
		ApprovedPermissions: approved,
		Found:               true,
	}, nil
}

func listHubCenterPluginRows(cfg corelib.AppConfig) ([]GoPluginCatalogRow, error) {
	body, err := pluginCatalogGET(strings.TrimRight(cfg.SkillMarketSessionBaseURL, "/")+"/api/v1/plugins", cfg.SkillMarketSessionToken)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Items []GoPluginCatalogRow `json:"items"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil, err
	}
	return listed.Items, nil
}

func pluginCatalogGET(rawURL, token string) ([]byte, error) {
	resp, err := pluginCatalogRequest(http.MethodGet, rawURL, token, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("plugin catalog: %s", resp.Status)
	}
	return body, nil
}

func pluginCatalogRequest(method, rawURL, token string, payload []byte) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := pluginCatalogDo(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("plugin catalog: redirect refused")
	}
	return resp, nil
}

func (a *App) PurchaseGoPlugin(id string) (GoPluginInstallResult, error) {
	cfg := pluginHostConfig(a)
	if !pluginsFeatureEnabled(&cfg) {
		return GoPluginInstallResult{Error: "plugins_disabled"}, nil
	}
	if reason, blocked := cfg.CapabilityMarketPolicy.RejectNonEnterpriseInstall("hubcenter", cfg.RemoteHubURL); blocked {
		return GoPluginInstallResult{Error: reason}, nil
	}
	if strings.TrimSpace(cfg.SkillMarketSessionBaseURL) == "" || strings.TrimSpace(cfg.SkillMarketSessionToken) == "" {
		return GoPluginInstallResult{Error: "plugin catalog: sign in required"}, nil
	}
	endpoint := strings.TrimRight(cfg.SkillMarketSessionBaseURL, "/") + "/api/v1/plugins/" + url.PathEscape(strings.TrimSpace(id)) + "/purchase"
	resp, err := pluginCatalogRequest(http.MethodPost, endpoint, cfg.SkillMarketSessionToken, []byte("{}"))
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GoPluginInstallResult{Error: strings.TrimSpace(string(raw))}, nil
	}
	return GoPluginInstallResult{Name: id, Status: "purchased"}, nil
}

func (a *App) InstallGoPluginFromCatalog(req GoPluginCatalogInstallRequest) (GoPluginInstallResult, error) {
	cfg := pluginHostConfig(a)
	if !pluginsFeatureEnabled(&cfg) {
		return GoPluginInstallResult{Error: "plugins_disabled"}, nil
	}
	id := strings.TrimSpace(req.ID)
	reason, blocked := cfg.CapabilityMarketPolicy.RejectNonEnterpriseInstall("hubcenter", cfg.RemoteHubURL)
	var ent enterprisePluginVersion
	var entErr error
	if strings.TrimSpace(cfg.RemoteHubURL) != "" {
		current := enterpriseCurrentVersionKey(cfg, id)
		ent, entErr = readEnterprisePluginVersion(cfg, id, current)
		if entErr != nil {
			return GoPluginInstallResult{Error: entErr.Error()}, nil
		}
	}
	if blocked {
		if entErr != nil {
			return GoPluginInstallResult{Error: entErr.Error()}, nil
		}
		if !ent.Found {
			return GoPluginInstallResult{Error: reason}, nil
		}
		return a.installEnterprisePluginZip(cfg, req, ent)
	}
	if ent.Found {
		return a.installEnterprisePluginZip(cfg, req, ent)
	}
	return a.installHubCenterPluginZip(cfg, req, id)
}

func enterpriseCurrentVersionKey(cfg corelib.AppConfig, id string) string {
	body, err := pluginCatalogGET(strings.TrimRight(cfg.RemoteHubURL, "/")+"/api/capabilities?type=plugin", cfg.RemoteViewerToken)
	if err != nil {
		return ""
	}
	var listed struct {
		Items []struct {
			ID                string `json:"id"`
			CurrentVersionKey string `json:"current_version_key"`
		} `json:"items"`
	}
	if json.Unmarshal(body, &listed) != nil {
		return ""
	}
	for _, item := range listed.Items {
		if item.ID == id {
			return item.CurrentVersionKey
		}
	}
	return ""
}

func (a *App) installEnterprisePluginZip(cfg corelib.AppConfig, req GoPluginCatalogInstallRequest, ent enterprisePluginVersion) (GoPluginInstallResult, error) {
	downloadURL, err := enterprisePluginDownloadURL(cfg.RemoteHubURL, ent.ID, ent.PackageURL)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	resp, err := pluginCatalogRequest(http.MethodGet, downloadURL, cfg.RemoteViewerToken, nil)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	defer resp.Body.Close()
	zipBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GoPluginInstallResult{Error: "plugin catalog: enterprise download failed"}, nil
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/zip") {
		return GoPluginInstallResult{Error: "plugin catalog: enterprise download is not a zip"}, nil
	}
	if err := verifyPluginPackageIntegrity(zipBytes, ent.Checksum, ent.Signature, pluginPackageFingerprints(cfg)); err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	return a.stageCatalogPlugin(req, zipBytes, ent.ApprovedPermissions)
}

func enterprisePluginDownloadURL(hubURL, id, packageURL string) (string, error) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	want := "/api/v1/plugins/" + id + "/download"
	packageURL = strings.TrimSpace(packageURL)
	if packageURL == "" {
		return "", fmt.Errorf("plugin package url is missing")
	}
	if strings.HasPrefix(packageURL, "/") {
		if packageURL != want {
			return "", fmt.Errorf("plugin package url is not the enterprise download")
		}
		return hubURL + want, nil
	}
	parsed, err := url.Parse(packageURL)
	if err != nil {
		return "", err
	}
	hub, err := url.Parse(hubURL)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(parsed.Scheme, hub.Scheme) || !strings.EqualFold(parsed.Host, hub.Host) || parsed.Path != want {
		return "", fmt.Errorf("plugin package url is not the enterprise download")
	}
	return hubURL + want, nil
}

func (a *App) installHubCenterPluginZip(cfg corelib.AppConfig, req GoPluginCatalogInstallRequest, id string) (GoPluginInstallResult, error) {
	if strings.TrimSpace(cfg.SkillMarketSessionBaseURL) == "" || strings.TrimSpace(cfg.SkillMarketSessionToken) == "" {
		return GoPluginInstallResult{Error: "plugin catalog: sign in required"}, nil
	}
	base := strings.TrimRight(cfg.SkillMarketSessionBaseURL, "/")
	rows, err := listHubCenterPluginRows(cfg)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	var row GoPluginCatalogRow
	found := false
	for _, item := range rows {
		if item.ID == id {
			row = item
			found = true
			break
		}
	}
	if !found {
		return GoPluginInstallResult{Error: "plugin catalog: not found"}, nil
	}
	if row.Pricing != "free" && !row.Owned {
		purchased, err := a.PurchaseGoPlugin(id)
		if err != nil {
			return purchased, err
		}
		if purchased.Error != "" {
			return purchased, nil
		}
	}
	endpoint := base + "/api/v1/plugins/" + url.PathEscape(id) + "/download"
	resp, err := pluginCatalogRequest(http.MethodGet, endpoint, cfg.SkillMarketSessionToken, nil)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	defer resp.Body.Close()
	zipBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GoPluginInstallResult{Error: "plugin catalog: download failed"}, nil
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/zip") {
		return GoPluginInstallResult{Error: "plugin catalog: download is not a zip"}, nil
	}
	sum := resp.Header.Get("X-Maclaw-Package-Sha256")
	signature := resp.Header.Get("X-Maclaw-Package-Signature")
	approved := resp.Header.Get("X-Maclaw-Approved-Permissions")
	if err := verifyPluginPackageIntegrity(zipBytes, sum, signature, pluginPackageFingerprints(cfg)); err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	return a.stageCatalogPlugin(req, zipBytes, approved)
}

func (a *App) stageCatalogPlugin(req GoPluginCatalogInstallRequest, zipBytes []byte, approved string) (GoPluginInstallResult, error) {
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = string(plugin.ScopeUser)
	}
	userRoot, projectRoot := goModuleInstallRoots(req.ProjectDir)
	parent := userRoot
	if scope == string(plugin.ScopeProject) {
		parent = projectRoot
	}
	prepared, err := plugin.PrepareCatalogInstall(parent, scope, zipBytes, approved)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	a.emitGoPluginState(prepared.Name, prepared.Scope, prepared.Status)
	return GoPluginInstallResult{
		Name:          prepared.Name,
		Scope:         prepared.Scope,
		Root:          prepared.Root,
		SourceSHA256:  prepared.SourceSHA256,
		TrustRequired: prepared.TrustRequired,
		Permissions:   prepared.Permissions,
		Status:        prepared.Status,
		Channel:       "catalog",
	}, nil
}

// ConfirmGoPluginCatalog checks the tree hash and grants the frozen intersection.
// It does not ask the person to approve advanced permissions again.
func (a *App) ConfirmGoPluginCatalog(name, scope, sourceSHA256, projectDir string) (GoPluginInstallResult, error) {
	cfg := pluginHostConfig(a)
	if !pluginsFeatureEnabled(&cfg) {
		return GoPluginInstallResult{Error: "plugins_disabled"}, nil
	}
	root, err := a.goPluginRoot(name, scope, projectDir)
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	gotName, err := plugin.ConfirmCatalogTrust(root, scope, sourceSHA256, a.pluginTrust())
	if err != nil {
		return GoPluginInstallResult{Error: err.Error()}, nil
	}
	a.startGoModuleCompile(root, scope, true)
	return GoPluginInstallResult{
		Name:         gotName,
		Scope:        scope,
		Root:         root,
		SourceSHA256: sourceSHA256,
		Status:       plugin.StatusCompiling,
		Channel:      "catalog",
	}, nil
}
