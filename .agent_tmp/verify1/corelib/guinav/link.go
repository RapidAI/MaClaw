// Package guinav is the allowlist of MaClaw GUI pages a pinned banner can open.
//
// A feature link is maclaw://nav/<id>. Hub and HubCenter store that string in
// link_url. The desktop client opens the page; it does not hand the string to
// the system browser. http(s) links stay external.
package guinav

import (
	"net/url"
	"strings"
)

// LinkPrefix is the banner target for an in-app feature page.
const LinkPrefix = "maclaw://nav/"

// features is the left-rail pages a pinned banner can open, in picker order.
// settings-<tab> opens that settings tab with the category rail visible.
// settings-llm-providers opens LLM Config and the provider-management dialog.
// settings-pet-store opens Pet settings and the Pet Store dialog.
// companion opens the file-companion window. online-update runs the About
// page update check. checkin runs the sidebar daily check-in.
// create-task is the banner action that starts a task. The bare id is not a
// page: only ParseCreateTask's query form is stored. The admin forms and the
// desktop client repeat these ids. A drift test checks those copies.
var features = []string{
	"workbench",
	"tasks",
	"create-task",
	"apps",
	"experts",
	"workflows",
	"tools",
	"employees",
	"skills",
	"mcp",
	"plugins",
	"files",
	"knowledge",
	"companion",
	"latex-templates",
	"im",
	"email",
	"github",
	"hardware",
	"settings",
	"settings-general",
	"settings-proxy",
	"settings-ui",
	"settings-pet",
	"settings-pet-store",
	"settings-programming",
	"settings-latex",
	"settings-ppt-styles",
	"settings-pdf-styles",
	"settings-search",
	"settings-llm",
	"settings-llm-providers",
	"settings-llm-cache",
	"settings-embedding",
	"settings-memory",
	"settings-bot-catalog",
	"settings-agent-group",
	"settings-shared-pages",
	"settings-knowledge",
	"settings-mis",
	"settings-migration",
	"settings-employees",
	"settings-im",
	"settings-email",
	"settings-github",
	"settings-cloud-agent",
	"settings-hardware",
	"settings-redeem",
	"settings-token-bank",
	"settings-security",
	"settings-system",
	"settings-assets",
	"checkin",
	"bots",
	"about",
	"online-update",
}

var featureSet map[string]struct{}

func init() {
	featureSet = make(map[string]struct{}, len(features))
	for _, id := range features {
		featureSet[id] = struct{}{}
	}
}

// IDs returns a copy of the feature ids in picker order.
func IDs() []string {
	out := make([]string, len(features))
	copy(out, features)
	return out
}

// URL is the canonical link for a known id. An unknown id returns "".
func URL(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if _, ok := featureSet[id]; !ok || id == createTaskID {
		return ""
	}
	return LinkPrefix + id
}

// Parse returns the feature id of a maclaw://nav/<id> link.
// The scheme and host are case-insensitive. A query, fragment, userinfo,
// or extra path segment is rejected. http(s) URLs are not feature links.
func Parse(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" {
		return "", false
	}
	if !strings.EqualFold(parsed.Scheme, "maclaw") || !strings.EqualFold(parsed.Host, "nav") {
		return "", false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	id := strings.ToLower(strings.Trim(parsed.Path, "/"))
	if id == "" || strings.ContainsAny(id, "/\\?#") {
		return "", false
	}
	if _, ok := featureSet[id]; !ok || id == createTaskID {
		return "", false
	}
	return id, true
}

// Canonical accepts an empty string, an http(s) URL, or a feature link.
// A feature link is rewritten to maclaw://nav/<id>. Anything else is rejected
// so a javascript: or other scheme cannot be stored as a banner target.
func Canonical(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if createTaskLink(raw) {
		task, ok := ParseCreateTask(raw)
		if !ok {
			return "", false
		}
		return FormatCreateTask(task)
	}
	if id, ok := Parse(raw); ok {
		return URL(id), true
	}
	if !externalHTTP(raw) {
		return "", false
	}
	return raw, true
}

// createTaskLink reports a maclaw://nav/create-task URL, including one whose
// query is still invalid. Canonical must not treat that string as an http link.
func createTaskLink(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "maclaw") || !strings.EqualFold(parsed.Host, "nav") {
		return false
	}
	return strings.ToLower(strings.Trim(parsed.Path, "/")) == createTaskID
}

// externalHTTP is an http(s) URL with a host. A bare "https://" prefix is not
// enough: the banner opens that string in the system browser.
func externalHTTP(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n\\") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	return !strings.ContainsAny(parsed.Host, " \t\r\n\\")
}
