package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The hold reaches Hub before the run reply does. The reply is what carries
// the attention class, so without the reason on the hold the person's first
// watch comes back with nothing to say and the handoff reads as a fault
// (2026-12-05: a payment handoff said "stuck" for nine seconds).
func TestDesktopHoldCarriesTheAttentionReason(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode the hold body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv(desktopHubURLEnv, srv.URL)
	t.Setenv(desktopHubTokenEnv, "desktop-token")
	client := desktopHubClientFromEnv()
	if client == nil {
		t.Fatal("the hub client is not configured")
	}
	if err := client.Hold(context.Background(), "tenant-a", "alice", "inst_alice", "payment_confirm"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if got["attention_reason"] != "payment_confirm" {
		t.Fatalf("the hold lost the reason: %v", got)
	}
	if got["instance_id"] != "inst_alice" {
		t.Fatalf("the hold lost the instance: %v", got)
	}
}
