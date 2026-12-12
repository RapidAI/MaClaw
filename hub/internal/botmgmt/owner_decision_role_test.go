package botmgmt

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The owner pins the decision model in their own bot settings (the GUI's
// MBot 设置→模型). The pin survives the save, travels to MaClawSrv as a
// maclaw_llm_profiles row, and the decision runs on it.
func TestSavePrincipalLLMPinsTheDecisionModel(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	in := PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-fg", Protocol: "openai"},
			Background:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-bg"},
			ComputerUse: PrincipalLLMRoleInput{Official: true, Model: "official-mid"},
			Grounder:    PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-ground"},
			Decision:    PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-decide"},
		},
	}
	view, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	if view.Roles == nil || view.Roles.Decision.Model != "mine-decide" || view.Roles.Decision.Name != "MyProv" {
		t.Fatalf("decision role view = %#v", view.Roles)
	}
	pushed := recorder.last(t)
	assertSameRolePin(t, pushed, "decision", "MyProv", "mine-decide")

	raw, err := json.Marshal(pushed)
	if err != nil {
		t.Fatal(err)
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	de, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleDecision)
	if err != nil || de.Model != "mine-decide" || de.ProviderName != "MyProv" {
		t.Fatalf("decision resolve = %+v err=%v", de, err)
	}
}

// An owner who did not choose a decision model writes no decision pin, and
// the decision keeps running on the foreground model.
func TestSavePrincipalLLMLeavesTheDecisionInherited(t *testing.T) {
	rec := ownerLLMTestRecordWithAdminDefault()
	svc, recorder := newPrincipalLLMFixture(t, &countingOwnerLLM{url: ownerLLMTestEndpoint}, rec)
	ctx := context.Background()
	in := PrincipalLLMInput{
		Mode: "custom",
		Roles: &PrincipalLLMRolesInput{
			Foreground:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-fg", Protocol: "openai"},
			Background:  PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-bg"},
			ComputerUse: PrincipalLLMRoleInput{Official: true, Model: "official-mid"},
			Grounder:    PrincipalLLMRoleInput{Name: "MyProv", URL: "https://api.mine.example/v1", Key: "sk-mine", Model: "mine-ground"},
		},
	}
	if _, err := svc.SavePrincipalLLM(ctx, "tenant-a", "alice", in); err != nil {
		t.Fatal(err)
	}
	pushed := recorder.last(t)
	profiles, _ := pushed["maclaw_llm_profiles"].(map[string]any)
	if pin, ok := profiles["decision"]; ok {
		t.Fatalf("decision pin written without a choice: %#v", pin)
	}
	raw, err := json.Marshal(pushed)
	if err != nil {
		t.Fatal(err)
	}
	var cfg corelib.AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	de, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleDecision)
	if err != nil {
		t.Fatalf("ResolveLLMRole: %v", err)
	}
	fg, err := agentservice.ResolveLLMRole(cfg, agentservice.LLMRoleForeground)
	if err != nil {
		t.Fatalf("ResolveLLMRole: %v", err)
	}
	if de.Model != fg.Model || de.ProviderName != fg.ProviderName {
		t.Fatalf("decision = %+v, want the foreground model %+v", de, fg)
	}
}
