package agentservice

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestApplyHubBotLLMServiceGroupLeavesViewerSelection(t *testing.T) {
	cfg := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto", ServiceGroupID: "system-free"}, map[string]string{
		"hub_bot": "1", "llm_service_group_id": "maclaw_official_group",
	})
	if cfg.ServiceGroupID != "" {
		t.Fatalf("service group = %q, want the GUI viewer path", cfg.ServiceGroupID)
	}
	legacy := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto", ServiceGroupID: "maclaw_official_group"}, map[string]string{
		"hub_bot": "1", "llm_service_group_id": "system-free",
	})
	if legacy.ServiceGroupID != "" {
		t.Fatalf("legacy service group = %q", legacy.ServiceGroupID)
	}
	plain := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{ServiceGroupID: "keep"}, map[string]string{"hub_bot": "0"})
	if plain.ServiceGroupID != "keep" {
		t.Fatalf("non-bot service group = %q", plain.ServiceGroupID)
	}
	ctx := contextWithHubBotLLMGroup(context.Background(), map[string]string{"hub_bot": "1"})
	if !HubBotLLMGroup(ctx) {
		t.Fatal("hub bot context was not marked")
	}
	if HubBotLLMGroup(contextWithHubBotLLMGroup(context.Background(), map[string]string{"hub_bot": "0"})) {
		t.Fatal("non-bot context was marked")
	}
}

func TestApplyHubBotLLMServiceGroupPinsOnlineHelp(t *testing.T) {
	blank := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto", ServiceGroupID: "keep"}, map[string]string{
		"ve_employee_id": "maclaw-help",
	})
	if blank.ServiceGroupID != "system-free" {
		t.Fatalf("blank help group = %q", blank.ServiceGroupID)
	}
	legacy := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto"}, map[string]string{
		"ve_employee_id": "MaClaw-Help", "llm_service_group_id": "ve-service",
	})
	if legacy.ServiceGroupID != "system-free" {
		t.Fatalf("legacy help group = %q", legacy.ServiceGroupID)
	}
	cased := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto"}, map[string]string{
		"ve_employee_id": "maclaw-help", "llm_service_group_id": "SYSTEM-FREE",
	})
	if cased.ServiceGroupID != "system-free" {
		t.Fatalf("cased help group = %q", cased.ServiceGroupID)
	}
	explicit := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{Model: "auto"}, map[string]string{
		"ve_employee_id": "maclaw-help", "llm_service_group_id": "ops-pro",
	})
	if explicit.ServiceGroupID != "ops-pro" {
		t.Fatalf("explicit help group = %q", explicit.ServiceGroupID)
	}
	botWins := applyHubBotLLMServiceGroup(corelib.MaclawLLMConfig{ServiceGroupID: "keep"}, map[string]string{
		"hub_bot": "1", "ve_employee_id": "maclaw-help", "llm_service_group_id": "ops-pro",
	})
	if botWins.ServiceGroupID != "" {
		t.Fatalf("hub bot help group = %q", botWins.ServiceGroupID)
	}
	helpCtx := contextWithHubBotLLMGroup(context.Background(), map[string]string{"ve_employee_id": "maclaw-help"})
	if HubBotLLMGroup(helpCtx) || OnlineHelpLLMGroup(helpCtx) != "system-free" {
		t.Fatalf("help context hub=%v group=%q", HubBotLLMGroup(helpCtx), OnlineHelpLLMGroup(helpCtx))
	}
	named := contextWithHubBotLLMGroup(context.Background(), map[string]string{
		"ve_employee_id": "maclaw-help", "llm_service_group_id": "ops-pro",
	})
	if OnlineHelpLLMGroup(named) != "ops-pro" {
		t.Fatalf("named help context = %q", OnlineHelpLLMGroup(named))
	}
	both := contextWithHubBotLLMGroup(context.Background(), map[string]string{
		"hub_bot": "1", "ve_employee_id": "maclaw-help", "llm_service_group_id": "ops-pro",
	})
	if !HubBotLLMGroup(both) || OnlineHelpLLMGroup(both) != "" {
		t.Fatalf("hub bot context hub=%v group=%q", HubBotLLMGroup(both), OnlineHelpLLMGroup(both))
	}
}
