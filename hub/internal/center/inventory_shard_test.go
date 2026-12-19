package center

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestInventoryShardChunksRoundTripAndSlimCapabilities(t *testing.T) {
	caps := map[string]any{
		"supports_tools":      []string{"chat"},
		"user_count":          1,
		"user_emails":         []string{"a@example.com"},
		"tenant_user_emails":  map[string]any{"tenant_a": []string{"a@example.com"}},
		"tenant_admin_emails": map[string]any{"tenant_a": []string{"admin@example.com"}},
	}
	caps[capabilityInventoryDigestKey] = capabilityInventoryDigest(caps)
	chunks, digest, err := inventoryShardChunks(caps)
	if err != nil {
		t.Fatalf("inventoryShardChunks: %v", err)
	}
	if digest == "" || len(chunks) == 0 {
		t.Fatalf("digest=%q chunks=%d", digest, len(chunks))
	}
	var compressed []byte
	for _, chunk := range chunks {
		decoded, err := base64.StdEncoding.DecodeString(chunk)
		if err != nil {
			t.Fatalf("decode chunk: %v", err)
		}
		compressed = append(compressed, decoded...)
	}
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	raw, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if capabilityInventoryDigest(roundTrip) != digest {
		t.Fatalf("digest mismatch after round trip")
	}

	slim := shardedCapabilities(caps)
	if _, ok := slim["user_emails"]; ok {
		t.Fatal("slim capabilities must drop user_emails")
	}
	if _, ok := slim["tenant_user_emails"]; ok {
		t.Fatal("slim capabilities must drop tenant_user_emails")
	}
	if _, ok := slim["tenant_admin_emails"]; ok {
		t.Fatal("slim capabilities must drop tenant_admin_emails")
	}
	if marked, _ := slim[capabilityInventoryShardedKey].(bool); !marked {
		t.Fatalf("slim capabilities must mark %s", capabilityInventoryShardedKey)
	}
	if slim["supports_tools"] == nil {
		t.Fatal("slim capabilities must keep non-inventory keys")
	}
}

func TestUploadInventoryShardsPostsEveryChunk(t *testing.T) {
	caps := map[string]any{"supports_tools": []string{"chat"}, "user_emails": []string{"a@example.com"}}
	caps[capabilityInventoryDigestKey] = capabilityInventoryDigest(caps)
	var mu sync.Mutex
	var received []hubInventoryChunkPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/hubs/hub_1/inventory" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var payload hubInventoryChunkPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode: %v", err)
		}
		mu.Lock()
		received = append(received, payload)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	svc := &Service{client: srv.Client()}
	if err := svc.uploadInventoryShards(context.Background(), srv.URL, "hub_1", "secret", caps); err != nil {
		t.Fatalf("uploadInventoryShards: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) == 0 {
		t.Fatal("no chunks received")
	}
	for i, payload := range received {
		if payload.HubSecret != "secret" || payload.Encoding != "gzip" || payload.Count != len(received) || payload.Index != i {
			t.Fatalf("chunk %d payload = %+v, want count=%d", i, payload, len(received))
		}
		if payload.Digest != caps[capabilityInventoryDigestKey].(string) {
			t.Fatalf("chunk digest = %q", payload.Digest)
		}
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
	if got := capabilityInventoryDigest(caps); got != want {
		t.Fatalf("digest = %q, want %q", got, want)
	}
	withDigest := make(map[string]any, len(caps)+1)
	for key, value := range caps {
		withDigest[key] = value
	}
	withDigest["capabilities_digest"] = "stale-value"
	if got := capabilityInventoryDigest(withDigest); got != want {
		t.Fatalf("digest with capabilities_digest present = %q, want %q", got, want)
	}

	chunks, digest, err := inventoryShardChunks(caps)
	if err != nil || len(chunks) == 0 {
		t.Fatalf("inventoryShardChunks: chunks=%d err=%v", len(chunks), err)
	}
	if digest != want {
		t.Fatalf("shard digest = %q, want %q", digest, want)
	}
}
