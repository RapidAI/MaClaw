package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ctxSettings is a settings store that honors a spent context, the way the
// real one does. The roster write has to survive a context that died while
// the delete waited for MaClawSrv, and that only shows up against a store
// that refuses a dead context.
type ctxSettings struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *ctxSettings) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	value, ok := m.m[key]
	if !ok {
		return "", errors.New("not found")
	}
	return value, nil
}

func (m *ctxSettings) Set(ctx context.Context, key, valueJSON string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]string{}
	}
	m.m[key] = valueJSON
	return nil
}

// shrinkInstanceDeleteProbe makes the patient probe quick for a test.
func shrinkInstanceDeleteProbe(t *testing.T) {
	t.Helper()
	oldWindow, oldWait := instanceDeleteProbeWindow, instanceDeleteProbeWait
	instanceDeleteProbeWindow, instanceDeleteProbeWait = 200*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		instanceDeleteProbeWindow, instanceDeleteProbeWait = oldWindow, oldWait
	})
}

// A delete that reaches MaClawSrv and finishes there after the hub stopped
// waiting for the answer must not leave the roster row behind: a bot whose
// instance is gone but whose row stayed behind is a zombie, and every
// command to it answers 404 (2026-12-08, Bot 5).
func TestDeleteBotDropsTheRowWhenTheInstanceIsAlreadyGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			// The srv finished the delete; the answer did not make it back.
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream timeout"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"instance not found"}`))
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
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("the zombie row stayed behind: %#v err=%v", after, err)
	}
}

// An instance that is still there keeps the row: the delete really failed.
func TestDeleteBotKeepsTheRowWhenTheInstanceIsStillThere(t *testing.T) {
	shrinkInstanceDeleteProbe(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream timeout"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice":
			_, _ = w.Write([]byte(`{"id":"inst_alice","name":"duty"}`))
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
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err == nil {
		t.Fatal("DeleteBot should fail while the instance is still there")
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 1 || after.Bots[0].ID != "bot_alice" {
		t.Fatalf("the row must stay while the instance is alive: %#v err=%v", after, err)
	}
}

// The production shape: the hub stopped waiting for the answer (the srv
// finished the delete after the deadline). The client sees a transport
// error, not a status, and the probe decides.
func TestDeleteBotDropsTheRowWhenTheDeleteGotNoAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			// The connection dies with the answer: the client sees EOF.
			panic(http.ErrAbortHandler)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"instance not found"}`))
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
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("the zombie row stayed behind: %#v err=%v", after, err)
	}
}

// The delete is still running on the server when the hub gives up: the
// instance is there for the first question and gone for the second. The row
// must go, or the bot stays a zombie that answers 404 forever.
func TestDeleteBotDropsTheRowWhenTheInstanceGoesWhileTheHubAsks(t *testing.T) {
	shrinkInstanceDeleteProbe(t)
	var asks int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream timeout"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice":
			if atomic.AddInt32(&asks, 1) == 1 {
				_, _ = w.Write([]byte(`{"id":"inst_alice","name":"duty"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"instance not found"}`))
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
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(context.Background(), "tenant-a", "bot_alice"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("the zombie row stayed behind: %#v err=%v", after, err)
	}
	if atomic.LoadInt32(&asks) < 2 {
		t.Fatalf("the hub asked once and gave up: %d asks", asks)
	}
}

// The request context can be spent while the delete waits for MaClawSrv: the
// roster write still has to land, or the row stays behind and points at an
// instance that is already gone (2026-12-08, Bot 5).
func TestDeleteBotDropsTheRowWhenTheRequestContextIsSpent(t *testing.T) {
	shrinkInstanceDeleteProbe(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/instances/inst_alice":
			// The person closed the window while MaClawSrv was still
			// working on the delete.
			cancel()
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream timeout"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_alice":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"instance not found"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &ctxSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	if err := svc.DeleteBot(ctx, "tenant-a", "bot_alice"); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	after, err := svc.View(context.Background(), "tenant-a")
	if err != nil || len(after.Bots) != 0 {
		t.Fatalf("the zombie row stayed behind: %#v err=%v", after, err)
	}
}

// The delete must wait for the server. MaClawSrv removes the instance only
// after it stopped the running turns, and that takes longer than the
// default client waits: the hub that gives up at 15 s hears no answer at all
// and keeps a row that points at an instance which is already gone
// (2026-12-08, Bot 5).
func TestInstanceDeleteWaitsForTheServer(t *testing.T) {
	svc := NewService(&memSettings{})
	got := svc.httpClientFor(record{}, "/api/v1/instances/inst_alice", http.MethodDelete).Timeout
	if got != instanceDeleteTimeout {
		t.Fatalf("delete timeout = %s, want %s", got, instanceDeleteTimeout)
	}
	if other := svc.httpClientFor(record{}, "/api/v1/instances/inst_alice", http.MethodPatch).Timeout; other == instanceDeleteTimeout {
		t.Fatal("a patch of an instance must not wait for the delete timeout")
	}
	if other := svc.httpClientFor(record{}, "/api/v1/instances/inst_alice/bot-schedules", http.MethodDelete).Timeout; other == instanceDeleteTimeout {
		t.Fatal("a schedule delete must not wait for the instance delete timeout")
	}
}

func TestBotIntakeWaitsPastDesktopIntakeBudget(t *testing.T) {
	svc := NewService(&memSettings{})
	got := svc.httpClientFor(record{}, "/api/v1/instances/inst_alice/bot-intake", http.MethodPost).Timeout
	if got < desktopIntakeBudget+5*time.Second || got < 25*time.Second {
		t.Fatalf("bot-intake timeout = %s, want >= max(%s, 25s)", got, desktopIntakeBudget+5*time.Second)
	}
}
