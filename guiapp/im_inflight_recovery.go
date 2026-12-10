package guiapp

import (
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func applyImplicitInFlightRecoveryDecision(msg IMUserMessage, trimmed string, slot *agent.UnfinishedTaskSlot, decision explicitTaskSlotDecision) explicitTaskSlotDecision {
	// Recovery is a semantic task-association decision. Do not decide it from
	// a phrase such as "continue", or decide a fresh task from the absence of
	// that phrase: either rule is vulnerable to wording changes and can bind
	// interrupted side-effect evidence to the wrong request. Explicit UI
	// commands remain authoritative; all ordinary messages reach the trusted
	// task-context classifier in applyUnifiedTaskContextDecision.
	_ = msg
	_ = trimmed
	_ = slot
	return decision
}

// previousLoopReturned reports that no live loop still owns the checkpoint.
// Cancel only asks the loop to stop. The marker stays with that run until
// it has exited. A nil context means nothing is published.
func previousLoopReturned(msg IMUserMessage, currentLoopCtx *LoopContext) bool {
	if msg.IsBackground {
		return false
	}
	if currentLoopCtx == nil {
		return true
	}
	return currentLoopCtx.IsDone()
}

func shouldRecoverInFlightMarker(msg IMUserMessage, unfinishedSlot *agent.UnfinishedTaskSlot, currentLoopCtx *LoopContext) bool {
	return unfinishedSlot == nil && previousLoopReturned(msg, currentLoopCtx)
}

// recoverAfterPreviousLoop runs once the previous loop has returned.
// No slot means the marker is a crash: consume it into one. A slot that
// already exists is that interruption record when it belongs to this
// session. The marker beside it is only the returned run's checkpoint lock,
// and leaving it makes the next turn's first tool checkpoint fail before
// any tool runs. A slot for another task does not hide this crash. An
// unreviewed external send stays, so a different run still cannot replay it.
func (h *IMMessageHandler) recoverAfterPreviousLoop(msg IMUserMessage, slot *agent.UnfinishedTaskSlot, entries []agent.ConversationEntry, loopCtx *LoopContext) *agent.UnfinishedTaskSlot {
	if h == nil || !previousLoopReturned(msg, loopCtx) {
		return slot
	}
	if slot == nil {
		if recovered := h.recoverInterruptedTaskSlot(msg.UserID, entries); recovered != nil {
			return recovered
		}
		return nil
	}
	// A slot for another task does not record this crash. Leave the marker so
	// it can still be promoted once that slot is no longer the visible one.
	if recoveredSlotMatchesSession(msg.UserID, slot, h.effectiveWorkingDirForUser(msg.UserID)) {
		h.retireReturnedRunMarker(msg.UserID)
	}
	return slot
}

// recoverInFlightAfterPreviousLoop settles a mailbox review whose result is
// already known before it touches the checkpoint lock. The review slot is
// not this crash. Clearing the lock first, then dropping the slot, leaves
// neither record.
func (h *IMMessageHandler) recoverInFlightAfterPreviousLoop(msg IMUserMessage, slot *agent.UnfinishedTaskSlot, entries []agent.ConversationEntry, loopCtx *LoopContext) *agent.UnfinishedTaskSlot {
	if h == nil {
		return slot
	}
	slot = h.releaseSettledMailboxReviewSlot(msg.UserID, slot, entries)
	return h.recoverAfterPreviousLoop(msg, slot, entries, loopCtx)
}

func (h *IMMessageHandler) retireReturnedRunMarker(userID string) {
	if h == nil || h.memory == nil {
		return
	}
	runID, err := h.memory.ReleaseHiddenNonSendLock(userID)
	if err != nil {
		log.Printf("[InFlightRecovery] retired returned run marker flush failed user=%s err=%v", userID, err)
		return
	}
	if runID != "" {
		log.Printf("[InFlightRecovery] retired returned run marker user=%s run=%s", userID, runID)
	}
}

func isInFlightRecoverySlot(slot *agent.UnfinishedTaskSlot) bool {
	if slot == nil {
		return false
	}
	return slot.Source.IsInFlightRecovery()
}

// applyAppExitAutoResumeDecision binds an app-exit unfinished slot without
// asking. A graceful-exit snapshot (Source=app_exit) only exists because the
// app was closed mid-task; when the user opens that restored (or task-list)
// tab and sends a message, the open itself is the resume intent — showing a
// "continue previous task?" banner would be redundant, and treating the
// message as a new task would wipe the saved context the user expects to
// continue from. Explicit slot actions and background turns are untouched; a
// genuinely new topic is still handled downstream by the unified task-context
// classifier.
func applyAppExitAutoResumeDecision(msg IMUserMessage, trimmed string, slot *agent.UnfinishedTaskSlot, decision explicitTaskSlotDecision) explicitTaskSlotDecision {
	if slot == nil || !slot.Source.IsAppExit() || !unfinishedSlotNeedsDecision(slot) || msg.IsBackground || repoMaintHostTurn(trimmed, msg.Platform) {
		return decision
	}
	if decision.ResumeSlotID != "" || decision.StartNewTask || decision.DismissSlotID != "" || isSlotActionCommand(trimmed) {
		return decision
	}
	if strings.TrimSpace(trimmed) == "" {
		return decision
	}
	decision.ResumeSlotID = slot.SlotID
	return decision
}

func (h *IMMessageHandler) clearInFlightTaskMarker(userID string) {
	if h == nil || h.memory == nil {
		return
	}
	h.detachProjectTabTranscript(userID)
	h.memory.ClearInFlightTask(userID)
	_ = h.memory.FlushUser(userID)
}

// retireScheduledOwnerRecoveryState retires recovery state for an autonomous
// scheduled-task owner before a fresh trigger runs. A scheduled trigger is a
// new instruction with no user turn behind it: nobody can accept or dismiss a
// resume card. Both an app-exit snapshot and a hard-killed in-flight marker
// make the run's first pre-tool checkpoint fail with
// ErrInFlightCheckpointRunConflict, and the core loop then stops every trigger
// with recovery_checkpoint_failed ("Unable to safely persist tool progress;
// automatic execution stopped.") before the first tool can run — forever,
// because the pending slot never gets answered. Conversation history is left
// intact; only the recovery affordance nobody can answer is dropped.
//
// This is scoped to scheduled owners. Interactive sessions keep their slot so
// the person still gets the resume/dismiss choice.
func (h *IMMessageHandler) retireScheduledOwnerRecoveryState(userID string) {
	if h == nil || h.memory == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || !isScheduledTaskConversationOwner(userID) {
		return
	}
	pending := 0
	for _, slot := range h.memory.UnfinishedSlots() {
		if slot != nil && strings.TrimSpace(slot.UserID) == userID && unfinishedSlotNeedsDecision(slot) {
			pending++
		}
	}
	// Marker first: a hard kill can leave one beside the visible slot. The
	// queued recovery slots are cleared by the empty slot ID.
	h.memory.ClearInFlightTask(userID)
	h.memory.DismissUnfinishedSlot(userID, "")
	if pending > 0 {
		log.Printf("[InFlightTask] retired autonomous recovery state user=%q slots=%d", userID, pending)
	}
	if err := h.memory.FlushUser(userID); err != nil {
		log.Printf("[InFlightTask] retire autonomous recovery state flush failed user=%q err=%v", userID, err)
	}
}
