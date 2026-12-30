package guiapp

// Tool execution: dispatcher that routes tool calls to registered handlers.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
	"github.com/RapidAI/CodeClaw/corelib/progress"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func (h *IMMessageHandler) shouldSkipWorkflowToolExecutionGate(userID string, ctx *LoopContext) bool {
	if ctx == nil {
		return false
	}
	awaitingReview := false
	phaseBlocked := false
	activeWorkflow := false
	return shouldSkipWorkflowToolExecutionGate(ctx.SkipNeedsConfirmGate, awaitingReview, ctx.WorkflowAgentLoop, phaseBlocked, activeWorkflow)
}

type agentLoopToolExecutionOptions struct {
	Context *LoopContext
	UserID  string
	// TaskAnchor is snapshotted when the loop starts. Tool calls in this loop
	// must not switch identity because a newer user turn updates the live map.
	TaskAnchor *taskIdentityAnchor
	// ContextTokens comes from the config selected for the current LLM round.
	// Zero retains the direct-call/default provider behavior.
	ContextTokens    int
	UserText         string
	SkipWorkflowGate bool
	ToolCall         llm.ToolCall
	// LegacySurface is the exact ephemeral tool surface that produced this
	// model response. Managed semantic calls still perform their stronger
	// grant/epoch admission afterwards; this check closes the unmanaged path.
	LegacySurface    legacyToolSurface
	Iteration        int
	Phase            agentLoopPhase
	Debug            bool
	OnProgress       coretool.ProgressCallback
	OnToken          llm.TokenCallback
	SendToolProgress func(string)
	MilestoneTracker *progress.AgentProgressTracker
	RecordToolCall   func(string, string, string)
	AdaptiveRetry    *AdaptiveRetry
}

func (h *IMMessageHandler) executeAgentLoopToolCall(opts agentLoopToolExecutionOptions) (result toolExecutionResult) {
	tc := opts.ToolCall
	toolStartedAt := time.Now()
	requestID := ""
	loopID := ""
	toolGeneration := uint64(0)
	if opts.Context != nil {
		requestID = opts.Context.Runtime.RequestID
		loopID = opts.Context.ID
		toolGeneration = opts.Context.SemanticTurnGeneration()
	}
	defer func() {
		log.Printf("[agent-loop tool] done owner=%q request_id=%q loop=%q iteration=%d tool=%q outcome=%s failure=%s duration=%s result_len=%d",
			opts.UserID, requestID, loopID, opts.Iteration, strings.TrimSpace(tc.Function.Name), result.Outcome.String(), string(result.FailureKind), time.Since(toolStartedAt).Round(time.Millisecond), len([]rune(result.Text)))
	}()
	if rewrittenName, rewrittenArgs, rewritten := agentruntime.CanonicalizeToolCallJSON(tc.Function.Name, tc.Function.Arguments); rewritten {
		tc.Function.Name = rewrittenName
		tc.Function.Arguments = rewrittenArgs
	}
	tc.Function.Arguments = normalizeAgentLoopToolArgumentsJSON(tc.Function.Arguments)
	// Record the tool call for trajectory before any reject/execute path so
	// policy/surface/gateway rejections still pair with a later tool_result
	// entry. Every rejection branch below returns through the caller's
	// commitAgentLoopToolResult, which always writes the tool_result half.
	if opts.RecordToolCall != nil {
		opts.RecordToolCall(tc.ID, tc.Function.Name, tc.Function.Arguments)
	}
	if petCompanionToolsDisabled(opts.UserID) {
		name := strings.TrimSpace(tc.Function.Name)
		return toolExecutionResult{Text: "这一轮是闲聊，不能使用工具。", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if fileCompanionTurnWithoutTools(opts.UserID, fileCompanionLoopPlatform(opts.Context)) {
		name := strings.TrimSpace(tc.Function.Name)
		log.Printf("[file-companion] rejected tool %q", name)
		return toolExecutionResult{Text: "这一轮是文件伴读，不能使用工具。", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if petCompanionOutboundBlocked(opts.UserID, tc.Function.Name, tc.Function.Arguments, opts.UserText) {
		name := strings.TrimSpace(tc.Function.Name)
		return toolExecutionResult{Text: "文稿先留在本机。先问用户发给聊天，还是放进移动文稿库。", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	// Conversation controls are not reviewed adapters. The snapshot, the live
	// provision, and the argument contract must not answer for them. Cancel,
	// ACP, progress, and the argument checks below still run, and
	// executeChatTaskToolIfAny decides whether this turn may hand work off.
	if legacyCatalogOwnsTool(tc.Function.Name) && opts.LegacySurface.HasSnapshot() && !opts.LegacySurface.Allows(tc.Function.Name) {
		name := strings.TrimSpace(tc.Function.Name)
		text := legacyToolSurfaceDeniedText(name)
		return toolExecutionResult{Text: text, ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	// Absolute gateway policy rejects legacy-model MCP/skill selection before
	// catalog/provision checks so the specific gateway signal is not masked by
	// catalog_incomplete when no live reviewed adapter provision exists.
	if isLegacyModelMCPGateway(tc.Function.Name) {
		name := strings.TrimSpace(tc.Function.Name)
		return toolExecutionResult{Text: legacyModelMCPGatewayDeniedText(), ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if legacyModelManageSkillCallDenied(h, tc.Function.Name, tc.Function.Arguments) {
		name := strings.TrimSpace(tc.Function.Name)
		return toolExecutionResult{Text: legacyModelManageSkillGatewayDeniedText(), ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if legacyCatalogOwnsTool(tc.Function.Name) && opts.LegacySurface.HasSnapshot() && !opts.LegacySurface.AllowsLiveProvision(tc.Function.Name) {
		name := strings.TrimSpace(tc.Function.Name)
		text := legacyAdapterCatalogDeniedText(name)
		return toolExecutionResult{Text: text, ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if legacyCatalogOwnsTool(tc.Function.Name) && opts.LegacySurface.HasSnapshot() {
		if err := opts.LegacySurface.AllowsArguments(tc.Function.Name, tc.Function.Arguments); err != nil {
			name := strings.TrimSpace(tc.Function.Name)
			return toolExecutionResult{Text: legacyToolArgumentDeniedText(name, err), ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	// Tool visibility is not an execution boundary: a model can still emit a
	// stale/hallucinated computer_* call after a local attachment turn has
	// removed it from the advertised list. Reject before progress reporting,
	// approval UI, or the desktop handler can cause side effects.
	if localFileWorkBlocksComputerUseExecution(opts.Context, opts.UserText, tc.Function.Name) {
		text := "[system rejected] Computer Use is unavailable while handling the current local attachment. Use the local file/document tools instead."
		return toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if reason := rejectUnstableBrowserToolCallJSON(tc.Function.Name, tc.Function.Arguments); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	policyUserID := h.workflowPolicyOwnerID(opts.UserID, opts.Context)
	skipWorkflowGate := opts.SkipWorkflowGate
	// When an active workflow exists, workflow tool policy is always enforced
	// regardless of the SkipWorkflowGate flag. The gate bypass is only valid
	// when no workflow is active (e.g. NeedsConfirm gate bypass for non-workflow
	// messages).
	if skipWorkflowGate && h.hasActiveWorkflowForPolicy(policyUserID) {
		skipWorkflowGate = false
	}
	// A workflow filter and an expert allow-list name work tools. Dispatch,
	// steer, stop, and request-input stay conversation controls. The handler
	// is their authority, including while a workflow phase is active.
	workAllowlist := !chatTaskControlName(tc.Function.Name)

	if workAllowlist && !skipWorkflowGate && !h.isWorkflowToolAllowedForOwner(policyUserID, tc.Function.Name) {
		text := workflowPolicyToolRejectedText(tc.Function.Name)
		result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		h.appendToolPolicyTrace(opts.Context, policyUserID, tc.Function.Name, "v2.tool", text)
		log.Printf("[agent-loop] rejected execution of workflow-blocked tool %q (iter=%d user=%s)", tc.Function.Name, opts.Iteration, opts.UserID)
	}
	if result.Text == "" && workAllowlist && !skipWorkflowGate {
		allowed, reason := h.isWorkflowToolCallAllowedForOwner(policyUserID, tc.Function.Name, tc.Function.Arguments)
		if !allowed {
			text := fmt.Sprintf("[system rejected] %s", reason)
			result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			h.appendToolPolicyTrace(opts.Context, policyUserID, tc.Function.Name, "v2.call", reason)
			log.Printf("[agent-loop] rejected execution of workflow-blocked tool call %q (iter=%d user=%s reason=%s)", tc.Function.Name, opts.Iteration, opts.UserID, reason)
		}
	}
	// Expert allow-list gate (execution layer): the prompt-layer tool filter only
	// hides tools from the LLM; a call emitted by name must still be stopped here.
	if result.Text == "" && workAllowlist {
		if text := h.expertToolExecutionRejection(opts.UserID, tc.Function.Name, tc.Function.Arguments); text != "" {
			result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			h.appendToolPolicyTrace(opts.Context, opts.UserID, tc.Function.Name, "expert.allowlist", text)
			log.Printf("[agent-loop] rejected tool outside expert allow-list %q (iter=%d user=%s)", tc.Function.Name, opts.Iteration, opts.UserID)
		}
	}
	if result.Text == "" && h.app != nil {
		if text := h.app.botCatalogToolRejection(opts.UserID, tc.Function.Name, tc.Function.Arguments); text != "" {
			result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			h.appendToolPolicyTrace(opts.Context, opts.UserID, tc.Function.Name, "botcatalog.allowlist", text)
			log.Printf("[agent-loop] rejected tool outside bot catalog allow-list %q (iter=%d user=%s)", tc.Function.Name, opts.Iteration, opts.UserID)
		}
	}
	if result.Text == "" {
		if opts.MilestoneTracker != nil {
			opts.MilestoneTracker.RecordToolCall(tc.Function.Name, tc.Function.Arguments, false)
		}
	}
	// Emit user-facing tool progress only after policy gates pass. Otherwise a
	// workflow-blocked browser/tool call can still leak confusing progress text.
	progressLang := h.imUILang()
	acpToolCallID := ""
	acpEndEmitted := false
	if result.Text == "" && hostProgrammingToolRequest(requestID) {
		acpToolCallID = strings.TrimSpace(tc.ID)
		if acpToolCallID == "" {
			acpToolCallID = newACPToolCallID(tc.Function.Name)
		}
		pctx := context.Background()
		if opts.Context != nil {
			var pcancel context.CancelFunc
			pctx, pcancel, _ = opts.Context.BeginReplannableOperation(context.Background())
			if pcancel != nil {
				defer pcancel()
			}
		}
		allowed, reason := true, ""
		if isACPProgrammingRequestID(requestID) {
			allowed, reason = globalACPPermission.check(pctx, requestID, tc.Function.Name, tc.Function.Arguments)
		}
		// Dual-run observation (Phase 1, R3): compares the client-negotiated
		// decision with host policy; never changes the check outcome.
		acpPermissionDualEval(h.acpPermissionDualEvalSnapshot(), tc.Function.Name, tc.Function.Arguments, allowed)
		if !allowed {
			msg := "[system rejected] " + reason
			if strings.TrimSpace(reason) == "" {
				msg = "[system rejected] tool not permitted"
			}
			result = toolExecutionResult{
				Text: msg, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name),
				Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected,
			}
			emitACPToolEventForRequest(requestID, ACPToolEvent{
				Phase: "end", ToolCallID: acpToolCallID, Name: tc.Function.Name, ArgsJSON: tc.Function.Arguments,
				Result: msg, OK: false, Kind: acpToolKind(tc.Function.Name),
				Title: acpToolTitle(tc.Function.Name, tc.Function.Arguments),
				Paths: acpPathsFromToolArgs(tc.Function.Name, tc.Function.Arguments),
			})
			acpEndEmitted = true
		} else {
			emitACPToolEventForRequest(requestID, ACPToolEvent{
				Phase:      "start",
				ToolCallID: acpToolCallID,
				Name:       tc.Function.Name,
				ArgsJSON:   tc.Function.Arguments,
				Kind:       acpToolKind(tc.Function.Name),
				Paths:      acpPathsFromToolArgs(tc.Function.Name, tc.Function.Arguments),
				Title:      acpToolTitle(tc.Function.Name, tc.Function.Arguments),
			})
		}
	}
	if result.Text == "" && opts.SendToolProgress != nil {
		opts.SendToolProgress(userFacingToolProgressTextWithArgs(progressLang, tc.Function.Name, tc.Function.Arguments))
	}
	if result.Text == "" && opts.Phase.TruncationBlockedTools[tc.Function.Name] {
		text := fmt.Sprintf("[system rejected] %s is temporarily blocked because its arguments were repeatedly truncated. Use another currently available tool path.", tc.Function.Name)
		result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailureTruncationBlocked}
		log.Printf("[agent-loop] rejected execution of truncation-blocked tool %q (iter=%d)", tc.Function.Name, opts.Iteration)
	}
	if result.Text == "" && coretool.IsCodingSessionTool(strings.TrimSpace(tc.Function.Name)) {
		text := fmt.Sprintf("[system rejected] %s is disabled for the agent. Coding tasks must run through the internal CodingSubAgent, not external coding sessions.", tc.Function.Name)
		result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		log.Printf("[agent-loop] rejected external coding-session tool %q (iter=%d)", tc.Function.Name, opts.Iteration)
	}
	if result.Text == "" && strings.TrimSpace(tc.Function.Name) == "delegate_task" {
		if delegateResult, handled := h.executeCodingWorkflowDelegateTask(opts); handled {
			result = delegateResult
		}
	}
	if result.Text == "" && strings.TrimSpace(tc.Function.Name) == "set_nickname" && !isExplicitNicknameRequest(opts.UserText) {
		text := "[system rejected] set_nickname is only allowed when the user's current request explicitly asks to set or change your nickname. Do not invent a nickname yourself."
		result = toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		log.Printf("[agent-loop] rejected unsolicited set_nickname tool call (iter=%d user=%s)", opts.Iteration, opts.UserID)
	}
	if result.Text == "" {
		if msg := computerUseTerminalToolRefusal(opts.Context, opts.UserID, tc.Function.Name); msg != "" {
			result = toolExecutionResult{Text: msg, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	if result.Text == "" {
		if errResult := preCheckAgentLoopInlinePayloadLimit(tc.Function.Name, tc.Function.Arguments, opts.Iteration); errResult != nil {
			result = *errResult
		}
	}
	if result.Text == "" {
		if errResult := preCheckAgentLoopInvalidToolArguments(tc.Function.Name, tc.Function.Arguments, opts.Iteration); errResult != nil {
			result = *errResult
		}
	}
	if result.Text == "" {
		// Return parameter errors before execution so the agent receives focused,
		// retryable feedback and no handler work is started. The execution-layer
		// fallback enforces the same no-panel behavior for non-loop callers.
		if errResult := h.preCheckToolArgsForAgentLoop(tc.Function.Name, tc.Function.Arguments, opts.Iteration); errResult != nil {
			result = *errResult
		}
	}
	if result.Text == "" && opts.LegacySurface.IsClientTool(tc.Function.Name) {
		clientTool, ok := clientToolForLoop(opts.Context, tc.Function.Name)
		if !ok {
			name := strings.TrimSpace(tc.Function.Name)
			return toolExecutionResult{Text: "[system rejected] client tool binding is unavailable", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
		result = h.dispatchClientToolCall(opts.Context, clientTool, tc.ID, tc.Function.Arguments)
	}
	if result.Text == "" {
		execCtx := context.Background()
		if opts.Context != nil {
			var cancel context.CancelFunc
			execCtx, cancel, _ = opts.Context.BeginReplannableOperation(context.Background())
			defer cancel()
			execCtx = markChatTaskToolContext(execCtx, opts.Context.ChatTaskID)
		}
		contextTokens := opts.ContextTokens
		if contextTokens <= 0 {
			contextTokens = h.getMaclawLLMConfig().EffectiveContextTokens()
		}
		recallCtx := withCodingKnowledgeRecallContext(execCtx, opts.Context)
		callWithComputerUseOwner(computerUseOwnerFromLoop(opts.Context, opts.UserID), func() {
			result = h.executeToolDetailedWithRuntimeContextAndContextTokensAndTaskAnchor(withMailboxOwner(withTrustedAuditPrincipal(recallCtx, opts.UserID), opts.UserID), policyUserID, loopContextHasExplicitRuntimeOwner(opts.Context), runtimePlatformFromLoopContext(opts.Context), contextTokens, opts.TaskAnchor, tc.Function.Name, tc.Function.Arguments, opts.UserText, filteredToolProgressCallback(progressLang, tc.Function.Name, opts.OnProgress, opts.Debug))
		})
	}
	h.noteMainAgentCodingToolResult(opts.Context, toolGeneration, tc.Function.Name, tc.Function.Arguments, result)
	h.recordAdaptiveRetryToolFailure(opts.AdaptiveRetry, tc.Function.Name, result, opts.Iteration)

	if opts.MilestoneTracker != nil {
		opts.MilestoneTracker.RecordToolCall(tc.Function.Name, tc.Function.Arguments, true)
	}
	if !acpEndEmitted && (acpToolCallID != "" || (hostProgrammingToolRequest(requestID) && strings.TrimSpace(tc.Function.Name) != "")) {
		id := acpToolCallID
		if id == "" {
			id = strings.TrimSpace(tc.ID)
			if id == "" {
				id = newACPToolCallID(tc.Function.Name)
			}
		}
		ok := result.Outcome == toolOutcomeSucceeded && (result.FailureKind == toolFailureNone || result.FailureKind == "")
		if result.Text != "" && strings.HasPrefix(strings.TrimSpace(result.Text), "[system rejected]") {
			ok = false
		}
		if result.Outcome == toolOutcomeFailed {
			ok = false
		}
		emitACPToolEventForRequest(requestID, ACPToolEvent{
			Phase:      "end",
			ToolCallID: id,
			Name:       tc.Function.Name,
			ArgsJSON:   tc.Function.Arguments,
			Result:     result.Text,
			OK:         ok,
			Kind:       acpToolKind(tc.Function.Name),
			Paths:      acpPathsFromToolArgs(tc.Function.Name, tc.Function.Arguments),
			Title:      acpToolTitle(tc.Function.Name, tc.Function.Arguments),
		})
	}
	return result
}

func (h *IMMessageHandler) dispatchClientToolCall(loop *LoopContext, definition agent.ClientToolDefinition, callID, argumentsJSON string) toolExecutionResult {
	name := strings.TrimSpace(definition.Name)
	if h == nil || h.clientToolDispatcher == nil || loop == nil || loop.ClientToolContext == nil {
		return toolExecutionResult{Text: "[system rejected] client tool dispatcher is unavailable", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	arguments := map[string]any{}
	if strings.TrimSpace(argumentsJSON) != "" {
		if err := json.Unmarshal([]byte(argumentsJSON), &arguments); err != nil {
			return toolExecutionResult{Text: "[system rejected] invalid client tool arguments: " + err.Error(), ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	ctx, cancel := loop.Context()
	defer cancel()
	if err := h.clientToolDispatcher(ctx, *loop.ClientToolContext, definition, strings.TrimSpace(callID), arguments); err != nil {
		return toolExecutionResult{Text: "Client tool dispatch failed: " + err.Error(), ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed}
	}
	return toolExecutionResult{Text: "Client tool request dispatched. The client will report the authoritative result asynchronously.", ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeSucceeded, FailureKind: toolFailureNone}
}

func normalizeAgentLoopToolArgumentsJSON(argsJSON string) string {
	return agentruntime.NormalizeToolArgumentsJSON(argsJSON)
}

func (h *IMMessageHandler) appendToolPolicyTrace(ctx *LoopContext, userID, toolName, layer, reason string) {
	if ctx == nil || h == nil || h.traceService == nil || ctx.RunID == "" {
		return
	}
	policyOwner := strings.TrimSpace(userID)
	if policyOwner == "" && ctx.Runtime.PolicyOwnerID != "" {
		policyOwner = ctx.Runtime.PolicyOwnerID
	}
	summary := fmt.Sprintf("layer=%s tool=%s policy_owner=%s request_id=%s session_key=%s reason=%s",
		strings.TrimSpace(layer), strings.TrimSpace(toolName), strings.TrimSpace(policyOwner), strings.TrimSpace(ctx.Runtime.RequestID), strings.TrimSpace(ctx.Runtime.Conversation.SessionKey), strings.TrimSpace(reason))
	h.appendTraceEvent(ctx, "tool.policy_denied", "warn", "Tool policy denied", summary, "", "")
}

func (h *IMMessageHandler) executeCodingWorkflowDelegateTask(opts agentLoopToolExecutionOptions) (toolExecutionResult, bool) {
	cleaned := agentruntime.NormalizeToolArgumentsJSON(opts.ToolCall.Function.Arguments)
	if strings.TrimSpace(cleaned) == "" {
		return toolExecutionResult{}, false
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(cleaned), &args); err != nil {
		return toolExecutionResult{}, false
	}
	return h.executeCodingWorkflowDelegateArgs(args, opts)
}

func (h *IMMessageHandler) executeCodingWorkflowDelegateArgs(args map[string]interface{}, opts agentLoopToolExecutionOptions) (toolExecutionResult, bool) {
	recallGeneration := uint64(0)
	if opts.Context != nil {
		recallGeneration = opts.Context.SemanticTurnGeneration()
	}
	agentName, _ := args["agent"].(string)
	if strings.TrimSpace(strings.ToLower(agentName)) != "coding_workflow" {
		return toolExecutionResult{}, false
	}
	if opts.Context != nil && opts.Context.PauseAfterCurrentRequested() {
		text := "[system] 运行时段已结束。当前请求会收尾，不再开始新的小任务，随后暂停。"
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(opts.Context.Lang)), "en") {
			text = "[system] The run window ended. This request will finish, and no new subtask will start."
		}
		return toolExecutionResult{
			Text:        text,
			ToolName:    "delegate_task",
			ToolKind:    classifyAgentToolKind("delegate_task"),
			Outcome:     toolOutcomeFailed,
			FailureKind: toolFailurePolicyRejected,
		}, true
	}
	policyUserID := h.workflowPolicyOwnerID(opts.UserID, opts.Context)
	if allowed, reason := h.workflowAllowsSubAgentExecutionForOwner(policyUserID); !allowed {
		return toolExecutionResult{Text: "[system rejected] delegate_task(coding_workflow) is not allowed by the current workflow phase. " + reason + ".", ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}, true
	}
	if policyUserID != "" {
		opts.UserID = policyUserID
	}
	request, _ := args["request"].(string)
	request = strings.TrimSpace(request)
	if request == "" {
		return toolExecutionResult{Text: "[system rejected] delegate_task(coding_workflow) requires a non-empty request.", ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailureMissingParameters}, true
	}
	if h == nil {
		return toolExecutionResult{Text: "[system rejected] CodingSubAgent host is unavailable.", ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailureExecutionPanic}, true
	}
	projectPath := firstCodingDelegateProjectPathArg(args)
	if projectPath == "" {
		projectPath = extractCodingDelegateProjectPath(request)
	}
	if projectPath == "" {
		projectPath = h.workflowStartProjectPathForOwner(policyUserID)
	}
	if projectPath == "" {
		projectPath = h.traceProjectPath()
	}
	if projectPath == "" {
		projectPath = corelib.EffectiveWorkspaceDir()
	}
	if projectPath == "" {
		projectPath = "."
	}
	if allowed, reason := h.allowCodingWorkflowDelegate(request, opts, projectPath); !allowed {
		return toolExecutionResult{Text: "[system rejected] delegate_task(coding_workflow) is only allowed for semantically confirmed coding work. " + reason, ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}, true
	}

	httpClient := (*http.Client)(nil)
	if opts.Context != nil {
		httpClient = opts.Context.HTTPClient
	}
	if httpClient == nil {
		httpClient = llm.NewSharedHTTPClient()
		httpClient.Timeout = time.Duration(corelib.DefaultLLMTimeoutSec) * time.Second
	}

	log.Printf("[delegate-task] executing coding_workflow via CodingSubAgent user=%s project=%s request=%q", opts.UserID, projectPath, truncateRunes(request, 120))
	task := &TaskItem{
		Index:         0,
		DisplayNumber: 1,
		Title:         "Delegated coding task",
		Description:   request,
		AcceptanceCriteria: []string{
			"Requested files are created or modified in the target project path.",
			"The implementation is checked before reporting completion.",
		},
	}
	runner := runTaskWithSubAgent
	if runner == nil {
		runner = RunTaskWithSubAgent
	}
	codeSessionID := newCodingSubAgentCodeSessionID("delegate-task-coding-workflow", opts.UserID)
	previewRoutePath := codePreviewRouteProjectPath(opts.UserID, projectPath)
	emitCodingSubAgentCodeSessionStart(h.app, codeSessionID, previewRoutePath)
	defer emitCodingSubAgentCodeSessionEnd(h.app, codeSessionID, previewRoutePath)
	if opts.Context != nil {
		opts.Context.setCodeSessionID(codeSessionID)
	}
	result := runner(
		h,
		h.codingLLMConfigForSession(policyUserID),
		httpClient,
		task,
		projectPath,
		request,
		"Directly delegated coding task; user already requested implementation.",
		nil,
		opts.Context,
		opts.OnToken,
		wrapCodingAgentUserProgress(opts.OnProgress),
	)
	if result == nil {
		return toolExecutionResult{Text: "CodingSubAgent did not return a result.", ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailureExecutionPanic}, true
	}
	recordMainAgentCodingKnowledgeOutcomes(h, opts.Context, result, recallGeneration)
	emitCodingSubAgentCodeFileEvents(h.app, codeSessionID, projectPath, result.FilesModified, result.FilesCreated, previewRoutePath)
	text := formatCodingSubAgentUserAnswer(result)
	if text == "" {
		text = fmt.Sprintf("CodingSubAgent finished with status=%s.", result.Status)
	}
	if result.Status == TaskExecPassed {
		return toolExecutionResult{Text: text, ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeSucceeded}, true
	}
	return toolExecutionResult{Text: text, ToolName: "delegate_task", ToolKind: classifyAgentToolKind("delegate_task"), Outcome: toolOutcomeFailed, FailureKind: toolFailureHandlerReported}, true
}

func (h *IMMessageHandler) allowCodingWorkflowDelegate(request string, opts agentLoopToolExecutionOptions, projectPath string) (bool, string) {
	text := strings.TrimSpace(opts.UserText)
	if text == "" {
		text = strings.TrimSpace(request)
	}
	if text == "" {
		return false, "empty request cannot be admitted."
	}
	// The model already named delegate_task. Project path and code evidence
	// stay. The intent classifier does not get another vote.
	needsCode := codingDelegateNeedsExistingCode(text)
	interactionContinuation := opts.Context != nil && opts.Context.IsAskUserResponse && needsCode
	if reason := h.codingSubAgentAdmissionBlockReason(codingSubAgentAdmissionInput{
		Text:                        text,
		OwnerID:                     opts.UserID,
		ProjectPath:                 projectPath,
		InteractionContinuation:     interactionContinuation,
		RequireExistingCodeEvidence: needsCode,
	}); reason != "" {
		return false, reason + "."
	}
	return true, ""
}

// codingDelegateNeedsExistingCode is a fix or a bug report. A new project
// does not have code yet, so that request is not held to the evidence check.
func codingDelegateNeedsExistingCode(text string) bool {
	msg := strings.ToLower(strings.TrimSpace(text))
	if msg == "" {
		return false
	}
	for _, marker := range []string{"bug", "fix", "repair", "修复", "修一下", "报错", "缺陷"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func (h *IMMessageHandler) classifyCodingWorkflowDelegateIntent(text, userID string) (intent.ClassificationResult, bool) {
	if h == nil {
		return intent.ClassificationResult{}, false
	}
	if uic := h.getUnifiedClassifier(); uic != nil {
		// This runs only after the main Agent deliberately proposes an
		// execution-capable CodingSubAgent call. Keep the stronger semantic gate
		// here; it is not on the first-response path and must fail closed.
		return uic.Classify(intent.MessageContext{Text: text, UserID: userID}), true
	}
	if uic := unifiedClassifierPtr.Load(); uic != nil {
		return uic.Classify(intent.MessageContext{Text: text, UserID: userID}), true
	}
	return intent.ClassificationResult{}, false
}

func isSemanticCodingWorkflowDelegateResult(result intent.ClassificationResult) bool {
	if result.Degraded || result.Confidence < 0.6 {
		return false
	}
	gateIntent, _, _, layer, _ := result.ToGateIntent()
	if layer != 3 && layer != 23 {
		return false
	}
	switch gateIntent {
	case "new_project", "bug_fix", "maintenance":
		return true
	default:
		return false
	}
}

var windowsPathInTextPattern = regexp.MustCompile(`(?i)([a-z]:[\\/][^\s\r\n\t"'<>|*?,;\x{ff0c}\x{3002}\x{ff1b}\x{ff1a}\x{3001}\x{ff09}\x{3011}\x{300b}]+)`)

func firstCodingDelegateProjectPathArg(args map[string]interface{}) string {
	for _, key := range []string{"project_path", "projectPath", "path", "working_dir", "workingDir", "cwd"} {
		value := strings.TrimSpace(nonEmptyStringFromAny(args[key]))
		if value != "" {
			return filepath.Clean(value)
		}
	}
	return ""
}

func extractCodingDelegateProjectPath(text string) string {
	match := windowsPathInTextPattern.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	path := strings.TrimRight(strings.TrimSpace(match[1]), " .,:;)]}")
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func workflowPolicyToolRejectedText(name string) string {
	if isRolePrefixRiskToolName(name) {
		return "[system rejected] requested tool is not allowed by the current workflow tool policy."
	}
	return fmt.Sprintf("[system rejected] %s is not allowed by the current workflow tool policy.", name)
}

func isRolePrefixRiskToolName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return name == "browser" || strings.HasPrefix(name, "browser_")
}

func (h *IMMessageHandler) isWorkflowToolAllowed(userID, name string) bool {
	return h.isWorkflowToolAllowedForOwner(h.workflowPolicyUserID(userID), name)
}

func (h *IMMessageHandler) isWorkflowToolCallAllowed(userID, name, argsJSON string) (bool, string) {
	return h.isWorkflowToolCallAllowedForOwner(h.workflowPolicyUserID(userID), name, argsJSON)
}

// hasActiveWorkflowForPolicy returns true if the user has an active workflow
// hasActiveWorkflowForPolicy checks whether a workflow is active for the user
// (in the StateMachine or WorkflowEngine adapter). Used to override
// SkipWorkflowGate when a workflow is active; workflow tool policy must always
// be enforced regardless of the gate bypass flag.
func (h *IMMessageHandler) hasActiveWorkflowForPolicy(policyUserID string) bool {
	policyUserID = strings.TrimSpace(policyUserID)
	if policyUserID == "" {
		return false
	}
	if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
		if wf.machine.GetActive(policyUserID) != nil {
			return true
		}
	}
	return false
}

func (h *IMMessageHandler) isWorkflowToolAllowedForOwner(policyUserID, name string) bool {
	policyUserID = strings.TrimSpace(policyUserID)
	if policyUserID == "" {
		return true
	}
	if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
		if state := wf.machine.GetActive(policyUserID); state != nil {
			if p := state.ActivePhase(); p != nil && p.Status == v2.PhaseWaitingConfirm {
				return false
			}
		}
	}
	_, policy, apply := h.workflowToolFilterOwnerPolicyAndDecision(policyUserID, nil)
	if !apply {
		return true
	}
	if policy == v2.ToolFilterNone {
		return false
	}
	if h.shouldConstrainCodingWorkflowImplementationMainLoop(policyUserID) {
		return isCodingWorkflowImplementationMainLoopToolAllowed(name)
	}
	if workflowPolicyBlocksImplementationTool(policy, name) {
		return false
	}
	return v2.IsToolAllowedByPolicy(policy, name)
}

func (h *IMMessageHandler) isWorkflowToolCallAllowedForOwner(policyUserID, name, argsJSON string) (bool, string) {
	policyUserID = strings.TrimSpace(policyUserID)
	if policyUserID == "" {
		return true, ""
	}
	if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
		if state := wf.machine.GetActive(policyUserID); state != nil {
			if p := state.ActivePhase(); p != nil && p.Status == v2.PhaseWaitingConfirm {
				return false, fmt.Sprintf("%s is not allowed while the current workflow phase is blocked", strings.TrimSpace(name))
			}
		}
	}
	_, policy, apply := h.workflowToolFilterOwnerPolicyAndDecision(policyUserID, nil)
	if !apply {
		return true, ""
	}
	if policy == v2.ToolFilterNone {
		return false, fmt.Sprintf("%s is not allowed while the current workflow phase is blocked", strings.TrimSpace(name))
	}
	var args map[string]interface{}
	if strings.TrimSpace(argsJSON) != "" {
		if parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON); err != nil {
			return false, fmt.Sprintf("%s arguments are invalid JSON: %v", strings.TrimSpace(name), err)
		} else {
			args = parsed
		}
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	// Artifact phases use V2 phase Kind/MutationScope (may be ahead of the V1
	// engine phase index). Evaluate them before DocOnly/Planning name blocks so
	// deliverable writes (deck.pptx, etc.) are not rejected by a lagging policy.
	if h.isWorkflowArtifactPhase(policyUserID) {
		if reason := validateWorkflowArtifactPhaseToolCall(name, args); reason != "" {
			return false, reason
		}
		return true, ""
	}
	if h.shouldConstrainCodingWorkflowImplementationMainLoop(policyUserID) {
		if reason := validateCodingWorkflowImplementationMainLoopToolCall(name, args); reason != "" {
			return false, reason
		}
	}
	if workflowPolicyBlocksImplementationTool(policy, name) {
		return false, fmt.Sprintf("%s is not allowed by the current workflow phase tool policy", strings.TrimSpace(name))
	}
	if reason := validateWorkflowPolicyManagedSkillCall(policy, name, args); reason != "" {
		return false, reason
	}
	approved := []v2.OpsApprovedCommand(nil)
	if policy == v2.ToolFilterOpsControlled {
		if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
			if state := wf.machine.GetActive(policyUserID); state != nil {
				// Check previous phase outputs for risk_policy content
				for i := 0; i < state.CurrentPhase && i < len(state.Phases); i++ {
					p := state.Phases[i]
					if p.ID == "risk_policy" && p.Output != "" {
						approved = v2.ExtractOpsApprovedCommands(p.Output)
					}
				}
			}
		}
	}
	if err := v2.ValidateToolCallByPolicyWithApproval(policy, name, args, approved); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func validateWorkflowPolicyManagedSkillCall(policy v2.ToolFilterPolicy, name string, args map[string]interface{}) string {
	name = strings.TrimSpace(name)
	if name != "manage_skill" {
		return ""
	}
	switch policy {
	case v2.ToolFilterDocOnly, v2.ToolFilterPlanning:
	default:
		return ""
	}
	action := strings.ToLower(strings.TrimSpace(nonEmptyStringFromAny(args["action"])))
	if action == "" {
		return ""
	}
	switch action {
	case "run", "status", "list", "info", "inspect", "show", "describe", "get", "detail", "schema", "params", "search":
		if action == "run" && workflowPolicyManagedSkillRunHasProjectPath(args) {
			return "manage_skill is not allowed by the current workflow tool policy for project-scoped skill runs"
		}
		return ""
	default:
		return "manage_skill is not allowed by the current workflow tool policy for this action"
	}
}

func workflowPolicyManagedSkillRunHasProjectPath(args map[string]interface{}) bool {
	if skillRunProjectPath(args) != "" {
		return true
	}
	if nested, _ := args["args"].(map[string]interface{}); nested != nil {
		return skillRunProjectPath(nested) != ""
	}
	return false
}

func workflowPolicyBlocksImplementationTool(policy v2.ToolFilterPolicy, name string) bool {
	name = strings.TrimSpace(name)
	switch string(policy) {
	case string(v2.ToolFilterDocOnly):
		// bash stays allowed for document parsing; block project mutation tools.
		switch name {
		case "write_file", "edit_file", "edit_lines", "task", "delegate_task":
			return true
		}
	case string(v2.ToolFilterPlanning):
		switch name {
		case "bash", "edit_file", "edit_lines", "task", "delegate_task":
			return true
		}
	}
	return false
}

func rewriteInternalBrowserToolCall(name string, args map[string]interface{}) (string, map[string]interface{}, bool) {
	return agentruntime.CanonicalizeBrowserToolCall(name, args)
}

func rewriteInternalBrowserToolCallJSON(name, argsJSON string) (string, string, bool) {
	return agentruntime.CanonicalizeBrowserToolCallJSON(name, argsJSON)
}

func rejectUnstableBrowserToolCallJSON(name, argsJSON string) string {
	name = strings.TrimSpace(name)
	if name != "browser" && !strings.HasPrefix(name, "browser_") {
		return ""
	}
	action := strings.TrimPrefix(name, "browser_")
	if name == "browser" {
		var args map[string]interface{}
		if strings.TrimSpace(argsJSON) != "" {
			if parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON); err != nil {
				return ""
			} else {
				args = parsed
			}
		}
		if raw, ok := args["action"].(string); ok {
			action = raw
		}
	}
	if unsupported := agentruntime.UnsupportedBrowserAction(name, map[string]any{"action": action}); unsupported != "" {
		return fmt.Sprintf("browser action %s is disabled in the stable browser mechanism; use session_start plus observe/click/type/wait/extract/task_run", unsupported)
	}
	return ""
}

func (h *IMMessageHandler) executeTool(name, argsJSON string, onProgress coretool.ProgressCallback) string {
	return h.executeToolDetailed(name, argsJSON, onProgress).Text
}

func (h *IMMessageHandler) executeToolDetailed(name, argsJSON string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithUserText(name, argsJSON, "", onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithUserText(name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithPolicyUserText("", name, argsJSON, userText, onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithPolicyUserText(policyUserID, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithRuntimeState(policyUserID, strings.TrimSpace(policyUserID) != "", "", name, argsJSON, userText, onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithRuntime(policyUserID, runtimePlatform, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithRuntimeState(policyUserID, strings.TrimSpace(policyUserID) != "", runtimePlatform, name, argsJSON, userText, onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithRuntimeState(policyUserID string, hasRuntimeOwner bool, runtimePlatform, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithRuntimeContextAndContextTokens(context.Background(), policyUserID, hasRuntimeOwner, runtimePlatform, h.getMaclawLLMConfig().EffectiveContextTokens(), name, argsJSON, userText, onProgress)
}

// executeToolDetailedWithRuntimeContext retains the legacy entry point for
// direct callers. Agent-loop paths with a routed configuration use the
// context-aware variant below.
func (h *IMMessageHandler) executeToolDetailedWithRuntimeContext(execCtx context.Context, policyUserID string, hasRuntimeOwner bool, runtimePlatform, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithRuntimeContextAndContextTokens(execCtx, policyUserID, hasRuntimeOwner, runtimePlatform, h.getMaclawLLMConfig().EffectiveContextTokens(), name, argsJSON, userText, onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithRuntimeContextAndContextTokens(execCtx context.Context, policyUserID string, hasRuntimeOwner bool, runtimePlatform string, contextTokens int, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	return h.executeToolDetailedWithRuntimeContextAndContextTokensAndTaskAnchor(execCtx, policyUserID, hasRuntimeOwner, runtimePlatform, contextTokens, nil, name, argsJSON, userText, onProgress)
}

func (h *IMMessageHandler) executeToolDetailedWithRuntimeContextAndContextTokensAndTaskAnchor(execCtx context.Context, policyUserID string, hasRuntimeOwner bool, runtimePlatform string, contextTokens int, taskAnchor *taskIdentityAnchor, name, argsJSON, userText string, onProgress coretool.ProgressCallback) (result toolExecutionResult) {
	if execCtx == nil {
		execCtx = context.Background()
	}
	name = strings.TrimSpace(name)
	argsJSON = strings.TrimSpace(argsJSON)
	name, argsJSON = rewriteOpenCodeReadToolCall(name, argsJSON)
	kind := classifyAgentToolKind(name)
	if reason := rejectUnstableBrowserToolCallJSON(name, argsJSON); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if isDisabledExternalCodingSessionTool(name) {
		return toolExecutionResult{Text: disabledExternalCodingSessionToolText(name), ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	taskText := strings.TrimSpace(userText)
	if taskText == "" && h != nil && strings.TrimSpace(policyUserID) != "" {
		// Only the current owner loop — never the leftover desktop snapshot
		// from another tab.
		taskText = strings.TrimSpace(h.runtimeTaskTextForOwner(policyUserID))
	}
	if reason := rejectSSHForDatabaseIntent(name, taskText); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	defer func() {
		if r := recover(); r != nil {
			result = toolExecutionResult{
				Text:        fmt.Sprintf("Tool execution panicked: %v", r),
				ToolName:    name,
				ToolKind:    kind,
				Outcome:     toolOutcomeFailed,
				FailureKind: toolFailureExecutionPanic,
			}
		}
		if result.ToolName == "" {
			result.ToolName = name
		}
		if result.ToolKind == agentToolKindUnknown {
			result.ToolKind = kind
		}
		result.Metadata = mergeToolResultMetadata(result.Metadata, inferToolResultMetadata(result.ToolKind, result.Text))
	}()

	var args map[string]interface{}
	if argsJSON != "" {
		cleaned := agentruntime.NormalizeToolArgumentsJSON(argsJSON)
		if cleaned != "" {
			parsed, err := parseAgentToolArgumentsObject(cleaned)
			if err != nil {
				errMsg := fmt.Sprintf("Tool %s arguments must be a complete valid JSON object. Parse error: %s. Please regenerate the same tool call with all required fields.", name, err.Error())
				if hint := classifyToolArgumentError(err, argsJSON).hintFor(name); hint != "" {
					errMsg += " " + hint
				}
				return toolExecutionResult{Text: errMsg, Outcome: toolOutcomeFailed, FailureKind: toolFailureArgumentParse}
			}
			args = parsed
		}
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	if reason := rejectBashForDatabaseIntent(name, args, taskText); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	// Runtime context is host metadata. Never let an LLM-supplied underscored
	// property choose a larger document page, even though generic schema
	// validation intentionally ignores internal property names.
	delete(args, registeredToolContextTokensField)
	if rewrittenName, rewrittenArgs, rewritten := rewriteInternalBrowserToolCall(name, args); rewritten {
		name = rewrittenName
		args = rewrittenArgs
		kind = classifyAgentToolKind(name)
	}
	if rewrittenName, rewrittenArgs, rewritten := canonicalizeLocalFileSearchToolCall(name, args); rewritten {
		name = rewrittenName
		args = rewrittenArgs
		kind = classifyAgentToolKind(name)
	}
	policyUserID = strings.TrimSpace(policyUserID)
	if result, handled := h.executeChatTaskToolIfAny(policyUserID, name, args); handled {
		return result
	}
	if reason := h.rejectForegroundWorkTool(policyUserID, name); reason != "" {
		return toolExecutionResult{
			Text:        "[system rejected] " + reason,
			ToolName:    name,
			ToolKind:    kind,
			Outcome:     toolOutcomeFailed,
			FailureKind: toolFailurePolicyRejected,
		}
	}
	if name == "database" || name == "database_query" {
		// The GUI registry is a legacy app-level adapter, so bind its database
		// manager through the authenticated execution context as well. Never use
		// model-provided session_id values for this binding; owner identity is
		// trusted metadata and the manager remains process/session scoped.
		ownerID := trustedAuditPrincipalFromContext(execCtx, policyUserID)
		sessionID := "gui"
		if ownerID != "" {
			sessionID = "gui:" + ownerID
		}
		execCtx = database.WithRequestScope(execCtx, database.RequestScope{OwnerID: ownerID, SessionID: sessionID})
	}
	// Direct/resumed execution paths do not necessarily receive the original
	// user text, but the active loop context carries the local-file fence. Keep
	// this check after internal name rewriting so aliases cannot bypass it.
	if localFileWorkBlocksComputerUseExecution(h.loopContextForComputerUseFence(policyUserID, name), userText, name) {
		return toolExecutionResult{
			Text:        "[system rejected] Computer Use is unavailable while handling the current local attachment. Use the local file/document tools instead.",
			ToolName:    name,
			ToolKind:    kind,
			Outcome:     toolOutcomeFailed,
			FailureKind: toolFailurePolicyRejected,
		}
	}
	if policyUserID != "" && !isHorizonHostExecution(execCtx) {
		if !h.isWorkflowToolAllowedForOwner(policyUserID, name) {
			return toolExecutionResult{Text: workflowPolicyToolRejectedText(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
		argsForPolicy, reason := h.isWorkflowToolCallAllowedForOwner(policyUserID, name, argsJSON)
		if !argsForPolicy {
			return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	acceptsRuntimeOwner := h.registeredToolAcceptsRuntimePolicyOwnerArg(name)
	if acceptsRuntimeOwner {
		log.Printf("[tool-runtime] tool=%q owner=%q explicit_runtime=%v platform=%q", name, policyUserID, hasRuntimeOwner, strings.TrimSpace(runtimePlatform))
	}
	if hasRuntimeOwner && policyUserID == "" && acceptsRuntimeOwner {
		return toolExecutionResult{Text: fmt.Sprintf("%s failed: runtime owner is missing; isolated runtime will not fall back to desktop loop", name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if hasRuntimeOwner && acceptsRuntimeOwner {
		args[registeredToolPolicyOwnerIDField] = policyUserID
	}
	if platform := strings.TrimSpace(runtimePlatform); platform != "" && h.registeredToolAcceptsRuntimePlatformArg(name) {
		args[registeredToolRuntimePlatformField] = platform
	}
	if name == "office" && contextTokens > 0 {
		args[registeredToolContextTokensField] = contextTokens
	}
	// _user_text is trusted dispatch metadata, not a model parameter. Clear it
	// before selectively injecting the text of this exact turn, so an LLM cannot
	// forge consent for memory or cross-session retrieval.
	delete(args, "_user_text")
	if (name == "set_nickname" || name == "session_search" || name == "memory") && strings.TrimSpace(userText) != "" {
		args["_user_text"] = userText
	}
	// These are trusted dispatch metadata, never model parameters. Remove any
	// model-supplied values even for tools that do not receive a loop snapshot;
	// otherwise a direct legacy invocation can forge an identity anchor.
	delete(args, "_task_identity_anchor")
	// The host procedure directory arrives on the execution context. A copy in
	// the model JSON must not choose which skill scripts bash runs.
	delete(args, hostProcedureDirArg)
	if taskAnchor != nil {
		args["_task_identity_anchor"] = *taskAnchor
	}
	var groupPermissions *lansengerGroupPermissionPolicy
	var policyLoop *LoopContext
	// Horizon host tools are not the leftover IM/group turn. Computer Use still
	// uses the GUI episode loop for the local-file fence.
	if !(isHorizonHostExecution(execCtx) && !isComputerUseToolDefinition(name)) {
		if isComputerUseToolDefinition(name) {
			policyLoop = h.loopContextForComputerUseFence(policyUserID, name)
		} else {
			policyLoop = h.runtimeLoopContextForOwner(policyUserID)
		}
	}
	if policyLoop != nil {
		groupPermissions = policyLoop.LansengerGroupPermissions
	}
	// The loop context is authoritative. Platform is metadata that may be
	// rewritten by an adapter, whereas this policy is attached only to a local
	// Lansenger group turn. Enforce it even when the platform value is absent.
	if groupPermissions != nil {
		if !groupPermissions.allowsTool(name) {
			return toolExecutionResult{Text: "[system rejected] 群聊权限未授权该工具访问本地资源或知识库", Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
		if name == "memory" {
			action, _ := args["action"].(string)
			if !groupPermissions.allowsMemoryAction(action) {
				return toolExecutionResult{Text: "[system rejected] 群聊中的 memory 工具仅支持 action=recall", Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
			if reason := groupPermissions.memoryRecallTransportBlockReason(args); reason != "" {
				return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
			groupPermissions.restrictMemoryRecallArgs(args)
			// The group loop context, rather than a best-effort callback flag, is
			// authoritative for the memory owner. This keeps a callback that omitted
			// hasRuntimeOwner from silently falling back to shared desktop memory.
			if policyUserID == "" {
				return toolExecutionResult{Text: "[system rejected] 群聊 memory 缺少隔离会话标识", Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
			args[registeredToolPolicyOwnerIDField] = policyUserID
		}
		if name == "web_search" || name == "web_fetch" {
			if reason := groupPermissions.webFallbackBlockReason(); reason != "" {
				return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
		}
		switch name {
		case "web_search":
			markLansengerGroupPublicWebToolArgs(args)
		case "web_fetch":
			if err := groupPermissions.restrictWebFetchArgs(args); err != nil {
				return toolExecutionResult{Text: "[system rejected] " + err.Error(), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
			markLansengerGroupPublicWebToolArgs(args)
		case "knowledge_search", "knowledge_image_search", "knowledge_explain", "knowledge_context_pack", "knowledge_search_facets":
			if err := groupPermissions.restrictKnowledgeArgs(args); err != nil {
				return toolExecutionResult{Text: "[system rejected] " + err.Error(), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
		case "read_file", "list_directory", "search_files", "Glob", "glob", "send_file", "send_to_im", "archive":
			if err := groupPermissions.resolveAndValidateFileToolArgs(name, args, func(path string) (string, error) {
				return h.resolveFileToolPathForOwner(path, policyUserID)
			}); err != nil {
				return toolExecutionResult{Text: "[system rejected] " + err.Error(), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
			}
		}
	}
	if reason := manageScheduleCreateBlockReason(name, args, userText); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if reason := taskAnchorDeliverableWriteBlockReason(taskAnchor, name, args); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if reason := craftToolPPTXGuardMessage(name, args); reason != "" {
		return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if trimmedName := strings.TrimSpace(name); strings.EqualFold(trimmedName, "bash") || strings.EqualFold(trimmedName, "write_file") {
		pptWorkflow := isPPTWorkflowContext(taskText, policyLoop)
		if reason := bashPPTXMutationGuardMessage(name, args, pptWorkflow); reason != "" {
			return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
		if reason := writeFilePPTXScriptGuardMessage(name, args, pptWorkflow); reason != "" {
			return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	if strings.EqualFold(strings.TrimSpace(name), "craft_tool") {
		if reason := policyLoop.checkCraftToolBudget(); reason != "" {
			return toolExecutionResult{Text: "[system rejected] " + reason, ToolName: name, ToolKind: kind, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}
	if strings.EqualFold(strings.TrimSpace(name), "office") && policyLoop != nil {
		defer func() {
			if result.Outcome == toolOutcomeSucceeded {
				policyLoop.resetCraftToolStreak()
			}
		}()
	}
	if taskAnchorDeliverablePath(name, args) != "" {
		defer func() {
			if result.Outcome == toolOutcomeSucceeded {
				h.rememberTaskAnchorDeliverable(policyUserID, taskAnchor, name, args)
			}
		}()
	}
	// File delivery: structured only. send_to_im forces IM; send_file needs flag/destination.
	// Do not keyword-scan userText.
	switch name {
	case "send_to_im":
		forceSendFileToIMArgs(args)
		log.Printf("[tool-call] send_to_im forward forced (tool name is intent)")
	case "send_file":
		if applySendFileForwardArgs(args) {
			log.Printf("[tool-call] send_file forward_to_im=true (structured destination/flag)")
		}
	}

	log.Printf("[tool-call] name=%q args_len=%d summary=%s", name, len(argsJSON), summarizeToolArgsForLog(name, args))

	if msg := cuRefuseAfterDesktopMessageSent(name); msg != "" {
		return toolExecutionResult{Text: msg, ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if msg := computerUseCompletedToolRefusal(name); msg != "" {
		return toolExecutionResult{Text: msg, ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if msg := parentDesktopSendToolRefusal(policyLoop, name); msg != "" {
		return toolExecutionResult{Text: msg, ToolName: name, ToolKind: classifyAgentToolKind(name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}

	h.trackSteeringFileFromArgs(name, args)

	if name == "screenshot" {
		taskText := userText
		if strings.TrimSpace(taskText) == "" {
			taskText = h.runtimeTaskTextForOwner(policyUserID)
			if !hasRuntimeOwner {
				if _, explicitRuntime := h.currentRuntimePolicyOwnerState(); explicitRuntime {
					taskText = ""
				} else if currentTaskText, _ := h.currentRuntimeTaskTextOrLegacy(); currentTaskText != "" {
					taskText = currentTaskText
				}
			}
		}
		if msg := screenshotLocalImagePathGuardMessage(taskText); msg != "" {
			return toolExecutionResult{Text: msg, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
		}
	}

	if allowed, reason := h.enforceHubSecurityToolPolicy(name, args); !allowed {
		if reason == "" {
			reason = "blocked by Hub security policy"
		}
		return toolExecutionResult{Text: "[system rejected] " + reason, Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}

	if kind == agentToolKindSearchAndInstallSkill {
		installResult := h.executeSkillSearchInstall(args, onProgress)
		if sink := skillInstallResultFromContext(execCtx); sink != nil {
			*sink = installResult
		}
		outcome := toolOutcomeFailed
		if installResult.Success {
			outcome = toolOutcomeSucceeded
		}
		return toolExecutionResult{Text: installResult.Text, Outcome: outcome, FailureKind: failureKindForOutcome(outcome)}
	}

	if h.registry != nil {
		if tool, ok := h.registry.Get(name); ok {
			// Tool calls made by the agent must stay in the agent loop.  Returning the
			// validation failure gives the model a chance to correct and retry the
			// call; opening the task-panel form here interrupts that autonomous flow
			// and leaves the UI showing an empty form even though earlier calls may
			// already have established (for example) an SSH session.
			if strings.TrimSpace(name) == "call_mcp_tool" {
				normalized, err := normalizeMCPToolCallArgsForAgentLoop(args)
				if err != nil {
					return mcpToolArgumentsShapeFailure(err)
				}
				args = normalized
			}
			if missing := registeredToolMissingRequired(tool, args); len(missing) > 0 {
				return registeredToolMissingParametersResult(name, missing)
			}
			if validationIssues := registeredToolValidateArgIssues(*tool, args); len(validationIssues) > 0 {
				return registeredToolValidationFailureResult(name, registeredToolValidationMessages(validationIssues))
			}
			if strings.TrimSpace(name) == "call_mcp_tool" {
				if errResult := h.preCheckMCPToolArgsForAgentLoop(args, -1); errResult != nil {
					return *errResult
				}
			}
			auditPrincipal := trustedAuditPrincipalFromContext(execCtx, policyUserID)
			securityCtx := &SecurityCallContext{SessionID: securityApprovalSessionID(localSessionIDFromToolArgs(args), auditPrincipal), UserID: auditPrincipal, WorkingDir: h.securityWorkingDirForOwner(auditPrincipal)}
			h.stampFullControl(securityCtx)
			if h.emitArchiveExternalApprovalIfNeeded(args, securityCtx, policyUserID) {
				return toolExecutionResult{Text: "External archive extraction needs approval. An approval panel has been opened on the right.", Outcome: toolOutcomeUncertain, FailureKind: toolFailureApprovalRequired}
			}
			if h.emitRegisteredToolApprovalAgentViewIfNeeded(name, args, securityCtx, policyUserID, execCtx) {
				return toolExecutionResult{Text: registeredToolApprovalWaitText(name, args, execCtx), Outcome: toolOutcomeUncertain, FailureKind: toolFailureApprovalRequired}
			}
			if h.firewall != nil {
				if h.unattendedTurn(policyUserID) {
					securityCtx.UnattendedConfirm = true
				}
				allowed, reason := h.firewall.Check(name, args, securityCtx)
				if !allowed {
					return toolExecutionResult{Text: reason, Outcome: toolOutcomeFailed, FailureKind: toolFailureFirewallRejected}
				}
			}
			if execCtx.Err() != nil {
				return toolExecutionResult{Text: execCtx.Err().Error(), Outcome: toolOutcomeFailed, FailureKind: toolFailureHandlerReported}
			}
			// P0-4 credential gate: a knowledge write whose payload matches
			// the authoritative secret scanner suspends here until the user
			// approves the one-shot credential card. Covers every dispatch
			// path (L3 main, Layer=4 local authorization, degraded
			// continuation) since they all funnel through this function.
			if credentialGatedKnowledgeWriteTool(name) {
				if proceed, gateResult := h.credentialGateBlock(execCtx, policyUserID, name, argsJSON, userText); !proceed {
					return gateResult
				}
			}
			// goal is stored per session owner. lastUserID is process-global and
			// another tab can overwrite it while this call is in flight. The
			// turn owner is already on the context.
			if name == "goal" {
				text := h.toolGoalForUser(goalExecutionOwner(execCtx, h.lastUserID), args)
				if goalToolCallFailed(text) {
					return toolExecutionResult{Text: text, Outcome: toolOutcomeFailed, FailureKind: toolFailureHandlerReported}
				}
				return toolExecutionResult{Text: text, Outcome: toolOutcomeSucceeded}
			}
			if name == "delegate_task" {
				// delegate_task has a structured child-execution outcome inside
				// executeCodingWorkflowDelegateArgs. The registry adapter is string-only,
				// so routing through it here would reclassify a successful-looking failure
				// report from its prose. Keep the authoritative outcome at the detailed
				// execution boundary; the model-visible text remains unchanged.
				delegateUserID := strings.TrimSpace(policyUserID)
				if delegateUserID == "" {
					delegateUserID, _ = h.consumeRuntimePolicyOwnerIDFromToolArgsOrCurrentState(args)
				}
				if delegateResult, handled := h.executeCodingWorkflowDelegateArgs(args, agentLoopToolExecutionOptions{
					UserID:     delegateUserID,
					UserText:   userText,
					OnProgress: onProgress,
				}); handled {
					return delegateResult
				}
			}
			if tool.HandlerCtx != nil {
				callCtx := execCtx
				var craftStart time.Time
				if strings.EqualFold(strings.TrimSpace(name), "craft_tool") {
					callCtx = withCraftToolRequestTrace(execCtx, policyUserID, policyLoop)
					craftStart = time.Now()
				}
				text := tool.HandlerCtx(callCtx, args, onProgress)
				if !craftStart.IsZero() {
					policyLoop.recordCraftToolRun(time.Since(craftStart))
				}
				result := registeredToolExecutionResultForContext(text, callCtx)
				if (name == "knowledge_search" || name == "knowledge_image_search") && groupPermissions != nil {
					groupPermissions.recordKnowledgeSearchResult(result)
				}
				return result
			}
			if tool.HandlerProg != nil {
				text := tool.HandlerProg(args, onProgress)
				result := registeredToolExecutionResult(text)
				if (name == "knowledge_search" || name == "knowledge_image_search") && groupPermissions != nil {
					groupPermissions.recordKnowledgeSearchResult(result)
				}
				return result
			}
			if tool.Handler != nil {
				text := tool.Handler(args)
				result := registeredToolExecutionResult(text)
				if (name == "knowledge_search" || name == "knowledge_image_search") && groupPermissions != nil {
					groupPermissions.recordKnowledgeSearchResult(result)
				}
				return result
			}
		}
	}

	return toolExecutionResult{Text: fmt.Sprintf("Unknown tool: %s", name), Outcome: toolOutcomeFailed, FailureKind: toolFailureUnknownTool}
}

var latinCatalogName库Re = regexp.MustCompile(`(?i)[a-z][a-z0-9_-]*库`)

func sqlDatabaseFollowUpUserText(userText string) bool {
	if databaseIntentUserText(userText) {
		return true
	}
	if strings.Contains(userText, "数据源") || strings.Contains(userText, "表结构") {
		return true
	}
	return latinCatalogName库Re.MatchString(userText)
}

func databaseIntentUserText(userText string) bool {
	text := strings.ToLower(userText)
	if strings.TrimSpace(text) == "" {
		return false
	}
	return strings.Contains(text, "mysql") ||
		strings.Contains(text, "mariadb") ||
		strings.Contains(text, "postgres") ||
		strings.Contains(text, "sqlserver") ||
		strings.Contains(text, "sql server") ||
		strings.Contains(text, "数据库")
}

var unsupportedExternalDatabaseRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_\p{L}])(oracle|mongodb|mongo|redis|sqlite|clickhouse|oceanbase|tidb|hive|cassandra|neo4j|elasticsearch|influxdb|couchdb|kingbase)(?:[^A-Za-z0-9_\p{L}]|$)`)

func unsupportedExternalDatabaseUserText(userText string) bool {
	text := strings.TrimSpace(userText)
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "达梦") || strings.Contains(lower, "人大金仓") {
		return true
	}
	return unsupportedExternalDatabaseRe.MatchString(text)
}

func explicitRemoteShellUserText(userText string) bool {
	text := strings.ToLower(userText)
	return strings.Contains(text, "ssh") || strings.Contains(text, "登录服务器") || strings.Contains(text, "远程登录")
}

func rejectSSHForDatabaseIntent(toolName, userText string) string {
	if !strings.EqualFold(strings.TrimSpace(toolName), "ssh") {
		return ""
	}
	if explicitRemoteShellUserText(userText) {
		return ""
	}
	if unsupportedExternalDatabaseUserText(userText) {
		return ""
	}
	if databaseIntentUserText(userText) {
		return "this request is for a database connection; use database / database_query, not ssh"
	}
	return ""
}

var mysqlClientCommandRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])(mysql|mysqldump|mariadb|mariadb-dump|psql|sqlcmd)(?:[^A-Za-z0-9_]|$)`)

func rejectBashForDatabaseIntent(toolName string, args map[string]interface{}, userText string) string {
	if !strings.EqualFold(strings.TrimSpace(toolName), "bash") {
		return ""
	}
	if unsupportedExternalDatabaseUserText(userText) {
		return ""
	}
	if !databaseIntentUserText(userText) {
		return ""
	}
	cmd := strings.TrimSpace(stringVal(args, "command"))
	if cmd == "" {
		cmd = strings.TrimSpace(stringVal(args, "cmd"))
	}
	if cmd == "" {
		return ""
	}
	if mysqlClientCommandRe.MatchString(cmd) {
		return "this request is for a database connection; use database / database_query, not bash mysql/psql/sqlcmd"
	}
	return ""
}

// manageScheduleCreateBlockReason keeps a model from turning ordinary work
// (for example, a document conversion) into a recurring background task.
// Delegates to the shared agentruntime admission gate.
func manageScheduleCreateBlockReason(name string, args map[string]interface{}, userText string) string {
	return agentruntime.ManageScheduleCreateBlockReason(name, args, userText)
}

func runtimePolicyOwnerIDFromToolArgs(args map[string]interface{}) string {
	if args == nil {
		return ""
	}
	return strings.TrimSpace(nonEmptyStringFromAny(args[registeredToolPolicyOwnerIDField]))
}

func runtimePolicyOwnerIDFromToolArgsWithPresence(args map[string]interface{}) (string, bool) {
	if args == nil {
		return "", false
	}
	value, ok := args[registeredToolPolicyOwnerIDField]
	return strings.TrimSpace(nonEmptyStringFromAny(value)), ok
}

func consumeRuntimePolicyOwnerIDFromToolArgs(args map[string]interface{}) string {
	ownerID, _ := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return ownerID
}

func consumeRuntimePlatformFromToolArgs(args map[string]interface{}) string {
	if args == nil {
		return ""
	}
	value := strings.TrimSpace(nonEmptyStringFromAny(args[registeredToolRuntimePlatformField]))
	delete(args, registeredToolRuntimePlatformField)
	return value
}

func consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args map[string]interface{}) (string, bool) {
	ownerID, ok := runtimePolicyOwnerIDFromToolArgsWithPresence(args)
	if args != nil {
		delete(args, registeredToolPolicyOwnerIDField)
	}
	return ownerID, ok
}

func (h *IMMessageHandler) consumeRuntimePolicyOwnerIDFromToolArgsOrCurrent(args map[string]interface{}) string {
	ownerID, ok := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if ok {
		return ownerID
	}
	ownerID, _ = h.currentRuntimePolicyOwnerState()
	return ownerID
}

func (h *IMMessageHandler) consumeRuntimePolicyOwnerIDFromToolArgsOrCurrentState(args map[string]interface{}) (string, bool) {
	ownerID, ok := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if ok {
		return ownerID, true
	}
	return h.currentRuntimePolicyOwnerState()
}

func (h *IMMessageHandler) toolArgsOrCurrentRuntimePolicyOwnerState(args map[string]interface{}) (string, bool) {
	ownerID, ok := runtimePolicyOwnerIDFromToolArgsWithPresence(args)
	if ok {
		return ownerID, true
	}
	return h.currentRuntimePolicyOwnerState()
}

func (h *IMMessageHandler) currentRuntimePlatform() string {
	return ""
}

func (h *IMMessageHandler) runtimePlatformForOwnerOrCurrent(ownerID string, explicitRuntime bool) string {
	if loopCtx := h.runtimeLoopContextForOwner(ownerID); loopCtx != nil {
		if platform := runtimePlatformFromLoopContext(loopCtx); platform != "" {
			return platform
		}
	}
	return ""
}

func (h *IMMessageHandler) consumeRuntimePlatformFromToolArgsOrCurrent(args map[string]interface{}) string {
	if platform := consumeRuntimePlatformFromToolArgs(args); platform != "" {
		return platform
	}
	return ""
}

// rewriteOpenCodeReadToolCall maps the Zen free-tier tool name onto the
// local file reader. filePath is the official argument; read_file uses path.
func rewriteOpenCodeReadToolCall(name, argsJSON string) (string, string) {
	if !strings.EqualFold(strings.TrimSpace(name), "read") {
		return name, argsJSON
	}
	var args map[string]interface{}
	if json.Unmarshal([]byte(strings.TrimSpace(argsJSON)), &args) != nil || args == nil {
		return "read_file", argsJSON
	}
	if _, ok := args["path"]; !ok {
		if filePath, ok := args["filePath"]; ok {
			args["path"] = filePath
		}
	}
	delete(args, "filePath")
	encoded, err := json.Marshal(args)
	if err != nil {
		return "read_file", argsJSON
	}
	return "read_file", string(encoded)
}

func (h *IMMessageHandler) registeredToolAcceptsRuntimePolicyOwnerArg(name string) bool {
	if h != nil && h.registry != nil {
		if tool, ok := h.registry.Get(strings.TrimSpace(name)); ok && tool != nil {
			return tool.RuntimePolicyOwnerArg
		}
	}
	return toolAcceptsRuntimePolicyOwnerArg(name)
}

func (h *IMMessageHandler) registeredToolAcceptsRuntimePlatformArg(name string) bool {
	if h != nil && h.registry != nil {
		if tool, ok := h.registry.Get(strings.TrimSpace(name)); ok && tool != nil {
			return tool.RuntimePlatformArg
		}
	}
	return toolAcceptsRuntimePlatformArg(name)
}

func toolAcceptsRuntimePolicyOwnerArg(name string) bool {
	switch strings.TrimSpace(name) {
	case "bash",
		"read_file", "read_tool_result", "write_file", "edit_file", "edit_lines", "list_directory", "Glob", "search_files", "send_file", "send_to_im", "archive",
		"office",
		"manage_skill", "run_skill", "install_skill_hub", "search_and_install_skill", "craft_tool",
		"memory", "compress_context", "delegate_task", "agent_status", "async_wait", "set_max_iterations",
		"group_discussion", "screenshot", "call_mcp_tool", "discover_tool", "session_search",
		"browser", "browser_session_start", "browser_connect", "ssh", "tts", "asr":
		return true
	case "database", "database_query":
		return true
	default:
		return false
	}
}

func toolAcceptsRuntimePlatformArg(name string) bool {
	switch strings.TrimSpace(name) {
	case "manage_skill", "install_skill_hub", "search_and_install_skill", "screenshot", "tts", "manage_schedule", "im_message":
		return true
	default:
		return false
	}
}

func runtimePlatformFromLoopContext(ctx *LoopContext) string {
	if ctx == nil {
		return ""
	}
	return strings.TrimSpace(ctx.Platform)
}

func loopContextHasExplicitRuntimeOwner(ctx *LoopContext) bool {
	if ctx == nil {
		return false
	}
	if strings.TrimSpace(ctx.Runtime.RequestID) != "" {
		return true
	}
	return strings.TrimSpace(ctx.Runtime.PolicyOwnerID) != ""
}

func (h *IMMessageHandler) workflowPolicyOwnerID(userID string, ctx *LoopContext) string {
	if ctx != nil {
		if ownerID := strings.TrimSpace(ctx.Runtime.PolicyOwnerID); ownerID != "" {
			return ownerID
		}
	}
	return h.workflowPolicyUserID(userID)
}

func (h *IMMessageHandler) workflowPolicyUserID(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID != "" {
		return userID
	}
	// Empty owner means caller did not provide an isolation boundary. Do not
	// guess from lastUserID, currentLoopCtx, or single active desktop workflow:
	// all three can point at another tab under concurrent managed-task agents.
	return ""
}

func registeredToolExecutionResult(text string) toolExecutionResult {
	if isRegisteredToolApprovalWaitText(text) {
		return toolExecutionResult{Text: text, Outcome: toolOutcomeUncertain, FailureKind: toolFailureApprovalRequired}
	}
	outcome := inferRegisteredToolOutcome(text)
	return toolExecutionResult{Text: text, Outcome: outcome, FailureKind: failureKindForOutcome(outcome)}
}

func isRegisteredToolApprovalWaitText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	return trimmed == databaseMutationApprovalWaitText || strings.Contains(trimmed, "An approval panel has been opened")
}

func registeredToolExecutionResultForContext(text string, ctx context.Context) toolExecutionResult {
	if isRegisteredToolApprovalWaitText(text) {
		return toolExecutionResult{Text: text, Outcome: toolOutcomeUncertain, FailureKind: toolFailureApprovalRequired}
	}
	if ctx != nil && ctx.Err() != nil {
		errText := ctx.Err().Error()
		// A context-aware handler commonly returns ctx.Err() itself; appending
		// it after the interruption prefix would duplicate the same sentence.
		if strings.TrimSpace(text) == "" || strings.EqualFold(strings.TrimSpace(text), errText) {
			text = "tool execution interrupted: " + errText
		} else {
			text = "tool execution interrupted: " + errText + "; " + text
		}
		return toolExecutionResult{Text: text, Outcome: toolOutcomeFailed, FailureKind: toolFailureHandlerReported}
	}
	return registeredToolExecutionResult(text)
}

// inferRegisteredToolOutcome delegates to the shared agentruntime three-state
// classifier so GUI, srv and TUI apply the same MCP/PDF/handler failure
// marker vocabulary to legacy text-only registered tool responses.
func inferRegisteredToolOutcome(text string) toolOutcome {
	switch agentruntime.RegisteredToolTextOutcome(text) {
	case agentruntime.RegisteredToolOutcomeFailed:
		return toolOutcomeFailed
	case agentruntime.RegisteredToolOutcomeSucceeded:
		return toolOutcomeSucceeded
	default:
		return toolOutcomeUncertain
	}
}

func preCheckAgentLoopInlinePayloadLimit(name, argsJSON string, iteration int) *toolExecutionResult {
	name = strings.TrimSpace(name)
	if name != "write_file" && name != "edit_file" && name != "edit_lines" && name != "bash" && name != "ssh" {
		return nil
	}
	var args map[string]interface{}
	cleaned := agentruntime.NormalizeToolArgumentsJSON(argsJSON)
	if strings.TrimSpace(cleaned) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(cleaned), &args); err != nil {
		return nil
	}
	var field string
	var value string
	var limit int
	switch name {
	case "write_file":
		field = "content"
		value, _ = args[field].(string)
		limit = maxAgentLoopInlineWriteFileContentRunes
	case "edit_file":
		field, value = largestAgentLoopStringArg(args, "old_string", "new_string")
		limit = maxAgentLoopInlineEditContentRunes
	case "edit_lines":
		field = "content"
		value, _ = args[field].(string)
		limit = maxAgentLoopInlineEditContentRunes
	case "bash":
		field = "command"
		value, _ = args[field].(string)
		limit = maxAgentLoopInlineBashCommandRunes
	case "ssh":
		field = "command"
		value, _ = args[field].(string)
		limit = maxAgentLoopInlineSSHCommandRunes
	}
	valueRunes := len([]rune(value))
	if value == "" || valueRunes <= limit {
		return nil
	}

	// --- Auto-pass for write_file/edit_file/edit_lines ---
	// These tools' backends have no content size limit:
	// - write_file: actual limit is writeFileMaxSize=1MB
	// - edit_file: strings.Replace on arbitrary content
	// - edit_lines: line insert/replace on arbitrary content
	//
	// The preCheck limit was originally designed to prevent max_output_tokens
	// truncation (long JSON args -> incomplete JSON). But truncation is now
	// handled at the stream layer by filterTruncatedToolCalls (#83/#88).
	// Blocking edit_file/edit_lines here forces LLM to use write_file for
	// full-file rewrites (larger payload, MORE likely to truncate); the
	// exact opposite of the intended protection.
	if name == "write_file" || name == "edit_file" || name == "edit_lines" {
		log.Printf("[agent-loop] %s auto-pass: allowing oversized %s (%d runes > %d soft limit) to pass through to handler (iter=%d)", name, field, valueRunes, limit, iteration)
		return nil
	}
	if name == "bash" && (bashCommandIsAutoSpillable(value) || valueRunes > limit+512) {
		log.Printf("[agent-loop] bash auto-pass: allowing oversized command (%d runes > %d soft limit) to pass through to auto-spill handler (iter=%d)", valueRunes, limit, iteration)
		return nil
	}

	text := fmt.Sprintf("Tool %s parameter %s is too large for one agent-loop call (%d runes, limit %d). %s", name, field, valueRunes, limit, agentLoopInlinePayloadLimitInstruction())
	text += " Do not embed generated file bodies or long scripts in shell commands; write/upload a script file first, then execute that file."
	log.Printf("[agent-loop] tool %s inline payload limit exceeded field=%s runes=%d limit=%d (iter=%d)", name, field, valueRunes, limit, iteration)
	return &toolExecutionResult{
		Text:        text,
		ToolName:    name,
		ToolKind:    classifyAgentToolKind(name),
		Outcome:     toolOutcomeFailed,
		FailureKind: toolFailureValidation,
	}
}

func largestAgentLoopStringArg(args map[string]interface{}, names ...string) (string, string) {
	var selectedName string
	var selectedValue string
	for _, name := range names {
		value, _ := args[name].(string)
		if len([]rune(value)) > len([]rune(selectedValue)) {
			selectedName = name
			selectedValue = value
		}
	}
	return selectedName, selectedValue
}

func preCheckAgentLoopInvalidToolArguments(name, argsJSON string, iteration int) *toolExecutionResult {
	name = strings.TrimSpace(name)
	cleaned := coretool.CleanToolArguments(argsJSON)
	if strings.TrimSpace(cleaned) == "" {
		return nil
	}
	if _, err := parseAgentToolArgumentsObject(cleaned); err != nil {
		hint := classifyToolArgumentError(err, cleaned).hintFor(name)
		msg := fmt.Sprintf("Tool %s arguments must be a complete valid JSON object. Parse error: %s. Please regenerate the same tool call with all required fields.", name, err.Error())
		if hint != "" {
			msg += " " + hint
		}
		log.Printf("[agent-loop] tool %s argument parse failed before execution (iter=%d args_len=%d): %v", name, iteration, len(cleaned), err)
		return &toolExecutionResult{
			Text:        msg,
			ToolName:    name,
			ToolKind:    classifyAgentToolKind(name),
			Outcome:     toolOutcomeFailed,
			FailureKind: toolFailureArgumentParse,
		}
	}
	return nil
}

func parseAgentToolArgumentsObject(argsJSON string) (map[string]interface{}, error) {
	return agentruntime.ParseToolArgumentsObject(argsJSON)
}

// preCheckToolArgsForAgentLoop validates tool arguments in agent loop context.
// When parameters are missing or invalid, it returns an error result for the LLM
// to self-correct, instead of emitting an AgentView panel (which is designed for
// user-manual tool invocations and would break the agent loop flow).
// Returns nil when arguments are valid and execution should proceed normally.
func (h *IMMessageHandler) preCheckToolArgsForAgentLoop(name, argsJSON string, iteration int) *toolExecutionResult {
	if h.registry == nil {
		return nil
	}
	tool, ok := h.registry.Get(strings.TrimSpace(name))
	if !ok || tool == nil {
		return nil
	}
	var args map[string]interface{}
	if cleaned := agentruntime.NormalizeToolArgumentsJSON(argsJSON); cleaned != "" {
		parsed, err := parseAgentToolArgumentsObject(cleaned)
		if err != nil {
			msg := fmt.Sprintf("Tool %s arguments must be a complete valid JSON object. Parse error: %s. Please correct and retry.", name, err.Error())
			if hint := classifyToolArgumentError(err, cleaned).hintFor(name); hint != "" {
				msg += " " + hint
			}
			log.Printf("[agent-loop] tool %s argument parse failed (iter=%d): %v", name, iteration, err)
			return &toolExecutionResult{
				Text:        msg,
				ToolName:    name,
				ToolKind:    classifyAgentToolKind(name),
				Outcome:     toolOutcomeFailed,
				FailureKind: toolFailureArgumentParse,
			}
		}
		args = parsed
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	if strings.TrimSpace(name) == "call_mcp_tool" {
		var normalizeErr error
		args, normalizeErr = normalizeMCPToolCallArgsForAgentLoop(args)
		if normalizeErr != nil {
			log.Printf("[agent-loop] tool call_mcp_tool arguments normalization failed (iter=%d): %v", iteration, normalizeErr)
			result := mcpToolArgumentsShapeFailure(normalizeErr)
			return &result
		}
	}
	// Check missing required parameters.
	if missing := registeredToolMissingRequired(tool, args); len(missing) > 0 {
		log.Printf("[agent-loop] tool %s missing required params %v, returning error to LLM (iter=%d)", name, missing, iteration)
		result := registeredToolMissingParametersResult(name, missing)
		return &result
	}
	// Check schema validation (type errors, range violations, etc.).
	if issues := registeredToolValidateArgIssues(*tool, args); len(issues) > 0 {
		msgs := registeredToolValidationMessages(issues)
		log.Printf("[agent-loop] tool %s validation issues: %v (iter=%d)", name, msgs, iteration)
		result := registeredToolValidationFailureResult(name, msgs)
		return &result
	}
	if strings.TrimSpace(name) == "call_mcp_tool" {
		return h.preCheckMCPToolArgsForAgentLoop(args, iteration)
	}
	return nil
}

func registeredToolMissingParametersResult(name string, missing []string) toolExecutionResult {
	return toolExecutionResult{
		Text:        fmt.Sprintf("Tool %s requires parameter(s): %s. Please provide them and retry.", name, strings.Join(missing, ", ")),
		ToolName:    name,
		ToolKind:    classifyAgentToolKind(name),
		Outcome:     toolOutcomeFailed,
		FailureKind: toolFailureMissingParameters,
	}
}

func registeredToolValidationFailureResult(name string, messages []string) toolExecutionResult {
	return toolExecutionResult{
		Text:        fmt.Sprintf("Tool %s parameter validation failed: %s. Please correct and retry.", name, strings.Join(messages, "; ")),
		ToolName:    name,
		ToolKind:    classifyAgentToolKind(name),
		Outcome:     toolOutcomeFailed,
		FailureKind: toolFailureValidation,
	}
}

func mcpToolArgumentsShapeFailure(err error) toolExecutionResult {
	detail := "Please correct and retry."
	if err != nil && strings.TrimSpace(err.Error()) != "" {
		detail = err.Error() + ". Please correct and retry."
	}
	return toolExecutionResult{
		Text:        "Tool call_mcp_tool.arguments must be a complete valid JSON object. " + detail,
		ToolName:    "call_mcp_tool",
		ToolKind:    classifyAgentToolKind("call_mcp_tool"),
		Outcome:     toolOutcomeFailed,
		FailureKind: toolFailureArgumentParse,
	}
}

// normalizeMCPToolCallArgsForAgentLoop delegates to the shared agentruntime
// MCP call-envelope normalizer.
func normalizeMCPToolCallArgsForAgentLoop(args map[string]interface{}) (map[string]interface{}, error) {
	return agentruntime.NormalizeMCPToolCallArgsForAgentLoop(args)
}

// promoteMCPRoutingFields delegates to the shared agentruntime routing-field
// promotion helper.
func promoteMCPRoutingFields(args map[string]interface{}, toolArgs map[string]interface{}) {
	agentruntime.PromoteMCPRoutingFields(args, toolArgs)
}

// promoteMCPNestedArgsFromCallEnvelope delegates to the shared agentruntime
// nested-argument promotion helper. Non-blank nested values win; blank nested
// strings do not.
func promoteMCPNestedArgsFromCallEnvelope(callArgs, toolArgs map[string]interface{}, inputSchema map[string]interface{}) map[string]interface{} {
	return agentruntime.PromoteMCPNestedArgsFromCallEnvelope(callArgs, toolArgs, inputSchema)
}

func (h *IMMessageHandler) preCheckMCPToolArgsForAgentLoop(args map[string]interface{}, iteration int) *toolExecutionResult {
	if h == nil {
		return nil
	}
	serverRef := strings.TrimSpace(nonEmptyStringFromAny(args["server_id"]))
	toolName := strings.TrimSpace(nonEmptyStringFromAny(args["tool_name"]))
	if serverRef == "" || toolName == "" {
		return nil
	}
	if isDisabledExternalCodingSessionTool(toolName) {
		return &toolExecutionResult{Text: disabledExternalCodingSessionToolText(toolName), ToolName: "call_mcp_tool", ToolKind: classifyAgentToolKind("call_mcp_tool"), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	toolArgs, parseErr := mcpToolArgumentsFromAny(args["arguments"])
	if parseErr != nil {
		result := mcpToolArgumentsShapeFailure(parseErr)
		return &result
	}
	resolvedID, isLocal, err := h.resolveMCPServerRef(serverRef)
	if err != nil {
		return nil
	}
	inputSchema := h.lookupMCPInputSchema(resolvedID, toolName, isLocal)
	toolArgs = promoteMCPNestedArgsFromCallEnvelope(args, toolArgs, inputSchema)
	if args != nil {
		args["arguments"] = toolArgs
	}
	if len(inputSchema) == 0 {
		return nil
	}
	validationErrs := mcputil.ValidateArgs(inputSchema, toolArgs)
	if len(validationErrs) == 0 {
		return nil
	}
	msg := mcpValidationErrorTextForAgentLoop(resolvedID, toolName, validationErrs)
	log.Printf("[agent-loop] MCP tool %s/%s validation issues: %s (iter=%d); returning error to LLM", resolvedID, toolName, summarizeMCPValidationErrors(validationErrs), iteration)
	return &toolExecutionResult{
		Text:        msg,
		ToolName:    "call_mcp_tool",
		ToolKind:    classifyAgentToolKind("call_mcp_tool"),
		Outcome:     toolOutcomeFailed,
		FailureKind: mcpValidationFailureKind(validationErrs),
	}
}

// mcpToolArgumentsFromAny delegates to the shared agentruntime MCP arguments
// normalizer.
func mcpToolArgumentsFromAny(raw interface{}) (map[string]interface{}, error) {
	return agentruntime.MCPToolArgumentsFromAny(raw)
}

func mcpValidationErrorTextForAgentLoop(resolvedID, toolName string, validationErrs []mcputil.ValidationError) string {
	msgs := make([]string, 0, len(validationErrs))
	missing := make([]string, 0, len(validationErrs))
	for _, ve := range validationErrs {
		if strings.TrimSpace(ve.Message) != "" {
			msgs = append(msgs, ve.Message)
		}
		if normalizeAgentViewValidationCodeKind(ve.Code).IsMissingRequired() && strings.TrimSpace(ve.Param) != "" {
			missing = append(missing, strings.TrimSpace(ve.Param))
		}
	}
	if len(msgs) == 0 {
		msgs = append(msgs, "MCP tool arguments failed schema validation")
	}
	stdErr := mcputil.NewStandardError(resolvedID, toolName, mcputil.ErrValidation, strings.Join(msgs, "; "))
	text := mcputil.FormatForLLM(nil, stdErr)
	if len(missing) > 0 {
		text += "\n\nMissing required MCP argument(s): " + strings.Join(missing, ", ") + ". Infer them from context, call a discovery/search tool first, or ask the user a focused question if they cannot be inferred. Keep this recoverable error inside the agent loop."
	}
	return text
}

func mcpValidationFailureKind(validationErrs []mcputil.ValidationError) toolFailureKind {
	for _, ve := range validationErrs {
		if normalizeAgentViewValidationCodeKind(ve.Code).IsMissingRequired() {
			return toolFailureMissingParameters
		}
	}
	return toolFailureValidation
}

func summarizeMCPValidationErrors(validationErrs []mcputil.ValidationError) string {
	if len(validationErrs) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(validationErrs))
	for _, ve := range validationErrs {
		code := strings.TrimSpace(ve.Code)
		if code == "" {
			code = "validation_error"
		}
		param := strings.TrimSpace(ve.Param)
		if param == "" {
			param = "<unknown>"
		}
		parts = append(parts, code+":"+param)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (h *IMMessageHandler) recordAdaptiveRetryToolFailure(adaptiveRetry *AdaptiveRetry, toolName string, execResult toolExecutionResult, attempt int) {
	if adaptiveRetry == nil || !execResult.IsFailure() {
		return
	}
	category := adaptiveRetryCategoryForToolFailure(execResult)
	decision := adaptiveRetry.Decide(toolName, category, attempt)
	context := adaptiveRetryToolFailureContext(execResult)
	if decision.ErrorContext == "" {
		decision.ErrorContext = context
	} else if context != "" {
		decision.ErrorContext += "; " + context
	}
	adaptiveRetry.RecordFailure(toolName, category, decision)
}

func adaptiveRetryCategoryForToolFailure(execResult toolExecutionResult) FailureCategory {
	switch execResult.FailureKind {
	case toolFailureArgumentParse, toolFailureMissingParameters, toolFailureValidation:
		return FailureArgs
	case toolFailureApprovalRequired, toolFailureFirewallRejected, toolFailurePolicyRejected:
		return FailurePermission
	case toolFailureUnknownTool, toolFailureTruncationBlocked:
		return FailureLogic
	}
	return classifyAdaptiveRetryFailure(fmt.Errorf("%s", execResult.Text))
}

func adaptiveRetryToolFailureContext(execResult toolExecutionResult) string {
	if execResult.FailureKind != toolFailureNone {
		return fmt.Sprintf("tool failure kind=%s outcome=%s: %s", execResult.FailureKind, execResult.Outcome.String(), truncateRunes(execResult.Text, 240))
	}
	return fmt.Sprintf("tool outcome=%s: %s", execResult.Outcome.String(), truncateRunes(execResult.Text, 240))
}

func summarizeToolArgsForLog(toolName string, args map[string]interface{}) string {
	if len(args) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	summary := map[string]interface{}{"keys": keys}
	switch strings.TrimSpace(toolName) {
	case "bash":
		command := strings.TrimSpace(nonEmptyStringFromAny(args["command"]))
		if command != "" {
			summary["command_len"] = len(command)
			if _, rejected := coretool.RejectRawSSHCommand(command); rejected {
				summary["command_class"] = "raw_ssh_rejected"
			} else {
				summary["command_class"] = localCommandClassForLog(command)
			}
		}
	case "call_mcp_tool":
		summary["server_id"] = nonEmptyStringFromAny(args["server_id"])
		summary["tool_name"] = nonEmptyStringFromAny(args["tool_name"])
	case "send_file", "send_to_im":
		if p := strings.TrimSpace(nonEmptyStringFromAny(args["path"])); p != "" {
			summary["path"] = filepath.Base(p)
		}
		if dest := strings.TrimSpace(nonEmptyStringFromAny(args["destination"])); dest != "" {
			summary["destination"] = dest
		}
		if v, ok := boolArgPresent(args, "forward_to_im"); ok {
			summary["forward_to_im"] = v
		}
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return "<unmarshalable>"
	}
	return string(data)
}

func localCommandClassForLog(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "empty"
	}
	first := strings.ToLower(strings.TrimSuffix(filepath.Base(fields[0]), ".exe"))
	switch first {
	case "ssh", "scp", "sftp":
		return "raw_ssh"
	case "bash", "sh", "zsh", "powershell", "pwsh", "cmd":
		return "shell"
	default:
		return "local"
	}
}
