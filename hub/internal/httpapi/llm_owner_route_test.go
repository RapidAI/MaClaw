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
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
)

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

	decision := ownerRouteDecisionFor(context.Background(), &auth.ViewerPrincipal{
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

	decision := ownerRouteDecisionFor(context.Background(), &auth.ViewerPrincipal{UserID: "alice"})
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
				Config:           &im.HubLLMConfig{Enabled: true, APIURL: "https://own.example/v1", Model: "own-model"},
				CredentialMissing: true,
			},
		}}
	})
	t.Cleanup(func() { im.SetOwnerRouteSetResolver(nil) })

	decision := ownerRouteDecisionFor(context.Background(), &auth.ViewerPrincipal{UserID: "alice"})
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
