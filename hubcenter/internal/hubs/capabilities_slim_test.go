package hubs

import (
	"testing"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestParseStoredCapabilitiesSlimStillRejectsMalformedHeavyValues(t *testing.T) {
	for _, raw := range []string{
		`{"user_emails":[}`,
		`{"user_emails":["a@example.com"`,
		`{"tenant_user_emails":{"tenant_a":}}`,
		`{"tenant_admin_emails":{"tenant_a":["a@example.com"]},"user_count":}`,
	} {
		if _, ok := parseStoredCapabilitiesSlim(raw); ok {
			t.Fatalf("parseStoredCapabilitiesSlim(%q) = ok, want fallback", raw)
		}
	}
	parsed, ok := parseStoredCapabilitiesSlim(`{"user_count":2,"user_emails":[1,2,3],"tenant_admin_emails":{"tenant_a":["admin@example.com"]}}`)
	if !ok {
		t.Fatal("parseStoredCapabilitiesSlim rejected valid stored capabilities")
	}
	if parsed.values["user_count"] != float64(2) {
		t.Fatalf("user_count = %#v, want float64(2)", parsed.values["user_count"])
	}
	if !parsed.heavyPresent["user_emails"] || !parsed.heavyPresent["tenant_admin_emails"] {
		t.Fatalf("heavy presence = %#v, want user_emails and tenant_admin_emails", parsed.heavyPresent)
	}
	if _, leaked := parsed.values["user_emails"]; leaked {
		t.Fatalf("heavy list leaked into slim values: %#v", parsed.values)
	}
}

func TestReadOnlyCapabilityReadersSkipHeavyLists(t *testing.T) {
	raw := `{
		"supports_tools": ["chat"],
		"user_count": 2,
		"tenant_user_counts": {"tenant_a": 2},
		"user_emails": ["a@example.com", "b@example.com"],
		"tenant_user_emails": {"tenant_a": ["a@example.com", "b@example.com"]},
		"tenant_admin_emails": {"tenant_a": ["admin@example.com"]},
		"tenant_names": {"tenant_a": "Acme"},
		"tenant_logos": {"tenant_a": "https://cdn.example/logo.png"},
		"tenant_domain_source": "configured",
		"tenant_domains": {"tenant_a": ["acme.example"]},
		"corporate_email_domain": "corp.example",
		"corporate_email_domains": ["corp.example"],
		"corporate_email_domain_source": "configured",
		"machine_count": 3
	}`
	hub := &store.HubInstance{ID: "hub_read_slim", Name: "Read Slim Hub", CapabilitiesJSON: raw}

	branding := hubBrandingFromCapabilities(hub)
	if branding.TenantID != "tenant_a" || branding.TenantName != "Acme" || branding.LogoURL != "https://cdn.example/logo.png" {
		t.Fatalf("branding = %+v, want tenant_a/Acme logo", branding)
	}
	if domains := hubCorporateDomains(hub); len(domains) != 1 || domains[0] != "corp.example" {
		t.Fatalf("corporate domains = %#v, want [corp.example]", domains)
	}
	if got := hubUserCount(hub, 0); got != 2 {
		t.Fatalf("hubUserCount = %d, want 2", got)
	}
	if got := hubMachineCount(hub); got != 3 {
		t.Fatalf("hubMachineCount = %d, want 3", got)
	}
	tenantDomains := tenantDomainCapabilityMap(hubCapabilitiesSlimOrFull(hub))
	if domains := tenantDomains["tenant_a"]; len(domains) != 1 || domains[0] != "acme.example" {
		t.Fatalf("tenant domains = %#v, want [acme.example]", tenantDomains)
	}

	malformed := &store.HubInstance{ID: "hub_read_malformed", CapabilitiesJSON: "{"}
	if branding := hubBrandingFromCapabilities(malformed); branding.LogoURL != "" || branding.HubID != "" {
		t.Fatalf("malformed branding = %+v, want zero", branding)
	}
	if got := hubUserCount(malformed, 7); got != 7 {
		t.Fatalf("malformed hubUserCount = %d, want fallback 7", got)
	}
	if got := hubMachineCount(malformed); got != 0 {
		t.Fatalf("malformed hubMachineCount = %d, want 0", got)
	}
	if domains := hubCorporateDomains(malformed); len(domains) != 0 {
		t.Fatalf("malformed corporate domains = %#v, want empty", domains)
	}
}
