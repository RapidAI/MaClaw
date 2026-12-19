package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/entry"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestHubHeartbeatNegotiatesDigestOnlyAndRequestsResend(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	const baseURL = "https://digest-http.example.com"
	registered := registerConfirmAndHeartbeatHub(t, svc, map[string]any{
		"installation_id": "hub-digest-http",
		"owner_email":     "owner@example.com",
		"name":            "Digest HTTP Hub",
		"base_url":        baseURL,
	})
	hubID, _ := registered["hub_id"].(string)
	hubSecret, _ := registered["hub_secret"].(string)
	if hubID == "" || hubSecret == "" {
		t.Fatalf("registration credentials missing: %#v", registered)
	}

	heartbeat := func(caps map[string]any, digestOnly bool) map[string]any {
		payload := map[string]any{
			"hub_secret":   hubSecret,
			"base_url":     baseURL,
			"capabilities": caps,
		}
		if digestOnly {
			payload["inventory_digest_only"] = true
		}
		r := doJSONRequest(t, svc.handler, http.MethodPost, "/api/hubs/"+hubID+"/heartbeat", payload, "")
		if r.Code != http.StatusOK {
			t.Fatalf("heartbeat status=%d body=%s", r.Code, r.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode heartbeat response: %v", err)
		}
		return body
	}

	full := map[string]any{
		"supports_tools":                  []string{"chat"},
		"user_count":                      1,
		"user_emails":                     []string{"a@example.com"},
		"tenant_user_counts":              map[string]int{"tenant_a": 1},
		"tenant_user_emails":              map[string][]string{"tenant_a": {"a@example.com"}},
		"tenant_admin_emails":             map[string][]string{"tenant_a": {"admin@example.com"}},
		"tenant_admin_counts":             map[string]int{"tenant_a": 1},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
	}
	digest := hubs.CapabilityInventoryDigest(full)
	full["capabilities_digest"] = digest

	resp := heartbeat(full, false)
	if resp[hubs.HeartbeatResponseInventoryDigestSupportedKey] != true {
		t.Fatalf("full heartbeat response did not advertise digest support: %#v", resp)
	}
	if _, ok := resp[hubs.HeartbeatResponseInventoryResendRequiredKey]; ok {
		t.Fatalf("full heartbeat response requested a resend: %#v", resp)
	}
	stored, err := svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || stored == nil {
		t.Fatalf("reload hub: %v", err)
	}
	storedCaps := map[string]any{}
	if err := json.Unmarshal([]byte(stored.CapabilitiesJSON), &storedCaps); err != nil {
		t.Fatalf("decode stored capabilities: %v", err)
	}
	if emails, _ := storedCaps["user_emails"].([]any); len(emails) != 1 {
		t.Fatalf("stored user_emails = %#v, want 1 entry", storedCaps["user_emails"])
	}

	slim := map[string]any{
		"supports_tools":                   []string{"chat"},
		"user_count":                       1,
		"tenant_user_counts":               map[string]int{"tenant_a": 1},
		"tenant_admin_counts":              map[string]int{"tenant_a": 1},
		"tenant_admin_inventory_revision":  "2026-12-19T00:00:00Z",
		"capabilities_digest":              digest,
		hubs.InventoryShardedCapabilityKey: true,
	}
	resp = heartbeat(slim, true)
	if resp[hubs.HeartbeatResponseInventoryDigestSupportedKey] != true {
		t.Fatalf("digest-only response lost digest support: %#v", resp)
	}
	if _, ok := resp[hubs.HeartbeatResponseInventoryResendRequiredKey]; ok {
		t.Fatalf("matching digest-only heartbeat requested a resend: %#v", resp)
	}
	stored, err = svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || stored == nil {
		t.Fatalf("reload hub after digest-only: %v", err)
	}
	storedCaps = map[string]any{}
	if err := json.Unmarshal([]byte(stored.CapabilitiesJSON), &storedCaps); err != nil {
		t.Fatalf("decode stored capabilities: %v", err)
	}
	if emails, _ := storedCaps["user_emails"].([]any); len(emails) != 1 {
		t.Fatalf("digest-only heartbeat lost stored user_emails: %#v", storedCaps["user_emails"])
	}
	if storedCaps["capabilities_digest"] != digest {
		t.Fatalf("stored digest = %v, want %s", storedCaps["capabilities_digest"], digest)
	}
	for _, key := range []string{hubs.InventoryShardedCapabilityKey, "inventory_digest_only"} {
		if _, marked := storedCaps[key]; marked {
			t.Fatalf("marker %s persisted: %#v", key, storedCaps)
		}
	}

	stale := map[string]any{}
	for key, value := range slim {
		stale[key] = value
	}
	stale["capabilities_digest"] = strings.Repeat("b", 64)
	resp = heartbeat(stale, true)
	if resp[hubs.HeartbeatResponseInventoryResendRequiredKey] != true {
		t.Fatalf("stale digest response did not request a resend: %#v", resp)
	}
	stored, err = svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || stored == nil {
		t.Fatalf("reload hub after stale digest: %v", err)
	}
	storedCaps = map[string]any{}
	if err := json.Unmarshal([]byte(stored.CapabilitiesJSON), &storedCaps); err != nil {
		t.Fatalf("decode stored capabilities after stale digest: %v", err)
	}
	if emails, _ := storedCaps["user_emails"].([]any); len(emails) != 1 {
		t.Fatalf("stale digest heartbeat lost stored user_emails: %#v", storedCaps["user_emails"])
	}
	if storedCaps["capabilities_digest"] != digest {
		t.Fatalf("stale digest heartbeat rewrote stored digest: %v", storedCaps["capabilities_digest"])
	}
}
func TestHeartbeatDigestFlagAloneDoesNotRewriteRegistration(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	const baseURL = "https://digest-flag.example.com"
	registered := registerConfirmAndHeartbeatHub(t, svc, map[string]any{
		"installation_id": "hub-digest-flag",
		"owner_email":     "owner@example.com",
		"name":            "Digest Flag Hub",
		"base_url":        baseURL,
	})
	hubID, _ := registered["hub_id"].(string)
	hubSecret, _ := registered["hub_secret"].(string)
	before, err := svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || before == nil {
		t.Fatalf("reload hub: %v", err)
	}
	r := doJSONRequest(t, svc.handler, http.MethodPost, "/api/hubs/"+hubID+"/heartbeat", map[string]any{
		"hub_secret":            hubSecret,
		"inventory_digest_only": true,
	}, "")
	if r.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d body=%s", r.Code, r.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode heartbeat response: %v", err)
	}
	if body[hubs.HeartbeatResponseInventoryDigestSupportedKey] != true {
		t.Fatalf("response did not advertise digest support: %#v", body)
	}
	after, err := svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || after == nil {
		t.Fatalf("reload hub after flag-only heartbeat: %v", err)
	}
	if after.BaseURL != before.BaseURL || after.Host != before.Host || after.Port != before.Port || after.CapabilitiesJSON != before.CapabilitiesJSON {
		t.Fatalf("flag-only heartbeat rewrote registration: before=%+v after=%+v", before, after)
	}
}

type countingHubRepository struct {
	store.HubRepository
	getByIDCalls atomic.Int64
}

func (r *countingHubRepository) GetByID(ctx context.Context, id string) (*store.HubInstance, error) {
	r.getByIDCalls.Add(1)
	return r.HubRepository.GetByID(ctx, id)
}

// A steady-state heartbeat reads the hub row twice inside registerHeartbeatHub
// (unlocked probe + re-read/current row). The handler must reuse that row for
// the response blocks instead of reading it three more times.
func TestHubHeartbeatReusesHubRowForResponseFields(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	counter := &countingHubRepository{HubRepository: svc.store.Hubs}
	svc.hubs = hubs.NewService(counter, svc.store.HubUserLinks, svc.store.HubDomainRoutes, svc.store.BlockedEmails, svc.store.BlockedIPs, svc.store.System, svc.mailer, "http://127.0.0.1:9388")
	svc.hubs.SetInvitationCodeRoutes(svc.store.InvitationCodeRoutes)
	svc.entry = entry.NewService(svc.store.Hubs, svc.store.HubUserLinks, svc.store.HubDomainRoutes, svc.store.BlockedEmails, svc.store.BlockedIPs)
	svc.entry.SetInvitationCodeRoutes(svc.store.InvitationCodeRoutes)
	svc.handler = NewRouter(svc.admins, svc.hubs, svc.entry, nil, nil, svc.store.FailureLogs, nil, nil, nil, svc.store.System, svc.store.News, nil)

	const baseURL = "https://reuse-row.example.com"
	registered := registerConfirmAndHeartbeatHub(t, svc, map[string]any{
		"installation_id": "hub-reuse-row",
		"owner_email":     "owner@example.com",
		"name":            "Reuse Row Hub",
		"base_url":        baseURL,
	})
	hubID, _ := registered["hub_id"].(string)
	hubSecret, _ := registered["hub_secret"].(string)
	if hubID == "" || hubSecret == "" {
		t.Fatalf("registration credentials missing: %#v", registered)
	}
	if err := svc.hubs.UpdateVisibility(context.Background(), hubID, "private", "admin"); err != nil {
		t.Fatalf("lock visibility: %v", err)
	}
	heartbeat := func() map[string]any {
		r := doJSONRequest(t, svc.handler, http.MethodPost, "/api/hubs/"+hubID+"/heartbeat", map[string]any{
			"hub_secret": hubSecret,
			"base_url":   baseURL,
			"capabilities": map[string]any{
				"supports_tools": []string{"chat"},
				"user_count":     1,
				"user_emails":    []string{"a@example.com"},
			},
		}, "")
		if r.Code != http.StatusOK {
			t.Fatalf("heartbeat status=%d body=%s", r.Code, r.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode heartbeat response: %v", err)
		}
		return body
	}
	_ = heartbeat() // capabilities write (slow path)
	counter.getByIDCalls.Store(0)
	resp := heartbeat()
	if calls := counter.getByIDCalls.Load(); calls != 2 {
		t.Fatalf("steady-state heartbeat GetByID calls = %d, want 2 (handler must reuse the heartbeat row)", calls)
	}
	lock, ok := resp["visibility_lock"].(map[string]any)
	if !ok || lock["visibility"] != "private" || lock["locked"] != true {
		t.Fatalf("visibility_lock = %#v, want private locked from reused hub row", resp["visibility_lock"])
	}
}
