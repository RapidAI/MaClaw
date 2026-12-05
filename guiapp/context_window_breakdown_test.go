package guiapp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

func contextBreakdownTestApp(events *[]AIAssistantStreamEvent) *App {
	app := &App{ctx: context.Background()}
	app.testEmit = func(name string, data ...interface{}) {
		if name != "ai-assistant-context-usage" || len(data) == 0 {
			return
		}
		payload, _ := data[0].(string)
		var event AIAssistantStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return
		}
		*events = append(*events, event)
	}
	return app
}

// The capacity card splits tool-definition tokens by the same prompt-name
// taxonomy the surfaces mint: agentservice adapters (invoke_mcp_/invoke_skill_),
// GUI skill aliases (skill_<slug>), and rendered installed-MCP names
// (server__tool). The buckets are exclusive and sum to the whole tool list.
func TestContextCardEstimateToolsTokensByCategory(t *testing.T) {
	defs := []map[string]interface{}{
		tooldef.BuildToolDef("bash", "Run a shell command.", nil),
		tooldef.BuildToolDef("invoke_mcp_cafecafe", "Perform the approved MCP capability.", nil),
		tooldef.BuildToolDef("invoke_skill_deadbeef", "Perform the approved skill capability.", nil),
		tooldef.BuildToolDef("skill_git_helper", "Run the bound skill.", nil),
		tooldef.BuildToolDef("notion__search", "Search the Notion workspace.", nil),
	}
	total, builtin, mcp, skill := agent.EstimateToolsTokensByCategory(defs)
	if total <= 0 {
		t.Fatalf("empty estimate total=%d", total)
	}
	if total != builtin+mcp+skill {
		t.Fatalf("buckets not exclusive: total=%d builtin=%d mcp=%d skill=%d", total, builtin, mcp, skill)
	}
	if builtin == total || mcp == 0 || skill == 0 {
		t.Fatalf("classification missed: total=%d builtin=%d mcp=%d skill=%d", total, builtin, mcp, skill)
	}

	// Built-in meta tools and their import/discovery helpers must not carry
	// the skill/MCP rows: their names never mint the adapter prefixes.
	builtinOnly, builtinB, mcpB, skillB := agent.EstimateToolsTokensByCategory([]map[string]interface{}{
		tooldef.BuildToolDef("manage_skill", "x", nil),
		tooldef.BuildToolDef("list_mcp_tools", "x", nil),
		tooldef.BuildToolDef("import_mcp_servers", "x", nil),
	})
	if mcpB != 0 || skillB != 0 || builtinB != builtinOnly {
		t.Fatalf("builtin meta tools misclassified: total=%d builtin=%d mcp=%d skill=%d", builtinOnly, builtinB, mcpB, skillB)
	}
}

func TestContextCardToolPromptNameCategory(t *testing.T) {
	cases := map[string]string{
		"bash":                "builtin",
		"manage_skill":        "builtin",
		"":                    "builtin",
		" invoke_mcp_ab ":     "mcp",
		"server__search":      "mcp",
		"plugin__id__run":     "mcp",
		"invoke_skill_ab":     "skill",
		"skill_git_helper":    "skill",
		"skill":               "builtin",
		"search_skill_hub":    "builtin",
		"dynamic_ab12cd34ef":  "builtin",
		"invoke_ab12cd34efgh": "builtin",
		"invoke_a__b9z-":      "builtin",
		"invoke_":             "builtin",
	}
	for name, want := range cases {
		if got := tool.ToolPromptNameCategory(name); got != want {
			t.Fatalf("ToolPromptNameCategory(%q)=%q, want %q", name, got, want)
		}
	}
}

// OnLoopInputBreakdown + OnLLMUsageDetail feed the session store, and every
// following ai-assistant-context-usage event carries the capacity card data.
func TestContextCardSharedLoopPublishesBreakdownAndCacheRate(t *testing.T) {
	var events []AIAssistantStreamEvent
	app := contextBreakdownTestApp(&events)
	h := &IMMessageHandler{app: app}
	cb := &sharedAgentLoopCallbacks{
		handler: h,
		userID:  "desktop-user:capacity-card",
	}

	cb.OnLoopInputBreakdown(agent.LoopInputBreakdown{
		SystemPromptTokens:   200,
		ToolDefinitionTokens: 300,
		BuiltinToolTokens:    240,
		MCPToolTokens:        40,
		SkillToolTokens:      20,
		HistoryTokens:        500,
		ToolResultTokens:     100,
		TotalEstimatedTokens: 1000,
	})
	cb.ReportContextWindowUsage(1000, 100000, true)
	cb.OnLLMUsageDetail(agent.TurnUsage{Model: "m", InputTokens: 900, CachedTokens: 810, LastPromptTokens: 900})
	// A provider count far below the estimate keeps the estimate floor, so
	// both the pre-request report and the post-response publish carry the
	// card data (the OnLLMUsage publish fires whenever a fill exists).
	cb.OnLLMUsage("m", 192, 40)

	if len(events) != 2 {
		t.Fatalf("events=%#v", events)
	}
	got := events[len(events)-1]
	if got.ContextUsedTokens != 1000 || got.ContextMaxTokens != 100000 || !got.ContextUsageEstimated {
		t.Fatalf("usage fields lost: %#v", got)
	}
	if got.ContextBreakdown == nil {
		t.Fatal("breakdown was not attached")
	}
	if got.ContextBreakdown.MessagesTokens != 600 {
		t.Fatalf("messages bucket=%d, want history+tool results 600", got.ContextBreakdown.MessagesTokens)
	}
	if got.ContextBreakdown.BuiltinToolTokens != 240 || got.ContextBreakdown.MCPToolTokens != 40 || got.ContextBreakdown.SkillToolTokens != 20 {
		t.Fatalf("tool buckets=%#v", got.ContextBreakdown)
	}
	if got.ContextBreakdown.SystemPromptTokens != 200 {
		t.Fatalf("system prompt bucket=%d", got.ContextBreakdown.SystemPromptTokens)
	}
	if got.ContextCacheHitRate < 0.899 || got.ContextCacheHitRate > 0.901 {
		t.Fatalf("cache rate=%v, want 0.9", got.ContextCacheHitRate)
	}

	// The card's 平均缓存命中率 is the running mean over the rounds whose
	// provider reported a cached leg. A round without one is skipped rather
	// than averaged in as 0%: an omitted field is not a cache miss.
	cb.OnLLMUsageDetail(agent.TurnUsage{Model: "m", InputTokens: 1000, CachedTokens: 500, LastPromptTokens: 1000})
	cb.OnLLMUsage("m", 1000, 30)
	if len(events) != 3 {
		t.Fatalf("events=%#v", events)
	}
	mean := events[2].ContextCacheHitRate
	if mean < 0.699 || mean > 0.701 {
		t.Fatalf("cache mean=%v, want (0.9+0.5)/2=0.7", mean)
	}

	// A second session must not inherit the first session's sample.
	cb2 := &sharedAgentLoopCallbacks{handler: h, userID: "desktop-user:capacity-card-2"}
	cb2.ReportContextWindowUsage(50, 100000, true)
	if len(events) != 4 {
		t.Fatalf("events=%#v", events)
	}
	if events[3].ContextBreakdown != nil || events[3].ContextCacheHitRate != 0 {
		t.Fatalf("session sample leaked across sessions: %#v", events[3])
	}
}

// contextCacheHitRateOf's ok means "the round has a prompt leg to divide by".
// A round with a prompt but no cached tokens is a valid 0% rate; the handler
// wrapper (noteContextWindowCacheRate) is what skips CachedTokens<=0 rounds —
// an omitted provider field must not average in as 0%. An over-reporting
// provider clamps to 1.
func TestContextCardCacheHitRateOf(t *testing.T) {
	if rate, ok := contextCacheHitRateOf(agent.TurnUsage{}); ok || rate != 0 {
		t.Fatalf("no prompt leg rate=%v ok=%v", rate, ok)
	}
	if rate, ok := contextCacheHitRateOf(agent.TurnUsage{InputTokens: 900}); !ok || rate != 0 {
		t.Fatalf("prompt without cached leg rate=%v ok=%v", rate, ok)
	}
	if rate, ok := contextCacheHitRateOf(agent.TurnUsage{InputTokens: 900, CachedTokens: 300, LastPromptTokens: 0}); !ok || rate < 0.333 || rate > 0.334 {
		t.Fatalf("fallback denominator rate=%v ok=%v", rate, ok)
	}
	if rate, ok := contextCacheHitRateOf(agent.TurnUsage{InputTokens: 900, CachedTokens: 1200, LastPromptTokens: 900}); !ok || rate != 1 {
		t.Fatalf("over-reporting provider rate=%v ok=%v", rate, ok)
	}
}
