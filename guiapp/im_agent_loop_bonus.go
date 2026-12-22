package guiapp

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/progress"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

type agentLoopBonusRoundOptions struct {
	Context                *LoopContext
	UserID                 string
	Config                 corelib.MaclawLLMConfig
	RequestContext         context.Context
	Conversation           []interface{}
	History                []agent.ConversationEntry
	Tools                  []map[string]interface{}
	HTTPClient             *http.Client
	EffectiveTokenLimit    int
	ToolsTokenBudget       int
	OnToken                llm.TokenCallback
	OnProgress             tool.ProgressCallback
	OnNewRound             NewRoundCallback
	StreamDoneCallback     func()
	FirstRequestMetrics    *llmFirstRequestMetrics
	StreamDone             bool
	Phase                  *agentLoopPhase
	MilestoneTracker       *progress.AgentProgressTracker
	Recorder               *TrajectoryRecorder
	InFlightLifecycle      *imInFlightLifecycle
	RecordToolCall         func(id, name, args string)
	RecordToolResult       func(id string, content interface{}, toolName, outcome string)
	AttachLLMTelemetry     func(*IMAgentResponse)
	AttachVisibleArtifacts func(*IMAgentResponse)
	// NoteUsage runs before the Turn chip is rendered so a bonus debit is
	// included in the same official credits total as the main rounds.
	NoteUsage    func(llmUsageSnapshot)
	SendProgress func(string)
	Debug        bool
}

type agentLoopBonusRoundResult struct {
	Response         *IMAgentResponse
	Conversation     []interface{}
	History          []agent.ConversationEntry
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	UsageElapsed     time.Duration
	UsageDone        bool
	ToolExecElapsed  time.Duration
}

func (h *IMMessageHandler) runActiveSessionBonusRound(opts agentLoopBonusRoundOptions) agentLoopBonusRoundResult {
	result := agentLoopBonusRoundResult{Conversation: opts.Conversation, History: opts.History}
	if opts.SendProgress != nil {
		opts.SendProgress("Reasoning rounds are exhausted, but coding sessions are still active. Checking status...")
	}

	conversation := opts.Conversation
	// Use the same summarizer as the main loop: bonus rounds run after the
	// iteration budget is exhausted, i.e. exactly when the conversation of a
	// long-running task is largest — silently dropping history here loses the
	// task context right before the final status check.
	conversation = trimConversation(conversation, opts.EffectiveTokenLimit, opts.ToolsTokenBudget, guardedCompactionSummarizer(opts.Config, opts.HTTPClient))
	if opts.OnNewRound != nil {
		opts.OnNewRound()
	}
	bonusMetrics := &llmStreamMetrics{}
	bonusResp, err := h.doLLMRequestStream(opts.RequestContext, opts.Config, llmEndpointCategoryMainStream, conversation, opts.Tools, opts.HTTPClient, opts.OnToken, bonusMetrics)
	opts.FirstRequestMetrics.AddStreamMetrics(bonusMetrics)
	if err == nil && opts.StreamDoneCallback != nil {
		opts.StreamDoneCallback()
	}
	if bonusResp != nil {
		usageStartedAt := time.Now()
		usage := h.recordLLMUsageSnapshot("bonus_round", opts.Config, bonusResp, conversation)
		if h.app != nil && usage.HasAny() {
			if taskPath := projectPathFromUserID(opts.UserID); taskPath != "" {
				h.app.AccumulateLLMTaskTokenUsageWithCache(taskPath, usage.Input, usage.Output, usage.CacheRead, usage.CacheWrite, 1)
			}
		}
		result.InputTokens = usage.Input
		result.OutputTokens = usage.Output
		result.CacheReadTokens = usage.CacheRead
		result.CacheWriteTokens = usage.CacheWrite
		if opts.NoteUsage != nil {
			opts.NoteUsage(usage)
		}
		if opts.StreamDone {
			result.UsageElapsed = time.Since(usageStartedAt)
			result.UsageDone = true
		}
	}
	if err == nil && bonusResp != nil && len(bonusResp.Choices) > 0 {
		conversation, result.History, result.ToolExecElapsed = h.applyBonusRoundChoice(conversation, result.History, bonusResp.Choices[0], opts)
	}

	result.Conversation = conversation
	h.saveConversationHistoryTimed(opts.UserID, result.History, &IMAgentResponse{})
	resp := &IMAgentResponse{Text: "Coding session is still running. Reply 'continue' to keep watching, or send another message to continue normally.", Deferred: true}
	opts.AttachLLMTelemetry(resp)
	opts.AttachVisibleArtifacts(resp)
	result.Response = resp
	return result
}

func (h *IMMessageHandler) applyBonusRoundChoice(conversation []interface{}, history []agent.ConversationEntry, choice llm.Choice, opts agentLoopBonusRoundOptions) ([]interface{}, []agent.ConversationEntry, time.Duration) {
	content, reasoning := finishAssistantAnswer(
		choice.Message.Content,
		choice.Message.ReasoningContent,
		choice.Message.ReasoningChannel,
		choice.Message.ToolCalls,
		choice.Message.ThinkParked,
	)
	assistantMsg := map[string]interface{}{"role": "assistant", "content": content}
	if reasoning != "" {
		assistantMsg["reasoning_content"] = reasoning
	} else {
		assistantMsg["reasoning_content"] = ""
	}
	if len(choice.Message.ToolCalls) > 0 {
		assistantMsg["tool_calls"] = choice.Message.ToolCalls
	}
	if sig := strings.TrimSpace(choice.Message.ThoughtSignature); sig != "" {
		assistantMsg["thought_signature"] = sig
	}
	conversation = append(conversation, assistantMsg)
	finishReason := agent.ResolveAssistantFinishReason(choice.FinishReason, len(choice.Message.ToolCalls) > 0)
	if opts.Recorder != nil {
		opts.Recorder.RecordEntry(TrajectoryEntry{
			Role:         "assistant",
			Content:      content,
			ToolCalls:    choice.Message.ToolCalls,
			Reasoning:    reasoning,
			FinishReason: finishReason,
		})
	}
	history = append(history, agent.ConversationEntry{
		Role:             "assistant",
		Content:          content,
		ReasoningContent: reasoning,
		ToolCalls:        choice.Message.ToolCalls,
		ThoughtSignature: strings.TrimSpace(choice.Message.ThoughtSignature),
		FinishReason:     finishReason,
	})

	var toolExecElapsed time.Duration
	for _, tc := range choice.Message.ToolCalls {
		if opts.Context != nil && opts.Context.IsCancelled() {
			if opts.Recorder != nil {
				opts.Recorder.CloseUnpairedToolCalls("cancelled")
			}
			break
		}
		tc.Function.Arguments = normalizeAgentLoopToolArgumentsJSON(tc.Function.Arguments)
		workflowAllowed, workflowReject := h.workflowAllowsBonusRoundToolCall(opts.UserID, opts.Context, tc)
		lang := h.imUILang()
		toolOnProgress := filteredToolProgressCallback(lang, tc.Function.Name, opts.OnProgress, opts.Debug)
		toolExecStartedAt := time.Now()
		if workflowAllowed {
			opts.MilestoneTracker.RecordToolCall(tc.Function.Name, tc.Function.Arguments, false)
			if opts.Debug && opts.SendProgress != nil {
				opts.SendProgress(userFacingToolProgressText(lang, tc.Function.Name))
			}
		}
		// Always record the call (including policy rejections) so trajectory pairs with tool_result.
		if opts.RecordToolCall != nil {
			opts.RecordToolCall(tc.ID, tc.Function.Name, tc.Function.Arguments)
		}
		execResult := workflowReject
		if workflowAllowed {
			execResult = h.executeBonusRoundToolWithConfig(tc, toolOnProgress, opts.Phase, opts.HTTPClient, opts.UserID, opts.Context, opts.Config)
		}
		toolResult := execResult.Text
		if workflowAllowed {
			opts.MilestoneTracker.RecordToolCall(tc.Function.Name, tc.Function.Arguments, true)
		}
		if IsAskUserResult(toolResult) {
			if resolved, ok := unattendedResolvedAsk(h.resolveUnattendedAsk(opts.UserID, toolResult)); ok {
				toolResult = resolved
			} else {
				toolResult = "ask_user is unavailable in background tasks; choose the next action directly."
			}
		}
		if agent.IsRecordAudioResult(toolResult) {
			if h != nil && h.unattendedTurn(opts.UserID) {
				toolResult = unattendedRecordAudioRejected
			} else {
				toolResult = "record_audio is unavailable in background tasks; choose the next action directly."
			}
		}
		if IsSubAgentContext(toolResult) {
			toolResult = ExtractSubAgentContext(toolResult)
		}
		if opts.StreamDone {
			toolExecElapsed += time.Since(toolExecStartedAt)
		}
		projectionOwnerID := h.workflowPolicyOwnerID(opts.UserID, opts.Context)
		proj, err := agent.ProjectToolResultWithContext(tc.Function.Name, projectionOwnerID, toolResult, opts.Config.EffectiveContextTokens())
		truncated := proj.Preview
		if err != nil && truncated == "" {
			truncated = truncateToolResultForToolWithSession(tc.Function.Name, projectionOwnerID, toolResult)
		}
		if opts.RecordToolResult != nil {
			opts.RecordToolResult(tc.ID, truncated, tc.Function.Name, execResult.Outcome.String())
		}
		conversation = append(conversation, map[string]interface{}{"role": "tool", "tool_call_id": tc.ID, "content": truncated})
		history = append(history, agent.ConversationEntry{
			Role:        "tool",
			Content:     truncated,
			ToolCallID:  tc.ID,
			ToolName:    tc.Function.Name,
			ToolOutcome: execResult.Outcome.String(),
		})
		opts.InFlightLifecycle.SetOnce()
	}
	return conversation, history, toolExecElapsed
}

func (h *IMMessageHandler) workflowAllowsBonusRoundToolCall(userID string, ctx *LoopContext, tc llm.ToolCall) (bool, toolExecutionResult) {
	policyUserID := h.workflowPolicyOwnerID(userID, ctx)
	if !h.isWorkflowToolAllowedForOwner(policyUserID, tc.Function.Name) {
		result := workflowPolicyToolRejectedText(tc.Function.Name)
		return false, toolExecutionResult{Text: result, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if allowed, reason := h.isWorkflowToolCallAllowedForOwner(policyUserID, tc.Function.Name, tc.Function.Arguments); !allowed {
		result := fmt.Sprintf("[system rejected] %s", reason)
		return false, toolExecutionResult{Text: result, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	return true, toolExecutionResult{}
}

func (h *IMMessageHandler) executeBonusRoundTool(tc llm.ToolCall, onProgress tool.ProgressCallback, phase *agentLoopPhase, httpClient *http.Client, userID string, ctx *LoopContext) toolExecutionResult {
	return h.executeBonusRoundToolWithConfig(tc, onProgress, phase, httpClient, userID, ctx, h.getMaclawLLMConfig())
}

// executeBonusRoundToolWithConfig keeps a bonus round bound to the routed
// configuration that produced it. In particular, an office document read must
// not silently shrink to the desktop primary model's context window.
func (h *IMMessageHandler) executeBonusRoundToolWithConfig(tc llm.ToolCall, onProgress tool.ProgressCallback, phase *agentLoopPhase, httpClient *http.Client, userID string, ctx *LoopContext, cfg corelib.MaclawLLMConfig) toolExecutionResult {
	policyUserID := h.workflowPolicyOwnerID(userID, ctx)
	if allowed, result := h.workflowAllowsBonusRoundToolCall(userID, ctx, tc); !allowed {
		return result
	}
	// Expert allow-list gate (execution layer), same as the main loop path.
	if text := h.expertToolExecutionRejection(userID, tc.Function.Name, tc.Function.Arguments); text != "" {
		log.Printf("[agent-loop] rejected bonus-round tool outside expert allow-list %q (user=%s)", tc.Function.Name, userID)
		return toolExecutionResult{Text: text, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if phase != nil && phase.TruncationBlockedTools[tc.Function.Name] {
		result := fmt.Sprintf("[system rejected] %s is temporarily blocked because its arguments were repeatedly truncated. Use another currently available tool path.", tc.Function.Name)
		return toolExecutionResult{Text: result, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailureTruncationBlocked}
	}
	if tool.IsCodingSessionTool(tc.Function.Name) {
		result := fmt.Sprintf("[system rejected] %s is disabled for the agent. Coding tasks must run through the internal CodingSubAgent, not external coding sessions.", tc.Function.Name)
		return toolExecutionResult{Text: result, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	if tc.Function.Name == "delegate_task" {
		loopCtx := ctx
		if loopCtx == nil && httpClient != nil {
			loopCtx = &LoopContext{HTTPClient: httpClient}
		}
		if result, handled := h.executeCodingWorkflowDelegateTask(agentLoopToolExecutionOptions{
			Context:    loopCtx,
			UserID:     userID,
			ToolCall:   tc,
			OnProgress: onProgress,
		}); handled {
			return result
		}
	}
	// In bonus round (still agent loop context), intercept missing/invalid parameter
	// errors before executeToolDetailed to prevent AgentView panel from popping up.
	if errResult := h.preCheckToolArgsForAgentLoop(tc.Function.Name, tc.Function.Arguments, -1); errResult != nil {
		return *errResult
	}
	if msg := computerUseTerminalToolRefusal(ctx, userID, tc.Function.Name); msg != "" {
		return toolExecutionResult{Text: msg, ToolName: tc.Function.Name, ToolKind: classifyAgentToolKind(tc.Function.Name), Outcome: toolOutcomeFailed, FailureKind: toolFailurePolicyRejected}
	}
	execCtx := context.Background()
	if ctx != nil {
		var cancel context.CancelFunc
		execCtx, cancel = ctx.Context()
		defer cancel()
	}
	var result toolExecutionResult
	callWithComputerUseOwner(computerUseOwnerFromLoop(ctx, userID), func() {
		result = h.executeToolDetailedWithRuntimeContextAndContextTokens(withMailboxOwner(withTrustedAuditPrincipal(execCtx, userID), userID), policyUserID, loopContextHasExplicitRuntimeOwner(ctx), runtimePlatformFromLoopContext(ctx), cfg.EffectiveContextTokens(), tc.Function.Name, tc.Function.Arguments, "", onProgress)
	})
	return result
}
