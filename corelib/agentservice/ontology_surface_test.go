package agentservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func TestOntologySurfaceLocalDataAskLightTurn(t *testing.T) {
	bot := &coreAgentCallbacks{
		instance:           Instance{Metadata: map[string]string{"hub_bot": "1"}},
		runtimeToolInvoker: stubRuntimeInvoker{},
		runtimeTools:       []agentruntime.ToolDefinition{{Name: "local_data_ask"}},
	}
	if !bot.IsToolAllowedForPromptProfile("local_data_ask", agent.PromptProfileLight) {
		t.Fatal("light bot turn lost local_data_ask")
	}
	bot.runtimeTools = nil
	if bot.IsToolAllowedForPromptProfile("local_data_ask", agent.PromptProfileLight) {
		t.Fatal("advertised local_data_ask without a runtime handler")
	}
	employee := &coreAgentCallbacks{}
	if employee.IsToolAllowedForPromptProfile("local_data_ask", agent.PromptProfileLight) {
		t.Fatal("a digital employee gained local_data_ask")
	}
}
