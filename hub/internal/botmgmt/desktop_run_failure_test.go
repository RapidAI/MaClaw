package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A run that ended without a result keeps its ledger entry and hands its
// reason to the reader. Before this, the failed settle dropped the entry and
// the next poll read MaClawSrv again for the same answer — 123 times for
// Bot 2's cancelled test run (2026-12-07), once every eleven seconds.
func TestDesktopRunResultKeepsTheReasonOfAFailedRun(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_fail"):
			mu.Lock()
			reads++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"run_fail","status":"cancelled","desktop_ready":true,"error":"desktop screenshot timed out after 90s (hard step timeout)","metadata":{"bot_task":"测一下这个游戏"},"message":{"content":""}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	// The first poll reads the run back and settles it with its reason.
	_, _, _ = svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_fail")
	mu.Lock()
	count := reads
	mu.Unlock()
	if count != 1 {
		t.Fatalf("MaClawSrv was read %d times, want 1", count)
	}
	// The reason is what the reader is given.
	pending, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range pending {
		if item.RunID == "run_fail" {
			found = true
			if !strings.Contains(item.Reply.Text, "hard step timeout") {
				t.Fatalf("delivery = %#v", item)
			}
		}
	}
	if !found {
		t.Fatalf("the reason was not delivered: %#v", pending)
	}
	// The next poll is answered from the ledger: the poll itself does not
	// read MaClawSrv again. (The delivery list may read the run once more
	// to fetch the media of the rebuilt entry — that is a bounded read,
	// not a loop.)
	mu.Lock()
	before := reads
	mu.Unlock()
	if _, _, _ = svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_fail"); false {
		t.Fatal("unreachable")
	}
	mu.Lock()
	count = reads
	mu.Unlock()
	if count != before {
		t.Fatalf("the poll read MaClawSrv again: %d -> %d", before, count)
	}
}

// A stop the person asked for leaves the bare wording and stays quiet: the
// person already knows, so it must not become a new bubble.
func TestDesktopRunResultKeepsAQuietStop(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_stopped"):
			mu.Lock()
			reads++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"run_stopped","status":"cancelled","desktop_ready":true,"error":"run cancelled","metadata":{"bot_task":"测一下这个游戏"},"message":{"content":""}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	if _, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_stopped"); err == nil {
		t.Fatal("a bare stop stays the failed settle it was")
	}
	// The entry is kept, so the next poll does not read MaClawSrv again.
	mu.Lock()
	before := reads
	mu.Unlock()
	if _, _, _ = svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_stopped"); false {
		t.Fatal("unreachable")
	}
	mu.Lock()
	count := reads
	mu.Unlock()
	if count != before {
		t.Fatalf("the poll read MaClawSrv again: %d -> %d", before, count)
	}
	pending, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("a stop the person asked for must stay quiet: %#v", pending)
	}
}
