package agentservice

import (
	"context"
	"strings"
)

// ProjectNoteCall is one MBot request to read or write shared project notes
// or bot-scoped notes.
type ProjectNoteCall struct {
	TenantID   string
	UserID     string
	BotID      string
	RunID      string
	SessionID  string
	InstanceID string
	Args       map[string]interface{}
}

// DesktopProjectNote executes the project_note tool. MaClawSrv installs it.
var DesktopProjectNote func(ctx context.Context, call ProjectNoteCall) (string, error)

// DesktopProjectNotesPrompt builds the L1 project/bot notes block (or cold-start
// project directory) for the dynamic context slot. Fail-open: returns "" on error.
var DesktopProjectNotesPrompt func(ctx context.Context, tenantID, userID, sessionID, botID string) string

func (c *coreAgentCallbacks) projectNoteOwner() (tenantID, userID string, ok bool) {
	if c == nil {
		return "", "", false
	}
	if tenant, user, bound := c.desktopPersonAccount(); bound {
		return tenant, user, true
	}
	if strings.TrimSpace(c.principal.UserID) != "" {
		return strings.TrimSpace(c.principal.TenantID), strings.TrimSpace(c.principal.UserID), true
	}
	return "", "", false
}

func (c *coreAgentCallbacks) executeProjectNote(args map[string]interface{}) string {
	if c == nil || DesktopProjectNote == nil {
		return "Error: project_note is not initialized on this service"
	}
	tenant, user, ok := c.projectNoteOwner()
	if !ok {
		return "Error: unable to resolve owner account for project_note"
	}
	botID := strings.TrimSpace(c.botID)
	if botID == "" {
		botID = strings.TrimSpace(c.instance.ID)
	}
	text, err := DesktopProjectNote(c.parentContext(), ProjectNoteCall{
		TenantID:   tenant,
		UserID:     user,
		BotID:      botID,
		RunID:      strings.TrimSpace(c.runID),
		SessionID:  strings.TrimSpace(c.session.ID),
		InstanceID: strings.TrimSpace(c.instance.ID),
		Args:       args,
	})
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if text != "" {
			msg = strings.TrimSpace(text)
		}
		if !strings.HasPrefix(strings.ToLower(msg), "error:") {
			msg = "Error: " + msg
		}
		return msg
	}
	return text
}

func (c *coreAgentCallbacks) projectNotesPromptSection() string {
	if c == nil || DesktopProjectNotesPrompt == nil {
		return ""
	}
	tenant, user, ok := c.projectNoteOwner()
	if !ok {
		return ""
	}
	botID := strings.TrimSpace(c.botID)
	if botID == "" {
		botID = strings.TrimSpace(c.instance.ID)
	}
	return strings.TrimSpace(DesktopProjectNotesPrompt(c.parentContext(), tenant, user, strings.TrimSpace(c.session.ID), botID))
}

func (c *coreAgentCallbacks) withProjectNoteTool(tools []map[string]interface{}) []map[string]interface{} {
	if c == nil || DesktopProjectNote == nil {
		return tools
	}
	for _, tool := range tools {
		if nameOf(tool) == "project_note" {
			return tools
		}
	}
	out := make([]map[string]interface{}, len(tools)+1)
	copy(out, tools)
	out[len(tools)] = projectNoteToolDefinition()
	return out
}

func projectNoteToolDefinition() map[string]interface{} {
	return functionToolDefinition("project_note",
		"Shared Project Notes (and bot-scoped fallback notes) for MBot. Project notes are shared across ALL bots working on the same project (development, mobile QA, release). Use action=save when the user establishes a reusable project rule, architectural decision, UI/formatting constraint (e.g. 'keep algorithm blocks untranslated'), or when you discover a recurring environment pitfall (e.g. Gradle heap cap, release signing keystore path). After saving, add one brief natural confirmation line at the end of your reply (e.g. '已把「…」记入项目笔记。'). If a new decision contradicts an active note shown in context, call action=update or action=supersede(old_note_id=...) instead of creating duplicate conflicting rules. Never store plaintext tokens, passwords, or private keys. Use action=bind to bind this session to an existing project (or create one) when working on a named project without calling repo.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action": map[string]interface{}{
					"type":        "string",
					"enum":        []string{"bind", "list", "search", "save", "update", "supersede", "delete", "restore"},
					"description": "Operation to perform.",
				},
				"scope": map[string]interface{}{
					"type":        "string",
					"enum":        []string{"project", "bot"},
					"description": "Note scope. Default 'project' when a project is bound or specified; use 'bot' for personal non-project bot preferences.",
				},
				"project": map[string]interface{}{
					"type":        "string",
					"description": "Project ID, GitHub/GitLab repo slug (owner/name), or project name (e.g. 钻石迷情). Optional if this session is already bound to a project.",
				},
				"note_id": map[string]interface{}{
					"type":        "string",
					"description": "Target note ID for update, delete, or restore.",
				},
				"old_note_id": map[string]interface{}{
					"type":        "string",
					"description": "supersede: ID of the outdated note being replaced.",
				},
				"expected_version": map[string]interface{}{
					"type":        "integer",
					"description": "update: optional optimistic-lock version from list/context.",
				},
				"category": map[string]interface{}{
					"type":        "string",
					"enum":        []string{"rule", "decision", "pitfall", "reference"},
					"description": "Note category (default rule).",
				},
				"title": map[string]interface{}{
					"type":        "string",
					"description": "Short note title (<=120 chars).",
				},
				"summary": map[string]interface{}{
					"type":        "string",
					"description": "Concise one-line rule/decision summary (<=200 chars) injected into future turns.",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "Optional detailed explanation or context (<=8KB). Never include plaintext secrets/tokens.",
				},
				"pinned": map[string]interface{}{
					"type":        "boolean",
					"description": "Pin high-priority hard rules so they stay at the top of L1 injection.",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "search: keywords or natural-language query to search detailed notes.",
				},
				"limit": map[string]interface{}{
					"type":        "integer",
					"description": "list/search: maximum number of notes to return (default 20).",
				},
			},
			"required": []string{"action"},
		},
	)
}
