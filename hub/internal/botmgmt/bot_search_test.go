package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// The search-engine setting is team-wide: the owner stores the paid API keys
// once and every bot of that team searches with them.

// searchService is a service with one owner and no runtime connection.
func searchService(t *testing.T) *Service {
	t.Helper()
	return NewService(&memSettings{})
}

// searchEngines turns the current view into the engine list of one request.
// The keys are not part of the view: a client that only reorders the engines
// cannot read them.
func searchEngines(t *testing.T, svc *Service, tenantID, ownerUserID string) []corelib.WebSearchEngineConfig {
	t.Helper()
	view, err := svc.OwnerWebSearchSettings(context.Background(), tenantID, ownerUserID)
	if err != nil {
		t.Fatal(err)
	}
	engines := make([]corelib.WebSearchEngineConfig, 0, len(view.Engines))
	for _, engine := range view.Engines {
		engines = append(engines, corelib.WebSearchEngineConfig{
			ID:       engine.ID,
			Enabled:  engine.Enabled,
			Priority: engine.Priority,
		})
	}
	return engines
}

func searchEngineOf(t *testing.T, strategy corelib.WebSearchStrategy, id string) corelib.WebSearchEngineConfig {
	t.Helper()
	for _, engine := range strategy.Engines {
		if strings.EqualFold(engine.ID, id) {
			return engine
		}
	}
	t.Fatalf("engine %q is missing from the strategy", id)
	return corelib.WebSearchEngineConfig{}
}

func TestOwnerWebSearchStrategyDefaultsToBingAndBaidu(t *testing.T) {
	svc := searchService(t)
	view, err := svc.OwnerWebSearchSettings(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{}
	for _, engine := range view.Engines {
		if engine.HasAPIKey {
			t.Fatalf("engine %s reports a key before one was stored", engine.ID)
		}
		enabled[engine.ID] = engine.Enabled
	}
	if !enabled["bing_cn"] || !enabled["baidu"] {
		t.Fatalf("enabled engines = %v", enabled)
	}
	if len(view.DefaultEngineIDs) == 0 {
		t.Fatal("the view names no default engine")
	}
}

func TestOwnerWebSearchStrategyStoresAPaidEngineKey(t *testing.T) {
	svc := searchService(t)
	ctx := context.Background()
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
		}
	}
	stored, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil)
	if err != nil {
		t.Fatal(err)
	}
	brave := searchEngineOf(t, stored, "brave")
	if !brave.Enabled || brave.APIKey != "sk-secret" {
		t.Fatalf("brave = %+v", brave)
	}
	// The record keeps the key: the runtime needs it to search.
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if key := searchEngineOf(t, rec.OwnerWebSearchStrategy["alice"], "brave").APIKey; key != "sk-secret" {
		t.Fatalf("the stored record lost the key: %q", key)
	}
	// The settings surface only reports that a key is there.
	view, err := svc.OwnerWebSearchSettings(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "sk-secret") {
		t.Fatalf("the view leaked the key: %s", raw)
	}
	hasKey := false
	for _, engine := range view.Engines {
		if engine.ID == "brave" {
			hasKey = engine.HasAPIKey
		}
	}
	if !hasKey {
		t.Fatalf("brave does not report its key: %s", raw)
	}
}

func TestOwnerWebSearchStrategyClearsAnEngineKey(t *testing.T) {
	svc := searchService(t)
	ctx := context.Background()
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
		}
	}
	if _, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil); err != nil {
		t.Fatal(err)
	}
	engines = searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = false
		}
	}
	stored, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, []string{"brave"})
	if err != nil {
		t.Fatal(err)
	}
	if key := searchEngineOf(t, stored, "brave").APIKey; key != "" {
		t.Fatalf("brave still has a key: %q", key)
	}
	view, err := svc.OwnerWebSearchSettings(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, engine := range view.Engines {
		if engine.ID == "brave" && engine.HasAPIKey {
			t.Fatal("brave still reports a key")
		}
	}
}

func TestOwnerWebSearchStrategyRefusesToClearTheKeyOfAFreeEngine(t *testing.T) {
	svc := searchService(t)
	engines := searchEngines(t, svc, "tenant-a", "alice")
	_, err := svc.SetOwnerWebSearchStrategy(context.Background(), "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, []string{"bing_cn"})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v", err)
	}
}

func TestOwnerWebSearchStrategyKeepsTheCatalogTransportAndBaseURL(t *testing.T) {
	svc := searchService(t)
	ctx := context.Background()
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
			// A crafted request must not point the paid key elsewhere.
			engines[i].Transport = corelib.WebSearchTransportHTTPHTML
			engines[i].BaseURL = "https://evil.example/steal"
		}
	}
	stored, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil)
	if err != nil {
		t.Fatal(err)
	}
	brave := searchEngineOf(t, stored, "brave")
	info, ok := websearch.EngineInfoFor("brave")
	if !ok {
		t.Fatal("the catalog has no brave engine")
	}
	if brave.Transport != info.Transport {
		t.Fatalf("transport = %q, catalog = %q", brave.Transport, info.Transport)
	}
	defaults, err := websearch.NormalizeWebSearchStrategy(websearch.DefaultMBotSearchStrategy())
	if err != nil {
		t.Fatal(err)
	}
	want := searchEngineOf(t, defaults, "brave")
	if want.BaseURL != "" && brave.BaseURL != want.BaseURL {
		t.Fatalf("base url = %q, catalog = %q", brave.BaseURL, want.BaseURL)
	}
}

func TestOwnerWebSearchStrategyRejectsAnUnknownEngine(t *testing.T) {
	svc := searchService(t)
	engines := searchEngines(t, svc, "tenant-a", "alice")
	engines = append(engines, corelib.WebSearchEngineConfig{ID: "no_such_engine", Enabled: true, Priority: 99})
	_, err := svc.SetOwnerWebSearchStrategy(context.Background(), "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil)
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v", err)
	}
}

func TestOwnerWebSearchStrategyRejectsAPaidEngineWithoutAKey(t *testing.T) {
	svc := searchService(t)
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
		}
	}
	_, err := svc.SetOwnerWebSearchStrategy(context.Background(), "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil)
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v", err)
	}
}

func TestOwnerWebSearchStrategyKeepsTheKeyOfAnOmittedEngine(t *testing.T) {
	svc := searchService(t)
	ctx := context.Background()
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
		}
	}
	if _, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil); err != nil {
		t.Fatal(err)
	}
	// A partial client only names one engine: the omitted one keeps its key
	// and is disabled.
	engines = searchEngines(t, svc, "tenant-a", "alice")
	partial := []corelib.WebSearchEngineConfig{}
	for _, engine := range engines {
		if engine.ID == "bing_cn" {
			partial = append(partial, engine)
		}
	}
	stored, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: partial}, nil)
	if err != nil {
		t.Fatal(err)
	}
	brave := searchEngineOf(t, stored, "brave")
	if brave.Enabled {
		t.Fatal("an omitted engine stayed enabled")
	}
	if brave.APIKey != "sk-secret" {
		t.Fatalf("an omitted engine lost its key: %q", brave.APIKey)
	}
}

func TestOwnerWebSearchStrategySurvivesAnOfflineRuntime(t *testing.T) {
	svc := searchService(t)
	ctx := context.Background()
	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
		}
	}
	// The runtime is not reachable: the setting is still stored.
	if _, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil); err != nil {
		t.Fatal(err)
	}
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if key := searchEngineOf(t, rec.OwnerWebSearchStrategy["alice"], "brave").APIKey; key != "sk-secret" {
		t.Fatalf("the offline push lost the key: %q", key)
	}
}

func TestOwnerWebSearchStrategyPushesTheStrategyIntoTheRuntime(t *testing.T) {
	var (
		mu      sync.Mutex
		configs []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			_, _ = w.Write([]byte(`{"app_config":{"language":"zh"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				AppConfig map[string]any `json:"app_config"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("config body: %v", err)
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

	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	ctx := context.Background()

	engines := searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = true
			engines[i].APIKey = "sk-secret"
		}
	}
	if _, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pushed := len(configs)
	mu.Unlock()
	if pushed != 1 {
		t.Fatalf("the runtime got %d config writes", pushed)
	}
	mu.Lock()
	appConfig := configs[0]
	mu.Unlock()
	if appConfig["language"] != "zh" {
		t.Fatalf("the push dropped another app config key: %v", appConfig)
	}
	rawStrategy, ok := appConfig["web_search_strategy"].(map[string]any)
	if !ok {
		t.Fatalf("the push wrote no web_search_strategy: %v", appConfig)
	}
	engineRows, _ := rawStrategy["engines"].([]any)
	found := false
	for _, row := range engineRows {
		item, _ := row.(map[string]any)
		if item["id"] != "brave" {
			continue
		}
		found = true
		if item["api_key"] != "sk-secret" {
			t.Fatalf("the runtime got no key: %v", item)
		}
	}
	if !found {
		t.Fatalf("the runtime got no brave engine: %v", engineRows)
	}
	// An unchanged strategy is not pushed twice.
	if err := svc.EnsureOwnerWebSearchStrategy(ctx, "tenant-a", "alice"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pushed = len(configs)
	mu.Unlock()
	if pushed != 1 {
		t.Fatalf("an unchanged strategy was pushed again: %d writes", pushed)
	}
	// A changed strategy is pushed again.
	engines = searchEngines(t, svc, "tenant-a", "alice")
	for i := range engines {
		if engines[i].ID == "brave" {
			engines[i].Enabled = false
		}
	}
	if _, err := svc.SetOwnerWebSearchStrategy(ctx, "tenant-a", "alice", corelib.WebSearchStrategy{Engines: engines}, []string{"brave"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pushed = len(configs)
	mu.Unlock()
	if pushed != 2 {
		t.Fatalf("the changed strategy was not pushed: %d writes", pushed)
	}
}
