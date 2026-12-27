package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/intent"
)

type agentLoopPhase struct {
	Stage                     agentLoopStage
	ConsecutiveNoTool         int
	ConsecutiveEmptyResponses int
	TotalRecoverInjections    int
	DeliverableRecoverCount   int
	ForceSkillPreference      bool
	SkillMode                 skillPreferenceMode
	PreferredSkillName        string
	PreferredSkillReason      string
	PreferredSkillRunID       string
	SkillAttempted            bool
	SkillFailed               bool
	RemoteSearchAttempted     bool
	RemoteSearchExhausted     bool
	RecoverReason             agentRecoverReason
	RecoverPrompt             string
	NoToolActionPrompted      bool
	LocalInfoRecallPrompted   bool

	FailedSkillName  string
	FailedSkillError string

	ToolHallucinationCorrected bool
	LengthContinuations        int
	TruncationRetries          int
	EssentialTruncationHints   int
	TruncationBlockedTools     map[string]bool
	TruncationBlockedReminders int
	NativePDFFallbackInjected  bool

	// MissFloorToolsUnlock asks the next round prep to union the invariant-11
	// floor tools (bash, read_file, write_file, edit_file) back into the
	// request surface. Set when the current surface proved to be mis-scoped
	// for this turn: either the model promised a file deliverable on an
	// ambient-only surface, or a floor tool call was policy_rejected because
	// the surface lacked it. The unlock is evidence-driven, never a lexical
	// routing decision. The union then goes through the floor seal, so a
	// named expert allow-list, group policy, skill search, truncation block,
	// direct mode, and Hub name-level rejection still win.
	MissFloorToolsUnlock bool
}

func enterRecoverPhase(phase *agentLoopPhase, reason agentRecoverReason, prompt string) {
	if phase == nil {
		return
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	phase.Stage = agentStageRecover
	phase.RecoverReason = reason
	phase.RecoverPrompt = prompt
	phase.TotalRecoverInjections++
}

func (h *IMMessageHandler) initialAgentLoopPhase(userText string, ctx *LoopContext) agentLoopPhase {
	phase := agentLoopPhase{Stage: agentStageOrient, SkillMode: skillPreferenceNone}
	platform := ""
	if ctx != nil {
		platform = ctx.Platform
	}
	// Host-authored continuation waves (goal, session-round, unattended
	// workflow) embed engine instructions and step text, not user speech. A
	// lexical skill hint inside that embedded text would strip the execution
	// tools the phase contract requires — the same reason the workflow agent
	// loop below returns early.
	if imHostAuthoredTurnPlatform(platform) || goalContinuationTurn(userText, platform) || sessionRoundTurn(userText, platform) {
		return phase
	}
	// A loop-evolved release on this ctx means the turn's forced skill
	// preference was already discharged (a required market search ran, or a
	// skill tool failed). The request-boundary recompute in
	// BuildToolsForModelRequest must not silently re-force it.
	if ctx != nil && ctx.skillPreferenceWasReleased() {
		phase.SkillMode = skillPreferenceFallbackAllowed
		return phase
	}
	// Picker paths and host notes are not the user's request. A file named
	// weather-report.jpg would otherwise trip "report"/"pdf" skill hints.
	userText = semanticUserIntentText(userText)
	// Workflow agent loops have their execution method defined by phase instructions;
	// skill preference must not override them (the system-generated phase text often
	// contains trigger words like "文档" that would incorrectly activate skill search).
	if ctx != nil && ctx.WorkflowAgentLoop {
		return phase
	}
	if ctx != nil && ctx.Platform == "ve_group_executor" {
		return phase
	}
	ownerID := agentGuidedSkillOwnerID(ctx, "")
	// Closed tool surfaces (file-companion, pet-companion) never expose the
	// general skill catalog or skill runners; short-circuit before scanning
	// local skills so those turns do not pay full skill-catalog discovery cost.
	if petCompanionToolsDisabled(ownerID) || fileCompanionTurnWithoutTools(ownerID, platform) {
		return phase
	}
	exec := h.getSkillExecutor()
	skillName, skillReason, skillMode := matchPreferredLocalSkillMode(exec, userText, h.skillExperienceDomainForOwner(ownerID))
	taskWantsSkill := shouldPreferSkillForTask(userText)
	apply := func(name, reason string, mode skillPreferenceMode) agentLoopPhase {
		phase.ForceSkillPreference = true
		phase.PreferredSkillName = name
		phase.PreferredSkillReason = reason
		phase.SkillMode = mode
		if mode == skillPreferenceAgentGuided {
			h.rememberAgentGuidedSkill(ownerID, name)
		} else {
			h.forgetAgentGuidedSkill(ownerID)
		}
		return phase
	}
	if ctx != nil && ctx.IsAskUserResponse {
		if sticky := h.recallAgentGuidedSkill(ownerID, exec); sticky != "" {
			return apply(sticky, "continue named agent-guided workflow", skillPreferenceAgentGuided)
		}
		return phase
	}
	// Agent-guided identity is the execution plan even without a pdf/报告 hint.
	// A runnable skill name mentioned in passing must not steal the turn and
	// strip bash (local_only blocks host tools).
	if skillName != "" && skillMode == skillPreferenceAgentGuided {
		return apply(skillName, skillReason, skillMode)
	}
	// Naming a skill that is not installed is still a market search. This
	// stays ahead of the open-document return: admission publishes that
	// search and closes generate_pdf until it runs.
	if intent.ExplicitSkillInvocation(userText) && skillName == "" {
		h.forgetAgentGuidedSkill(ownerID)
		phase.ForceSkillPreference = true
		phase.SkillMode = skillPreferenceRemoteRequired
		return phase
	}
	// The classifier already kept this short sentence on the open document.
	// Admission will not publish a skill tool for it. A pdf/报告 hint must
	// not demand manage_skill or a market search this round cannot call,
	// or the model leaves the generate_pdf the plan just authorized.
	// That hint is also what used to replace a named workflow. An edit
	// that never asked for a skill leaves the workflow for later.
	if ctx != nil && ctx.Runtime.SemanticIntent != nil && semanticResidueDocumentSurfaceTurn(*ctx.Runtime.SemanticIntent, userText) {
		if taskWantsSkill {
			h.forgetAgentGuidedSkill(ownerID)
		}
		return phase
	}
	if skillName != "" && taskWantsSkill {
		return apply(skillName, skillReason, skillMode)
	}
	if sticky := h.recallAgentGuidedSkill(ownerID, exec); sticky != "" && looksLikeAgentGuidedContinuation(userText) {
		return apply(sticky, "continue named agent-guided workflow", skillPreferenceAgentGuided)
	}
	if !taskWantsSkill {
		return phase
	}
	h.forgetAgentGuidedSkill(ownerID)
	phase.ForceSkillPreference = true
	phase.SkillMode = skillPreferenceRemoteRequired
	return phase
}
