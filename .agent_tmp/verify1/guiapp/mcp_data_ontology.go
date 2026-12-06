package guiapp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

// appendMCPDataOntologyDefinitions adds the five read-only ontology tools to
// tools/list. The list does not depend on the ontology switch. A closed
// switch refuses at call time.
func appendMCPDataOntologyDefinitions(defs []map[string]any) []map[string]any {
	for _, def := range knowledge.DataOntologyToolDefs() {
		fn, _ := def["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		desc, _ := fn["description"].(string)
		params := fn["parameters"]
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		defs = append(defs, map[string]any{
			"name":        name,
			"description": desc,
			"inputSchema": params,
		})
	}
	return defs
}

// mcpDispatchDataOntology handles the five ontology names before the task
// switch. JSON results stay successful. A plain refusal is isError so the
// bot relay surfaces the text instead of treating it as a normal answer.
func mcpDispatchDataOntology(ctx context.Context, api mcpTaskAPI, name string, args map[string]any) (map[string]any, bool) {
	if !dataOntologyReadTool(name) {
		return nil, false
	}
	caller, ok := api.(interface {
		mcpDataOntologyCall(context.Context, string, map[string]any) (string, bool)
	})
	if !ok {
		return mcpToolError("这台电脑的数据本体还没有准备好"), true
	}
	text, isError := caller.mcpDataOntologyCall(ctx, name, args)
	trimmed := strings.TrimSpace(text)
	if !isError && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
		return mcpToolText(json.RawMessage(trimmed), false), true
	}
	return mcpToolText(text, true), true
}

// mcpDataOntologyCall runs one ontology tool on the desktop personal store.
// An empty owner is the desktop membership read. Open failure and a closed
// switch are the plain refusal, marked as an MCP error.
func (a *App) mcpDataOntologyCall(ctx context.Context, name string, args map[string]any) (string, bool) {
	if a == nil {
		return "data ontology off", true
	}
	store, err := a.openKnowledgeStore()
	if err != nil || store == nil {
		return "data ontology off", true
	}
	defer store.Close()
	if ctx == nil {
		ctx = a.knowledgeContext()
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err.Error(), true
	}
	req := KnowledgeOntologyRequest{}
	text, err := runDataOntologyTool(store, ctx, name, string(raw), a.ontologySearchOptions(req), a.ontologyReadOptions(req))
	if err != nil {
		return err.Error(), true
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return text, false
	}
	return text, true
}

func mcpHostRelayKnowledgeRead(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "knowledge_search", "data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return false
	}
}
