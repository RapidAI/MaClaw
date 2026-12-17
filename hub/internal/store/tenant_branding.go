package store

import (
	"encoding/json"
	"net/url"
	"strings"
)

// ValidTenantLogoURL gates the tenant brand logo value wherever it leaves the
// hub: admin API writes, heartbeat capabilities toward Hub Center, and the
// public pages that render it. Any <img>-renderable https source qualifies
// (webp/png/jpg/svg — the extension is never restricted); http, non-URL
// values, oversized values, and credential-bearing URLs do not.
func ValidTenantLogoURL(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return true
	}
	if len(value) > 2048 || strings.ContainsAny(value, "\r\n\t") {
		return false
	}
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

// TenantLogoURL reads the brand logo URL out of a tenant's settings JSON and
// returns it only when it passes ValidTenantLogoURL.
func (t *Tenant) LogoURL() string {
	if t == nil {
		return ""
	}
	value, _ := t.SettingsLogoURL()
	value = strings.TrimSpace(value)
	if !ValidTenantLogoURL(value) {
		return ""
	}
	return value
}

// SettingsLogoURL reads the raw logo_url entry from the settings JSON without
// validation. Missing or malformed settings return an empty value.
func (t *Tenant) SettingsLogoURL() (string, bool) {
	if t == nil || strings.TrimSpace(t.SettingsJSON) == "" {
		return "", false
	}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(t.SettingsJSON), &settings); err != nil {
		return "", false
	}
	value, ok := settings["logo_url"].(string)
	return value, ok
}
