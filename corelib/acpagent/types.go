package acpagent

import "strings"

// ProtocolVersion is the negotiated ACP major version.
const ProtocolVersion = 1

// Stop reasons per ACP prompt-turn.
const (
	StopEndTurn         = "end_turn"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopCancelled       = "cancelled"
)

// ContentBlock is a minimal ACP content block (text-first for bridge MVP).
type ContentBlock struct {
	Type     string         `json:"type"`
	Text     string         `json:"text,omitempty"`
	MimeType string         `json:"mimeType,omitempty"`
	Data     string         `json:"data,omitempty"`
	URI      string         `json:"uri,omitempty"`
	Resource map[string]any `json:"resource,omitempty"`
	// Catch-all for forward-compat fields.
	Extra map[string]any `json:"-"`
}

// ImplementationInfo describes client or agent software.
type ImplementationInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// InitializeParams is the client → agent initialize request.
type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities map[string]any     `json:"clientCapabilities,omitempty"`
	ClientInfo         ImplementationInfo `json:"clientInfo,omitempty"`
	// AuthToken authenticates the client against a MaClaw Mode B host.
	AuthToken string `json:"authToken,omitempty"`
}

// InitializeResult is the agent → client initialize response.
type InitializeResult struct {
	ProtocolVersion   int                `json:"protocolVersion"`
	AgentCapabilities map[string]any     `json:"agentCapabilities"`
	AgentInfo         ImplementationInfo `json:"agentInfo"`
	AuthMethods       []map[string]any   `json:"authMethods,omitempty"`
}

// AuthMethod is one authentication method an agent advertises in its
// initialize result.
//
// An agent that needs a credential before it can create a session lists the
// accepted methods here (the Antigravity ACP server, for example, advertises
// oauth-personal, gemini-api-key and agent-platform).
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// AuthMethodIDs returns the ids of the authentication methods the agent
// advertised.
//
// The agent chooses the key names, so every known spelling is accepted: a
// client that only understands "id" must still be able to report what the
// agent offers.
func (r *InitializeResult) AuthMethodIDs() []string {
	if r == nil {
		return nil
	}
	var ids []string
	for _, raw := range r.AuthMethods {
		if raw == nil {
			continue
		}
		id := ""
		for _, key := range []string{"id", "methodId", "method", "name"} {
			value, ok := raw[key].(string)
			if !ok {
				continue
			}
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				id = trimmed
				break
			}
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// SessionNewParams creates a new ACP session.
type SessionNewParams struct {
	Cwd        string           `json:"cwd,omitempty"`
	MCPServers []map[string]any `json:"mcpServers,omitempty"`
}

// SessionModelInfo describes one model advertised by an ACP agent in session/new.
type SessionModelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// SessionModelsState is the ACP session/new `models` payload.
type SessionModelsState struct {
	CurrentModelID  string             `json:"currentModelId,omitempty"`
	AvailableModels []SessionModelInfo `json:"availableModels,omitempty"`
}

// SessionConfigOptionValue describes one selectable value in a config option.
type SessionConfigOptionValue struct {
	Value       string `json:"value"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// SessionConfigOption describes one selectable option in ACP session/new `configOptions`.
type SessionConfigOption struct {
	ID           string                     `json:"id"`
	Name         string                     `json:"name,omitempty"`
	Category     string                     `json:"category,omitempty"`
	CurrentValue string                     `json:"currentValue,omitempty"`
	Options      []SessionConfigOptionValue `json:"options,omitempty"`
}

// SessionNewResult is returned from session/new.
type SessionNewResult struct {
	SessionID     string                `json:"sessionId"`
	Models        *SessionModelsState   `json:"models,omitempty"`
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
}

// AvailableModels returns deduplicated model choices advertised in either
// `models.availableModels` or a `model` entry of `configOptions`.
func (r *SessionNewResult) AvailableModels() []SessionModelInfo {
	if r == nil {
		return nil
	}
	var out []SessionModelInfo
	seen := make(map[string]struct{})
	add := func(m SessionModelInfo) {
		id := strings.TrimSpace(m.ModelID)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		m.ModelID = id
		m.Name = strings.TrimSpace(m.Name)
		if m.Name == "" {
			m.Name = id
		}
		out = append(out, m)
	}
	if r.Models != nil {
		for _, m := range r.Models.AvailableModels {
			add(m)
		}
	}
	for _, opt := range r.ConfigOptions {
		if !strings.EqualFold(strings.TrimSpace(opt.Category), "model") &&
			!strings.EqualFold(strings.TrimSpace(opt.ID), "model") {
			continue
		}
		for _, val := range opt.Options {
			add(SessionModelInfo{
				ModelID:     val.Value,
				Name:        val.Name,
				Description: val.Description,
			})
		}
	}
	return out
}

// SessionPromptParams is a user prompt turn.
type SessionPromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// SessionPromptResult completes a prompt turn.
type SessionPromptResult struct {
	StopReason string `json:"stopReason"`
}

// SessionCancelParams cancels an in-flight prompt (notification).
type SessionCancelParams struct {
	SessionID string `json:"sessionId"`
}

// SessionSteerParams injects guide-launch text into the session's running
// agent loop (MaClaw extension: mirrors the GUI input-buffer 引导发射).
type SessionSteerParams struct {
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

// SessionSteerResult reports whether the running loop accepted the injection.
// accepted=false tells the client to fall back to queueing for the next turn.
type SessionSteerResult struct {
	Accepted bool `json:"accepted"`
}

// SessionUpdateParams is an agent → client streaming notification.
type SessionUpdateParams struct {
	SessionID string         `json:"sessionId"`
	Update    map[string]any `json:"update"`
}

// PromptText joins text content blocks (and simple resource text) into one string.
func PromptText(blocks []ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "", "text":
			if t := trimNonEmpty(b.Text); t != "" {
				parts = append(parts, t)
			}
		case "resource":
			if b.Resource != nil {
				if t, ok := b.Resource["text"].(string); ok {
					if tt := trimNonEmpty(t); tt != "" {
						uri, _ := b.Resource["uri"].(string)
						if uri != "" {
							parts = append(parts, "```\n// file: "+uri+"\n"+tt+"\n```")
						} else {
							parts = append(parts, tt)
						}
					}
				}
			}
		case "resource_link":
			if u := trimNonEmpty(b.URI); u != "" {
				parts = append(parts, u)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	out := parts[0]
	for i := 1; i < len(parts); i++ {
		out += "\n\n" + parts[i]
	}
	return out
}

func trimNonEmpty(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 {
		last := s[len(s)-1]
		if last != ' ' && last != '\t' && last != '\n' && last != '\r' {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// DefaultAgentCapabilities returns a conservative bridge capability set.
func DefaultAgentCapabilities() map[string]any {
	return map[string]any{
		"loadSession": false,
		"promptCapabilities": map[string]any{
			"image":           false,
			"audio":           false,
			"embeddedContext": true,
		},
		"mcpCapabilities": map[string]any{
			"http": false,
			"sse":  false,
		},
	}
}
