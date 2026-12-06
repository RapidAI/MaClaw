package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// refillDesktopRunMedia keeps the run's media through keepDesktopRunMedia,
// which reaches s.mu via botRuntimeClosed. Running that keep with state.mu
// held inverts the ledger's s.mu-before-state.mu order: a concurrent
// s.mu-holding scan (desktopServerRunKnown, peekDesktopRouteState) that
// touches the same state wedges both goroutines, and every later s.mu
// caller queues behind them. This test parks exactly that scan and fails
// if the refill does not finish.
func TestRefillDesktopRunMediaKeepsServiceLockOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/"):
			_, _ = w.Write([]byte(`{"id":"run_media","status":"succeeded","message":{"content":"截图好了","attachments":[{"type":"image","mime_type":"image/png","data":"aGVsbG8="}]}}`))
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
	svc.MailFileDir = t.TempDir()

	state := &desktopAdmitState{
		done:       true,
		botID:      "bot_alice",
		runID:      "run_media",
		instanceID: "inst_alice",
	}

	// The scan side of the lock order: hold s.mu, then touch state.mu, the
	// way desktopServerRunKnown does.
	scanLocked := make(chan struct{})
	scanRelease := make(chan struct{})
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		svc.mu.Lock()
		defer svc.mu.Unlock()
		close(scanLocked)
		// Let the refill start and reach its keep while s.mu is held. With
		// the inverted order the refill now holds state.mu and waits for
		// s.mu, and this Lock deadlocks against it.
		time.Sleep(100 * time.Millisecond)
		state.mu.Lock()
		<-scanRelease
		state.mu.Unlock()
	}()
	<-scanLocked

	refilled := make(chan bool, 1)
	go func() {
		refilled <- svc.refillDesktopRunMedia(context.Background(), "tenant-a", "alice", state, "inst_alice", "run_media")
	}()
	time.Sleep(200 * time.Millisecond)
	close(scanRelease)

	select {
	case <-refilled:
	case <-time.After(10 * time.Second):
		t.Fatal("refillDesktopRunMedia deadlocked against an s.mu-holding scan")
	}
	<-scanDone

	state.mu.Lock()
	images := len(state.reply.Images)
	fetched := state.mediaFetched
	state.mu.Unlock()
	if !fetched || images != 1 {
		t.Fatalf("refill state mediaFetched=%v images=%d", fetched, images)
	}
	kept, err := svc.DesktopRunImages("tenant-a", "alice", "bot_alice", "run_media")
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept media %+v %v", kept, err)
	}
}
