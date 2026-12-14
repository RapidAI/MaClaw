package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const ownerRouteConfigPath = "/api/v1/admin/tenants/maclaw-tenant/users/user_alice/config"

// ownerRouteSrv stands in for the MaClawSrv that runs one owner's bots. It
// answers the owner's model configuration and counts the reads.
//
// The plain configuration endpoint masks every secret, the way the real srv
// does. The service export carries the credential.
type ownerRouteSrv struct {
	appConfig map[string]any
	reads     int
	fail      bool
	noExport  bool
}

func (s *ownerRouteSrv) serve(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/v1/admin/export":
			s.reads++
			if s.fail {
				http.Error(w, "srv offline", http.StatusServiceUnavailable)
				return
			}
			if s.noExport {
				http.Error(w, "export refused", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"users": []any{map[string]any{
					"config": map[string]any{"app_config": s.appConfig},
				}},
			})
		case ownerRouteConfigPath:
			s.reads++
			if s.fail {
				http.Error(w, "srv offline", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"app_config": maskOwnerRouteKeys(s.appConfig)})
		default:
			http.Error(w, "unexpected path "+req.URL.Path, http.StatusNotFound)
		}
	}
}

// maskOwnerRouteKeys masks every provider credential, the way the srv's
// plain configuration endpoint does.
func maskOwnerRouteKeys(appConfig map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range appConfig {
		out[key] = value
	}
	providers, ok := out["maclaw_llm_providers"].([]any)
	if !ok {
		return out
	}
	masked := make([]any, 0, len(providers))
	for _, item := range providers {
		provider, ok := item.(map[string]any)
		if !ok {
			masked = append(masked, item)
			continue
		}
		row := map[string]any{}
		for key, value := range provider {
			row[key] = value
		}
		if key, _ := row["key"].(string); key != "" {
			row["key"] = "******"
		}
		masked = append(masked, row)
	}
	out["maclaw_llm_providers"] = masked
	return out
}

// newOwnerRouteService builds a service whose tenant srv answers with the
// given model configuration.
func newOwnerRouteService(t *testing.T, rec record, srv *ownerRouteSrv) *Service {
	t.Helper()
	server := httptest.NewServer(srv.serve(t))
	t.Cleanup(server.Close)
	rec.BaseURL = server.URL
	rec.AdminSecret = "admin-secret"
	rec.Principals = []ownerPrincipal{{
		HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
		APIKey: "key-alice", APISecret: "sec-alice",
	}}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = server.Client()
	useDirectNodeDial(svc)
	return svc
}

// ownerRouteCustomConfig is the model configuration an owner really holds:
// a third-party provider for every role and the administrator's official
// pin underneath it.
func ownerRouteCustomConfig() map[string]any {
	xai := corelib.MaclawLLMLegacyProviderID("xAI-Grok")
	work := corelib.MaclawLLMLegacyProviderID("WorkBuddy 国际版")
	return map[string]any{
		"maclaw_bot_llm_mode": "custom",
		"maclaw_llm_current_provider": "hub-llm",
		"maclaw_llm_providers": []any{
			map[string]any{"name": "hub-llm", "url": "https://hub.example/api/llm/v1", "key": "viewer", "model": "auto", "is_hub_service": true},
			map[string]any{"name": "xAI-Grok", "url": "https://api.x.ai/v1", "key": "sk-xai", "model": "grok-4.7", "protocol": "openai", "wire_api": "responses"},
			map[string]any{"name": "WorkBuddy 国际版", "url": "https://www.workbuddy.ai/v2", "key": "wb-token", "model": "deepseek-v4.1-flash"},
		},
		"maclaw_llm_profiles": map[string]any{
			"foreground":   map[string]any{"model": "grok-4.7", "inherit_hub": false, "provider_id": xai},
			"background":   map[string]any{"model": "grok-4.7", "inherit_hub": false, "provider_id": xai},
			"computer_use": map[string]any{"model": "grok-4.7", "inherit_hub": false, "provider_id": xai},
			"grounder":     map[string]any{"model": "grok-4.7", "inherit_hub": false, "provider_id": xai},
			"decision":     map[string]any{"model": "deepseek-v4.1-flash", "inherit_hub": false, "provider_id": work},
		},
		"maclaw_hub_bot_roles": map[string]any{
			"foreground": map[string]any{"mode": "pin", "provider": "hub-llm"},
		},
	}
}

// The owner's own model is what runs, role by role.
func TestOwnerLLMRouteReadsTheOwnerSrvConfiguration(t *testing.T) {
	srv := &ownerRouteSrv{appConfig: ownerRouteCustomConfig()}
	svc := newOwnerRouteService(t, ownerLLMTestRecordWithAdminDefault(), srv)
	ctx := context.Background()

	foreground, err := svc.OwnerLLMRoute(ctx, "tenant-a", "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("foreground route: %v", err)
	}
	if foreground == nil {
		t.Fatal("no foreground route")
	}
	if foreground.URL != "https://api.x.ai/v1" || foreground.Model != "grok-4.7" || foreground.Key != "sk-xai" {
		t.Fatalf("foreground route = %#v", foreground)
	}
	if foreground.Official {
		t.Fatal("the owner configured a third-party model, the route must not be official")
	}
	if foreground.CredentialMissing {
		t.Fatal("the credential was readable")
	}

	decision, err := svc.OwnerLLMRoute(ctx, "tenant-a", "alice", agentservice.LLMRoleDecision)
	if err != nil {
		t.Fatalf("decision route: %v", err)
	}
	if decision == nil || decision.URL != "https://www.workbuddy.ai/v2" || decision.Model != "deepseek-v4.1-flash" {
		t.Fatalf("decision route = %#v", decision)
	}
	if decision.Official {
		t.Fatal("the decision model is a third-party model")
	}
}

// A role the owner pinned to the official service resolves to it. That is
// the one case where the official route may serve the call.
func TestOwnerLLMRouteReportsTheOfficialRole(t *testing.T) {
	config := ownerRouteCustomConfig()
	config["maclaw_bot_llm_mode"] = "default"
	config["maclaw_llm_profiles"] = map[string]any{}
	srv := &ownerRouteSrv{appConfig: config}
	svc := newOwnerRouteService(t, ownerLLMTestRecordWithAdminDefault(), srv)

	route, err := svc.OwnerLLMRoute(context.Background(), "tenant-a", "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("foreground route: %v", err)
	}
	if route == nil || !route.Official {
		t.Fatalf("route = %#v, want the official route", route)
	}
}

// A third-party model whose credential cannot be read is still the owner's
// model. The route says so instead of pointing at the official service.
func TestOwnerLLMRouteReportsAMissingCredential(t *testing.T) {
	srv := &ownerRouteSrv{appConfig: ownerRouteCustomConfig(), noExport: true}
	svc := newOwnerRouteService(t, ownerLLMTestRecordWithAdminDefault(), srv)

	route, err := svc.OwnerLLMRoute(context.Background(), "tenant-a", "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("foreground route: %v", err)
	}
	if route == nil {
		t.Fatal("no foreground route")
	}
	if route.Official {
		t.Fatal("the owner configured a third-party model, the route must not be official")
	}
	if !route.CredentialMissing {
		t.Fatalf("route = %#v, want the missing credential reported", route)
	}
	if route.Key != "" {
		t.Fatalf("route carries a masked credential: %#v", route)
	}
}

// The account may live under the Hub tenant while the caller carries the
// srv tenant. The route still has to find the owner's model.
func TestOwnerLLMRouteFindsTheAccountUnderTheHubTenant(t *testing.T) {
	srv := &ownerRouteSrv{appConfig: ownerRouteCustomConfig()}
	rec := ownerLLMTestRecordWithAdminDefault()
	settings := &memSettings{}
	rec.Principals = []ownerPrincipal{{
		HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice",
		APIKey: "key-alice", APISecret: "sec-alice",
	}}
	server := httptest.NewServer(srv.serve(t))
	t.Cleanup(server.Close)
	rec.BaseURL = server.URL
	rec.AdminSecret = "admin-secret"
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey(store.DefaultTenantID), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = server.Client()
	useDirectNodeDial(svc)

	route, err := svc.OwnerLLMRoute(context.Background(), "tenant_8244acfc", "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("foreground route: %v", err)
	}
	if route == nil || route.URL != "https://api.x.ai/v1" || route.Model != "grok-4.7" {
		t.Fatalf("route = %#v", route)
	}
	if route.Official {
		t.Fatal("the owner configured a third-party model")
	}
}

// An unreachable srv must not drop the model the owner configured: the
// stored choice answers instead.
func TestOwnerLLMRouteFallsBackToTheStoredChoice(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	storeOwnerBotLLM(&rec, "alice", ownerBotLLM{
		Mode: corelib.MaclawGoLLMModeCustom,
		Foreground: &ownerLLMOverride{
			Name: "xAI-Grok", URL: "https://api.x.ai/v1", Key: "sk-xai", Model: "grok-4.7", Protocol: "openai",
		},
	})
	srv := &ownerRouteSrv{fail: true}
	svc := newOwnerRouteService(t, rec, srv)

	route, err := svc.OwnerLLMRoute(context.Background(), "tenant-a", "alice", agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("foreground route: %v", err)
	}
	if route == nil {
		t.Fatal("no foreground route")
	}
	if route.URL != "https://api.x.ai/v1" || route.Model != "grok-4.7" {
		t.Fatalf("route = %#v", route)
	}
	if route.Official {
		t.Fatal("the stored choice is a third-party model")
	}
}
