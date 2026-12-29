package guiapp

import (
	"log"
	"net/http"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

type imMessagePreflightResult struct {
	HTTPClient                 *http.Client
	EntriesBeforeClear         []agent.ConversationEntry
	UnfinishedSlot             *agent.UnfinishedTaskSlot
	Decision                   explicitTaskSlotDecision
	FreshTask                  bool
	ConfirmedResume            bool
	ConfirmedWorkflowAgentLoop bool
	SkipWorkflowRouting        bool // User already made a decision at the confirmation gate; do not re-route through workflow-v2.
	ClearUIAfterContextSwitch  bool
	Response                   *IMAgentResponse
	Handled                    bool
}

func (h *IMMessageHandler) prepareIMMessagePreflight(msg *IMUserMessage, trimmed *string) imMessagePreflightResult {
	result := imMessagePreflightResult{HTTPClient: h.client}
	if msg != nil && msg.IsBackground {
		result.HTTPClient = h.taskClient
	}
	if msg == nil || trimmed == nil {
		return result
	}
	if h.confirmationStore != nil {
		h.confirmationStore.clearExpired(time.Now())
	}

	// A scheduled trigger is autonomous and has no one to answer a recovery
	// card. Retire whatever an app exit or a hard kill left for that owner
	// before this turn reads the slot below; otherwise the first pre-tool
	// checkpoint is refused and every later trigger repeats
	// recovery_checkpoint_failed.
	h.retireScheduledOwnerRecoveryState(msg.UserID)

	result.EntriesBeforeClear = sanitizeVEGroupExecutorHistory(msg.UserID, h.memory.Load(msg.UserID))
	result.UnfinishedSlot = h.memory.GetUnfinishedSlot(msg.UserID)

	// Background/teammate turns on an interactive owner cannot answer a pending
	// recovery card and do not retire it. Fail fast before spending an LLM call
	// that would otherwise crash on the first pre-tool checkpoint with
	// ErrInFlightCheckpointRunConflict.
	if msg.IsBackground && result.UnfinishedSlot != nil && unfinishedSlotNeedsDecision(result.UnfinishedSlot) && !isScheduledTaskConversationOwner(msg.UserID) {
		log.Printf("[InFlightTask] skipped background turn due to pending recovery slot user=%q slot=%q", msg.UserID, result.UnfinishedSlot.SlotID)
		result.Handled = true
		result.Response = &IMAgentResponse{
			Text: "当前会话存在未决的恢复任务，后台消息已暂缓自动执行；请先确认恢复或放弃前序任务。",
		}
		return result
	}

	if !msg.IsBackground {
		h.extractSessionStartMemoryAsync(msg.UserID, result.EntriesBeforeClear)
	}

	// NOTE: In-flight marker recovery is intentionally NOT done here.
	// It runs after the owner turn window is held, inside
	// enterIMMessageSerializationBoundary. loopCtx can already be nil while
	// the previous loop's cleanup is still flushing the marker. Recovery has
	// to wait until that window is held, so it sees the marker the finished
	// loop actually left.

	result.Decision = resolveExplicitTaskSlotDecision(*msg, result.UnfinishedSlot)
	// A frozen mailbox draft is already approved by this click. The execution
	// confirmation classifier must not spend a model call on the same word.
	if h.freshMailboxDraftID(msg.UserID, *trimmed, result.EntriesBeforeClear) == "" {
		if pendingResult := h.handlePendingExecutionConfirmation(msg, trimmed); pendingResult.Handled {
			result.Handled = true
			result.Response = pendingResult.Response
			return result
		} else if pendingResult.ConfirmedResume {
			result.ConfirmedResume = true
			result.SkipWorkflowRouting = true
			result.ConfirmedWorkflowAgentLoop = pendingResult.WorkflowAgentLoop
		} else if pendingResult.SkipWorkflowOnce || pendingResult.ReprocessAsFreshTask {
			// User cancelled or revised a workflow confirmation — the modified msg.Text
			// should not be re-routed through workflow matching (it would re-trigger the
			// same workflow confirmation panel in an infinite loop).
			result.SkipWorkflowRouting = true
		}
	}

	if h.app != nil && h.getSessionStarter() == nil {
		h.ensureInteractionInfra()
	}
	if resp, handled, setsFreshTask := h.handleRecoverableSessionDecision(&result.Decision, msg.Lang); handled {
		if setsFreshTask {
			result.FreshTask = true
		}
		result.Handled = true
		result.Response = resp
		return result
	}

	if !h.isMaclawLLMConfigured() && h.freshMailboxDraftID(msg.UserID, *trimmed, result.EntriesBeforeClear) == "" {
		result.Handled = true
		result.Response = &IMAgentResponse{
			Error: "MaClaw LLM is not configured, so the request cannot be processed. Configure LLM in the MaClaw client settings.",
		}
	}
	return result
}
