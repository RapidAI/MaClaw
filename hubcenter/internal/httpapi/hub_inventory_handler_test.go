package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func inventoryHTTPTestCapabilities() (map[string]any, string) {
	caps := map[string]any{
		"supports_tools":                  []string{"chat"},
		"user_count":                      3,
		"user_emails":                     []string{"a@example.com", "b@example.com", "c@example.com"},
		"tenant_user_counts":              map[string]int{"tenant_a": 3},
		"tenant_user_emails":              map[string][]string{"tenant_a": {"a@example.com", "b@example.com", "c@example.com"}},
		"tenant_admin_counts":             map[string]int{"tenant_a": 1},
		"tenant_admin_emails":             map[string][]string{"tenant_a": {"admin@example.com"}},
		"tenant_admin_inventory_revision": "2026-12-19T00:00:00Z",
	}
	digest := hubs.CapabilityInventoryDigest(caps)
	caps["capabilities_digest"] = digest
	return caps, digest
}

func gzipInventoryChunks(t *testing.T, caps map[string]any, parts int) []string {
	t.Helper()
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatalf("marshal caps: %v", err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	data := buf.Bytes()
	if parts < 1 {
		parts = 1
	}
	size := (len(data) + parts - 1) / parts
	chunks := make([]string, 0, parts)
	for offset := 0; offset < len(data); offset += size {
		end := offset + size
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, base64.StdEncoding.EncodeToString(data[offset:end]))
	}
	return chunks
}

func inventoryChunkBody(secret, digest string, index, count int, encoding, data string) map[string]any {
	return map[string]any{
		"hub_secret": secret,
		"digest":     digest,
		"index":      index,
		"count":      count,
		"encoding":   encoding,
		"data":       data,
	}
}

func postInventoryChunk(t *testing.T, svc *hubCenterHTTPTestServices, hubID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return doJSONRequest(t, svc.handler, http.MethodPost, "/api/hubs/"+hubID+"/inventory", body, "")
}

func inventoryErrorCode(t *testing.T, resp *httptest.ResponseRecorder) string {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", resp.Body.String(), err)
	}
	if code, _ := payload["code"].(string); code != "" {
		return code
	}
	if nested, ok := payload["error"].(map[string]any); ok {
		if code, _ := nested["code"].(string); code != "" {
			return code
		}
	}
	return ""
}

func seedInventoryHTTPHub(t *testing.T, svc *hubCenterHTTPTestServices, id, secret, status string, disabled bool) {
	t.Helper()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID: id, OwnerEmail: "owner@example.com", Name: "Inventory Hub " + id,
		BaseURL: "https://" + id + ".example.com", Host: id + ".example.com", Port: 9399,
		Visibility: "shared", EnrollmentMode: "open", Status: status, IsDisabled: disabled,
		HubSecretHash: testHashToken(secret), CreatedAt: now, UpdatedAt: now,
	}
	if err := svc.store.Hubs.Create(context.Background(), hub); err != nil {
		t.Fatalf("create hub %s: %v", id, err)
	}
}

func TestHubInventoryHandlerEndToEndChunkedUpload(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	secret := "inventory-secret"
	const hubID = "hub_inventory_http"
	seedInventoryHTTPHub(t, svc, hubID, secret, "online", false)
	caps, digest := inventoryHTTPTestCapabilities()
	chunks := gzipInventoryChunks(t, caps, 2)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}

	first := postInventoryChunk(t, svc, hubID, inventoryChunkBody(secret, digest, 0, 2, "gzip", chunks[0]))
	if first.Code != http.StatusOK {
		t.Fatalf("chunk 0 status=%d body=%s", first.Code, first.Body.String())
	}
	var firstBody map[string]any
	if err := json.Unmarshal(first.Body.Bytes(), &firstBody); err != nil {
		t.Fatalf("decode chunk 0 response: %v", err)
	}
	if firstBody["ok"] != true || firstBody["received"] != float64(1) || firstBody["count"] != float64(2) {
		t.Fatalf("chunk 0 response = %s", first.Body.String())
	}

	second := postInventoryChunk(t, svc, hubID, inventoryChunkBody(secret, digest, 1, 2, "gzip", chunks[1]))
	if second.Code != http.StatusOK {
		t.Fatalf("chunk 1 status=%d body=%s", second.Code, second.Body.String())
	}
	var secondBody map[string]any
	if err := json.Unmarshal(second.Body.Bytes(), &secondBody); err != nil {
		t.Fatalf("decode chunk 1 response: %v", err)
	}
	if secondBody["ok"] != true || secondBody["applied"] != true || secondBody["count"] != float64(2) {
		t.Fatalf("chunk 1 response = %s", second.Body.String())
	}

	stored, err := svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || stored == nil {
		t.Fatalf("reload hub: %v", err)
	}
	var storedCaps map[string]any
	if err := json.Unmarshal([]byte(stored.CapabilitiesJSON), &storedCaps); err != nil {
		t.Fatalf("decode stored capabilities: %v", err)
	}
	if emails, _ := storedCaps["user_emails"].([]any); len(emails) != 3 {
		t.Fatalf("stored user_emails = %#v, want 3 entries", storedCaps["user_emails"])
	}
	if storedCaps["capabilities_digest"] != digest {
		t.Fatalf("stored digest = %v, want %s", storedCaps["capabilities_digest"], digest)
	}

	// Replaying the same upload is idempotent and keeps the stored inventory.
	replayFirst := postInventoryChunk(t, svc, hubID, inventoryChunkBody(secret, digest, 0, 2, "gzip", chunks[0]))
	if replayFirst.Code != http.StatusOK {
		t.Fatalf("replay chunk 0 status=%d body=%s", replayFirst.Code, replayFirst.Body.String())
	}
	replaySecond := postInventoryChunk(t, svc, hubID, inventoryChunkBody(secret, digest, 1, 2, "gzip", chunks[1]))
	if replaySecond.Code != http.StatusOK {
		t.Fatalf("replay chunk 1 status=%d body=%s", replaySecond.Code, replaySecond.Body.String())
	}
	afterReplay, err := svc.store.Hubs.GetByID(context.Background(), hubID)
	if err != nil || afterReplay == nil || afterReplay.CapabilitiesJSON != stored.CapabilitiesJSON {
		t.Fatalf("replay changed stored capabilities: %v", err)
	}
}

func TestHubInventoryHandlerRejectsInvalidRequests(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	secret := "inventory-secret"
	caps, digest := inventoryHTTPTestCapabilities()
	chunks := gzipInventoryChunks(t, caps, 1)
	seedInventoryHTTPHub(t, svc, "hub_inv_active", secret, "online", false)

	cases := []struct {
		name       string
		hubID      string
		body       map[string]any
		wantStatus int
		wantCode   string
	}{
		{
			name: "wrong secret", hubID: "hub_inv_active",
			body:       inventoryChunkBody("wrong-secret", digest, 0, 1, "gzip", chunks[0]),
			wantStatus: http.StatusUnauthorized, wantCode: "HUB_UNREGISTERED",
		},
		{
			name: "unknown hub", hubID: "hub_inv_missing",
			body:       inventoryChunkBody(secret, digest, 0, 1, "gzip", chunks[0]),
			wantStatus: http.StatusUnauthorized, wantCode: "HUB_UNREGISTERED",
		},
		{
			name: "digest mismatch", hubID: "hub_inv_active",
			body:       inventoryChunkBody(secret, "0000000000000000000000000000000000000000000000000000000000000000", 0, 1, "gzip", chunks[0]),
			wantStatus: http.StatusBadRequest, wantCode: "INVALID_INVENTORY",
		},
		{
			name: "invalid gzip payload", hubID: "hub_inv_active",
			body:       inventoryChunkBody(secret, digest, 0, 1, "gzip", base64.StdEncoding.EncodeToString([]byte("not-a-gzip-stream"))),
			wantStatus: http.StatusBadRequest, wantCode: "INVALID_INVENTORY",
		},
		{
			name: "invalid plain json payload", hubID: "hub_inv_active",
			body:       inventoryChunkBody(secret, digest, 0, 1, "", base64.StdEncoding.EncodeToString([]byte("not json"))),
			wantStatus: http.StatusBadRequest, wantCode: "INVALID_INVENTORY",
		},
		{
			name: "invalid chunk fields", hubID: "hub_inv_active",
			body:       inventoryChunkBody(secret, digest, 2, 2, "gzip", chunks[0]),
			wantStatus: http.StatusBadRequest, wantCode: "INVALID_INVENTORY_CHUNK",
		},
		{
			name: "invalid base64 data", hubID: "hub_inv_active",
			body:       inventoryChunkBody(secret, digest, 0, 1, "gzip", "!!!not-base64!!!"),
			wantStatus: http.StatusBadRequest, wantCode: "INVALID_INVENTORY_CHUNK",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := postInventoryChunk(t, svc, tc.hubID, tc.body)
			if resp.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s, want %d", resp.Code, resp.Body.String(), tc.wantStatus)
			}
			if code := inventoryErrorCode(t, resp); code != tc.wantCode {
				t.Fatalf("code=%q body=%s, want %q", code, resp.Body.String(), tc.wantCode)
			}
		})
	}

	t.Run("pending confirmation returns conflict", func(t *testing.T) {
		seedInventoryHTTPHub(t, svc, "hub_inv_pending", secret, "pending_confirmation", false)
		resp := postInventoryChunk(t, svc, "hub_inv_pending", inventoryChunkBody(secret, digest, 0, 1, "gzip", chunks[0]))
		if resp.Code != http.StatusConflict {
			t.Fatalf("status=%d body=%s, want 409", resp.Code, resp.Body.String())
		}
		if code := inventoryErrorCode(t, resp); code != "HUB_PENDING_CONFIRMATION" {
			t.Fatalf("code=%q body=%s", code, resp.Body.String())
		}
	})

	t.Run("disabled hub is rejected", func(t *testing.T) {
		seedInventoryHTTPHub(t, svc, "hub_inv_disabled", secret, "disabled", true)
		resp := postInventoryChunk(t, svc, "hub_inv_disabled", inventoryChunkBody(secret, digest, 0, 1, "gzip", chunks[0]))
		if resp.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d body=%s, want 401", resp.Code, resp.Body.String())
		}
		if code := inventoryErrorCode(t, resp); code != "HUB_UNREGISTERED" {
			t.Fatalf("code=%q body=%s", code, resp.Body.String())
		}
	})

	t.Run("hub disabled after auth cache warm returns locked", func(t *testing.T) {
		seedInventoryHTTPHub(t, svc, "hub_inv_locked", secret, "online", false)
		body0 := inventoryChunkBody(secret, digest, 0, 2, "gzip", chunks[0])
		body0["data"] = gzipInventoryChunks(t, caps, 2)[0]
		body1 := inventoryChunkBody(secret, digest, 1, 2, "gzip", gzipInventoryChunks(t, caps, 2)[1])
		warm := postInventoryChunk(t, svc, "hub_inv_locked", body0)
		if warm.Code != http.StatusOK {
			t.Fatalf("warm chunk status=%d body=%s", warm.Code, warm.Body.String())
		}
		if err := svc.store.Hubs.SetDisabled(context.Background(), "hub_inv_locked", true, "test disable", time.Now().UTC()); err != nil {
			t.Fatalf("disable hub: %v", err)
		}
		locked := postInventoryChunk(t, svc, "hub_inv_locked", body1)
		if locked.Code != http.StatusLocked {
			t.Fatalf("locked status=%d body=%s, want 423", locked.Code, locked.Body.String())
		}
		if code := inventoryErrorCode(t, locked); code != "HUB_DISABLED" {
			t.Fatalf("code=%q body=%s", code, locked.Body.String())
		}
	})

	t.Run("nil service returns unavailable", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/hubs/x/inventory", nil)
		req.SetPathValue("id", "x")
		resp := httptest.NewRecorder()
		HubInventoryHandler(nil).ServeHTTP(resp, req)
		if resp.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d body=%s, want 503", resp.Code, resp.Body.String())
		}
	})
}
