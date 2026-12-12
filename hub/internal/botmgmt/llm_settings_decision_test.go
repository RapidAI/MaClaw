package botmgmt

import (
	"context"
	"testing"
)

// The administrator can pin a model for the decision (what a message MEANS)
// separately from the foreground model. It travels to MaClawSrv under
// maclaw_hub_bot_roles, like every other role, and it names the provider
// rather than its stored id.
func TestPushBotOwnerLLMWritesTheDecisionRole(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Roles = LLMRoles{
		Decision: LLMRoleAssignment{Mode: "pin", Provider: "lp_admin0000000001"},
	}
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	loaded, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", loaded, "alice", true); err != nil {
		t.Fatal(err)
	}
	cfg := recorder.last(t)
	roles, _ := cfg["maclaw_hub_bot_roles"].(map[string]any)
	if roles == nil {
		t.Fatalf("expected maclaw_hub_bot_roles to be written, got %#v", cfg["maclaw_hub_bot_roles"])
	}
	dc, _ := roles["decision"].(map[string]any)
	if dc["mode"] != "pin" || dc["provider"] != "Admin Pick" {
		t.Fatalf("decision role = %#v", dc)
	}
}

// An unset decision role follows the foreground role: it is not a pin of
// its own, so the payload says inherit.
func TestPushBotOwnerLLMLeavesTheDecisionRoleInherited(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	rec.LLM.Roles = LLMRoles{
		Background: LLMRoleAssignment{Mode: "pin", Provider: "lp_admin0000000001"},
	}
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	loaded, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.writeBotOwnerLLM(ctx, "tenant-a", loaded, "alice", true); err != nil {
		t.Fatal(err)
	}
	cfg := recorder.last(t)
	roles, _ := cfg["maclaw_hub_bot_roles"].(map[string]any)
	if roles == nil {
		t.Fatalf("expected maclaw_hub_bot_roles to be written, got %#v", cfg["maclaw_hub_bot_roles"])
	}
	dc, _ := roles["decision"].(map[string]any)
	if dc["mode"] != "inherit" {
		t.Fatalf("decision role = %#v, want inherit", dc)
	}
}
