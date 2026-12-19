package guiapp

import (
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// agentLoopLLMRole picks the frozen model for this loop.
// Computer use is desktop work (a chat task's helper included). A desktop chat
// task otherwise stays on the background role even though its Kind remains
// chat: that Kind owns iteration limits and does not pause on ContinueC.
// Everything else is the foreground planning turn. All three roles resolve to
// whatever the current assistant is; the role only decides the call surface
// (screenshots, cost route) and the usage profile.
// The caller string is intentionally not consulted: the scheduler lane and
// this role are different decisions.
func agentLoopLLMRole(h *IMMessageHandler, ctx *LoopContext) string {
	if agentLoopUsesComputerUse(h, ctx) {
		return maclawLLMRoleComputerUse
	}
	if ctx != nil && (ctx.Kind == LoopKindBackground || strings.TrimSpace(ctx.ChatTaskID) != "") {
		return maclawLLMRoleBackground
	}
	return maclawLLMRoleForeground
}

func agentLoopUsesComputerUse(h *IMMessageHandler, ctx *LoopContext) bool {
	if ctx == nil || !loopKeepsDrivingTools(ctx) {
		return false
	}
	if ctx.ComputerUseGateSettled {
		return ctx.ComputerUseActive
	}
	text := strings.TrimSpace(ctx.ComputerUseRoutingText)
	if text == "" || h == nil {
		return false
	}
	active, _ := recordComputerUseGate(h, ctx, text)
	return active
}

func (h *IMMessageHandler) resolveAgentLoopLLMConfig(ctx *LoopContext) corelib.MaclawLLMConfig {
	// Resolve the role first so a pinned MCP model cannot skip the computer-use
	// gate. Every role then resolves to the current assistant (a task pin or an
	// MCP caller pin may replace it for its own turn). A worker role running on
	// a dead endpoint starts on the foreground model instead.
	role := agentLoopLLMRole(h, ctx)
	cfg := h.resolveAgentLoopBaseLLMConfig(ctx, role)
	return h.applyWorkerRoleStartFallback(cfg, role)
}

// resolveAgentLoopConfiguredBaseLLMConfig is the single resolution order for
// an agent-loop role: the MCP caller's live run pin, then this task's pin,
// then the role assignment. Turn start and retry refresh both come through
// here so a task pin cannot be silently replaced by the role selection when
// the pinned model fails. ok is false when none of them yields a model.
func (h *IMMessageHandler) resolveAgentLoopConfiguredBaseLLMConfig(ctx *LoopContext, role string) (corelib.MaclawLLMConfig, bool) {
	if h == nil || h.app == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	if mcpPinnedModelAllowed(role, ctx) && ctx != nil {
		// The live run is the model send_command just wrote. The create-time
		// pin is only the fallback when that run has no complete pair.
		// RouteSource tells the later cost route to keep this pair.
		if cfg, ok := h.app.mcpLoopModelConfig(ctx.UserID); ok && strings.TrimSpace(cfg.Model) != "" {
			cfg.Profile = role
			cfg.RouteSource = mcpCallerModelRoute
			return cfg, true
		}
	}
	// A task review pin replaces the role's model for this task only. It does
	// not rewrite 模型分配. A CODING task is different: this loop is the
	// coding work itself, so it runs the coding slot — the task's base. Only
	// the review surfaces (advisor, plan review, final review) read the
	// review pin, and they resolve that role on their own paths; letting the
	// review pin onto THIS path made the main turn call the reviewer the
	// operator watched on the 正在访问模型 line (2026-12-19 field report).
	// Chat tasks keep the role assignment, including official auto.
	if ctx != nil {
		path := normalizeProjectSessionPath(projectPathFromSessionOwnerID(ctx.UserID))
		if h.app.taskAssignmentProfile(path, "") == maclawLLMProfileCoding {
			if cfg, ok := h.app.taskCodingLoopLLMConfig(path, ctx.UserID, role); ok && strings.TrimSpace(cfg.Model) != "" {
				return cfg, true
			}
		} else if cfg, ok := h.app.taskBoundLLMConfig(path, role); ok && strings.TrimSpace(cfg.Model) != "" {
			return cfg, true
		}
	}
	base, err := h.app.ResolveMaclawLLMRole(role)
	if err == nil && strings.TrimSpace(base.Model) != "" {
		return base, true
	}
	if err != nil {
		log.Printf("[LLM] role %s resolve failed: %v", role, err)
	}
	return corelib.MaclawLLMConfig{}, false
}

func (h *IMMessageHandler) resolveAgentLoopBaseLLMConfig(ctx *LoopContext, role string) corelib.MaclawLLMConfig {
	if cfg, ok := h.resolveAgentLoopConfiguredBaseLLMConfig(ctx, role); ok {
		return cfg
	}
	if h == nil {
		return corelib.MaclawLLMConfig{Profile: role}
	}
	cfg := h.getMaclawLLMConfig()
	if strings.TrimSpace(cfg.Profile) == "" {
		cfg.Profile = role
	}
	return cfg
}

// resolveAgentLoopRetryBaseLLMConfig resolves the base a retry compares with
// the turn baseline. It uses the same precedence as turn start (including a
// task pin and the worker start fallback), but an unresolved selection returns
// ok=false instead of falling through to another assistant profile: a failed
// reread must not be mistaken for a person switching models.
func (h *IMMessageHandler) resolveAgentLoopRetryBaseLLMConfig(ctx *LoopContext, role string) (corelib.MaclawLLMConfig, bool) {
	base, ok := h.resolveAgentLoopConfiguredBaseLLMConfig(ctx, role)
	if !ok || strings.TrimSpace(base.URL) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return h.applyWorkerRoleStartFallback(base, role), true
}

// mcpCallerModelRoute marks a config the MCP client chose for this task.
// Desktop cost routing must not replace that pair with another model.
const mcpCallerModelRoute = "mcp-caller"

// mcpPinnedModelAllowed reports whether this loop should use the model the
// MCP client chose for the task. That pin belongs to the caller's own turn; a
// desktop helper and housekeeping work follow the assistant instead.
func mcpPinnedModelAllowed(role string, ctx *LoopContext) bool {
	if role == maclawLLMRoleComputerUse {
		return false
	}
	if ctx != nil && ctx.Kind == LoopKindBackground {
		return false
	}
	return true
}

func maclawLLMRoleSkipsLocalRoute(profile string) bool {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case maclawLLMRoleBackground, maclawLLMRoleComputerUse:
		return true
	default:
		return false
	}
}
