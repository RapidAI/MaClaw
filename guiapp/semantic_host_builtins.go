package guiapp

import (
	"fmt"
	"log"
	"strings"
)

// toolReadinessKind classifies why a host-advertised tool is or is not
// currently executable, so tools_search and petition denials can report an
// actionable reason instead of a vague "unavailable this turn".
type toolReadinessKind uint8

const (
	readinessReady toolReadinessKind = iota
	readinessDisabledBySetting
	readinessUnconfigured
	readinessProvisioning
	readinessPolicyDenied
)

type toolReadiness struct {
	Kind    toolReadinessKind
	Summary string // concise directory status note
	Detail  string // actionable refusal message when petitioned
}

func (r toolReadiness) Ready() bool {
	return r.Kind == readinessReady
}

// semanticHostBuiltinSpec declares one host-registered builtin tool that is
// advertised in tools_search and admitted through the governed host-builtin
// overlay channel instead of a full intent-rule Planner DAG.
//
// Effectful management tools (manage_skill, manage_mcp, import_mcp_servers)
// stay fail-closed in group-restricted contexts, read-only workflow phases,
// and after non-discovery effectful petition budgets are spent.
type semanticHostBuiltinSpec struct {
	Name           string
	Effectful      bool
	ReadinessProbe func(*sharedAgentLoopCallbacks) toolReadiness
	GrantedMessage string
}

var semanticHostBuiltinSpecs = map[string]semanticHostBuiltinSpec{
	// Read-only / local foundational builtins.
	"ocr_recognize": {
		Name:           "ocr_recognize",
		Effectful:      false,
		GrantedMessage: "工具 ocr_recognize 已由主机授权并加入当前工具面，下一请求可以直接调用 ocr_recognize。",
	},
	"read_tool_result": {
		Name:           "read_tool_result",
		Effectful:      false,
		GrantedMessage: "工具 read_tool_result 已由主机授权并加入当前工具面，下一请求可以直接调用 read_tool_result。",
	},
	"list_mcp_tools": {
		Name:           "list_mcp_tools",
		Effectful:      false,
		GrantedMessage: "工具 list_mcp_tools 已由主机授权并加入当前工具面，下一请求可以直接调用 list_mcp_tools。",
	},
	// Host management tools with local configuration / installation effects.
	"manage_skill": {
		Name:           "manage_skill",
		Effectful:      true,
		GrantedMessage: "工具 manage_skill 已由主机授权并加入当前工具面，下一请求可以直接调用 manage_skill。",
	},
	"manage_mcp": {
		Name:           "manage_mcp",
		Effectful:      true,
		GrantedMessage: "工具 manage_mcp 已由主机授权并加入当前工具面，下一请求可以直接调用 manage_mcp。",
	},
	"import_mcp_servers": {
		Name:           "import_mcp_servers",
		Effectful:      true,
		GrantedMessage: "工具 import_mcp_servers 已由主机授权并加入当前工具面，下一请求可以直接调用 import_mcp_servers。",
	},
}

func lookupSemanticHostBuiltin(name string) (semanticHostBuiltinSpec, bool) {
	spec, ok := semanticHostBuiltinSpecs[strings.TrimSpace(name)]
	return spec, ok
}

// evaluateHostBuiltinReadiness checks policy gates, registry presence, and any
// tool-specific readiness probe for a declared host builtin.
func (c *sharedAgentLoopCallbacks) evaluateHostBuiltinReadiness(spec semanticHostBuiltinSpec) toolReadiness {
	if c == nil || c.handler == nil {
		return toolReadiness{Kind: readinessPolicyDenied, Summary: "[本轮不可用：不要调用，用已列出的工具完成]"}
	}
	if !c.workflowVisiblePolicyAdmits(spec.Name) {
		return toolReadiness{
			Kind:    readinessPolicyDenied,
			Summary: "[本轮不可用：当前工作流阶段未放行]",
			Detail:  workflowPolicyToolRejectedText(spec.Name),
		}
	}
	if spec.Effectful && c.groupPolicy() != nil {
		return toolReadiness{
			Kind:    readinessPolicyDenied,
			Summary: "[本轮不可用：群聊上下文不支持本机管理操作]",
			Detail:  fmt.Sprintf("群聊上下文禁止调用本机管理工具 %s。", spec.Name),
		}
	}
	if c.liveLegacyPetitionDefinitionByName(spec.Name) == nil {
		return toolReadiness{Kind: readinessUnconfigured, Summary: "[本轮不可用：不要调用，用已列出的工具完成]"}
	}
	if spec.ReadinessProbe != nil {
		if r := spec.ReadinessProbe(c); !r.Ready() {
			return r
		}
	}
	return toolReadiness{Kind: readinessReady}
}

func (c *sharedAgentLoopCallbacks) hostBuiltinLoadable(name string) bool {
	spec, ok := lookupSemanticHostBuiltin(name)
	if !ok || c == nil {
		return false
	}
	return c.evaluateHostBuiltinReadiness(spec).Ready()
}

func (c *sharedAgentLoopCallbacks) semanticHostBuiltinStatus(name string) (string, bool) {
	spec, ok := lookupSemanticHostBuiltin(name)
	if !ok || c == nil {
		return "", false
	}
	r := c.evaluateHostBuiltinReadiness(spec)
	if !r.Ready() {
		if strings.TrimSpace(r.Summary) != "" {
			return r.Summary, true
		}
		return "[本轮不可用：不要调用，用已列出的工具完成]", true
	}
	surface := c.semanticSurface
	discovery := semanticSurfaceIsModelDiscovery(surface)
	if !discovery {
		consumed := c.semanticPetitionConsumed
		if spec.Effectful {
			consumed = c.semanticEffectfulPetitionConsumed
		}
		if consumed {
			return "[本轮请愿机会已用完，不要调用]", true
		}
	}
	if discovery || c.strictToolListModelParser() {
		return "[可请愿]", true
	}
	return "[可请愿：直接调用一次]", true
}

// grantHostBuiltinPetition admits a declared host-registered builtin tool onto
// the turn's visible tool surface via the legacyPetitionTools overlay channel,
// enforcing group policy, workflow policy, readiness probes, and non-discovery
// petition budgets uniformly.
func (c *sharedAgentLoopCallbacks) grantHostBuiltinPetition(name string) (bool, string) {
	spec, ok := lookupSemanticHostBuiltin(name)
	if !ok || c == nil || c.handler == nil {
		return false, ""
	}
	if c.semanticGrantNamed(spec.Name) || c.legacyPetitionAllows(spec.Name) {
		return true, fmt.Sprintf("工具 %s 已在当前工具面，请直接调用。", spec.Name)
	}
	r := c.evaluateHostBuiltinReadiness(spec)
	if !r.Ready() {
		return false, r.Detail
	}
	discovery := semanticSurfaceIsModelDiscovery(c.semanticSurface)
	if !discovery {
		if spec.Effectful {
			if c.semanticEffectfulPetitionConsumed {
				return false, ""
			}
			c.semanticEffectfulPetitionConsumed = true
		} else {
			if c.semanticPetitionConsumed {
				return false, ""
			}
			c.semanticPetitionConsumed = true
		}
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools[spec.Name] = true
	c.tools = c.appendLegacyPetitionedDatabaseTools(c.tools)
	c.projectSemanticDirectoryPrompt()
	log.Printf("[semantic-routing] tool petition %q granted via declared host builtin overlay (effectful=%v)", spec.Name, spec.Effectful)
	msg := spec.GrantedMessage
	if msg == "" {
		msg = fmt.Sprintf("工具 %s 已由主机授权并加入当前工具面，下一请求可以直接调用。", spec.Name)
	}
	return true, msg
}
