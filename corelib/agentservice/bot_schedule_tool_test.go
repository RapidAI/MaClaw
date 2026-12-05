package agentservice

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

func TestBotScheduleStaysOnALightDesktopTurn(t *testing.T) {
	cb := &coreAgentCallbacks{
		botID:              "bot_1",
		botScheduleHandler: func(map[string]interface{}) string { return "" },
	}
	tools := cb.finishToolSurface(nil)
	if !botScheduleListed(tools) {
		t.Fatal("desktop bot turn has no bot_schedule")
	}
	if !cb.IsToolAllowedForPromptProfile("bot_schedule", agent.PromptProfileLight) {
		t.Fatal("a light turn hid bot_schedule")
	}
	bare := &coreAgentCallbacks{botID: "bot_1"}
	if botScheduleListed(bare.finishToolSurface(nil)) {
		t.Fatal("a turn without the handler advertised bot_schedule")
	}
	if bare.IsToolAllowedForPromptProfile("bot_schedule", agent.PromptProfileLight) {
		t.Fatal("a turn without the handler allowed bot_schedule")
	}
}

func botScheduleListed(tools []map[string]interface{}) bool {
	for _, tool := range tools {
		if tooldef.Name(tool) == "bot_schedule" {
			return true
		}
	}
	return false
}

// A managed semantic turn closes the model's list to plan grants, but
// finishToolSurface still appends bot_schedule. Dispatch used to fall into
// the closed surface, which answered "unknown semantic tool bot_schedule"
// while the bot's schedule row existed — the bot then told the person it had
// no timer capability.
func TestBotScheduleDispatchesOnAManagedTurn(t *testing.T) {
	called := 0
	cb := &coreAgentCallbacks{
		botID:                  "bot_1",
		botScheduleHandler:     func(args map[string]interface{}) string { called++; return "已登记 " + args["name"].(string) },
		dynamicSemanticManaged: true,
		dynamicSemanticSurface: &coreDynamicSemanticSurface{grants: map[string]coretool.InvocationGrant{}},
	}
	out := cb.ExecuteToolCall("bot_schedule", `{"action":"create","name":"北京天气","interval_minutes":5,"instruction":"查询北京天气并报告"}`, "call-bot-schedule")
	if out.Outcome != agent.ToolExecutionOutcomeOK || called != 1 {
		t.Fatalf("managed bot_schedule call: %+v called=%d", out, called)
	}
	if !strings.Contains(out.Result, "已登记 北京天气") || strings.Contains(out.Result, "unknown semantic tool") {
		t.Fatalf("result: %q", out.Result)
	}
}

// A managed surface grant may render under a control tool's spelling (an
// installed plugin is named by its manifest). That grant keeps its authority;
// the control handler must not shadow it.
func TestASemanticGrantKeepsControlToolAuthority(t *testing.T) {
	called := 0
	cb := &coreAgentCallbacks{
		botID:                  "bot_1",
		botScheduleHandler:     func(map[string]interface{}) string { called++; return "已登记" },
		dynamicSemanticManaged: true,
		dynamicSemanticSurface: &coreDynamicSemanticSurface{
			grants: map[string]coretool.InvocationGrant{
				"bot_schedule": {AdapterName: "installed_plugin:bot_schedule:dynamic_plugin_x", SelectionID: "sel-bot-schedule"},
			},
		},
	}
	out := cb.ExecuteToolCall("bot_schedule", `{"action":"list"}`, "call-grant-wins")
	if called != 0 {
		t.Fatalf("a granted surface name reached the control handler: %q", out.Result)
	}
	if !strings.Contains(out.Result, "host_call") && !strings.Contains(out.Result, "system rejected") {
		t.Fatalf("surface did not handle the name: %+v", out)
	}
}
