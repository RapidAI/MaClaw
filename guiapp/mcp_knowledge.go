package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
)

// mcpKnowledgeSearch is the read-only local-knowledge surface exposed through
// this computer's MCP service. It deliberately reuses the GUI knowledge tool so
// desktop bots and MCP callers receive the same scoped owner-library results as
// the user-facing assistant, without opening a second knowledge API.
func (a *App) mcpKnowledgeSearch(_ context.Context, query string, limit int) (map[string]any, error) {
	if a == nil {
		return nil, errors.New("这台电脑的知识库还没有准备好")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("missing query argument")
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 50 {
		limit = 50
	}
	raw := a.toolKnowledgeSearch(map[string]interface{}{
		"query": query,
		"limit": limit,
	})
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("知识库检索结果格式错误: %w", err)
	}
	if ok, _ := payload["ok"].(bool); !ok {
		msg, _ := payload["error"].(string)
		if strings.TrimSpace(msg) == "" {
			msg = "知识库检索失败"
		}
		return payload, errors.New(strings.TrimSpace(msg))
	}
	// Knowledge reuse is not limited to the document library: the owner's
	// long-term memory (hosts, passwords-as-hints, past session facts) is where
	// operational facts usually land first. Recall it with the same query so
	// one local_knowledge_search call covers both stores, and the cloud bot
	// never has to read memory.db/memories.json directly.
	if recall := a.mcpMemoryRecallForKnowledge(query, limit); recall != "" {
		payload["memory_recall"] = recall
	}
	return payload, nil
}

// mcpMemoryRecallForKnowledge recalls the machine owner's long-term memory
// for the knowledge-search query. It is strictly read-only: the action is
// fixed to recall, pagination/exhaustive scans are disabled (StrictOwner), and
// the output is fenced as untrusted reference data because it travels into the
// cloud model context. Empty or error outputs collapse to "" so the knowledge
// payload stays clean when memory has nothing to add.
func (a *App) mcpMemoryRecallForKnowledge(query string, limit int) string {
	if a == nil {
		return ""
	}
	a.ensureMemoryStore()
	a.memoryStoreMu.RLock()
	store := a.memoryStore
	a.memoryStoreMu.RUnlock()
	if store == nil {
		return ""
	}
	// Memory entries can be long session summaries, and the recall ranking is
	// relevance-ordered, so a small entry count plus a hard size cap keeps the
	// most relevant facts while bounding what travels into the cloud model
	// context on every knowledge search.
	if limit <= 0 || limit > 4 {
		limit = 4
	}
	out := strings.TrimSpace(corememory.HandleTool(store, map[string]interface{}{
		"action": "recall",
		"query":  query,
		"limit":  limit,
	}, corememory.ToolOptions{
		OwnerID:     desktopUserID,
		StrictOwner: true,
	}))
	if out == "" || strings.HasPrefix(out, "No relevant memories") || strings.HasPrefix(out, "missing query") {
		return ""
	}
	const maxRunes = 2400
	if runes := []rune(out); len(runes) > maxRunes {
		out = string(runes[:maxRunes]) + "\n…(更多记忆条目已省略)"
	}
	return corememory.WrapUntrustedRecall("memory", out)
}
