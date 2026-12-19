package center

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/config"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type heartbeatAttempt struct {
	Path string
	Body []byte
}

type heartbeatTestRecorder struct {
	mu       sync.Mutex
	attempts []heartbeatAttempt
}

func (r *heartbeatTestRecorder) record(path string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, heartbeatAttempt{Path: path, Body: append([]byte(nil), body...)})
}

func (r *heartbeatTestRecorder) snapshot() []heartbeatAttempt {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]heartbeatAttempt, len(r.attempts))
	copy(out, r.attempts)
	return out
}

// heartbeatAttempts keeps the heartbeat and inventory upload requests only;
// background center sync calls share the same test server and are not part of
// the heartbeat body under test.
func (r *heartbeatTestRecorder) heartbeatAttempts() []heartbeatAttempt {
	all := r.snapshot()
	out := make([]heartbeatAttempt, 0, len(all))
	for _, attempt := range all {
		if strings.HasSuffix(attempt.Path, "/heartbeat") || strings.HasSuffix(attempt.Path, "/inventory") {
			out = append(out, attempt)
		}
	}
	return out
}

func startDigestHeartbeatServer(t *testing.T, respond func(n int, path string) (int, string)) (*httptest.Server, *heartbeatTestRecorder) {
	t.Helper()
	recorder := &heartbeatTestRecorder{}
	var mu sync.Mutex
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		recorder.record(r.URL.Path, body)
		mu.Lock()
		n := count
		if strings.HasSuffix(r.URL.Path, "/heartbeat") {
			count++
			n = count
		}
		mu.Unlock()
		status, payload := respond(n, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	return server, recorder
}

func newDigestHeartbeatService(t *testing.T, serverURLs []string) (*Service, *fakeSettingsRepo) {
	t.Helper()
	cfg := config.Default()
	cfg.Center.Enabled = true
	if len(serverURLs) > 0 {
		cfg.Center.BaseURL = serverURLs[0]
		cfg.Center.BaseURLs = serverURLs
	}
	cfg.Server.PublicBaseURL = "https://hub.example.com"
	settings := newFakeSettingsRepo()
	svc := NewService(cfg, settings)
	svc.users = fakeCenterUsers{items: []*store.User{
		{ID: "u1", Email: "alice@example.com", TenantID: "tenant_a"},
		{ID: "u2", Email: "bob@example.com", TenantID: "tenant_b"},
	}}
	svc.admins = fakeCenterTenantAdmins{items: []*store.AdminUser{
		{Email: "admin@example.com", Scope: "tenant", Status: "active", TenantID: "tenant_a"},
	}}
	if err := settings.Set(context.Background(), systemKeyCenterRegistration, mustJSON(registrationRecord{
		Registered: true,
		HubID:      "hub_digest",
		HubSecret:  "secret_digest",
	})); err != nil {
		t.Fatalf("seed registration: %v", err)
	}
	return svc, settings
}

func readDigestRegistration(t *testing.T, settings *fakeSettingsRepo) registrationRecord {
	t.Helper()
	raw, err := settings.Get(context.Background(), systemKeyCenterRegistration)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	var record registrationRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	return record
}

type heartbeatRequestBody struct {
	Capabilities        map[string]any `json:"capabilities"`
	InventoryDigestOnly bool           `json:"inventory_digest_only"`
}

func decodeHeartbeatRequest(t *testing.T, body []byte) heartbeatRequestBody {
	t.Helper()
	var payload heartbeatRequestBody
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode heartbeat body: %v", err)
	}
	if payload.Capabilities == nil {
		t.Fatalf("heartbeat body has no capabilities: %s", string(body))
	}
	return payload
}

func TestSendHeartbeatNegotiatesDigestOnlySlimHeartbeat(t *testing.T) {
	server, recorder := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		if path != "/api/hubs/hub_digest/heartbeat" {
			t.Errorf("unexpected path %s", path)
		}
		return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
	})
	svc, settings := newDigestHeartbeatService(t, []string{server.URL})
	ctx := context.Background()

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("first sendHeartbeat: %v", err)
	}
	firstRecord := readDigestRegistration(t, settings)
	if firstRecord.InventoryDigestSupportedBaseURL != server.URL || firstRecord.InventoryDigestDeliveredBaseURL != server.URL {
		t.Fatalf("digest negotiation not recorded: %+v", firstRecord)
	}
	digest := strings.TrimSpace(firstRecord.InventoryDigestDelivered)
	if digest == "" {
		t.Fatalf("delivered digest is empty: %+v", firstRecord)
	}
	attempts := recorder.heartbeatAttempts()
	if len(attempts) != 1 {
		t.Fatalf("attempts = %d, want 1 heartbeat", len(attempts))
	}
	firstRequest := decodeHeartbeatRequest(t, attempts[0].Body)
	firstCaps := firstRequest.Capabilities
	if firstRequest.InventoryDigestOnly {
		t.Fatalf("first heartbeat must carry the full inventory: %#v", firstCaps)
	}
	if _, ok := firstCaps["user_emails"]; !ok {
		t.Fatalf("first heartbeat is missing user_emails: %#v", firstCaps)
	}

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("second sendHeartbeat: %v", err)
	}
	attempts = recorder.heartbeatAttempts()
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2 heartbeats and no inventory upload", len(attempts))
	}
	secondRequest := decodeHeartbeatRequest(t, attempts[1].Body)
	secondCaps := secondRequest.Capabilities
	if !secondRequest.InventoryDigestOnly {
		t.Fatalf("second heartbeat must be digest-only slim: %#v", secondCaps)
	}
	if _, ok := secondCaps["inventory_digest_only"]; ok {
		t.Fatalf("digest-only marker must stay top-level, not in capabilities: %#v", secondCaps)
	}
	if sharded, _ := secondCaps[capabilityInventoryShardedKey].(bool); !sharded {
		t.Fatalf("digest-only heartbeat must keep the sharded compatibility marker: %#v", secondCaps)
	}
	for _, key := range []string{"user_emails", "tenant_user_emails", "tenant_admin_emails"} {
		if _, ok := secondCaps[key]; ok {
			t.Fatalf("digest-only heartbeat must drop %s: %#v", key, secondCaps)
		}
	}
	if secondCaps[capabilityInventoryDigestKey] != digest {
		t.Fatalf("digest-only capabilities digest = %v, want %s", secondCaps[capabilityInventoryDigestKey], digest)
	}
	if len(attempts[1].Body) >= len(attempts[0].Body) {
		t.Fatalf("digest-only body = %d bytes, want smaller than full %d bytes", len(attempts[1].Body), len(attempts[0].Body))
	}
	if len(attempts[1].Body) > 4<<10 {
		t.Fatalf("digest-only body = %d bytes, want <= 4KiB", len(attempts[1].Body))
	}
	secondRecord := readDigestRegistration(t, settings)
	if secondRecord.InventoryDigestDelivered != digest || secondRecord.InventoryDigestDeliveredBaseURL != server.URL {
		t.Fatalf("delivered digest changed unexpectedly: %+v", secondRecord)
	}
}

func TestSendHeartbeatKeepsInventoryInlineWithoutDigestNegotiation(t *testing.T) {
	server, recorder := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		return http.StatusOK, `{"ok":true,"status":"online"}`
	})
	svc, settings := newDigestHeartbeatService(t, []string{server.URL})
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := svc.sendHeartbeat(ctx); err != nil {
			t.Fatalf("sendHeartbeat #%d: %v", i+1, err)
		}
	}
	attempts := recorder.heartbeatAttempts()
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	for i, attempt := range attempts {
		request := decodeHeartbeatRequest(t, attempt.Body)
		caps := request.Capabilities
		if request.InventoryDigestOnly {
			t.Fatalf("heartbeat #%d sent digest-only without negotiation: %#v", i+1, caps)
		}
		if _, ok := caps["user_emails"]; !ok {
			t.Fatalf("heartbeat #%d is missing user_emails: %#v", i+1, caps)
		}
	}
	record := readDigestRegistration(t, settings)
	if record.InventoryDigestSupportedBaseURL != "" || record.InventoryDigestDeliveredBaseURL != "" || record.InventoryDigestDelivered != "" {
		t.Fatalf("digest negotiation must stay clear without support: %+v", record)
	}
}

func TestSendHeartbeatResendsFullInventoryWhenHubCenterRequiresResend(t *testing.T) {
	server, recorder := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		switch n {
		case 1:
			return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
		case 2:
			return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true,"inventory_resend_required":true}`
		default:
			return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
		}
	})
	svc, settings := newDigestHeartbeatService(t, []string{server.URL})
	ctx := context.Background()

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #1: %v", err)
	}
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #2: %v", err)
	}
	afterResend := readDigestRegistration(t, settings)
	if afterResend.InventoryDigestSupportedBaseURL != server.URL {
		t.Fatalf("support must survive a resend request: %+v", afterResend)
	}
	if afterResend.InventoryDigestDeliveredBaseURL != "" || afterResend.InventoryDigestDelivered != "" {
		t.Fatalf("resend request must clear the delivered digest: %+v", afterResend)
	}

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #3: %v", err)
	}
	attempts := recorder.heartbeatAttempts()
	if len(attempts) != 3 {
		t.Fatalf("attempts = %d, want 3", len(attempts))
	}
	if !decodeHeartbeatRequest(t, attempts[1].Body).InventoryDigestOnly {
		t.Fatalf("heartbeat #2 must be digest-only")
	}
	thirdRequest := decodeHeartbeatRequest(t, attempts[2].Body)
	thirdCaps := thirdRequest.Capabilities
	if thirdRequest.InventoryDigestOnly {
		t.Fatalf("heartbeat #3 must resend the full inventory: %#v", thirdCaps)
	}
	if _, ok := thirdCaps["user_emails"]; !ok {
		t.Fatalf("heartbeat #3 is missing user_emails: %#v", thirdCaps)
	}
	afterResend = readDigestRegistration(t, settings)
	if afterResend.InventoryDigestDelivered == "" || afterResend.InventoryDigestDeliveredBaseURL != server.URL {
		t.Fatalf("delivered digest not restored after resend: %+v", afterResend)
	}
}

func TestSendHeartbeatSendsFullInventoryWhenDigestChanges(t *testing.T) {
	server, recorder := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
	})
	svc, settings := newDigestHeartbeatService(t, []string{server.URL})
	ctx := context.Background()
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #1: %v", err)
	}
	firstDigest := readDigestRegistration(t, settings).InventoryDigestDelivered
	svc.users = fakeCenterUsers{items: []*store.User{
		{ID: "u1", Email: "alice@example.com", TenantID: "tenant_a"},
		{ID: "u2", Email: "bob@example.com", TenantID: "tenant_b"},
		{ID: "u3", Email: "cara@example.com", TenantID: "tenant_b"},
	}}
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #2: %v", err)
	}
	attempts := recorder.heartbeatAttempts()
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	secondRequest := decodeHeartbeatRequest(t, attempts[1].Body)
	secondCaps := secondRequest.Capabilities
	if secondRequest.InventoryDigestOnly {
		t.Fatalf("changed inventory must not be sent digest-only: %#v", secondCaps)
	}
	if _, ok := secondCaps["user_emails"]; !ok {
		t.Fatalf("changed inventory must resend user_emails: %#v", secondCaps)
	}
	if !strings.Contains(string(attempts[1].Body), "cara@example.com") {
		t.Fatalf("changed inventory did not include the new user: %s", string(attempts[1].Body))
	}
	secondRecord := readDigestRegistration(t, settings)
	if secondRecord.InventoryDigestDelivered == "" || secondRecord.InventoryDigestDelivered == firstDigest {
		t.Fatalf("delivered digest did not advance: first=%s record=%+v", firstDigest, secondRecord)
	}
}

func TestSendHeartbeatFallsBackToFullInventoryOnOtherBaseURL(t *testing.T) {
	serverA, recorderA := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		if path == "/api/client/quality" {
			return http.StatusOK, `{"quality_score":98,"routable":true,"service_status":"healthy"}`
		}
		if n >= 2 {
			return http.StatusConflict, `{"code":"HUB_NOT_READY_ON_NODE","message":"Hub metadata is not available on this node yet."}`
		}
		return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
	})
	serverB, recorderB := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		if path == "/api/client/quality" {
			return http.StatusOK, `{"quality_score":80,"routable":true,"service_status":"healthy"}`
		}
		return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
	})
	svc, settings := newDigestHeartbeatService(t, []string{serverA.URL, serverB.URL})
	ctx := context.Background()

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #1: %v", err)
	}
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #2: %v", err)
	}
	aAttempts := recorderA.heartbeatAttempts()
	bAttempts := recorderB.heartbeatAttempts()
	if len(aAttempts) != 2 || len(bAttempts) != 1 {
		t.Fatalf("attempts A=%d B=%d, want A=2 B=1", len(aAttempts), len(bAttempts))
	}
	bRequest := decodeHeartbeatRequest(t, bAttempts[0].Body)
	bCaps := bRequest.Capabilities
	if bRequest.InventoryDigestOnly {
		t.Fatalf("fallback node must receive the full inventory first: %#v", bCaps)
	}
	if _, ok := bCaps["user_emails"]; !ok {
		t.Fatalf("fallback node heartbeat is missing user_emails: %#v", bCaps)
	}
	record := readDigestRegistration(t, settings)
	if record.InventoryDigestSupportedBaseURL != serverB.URL || record.InventoryDigestDeliveredBaseURL != serverB.URL || record.LastBaseURL != serverB.URL {
		t.Fatalf("negotiation must follow the answering node: %+v", record)
	}

	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("heartbeat #3: %v", err)
	}
	bAttempts = recorderB.heartbeatAttempts()
	if len(bAttempts) != 2 {
		t.Fatalf("B attempts = %d, want 2", len(bAttempts))
	}
	if !decodeHeartbeatRequest(t, bAttempts[1].Body).InventoryDigestOnly {
		t.Fatalf("confirmed fallback node should receive digest-only heartbeat")
	}
}

func TestSendHeartbeatSkipsInventoryUploadForUnchangedLargeInventory(t *testing.T) {
	const hubPath = "/api/hubs/hub_digest"
	server, recorder := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		switch path {
		case hubPath + "/inventory":
			return http.StatusOK, `{"ok":true}`
		case hubPath + "/heartbeat":
			return http.StatusOK, `{"ok":true,"status":"online","inventory_digest_supported":true}`
		default:
			t.Errorf("unexpected path %s", path)
			return http.StatusNotFound, `{}`
		}
	})
	svc, settings := newDigestHeartbeatService(t, []string{server.URL})
	users := make([]*store.User, 0, 1200)
	for i := 0; i < 1200; i++ {
		users = append(users, &store.User{ID: fmt.Sprintf("u%04d", i), Email: fmt.Sprintf("user%04d@example.com", i), TenantID: "tenant_a"})
	}
	svc.users = fakeCenterUsers{items: users}
	caps := svc.registrationCapabilities(context.Background())
	rawCaps, err := json.Marshal(caps)
	if err != nil {
		t.Fatalf("marshal capabilities: %v", err)
	}
	if len(rawCaps) <= hubInventoryInlineMaxBytes {
		t.Fatalf("capabilities JSON = %d bytes, want > %d", len(rawCaps), hubInventoryInlineMaxBytes)
	}
	ctx := context.Background()
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("first sendHeartbeat: %v", err)
	}
	firstAttempts := recorder.heartbeatAttempts()
	firstInventory := 0
	firstHeartbeats := 0
	for _, attempt := range firstAttempts {
		if strings.HasSuffix(attempt.Path, "/inventory") {
			firstInventory++
			continue
		}
		firstHeartbeats++
	}
	if firstInventory == 0 || firstHeartbeats != 1 {
		t.Fatalf("first heartbeat: inventory uploads=%d heartbeats=%d, want >0 and 1", firstInventory, firstHeartbeats)
	}
	if err := svc.sendHeartbeat(ctx); err != nil {
		t.Fatalf("second sendHeartbeat: %v", err)
	}
	secondAttempts := recorder.heartbeatAttempts()
	secondInventory := 0
	var heartbeats []heartbeatAttempt
	for _, attempt := range secondAttempts {
		if strings.HasSuffix(attempt.Path, "/inventory") {
			secondInventory++
			continue
		}
		heartbeats = append(heartbeats, attempt)
	}
	if secondInventory != firstInventory {
		t.Fatalf("second heartbeat re-uploaded inventory: uploads=%d, want %d", secondInventory, firstInventory)
	}
	if len(heartbeats) != 2 {
		t.Fatalf("heartbeats = %d, want 2", len(heartbeats))
	}
	secondRequest := decodeHeartbeatRequest(t, heartbeats[1].Body)
	secondCaps := secondRequest.Capabilities
	if !secondRequest.InventoryDigestOnly {
		t.Fatalf("second heartbeat must be digest-only slim: %#v", secondCaps)
	}
	if _, ok := secondCaps["inventory_digest_only"]; ok {
		t.Fatalf("digest-only marker must stay top-level, not in capabilities: %#v", secondCaps)
	}
	if sharded, _ := secondCaps[capabilityInventoryShardedKey].(bool); !sharded {
		t.Fatalf("digest-only heartbeat must keep the sharded compatibility marker: %#v", secondCaps)
	}
	if _, ok := secondCaps["user_emails"]; ok {
		t.Fatalf("digest-only heartbeat must drop user_emails: %#v", secondCaps)
	}
	if len(heartbeats[1].Body) > 4<<10 {
		t.Fatalf("digest-only body = %d bytes, want <= 4KiB", len(heartbeats[1].Body))
	}
	record := readDigestRegistration(t, settings)
	if record.InventoryDigestDelivered == "" || record.InventoryDigestDeliveredBaseURL != server.URL {
		t.Fatalf("delivered digest not recorded: %+v", record)
	}
}
func TestSendHeartbeatClearsDigestNegotiationWhenHubIsUnregistered(t *testing.T) {
	server, _ := startDigestHeartbeatServer(t, func(n int, path string) (int, string) {
		return http.StatusUnauthorized, `{"code":"HUB_UNREGISTERED","message":"Hub is not registered"}`
	})
	cfg := config.Default()
	cfg.Center.BaseURL = server.URL
	cfg.Center.Enabled = true
	cfg.Server.PublicBaseURL = "https://hub.example.com"
	settings := newFakeSettingsRepo()
	svc := NewService(cfg, settings)
	if err := settings.Set(context.Background(), systemKeyCenterRegistration, mustJSON(registrationRecord{
		Registered:                      true,
		HubID:                           "hub_deleted",
		HubSecret:                       "secret_deleted",
		InventoryDigestSupportedBaseURL: server.URL,
		InventoryDigestDeliveredBaseURL: server.URL,
		InventoryDigestDelivered:        "stale-digest",
	})); err != nil {
		t.Fatalf("seed registration: %v", err)
	}
	if err := svc.sendHeartbeat(context.Background()); err != nil {
		t.Fatalf("sendHeartbeat: %v", err)
	}
	record := readDigestRegistration(t, settings)
	if record.Registered || record.HubID != "" || record.HubSecret != "" {
		t.Fatalf("registration not cleared: %+v", record)
	}
	if record.InventoryDigestSupportedBaseURL != "" || record.InventoryDigestDeliveredBaseURL != "" || record.InventoryDigestDelivered != "" {
		t.Fatalf("digest negotiation state not cleared: %+v", record)
	}
}
