package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

func ownerRouteOptInRequest() *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/llm/v1/chat/completions", strings.NewReader("{}"))
	req.Header.Set(llmpool.OwnerModelRouteHeader, "1")
	return req
}

// An owner whose every role runs on a model of their own has no official
// service in their configuration, so the request runs on that model.
func TestOwnerRouteDecisionUsesTheOwnerModel(t *testing.T) {
	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config: &im.HubLLMConfig{
					Enabled:  true,
					APIURL:   "https://own.example/v1",
					APIKey:   "own-key",
					Model:    "own-model",
					Protocol: "openai",
				},
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	decision := ownerRouteDecisionFor(context.Background(), ownerRouteOptInRequest(), &auth.ViewerPrincipal{
		TenantID: "tenant-a",
		UserID:   "alice",
		Email:    "alice@example.com",
	})
	if decision == nil {
		t.Fatal("no owner route decision")
	}
	if decision.Unavailable {
		t.Fatalf("decision = %#v, want the owner's own model", decision)
	}
	if decision.Provider == nil || decision.Provider.APIURL != "https://own.example/v1" ||
		decision.Provider.APIKey != "own-key" || decision.Provider.Model != "own-model" {
		t.Fatalf("provider = %#v", decision.Provider)
	}
}

// An owner who runs one role on the official service keeps the service
// route: the official service is part of their configuration.
func TestOwnerRouteDecisionKeepsTheServiceRouteForAnOfficialOwner(t *testing.T) {
	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{HasOfficial: true, Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config: &im.HubLLMConfig{Enabled: true, APIURL: "https://own.example/v1", APIKey: "own-key", Model: "own-model"},
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	decision := ownerRouteDecisionFor(context.Background(), ownerRouteOptInRequest(), &auth.ViewerPrincipal{UserID: "alice"})
	if decision != nil {
		t.Fatalf("decision = %#v, want the service route", decision)
	}
}

// The owner's own model cannot run without its credential, and the official
// service is not a substitute for it.
func TestOwnerRouteDecisionReportsAMissingCredential(t *testing.T) {
	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config:            &im.HubLLMConfig{Enabled: true, APIURL: "https://own.example/v1", Model: "own-model"},
				CredentialMissing: true,
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	decision := ownerRouteDecisionFor(context.Background(), ownerRouteOptInRequest(), &auth.ViewerPrincipal{UserID: "alice"})
	if decision == nil {
		t.Fatal("no owner route decision")
	}
	if !decision.Unavailable {
		t.Fatalf("decision = %#v, want the missing credential reported", decision)
	}
}

// The request runs on the owner's own provider, with the owner's own
// credential, and the answer comes back to the caller.
func TestServeOwnerRouteLLMRequestRunsOnTheOwnerProvider(t *testing.T) {
	var gotPath, gotAuth, gotModel string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		gotModel, _ = body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"own","model":"own-model","choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	}))
	defer upstream.Close()

	decision := &ownerRouteDecision{
		ProviderID: "owner:alice",
		Provider: &im.LLMProvider{
			ID: "owner:alice", Name: "owner:alice",
			APIURL: upstream.URL + "/v1", APIKey: "own-key", Model: "own-model", Protocol: "openai",
		},
		Model: &llmservice.AuthorizedModel{Name: "own-model"},
	}
	body := map[string]any{"model": "auto", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	req := httptest.NewRequest(http.MethodPost, "/api/llm/v1/chat/completions", strings.NewReader(`{"model":"auto"}`))
	rec := httptest.NewRecorder()

	respBody, _, status, providerID, _, err := serveOwnerRouteLLMRequest(rec, req, decision, body, "auto")
	if err != nil {
		t.Fatalf("serve owner route: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if providerID != "owner:alice" {
		t.Fatalf("provider id = %q", providerID)
	}
	if !strings.Contains(string(respBody), "hi") {
		t.Fatalf("body = %s", respBody)
	}
	if !strings.Contains(gotPath, "chat/completions") {
		t.Fatalf("upstream path = %q", gotPath)
	}
	if !strings.Contains(gotAuth, "own-key") {
		t.Fatalf("upstream auth = %q", gotAuth)
	}
	if gotModel != "own-model" {
		t.Fatalf("upstream model = %q, want the owner's own model", gotModel)
	}
}

// The owner route is opt-in per request: a request that did not ask for it
// keeps the service route, because an explicit "MaClaw 官方" selection must
// never be replaced by the account's leftover model configuration.
func TestOwnerRouteDecisionSkipsWithoutTheOptInHeader(t *testing.T) {
	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config: &im.HubLLMConfig{Enabled: true, APIURL: "https://own.example/v1", APIKey: "own-key", Model: "own-model"},
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	principal := &auth.ViewerPrincipal{UserID: "alice"}
	for _, headerValue := range []string{"", "0", "true"} {
		req := httptest.NewRequest(http.MethodPost, "/api/llm/v1/chat/completions", strings.NewReader("{}"))
		if headerValue != "" {
			req.Header.Set(llmpool.OwnerModelRouteHeader, headerValue)
		}
		if decision := ownerRouteDecisionFor(context.Background(), req, principal); decision != nil {
			t.Fatalf("header=%q decision = %#v, want the service route", headerValue, decision)
		}
	}
	if decision := ownerRouteDecisionFor(context.Background(), nil, principal); decision != nil {
		t.Fatalf("nil request decision = %#v, want the service route", decision)
	}
}

// A request that pins a service group has named its route too; the owner
// default never overrides it.
func TestOwnerRouteDecisionSkipsAnExplicitServiceGroupPin(t *testing.T) {
	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config: &im.HubLLMConfig{Enabled: true, APIURL: "https://own.example/v1", APIKey: "own-key", Model: "own-model"},
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	req := ownerRouteOptInRequest()
	req.Header.Set(llmpool.ServiceGroupIDHeader, llmservice.MaClawOfficialServiceGroupID)
	if decision := ownerRouteDecisionFor(context.Background(), req, &auth.ViewerPrincipal{UserID: "alice"}); decision != nil {
		t.Fatalf("decision = %#v, want the explicitly pinned group", decision)
	}
}

// End to end: the same viewer token and the same owner route set answer on
// the official service without the opt-in header, and on the owner's model
// with it.
func TestLLMV1ChatCompletionsHandlerOwnerRouteIsRequestLevelOptIn(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	viewerToken, _ := issueViewerToken(t, identity, "owner-route@example.com")
	ctx := context.Background()
	system := newTestLLMServiceSystemSettings()
	globalLLMEndpointUserLimiter.reset()
	globalProviderResilience.reset()
	defer globalLLMEndpointUserLimiter.reset()
	defer globalProviderResilience.reset()
	invalidateLLMRuntimeCaches(system)

	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{
			ID:           "official-group",
			Name:         "Official",
			AccessPolicy: llmservice.AccessPolicyFree,
			Models:       []llmservice.ModelServiceModel{{Name: "auto", ProviderIDs: []string{"provider-a"}}},
		}},
		UserBindings: []llmservice.UserBinding{{Email: "owner-route@example.com", ServiceGroupIDs: []string{"official-group"}}},
	}); err != nil {
		t.Fatalf("save service registry: %v", err)
	}

	official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":    "official",
			"model": "auto",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "official answered"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	defer official.Close()
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":    "own",
			"model": "own-model",
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": "owner model answered"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer own.Close()

	if err := im.SaveLLMProviderRegistry(ctx, system, &im.LLMProviderRegistry{
		Providers: []im.LLMProvider{{ID: "provider-a", APIURL: official.URL, Model: "test-model"}},
	}); err != nil {
		t.Fatalf("save provider registry: %v", err)
	}
	invalidateLLMRuntimeCaches(system)

	im.SetOwnerRouteSetResolver(func(context.Context, string) *im.OwnerRouteSet {
		return &im.OwnerRouteSet{Routes: map[string]*im.OwnerRoute{
			agentservice.LLMRoleForeground: {
				Config: &im.HubLLMConfig{
					Enabled: true, APIURL: own.URL + "/v1", APIKey: "own-key", Model: "own-model", Protocol: "openai",
				},
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	handler := LLMV1ChatCompletionsHandler(identity, system, nil)
	do := func(optIn bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/llm/v1/chat/completions",
			strings.NewReader(`{"model":"auto","messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", "Bearer "+viewerToken)
		req.Header.Set("Content-Type", "application/json")
		if optIn {
			req.Header.Set(llmpool.OwnerModelRouteHeader, "1")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	rec := do(false)
	if rec.Code != http.StatusOK {
		t.Fatalf("official request status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "official answered") {
		t.Fatalf("official request body = %s", rec.Body.String())
	}
	if got := rec.Header().Get("X-MaClaw-Upstream-Provider"); strings.HasPrefix(got, "owner:") {
		t.Fatalf("official request was routed to owner provider %q", got)
	}

	rec = do(true)
	if rec.Code != http.StatusOK {
		t.Fatalf("opt-in request status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "owner model answered") {
		t.Fatalf("opt-in request body = %s", rec.Body.String())
	}
	if got := rec.Header().Get("X-MaClaw-Upstream-Provider"); !strings.HasPrefix(got, "owner:") {
		t.Fatalf("opt-in request provider = %q, want owner route", got)
	}
}
