package hubs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func inventoryTestCapabilities() map[string]any {
	caps := map[string]any{
		"supports_tools":                  []string{"chat"},
		"user_count":                      2,
		"user_emails":                     []string{"a@example.com", "b@example.com"},
		"tenant_user_counts":              map[string]int{"tenant_a": 2},
		"tenant_user_emails":              map[string][]string{"tenant_a": {"a@example.com", "b@example.com"}},
		"tenant_admin_emails":             map[string][]string{"tenant_a": {"admin@example.com"}},
		"tenant_admin_counts":             map[string]int{"tenant_a": 1},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
	}
	caps["capabilities_digest"] = CapabilityInventoryDigest(caps)
	return caps
}

func TestApplyHubInventoryStoresFullCapabilitiesAndSlimHeartbeatMerges(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_inventory_shard", OwnerEmail: "owner@example.com", Name: "Shard Hub",
		BaseURL: "https://shard.example.com", Host: "shard.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	full := inventoryTestCapabilities()
	digest := full["capabilities_digest"].(string)
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", digest, full); err != nil {
		t.Fatalf("ApplyHubInventory: %v", err)
	}
	stored, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload hub: %v", err)
	}
	storedCaps := hubCapabilities(stored)
	if emails, _ := storedCaps["user_emails"].([]any); len(emails) != 2 {
		t.Fatalf("stored user_emails = %#v, want 2 entries", storedCaps["user_emails"])
	}

	// A slim heartbeat (heavy lists omitted) must merge the stored lists
	// back instead of clearing the inventory, and must keep the canonical
	// capabilities JSON unchanged.
	slim := map[string]any{
		"supports_tools":                  []string{"chat"},
		"user_count":                      2,
		"tenant_user_counts":              map[string]int{"tenant_a": 2},
		"tenant_admin_counts":             map[string]int{"tenant_a": 1},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
		"capabilities_digest":             digest,
		InventoryShardedCapabilityKey:     true,
	}
	accept := true
	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: stored.BaseURL, Host: stored.Host, Port: stored.Port,
		Visibility: stored.Visibility, EnrollmentMode: stored.EnrollmentMode,
		AcceptPublicSignup: &accept, Capabilities: slim,
	}); err != nil {
		t.Fatalf("slim heartbeat: %v", err)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub: %v", err)
	}
	afterCaps := hubCapabilities(after)
	if emails, _ := afterCaps["user_emails"].([]any); len(emails) != 2 {
		t.Fatalf("slim heartbeat cleared user_emails: %#v", afterCaps["user_emails"])
	}
	if _, ok := afterCaps["tenant_user_emails"]; !ok {
		t.Fatalf("slim heartbeat cleared tenant_user_emails: %#v", afterCaps)
	}
	if _, marked := afterCaps[InventoryShardedCapabilityKey]; marked {
		t.Fatalf("inventory_sharded marker must not be persisted: %#v", afterCaps)
	}
}

func TestApplyHubInventoryRejectsDigestMismatch(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{ID: "hub_inventory_bad_digest", OwnerEmail: "owner@example.com", Name: "Bad Digest", BaseURL: "https://bad.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	caps := inventoryTestCapabilities()
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", strings.Repeat("0", 64), caps); err == nil {
		t.Fatal("ApplyHubInventory accepted a mismatched digest")
	}
	raw, _ := json.Marshal(caps)
	if len(raw) == 0 {
		t.Fatal("unexpected empty capabilities")
	}
}

func TestMergeShardedHeartbeatCapabilitiesReportsMissingInventory(t *testing.T) {
	incoming := map[string]any{"user_count": 1, InventoryShardedCapabilityKey: true}
	merged, ok := mergeShardedHeartbeatCapabilities(incoming, map[string]any{"supports_tools": []string{"chat"}})
	if ok {
		t.Fatal("expected missing inventory to report ok=false")
	}
	if _, marked := merged[InventoryShardedCapabilityKey]; marked {
		t.Fatalf("marker leaked into merged capabilities: %#v", merged)
	}
}

// The Hub and HubCenter compute the inventory digest independently; both
// packages must agree on this fixed vector so a Hub upload can never fail
// digest verification after a refactor of either copy.
func TestCapabilityInventoryDigestMatchesSharedVector(t *testing.T) {
	const want = "19f2903440e46739b7339d76a1d47a035c5b7149a9a876905cc63e68394a2c93"
	caps := map[string]any{
		"supports_tools":                  []string{"chat", "embed"},
		"user_count":                      3,
		"user_emails":                     []string{"a@example.com", "b@example.com", "c@example.com"},
		"tenant_user_counts":              map[string]int{"tenant_a": 2, "tenant_b": 1},
		"tenant_admin_counts":             map[string]int{"tenant_a": 1},
		"tenant_admin_emails":             map[string][]string{"tenant_a": {"admin@example.com"}},
		"tenant_user_emails":              map[string][]string{"tenant_a": {"a@example.com", "b@example.com"}, "tenant_b": {"c@example.com"}},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
	}
	if got := CapabilityInventoryDigest(caps); got != want {
		t.Fatalf("digest = %q, want %q", got, want)
	}
	withDigest := make(map[string]any, len(caps)+1)
	for key, value := range caps {
		withDigest[key] = value
	}
	withDigest["capabilities_digest"] = "stale-value"
	if got := CapabilityInventoryDigest(withDigest); got != want {
		t.Fatalf("digest with capabilities_digest present = %q, want %q", got, want)
	}
}

func digestOnlyTestCapabilities(full map[string]any) map[string]any {
	digest, _ := full["capabilities_digest"].(string)
	// Compare against JSON-decoded stored capabilities (float64 numbers, map
	// values of type map[string]any) so these tests exercise the slim decode
	// fast path, not its full-decode fallback.
	return map[string]any{
		"supports_tools":                  []any{"chat"},
		"user_count":                      float64(2),
		"tenant_user_counts":              map[string]any{"tenant_a": float64(2)},
		"tenant_admin_counts":             map[string]any{"tenant_a": float64(1)},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
		"capabilities_digest":             digest,
		InventoryShardedCapabilityKey:     true,
	}
}

func TestDigestOnlyHeartbeatRestoresStoredInventoryAndReportsSupport(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_inventory_digest", OwnerEmail: "owner@example.com", Name: "Digest Hub",
		BaseURL: "https://digest.example.com", Host: "digest.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	full := inventoryTestCapabilities()
	digest := full["capabilities_digest"].(string)
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", digest, full); err != nil {
		t.Fatalf("ApplyHubInventory: %v", err)
	}
	before, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || before == nil {
		t.Fatalf("reload hub: %v", err)
	}
	result, err := svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: before.BaseURL, Host: before.Host, Port: before.Port,
		Visibility: before.Visibility, EnrollmentMode: before.EnrollmentMode,
		Capabilities: digestOnlyTestCapabilities(full), InventoryDigestOnly: true,
	})
	if err != nil {
		t.Fatalf("digest-only heartbeat: %v", err)
	}
	if result == nil || result.InventoryResendRequired {
		t.Fatalf("digest-only heartbeat result = %+v, want no resend", result)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub: %v", err)
	}
	if after.CapabilitiesJSON != before.CapabilitiesJSON {
		t.Fatalf("digest-only heartbeat rewrote stored capabilities:\nbefore=%s\nafter=%s", before.CapabilitiesJSON, after.CapabilitiesJSON)
	}
	afterCaps := hubCapabilities(after)
	if emails, _ := afterCaps["user_emails"].([]any); len(emails) != 2 {
		t.Fatalf("stored user_emails = %#v, want 2 entries", afterCaps["user_emails"])
	}
	for _, key := range []string{InventoryShardedCapabilityKey, "inventory_digest_only"} {
		if _, marked := afterCaps[key]; marked {
			t.Fatalf("marker %s persisted: %#v", key, afterCaps)
		}
	}
	if afterCaps["capabilities_digest"] != digest {
		t.Fatalf("stored digest = %v, want %s", afterCaps["capabilities_digest"], digest)
	}
}

func TestDigestOnlyHeartbeatRequestsResendWhenStoredInventoryMissingOrStale(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_inventory_digest_missing", OwnerEmail: "owner@example.com", Name: "Missing Inventory Hub",
		BaseURL: "https://missing.example.com", Host: "missing.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	full := inventoryTestCapabilities()
	result, err := svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: hub.BaseURL, Host: hub.Host, Port: hub.Port,
		Visibility: hub.Visibility, EnrollmentMode: hub.EnrollmentMode,
		Capabilities: digestOnlyTestCapabilities(full), InventoryDigestOnly: true,
	})
	if err != nil {
		t.Fatalf("digest-only heartbeat without stored inventory: %v", err)
	}
	if result == nil || !result.InventoryResendRequired {
		t.Fatalf("missing stored inventory must request resend: %+v", result)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub: %v", err)
	}
	if after.CapabilitiesJSON != "" {
		t.Fatalf("missing stored row was overwritten by a digest-only heartbeat: %s", after.CapabilitiesJSON)
	}

	digest := full["capabilities_digest"].(string)
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", digest, full); err != nil {
		t.Fatalf("ApplyHubInventory: %v", err)
	}
	storedBefore, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || storedBefore == nil {
		t.Fatalf("reload stored hub: %v", err)
	}
	stale := digestOnlyTestCapabilities(full)
	stale["capabilities_digest"] = strings.Repeat("a", 64)
	result, err = svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: storedBefore.BaseURL, Host: storedBefore.Host, Port: storedBefore.Port,
		Visibility: storedBefore.Visibility, EnrollmentMode: storedBefore.EnrollmentMode,
		Capabilities: stale, InventoryDigestOnly: true,
	})
	if err != nil {
		t.Fatalf("stale digest-only heartbeat: %v", err)
	}
	if result == nil || !result.InventoryResendRequired {
		t.Fatalf("stale digest must request resend: %+v", result)
	}
	after, err = st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub after stale digest: %v", err)
	}
	if after.CapabilitiesJSON != storedBefore.CapabilitiesJSON {
		t.Fatalf("stale digest heartbeat rewrote stored capabilities:\nbefore=%s\nafter=%s", storedBefore.CapabilitiesJSON, after.CapabilitiesJSON)
	}
}
func TestShardedHeartbeatWithoutStoredInventoryRequestsResend(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_inventory_sharded_missing", OwnerEmail: "owner@example.com", Name: "Sharded Missing Hub",
		BaseURL: "https://sharded-missing.example.com", Host: "sharded-missing.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	result, err := svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: hub.BaseURL, Host: hub.Host, Port: hub.Port,
		Visibility: hub.Visibility, EnrollmentMode: hub.EnrollmentMode,
		Capabilities: map[string]any{
			"supports_tools":              []string{"chat"},
			"user_count":                  1,
			InventoryShardedCapabilityKey: true,
		},
	})
	if err != nil {
		t.Fatalf("sharded heartbeat without stored inventory: %v", err)
	}
	if result == nil || !result.InventoryResendRequired {
		t.Fatalf("sharded heartbeat without stored inventory must request resend: %+v", result)
	}
}

func TestCapabilitiesJSONEqual(t *testing.T) {
	sharedEmails := []any{"a@example.com", "b@example.com"}
	cases := []struct {
		name  string
		left  map[string]any
		right map[string]any
		want  bool
	}{
		{"identical maps", map[string]any{"user_count": float64(2), "supports_tools": []any{"chat"}}, map[string]any{"user_count": float64(2), "supports_tools": []any{"chat"}}, true},
		{"empty maps", map[string]any{}, map[string]any{}, true},
		{"decoded list matches typed slice", map[string]any{"user_emails": []any{"a", "b"}}, map[string]any{"user_emails": []string{"a", "b"}}, true},
		{"typed slice matches decoded list", map[string]any{"user_emails": []string{"a", "b"}}, map[string]any{"user_emails": []any{"a", "b"}}, true},
		{"int matches decoded float", map[string]any{"user_count": 2}, map[string]any{"user_count": float64(2)}, true},
		{"float matches int within exact range", map[string]any{"user_count": float64(3)}, map[string]any{"user_count": int64(3)}, true},
		{"large int and float are not proven equal", map[string]any{"n": int64(1) << 60}, map[string]any{"n": float64(int64(1) << 60)}, false},
		{"different number", map[string]any{"user_count": 2}, map[string]any{"user_count": float64(3)}, false},
		{"number vs string", map[string]any{"user_count": 2}, map[string]any{"user_count": "2"}, false},
		{"bool vs string", map[string]any{"flag": true}, map[string]any{"flag": "true"}, false},
		{"nil value equals nil value", map[string]any{"x": nil}, map[string]any{"x": nil}, true},
		{"nil vs empty string", map[string]any{"x": nil}, map[string]any{"x": ""}, false},
		{"missing key", map[string]any{"a": "x", "b": "y"}, map[string]any{"a": "x"}, false},
		{"extra key", map[string]any{"a": "x"}, map[string]any{"a": "x", "b": "y"}, false},
		{"list length differs", map[string]any{"user_emails": []any{"a"}}, map[string]any{"user_emails": []any{"a", "b"}}, false},
		{"list content differs", map[string]any{"user_emails": []any{"a", "b"}}, map[string]any{"user_emails": []any{"a", "c"}}, false},
		{"typed slice vs non-string list", map[string]any{"u": []string{"a"}}, map[string]any{"u": []any{float64(1)}}, false},
		{"nested map equal", map[string]any{"tenant_user_counts": map[string]any{"t": float64(1)}}, map[string]any{"tenant_user_counts": map[string]any{"t": 1}}, true},
		{"nested map differs", map[string]any{"tenant_user_counts": map[string]any{"t": float64(1)}}, map[string]any{"tenant_user_counts": map[string]any{"t": float64(2)}}, false},
		{"unrecognized map type falls back to encoding", map[string]any{"tenant_user_counts": map[string]int{"t": 1}}, map[string]any{"tenant_user_counts": map[string]any{"t": float64(1)}}, false},
		{"shared slice shortcut", map[string]any{"user_emails": sharedEmails}, map[string]any{"user_emails": sharedEmails}, true},
	}
	for _, tc := range cases {
		if got := capabilitiesJSONEqual(tc.left, tc.right); got != tc.want {
			t.Errorf("%s: capabilitiesJSONEqual = %v, want %v", tc.name, got, tc.want)
		}
		if got := capabilitiesJSONEqual(tc.right, tc.left); got != tc.want {
			t.Errorf("%s (reversed): capabilitiesJSONEqual = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSameHubRegistrationIgnoresHeartbeatTimestamps(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	a := &store.HubInstance{
		ID: "hub_same_registration", BaseURL: "https://same.example.com",
		CapabilitiesJSON: `{"user_count":2}`, Status: "online",
		CreatedAt: now, UpdatedAt: now, LastSeenAt: &now,
		DigitalEmployeeAuthorizationExpiresAt: &expires,
	}
	later := now.Add(time.Minute)
	b := *a
	b.LastSeenAt = &later
	b.UpdatedAt = later
	if !sameHubRegistration(a, &b) {
		t.Fatal("heartbeat timestamps must be ignored")
	}
	shanghai := time.FixedZone("UTC+8", 8*3600)
	c := *a
	c.CreatedAt = now.In(shanghai)
	otherZoneExpires := expires.In(shanghai)
	c.DigitalEmployeeAuthorizationExpiresAt = &otherZoneExpires
	if !sameHubRegistration(a, &c) {
		t.Fatal("same instants in another timezone must compare equal")
	}
	d := *a
	d.BaseURL = "https://changed.example.com"
	if sameHubRegistration(a, &d) {
		t.Fatal("base URL change must be detected")
	}
	e := *a
	e.CapabilitiesJSON = `{"user_count":3}`
	if sameHubRegistration(a, &e) {
		t.Fatal("capabilities change must be detected")
	}
	f := *a
	f.DigitalEmployeeAuthorizationExpiresAt = nil
	if sameHubRegistration(a, &f) {
		t.Fatal("authorization expiry removal must be detected")
	}
	if !sameHubRegistration(nil, nil) || sameHubRegistration(a, nil) || sameHubRegistration(nil, a) {
		t.Fatal("nil comparison mismatch")
	}
}

func TestHeartbeatSemanticallyEqualCapabilitiesPreservesStoredJSON(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	// Deliberately non-canonical (whitespace) JSON: a semantically equal
	// heartbeat must keep it byte-for-byte instead of re-encoding the row.
	const originalCaps = "{\n  \"user_count\": 2,\n  \"user_emails\": [\"a@example.com\", \"b@example.com\"]\n}"
	hub := &store.HubInstance{
		ID: "hub_inventory_preserve_json", OwnerEmail: "owner@example.com", Name: "Preserve JSON Hub",
		BaseURL: "https://preserve.example.com", Host: "preserve.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CapabilitiesJSON: originalCaps, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	heartbeat := func(userCount int, emails ...string) error {
		list := make([]any, 0, len(emails))
		for _, email := range emails {
			list = append(list, email)
		}
		return svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
			BaseURL: hub.BaseURL, Host: hub.Host, Port: hub.Port,
			Visibility: hub.Visibility, EnrollmentMode: hub.EnrollmentMode,
			Capabilities: map[string]any{
				"user_count":  float64(userCount),
				"user_emails": list,
			},
		})
	}
	if err := heartbeat(2, "a@example.com", "b@example.com"); err != nil {
		t.Fatalf("semantically equal heartbeat: %v", err)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub: %v", err)
	}
	if after.CapabilitiesJSON != originalCaps {
		t.Fatalf("semantically equal heartbeat re-encoded stored capabilities:\nwant=%q\ngot =%q", originalCaps, after.CapabilitiesJSON)
	}
	firstRead, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || firstRead == nil {
		t.Fatalf("reload hub: %v", err)
	}
	secondRead, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || secondRead == nil {
		t.Fatalf("reload hub: %v", err)
	}
	if !sameHubRegistration(firstRead, secondRead) {
		t.Fatal("two reads of the same stored hub row must compare equal")
	}
	if err := heartbeat(3, "a@example.com", "b@example.com", "c@example.com"); err != nil {
		t.Fatalf("changed heartbeat: %v", err)
	}
	changed, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || changed == nil {
		t.Fatalf("reload hub: %v", err)
	}
	if changed.CapabilitiesJSON == originalCaps || !strings.Contains(changed.CapabilitiesJSON, "c@example.com") {
		t.Fatalf("changed capabilities were not persisted: %s", changed.CapabilitiesJSON)
	}
}

func TestParseStoredCapabilitiesSlimSkipsHeavyLists(t *testing.T) {
	raw := `{"supports_tools":["chat"],"user_count":2,"user_emails":["a@example.com","b@example.com"],"tenant_user_emails":{"tenant_a":["a@example.com"]},"tenant_admin_emails":{"tenant_a":["admin@example.com"]},"capabilities_digest":"d1"}`
	parsed, ok := parseStoredCapabilitiesSlim(raw)
	if !ok {
		t.Fatal("parseStoredCapabilitiesSlim rejected valid stored capabilities")
	}
	if _, leaked := parsed.values["user_emails"]; leaked {
		t.Fatalf("heavy list leaked into slim values: %#v", parsed.values)
	}
	for _, key := range inventoryHeavyCapabilityKeys {
		if !parsed.heavyPresent[key] {
			t.Fatalf("heavy key %s not recorded: %#v", key, parsed.heavyPresent)
		}
		if _, leaked := parsed.values[key]; leaked {
			t.Fatalf("heavy key %s decoded into values: %#v", key, parsed.values)
		}
	}
	if parsed.values["capabilities_digest"] != "d1" {
		t.Fatalf("digest = %#v, want d1", parsed.values["capabilities_digest"])
	}
	if parsed.values["user_count"] != float64(2) {
		t.Fatalf("user_count = %#v, want float64(2)", parsed.values["user_count"])
	}
	if tools, _ := parsed.values["supports_tools"].([]any); len(tools) != 1 || tools[0] != "chat" {
		t.Fatalf("supports_tools = %#v, want [chat]", parsed.values["supports_tools"])
	}
	for _, malformed := range []string{
		"",
		"null",
		"{",
		`{"user_emails":["a@example.com"`,
		"[]",
		`{"user_count":2} trailing`,
		`{"user_count":2}{"user_count":3}`,
	} {
		if _, ok := parseStoredCapabilitiesSlim(malformed); ok {
			t.Errorf("parseStoredCapabilitiesSlim(%q) = ok, want fallback", malformed)
		}
	}
	empty, ok := parseStoredCapabilitiesSlim("{}")
	if !ok || len(empty.values) != 0 || len(empty.heavyPresent) != 0 {
		t.Fatalf("empty object parse = %+v, %v", empty, ok)
	}
}

func TestTryApplyDigestOnlyCapabilitiesHandlesSteadyStateResendAndFallback(t *testing.T) {
	stored := `{"supports_tools":["chat"],"user_count":2,"tenant_user_counts":{"tenant_a":2},"tenant_admin_counts":{"tenant_a":1},"tenant_admin_inventory_revision":"2026-12-19T00:00:00Z","user_emails":["a@example.com"],"tenant_user_emails":{"tenant_a":["a@example.com"]},"tenant_admin_emails":{"tenant_a":["admin@example.com"]},"capabilities_digest":"digest-1"}`
	baseIncoming := func() map[string]any {
		return map[string]any{
			"supports_tools":                  []any{"chat"},
			"user_count":                      float64(2),
			"tenant_user_counts":              map[string]any{"tenant_a": float64(2)},
			"tenant_admin_counts":             map[string]any{"tenant_a": float64(1)},
			"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
			"capabilities_digest":             "digest-1",
			InventoryShardedCapabilityKey:     true,
		}
	}
	plan := &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(stored, baseIncoming(), nil, "", plan); got != digestOnlyUnchanged {
		t.Fatalf("steady state outcome = %v, want unchanged", got)
	}
	if plan.capabilities != nil || plan.skipInventorySync || plan.inventoryResendRequired || !plan.applyTenantAdminInventory {
		t.Fatalf("steady state plan = %+v", plan)
	}

	withDomain := strings.TrimSuffix(stored, "}") + `,"corporate_email_domain":"corp.example","corporate_email_domains":["corp.example"],"corporate_email_domain_source":"configured"}`
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(withDomain, baseIncoming(), []string{"corp.example"}, "corp.example", plan); got != digestOnlyUnchanged {
		t.Fatalf("stored corporate domain outcome = %v, want unchanged", got)
	}
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(stored, baseIncoming(), []string{"corp.example"}, "corp.example", plan); got != digestOnlyFallback {
		t.Fatalf("new corporate domain outcome = %v, want fallback", got)
	}

	older := baseIncoming()
	older["tenant_admin_inventory_revision"] = "2026-12-18T00:00:00Z"
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(stored, older, nil, "", plan); got != digestOnlyUnchanged {
		t.Fatalf("older admin revision outcome = %v, want unchanged", got)
	}
	if plan.applyTenantAdminInventory {
		t.Fatal("older admin revision must preserve stored admin inventory")
	}

	stale := baseIncoming()
	stale["capabilities_digest"] = "digest-2"
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(stored, stale, nil, "", plan); got != digestOnlyResend {
		t.Fatalf("stale digest outcome = %v, want resend", got)
	}
	if !plan.skipInventorySync || !plan.inventoryResendRequired {
		t.Fatalf("stale digest plan = %+v", plan)
	}
	noInventory := `{"supports_tools":["chat"],"user_count":2,"tenant_user_counts":{"tenant_a":2},"tenant_admin_counts":{"tenant_a":1},"tenant_admin_inventory_revision":"2026-12-19T00:00:00Z","capabilities_digest":"digest-1"}`
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(noInventory, baseIncoming(), nil, "", plan); got != digestOnlyResend {
		t.Fatalf("missing inventory outcome = %v, want resend", got)
	}

	withHeavy := baseIncoming()
	withHeavy["user_emails"] = []any{"a@example.com"}
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(stored, withHeavy, nil, "", plan); got != digestOnlyFallback {
		t.Fatalf("incoming heavy key outcome = %v, want fallback", got)
	}
	plan = &heartbeatUpdatePlan{}
	if got := tryApplyDigestOnlyCapabilities(`{"capabilities_digest":`, baseIncoming(), nil, "", plan); got != digestOnlyFallback {
		t.Fatalf("malformed stored JSON outcome = %v, want fallback", got)
	}
}

func TestDigestOnlyHeartbeatAppliesCorporateDomainChangePreservingInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_inventory_digest_domain", OwnerEmail: "owner@example.com", Name: "Digest Domain Hub",
		BaseURL: "https://digest-domain.example.com", Host: "digest-domain.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	full := inventoryTestCapabilities()
	digest := full["capabilities_digest"].(string)
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", digest, full); err != nil {
		t.Fatalf("ApplyHubInventory: %v", err)
	}
	before, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || before == nil {
		t.Fatalf("reload hub: %v", err)
	}
	update := func() (*HeartbeatResult, error) {
		return svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
			BaseURL: before.BaseURL, Host: before.Host, Port: before.Port,
			Visibility: before.Visibility, EnrollmentMode: before.EnrollmentMode,
			CorporateEmailDomain:  "corp.example",
			CorporateEmailDomains: []string{"corp.example"},
			Capabilities:          digestOnlyTestCapabilities(full),
			InventoryDigestOnly:   true,
		})
	}
	result, err := update()
	if err != nil {
		t.Fatalf("digest-only heartbeat with new domain: %v", err)
	}
	if result == nil || result.InventoryResendRequired {
		t.Fatalf("new domain digest-only result = %+v, want no resend", result)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub after domain change: %v", err)
	}
	if after.CapabilitiesJSON == before.CapabilitiesJSON {
		t.Fatal("corporate domain change did not rewrite stored capabilities")
	}
	afterCaps := hubCapabilities(after)
	if afterCaps["corporate_email_domain"] != "corp.example" {
		t.Fatalf("stored corporate_email_domain = %#v, want corp.example", afterCaps["corporate_email_domain"])
	}
	if emails, _ := afterCaps["user_emails"].([]any); len(emails) != 2 {
		t.Fatalf("corporate domain rewrite lost user_emails: %#v", afterCaps["user_emails"])
	}
	if admins, _ := afterCaps["tenant_admin_emails"].(map[string]any); len(admins) != 1 {
		t.Fatalf("corporate domain rewrite lost tenant_admin_emails: %#v", afterCaps["tenant_admin_emails"])
	}
	firstJSON := after.CapabilitiesJSON
	result, err = update()
	if err != nil {
		t.Fatalf("second digest-only heartbeat: %v", err)
	}
	if result == nil || result.InventoryResendRequired {
		t.Fatalf("second digest-only result = %+v, want no resend", result)
	}
	stable, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || stable == nil {
		t.Fatalf("reload hub after second heartbeat: %v", err)
	}
	if stable.CapabilitiesJSON != firstJSON {
		t.Fatal("steady-state digest-only heartbeat rewrote stored capabilities after domain applied")
	}
}

func TestApplyHeartbeatUpdateToHubUsesSlimDigestPathWithoutDecodingHeavyLists(t *testing.T) {
	stored := `{"supports_tools":["chat"],"user_count":2,"tenant_user_counts":{"tenant_a":2},"tenant_admin_counts":{"tenant_a":1},"tenant_admin_inventory_revision":"2026-12-19T00:00:00Z","user_emails":["a@example.com"],"tenant_user_emails":{"tenant_a":["a@example.com"]},"tenant_admin_emails":{"tenant_a":["admin@example.com"]},"capabilities_digest":"digest-1"}`
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_slim_plan", BaseURL: "https://slim.example.com", Host: "slim.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online", CapabilitiesJSON: stored,
		CreatedAt: now, UpdatedAt: now,
	}
	update := &HeartbeatHubUpdate{
		BaseURL: hub.BaseURL, Host: hub.Host, Port: hub.Port,
		Visibility: hub.Visibility, EnrollmentMode: hub.EnrollmentMode,
		InventoryDigestOnly: true,
		Capabilities: map[string]any{
			"supports_tools":                  []any{"chat"},
			"user_count":                      float64(2),
			"tenant_user_counts":              map[string]any{"tenant_a": float64(2)},
			"tenant_admin_counts":             map[string]any{"tenant_a": float64(1)},
			"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
			"capabilities_digest":             "digest-1",
			InventoryShardedCapabilityKey:     true,
		},
	}
	plan, err := applyHeartbeatUpdateToHub(hub, update, now)
	if err != nil {
		t.Fatalf("applyHeartbeatUpdateToHub: %v", err)
	}
	if plan.capabilities != nil {
		t.Fatalf("slim digest path decoded capabilities: %#v", plan.capabilities)
	}
	if hub.CapabilitiesJSON != stored {
		t.Fatalf("slim digest path rewrote stored JSON:\nwant=%s\ngot =%s", stored, hub.CapabilitiesJSON)
	}
	if plan.skipInventorySync || plan.inventoryResendRequired || !plan.applyTenantAdminInventory {
		t.Fatalf("plan = %+v, want unchanged with admin inventory applied", plan)
	}
	if plan.capabilitiesForDomains == nil {
		t.Fatal("slim digest path did not expose the parsed non-inventory view for route sync")
	}
	for _, key := range inventoryHeavyCapabilityKeys {
		if _, present := plan.capabilitiesForDomains[key]; present {
			t.Fatalf("route-sync view must not carry heavy key %q: %#v", key, plan.capabilitiesForDomains)
		}
	}
}

func TestHubCapabilitiesSlimRoutesViewWithoutHeavyLists(t *testing.T) {
	hub := &store.HubInstance{CapabilitiesJSON: `{"supports_tools":["chat"],"tenant_domain_source":"configured","tenant_domains":{"tenant_a":["a.example"]},"user_emails":["a@example.com"],"tenant_user_emails":{"tenant_a":["a@example.com"]},"tenant_admin_emails":{"tenant_a":["admin@example.com"]}}`}
	slim, ok := hubCapabilitiesSlim(hub)
	if !ok {
		t.Fatal("hubCapabilitiesSlim rejected valid stored capabilities")
	}
	for _, key := range inventoryHeavyCapabilityKeys {
		if _, present := slim[key]; present {
			t.Fatalf("hubCapabilitiesSlim decoded heavy key %q: %#v", key, slim)
		}
	}
	if domains := tenantDomainCapabilityMap(slim)["tenant_a"]; len(domains) != 1 || domains[0] != "a.example" {
		t.Fatalf("tenant domains = %#v, want [a.example]", domains)
	}
	if _, ok := hubCapabilitiesSlim(&store.HubInstance{CapabilitiesJSON: "{"}); ok {
		t.Fatal("hubCapabilitiesSlim accepted malformed JSON")
	}
	if _, ok := hubCapabilitiesSlim(&store.HubInstance{}); ok {
		t.Fatal("hubCapabilitiesSlim accepted an empty document")
	}
}

func TestSyncDomainRoutesUsesSlimStoredCapabilitiesAndReusesPlanView(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &diffCountingRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	svc := NewService(st.Hubs, st.HubUserLinks, repo, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	full := inventoryTestCapabilities()
	full["tenant_domain_source"] = "configured"
	full["tenant_domains"] = map[string][]string{"tenant_a": {"a.example"}}
	full["capabilities_digest"] = CapabilityInventoryDigest(full)
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full capabilities: %v", err)
	}
	hub := &store.HubInstance{
		ID: "hub_route_slim", OwnerEmail: "owner@example.com", Name: "Route Slim Hub",
		BaseURL: "https://routeslim.example.com", Status: "online",
		CapabilitiesJSON: string(raw), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	// Without a precomputed view the route sync parses the stored row through
	// the slim parser: the configured tenant domain route is created and the
	// heavy inventory lists never become routes.
	if err := svc.syncDomainRoutes(ctx, hub, nil, now.Add(time.Minute)); err != nil {
		t.Fatalf("syncDomainRoutes from stored slim capabilities: %v", err)
	}
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("list routes: %v", err)
	}
	if len(routes) != 1 || routes[0].TenantID != "tenant_a" || routes[0].Domain != "a.example" {
		t.Fatalf("routes = %#v, want only the tenant_a a.example route", routes)
	}

	// A precomputed view (as carried by heartbeatUpdatePlan) is authoritative:
	// route sync must not parse the stored JSON again, so a view that differs
	// from the stored row wins.
	view := map[string]any{
		"tenant_domain_source": "configured",
		"tenant_domains":       map[string]any{"tenant_a": []any{"b.example"}},
	}
	if err := svc.syncDomainRoutesWithCapabilities(ctx, hub, nil, now.Add(2*time.Minute), view); err != nil {
		t.Fatalf("syncDomainRoutesWithCapabilities: %v", err)
	}
	routes, err = listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("list routes after view sync: %v", err)
	}
	if len(routes) != 1 || routes[0].TenantID != "tenant_a" || routes[0].Domain != "b.example" {
		t.Fatalf("routes after precomputed view sync = %#v, want the tenant_a b.example route", routes)
	}
}

func TestDigestOnlyHeartbeatSyncsTenantDomainRoutesFromSlimView(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: "hub_digest_routes", OwnerEmail: "owner@example.com", Name: "Digest Routes Hub",
		BaseURL: "https://digestroutes.example.com", Host: "digestroutes.example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: "online",
		HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	full := inventoryTestCapabilities()
	full["tenant_domain_source"] = "configured"
	full["tenant_domains"] = map[string][]string{"tenant_a": {"a.example"}}
	full["capabilities_digest"] = CapabilityInventoryDigest(full)
	digest := full["capabilities_digest"].(string)
	encoded, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full capabilities: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode full capabilities: %v", err)
	}
	if err := svc.ApplyHubInventory(ctx, hub.ID, "secret", digest, decoded); err != nil {
		t.Fatalf("ApplyHubInventory: %v", err)
	}
	before, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || before == nil {
		t.Fatalf("reload hub: %v", err)
	}
	slim := make(map[string]any, len(decoded)+1)
	for key, value := range decoded {
		switch key {
		case "user_emails", "tenant_user_emails", "tenant_admin_emails":
			continue
		}
		slim[key] = value
	}
	slim[InventoryShardedCapabilityKey] = true
	result, err := svc.HeartbeatHubWithSecretResult(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL: before.BaseURL, Host: before.Host, Port: before.Port,
		Visibility: before.Visibility, EnrollmentMode: before.EnrollmentMode,
		Capabilities: slim, InventoryDigestOnly: true,
	})
	if err != nil {
		t.Fatalf("digest-only heartbeat: %v", err)
	}
	if result == nil || result.InventoryResendRequired {
		t.Fatalf("digest-only heartbeat result = %+v, want no resend", result)
	}
	after, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil || after == nil {
		t.Fatalf("reload hub after heartbeat: %v", err)
	}
	if after.CapabilitiesJSON != before.CapabilitiesJSON {
		t.Fatalf("digest-only heartbeat rewrote stored capabilities:\nbefore=%s\nafter=%s", before.CapabilitiesJSON, after.CapabilitiesJSON)
	}
	routes, err := listHubDomainRoutesByHub(ctx, st.HubDomainRoutes, hub.ID)
	if err != nil {
		t.Fatalf("list routes: %v", err)
	}
	if len(routes) != 1 || routes[0].TenantID != "tenant_a" || routes[0].Domain != "a.example" {
		t.Fatalf("routes = %#v, want only the tenant_a a.example route", routes)
	}
}
