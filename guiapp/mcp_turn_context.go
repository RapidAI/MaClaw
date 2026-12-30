package guiapp

import (
	"fmt"
	"strings"

	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
)

const (
	// maxTurnMCPResourceContextBytes caps the combined MCP resource context
	// injected into a single AI assistant turn so large resources cannot blow
	// up the LLM context window.
	maxTurnMCPResourceContextBytes = 128 << 10
	minPerMCPResourceBudgetBytes   = 4 << 10
)

// AIAssistantMCPResourceRef is a lightweight reference to an MCP resource
// attached in the chat composer. The frontend sends only metadata; the backend
// resolves the actual content at turn execution time within the turn budget.
type AIAssistantMCPResourceRef struct {
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name,omitempty"`
	URI        string `json:"uri"`
	Name       string `json:"name,omitempty"`
	MIMEType   string `json:"mime_type,omitempty"`
}

// ReadMCPResourceForAgent reads a read-only MCP resource on behalf of an agent
// loop using owner-scoped session isolation and existing security/runtime gates.
func (a *App) ReadMCPResourceForAgent(ownerID, serverID, uri string) (MCPResourceReadResult, error) {
	if a == nil {
		return MCPResourceReadResult{}, fmt.Errorf("app is not initialized")
	}
	id, isLocal, err := a.resolveMCPServerRef(serverID)
	if err != nil {
		return MCPResourceReadResult{}, err
	}
	if ok, reason := a.enforceHubSecurityAppPolicy("call_mcp_tool", map[string]interface{}{
		"action":    "read_resource",
		"server_id": id,
		"uri":       strings.TrimSpace(uri),
	}); !ok {
		return MCPResourceReadResult{}, fmt.Errorf("%s", reason)
	}
	if isLocal {
		if a.localMCPManager == nil {
			return MCPResourceReadResult{}, fmt.Errorf("local MCP manager is not initialized")
		}
		return a.localMCPManager.ReadResourceForOwner(ownerID, id, uri)
	}
	if a.mcpRegistry == nil {
		return MCPResourceReadResult{}, fmt.Errorf("MCP registry is not initialized")
	}
	return a.mcpRegistry.ReadResourceForOwner(ownerID, id, uri)
}

// buildMCPResourceTurnContext resolves attached MCP resources into a budgeted
// read-only context block for the current LLM turn. Failures on individual
// resources degrade into an inline note rather than blocking the user's turn.
func (a *App) buildMCPResourceTurnContext(refs []AIAssistantMCPResourceRef, ownerID string) string {
	return buildMCPResourceTurnContextWithReader(refs, func(ref AIAssistantMCPResourceRef) (MCPResourceReadResult, error) {
		return a.ReadMCPResourceForAgent(ownerID, ref.ServerID, ref.URI)
	}, maxTurnMCPResourceContextBytes)
}

func buildMCPResourceTurnContextWithReader(
	refs []AIAssistantMCPResourceRef,
	readFn func(AIAssistantMCPResourceRef) (MCPResourceReadResult, error),
	totalBudget int,
) string {
	if len(refs) == 0 || readFn == nil {
		return ""
	}
	if totalBudget <= 0 {
		totalBudget = maxTurnMCPResourceContextBytes
	}

	// Deduplicate by (server_id, uri) while preserving user selection order.
	unique := make([]AIAssistantMCPResourceRef, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		sid := strings.TrimSpace(ref.ServerID)
		uri := strings.TrimSpace(ref.URI)
		if sid == "" || uri == "" {
			continue
		}
		key := sid + "\x00" + uri
		if seen[key] {
			continue
		}
		seen[key] = true
		ref.ServerID = sid
		ref.URI = uri
		unique = append(unique, ref)
	}
	if len(unique) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n---\n[Attached MCP Resources (read-only context)]\n")
	remaining := totalBudget
	for i, ref := range unique {
		label := strings.TrimSpace(ref.Name)
		if label == "" {
			label = ref.URI
		}
		serverLabel := strings.TrimSpace(ref.ServerName)
		if serverLabel == "" {
			serverLabel = ref.ServerID
		}
		header := fmt.Sprintf("\n### MCP Resource: %s / %s\nURI: %s\n", serverLabel, label, ref.URI)
		if mt := strings.TrimSpace(ref.MIMEType); mt != "" {
			header += fmt.Sprintf("MIME: %s\n", mt)
		}
		b.WriteString(header)

		if remaining <= 0 {
			b.WriteString("(skipped: turn MCP resource context budget exhausted)\n")
			continue
		}
		res, err := readFn(ref)
		if err != nil {
			b.WriteString(fmt.Sprintf("(failed to read MCP resource: %v)\n", err))
			continue
		}
		itemsLeft := len(unique) - i
		limit := remaining / itemsLeft
		if limit < minPerMCPResourceBudgetBytes && remaining >= minPerMCPResourceBudgetBytes {
			limit = minPerMCPResourceBudgetBytes
		}
		if limit > remaining {
			limit = remaining
		}
		body, cut := mcputil.TruncateUTF8(strings.TrimSpace(res.Text), limit)
		if body == "" {
			body = "(empty resource content)"
		}
		b.WriteString(body)
		if res.Truncated && !cut {
			b.WriteString("\n...[truncated]")
		}
		b.WriteByte('\n')
		remaining -= len(body)
		if remaining < 0 {
			remaining = 0
		}
	}
	return b.String()
}
