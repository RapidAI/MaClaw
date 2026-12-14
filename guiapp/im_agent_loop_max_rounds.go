package guiapp

import (
	"fmt"
	"log"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

type agentLoopMaxRoundsExitOptions struct {
	UserID                 string
	UserText               string
	History                []agent.ConversationEntry
	Phase                  agentLoopPhase
	FinalIteration         int
	TotalToolCallsInLoop   int
	EffectiveMax           int
	ConfigMax              int
	LoopMaxOverride        int
	ChatFinalizeGrace      int
	ConversationStartedAt  time.Time
	AttachLLMTelemetry     func(*IMAgentResponse)
	AttachVisibleArtifacts func(*IMAgentResponse)
}

func (h *IMMessageHandler) maxRoundsAgentLoopExit(ctx *LoopContext, opts agentLoopMaxRoundsExitOptions) *IMAgentResponse {
	if summary := computerUseFinishedReply(ctx, opts.UserID, ""); summary != "" {
		id := ""
		if ctx != nil {
			id = ctx.ID
		}
		log.Printf("[AgentLoop] computer use finished loop=%s iteration=%d", id, opts.FinalIteration)
		resp := &IMAgentResponse{Text: summary}
		if opts.AttachLLMTelemetry != nil {
			opts.AttachLLMTelemetry(resp)
		}
		if opts.AttachVisibleArtifacts != nil {
			opts.AttachVisibleArtifacts(resp)
		}
		h.saveConversationHistoryTimed(opts.UserID, opts.History, resp)
		return resp
	}
	if text, errText, terminal := computerUseTerminalFailure(ctx, opts.UserID, opts.UserText); terminal {
		resp := &IMAgentResponse{Text: text, Error: errText}
		if opts.AttachLLMTelemetry != nil {
			opts.AttachLLMTelemetry(resp)
		}
		if opts.AttachVisibleArtifacts != nil {
			opts.AttachVisibleArtifacts(resp)
		}
		retireTerminalComputerUseAttempt(ctx, opts.UserID)
		h.saveConversationHistoryTimed(opts.UserID, opts.History, resp)
		return resp
	}
	log.Printf("[AgentLoop] MAX ROUNDS EXHAUSTED loop=%s iteration=%d effectiveMax=%d configMax=%d loopOverride=%d grace=%d kind=%d user=%q task=%q elapsed=%s",
		ctx.ID, opts.FinalIteration, opts.EffectiveMax, opts.ConfigMax, opts.LoopMaxOverride, opts.ChatFinalizeGrace, ctx.Kind, opts.UserID, safeTaskForLog(opts.UserText, 80), time.Since(opts.ConversationStartedAt))
	// In-place refills already happened inside the loop. Another session wave
	// would be a new loop and would redo finished steps.
	h.createMaxRoundsUnfinishedSlot(opts.UserID, opts.History)
	resp := &IMAgentResponse{Text: sessionRoundManualContinueText}
	opts.AttachLLMTelemetry(resp)
	opts.AttachVisibleArtifacts(resp)
	history := h.injectNudgeMessages(opts.History, opts.FinalIteration, opts.TotalToolCallsInLoop, opts.Phase, opts.UserText)
	h.saveConversationHistoryTimed(opts.UserID, history, resp)
	return resp
}

func (h *IMMessageHandler) createMaxRoundsUnfinishedSlot(userID string, history []agent.ConversationEntry) {
	originalTask := extractOriginalUserTask(history)
	if originalTask == "" {
		return
	}
	projectPath := h.effectiveWorkingDirForUser(userID)
	owner := unfinishedSlotOwnerForGuide(userID, projectPath)
	slotID := fmt.Sprintf("maxround-%d", time.Now().UnixMilli())
	h.memory.UpsertUnfinishedSlot(owner, &agent.UnfinishedTaskSlot{
		SlotID:       slotID,
		UserID:       owner,
		ProjectPath:  projectPath,
		Status:       agent.UnfinishedTaskSlotStatusMaxRoundsReached,
		LastTask:     originalTask,
		Summary:      extractProgressSummary(history),
		ResumePrompt: "The user sent 'continue' to resume this task. Continue from completed work in the conversation history and avoid repeating completed steps.\n",
		Source:       agent.UnfinishedTaskSlotSourceMaxRounds,
	})
	log.Printf("[MaxRounds] created unfinished slot %s for user %s, task=%q", slotID, owner, truncateRunes(originalTask, 80))
}
