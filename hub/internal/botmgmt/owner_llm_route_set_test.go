package botmgmt

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The set of roles an owner runs on answers one question: does the MaClaw
// official service take part in their configuration at all? An owner whose
// every role runs on a model of their own has no official service in their
// configuration, and no call on their behalf may spend official quota.
func TestOwnerLLMRouteSetReportsNoOfficialRole(t *testing.T) {
	srv := &ownerRouteSrv{appConfig: ownerRouteCustomConfig()}
	svc := newOwnerRouteService(t, ownerLLMTestRecordWithAdminDefault(), srv)

	set, err := svc.OwnerLLMRouteSet(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatalf("owner route set: %v", err)
	}
	if set == nil {
		t.Fatal("no owner route set")
	}
	if set.HasOfficial {
		t.Fatalf("route set = %#v, want no official role", set)
	}
	foreground := set.Route(agentservice.LLMRoleForeground)
	if foreground == nil || foreground.Official {
		t.Fatalf("foreground route = %#v, want the owner's own model", foreground)
	}
	if foreground.URL != "https://api.x.ai/v1" || foreground.Model != "grok-4.7" {
		t.Fatalf("foreground route = %#v", foreground)
	}
	decision := set.Route(agentservice.LLMRoleDecision)
	if decision == nil || decision.URL != "https://www.workbuddy.ai/v2" {
		t.Fatalf("decision route = %#v", decision)
	}
}

// An owner who left a role on the official service keeps it: the official
// service is part of their configuration, and their machines may call it.
func TestOwnerLLMRouteSetReportsAnOfficialRole(t *testing.T) {
	config := ownerRouteCustomConfig()
	config["maclaw_bot_llm_mode"] = "default"
	config["maclaw_llm_profiles"] = map[string]any{}
	srv := &ownerRouteSrv{appConfig: config}
	svc := newOwnerRouteService(t, ownerLLMTestRecordWithAdminDefault(), srv)

	set, err := svc.OwnerLLMRouteSet(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatalf("owner route set: %v", err)
	}
	if set == nil || !set.HasOfficial {
		t.Fatalf("route set = %#v, want the official service in the deal", set)
	}
}
