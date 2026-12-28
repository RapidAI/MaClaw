package guiapp

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

var (
	startupAutoResumeDelay      = 1500 * time.Millisecond
	startupAutoResumeReqSeq     atomic.Uint64
	startupAutoResumeDispatchFn func(a *App, handler *IMMessageHandler, msg IMUserMessage)
)

type startupAutoResumeResult struct {
	GoalsResumed     int
	ChatTasksResumed int
	NormalResumed    int
}

func startupAutoResumeDisabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("MACLAW_DISABLE_AUTO_RESUME")))
	return v == "1" || v == "true" || v == "yes"
}

// scheduleStartupAutoResume runs once per GUI launch after React is ready.
// It waits briefly for startup configuration and interaction infrastructure
// to settle, then automatically continues interrupted tasks across goals,
// background chat tasks, and eligible foreground task sessions.
func (a *App) scheduleStartupAutoResume() {
	if a == nil || startupAutoResumeDisabled() {
		return
	}
	if !a.startupAutoResumeStarted.CompareAndSwap(false, true) {
		return
	}
	go func() {
		if startupAutoResumeDelay > 0 {
			time.Sleep(startupAutoResumeDelay)
		}
		if a.startupSuperseded.Load() {
			log.Printf("[auto-resume] skipped: startup superseded")
			return
		}
		if !a.waitStartupConfigReady() {
			log.Printf("[auto-resume] skipped: startup config not ready")
			return
		}
		if a.startupSuperseded.Load() {
			log.Printf("[auto-resume] skipped: startup superseded after config wait")
			return
		}
		res := a.runStartupAutoResume()
		if res.GoalsResumed > 0 || res.ChatTasksResumed > 0 || res.NormalResumed > 0 {
			log.Printf("[auto-resume] complete goals=%d chat_tasks=%d normal_tasks=%d",
				res.GoalsResumed, res.ChatTasksResumed, res.NormalResumed)
		}
	}()
}

// runStartupAutoResume resumes interrupted tasks from the previous run:
//   - active persisted goals (GoalContinuationEngine restart candidates)
//   - background chat tasks that were queued or running without a question
//   - safe interrupted foreground tasks (UnfinishedTaskSlot)
//
// Unsafe cases stay paused/reviewable:
//   - unreviewed external delivery slots / external_uncertain side effects
//   - coding-runtime slots requiring a read-only recovery probe
//   - slots explicitly marked requires_review
//   - sessions waiting on a pending ask_user or chat task question
//   - remote coding sessions whose SSH engine is currently down
//   - sessions that already have a live turn running
func (a *App) runStartupAutoResume() startupAutoResumeResult {
	if a == nil || startupAutoResumeDisabled() {
		return startupAutoResumeResult{}
	}
	var res startupAutoResumeResult
	res.GoalsResumed = a.resumeAllRestartedGoals()
	res.ChatTasksResumed = a.resumeInterruptedChatTasks()
	res.NormalResumed = a.resumeInterruptedNormalTasks()
	return res
}

func (a *App) resumeAllRestartedGoals() int {
	if a == nil || a.goalContinuation == nil {
		return 0
	}
	if a.goalContinuation.continuationHandler() == nil {
		return 0
	}
	pairs := a.goalContinuation.restartCandidatePairs()
	resumed := 0
	for _, pair := range pairs {
		userID, goalID := pair[0], pair[1]
		if !a.goalContinuation.takeRestartCandidate(userID, goalID) {
			continue
		}
		if a.goalContinuation.store != nil {
			g := a.goalContinuation.store.Get(userID)
			if g == nil || g.GoalID != goalID || !g.ShouldContinue() {
				continue
			}
		}
		if a.goalContinuation.resumePersistedGoal(userID, goalID) {
			resumed++
		}
	}
	return resumed
}

func (a *App) autoResumeIMHandler() *IMMessageHandler {
	if a == nil {
		return nil
	}
	if client := a.hubClient(); client != nil {
		if handler := client.ensureIMHandler(); handler != nil {
			return handler
		}
	}
	return a.imHandler
}

func (a *App) resumeInterruptedChatTasks() int {
	handler := a.autoResumeIMHandler()
	if handler == nil {
		return 0
	}
	reg := handler.ensureChatTasks()
	if reg == nil {
		return 0
	}
	return reg.AutoResumeInterrupted()
}

func slotRequiresManualReview(slot *agent.UnfinishedTaskSlot) bool {
	if slot == nil {
		return false
	}
	if unreviewedExternalDeliverySlot(slot) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(slot.SideEffectState), "external_uncertain") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(slot.RecoveryMode), "requires_review") {
		return true
	}
	if strings.TrimSpace(slot.RuntimeTaskID) != "" {
		return true
	}
	return false
}

func isAutoResumableUnfinishedSlot(slot *agent.UnfinishedTaskSlot) bool {
	if slot == nil || strings.TrimSpace(slot.SlotID) == "" {
		return false
	}
	if slot.Status != agent.UnfinishedTaskSlotStatusInterrupted {
		return false
	}
	if !slot.Source.IsAppExit() && !slot.Source.IsInFlightRecovery() {
		return false
	}
	if strings.TrimSpace(slot.LastTask) == "" && strings.TrimSpace(slot.ResumePrompt) == "" {
		return false
	}
	if slotRequiresManualReview(slot) {
		return false
	}
	// Background chat tasks own <sessionKey>:task:<id> memory keys and are
	// resumed by chatTaskRegistry.AutoResumeInterrupted instead of foreground.
	if isChatTaskMemoryOwner(slot.UserID) {
		return false
	}
	return true
}

func (a *App) hasContinuableGoalForOwner(owner string) bool {
	if a == nil || a.goalContinuation == nil || a.goalContinuation.store == nil {
		return false
	}
	// Check slash-normalized twin IDs as well (e.g., Windows F:/proj vs F:\proj).
	ids := goalBarCandidateIDs(owner)
	if len(ids) == 0 {
		ids = []string{owner}
	}
	for _, id := range ids {
		if g := a.goalContinuation.store.Get(id); g != nil && g.ShouldContinue() {
			return true
		}
	}
	return false
}

func (a *App) resumeInterruptedNormalTasks() int {
	if a == nil {
		return 0
	}
	mem := a.ensureConversationMemory()
	if mem == nil {
		return 0
	}
	handler := a.autoResumeIMHandler()
	if handler == nil {
		return 0
	}
	// File guide-owned slots onto the real project task owner first.
	adoptForeignRecoverySlots(mem)

	slots := mem.UnfinishedSlots()
	if len(slots) == 0 {
		return 0
	}
	// Never jump over an unreviewed external delivery, requires_review, or
	// coding-runtime probe slot sitting on the same owner to resume an older slot.
	blockedOwners := make(map[string]struct{})
	for _, slot := range slots {
		if slot == nil || slot.Status != agent.UnfinishedTaskSlotStatusInterrupted {
			continue
		}
		if slotRequiresManualReview(slot) {
			owner := strings.TrimSpace(slot.UserID)
			if owner == "" {
				owner = desktopUserID
			}
			blockedOwners[owner] = struct{}{}
		}
	}
	// Sort newest-first by CreatedAt (UpdatedAt can be refreshed by retarget/adopt)
	// so each owner picks its most recent interrupted task.
	sort.Slice(slots, func(i, j int) bool {
		ti := slots[i].CreatedAt
		if ti.IsZero() {
			ti = slots[i].UpdatedAt
		}
		tj := slots[j].CreatedAt
		if tj.IsZero() {
			tj = slots[j].UpdatedAt
		}
		if ti.Equal(tj) {
			if slots[i].UserID == slots[j].UserID {
				return slots[i].SlotID > slots[j].SlotID
			}
			return slots[i].UserID < slots[j].UserID
		}
		return ti.After(tj)
	})

	seenOwners := make(map[string]struct{}, len(slots))
	resumed := 0
	for _, slot := range slots {
		if !isAutoResumableUnfinishedSlot(slot) {
			continue
		}
		owner := strings.TrimSpace(slot.UserID)
		if owner == "" {
			owner = desktopUserID
		}
		if _, blocked := blockedOwners[owner]; blocked {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=owner_requires_review", owner, slot.SlotID)
			continue
		}
		if _, already := seenOwners[owner]; already {
			continue
		}
		// Never fight a live turn, an already-bound resume slot, or an active goal.
		if active := mem.ActiveUnfinishedSlot(owner); active != nil && active.Status == agent.UnfinishedTaskSlotStatusResumed {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=slot_already_resumed", owner, slot.SlotID)
			continue
		}
		if handler.ownerTurnBlocksContinuation(owner) {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=live_turn", owner, slot.SlotID)
			continue
		}
		if a.hasContinuableGoalForOwner(owner) {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=active_goal", owner, slot.SlotID)
			continue
		}
		if handler.freshPendingAskUserAny(owner) {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=pending_ask_user", owner, slot.SlotID)
			continue
		}
		if _, blocked := handler.unarmedRemoteCodingDesktopTurn(owner); blocked {
			log.Printf("[auto-resume] skip normal task user=%s slot=%s reason=remote_ssh_down", owner, slot.SlotID)
			continue
		}
		if !mem.BindUnfinishedSlot(owner, slot.SlotID) {
			continue
		}
		seenOwners[owner] = struct{}{}

		prompt := buildAutoResumePrompt(slot)
		display := buildAutoResumeDisplayText(slot, a.GetCurrentLanguage())
		requestID := fmt.Sprintf("auto-resume-%s-%d", slot.SlotID, startupAutoResumeReqSeq.Add(1))
		msg := IMUserMessage{
			RequestID:    requestID,
			UserID:       owner,
			Platform:     "desktop",
			Text:         prompt,
			ResumeSlotID: slot.SlotID,
		}
		log.Printf("[auto-resume] resuming interrupted normal task user=%s slot=%s task=%q",
			owner, slot.SlotID, truncateRunes(slot.LastTask, 80))
		if startupAutoResumeDispatchFn != nil {
			startupAutoResumeDispatchFn(a, handler, msg)
		} else {
			a.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", AIAssistantStreamEvent{
				RequestID:   requestID,
				Text:        prompt,
				SessionKey:  owner,
				DisplayText: display,
			})
			go a.runAutoResumedForegroundTask(handler, msg)
		}
		resumed++
	}
	return resumed
}

func buildAutoResumePrompt(slot *agent.UnfinishedTaskSlot) string {
	if slot == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("The previous MaClaw GUI session was closed or disconnected while this task was still in progress. ")
	b.WriteString("Resume from the saved conversation and progress and continue the original task automatically. ")
	b.WriteString("Do not restart from scratch and do not repeat already-completed side effects.\n")
	if task := strings.TrimSpace(slot.LastTask); task != "" {
		b.WriteString("Original task: ")
		b.WriteString(task)
		b.WriteByte('\n')
	}
	if summary := strings.TrimSpace(slot.Summary); summary != "" {
		b.WriteString("Saved progress: ")
		b.WriteString(summary)
		b.WriteByte('\n')
	}
	if rp := strings.TrimSpace(slot.ResumePrompt); rp != "" {
		b.WriteString("Resume note: ")
		b.WriteString(rp)
	}
	return strings.TrimSpace(b.String())
}

func buildAutoResumeDisplayText(slot *agent.UnfinishedTaskSlot, lang string) string {
	task := ""
	if slot != nil {
		task = strings.TrimSpace(slot.LastTask)
	}
	if task == "" {
		return pickUI(lang,
			"Detected an interrupted task from the previous session. Resuming automatically…",
			"检测到上次异常中断的任务，正在自动继续…",
			"偵測到上次異常中斷的任務，正在自動繼續…",
		)
	}
	short := truncateRunes(task, 80)
	return pickUI(lang,
		"Detected an interrupted task from the previous session. Resuming automatically: "+short,
		"检测到上次异常中断的任务，正在自动继续："+short,
		"偵測到上次異常中斷的任務，正在自動繼續："+short,
	)
}

func (a *App) runAutoResumedForegroundTask(handler *IMMessageHandler, msg IMUserMessage) {
	if a == nil || handler == nil {
		return
	}
	finalResponseAttempted := false
	emitFinalResponse := func(resp *IMAgentResponse) {
		if finalResponseAttempted {
			return
		}
		finalResponseAttempted = true
		if resp == nil {
			resp = &IMAgentResponse{}
		}
		resp.SessionKey = msg.UserID
		a.emitAIAssistantResponse(msg.RequestID, resp)
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[auto-resume] foreground request %s panicked: %v", msg.RequestID, r)
			emitFinalResponse(&IMAgentResponse{Error: fmt.Sprintf("Auto-resume failed: %v", r)})
			return
		}
		if !finalResponseAttempted {
			emitFinalResponse(&IMAgentResponse{Error: "Auto-resume ended without a final response."})
		}
	}()
	emitEvent := func(name, value string) {
		a.emitAIAssistantStreamEvent(name, AIAssistantStreamEvent{
			RequestID:  msg.RequestID,
			Text:       value,
			SessionKey: msg.UserID,
		})
	}
	onProgress := func(progressText string) {
		if progressText == imHeartbeatMsg || isVisibleAIAssistantProgressText(progressText) {
			emitEvent("ai-assistant-progress", progressText)
		}
	}
	streamDeltaNormalizer := &aiAssistantStreamDeltaNormalizer{}
	onToken := func(delta string) {
		delta = streamDeltaNormalizer.Normalize(delta)
		if delta == "" {
			return
		}
		emitEvent("ai-assistant-token", delta)
	}
	onNewRound := func() {
		streamDeltaNormalizer.Reset()
		emitEvent("ai-assistant-new-round", "")
	}
	onStreamDone := func() {
		emitEvent("ai-assistant-stream-done", "")
	}
	resp := handler.HandleIMMessageWithProgressAndStream(msg, onProgress, onToken, onNewRound, onStreamDone)
	emitFinalResponse(resp)
}
