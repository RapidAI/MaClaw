package guiapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// HubToolPolicies is the desktop-facing projection of the tenant's MaClaw GUI
// tool policy endpoint. Missing or older-Hub responses default to all enabled.
type HubToolPolicies struct {
	TenantID      string   `json:"tenant_id,omitempty"`
	DisabledTools []string `json:"disabled_tools"`
	Error         string   `json:"error,omitempty"`
}

// exemptToolKeys are always enabled in MaClaw GUI and can never be suppressed
// by Hub policy.
var exemptToolKeys = map[string]struct{}{
	"virtual-repository": {},
	"github-repo-maint":  {},
	"survey":             {},
	"meeting":            {},
	"browser-extension":  {},
	"vscode":             {},
	"vscode-ext":         {},
}

func filterExemptToolKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		if _, exempt := exemptToolKeys[key]; exempt {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// GetHubToolPolicies fetches the active tenant's disabled tool keys from Hub.
// When the Hub is not configured, older (404), or unreachable, it returns an
// empty disabled list with Error set when a request failed.
func (a *App) GetHubToolPolicies() HubToolPolicies {
	cfg, err := a.LoadConfig()
	if err != nil {
		return HubToolPolicies{DisabledTools: []string{}, Error: "config load failed"}
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
	viewerToken := strings.TrimSpace(cfg.RemoteViewerToken)
	if hubURL == "" || viewerToken == "" {
		return HubToolPolicies{DisabledTools: []string{}}
	}
	data, err := a.getHubJSON(hubURL, viewerToken, "/api/me/tool-policies")
	if err != nil {
		if statusErr, ok := err.(veHubStatusError); ok && statusErr.statusCode == http.StatusNotFound {
			return HubToolPolicies{DisabledTools: []string{}}
		}
		return HubToolPolicies{DisabledTools: []string{}, Error: fmt.Sprintf("hub request failed: %v", err)}
	}
	var resp HubToolPolicies
	if err := json.Unmarshal(data, &resp); err != nil {
		return HubToolPolicies{DisabledTools: []string{}, Error: "invalid response from hub"}
	}
	resp.DisabledTools = filterExemptToolKeys(resp.DisabledTools)
	return resp
}
