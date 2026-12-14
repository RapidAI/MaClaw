package im

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

// ownerRouteStub stands in for one upstream and records what it was asked.
type ownerRouteStub struct {
	mu     sync.Mutex
	calls  int
	models []string
	status int
}

func (s *ownerRouteStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var payload struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &payload)
	s.mu.Lock()
	s.calls++
	s.models = append(s.models, payload.Model)
	status := s.status
	s.mu.Unlock()
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream refused"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
}

func (s *ownerRouteStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *ownerRouteStub) lastModel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.models) == 0 {
		return ""
	}
	return s.models[len(s.models)-1]
}

// A model the owner configured is the only model that runs: the official
// route stays out of the deal.
func TestDoOwnerLLMUsesTheOwnerModel(t *testing.T) {
	owner := &ownerRouteStub{}
	ownerSrv := httptest.NewServer(owner)
	defer ownerSrv.Close()
	official := &ownerRouteStub{}
	officialSrv := httptest.NewServer(official)
	defer officialSrv.Close()

	SetOwnerRouteResolver(func(ctx context.Context, userID, role string) *OwnerRoute {
		return &OwnerRoute{Config: &HubLLMConfig{
			Enabled:  true,
			APIURL:   ownerSrv.URL + "/v1",
			APIKey:   "sk-owner",
			Model:    "grok-4.7",
			Protocol: "openai",
		}}
	})
	t.Cleanup(func() { SetOwnerRouteResolver(nil) })

	resp, err := doOwnerLLM(context.Background(), nil,
		&HubLLMConfig{Enabled: true, APIURL: officialSrv.URL + "/v1", APIKey: "sk-official", Model: "auto"},
		[]interface{}{map[string]string{"role": "user", "content": "hi"}},
		ownerSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("doOwnerLLM: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("content = %q", resp.Content)
	}
	if owner.count() != 1 {
		t.Fatalf("owner route calls = %d, want 1", owner.count())
	}
	if owner.lastModel() != "grok-4.7" {
		t.Fatalf("model = %q, want the owner model", owner.lastModel())
	}
	if official.count() != 0 {
		t.Fatalf("the official route ran %d times while the owner had a model", official.count())
	}
}

// A failed call on the owner's own model is reported. Falling back to the
// official route would spend quota the owner never agreed to.
func TestDoOwnerLLMDoesNotFallBackToTheOfficialRoute(t *testing.T) {
	owner := &ownerRouteStub{status: http.StatusInternalServerError}
	ownerSrv := httptest.NewServer(owner)
	defer ownerSrv.Close()
	official := &ownerRouteStub{}
	officialSrv := httptest.NewServer(official)
	defer officialSrv.Close()

	SetOwnerRouteResolver(func(ctx context.Context, userID, role string) *OwnerRoute {
		return &OwnerRoute{Config: &HubLLMConfig{
			Enabled:  true,
			APIURL:   ownerSrv.URL + "/v1",
			APIKey:   "sk-owner",
			Model:    "grok-4.7",
			Protocol: "openai",
		}}
	})
	t.Cleanup(func() { SetOwnerRouteResolver(nil) })

	_, err := doOwnerLLM(context.Background(), nil,
		&HubLLMConfig{Enabled: true, APIURL: officialSrv.URL + "/v1", APIKey: "sk-official", Model: "auto"},
		[]interface{}{map[string]string{"role": "user", "content": "hi"}},
		ownerSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground)
	if err == nil {
		t.Fatal("expected the failed owner call to be reported")
	}
	if official.count() != 0 {
		t.Fatalf("the official route ran %d times after the owner model failed", official.count())
	}
}

// An owner route on the official service is the one that serves the call:
// a third-party provider registered for the tenant does not step in front of
// it, and no official quota is spent either.
func TestDoOwnerLLMOfficialRouteSkipsTheTenantProvider(t *testing.T) {
	tenant := &ownerRouteStub{}
	tenantSrv := httptest.NewServer(tenant)
	defer tenantSrv.Close()

	settings := memSettings{}
	ctx := context.Background()
	if err := SaveLLMProviderRegistry(ctx, settings, &LLMProviderRegistry{
		Enabled: true,
		Providers: []LLMProvider{{
			ID: "local", APIURL: tenantSrv.URL + "/v1", APIKey: "k", Model: "m", WireAPI: "chat",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	svc := &llmservice.Registry{
		SystemDefaultServiceGroupID: llmservice.SystemFreeServiceGroupID,
		ModelServiceGroups: []llmservice.ModelServiceGroup{{
			ID: llmservice.SystemFreeServiceGroupID, AccessPolicy: llmservice.AccessPolicyFree,
			Models: []llmservice.ModelServiceModel{{Name: "auto", ProviderIDs: []string{"local"}}},
		}},
	}
	if err := llmservice.SaveRegistry(ctx, settings, svc); err != nil {
		t.Fatal(err)
	}
	resolver := &SystemLLMResolver{System: settings}

	// Without an owner route the tenant provider serves the call.
	SetOwnerRouteResolver(nil)
	t.Cleanup(func() { SetOwnerRouteResolver(nil) })
	resp, err := doOwnerLLM(ctx, resolver, nil, []interface{}{
		map[string]string{"role": "user", "content": "hi"},
	}, tenantSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("doOwnerLLM: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("content = %q", resp.Content)
	}
	if tenant.count() != 1 {
		t.Fatalf("tenant provider calls = %d, want 1", tenant.count())
	}

	// The owner put the role on the official service: the tenant provider
	// stays out, and the call reports that no official route is reachable
	// instead of quietly running on the tenant provider.
	SetOwnerRouteResolver(func(ctx context.Context, userID, role string) *OwnerRoute {
		return &OwnerRoute{
			Config:   &HubLLMConfig{Enabled: true, APIURL: "https://hub.example/api/llm/v1", APIKey: "k", Model: "auto"},
			Official: true,
		}
	})
	if _, err := doOwnerLLM(ctx, resolver, nil, []interface{}{
		map[string]string{"role": "user", "content": "hi"},
	}, tenantSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground); err == nil {
		t.Fatal("expected the missing official route to be reported")
	}
	if tenant.count() != 1 {
		t.Fatalf("tenant provider calls = %d, want the official owner route to skip it", tenant.count())
	}
}

// An owner model whose credential could not be read fails the call. The
// official route is not a substitute for a configured third-party model.
func TestDoOwnerLLMFailsWhenTheOwnerCredentialIsMissing(t *testing.T) {
	official := &ownerRouteStub{}
	officialSrv := httptest.NewServer(official)
	defer officialSrv.Close()

	SetOwnerRouteResolver(func(ctx context.Context, userID, role string) *OwnerRoute {
		return &OwnerRoute{CredentialMissing: true}
	})
	t.Cleanup(func() { SetOwnerRouteResolver(nil) })

	_, err := doOwnerLLM(context.Background(), nil,
		&HubLLMConfig{Enabled: true, APIURL: officialSrv.URL + "/v1", APIKey: "sk-official", Model: "auto"},
		[]interface{}{map[string]string{"role": "user", "content": "hi"}},
		officialSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground)
	if err == nil {
		t.Fatal("expected the unreadable owner credential to be reported")
	}
	if official.count() != 0 {
		t.Fatalf("the official route ran %d times while the owner model had no credential", official.count())
	}
}

// Without an owner model the service route serves the call.
func TestDoOwnerLLMWithoutAnOwnerRouteUsesTheServiceConfig(t *testing.T) {
	service := &ownerRouteStub{}
	serviceSrv := httptest.NewServer(service)
	defer serviceSrv.Close()

	SetOwnerRouteResolver(nil)

	resp, err := doOwnerLLM(context.Background(), nil,
		&HubLLMConfig{Enabled: true, APIURL: serviceSrv.URL + "/v1", APIKey: "sk-service", Model: "auto"},
		[]interface{}{map[string]string{"role": "user", "content": "hi"}},
		serviceSrv.Client(), 5*time.Second, "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("doOwnerLLM: %v", err)
	}
	if resp.Content != "ok" {
		t.Fatalf("content = %q", resp.Content)
	}
	if service.count() != 1 {
		t.Fatalf("service route calls = %d, want 1", service.count())
	}
}
