package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/database"
)

// LightTurnToolAllowlist is the shared allowlist for adaptive light turns
// (TUI / agentservice / hosts without GUI execution contracts).
// Matches the light system prompt: prefer live lookup tools, avoid coding/shell/files.
var LightTurnToolAllowlist = map[string]bool{
	"web_search":             true,
	"web_fetch":              true,
	"download_file":          true,
	"current_datetime":       true,
	"memory":                 true, // hosts should still prefer recall; write is discouraged by light prompt
	"tts":                    true,
	"read_tool_result":       true,
	"knowledge_search":                 true,
	"knowledge_context_pack":           true,
	"data_ontology_check_answerable":   true,
	"data_ontology_ask":                true,
	// ask_user is a non-effecting control-plane pause. A light turn must be
	// able to request missing information instead of either inventing a tool
	// call outside its rendered surface or escalating solely to ask a question.
	"ask_user": true,
	// Skill discovery and execution are deliberately light-safe.  The skill
	// runner owns dependency checks, so exposing this tool does not require
	// shell/file access from a light turn.
	"manage_skill": true,
	// Read-only knowledge lookups are light-safe; writes/imports stay full-only.
	"knowledge_list_sources": true,
	"knowledge_stats":        true,
	// Database query/inspect is read-only. Write actions are still denied by
	// authorizeLoopTool via database.IsWriteAction so light turns cannot
	// execute/export through the shared tool name.
	"database":       true,
	"database_query": true,
}

// LightTurnCoreFallbackTools is the minimal read-only core restored when the
// allowlist filter would otherwise empty the rendered surface (R4: replaces
// the old fail-open-to-full-surface behavior). Every entry must be safe under
// ANY arguments — no args-gated names (database), no write-capable names
// (memory), no device-effect names (tts), no skill execution (manage_skill).
var LightTurnCoreFallbackTools = map[string]bool{
	"web_search":       true,
	"web_fetch":        true,
	"current_datetime": true,
	"knowledge_search": true,
	"read_tool_result": true,
}

// IsLightTurnToolAllowed reports whether name may run on a light prompt profile.
// Empty name is not allowed.
func IsLightTurnToolAllowed(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" {
		return false
	}
	return LightTurnToolAllowlist[n]
}

func lightDeniedDatabaseWrite(name, argsJSON string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n != "database" && n != "database_query" {
		return false
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return true
	}
	action, _ := args["action"].(string)
	return database.IsWriteAction(action)
}

// LightToolDenyMessage is returned when a non-allowlisted tool is requested
// during a light adaptive-prompt turn (misroute signal for operators + model).
func LightToolDenyMessage(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		n = "(unknown)"
	}
	return fmt.Sprintf(
		"Error: tool %q is unavailable on the light prompt profile (adaptive cost path). "+
			"Rephrase as a coding/ops task, or set %s=full for full tools.",
		n, PromptProfileEnvKey,
	)
}

// FilterToolDefsForLightTurn keeps only light-safe tool definitions.
// Tool defs follow OpenAI shape: {"type":"function","function":{"name":"..."}}.
// If the allowlist would remove everything, the surface degrades to the core
// read-only fallback set (LightTurnCoreFallbackTools) instead of the original
// full list — fail-closed (R4), so a misclassification or an unrecognised
// surface can never silently expand a light turn to the full tool surface.
func FilterToolDefsForLightTurn(defs []map[string]interface{}) []map[string]interface{} {
	if len(defs) == 0 {
		return defs
	}
	out := make([]map[string]interface{}, 0, len(defs))
	for _, def := range defs {
		name := toolDefName(def)
		if name == "" {
			continue
		}
		if LightTurnToolAllowlist[name] {
			out = append(out, def)
		}
	}
	if len(out) == 0 {
		out = out[:0]
		for _, def := range defs {
			name := toolDefName(def)
			if name != "" && LightTurnCoreFallbackTools[name] {
				out = append(out, def)
			}
		}
	}
	return out
}

// FilterToolDefinitionsForPromptProfile keeps LLM exposure aligned with the
// execution boundary. It is needed for semantic surfaces, whose opaque
// function names cannot be classified by the static allowlist: their host
// resolves the invocation grant to a capability/effect contract through
// PromptProfileToolAuthorizer.
func FilterToolDefinitionsForPromptProfile(cb LoopCallbacks, defs []map[string]interface{}, profile PromptProfile) []map[string]interface{} {
	if !profile.IsLight() || len(defs) == 0 {
		return defs
	}
	out := make([]map[string]interface{}, 0, len(defs))
	for _, def := range defs {
		if IsToolAllowedForPromptProfile(cb, toolDefName(def), profile) {
			out = append(out, def)
		}
	}
	return out
}

// StrippedLightToolNames returns tool names removed by the light allowlist.
// When the allowlist would remove everything, the surface degrades to the
// core read-only fallback set, so names outside that set are reported as
// stripped (nothing is silently kept via fail-open).
func StrippedLightToolNames(defs []map[string]interface{}) []string {
	if len(defs) == 0 {
		return nil
	}
	var stripped []string
	kept := 0
	for _, def := range defs {
		name := toolDefName(def)
		if name == "" {
			continue
		}
		if LightTurnToolAllowlist[name] {
			kept++
		} else {
			stripped = append(stripped, name)
		}
	}
	if kept > 0 {
		return stripped
	}
	stripped = stripped[:0]
	for _, def := range defs {
		name := toolDefName(def)
		if name == "" {
			continue
		}
		if LightTurnCoreFallbackTools[name] {
			kept++
		} else {
			stripped = append(stripped, name)
		}
	}
	return stripped
}

func toolDefName(def map[string]interface{}) string {
	if def == nil {
		return ""
	}
	if fn, ok := def["function"].(map[string]interface{}); ok {
		if name, _ := fn["name"].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	if name, _ := def["name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return ""
}
