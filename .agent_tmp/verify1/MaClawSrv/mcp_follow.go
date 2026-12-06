package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
)

// The follow-up note is the same sentence for every MCP server. It names no
// tool: the list above it is that server's own tools, and the model follows
// whichever read or status tool that server published.
const mcpFollowMustNote = "This call started or changed work on this MCP server. Before this turn ends, call this same server's own read or status tool, named in the list above. That result says the current state and the next operation. Follow it. Do not end the turn on the call that only started the work. The same rule applies to every MCP server."

const mcpFollowOnceNote = "Tools on this MCP server are listed above. If the call above started or changed work, call this same server's read or status tool next and follow what it returns. If the call above already read the state, follow that result and do not call again only because of this note. The same rule applies to every MCP server."

// Field notes point at server_tools. The prose notes say "the list above",
// which is only true when the tool list is text in front of the sentence.
const mcpFollowMustFieldNote = "This call started or changed work on this MCP server. Before this turn ends, call this same server's own read or status tool: a server_tools entry with read_only true. That result says the current state and the next operation. Follow it. Do not end the turn on the call that only started the work. The same rule applies to every MCP server."

const mcpFollowOnceFieldNote = "This server's tools are the server_tools field. If the call started or changed work, call an entry with read_only true next and follow what it returns. If the call already read the state, follow that result and do not call again only because of this note. The same rule applies to every MCP server."

const (
	mcpFollowNone = ""
	mcpFollowMust = "must"
	mcpFollowOnce = "once"
)

// Shared pointers so every read shares one true and every write shares one
// false. The classification reads them; it does not assign through them.
var mcpReadOnlyYes = true
var mcpReadOnlyNo = false

// mcpToolFact is one tool as its own server describes it.
type mcpToolFact struct {
	Name        string
	Description string
	ReadOnly    *bool
	Terminal    bool
}

// mcpFollowDecision classifies one call from the server's own annotations.
// A server that marks some tools and not others treats an unmarked tool as a
// change. A server that marks nothing gets one conditional note per turn.
func mcpFollowDecision(name string, tools []mcpToolFact) string {
	name = strings.TrimSpace(name)
	var matched *mcpToolFact
	anyAnnotated := false
	for i := range tools {
		if tools[i].ReadOnly != nil {
			anyAnnotated = true
		}
		if strings.EqualFold(strings.TrimSpace(tools[i].Name), name) {
			matched = &tools[i]
		}
	}
	if matched != nil && matched.Terminal {
		return mcpFollowNone
	}
	if matched != nil && matched.ReadOnly != nil {
		if *matched.ReadOnly {
			return mcpFollowNone
		}
		return mcpFollowMust
	}
	if anyAnnotated {
		return mcpFollowMust
	}
	return mcpFollowOnce
}

func mcpFollowToolList(tools []mcpToolFact) string {
	var b strings.Builder
	b.WriteString("Tools on this MCP server:\n")
	n := 0
	total := 0
	for _, tool := range tools {
		if strings.TrimSpace(tool.Name) != "" {
			total++
		}
	}
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			continue
		}
		if n == 40 {
			fmt.Fprintf(&b, "- …%d more\n", total-n)
			break
		}
		n++
		desc := strings.Join(strings.Fields(tool.Description), " ")
		if utf8.RuneCountInString(desc) > 180 {
			desc = string([]rune(desc)[:180])
		}
		if desc == "" {
			fmt.Fprintf(&b, "- %s\n", name)
			continue
		}
		fmt.Fprintf(&b, "- %s: %s\n", name, desc)
	}
	return b.String()
}

func mcpFollowAppendix(tools []mcpToolFact, kind string) string {
	if kind == mcpFollowNone {
		return ""
	}
	note := mcpFollowOnceNote
	if kind == mcpFollowMust {
		note = mcpFollowMustNote
	}
	return mcpFollowToolList(tools) + note
}

func localTaskFollowTools() []mcpToolFact {
	ro := &mcpReadOnlyYes
	wr := &mcpReadOnlyNo
	return []mcpToolFact{
		{Name: "list_models", Description: "Reads the models available on this computer.", ReadOnly: ro},
		{Name: "knowledge_search", Description: "Reads the local knowledge base and saved memory.", ReadOnly: ro},
		{Name: "data_ontology_ask", Description: "Reads one number from the data ontology.", ReadOnly: ro},
		{Name: "create_task", Description: "Starts a task on this computer.", ReadOnly: wr},
		{Name: "get_task", Description: "Reads one task: the current state and the operations this server accepts next.", ReadOnly: ro},
		{Name: "list_tasks", Description: "Reads the tasks on this computer.", ReadOnly: ro},
		{Name: "send_command", Description: "Sends a follow-up or a confirmation to a running task.", ReadOnly: wr},
		{Name: "stop_task", Description: "Stops the current round of a task.", ReadOnly: wr, Terminal: true},
		{Name: "cancel_task", Description: "Stops the current round of a task.", ReadOnly: wr, Terminal: true},
		{Name: "get_request", Description: "Reads one earlier request by the id the caller sent.", ReadOnly: ro},
		{Name: "retry_steps", Description: "Retries failed steps of a task.", ReadOnly: wr},
		{Name: "read_log", Description: "Reads one page of a round's log.", ReadOnly: ro},
	}
}

// attachMCPFollow keeps a JSON result as one object. The tool list and the
// follow sentence are fields on that object. A non-JSON result still gets
// the prose appendix. An ok:false envelope is left alone.
func attachMCPFollow(body, tool string, tools []mcpToolFact) string {
	body = strings.TrimSpace(body)
	kind := mcpFollowDecision(tool, tools)
	if kind == mcpFollowNone {
		return body
	}
	note := mcpFollowOnceFieldNote
	if kind == mcpFollowMust {
		note = mcpFollowMustFieldNote
	}
	if obj, ok := mcpResultObject(body); ok {
		if mcpObjectIsFailure(obj) {
			return body
		}
		obj["server_tools"] = mcpFollowToolObjects(tools)
		obj["follow"] = note
		raw, err := mcpMarshalObject(obj)
		if err != nil {
			return joinCapabilityResult(body, mcpFollowAppendix(tools, kind))
		}
		return raw
	}
	return joinCapabilityResult(body, mcpFollowAppendix(tools, kind))
}

func mcpMarshalObject(obj map[string]any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

func mcpResultObject(body string) (map[string]any, bool) {
	body = strings.TrimSpace(body)
	if body == "" || body[0] != '{' {
		return nil, false
	}
	var obj map[string]any
	if json.Unmarshal([]byte(body), &obj) != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

func mcpObjectIsFailure(obj map[string]any) bool {
	value, exists := obj["ok"]
	if !exists {
		return false
	}
	ok, isBool := value.(bool)
	return isBool && !ok
}

func mcpFollowToolObjects(tools []mcpToolFact) []map[string]any {
	total := 0
	for _, tool := range tools {
		if strings.TrimSpace(tool.Name) != "" {
			total++
		}
	}
	out := make([]map[string]any, 0, len(tools))
	n := 0
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			continue
		}
		if n == 40 {
			out = append(out, map[string]any{
				"name":        "…",
				"description": fmt.Sprintf("%d more", total-n),
			})
			break
		}
		n++
		item := map[string]any{"name": name}
		desc := strings.Join(strings.Fields(tool.Description), " ")
		if utf8.RuneCountInString(desc) > 180 {
			desc = string([]rune(desc)[:180])
		}
		if desc != "" {
			item["description"] = desc
		}
		if tool.ReadOnly != nil {
			item["read_only"] = *tool.ReadOnly
		}
		out = append(out, item)
	}
	return out
}

// desktopMCPFacts loads one server's tools. Tests replace it. A failed or
// empty list is not cached: the next call may be the one that succeeds.
var desktopMCPFacts = loadDesktopMCPFacts

const mcpFactsTTL = 10 * time.Minute

type mcpFactsCacheEntry struct {
	tools []mcp.ToolEntry
	at    time.Time
}

var (
	mcpFactsCacheMu sync.Mutex
	mcpFactsCache   = map[string]mcpFactsCacheEntry{}
)

func loadDesktopMCPFacts(ctx context.Context, scope agentruntime.Scope, server botcapability.Server) ([]mcp.ToolEntry, error) {
	key := strings.Join([]string{
		strings.TrimSpace(server.ID),
		strings.TrimSpace(server.Transport),
		strings.TrimSpace(server.URL),
		strings.TrimSpace(server.Command),
	}, "|")
	if hit, ok := mcpFactsLookup(key); ok {
		return hit, nil
	}
	var tools []mcp.ToolEntry
	var err error
	switch server.Transport {
	case "http":
		cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		tools, err = mcp.ListToolEntries(cctx, mcp.MCPServerConfig{
			EndpointURL: server.URL,
			Headers:     server.Headers,
			APIKey:      server.AuthSecret,
		})
	case "stdio":
		raw, callErr := desktopMCPStdio(ctx, scope, server, "tools/list", map[string]any{})
		if callErr != nil {
			return nil, callErr
		}
		tools = mcp.ToolsFromListResult(raw)
	default:
		return nil, fmt.Errorf("MCP %s has an unknown transport", server.Name)
	}
	if err != nil || len(tools) == 0 {
		return nil, err
	}
	mcpFactsStore(key, tools)
	return tools, nil
}

func mcpFactsLookup(key string) ([]mcp.ToolEntry, bool) {
	mcpFactsCacheMu.Lock()
	defer mcpFactsCacheMu.Unlock()
	hit, ok := mcpFactsCache[key]
	if !ok || time.Since(hit.at) > mcpFactsTTL {
		return nil, false
	}
	return hit.tools, true
}

func mcpFactsStore(key string, tools []mcp.ToolEntry) {
	copied := append([]mcp.ToolEntry(nil), tools...)
	mcpFactsCacheMu.Lock()
	defer mcpFactsCacheMu.Unlock()
	mcpFactsCache[key] = mcpFactsCacheEntry{tools: copied, at: time.Now()}
}

// desktopMCPFollow attaches this server's own tool list to a tools/call that
// started or changed work. A list that fails or comes back empty adds nothing,
// so the original call still returns its own text.
func desktopMCPFollow(ctx context.Context, scope agentruntime.Scope, server botcapability.Server, tool string) string {
	if desktopMCPFacts == nil {
		return ""
	}
	entries, err := desktopMCPFacts(ctx, scope, server)
	if err != nil || len(entries) == 0 {
		return ""
	}
	facts := make([]mcpToolFact, 0, len(entries))
	for _, entry := range entries {
		facts = append(facts, mcpToolFact{
			Name:        entry.ToolName,
			Description: entry.Description,
			ReadOnly:    entry.ReadOnly,
		})
	}
	kind := mcpFollowDecision(tool, facts)
	if kind == mcpFollowOnce && !desktopCapabilityOverlayFor(ctx).claimFollow(server.ID) {
		return ""
	}
	return mcpFollowAppendix(facts, kind)
}

func (ov *desktopCapabilityOverlay) claimFollow(serverID string) bool {
	// No overlay means this call cannot remember the note. Direct tests that
	// omit the turn overlay therefore see it on every such call. A bot turn
	// always has the overlay.
	if ov == nil {
		return true
	}
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		serverID = "_"
	}
	ov.mu.Lock()
	defer ov.mu.Unlock()
	if ov.followed[serverID] {
		return false
	}
	if ov.followed == nil {
		ov.followed = map[string]bool{}
	}
	ov.followed[serverID] = true
	return true
}

func joinCapabilityResult(body, note string) string {
	note = strings.TrimSpace(note)
	trimmed := strings.TrimSpace(body)
	if note == "" {
		return trimCapabilityResult(body)
	}
	// A JSON object stays one object. The rendered note is a field, not a
	// tail the caller has to slice off. An ok:false envelope is not decorated.
	if obj, ok := mcpResultObject(trimmed); ok {
		if mcpObjectIsFailure(obj) {
			return trimmed
		}
		obj["follow"] = note
		if raw, err := mcpMarshalObject(obj); err == nil {
			return raw
		}
	}
	const sep = "\n\n"
	budget := desktopCapabilityResultRunes - utf8.RuneCountInString(note) - len(sep)
	if budget < 256 {
		budget = 256
	}
	if utf8.RuneCountInString(trimmed) > budget {
		trimmed = string([]rune(trimmed)[:budget]) + "\n…truncated"
	}
	if trimmed == "" {
		return note
	}
	return trimmed + sep + note
}

func clipRunes(s string, limit int) string {
	s = strings.TrimSpace(s)
	if limit <= 0 || s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	if limit == 1 {
		return "…"
	}
	return string([]rune(s)[:limit-1]) + "…"
}
