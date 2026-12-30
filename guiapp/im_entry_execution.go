package guiapp

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/i18n"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// imEarlyProgressText is the first local progress nudge after gates, so the UI
// shows feedback before history load / profile classify / system prompt.
const imEarlyProgressText = "收到，正在处理"

type preparedIMEntryExecutionOptions struct {
	Message                   IMUserMessage
	Trimmed                   string
	ProvidedLoopContext       *LoopContext
	HTTPClient                *http.Client
	FreshTask                 bool
	Decision                  explicitTaskSlotDecision
	UnfinishedSlot            *agent.UnfinishedTaskSlot
	WorkflowAgentLoop         bool
	WorkflowDocPhase          bool
	WorkflowPhaseID           string
	PhasePrompt               string // Synchronously passed from runWorkflowV2Phase
	SkipNeedsConfirmGate      bool
	AskUserContext            string
	ResumeWorkingState        *agent.WorkingState
	PendingUserReplyContext   string
	CapabilityGapContext      string
	ClearUIAfterContextSwitch bool
	ConfirmedResume           bool
	OnProgress                tool.ProgressCallback
	OnToken                   llm.TokenCallback
	OnNewRound                NewRoundCallback
	OnStreamDone              StreamDoneCallback
	// queuedGoalTurnHold points at the inbound park flag. It stays false
	// until schedulePostLoopSideEffects runs.
	queuedGoalTurnHold *bool
}

// applyDerivedWorkflowPhase is the document-confirmation fact for this turn.
// A route that already named a phase keeps that decision. The confirmation
// gate names no phase and only turns the agent loop on. The active phase's
// NeedsConfirm is then the document, in every language. An execution phase
// that already carried its id stays an execution phase.
func applyDerivedWorkflowPhase(routedDoc bool, routedPhaseID, activePhaseID string, activeNeedsConfirm bool) (bool, string) {
	routedPhaseID = strings.TrimSpace(routedPhaseID)
	if routedPhaseID != "" {
		return routedDoc, routedPhaseID
	}
	activePhaseID = strings.TrimSpace(activePhaseID)
	if activePhaseID == "" {
		return routedDoc, ""
	}
	return activeNeedsConfirm, activePhaseID
}

func (h *IMMessageHandler) executePreparedIMEntry(opts preparedIMEntryExecutionOptions) *IMAgentResponse {
	msg := opts.Message
	execStart := time.Now()
	requestID := imRequestID(msg)

	if resp, handled := h.handleBackgroundIMRoute(msg, opts.ProvidedLoopContext, opts.HTTPClient, opts.OnProgress); handled {
		return resp
	}
	if resp := h.rejectCancelledTaskTurn(msg); resp != nil {
		// This turn never reaches post-loop. A fenced user stop pauses here,
		// so the bar does not stay on "running" with the clock still going.
		// The reply is ordinary text. Settlement has to see the stop itself,
		// or the resumed slot becomes a finished task after the grace period.
		h.finishCancelledGoalTurn(msg.UserID, resp, nil)
		h.abandonResumedUnfinishedSlot(msg.UserID, nil)
		return resp
	}
	// Dedicated local/remote coding is already an armed workbench. Do not
	// open the legacy confirmation card, unfinished-slot recover prompt, or
	// chat [Status] milestone — those belong to the shared IM loop.
	// Re-arm before this check: /clear drops pending + sticky Kind, and the
	// project-index lookaside can miss on a cold start.
	if !opts.WorkflowDocPhase {
		h.ensurePureCodingArmedForIncomingMessage(msg.UserID)
	}
	codingWorkbench := h.isPureCodingWorkbenchSession(msg.UserID)
	// V2 workflow: skip execution confirmation gate — V2 has its own three-phase
	// document review mechanism. The confirmation panel is a legacy artifact.
	if !opts.WorkflowAgentLoop && !codingWorkbench {
		if resp, handled := h.handleExecutionConfirmationGate(opts.FreshTask, msg, opts.Trimmed, opts.HTTPClient); handled {
			return resp
		}
	}
	if !codingWorkbench {
		if resp, handled := h.maybeReturnUnfinishedSlotHint(msg, opts.Trimmed, opts.FreshTask, opts.Decision, opts.UnfinishedSlot); handled {
			return resp
		}
		// A slot already marked resumed is still unreviewed when the last
		// tool was an external send. Read that record before classification
		// can merge the turn into another delivery plan.
		if !opts.FreshTask && h.memory != nil && !turnIsTeammateWake(msg, opts.Trimmed) {
			if active := h.memory.ActiveUnfinishedSlot(msg.UserID); unreviewedExternalDeliverySlot(active) {
				if turnContinuesTheUnreviewedSend(opts.Trimmed, active) {
					return h.returnExternalDeliveryReview(msg, active)
				}
				h.dropUnreviewedSendSlot(msg.UserID, active)
			}
		}
		// Resolve a closed file-destination utterance before the classifier
		// can rewrite it into document generation or legacy im_message.
		if resp, handled := refuseUnpublishedFileDestination(msg); handled {
			return resp
		}
	}
	gatesDone := time.Since(execStart)

	// Immediate UI feedback before history/prompt preparation. These are safe
	// execution milestones, not model chain-of-thought.
	if opts.OnProgress != nil && !codingWorkbench {
		opts.OnProgress(imThinkingStatus(h.imUILang(), i18n.MsgProgressAck))
	}

	// Load conversation history in parallel with loop-context + profile classify.
	// History is pure memory/disk; classify does not depend on history contents.
	// Always drain historyCh before return so the loader goroutine cannot leak.
	// A companion turn is the exception. Its history and its save generation
	// are one snapshot, taken before this goroutine. The load used to finish
	// first, and the generation was captured later. A sync in between
	// installed the sharer's chat, and the turn then saved the old chat
	// under the new generation.
	var snapEntries []agent.ConversationEntry
	var snapGen uint64
	snapOK := false
	if h.app != nil && fileCompanionToolsDisabled(msg.UserID) {
		snapEntries, snapGen, snapOK = h.app.fileCompanionSnapshotChat(msg.UserID)
	}
	type historyLoadResult struct {
		entries []agent.ConversationEntry
		elapsed time.Duration
	}
	historyCh := make(chan historyLoadResult, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[executePreparedIMEntry] history load panic: %v", r)
				historyCh <- historyLoadResult{}
			}
		}()
		start := time.Now()
		var entries []agent.ConversationEntry
		if snapOK {
			entries = fileCompanionStripNoteExcerptHistory(msg.UserID, snapEntries)
		} else if h != nil && h.memory != nil {
			entries = h.memory.Load(msg.UserID)
			entries = fileCompanionStripNoteExcerptHistory(msg.UserID, entries)
		}
		historyCh <- historyLoadResult{entries: entries, elapsed: time.Since(start)}
	}()
	// Join history after the parallel branch; use a named drain so any early
	// return path after this point cannot leave the goroutine blocked on send.
	// (Channel is buffered size 1 so send never blocks; receive is for ordering.)
	drainHistory := func() (entries []agent.ConversationEntry, elapsed time.Duration) {
		hist := <-historyCh
		return hist.entries, hist.elapsed
	}

	loopCtxStart := time.Now()
	loopCtx := h.prepareIMLoopContext(
		opts.ProvidedLoopContext,
		msg,
		opts.HTTPClient,
		opts.SkipNeedsConfirmGate,
		opts.AskUserContext != "" || opts.PendingUserReplyContext != "",
	)
	// A reused loop must not keep the previous message's park flag. This
	// turn's flag is set only when post-loop scheduling actually runs.
	loopCtx.queuedGoalTurnHold = opts.queuedGoalTurnHold
	// Copied on every inbound message. A reused loop must not keep a previous
	// wizard opt-out, and the semantic planner reads this field rather than
	// the workflow router (a cold message never enters that router).
	loopCtx.NoWorkflowInterception = msg.NoWorkflowInterception
	if loopCtx.ChatTaskID == "" && h.chatTurnMayDispatch(msg, opts.WorkflowAgentLoop, codingWorkbench) {
		loopCtx.OfferChatTaskDispatch = true
		// A call count is not an iteration ceiling. Dead-loop stops still apply.
		// Captured before this turn publishes itself as the session loop, so
		// the loop is not counted as work that was already running.
		loopCtx.WorkLiveAtStart = h.sessionWorkLive(msg.UserID)
	}
	if snapOK {
		h.beginInFlightTurnAtGen(msg.UserID, msg.Text, loopCtx, snapGen)
	} else {
		h.beginInFlightTurn(msg.UserID, msg.Text, loopCtx)
	}
	defer h.endInFlightTurn(msg.UserID, loopCtx)
	// A cancelled loop still stops. The user-stop fence does not: an explicit
	// goal continue already admitted this host turn, and the fence remains for
	// the next ordinary message. A goal-bar pause that landed before this
	// loop existed stops only this generation.
	barStopped := h.takeGoalBarStop(msg.UserID, loopCtx)
	if loopCtx.IsCancelled() || barStopped || (h.hasCancelledTaskBoundary(msg.UserID) && !h.goalContinuationAdmittedPastStop(msg)) {
		hist, _ := drainHistory()
		if resp := h.preLoopCancelResponse(msg, loopCtx, hist, msg.Text); resp != nil {
			h.finishCancelledGoalTurn(msg.UserID, resp, loopCtx)
			// This return is before abortIfCancelled exists. The slot was
			// already bound, and the pause has to stay recoverable.
			h.settleResumedUnfinishedSlot(msg.UserID, loopCtx, resp)
			return resp
		}
	}
	turnGeneration := loopCtx.SemanticTurnGeneration()
	turnCtx, cleanupTurnCtx, turnCurrent := loopCtx.SemanticTurnContext(turnGeneration)
	defer cleanupTurnCtx()
	if !turnCurrent {
		hist, _ := drainHistory()
		if resp := h.preLoopCancelResponse(msg, loopCtx, hist, msg.Text); resp != nil {
			h.finishCancelledGoalTurn(msg.UserID, resp, loopCtx)
			h.settleResumedUnfinishedSlot(msg.UserID, loopCtx, resp)
			return resp
		}
		// A newer turn now owns this session. Leave its resume slot for that
		// turn to settle.
		return &IMAgentResponse{Error: "semantic_turn_replaced", ResponseSource: "ingress_replacement"}
	}
	bindLoopResumeWorkingState(loopCtx, opts.ResumeWorkingState, opts.AskUserContext)
	loopCtx.WorkflowAgentLoop = opts.WorkflowAgentLoop
	loopCtx.WorkflowDocPhase = opts.WorkflowDocPhase
	loopCtx.WorkflowPhaseID = opts.WorkflowPhaseID
	// When WorkflowAgentLoop is set via the confirmation gate path
	// (ConfirmedWorkflowAgentLoop), the DocPhase/PhaseID/type fields may not
	// be propagated through the routing result. Derive from V2 state.
	if loopCtx.WorkflowAgentLoop {
		if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
			if state := wf.machine.GetActive(msg.UserID); state != nil {
				if loopCtx.WorkflowID == "" {
					loopCtx.WorkflowID = state.ID
				}
				if loopCtx.WorkflowType == "" {
					loopCtx.WorkflowType = strings.TrimSpace(state.Type)
				}
				if phase := state.ActivePhase(); phase != nil {
					doc, phaseID := applyDerivedWorkflowPhase(loopCtx.WorkflowDocPhase, loopCtx.WorkflowPhaseID, phase.ID, phase.NeedsConfirm)
					loopCtx.WorkflowDocPhase = doc
					if phaseID != "" {
						loopCtx.WorkflowPhaseID = phaseID
					}
					if loopCtx.WorkflowPhaseKind == "" && phase.Kind != "" {
						loopCtx.WorkflowPhaseKind = string(phase.Kind)
					}
				}
			}
		}
	}
	// Consume, the remote guard, and the goal bar read the options. The
	// confirmation gate left those flags empty; the phase derived above is
	// the one this turn is actually in.
	opts.WorkflowDocPhase = loopCtx.WorkflowDocPhase
	if strings.TrimSpace(opts.WorkflowPhaseID) == "" {
		opts.WorkflowPhaseID = loopCtx.WorkflowPhaseID
	}
	agentLoopUserText := h.agentLoopUserTextForWorkflow(msg, opts.WorkflowAgentLoop)

	// Dedicated local/remote coding workbench is CodingSubAgent /
	// RemoteCodingSubAgent. Consume it before UIC and
	// semanticCallSurfaceForSharedTurn — that catalog is only for the
	// shared IM loop. Drain history on this return so the loader cannot leak.
	var history []agent.ConversationEntry
	var historyElapsed time.Duration
	historyDrained := false
	abortIfCancelled := func() *IMAgentResponse {
		resp := h.preLoopCancelResponse(msg, loopCtx, history, agentLoopUserText)
		if resp != nil {
			// Coding workbench and the other pre-loop returns skip post-loop.
			// The user stop still has to pause the goal, or the clock keeps running.
			// The resume slot was already bound. Leaving it resumed made the
			// task list call the pause a finished task once the grace elapsed.
			h.finishCancelledGoalTurn(msg.UserID, resp, loopCtx)
			h.settleResumedUnfinishedSlot(msg.UserID, loopCtx, resp)
		}
		return resp
	}
	// Dedicated local/remote coding does not wait for WorkflowAgentLoop.
	// SkipWorkflowRouting or a missing marker used to skip this consume,
	// then UIC HostRejected a real coding-tab follow-up. Re-arm once more
	// here so a race after entry-context cannot fall into the shared loop.
	if !opts.WorkflowDocPhase && codingWorkbench && !h.hasPendingTemplateSubAgentExecution(msg.UserID) {
		h.ensurePureCodingArmedForIncomingMessage(msg.UserID)
	}
	if !opts.WorkflowDocPhase && h.hasPendingTemplateSubAgentExecution(msg.UserID) {
		if execResp, handled := h.consumePendingTemplateSubAgentExecution(msg, agentLoopUserText, loopCtx, requestID, opts.OnProgress, opts.OnToken, opts.FreshTask); handled {
			history, historyElapsed = drainHistory()
			historyDrained = true
			// Already consumed (and re-armed). Do not fall through to UIC /
			// semanticCallSurfaceForSharedTurn — that can HostReject or run
			// the SubAgent a second time.
			if execResp == nil {
				log.Printf("[coding-env] dedicated coding consume returned nil; skipping semantic routing user=%s request_id=%s", msg.UserID, requestID)
				execResp = &IMAgentResponse{}
			} else {
				log.Printf("[coding-env] dedicated coding workbench skipped semantic routing user=%s request_id=%s", msg.UserID, requestID)
			}
			loopCtx.SkipWorkflowDocCapture = true
			imPerfLog("im_pre_loop", execStart, requestID, msg.UserID, "gates", gatesDone, "history_load", historyElapsed, "loop_ctx", time.Since(loopCtxStart), "system_prompt", 0, "history_len", len(history), "prompt_len", 0, "exec_layer", "coding_subagent", "exec_task", "coding")
			if resp := abortIfCancelled(); resp != nil {
				return resp
			}
			return h.finalizeIMAgentLoopResponse(msg, loopCtx, execResp, true, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume)
		}
	}
	if !historyDrained {
		history, historyElapsed = drainHistory()
	}
	// A workbench session that missed consume (retry, workflow, unarmed race)
	// must not pay UIC / semanticCallSurfaceForSharedTurn. That catalog
	// HostRejects coding follow-ups. Workflow execution still runs below.
	if !codingWorkbench {
		isPendingAnswerTurn := opts.AskUserContext != "" || opts.PendingUserReplyContext != ""
		classifyMsg := classificationMessage(msg.UserID, msg.Text, history)
		executionProfile, semanticIntent := h.classifyIMExecutionProfileAndSemanticContext(turnCtx, msg, opts.WorkflowAgentLoop, isPendingAnswerTurn, classifyMsg.RecentHistory)
		if err := semanticRoutingRequestErr(turnCtx); err != nil || !loopCtx.SemanticTurnCurrent(turnGeneration) {
			if resp := abortIfCancelled(); resp != nil {
				return resp
			}
			return &IMAgentResponse{Error: "semantic_turn_replaced", ResponseSource: "ingress_replacement"}
		}
		if semanticIntent != nil && !intent.ClassificationIsModelDiscovery(*semanticIntent) {
			if replayed, ok := h.applySessionGovernedContinuation(msg.UserID, msg.Platform, sessionGovernedDestination(loopCtx), opts.WorkflowAgentLoop, *semanticIntent, msg.Text, msg.Attachments); ok {
				copied := replayed
				semanticIntent = &copied
				executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
			} else {
				residue, residueOpen, factsOnly := h.loadDesktopTurnResidue(msg, opts.WorkflowAgentLoop, msg.Attachments)
				// A spent mutating wave stays open so a later revision can renew.
				// A different sentence must not be merged back onto it:
				// the merge rewrites the label, then the zero ceiling
				// closes every tool (production 2026-09-27).
				releasedSpentWave := false
				planClosed := residue.PlanClosed
				if planClosed {
					if loopCtx != nil {
						loopCtx.semanticPriorPlanClosed = true
					}
					residue.PlanClosed = false
					if key, scoped := semanticResidueSessionKey(msg); scoped {
						h.storeSemanticSessionResidue(key, residue)
					}
				}
				shellConsent := semanticConsentShellClassification(*semanticIntent, history, planClosed)
				consentLeaves := shellConsent != nil && semanticResidueWaveSpent(residue)
				if key, scoped := semanticResidueSessionKey(msg); scoped && residueOpen && semanticIntent != nil && (semanticSpentWaveRelease(*semanticIntent, residue, msg.Text) || consentLeaves) {
					h.completeSpentSemanticSessionResidue(key, residue)
					residueOpen = false
					releasedSpentWave = true
					log.Printf("[semantic-routing] spent session wave released user=%q", msg.UserID)
				}
				if consentLeaves {
					semanticIntent = shellConsent
					executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
					log.Printf("[semantic-routing] spent-wave consent plans shell user=%q", msg.UserID)
				} else if releasedSpentWave && semanticReleasedRequestPlansShell(*semanticIntent, msg.Text, history) {
					semanticIntent = semanticShellClassification("spent-wave release plans shell")
					executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
					log.Printf("[semantic-routing] spent-wave release plans shell user=%q", msg.UserID)
				}
				bareIntent := *semanticIntent
				mergedBare := false
				var bareActionHint *intent.ClassificationResult
				if hint, ok := semanticBareL2ActionHint(bareIntent); ok {
					bareActionHint = &hint
				}
				if !releasedSpentWave && (semanticClassificationNeedsTaskContext(semanticIntent) || pendingAnswerPrefersTaskMerge(semanticIntent, isPendingAnswerTurn)) {
					// The bare message classified nowhere actionable, this turn
					// answers a pending question with a weak standalone verdict,
					// or a short follow-up still belongs to the open desktop task.
					// An answer takes its meaning from the question — a 16-rune
					// reply ("1. 布娃 2。可爱风 3。没有") has no reliable intent of
					// its own (production 2026-08-27: bare tree verdict coding@0.80
					// routed the PPT continuation onto the coding surface and the
					// task died there). Retry once with the recent user task intent
					// merged in; only a confident bare verdict overrides.
					taskSummary := ""
					if residueOpen || factsOnly {
						taskSummary = residue.Summary
					}
					if merged, ok := h.classifyWithTaskContextMerge(turnCtx, msg, history, recentHistoryTexts(history, 6), taskSummary); ok && semanticMergeDropsBareActionHint(bareActionHint, merged) {
						log.Printf("[semantic-routing] task-context merge rejected: merged=%s drops this turn's L2 action %s(%.2f) user=%q", merged.Primary, bareActionHint.Primary, bareActionHint.Confidence, msg.UserID)
					} else if ok {
						copied := merged
						semanticIntent = &copied
						mergedBare = true
						executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
					}
				}
				if residueOpen && semanticBareActionHintOverridesResidue(bareActionHint, residue) {
					log.Printf("[semantic-routing] session residue skipped: this turn's L2 action %s(%.2f) differs from the open obligation user=%q", bareActionHint.Primary, bareActionHint.Confidence, msg.UserID)
				} else if residueOpen {
					// The bare sentence is delivery of a document this task
					// already produced. Unclear or pending-answer merge must
					// not inherit document_generate: that replans search and
					// a new PDF, and the open-turn ceiling renews both.
					if restored, ok := semanticOpenResidueDelivery(bareIntent, residue); ok {
						semanticIntent = &restored
						executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
						log.Printf("[semantic-routing] session residue delivery user=%q primary=%s", msg.UserID, restored.Primary)
					} else {
						relation := decideSemanticResidueRelation(*semanticIntent, msg.Text, residue)
						if mergedBare {
							relation = decideSemanticResidueRelationWithBare(*semanticIntent, &bareIntent, msg.Text, residue)
						}
						rewritten, applied := semanticClassificationWithAuthorizedResidue(*semanticIntent, residue.Needs, relation, residue.IntentPrimary)
						planned := *semanticIntent
						if applied {
							planned = rewritten
						}
						// planned may already be a shell or file write taken from
						// the open needs. Restore reads the sentence from before
						// that rewrite, so a companion cannot hide the stored task.
						sentence := *semanticIntent
						if restored, ok := semanticRestoreResidueIntentPrimary(&sentence, residue, relation); ok {
							planned = restored
							applied = true
							log.Printf("[semantic-routing] session residue restored primary=%s user=%q relation=%s", restored.Primary, msg.UserID, relation)
						}
						if relation == semanticResidueContinue || relation == semanticResidueUnclear {
							loopCtx.semanticResidueRemaining = semanticResidueRemainingForOpenTurn(residue, planned)
							// planned still carries the open task's search label.
							// Judge reuse from the sentence, not that inherited label.
							loopCtx.semanticResidueLookupFacts = residue.LookupFacts && semanticStoredLookupFactsApply(msg.Text, planned, &bareIntent)
						}
						if applied {
							semanticIntent = &planned
							executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
							log.Printf("[semantic-routing] session residue %s user=%q primary=%s", relation, msg.UserID, planned.Primary)
						}
					}
				} else if factsOnly && semanticStoredLookupFactsApply(msg.Text, *semanticIntent, &bareIntent) {
					loopCtx.semanticResidueLookupFacts = true
				}
				// Final verdict still unknown / non-capability: admit this
				// turn's own L2 action leader into the plan instead of a
				// tool-less (or residue-only) surface.
				if bareActionHint != nil && !imSemanticIntentIsManaged(*semanticIntent) {
					copied := *bareActionHint
					semanticIntent = &copied
					executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
					log.Printf("[semantic-routing] L2 action hint admitted user=%q primary=%s conf=%.2f", msg.UserID, copied.Primary, copied.Confidence)
				}
			}
		}
		// A discovery mark is the tool-routing decision. Sentence rewrites
		// must not replace it with knowledge, mail, shell, or a document plan.
		if semanticIntent != nil && !intent.ClassificationIsModelDiscovery(*semanticIntent) {
			if rewritten := semanticExplicitKnowledgeWrite(semanticIntent, msg.Text); rewritten != nil {
				semanticIntent = rewritten
				executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
				log.Printf("[semantic-routing] explicit knowledge-write request user=%q", msg.UserID)
			}
			if rewritten := semanticGovernedEffectPlanningRewrite(semanticIntent, msg.Text); rewritten != nil {
				semanticIntent = rewritten
				executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
				logGovernedEffectPlanning(msg.UserID, rewritten.Reason)
			}
			semanticIntent = projectStoredTurnIntent(msg.UserID, msg.Text, msg.NoWorkflowInterception, semanticIntent)
			if rewritten := semanticExplicitSkillPlanningRewrite(semanticIntent, msg.Text); rewritten != nil {
				semanticIntent = rewritten
				executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
				log.Printf("[semantic-routing] explicit skill invocation planning user=%q primary=%s", msg.UserID, rewritten.Primary)
			}
			// After residue and the other late rewrites, and before lookup
			// continuation can narrow the profile. History covers 「真读内容」
			// when the classifier never merges the earlier DWG sentence.
			if rewritten := semanticFetchedDocumentReadPlanning(semanticIntent, msg.Text, history); rewritten != nil {
				semanticIntent = rewritten
				executionProfile = executionProfileFromSemanticIntent(semanticIntent, h.executionContractForRegisteredToolName)
				log.Printf("[semantic-routing] fetched document read user=%q", msg.UserID)
			}
		}
		loopCtx.Runtime.Execution = h.continuationKeepsParentExecution(executionProfile, msg.UserID, msg.Text, semanticIntent)
		markAnswerOnlySocialTurn(loopCtx, loopCtx.Runtime.Execution, msg.Text)
		if resumed, profile, ok := commitApprovalResumePlan(opts.AskUserContext); ok {
			// The card answer is the approval, not a new delivery sentence.
			// Planning it again rejects the turn when the published file is
			// not a fresh producer in this plan.
			copied := resumed
			semanticIntent = &copied
			loopCtx.Runtime.Execution = profile
			log.Printf("[semantic-routing] commit approval resumes paused call user=%q", msg.UserID)
		}
		loopCtx.Runtime.ClassificationMessage = classifyMsg
		bindLoopSemanticIntent(loopCtx, semanticIntent)
	}
	if resp := abortIfCancelled(); resp != nil {
		return resp
	}
	applyStagedImageUnderstandRuntime(loopCtx, msg.Text, msg.Attachments)
	applyChatTaskWorkerExecutionProfile(loopCtx)
	loopCtxElapsed := time.Since(loopCtxStart)
	if opts.OnProgress != nil && !codingWorkbench {
		lang := h.imUILang()
		switch {
		case loopCtx.Runtime.Execution.IsDirect():
			opts.OnProgress(imThinkingStatus(lang, i18n.MsgStatusDirectMatched))
		case loopCtx.Runtime.Execution.IsLight():
			opts.OnProgress(imThinkingStatus(lang, i18n.MsgStatusFastPath))
		default:
			opts.OnProgress(imThinkingStatus(lang, i18n.MsgStatusFullPath))
		}
	}

	if !codingWorkbench {
		if resp, handled := h.tryDirectExecutionProfile(msg, loopCtx, history); handled {
			if abort := abortIfCancelled(); abort != nil {
				return abort
			}
			imPerfLog("im_pre_loop", execStart, requestID, msg.UserID, "gates", gatesDone, "history_load", historyElapsed, "loop_ctx", loopCtxElapsed, "system_prompt", 0, "history_len", len(history), "prompt_len", 0, "exec_layer", loopCtx.Runtime.Execution.Layer, "exec_task", loopCtx.Runtime.Execution.TaskType)
			// Direct execution never reaches post-loop. A finished answer has
			// to drop the resume slot now, or the row stays 已中断 until the
			// grace period ends.
			h.settleResumedUnfinishedSlot(msg.UserID, loopCtx, resp)
			return resp
		}
	}

	// Pure remote coding has no desktop execution environment. Refuse before
	// the desktop system prompt is built: that prompt stamps this process as
	// "current system" and lists remembered SSH hosts. Workflow turns still
	// build that prompt because the builder is what consumes the stashed
	// phase prompt, then their execution phase speaks SSH itself. The local
	// SubAgent orchestrator does not: it would implement the task here.
	unarmedRemote := false
	if !opts.WorkflowDocPhase {
		if _, blocked := h.unarmedRemoteCodingDesktopTurn(msg.UserID); blocked {
			if !opts.WorkflowAgentLoop {
				if resp, blocked := h.finishUnarmedRemoteCodingTurn(msg, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume); blocked {
					// Reconnect text is not a finished task. Leaving the slot
					// resumed made the row 已完成 once the grace elapsed.
					h.abandonResumedUnfinishedSlot(msg.UserID, loopCtx)
					return resp
				}
			} else {
				unarmedRemote = true
			}
		}
	}

	promptStart := time.Now()
	if opts.OnProgress != nil && !codingWorkbench {
		opts.OnProgress(imThinkingStatus(h.imUILang(), i18n.MsgStatusPrepareModel))
	}
	systemPrompt := h.buildIMEntrySystemPrompt(msg, history, loopCtx, opts.WorkflowAgentLoop, opts.PhasePrompt, opts.AskUserContext, opts.PendingUserReplyContext, opts.CapabilityGapContext)
	// A share discussion answer is published to all readers. The host's chat
	// task dispatch and worker guidance must not be able to join it.
	shareDiscussion := fileCompanionShareDiscussionUserID(msg.UserID)
	if !shareDiscussion && loopCtx != nil && loopCtx.OfferChatTaskDispatch {
		systemPrompt += h.chatTaskDispatchGuidance(msg.UserID)
		if note := desktopMessageHelperOwnsNote(loopCtx); note != "" {
			systemPrompt += note
		}
	}
	if !shareDiscussion && loopCtx != nil && strings.TrimSpace(loopCtx.ChatTaskID) != "" {
		if loopCtx.ComputerHelper {
			systemPrompt += chatTaskHelperReportGuidance()
		} else {
			systemPrompt += chatTaskWorkerGuidance()
		}
	}
	promptElapsed := time.Since(promptStart)

	if !shareDiscussion && !unarmedRemote && (!codingWorkbench || opts.WorkflowAgentLoop) {
		if resp, updatedHistory, handled := h.routeSubAgentExecution(msg, opts.HTTPClient, loopCtx, history, opts.OnProgress, opts.OnToken, stoppedGoalUserTurn{DocPhase: opts.WorkflowDocPhase, FreshTask: opts.FreshTask}); handled {
			if updatedHistory != nil {
				history = updatedHistory
			}
			if abort := abortIfCancelled(); abort != nil {
				return abort
			}
			// The runner already re-armed a stopped goal. This return is the
			// end of that turn, so the next goal turn has to be queued here.
			// The report is the orchestrator's, not a workflow phase document.
			loopCtx.SkipWorkflowDocCapture = true
			return h.finalizeIMAgentLoopResponse(msg, loopCtx, resp, opts.WorkflowAgentLoop, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume)
		} else {
			history = updatedHistory
		}
	}

	totalPreLoop := time.Since(execStart)
	if totalPreLoop > 500*time.Millisecond {
		log.Printf("[executePreparedIMEntry] slow pre-loop: gates=%v history_load=%v system_prompt=%v loop_ctx=%v total=%v user=%s",
			gatesDone, historyElapsed, promptElapsed, loopCtxElapsed, totalPreLoop, msg.UserID)
	}
	imPerfLog("im_pre_loop", execStart, requestID, msg.UserID, "gates", gatesDone, "history_load", historyElapsed, "loop_ctx", loopCtxElapsed, "system_prompt", promptElapsed, "history_len", len(history), "prompt_len", len(systemPrompt), "exec_layer", loopCtx.Runtime.Execution.Layer, "exec_task", loopCtx.Runtime.Execution.TaskType)

	if resp := abortIfCancelled(); resp != nil {
		return resp
	}

	// V2 SubAgent execution: check the dedicated marker (not stashedPhasePrompt)
	// which gets consumed by system prompt builder via LoadAndDelete).
	if opts.WorkflowAgentLoop && !opts.WorkflowDocPhase {
		if execResp, handled := h.consumePendingTemplateSubAgentExecution(msg, agentLoopUserText, loopCtx, requestID, opts.OnProgress, opts.OnToken, opts.FreshTask); handled {
			if execResp != nil {
				loopCtx.SkipWorkflowDocCapture = true
				if abort := abortIfCancelled(); abort != nil {
					return abort
				}
				return h.finalizeIMAgentLoopResponse(msg, loopCtx, execResp, opts.WorkflowAgentLoop, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume)
			}
			log.Printf("[workflow-v2] template SubAgent execution returned nil, falling back to workflow execution")
		}
		if _, pending := h.pendingV2SubAgentExecution.Load(msg.UserID); pending {
			// Workflow SubAgent (implementation phase with parsed tasks).
			// Always invoke the handler: a queued 重试失败 / 继续 with no
			// active phase must return its own message, not fall into the
			// shared agent loop (nil panic / HostReject).
			log.Printf("[workflow-v2] SubAgent execution triggered in agent loop context, user=%s request_id=%s", msg.UserID, requestID)
			var state *v2.WorkflowState
			if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
				state = wf.machine.GetActive(msg.UserID)
			}
			// Release before dropping the pending engine. The unarmed check
			// reads that flag; a dead SSH session then stays on its stop
			// instead of being rewritten while this handler still answers.
			h.releaseStoppedGoalForUserContinue(msg, stoppedGoalUserTurn{FreshTask: opts.FreshTask})
			if _, still := h.pendingV2SubAgentExecution.LoadAndDelete(msg.UserID); still {
				execResp := h.handleWorkflowV2ExecutionPhaseWithProgress(msg.UserID, state, opts.OnProgress, opts.OnToken, loopCtx)
				if execResp != nil {
					if abort := abortIfCancelled(); abort != nil {
						return abort
					}
					return h.finalizeIMAgentLoopResponse(msg, loopCtx, execResp, opts.WorkflowAgentLoop, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume)
				}
				log.Printf("[workflow-v2] SubAgent execution returned nil, falling back to agent loop")
			}
		}
	}

	// Workflow execution already had its chance above. An unarmed remote
	// workbench still must not enter the desktop agent loop.
	if !opts.WorkflowDocPhase {
		if resp, blocked := h.finishUnarmedRemoteCodingTurn(msg, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume); blocked {
			h.abandonResumedUnfinishedSlot(msg.UserID, loopCtx)
			return resp
		}
	}

	// A paused or failed goal stays on the bar across a restart. When this
	// turn is the coding workbench or a workflow implementation, that work
	// is already chosen, so the bar leaves the stop before the loop. A
	// shared chat reply is not that work, and a document confirmation is
	// not either. The wording is not the signal.
	if h.userTurnExecutesSessionGoal(msg.UserID, opts.WorkflowAgentLoop, opts.WorkflowDocPhase) {
		h.releaseStoppedGoalForUserContinue(msg, stoppedGoalUserTurn{
			DocPhase:  opts.WorkflowDocPhase,
			FreshTask: opts.FreshTask,
		})
	}
	resp := h.runAgentLoop(loopCtx, msg.UserID, systemPrompt, history, agentLoopUserText, msg.Attachments, opts.OnProgress, opts.OnToken, opts.OnNewRound, opts.OnStreamDone, msg.MinIterations, msg.Platform)

	// V2 workflow doc phase: append confirmation hint to response text.
	// The phase prompt forbids the LLM from outputting confirmation prompts
	// (to prevent self-confirmation loops). The hint is added by the system instead.
	// Check both resp.Text (finalize path) and WorkflowDocBuffer (multi-iteration accumulation).
	if opts.WorkflowDocPhase && resp != nil && resp.Error == "" {
		hasContent := sanitizeWorkflowDocPhaseResponseText(resp, loopCtx, opts.WorkflowPhaseID)
		if hasContent {
			phaseName := ""
			if wf := h.getWorkflowV2(); wf != nil {
				if state := wf.machine.GetActive(msg.UserID); state != nil {
					if p := state.ActivePhase(); p != nil {
						phaseName = p.Name
					}
				}
			}
			lang := h.skillConfirmLang()
			if phaseName == "" {
				phaseName = askUserHintPick(lang, "current phase", "当前阶段", "當前階段")
			}
			hint := "\n\n---\n" + askUserHintPick(lang,
				"Please confirm the \""+phaseName+"\" document above meets your expectations, or suggest changes.",
				"请确认以上「"+phaseName+"」文档是否符合预期，或提出修改意见。",
				"請確認以上「"+phaseName+"」文件是否符合預期，或提出修改意見。")
			resp.Text += hint
			// Also send hint via onToken so streaming UI shows it immediately
			if opts.OnToken != nil {
				opts.OnToken(hint)
			}
		}
	}

	return h.finalizeIMAgentLoopResponse(msg, loopCtx, resp, opts.WorkflowAgentLoop, opts.ClearUIAfterContextSwitch, opts.ConfirmedResume)
}

func (h *IMMessageHandler) consumePendingTemplateSubAgentExecution(msg IMUserMessage, agentLoopUserText string, loopCtx *LoopContext, requestID string, onProgress tool.ProgressCallback, onToken llm.TokenCallback, freshTask bool) (*IMAgentResponse, bool) {
	if h == nil {
		return nil, false
	}
	if _, pending := h.pendingV2SubAgentExecution.Load(msg.UserID); !pending {
		return nil, false
	}
	// Coding-workflow implementation / checkpoint retry must win over pure sticky
	// coding. Otherwise multi-turn remote/local pure coding steals "继续" / "重试失败".
	if _, retryPending := h.pendingCodingExecRetryAction.Load(msg.UserID); retryPending {
		return nil, false
	}
	if wf := h.getWorkflowV2(); wf != nil {
		if state := wf.machine.GetActive(msg.UserID); state != nil &&
			state.IsExecutionPhase() && strings.EqualFold(strings.TrimSpace(state.Type), "coding") {
			// Active coding-workflow implementation owns this SubAgent turn.
			return nil, false
		}
	}
	if _, isRemoteCodingTemplate := h.pendingTemplateRemoteCoding.Load(msg.UserID); isRemoteCodingTemplate {
		// The pending SSH engine is what tells a continue from a dead session.
		// Consume it only after the goal bar has re-armed, or the bar stays
		// on the old stop while RemoteCodingSubAgent is already running.
		h.releaseStoppedGoalForUserContinue(msg, stoppedGoalUserTurn{FreshTask: freshTask})
		remoteRaw, ok := h.pendingTemplateRemoteCoding.LoadAndDelete(msg.UserID)
		if !ok {
			return nil, false
		}
		h.pendingV2SubAgentExecution.Delete(msg.UserID)
		remoteCtx, _ := remoteRaw.(remoteCodingTemplateContext)
		// Request intent normally belongs to this message, not to the sticky SSH
		// session. The incident-diagnosis entry point is the exception: it locks
		// only its first auto-sent turn to evidence-only inspection, preventing a
		// classifier outage from turning a diagnosis into remote writes.
		if remoteCtx.ForceInitialInquiry {
			// ForceInitialInquiry is the durable marker used by the diagnosis entry
			// point. Infer the matching presentation intent as well so sticky
			// contexts saved before Maintenance was introduced cannot regress to a
			// misleading "remote coding" label after reopen or reconnect.
			remoteCtx.Maintenance = true
			remoteCtx.RequestKind = codingRequestInquiry
			remoteCtx.RequestNeedsPlan = false
			remoteCtx.OperationalAcceptance = ""
			remoteCtx.ForceInitialInquiry = false
		} else {
			decision := h.resolveCodingRequestDecision(msg.UserID, agentLoopUserText)
			remoteCtx.RequestKind = decision.Kind
			remoteCtx.RequestNeedsPlan = decision.NeedsPlan
			remoteCtx.OperationalAcceptance = decision.Acceptance
		}
		// Attach images/files for this pure-coding turn (vision-capable models).
		if loopCtx != nil && len(msg.Attachments) > 0 {
			loopCtx.CodingAttachments = append([]MessageAttachment(nil), msg.Attachments...)
		}
		log.Printf("[workflow-v2] pure remote coding execution: user=%s session=%s project=%s request_id=%s attachments=%d", msg.UserID, remoteCtx.SessionID, remoteCtx.ProjectDir, requestID, len(msg.Attachments))
		resp := h.runRemoteCodingTemplateSubAgent(msg.UserID, agentLoopUserText, remoteCtx, loopCtx, onProgress, onToken)
		if loopCtx != nil {
			loopCtx.CodingAttachments = nil
		}
		// Multi-turn full workbench: re-arm so follow-up messages stay in RemoteCodingSubAgent.
		h.rearmStickyRemoteCodingEnvironment(msg.UserID, remoteCtx)
		return resp, true
	}
	if projectPathRaw, isCodingTemplate := h.pendingTemplateCodingProjectPath.Load(msg.UserID); isCodingTemplate {
		if h.codingSessionIsRemote(msg.UserID, h.getStickyCodingWorkbenchMemory(msg.UserID)) {
			// A remote-tagged task must never execute against the local cwd,
			// even if a leftover local pending path leaked into this owner.
			h.pendingTemplateCodingProjectPath.Delete(msg.UserID)
			h.pendingV2SubAgentExecution.Delete(msg.UserID)
			return nil, false
		}
		stored, _ := projectPathRaw.(string)
		projectPath := h.liveLocalCodingExecDir(msg.UserID, stored)
		if projectPath == "" {
			log.Printf("[workflow-v2] pure coding skipped: empty work root user=%s", msg.UserID)
			h.pendingTemplateCodingProjectPath.Delete(msg.UserID)
			h.pendingV2SubAgentExecution.Delete(msg.UserID)
			return nil, false
		}
		// Release while the local engine flag is still stored. Dropping it
		// first makes ensure rebuild the flag and warm the index before this
		// subagent has started.
		h.releaseStoppedGoalForUserContinue(msg, stoppedGoalUserTurn{FreshTask: freshTask})
		if _, ok := h.pendingTemplateCodingProjectPath.LoadAndDelete(msg.UserID); !ok {
			return nil, false
		}
		h.pendingV2SubAgentExecution.Delete(msg.UserID)
		if loopCtx != nil && len(msg.Attachments) > 0 {
			loopCtx.CodingAttachments = append([]MessageAttachment(nil), msg.Attachments...)
		}
		log.Printf("[workflow-v2] pure coding execution: user=%s project=%s request_id=%s attachments=%d", msg.UserID, projectPath, requestID, len(msg.Attachments))
		resp := h.runCodingTemplateSubAgent(msg.UserID, agentLoopUserText, projectPath, loopCtx, onProgress, onToken)
		if loopCtx != nil {
			loopCtx.CodingAttachments = nil
		}
		// Multi-turn full workbench: re-arm so follow-up messages stay in CodingSubAgent.
		h.rearmStickyLocalCodingEnvironment(msg.UserID, projectPath)
		return resp, true
	}
	return nil, false
}

// liveLocalCodingExecDir is the work root for this turn. The pending map and
// sticky ProjectPath are caches; they must not override the current working
// directory (otherwise a stale taskDir/workspace survives a directory change).
func (h *IMMessageHandler) liveLocalCodingExecDir(userID, stored string) string {
	if h != nil && h.app != nil {
		if dir, active, blocked := h.app.repoMaintGuardForOwner(userID); active {
			if blocked {
				return ""
			}
			return dir
		}
	}
	if h != nil && h.app != nil {
		if dir := strings.TrimSpace(h.app.liveWorkingDirForCodingOwner(userID)); dir != "" {
			return dir
		}
	}
	stored = normalizeProjectSessionPath(stored)
	if isLocalCodingIdentityOrSandbox(projectPathFromSessionOwnerID(userID), stored) {
		return ""
	}
	return stored
}

func (h *IMMessageHandler) codingSessionIsRemote(userID string, mem stickyCodingWorkbenchMemory) bool {
	if strings.EqualFold(strings.TrimSpace(mem.Kind), "remote") {
		return true
	}
	if h == nil || h.app == nil {
		return false
	}
	// A remote coding tag on the document belongs to the programming tab.
	// An expert session is remote only when its own sticky kind says so.
	if expertIDFromUserID(userID) != "" {
		return false
	}
	identity := projectPathFromSessionOwnerID(userID)
	return identity != "" && h.app.projectPathIsCodingWorkbench(identity) && !h.app.projectPathIsLocalCodingWorkbench(identity)
}

// unarmedRemoteCodingDesktopTurn is the ingress guard for a remote coding
// workbench whose SSH engine is not armed. Task records live under ~/.maclaw
// on the controller; that directory is not the execution machine. The turn
// stays on the bound host, or waits for that host's session.
func (h *IMMessageHandler) unarmedRemoteCodingDesktopTurn(userID string) (string, bool) {
	if h == nil {
		return "", false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || !h.isPureCodingWorkbenchSession(userID) {
		return "", false
	}
	// Only a pending remote template is the SSH engine. A leftover local
	// project path still counts as "pending" for the workbench, and treating
	// that as armed lets the desktop orchestrator implement the task here.
	if h.remoteCodingSSHEnginePending(userID) {
		return "", false
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if !h.codingSessionIsRemote(userID, mem) {
		return "", false
	}
	return remoteCodingReconnectRequiredText(h.remoteCodingReconnectMemory(userID, mem), h.skillConfirmLang()), true
}

func (h *IMMessageHandler) finishUnarmedRemoteCodingTurn(msg IMUserMessage, clearUIAfterContextSwitch, confirmedResume bool) (*IMAgentResponse, bool) {
	text, blocked := h.unarmedRemoteCodingDesktopTurn(msg.UserID)
	if !blocked {
		return nil, false
	}
	// This return never reaches post-loop scheduling. Pause the goal here so
	// the bar can continue after reconnect. CancelPending moves the schedule
	// generation, and the inbound hold does not arm the timer again.
	if pausedText, paused := h.pauseGoalForUnarmedRemote(msg.UserID); paused && strings.TrimSpace(pausedText) != "" {
		text = pausedText
	}
	log.Printf("[coding-env] remote workbench has no SSH session; not running the desktop agent user=%s", msg.UserID)
	runtime := runtimeContextFromIMMessage(msg)
	reconnect := &IMAgentResponse{
		Text:            text,
		RequestID:       imRequestID(msg),
		SessionKey:      runtime.Conversation.SessionKey,
		ResponseSource:  "remote_coding_reconnect",
		ClearUI:         clearUIAfterContextSwitch,
		ConfirmedResume: confirmedResume,
	}
	h.rememberUnarmedRemoteCodingTurn(msg, text, reconnect)
	return reconnect, true
}

// rememberUnarmedRemoteCodingTurn keeps the user's request in the session.
// The desktop agent loop is what normally appends the turn; this path returns
// before that loop, so without this write the task text disappears and the
// user has to send it again after SSH reconnects.
func (h *IMMessageHandler) rememberUnarmedRemoteCodingTurn(msg IMUserMessage, text string, resp *IMAgentResponse) {
	if h == nil || strings.TrimSpace(msg.UserID) == "" || strings.TrimSpace(text) == "" {
		return
	}
	userText := strings.TrimSpace(msg.Text)
	if userText == "" {
		return
	}
	// RemoteCodingSubAgent reads sticky SessionPlan / LastUserText, not the
	// shared transcript. Keep the request there so reconnect can continue it.
	// LastSummary is the previous coding result. The reconnect sentence is not
	// a result; storing it makes the next connected turn repeat it.
	h.noteUnexecutedRemoteCodingRequest(msg.UserID, userText)
	if h.memory == nil {
		return
	}
	history := h.memory.Load(msg.UserID)
	history = append(history,
		agent.ConversationEntry{Role: "user", Content: userText},
		agent.ConversationEntry{Role: "assistant", Content: text},
	)
	h.saveConversationHistoryTimed(msg.UserID, history, resp)
}

// remoteCodingSSHEnginePending is true when this turn is already routed to
// RemoteCodingSubAgent. That engine reports a dead session itself and can
// rebuild one from stored coordinates. A local pending path is not this.
func (h *IMMessageHandler) remoteCodingSSHEnginePending(userID string) bool {
	if h == nil {
		return false
	}
	if _, pending := h.pendingV2SubAgentExecution.Load(userID); !pending {
		return false
	}
	_, ok := h.pendingTemplateRemoteCoding.Load(userID)
	return ok
}

// noteUnexecutedRemoteCodingRequest stores a request that never reached the
// remote engine. RemoteCodingSubAgent continues from SessionPlan and
// LastUserText, not from the shared transcript.
func (h *IMMessageHandler) noteUnexecutedRemoteCodingRequest(userID, userText string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	userText = strings.TrimSpace(userText)
	if userID == "" || userText == "" {
		return
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.LastUserText = userText
		stickyRememberSessionPlan(mem, userText)
	})
}

// remoteCodingReconnectMemory fills a sticky remote binding from the task
// record when reopen dropped host or directory. Tags are the durable copy.
func (h *IMMessageHandler) remoteCodingReconnectMemory(userID string, mem stickyCodingWorkbenchMemory) stickyCodingWorkbenchMemory {
	if h == nil || h.app == nil {
		return mem
	}
	projectPath := projectPathFromSessionOwnerID(userID)
	if projectPath == "" {
		return mem
	}
	host, user, dir, port := h.app.remoteCodingMetaFromTaskTags(projectPath)
	if strings.TrimSpace(mem.RemoteHost) == "" {
		mem.RemoteHost = host
	}
	if strings.TrimSpace(mem.RemoteUser) == "" {
		mem.RemoteUser = user
	}
	if strings.TrimSpace(mem.RemoteWorkDir) == "" && strings.TrimSpace(mem.RemoteProjectDir) == "" {
		mem.RemoteWorkDir = dir
	}
	if mem.RemotePort <= 0 {
		mem.RemotePort = port
	}
	return mem
}

func remoteCodingReconnectRequiredText(mem stickyCodingWorkbenchMemory, lang string) string {
	host := strings.TrimSpace(mem.RemoteHost)
	user := strings.TrimSpace(mem.RemoteUser)
	dir := strings.TrimSpace(mem.RemoteWorkDir)
	if dir == "" {
		dir = strings.TrimSpace(mem.RemoteProjectDir)
	}
	endpoint := host
	if user != "" && host != "" {
		endpoint = user + "@" + host
	}
	if mem.RemotePort > 0 && mem.RemotePort != 22 && endpoint != "" {
		endpoint = fmt.Sprintf("%s:%d", endpoint, mem.RemotePort)
	}
	where := ""
	switch {
	case endpoint != "" && dir != "":
		where = fmt.Sprintf(askUserHintPick(lang, "%s in %s", "%s 的 %s", "%s 的 %s"), endpoint, dir)
	case endpoint != "":
		where = endpoint
	case dir != "":
		where = dir
	}
	if where == "" {
		return askUserHintPick(lang,
			"This task runs on a bound remote host. The SSH session is not connected yet; reconnect from the remote connections panel and continue.",
			"这个任务的执行环境是已绑定的远程主机。SSH 会话还没有连上，请在远程连接面板重新连接后再继续。",
			"這個任務的執行環境是已綁定的遠端主機。SSH 會話還沒有連上，請在遠端連接面板重新連接後再繼續。")
	}
	return fmt.Sprintf(askUserHintPick(lang,
		"This task's execution environment is %s. The SSH session is not connected yet; reconnect from the remote connections panel and continue.",
		"这个任务的执行环境是 %s。SSH 会话还没有连上，请在远程连接面板重新连接后再继续。",
		"這個任務的執行環境是 %s。SSH 會話還沒有連上，請在遠端連接面板重新連接後再繼續。"), where)
}

// codingSessionWorkRoot is the directory slash commands and checkpoints use.
// Local sessions follow the live current working directory; remote sessions
// keep the stored remote path and never inherit the desktop cwd.
func (h *IMMessageHandler) codingSessionWorkRoot(userID string, mem stickyCodingWorkbenchMemory) string {
	if h.codingSessionIsRemote(userID, mem) {
		if p := strings.TrimSpace(mem.ProjectPath); p != "" {
			return p
		}
		if p := strings.TrimSpace(mem.RemoteProjectDir); p != "" {
			return p
		}
		return strings.TrimSpace(mem.RemoteWorkDir)
	}
	return h.liveLocalCodingExecDir(userID, mem.ProjectPath)
}

// rearmStickyLocalCodingEnvironment keeps pure local coding sessions multi-turn
// (Claude Code–style continuous coding chat) after each SubAgent completion.
func (h *IMMessageHandler) rearmStickyLocalCodingEnvironment(userID, projectPath string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if userID == "" {
		return
	}
	if identity := projectPathFromSessionOwnerID(userID); h.app != nil &&
		h.app.projectPathIsLocalCodingWorkbench(identity) &&
		isLocalCodingIdentityOrSandbox(identity, projectPath) {
		projectPath = h.liveLocalCodingExecDir(userID, "")
	}
	if projectPath == "" {
		return
	}
	h.pendingTemplateRemoteCoding.Delete(userID)
	h.pendingV2SubAgentExecution.Store(userID, true)
	h.pendingTemplateCodingProjectPath.Store(userID, projectPath)
	h.workflowAgentLoopMarker.Store(userID, true)
	// Keep durable memory in sync for reopen-after-restart (skip disk when hot-path unchanged).
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if mem.Kind != "local" || normalizeProjectSessionPath(mem.ProjectPath) != projectPath {
		mem.Kind = "local"
		mem.ProjectPath = projectPath
		h.storeStickyCodingWorkbenchMemory(userID, mem)
	}
	log.Printf("[coding-env] re-armed sticky local coding session user=%s project=%s", userID, projectPath)
	warmCodeSearch(projectPath)
}

// rearmStickyRemoteCodingEnvironment keeps pure remote coding sessions multi-turn.
func (h *IMMessageHandler) rearmStickyRemoteCodingEnvironment(userID string, remoteCtx remoteCodingTemplateContext) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" || strings.TrimSpace(remoteCtx.SessionID) == "" {
		return
	}
	// A continuation may have recreated an expired SSH session. Prefer the
	// latest durable remote context so this re-arm never puts the removed ID
	// back into the next turn's pending template.
	if mem := h.getStickyCodingWorkbenchMemory(userID); mem.Kind == "remote" && strings.TrimSpace(mem.RemoteSessionID) != "" {
		remoteCtx.SessionID = strings.TrimSpace(mem.RemoteSessionID)
		if strings.TrimSpace(mem.RemoteWorkDir) != "" {
			remoteCtx.WorkDir = strings.TrimSpace(mem.RemoteWorkDir)
		}
		if strings.TrimSpace(mem.RemoteProjectDir) != "" {
			remoteCtx.ProjectDir = strings.TrimSpace(mem.RemoteProjectDir)
		}
		if strings.TrimSpace(remoteCtx.VRepoID) == "" && strings.TrimSpace(mem.VRepoID) != "" {
			remoteCtx.VRepoID = strings.TrimSpace(mem.VRepoID)
		}
		if strings.TrimSpace(remoteCtx.VRepoMappingID) == "" && strings.TrimSpace(mem.VRepoMappingID) != "" {
			remoteCtx.VRepoMappingID = strings.TrimSpace(mem.VRepoMappingID)
		}
	}
	// RequestKind is per turn. Never persist it with a reusable connection
	// context: the next user message is classified independently above. Keep
	// ForceInitialInquiry when restoring an untouched diagnosis task; the first
	// consuming turn clears it before calling this re-arm helper.
	remoteCtx.RequestKind = ""
	remoteCtx.RequestNeedsPlan = false
	remoteCtx.OperationalAcceptance = ""
	h.pendingTemplateCodingProjectPath.Delete(userID)
	h.pendingV2SubAgentExecution.Store(userID, true)
	h.pendingTemplateRemoteCoding.Store(userID, remoteCtx)
	h.workflowAgentLoopMarker.Store(userID, true)
	h.bindStickyRemoteCodingContext(userID, remoteCtx, "", "", 0)
	log.Printf("[coding-env] re-armed sticky remote coding session user=%s session=%s project=%s", userID, remoteCtx.SessionID, remoteCtx.ProjectDir)
}

// clearStickyCodingEnvironment drops multi-turn coding bindings for a user session.
func (h *IMMessageHandler) clearStickyCodingEnvironment(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.pendingV2SubAgentExecution.Delete(userID)
	h.pendingTemplateCodingProjectPath.Delete(userID)
	h.pendingTemplateRemoteCoding.Delete(userID)
	h.clearStickyCodingWorkbenchMemory(userID)
}

// clearPendingPureCodingTemplateExecution drops pure local/remote coding template
// markers so a coding-workflow SubAgent turn is not stolen. Durable sticky memory
// is left intact for reopen after the workflow finishes.
func (h *IMMessageHandler) clearPendingPureCodingTemplateExecution(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.pendingTemplateCodingProjectPath.Delete(userID)
	h.pendingTemplateRemoteCoding.Delete(userID)
}

func sanitizeWorkflowDocPhaseResponseText(resp *IMAgentResponse, loopCtx *LoopContext, phaseID string) bool {
	if resp == nil {
		return false
	}
	if loopCtx != nil && loopCtx.WorkflowDocBuffer.Len() > 0 {
		if t := strings.TrimSpace(loopCtx.WorkflowDocBuffer.String()); t != "" {
			cleaned := v2.SanitizePhaseOutput(phaseID, t)
			resp.Text = cleaned
			return strings.TrimSpace(cleaned) != ""
		}
	}
	cleaned := v2.SanitizePhaseOutput(phaseID, resp.Text)
	resp.Text = cleaned
	return strings.TrimSpace(cleaned) != ""
}

func recentHistoryTexts(entries []agent.ConversationEntry, limit int) []string {
	if limit <= 0 {
		limit = 6
	}
	var texts []string
	for i := len(entries) - 1; i >= 0 && len(texts) < limit; i-- {
		role := strings.ToLower(strings.TrimSpace(entries[i].Role))
		if role != "user" && role != "assistant" {
			continue
		}
		text, ok := entries[i].Content.(string)
		if !ok {
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		texts = append(texts, text)
	}
	for i, j := 0, len(texts)-1; i < j; i, j = i+1, j-1 {
		texts[i], texts[j] = texts[j], texts[i]
	}
	return texts
}
