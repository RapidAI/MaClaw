package entry

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// referenceTenantIDForHubEmail is the original per-email parse of a hub's
// capability document. It stays in the test as the behavior reference for the
// parsed lookup that replaced it.
func referenceTenantIDForHubEmail(hub *store.HubInstance, email string) string {
	email = strings.TrimSpace(strings.ToLower(email))
	if hub == nil || email == "" || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
		return ""
	}
	var caps map[string]any
	if err := json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps); err != nil {
		return ""
	}
	tenantEmails, ok := capabilityStringListMap(caps["tenant_user_emails"])
	if !ok {
		return ""
	}
	for rawTenantID, rawEmails := range tenantEmails {
		tenantID := normalizeCapabilityTenantID(rawTenantID)
		if tenantID == "" {
			continue
		}
		for _, rawEmail := range rawEmails {
			if strings.TrimSpace(strings.ToLower(rawEmail)) == email {
				return tenantID
			}
		}
	}
	return ""
}

// The route snapshot asks for the tenant of every email a hub owns. The
// parsed lookup must answer exactly like the per-email parse it replaced.
func TestParseHubCapabilitiesMatchesThePerEmailParse(t *testing.T) {
	hub := &store.HubInstance{
		ID: "hub_caps",
		CapabilitiesJSON: `{
			"user_emails":["Plain@Example.com","plain@example.com"],
			"tenant_user_emails":{
				"tenant_a":["Alice@Example.com","bob@example.com"],
				"tenant_default":["default@example.com"]
			},
			"tenant_names":{"tenant_a":"Tenant A","tenant_default":"Default"}
		}`,
	}
	caps := parseHubCapabilities(hub)
	for _, email := range []string{
		"alice@example.com", "ALICE@example.com", "bob@example.com",
		"default@example.com", "plain@example.com", "missing@example.com", "",
	} {
		want := referenceTenantIDForHubEmail(hub, email)
		if got := caps.tenantForEmail(email); got != want {
			t.Fatalf("tenantForEmail(%q) = %q, want %q", email, got, want)
		}
	}
	if got := caps.tenantName("tenant_a"); got != "Tenant A" {
		t.Fatalf("tenantName(tenant_a) = %q, want %q", got, "Tenant A")
	}
	if got := caps.tenantName("tenant_missing"); got != "" {
		t.Fatalf("tenantName(tenant_missing) = %q, want empty", got)
	}
	emails := append([]string(nil), caps.inventoryEmails()...)
	sort.Strings(emails)
	want := []string{"alice@example.com", "bob@example.com", "default@example.com", "plain@example.com"}
	if len(emails) != len(want) {
		t.Fatalf("inventory emails = %v, want %v", emails, want)
	}
	for i := range want {
		if emails[i] != want[i] {
			t.Fatalf("inventory emails = %v, want %v", emails, want)
		}
	}
}

// A hub whose capability document cannot be parsed must answer like a hub
// that reports no owner at all.
func TestParseHubCapabilitiesToleratesAnUnparsableDocument(t *testing.T) {
	caps := parseHubCapabilities(&store.HubInstance{ID: "hub_broken", CapabilitiesJSON: "{"})
	if got := caps.tenantForEmail("alice@example.com"); got != "" {
		t.Fatalf("tenantForEmail = %q, want empty", got)
	}
	if got := caps.tenantName("tenant_a"); got != "" {
		t.Fatalf("tenantName = %q, want empty", got)
	}
	if got := caps.inventoryEmails(); len(got) != 0 {
		t.Fatalf("inventory emails = %v, want none", got)
	}
}

// The snapshot builder resolves a link's tenant from the hub's capability
// document when the link itself does not name one.
func TestBuildRouteSnapshotFromItemsResolvesTheTenantFromHubCapabilities(t *testing.T) {
	hub := &store.HubInstance{
		ID:               "hub_a",
		Status:           "online",
		CapabilitiesJSON: `{"tenant_user_emails":{"tenant_a":["alice@example.com"]}}`,
	}
	link := &store.HubUserLink{ID: "hul_1", HubID: "hub_a", Email: "Alice@Example.com"}
	snap := buildRouteSnapshotFromItems(
		[]*store.HubInstance{hub},
		[]*store.HubUserLink{link},
		nil, nil, nil, nil, false,
	)
	candidates := snap.emailRoutes["alice@example.com"]
	if len(candidates) != 1 {
		t.Fatalf("email routes = %+v, want one candidate", candidates)
	}
	if candidates[0].tenantID != "tenant_a" {
		t.Fatalf("candidate tenant = %q, want %q", candidates[0].tenantID, "tenant_a")
	}
}

// BenchmarkBuildRouteSnapshotFromItemsWithManyEmails measures a snapshot over
// one hub that owns a large user inventory.
func BenchmarkBuildRouteSnapshotFromItemsWithManyEmails(b *testing.B) {
	emails := make([]string, 0, 400)
	for i := 0; i < 400; i++ {
		emails = append(emails, fmt.Sprintf("user%d@example.com", i))
	}
	caps, err := json.Marshal(map[string]any{
		"user_emails": emails,
		"tenant_user_emails": map[string][]string{
			"tenant_a": emails,
		},
	})
	if err != nil {
		b.Fatalf("marshal capabilities: %v", err)
	}
	hub := &store.HubInstance{ID: "hub_a", Status: "online", CapabilitiesJSON: string(caps)}
	links := make([]*store.HubUserLink, 0, len(emails))
	for i, email := range emails {
		links = append(links, &store.HubUserLink{ID: fmt.Sprintf("hul_%d", i), HubID: "hub_a", Email: email})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buildRouteSnapshotFromItems([]*store.HubInstance{hub}, links, nil, nil, nil, nil, false)
	}
}

// BenchmarkReferenceTenantLookupPerEmail is the cost the parsed lookup
// replaced: the capability document parsed again for every email.
func BenchmarkReferenceTenantLookupPerEmail(b *testing.B) {
	emails := make([]string, 0, 400)
	for i := 0; i < 400; i++ {
		emails = append(emails, fmt.Sprintf("user%d@example.com", i))
	}
	caps, err := json.Marshal(map[string]any{
		"user_emails": emails,
		"tenant_user_emails": map[string][]string{
			"tenant_a": emails,
		},
	})
	if err != nil {
		b.Fatalf("marshal capabilities: %v", err)
	}
	hub := &store.HubInstance{ID: "hub_a", Status: "online", CapabilitiesJSON: string(caps)}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, email := range emails {
			_ = referenceTenantIDForHubEmail(hub, email)
		}
	}
}
