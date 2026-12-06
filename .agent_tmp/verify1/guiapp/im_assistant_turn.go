package guiapp

import (
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

type agentLoopAssistantTurn struct {
	Content      string
	Reasoning    string
	Message      map[string]interface{}
	HistoryEntry agent.ConversationEntry
}

type agentLoopAssistantTurnCommitOptions struct {
	Context        *LoopContext
	Choice         llm.Choice
	Conversation   []interface{}
	History        []agent.ConversationEntry
	Recorder       *TrajectoryRecorder
	Iteration      int
	EffectiveMax   int
	StreamDone     bool
	ReportActivity func(int, int, string)
}

type agentLoopAssistantTurnCommitResult struct {
	Turn                 agentLoopAssistantTurn
	Conversation         []interface{}
	History              []agent.ConversationEntry
	AssistantMsgElapsed  time.Duration
	HistoryAppendElapsed time.Duration
}

type agentLoopPostLLMTurnOptions struct {
	Context                       *LoopContext
	Response                      *llm.Response
	UserID                        string
	Iteration                     int
	Platform                      string
	EffectiveMax                  int
	Conversation                  []interface{}
	History                       []agent.ConversationEntry
	Recorder                      *TrajectoryRecorder
	Phase                         *agentLoopPhase
	StreamDone                    bool
	ReportActivity                func(int, int, string)
	RecordSystemMessages          func(int, []interface{})
	AttachLLMTelemetry            func(*IMAgentResponse)
	AttachPendingVisibleArtifacts func(*IMAgentResponse)
}

type agentLoopPostLLMTurnResult struct {
	Choice                  llm.Choice
	MessageContent          string
	MessageReasoning        string
	AssistantMessage        map[string]interface{}
	Conversation            []interface{}
	History                 []agent.ConversationEntry
	AssistantMessageElapsed time.Duration
	HistoryAppendElapsed    time.Duration
	PostStreamChoiceElapsed time.Duration
	Response                *IMAgentResponse
	ContinueLoop            bool
}

func (h *IMMessageHandler) handleAgentLoopPostLLMTurn(opts agentLoopPostLLMTurnOptions) agentLoopPostLLMTurnResult {
	choiceStartedAt := time.Now()
	choice := opts.Response.Choices[0]
	choice.Message.ToolCalls = llm.NormalizeToolCallsForConversation(choice.Message.ToolCalls)
	// In workflow doc phases, when LLM calls write_file to produce the document,
	// let the tool call execute normally so the file is actually written to disk.
	// The document content will be captured in post-loop via WorkflowWrittenFiles
	// (which reads the written file from disk after execution). No need to extract
	// content here or modify ToolCalls/Content — doing so prevented write_file
	// execution and caused the code-output-to-chat bug.
	result := agentLoopPostLLMTurnResult{
		Choice:       choice,
		Conversation: opts.Conversation,
		History:      opts.History,
	}
	if opts.StreamDone {
		result.PostStreamChoiceElapsed = time.Since(choiceStartedAt)
	}

	assistantCommit := h.commitAgentLoopAssistantTurn(agentLoopAssistantTurnCommitOptions{
		Context:        opts.Context,
		Choice:         choice,
		Conversation:   opts.Conversation,
		History:        opts.History,
		Recorder:       opts.Recorder,
		Iteration:      opts.Iteration,
		EffectiveMax:   opts.EffectiveMax,
		StreamDone:     opts.StreamDone,
		ReportActivity: opts.ReportActivity,
	})
	assistantTurn := assistantCommit.Turn
	result.MessageContent = assistantTurn.Content
	result.MessageReasoning = assistantTurn.Reasoning
	result.AssistantMessage = assistantTurn.Message
	result.Conversation = assistantCommit.Conversation
	result.History = assistantCommit.History
	result.AssistantMessageElapsed = assistantCommit.AssistantMsgElapsed
	result.HistoryAppendElapsed = assistantCommit.HistoryAppendElapsed

	// Legacy coding gate removed — no post-assistant-turn gate processing.
	result.Choice = choice
	return result
}

func (h *IMMessageHandler) commitAgentLoopAssistantTurn(opts agentLoopAssistantTurnCommitOptions) agentLoopAssistantTurnCommitResult {
	assistantMsgStartedAt := time.Now()
	assistantTurn := h.buildAgentLoopAssistantTurn(opts.Context, opts.Choice)
	conversation := append(opts.Conversation, assistantTurn.Message)
	if opts.Recorder != nil {
		opts.Recorder.RecordEntry(TrajectoryEntry{
			Role:         "assistant",
			Content:      assistantTurn.Content,
			ToolCalls:    opts.Choice.Message.ToolCalls,
			Reasoning:    assistantTurn.Reasoning,
			FinishReason: assistantTurn.HistoryEntry.FinishReason,
			Iteration:    opts.Iteration + 1, // 1-based
		})
	}
	result := agentLoopAssistantTurnCommitResult{
		Turn:         assistantTurn,
		Conversation: conversation,
		History:      opts.History,
	}
	if opts.StreamDone {
		result.AssistantMsgElapsed = time.Since(assistantMsgStartedAt)
	}

	if opts.ReportActivity != nil && opts.Iteration%5 == 0 {
		opts.ReportActivity(opts.Iteration, opts.EffectiveMax, assistantTurn.Content)
	}

	historyAppendStartedAt := time.Now()
	result.History = append(result.History, assistantTurn.HistoryEntry)
	if opts.StreamDone {
		result.HistoryAppendElapsed = time.Since(historyAppendStartedAt)
	}
	return result
}

// finishAssistantAnswer parks a think block on the reasoning lane and copies
// a reasoning-channel answer into an empty reply. The scratchpad peeled out
// of the block is not that answer, even after a parser has already removed
// the tags and left the inside in reasoning.
func finishAssistantAnswer(content, reasoning, channel string, calls []llm.ToolCall, parked bool) (string, string) {
	reasoning = stripRolePrefixReasoningForDisplay(reasoning)
	channel = stripRolePrefixReasoningForDisplay(channel)
	if !parked && strings.TrimSpace(channel) == "" {
		channel = reasoning
	}
	if visible, tagReasoning := splitThinkingTagsForDisplay(content); tagReasoning != "" {
		parked = true
		content = visible
		reasoning = mergeSealedReasoning(reasoning, tagReasoning)
	}
	// A tool call owns this turn. The thought stays in 思考过程. Copying it
	// into content puts it in the chat bubble and in the next model request.
	// OpenCode free models also echo that thought in the content field.
	if len(calls) > 0 && strings.TrimSpace(content) == strings.TrimSpace(reasoning) {
		content = ""
	}
	content = promoteParkedAnswer(content, reasoning, channel, calls, parked)
	return content, reasoning
}

func (h *IMMessageHandler) buildAgentLoopAssistantTurn(ctx *LoopContext, choice llm.Choice) agentLoopAssistantTurn {
	msgContent, msgReasoning := finishAssistantAnswer(
		choice.Message.Content,
		choice.Message.ReasoningContent,
		choice.Message.ReasoningChannel,
		choice.Message.ToolCalls,
		choice.Message.ThinkParked,
	)

	beforeStripRP := msgContent
	msgContent = stripRolePrefixHallucination(msgContent)
	BrowserDiagCP6_PostProcess(beforeStripRP, msgContent)

	assistantMsg := map[string]interface{}{
		"role":    "assistant",
		"content": msgContent,
	}
	if h.traceService != nil && ctx.RunID != "" {
		h.appendTraceEvent(ctx, "assistant.response", "info", "Assistant response", truncateTraceText(msgContent, 220), "", "")
	}
	if msgReasoning != "" {
		assistantMsg["reasoning_content"] = msgReasoning
	} else {
		// DeepSeek V4+ thinking mode: when tools are present in the request,
		// reasoning_content must exist on all assistant messages.
		assistantMsg["reasoning_content"] = ""
	}
	if len(choice.Message.ToolCalls) > 0 {
		assistantMsg["tool_calls"] = choice.Message.ToolCalls
	}
	if sig := strings.TrimSpace(choice.Message.ThoughtSignature); sig != "" {
		assistantMsg["thought_signature"] = sig
	}

	hasToolCalls := len(choice.Message.ToolCalls) > 0
	historyEntry := agent.ConversationEntry{
		Role:             "assistant",
		Content:          msgContent,
		ReasoningContent: msgReasoning,
		ThoughtSignature: strings.TrimSpace(choice.Message.ThoughtSignature),
		FinishReason:     agent.ResolveAssistantFinishReason(choice.FinishReason, hasToolCalls),
	}
	if hasToolCalls {
		historyEntry.ToolCalls = choice.Message.ToolCalls
	}

	return agentLoopAssistantTurn{
		Content:      msgContent,
		Reasoning:    msgReasoning,
		Message:      assistantMsg,
		HistoryEntry: historyEntry,
	}
}
