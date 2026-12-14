package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The reconcile is what keeps an owner's model config on the MaClawSrv in
// step with the Hub when the owner never talks to the Hub again: a bot that
// runs on its own schedule passes through none of the paths that write the
// config.
func TestOwnerLLMReconcileRewritesAStaleFlatRoute(t *testing.T) {
	const endpoint = "https://hub.example/api/llm/v1"
	var (
		mu      sync.Mutex
		configs []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			_, _ = w.Write([]byte(`{"app_config":{"maclaw_llm_url":"https://hub.example/api/llm/v1","maclaw_llm_model":"auto","maclaw_llm_current_provider":"hub-llm"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("config body: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			configs = append(configs, body.AppConfig)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
			LLMViewerToken: "viewer-token-1", LLMViewerIssuedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
			LLMEndpoint: endpoint, LLMConfigStamp: "stale-stamp",
		}},
		OwnerBotLLMs: map[string]*ownerBotLLM{
			"alice": {
				Mode: corelib.MaclawGoLLMModeCustom,
				Foreground: &ownerLLMOverride{
					Name: "own-vendor", URL: "https://own.example/v1", Key: "own-key",
					Model: "own-model", Protocol: "openai",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey(store.DefaultTenantID), string(raw)); err != nil {
		t.Fatal(err)
	}
	issuer := &countingOwnerLLM{url: endpoint}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Now = func() time.Time { return now }
	svc.OwnerLLM = issuer
	ctx := context.Background()

	svc.reconcileOwnerLLMOnce(ctx)

	mu.Lock()
	written := len(configs)
	var cfg map[string]any
	if written > 0 {
		cfg = configs[0]
	}
	mu.Unlock()
	if written != 1 {
		t.Fatalf("config writes = %d, want 1", written)
	}
	if got := cfg["maclaw_llm_current_provider"]; got != "own-vendor" {
		t.Fatalf("flat route provider = %v, want own-vendor", got)
	}
	if got := cfg["maclaw_llm_url"]; got != "https://own.example/v1" {
		t.Fatalf("flat route url = %v", got)
	}
	if got := cfg["maclaw_llm_model"]; got != "own-model" {
		t.Fatalf("flat route model = %v", got)
	}
	if got := cfg["maclaw_llm_key"]; got != "own-key" {
		t.Fatalf("flat route key = %v", got)
	}

	// The stamp moved with the write, so a second pass leaves the
	// MaClawSrv alone. A rewrite clears the dynamic capability contracts
	// on that machine.
	svc.reconcileOwnerLLMOnce(ctx)
	mu.Lock()
	again := len(configs)
	mu.Unlock()
	if again != 1 {
		t.Fatalf("config writes after a current stamp = %d, want 1", again)
	}
	if issuer.callsN() != 0 {
		t.Fatalf("a fresh viewer token was minted: %d", issuer.callsN())
	}
}

// An owner who never had a config written has nothing stale: the first bot
// open writes it, and the reconcile must not mint a token for it.
func TestOwnerLLMReconcileLeavesAnOwnerWithoutAConfigAlone(t *testing.T) {
	const endpoint = "https://hub.example/api/llm/v1"
	var (
		mu      sync.Mutex
		configs []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			_, _ = w.Write([]byte(`{"app_config":{}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("config body: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			configs = append(configs, body.AppConfig)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey(store.DefaultTenantID), string(raw)); err != nil {
		t.Fatal(err)
	}
	issuer := &countingOwnerLLM{url: endpoint}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Now = func() time.Time { return now }
	svc.OwnerLLM = issuer

	svc.reconcileOwnerLLMOnce(context.Background())

	mu.Lock()
	written := len(configs)
	mu.Unlock()
	if written != 0 {
		t.Fatalf("config writes = %d, want 0", written)
	}
	if issuer.callsN() != 0 {
		t.Fatalf("a viewer token was minted: %d", issuer.callsN())
	}
}

// The reconcile reaches a tenant this Hub knows about even when that tenant
// has served no traffic since the boot: its owners may run bots that never
// pass through the Hub.
func TestOwnerLLMReconcileReachesAKnownTenant(t *testing.T) {
	const endpoint = "https://hub.example/api/llm/v1"
	var (
		mu      sync.Mutex
		configs []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			_, _ = w.Write([]byte(`{"app_config":{}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("config body: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			configs = append(configs, body.AppConfig)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
			APIKey: "key-alice", APISecret: "sec-alice",
			LLMViewerToken: "viewer-token-1", LLMViewerIssuedAt: now.Add(-24 * time.Hour).Format(time.RFC3339),
			LLMEndpoint: endpoint, LLMConfigStamp: "stale-stamp",
		}},
		OwnerBotLLMs: map[string]*ownerBotLLM{
			"alice": {
				Mode: corelib.MaclawGoLLMModeCustom,
				Foreground: &ownerLLMOverride{
					Name: "own-vendor", URL: "https://own.example/v1", Key: "own-key",
					Model: "own-model", Protocol: "openai",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-b"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Now = func() time.Time { return now }
	svc.OwnerLLM = &countingOwnerLLM{url: endpoint}
	svc.Tenants = func(context.Context) ([]string, error) { return []string{"tenant-b"}, nil }

	svc.reconcileOwnerLLMOnce(context.Background())

	mu.Lock()
	written := len(configs)
	var cfg map[string]any
	if written > 0 {
		cfg = configs[0]
	}
	mu.Unlock()
	if written != 1 {
		t.Fatalf("config writes = %d, want 1", written)
	}
	if got := cfg["maclaw_llm_current_provider"]; got != "own-vendor" {
		t.Fatalf("flat route provider = %v", got)
	}
}
