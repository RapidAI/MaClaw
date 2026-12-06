package tool

import "strings"

// Tool prompt-name categories for the context-capacity meter. The estimator
// (corelib/agent) groups tool-definition tokens by this classification so the
// UI can show where the context window is spent. Every naming scheme below is
// minted at a known site:
//   - "invoke_mcp_<rand>"  corelib/agentservice newMCPAdapterName (legacy adapters)
//   - "invoke_skill_<rand>" corelib/agentservice newSkillAdapterName (legacy adapters)
//   - "skill_<slug>"       guiapp skillAdmissionAlias (semantic skill admission)
//   - "server__tool" / "plugin__id__tool" corelib/tool RenderedSemanticFunctionName
//     (installed MCP / plugin prompt names; the double underscore is the joiner
//     and built-in tool names never contain one)
const (
	// ToolCategoryBuiltin covers host-registered tools and dynamic grant tokens.
	ToolCategoryBuiltin = "builtin"
	// ToolCategoryMCP covers installed MCP adapters and rendered MCP/plugin
	// prompt names.
	ToolCategoryMCP = "mcp"
	// ToolCategorySkill covers bound skill adapters and semantic skill aliases.
	ToolCategorySkill = "skill"
)

// ToolPromptNameCategory classifies one rendered prompt function name into a
// ToolCategory* constant. Unknown shapes stay builtin: a dynamic grant token
// is neither MCP nor skill and the row label stays honest.
//
// Ordering matters: invocationToken() mints rotating grant tokens as
// "invoke_" + base64.RawURL, whose alphabet includes '_' — a token can contain
// "__" (~0.5% per token) and would otherwise read as the installed-MCP
// server__tool joiner. Grant tokens are therefore recognized by their invoke_
// prefix BEFORE the double-underscore rule, and only the two concrete legacy
// adapter prefixes (invoke_mcp_/invoke_skill_) win inside that family.
func ToolPromptNameCategory(name string) string {
	n := strings.TrimSpace(name)
	switch {
	case n == "":
		return ToolCategoryBuiltin
	case strings.HasPrefix(n, "invoke_mcp_"):
		return ToolCategoryMCP
	case strings.HasPrefix(n, "invoke_skill_"):
		return ToolCategorySkill
	case strings.HasPrefix(n, "invoke_"):
		// invocationToken() output (rotating dynamic grant) — builtin.
		return ToolCategoryBuiltin
	case strings.Contains(n, "__"):
		// Installed MCP "server__tool" / plugin "plugin__id__tool" rendered
		// names; built-in tool names never contain the joiner.
		return ToolCategoryMCP
	case strings.HasPrefix(n, "skill_"):
		return ToolCategorySkill
	default:
		return ToolCategoryBuiltin
	}
}
