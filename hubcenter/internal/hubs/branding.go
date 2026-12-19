package hubs

import (
	"context"
	"net/url"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// defaultBrandingTenantID is the hub's default tenant: the first choice for
// the logo a hub advertises to Hub Center pages.
const defaultBrandingTenantID = "tenant_default"

// Branding is the tenant-facing brand a registered Hub advertises to the Hub
// Center pages (home landing, admin console). LogoURL points at an https
// <img> source (webp/png/jpg/svg — anything a browser can render); empty
// fields mean "no branding reported, callers keep their placeholder".
type Branding struct {
	TenantID   string `json:"tenant_id,omitempty"`
	TenantName string `json:"tenant_name,omitempty"`
	LogoURL    string `json:"logo_url,omitempty"`
	HubID      string `json:"hub_id,omitempty"`
	HubName    string `json:"hub_name,omitempty"`
}

// PublicBranding picks the brand shown on Hub Center pages. Hubs report their
// tenant logo map through the registration/heartbeat capabilities
// (tenant_logos); the preferred hub is the official public-fallback one — the
// same hub the admin console ranks first — otherwise the first non-disabled
// hub that advertises a logo.
func (s *Service) PublicBranding(ctx context.Context) Branding {
	if s == nil || s.hubs == nil {
		return Branding{}
	}
	items, err := s.ListHubs(ctx)
	if err != nil {
		return Branding{}
	}
	policies, _ := s.HubRegistrationPolicies(ctx)
	preferred := -1
	for i, hub := range items {
		if hubBrandingRank(hub) >= 90 {
			continue
		}
		if policy, ok := policies[hub.ID]; ok && hubIsBrandingPreferred(policy) {
			preferred = i
			break
		}
	}
	ordered := hubBrandingOrder(items, preferred)
	for _, hub := range ordered {
		if branding := hubBrandingFromCapabilities(hub); branding.LogoURL != "" {
			return branding
		}
	}
	return Branding{}
}

// hubBrandingOrder puts the policy-preferred hub first, then the remaining
// non-disabled hubs ranked by liveness and name, disabled hubs last.
func hubBrandingOrder(items []*store.HubInstance, preferred int) []*store.HubInstance {
	ordered := make([]*store.HubInstance, 0, len(items))
	if preferred >= 0 && preferred < len(items) && items[preferred] != nil {
		ordered = append(ordered, items[preferred])
	}
	type entry struct {
		hub  *store.HubInstance
		rank int
	}
	rest := make([]entry, 0, len(items))
	for i, hub := range items {
		if hub == nil || i == preferred {
			continue
		}
		rest = append(rest, entry{hub: hub, rank: hubBrandingRank(hub)})
	}
	sort.SliceStable(rest, func(a, b int) bool {
		if rest[a].rank != rest[b].rank {
			return rest[a].rank < rest[b].rank
		}
		return strings.ToLower(strings.TrimSpace(rest[a].hub.Name)) < strings.ToLower(strings.TrimSpace(rest[b].hub.Name))
	})
	for _, item := range rest {
		ordered = append(ordered, item.hub)
	}
	return ordered
}

func hubBrandingRank(hub *store.HubInstance) int {
	if hub == nil || hub.IsDisabled {
		return 90
	}
	switch strings.ToLower(strings.TrimSpace(hub.Status)) {
	case "online":
		return 0
	case "pending_confirmation":
		return 5
	default:
		return 8
	}
}

func hubIsBrandingPreferred(policy HubRegistrationPolicyConfig) bool {
	if !strings.EqualFold(strings.TrimSpace(policy.HubOrigin), "official") {
		return false
	}
	for _, tenant := range policy.Tenants {
		if !tenant.IsPublicFallback || strings.EqualFold(strings.TrimSpace(tenant.Status), "disabled") {
			continue
		}
		scope := strings.TrimSpace(tenant.SignupScope)
		if scope == "" || strings.EqualFold(scope, "inherit") {
			scope = strings.TrimSpace(policy.DefaultSignupScope)
		}
		if strings.EqualFold(scope, "public") {
			return true
		}
	}
	return false
}

// hubBrandingFromCapabilities reads tenant_logos/tenant_names out of the
// hub's reported capabilities. The default tenant wins; otherwise the
// smallest tenant id keeps the pick deterministic.
func hubBrandingFromCapabilities(hub *store.HubInstance) Branding {
	if hub == nil {
		return Branding{}
	}
	caps := hubCapabilitiesSlimOrFull(hub)
	logos := hubStringCapabilityMap(caps["tenant_logos"])
	if len(logos) == 0 {
		return Branding{}
	}
	tenantID := defaultBrandingTenantID
	if _, ok := logos[tenantID]; !ok {
		keys := make([]string, 0, len(logos))
		for key := range logos {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		tenantID = keys[0]
	}
	logoURL := validPublicLogoURL(logos[tenantID])
	if logoURL == "" {
		return Branding{}
	}
	names := hubStringCapabilityMap(caps["tenant_names"])
	return Branding{TenantID: tenantID, TenantName: names[tenantID], LogoURL: logoURL, HubID: hub.ID, HubName: strings.TrimSpace(hub.Name)}
}

// hubStringCapabilityMap normalizes a JSON-decoded string map. JSON object
// keys always decode to strings, but tolerate numeric-ish values gracefully.
func hubStringCapabilityMap(value any) map[string]string {
	out := map[string]string{}
	typed, ok := value.(map[string]any)
	if !ok {
		return out
	}
	for key, raw := range typed {
		text, ok := raw.(string)
		if !ok {
			continue
		}
		text = strings.TrimSpace(text)
		key = strings.TrimSpace(key)
		if text == "" || key == "" {
			continue
		}
		out[key] = text
	}
	return out
}

// validPublicLogoURL only admits https URLs without userinfo: the value is
// rendered on public pages, so a non-https or credential-bearing source must
// never reach it (the hub side applies the same gate before reporting).
func validPublicLogoURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, "\r\n\t") {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return value
}
