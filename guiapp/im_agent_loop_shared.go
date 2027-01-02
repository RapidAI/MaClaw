package guiapp

// Shared agent-loop strangler (phase 3):
//
// When enabled, eligible chat AND background turns run through
// corelib/agent.RunLoop instead of the full IM iteration machinery.
//
// Modes (env MACLAW_SHARED_AGENT_LOOP):
//   - 1/true/on  → use shared path when eligible
//   - 0/false/off → force legacy
//   - shadow     → always legacy, but log when shared would have been used
//
// Also: AppConfig.SharedAgentLoopEnabled (defaults true on new installs).
// Canary: MACLAW_SHARED_AGENT_LOOP_PERCENT=0..100 (sticky by userID, default 100).
// Workflow pilot (non-doc): MACLAW_SHARED_AGENT_LOOP_WORKFLOW=1
//
// Still excluded by default: workflow agent loops and all workflow doc phases.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/doctor"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llm/moa"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// sharedAgentLoopMode is the effective strangler mode.
type sharedAgentLoopMode int

const (
	sharedAgentLoopOff sharedAgentLoopMode = iota
	sharedAgentLoopOn
	sharedAgentLoopShadow // log-only; never divert
)

// shouldUseSharedAgentLoop reports whether this turn should EXECUTE on the shared RunLoop.
// Shadow mode returns false (legacy executes) but logs eligibility separately.
func (h *IMMessageHandler) shouldUseSharedAgentLoop(ctx *LoopContext, userID string, attachments []MessageAttachment) bool {
	mode := resolveSharedAgentLoopMode(h)
	eligible, reason := h.sharedAgentLoopEligibility(ctx, attachments)
	switch mode {
	case sharedAgentLoopOff:
		return false
	case sharedAgentLoopShadow:
		// Log only eligible turns to avoid drowning logs on workflow traffic.
		if eligible {
			inCanary := sharedLoopCanaryAllowsFor(h, userID)
			recordSharedLoopSkip("shadow", reason)
			log.Printf("[agent-loop] shadow eligible kind=%s reason=%q attachments=%d canary=%v percent=%d (legacy path kept)",
				ctxKindLabel(ctx), reason, len(attachments), inCanary, sharedLoopPercentFor(h))
		}
		return false
	case sharedAgentLoopOn:
		if !eligible {
			recordSharedLoopSkip("ineligible", reason)
			return false
		}
		if !sharedLoopCanaryAllowsFor(h, userID) {
			recordSharedLoopSkip("canary", "canary")
			log.Printf("[agent-loop] shared canary skip owner=%q percent=%d kind=%s",
				userID, sharedLoopPercentFor(h), ctxKindLabel(ctx))
			return false
		}
		return true
	default:
		return false
	}
}

// sharedAgentLoopEligibility returns whether the turn shape is allowed on shared RunLoop.
func (h *IMMessageHandler) sharedAgentLoopEligibility(ctx *LoopContext, attachments []MessageAttachment) (ok bool, reason string) {
	if h == nil {
		return false, "nil handler"
	}
	if ctx == nil {
		return false, "nil context"
	}
	// Phase 3: chat + background.
	if ctx.Kind != LoopKindChat && ctx.Kind != LoopKindBackground {
		return false, "unsupported loop kind"
	}
	// Doc-capture / AG-UI document phases always stay on the legacy loop.
	if ctx.WorkflowDocPhase {
		return false, "workflow doc phase"
	}
	// Full workflow agent loops: legacy by default; opt-in via config/env pilot.
	if ctx.WorkflowAgentLoop {
		if !sharedLoopWorkflowPilotEnabledFor(h) {
			return false, "workflow phase"
		}
		return true, "workflow-pilot"
	}
	// Light attachments are supported; reject oversized batches.
	if !sharedLoopAttachmentsAllowed(attachments) {
		return false, "attachment batch too large"
	}
	if ctx.Kind == LoopKindBackground {
		return true, "background"
	}
	return true, "chat"
}

func ctxKindLabel(ctx *LoopContext) string {
	if ctx == nil {
		return "nil"
	}
	switch ctx.Kind {
	case LoopKindChat:
		return "chat"
	case LoopKindBackground:
		return "background"
	default:
		return fmt.Sprintf("kind=%d", int(ctx.Kind))
	}
}

// sharedLoopAttachmentsAllowed gates attachment shape for the shared path.
// Images/files/voice are OK; reject empty data spam or huge batches.
func sharedLoopAttachmentsAllowed(attachments []MessageAttachment) bool {
	return agentruntime.AttachmentsWithinRuntimeLimit(attachments)
}

func sharedAgentLoopEnabled(h *IMMessageHandler) bool {
	return resolveSharedAgentLoopMode(h) == sharedAgentLoopOn
}

func resolveSharedAgentLoopMode(h *IMMessageHandler) sharedAgentLoopMode {
	// Package tests intentionally stay on the legacy IM loop: shared-loop unit
	// tests exercise resolveSharedAgentLoopModeLive / eligibility helpers, while
	// RunAgentLoop* assertions still target legacy recover/trial/trace behavior.
	// Parallel t.Setenv races must not divert those suites onto the shared path.
	if testing.Testing() {
		return sharedAgentLoopOff
	}
	return resolveSharedAgentLoopModeLive(h)
}

// resolveSharedAgentLoopModeLive is the production resolver (env > config > defaults).
// Unit tests call it directly so they are not affected by the testing.Testing() gate.
func resolveSharedAgentLoopModeLive(h *IMMessageHandler) sharedAgentLoopMode {
	if v := strings.TrimSpace(os.Getenv("MACLAW_SHARED_AGENT_LOOP")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return sharedAgentLoopOn
		case "shadow", "observe", "dry-run", "dryrun":
			return sharedAgentLoopShadow
		case "0", "false", "no", "off":
			return sharedAgentLoopOff
		}
	}
	// Secondary shadow flag (can combine with config enabled for dual control).
	if shadowEnvTrue() {
		return sharedAgentLoopShadow
	}
	if h != nil && h.app != nil {
		if cfg, err := h.app.peekOrLoadConfig(); err == nil && cfg.SharedAgentLoopEnabled {
			return sharedAgentLoopOn
		}
	}
	// No env, no loaded app config: use product default (new-install posture).
	if h == nil || h.app == nil {
		return sharedAgentLoopModeFromDefaultConfig()
	}
	return sharedAgentLoopOff
}

func sharedAgentLoopModeFromDefaultConfig() sharedAgentLoopMode {
	if corelib.AppConfigDefaults().SharedAgentLoopEnabled {
		return sharedAgentLoopOn
	}
	return sharedAgentLoopOff
}

// sharedLoopPercent returns 0..100 canary percentage (env > config > 100).
func sharedLoopPercent() int {
	return sharedLoopPercentFor(nil)
}

func sharedLoopPercentFor(h *IMMessageHandler) int {
	cfg := corelib.AppConfig{}
	if h != nil && h.app != nil {
		if loaded, err := h.app.peekOrLoadConfig(); err == nil && loaded != nil {
			cfg = *loaded
		}
	}
	n, _ := doctor.ResolveSharedLoopPercent(cfg)
	return n
}

// sharedLoopCanaryAllows is sticky by userID (FNV-1a bucket). Empty userID always allows.
// Delegates to doctor.SharedLoopCanaryAllows so CLI preview and runtime stay aligned.
func sharedLoopCanaryAllows(userID string) bool {
	return doctor.SharedLoopCanaryAllows(userID, sharedLoopPercent())
}

func sharedLoopCanaryAllowsFor(h *IMMessageHandler, userID string) bool {
	return doctor.SharedLoopCanaryAllows(userID, sharedLoopPercentFor(h))
}

func shadowEnvTrue() bool {
	v := strings.TrimSpace(os.Getenv("MACLAW_SHARED_AGENT_LOOP_SHADOW"))
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// sharedLoopWorkflowPilotEnabled allows non-doc WorkflowAgentLoop on shared path
// (env MACLAW_SHARED_AGENT_LOOP_WORKFLOW > config shared_agent_loop_workflow).
func sharedLoopWorkflowPilotEnabled() bool {
	return sharedLoopWorkflowPilotEnabledFor(nil)
}

func sharedLoopWorkflowPilotEnabledFor(h *IMMessageHandler) bool {
	cfg := corelib.AppConfig{}
	if h != nil && h.app != nil {
		if loaded, err := h.app.peekOrLoadConfig(); err == nil && loaded != nil {
			cfg = *loaded
		}
	}
	on, _ := doctor.ResolveSharedLoopWorkflowPilot(cfg)
	return on
}

// sharedAgentLoopModeName is for doctor / debug.
func sharedAgentLoopModeName(h *IMMessageHandler) string {
	switch resolveSharedAgentLoopMode(h) {
	case sharedAgentLoopOn:
		return "on"
	case sharedAgentLoopShadow:
		return "shadow"
	default:
		return "off"
	}
}

// runAgentLoopShared is the GUI transport adapter for the shared Runtime.
// Keeping this method as the stable call-site preserves existing Wails/IM
// callers while routing execution through the transport-neutral contract.
func (h *IMMessageHandler) runAgentLoopShared(
	ctx *LoopContext,
	userID, systemPrompt string,
	history []agent.ConversationEntry,
	userText string,
	attachments []MessageAttachment,
	onProgress tool.ProgressCallback,
	onToken llm.TokenCallback,
	onNewRound NewRoundCallback,
	onStreamDone StreamDoneCallback,
	minIterations int,
	platform string,
) *IMAgentResponse {
	if ctx != nil && ctx.IsCancelled() {
		return &IMAgentResponse{Error: "cancelled"}
	}
	runtime := h.sharedAgentRuntime()
	events := projectGUIRuntimeEvents(runtimeEventSinkForLoop(ctx), onToken, onProgress, onNewRound)
	hostCaps := agentruntime.HostCapabilities(guiHostCapabilities{})
	if ctx != nil && ctx.Host != nil {
		hostCaps = ctx.Host
	}
	result, err := runtime.Execute(context.Background(), agentruntime.TurnRequest{
		Scope: runtimeScopeForLoop(ctx, userID, func() string {
			if ctx != nil {
				return ctx.ID
			}
			return ""
		}()),
		Host:   hostCaps,
		Events: events,
		Input: agentruntime.TurnInput{
			SystemPrompt:  systemPrompt,
			UserText:      userText,
			History:       history,
			Attachments:   attachments,
			Platform:      platform,
			MinIterations: minIterations,
			Callbacks: &agentruntime.TurnCallbacks{
				OnStreamDone: onStreamDone,
			},
			HostPayload: guiRuntimeContext{ctx: ctx, userID: userID, events: events, onProgress: onProgress},
		},
	})
	if err != nil {
		return &IMAgentResponse{Error: err.Error()}
	}
	if response, ok := result.Output.(*IMAgentResponse); ok {
		return response
	}
	return &IMAgentResponse{Error: "shared runtime returned an unexpected response"}
}

// executeSharedTurn contains the existing GUI-hosted implementation. It is
// deliberately kept behind sharedAgentRuntime so the transport can be
// replaced by the core Runtime without changing call sites again.
func runtimeEventSinkForLoop(ctx *LoopContext) agentruntime.EventSink {
	if ctx == nil {
		return nil
	}
	return ctx.RuntimeEventSink
}

func runtimeEventScopeForLoop(ctx *LoopContext, userID, runID string) agentruntime.Scope {
	scope := agentruntime.Scope{UserID: strings.TrimSpace(userID), RunID: strings.TrimSpace(runID)}
	if ctx == nil {
		return scope
	}
	scope.SessionID = strings.TrimSpace(ctx.SessionID)
	// GUI does not always have an authenticated tenant at this layer; leave it
	// empty rather than deriving one from user-controlled display identifiers.
	return scope
}

func (h *IMMessageHandler) executeSharedTurn(
	ctx *LoopContext,
	userID, systemPrompt string,
	history []agent.ConversationEntry,
	userText string,
	attachments []MessageAttachment,
	events agentruntime.EventSink,
	onProgress tool.ProgressCallback,
	onStreamDone StreamDoneCallback,
	minIterations int,
	platform string,
) (result *IMAgentResponse) {
	startedAt := time.Now()
	requestID, loopID := "", ""
	if ctx != nil {
		requestID = ctx.Runtime.RequestID
		loopID = ctx.ID
	}
	if strings.TrimSpace(loopID) == "" {
		loopID = fmt.Sprintf("shared-%d", time.Now().UnixNano())
		log.Printf("[InFlightTask] generated missing shared loop id user=%q loop=%q", userID, loopID)
	}
	// Capture this turn's generation before any work can replace the loop. The
	// evidence finalizer must never consume a newer turn's accumulated state.
	turnGeneration := uint64(0)
	if ctx != nil {
		turnGeneration = ctx.SemanticTurnGeneration()
	}
	// Recovery identity is per turn. loopID stays the context kind for logs
	// and event scope; reusing it as the checkpoint run id made every chat
	// turn share in_flight_run:chat.
	recoveryRunID := newInFlightRecoveryRunID()
	// Closed when this turn returns. The refresh goroutine starts only after a
	// checkpoint exists; a turn that never commits recoverable work does not
	// spawn one.
	leaseStop := make(chan struct{})
	defer close(leaseStop)
	runtimeSink := events
	if agentruntime.EventSinkAbsent(runtimeSink) {
		runtimeSink = runtimeEventSinkForLoop(ctx)
	}
	runtimeScope := runtimeEventScopeForLoop(ctx, userID, loopID)
	var eventSequence atomic.Uint64
	startupEventErr := emitRuntimeEventToSink(runtimeSink, runtimeScope, agentruntime.EventRunStarted, map[string]any{"platform": platform}, &eventSequence)
	kind := ctxKindLabel(ctx)
	var loopStats struct {
		tools, iters int
	}
	log.Printf("[agent-loop] shared start owner=%q request_id=%q loop=%q recovery_run=%q kind=%s platform=%q text_len=%d attachments=%d",
		userID, requestID, loopID, recoveryRunID, kind, platform, len([]rune(userText)), len(attachments))
	// Trajectory cleanup after recover so panic turns stamp error status before Flush.
	var (
		trajRecorder  *TrajectoryRecorder
		trajCleanup   func()
		trajTelemetry *agentLoopTelemetry
		cb            *sharedAgentLoopCallbacks
		loopResult    agent.LoopResult
	)
	defer func() {
		if r := recover(); r != nil {
			result = &IMAgentResponse{Error: fmt.Sprintf("Shared agent loop panicked: %v", r)}
			log.Printf("[agent-loop] shared panic owner=%q request_id=%q loop=%q panic=%v\n%s", userID, requestID, loopID, r, debug.Stack())
		}
		status, outcomeErr := classifyIMAgentResponseOutcome(result)
		// Direct main-agent coding turns can contribute verified recall
		// outcomes without entering the codingruntime writer ledger. A nil
		// response is not a successful turn even though the classifier defaults
		// it to success.
		evidenceStatus := status
		finalText := ""
		if result == nil {
			evidenceStatus = "error"
		} else {
			finalText = result.Text
		}
		h.finalizeMainAgentCodingTurn(ctx, evidenceStatus, turnGeneration, outcomeErr, userText, finalText)
		terminalEvent := agentruntime.EventRunCompleted
		if status == "cancelled" {
			terminalEvent = agentruntime.EventRunCancelled
		} else if status == "error" {
			terminalEvent = agentruntime.EventRunFailed
		}
		emitRuntimeEventToSink(runtimeSink, runtimeScope, terminalEvent, map[string]any{"status": status}, &eventSequence)
		if result != nil {
			result.ToolCallsInTurn = loopStats.tools
			if result.RequestID == "" {
				result.RequestID = requestID
			}
			if result.ResponseSource == "" {
				result.ResponseSource = "shared_agent_loop"
			}
		}
		inTok, outTok := 0, 0
		routeTask, routeSrc, routeModel := "", "", ""
		if result != nil {
			inTok, outTok = result.InputTokens, result.OutputTokens
			routeTask, routeSrc, routeModel = result.RouteTask, result.RouteSource, result.RouteModel
		}
		// Greppable metrics line for shadow/cost analysis.
		log.Printf("[agent-loop] shared end owner=%q request_id=%q loop=%q kind=%s status=%s elapsed=%s tools=%d iters=%d tokens_in=%d tokens_out=%d route=%s/%s model=%s path=shared",
			userID, requestID, loopID, kind, status, time.Since(startedAt).Round(time.Millisecond),
			loopStats.tools, loopStats.iters, inTok, outTok, routeTask, routeSrc, routeModel)
		// Process-local counters for GetSharedAgentLoopStatus / doctor.
		cancelled := status == "cancelled"
		errored := status == "error"
		recordSharedAgentLoopTurn(status == "success", cancelled, errored)
		// Stamp outcome only when RecordLoopResult did not already finalize it.
		// Re-applying from a sparse IM response would clobber cancel/paused status
		// and wipe LoopResult token usage (cancel uses Text, not Error).
		// Panic / unexpected early return also lands here — close orphans first.
		if trajRecorder != nil {
			trajRecorder.SetHopRun(finalizeHopRun(cb.hopRunSnapshot(), loopResult))
		}
		if trajRecorder != nil && !trajRecorder.HasOutcome() {
			if reason := unpairedCloseReasonFromIMResponse(result); reason != "" {
				trajRecorder.CloseUnpairedToolCalls(reason)
			}
			trajRecorder.SetOutcomeFromIMResponse(result, trajTelemetry, loopStats.iters, loopStats.tools)
		}
		if trajCleanup != nil {
			trajCleanup()
		}
	}()

	telemetry := newAgentLoopTelemetry()
	trajTelemetry = telemetry
	if ctx != nil {
		if pp := strings.TrimSpace(ctx.Runtime.Execution.PromptProfile); pp != "" {
			telemetry.PromptProfile = pp
		} else if ctx.Runtime.Execution.IsLight() {
			telemetry.PromptProfile = "light"
		}
		telemetry.PromptFullTokens = ctx.Runtime.PromptFullTokens
		telemetry.PromptLightTokens = ctx.Runtime.PromptLightTokens
		telemetry.PromptABSample = ctx.Runtime.PromptABSample
		telemetry.PromptSoftFull = ctx.Runtime.PromptSoftFull
	}
	runtimeState := h.beginAgentLoopRuntimeState(ctx, userID, userText, onProgress, onStreamDone, telemetry)
	defer runtimeState.Cleanup()
	projectPath := h.effectiveWorkingDirForUser(userID)
	if projectPath == "" {
		projectPath = projectPathFromUserID(userID)
	}

	startState := h.prepareAgentLoopStartState(agentLoopStartOptions{
		Context:          ctx,
		UserID:           userID,
		UserText:         userText,
		SystemPrompt:     systemPrompt,
		Platform:         platform,
		Attachments:      attachments,
		History:          history,
		MinIterations:    minIterations,
		PriorReplanCount: runtimeState.PriorReplanCount,
		AdaptiveRetry:    runtimeState.AdaptiveRetry,
		MilestoneTracker: runtimeState.MilestoneTracker,
		Telemetry:        telemetry,
		SendProgress:     runtimeState.SendProgress,
	})
	if startState.HostReject != nil {
		if startState.Cleanup != nil {
			startState.Cleanup()
		}
		return startState.HostReject
	}
	trajRecorder = startState.Recorder
	trajCleanup = startState.Cleanup

	cfg := startState.Config
	telemetry.Route = startState.RouteDecision

	// prepareAgentLoopStartState has already staged attachments and completed
	// local voice ASR. Reuse that exact payload: rebuilding it here used to run
	// WAV conversion, ASR and optional remote transcript correction a second
	// time before the first Agent request.
	progressOut := runtimeState.SendProgress
	userContent := startState.UserContent
	commitScope := desktopCommitScope(userID, projectPath)
	commitTaskKey := resumeDesktopCommitTaskKey(h.app, commitScope, recoveryRunID)

	cb = &sharedAgentLoopCallbacks{
		handler:           h,
		loopCtx:           ctx,
		userID:            userID,
		userText:          userText,
		routeAttachments:  startState.RouteAttachments,
		checkpointHistory: append(append([]agent.ConversationEntry(nil), history...), agent.ConversationEntry{Role: "user", Content: userContent}),
		checkpointRunID:   recoveryRunID,
		commitTaskKey:     commitTaskKey,
		checkpointProject: projectPath,
		hasLocalFileWork:  len(attachments) > 0 || hasCurrentLocalFileWork(userText),
		platform:          platform, // pin turn platform for tool rewrites (not only loopCtx)
		// The conversation system message includes the task anchor. Keep the same
		// text here: a later directory rewrite replaces this string wholesale.
		systemPrompt:    appendTaskIdentityAnchorPrompt(startState.SystemPrompt, startState.TaskAnchor),
		taskAnchor:      startState.TaskAnchor,
		tools:           startState.Tools,
		semanticSurface: startState.SemanticSurface,
		legacySurface:   newLegacyToolSurfaceWithClientTools(startState.Tools, startState.ClientToolNames),
		llmCfg:          cfg,
		roleBase:        startState.RoleBase,
		route:           startState.RouteDecision,
		phase:           startState.Phase,
		onProgress:      progressOut,
		onToken:         nil,
		onNewRound:      nil,
		events:          runtimeSink,
		eventScope:      runtimeScope,
		maxIter:         startState.EffectiveMax,
		httpClient:      startState.HTTPClient,
		eventSequence:   &eventSequence,
	}
	cb.leaseStop = leaseStop
	if startupEventErr != nil {
		cb.recordRuntimeEventError(startupEventErr)
	}
	if cb.maxIter <= 0 {
		cb.maxIter = startState.MaxIterations
	}
	if ctx != nil {
		cb.loopMaxAtStart = ctx.MaxIterations()
	}
	// Cancellation must revoke the durable surface before an in-flight provider
	// response can reach the callback. The hook is scoped to this loop and is
	// removed after RunLoop returns, so a completed turn cannot cancel a later
	// surface on a reused LoopContext. Register it even when the managed
	// pointer is still nil: a discovered MCP sidecar is attached on the first
	// model request, after this callback is built, and it is its own route.
	removeSemanticCancelHook := func() {}
	if ctx != nil {
		removeSemanticCancelHook = ctx.RegisterCancelHook(cb.cancelManagedSemanticSurface)
	}
	defer removeSemanticCancelHook()
	// The replacement fence belongs to the inbound turn rather than the loop
	// lifetime. A normal completed turn must unregister it so a later fresh
	// request does not attempt to cancel an already-settled historical surface.
	// On replacement/cancellation the owner drains it before this defer runs.
	defer func() {
		if cb.semanticSurface != nil && cb.semanticSurface.removeTurnFence != nil {
			cb.semanticSurface.removeTurnFence()
			cb.semanticSurface.removeTurnFence = nil
		}
	}()
	// Seed from the context so a leftover pre-loop revision is not treated as
	// mid-task steer (which would clear Live/Open on a resumed workspace).
	if ctx != nil {
		replan, steer := ctx.SteerSnapshot()
		cb.llmReplanRevision.Store(replan)
		cb.llmSteerRevision.Store(steer)
	}
	cb.noteWorkspaceDocumentBaseline()

	// cb also implements ToolBatchCommitter. The durable checkpoint hook runs
	// only after all results in a tool batch have been paired in HistoryDelta.
	// History kept for persistence still has leftover invoke_* names. The
	// model-facing copy only rewrites leftover previous_turn_tool onto
	// web_search when that grant is live. A sole PDF/write grant must not
	// inherit last turn's search placeholder.
	loopHistory := history
	if cb.semanticSurface != nil {
		loopHistory = rewriteExpiredSemanticGrantNames(history, cb.semanticSurface.liveGrantNames())
	}
	loopResult = agentruntime.RunAgentTurnWithUserContent(cb, userText, userContent, loopHistory, startState.HTTPClient, cb)
	defer finishDesktopCommitTurn(h.app, commitScope, cb.CommitTaskKey(), loopResult.AskUser)
	// A durable/shared event sink is part of the Runtime contract. If it
	// rejected any lifecycle, token, or tool event, do not report a successful
	// turn: callers must retry/reconcile the run instead of believing the
	// event stream is complete.
	if eventErr := cb.runtimeEventError(); eventErr != nil && loopResult.Error == "" {
		loopResult.Error = "runtime_event_sink_failed"
		if strings.TrimSpace(loopResult.Text) == "" {
			loopResult.Text = "本轮事件无法可靠保存，已停止；请重试。"
		}
		log.Printf("[agent-loop] shared event sink failure owner=%q run=%q err=%v", userID, loopID, eventErr)
	}
	loopStats.tools = loopResult.ToolCalls
	loopStats.iters = loopResult.Iterations
	if h.app != nil {
		accumulateLoopResultUsageForProject(h.app, cb.llmCfg, projectPathFromUserID(userID), loopResult)
	}
	// Merge history delta for multi-turn continuity (includes multimodal user content).
	outHistory := history
	if len(loopResult.HistoryDelta) > 0 {
		outHistory = append(append([]agent.ConversationEntry(nil), history...), loopResult.HistoryDelta...)
	}

	// Cancel path: align with legacy cancelledExitResponse.
	if loopResult.Error == "cancelled" || loopResult.Error == "cancelled during LLM retry" ||
		(ctx != nil && ctx.IsCancelled() && strings.TrimSpace(loopResult.Text) == "") {
		// The reply text says the task stopped, and Error stays empty so the
		// UI does not treat the stop as a hard failure. Cancel only closes
		// the signal, so mark Stopped here. Trace and experience read that
		// state; a loop left Running is stored as a finished task.
		// The class is what a reopened transcript uses.
		if ctx != nil {
			log.Printf("[agent-loop] shared cancelled owner=%q request_id=%q loop=%q source=%q user_cancelled=%v err=%q", userID, requestID, loopID, ctx.CancelSource(), ctx.UserCancelled(), loopResult.Error)
		}
		agent.StampTurnTerminalClass(outHistory, len(history), "cancelled")
		if ctx != nil {
			agent.StampTurnCancelSource(outHistory, len(history), ctx.CancelSource())
			ctx.SetLoopState(LoopStateStopped)
		}
		// Still stamp trajectory so cancel turns are not missing from session logs.
		if startState.Recorder != nil {
			startState.Recorder.SetKind("shared")
			startState.Recorder.RecordLoopResult(loopResult)
		}
		// A crash never reaches this branch. User stop drops the marker here;
		// every other cancel keeps it.
		return h.sharedLoopCancelResponse(ctx, userID, recoveryRunID, outHistory, userText, cb.hasPendingToolBatch)
	}
	// ask_user intentionally pauses before the core loop can append its tool
	// result. Reuse the legacy pause finalizer to atomically persist the paired
	// history and pending-user state, but do not treat this interactive pause as
	// a durable side-effect checkpoint. An earlier successful checkpoint, if
	// any, intentionally remains available for crash recovery.
	if loopResult.AskUser != nil {
		cb.skipHostAutoFileDelivery = true
		askUserOutcome := h.handleAgentLoopAskUserToolResult(
			userID,
			platform,
			userText,
			agent.AskUserResultMarker(loopResult.AskUser),
			false,
			loopResult.PauseToolCallID,
			nil,
			outHistory,
			nil,
			nil,
			false,
		)
		// Persist the paired interactive history and retire the temporary pre-tool
		// marker in one write. A split save/clear can leave an old marker on disk
		// and incorrectly show crash recovery after a normal interactive pause.
		if err := h.persistSharedInteractivePause(userID, recoveryRunID, askUserOutcome.History); err != nil {
			cb.semanticDurabilityBlocked = true
			log.Printf("[InFlightTask] shared ask-user finalization flush failed user=%q run=%q err=%v", userID, recoveryRunID, err)
			// The paired question only becomes resumable state after its history and
			// marker transition reach disk together. Do not leave an in-memory
			// pending answer that can disappear on restart while the old pre-tool
			// checkpoint is still the durable truth.
			h.deletePendingAskUser(userID)
			return h.sharedInteractivePausePersistenceFailureResponse(
				userID, requestID, telemetry, onStreamDone, cb,
			)
		} else {
			cb.checkpointCommitted = false
			cb.hasPendingToolBatch = false
			// The interactive assistant/tool pair is now durable and the pre-tool
			// recovery marker has been retired in the same write. Only at this
			// boundary may a held dependant semantic capability be issued.
			cb.releaseSemanticDependantIssue()
		}
		// The card approves some other effect. A file already published into
		// this chat is not that effect; the host still attaches it. The
		// dependant grant has to be issued first, which release just did.
		paused := askUserOutcome.Response
		if paused == nil {
			paused = &IMAgentResponse{}
		}
		cb.projectPausedCurrentChannelFile(paused)
		if askUserOutcome.Response != nil {
			// handleAgentLoopAskUserToolResult deferred this local state mutation
			// while the paired history waited for its atomic checkpoint transition.
			h.commitPendingAskUser(userID, &AskUserRequest{
				Question:  loopResult.AskUser.Question,
				Options:   append([]string(nil), loopResult.AskUser.Options...),
				Context:   loopResult.AskUser.Context,
				InputType: loopResult.AskUser.InputType,
			}, askUserOutcome.History, loopResult.WorkingState)
			return h.finalizeSharedLoopAskUser(userID, loopResult, requestID, telemetry, onStreamDone, cb, startState.Recorder, paused)
		}
		if len(loopResult.HistoryDelta) > 0 {
			h.saveConversationHistoryTimed(userID, outHistory, &IMAgentResponse{})
		}
		if !hostResponseCarriesProjectedArtifact(paused) {
			paused = nil
		}
		return h.finalizeSharedLoopAskUser(userID, loopResult, requestID, telemetry, onStreamDone, cb, startState.Recorder, paused)
	}

	// Interactive record_audio pause: open desktop waveform card and stop the loop
	// (parity with legacy handleAgentLoopRecordAudioToolResult). Must run before the
	// generic history save so pending state binds to history that includes the tool result.
	// Trajectory is completed inside finalize so the opened-session tool result is included.
	if loopResult.RecordAudio != nil {
		cb.skipHostAutoFileDelivery = true
		return h.finalizeSharedLoopRecordAudio(
			userID, platform, userText, outHistory, loopResult, requestID, telemetry, onStreamDone, cb, startState.Recorder,
		)
	}

	// Complete trajectory for shared path: start recorded system/history/user;
	// replay HistoryDelta (assistant + tools) and outcome before Cleanup Flush.
	if startState.Recorder != nil {
		startState.Recorder.SetKind("shared")
		startState.Recorder.RecordLoopResult(loopResult)
	}

	// When the synchronous batch checkpoint failed, do not fall back to the
	// generic asynchronous history save: doing so could later flush a tool batch
	// which was explicitly rejected as unsafe to recover. Preserve only the last
	// successfully checkpointed context and stop the loop instead.
	// A spent inline budget that never handed off continues the open task, or
	// starts one when nothing is running. History stores that note, not the
	// model's request for another user message.
	handedOff := false
	if loopResult.Error == "max iterations reached" {
		// A terminal desktop attempt has failed; it must not become a manual
		// continuation or a successful background-task result.
		if text, errText, terminal := computerUseTerminalFailure(ctx, userID, userText); terminal {
			loopResult.Text = text
			loopResult.Error = errText
			loopResult.HardExit = false
			retireTerminalComputerUseAttempt(ctx, userID)
		} else {
			// Refills already ran inside this loop. The ceiling is a pause, not a
			// failed task and not a new loop. A computer_done that already
			// succeeded is the report, not a request to continue the desktop.
			if strings.TrimSpace(loopResult.Text) == "" {
				if summary := computerUseFinishedReply(ctx, userID, ""); summary != "" {
					loopResult.Text = summary
				} else {
					loopResult.Text = sessionRoundManualContinueText
				}
			}
			loopResult.Error = ""
			loopResult.HardExit = false
		}
	}
	if cb == nil || !cb.hasPendingToolBatch {
		if note, ok := h.continueSpentForegroundChat(ctx, userID, userText, loopResult); ok {
			loopResult.Text = note
			outHistory = applyForegroundHandoffNote(outHistory, len(history), note)
			handedOff = true
		}
	}
	// required_effect_unsettled is not final until the host attaches this
	// turn's file. Saving it now, then saving again after settlement, runs
	// compaction on the first copy and the second copy puts the trimmed
	// entries back. One save after settlement carries the class that survived.
	// If attach never returns, the deferred save still records the turn.
	recordRequiredEffectAfterSettlement := loopResult.Error == "required_effect_unsettled"
	requiredEffectHistorySaved := false
	if recordRequiredEffectAfterSettlement {
		defer func() {
			if requiredEffectHistorySaved || !shouldSaveSharedLoopTerminalHistory(loopResult, cb) {
				return
			}
			if strings.TrimSpace(loopResult.Error) == "required_effect_unsettled" {
				agent.StampTurnTerminalClass(outHistory, len(history), loopResult.Error)
			}
			h.saveConversationHistoryTimed(userID, outHistory, &IMAgentResponse{})
		}()
	}
	if shouldSaveSharedLoopTerminalHistory(loopResult, cb) && !recordRequiredEffectAfterSettlement {
		// The stop code belongs to this turn's record. The model copy omits it.
		agent.StampTurnTerminalClass(outHistory, len(history), loopResult.Error)
		h.saveConversationHistoryTimed(userID, outHistory, &IMAgentResponse{})
	}
	if cb.hasPendingToolBatch {
		return h.interruptedSharedLoopResultResponse(userText, loopResult, requestID, telemetry, onStreamDone, cb)
	}

	// Budget mid-loop / entry stop (EarlyStopper) — keep user-facing text.
	if loopResult.Error == "daily_llm_budget_exceeded" {
		text := strings.TrimSpace(sharedLoopUserFacingText(loopResult.Text))
		if text == "" {
			if blocked, msg := h.checkDailyBudgetGate(); blocked {
				text = msg
			} else {
				text = "今日 LLM 预算已用尽。"
			}
		}
		return &IMAgentResponse{
			Text:           text,
			Error:          "daily_llm_budget_exceeded",
			HardExit:       true,
			RequestID:      requestID,
			SessionKey:     userID,
			ResponseSource: "budget_gate",
		}
	}

	// P0-1 (0b-i): widen the late-verdict adoption window once more before the
	// turn finalizes. A tree verdict that landed while the loop was running
	// (but after planning) is adopted here for post-loop consumers; the
	// existing read-only whitelist guards in adoptLateTreeSemanticIntent are
	// unchanged, and write-class labels stay non-adoptable by design.
	if ctx != nil {
		h.adoptLateTreeSemanticIntent(ctx, userID, userText, history)
	}

	// shared_agent_loop tells the bubble that a short text is the last
	// fragment of the stream. The handoff note is the reply itself. A longer
	// streamed sentence must not stay in its place.
	responseSource := "shared_agent_loop"
	if handedOff {
		responseSource = imResponseSourceChatTaskHandoff.String()
	}
	resp := &IMAgentResponse{
		Text:           sharedLoopUserFacingText(loopResult.Text),
		Reasoning:      sharedLoopDisplayReasoning(loopResult),
		Error:          loopResult.Error,
		HardExit:       loopResult.HardExit,
		RequestID:      requestID,
		SessionKey:     userID,
		ResponseSource: responseSource,
	}
	attachSharedLoopArtifacts(resp, cb)
	// The host has now attached this turn's file. A discharged obligation
	// revises the loop result, the hop run, and the trajectory. An obligation
	// that is still open is stamped on the history. stopBeforeSettlement is
	// the loop's own stop: settlement clears it when the file discharges the
	// plan, and that finished plan is not a turn that lost its write tools.
	// The normal save records the class settlement just decided. The flag is
	// set first so a panic inside that save does not enter it again from the
	// deferred backup.
	stopBeforeSettlement := loopResult.Error
	noteHostSettledRequiredEffect(outHistory, len(history), &loopResult, resp, startState.Recorder)
	if recordRequiredEffectAfterSettlement && shouldSaveSharedLoopTerminalHistory(loopResult, cb) {
		requiredEffectHistorySaved = true
		h.saveConversationHistoryTimed(userID, outHistory, &IMAgentResponse{})
	}
	// A marker is incomplete work. Clear it only after the projection had its
	// chance to settle what the loop stopped for: this turn's own response is
	// the receipt owner of a current-channel delivery. The decision used to run
	// before the projection, so a turn the host delivered was still recorded as
	// an unfinished external effect and the next message was refused as an
	// uncertain send.
	// A mailbox send or delete whose result this turn is already known never
	// left an uncertain server mutation. required_effect_unsettled still means
	// the planned send did not complete, but the pre-tool marker would
	// otherwise refuse the next message. Earlier turns' mailbox results do
	// not settle this turn. im_message, send_to_im, and a send_file that did
	// not attach to this chat stay on the review path.
	// A required effect that stayed open is still the end of this run. The
	// marker is that run's lock. It is cleared here, and the unfinished slot
	// is what the next turn resumes. An unreviewed external send is the
	// exception that stays.
	// A model-stream failure the host already cleared, because this reply
	// carries the file, is that same settlement. The marker is crash recovery
	// for work that did not finish. It does not outlive a turn the host has
	// already shown as delivered, and the trajectory keeps the stream error.
	turnDelta := []agent.ConversationEntry(nil)
	if len(outHistory) > len(history) {
		turnDelta = outHistory[len(history):]
	}
	completeSharedInFlightIfSettled(h, cb, userID, recoveryRunID, loopResult, resp, turnDelta, outHistory)
	if loopResult.AskUser != nil {
		resp.Text = sharedLoopUserFacingText(loopResult.Text)
		// Mark interactive pause for UI/telemetry (parity with record_audio + legacy ask_user).
		resp.ResponseSource = imResponseSourceAskUser.String()
	}
	if loopResult.Usage.InputTokens > 0 || loopResult.Usage.OutputTokens > 0 {
		resp.InputTokens = loopResult.Usage.InputTokens
		resp.OutputTokens = loopResult.Usage.OutputTokens
		resp.TotalTokens = loopResult.Usage.TotalTokens()
		resp.CacheReadTokens = loopResult.Usage.CachedTokens
		resp.CacheWriteTokens = loopResult.Usage.CacheWriteTokens
		resp.EstCostRMB = loopResult.Usage.EstCostRMB
		telemetry.LastLLMInputTokens = loopResult.Usage.InputTokens
		telemetry.LastLLMOutputTokens = loopResult.Usage.OutputTokens
		telemetry.LastLLMCacheReadTokens = loopResult.Usage.CachedTokens
		telemetry.LastLLMCacheWriteTokens = loopResult.Usage.CacheWriteTokens
	}
	// Prefer live route on callbacks (may have escalated after tools).
	liveRoute := cb.currentRouteDecision()
	if liveRoute.Task != "" || liveRoute.Model != "" {
		telemetry.Route = liveRoute
	} else if loopResult.Route.TaskType != "" || loopResult.Route.Model != "" {
		telemetry.Route = modelRouteDecision{
			Task:             loopResult.Route.TaskType,
			Source:           loopResult.Route.Source,
			Model:            loopResult.Route.Model,
			Provider:         loopResult.Route.Provider,
			Reason:           loopResult.Route.Reason,
			Escalated:        loopResult.Route.Source == "escalate",
			CostTier:         loopResult.Route.CostTier,
			CostRouteMode:    loopResult.Route.CostRouteMode,
			CostRouteApplied: loopResult.Route.CostRouteApplied,
			ThinkingPolicy:   loopResult.Route.ThinkingPolicy,
		}
	} else {
		telemetry.Route = startState.RouteDecision
	}
	if h.app != nil {
		h.app.recordLastModelRoute(telemetry.Route)
	}
	// Surface mid-loop light→full recovery on Turn chip + response JSON.
	if loopResult.LightUpgraded {
		telemetry.PromptUpgraded = true
		telemetry.PromptProfile = string(agent.PromptProfileFull)
	} else if cb != nil {
		// Reflect final profile (may have been upgraded via soft path before loop).
		if pp := cb.CurrentPromptProfile(); pp != "" {
			telemetry.PromptProfile = string(pp)
		}
	}
	telemetry.InputBreakdown = cb.inputBreakdown
	attachSharedLoopTurn(telemetry, cb, loopResult.Usage, resp)
	if onStreamDone != nil {
		onStreamDone()
	}
	// P0-1 (0b-i): a degraded turn that silently lost its write tools gets a
	// chance to self-recover (tombstone + async reclassification + model
	// re-decision continuation, or an explicit notice).
	if sharedLoopSchedulesDegradedRecovery(loopResult.Error, handedOff, stopBeforeSettlement) {
		h.maybeRecoverDegradedTurn(ctx, userID, userText, requestID, cb.tools, platform, "")
	}
	_ = loopID
	return resp
}

// applyForegroundHandoffNote stores the host continuation as this turn's
// closing reply. turnStart is the first index that belongs to this turn;
// older assistant replies stay as they were. A tool-calling assistant
// message inside the turn is left intact, and the note is appended after
// its results. The input slice is not modified.
func applyForegroundHandoffNote(history []agent.ConversationEntry, turnStart int, note string) []agent.ConversationEntry {
	note = strings.TrimSpace(note)
	if note == "" {
		return history
	}
	if turnStart < 0 {
		turnStart = 0
	}
	if turnStart > len(history) {
		turnStart = len(history)
	}
	out := append([]agent.ConversationEntry(nil), history...)
	for i := len(out) - 1; i >= turnStart; i-- {
		if out[i].Role != "assistant" {
			continue
		}
		// A final answer still carries the provider's tool-call slice. An empty
		// slice is not a tool call, and the closing sentence is the one to replace.
		if assistantEntryIssuedToolCalls(out[i]) {
			break
		}
		out[i].Content = note
		out[i].FinishReason = "stop"
		out[i].ToolCalls = nil
		return out
	}
	return append(out, agent.ConversationEntry{Role: "assistant", Content: note, FinishReason: "stop"})
}

// assistantEntryIssuedToolCalls reports a real tool call. The loop stores the
// provider slice on every assistant entry, and a nil slice inside interface{}
// is not a nil interface.
func assistantEntryIssuedToolCalls(entry agent.ConversationEntry) bool {
	if entry.ToolCalls == nil {
		return false
	}
	value := reflect.ValueOf(entry.ToolCalls)
	switch value.Kind() {
	case reflect.Slice, reflect.Array:
		return value.Len() > 0
	default:
		return true
	}
}

// sharedLoopDisplayReasoning returns all provider-supplied display-safe
// summaries from a shared loop. Multi-step tool work has multiple assistant
// rounds, so using only the final HistoryDelta entry made the visible record
// look incomplete.
func sharedLoopDisplayReasoning(result agent.LoopResult) string {
	return agentruntime.DisplayReasoning(result)
}

// attachSharedLoopArtifacts projects artifacts recorded while executing the
// shared agent loop into the final gateway response. Gateway implementations
// use ImageKey to upload an image reply (including Lansenger), while local file
// paths are delivered as regular attachment messages.
func attachSharedLoopArtifacts(resp *IMAgentResponse, cb *sharedAgentLoopCallbacks) {
	if resp == nil || cb == nil {
		return
	}
	cb.releaseSemanticDependantIssue()
	// Do not let terminal artifact projection turn an in-memory, uncommitted
	// batch into externally visible work.  In particular, the host-owned PDF
	// and current-channel delivery fallbacks below can materialize a successor
	// grant directly from an assistant report, bypassing the delayed-release
	// helper.  A pending pre-tool checkpoint is the durable source of truth, so
	// this entire projection must wait for the batch commit (or the interactive
	// paired-state commit) that clears the marker.
	if cb.hasPendingToolBatch || cb.semanticDurabilityBlocked {
		return
	}
	// Document generate is host-owned for the same reason as file delivery:
	// after search unlocks generate_pdf, a model may stop without calling the
	// newly listed grant. A repeat weather+PDF turn can skip search entirely
	// and reuse history; host still issues generate from the assistant report
	// so the PDF is not lost behind an unused lookup edge.
	// A chat-task handoff already gave that remaining work to a background
	// task. These flushes would publish a document from this turn's lookup
	// evidence after the worker has started. Files the inline tools already
	// produced still attach below.
	if canonicalIMResponseSourceKind(resp.ResponseSource) != imResponseSourceChatTaskHandoff {
		cb.flushHostOwnedDocumentGenerate(resp)
		cb.flushHostOwnedLiveDataVisual(resp)
	}
	// The local-chat file materialization below is this host's delivery act.
	// Its result is the receipt for a current-channel delivery.
	// Specified-target runs before current-channel. Both can be live for one
	// bound document. Current-channel would attach the local card first and
	// set the file payload, and the IM sender would then no-op. A generate
	// turn has no specified-target grant, so this flush no-ops and
	// current-channel still delivers the new PDF.
	cb.flushHostOwnedSpecifiedTargetDelivery(resp)
	// Current-channel file delivery is host-owned and has an empty schema. The
	// model often writes "PDF delivered" after generate_pdf and never calls the
	// follow-up grant, which left desktop chat with text and no attachment.
	cb.flushHostOwnedCurrentChannelFileDelivery(resp)
	cb.attachProducedWorkspaceDocuments()
	// Attach files materialized during send_file/send_to_im so the desktop UI
	// can show the local path and diagnostics report file_materialize > 0.
	if len(cb.deliveredPaths) > 0 {
		resp.LocalFilePaths = append([]string(nil), cb.deliveredPaths...)
		resp.LocalFilePath = cb.deliveredPaths[0]
		resp.FileMaterializeNanos = cb.fileMaterializeNanos
		if cb.filesForwarded > 0 {
			setSharedLoopArtifactSource(resp, imResponseSourceFileDelivery)
		}
	}
	localFileDelivered, voiceMaterialized := cb.projectSemanticDeliveryPayloads(resp)
	finalizeHostOwnedFileResponse(resp, cb)
	// The attached file is the execution record the plan was missing. Record
	// it before the recovery decision, which reads the same plan.
	cb.settleHostProducedPlanEffects(resp)
	cb.settleLocalChatDelivery(resp, localFileDelivered, voiceMaterialized)
	// Desktop already has the voice as a local path. Dropping the base64 keeps
	// it off the event, the same way a materialized document drops FileData.
	// The receipt above already observed the bytes.
	if voiceMaterialized {
		resp.VoiceData = ""
	}
	// required_effect_unsettled is stale only once that record discharged the
	// plan. Clearing it beside a file that left other required work open made
	// the reply look finished while the recovery marker stayed behind.
	cb.clearRecoveredRequiredEffect(resp)
}

// materializeSemanticDeliveryFileForLocalChat writes a desktop/TUI PDF (or
// other file) to the user-facing delivery location: the bound workspace when
// one exists (the current channel IS the local conversation, so delivered
// files belong next to the user's own files — 2026-08-27 weather-PDF turns
// landed in the hidden artifact store and read as "not delivered"), the
// handler-owned artifact directory otherwise. The desktop panel only renders
// LocalFilePath; FileData is for IM SendMedia and must stay off the
// Wails event after a successful local save. Weixin/Lansenger keep FileData
// and must not also get a path here, or the gateway would send the file twice.
//
// The return value is the delivery receipt: true only when the bytes reached
// the local conversation. Anything else leaves the delivery undelivered, and
// the caller must record that instead of assuming the payload was shown.
func materializeSemanticDeliveryFileForLocalChat(resp *IMAgentResponse, cb *sharedAgentLoopCallbacks) bool {
	if resp == nil || cb == nil || cb.handler == nil || strings.TrimSpace(resp.FileData) == "" {
		return false
	}
	switch normalizeIMMessagePlatformKind(cb.effectivePlatform()) {
	case imMessagePlatformDesktop, imMessagePlatformTUI:
	default:
		return false
	}
	started := time.Now()
	path, err := cb.handler.saveFileDataForLocalDelivery(cb.userID, resp.FileName, resp.FileData)
	if err != nil {
		log.Printf("[semantic-delivery] local chat file materialize failed: %v", err)
		return false
	}
	attachLocalPreview(resp, path, "")
	resp.FileData = ""
	if resp.FileMaterializeNanos == 0 {
		resp.FileMaterializeNanos = time.Since(started).Nanoseconds()
	}
	return true
}

const (
	semanticDeliverySlotImage = "image"
	semanticDeliverySlotFile  = "file"
	semanticDeliverySlotVoice = "voice"
)

// semanticDeliveryAttachmentKind is the payload the one-slot projection sends.
// A recorded slot wins, so a later voice attach is not hidden behind an
// earlier file. An empty slot keeps image, then file, then voice.
func (c *sharedAgentLoopCallbacks) semanticDeliveryAttachmentKind() string {
	if c == nil {
		return ""
	}
	switch c.semanticDeliverySlot {
	case semanticDeliverySlotImage:
		if strings.TrimSpace(c.semanticDeliveryImageKey) != "" {
			return semanticDeliverySlotImage
		}
	case semanticDeliverySlotFile:
		if strings.TrimSpace(c.semanticDeliveryFileData) != "" {
			return semanticDeliverySlotFile
		}
	case semanticDeliverySlotVoice:
		if strings.TrimSpace(c.semanticDeliveryVoiceData) != "" {
			return semanticDeliverySlotVoice
		}
	}
	if strings.TrimSpace(c.semanticDeliveryImageKey) != "" {
		return semanticDeliverySlotImage
	}
	if strings.TrimSpace(c.semanticDeliveryFileData) != "" {
		return semanticDeliverySlotFile
	}
	if strings.TrimSpace(c.semanticDeliveryVoiceData) != "" {
		return semanticDeliverySlotVoice
	}
	return ""
}

// localChatProjectsEveryCurrentChannelPayload reports a desktop or TUI chat.
// That panel can show every local path. An IM gateway still sends one media
// item, the latest slot.
func (c *sharedAgentLoopCallbacks) localChatProjectsEveryCurrentChannelPayload() bool {
	if c == nil {
		return false
	}
	switch normalizeIMMessagePlatformKind(c.effectivePlatform()) {
	case imMessagePlatformDesktop, imMessagePlatformTUI:
		return true
	default:
		return false
	}
}

// currentChannelPayloadsToProject lists the callback payloads that belong on
// this response. Desktop and TUI list every nonempty kind. Any other platform
// lists the one slot semanticDeliveryAttachmentKind chose.
func (c *sharedAgentLoopCallbacks) currentChannelPayloadsToProject() []string {
	if c == nil {
		return nil
	}
	if !c.localChatProjectsEveryCurrentChannelPayload() {
		if kind := c.semanticDeliveryAttachmentKind(); kind != "" {
			return []string{kind}
		}
		return nil
	}
	var kinds []string
	if strings.TrimSpace(c.semanticDeliveryImageKey) != "" {
		kinds = append(kinds, semanticDeliverySlotImage)
	}
	if strings.TrimSpace(c.semanticDeliveryFileData) != "" {
		kinds = append(kinds, semanticDeliverySlotFile)
	}
	if strings.TrimSpace(c.semanticDeliveryVoiceData) != "" {
		kinds = append(kinds, semanticDeliverySlotVoice)
	}
	return kinds
}

// projectSemanticDeliveryPayloads copies the staged payloads onto the response.
// voiceMaterialized is true only after the voice bytes were saved as a local
// file; the caller then drops VoiceData so the event keeps the path.
func (c *sharedAgentLoopCallbacks) projectSemanticDeliveryPayloads(resp *IMAgentResponse) (localFileDelivered, voiceMaterialized bool) {
	if c == nil || resp == nil {
		return false, false
	}
	sawSemantic := false
	for _, kind := range c.currentChannelPayloadsToProject() {
		sawSemantic = true
		switch kind {
		case semanticDeliverySlotImage:
			resp.ImageKey = c.semanticDeliveryImageKey
			resp.SemanticDelivery = c.semanticDelivery
			setSharedLoopArtifactSource(resp, imResponseSourceScreenshot)
		case semanticDeliverySlotFile:
			resp.FileData = c.semanticDeliveryFileData
			resp.FileName = c.semanticDeliveryFileName
			resp.FileMimeType = c.semanticDeliveryFileMIME
			resp.SemanticDelivery = c.semanticDelivery
			// An image already on this reply keeps the screenshot label.
			// The file is still attached below it.
			if canonicalIMResponseSourceKind(resp.ResponseSource) != imResponseSourceScreenshot {
				setSharedLoopArtifactSource(resp, imResponseSourceFileDelivery)
			}
			if materializeSemanticDeliveryFileForLocalChat(resp, c) {
				localFileDelivered = true
			}
		case semanticDeliverySlotVoice:
			resp.VoiceData = c.semanticDeliveryVoiceData
			resp.VoiceFileName = c.semanticDeliveryVoiceName
			resp.VoiceMimeType = c.semanticDeliveryVoiceMIME
			resp.SemanticDelivery = c.semanticDelivery
			// Desktop saves the clip as a path. Label that path as a file
			// before attachLocalPreview, which would otherwise call an empty
			// source a screenshot. An IM gateway still sends VoiceData and
			// keeps whatever source the turn already had.
			if c.localChatProjectsEveryCurrentChannelPayload() && canonicalIMResponseSourceKind(resp.ResponseSource) != imResponseSourceScreenshot {
				setSharedLoopArtifactSource(resp, imResponseSourceFileDelivery)
			}
			if materializeSemanticDeliveryVoiceForLocalChat(resp, c) {
				voiceMaterialized = true
			}
		}
	}
	// A tool screenshot is the else of the semantic payloads. deliveredPaths
	// may already have set LocalFilePath; that path does not hide the shot.
	// A semantic file cannot be detected from FileData here: materialize
	// clears those bytes after the save.
	if !sawSemantic && c.screenshotImageKey != "" {
		resp.ImageKey = c.screenshotImageKey
		setSharedLoopArtifactSource(resp, imResponseSourceScreenshot)
	}
	return localFileDelivered, voiceMaterialized
}

// materializeSemanticDeliveryVoiceForLocalChat saves the voice next to a
// document that already took the first local path. The desktop card lists
// every path. The bool is the receipt: VoiceData stays so settlement can
// pair this save, and is dropped only after that. Bytes left unsaved are
// not a delivery.
func materializeSemanticDeliveryVoiceForLocalChat(resp *IMAgentResponse, cb *sharedAgentLoopCallbacks) bool {
	if resp == nil || cb == nil || cb.handler == nil || strings.TrimSpace(resp.VoiceData) == "" {
		return false
	}
	switch normalizeIMMessagePlatformKind(cb.effectivePlatform()) {
	case imMessagePlatformDesktop, imMessagePlatformTUI:
	default:
		return false
	}
	started := time.Now()
	path, err := cb.handler.saveFileDataForLocalDelivery(cb.userID, resp.VoiceFileName, resp.VoiceData)
	if err != nil {
		log.Printf("[semantic-delivery] local chat voice materialize failed: %v", err)
		return false
	}
	attachLocalPreview(resp, path, "")
	if resp.FileMaterializeNanos == 0 {
		resp.FileMaterializeNanos = time.Since(started).Nanoseconds()
	}
	return true
}

// settleHostProducedPlanEffects writes the host's attached file back onto
// the required plan selections that file discharges and that never started.
// A skill or other local producer can materialize the document without going
// through the semantic adapter, and the projection then attaches it. Until
// that attachment is an execution record, RequiredEffectUnsettled stays true,
// the in-flight checkpoint is kept, and the next message is recovered as an
// interrupted task.
//
// A selection that already has a record keeps it. Failed and unknown are
// outcomes, not gaps a later file may overwrite. Optional repeats and
// companion offers are not closed here, so they cannot supersede a failed
// required attempt. A kept failure on the response is not acceptance.
func (c *sharedAgentLoopCallbacks) settleHostProducedPlanEffects(resp *IMAgentResponse) {
	if c == nil || c.semanticSurface == nil || resp == nil {
		return
	}
	if keepVisibleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	names := hostAttachedDocumentNames(resp)
	if len(names) == 0 {
		return
	}
	optional, optionalKnown := semanticSurfaceOptionalNeeds(c.semanticSurface)
	var settled []string
	for _, selection := range c.semanticSurface.plan.Selections {
		if c.semanticSurface.completed[selection.ID] {
			continue
		}
		if !hopSelectionRequired(selection, optional, optionalKnown, c.semanticSurface.plan.ObligationsRecorded) {
			continue
		}
		if !hostAttachedFilesSatisfySelection(names, selection) {
			continue
		}
		if !c.selectionRecordAbsent(selection.ID) {
			continue
		}
		if c.semanticSurface.completed == nil {
			c.semanticSurface.completed = map[string]bool{}
		}
		c.semanticSurface.completed[selection.ID] = true
		settled = append(settled, selection.ID)
	}
	if len(settled) > 0 {
		log.Printf("[semantic] host artifact settled plan selections %s", strings.Join(settled, ","))
	}
}

// selectionRecordAbsent reports that this selection has no execution record.
// A cached hop state is enough. A missing executor means this surface never
// stored one. Any other store error is not absence: settling over it would
// mark a step done while its real record could not be read.
func (c *sharedAgentLoopCallbacks) selectionRecordAbsent(id string) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	if evidence, ok := c.semanticSurface.hopEvidence[hopEvidenceKey(c.semanticSurface, id)]; ok && evidence.State != "" {
		return false
	}
	if c.semanticSurface.executor == nil {
		return true
	}
	_, err := c.semanticSurface.executor.Execution(c.semanticSurface.scope, id)
	if err == nil {
		return false
	}
	return errors.Is(err, tool.ErrPlanExecutionNotFound)
}

// settleLocalChatDelivery records the receipt for a delivery whose channel is
// this host's own conversation. Desktop and TUI have no gateway to report
// acceptance: the response that carries the bytes is the delivery, so the
// projection producing it is the receipt owner. An IM gateway keeps its own
// settlement because SendMedia, not the response, is its delivery act.
// rememberedCurrentChannelReceipt is one current-channel commit. Later
// commits keep their own projection pointer; the callback bytes decide
// whether this one is still the file on the chat.
type rememberedCurrentChannelReceipt struct {
	delivery  *semanticDeliveryProjection
	imageKey  string
	fileData  string
	voiceData string
}

func sameCurrentChannelReceipt(left, right *semanticDeliveryProjection) bool {
	if left == nil || right == nil {
		return false
	}
	return left.SelectionID == right.SelectionID && left.Scope == right.Scope
}

// stillHeld reports that this commit's own bytes are still the callback
// payload. A later attach that replaces the document does not accept the
// old selection. Adding a voice file does not replace the document bytes.
func (e rememberedCurrentChannelReceipt) stillHeld(c *sharedAgentLoopCallbacks) bool {
	if e.delivery == nil || c == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(e.delivery.Kind)) {
	case "image":
		return e.imageKey != "" && c.semanticDeliveryImageKey == e.imageKey
	case "audio":
		return e.voiceData != "" && c.semanticDeliveryVoiceData == e.voiceData
	default:
		return e.fileData != "" && c.semanticDeliveryFileData == e.fileData
	}
}

func (c *sharedAgentLoopCallbacks) settleLocalChatDelivery(resp *IMAgentResponse, fileMaterialized, voiceMaterialized bool) {
	if c == nil || resp == nil || c.semanticSurface == nil {
		return
	}
	if c.semanticDelivery == nil && len(c.rememberedCurrentChannelReceipts) == 0 {
		return
	}
	switch normalizeIMMessagePlatformKind(c.effectivePlatform()) {
	case imMessagePlatformDesktop, imMessagePlatformTUI:
	default:
		return
	}
	// A turn that keeps a failure is not a delivered turn, even when the bytes
	// reached the chat card. The prepared row is left to the receipt worker,
	// which expires it to unknown and never replays it; claiming acceptance
	// here would complete a route on a turn the host reported as failed.
	if strings.TrimSpace(resp.Error) != "" && keepVisibleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	receipts := c.rememberedCurrentChannelReceipts
	if len(receipts) == 0 {
		receipts = []rememberedCurrentChannelReceipt{{
			delivery:  c.semanticDelivery,
			imageKey:  c.semanticDeliveryImageKey,
			fileData:  c.semanticDeliveryFileData,
			voiceData: c.semanticDeliveryVoiceData,
		}}
	}
	var currentScope tool.InvocationScope
	currentID := ""
	if c.semanticDelivery != nil {
		currentID = c.semanticDelivery.SelectionID
		currentScope = c.semanticDelivery.Scope
	}
	for _, entry := range receipts {
		if entry.delivery == nil || !entry.stillHeld(c) {
			continue
		}
		// Only a receipt-bound current-channel delivery belongs here. A desktop
		// specified-target send already completed synchronously in its adapter and
		// has no prepared delivery row to claim.
		selection, ok := semanticSelectionByID(c.semanticSurface.plan, entry.delivery.SelectionID)
		if !ok || !semanticCurrentChannelArtifactDelivery(selection) {
			continue
		}
		outcome, receipt := localChatDeliveryReceipt(resp, entry.delivery.Kind, fileMaterialized, voiceMaterialized)
		// The latest selection keeps its failure. An earlier one that is no
		// longer the visible payload stays unclaimed instead of being failed.
		isCurrent := entry.delivery.SelectionID == currentID && entry.delivery.Scope == currentScope
		if !isCurrent && outcome != tool.DeliveryAccepted {
			continue
		}
		if err := entry.delivery.settleLocalChatDelivery(outcome, receipt); err != nil {
			// The file is already on this chat. A later attempt can leave the
			// projection aimed at a scope whose outbox row was never inserted.
			// That miss is not an external send, and it must not be recorded as
			// one. A specified-target or mailbox delivery never reaches here. A
			// current-channel attach that was not staged still logs.
			if currentChannelMissingOutboxIsLocal(c.currentChannelDeliveryStaged && c.currentChannelPayloadHeld(), outcome, err) {
				log.Printf("[semantic-delivery] current-channel file is already on this chat; missing outbox row is not an external send selection=%s", entry.delivery.SelectionID)
				continue
			}
			log.Printf("[semantic-delivery] local chat receipt failed selection=%s outcome=%s: %v", entry.delivery.SelectionID, outcome, err)
		}
	}
}

// currentChannelMissingOutboxIsLocal reports a claim that found no outbox row
// for a current-channel attach this turn already put on the chat. The caller
// has already restricted the projection to that capability. Acceptance is the
// response carrying the bytes. A failed or unstaged delivery stays a receipt
// error so a missing specified-target or mailbox row is never accepted here.
func currentChannelMissingOutboxIsLocal(staged bool, outcome tool.DeliveryState, err error) bool {
	return staged && outcome == tool.DeliveryAccepted && errors.Is(err, tool.ErrDeliveryNotFound)
}

// currentChannelBytesStaged reports the payload the response projection will
// attach. The hop snapshot uses it with currentChannelDeliveryStaged so a
// flag left behind after the bytes were cleared cannot retire a real delivery.
func (c *sharedAgentLoopCallbacks) currentChannelBytesStaged() bool {
	if c == nil {
		return false
	}
	return strings.TrimSpace(c.semanticDeliveryFileData) != "" ||
		strings.TrimSpace(c.semanticDeliveryImageKey) != "" ||
		strings.TrimSpace(c.semanticDeliveryVoiceData) != ""
}

// commitStagedCurrentChannelDelivery records that this call's outbox commit
// left a current-channel file on the callback. Specified-target and a commit
// that left no bytes do not take the receipt. The remembered payload is the
// one the hop snapshot may treat as already handed to this response.
func (c *sharedAgentLoopCallbacks) commitStagedCurrentChannelDelivery(selection tool.PlannedSelection) {
	if c == nil || !semanticCurrentChannelArtifactDelivery(selection) || !c.currentChannelBytesStaged() {
		return
	}
	c.currentChannelDeliveryStaged = true
	c.stagedCurrentChannelNoted = true
	c.stagedCurrentChannelFileData = c.semanticDeliveryFileData
	c.stagedCurrentChannelImageKey = c.semanticDeliveryImageKey
	c.stagedCurrentChannelVoiceData = c.semanticDeliveryVoiceData
	if c.semanticDelivery == nil {
		return
	}
	entry := rememberedCurrentChannelReceipt{
		delivery:  c.semanticDelivery,
		imageKey:  c.semanticDeliveryImageKey,
		fileData:  c.semanticDeliveryFileData,
		voiceData: c.semanticDeliveryVoiceData,
	}
	for i, existing := range c.rememberedCurrentChannelReceipts {
		if sameCurrentChannelReceipt(existing.delivery, entry.delivery) {
			c.rememberedCurrentChannelReceipts[i] = entry
			return
		}
	}
	c.rememberedCurrentChannelReceipts = append(c.rememberedCurrentChannelReceipts, entry)
}

// currentChannelPayloadHeld reports that the callback still carries the
// payload recorded at the current-channel commit. A later attach replaces
// one of those strings. Until a commit is noted, there is nothing to hold.
func (c *sharedAgentLoopCallbacks) currentChannelPayloadHeld() bool {
	if c == nil || !c.stagedCurrentChannelNoted {
		return true
	}
	return c.semanticDeliveryFileData == c.stagedCurrentChannelFileData &&
		c.semanticDeliveryImageKey == c.stagedCurrentChannelImageKey &&
		c.semanticDeliveryVoiceData == c.stagedCurrentChannelVoiceData
}

func (c *sharedAgentLoopCallbacks) clearStagedCurrentChannelDelivery() {
	if c == nil {
		return
	}
	c.currentChannelDeliveryStaged = false
	c.stagedCurrentChannelNoted = false
	c.stagedCurrentChannelFileData = ""
	c.stagedCurrentChannelImageKey = ""
	c.stagedCurrentChannelVoiceData = ""
	c.rememberedCurrentChannelReceipts = nil
}

// stagedCurrentChannelProjection is the committed current-channel attach a
// later adapter attempt must not replace until its own outbox commit succeeds.
type stagedCurrentChannelProjection struct {
	staged    bool
	delivery  *semanticDeliveryProjection
	imageKey  string
	fileData  string
	fileName  string
	fileMIME  string
	voiceData string
	voiceName string
	voiceMIME string
	slot      string
}

func (c *sharedAgentLoopCallbacks) captureStagedCurrentChannelDelivery() stagedCurrentChannelProjection {
	if c == nil || !c.currentChannelDeliveryStaged {
		return stagedCurrentChannelProjection{}
	}
	return stagedCurrentChannelProjection{
		staged:    true,
		delivery:  c.semanticDelivery,
		imageKey:  c.semanticDeliveryImageKey,
		fileData:  c.semanticDeliveryFileData,
		fileName:  c.semanticDeliveryFileName,
		fileMIME:  c.semanticDeliveryFileMIME,
		voiceData: c.semanticDeliveryVoiceData,
		voiceName: c.semanticDeliveryVoiceName,
		voiceMIME: c.semanticDeliveryVoiceMIME,
		slot:      c.semanticDeliverySlot,
	}
}

func (c *sharedAgentLoopCallbacks) restoreStagedCurrentChannelDelivery(prior stagedCurrentChannelProjection) {
	if c == nil || !prior.staged {
		return
	}
	c.semanticDelivery = prior.delivery
	c.semanticDeliveryImageKey = prior.imageKey
	c.semanticDeliveryFileData = prior.fileData
	c.semanticDeliveryFileName = prior.fileName
	c.semanticDeliveryFileMIME = prior.fileMIME
	c.semanticDeliveryVoiceData = prior.voiceData
	c.semanticDeliveryVoiceName = prior.voiceName
	c.semanticDeliveryVoiceMIME = prior.voiceMIME
	c.semanticDeliverySlot = prior.slot
	c.semanticPreparedDelivery = nil
	c.currentChannelDeliveryStaged = true
}

func (c *sharedAgentLoopCallbacks) flushHostOwnedDocumentGenerate(resp *IMAgentResponse) {
	if c == nil || c.skipHostAutoFileDelivery || c.semanticSurface == nil {
		return
	}
	if hostOwnedPDFBlockedByResponse(resp) {
		return
	}
	// A document already bound for this turn is the file being delivered.
	// The host flush exists to fill a generate grant the model never called.
	// Running it after that delivery publishes a second PDF, and the
	// publication receipt then names the turn from the utterance.
	if strings.TrimSpace(c.semanticDeliveryFileData) != "" {
		return
	}
	assistant := ""
	if resp != nil {
		assistant = resp.Text
	}
	c.placeDiscoveryDocumentGenerate(assistant)
	if err := c.issueHostOwnedGenerateFromAvailableEvidence(resp); err != nil {
		log.Printf("[semantic] host generate issue from available evidence failed: %v", err)
	}
	name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, "generate_pdf")
	if name == "" {
		return
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok || selection.FitProof.MatchedCapability != "document.generate.file" {
		return
	}
	title := hostOwnedPDFReportTitle(c.userText)
	content := hostOwnedPDFReportContent(assistant, c.contentRetrievalReportEvidence(), title)
	if strings.TrimSpace(content) == "" {
		return
	}
	payload, err := json.Marshal(map[string]string{"content": content, "title": title})
	if err != nil {
		log.Printf("[semantic] host auto generate_pdf marshal failed: %v", err)
		return
	}
	got := c.ExecuteToolCall(name, string(payload), "host-auto-generate-pdf").Result
	if !hostOwnedGeneratePDFSucceeded(got) {
		log.Printf("[semantic] host auto generate_pdf failed: %s", got)
		return
	}
}

// flushHostOwnedLiveDataVisual closes the same model-stop gap as PDF
// generation: after search, a small model may describe the requested image
// and stop instead of invoking the newly unlocked renderer/delivery grants.
func (c *sharedAgentLoopCallbacks) flushHostOwnedLiveDataVisual(resp *IMAgentResponse) {
	if c == nil || c.skipHostAutoFileDelivery || c.semanticSurface == nil || strings.TrimSpace(c.semanticDeliveryImageKey) != "" {
		return
	}
	if resp != nil && keepVisibleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	if strings.TrimSpace(trustedHostLookupEvidence(c.semanticLookupEvidence)) == "" || !planHasOpenLiveVisual(c.semanticSurface) {
		return
	}
	// Search can finish and record evidence while the renderer grant is still
	// unissued: the lookup edge is held until the batch refreshes, and a light
	// turn never shows this local-mutation tool to the model. Issue it from
	// the evidence the way host-owned PDF generation does, instead of leaving
	// the turn as a raw search listing. A plain search plan has no renderer,
	// so this must not refresh that surface.
	if err := c.issueHostOwnedLiveVisualGrant(); err != nil {
		log.Printf("[semantic] host live-data grant issue failed: %v", err)
	}
	name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, semanticTrustedLiveDataVisualAdapter)
	if name == "" || grant.Token == "" {
		log.Printf("[semantic] host live-data render grant not live")
		return
	}
	if got := c.ExecuteToolCall(name, `{}`, "host-auto-render-live-data").Result; strings.Contains(got, "[system rejected]") {
		log.Printf("[semantic] host auto live-data render failed: %s", got)
		return
	}
	deliverName, deliverGrant := soleLiveSemanticGrantByAdapter(c.semanticSurface, "semantic_deliver_current_image")
	if deliverName == "" || !currentChannelImageDeliveryReady(c.semanticSurface, deliverGrant) {
		log.Printf("[semantic] host live-data image deliver not ready")
		return
	}
	if got := c.ExecuteToolCall(deliverName, `{}`, "host-auto-deliver-live-data-image").Result; strings.Contains(got, "[system rejected]") {
		log.Printf("[semantic] host auto live-data image deliver failed: %s", got)
	}
}

// finalizeHostOwnedFileResponse projects the artifact that is already on the
// response. A stale error that is not part of the turn's outcome is cleared
// so the client can keep that artifact. A terminal class such as no_progress
// stays, because the keep-list names it. required_effect_unsettled names the
// plan, so it stays until settlement proves the plan is quiet. The 已生成
// receipt is the fallback only when this turn published that PDF and the
// projected answer is empty. A delivery of an already-produced document keeps
// the delivery outcome and the original file name.
//
// Every projected artifact kind counts, not only a single local path: extra
// paths, a delivered image, or a voice clip are the same host-owned attach.
func finalizeHostOwnedFileResponse(resp *IMAgentResponse, cb *sharedAgentLoopCallbacks) {
	if resp == nil || !hostResponseCarriesProjectedArtifact(resp) {
		return
	}
	hasFile := strings.TrimSpace(resp.LocalFilePath) != "" || strings.TrimSpace(resp.FileData) != "" || hostResponseHasLocalPaths(resp)
	if hasFile {
		// The continuation note is the reply. A published PDF still attaches; its
		// receipt must not replace the note.
		if canonicalIMResponseSourceKind(resp.ResponseSource) != imResponseSourceChatTaskHandoff && hostResponseHasPDF(resp) && hostTurnPublishedPDF(cb) {
			title := ""
			if cb != nil {
				title = hostOwnedPDFReportTitle(cb.userText)
			}
			projected := agentruntime.ProjectHostPublishedPDFChat(resp.Text)
			switch {
			case projected != "":
				resp.Text = projected
			case title != "":
				resp.Text = "已生成「" + title + "」PDF。"
			case strings.TrimSpace(resp.Text) != "":
				resp.Text = "已生成 PDF。"
			}
		}
		// A desktop forward with no assistant sentence still has to name the
		// file that left. The caption is the same one the IM sender used, taken
		// from the artifact file name. It is not a report title from the utterance.
		if canonicalIMResponseSourceKind(resp.ResponseSource) != imResponseSourceChatTaskHandoff && !hostTurnPublishedPDF(cb) && cb != nil && cb.filesForwarded > 0 && strings.TrimSpace(resp.Text) == "" {
			name := strings.TrimSpace(resp.FileName)
			if name == "" {
				name = filepath.Base(strings.TrimSpace(resp.LocalFilePath))
			}
			lang := "zh"
			if cb.handler != nil {
				lang = cb.handler.imUILangOrZh()
			}
			if caption := localizeIMProactiveCaption(lang, name, resp.FileMimeType); caption != "" {
				resp.Text = caption
			}
		}
	}
	if !shouldClearStaleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	// This error names the plan, not the attachment. It is cleared after
	// settlement, and only when the plan no longer has required work open.
	if strings.TrimSpace(resp.Error) == "required_effect_unsettled" {
		return
	}
	log.Printf("[semantic] host artifact attach recovered turn; clearing stale error %q", resp.Error)
	resp.Error = ""
}

// clearRecoveredRequiredEffect drops required_effect_unsettled after the
// attached artifact has discharged the plan. A file that does not cover the
// remaining required work leaves both the error and the recovery marker.
func (c *sharedAgentLoopCallbacks) clearRecoveredRequiredEffect(resp *IMAgentResponse) {
	if resp == nil || strings.TrimSpace(resp.Error) != "required_effect_unsettled" {
		return
	}
	if c == nil || !hostResponseCarriesProjectedArtifact(resp) || c.RequiredEffectUnsettled() {
		return
	}
	log.Printf("[semantic] host artifact attach recovered turn; clearing stale error %q", resp.Error)
	resp.Error = ""
	// The hard exit is this obligation. Once the plan is discharged the turn
	// is finished; leaving HardExit set kept the outcome classified hard_exit
	// after the file was already attached.
	resp.HardExit = false
}

// noteHostSettledRequiredEffect revises the turn after the host has had its
// chance to discharge required_effect_unsettled. The loop stops, and the
// trajectory records that stop, before the file is attached. When the file
// discharges the plan, that stop is no longer the outcome: the loop result,
// the response, and the trajectory become a finished turn, and the history
// keeps no incomplete class. When the plan is still open, the class is
// stamped on this turn's assistant entries. The bool reports that a class
// was written.
func noteHostSettledRequiredEffect(history []agent.ConversationEntry, turnStart int, loopResult *agent.LoopResult, resp *IMAgentResponse, recorder *TrajectoryRecorder) bool {
	if loopResult == nil || strings.TrimSpace(loopResult.Error) != "required_effect_unsettled" {
		return false
	}
	if resp != nil && strings.TrimSpace(resp.Error) == "" {
		loopResult.Error = ""
		loopResult.HardExit = false
		resp.HardExit = false
		if recorder != nil {
			recorder.SetOutcome("success", "", -1, -1, -1, -1)
		}
		return false
	}
	agent.StampTurnTerminalClass(history, turnStart, loopResult.Error)
	class := strings.TrimSpace(loopResult.Error)
	for i := turnStart; i < len(history); i++ {
		if history[i].TerminalClass == class {
			return true
		}
	}
	return false
}

// sharedLoopSchedulesDegradedRecovery reports a turn that stopped with nothing
// owed and may have lost its write tools. A required effect the host has since
// discharged is a finished plan; scheduling recovery from the cleared error
// would start that work again.
func sharedLoopSchedulesDegradedRecovery(loopError string, handedOff bool, stopBeforeSettlement string) bool {
	if handedOff || strings.TrimSpace(loopError) != "" {
		return false
	}
	return strings.TrimSpace(stopBeforeSettlement) != "required_effect_unsettled"
}

func hostResponseCarriesProjectedArtifact(resp *IMAgentResponse) bool {
	if resp == nil {
		return false
	}
	if strings.TrimSpace(resp.LocalFilePath) != "" || strings.TrimSpace(resp.FileData) != "" || hostResponseHasLocalPaths(resp) {
		return true
	}
	return strings.TrimSpace(resp.ImageKey) != "" || strings.TrimSpace(resp.VoiceData) != ""
}

func hostResponseHasLocalPaths(resp *IMAgentResponse) bool {
	if resp == nil {
		return false
	}
	for _, path := range resp.LocalFilePaths {
		if strings.TrimSpace(path) != "" {
			return true
		}
	}
	return false
}

func hostResponseHasPDF(resp *IMAgentResponse) bool {
	if resp == nil {
		return false
	}
	return agentruntime.ResponseHasPDF(resp.FileName, resp.LocalFilePath, resp.FileMimeType)
}

func hostTurnPublishedPDF(cb *sharedAgentLoopCallbacks) bool {
	return cb != nil && cb.turnPublishedPDF
}

func hostOwnedPDFBlockedByResponse(resp *IMAgentResponse) bool {
	if resp == nil {
		return false
	}
	return keepVisibleErrorAfterHostFileAttach(resp.Error)
}

func shouldClearStaleErrorAfterHostFileAttach(err string) bool {
	return agentruntime.ShouldClearStaleErrorAfterArtifactAttach(err)
}

func keepVisibleErrorAfterHostFileAttach(err string) bool {
	return agentruntime.KeepVisibleErrorAfterArtifactAttach(err)
}

func hostOwnedGeneratePDFSucceeded(result string) bool {
	return agentruntime.HostOwnedGeneratePDFSucceeded(result)
}

func (c *sharedAgentLoopCallbacks) issueHostOwnedGenerateFromAvailableEvidence(resp *IMAgentResponse) error {
	if c == nil || c.semanticSurface == nil {
		return nil
	}
	if name, _ := soleLiveSemanticGrantByAdapter(c.semanticSurface, "generate_pdf"); name != "" {
		return nil
	}
	if semanticRetiredGeneratePDF(c.semanticSurface) {
		return nil
	}
	assistant := ""
	if resp != nil {
		assistant = resp.Text
	}
	title := hostOwnedPDFReportTitle(c.userText)
	if strings.TrimSpace(hostOwnedPDFReportContent(assistant, c.contentRetrievalReportEvidence(), title)) == "" {
		return nil
	}
	if err := completeHostSatisfiedLookupForGenerate(c.semanticSurface); err != nil {
		return err
	}
	if _, err := refreshSemanticCallSurface(c.semanticSurface); err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		return err
	}
	if err := c.syncSemanticToolSurface(); err != nil {
		log.Printf("[semantic] host generate evidence sync failed: %v", err)
	}
	return nil
}

func planHasOpenLiveVisual(surface *semanticCallSurface) bool {
	if surface == nil {
		return false
	}
	for _, selection := range surface.plan.Selections {
		if selection.FitProof.MatchedCapability == "visual.render.live_data" && !surface.completed[selection.ID] {
			return true
		}
	}
	return false
}

func (c *sharedAgentLoopCallbacks) issueHostOwnedLiveVisualGrant() error {
	if c == nil || c.semanticSurface == nil || !planHasOpenLiveVisual(c.semanticSurface) {
		return nil
	}
	if name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, semanticTrustedLiveDataVisualAdapter); name != "" && grant.Token != "" {
		return nil
	}
	if err := completeHostSatisfiedLookupForLiveVisual(c.semanticSurface); err != nil {
		return err
	}
	if _, err := refreshSemanticCallSurface(c.semanticSurface); err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		return err
	}
	if err := c.syncSemanticToolSurface(); err != nil {
		log.Printf("[semantic] host live-data evidence sync failed: %v", err)
	}
	return nil
}

func completeHostSatisfiedLookupForLiveVisual(surface *semanticCallSurface) error {
	if surface == nil {
		return nil
	}
	for _, selection := range surface.plan.Selections {
		if selection.FitProof.MatchedCapability != "visual.render.live_data" || surface.completed[selection.ID] {
			continue
		}
		for _, requirement := range selection.Requires {
			if surface.completed[requirement] || strings.HasPrefix(requirement, "confirmation:") {
				continue
			}
			lookup, ok := tool.PlanSelectionByID(surface.plan, requirement)
			if !ok || !tool.IsLookupSelection(lookup) {
				continue
			}
			if err := completeSemanticCallSurfaceSelection(surface, requirement); err != nil {
				return err
			}
		}
	}
	return nil
}

func completeHostSatisfiedLookupForGenerate(surface *semanticCallSurface) error {
	if surface == nil {
		return nil
	}
	return tool.ForEachHostSatisfiedLookupForGenerate(surface.plan, surface.completed, func(lookupID string) error {
		return completeSemanticCallSurfaceSelection(surface, lookupID)
	})
}

func semanticLookupSelection(selection tool.PlannedSelection) bool {
	return tool.IsLookupSelection(selection)
}

func hostOwnedPDFReportTitle(userText string) string {
	return agentruntime.HostOwnedPDFReportTitle(semanticUserIntentText(userText))
}

func hostLookupEvidenceUntrusted(evidence string) bool {
	return agentruntime.LookupEvidenceUntrusted(evidence)
}

func trustedHostLookupEvidence(evidence string) string {
	return agentruntime.TrustedLookupEvidence(evidence)
}

// hostOwnedPDFReportContent delegates to the shared agentruntime report-body
// synthesizer so GUI and headless hosts emit identical PDF content.
func hostOwnedPDFReportContent(assistantText, searchEvidence, title string) string {
	return agentruntime.HostOwnedPDFReportContent(assistantText, searchEvidence, title)
}

func substantialHostPDFReportText(text string) bool {
	return agentruntime.SubstantialPDFReportText(text)
}

func (c *sharedAgentLoopCallbacks) recordSemanticLookupEvidence(selection tool.PlannedSelection, result string) {
	if c == nil {
		return
	}
	result = strings.TrimSpace(result)
	if result == "" || !tool.IsWebLookupCapability(selection.FitProof.MatchedCapability) {
		return
	}
	if hostLookupEvidenceUntrusted(result) {
		return
	}
	c.semanticLookupEvidence = result
}

// recordCompletedSemanticLookupEvidence stores a finished web lookup body.
// Builtin, MCP, and Skill selections all complete through
// executeBoundSemanticSelectionCanonicalWithContext, but only a terminal
// success is evidence. A failure, an unknown transport, or a receipt that
// has not landed must not replace the last trusted body.
func (c *sharedAgentLoopCallbacks) recordCompletedSemanticLookupEvidence(selection tool.PlannedSelection, result tool.SelectionExecutionResult) {
	if !result.Succeeded || result.Unknown || result.AwaitingReceipt {
		return
	}
	c.recordSemanticLookupEvidence(selection, result.Result)
}

func (c *sharedAgentLoopCallbacks) flushHostOwnedCurrentChannelFileDelivery(resp *IMAgentResponse) {
	// skipHostAutoFileDelivery stays set for the whole pause. A question must
	// not mint a PDF or an external send. The current-chat card is attached
	// by projectPausedCurrentChannelFile, which does not clear this flag.
	if c == nil || c.skipHostAutoFileDelivery {
		return
	}
	c.attachReadyCurrentChannelFile(resp)
}

// attachReadyCurrentChannelFile runs the live current-chat file grant.
// It does not look at the pause flag. Callers that must stay quiet during
// ask_user use flushHostOwnedCurrentChannelFileDelivery instead.
func (c *sharedAgentLoopCallbacks) attachReadyCurrentChannelFile(resp *IMAgentResponse) {
	if c == nil || c.semanticSurface == nil || strings.TrimSpace(c.semanticDeliveryFileData) != "" {
		return
	}
	if resp != nil && keepVisibleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, "semantic_deliver_current_file")
	if name == "" || !currentChannelFileDeliveryReady(c.semanticSurface, grant) {
		return
	}
	target := trustedLoopDeliveryTarget(c.loopCtx)
	if target == nil {
		return
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok || !strings.EqualFold(strings.TrimSpace(selection.Provider.ProviderID), strings.TrimSpace(target.ChannelScope)) {
		return
	}
	got := c.ExecuteToolCall(name, `{}`, "host-auto-current-file").Result
	if strings.Contains(got, "[system rejected]") {
		log.Printf("[semantic] host auto current-channel file deliver failed: %s", got)
	}
}

// projectPausedCurrentChannelFile attaches a file this turn already published
// onto an ask_user reply. The card approves a different effect. This chat
// card is not that effect. The pause flag stays set, so this does not mint a
// PDF or run a specified-target send, and it does not rewrite the question.
func (c *sharedAgentLoopCallbacks) projectPausedCurrentChannelFile(resp *IMAgentResponse) {
	if c == nil || resp == nil {
		return
	}
	if strings.TrimSpace(c.semanticDeliveryFileData) == "" {
		c.attachReadyCurrentChannelFile(resp)
	}
	// Same projection as the finished reply. A pause used to copy only the
	// document, so a voice file staged after that document never reached the
	// card. Nothing staged still skips settlement: an empty current-channel
	// projection must not be recorded as a failed receipt.
	if strings.TrimSpace(c.semanticDeliveryImageKey) == "" &&
		strings.TrimSpace(c.semanticDeliveryFileData) == "" &&
		strings.TrimSpace(c.semanticDeliveryVoiceData) == "" {
		return
	}
	localFileDelivered, voiceMaterialized := c.projectSemanticDeliveryPayloads(resp)
	c.settleLocalChatDelivery(resp, localFileDelivered, voiceMaterialized)
	if voiceMaterialized {
		resp.VoiceData = ""
	}
}

// flushHostOwnedSpecifiedTargetDelivery closes the model-stop gap for a
// document this task already produced. The grant is live when planning bound
// that artifact, and its schema is empty. This flush runs before
// current-channel delivery: that adapter would attach the local card and set
// the file payload, and this sender would then no-op. Bytes already attached
// are not sent again.
func (c *sharedAgentLoopCallbacks) flushHostOwnedSpecifiedTargetDelivery(resp *IMAgentResponse) {
	if c == nil || c.skipHostAutoFileDelivery || c.semanticSurface == nil || strings.TrimSpace(c.semanticDeliveryFileData) != "" || c.filesForwarded > 0 {
		return
	}
	if resp != nil && keepVisibleErrorAfterHostFileAttach(resp.Error) {
		return
	}
	name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, semanticSpecifiedTargetDeliveryAdapter)
	if name == "" || !specifiedTargetDeliveryReady(c.semanticSurface, grant) {
		return
	}
	target := trustedLoopDeliveryTarget(c.loopCtx)
	if target == nil {
		return
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok || !strings.EqualFold(strings.TrimSpace(selection.Provider.ProviderID), strings.TrimSpace(target.ChannelScope)) {
		return
	}
	got := c.ExecuteToolCall(name, `{}`, "host-auto-specified-target").Result
	if strings.Contains(got, "[system rejected]") {
		log.Printf("[semantic] host auto specified-target deliver failed: %s", got)
	}
}

func specifiedTargetDeliveryReady(surface *semanticCallSurface, grant tool.InvocationGrant) bool {
	if surface == nil || strings.TrimSpace(grant.SelectionID) == "" {
		return false
	}
	selection, ok := semanticSelectionByID(surface.plan, grant.SelectionID)
	if !ok || !semanticSpecifiedTargetArtifactDelivery(selection) || len(selection.ArtifactDependencies) != 1 {
		return false
	}
	dependency := selection.ArtifactDependencies[0]
	switch strings.ToLower(strings.TrimSpace(tool.ArtifactDependencyKind(dependency))) {
	case "document", "image", "audio":
	default:
		return false
	}
	if strings.TrimSpace(dependency.ArtifactID) != "" {
		return true
	}
	return currentChannelProducerArtifactPublished(surface, dependency.ProducerSelection, dependency.Contract)
}

func currentChannelFileDeliveryReady(surface *semanticCallSurface, grant tool.InvocationGrant) bool {
	return currentChannelKindDeliveryReady(surface, grant, "document")
}

func currentChannelImageDeliveryReady(surface *semanticCallSurface, grant tool.InvocationGrant) bool {
	return currentChannelKindDeliveryReady(surface, grant, "image")
}

func currentChannelKindDeliveryReady(surface *semanticCallSurface, grant tool.InvocationGrant, kind string) bool {
	if surface == nil {
		return false
	}
	dependency, ok := tool.CurrentChannelDeliveryDependency(surface.plan, grant)
	if !ok || !strings.EqualFold(tool.ArtifactDependencyKind(dependency), kind) {
		return false
	}
	if strings.TrimSpace(dependency.ArtifactID) != "" {
		return true
	}
	return currentChannelProducerArtifactPublished(surface, dependency.ProducerSelection, dependency.Contract)
}

func currentChannelProducerArtifactPublished(surface *semanticCallSurface, producerSelection string, contract tool.ArtifactContract) bool {
	producerSelection = strings.TrimSpace(producerSelection)
	if producerSelection == "" || surface == nil || surface.artifacts == nil || surface.artifacts.routes == nil {
		return false
	}
	refs, err := surface.artifacts.routes.ArtifactRefs(surface.scope)
	if err != nil {
		return false
	}
	return tool.ProducerArtifactPublished(refs, producerSelection, contract)
}

func soleLiveSemanticGrantByAdapter(surface *semanticCallSurface, adapter string) (string, tool.InvocationGrant) {
	if surface == nil {
		return "", tool.InvocationGrant{}
	}
	return tool.SoleLiveGrantByAdapter(surface.grants, adapter)
}

// sharedAgentLoopCallbacks adapts IMMessageHandler to agent.LoopCallbacks.
type sharedLegacyToolExecutionOutcome struct {
	name    string
	outcome toolOutcome
	text    string
}

type sharedAgentLoopCallbacks struct {
	handler  *IMMessageHandler
	loopCtx  *LoopContext
	userID   string
	userText string
	// argumentSpills carries oversized tool-call bodies onto the tool result.
	argumentSpills argumentSpillNotes
	// contextMeter keeps the host's outbound estimate authoritative for this
	// request when the provider reports only a partial input count.
	contextMeter outboundContextMeter
	// contentRetrievalMemoryDone and contentRetrievalKnowledgeDone record the
	// discovery ladder for this turn. A call in the same batch sees the flag
	// set by the earlier call. Checkpoint history is the copy used when the
	// callback is rebuilt: only a completed consultation after the latest
	// real user message counts, so an earlier turn cannot skip the ladder.
	// The nudge counts are per step. Repeated prose before memory must not
	// spend the reminder that knowledge_search still needs.
	contentRetrievalMemoryDone                bool
	contentRetrievalKnowledgeDone             bool
	contentRetrievalMemoryNudges              int
	contentRetrievalKnowledgeNudges           int
	contentRetrievalKnowledgeUnavailableCount int
	// contentRetrievalHostMemoryRan and contentRetrievalHostKnowledgeRan
	// record that this turn already attempted the host-owned read. A knowledge
	// store error does not set contentRetrievalKnowledgeDone. Without the
	// latch the next iteration would run that failed read again.
	contentRetrievalHostMemoryRan    bool
	contentRetrievalHostKnowledgeRan bool
	contentRetrievalHostWebRan       bool
	// contentRetrievalKnowledgeEmpty is an empty library, not a store error
	// and not "done with no evidence". contentRetrievalKnowledgeFacts is a
	// real knowledge body on this live turn. Checkpoint history is not
	// updated until a tool batch commits, and the host ladder does not
	// commit one, so the live turn cannot tell those apart from the done
	// flag alone. A rebuilt callback derives the same pair from the row.
	contentRetrievalMemoryEmpty    bool
	contentRetrievalKnowledgeEmpty bool
	contentRetrievalKnowledgeFacts bool
	contentRetrievalKnowledgeBody  string
	// contentRetrievalKnowledgeGaps are the consult subjects this live turn
	// searched and did not find. One city's card makes the joined body a
	// fact, so the other city would never reach the network. The three host
	// steps share this callback. A rebuilt callback has no gaps: the stored
	// row cannot name the subject that was dropped.
	contentRetrievalKnowledgeGaps []string
	// contentRetrievalWebSearchTried and contentRetrievalPDFTried record a
	// call that reached the engine, success or failure.
	contentRetrievalWebSearchTried bool
	contentRetrievalPDFTried       bool
	// visualPreview holds the page or deck written by the current tool call.
	// The next tool return reads it; the loop closes the browser when the turn ends.
	visualPreview *visualPreviewState
	// routeAttachments is the list the turn was first routed with, including
	// images staged from the desktop picker. A retry that follows a saved-model
	// change uses this same list, so an image is not reclassified as plain text.
	routeAttachments []MessageAttachment
	// scheduleAdministerListed is set only when this turn's schedule
	// administration call succeeded as a list. advanceSemanticToolSurface
	// consumes it for that capability. A list whose utterance still owes a
	// change mints one observation follow-up. A mutation does not. An
	// unrelated advance leaves the flag alone.
	scheduleAdministerListed bool
	// checkpointHistory contains only provider-valid history: a valid prefix plus
	// full, durable tool batches. It is never updated from OnToolExecuted
	// because that callback runs before history commit and would create
	// marker-only recovery states. In particular, a pre-tool checkpoint does
	// not append an unpaired assistant tool-call declaration: strict providers
	// reject that shape on the next request. The pending tool is recorded in
	// checkpoint metadata as diagnostic recovery evidence instead.
	checkpointHistory   []agent.ConversationEntry
	checkpointRunID     string
	commitTaskKey       string
	checkpointProject   string
	checkpointCommitted bool
	// leaseStop ends the background lease refresh started after the first
	// durable checkpoint. Token callbacks must not refresh the lease themselves:
	// that takes the conversation lock on the stream path.
	leaseStop <-chan struct{}
	leaseOnce sync.Once
	// contextCheckpointReader is set when this request's conversation contains
	// a checkpoint handle. The handle is a user message, not a tool result, so
	// the spill overlay cannot see it in checkpointHistory. The reader has to
	// be on this same request: a follow-up often ends before a later round.
	contextCheckpointReader bool
	// hasPendingToolBatch is true from a successful pre-tool checkpoint until
	// its complete assistant/tool-result batch is durably committed (or an
	// interactive pause atomically pairs its result). Terminal paths must not
	// asynchronously save HistoryDelta while this is true: it can contain an
	// assistant tool-call declaration with missing results.
	hasPendingToolBatch bool
	// semanticDurabilityBlocked closes semantic successor publication after a
	// checkpoint write has failed. Unlike hasPendingToolBatch, this also covers
	// a failed pre-tool checkpoint, where no durable marker was established and
	// the core loop must stop before executing the batch. Terminal projection
	// must not interpret callback-local state from either failure mode as a
	// source of new grants or host-owned effects.
	semanticDurabilityBlocked bool
	// hasLocalFileWork survives the light-to-full upgrade, which occurs after
	// attachment staging and otherwise only has the raw user text to inspect.
	hasLocalFileWork bool
	platform         string // turn platform from runAgentLoopShared (desktop/weixin/…)
	systemPrompt     string
	// taskAnchor is the immutable identity/source snapshot captured before
	// history compaction. Prompt rebuilds must reuse it rather than reload the
	// mutable per-user anchor map, which may already point at a later turn.
	taskAnchor      *taskIdentityAnchor
	tools           []map[string]interface{}
	semanticSurface *semanticCallSurface
	// boundHostRefusal runs after a plugin deny and path confinement, and
	// before observer hooks. A refusal has not started the host tool, so
	// neither pre_tool_call nor post_tool_call is sent. Nil skips the check.
	boundHostRefusal func(tool.CanonicalRequest) (tool.SelectionExecutionResult, bool)
	// dataOntologyAuth is a copy of the live knowledge-read grant scope when
	// this request listed check and ask. The two names are not grants: a
	// grant-map entry would mint a selection.
	dataOntologyAuth *tool.InvocationScope
	// discoveredMCPSurface is the x:mcp sidecar for binds discover_tool
	// recorded on this legacy turn. It is not c.semanticSurface: assigning
	// that field would close the legacy tool list. Execution swaps it in
	// only for the granted call, then restores the legacy pointer.
	discoveredMCPSurface    *semanticCallSurface
	discoveredMCPBinds      []discoveredMCPBind
	discoveredMCPGeneration uint64
	// requestSurfaceEpoch is the epoch BeginToolSurfaceEpoch minted for the
	// model request being prepared. The loop keeps that one value and pairs
	// it with every call from the response. The installed-MCP sidecar adopts
	// it instead of minting a second epoch the loop would never send back.
	requestSurfaceEpoch string
	// managedMCPSpentThisRequest names an installed MCP function the managed
	// surface retired during this model request and did not reissue. The
	// sidecar still holds its own unconsumed grant for that stable name.
	// Running it in this same request would be a second tools/call. The next
	// BeginToolSurfaceEpoch clears the set, so that later request can call it.
	managedMCPSpentThisRequest map[string]struct{}
	// admittedSkillBindings names a local skill this turn can call by alias.
	// On a managed turn the host selected it, and skillSubstituteBlocked
	// closes the tools that would finish the task without it. On a discovery
	// turn a petition stored it so the next request lists that function.
	// That store does not close the other planned tools.
	admittedSkillBindings map[string]admittedSkillBinding
	// skillRemoteSearchOffered lists search_and_install_skill because no
	// complete local skill matched. It is not the manage_skill gateway.
	skillRemoteSearchOffered bool
	// agentGuidedHostTools keeps bash and the file tools for a matched
	// agent-guided workflow when the managed plan did not grant them.
	agentGuidedHostTools bool
	// hostProcedureDir is the installed directory of the host procedure this
	// turn is running. Both local shell executors bind CLAUDE_SKILL_DIR to
	// it. It is host state, not a tool argument. Empty for every other turn,
	// including an imported workflow that is not a host procedure.
	hostProcedureDir string
	// adoptedProcedureDir is the instruction package installed on this turn.
	// clearSkillAdmission drops the matched local skill and would drop this
	// pin with it. The next request follows this directory even when the
	// skill name does not appear in the task text.
	adoptedProcedureDir  string
	adoptedProcedureName string
	// admittedSkillSettled is this turn, not this model request. Publishing
	// the next request clears the bindings and selects again; it must not
	// clear this, or a skill the model already called is demanded again.
	admittedSkillSettled bool
	// skillAssignedCaptures records declared capture names a bound skill run
	// filled. The key is stableID, a newline, and the declared name, so a
	// later admission of a different skill does not inherit them. Republishing
	// the tool list clears the bindings and must not clear this map.
	skillAssignedCaptures map[string]struct{}
	// legacyPetitionTools are host tool names admitted onto the visible
	// surface through a governed overlay: live SQL database adapters after a
	// semantic petition for database / database_query could not expand a
	// governed MIS candidate, the legacy ssh rescue on surface-less turns,
	// continuation readers, and vision-fallthrough petitions.
	legacyPetitionTools map[string]bool
	// discoveryOverlayDefs holds the resolved schemas projected for loop-scoped
	// discover_tool grants, rendered through the legacyPetitionTools channel.
	discoveryOverlayDefs map[string]map[string]interface{}
	// sqlDataReads counts query/read_table payloads that returned rows this
	// turn. sqlReadCoveredPlan is the plan those reads have already been
	// applied to. A later petition publishes a child plan and drops the
	// in-memory bit, so the count is applied again there. One read must not
	// close a second required business.data.read on the next snapshot.
	sqlDataReads       int
	sqlReadCoveredPlan string
	// legacyContinuationReaders marks the subset of legacyPetitionTools that
	// were installed to page a truncated auto_extract or a spilled tool
	// result. Only those overlay entries render the narrowed reader contract
	// (e.g. office restricted to read_document); an explicitly petitioned
	// name keeps its full host definition.
	legacyContinuationReaders map[string]bool
	// legacySurface is refreshed only when a complete replacement list is sent
	// to the model. It is never rebuilt from the registry, history, pins or
	// BaseTools, so a stale legacy response cannot execute a hidden function.
	legacySurface legacyToolSurface
	// legacyToolOutcome carries the structured outcome observed inside
	// executeToolWithoutSemanticSurface back to the outer executor. The shared
	// loop otherwise has only the rendered text, and successful-looking failure
	// prose (notably a CodingSubAgent failure report) is not authority that the
	// tool succeeded. Uncertain stays uncaptured authority: interactive pauses
	// and receipt-shaped results still use their existing text protocol. Tool
	// execution is synchronous on this callback, so the single-slot outcome is
	// consumed immediately by that call's outer result.
	legacyToolOutcomeMu sync.Mutex
	legacyToolOutcome   *sharedLegacyToolExecutionOutcome
	// skipHostAutoFileDelivery is set for ask_user / record_audio pauses so a
	// published PDF is not sent while the turn is still waiting on the user.
	skipHostAutoFileDelivery bool
	// semanticLookupEvidence is the last successful web lookup body (search or
	// fetch) in this turn. Host-owned generate_pdf and live-data render use it
	// when the model stops after a lookup.
	semanticLookupEvidence string
	// turnPublishedPDF is set only when document.generate.file publishes a
	// PDF artifact this turn, whether the model called it or the host flush
	// did. The 已生成 receipt describes that publication. Attaching a document
	// this task already produced is a delivery and must not set this flag.
	turnPublishedPDF bool
	llmCfg           corelib.MaclawLLMConfig
	// roleBase is the loop role before light or auxiliary routing. Post-tool
	// escalation upgrades this snapshot and must not reread the assistant profile.
	roleBase corelib.MaclawLLMConfig
	route    modelRouteDecision
	// phase is the inbound-turn routing posture. Legacy compatibility surfaces
	// are rebuilt at every actual model-request boundary using this same
	// host-owned posture; a predecessor's rendered definitions are never a
	// successor input.
	phase      agentLoopPhase
	onProgress tool.ProgressCallback
	// suppressToolProgress skips the legacy progress card when the semantic
	// path already published one for the same call. Trusted adapters such as
	// web_search never enter that legacy path, so they need the semantic card.
	suppressToolProgress bool
	onToken              llm.TokenCallback
	onNewRound           NewRoundCallback
	events               agentruntime.EventSink
	// eventsOnce resolves eventsLive once. The sink is fixed when the callback
	// is built, and OnToken runs on every streamed delta.
	eventsOnce    sync.Once
	eventsLive    bool
	eventScope    agentruntime.Scope
	eventOrdinal  atomic.Uint64
	eventSequence *atomic.Uint64
	eventErrMu    sync.Mutex
	eventErr      error
	maxIter       int
	// loopMaxAtStart is the parent ceiling when this turn began. A later
	// explicit raise is adopted. Restoring a smaller limit for the next
	// message does not shrink this turn.
	loopMaxAtStart int
	// iterationWaveSize is the largest wave this turn has already been given.
	iterationWaveSize int
	// appliedTurnCeiling is the explicit ceiling already installed in this
	// loop. A later refill must not be stopped by the same value.
	appliedTurnCeiling int
	httpClient         *http.Client
	escalated          bool
	// surfaceRefreshPending is set when the tool-driven route escalation changes
	// the endpoint, credentials, or context budget the prompt was built for.
	// A Hub hint-only upgrade does not set it. The core loop consumes the flag
	// before its following request.
	surfaceRefreshPending bool
	// petitionPromptReady is set when a petition rewrote the system prompt
	// because the child plan can no longer run under the light fence. The core
	// loop copies it into the conversation before the next request; an executed
	// tool later refreshes through surfaceRefreshPending as well.
	petitionPromptReady bool
	// semanticPetitionConsumed enforces the one-petition-per-class-per-turn
	// budget: the first admitted expansion of each class consumes it so a model
	// cannot ping-pong the host planner into repeated surface revisions. Lookup
	// (read-only retrieval legs) and effectful (shell/delegate problem-solving
	// legs) carry separate budgets — a PPT turn legitimately needs both a
	// photo lookup and a script runner, and one must not starve the other.
	semanticPetitionConsumed          bool
	semanticEffectfulPetitionConsumed bool
	// semanticPetitionDenied names that already failed expansion this turn.
	// An authority mismatch refunds the class budget so a different tool can
	// still petition, but the same name must not re-enter the planner.
	semanticPetitionDenied map[string]struct{}
	// discoveryCatalog is the installed skill and MCP petition rows for this
	// callback. The static directory cache does not include them.
	// A settled observation stays for the turn. A partial one is kept only
	// for the filter rewrite of the request that just took it. A failed
	// inventory is not kept. discoveryCatalogLoads counts observations.
	discoveryCatalogLoaded bool
	discoveryCatalogLoads  int
	discoveryCatalog       []semanticTurnDirectoryEntry
	// discoverySearchBodies are guided-skill results this tools_search call
	// already returned. The name is not a function on the next request.
	// The row must not say the name is unavailable.
	discoverySearchBodies        map[string]struct{}
	discoveryCatalogReuse        []semanticTurnDirectoryEntry
	discoveryCatalogReuseSet     bool
	discoveryCatalogReuseForSync bool
	// discoveryCatalogHold keeps one observation for the catalog reads
	// inside a single petition: admission, the grant, and the directory
	// rewrite. It is not the turn cache and not the filter rewrite.
	discoveryCatalogHold    int
	discoveryCatalogHeld    []semanticTurnDirectoryEntry
	discoveryCatalogHeldSet bool
	// semanticToolsSearchCalls counts idle/unproductive directory lookups (and
	// all lookups on non-discovery surfaces). On a Model Discovery surface,
	// calls that actually load a new tool via needs count against
	// semanticToolsSearchLoadCalls instead so multi-step tasks are not locked
	// out after 4 progressive tool loads.
	semanticToolsSearchCalls      int
	semanticToolsSearchLoadCalls  int
	semanticToolsSearchLastLoaded bool
	// discoveryUnmatchedObligation is a discovery tools_search whose needs
	// matched nothing. It stays set for the turn. discoveryCraftRan and
	// discoverySkillInstalled record that the extension path actually
	// executed, which is the only thing that opens local tools. A rejection
	// does not count: selection_not_authorized is what sent the picture turn
	// to dispatch.
	discoveryUnmatchedObligation bool
	// petitionInputUnbound is a directory name this tools_search could not
	// bind. The value is petitionInputUnboundMissing or
	// petitionInputUnboundAmbiguous. semanticToolsSearchRun clears it, and
	// the next search expands against the plan as it is now. A document
	// producer added in between publishes the name. Keeping the first
	// failure skipped that expansion after generate_pdf was already planned.
	petitionInputUnbound map[string]string
	// discoveryAdmitUnbound is the bind notes of the tools_search running
	// now. The page uses this list as its action when the search loaded
	// nothing else. It is not recovered by parsing the note text.
	discoveryAdmitUnbound   []string
	discoveryCraftRan       bool
	discoverySkillSearchRan bool
	discoverySkillInstalled bool
	// extensionHostSeen is the executor's outcome for the extension call
	// in progress. Install success is that outcome. A failure sentence such
	// as "GitHub skill import failed" is a finished call that installed nothing.
	extensionHostSeen bool
	extensionHostOK   bool
	// remoteAcquisitionPaths are files this turn saved from a remote fetch.
	// Paths saved after a catalog miss are research inputs, not the product
	// the workspace document scan publishes. Paths saved before that miss
	// were loaded by a needs list that matched, and they stay.
	remoteAcquisitionPaths []string
	// discoveryMissAcquisitionBase is the length of remoteAcquisitionPaths
	// at the moment the miss was recorded. Earlier fetches stay deliverable.
	discoveryMissAcquisitionBase int
	// knowledgeUnavailable caches this turn's knowledge-base probe: the
	// store cannot serve a search when it failed to open or holds no
	// sources. The catalog needs the answer on every page, so the SQLite
	// open happens once per loop.
	knowledgeUnavailable *bool
	// semanticToolsSearchShown records directory rows already returned this
	// turn. A later lookup whose rows are all in this set cannot change the
	// surface, so discovery closes instead of spending another model round.
	semanticToolsSearchShown map[string]struct{}
	// semanticToolsSearchClosed is set when the turn budget is spent. A
	// repeated directory does not set it: that call returns a short redirect,
	// and a later lookup that names a new row still answers.
	semanticToolsSearchClosed bool
	// semanticToolsSearchDirectives records each "call this listed name"
	// sentence already returned. A repeat of the same sentence closes
	// discovery. A different listed name is still delivered once, even when
	// its row was already inside an earlier unmatched-needs dump.
	semanticToolsSearchDirectives map[string]struct{}
	// semanticToolsSearchTails records the last line of each delivered
	// page. An unfiltered directory and a later miss share every row.
	// The miss tail is the skill-search step. Row identity alone drops it.
	semanticToolsSearchTails map[string]struct{}
	// semanticToolsSearchPetitions records the canonical needs sets a
	// discovery lookup already answered. A needs list is a petition, not a
	// directory re-read: the first request for a set must return its page
	// even when every row was listed earlier, because the header carries
	// this petition's outcome (load notes, skips, per-name refusals). Only
	// an exact repeat of a set that changed nothing is refused.
	semanticToolsSearchPetitions map[string]struct{}
	toolCalls                    int
	// Workflow pilot parity state. The coding implementation phase may finish
	// only after a successful delegate_task(coding_workflow) handoff; the
	// no-tool guard spends the same recovery prompts as the legacy loop.
	codingWorkflowDelegateDone   bool
	codingWorkflowDelegateFailed bool
	codingWorkflowNoToolNudges   int
	// workflowDocLast* is the latest doc-phase response observed by the core
	// loop. The buffer alone cannot distinguish legacy convergence condition 1
	// (one substantial complete response) from condition 2 (enough accumulated
	// output across iterations).
	workflowDocLastLen      int
	workflowDocLastComplete bool
	// moaPreset is set for the duration of one agent loop after /moa or auto arming.
	moaPreset *moa.ResolvedPreset
	moaAuto   bool
	// File delivery from send_file / send_to_im materialize (shared path only).
	deliveredPaths       []string
	fileMaterializeNanos int64
	filesForwarded       int
	// workspaceDocBaseline is the bound workspace's documents at turn start.
	// A file a later tool writes (PowerPoint export, slide render) is not the
	// generate_pdf registry artifact, so delivery never saw it.
	workspaceDocRoot              string
	workspaceDocBaseline          map[string]workspaceDocumentStamp
	workspaceDocBaselineAt        time.Time
	workspaceDocBaselineTruncated bool
	// screenshotImageKey holds the latest screenshot produced by the shared
	// loop. Unlike the legacy loop, the shared loop has no post-tool artifact
	// branch, so it must explicitly carry the image into the final IM response.
	screenshotImageKey string
	// semanticDeliveryImageKey is set only by the planned delivery selection
	// after a scoped ArtifactRef has been consumed by the artifact broker.
	semanticDeliveryImageKey string
	// semanticDeliveryFile* mirrors the image projection but carries a
	// broker-consumed document artifact. It is never model-supplied.
	semanticDeliveryFileData  string
	semanticDeliveryFileName  string
	semanticDeliveryFileMIME  string
	semanticDeliveryVoiceData string
	semanticDeliveryVoiceName string
	semanticDeliveryVoiceMIME string
	// semanticDeliverySlot is the latest current-channel attach kind
	// (image, file, or voice). An IM gateway sends that one item. Desktop
	// and TUI project every nonempty payload, so a later voice file is not
	// hidden by an earlier document.
	semanticDeliverySlot string
	// semanticPreparedDelivery is populated only by the adapter from a trusted
	// artifact binding. Coordinated execution commits it through
	// PrepareDeliveryAndComplete so a host-call result can never be durable
	// without its prepared delivery (or vice versa).
	semanticPreparedDelivery *tool.DeliveryRecord
	// semanticDelivery is the trusted durable record identity paired with the
	// ImageKey projection. A gateway must record accepted/unknown after its
	// actual transport attempt; the prepared ToolPlan selection cannot do so.
	semanticDelivery *semanticDeliveryProjection
	// currentChannelDeliveryStaged is set only after this turn has committed
	// a current-channel attach: the outbox row exists and the bytes are on
	// this callback. A later plan revision can hide that execution record.
	// The hop snapshot still treats artifact.deliver.current_channel as this
	// turn's own transport. Specified-target, mailbox confirmation, and a
	// delivery that never committed do not set it. stagedCurrentChannel*
	// remembers the payload that commit attached. A later delivery that
	// replaces those bytes is a different file, and the hop snapshot must
	// not keep retiring the earlier capability.
	currentChannelDeliveryStaged  bool
	stagedCurrentChannelNoted     bool
	stagedCurrentChannelFileData  string
	stagedCurrentChannelImageKey  string
	stagedCurrentChannelVoiceData string
	// rememberedCurrentChannelReceipts is every current-channel commit this
	// turn made. The callback keeps each payload, and settlement claims each
	// one whose bytes are still those bytes. The latest pointer alone would
	// leave the earlier document prepared forever.
	rememberedCurrentChannelReceipts []rememberedCurrentChannelReceipt
	// semanticCapturedImageKey is a short-lived handoff from the legacy handler
	// projection to its already-admitted semantic capture adapter. It is not
	// exposed to the model or attached to the gateway response.
	semanticCapturedImageKey string
	// semanticDeferFileMaterialize keeps a generate selection's [file_base64]
	// payload intact so the capability adapter can publish an ArtifactRef.
	// Delivery, not generate, is the only path that may attach file bytes to
	// the conversation response.
	semanticDeferFileMaterialize bool
	// semanticGoalClosedTurn is set by the trusted goal adapter when this call
	// landed a terminal goal update (complete/failed). The loop reads it into
	// the structured result so the working-state done-check knows the goal
	// closed; every semantic call clears it before executing.
	semanticGoalClosedTurn bool
	inputBreakdown         agent.LoopInputBreakdown
	// firstRequestBudgetApplied prevents a latency-oriented history cap from
	// constraining later tool rounds, which may legitimately need more context.
	firstRequestBudgetApplied bool
	// semanticHoldDependantIssue keeps generate_pdf from being issued in the
	// same assistant batch that just finished search. Same-family repeats are
	// still issued. Flash models call generate_pdf in parallel with web_search;
	// unlocking mid-batch lets the invented {query} payload reach Admission
	// and burn the one-shot grant.
	semanticHoldDependantIssue bool
	// semanticNeedDependantIssue is set when a selection completed during a
	// held batch and dependants still need IssueReady. Kept true across a
	// failed refresh so host flush can retry.
	semanticNeedDependantIssue bool
	// directoryAdmit caches one turn directory. The key is the classification,
	// not only the surface pointer: a nil surface can change intent without
	// replacing an object. tools_search asks once per inventory row.
	directoryAdmitKey string
	directoryAdmit    map[string]bool
	// Revision last incorporated by TransformConversation. Keeping this at the
	// conversation boundary (rather than the later HTTP-start boundary) closes
	// the race where steering arrives between transform and request creation.
	llmReplanRevision atomic.Int64
	// llmSteerRevision is the combined replan+supplement revision incorporated
	// by TransformConversation. Finalization seals against this so an accepted
	// additive supplement is never dropped by a final text response, while
	// LLMReplanRequested (interruptive only) keeps additive supplements from
	// cancelling or skipping in-flight work.
	llmSteerRevision atomic.Int64
	// dispatcherOnce builds the Phase 2 pilot ToolDispatcher at most once per
	// callback; dispatcher stays nil unless MACLAW_TOOL_DISPATCHER=on.
	dispatcherOnce sync.Once
	dispatcher     *agent.NameDispatcher
}

func sharedLoopUserFacingText(text string) string {
	return agentruntime.UserFacingText(text)
}

func (c *sharedAgentLoopCallbacks) OnLoopInputBreakdown(b agent.LoopInputBreakdown) {
	if c == nil {
		return
	}
	c.inputBreakdown = b
	if c.handler != nil {
		c.handler.noteContextWindowBreakdown(c.userID, b)
	}
}

// OnLLMUsageDetail receives the full provider round before OnLLMUsage so the
// capacity card carries this request's prompt-cache hit rate.
func (c *sharedAgentLoopCallbacks) OnLLMUsageDetail(round agent.TurnUsage) {
	if c == nil || c.handler == nil {
		return
	}
	c.handler.noteContextWindowCacheRate(c.userID, round)
}

func (c *sharedAgentLoopCallbacks) LoadWorkingState() *agent.WorkingState {
	if c == nil || c.loopCtx == nil {
		return nil
	}
	return agent.CloneWorkingState(c.loopCtx.ResumeWorkingState)
}

func (c *sharedAgentLoopCallbacks) SaveWorkingState(_ *agent.WorkingState) {
	// Carrier is pendingAskUser / pendingRecordAudio plus LoopContext.ResumeWorkingState.
}

func (c *sharedAgentLoopCallbacks) LoadSessionFacts() *agent.SessionFactOverlay {
	if c == nil {
		return nil
	}
	if c.loopCtx != nil && c.loopCtx.SessionFacts != nil {
		return agent.CloneSessionFactOverlay(c.loopCtx.SessionFacts)
	}
	if c.handler != nil {
		return c.handler.loadSessionFacts(c.userID)
	}
	return nil
}

func (c *sharedAgentLoopCallbacks) SaveSessionFacts(overlay *agent.SessionFactOverlay) {
	if c == nil {
		return
	}
	cloned := agent.CloneSessionFactOverlay(overlay)
	if c.loopCtx != nil {
		c.loopCtx.SessionFacts = cloned
	}
	if c.handler != nil {
		c.handler.storeSessionFacts(c.userID, cloned)
	}
}

func (c *sharedAgentLoopCallbacks) OnVerifiedSessionFact(fact agent.SessionFact) {
	if c == nil || c.handler == nil {
		return
	}
	c.handler.syncVerifiedFactToStores(c.userID, fact)
}

func (c *sharedAgentLoopCallbacks) LoadMemoryRetractions() *agent.MemoryRetraction {
	if c == nil || c.handler == nil {
		return nil
	}
	return c.handler.LoadMemoryRetractions()
}

// ActiveWorkingStateGoal projects only a this-turn-active horizon or
// goal-continuation objective. Leftover store/session goals stay hidden.
func (c *sharedAgentLoopCallbacks) ActiveWorkingStateGoal() string {
	if c == nil || c.handler == nil {
		return ""
	}
	if c.loopCtx != nil && strings.TrimSpace(c.loopCtx.HorizonRole) != "" {
		if g := c.handler.activeHorizonWorkingStateGoal(c.userID); g != "" {
			return g
		}
	}
	if c.effectivePlatform() == "goal-continuation" || isGoalSystemContinuation(c.userText) {
		return c.handler.activeContinuationWorkingStateGoal(c.userID)
	}
	return ""
}

// effectivePlatform prefers the pinned turn platform, then loop context.
func (c *sharedAgentLoopCallbacks) effectivePlatform() string {
	if c == nil {
		return ""
	}
	if p := strings.TrimSpace(c.platform); p != "" {
		return p
	}
	if c.loopCtx != nil {
		return runtimePlatformFromLoopContext(c.loopCtx)
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) GetLLMConfig() corelib.MaclawLLMConfig {
	return c.llmCfg
}

// RefreshLLMSelection implements agent.LLMSelectionRefresh. A retry keeps
// the model captured at turn start, including this task's model pin, unless
// the saved selection it resolves from has actually changed. Cancelling and
// sending again already resolves that selection; this makes the in-flight
// wait do the same, including a companion tab left retrying an unavailable
// model after the main window switched.
func (c *sharedAgentLoopCallbacks) RefreshLLMSelection(current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.handler == nil || c.handler.app == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	if strings.TrimSpace(c.roleBase.Model) == "" || strings.TrimSpace(c.roleBase.URL) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	// The MCP caller chose this pair for the round. A later change to the
	// desktop role is a different selection and must not replace it on retry.
	if c.roleBase.RouteSource == mcpCallerModelRoute {
		return corelib.MaclawLLMConfig{}, false
	}
	// Resolve the same base the turn started from: a task pin takes
	// precedence over the role assignment. Resolving only the role here made
	// a task pinned to its own model look like a saved-selection change when
	// that pin failed, so the retry adopted the global assistant model.
	// A failed reread must not fall through to the assistant profile. That
	// fallback is a different model for a background or computer-use turn,
	// and the retry would treat the failure as a person switching models.
	role := agentLoopLLMRole(c.handler, c.loopCtx)
	base, ok := c.handler.resolveAgentLoopRetryBaseLLMConfig(c.loopCtx, role)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	if !agent.LLMSelectionChanged(c.roleBase, base) {
		return corelib.MaclawLLMConfig{}, false
	}
	next, decision := c.handler.applyTurnModelRoute(base, c.userText, c.loopCtx, c.routeAttachments)
	if strings.TrimSpace(next.Model) == "" || strings.TrimSpace(next.URL) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	// If tools already escalated this turn, keep the new model on its
	// reasoning/escalated posture rather than downgrading back to a fast route.
	if c.escalated && !c.semanticLightLookup() && (decision.Task == string(llm.TaskFast) || decision.Task == string(llm.TaskSummary) || decision.Task == string(llm.TaskIntent) || decision.Source == "aux") {
		if upgraded := c.handler.escalateRoleConfig(base, next); strings.TrimSpace(upgraded.Model) != "" && strings.TrimSpace(upgraded.URL) != "" {
			next = upgraded
			decision.Task = string(llm.TaskReasoning)
			decision.Model = upgraded.Model
			decision.Provider = upgraded.ProviderName
			decision.Escalated = true
		}
	}
	// Remember the new baseline even when routing lands on the same endpoint,
	// so the rest of this wait does not resolve the profile again.
	c.roleBase = base
	if !agent.LLMSelectionChanged(current, next) {
		return corelib.MaclawLLMConfig{}, false
	}
	c.llmCfg = next
	c.route = decision
	if c.handler.app != nil {
		c.handler.app.recordLastModelRoute(c.route)
	}
	return next, true
}

// UsageTracker implements agent.UsageTrackerProvider: feeds genuine tool
// executions from the shared RunLoop into the host's usage tracker, closing
// the routing quality loop. The legacy IM loop records outcomes in its own
// machinery; the shared loop has no such layer and would otherwise stay silent.
func (c *sharedAgentLoopCallbacks) UsageTracker() *tool.UsageTracker {
	if c == nil || c.handler == nil {
		return nil
	}
	return c.handler.UsageTracker()
}

func (c *sharedAgentLoopCallbacks) RefreshLLMAuth(ctx context.Context) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.handler == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	prev := c.llmCfg
	next := c.handler.refreshLLMConfigAfterTokenErrorCtx(ctx, c.llmCfg)
	c.llmCfg = applyLLMAuthKey(c.llmCfg, next)
	return c.llmCfg, llmAuthKeyRotated(prev, c.llmCfg)
}

// AllowMoAFanOut implements agent.MoABudgetGate when the app tracks daily LLM budget.
func (c *sharedAgentLoopCallbacks) AllowMoAFanOut(nRefs int) (ok bool, reason string) {
	if c == nil || c.handler == nil || c.handler.app == nil {
		return true, ""
	}
	ct := c.handler.app.ohModules.costTracker
	if ct == nil || ct.BudgetLimit() <= 0 {
		return true, ""
	}
	need := moa.EstimateWaveMinUSD(nRefs)
	if ct.CanAfford(need) {
		return true, ""
	}
	lang := c.handler.imCommandResponseLang("")
	return false, fmt.Sprintf(pickUI(lang,
		"moa advisors skipped (daily budget low; need ~$%.4f, %s)",
		"今日预算不足，已跳过其他模型会诊（约需 $%.4f；%s）",
		"今日预算不足，已跳过其他模型会诊（约需 $%.4f；%s）"), need, ct.DailySummary())
}

// PrepareMoA implements agent.MoAHost for one-shot / sticky / allow_auto council turns.
func (c *sharedAgentLoopCallbacks) PrepareMoA(iteration int, toolsSeen bool, fanoutsRan int) (active bool, preset moa.ResolvedPreset, progress string) {
	if c == nil || c.handler == nil {
		return false, moa.ResolvedPreset{}, ""
	}
	// K9: kill switch must disable even if sticky was armed earlier in-session.
	if !moa.EnvAllows() {
		return false, moa.ResolvedPreset{}, ""
	}
	// First prepare of this loop: resolve arming source once and pin on callbacks.
	if c.moaPreset == nil {
		if c.handler.moaSessions != nil {
			if sess := c.handler.moaSessions.peek(c.userID); sess != nil && (sess.OneShot || sess.Sticky) {
				p := sess.Resolved
				c.moaPreset = &p
				if sess.OneShot && !sess.Sticky {
					c.handler.moaSessions.clearOneShot(c.userID)
				}
			}
		}
		// allow_auto: hard turns only (K13), when not already armed.
		if c.moaPreset == nil {
			if auto, ok := c.handler.tryPrepareMoAAuto(c.userText, c.route); ok {
				c.moaPreset = &auto
				c.moaAuto = true
			}
		}
	}
	if c.moaPreset == nil || !c.moaPreset.Enabled {
		return false, moa.ResolvedPreset{}, ""
	}
	// K16: MoA implies full prompt profile (no light).
	if c.CurrentPromptProfile().IsLight() {
		c.UpgradeLightPromptToFull("moa council")
	}
	n := len(c.moaPreset.References)
	lang := ""
	if c.handler != nil {
		lang = c.handler.imCommandResponseLang("")
	}
	progress = fmt.Sprintf(pickUI(lang, "consulting %d models…", "正在征询 %d 个其他模型…", "正在征询 %d 个其他模型…"), n)
	if c.moaAuto && iteration == 0 && fanoutsRan == 0 {
		progress = pickUI(lang, "auto multi-model: ", "难题自动多模型会诊：", "难题自动多模型会诊：") + progress
	}
	_ = toolsSeen
	return true, *c.moaPreset, progress
}

// CurrentPromptProfile implements agent.PromptProfileProvider for light-tool deny.
func (c *sharedAgentLoopCallbacks) CurrentPromptProfile() agent.PromptProfile {
	if c == nil || c.loopCtx == nil {
		return agent.PromptProfileFull
	}
	if c.loopCtx.Runtime.Execution.PromptIsLight() {
		return agent.PromptProfileLight
	}
	return agent.NormalizePromptProfile(c.loopCtx.Runtime.Execution.PromptProfile)
}

// IsToolAllowedForPromptProfile resolves live semantic grants to their
// immutable planned selections. The model-visible name is a transport lookup
// only: light-profile admission is made from the capability plan's effect and
// confirmation contract, so a name's spelling cannot create a policy hole.
func sessionCeilingSpentMessage() string {
	return "[system] This call did not run. The previous task's planned steps are already finished, and this turn did not open a new tool plan. Answer from results already in the conversation. Ask what to do next in this same chat. Do not hand the user a command. Do not claim this call succeeded."
}

// sessionCeilingTurnPrompt is the instruction for a turn that closed before
// any tool was listed. It must not name the refusal the model otherwise copies
// back to the user.
func sessionCeilingTurnPrompt() string {
	return "[system] This turn has no tools. The previous plan's steps are already finished, and this message did not open a new plan. Answer from results already in the conversation. Ask what to do next in this same chat. Do not hand the user a command."
}

func sessionTurnAnswerOnlyMessage() string {
	return "[system] This turn does not use tools. Answer the user directly. The open task is unchanged."
}

func (c *sharedAgentLoopCallbacks) sessionCeilingSpent() bool {
	return c != nil && c.loopCtx != nil && c.loopCtx.semanticSessionCeilingSpent
}

func (c *sharedAgentLoopCallbacks) sessionTurnAnswerOnly() bool {
	return c != nil && c.loopCtx != nil && c.loopCtx.semanticTurnAnswerOnly
}

func (c *sharedAgentLoopCallbacks) sessionTurnDeniesTools() bool {
	return c.sessionCeilingSpent() || c.sessionTurnAnswerOnly()
}

func (c *sharedAgentLoopCallbacks) sessionToolClosedMessage() string {
	if c.sessionCeilingSpent() {
		return sessionCeilingSpentMessage()
	}
	return sessionTurnAnswerOnlyMessage()
}

func (c *sharedAgentLoopCallbacks) IsToolAllowedForPromptProfile(name string, profile agent.PromptProfile) bool {
	if c.sessionTurnDeniesTools() {
		return false
	}
	if c != nil && !goalPlanPhaseAllowsTool(c.userText, name) {
		return false
	}
	// The companion's closed surface is decided here too, not only at
	// exposure: a companion question is often short enough to be routed onto
	// the light prompt, and the light allowlist knows nothing about these
	// host-owned names. Without this the model is shown pdf_render_page and
	// then told the tool is unavailable on this profile - promised, then
	// refused, which is exactly what the companion did before it had tools.
	if fileCompanionToolsDisabled(c.userID) {
		return isFileCompanionHostTool(name)
	}
	if c != nil && c.foregroundHandoffOnly() {
		return c.chatTaskHostTool(name)
	}
	if c != nil && c.chatTaskHostTool(name) {
		return true
	}
	if c != nil && c.semanticSurface != nil {
		resolved := c.semanticSurface.resolveFunctionName(name)
		// Admitted skill tools are not light-safe grants. The list already
		// contains them; refusing here is the "set PROFILE=full" reply
		// after the prompt told the model to call the skill.
		if c.skillAdmissionToolVisible(resolved) {
			return true
		}
		if resolved == semanticToolsSearchName {
			// The discovery meta-tool is host-executed and read-only; it has no
			// grant by design, so the grant lookup below can never admit it.
			return true
		}
		if c.groupDiscoveryRetrievalAllowed(resolved) {
			return true
		}
		if c.legacyPetitionAllows(resolved) {
			// Host-owned overlays (SQL inspect, truncated auto_extract continuation)
			// are not semantic grants but are admitted on this turn.
			return true
		}
		if _, ok := c.semanticSurface.grants[resolved]; !ok {
			// A semantic surface is closed: retired and invented names cannot
			// fall through to a legacy light-safe tool with a similar name,
			// including after a light→full prompt-budget upgrade.
			// An installed MCP tool the sidecar listed is already authorized.
			// The managed plan does not have to select it first. A light
			// profile does not know server__tool names, so this admission
			// is the same one IsToolAllowed and IsToolCallAllowed use.
			if c.listedInstalledMCPSidecar(name) {
				return true
			}
			// Check and ask are host tools on a closed surface. The light
			// allowlist is not reached from here, so admit them before the miss.
			if c.dataOntologyTurnAdmits(resolved) {
				return true
			}
			return false
		}
		if !profile.IsLight() {
			return true
		}
		// A project-task lookup stays on the light prompt, but the tools the
		// parent turn already rendered are part of this question. Denying them
		// here is how bash disappears after a restart even though it is listed.
		if c.loopCtx != nil && c.handler != nil && lookupContinuationCarriedGrant(c.loopCtx.Runtime.Execution, c.handler.parentExecutionTools(c.userID), resolved) {
			return true
		}
		return tool.GrantSelectionIsLightPromptSafe(c.semanticSurface.plan, c.semanticSurface.grants, resolved)
	}
	// A host-signed discovered MCP grant is on the legacy list. The light
	// allowlist does not know invoke_* names; refusing one here lists the
	// tool and then tells the model to set PROFILE=full. Write confirmation
	// and the external-effect receipt still run at execution.
	if c.discoveredMCPGrantNamed(name) {
		return true
	}
	if !profile.IsLight() {
		return true
	}
	if c.capabilityExtensionAllows(name) {
		return true
	}
	return agent.IsLightTurnToolAllowed(name)
}

// capabilityExtensionAllows is the closed pair published when the catalog has
// no built-in. A light prompt must not answer that pair with a profile upgrade.
func (c *sharedAgentLoopCallbacks) capabilityExtensionAllows(name string) bool {
	if c == nil || c.loopCtx == nil || strings.TrimSpace(c.loopCtx.capabilityExtensionReason) == "" {
		return false
	}
	switch strings.TrimSpace(name) {
	case "search_and_install_skill", "craft_tool":
		return true
	default:
		return false
	}
}

func (c *sharedAgentLoopCallbacks) lookupContinuationMayRepeat(name string) bool {
	if c == nil || c.loopCtx == nil {
		return false
	}
	var carried []string
	if c.handler != nil {
		carried = c.handler.parentExecutionTools(c.userID)
	}
	return lookupContinuationRepeatAllowed(c.loopCtx.Runtime.Execution, carried, name)
}

func (c *sharedAgentLoopCallbacks) semanticLightLookup() bool {
	return c != nil && c.semanticSurface != nil && c.CurrentPromptProfile().IsLight()
}

// IsToolAllowed keeps a governed semantic turn on its signed grants even after
// the execution profile is no longer light. Without this, light→full retry
// authorizes web_fetch/write_file by name, then ExecuteTool still rejects them.
// On a light profile, a grant is not enough: a mutating selection would pass
// this authorizer and then hit the core light deny ("set PROFILE=full"), which
// is the text that made the model ask the user to re-authorize tools.
func (c *sharedAgentLoopCallbacks) IsToolAllowed(name string) bool {
	if c.sessionTurnDeniesTools() {
		return false
	}
	if c != nil && !goalPlanPhaseAllowsTool(c.userText, name) {
		return false
	}
	// Same closed surface as IsToolAllowedForPromptProfile: what is published
	// and what may run are decided by one predicate, so a companion turn can
	// never be shown a tool the authorizer would then reject.
	if fileCompanionToolsDisabled(c.userID) {
		return isFileCompanionHostTool(name)
	}
	if c == nil || c.semanticSurface == nil {
		if c.chatTaskHostTool(name) {
			return true
		}
		if c.foregroundHandoffOnly() {
			return false
		}
		return true
	}
	requested := name
	name = c.semanticSurface.resolveFunctionName(name)
	if handled, allowed, _ := c.contentRetrievalGate(name); handled {
		return allowed
	}
	if c.foregroundHandoffOnly() {
		return c.chatTaskHostTool(name)
	}
	if name == semanticToolsSearchName || c.chatTaskHostTool(name) {
		return true
	}
	if semanticSurfaceIsModelDiscovery(c.semanticSurface) && modelDiscoveryExtensionName(name) {
		return true
	}
	// Group retrieval is listed and executed without a semantic grant. Leaving
	// it to the grant check drops memory and knowledge_search from the request
	// after the discovery list just added them.
	if c.groupDiscoveryRetrievalAllowed(name) {
		return true
	}
	// Admitted skill tools are part of this request, including a file tool
	// the planner already granted. The light allowlist would otherwise drop
	// bash after the prompt required that workflow. A lookup that did not
	// admit a skill still fails the light grant check below.
	if c.skillAdmissionToolVisible(name) {
		return true
	}
	if c.legacyPetitionAllows(name) {
		return true
	}
	if _, ok := c.semanticSurface.grants[name]; !ok {
		// The sidecar published this installed MCP tool for this request.
		// Installation authorized it. A light turn must not hide it, and a
		// managed sibling is the wrong path for a name the plan never granted.
		// A spent-but-still-live sidecar grant stays allowed here so ExecuteTool
		// can return the hop-fence message. A retired-only name does not.
		if c.listedInstalledMCPSidecar(requested) {
			return true
		}
		if c.dataOntologyTurnAdmits(name) {
			return true
		}
		// A light turn cannot run the download, so do not publish a sibling
		// that this check would then reject. authorizeLoopTool hits this
		// before IsToolCallAllowed; opening the next sibling here is what
		// lets the call the model just made run past the published wave.
		if c.loopCtx != nil && c.loopCtx.Runtime.Execution.PromptIsLight() && !c.lookupContinuationMayRepeat(name) {
			return false
		}
		if !c.openNextRepeatSibling(name) {
			return false
		}
		if _, ok := c.semanticSurface.grants[name]; !ok {
			return false
		}
	}
	if c.loopCtx != nil && c.loopCtx.Runtime.Execution.PromptIsLight() {
		return c.IsToolAllowedForPromptProfile(name, agent.PromptProfileLight)
	}
	return true
}

// openNextRepeatSibling publishes one more invocation when a repeatable
// tool's current wave is spent and the model asks for another call. The
// user does not have to send a new message. One-shot tools stay denied.
func (c *sharedAgentLoopCallbacks) openNextRepeatSibling(name string) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	// The model says ssh. The table may have stored the host adapter.
	// An exact key still wins inside the lookup.
	retired, ok := semanticRetiredGrantForName(c.semanticSurface, name)
	// A successful call marks the selection completed. A settled failure, such
	// as the host stopping its wait, spends the attempt without that mark.
	// Either way the command is finished and the task may still need another.
	// An unknown outcome does not: the command may still be running.
	// Cancellation and a stale binding spent the attempt and must not list
	// the next command. The retire path uses the same rule.
	if !ok || !repeatSelectionSpent(c.semanticSurface, retired.SelectionID) || !selectionSpentListsNext(c.semanticSurface, retired.SelectionID) {
		return false
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, retired.SelectionID)
	if !found {
		return false
	}
	// A previous attempt may already have stored the next sibling and then
	// failed to issue it. Appending again would pile unused nodes while the
	// call still fails. AppendRepeatSibling itself rejects one-shot families.
	if _, pending := pendingDownloadSibling(c.semanticSurface, selection); !pending {
		updated, err := c.storeNextRepeatSibling(retired.SelectionID, false)
		if err != nil {
			return false
		}
		c.semanticSurface.plan = updated
	}
	if _, err := refreshSemanticCallSurface(c.semanticSurface); err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		log.Printf("[semantic] repeat wave issue failed: %v", err)
		return false
	}
	_, live := c.semanticSurface.grants[name]
	return live
}

// OpenNextRepeatWave implements agent.RepeatWaveOpener. A remote command
// whose published wave is spent is still the same user task; the next call
// is listed instead of ending the turn.
func (c *sharedAgentLoopCallbacks) OpenNextRepeatWave(name string) bool {
	// Computer use, or a handoff that already succeeded, has collapsed this
	// request to the host tools. Reopening write_file or ssh would nudge a
	// call the list no longer allows. A call count does not.
	if c.foregroundHandoffOnly() && !c.chatTaskHostTool(strings.TrimSpace(name)) {
		return false
	}
	// The next call is already on this turn's list. Do not append another
	// node, and do not treat the listed tool as a spent quota.
	if c != nil && c.semanticSurface != nil {
		if _, live := c.semanticSurface.grants[name]; live {
			return true
		}
	}
	return c.openNextRepeatSibling(name)
}

// IdenticalSuccessIsPoll implements agent.RepeatObservation. A commit
// capability has already applied these arguments when the receipt matches.
// Shell, read, search, and desktop control stay polls.
func (c *sharedAgentLoopCallbacks) IdenticalSuccessIsPoll(name string) bool {
	// A spilled page does not change between calls. Classifying it as a poll
	// keeps an identical success out of the commit stop, and the model repeats
	// the same handle until the iteration cap.
	if agent.ImmutableToolResultRead(strings.TrimSpace(name)) {
		return false
	}
	if c == nil || c.semanticSurface == nil {
		return true
	}
	name = strings.TrimSpace(name)
	grant, ok := c.semanticSurface.grants[name]
	if !ok {
		grant, ok = c.semanticSurface.retiredGrants[name]
	}
	if !ok {
		return true
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !found {
		return true
	}
	return !tool.CommittedRepeatCapability(selection.FitProof.MatchedCapability)
}

// storeNextRepeatSibling appends one sibling and keeps the route plan aligned
// with the in-memory plan. A route left on the old plan rejects the next
// grant as a binding mismatch, and the tool drops off the list.
func (c *sharedAgentLoopCallbacks) storeNextRepeatSibling(selectionID string, observation bool) (tool.ToolPlan, error) {
	if c == nil || c.semanticSurface == nil {
		return tool.ToolPlan{}, fmt.Errorf("repeat sibling unavailable")
	}
	surface := c.semanticSurface
	now := time.Now().UTC()
	if surface.coordinator != nil {
		if observation {
			return surface.coordinator.AppendObservationFollowUp(surface.scope, selectionID, now)
		}
		return surface.coordinator.AppendRepeatSibling(surface.scope, selectionID, now)
	}
	if surface.routeState != nil {
		return tool.PersistRepeatSibling(surface.routeState, surface.scope, selectionID, now, observation)
	}
	var updated tool.ToolPlan
	var opened bool
	if observation {
		updated, _, opened = tool.AppendObservationFollowUp(surface.plan, selectionID)
	} else {
		updated, _, opened = tool.AppendRepeatSibling(surface.plan, selectionID)
	}
	if !opened {
		if observation {
			return tool.ToolPlan{}, fmt.Errorf("schedule observation follow-up unavailable")
		}
		return tool.ToolPlan{}, fmt.Errorf("repeat sibling unavailable")
	}
	return updated, nil
}

func repeatSelectionSpent(surface *semanticCallSurface, selectionID string) bool {
	if surface == nil || strings.TrimSpace(selectionID) == "" {
		return false
	}
	if surface.completed[selectionID] {
		return true
	}
	if surface.executor == nil {
		return false
	}
	// The record is read under the scope it was written under. A selection
	// an earlier surface of this turn retired was written under that
	// surface's scope; reading it here would find no record, and a missing
	// record reads as "not spent".
	record, err := surface.executor.Execution(semanticRetiredRecordScopeForSelection(surface, selectionID), selectionID)
	if err != nil {
		return false
	}
	return record.State == tool.PlanExecutionFailed
}

// selectionSpentListsNext reports a finished iterative node whose next
// sibling may be listed. A completed success may. A PlanExecutionFailed
// record may only when the command itself finished. Cancellation and a
// stale binding do not, matching SettledIterativeListingAllowed.
// Unknown stays false: the command may still be running.
func selectionSpentListsNext(surface *semanticCallSurface, selectionID string) bool {
	if surface == nil || strings.TrimSpace(selectionID) == "" {
		return false
	}
	if surface.completed[selectionID] {
		return true
	}
	if surface.executor == nil {
		return false
	}
	// The record is read under the scope it was written under, for the
	// same reason as repeatSelectionSpent.
	record, err := surface.executor.Execution(semanticRetiredRecordScopeForSelection(surface, selectionID), selectionID)
	if err != nil || record.State != tool.PlanExecutionFailed {
		return false
	}
	return tool.SettledIterativeListingAllowed(tool.SelectionExecutionResult{ReasonCode: record.ReasonCode})
}

func pendingDownloadSibling(surface *semanticCallSurface, prototype tool.PlannedSelection) (string, bool) {
	if surface == nil {
		return "", false
	}
	family := tool.SelectionRepeatFamily(prototype)
	if family == "" {
		return "", false
	}
	for _, selection := range surface.plan.Selections {
		if !tool.SelectionInRepeatFamily(selection, family) {
			continue
		}
		// Retire leaves completed unset so a dependant does not become ready.
		// A PlanExecutionFailed record is still finished. The refresh treats
		// that same record as already issued, so this walk must not hand the
		// finished node back as the one waiting for a grant. Unknown,
		// awaiting-receipt, and a missing record stay candidates: the command
		// may still be running.
		if selectionIssuedOrSpent(surface, selection.ID) {
			continue
		}
		if !pendingRepeatSelectionReady(surface, selection) {
			continue
		}
		return selection.ID, true
	}
	return "", false
}

func pendingRepeatSelectionReady(surface *semanticCallSurface, selection tool.PlannedSelection) bool {
	for _, requirement := range selection.Requires {
		if !surface.completed[requirement] {
			return false
		}
	}
	return true
}

// selectionIssuedOrSpent reports a family node that is not waiting for its
// first issue. materialized is the issue bit. repeatSelectionSpent is the
// finish bit: completed, or a durable PlanExecutionFailed. Those two facts
// are recorded apart, and either one means this node is not the next command.
func selectionIssuedOrSpent(surface *semanticCallSurface, selectionID string) bool {
	if surface == nil {
		return false
	}
	return surface.materialized[selectionID] || repeatSelectionSpent(surface, selectionID)
}

// IsToolCallAllowed performs only current-surface intake checks. Historical
// invoke_* names are rejected by IsToolAllowed; no payload shape can translate
// one into a grant from this request.
func (c *sharedAgentLoopCallbacks) IsToolCallAllowed(name, argsJSON string) (bool, string) {
	if c.sessionTurnDeniesTools() {
		return false, c.sessionToolClosedMessage()
	}
	// A legacy turn has no semantic surface. The handoff still applies there:
	// returning true used to let a fallback catalog run bash after the budget.
	if c != nil && c.chatTaskHandoffAlreadySent() && strings.TrimSpace(name) == chatTaskToolDispatch {
		return false, chatTaskAlreadyHandedOffMessage
	}
	if c != nil && c.foregroundHandoffOnly() && !c.chatTaskHostTool(name) {
		return false, c.chatTaskHandoffAdmissionMessage()
	}
	// The content ladder owns this call before host controls and discovery
	// presets. Otherwise dispatch_background_task and craft_tool run first,
	// and the turn never opens memory or the knowledge base. A discovery call
	// that loads only a knowledge writer is the language-independent exception.
	resolved := strings.TrimSpace(name)
	if c != nil && c.semanticSurface != nil {
		resolved = c.semanticSurface.resolveFunctionName(name)
	}
	if handled, allowed, reason := c.contentRetrievalGateCall(resolved, argsJSON); handled {
		return allowed, reason
	}
	// Page-reader substitutes stay closed until web_fetch is granted. craft_tool
	// is already on the discovery list, so the extension allow below would
	// otherwise let a script read the URL. After the grant, only an HTTP-client
	// shell command stays closed: git clone and local commands remain bash.
	if c.discoverySuppliedURLFetchPending() && discoveryURLReadSubstitute(resolved) {
		return false, webFetchSuppliedURLCallMessage(c.userText)
	}
	if reason := shellPublicURLFetchRejectReason(resolved, argsJSON); reason != "" {
		// The legal call is web_fetch of the address in this command.
		// Repeating the user's original address here drops a later page
		// (the raw README, a design doc) the command was actually reading.
		if urls := publicHTTPURLs(bashCommandArg(argsJSON)); len(urls) > 0 {
			return false, webFetchURLCallMessage(urls)
		}
		return false, reason
	}
	if c != nil && semanticSurfaceIsModelDiscovery(c.semanticSurface) && !c.discoveryUnmatchedObligation {
		webFetchGranted := c.semanticGrantNamed("web_fetch") || c.toolOnCurrentRequestSurface("web_fetch")
		if reason := craftToolPublicURLFetchRejectReason(resolved, argsJSON, webFetchGranted, c.fileWriteDiscoveryLoader()); reason != "" {
			return false, reason
		}
	}
	// A command that writes file bytes is fs.write.local, not the shell.
	// The shell grant stays for git, a compiler, and local commands. On
	// Windows that shell is cmd.exe, so python -c and a redirection are
	// not how a passage is edited. The model names write_file itself.
	writeGranted := c != nil && (c.semanticGrantNamed("write_file") || c.toolOnCurrentRequestSurface("write_file"))
	// edit_file is not on the function list. A model that calls the row
	// name anyway never reaches the write grant. Say which call to make.
	if c != nil && semanticSurfaceIsModelDiscovery(c.semanticSurface) && discoveryFileEditAlias(resolved) {
		return false, discoveryFileEditAliasDenyReason(resolved, writeGranted)
	}
	// A legacy request may list edit_file, so only redirect names a published
	// request surface does not carry. A direct host invocation without a
	// snapshot keeps the legacy allow-all behavior. The body is the same
	// guidance the discovery alias gets, with this surface's real discovery
	// entry.
	if c != nil && c.semanticSurface == nil && c.legacySurface.HasSnapshot() && discoveryFileEditAlias(resolved) && !c.toolOnCurrentRequestSurface(resolved) {
		return false, legacyFileEditAliasDenyReason(resolved, writeGranted, c.fileWriteDiscoveryLoader())
	}
	if reason := shellWorkspaceFileEditRejectReasonWithLoader(resolved, argsJSON, writeGranted, c.fileWriteDiscoveryLoader()); reason != "" {
		return false, reason
	}
	if rejected := c.discoveryDispatchRejection(name); rejected != "" {
		return false, strings.TrimPrefix(rejected, "[system rejected] ")
	}
	if c != nil && c.chatTaskHostTool(name) {
		return true, ""
	}
	// A host procedure admitted on a vision fallthrough has no semantic
	// surface. Lookup substitutes still have to stay closed until that
	// procedure runs; the nil-surface allow-all used to skip this check.
	if c != nil {
		if blocked, reason := c.skillSubstituteBlocked(resolved); blocked {
			return false, reason
		}
	}
	if c == nil || c.semanticSurface == nil {
		return true, ""
	}
	if resolved == semanticToolsSearchName || c.chatTaskHostTool(resolved) {
		return true, ""
	}
	// Exposure and execution are one predicate. IsToolAllowed already admits
	// the discovery preset. Stopping here used to list craft_tool and
	// search_and_install_skill, then refuse the call with an empty policy
	// reason, so the model never searched or ran the fallback program.
	if semanticSurfaceIsModelDiscovery(c.semanticSurface) && modelDiscoveryExtensionName(resolved) {
		return true, ""
	}
	if c.groupDiscoveryRetrievalAllowed(resolved) {
		return true, ""
	}
	// The planner never grants an admitted skill. Leaving the name to the
	// grant check rejected the call after the tool list had offered it, so
	// the model fell through to generate_pdf or bash and the skill never ran.
	if c.admittedSkillHostCall(resolved) {
		return true, ""
	}
	if c.legacyPetitionAllows(resolved) {
		return true, ""
	}
	if _, ok := c.semanticSurface.grants[resolved]; !ok {
		// Exposure and execution are one predicate. listedInstalledMCPSidecar
		// is what keeps the name on the model request; denying it here
		// listed the name and then refused the call before
		// executeDiscoveredMCPGrant. The hop fence and the request epoch
		// still run at execution. A retired-only name is not a live grant.
		if c.listedInstalledMCPSidecar(name) {
			return true, ""
		}
		if c.dataOntologyTurnAdmits(resolved) {
			return true, ""
		}
		reason := strings.TrimSpace(c.ToolDenialMessage(name))
		return false, strings.TrimPrefix(reason, "Error: ")
	}
	if reason := c.semanticIntakeRejectReason(resolved, argsJSON); reason != "" {
		return false, reason
	}
	return true, ""
}

// semanticIntakeRejectReason is Intake, not Admission. Placeholder download
// URLs and thin generate_pdf args must not reach Coordinator.Reject and burn
// the grant the rest of the face still needs.
func (c *sharedAgentLoopCallbacks) semanticIntakeRejectReason(name, argsJSON string) string {
	if c == nil || c.semanticSurface == nil {
		return ""
	}
	if reason := c.invalidHostOwnedGenerateArgsReason(name, argsJSON); reason != "" {
		return reason
	}
	if reason := c.fileDeleteIntakeReason(name, argsJSON); reason != "" {
		return reason
	}
	if reason := c.mailboxIntakeRejectReasonForName(name, argsJSON); reason != "" {
		return reason
	}
	grant, ok := c.semanticSurface.grants[name]
	if !ok {
		return ""
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !found || !semanticOptionalURLSelection(selection, grant.AdapterName) {
		return ""
	}
	return semanticPlaceholderRemoteURLIntakeReason(name, argsJSON)
}

// invalidHostOwnedGenerateArgsReason is Intake, not Admission. A parallel
// generate_pdf {query} must not reach Coordinator.Reject and burn the grant
// the host tail still needs after search.
func (c *sharedAgentLoopCallbacks) invalidHostOwnedGenerateArgsReason(name, argsJSON string) string {
	if c == nil || c.semanticSurface == nil {
		return ""
	}
	grant, ok := c.semanticSurface.grants[name]
	if !ok {
		return ""
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok {
		return ""
	}
	if grant.AdapterName != "generate_pdf" && !hostOwnedGenerateSelection(selection) {
		return ""
	}
	if semanticGeneratePDFArgsTooThin(argsJSON) {
		return hostOwnedGeneratePDFInvalidArgsReason
	}
	if _, err := c.semanticCanonicalArguments(selection, argsJSON); err == nil {
		return ""
	}
	return hostOwnedGeneratePDFInvalidArgsReason
}

const hostOwnedGeneratePDFInvalidArgsReason = "generate_pdf arguments are invalid. Call generate_pdf once with Markdown content and optional title only; do not pass query/path/output and do not ask the user to re-authorize tools."

// fileDeleteIntakeReason is Intake, not Admission. A missing path, a directory,
// or a path that leaves the workspace must not reach the executor and retire
// the one-shot delete_file grant. The model can correct the path and call again.
func (c *sharedAgentLoopCallbacks) fileDeleteIntakeReason(name, argsJSON string) string {
	if c == nil || c.handler == nil || c.semanticSurface == nil {
		return ""
	}
	grant, ok := c.semanticSurface.grants[name]
	if !ok {
		return ""
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok || selection.FitProof.MatchedCapability != tool.CapabilityFSDeleteLocal {
		return ""
	}
	canonical, err := c.semanticCanonicalArguments(selection, argsJSON)
	if err != nil {
		return err.Error()
	}
	var args map[string]interface{}
	if json.Unmarshal(canonical.CanonicalJSON, &args) != nil {
		return "trusted_file_delete_arguments_rejected"
	}
	path, err := semanticTrustedFileDeleteArgsAllowed(args)
	if err != nil {
		return err.Error()
	}
	if _, err := fileDeleteTargetReady(trustedPrincipalBoundWorkspace(c.handler, c.semanticPrincipalID()), path); err != nil {
		return err.Error()
	}
	return ""
}

func semanticUnissuedGeneratePDFDenial(c *sharedAgentLoopCallbacks, name string) string {
	if c == nil || c.semanticSurface == nil || strings.TrimSpace(name) != "generate_pdf" {
		return ""
	}
	surface := c.semanticSurface
	if _, grant := soleLiveSemanticGrantByAdapter(surface, "generate_pdf"); grant.Token != "" {
		return ""
	}
	if semanticRetiredGeneratePDF(surface) {
		return "Error: generate_pdf was already used this turn. Answer from the published artifact; do not retry generate_pdf and do not ask the user to re-authorize tools."
	}
	return c.plannedSuccessorDenial("generate_pdf", tool.CapabilityID("document.generate.file"))
}

// plannedToolNotYetListedMessage is for a successor whose unfinished
// requirements are selections that are ready now. predecessors are the
// model-facing names of those listed steps. Without one, the sentence stays
// generic: several tools can be listed, and only the predecessor unlocks this
// name.
func plannedToolNotYetListedMessage(name string, predecessors []string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	step := "Call a tool that is listed now."
	if joined := joinListedNames(predecessors); joined != "" {
		step = "Call " + joined + " now."
	}
	return fmt.Sprintf("Error: tool %q is planned for this turn but is not listed yet. %s After that succeeds, %q appears on the next request in this same reply; call it then. Do not tell the user the tool is missing and do not ask the user to re-authorize tools.", name, step, name)
}

// plannedToolHeldForNextRequestMessage is for a document generate grant whose
// predecessor already finished, withheld only until this tool batch commits.
// Telling the model to call another listed tool here starts a second lookup.
func plannedToolHeldForNextRequestMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("Error: tool %q is planned for this turn but is held until this response's other tool calls finish. It appears on the next request in this same reply; call it then. Do not call it again before it is listed, do not tell the user the tool is missing, and do not ask the user to re-authorize tools.", name)
}

// plannedToolListedAfterEarlierStepsMessage is for a successor still behind a
// selection that is itself not ready. Promising it on the next request would
// name the wrong step: delivery waits on generate, and generate is still
// waiting on lookup.
func plannedToolListedAfterEarlierStepsMessage(name string, callNow, nextRequest []string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	quoted := fmt.Sprintf("%q", name)
	// Name the successor explicitly. "After that name is listed" is read as the
	// predecessor, and web_search is already listed, so the model calls send_file
	// immediately.
	var step string
	switch {
	case len(callNow) > 0 && len(nextRequest) > 0:
		step = "Call " + joinListedNames(callNow) + " now. After that succeeds, " + joinListedNames(nextRequest) + " appears on the next request. Call " + quoted + " only after " + quoted + " is listed."
	case len(callNow) > 0:
		step = "Call " + joinListedNames(callNow) + " now. Call " + quoted + " only after " + quoted + " is listed."
	case len(nextRequest) > 0:
		step = joinListedNames(nextRequest) + " appears on the next request; call it then. Call " + quoted + " only after " + quoted + " is listed."
	default:
		step = "Call a tool that is listed now. Call " + quoted + " only after " + quoted + " is listed."
	}
	return fmt.Sprintf("Error: tool %q is planned for this turn but is not listed yet. Earlier planned steps are still unfinished. %s Do not tell the user the tool is missing and do not ask the user to re-authorize tools.", name, step)
}

func joinListedNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("%q", names[0])
	default:
		quoted := make([]string, len(names))
		for i, name := range names {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		return strings.Join(quoted[:len(quoted)-1], ", ") + " and " + quoted[len(quoted)-1]
	}
}

type predecessorNames struct {
	callNow     []string
	nextRequest []string
}

// predecessorNamesFor splits blockers into tools the model can call on this
// request and tools that are ready in the plan but not listed yet. A held
// generate_pdf is the second kind: delivery must not be told that send_file
// itself appears on the next request.
func (c *sharedAgentLoopCallbacks) predecessorNamesFor(capability tool.CapabilityID) predecessorNames {
	return c.predecessorNamesForTarget(semanticPetitionTarget{Capability: capability}, "")
}

func (c *sharedAgentLoopCallbacks) predecessorNamesForTarget(target semanticPetitionTarget, selfName string) predecessorNames {
	var out predecessorNames
	if c == nil || c.semanticSurface == nil || target.Capability == "" {
		return out
	}
	surface := c.semanticSurface
	ready := map[string]struct{}{}
	for _, selection := range surface.plan.ReadySelections(surface.completed) {
		ready[selection.ID] = struct{}{}
	}
	byID := map[string]tool.PlannedSelection{}
	for _, selection := range surface.plan.Selections {
		if selection.ID != "" {
			byID[selection.ID] = selection
		}
	}
	seenNow := map[string]struct{}{}
	seenNext := map[string]struct{}{}
	self := strings.TrimSpace(selfName)
	if self == "" {
		self = stablePetitionName(target.Capability)
	}
	noteNext := func(name string) {
		if name == "" || name == self {
			return
		}
		if _, dup := seenNext[name]; dup {
			return
		}
		seenNext[name] = struct{}{}
		out.nextRequest = append(out.nextRequest, name)
	}
	var walk func(selection tool.PlannedSelection, depth int)
	walk = func(selection tool.PlannedSelection, depth int) {
		if depth > 8 {
			return
		}
		for _, requirement := range selection.Requires {
			requirement = strings.TrimSpace(requirement)
			if requirement == "" || surface.completed[requirement] {
				continue
			}
			if _, ok := ready[requirement]; ok && c.selectionIsListed(requirement) {
				if name := grantNameForSelection(surface, requirement); name != "" {
					if _, dup := seenNow[name]; !dup {
						seenNow[name] = struct{}{}
						out.callNow = append(out.callNow, name)
					}
				}
				continue
			}
			next, ok := byID[requirement]
			if !ok {
				continue
			}
			if _, isReady := ready[requirement]; isReady && c.semanticHoldDependantIssue && tool.DocumentGenerateSelection(next) {
				noteNext(stablePetitionName(next.FitProof.MatchedCapability))
			}
			if c.selectionUnlocksAfterListed(next, ready) {
				noteNext(stablePetitionName(next.FitProof.MatchedCapability))
			}
			walk(next, depth+1)
		}
	}
	for _, selection := range surface.plan.Selections {
		if !semanticSelectionMatchesPetitionTarget(selection, target) || surface.completed[selection.ID] {
			continue
		}
		walk(selection, 0)
	}
	sort.Strings(out.callNow)
	sort.Strings(out.nextRequest)
	return out
}

// selectionUnlocksAfterListed reports a selection whose unfinished
// requirements are all tools already on this request. That selection is what
// the next request can list; the caller's own name stays out of that set.
func (c *sharedAgentLoopCallbacks) selectionUnlocksAfterListed(selection tool.PlannedSelection, ready map[string]struct{}) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	completed := c.semanticSurface.completed
	sawListed := false
	for _, requirement := range selection.Requires {
		requirement = strings.TrimSpace(requirement)
		if requirement == "" || completed[requirement] {
			continue
		}
		if _, ok := ready[requirement]; ok && c.selectionIsListed(requirement) {
			sawListed = true
			continue
		}
		return false
	}
	return sawListed
}

func (c *sharedAgentLoopCallbacks) selectionIsListed(selectionID string) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	name := grantNameForSelection(c.semanticSurface, selectionID)
	if name == "" {
		return false
	}
	if rendered := c.semanticSurface.rendered; rendered != nil && !rendered[name] {
		return false
	}
	return true
}

func stablePetitionName(capability tool.CapabilityID) string {
	found := ""
	for name, id := range semanticPetitionableCapabilities {
		if id != capability {
			continue
		}
		if found == "" || len(name) < len(found) || (len(name) == len(found) && name < found) {
			found = name
		}
	}
	return found
}

func grantNameForSelection(surface *semanticCallSurface, selectionID string) string {
	if surface == nil {
		return ""
	}
	for name, grant := range surface.grants {
		if grant.SelectionID == selectionID && strings.TrimSpace(grant.Token) != "" && strings.TrimSpace(name) != "" {
			return name
		}
	}
	return ""
}

type successorWait int

const (
	successorWaitNone successorWait = iota
	successorWaitLater
	successorWaitImmediate
	successorWaitHeld
)

func (c *sharedAgentLoopCallbacks) plannedSuccessorDenial(name string, capability tool.CapabilityID) string {
	return c.plannedSuccessorDenialForTarget(name, semanticPetitionTargetFor(name, capability))
}

func (c *sharedAgentLoopCallbacks) plannedSuccessorDenialForTarget(name string, target semanticPetitionTarget) string {
	switch c.plannedSuccessorWaitForTarget(target) {
	case successorWaitHeld:
		return plannedToolHeldForNextRequestMessage(name)
	case successorWaitImmediate:
		return plannedToolNotYetListedMessage(name, c.predecessorNamesForTarget(target, name).callNow)
	case successorWaitLater:
		names := c.predecessorNamesForTarget(target, name)
		return plannedToolListedAfterEarlierStepsMessage(name, names.callNow, names.nextRequest)
	default:
		return ""
	}
}

// plannedSuccessorWait distinguishes a successor the next request can list
// from one still behind another unfinished selection. Confirmation and any
// other non-selection requirement keep the generic absence denial.
func (c *sharedAgentLoopCallbacks) plannedSuccessorWait(capability tool.CapabilityID) successorWait {
	return c.plannedSuccessorWaitForTarget(semanticPetitionTarget{Capability: capability})
}

func (c *sharedAgentLoopCallbacks) plannedSuccessorWaitForTarget(target semanticPetitionTarget) successorWait {
	if c == nil || c.semanticSurface == nil || target.Capability == "" {
		return successorWaitNone
	}
	surface := c.semanticSurface
	ready := map[string]struct{}{}
	for _, selection := range surface.plan.ReadySelections(surface.completed) {
		ready[selection.ID] = struct{}{}
	}
	known := map[string]struct{}{}
	for _, selection := range surface.plan.Selections {
		if selection.ID != "" {
			known[selection.ID] = struct{}{}
		}
	}
	wait := successorWaitNone
	for _, selection := range surface.plan.Selections {
		if !semanticSelectionMatchesPetitionTarget(selection, target) || surface.completed[selection.ID] {
			continue
		}
		next := successorWaitNone
		if _, isReady := ready[selection.ID]; isReady {
			if c.semanticHoldDependantIssue && tool.DocumentGenerateSelection(selection) {
				next = successorWaitHeld
			}
		} else {
			next = c.selectionWait(known, ready, selection.Requires)
		}
		if next > wait {
			wait = next
		}
	}
	return wait
}

func (c *sharedAgentLoopCallbacks) selectionWait(known, ready map[string]struct{}, requires []string) successorWait {
	completed := map[string]bool(nil)
	if c != nil && c.semanticSurface != nil {
		completed = c.semanticSurface.completed
	}
	sawReady := false
	sawUnready := false
	for _, requirement := range requires {
		requirement = strings.TrimSpace(requirement)
		if requirement == "" || completed[requirement] {
			continue
		}
		if _, ok := known[requirement]; !ok {
			return successorWaitNone
		}
		// Ready in the plan is not enough. A held generate_pdf is ready and
		// still absent from this request, so delivery must not treat it as the
		// step the model can finish right now.
		if _, ok := ready[requirement]; ok && c.selectionIsListed(requirement) {
			sawReady = true
			continue
		}
		sawUnready = true
	}
	if sawUnready {
		return successorWaitLater
	}
	if sawReady {
		return successorWaitImmediate
	}
	return successorWaitNone
}

// ToolDenialMessage implements agent.ToolDenialPresenter. Only a light
// governed lookup should tell the model to stop and answer from evidence;
// coding/workflow policy denials keep the generic execution-policy text.
func (c *sharedAgentLoopCallbacks) ToolDenialMessage(name string) string {
	// authorizeLoopTool asks IsToolAllowed before IsToolCallAllowed. Once the
	// handoff has closed work tools, this is the text the model actually sees.
	if c != nil && c.foregroundHandoffOnly() && !c.chatTaskHostTool(name) {
		return "Error: " + c.chatTaskHandoffAdmissionMessage()
	}
	if c != nil && c.chatTaskHandoffAlreadySent() && strings.TrimSpace(name) == chatTaskToolDispatch {
		return "Error: " + chatTaskAlreadyHandedOffMessage
	}
	// authorizeLoopTool asks IsToolAllowed before IsToolCallAllowed. A ladder
	// block returns false from IsToolAllowed, so this is the text the model
	// sees when it calls craft_tool or ssh before the two reads.
	if c != nil {
		resolved := strings.TrimSpace(name)
		if c.semanticSurface != nil {
			resolved = c.semanticSurface.resolveFunctionName(resolved)
		}
		if handled, allowed, reason := c.contentRetrievalGate(resolved); handled && !allowed && strings.TrimSpace(reason) != "" {
			return "Error: " + reason
		}
	}
	// IsToolAllowed is false for edit_file, and authorizeLoopTool returns
	// this text without asking IsToolCallAllowed. An empty or generic
	// policy sentence is how the edit name stayed unexplained.
	if c != nil && semanticSurfaceIsModelDiscovery(c.semanticSurface) && discoveryFileEditAlias(name) {
		return "Error: " + discoveryFileEditAliasDenyReason(name, c.semanticGrantNamed("write_file"))
	}
	if msg := semanticUnissuedGeneratePDFDenial(c, name); msg != "" {
		return msg
	}
	if c.semanticSurface != nil {
		resolved := c.semanticSurface.resolveFunctionName(name)
		// The host may have retired the grant under the adapter id. A
		// model-name lookup misses it and the generic absence text tells
		// the model to finish the action with whatever else is listed.
		if retired, retiredFromSurface := semanticRetiredGrantForName(c.semanticSurface, resolved); retiredFromSurface {
			if msg := semanticUnsettledToolDenial(c.semanticSurface, resolved); msg != "" {
				return msg
			}
			if !c.semanticSurface.completed[retired.SelectionID] {
				// A grant retired without a trusted completion failed. Receipt
				// waits are handled above. Telling the model the tool "already
				// ran successfully" orders it to treat a failed call as valid
				// evidence — production 2026-08-28 PPT turn burned three
				// download_file attempts on HTTP 404/403 and the denial then
				// reported a standing success that never happened.
				return fmt.Sprintf(
					"Error: tool %q was already used earlier in this turn and did not complete successfully. Do not report that action as succeeded. If the name is listed, call it again and continue. Do not tell the user a quota was used up and do not ask them to send another message.",
					resolved,
				)
			}
			// A consumed grant is not a missing tool. The model reads the
			// generic policy denial as "the capability is unavailable this
			// turn" and discounts the result it already holds (production
			// 2026-08-26: the second web_search in one batch was denied and
			// the model dropped the user's photo requirement, declaring
			// search unavailable with 8 fresh results in context).
			return agent.RetiredSelectionSuccessDenial(resolved)
		}
	}
	if !c.semanticLightLookup() {
		// A full continuation, including an approved MCP write, still sees the
		// previous turn's invoke_* call in history. That token is not this
		// turn's grant. Naming some other live grant here would pick a sibling.
		// The description on the listed function is the successor.
		n := strings.TrimSpace(name)
		if c.semanticSurface != nil && isSemanticInvocationGrantName(n) {
			if _, live := c.semanticSurface.grants[n]; !live {
				if _, retired := c.semanticSurface.retiredGrants[n]; !retired {
					return fmt.Sprintf(
						"Error: tool %q is an invocation name from another turn and is not in this turn's tool list. Call the listed function whose description names the same tool. Do not retry %q and do not ask the user to re-authorize tools.",
						n, n,
					)
				}
			}
		}
		return ""
	}
	n := strings.TrimSpace(name)
	if n == "" {
		n = "(unknown)"
	}
	if live := c.semanticSurface.soleLiveLookupGrantName(); live != "" && n != live && isSemanticInvocationGrantName(n) {
		return fmt.Sprintf(
			"Error: tool %q is not the current lookup grant. Call %q from this turn's tool list with the new query. Do not reuse earlier invoke_* names and do not ask the user to re-authorize tools.",
			n, live,
		)
	}
	return fmt.Sprintf(
		"Error: tool %q is not available in this turn. If a lookup already returned evidence, answer from that evidence. Do not ask the user to re-authorize tools or switch modes.",
		n,
	)
}

// UnsettledToolDenial implements agent.UnsettledToolDenier. When a tool ran
// successfully earlier in this turn but a later attempt left an unsettled
// outcome (for example, a remote SSH command whose result could not be
// observed), the core loop must surface that unsettled hold instead of saying
// the tool "already ran successfully".
func (c *sharedAgentLoopCallbacks) UnsettledToolDenial(name string) string {
	if c == nil || c.semanticSurface == nil {
		return ""
	}
	resolved := c.semanticSurface.resolveFunctionName(name)
	return semanticUnsettledToolDenial(c.semanticSurface, resolved)
}

func semanticUnsettledToolDenial(surface *semanticCallSurface, resolved string) string {
	// Single pass over all retired facts of this name using each fact's own
	// scope: a frozen mailbox confirmation draft or prepared action keeps its
	// specific wording instead of falling into the generic unsettled text.
	var genericAwaiting, unsettled bool
	for _, fact := range semanticRetiredFactsForName(surface, resolved) {
		if awaiting, reason := semanticRetiredAwaitingReceiptInScope(surface, fact.Scope, fact.Grant.SelectionID); awaiting {
			if reason == mailboxDeleteAwaitingConfirmation {
				return fmt.Sprintf(
					"Error: tool %q froze a draft and is waiting for the user to confirm before any mail is deleted. Do not call %q again, do not report the delete as failed, and do not use another tool to delete it.",
					resolved, resolved,
				)
			}
			if reason == mailboxSendAwaitingConfirmation {
				return fmt.Sprintf(
					"Error: tool %q froze a draft and is waiting for the user to confirm before any mail is sent. Do not call %q again, do not report the send as failed, and do not use another tool to send it.",
					resolved, resolved,
				)
			}
			genericAwaiting = true
			continue
		}
		if !unsettled && semanticGrantOutcomeUnsettled(surface, fact.Grant, fact.Scope) {
			unsettled = true
		}
	}
	if genericAwaiting {
		return fmt.Sprintf(
			"Error: tool %q is waiting for its prepared action to settle. Do not call %q again and do not report that action as failed.",
			resolved, resolved,
		)
	}
	if !unsettled {
		return ""
	}
	if semanticRetiredSessionFamily(surface, resolved) {
		return "Error: " + semanticSpentSessionFamilyNote(resolved, true)
	}
	return fmt.Sprintf(
		"Error: tool %q has an unsettled outcome from earlier in this turn (it may still be running or its result could not be observed). Do not call %q again in this turn, and do not report that action as succeeded or failed.",
		resolved, resolved,
	)
}

// ManagedSemanticTurn reports whether this shared loop is on a signed
// catalog plan. Phase C forbids light→full BuildTools rebuild on that surface.
func (c *sharedAgentLoopCallbacks) ManagedSemanticTurn() bool {
	return c != nil && c.semanticSurface != nil
}

// UpgradeLightPromptToFull implements agent.LightProfileUpgrader. A governed
// semantic family must not upgrade from a light-tool deny: the catalog plan is
// immutable, and a fake full profile makes the model retry unauthorized tools
// until grant expiry. A petition whose child plan contains a selection the
// light prompt cannot run leaves light through leaveLightProfileForUnsafePetition
// instead, because that selection is already signed. A leftover miss must not
// upgrade either: full would widen the leftover surface after the miss already
// paid a light bound.
func (c *sharedAgentLoopCallbacks) UpgradeLightPromptToFull(reason string) bool {
	if c == nil || !c.CurrentPromptProfile().IsLight() {
		return false
	}
	if c.semanticSurface != nil {
		return false
	}
	// A leftover miss is already a bounded surface. Light→full would re-merge
	// CoreToolNames under a full profile and undo the leftover width cut.
	if loopContextHasRoutingMissFallback(c.loopCtx) {
		return false
	}
	if c.loopCtx != nil {
		c.loopCtx.Runtime.Execution = fullExecutionProfile("light tool deny → full: " + reason)
	}
	// Attachment/file work is an explicit non-CU posture for this turn. The
	// former eager tool render happened to clear the sticky Computer Use state
	// through prepareAgentLoopTools; retain that independent routing-state
	// transition without using a definition render as its trigger.
	if c.hasLocalFileWork && !hasExplicitComputerUseRequest(c.userText) {
		clearComputerUseSessionActive()
	}
	if c.handler != nil {
		// Refresh policy posture now, but do not render definitions here. This
		// method runs while handling a response for an already-sent request;
		// replacing c.tools or legacySurface would construct an unowned surface
		// without the successor request's epoch, manifest, receipt, or handoff.
		// BuildToolsForModelRequest derives the new phase and complete replacement
		// only after RunLoop opens the next real request boundary.
		c.systemPrompt = c.systemPromptWithTaskAnchor(c.refreshedSystemPrompt(agent.CompactQueryForEmbedding(semanticUserIntentText(c.userText))))
		c.notePluginPromptGrants()
	}
	log.Printf("[shared-loop] light→full prompt upgrade reason=%s", reason)
	// A full execution profile can still use a light prompt profile as an
	// adaptive optimization. The upgrade contract is about execution layer and
	// tool re-authorization, so report success once the light layer is gone.
	return c.loopCtx != nil && !c.loopCtx.Runtime.Execution.IsLight()
}

func (c *sharedAgentLoopCallbacks) RouteTurn(userText string) (corelib.MaclawLLMConfig, agent.RouteDecision, bool) {
	if c == nil {
		return corelib.MaclawLLMConfig{}, agent.RouteDecision{}, false
	}
	// Routing already applied in prepareAgentLoopStartState; expose it.
	return c.llmCfg, agent.RouteDecision{
		TaskType:         c.route.Task,
		Model:            c.route.Model,
		Provider:         c.route.Provider,
		Source:           c.route.Source,
		Reason:           c.route.Reason + " (shared loop)",
		Applied:          true,
		CostTier:         c.route.CostTier,
		CostRouteMode:    c.route.CostRouteMode,
		CostRouteApplied: c.route.CostRouteApplied,
		ThinkingPolicy:   c.route.ThinkingPolicy,
	}, true
}

func (c *sharedAgentLoopCallbacks) GetMaxIterations() int {
	n := config.EffectiveMaxIterations(c.maxIter)
	if c.iterationWaveSize > n {
		n = c.iterationWaveSize
	}
	if c.loopCtx != nil {
		if live := c.loopCtx.MaxIterations(); live > c.loopMaxAtStart {
			if raised := config.EffectiveMaxIterations(live); raised > n {
				c.iterationWaveSize = raised
				n = raised
			}
		}
	}
	return n
}

// TurnIterationCeiling reports a limit set for this turn. The same value is
// reported once; after the loop installs it, refills continue the task.
// A coding task that has already passed the limit keeps its loop. Stopping
// there would end work that still has to finish.
func (c *sharedAgentLoopCallbacks) TurnIterationCeiling(iteration int) (int, bool) {
	if c == nil || c.loopCtx == nil {
		return 0, false
	}
	// A computer-use attempt that can no longer inject keeps only its finish
	// rounds. Reporting the ceiling on every iteration stops a refill from
	// raising the loop past it.
	if n, ok := computerUseTerminalCeiling(c.loopCtx, c.userID, iteration, computerUseFinishRounds(c.loopCtx)); ok {
		return n, true
	}
	n, ok := c.loopCtx.turnIterationCeiling()
	if !ok || n == c.appliedTurnCeiling {
		return 0, false
	}
	if iteration > n && c.handler.codingTaskStillOpen(c.loopCtx, c.userID) {
		c.appliedTurnCeiling = n
		return 0, false
	}
	c.appliedTurnCeiling = n
	return n, true
}

// ExtendIterationBudget keeps this conversation when the reasoning counter
// runs out. The tool transcript stays. A new task would start from a summary
// and repeat work that already succeeded.
func (c *sharedAgentLoopCallbacks) ExtendIterationBudget(used, toolCalls int) int {
	if c == nil || c.loopCtx == nil {
		return 0
	}
	// The step budget and the input latch belong to this attempt. Another
	// wave would only repeat the refusal. computer_done still has the finish
	// rounds already on the ceiling.
	if computerUseAttemptBlocksContinuation(c.loopCtx, c.userID) {
		return 0
	}
	if !c.loopCtx.claimIterationExtensionForOpenTask(toolCalls, c.handler.codingTaskStillOpen(c.loopCtx, c.userID)) {
		return 0
	}
	extra := c.GetMaxIterations()
	if extra <= 0 {
		return 0
	}
	return extra
}

// SyncDirectoryToRenderedTools rewrites the turn directory from the tool
// slice the loop will send. c.tools stays the host snapshot.
func (c *sharedAgentLoopCallbacks) SyncDirectoryToRenderedTools(tools []map[string]interface{}) {
	if c == nil {
		return
	}
	previous := c.tools
	c.tools = tools
	// The pre-filter projection already observed an unsettled catalog.
	// This rewrite uses that observation with the filtered names.
	c.discoveryCatalogReuseForSync = true
	defer func() {
		c.tools = previous
		c.discoveryCatalogReuseForSync = false
		c.discoveryCatalogReuseSet = false
		c.discoveryCatalogReuse = nil
	}()
	c.projectSemanticDirectoryPrompt()
}

func (c *sharedAgentLoopCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	_ = userText
	_ = isFirstTurn
	c.ensureAdoptedProcedureDocs()
	if c.strictToolListModelParser() {
		return rewriteManagedRulesForStrictToolList(c.systemPrompt)
	}
	return rewriteManagedRulesForStandardToolList(c.systemPrompt)
}

func (c *sharedAgentLoopCallbacks) strictToolListModelParser() bool {
	return c != nil && llm.LlamaCppStrictToolListParser(c.llmCfg)
}

func (c *sharedAgentLoopCallbacks) BuildTools(userText string) []map[string]interface{} {
	_ = userText
	return c.tools
}

func (c *sharedAgentLoopCallbacks) workflowSemanticExecutionRejection(name, argsJSON string) string {
	if c == nil || c.handler == nil {
		return ""
	}
	owner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	allowed, reason := c.handler.isWorkflowToolCallAllowedForOwner(owner, name, argsJSON)
	if allowed {
		return ""
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return workflowPolicyToolRejectedText(name)
	}
	if strings.HasPrefix(reason, "[system rejected]") {
		return reason
	}
	return "[system rejected] " + reason
}

func (c *sharedAgentLoopCallbacks) workflowVisiblePolicyAdmits(name string) bool {
	if c == nil || c.handler == nil || c.loopCtx == nil || !c.loopCtx.WorkflowAgentLoop {
		return true
	}
	owner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	if owner == "" {
		owner = c.userID
	}
	return c.handler.isWorkflowToolAllowedForOwner(owner, strings.TrimSpace(name))
}

// applyWorkflowPolicyToVisibleTools aligns the model-visible shared surface
// with the execution-time workflow gate. Legacy builds apply the phase policy
// before host controls are appended; this helper therefore filters work tools
// but preserves turn-control definitions such as tools_search and chat-task
// handoff controls. It is deliberately name-based and reuse-safe: capability
// surfaces use the same stable host names as the legacy catalog.
func (c *sharedAgentLoopCallbacks) applyWorkflowPolicyToVisibleTools() {
	if c == nil || c.handler == nil || c.loopCtx == nil || !c.loopCtx.WorkflowAgentLoop || len(c.tools) == 0 {
		return
	}
	owner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	if owner == "" {
		owner = c.userID
	}
	filtered := make([]map[string]interface{}, 0, len(c.tools))
	for _, def := range c.tools {
		name := strings.TrimSpace(extractToolName(def))
		if name == "" || chatTaskControlName(name) || c.chatTaskHostTool(name) || name == semanticToolsSearchName || c.handler.isWorkflowToolAllowedForOwner(owner, name) {
			filtered = append(filtered, def)
		}
	}
	if c.codingWorkflowImplementationConstraintActive() {
		filtered = specializeCodingWorkflowImplementationMainLoopTools(filtered)
	}
	c.tools = filtered
	if c.semanticSurface != nil && c.semanticSurface.rendered != nil {
		for name := range c.semanticSurface.rendered {
			delete(c.semanticSurface.rendered, name)
		}
		for _, def := range filtered {
			if name := strings.TrimSpace(extractToolName(def)); name != "" {
				c.semanticSurface.rendered[name] = true
			}
		}
	}
}

// BuildToolsForModelRequest makes the shared legacy path obey the same
// request-bound replacement rule as every other RunLoop callback. startState
// computes the inbound turn's routing decision, but the resulting definitions
// are only a preparation snapshot for prompt/trajectory diagnostics. The
// executable surface is rebuilt here, immediately after RunLoop has created
// the request epoch and immediately before the final wire receipt is made.
//
// A managed semantic surface remains closed over its durable grants: this
// method reads only its current visible closure and never refreshes, issues, or
// revives a grant. A legacy surface is rerouted from the current host registry
// under the fixed inbound posture, then atomically replaces the callback's
// execution snapshot with the exact definitions that will be serialized.
func (c *sharedAgentLoopCallbacks) BuildToolsForModelRequest(userText string, iteration int) []map[string]interface{} {
	_ = iteration
	if c == nil {
		return nil
	}
	// Companion, pet, and capability-extension returns leave this nil.
	// appendDataOntologyTools sets it only for a managed knowledge turn.
	c.dataOntologyAuth = nil
	if fileCompanionToolsDisabled(c.userID) {
		c.semanticSurface = nil
		c.dropDiscoveredMCPSidecar()
		// The companion surface is closed by construction: only its own document
		// and public-lookup definitions may reach the wire. Anything else
		// found on the callback — a rejected legacy provision, a semantic
		// grant, a forged definition — is dropped here, so a companion request
		// cannot render a tool the executor would refuse. Writers that create
		// a file stay inside the companion results directory, and a share
		// discussion never lists them.
		closed := make([]map[string]interface{}, 0, len(c.tools))
		for _, tool := range c.tools {
			fn, _ := tool["function"].(map[string]interface{})
			name, _ := fn["name"].(string)
			if !isFileCompanionHostTool(name) {
				continue
			}
			closed = append(closed, tool)
		}
		if len(closed) == 0 {
			c.setVisibleToolDefinitions(nil)
			c.publishRequestSurface()
			return nil
		}
		c.setVisibleToolDefinitions(closed)
		c.publishRequestSurface()
		return closed
	}
	if petCompanionToolsDisabled(c.userID) {
		c.semanticSurface = nil
		c.dropDiscoveredMCPSidecar()
		c.setVisibleToolDefinitions(nil)
		c.publishRequestSurface()
		return nil
	}
	if c.loopCtx != nil && strings.TrimSpace(c.loopCtx.capabilityExtensionReason) != "" && c.semanticSurface == nil {
		// Later iterations must not rebuild the legacy catalog. The gap
		// turn stays on skill search and craft_tool for its whole life.
		defs := capabilityExtensionToolDefs(c.handler)
		if defs == nil {
			defs = []map[string]interface{}{}
		}
		c.tools = defs
		c.legacySurface = c.legacySurface.replaceDefinitions(defs, nil)
		c.publishRequestSurface()
		return c.tools
	}
	if c.semanticSurface != nil {
		if !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
			c.maybeOverlaySQLDatabaseForTurn(userText)
			c.maybeOverlayDocumentContinuationForTurn(userText)
			c.maybeOverlayBuiltinPDFOCR(userText)
		}
		c.maybeOverlayBuiltinImageOCRForNonVision(userText)
		c.maybeOverlaySpilledToolResultReader()
		definitions, err := visibleSemanticCallSurfaceDefinitions(c.semanticSurface)
		if err != nil {
			// A broken managed plan must not hide servers the user already
			// installed. The request continues with host controls and those
			// MCP tools; the grants that failed to render stay off the list.
			log.Printf("[semantic-routing] request-bound surface render failed: %v", err)
			definitions = nil
		}
		// Capability grants and host conversation controls are one request.
		// tools_search and the chat-task handoff are not grants. Once the
		// inline lookup budget is spent, the request lists only the handoff:
		// admission already refuses every other name.
		if semanticSurfaceIsModelDiscovery(c.semanticSurface) {
			definitions = modelDiscoveryVisibleTools(c.handler, definitions)
			var group *lansengerGroupPermissionPolicy
			if c.loopCtx != nil {
				group = c.loopCtx.LansengerGroupPermissions
			}
			definitions = applyContentRetrievalDiscoveryTools(c.handler, c.userID, c.userText, definitions, group)
		}
		definitions = c.withRequestControlTools(definitions)
		definitions = c.appendDataOntologyTools(definitions)
		c.projectDiscoveredConditionalGrants()
		c.setVisibleToolDefinitions(definitions)
		// Installed MCP tools are part of the request, not a discovery
		// follow-up. A managed plan that did not select one still lists it.
		// A discovery turn lists only the MCP function a petition already
		// bound. Publishing every ready server here would put the catalog
		// back on the first wave.
		if !c.foregroundHandoffOnly() && semanticSurfaceIsModelDiscovery(c.semanticSurface) {
			if err := c.attachDiscoveredMCPBindings(); err != nil {
				log.Printf("[semantic-routing] discovery MCP petition was not listed: %v", err)
			}
		} else if !c.foregroundHandoffOnly() {
			c.publishReadyInstalledMCPTools()
		}
		c.publishAdmittedSkillTools(userText)
		// The workflow filter closes this list, then SyncDirectoryToRenderedTools
		// rewrites the directory from the slice that will be sent.
		c.applyWorkflowPolicyToVisibleTools()
		c.projectSemanticDirectoryPrompt()
		c.publishRequestSurface()
		return c.tools
	}
	if c.handler == nil {
		return c.tools
	}
	// The inbound phase is policy posture, not a tool-surface receipt. Recompute
	// it at the request boundary so a preceding light→full policy upgrade is
	// reflected in this replacement without manufacturing an intermediate
	// callback-local tool inventory.
	c.phase = c.handler.initialAgentLoopPhase(c.userText, c.loopCtx)
	// The phase just classified the stored turn. The loop argument is that
	// same sentence in production. Scoring the argument when it differs
	// would publish another skill's tools under this phase.
	procedureText := c.userText
	if strings.TrimSpace(procedureText) == "" {
		procedureText = userText
	}
	routingText := computerUseRoutingTextForLocalFileWork(c.userText, c.hasLocalFileWork)
	toolSet := c.handler.prepareAgentLoopTools(c.userID, routingText, c.loopCtx, c.phase)
	// Re-apply petition overlays (e.g. the legacy ssh rescue granted on a
	// surface-less fallback turn): the rebuild above starts from the policy
	// surface, and without this the re-issued call after a granted petition
	// would be denied again on the successor request.
	c.projectDiscoveredConditionalGrants()
	c.setVisibleToolDefinitions(c.withRequestControlTools(toolSet.Tools))
	// Installed MCP tools are listed on this request. Discovery is not
	// required, and a bind recorded earlier in the turn is included.
	// A spent inline budget has already replaced the list with the handoff
	// tools; putting work tools back would advertise calls this turn rejects.
	if !c.foregroundHandoffOnly() {
		c.publishReadyInstalledMCPTools()
	}
	// The name router is closed on a vision fallthrough, so this list can
	// omit the file tools while the prompt still injected a matched
	// procedure. Publish that procedure's host file tools. Bound aliases
	// and market search stay off: this surface already has its own skill
	// preference, and those would be a second program.
	c.publishHostProcedureTools(procedureText)
	c.applyWorkflowPolicyToVisibleTools()
	c.legacySurface = c.legacySurface.replaceDefinitions(c.tools, toolSet.ClientToolNames)
	c.publishRequestSurface()
	return c.tools
}

// publishRequestSurface records the names on the request the shared loop is
// about to send. prepareAgentLoopTools publishes its closed plan inside the
// build, but request-control tools, procedure tools, installed MCP tools,
// admitted skill tools, and the managed surface all join afterwards — the
// grant ledger and discover_tool's on-surface status must see this final
// list, not the intermediate build.
func (c *sharedAgentLoopCallbacks) publishRequestSurface() {
	if c == nil || c.loopCtx == nil {
		return
	}
	c.loopCtx.noteSurfaceGrantContract(surfaceGrantContractForPhase(c.loopCtx, c.phase))
	c.loopCtx.setExposedToolNames(agentLoopToolNamesForLog(c.tools))
}

// projectDiscoveredConditionalGrants lands loop-scoped discover_tool grants on
// the next shared request through the legacyPetitionTools overlay channel. That
// channel owns both rendering (appendLegacyPetitionedDatabaseTools ->
// semanticSurface.rendered / legacySurface) and execution admission
// (IsToolAllowed / IsToolCallAllowed / ExecuteTool via
// executeToolWithoutSemanticSurface), so a name discover_tool promises is both
// present in tools and callable. Policy-refused names are skipped here and show
// up in unlandedGrantNames after the build instead of being promised forever.
// Once projected, names stay for the loop like every legacyPetitionTools entry.
func (c *sharedAgentLoopCallbacks) projectDiscoveredConditionalGrants() {
	if c == nil || c.handler == nil || c.loopCtx == nil || c.foregroundHandoffOnly() || c.sessionTurnDeniesTools() {
		return
	}
	grants := discoveryGrantNamesForPhase(c.loopCtx, c.phase)
	group := c.groupPolicy()
	defsByName := make(map[string]map[string]interface{}, len(grants))
	candidates := make([]map[string]interface{}, 0, len(grants))
	meta := make([]string, 0, len(grants))
	for _, name := range grants {
		def := c.handler.discoveryGrantDefinitionByName(name)
		if def == nil {
			continue
		}
		candidates = append(candidates, def)
		defsByName[name] = def
		meta = append(meta, name)
	}
	allowed := c.handler.filterPolicyRejectedSurfaceTools(candidates)
	allowedSet := make(map[string]bool, len(allowed))
	for _, def := range allowed {
		if name := strings.TrimSpace(extractToolName(def)); name != "" {
			allowedSet[name] = true
		}
	}
	for _, name := range meta {
		if !allowedSet[name] {
			continue
		}
		if group != nil && !group.allowsTool(name) {
			continue
		}
		if !c.workflowVisiblePolicyAdmits(name) {
			continue
		}
		if c.legacyPetitionTools == nil {
			c.legacyPetitionTools = map[string]bool{}
		}
		if c.discoveryOverlayDefs == nil {
			c.discoveryOverlayDefs = map[string]map[string]interface{}{}
		}
		c.legacyPetitionTools[name] = true
		c.discoveryOverlayDefs[name] = defsByName[name]
	}
	c.loopCtx.noteSharedDiscoveryOverlay()
}

// PetitionToolCall implements agent.ToolCallPetitioner for the governed
// semantic surface. A classification that under-rendered the turn (LLM
// variance, a timed-out tree verdict) otherwise strands the whole turn on the
// unrendered-call fence. Any capability the planner could have rendered on
// this channel is petitionable by name; the harness keeps only deterministic
// safety policy: two petition classes (read-only and effectful) budgeted once
// each per turn, the group-policy gate that denies effectful petitions in
// group-restricted contexts, and the strict-superset expansion validator.
// Everything else keeps the hard denial.
func (c *sharedAgentLoopCallbacks) PetitionToolCall(name string) (bool, string) {
	if c == nil || c.handler == nil {
		return false, ""
	}
	c.pinDiscoveryCatalog()
	defer c.unpinDiscoveryCatalog()
	if c.sessionTurnDeniesTools() {
		return false, c.sessionToolClosedMessage()
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false, ""
	}
	if name == "ssh" && semanticUserTextBansSSH(c.userText) {
		return false, ""
	}
	// A user-supplied public URL is information.fetch.web. Granting bash,
	// browser, download_file, or craft_tool here used to close the directory
	// onto that substitute (2026-12-01 songe: needs=["bash"], then curl).
	// Load web_fetch instead, including while a catalog miss is open: the
	// miss check below would otherwise refuse this petition and the inner
	// web_fetch grant together. A later petition of the substitute sees the
	// grant and follows the ordinary path. ssh and web_search are not
	// substitutes.
	if c.discoverySuppliedURLFetchPending() && discoveryURLReadSubstitute(name) {
		// The inner grant text says to repeat this call with the same
		// arguments. This call is bash, browser, download_file, or
		// craft_tool. web_fetch's argument is url, taken from the address
		// the user already wrote.
		granted, message := c.PetitionToolCall("web_fetch")
		if granted || c.semanticGrantNamed("web_fetch") {
			return true, webFetchSuppliedURLCallMessage(c.userText)
		}
		if strings.TrimSpace(message) == "" {
			message = webFetchSuppliedURLCallMessage(c.userText)
		}
		return false, message
	}
	// edit_file and edit_lines are the same capability as write_file, and
	// they are not petitionable names. An exact inventory match used to fail
	// the petition and the page said the edit tool was not loaded. Grant
	// write_file instead. The substituted text names write_file's arguments
	// and does not say to reuse the alias call. Classified and coding
	// surfaces keep their own edit tools, so this redirect is discovery only.
	// An open catalog miss still refuses the inner write_file petition.
	if semanticSurfaceIsModelDiscovery(c.semanticSurface) && discoveryFileEditAlias(name) {
		call := discoveryFileEditAliasCallMessage([]string{strings.TrimSpace(name)})
		if c.semanticGrantNamed("write_file") {
			return true, call
		}
		granted, message := c.PetitionToolCall("write_file")
		if granted || c.semanticGrantNamed("write_file") {
			return true, call
		}
		if strings.TrimSpace(message) == "" {
			message = call
		}
		return false, message
	}
	if !c.workflowVisiblePolicyAdmits(name) {
		return false, workflowPolicyToolRejectedText(name)
	}
	if blocked, message := c.discoveryPetitionBlocked(name); blocked {
		return false, message
	}
	if blocked, message := c.skillSubstituteBlocked(name); blocked {
		return false, message
	}
	if _, ok := semanticCallbackClassification(c); ok && !c.semanticTurnAdmits(name) {
		if c.semanticSurface == nil || !semanticSurfaceHasGrant(c.semanticSurface, name) {
			// A bound specified-target delivery rewrites producer/consumer
			// petitions (send_file, generate_pdf, office) onto the live send
			// grant below. Those names are not directory rows on a
			// LabelDocumentDelivery turn, so the directory gate must let them
			// through to the rewrite.
			if !semanticPetitionRewritesToLiveBoundDelivery(c.semanticSurface, name) {
				return false, semanticDirectoryPetitionDenied
			}
		}
	}
	// Dispatch stays a host tool so a same-batch retry reaches the chat
	// executor, but it must not be granted back onto the next request.
	if c.chatTaskHandoffAlreadySent() && name == chatTaskToolDispatch {
		return false, chatTaskAlreadyHandedOffMessage
	}
	// The inline budget already closed this turn's work tools. A petition must
	// not put bash or write_file back on the next request.
	if c.foregroundHandoffOnly() && !c.chatTaskHostTool(name) {
		return false, c.chatTaskHandoffAdmissionMessage()
	}
	// A plan continuation's surface is read-only plus goal. Granting bash or
	// write_file here puts the mutation tools back onto the next request.
	if !goalPlanPhaseAllowsTool(c.userText, name) {
		return false, ""
	}
	// A spilled tool result names this reader in its footer. It is a host
	// builtin, not a semantic grant. Returning here also stops the generic
	// "do not retry" denial from burning the turn when the overlay missed
	// the previous request.
	if strings.EqualFold(name, "read_tool_result") {
		return c.grantSpilledToolResultReader()
	}
	// A closed gate already decided this turn is not desktop control. On a
	// discovery turn the main chat loop is still not the desktop operator,
	// even when that gate was never settled. Stop, a local file, and group
	// policy still are.
	if isRefComputerUseToolName(name) {
		if semanticSurfaceIsModelDiscovery(c.semanticSurface) {
			if discoveryComputerUsePetitionBlocked(c) {
				return false, ""
			}
		} else if computerUseGateClosed(c.loopCtx) {
			return false, ""
		}
	}
	if c.semanticSurface == nil {
		// Fallback/legacy-router turns carry no managed surface, so the
		// expansion path below is unreachable. ssh still gets a rescue: the
		// live legacy ssh tool is the same surface leftover would have
		// exposed on a non-degraded LabelSSH turn, and it is the only
		// connect-capable tool (production 2026-09-18 11:04: a degraded
		// fallback turn answered "SSH 工具不在可用工具列表" because this
		// branch used to return bare false). A closed vision-fallthrough
		// surface gets the same governed petition inventory.
		if granted, message := c.grantLegacySQLDatabasePetition(name); granted {
			return true, message
		}
		if granted, message := c.grantLegacySSHPetition(name); granted {
			return true, message
		}
		if _, ok := lookupSemanticHostBuiltin(name); ok {
			return c.grantHostBuiltinPetition(name)
		}
		return c.grantVisionFallthroughPetition(name)
	}
	surface := c.semanticSurface
	// A name still on this request is not a petition; the core loop owns the
	// consumed-grant text. A retired stable name must not fall through to the
	// already-planned path: that path would re-issue office#02 as a fresh
	// "office" grant. A repeat family is different. Spending one command
	// retires that invocation, not the session. The next command is the
	// sibling openNextRepeatSibling already publishes when the model calls
	// the name. Discovery never emits a name that has left the function
	// list, so the petition is the only door that can open that sibling.
	if _, ok := surface.grants[name]; ok {
		return false, ""
	}
	if retired, ok := semanticRetiredGrantForName(surface, name); ok {
		// The name has left this request. The host may have stored the grant
		// under the adapter id. A model-name lookup would miss it and the
		// already-planned path would issue that selection again. A frozen
		// mailbox draft is not a missing tool and not a spent budget: the
		// generic absence text tells the model to continue with whatever else
		// is listed, which is how a waiting send gets carried out by another tool.
		if awaiting, reason := semanticRetiredAwaitingReceipt(surface, retired.SelectionID); awaiting && mailboxDraftAwaitingConfirmation(reason) {
			return false, c.ToolDenialMessage(name)
		}
		if message, opened := c.reexposeSpentRepeat(name, retired); opened {
			return true, message
		}
		// A session family keeps its session when the invocation is spent:
		// the remote command ran, the connection is still bound to this
		// turn, and the next command on it is legal. The wave could not be
		// listed here (the previous outcome did not settle, or the stored
		// sibling no longer matches the published provider), so the managed
		// surface cannot serve the next call at this moment. The live
		// legacy ssh tool is the same capability the leftover path exposes,
		// and it keeps the turn on the governed tool, its session binding
		// and its budget. A silent refusal is what turned "this turn's
		// invocation is spent" into "ssh does not exist": the discovery page
		// opened the catalog miss, the miss prescribed
		// search_and_install_skill and craft_tool, and the model left the
		// governed surface for a hand-written paramiko script (production
		// 2026-12-14 15:26, diagnostics
		// d/af29b6c353d5094ed2421a3724bdd9d3b283ee96cd9eef1ad956022f89b7ebcb).
		if semanticRetiredSessionFamily(surface, name) {
			// An unsettled outcome is the one hold the live tool must not
			// answer: the previous command may still be running on the
			// remote host, and handing the tool over invites the model to
			// repeat it. The wave rule ("结果未定：不要再次调用") stands.
			// A closed family is the opposite case: the command settled, or
			// it never ran because the binding was replaced. There the live
			// ssh tool IS the recovery, and the model gets its capability
			// back instead of a page that says the capability is missing.
			//
			// The hold reads the execution record of the selection this
			// surface ran, so it covers the command that is actually in
			// doubt on this turn — see semanticRetiredOutcomeUnsettled for
			// why the record, and not the plan, answers that question.
			if semanticRetiredOutcomeUnsettled(surface, name) {
				log.Printf("[semantic-routing] tool petition %q refused: the previous command's outcome is unsettled", name)
				// An empty message is the generic absence denial, and that
				// denial says the capability is gone for this turn — the
				// reading that sent the model to a hand-written script. The
				// core loop replaces the denial with any non-empty message
				// (corelib/agent/loop.go), so the truth goes here. The
				// wording is the discovery page's, on purpose: one fact,
				// one sentence, two surfaces.
				return false, semanticSpentSessionFamilyNote(name, true)
			}
			// A discovery surface spends no petition budget: every applicable
			// name loads there. Charging the effectful budget here would
			// mark every other petitionable name of this turn as exhausted
			// in the directory rows.
			consumeBudget := !semanticSurfaceIsModelDiscovery(surface)
			if granted, message := c.overlayLegacySSHTool(name, "legacy_overlay", consumeBudget); granted {
				return true, message
			}
			log.Printf("[semantic-routing] tool petition %q refused: the session family is closed and the live legacy tool is unavailable", name)
		}
		return false, ""
	}
	if legacySQLDatabaseToolName(name) && unsupportedExternalDatabaseUserText(c.userText) {
		return false, ""
	}
	if surface.replan == nil {
		return c.grantLegacySQLDatabasePetition(name)
	}
	capability, ok := semanticPetitionableCapabilities[name]
	if !ok {
		if _, isHostBuiltin := lookupSemanticHostBuiltin(name); isHostBuiltin {
			return c.grantHostBuiltinPetition(name)
		}
		if semanticSurfaceIsModelDiscovery(surface) {
			return c.grantDiscoveryCatalogName(name)
		}
		return false, ""
	}
	label, ok := semanticPetitionLabelForCapability(capability)
	if !ok {
		return false, ""
	}
	target := semanticPetitionTargetFor(name, capability)
	// A name already in the plan is not an expansion — including baseline
	// workspace tools (bash, read_file, write_file) that stay listed for the
	// whole turn. Re-planning it fails the strict-superset validator and used
	// to burn the turn's one effectful rescue when memory or another lookup
	// had already spent that budget. If the selection is ready, issue it;
	// if not, deny without spending the expansion budget.
	if semanticPlanHasPetitionTarget(surface.plan, target) {
		// Already signed, including a weather card's render step. That step is
		// not light-safe on purpose: the light profile keeps the model on the
		// lookup while the host issues the card. Leaving light here would turn
		// a premature send_file into a full agent.
		granted, message := c.exposeAlreadyPlannedPetition(name, target)
		// A live grant under another name is this planned read. Overlaying
		// database_query runs the SQL outside that selection, so the required
		// business.data.read stays pending after the workbook is delivered.
		if granted {
			return true, message
		}
		if overlayGranted, overlayMessage := c.grantLegacySQLDatabasePetition(name); overlayGranted {
			return true, overlayMessage
		}
		log.Printf("[semantic-routing] tool petition %q already planned, not yet exposable", name)
		if msg := c.plannedSuccessorDenial(name, capability); msg != "" {
			return false, msg
		}
		return false, ""
	}
	// The specified-target grant is already live, so this turn's file is bound.
	// send_file adds a second consumer and the local card then wins the flush.
	// generate_pdf and office add a producer, so the host writes a new file
	// from the utterance and the IM sender never runs. Point the model at the
	// grant that is already on the surface. Do not spend the effectful
	// petition budget: nothing was added. A grant that is planned but not yet
	// issued stays on the normal expansion path.
	if semanticPetitionLabelRewritesBoundFileDelivery(label) {
		if resolved := semanticLiveGrantNameForCapability(surface, semanticSpecifiedTargetDeliveryCapability); resolved != "" {
			return true, semanticPetitionUseLiveGrantMessage(resolved)
		}
	}
	effectful := semanticPetitionIsEffectful(name)
	if _, denied := c.semanticPetitionDenied[name]; denied {
		return false, ""
	}
	// Discovery loads every applicable name. The one-read and one-effectful
	// ceilings stay on every other surface.
	discoveryBudget := semanticSurfaceIsModelDiscovery(surface)
	if effectful {
		if !discoveryBudget && c.semanticEffectfulPetitionConsumed {
			return false, ""
		}
		// A group-restricted context denies local administration at execution
		// time; granting the capability first would surface a tool that can only
		// fail. Deny the petition instead so the model gets one clean refusal.
		if c.groupPolicy() != nil {
			return false, ""
		}
	} else if !discoveryBudget && c.semanticPetitionConsumed {
		return false, ""
	}
	// The budget is consumed once the gate has admitted a true expansion,
	// even if the re-plan then denies it (e.g. a restrictive policy).
	if !discoveryBudget {
		if effectful {
			c.semanticEffectfulPetitionConsumed = true
		} else {
			c.semanticPetitionConsumed = true
		}
	}
	requestCtx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	if discoveryBudget {
		requestCtx = withSemanticPetitionTarget(requestCtx, target)
	}
	// Search can already be complete while its batch is still open. The
	// child publish would otherwise issue generate_pdf into this same
	// assistant message. Skip it here; the batch commit refreshes it.
	if c.semanticHoldDependantIssue {
		requestCtx = withSemanticPublishSkip(requestCtx, hostOwnedGenerateSelection)
	}
	child, definitions, err := c.handler.petitionExpandSemanticCallSurface(requestCtx, surface, label)
	if err != nil {
		if granted, message := c.grantLegacySQLDatabasePetition(name); granted {
			c.projectSemanticDirectoryPrompt()
			return true, message
		}
		if !semanticPetitionFailureConsumesBudget(err) {
			// Authority mismatch closes this name only. The class budget stays
			// open so send_file can still be petitioned after download_file.
			c.notePetitionAuthorityMiss(name, effectful)
		}
		// A known directory capability whose template requires one trusted
		// document, and this turn has none, is an input-contract failure.
		// The empty denial used to look like a name the catalog does not
		// have. An unsupported selected file still extends: that is the
		// same classification the planner uses before it grows a skill.
		if semanticSurfaceIsModelDiscovery(surface) && c.notePetitionInputUnbound(name, err) {
			log.Printf("[semantic-routing] tool petition %q (%s) input unbound: %v", name, label, err)
			c.projectSemanticDirectoryPrompt()
			return false, c.discoveryTrustedInputUnboundNote(name, c.petitionInputUnbound[name])
		}
		log.Printf("[semantic-routing] tool petition %q (%s) expansion failed: %v", name, label, err)
		c.projectSemanticDirectoryPrompt()
		return false, ""
	}
	c.semanticSurface = child
	c.setVisibleToolDefinitions(definitions)
	if c.semanticHoldDependantIssue && semanticHasUnissuedReadyGenerate(c.semanticSurface) {
		c.semanticNeedDependantIssue = true
	}
	// The child is installed even when the new selection is not yet issuable.
	// A light authorizer would otherwise keep stripping an added mutating
	// step after the lookup commits. Selections the parent already signed
	// (a weather card's renderer) do not count: this petition did not add them.
	c.leaveLightProfileForUnsafePetition(surface.plan)
	c.projectSemanticDirectoryPrompt()
	if legacySQLDatabaseToolName(name) && !c.semanticGrantNamed(name) && semanticLiveGrantNameForCapability(c.semanticSurface, capability) == "" {
		if granted, message := c.grantLegacySQLDatabasePetition(name); granted {
			return true, message
		}
	}
	// Expansion can add the capability while a required predecessor still
	// withholds its grant. Saying the tool is already on the surface makes
	// the model re-call a name the next request does not list.
	if exposed, message := c.exposedPetitionGrant(name, target); exposed {
		if capability == tool.CapabilityShellExecuteRemoteHost {
			// §B4 observability: the trajectory records this model-visible message;
			// the [ssh-rescue:...] token makes the rescuing layer machine-readable.
			logSSHAvailabilityEvent("rescue", "layer=petition_expand", "mode="+sshAvailabilityMode(c.handler, c.semanticPrincipalID()))
			return true, message + " [ssh-rescue:petition_expand]"
		}
		return true, message
	}
	log.Printf("[semantic-routing] tool petition %q expanded into the plan, not yet exposable", name)
	if msg := c.plannedSuccessorDenial(name, capability); msg != "" {
		return false, msg
	}
	return false, ""
}

// exposedPetitionGrant reports whether this request's surface actually carries
// the petitioned name. A live grant on the petitioned target selection counts:
// the model must re-call the name that will be listed, not a spelling that stayed off.
func (c *sharedAgentLoopCallbacks) exposedPetitionGrant(name string, target semanticPetitionTarget) (bool, string) {
	if c.semanticGrantNamed(name) {
		return true, semanticPetitionGrantedMessage(name)
	}
	if resolved := semanticLiveGrantNameForPetitionTarget(c.semanticSurface, target); resolved != "" {
		return true, semanticPetitionGrantedMessage(resolved)
	}
	return false, ""
}

func semanticPlanHasCapability(plan tool.ToolPlan, capability tool.CapabilityID) bool {
	return tool.PlanHasCapability(plan, capability)
}

func semanticPetitionGrantedMessage(name string) string {
	return agentruntime.PetitionGrantedMessage(name)
}

// semanticRepeatPetitionGrantedMessage is the acknowledgement for the next
// invocation of a session that is already bound. PetitionGrantedMessage says
// to repeat the rejected call with the same arguments. That replays the
// command that just finished. The next call carries this step's arguments.
func semanticRepeatPetitionGrantedMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	return "工具 " + name + " 的下一次调用已列入当前会话。下一请求直接调用 " + name + "，参数写这一步要执行的内容。"
}

// reexposeSpentRepeat opens the next invocation of a repeat family whose
// last command has finished. One-shot families and an outcome that may
// still be running stay closed. A light turn that cannot run the name
// does not publish a sibling the authorizer would then reject. The
// effectful petition budget is not spent: nothing new was authorized.
func (c *sharedAgentLoopCallbacks) reexposeSpentRepeat(name string, retired tool.InvocationGrant) (string, bool) {
	if c == nil || c.semanticSurface == nil || semanticRetiredRepeatState(c.semanticSurface, name) != retiredRepeatContinue {
		return "", false
	}
	if c.loopCtx != nil && c.loopCtx.Runtime.Execution.PromptIsLight() && !c.lookupContinuationMayRepeat(name) {
		return "", false
	}
	if !c.openNextRepeatSibling(name) {
		return "", false
	}
	if err := c.syncSemanticToolSurface(); err != nil {
		log.Printf("[semantic] repeat petition surface sync failed: %v", err)
	}
	message := semanticRepeatPetitionGrantedMessage(name)
	selection, found := semanticSelectionByID(c.semanticSurface.plan, retired.SelectionID)
	if found && selection.FitProof.MatchedCapability == tool.CapabilityShellExecuteRemoteHost {
		logSSHAvailabilityEvent("rescue", "layer=petition_repeat", "mode="+sshAvailabilityMode(c.handler, c.semanticPrincipalID()))
		message += " [ssh-rescue:petition_repeat]"
	}
	return message, true
}

// semanticPetitionUseLiveGrantMessage names a grant that is already on the
// surface. PetitionGrantedMessage says to repeat the rejected call with the
// same arguments. That is wrong here: generate_pdf's body is not a legal
// send_to_im request, and the empty schema is the whole contract.
func semanticPetitionUseLiveGrantMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	return "当前工具面已有 " + name + "。请立即调用 " + name + "，参数为 {}。"
}

// executionReasonPetitionLeftLight pins the prompt builder. A short lookup
// utterance is otherwise reclassified as a light prompt, which writes
// PromptProfile back to light and the authorizer strips the selection the
// petition just signed.
const executionReasonPetitionLeftLight = "petition admitted a selection the light prompt cannot run"

// leaveLightProfileForUnsafePetition moves a light turn onto the full
// execution contract when this petition added a selection the light
// authorizer would drop. Read-only additions stay on the light fence, and so
// does a pre-existing weather-card renderer the parent had already signed.
// The running loop's iteration ceiling is unchanged: GetMaxIterations floors
// a light budget at the host minimum, which already covers the generate
// pipeline. This only stops the light authorizer and the "do not generate
// documents" fence from contradicting the step this petition added.
func (c *sharedAgentLoopCallbacks) leaveLightProfileForUnsafePetition(parent tool.ToolPlan) {
	if c == nil || c.loopCtx == nil || c.semanticSurface == nil {
		return
	}
	if !c.loopCtx.Runtime.Execution.PromptIsLight() {
		return
	}
	if !semanticPetitionAddedUnsafeSelection(parent, c.semanticSurface.plan) {
		return
	}
	exec := c.loopCtx.Runtime.Execution
	full := fullExecutionProfile(executionReasonPetitionLeftLight)
	exec.Layer = full.Layer
	exec.TaskType = full.TaskType
	exec.PromptProfile = full.PromptProfile
	// ToolBudget 0 and IterationBudget 0 are the full profile's unlimited
	// budgets. A positive cap here would re-apply the light selection limit
	// and drop the file step. The running loop's iteration ceiling is
	// GetMaxIterations, which floors a small light budget at the host minimum.
	exec.ToolBudget = full.ToolBudget
	exec.IterationBudget = full.IterationBudget
	exec.Reason = full.Reason
	// The light lookup recorded only information.search.web. Profile filters
	// (catalog refresh, native PDF recovery) match contracts against that
	// list and would drop the file step this petition just signed. The full
	// profile matches any contract.
	exec.RequiredCapabilities = nil
	exec.DirectToolName = ""
	c.loopCtx.Runtime.Execution = exec
	c.surfaceRefreshPending = true
	if c.handler == nil {
		return
	}
	intentText := semanticUserIntentText(c.userText)
	c.systemPrompt = ensureTurnGrantPromptFence(c.systemPromptWithTaskAnchor(c.refreshedSystemPrompt(agent.CompactQueryForEmbedding(intentText))), turnGrantClassification(c.semanticSurface))
	c.systemPrompt = ensureContentRetrievalOrderPrompt(c.systemPrompt, c.userText, semanticSurfaceIsModelDiscovery(c.semanticSurface), c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil)
	c.notePluginPromptGrants()
	c.petitionPromptReady = true
	log.Printf("[semantic-routing] petition left the light prompt: plan has a selection the light authorizer would drop")
}

func semanticPetitionAddedUnsafeSelection(parent, child tool.ToolPlan) bool {
	kept := make(map[string]struct{}, len(parent.Selections))
	for _, selection := range parent.Selections {
		if id := semanticSelectionIdentity(selection); id != "" {
			kept[id] = struct{}{}
		}
	}
	for _, selection := range child.Selections {
		id := semanticSelectionIdentity(selection)
		if id == "" {
			continue
		}
		if _, ok := kept[id]; ok {
			continue
		}
		if !tool.IsLightPromptSafeSelection(selection) {
			return true
		}
	}
	return false
}

func semanticSelectionIdentity(selection tool.PlannedSelection) string {
	if id := strings.TrimSpace(selection.NeedID); id != "" {
		return id
	}
	return strings.TrimSpace(selection.ID)
}

// PetitionSystemPrompt implements the core loop's optional prompt copy. The
// petition itself does not execute a tool, so the post-batch refresher does
// not run; without this copy the next request would still show the light fence.
func (c *sharedAgentLoopCallbacks) PetitionSystemPrompt() string {
	if c == nil || !c.petitionPromptReady {
		return ""
	}
	c.petitionPromptReady = false
	return c.systemPrompt
}

// semanticPetitionFailureConsumesBudget reports whether a failed expansion
// spends the class budget. A policy or coverage rejection does. An authority
// mismatch does not: the class stays open for a different name, and the
// failed name is recorded so it cannot re-enter the planner.
func semanticPetitionFailureConsumesBudget(err error) bool {
	if err == nil {
		return false
	}
	return !strings.Contains(err.Error(), "alters parent authority")
}

func (c *sharedAgentLoopCallbacks) notePetitionAuthorityMiss(name string, effectful bool) {
	if c == nil {
		return
	}
	if c.semanticPetitionDenied == nil {
		c.semanticPetitionDenied = map[string]struct{}{}
	}
	c.semanticPetitionDenied[name] = struct{}{}
	if effectful {
		c.semanticEffectfulPetitionConsumed = false
	} else {
		c.semanticPetitionConsumed = false
	}
}

func legacySQLDatabaseToolName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "database" || n == "database_query"
}

func (c *sharedAgentLoopCallbacks) legacyPetitionAllows(name string) bool {
	if c == nil || len(c.legacyPetitionTools) == 0 {
		return false
	}
	name = strings.TrimSpace(name)
	if c.legacyPetitionTools[name] {
		return true
	}
	for stored := range c.legacyPetitionTools {
		if strings.EqualFold(stored, name) {
			return true
		}
	}
	return false
}

func (c *sharedAgentLoopCallbacks) maybeOverlaySQLDatabaseForTurn(userText string) {
	if c == nil || c.semanticSurface == nil {
		return
	}
	if strings.TrimSpace(userText) == "" {
		userText = c.userText
	}
	if unsupportedExternalDatabaseUserText(userText) || !sqlDatabaseFollowUpUserText(userText) {
		return
	}
	if c.semanticGrantNamed("database") || c.legacyPetitionAllows("database") {
		return
	}
	_, _ = c.grantLegacySQLDatabasePetition("database")
}

func (c *sharedAgentLoopCallbacks) maybeOverlayDocumentContinuationForTurn(userText string) {
	if c == nil || c.semanticSurface == nil {
		return
	}
	userText = c.autoExtractContinuationText(userText)
	if !agent.AutoExtractNeedsContinuation(userText) {
		return
	}
	// A bound document.read grant already pages this file with no path
	// parameter. Overlaying write-capable office would be extra privilege.
	if semanticLiveGrantNameForCapability(c.semanticSurface, "document.read.local") != "" {
		return
	}
	for _, name := range agent.AutoExtractContinuationToolNames() {
		if c.semanticGrantNamed(name) || c.legacyPetitionAllows(name) {
			return
		}
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	var added []string
	if c.legacyContinuationReaders == nil {
		c.legacyContinuationReaders = map[string]bool{}
	}
	for _, name := range agent.AutoExtractContinuationToolNames() {
		if c.continuationOverlayDefinitionByName(name) == nil {
			continue
		}
		c.legacyPetitionTools[name] = true
		c.legacyContinuationReaders[name] = true
		added = append(added, name)
		// One host-owned continuation reader is enough; prefer read_document
		// (listed first) over write-capable office.
		break
	}
	if len(added) > 0 {
		log.Printf("[doc-extract] continuation overlay truncated=true tools=%v", added)
	}
}

// maybeOverlayBuiltinPDFOCR lists ocr_recognize when text inject refused an
// oversized PDF. The built-in PP-OCRv6 engine reads page images to a file.
// Encrypted and malformed files are not offered this path.
func (c *sharedAgentLoopCallbacks) maybeOverlayBuiltinPDFOCR(userText string) {
	if c == nil || c.semanticSurface == nil {
		return
	}
	text := c.extractBearingTurnText(userText)
	records := agent.AutoExtractTerminalRecords(text)
	if !agent.TerminalExtractOffersBuiltinOCR(records) && !agent.AutoExtractRequestsBuiltinOCR(text) {
		return
	}
	if c.semanticGrantNamed("ocr_recognize") || c.legacyPetitionAllows("ocr_recognize") {
		return
	}
	if c.liveLegacyPetitionDefinitionByName("ocr_recognize") == nil {
		return
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools["ocr_recognize"] = true
	log.Printf("[doc-extract] builtin ocr overlay tools=[ocr_recognize]")
}

// maybeOverlayBuiltinImageOCRForNonVision automatically exposes the built-in
// ocr_recognize tool whenever the active LLM does not support vision and the
// turn includes an image (attachment, pasted/selected local image path, or
// non-vision image fallback notice). Local OCR is a foundational fallback for
// non-vision models and must be immediately callable without extra discovery.
func (c *sharedAgentLoopCallbacks) maybeOverlayBuiltinImageOCRForNonVision(userText string) {
	if c == nil || c.semanticSurface == nil || c.llmCfg.SupportsVision {
		return
	}
	if !c.workflowVisiblePolicyAdmits("ocr_recognize") {
		return
	}
	if c.semanticGrantNamed("ocr_recognize") || c.legacyPetitionAllows("ocr_recognize") {
		return
	}
	if !c.turnHasImageInput(userText) {
		return
	}
	if c.liveLegacyPetitionDefinitionByName("ocr_recognize") == nil {
		return
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools["ocr_recognize"] = true
	log.Printf("[semantic-routing] non-vision LLM image fallback overlay tools=[ocr_recognize]")
}

func (c *sharedAgentLoopCallbacks) turnHasImageInput(userText string) bool {
	if c != nil && c.semanticSurface != nil && c.semanticSurface.replan != nil {
		for _, att := range c.semanticSurface.replan.Attachments {
			if strings.EqualFold(strings.TrimSpace(att.Type), "image") ||
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(att.MimeType)), "image/") ||
				hasImageFileExtension(att.FileName) {
				return true
			}
		}
	}
	for _, candidate := range []string{userText, c.userText} {
		if textHasImageInputHint(candidate) {
			return true
		}
	}
	return false
}

func textHasImageInputHint(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if strings.Contains(text, "当前模型不支持图片理解") {
		return true
	}
	lower := strings.ToLower(text)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp"} {
		for start := 0; ; {
			idx := strings.Index(lower[start:], ext)
			if idx < 0 {
				break
			}
			end := start + idx + len(ext)
			if end == len(lower) || !isImageExtIdentChar(lower[end]) {
				return true
			}
			start = end
		}
	}
	return false
}

func hasImageFileExtension(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	default:
		return false
	}
}

func isImageExtIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

// extractBearingTurnText is the extract the execution gate can see.
// The raw picker (c.userText) has no error_class; the expanded inject is the
// newest checkpoint user message. A bare 「继续」 is skipped so the previous
// inject still closes the file. A newer question that is not a continuation
// does not inherit that close.
func (c *sharedAgentLoopCallbacks) extractBearingTurnText(userText string) string {
	var b strings.Builder
	if c != nil && c.loopCtx != nil {
		if expanded := strings.TrimSpace(c.loopCtx.autoExtractExpandedText); agent.TextHasAutoExtractRecord(expanded) {
			b.WriteString(expanded)
			b.WriteByte('\n')
		}
	}
	if agent.TextHasAutoExtractRecord(userText) {
		b.WriteString(userText)
		return b.String()
	}
	if c == nil {
		return b.String()
	}
	for i := len(c.checkpointHistory) - 1; i >= 0; i-- {
		if c.checkpointHistory[i].Role != "user" {
			continue
		}
		text := conversationEntryText(c.checkpointHistory[i].Content)
		if bareContinuationUtterance(text) {
			continue
		}
		if agent.TextHasAutoExtractRecord(text) {
			b.WriteString(text)
		}
		break
	}
	return b.String()
}

func (c *sharedAgentLoopCallbacks) terminalDocumentToolDenial(name, argsJSON string) string {
	if c == nil {
		return ""
	}
	records := agent.AutoExtractTerminalRecords(c.extractBearingTurnText(c.userText))
	return agent.ToolCallBypassesTerminalDocument(name, argsJSON, records)
}

func bareContinuationUtterance(text string) bool {
	s := strings.TrimSpace(text)
	s = strings.Trim(s, "。.!！ ")
	switch strings.ToLower(s) {
	case "继续", "continue", "接着", "接着做", "go on", "重试":
		return true
	default:
		return false
	}
}

// maybeOverlaySpilledToolResultReader lists read_tool_result on the next
// request after a tool result or argument preview was spilled. The handle
// footer tells the model to page the full payload with that tool; a closed
// semantic surface otherwise rejects the call as unrendered.
func (c *sharedAgentLoopCallbacks) maybeOverlaySpilledToolResultReader() {
	if c == nil || c.semanticSurface == nil {
		return
	}
	const name = "read_tool_result"
	if c.semanticGrantNamed(name) || c.legacyPetitionAllows(name) {
		return
	}
	if !c.activateSpilledToolResultReader() {
		return
	}
	log.Printf("[tool-result] overlay %s because a spilled handle is in this turn", name)
}

// grantSpilledToolResultReader admits read_tool_result when the model calls
// it after a spill but the name was not on the frozen request surface.
// The call itself does not run; the next request lists the reader.
func (c *sharedAgentLoopCallbacks) grantSpilledToolResultReader() (bool, string) {
	if !c.activateSpilledToolResultReader() {
		return false, ""
	}
	log.Printf("[tool-result] petition granted read_tool_result for spilled handle")
	return true, agentruntime.PetitionGrantedMessage("read_tool_result")
}

func (c *sharedAgentLoopCallbacks) noteContextCheckpointReader(conversation []interface{}) {
	if c == nil || c.contextCheckpointReader || !conversationHasToolResultHandle(conversation) {
		return
	}
	c.contextCheckpointReader = true
}

func conversationHasToolResultHandle(msgs []interface{}) bool {
	for _, msg := range msgs {
		_, content := agent.ExtractRoleContent(msg)
		if strings.Contains(content, toolresult.HandleFooterMarker) {
			return true
		}
	}
	return false
}

func (c *sharedAgentLoopCallbacks) activateSpilledToolResultReader() bool {
	if c == nil || c.handler == nil {
		return false
	}
	// A context checkpoint is a user message with the same handle footer.
	// checkpointHistory still holds the pre-spill transcript on this request.
	if !c.contextCheckpointReader && !historyHasToolResultHandle(c.checkpointHistory) {
		return false
	}
	const name = "read_tool_result"
	if c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil && !c.loopCtx.LansengerGroupPermissions.allowsTool(name) {
		return false
	}
	policyOwner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	if !c.handler.isWorkflowToolAllowedForOwner(policyOwner, name) {
		return false
	}
	if c.liveLegacyPetitionDefinitionByName(name) == nil {
		return false
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	if c.legacyContinuationReaders == nil {
		c.legacyContinuationReaders = map[string]bool{}
	}
	c.legacyPetitionTools[name] = true
	c.legacyContinuationReaders[name] = true
	// Do not rewrite c.tools here. BuildToolsForModelRequest appends this name
	// when it renders the next request. Attaching it to the previous snapshot
	// would publish a reader the current receipt did not list.
	return true
}

func historyHasToolResultHandle(entries []agent.ConversationEntry) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Role {
		case "tool":
			if strings.Contains(conversationEntryText(entries[i].Content), toolresult.HandleFooterMarker) {
				return true
			}
		case "assistant":
			if entries[i].ToolCalls == nil {
				continue
			}
			data, err := json.Marshal(entries[i].ToolCalls)
			if err == nil && strings.Contains(string(data), toolresult.HandleFooterMarker) {
				return true
			}
		}
	}
	return false
}

func (c *sharedAgentLoopCallbacks) autoExtractContinuationText(userText string) string {
	if agent.AutoExtractNeedsContinuation(userText) {
		return userText
	}
	if c == nil {
		return userText
	}
	if strings.TrimSpace(userText) == "" && agent.AutoExtractNeedsContinuation(c.userText) {
		return c.userText
	}
	// Expansion happens when preparing user content, after routing. The raw
	// picker prompt never contains truncated=true; the injected extract does.
	for i := len(c.checkpointHistory) - 1; i >= 0; i-- {
		if c.checkpointHistory[i].Role != "user" {
			continue
		}
		text := conversationEntryText(c.checkpointHistory[i].Content)
		if agent.AutoExtractNeedsContinuation(text) {
			return text
		}
		break
	}
	return userText
}

func (c *sharedAgentLoopCallbacks) continuationOverlayDefinitionByName(name string) map[string]interface{} {
	def := c.liveLegacyPetitionDefinitionByName(name)
	if def == nil {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(name), "office") {
		return restrictOfficeDefinitionToContinuationRead(def)
	}
	return cloneMISInterfaceMap(def)
}

func restrictOfficeDefinitionToContinuationRead(def map[string]interface{}) map[string]interface{} {
	out := cloneMISInterfaceMap(def)
	fn, _ := out["function"].(map[string]interface{})
	if fn == nil {
		return out
	}
	fn["description"] = "Read a local document to page a truncated auto_extract. action: read_document (preferred), read_excel, read_pptx. Use offset=next_offset when truncated=true. Write and generate actions are not available."
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if props != nil {
		if action, ok := props["action"].(map[string]interface{}); ok {
			action["description"] = "read_document/read_doc/read_docx/read_pdf/read_excel/read_pptx"
			action["enum"] = []interface{}{"read_document", "read_doc", "read_docx", "read_pdf", "read_excel", "read_pptx"}
		}
		for _, writeKey := range []string{"content", "title", "data", "preview", "doc_type"} {
			delete(props, writeKey)
		}
	}
	return out
}

func officeContinuationReadAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "read_document", "read", "read_doc", "read_docx", "read_pdf", "read_word", "read_excel", "read_pptx":
		return true
	default:
		return false
	}
}

func officeActionFromArgsJSON(argsJSON string) string {
	var args map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &args) != nil {
		return ""
	}
	action, _ := args["action"].(string)
	return action
}

func (c *sharedAgentLoopCallbacks) continuationOverlayDenial(name, argsJSON string) string {
	if c == nil || !c.legacyPetitionAllows(name) || !strings.EqualFold(strings.TrimSpace(name), "office") {
		return ""
	}
	action := officeActionFromArgsJSON(argsJSON)
	if strings.TrimSpace(action) == "" || officeContinuationReadAction(action) {
		return ""
	}
	return fmt.Sprintf("[system rejected] continuation overlay office action %q is read-only; call read_document with offset=next_offset", action)
}

func (c *sharedAgentLoopCallbacks) continuationOverlayArgsJSON(name, argsJSON string) string {
	if c == nil || !c.legacyPetitionAllows(name) || !strings.EqualFold(strings.TrimSpace(name), "office") {
		return argsJSON
	}
	if strings.TrimSpace(officeActionFromArgsJSON(argsJSON)) != "" {
		return argsJSON
	}
	var args map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || args == nil {
		args = map[string]interface{}{}
	}
	args["action"] = "read_document"
	encoded, err := json.Marshal(args)
	if err != nil {
		return argsJSON
	}
	return string(encoded)
}

func (c *sharedAgentLoopCallbacks) semanticGrantNamed(name string) bool {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.grants == nil {
		return false
	}
	grant, ok := c.semanticSurface.grants[strings.TrimSpace(name)]
	return ok && strings.TrimSpace(grant.Token) != ""
}

// toolOnCurrentRequestSurface reports whether name was listed on the exact
// surface the model is answering from. A semantic surface tracks rendered
// function names; a legacy surface snapshots the definitions sent with the
// request. Denial guidance must consult this instead of only
// semanticGrantNamed: a legacy surface (including a parent-carry continuation)
// has no semantic grants even when write_file is right there in its function
// list.
func (c *sharedAgentLoopCallbacks) toolOnCurrentRequestSurface(name string) bool {
	name = strings.TrimSpace(name)
	if c == nil || name == "" {
		return false
	}
	if c.semanticSurface != nil {
		if c.semanticSurface.rendered != nil {
			return c.semanticSurface.rendered[name]
		}
		return false
	}
	if c.legacySurface.HasSnapshot() {
		return c.legacySurface.Allows(name)
	}
	return toolListContainsName(c.tools, name)
}

// fileWriteDiscoveryLoader names the discovery tool that actually exists on
// this request surface. Semantic surfaces carry tools_search; a legacy surface
// without write_file must point at discover_tool, which can grant it onto the
// next request. An empty result means the legacy snapshot carries neither
// discovery entry, so the denial must not invent one.
func (c *sharedAgentLoopCallbacks) fileWriteDiscoveryLoader() string {
	if c == nil || c.semanticSurface != nil {
		return semanticToolsSearchName
	}
	if c.toolOnCurrentRequestSurface(legacyDiscoverToolName) {
		return legacyDiscoverToolName
	}
	if c.legacySurface.HasSnapshot() && !c.toolOnCurrentRequestSurface(semanticToolsSearchName) {
		return ""
	}
	return semanticToolsSearchName
}

// chatTaskHostTool is a conversation-control name this loop is allowed to run.
// It is not a semantic grant. A foreground chat turn sees the handoff tools.
// A background chat task sees only the question it may ask the user.
func (c *sharedAgentLoopCallbacks) chatTaskHostTool(name string) bool {
	if c == nil || c.loopCtx == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if strings.TrimSpace(c.loopCtx.ChatTaskID) != "" {
		return name == chatTaskToolRequestInput
	}
	if !c.loopCtx.OfferChatTaskDispatch {
		return false
	}
	switch name {
	case chatTaskToolDispatch, chatTaskToolSteer, chatTaskToolStop:
		return true
	default:
		return false
	}
}

func (c *sharedAgentLoopCallbacks) chatTaskControlDefinitions() []map[string]interface{} {
	if c == nil || c.loopCtx == nil {
		return nil
	}
	if strings.TrimSpace(c.loopCtx.ChatTaskID) != "" {
		return chatTaskWorkerControlDefinitions()
	}
	if !c.loopCtx.OfferChatTaskDispatch {
		return nil
	}
	if c.loopCtx.chatTaskHandoffSent() {
		return chatTaskAfterHandoffDefinitions()
	}
	return chatTaskForegroundHandoffDefinitions()
}

func (c *sharedAgentLoopCallbacks) chatTaskHandoffAlreadySent() bool {
	return c != nil && c.loopCtx != nil && c.loopCtx.chatTaskHandoffSent()
}

func (c *sharedAgentLoopCallbacks) chatTaskHandoffAdmissionMessage() string {
	if c.chatTaskHandoffAlreadySent() {
		return chatTaskAlreadyHandedOffMessage
	}
	if c != nil && c.loopCtx != nil {
		c.loopCtx.mu.RLock()
		needed := c.loopCtx.ForegroundHandoffNeeded
		c.loopCtx.mu.RUnlock()
		if needed {
			return chatTaskComputerUseHandoffMessage
		}
	}
	return chatTaskHandoffRequiredMessage
}

// foregroundHandoffOnly reports that this desktop chat turn may no longer run
// work tools. That is true once computer use was refused, and once dispatch
// or steer has already succeeded. A call count does not close the list.
func (c *sharedAgentLoopCallbacks) foregroundHandoffOnly() bool {
	if c == nil || c.loopCtx == nil || !c.loopCtx.OfferChatTaskDispatch || strings.TrimSpace(c.loopCtx.ChatTaskID) != "" {
		return false
	}
	c.loopCtx.mu.RLock()
	handedOff := c.loopCtx.ChatTaskHandoffSent
	needed := c.loopCtx.ForegroundHandoffNeeded
	c.loopCtx.mu.RUnlock()
	return handedOff || needed
}

// withRequestControlTools publishes host controls beside the capability
// surface. Discovery stays on a governed surface until the handoff replaces
// that surface. The two lists are deduped so a legacy catalog that already
// carries the same names does not list them twice.
func (c *sharedAgentLoopCallbacks) withRequestControlTools(definitions []map[string]interface{}) []map[string]interface{} {
	control := c.chatTaskControlDefinitions()
	if c.foregroundHandoffOnly() && len(control) > 0 {
		return control
	}
	if c != nil && c.semanticSurface != nil {
		definitions = appendUniqueToolDefs(definitions, []map[string]interface{}{semanticToolsSearchDefinition()})
	}
	return appendUniqueToolDefs(definitions, control)
}

func appendUniqueToolDefs(base, extra []map[string]interface{}) []map[string]interface{} {
	if len(extra) == 0 {
		return base
	}
	present := map[string]bool{}
	for _, def := range base {
		if name := strings.TrimSpace(extractToolName(def)); name != "" {
			present[name] = true
		}
	}
	out := base
	for _, def := range extra {
		name := strings.TrimSpace(extractToolName(def))
		if name == "" || present[name] {
			continue
		}
		present[name] = true
		out = append(out, def)
	}
	return out
}

func (c *sharedAgentLoopCallbacks) setVisibleToolDefinitions(definitions []map[string]interface{}) {
	if c == nil {
		return
	}
	// Sync and replan publish the grant closure, not the request the model
	// may call. Once the handoff has closed work tools, those callers must
	// not put bash back on the host record: the next denial treats a name
	// left in rendered as listed, and a refresh can issue it again.
	// Companion surfaces are closed by their own predicate and do not take
	// the chat handoff.
	if c.foregroundHandoffOnly() && !fileCompanionToolsDisabled(c.userID) && !petCompanionToolsDisabled(c.userID) {
		if control := c.chatTaskControlDefinitions(); len(control) > 0 {
			definitions = control
		}
		c.tools = definitions
	} else {
		c.tools = c.appendLegacyPetitionedDatabaseTools(definitions)
	}
	// surface.rendered is the host record of names emitted on this surface.
	// A coordinator publish leaves that map empty, so a live grant looks
	// unlisted and a successor denial cannot name it. Record only when the
	// map exists: a nil map means the caller is not tracking emission.
	// Callers pass the full adopted list, not a delta. Replacing the set in
	// place (same map pointer) drops a name that left the list, so a later
	// denial cannot call it listed and an incremental refresh can issue it
	// again. A sticky union left the old name true forever.
	if c.semanticSurface == nil || c.semanticSurface.rendered == nil {
		return
	}
	rendered := c.semanticSurface.rendered
	for name := range rendered {
		delete(rendered, name)
	}
	for _, def := range c.tools {
		name := strings.TrimSpace(extractToolName(def))
		if name == "" {
			continue
		}
		rendered[name] = true
	}
	c.noteDiscoveryWorkSurface()
}

// noteDiscoveryWorkSurface remembers work tools a discovery turn actually
// published. The start-of-turn list is only the directory. A later short
// reply keeps bash and office from here, and does not keep the presets.
func (c *sharedAgentLoopCallbacks) noteDiscoveryWorkSurface() {
	if c == nil || c.handler == nil || strings.TrimSpace(c.userID) == "" || c.foregroundHandoffOnly() {
		return
	}
	if !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return
	}
	c.handler.noteParentExecutionUnion(c.userID, c.tools)
}

// grantLegacySSHPetition rescues a direct ssh call on a turn without a
// managed surface (routing-miss fallback or legacy-router turns). The live
// legacy ssh tool is connect-capable and is the exact surface leftover
// exposes for a non-degraded LabelSSH miss, so petitioning for it costs no
// authority the turn would not otherwise have had. The same effectful-petition
// budget and group-policy gate as managed petitions apply.
func (c *sharedAgentLoopCallbacks) grantLegacySSHPetition(name string) (bool, string) {
	return c.overlayLegacySSHTool(name, "legacy_overlay", true)
}

// overlayLegacySSHTool puts the builtin ssh tool on a turn that has no
// managed surface. The schema is the full action=connect/exec tool.
// consumeBudget is true for that surface-less rescue. The
// [ssh-rescue:...] token is the trajectory marker for the layer.
func (c *sharedAgentLoopCallbacks) overlayLegacySSHTool(name, layer string, consumeBudget bool) (bool, string) {
	name = strings.TrimSpace(name)
	layer = strings.TrimSpace(layer)
	if name != "ssh" || layer == "" {
		return false, ""
	}
	if c == nil || c.handler == nil || c.handler.registry == nil {
		return false, ""
	}
	if c.groupPolicy() != nil {
		return false, ""
	}
	if consumeBudget && c.semanticEffectfulPetitionConsumed {
		return false, ""
	}
	if _, ok := c.handler.registry.Get("ssh"); !ok {
		return false, ""
	}
	if consumeBudget {
		c.semanticEffectfulPetitionConsumed = true
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools[name] = true
	c.tools = c.appendLegacyPetitionedDatabaseTools(c.tools)
	logSSHAvailabilityEvent("rescue", "layer="+layer)
	log.Printf("[semantic-routing] tool petition %q granted via live legacy ssh tool (%s)", name, layer)
	// The generic message says "re-issue with unchanged arguments", but the
	// legacy ssh schema requires action=connect/exec/... — name the shape so
	// the model does not burn an iteration discovering it (production
	// 2026-09-18 14:41: the re-issued connect-shaped call was refused for a
	// missing action parameter).
	return true, fmt.Sprintf("工具 ssh 已由主机授权并加入当前工具面，请立即重新发起调用：这是完整的 ssh 工具，必须带 action 参数（如 {\"action\":\"connect\",\"host\":...,\"user\":...,\"password\":...}，或 action=exec 加 session_id 和 command）。[ssh-rescue:%s]", layer)
}

// grantVisionFallthroughPetition admits one governed tool on a closed
// vision-fallthrough surface. A fallthrough turn's planner verdict is "the
// staged image answers this", so it renders no name-router surface and may
// render nothing at all — yet it is still an agentic turn whose model sees
// the full assistant prompt and can honestly conclude the picture alone is
// not enough (a geolocation question needs web_search, an EXIF read needs
// bash). It carries no managed surface the expansion path above could
// widen, so without this rescue the only recoverable names were ssh and the
// SQL adapters: every other petition stranded the loop on an empty surface
// (production 2026-10-15 06:40: 「这是哪？」 with a staged photo had
// manage_skill, bash, discover_tool, web_search and image_search denied
// five iterations in a row, then hard-exited).
//
// The admission contract is the managed petition's, applied to the legacy
// overlay channel: the closed name→capability inventory, one read-only and
// one effectful grant per turn, the group-policy gate for effectful names,
// and no grant for a name the live host cannot render. Granting a name does
// not weaken the turn's vision-only intent — it converts an impossible
// request into the governed retry the core loop already models.
func (c *sharedAgentLoopCallbacks) grantVisionFallthroughPetition(name string) (bool, string) {
	if !loopContextIsVisionFallthrough(c.loopCtx) || c.handler == nil {
		return false, ""
	}
	name = strings.TrimSpace(name)
	_, petitionable := semanticPetitionableCapabilities[name]
	// manage_skill sits outside the managed petition inventory because a
	// governed turn must bind a skill through a managed selection. This path
	// is unmanaged: the adapter catalog already sanctions it as the
	// host-bound local skill runtime, and the action gate only executes
	// list/info/run on an installed skill — the same contract an unmanaged
	// full surface renders it under. It is effectful: run starts a process.
	if !petitionable && name != "manage_skill" {
		return false, ""
	}
	effectful := name == "manage_skill" || semanticPetitionIsEffectful(name)
	if _, denied := c.semanticPetitionDenied[name]; denied {
		return false, ""
	}
	if effectful {
		if c.semanticEffectfulPetitionConsumed || c.groupPolicy() != nil {
			return false, ""
		}
	} else if c.semanticPetitionConsumed {
		return false, ""
	}
	// Resolve with the overlay's own renderer before spending the budget: a
	// petitionable name the live host cannot render (no provision or no host
	// definition on this build) is an authority miss, not a consumed
	// petition.
	if c.liveLegacyPetitionDefinitionByName(name) == nil {
		c.notePetitionAuthorityMiss(name, effectful)
		return false, ""
	}
	if effectful {
		c.semanticEffectfulPetitionConsumed = true
	} else {
		c.semanticPetitionConsumed = true
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools[name] = true
	c.tools = c.appendLegacyPetitionedDatabaseTools(c.tools)
	log.Printf("[semantic-routing] vision-fallthrough tool petition %q granted via legacy overlay", name)
	return true, semanticPetitionGrantedMessage(name)
}

// liveLegacyPetitionDefinitionByName resolves an overlaid petitioned tool's
// definition. SQL database names go through the reviewed adapter lookup; ssh
// resolves from the builtin registry (its legacy definition is unpublished
// from managed catalogs, not from the registry).
func (c *sharedAgentLoopCallbacks) liveLegacyPetitionDefinitionByName(name string) map[string]interface{} {
	if c == nil || c.handler == nil {
		return nil
	}
	if def := c.handler.liveLegacyDefinitionByName(name); def != nil {
		return def
	}
	// Continuation readers may exist on the host registry without a reviewed
	// adapter provision (read_document is a core reader, not a petitionable
	// write adapter). Overlay must still be able to render them.
	for _, continuation := range agent.AutoExtractContinuationToolNames() {
		if strings.EqualFold(continuation, name) {
			return c.handler.continuationHostDefinitionByName(name)
		}
	}
	// The spill footer names this reader. It is a host builtin, not a semantic
	// grant, and the managed catalog does not publish it on an ssh-only turn.
	if strings.EqualFold(strings.TrimSpace(name), "read_tool_result") {
		return c.handler.continuationHostDefinitionByName(name)
	}
	if spec, ok := lookupSemanticHostBuiltin(name); ok && c.handler.registry != nil {
		registered, exists := c.handler.registry.Get(spec.Name)
		if exists && registered != nil && registered.Status == RegToolAvailable {
			return registeredToolToDef(*registered)
		}
	}
	if strings.TrimSpace(name) != "ssh" || c.handler.registry == nil {
		return nil
	}
	registered, ok := c.handler.registry.Get("ssh")
	if !ok || registered == nil || registered.Status != RegToolAvailable {
		return nil
	}
	return registeredToolToDef(*registered)
}

func (c *sharedAgentLoopCallbacks) grantLegacySQLDatabasePetition(name string) (bool, string) {
	name = strings.TrimSpace(name)
	if !legacySQLDatabaseToolName(name) {
		return false, ""
	}
	if c == nil || c.handler == nil {
		return false, ""
	}
	if unsupportedExternalDatabaseUserText(c.userText) {
		return false, ""
	}
	def := c.handler.liveLegacyDefinitionByName(name)
	if def == nil {
		return false, ""
	}
	if c.legacyPetitionTools == nil {
		c.legacyPetitionTools = map[string]bool{}
	}
	c.legacyPetitionTools[name] = true
	c.tools = c.appendLegacyPetitionedDatabaseTools(c.tools)
	log.Printf("[semantic-routing] tool petition %q granted via live SQL database adapter", name)
	return true, semanticPetitionGrantedMessage(name)
}

func (c *sharedAgentLoopCallbacks) appendLegacyPetitionedDatabaseTools(definitions []map[string]interface{}) []map[string]interface{} {
	if c == nil || c.handler == nil || len(c.legacyPetitionTools) == 0 {
		return definitions
	}
	present := map[string]bool{}
	for _, def := range definitions {
		if name := extractToolName(def); name != "" {
			present[name] = true
		}
	}
	for name := range c.legacyPetitionTools {
		if present[name] {
			continue
		}
		if def := c.discoveryOverlayDefs[name]; def != nil {
			definitions = append(definitions, cloneMISInterfaceMap(def))
			continue
		}
		// Continuation readers render the narrowed read-only contract; an
		// explicitly petitioned name keeps its full host definition (a
		// petitioned office is for document write, not extract paging).
		if c.legacyContinuationReaders[name] {
			if def := c.continuationOverlayDefinitionByName(name); def != nil {
				definitions = append(definitions, def)
			}
			continue
		}
		if def := c.liveLegacyPetitionDefinitionByName(name); def != nil {
			definitions = append(definitions, cloneMISInterfaceMap(def))
		}
	}
	// The registry manage_skill schema advertises install and governance
	// actions this path rejects at execution; publish the same narrowed
	// contract an unmanaged full surface does (list/info/run only).
	return narrowLegacyManageSkillSurface(definitions)
}

func (h *IMMessageHandler) liveLegacyDefinitionByName(name string) map[string]interface{} {
	name = strings.TrimSpace(name)
	if h == nil || name == "" {
		return nil
	}
	if _, ok := tool.LegacyAdapterProvisionForTool(name, time.Now().UTC()); !ok {
		return nil
	}
	live, _ := h.unmanagedLegacyHostDefinitions()
	for _, def := range live {
		if extractToolName(def) == name {
			return def
		}
	}
	if h.registry != nil {
		for _, def := range NewDynamicToolBuilder(h.registry).BuildAll() {
			if extractToolName(def) == name {
				return def
			}
		}
	}
	return nil
}

// continuationHostDefinitionByName looks up a host-owned tool definition
// without requiring a reviewed adapter provision. Used for truncated
// auto_extract continuation readers such as read_document.
func (h *IMMessageHandler) continuationHostDefinitionByName(name string) map[string]interface{} {
	name = strings.TrimSpace(name)
	if h == nil || name == "" {
		return nil
	}
	if h.registry != nil {
		if registered, ok := h.registry.Get(name); ok && registered != nil && registered.Status == RegToolAvailable {
			return registeredToolToDef(*registered)
		}
		for _, def := range NewDynamicToolBuilder(h.registry).BuildAll() {
			if extractToolName(def) == name {
				return def
			}
		}
	}
	live, _ := h.unmanagedLegacyHostDefinitions()
	for _, def := range live {
		if extractToolName(def) == name {
			return def
		}
	}
	return nil
}

// exposeAlreadyPlannedPetition issues a selection that is already in the plan
// but not on the current surface. A held search batch still skips host-owned
// generate so flash models cannot run it in the same assistant message.
func (c *sharedAgentLoopCallbacks) exposeAlreadyPlannedPetition(name string, target semanticPetitionTarget) (bool, string) {
	if c == nil || c.semanticSurface == nil || target.Capability == "" {
		return false, ""
	}
	var err error
	if c.semanticHoldDependantIssue {
		_, err = refreshSemanticCallSurfaceSkipping(c.semanticSurface, hostOwnedGenerateSelection)
	} else {
		_, err = refreshSemanticCallSurface(c.semanticSurface)
	}
	if err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		return false, ""
	}
	if err := c.syncSemanticToolSurface(); err != nil {
		return false, ""
	}
	if _, ok := c.semanticSurface.grants[name]; ok {
		return true, semanticPetitionGrantedMessage(name)
	}
	if resolved := semanticLiveGrantNameForPetitionTarget(c.semanticSurface, target); resolved != "" {
		return true, semanticPetitionGrantedMessage(resolved)
	}
	return false, ""
}

func semanticLiveGrantNameForCapability(surface *semanticCallSurface, capability tool.CapabilityID) string {
	if surface == nil {
		return ""
	}
	return tool.LiveGrantNameForCapability(surface.plan, surface.grants, capability)
}

// openCodeFreeHostResult runs a free-model host tool without the semantic
// grant. The loop admits these names, then dispatches through
// ExecuteToolCallWithContext, which would otherwise reject them as
// selection_not_authorized because the planner never rendered them.
func (c *sharedAgentLoopCallbacks) openCodeFreeHostResult(name, argsJSON string) (string, bool) {
	if c == nil || !agent.OpenCodeFreeHostTool(c.GetLLMConfig(), name) {
		return "", false
	}
	argsJSON = confineOpenCodeFreeToolArgs(name, argsJSON, openCodeFreeWorkspace(c.handler, c.userID))
	return c.executeToolWithoutSemanticSurface(name, argsJSON), true
}

func (c *sharedAgentLoopCallbacks) ExecuteTool(name, argsJSON string) string {
	if c == nil || c.handler == nil {
		return "handler unavailable"
	}
	if c.sessionTurnDeniesTools() {
		return c.sessionToolClosedMessage()
	}
	// Companion document tools are host-owned and bound to the open file.
	// They execute before the legacy snapshot checks: their names are not in
	// the reviewed adapter catalog and must not need to be.
	if isFileCompanionHostTool(name) && fileCompanionToolsDisabled(c.userID) {
		// Same progress as the structured path: a render is the slowest thing
		// a companion turn does, and both entry points must say so.
		if c.onProgress != nil {
			c.onProgress(fileCompanionToolProgressText(name, argsJSON))
		}
		text, _ := c.handler.executeFileCompanionHostTool(c.userID, name, argsJSON)
		return text
	}
	if c.legacyPetitionAllows(name) {
		if denied := c.continuationOverlayDenial(name, argsJSON); denied != "" {
			return denied
		}
		return c.executeToolWithoutSemanticSurface(name, c.continuationOverlayArgsJSON(name, argsJSON))
	}
	if text, handled, _ := c.executeAdmittedSkillHostCall(name, argsJSON); handled {
		return text
	}
	if text, handled := c.openCodeFreeHostResult(name, argsJSON); handled {
		return text
	}
	if text, handled := c.executeDataOntologyHostTool(name, argsJSON); handled {
		return text
	}
	if c.semanticSurface != nil {
		if spent, ok := c.rejectManagedInstalledMCPSpent(name); ok {
			return spent.Result
		}
		if c.installedMCPSidecarCall(name) {
			return c.executeDiscoveredMCPGrant(name, argsJSON, "", "")
		}
		text := c.executeSemanticTool(name, argsJSON)
		c.noteGuidedSkillUseResult(name, text)
		return text
	}
	if c.discoveredMCPGrantNamed(name) {
		return c.executeDiscoveredMCPGrant(name, argsJSON, "", "")
	}
	if legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() && !c.legacySurface.Allows(name) {
		return legacyToolSurfaceDeniedText(name)
	}
	// Absolute gateway policy rejects legacy-model MCP/skill selection before
	// catalog/provision and argument checks: without a live reviewed adapter
	// provision the catalog check below would mask this more specific signal
	// with catalog_incomplete.
	if isLegacyModelMCPGateway(name) {
		return legacyModelMCPGatewayDeniedText()
	}
	if legacyModelManageSkillCallDenied(c.handler, name, argsJSON) {
		return legacyModelManageSkillGatewayDeniedText()
	}
	if legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() && !c.legacySurface.AllowsLiveProvision(name) {
		return legacyAdapterCatalogDeniedText(name)
	}
	if legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() {
		if err := c.legacySurface.AllowsArguments(name, argsJSON); err != nil {
			return legacyToolArgumentDeniedText(name, err)
		}
	}
	if c.legacySurface.IsClientTool(name) {
		clientTool, ok := clientToolForLoop(c.loopCtx, name)
		if !ok {
			return "[system rejected] client tool binding is unavailable"
		}
		return c.handler.dispatchClientToolCall(c.loopCtx, clientTool, "", argsJSON).Text
	}
	return c.executeToolWithoutSemanticSurface(name, argsJSON)
}

// ExecuteToolCall receives the model/provider tool-call identifier from the
// core loop. Semantic calls require it: synthesizing identity from a function
// name would merge unrelated calls and could replay the wrong effect.
func (c *sharedAgentLoopCallbacks) ExecuteToolCall(name, argsJSON, callID string) agent.ToolExecutionResult {
	return c.executeToolCallWithExecutionContext(name, argsJSON, callID, agent.ToolCallExecutionContext{})
}

func (c *sharedAgentLoopCallbacks) executeToolCallWithExecutionContext(name, argsJSON, callID string, execution agent.ToolCallExecutionContext) agent.ToolExecutionResult {
	if c != nil {
		setComputerUseTurnVision(c.llmCfg.SupportsVision)
		owner := computerUseOwnerFromLoop(c.loopCtx, c.userID)
		setComputerUseOwner(owner)
		// Bind the owner computed here for the whole call. The handler runs
		// later, including the managed desktop adapter, and another tab can
		// overwrite activeOwner during focus or input.
		pushComputerUseCallOwner(owner)
		defer popComputerUseCallOwner()
	}
	var result agent.ToolExecutionResult
	terminalDenial := ""
	if c != nil {
		terminalDenial = c.terminalDocumentToolDenial(name, argsJSON)
	}
	if c != nil && c.sessionTurnDeniesTools() {
		result = agent.ToolExecutionResult{Result: c.sessionToolClosedMessage(), Outcome: agent.ToolExecutionOutcomeError}
	} else if terminalDenial != "" {
		result = agent.ToolExecutionResult{Result: terminalDenial, Outcome: agent.ToolExecutionOutcomeError}
	} else if c != nil && isFileCompanionHostTool(name) && fileCompanionToolsDisabled(c.userID) {
		// The companion surface's executor. Handled before the legacy chain:
		// these host-owned names are not in the reviewed adapter catalog.
		if c.onProgress != nil {
			c.onProgress(fileCompanionToolProgressText(name, argsJSON))
		}
		text, ok := c.handler.executeFileCompanionHostTool(c.userID, name, argsJSON)
		outcome := agent.ToolExecutionOutcomeOK
		if !ok {
			outcome = agent.ToolExecutionOutcomeError
		}
		result = agent.ToolExecutionResult{Result: text, Outcome: outcome}
	} else if c != nil && c.legacyPetitionAllows(name) {
		result = c.ExecuteToolStructured(name, argsJSON)
	} else if text, handled, ok := c.executeAdmittedSkillHostCall(name, argsJSON); handled {
		outcome := agent.ToolExecutionOutcomeOK
		if !ok {
			outcome = agent.ToolExecutionOutcomeError
		}
		result = agent.ToolExecutionResult{Result: text, Outcome: outcome}
	} else if text, handled := c.openCodeFreeHostResult(name, argsJSON); handled {
		result = classifySharedLoopToolResult(name, text)
	} else if text, handled := c.executeDataOntologyHostTool(name, argsJSON); handled {
		result = agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK}
	} else if spent, ok := c.rejectManagedInstalledMCPSpent(name); ok {
		result = spent
	} else if c != nil && c.semanticSurface != nil && c.installedMCPSidecarCall(name) {
		result = semanticAgentToolExecutionResult(c.executeDiscoveredMCPGrant(name, argsJSON, callID, execution.SurfaceEpoch))
	} else if c != nil && c.semanticSurface != nil {
		result = c.semanticToolExecutionResult(c.executeSemanticToolCallWithEpoch(name, argsJSON, callID, execution.SurfaceEpoch))
		c.noteGuidedSkillUseResult(name, result.Result)
	} else if c != nil && c.discoveredMCPGrantNamed(name) {
		result = semanticAgentToolExecutionResult(c.executeDiscoveredMCPGrant(name, argsJSON, callID, execution.SurfaceEpoch))
	} else {
		if c != nil && legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() && !c.legacySurface.Allows(name) {
			result = agent.ToolExecutionResult{Result: legacyToolSurfaceDeniedText(name), Outcome: agent.ToolExecutionOutcomeError}
		} else if c != nil && isLegacyModelMCPGateway(name) {
			result = agent.ToolExecutionResult{Result: legacyModelMCPGatewayDeniedText(), Outcome: agent.ToolExecutionOutcomeError}
		} else if c != nil && legacyModelManageSkillCallDenied(c.handler, name, argsJSON) {
			result = agent.ToolExecutionResult{Result: legacyModelManageSkillGatewayDeniedText(), Outcome: agent.ToolExecutionOutcomeError}
		} else if c != nil && legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() && !c.legacySurface.AllowsLiveProvision(name) {
			result = agent.ToolExecutionResult{Result: legacyAdapterCatalogDeniedText(name), Outcome: agent.ToolExecutionOutcomeError}
		} else if c != nil && legacyCatalogOwnsTool(name) && c.legacySurface.HasSnapshot() {
			if err := c.legacySurface.AllowsArguments(name, argsJSON); err != nil {
				result = agent.ToolExecutionResult{Result: legacyToolArgumentDeniedText(name, err), Outcome: agent.ToolExecutionOutcomeError}
			} else if c.legacySurface.IsClientTool(name) {
				clientTool, ok := clientToolForLoop(c.loopCtx, name)
				if !ok {
					result = agent.ToolExecutionResult{Result: "[system rejected] client tool binding is unavailable", Outcome: agent.ToolExecutionOutcomeError}
				} else {
					dispatched := c.handler.dispatchClientToolCall(c.loopCtx, clientTool, callID, argsJSON)
					outcome := agent.ToolExecutionOutcomeOK
					if dispatched.Outcome != toolOutcomeSucceeded {
						outcome = agent.ToolExecutionOutcomeError
					}
					result = agent.ToolExecutionResult{Result: dispatched.Text, Outcome: outcome}
				}
			} else {
				result = c.ExecuteToolStructured(name, argsJSON)
			}
		} else if isLegacyModelMCPGateway(name) {
			result = agent.ToolExecutionResult{Result: legacyModelMCPGatewayDeniedText(), Outcome: agent.ToolExecutionOutcomeError}
		} else if legacyModelManageSkillCallDenied(c.handler, name, argsJSON) {
			result = agent.ToolExecutionResult{Result: legacyModelManageSkillGatewayDeniedText(), Outcome: agent.ToolExecutionOutcomeError}
		} else {
			result = c.ExecuteToolStructured(name, argsJSON)
		}
	}
	result = attachPendingComputerUseModelImage(result)
	result = c.applyLegacyToolExecutionOutcome(name, result)
	c.noteLegacySQLDataRead(name, argsJSON, result)
	return c.finishVisualPreview(name, argsJSON, result)
}

// BeginToolSurfaceEpoch is invoked by the shared core loop immediately before
// it sends one model request. The returned value never enters tool schemas or
// model arguments; it is retained by the loop and paired with tool calls from
// that response only.
func (c *sharedAgentLoopCallbacks) BeginToolSurfaceEpoch(iteration int) string {
	_ = iteration
	if c == nil {
		return ""
	}
	// A finished managed call may use the sidecar grant on this request.
	// A call that is still awaiting its receipt may not: that sidecar grant
	// would be a second tools/call of the same name.
	c.retainAwaitingManagedMCPSpent()
	var epoch string
	if c.semanticSurface != nil {
		epoch = c.semanticSurface.beginEpoch()
	} else {
		epoch = c.legacySurface.beginEpoch()
	}
	// Retire the previous sidecar epoch before this request's tools are
	// rendered. A publish that replaces the sidecar adopts the same epoch
	// again after the new grants exist.
	c.requestSurfaceEpoch = epoch
	c.adoptInstalledMCPRequestEpoch()
	return epoch
}

// adoptInstalledMCPRequestEpoch stamps the sidecar with the epoch this
// request already returned to the loop. The managed surface keeps its own
// beginEpoch digest; copying that digest here is what makes a superseded
// response fail closed on a stable server__tool name.
func (c *sharedAgentLoopCallbacks) adoptInstalledMCPRequestEpoch() {
	if c == nil || c.discoveredMCPSurface == nil || c.discoveredMCPSurface == c.semanticSurface {
		return
	}
	c.discoveredMCPSurface.adoptRequestEpoch(c.requestSurfaceEpoch)
}

// installedMCPSidecarEpochAdmits is the only stale-epoch exception for an
// installed MCP call. The name must be a live sidecar grant the managed
// surface does not hold, and that sidecar must still be on this request's
// epoch or on the one same-family continuation that epoch snapshotted.
func (c *sharedAgentLoopCallbacks) installedMCPSidecarEpochAdmits(epoch, name string) bool {
	if !c.installedMCPSidecarCall(name) {
		return false
	}
	surface := c.discoveredMCPSurface
	if surface.epochIsCurrent(epoch) {
		return true
	}
	return surface.staleEpochSameFamilyContinuation(epoch, name)
}

// cancelManagedSemanticSurface is the single lifecycle fence for an IM
// managed surface. It never edits the transient definition list as a
// substitute for durable revocation: coordinator cancellation retires model
// request surfaces, materializations and outstanding grants atomically.
func (c *sharedAgentLoopCallbacks) cancelManagedSemanticSurface() {
	if c == nil {
		return
	}
	cancelSemanticCallSurface(c.semanticSurface)
	// Alias during the discovered-grant swap: cancelling twice is the same
	// route. A distinct sidecar is its own authority and must close too.
	if c.discoveredMCPSurface != c.semanticSurface {
		cancelSemanticCallSurface(c.discoveredMCPSurface)
	}
}

// installedMCPSidecarCall reports a name the installed-MCP sidecar can run
// and the managed surface does not already hold live. The managed grant
// wins when both list the same stable name. A name the managed surface
// retired during this request, and did not reissue, stays on the managed
// path so the sidecar's unconsumed grant cannot tools/call again.
func (c *sharedAgentLoopCallbacks) installedMCPSidecarCall(name string) bool {
	if c == nil || c.discoveredMCPSurface == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if _, ok := c.discoveredMCPSurface.grants[name]; !ok {
		return false
	}
	if c.managedInstalledMCPSpentThisRequest(name) {
		return false
	}
	if c.semanticSurface == nil {
		return true
	}
	_, live := c.semanticSurface.grants[name]
	return !live
}

// noteManagedInstalledMCPSpent records a stable name the managed surface
// just retired, unless that name is live again (the next sibling) or this
// call is the sidecar executing under the swapped surface pointer.
func (c *sharedAgentLoopCallbacks) noteManagedInstalledMCPSpent(name string) {
	if c == nil || c.discoveredMCPSurface == nil || c.semanticSurface == nil || c.discoveredMCPSurface == c.semanticSurface {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	if _, sidecar := c.discoveredMCPSurface.grants[name]; !sidecar {
		return
	}
	if _, live := c.semanticSurface.grants[name]; live {
		delete(c.managedMCPSpentThisRequest, name)
		return
	}
	if c.managedMCPSpentThisRequest == nil {
		c.managedMCPSpentThisRequest = map[string]struct{}{}
	}
	c.managedMCPSpentThisRequest[name] = struct{}{}
}

// retainAwaitingManagedMCPSpent drops fences whose effect has settled.
// An awaiting-receipt retirement stays fenced across later model requests
// in this turn so the sidecar cannot write again before the receipt lands.
func (c *sharedAgentLoopCallbacks) retainAwaitingManagedMCPSpent() {
	if c == nil || len(c.managedMCPSpentThisRequest) == 0 {
		if c != nil {
			c.managedMCPSpentThisRequest = nil
		}
		return
	}
	kept := make(map[string]struct{}, len(c.managedMCPSpentThisRequest))
	for name := range c.managedMCPSpentThisRequest {
		if c.managedMCPNameAwaitingReceipt(name) {
			kept[name] = struct{}{}
		}
	}
	if len(kept) == 0 {
		c.managedMCPSpentThisRequest = nil
		return
	}
	c.managedMCPSpentThisRequest = kept
}

func (c *sharedAgentLoopCallbacks) managedMCPNameAwaitingReceipt(name string) bool {
	if c == nil || c.semanticSurface == nil || c.semanticSurface == c.discoveredMCPSurface {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if _, live := c.semanticSurface.grants[name]; live {
		return false
	}
	grant, ok := c.semanticSurface.retiredGrants[name]
	if !ok {
		return false
	}
	awaiting, _ := semanticRetiredAwaitingReceipt(c.semanticSurface, grant.SelectionID)
	return awaiting
}

func (c *sharedAgentLoopCallbacks) managedInstalledMCPSpentThisRequest(name string) bool {
	if c == nil || len(c.managedMCPSpentThisRequest) == 0 {
		return false
	}
	name = strings.TrimSpace(name)
	if _, spent := c.managedMCPSpentThisRequest[name]; !spent {
		return false
	}
	if c.semanticSurface != nil {
		if _, live := c.semanticSurface.grants[name]; live {
			return false
		}
	}
	return true
}

func (c *sharedAgentLoopCallbacks) rejectManagedInstalledMCPSpent(name string) (agent.ToolExecutionResult, bool) {
	if !c.managedInstalledMCPSpentThisRequest(name) {
		return agent.ToolExecutionResult{}, false
	}
	return semanticAgentToolExecutionResult(c.managedInstalledMCPSpentMessage(name)), true
}

// managedInstalledMCPSpentMessage tells the model the managed call already
// happened. ToolDenialMessage carries the awaiting-receipt and completed
// wording. The fallback is used when that grant is not on the managed map.
func (c *sharedAgentLoopCallbacks) managedInstalledMCPSpentMessage(name string) string {
	name = strings.TrimSpace(name)
	if c != nil {
		if msg := strings.TrimSpace(c.ToolDenialMessage(name)); msg != "" {
			return msg
		}
	}
	if name == "" {
		name = "installed MCP tool"
	}
	return fmt.Sprintf(
		"Error: tool %q already ran earlier in this request. That result still stands. Do not call it again in this response, do not tell the user a quota was used up, and do not ask them to send another message.",
		name,
	)
}

// renderedNameForSelection is the stable function name of a selection that
// has just left the live grant map, or the name it still holds.
func (c *sharedAgentLoopCallbacks) renderedNameForSelection(selectionID string) string {
	if c == nil || c.semanticSurface == nil {
		return ""
	}
	selectionID = strings.TrimSpace(selectionID)
	if selectionID == "" {
		return ""
	}
	for name, grant := range c.semanticSurface.retiredGrants {
		if grant.SelectionID == selectionID {
			return name
		}
	}
	for name, grant := range c.semanticSurface.grants {
		if grant.SelectionID == selectionID {
			return name
		}
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) discoveredMCPGrantNamed(name string) bool {
	if c == nil || c.discoveredMCPSurface == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if _, ok := c.discoveredMCPSurface.grants[name]; ok {
		return true
	}
	_, ok := c.discoveredMCPSurface.retiredGrants[name]
	return ok
}

// listedInstalledMCPSidecar is the one admission check for an installed MCP
// tool this request's sidecar published. IsToolAllowed, the light profile,
// and IsToolCallAllowed all use it, so a name cannot be listed and then
// refused before executeDiscoveredMCPGrant. The model's spelling and the
// resolved spelling are the same lookup. A retired-only name is not listed.
// The hop fence and the request epoch stay at execution.
func (c *sharedAgentLoopCallbacks) listedInstalledMCPSidecar(name string) bool {
	if c.liveInstalledMCPSidecarGrant(name) {
		return true
	}
	if c == nil || c.semanticSurface == nil {
		return false
	}
	resolved := c.semanticSurface.resolveFunctionName(name)
	return resolved != name && c.liveInstalledMCPSidecarGrant(resolved)
}

// liveInstalledMCPSidecarGrant reports a server__tool grant the sidecar
// published for this request. The managed plan does not have to select the
// tool first. A name that is only retired is not a call.
func (c *sharedAgentLoopCallbacks) liveInstalledMCPSidecarGrant(name string) bool {
	if c == nil || c.discoveredMCPSurface == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	_, ok := c.discoveredMCPSurface.grants[name]
	return ok
}

func (c *sharedAgentLoopCallbacks) appendDiscoveredMCPDefs(defs []map[string]interface{}) {
	if c == nil || len(defs) == 0 {
		return
	}
	present := map[string]bool{}
	for _, definition := range c.tools {
		if name := strings.TrimSpace(extractToolName(definition)); name != "" {
			present[name] = true
		}
	}
	combined := make([]map[string]interface{}, len(c.tools), len(c.tools)+len(defs))
	copy(combined, c.tools)
	for _, definition := range defs {
		name := strings.TrimSpace(extractToolName(definition))
		if name == "" || present[name] {
			continue
		}
		// The managed call is still awaiting its receipt. Listing the sidecar
		// grant would offer a second tools/call of the same name.
		if c.managedInstalledMCPSpentThisRequest(name) {
			continue
		}
		present[name] = true
		combined = append(combined, definition)
		if c.semanticSurface != nil && c.semanticSurface.rendered != nil {
			c.semanticSurface.rendered[name] = true
		}
	}
	c.tools = combined
}

// discoveryComputerUsePetitionBlocked is the closed door for a discovery
// petition of computer_use. The main chat loop is not the desktop operator,
// even when its gate was never settled. A computer helper or the GUI
// executor can petition while its own gate is open. Group policy, a local
// file, and a stopped session stay closed. An inactive classifier is not
// one of these doors.
func discoveryComputerUsePetitionBlocked(c *sharedAgentLoopCallbacks) bool {
	if c == nil {
		return true
	}
	if c.groupPolicy() != nil {
		return true
	}
	if localFileWorkBlocksComputerUseExecution(c.loopCtx, c.userText, "computer_use") {
		return true
	}
	if sess := cuSession(); sess != nil {
		if _, stopped := sess.ControlState(); stopped {
			return true
		}
	}
	if !loopKeepsDrivingTools(c.loopCtx) || computerUseGateClosed(c.loopCtx) {
		return true
	}
	return false
}

// discoveryComputerUseRefusalNote is the one sentence for a desktop-control
// name this loop will not load. The main conversation hands the work to the
// computer helper. A group, a local file, a stop, and a shut helper gate are
// different doors and do not say the helper will run.
func discoveryComputerUseRefusalNote(c *sharedAgentLoopCallbacks) string {
	if c != nil && c.groupPolicy() != nil {
		return "群聊不能操作桌面。computer_use 不会加载到下一请求。"
	}
	if c != nil && localFileWorkBlocksComputerUseExecution(c.loopCtx, c.userText, "computer_use") {
		return "当前有本地文件要处理。computer_use 不会加载到下一请求。用文件工具处理这个附件。"
	}
	if c != nil {
		if sess := cuSession(); sess != nil {
			if _, stopped := sess.ControlState(); stopped {
				return "桌面操作已停止。computer_use 不会加载到下一请求。"
			}
		}
	}
	if c != nil && loopKeepsDrivingTools(c.loopCtx) && computerUseGateClosed(c.loopCtx) {
		return "这一轮没有打开桌面操作。computer_use 不会加载到下一请求。"
	}
	return discoveryMainLoopComputerUseNote
}

func (c *sharedAgentLoopCallbacks) discoveryCatalogRows() []semanticTurnDirectoryEntry {
	if c == nil {
		return nil
	}
	if c.discoveryCatalogLoaded {
		return c.discoveryCatalog
	}
	// The loop writes the directory, filters the tool list, then writes
	// the directory again. Those two writes are one request. A partial
	// observation stays for the second write and is dropped after it.
	if c.discoveryCatalogReuseForSync && c.discoveryCatalogReuseSet {
		return c.discoveryCatalogReuse
	}
	if c.discoveryCatalogHold > 0 && c.discoveryCatalogHeldSet {
		return c.discoveryCatalogHeld
	}
	rows, status := c.loadDiscoveryCatalogRows()
	if c.discoveryCatalogHold > 0 {
		c.discoveryCatalogHeld = rows
		c.discoveryCatalogHeldSet = true
	}
	switch status {
	case discoveryCatalogSettled:
		c.discoveryCatalog = rows
		c.discoveryCatalogLoaded = true
		c.discoveryCatalogReuse = nil
		c.discoveryCatalogReuseSet = false
		return c.discoveryCatalog
	case discoveryCatalogPartial:
		c.discoveryCatalogReuse = rows
		c.discoveryCatalogReuseSet = true
		return rows
	default:
		// A failed inventory must not be replayed by the filter rewrite.
		c.discoveryCatalogReuse = nil
		c.discoveryCatalogReuseSet = false
		return rows
	}
}

func (c *sharedAgentLoopCallbacks) discoveryCatalogHas(name string) bool {
	return c.discoveryCatalogKind(name) != ""
}

func (c *sharedAgentLoopCallbacks) discoveryCatalogKind(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	for _, row := range c.discoveryCatalogRows() {
		if row.Name == name {
			return row.CatalogKind
		}
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) pinDiscoveryCatalog() {
	if c == nil {
		return
	}
	c.discoveryCatalogHold++
}

func (c *sharedAgentLoopCallbacks) unpinDiscoveryCatalog() {
	if c == nil {
		return
	}
	if c.discoveryCatalogHold > 0 {
		c.discoveryCatalogHold--
	}
	if c.discoveryCatalogHold == 0 {
		c.discoveryCatalogHeld = nil
		c.discoveryCatalogHeldSet = false
	}
}

type discoveryCatalogStatus int

const (
	discoveryCatalogUnavailable discoveryCatalogStatus = iota
	discoveryCatalogPartial
	discoveryCatalogSettled
)

const (
	discoveryCatalogKindMCP   = "mcp"
	discoveryCatalogKindSkill = "skill"
)

func (c *sharedAgentLoopCallbacks) loadDiscoveryCatalogRows() ([]semanticTurnDirectoryEntry, discoveryCatalogStatus) {
	if c == nil || c.handler == nil {
		return nil, discoveryCatalogSettled
	}
	c.discoveryCatalogLoads++
	rows := discoverySkillDirectoryRows(c.handler.getSkillExecutor())
	ctx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	inventory, err := c.handler.semanticInstalledMCPInventory(ctx)
	if err != nil {
		log.Printf("[semantic-routing] discovery MCP catalog was not listed: %v", err)
		return rows, discoveryCatalogUnavailable
	}
	// The aggregate snapshot stays "complete" while the MCP family is still
	// not_ready. Servers that have not finished tools/list are absent here.
	// Freeze that absence and the rest of the turn cannot petition them.
	settled := inventory.coverage.ForProviderKind("mcp").State == tool.CatalogCoverageComplete
	described := map[string]string{}
	for _, entry := range inventory.mcpEntries {
		key := discoveredMCPBindKey(entry.ServerID, entry.ToolName)
		if summary := strings.TrimSpace(entry.Description); summary != "" && described[key] == "" {
			described[key] = summary
		}
	}
	binds := readyInstalledMCPBinds(inventory)
	logSkippedDiscoveryMCPBinds(inventory, binds)
	for _, bind := range binds {
		name := tool.InstalledMCPModelFunctionName(bind.ServerID, bind.ToolName)
		if name == "" {
			continue
		}
		summary := described[discoveredMCPBindKey(bind.ServerID, bind.ToolName)]
		if summary == "" {
			summary = "已安装的 MCP 工具。"
		}
		rows = append(rows, semanticTurnDirectoryEntry{
			Name: name, Summary: summary, Role: "petition",
			CatalogKind: discoveryCatalogKindMCP,
			ServerID:    bind.ServerID,
			ToolName:    bind.ToolName,
		})
	}
	if !settled {
		return rows, discoveryCatalogPartial
	}
	return rows, discoveryCatalogSettled
}

// logSkippedDiscoveryMCPBinds reports the per-bind reason a ready tools/list
// observation still produced no catalog row. assessDiscoveredMCPBind fails
// silently inside readyInstalledMCPBinds, which is how an installed and
// healthy server could leave zero petitionable names with no trace.
func logSkippedDiscoveryMCPBinds(inventory semanticDynamicInventory, binds []discoveredMCPBind) {
	if len(inventory.mcpEntries) == 0 {
		return
	}
	skipped := make([]string, 0, 8)
	seen := make(map[string]bool, len(inventory.mcpEntries))
	total := 0
	for i := range inventory.mcpEntries {
		entry := &inventory.mcpEntries[i]
		key := discoveredMCPBindKey(entry.ServerID, entry.ToolName)
		if seen[key] {
			continue
		}
		seen[key] = true
		reason := assessDiscoveredMCPBind(inventory, entry.ServerID, entry.ToolName)
		if reason == "" {
			continue
		}
		total++
		if len(skipped) < 8 {
			skipped = append(skipped, reason)
		}
	}
	if total > 0 {
		log.Printf("[semantic-routing] discovery MCP catalog admitted %d bind(s), skipped %d: %s", len(binds), total, strings.Join(skipped, "; "))
	}
}

// discoveryCatalogResolveName resolves a needs token to one catalog row.
// The exact server__tool name wins; a bare tool name resolves only when a
// single row carries it, and server:tool / server/tool / server.tool
// spellings fold onto the installed-MCP name. An ambiguous token resolves
// nothing rather than picking a server for the model.
func (c *sharedAgentLoopCallbacks) discoveryCatalogResolveName(name string) (semanticTurnDirectoryEntry, bool) {
	if row, ok := c.discoveryCatalogRow(name); ok {
		return row, true
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return semanticTurnDirectoryEntry{}, false
	}
	normalized := strings.NewReplacer(":", "__", "/", "__", ".", "__").Replace(trimmed)
	if normalized != trimmed {
		if row, ok := c.discoveryCatalogRow(normalized); ok {
			return row, true
		}
	}
	rows := c.discoveryCatalogRows()
	// The x:mcp:<server>:<tool> capability id the host mints for one bind is
	// a valid name for that row: the planner teaches the model this spelling.
	for i := range rows {
		if rows[i].CatalogKind != discoveryCatalogKindMCP {
			continue
		}
		if agentservice.AutoMCPCapabilityIDForBinding(rows[i].ServerID, rows[i].ToolName) == tool.CapabilityID(trimmed) {
			return rows[i], true
		}
	}
	match := -1
	matches := 0
	for i := range rows {
		if rows[i].ToolName != "" && rows[i].ToolName == trimmed {
			match = i
			matches++
		}
	}
	if matches == 1 {
		return rows[match], true
	}
	return semanticTurnDirectoryEntry{}, false
}

// grantDiscoveryCatalogName loads the one catalog row the model named.
// MCP and skill are distinguished by that row, not by characters in the name.
func (c *sharedAgentLoopCallbacks) grantDiscoveryCatalogName(name string) (bool, string) {
	name = strings.TrimSpace(name)
	if c == nil || c.handler == nil || name == "" {
		return false, ""
	}
	switch c.discoveryCatalogKind(name) {
	case discoveryCatalogKindMCP:
		return c.grantDiscoveryMCPFunction(name)
	case discoveryCatalogKindSkill:
		return c.grantDiscoverySkillFunction(name)
	default:
		return false, ""
	}
}

func (c *sharedAgentLoopCallbacks) grantDiscoveryMCPFunction(name string) (bool, string) {
	row, ok := c.discoveryCatalogRow(name)
	if !ok || row.CatalogKind != discoveryCatalogKindMCP || row.ServerID == "" || row.ToolName == "" || c.loopCtx == nil {
		return false, ""
	}
	// The row already has the server and tool names. Publish re-reads
	// inventory and omits a bind that is no longer ready. Rebuilding for
	// that bind supersedes the tools already listed, and a nil error only
	// means some other bind was published. This name is loaded only when
	// the replacement actually selected it. A bind this call added and
	// then did not publish is removed, so later requests do not rebuild
	// around it and drop the tools that are already listed.
	if reason := c.discoveryMCPBindNotReady(row); reason != "" {
		log.Printf("[semantic-routing] discovery MCP petition %q was not ready: %s", name, reason)
		return false, ""
	}
	key := discoveredMCPBindKey(row.ServerID, row.ToolName)
	existed := false
	for _, bind := range c.loopCtx.discoveredMCPBindList() {
		if discoveredMCPBindKey(bind.ServerID, bind.ToolName) == key {
			existed = true
			break
		}
	}
	if !c.loopCtx.rememberDiscoveredMCPBind(row.ServerID, row.ToolName) {
		return false, ""
	}
	if err := c.attachDiscoveredMCPBindings(); err != nil || !discoveredMCPBindSliceHas(c.discoveredMCPBinds, row.ServerID, row.ToolName) {
		if !existed {
			c.loopCtx.forgetDiscoveredMCPBinds(map[string]bool{key: true})
		}
		if err != nil {
			log.Printf("[semantic-routing] discovery MCP petition %q failed: %v", name, err)
		} else {
			log.Printf("[semantic-routing] discovery MCP petition %q was not published", name)
		}
		return false, ""
	}
	c.projectSemanticDirectoryPrompt()
	return true, "已装载 " + name + "。下一请求可以调用这个名字。"
}

// discoveryMCPBindNotReady reports why this catalog row cannot be published
// now. The check uses the row's server and tool. It does not search the
// inventory for a new identity. An empty string means publish can select it.
func (c *sharedAgentLoopCallbacks) discoveryMCPBindNotReady(row semanticTurnDirectoryEntry) string {
	ctx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	inventory, err := c.handler.semanticInstalledMCPInventory(ctx)
	if err != nil {
		return err.Error()
	}
	return assessDiscoveredMCPBind(inventory, row.ServerID, row.ToolName)
}

func discoveredMCPBindSliceHas(binds []discoveredMCPBind, serverID, toolName string) bool {
	key := discoveredMCPBindKey(serverID, toolName)
	for _, bind := range binds {
		if discoveredMCPBindKey(bind.ServerID, bind.ToolName) == key {
			return true
		}
	}
	return false
}

func (c *sharedAgentLoopCallbacks) discoveryCatalogRow(name string) (semanticTurnDirectoryEntry, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return semanticTurnDirectoryEntry{}, false
	}
	for _, row := range c.discoveryCatalogRows() {
		if row.Name == name {
			return row, true
		}
	}
	return semanticTurnDirectoryEntry{}, false
}

func (c *sharedAgentLoopCallbacks) grantDiscoverySkillFunction(name string) (bool, string) {
	// The catalog row names one skill. discoveryInstalledSkills assigns
	// aliases from the current scan order, so matching that alias again can
	// bind a different skill under the name the model petitioned.
	catalog, ok := c.discoveryCatalogRow(name)
	if !ok || catalog.CatalogKind != discoveryCatalogKindSkill || catalog.StableID == "" || c.handler == nil {
		return false, ""
	}
	for _, row := range discoveryInstalledSkills(c.handler.getSkillExecutor()) {
		if row.StableID != catalog.StableID {
			continue
		}
		if row.Guided {
			view := admissionSkillView(row.Entry)
			if c.loopCtx != nil {
				// The latest name is what a later prompt rebuild can quote.
				// Each petition's tool result already carries its own body,
				// so a second name does not erase the first result.
				c.loopCtx.discoveryNamedSkillDoc = &view
			}
			c.projectSemanticDirectoryPrompt()
			return true, discoveryGuidedSkillResult(view)
		}
		binding := admittedBindingForEntry(row.Entry)
		binding.Alias = name
		if c.admittedSkillBindings == nil {
			c.admittedSkillBindings = map[string]admittedSkillBinding{}
		}
		c.admittedSkillBindings[name] = binding
		c.appendDiscoveredMCPDefs([]map[string]interface{}{discoveryPetitionSkillToolDefinition(binding)})
		c.projectSemanticDirectoryPrompt()
		return true, "已装载 " + name + "。下一请求可以调用这个名字。"
	}
	return false, ""
}

type discoverySkillListing struct {
	Alias    string
	Entry    corelib.NLSkillEntry
	Guided   bool
	Summary  string
	StableID string
}

func discoveryInstalledSkills(exec *SkillExecutor) []discoverySkillListing {
	if exec == nil {
		return nil
	}
	used := map[string]bool{}
	var rows []discoverySkillListing
	for _, entry := range exec.loadSkills() {
		guided, runnable := skillCompleteForAdmission(entry)
		if !guided && !runnable {
			continue
		}
		alias := skillAdmissionAlias(entry, used)
		used[alias] = true
		summary := strings.TrimSpace(entry.Description)
		if summary == "" {
			summary = "已安装的 Skill。"
		}
		summary = truncateUTF8Bytes(summary, 80)
		rows = append(rows, discoverySkillListing{
			Alias: alias, Entry: entry, Guided: guided, Summary: summary,
			StableID: discoverySkillStableID(entry),
		})
	}
	return rows
}

// discoverySkillStableID is the skill a catalog row grants. The directory
// alias is only the name the model calls. Two skills can slug to that name,
// and the scan order decides which one keeps it.
func discoverySkillStableID(entry corelib.NLSkillEntry) string {
	if dir := strings.TrimSpace(entry.SkillDir); dir != "" {
		return "dir:" + skillDirIdentityKey(dir)
	}
	if id := strings.TrimSpace(entry.SkillID); id != "" {
		return "id:" + id
	}
	if id := strings.TrimSpace(entry.HubSkillID); id != "" {
		return "hub:" + id
	}
	name := strings.ToLower(strings.TrimSpace(entry.Name))
	if name == "" {
		return ""
	}
	return "name:" + name
}

// discoveryGuidedSkillResult is the tool result for one guided skill. The
// body stays in that result, so a later petition does not have to rebuild
// the system prompt and does not erase the earlier result.
func discoveryGuidedSkillResult(def NLSkillDefinition) string {
	name := strings.TrimSpace(def.Name)
	content, docPath := skillDocFileForInjection(def)
	if strings.TrimSpace(content) == "" {
		content = strings.TrimSpace(def.Content)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "已装载 %s 的说明。\n", name)
	if line := skillProcedureRootLine(docPath); line != "" {
		b.WriteString(line)
	}
	b.WriteString(content)
	if content != "" && !strings.HasSuffix(content, "\n") {
		b.WriteByte('\n')
	}
	return b.String()
}

func discoverySkillDirectoryRows(exec *SkillExecutor) []semanticTurnDirectoryEntry {
	listed := discoveryInstalledSkills(exec)
	if len(listed) == 0 {
		return nil
	}
	rows := make([]semanticTurnDirectoryEntry, 0, len(listed))
	for _, row := range listed {
		rows = append(rows, semanticTurnDirectoryEntry{
			Name: row.Alias, Summary: row.Summary, Role: "petition",
			CatalogKind: discoveryCatalogKindSkill, StableID: row.StableID,
		})
	}
	return rows
}

// publishReadyInstalledMCPTools lists every ready installed MCP tool on
// this request. The model calls server__tool directly. discover_tool is
// not the path that makes an installed server usable.
// attachDiscoveredMCPBindings plans the loop's MCP binds and appends those
// grants to the current list. The same bind set reuses the published
// surface. A managed surface does not hide these tools.
func (c *sharedAgentLoopCallbacks) publishReadyInstalledMCPTools() {
	if c == nil || c.handler == nil || c.loopCtx == nil || c.foregroundHandoffOnly() {
		return
	}
	ctx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	inventory, err := c.handler.semanticInstalledMCPInventory(ctx)
	if err != nil {
		log.Printf("[semantic-routing] installed MCP inventory was not listed: %v", err)
	} else {
		for _, bind := range readyInstalledMCPBinds(inventory) {
			c.loopCtx.rememberDiscoveredMCPBind(bind.ServerID, bind.ToolName)
		}
	}
	if err := c.attachDiscoveredMCPBindings(); err != nil {
		log.Printf("[semantic-routing] installed MCP tools were not published: %v", err)
	}
}

func (c *sharedAgentLoopCallbacks) attachDiscoveredMCPBindings() error {
	if c == nil || c.handler == nil || c.loopCtx == nil {
		return nil
	}
	// A folded alias is not a new bind. Drop it before reuse is decided, or
	// the next request cancels a surface that already lists this tool.
	if c.discoveredMCPSurface != nil {
		dropDiscoveredMCPFoldedAliases(c.loopCtx, c.discoveredMCPBinds)
	}
	binds := c.loopCtx.discoveredMCPBindList()
	if len(binds) == 0 {
		c.dropDiscoveredMCPSidecar()
		return nil
	}
	if c.discoveredMCPSurface != nil && discoveredMCPBindsEqual(c.discoveredMCPBinds, binds) {
		defs, err := discoveredMCPGrantDefinitions(c.discoveredMCPSurface, binds)
		if err != nil {
			return err
		}
		c.appendDiscoveredMCPDefs(defs)
		c.adoptInstalledMCPRequestEpoch()
		return nil
	}
	// Build the replacement before cancelling the tools already listed.
	// A failed inventory used to drop that sidecar first, so one bad
	// petition removed every MCP function the turn had published.
	generation := c.discoveredMCPGeneration
	if c.discoveredMCPSurface != nil {
		generation++
	}
	ctx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	userID := strings.TrimSpace(c.userID)
	if userID == "" {
		userID = strings.TrimSpace(c.loopCtx.UserID)
	}
	channel := strings.TrimSpace(c.platform)
	if channel == "" {
		channel = strings.TrimSpace(c.loopCtx.Platform)
	}
	defs, surface, err := c.handler.semanticSurfaceForDiscoveredMCP(ctx, userID, channel, semanticLoopInvocationFor(c.loopCtx), binds, generation)
	if err != nil {
		return err
	}
	if c.discoveredMCPSurface != nil {
		c.dropDiscoveredMCPSidecar()
	}
	c.discoveredMCPSurface = surface
	// Remember the binds this surface actually published. A sibling that
	// failed assess stays on the loop, so the next request builds again
	// instead of reusing a surface that omitted it. A folded alias of a
	// published bind cannot, and must not, force that rebuild.
	c.discoveredMCPBinds = discoveredMCPPublishedBinds(surface)
	dropDiscoveredMCPFoldedAliases(c.loopCtx, c.discoveredMCPBinds)
	c.appendDiscoveredMCPDefs(defs)
	c.adoptInstalledMCPRequestEpoch()
	return nil
}

func (c *sharedAgentLoopCallbacks) dropDiscoveredMCPSidecar() {
	if c == nil || c.discoveredMCPSurface == nil {
		if c != nil {
			c.discoveredMCPBinds = nil
		}
		return
	}
	if c.discoveredMCPSurface != c.semanticSurface {
		cancelSemanticCallSurface(c.discoveredMCPSurface)
	}
	c.discoveredMCPSurface = nil
	c.discoveredMCPBinds = nil
	c.discoveredMCPGeneration++
}

// executeDiscoveredMCPGrant runs one sidecar grant through the semantic
// executor. The legacy surface pointer and tool list are restored even when
// a binding-stale replan replaces c.semanticSurface for the duration of the
// call. A child revision stays on the sidecar; the legacy pointer does not.
func (c *sharedAgentLoopCallbacks) executeDiscoveredMCPGrant(name, argsJSON, callID, surfaceEpoch string) (result string) {
	if c == nil || c.discoveredMCPSurface == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	savedSurface := c.semanticSurface
	savedTools := c.tools
	sidecar := c.discoveredMCPSurface
	c.semanticSurface = sidecar
	defer func() {
		successor := c.semanticSurface
		c.semanticSurface = savedSurface
		c.tools = savedTools
		if successor != nil && successor != sidecar {
			c.discoveredMCPSurface = successor
			return
		}
		if discoveredMCPResultNeedsFreshPlan(result) {
			c.dropDiscoveredMCPSidecar()
		}
	}()
	return c.executeSemanticToolCallWithEpoch(name, argsJSON, callID, surfaceEpoch)
}

// cancelSemanticCallSurface is shared by terminal loop cancellation and fresh
// ingress replacement. Both must close the same durable authority boundary;
// merely clearing the LoopContext's ephemeral identity leaves issued grants
// usable to a late provider response.
func cancelSemanticCallSurface(surface *semanticCallSurface) {
	if surface == nil {
		return
	}
	surface.invalidateEpoch()
	surface.retireEpochSnapshots()
	if surface.coordinator == nil {
		return
	}
	if err := surface.coordinator.CancelRouteSurface(surface.scope, time.Now().UTC()); err != nil {
		log.Printf("[semantic-routing] cancel managed surface scope=%+v err=%v", surface.scope, err)
	}
}

// ExecuteToolCallWithContext is the model-response dispatch boundary. A
// response whose epoch was superseded by a new request or a child plan cannot
// resolve its function name against the current surface, even when both
// revisions expose the same stable adapter name (for example web_search).
// One exception is the same-family batch continuation: one model
// response may carry several calls of one repeat family, drained sequentially
// by the core loop, and an earlier sibling's success retires the epoch while
// issuing the next sibling under the same stable name. That late call
// re-proves its binding (same epoch snapshot, same revision, same family,
// name still live) and runs against the grant the surface itself just issued;
// every other stale shape stays rejected. tools_search is exempt by
// construction: the discovery meta-tool holds no grant and consumes no
// authority (its budget is a callback counter), so a stale epoch is
// meaningless for it — rejecting it (production 2026-08-28 PPT turn batched
// send_file + tools_search) is pure churn. search_and_install_skill and
// craft_tool are the same kind of grant-less host tool, but only for the
// response whose epoch BeginToolSurfaceEpoch recorded. A sibling tools_search
// in that response publishes a child surface and retires the epoch; the
// skill search used to come back stale_surface (2026-11-06 picture turn).
// The next request replaces requestSurfaceEpoch, so a straggler still fails.
// An installed MCP sidecar call is not exempt. It shares this request's
// epoch, and a late response binds the stable server__tool name only when
// that sidecar epoch is still current or the call is the same family's batch
// continuation. A name the managed surface retired in this request, and did
// not reissue, is rejected before that epoch check so the sidecar grant
// cannot run a second tools/call.
func (c *sharedAgentLoopCallbacks) ExecuteToolCallWithContext(name, argsJSON, callID string, execution agent.ToolCallExecutionContext) agent.ToolExecutionResult {
	if c != nil {
		if spent, ok := c.rejectManagedInstalledMCPSpent(name); ok {
			return spent
		}
		if c.semanticSurface != nil && !c.semanticSurface.epochIsCurrent(execution.SurfaceEpoch) {
			if name != semanticToolsSearchName && !c.chatTaskHostTool(name) && !chatTaskControlName(name) && !c.legacyPetitionAllows(name) && !c.semanticSurface.staleEpochSameFamilyContinuation(execution.SurfaceEpoch, name) && !c.installedMCPSidecarEpochAdmits(execution.SurfaceEpoch, name) && !c.discoveryExtensionSameResponse(execution.SurfaceEpoch, name) {
				return semanticAgentToolExecutionResult(semanticGrantRejectMessage("stale_surface"))
			}
		}
		// Chat controls are host conversation tools. A batch that changed the
		// legacy list must not reject them as a stale legacy surface; the
		// handler owns whether this turn may hand work off.
		if c.semanticSurface == nil && c.legacySurface.HasSnapshot() && !c.legacySurface.epochIsCurrent(execution.SurfaceEpoch) && !chatTaskControlName(name) {
			return agent.ToolExecutionResult{Result: semanticGrantRejectMessage("stale_surface"), Outcome: agent.ToolExecutionOutcomeError}
		}
	}
	return c.executeToolCallWithExecutionContext(name, argsJSON, callID, execution)
}

// discoveryExtensionSameResponse admits search_and_install_skill and
// craft_tool from the model response that minted requestSurfaceEpoch.
// Those names hold no grant, so same-family continuation cannot carry them
// after a sibling tools_search replaces the surface. A call whose epoch was
// minted by surface.beginEpoch alone leaves requestSurfaceEpoch empty and
// stays rejected. The next BeginToolSurfaceEpoch replaces the recorded epoch.
func (c *sharedAgentLoopCallbacks) discoveryExtensionSameResponse(epoch, name string) bool {
	if c == nil || !modelDiscoveryExtensionName(name) || !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return false
	}
	epoch = strings.TrimSpace(epoch)
	recorded := strings.TrimSpace(c.requestSurfaceEpoch)
	return epoch != "" && recorded != "" && epoch == recorded
}

func semanticAgentToolExecutionResult(text string) agent.ToolExecutionResult {
	return agentruntime.SemanticToolExecutionResult(text)
}

// semanticToolExecutionResult projects a semantic call's text and keeps the
// structured closeout the trusted goal adapter reported for this call. A
// landed complete/failed update ends the goal turn even though its projection
// ("目标已更新…") is not one of the legacy goal tool's closing lines, so the
// working-state done-check must not push another round at a stopped goal.
func (c *sharedAgentLoopCallbacks) semanticToolExecutionResult(text string) agent.ToolExecutionResult {
	result := semanticAgentToolExecutionResult(text)
	if c != nil && c.semanticGoalClosedTurn {
		c.semanticGoalClosedTurn = false
		result.EndsGoalTurn = true
	}
	return result
}

// semanticRouteAuthorityError reports a durable-route fencing failure: this
// surface's published revision stopped being the lineage's current revision
// (a newer publish superseded it, or the route was cancelled). A revision
// never becomes current again, so every later call on the same surface fails
// the same way.
func semanticRouteAuthorityError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "route_revision_superseded") || strings.Contains(msg, "route_revision_cancelled")
}

// semanticRouteAuthorityLostResult is the last result a governed call gets on
// a dead route. It names the routing condition instead of blaming the tool:
// a "[system rejected]"-shaped code invites exactly the blind retries a dead
// surface cannot complete — the 2026-11 ssh deployment turn retried every
// superseded call, hit the same-tool stop guidance, and detoured around the
// governed path with a local paramiko script.
const semanticRouteAuthorityLostResult = "[system] 本轮工具调用授权已被更新的请求取代（route_revision_superseded），本轮执行终止；这不是工具执行失败，请在新的一轮重新发起任务。"

// semanticRouteAuthorityLossResult converts a durable-route fencing failure
// into its real scope. A dead discovered-MCP sidecar loses only the sidecar —
// its lineage is separate from the managed surface, so the caller's own
// rejection text stands. A dead managed surface ends the turn: nothing it
// issues can land on the route anymore, so the loop is cancelled rather than
// let the model burn calls on a fence that can never pass.
func (c *sharedAgentLoopCallbacks) semanticRouteAuthorityLossResult(err error, fallback string) string {
	if !c.noteSemanticRouteAuthorityLoss(err) {
		return fallback
	}
	if semanticSurfaceIsMCPSidecar(c.semanticSurface, c.discoveredMCPSurface) {
		return fallback
	}
	return semanticRouteAuthorityLostResult
}

// noteSemanticRouteAuthorityLoss applies the turn-level consequence of a
// durable-route fencing failure without choosing the model-facing text.
// Callers that already produced a result (a completed call whose post-success
// advance then failed, a discovered-MCP sidecar call) keep their own text;
// callers about to emit a rejection wrap it through
// semanticRouteAuthorityLossResult instead.
func (c *sharedAgentLoopCallbacks) noteSemanticRouteAuthorityLoss(err error) bool {
	if c == nil || !semanticRouteAuthorityError(err) || c.semanticSurface == nil {
		return false
	}
	log.Printf("[semantic-routing] route authority lost scope=%+v err=%v", c.semanticSurface.scope, err)
	if semanticSurfaceIsMCPSidecar(c.semanticSurface, c.discoveredMCPSurface) {
		c.dropDiscoveredMCPSidecar()
		return true
	}
	if c.loopCtx != nil {
		c.loopCtx.CancelWithSource("semantic_route_authority_lost")
	}
	return true
}

// semanticSurfaceIsMCPSidecar reports whether the surface that lost route
// authority is an installed-MCP sidecar. Pointer identity covers the normal
// case (the surface is swapped in for the sidecar call); the session suffix
// covers a concurrently dropped sidecar, where discoveredMCPSurface was
// already cleared while its call was still in flight.
func semanticSurfaceIsMCPSidecar(surface, discovered *semanticCallSurface) bool {
	if surface == nil {
		return false
	}
	if discovered != nil && surface == discovered {
		return true
	}
	return strings.HasSuffix(strings.TrimSpace(surface.scope.SessionID), ":mcp-sidecar")
}

// executeToolWithoutSemanticSurface is the legacy execution projection used
// only after a bound semantic adapter has admitted the selection, or by turns
// that have not migrated to a declared capability family yet.
func (c *sharedAgentLoopCallbacks) executeToolWithoutSemanticSurface(name, argsJSON string) string {
	if c == nil || c.handler == nil {
		return "handler unavailable"
	}
	c.clearLegacyToolExecutionOutcome()
	if rejection := computerUseExecutionRejection(c.loopCtx, c.userText, name); rejection != "" {
		return rejection
	}
	// Defense-in-depth: never execute oversized payloads even if a caller bypasses RunLoop.
	if argSize := len(argsJSON); argSize > guiMaxToolArgumentsBytes {
		toolName := strings.TrimSpace(name)
		if toolName == "" {
			toolName = "unknown"
		}
		return fmt.Sprintf("tool arguments too large for %s: %d bytes exceeds limit %d", toolName, argSize, guiMaxToolArgumentsBytes)
	}
	requestID := ""
	if c.loopCtx != nil {
		requestID = c.loopCtx.Runtime.RequestID
	}
	// Keep permission wait and the actual handler under one operation. A steer
	// arriving anywhere in that window cancels context-aware tools and prevents
	// a newly-created post-permission context from accidentally reviving the
	// stale call.
	execCtx := context.Background()
	if c.loopCtx != nil {
		var end context.CancelFunc
		execCtx, end, _ = c.loopCtx.BeginReplannableOperation(context.Background())
		if end != nil {
			defer end()
		}
	}
	var installedSkill searchAndInstallSkillResult
	if strings.TrimSpace(name) == "search_and_install_skill" {
		execCtx = withSkillInstallResultSink(execCtx, &installedSkill)
	}
	// The procedure directory is host state for this call. It is not written
	// into the model JSON: a hidden argument would be forgeable on every bash
	// path that does not stamp, and the semantic shell adapter rejects extra
	// keys before it ever reaches toolBash.
	if strings.TrimSpace(name) == "bash" {
		execCtx = withHostProcedureDir(execCtx, c.hostProcedureDir)
	}
	if c.loopCtx != nil {
		execCtx = markChatTaskToolContext(execCtx, c.loopCtx.ChatTaskID)
	}
	// Close the check/start race in core RunLoop: steering may have landed after
	// its last batch check but before this operation was installed. In that case
	// no cancel function existed for TryRequestReplan to call, so reject the stale
	// tool explicitly before permission UI, progress, or handler side effects.
	if c.LLMReplanRequested() {
		return sharedToolInterruptedText(execCtx)
	}
	c.noteWorkspaceDocumentBaseline()
	toolCallID := newACPToolCallID(name)
	if hostProgrammingToolRequest(requestID) {
		allowed, reason := true, ""
		if isACPProgrammingRequestID(requestID) {
			allowed, reason = globalACPPermission.check(execCtx, requestID, name, argsJSON)
		}
		// Dual-run observation (Phase 1, R3): compares the client-negotiated
		// decision with host policy; never changes the check outcome.
		acpPermissionDualEval(c.handler.acpPermissionDualEvalSnapshot(), name, argsJSON, allowed)
		if !allowed {
			msg := "[system rejected] " + reason
			if strings.TrimSpace(reason) == "" {
				msg = "[system rejected] tool not permitted"
			}
			emitACPToolEventForRequest(requestID, ACPToolEvent{
				Phase: "end", ToolCallID: toolCallID, Name: name, ArgsJSON: argsJSON,
				Result: msg, OK: false, Kind: acpToolKind(name), Title: acpToolTitle(name, argsJSON),
				Paths: acpPathsFromToolArgs(name, argsJSON),
			})
			return msg
		}
		emitACPToolEventForRequest(requestID, ACPToolEvent{
			Phase:      "start",
			ToolCallID: toolCallID,
			Name:       name,
			ArgsJSON:   argsJSON,
			Kind:       acpToolKind(name),
			Paths:      acpPathsFromToolArgs(name, argsJSON),
			Title:      acpToolTitle(name, argsJSON),
		})
	}
	// IM channels need concrete tool details (path/command/pattern), not bare tool names.
	// Emit here where argsJSON is available; OnToolCall only receives the name.
	// Language follows GUI interface language (App.CurrentLanguage).
	lang := c.handler.imUILang()
	if c.onProgress != nil && !c.suppressToolProgress {
		c.onProgress(userFacingToolProgressTextWithArgs(lang, name, argsJSON))
	}
	// Filter internal tool chatter the same way as the legacy agent-loop path so
	// unstyled bash/skill logs never leak into WeChat/QQ as normal chat bubbles.
	toolProgress := filteredToolProgressCallback(lang, name, c.onProgress, false)
	platform := c.effectivePlatform()
	if c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil {
		if !c.loopCtx.LansengerGroupPermissions.allowsTool(name) {
			return "[system rejected] 群聊权限未授权该工具访问本地资源或知识库"
		}
	}
	policyUserID := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	// A sibling named in the installed document is not a workspace file.
	// Rewrite only a read or a list, and only when the path this tool will
	// open is missing. The owner is injected only for an explicit runtime,
	// so the existence check has to use that same owner or it would hide a
	// file the tool still reads from the process workspace.
	readOwner := ""
	if loopContextHasExplicitRuntimeOwner(c.loopCtx) {
		readOwner = policyUserID
	}
	rewritten, rejectProcedurePath := bindHostProcedureRelativeRead(c.handler, readOwner, c.hostProcedureDir, name, argsJSON)
	if rejectProcedurePath {
		// The tool has not opened anything. The trusted reader uses this same
		// code, and a bare sentence would be recorded as following the procedure.
		return semanticUnexecutedRejection(fmt.Errorf("trusted_file_read_path_rejected"))
	}
	argsJSON = rewritten
	exec := c.handler.executeToolDetailedWithRuntimeContextAndContextTokens(
		withMailboxOwner(withTrustedAuditPrincipal(execCtx, c.semanticPrincipalID()), c.userID),
		policyUserID,
		loopContextHasExplicitRuntimeOwner(c.loopCtx),
		platform,
		c.llmCfg.EffectiveContextTokens(),
		name,
		argsJSON,
		c.userText,
		toolProgress,
	)
	// A non-context-aware handler cannot be forcibly stopped once entered, but a
	// steer that arrived before it returned must still suppress downstream side
	// effects such as file materialization/forwarding and interactive UI opening.
	if c.LLMReplanRequested() || execCtx.Err() != nil {
		exec.Text = sharedToolInterruptedText(execCtx)
		exec.Outcome = toolOutcomeFailed
		exec.FailureKind = toolFailureHandlerReported
	}
	c.noteLegacyToolExecutionOutcome(name, exec.Outcome, exec.Text)
	if modelDiscoveryExtensionName(name) {
		c.extensionHostSeen = true
		c.extensionHostOK = !exec.IsFailure()
	}
	if strings.TrimSpace(installedSkill.ProcedureDir) != "" && !exec.IsFailure() {
		c.adoptInstalledProcedure(installedSkill.ProcedureDir, installedSkill.ProcedureName)
	}
	// A screenshot is an outbound artifact, not model context. Preserve it for
	// the final gateway response and replace the base64 body with the same small
	// observation used by the legacy loop. Without this, Lansenger receives only
	// the model's text claiming the screenshot was sent.
	screenshot := parseToolPayloadResultForPlatformLang(exec.Text, platform, c.handler.imUILangOrZh())
	if screenshot.ImageKey != "" {
		// A semantic capture selection must publish an ArtifactRef before any
		// channel delivery can happen. Return the opaque transport payload to the
		// bound adapter, which immediately consumes it into the broker; do not
		// populate the final response here.
		if c.semanticSurface != nil {
			c.semanticCapturedImageKey = screenshot.ImageKey
			return c.finishSharedToolExecution(requestID, toolCallID, name, argsJSON, screenshot.ToolContent, true, nil)
		}
		c.screenshotImageKey = screenshot.ImageKey
		return c.finishSharedToolExecution(requestID, toolCallID, name, argsJSON, screenshot.ToolContent, true, nil)
	}

	if c.semanticDeferFileMaterialize {
		return c.finishSharedToolExecution(requestID, toolCallID, name, argsJSON, exec.Text, true, nil)
	}
	// Materialize [file_base64|…|im] before truncating: shared RunLoop has no
	// post-tool artifact branch, so this is the only place desktop→WeChat runs.
	// Pass originating platform so WeChat/Feishu channel turns report channel
	// delivery success (LocalFilePaths) instead of false "sender unconfigured".
	mat := c.handler.materializeToolFilePayloadForPlatform(exec.Text, platform)
	outText := ""
	ok := !exec.IsFailure() && exec.FailureKind != toolFailureApprovalRequired
	if mat.Handled {
		c.deliveredPaths = appendUniqueStrings(c.deliveredPaths, mat.LocalPaths...)
		c.fileMaterializeNanos += mat.MaterializeNanos
		if mat.Forwarded {
			c.filesForwarded++
		}
		// Status is short; skip spill of the original multi-MB base64 blob.
		outText = mat.Text
	} else if agent.IsRecordAudioResult(mat.Text) {
		// Keep interactive markers intact: never run size/semantic compression on them
		// (core early-stops only when the prefix survives into RunLoop).
		// Background has no desktop waveform host — match bonus-round policy.
		if (c.handler != nil && c.handler.unattendedTurn(c.userID)) || (c.loopCtx != nil && c.loopCtx.Kind == LoopKindBackground) {
			outText = unattendedRecordAudioRejected
			ok = false
		} else if rewritten := c.handler.rewriteRecordAudioMarkerForSharedLoop(c.userID, platform, mat.Text); rewritten != "" {
			outText = rewritten
			ok = false
		} else {
			outText = mat.Text
		}
	} else if agent.IsAskUserResult(mat.Text) {
		if resolved, ok := unattendedResolvedAsk(c.handler.resolveUnattendedAsk(c.userID, mat.Text)); ok {
			outText = resolved
		} else if c.handler != nil && c.handler.unattendedTurn(c.userID) {
			outText = "ask_user is unavailable in scheduled tasks; choose the next action directly and continue."
		} else {
			outText = mat.Text
		}
	} else {
		// Keep raw output through UI/ACP reporting, hooks and drift detection.
		// RunLoop invokes ProjectToolResult exactly once before model commit.
		outText = mat.Text
	}
	return c.finishSharedToolExecution(requestID, toolCallID, name, argsJSON, outText, ok, mat.LocalPaths)
}

// semanticToolsSearchMaxPerTurn bounds directory lookups in one turn. One or
// two lookups are legitimate; beyond that the model is spiraling (production
// 2026-08-26: 8+ calls after a burned send_file grant). On a discovery turn
// the search loads the names it was given onto the next request, so this cap
// only stops another directory read. It must not say the tool surface is
// frozen: that sentence is what sent the next call to dispatch (production
// 2026-11-05, journal page).
const semanticToolsSearchMaxPerTurn = 4

// semanticToolsSearchMaxDiscoveryLoads caps productive needs-loading calls on
// a Model Discovery turn separately from idle directory reads.
const semanticToolsSearchMaxDiscoveryLoads = 10

// semanticToolsSearchRepeatExhausted is the redirect for a lookup that adds
// no directory row. It deliberately does not repeat tool names: the model
// already has them, and echoing the catalog invites another search.
const semanticToolsSearchRepeatExhausted = "[system] tools_search already returned this directory. Call a listed tool now, or call a petitionable name once. Do not repeat this lookup."

// semanticToolsSearchDiscoveryRepeatExhausted is the same close on a
// discovery turn that has not loaded a function. The names still listed
// include dispatch_background_task, so "call a listed tool" is a background
// handoff. Emitting an unlisted name does not load it.
const semanticToolsSearchDiscoveryRepeatExhausted = "[system] tools_search already returned this directory. Do not repeat this lookup."

// semanticToolsSearchDirectedExhausted is the same close after the result
// already named a listed tool. Offering a petition again is what sent the
// save turn back to web_fetch.
const semanticToolsSearchDirectedExhausted = "[system] tools_search already returned this directory. Call the listed tool named in the previous result. Do not repeat this lookup."

// semanticToolsSearchPetitionRepeatExhausted is the close for a needs list
// this turn already answered with an unchanged surface. The shared
// "call the listed tool" sentence is false here: nothing was listed for
// this petition, and a still-可请愿 name was not admitted — saying so is
// what unblocks the turn (production 2026-11-11: needs=["memory"] was
// refused twice with "call the listed tool" while memory never joined the
// function list, and the turn gave up on recall entirely).
const semanticToolsSearchPetitionRepeatExhausted = "[system] tools_search already returned this needs petition and the tool surface is unchanged. 已在当前工具面的名字直接调用；仍标「可请愿」的名字说明本轮请愿未通过。不要重复同一个 needs。"

// runSemanticToolsSearch executes the discovery meta-tool under its turn
// budget. The budget is a callback counter, not a grant. Counting a lookup
// does not spend a capability. On a discovery turn, admitDiscoverySearchNeeds
// loads the petitionable names from this call onto the next request; the
// counter still only refuses another directory read.
// A result whose rows were all returned earlier is refused for that call.
// The turn stays open for a different name. The 2026-09-27 knowledge-save
// turn spent five searches re-reading the same "可请愿" line.
func (c *sharedAgentLoopCallbacks) runSemanticToolsSearch(argsJSON string) string {
	// This call is one of the batch's catalog probes, whether or not the
	// page is new. Dispatch later in the same response reads the count.
	if c != nil && c.loopCtx != nil {
		c.loopCtx.consumeDiscoveryBatchPendingSearch()
	}
	if c.semanticToolsSearchClosed {
		return c.semanticToolsSearchBudgetMessage()
	}
	discovery := semanticSurfaceIsModelDiscovery(c.semanticSurface)
	if !discovery {
		c.semanticToolsSearchCalls++
		if c.semanticToolsSearchCalls > semanticToolsSearchMaxPerTurn {
			c.semanticToolsSearchClosed = true
			return c.semanticToolsSearchBudgetMessage()
		}
	} else {
		if c.semanticToolsSearchCalls >= semanticToolsSearchMaxPerTurn || c.semanticToolsSearchLoadCalls >= semanticToolsSearchMaxDiscoveryLoads {
			c.semanticToolsSearchClosed = true
			return c.semanticToolsSearchBudgetMessage()
		}
	}
	c.semanticToolsSearchLastLoaded = false
	result := semanticToolsSearchRun(c, argsJSON)
	if discovery {
		if c.semanticToolsSearchLastLoaded {
			c.semanticToolsSearchLoadCalls++
		} else {
			c.semanticToolsSearchCalls++
		}
	}
	lines := semanticToolsSearchDirectoryLines(result)
	if len(lines) == 0 {
		return result
	}
	tail := semanticToolsSearchTailKey(result)
	_, tailSeen := c.semanticToolsSearchTails[tail]
	directive, hasDirective := semanticToolsSearchDirectiveKey(result)
	_, directiveSeen := c.semanticToolsSearchDirectives[directive]
	// Refuse this duplicate only. Closing the rest of the turn here blocked a
	// later lookup for a different tool after one repeated search.
	// The same rows with a new tail are not a duplicate only when the page is
	// a catalog miss: the miss step after an unfiltered directory shares every
	// row but ends with the skill-search step. Any other new tail (a changed
	// "现在调用" line) is still the same lookup and closes. A group floor
	// name stays on the surface after it runs, so its row records the call;
	// that status change is a new page and the load line is delivered.
	missPage := strings.Contains(result, semanticToolsSearchNeedsMissNote)
	allSeen := semanticToolsSearchLinesSeen(c.semanticToolsSearchShown, lines)
	// A needs list is a petition, not a directory re-read. Row identity
	// alone cannot close it: the page header carries this petition's
	// outcome even when every row was listed before. Only an exact repeat
	// of a needs set whose surface stayed the same is refused. A miss
	// page resolved no name, so it stays a plain directory read.
	rawNeedsKey := semanticToolsSearchNeedsKey(argsJSON)
	if rawNeedsKey != "" && !c.semanticToolsSearchLastLoaded {
		if _, repeat := c.semanticToolsSearchPetitions[rawNeedsKey]; repeat && (allSeen || missPage) {
			if semanticSurfaceIsModelDiscovery(c.semanticSurface) || len(c.semanticToolsSearchDirectives) > 0 {
				return c.semanticToolsSearchClosedMessage()
			}
			return semanticToolsSearchPetitionRepeatExhausted
		}
	}
	needsKey := ""
	if !missPage {
		needsKey = rawNeedsKey
	}
	if needsKey == "" {
		if allSeen && (tail == "" || tailSeen || !missPage) && (!hasDirective || directiveSeen) {
			return c.semanticToolsSearchClosedMessage()
		}
	} else {
		if c.semanticToolsSearchPetitions == nil {
			c.semanticToolsSearchPetitions = map[string]struct{}{}
		}
		if _, repeat := c.semanticToolsSearchPetitions[needsKey]; repeat && allSeen {
			// On a discovery surface the generic directory close is already
			// honest ("do not repeat this lookup"). The petition-specific
			// close exists for the managed surface, whose generic message
			// lies about a listed tool when the petition admitted nothing.
			if semanticSurfaceIsModelDiscovery(c.semanticSurface) || len(c.semanticToolsSearchDirectives) > 0 {
				return c.semanticToolsSearchClosedMessage()
			}
			return semanticToolsSearchPetitionRepeatExhausted
		}
		c.semanticToolsSearchPetitions[needsKey] = struct{}{}
	}
	if tail != "" {
		if c.semanticToolsSearchTails == nil {
			c.semanticToolsSearchTails = map[string]struct{}{}
		}
		c.semanticToolsSearchTails[tail] = struct{}{}
	}
	if hasDirective {
		if c.semanticToolsSearchDirectives == nil {
			c.semanticToolsSearchDirectives = map[string]struct{}{}
		}
		c.semanticToolsSearchDirectives[directive] = struct{}{}
	}
	if c.semanticToolsSearchShown == nil {
		c.semanticToolsSearchShown = make(map[string]struct{}, len(lines))
	}
	for _, line := range lines {
		c.semanticToolsSearchShown[line] = struct{}{}
	}
	return result
}

func semanticToolsSearchBudgetExhausted() string {
	return fmt.Sprintf("[system] %s reached its limit of %d calls for this turn and is no longer available. Discovery cannot change this turn's tool surface; finish with the tools already listed, and state plainly what remains unfinished.", semanticToolsSearchName, semanticToolsSearchMaxPerTurn)
}

// semanticToolsSearchBudgetMessage closes the directory. A non-discovery
// lookup does not change the tool list, and its message says so. A discovery
// lookup already loaded the names it was given, so the same close as a
// repeated listed page applies: call that tool. Saying the surface cannot
// change is false after that load, and it is what made the next call a
// background dispatch.
func (c *sharedAgentLoopCallbacks) semanticToolsSearchBudgetMessage() string {
	if c != nil && semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		limit := semanticToolsSearchMaxPerTurn
		if c.semanticToolsSearchLoadCalls >= semanticToolsSearchMaxDiscoveryLoads {
			limit = semanticToolsSearchMaxDiscoveryLoads
		}
		return fmt.Sprintf("[system] %s reached its limit of %d calls for this turn and is no longer available. Finish with the tools already listed in your function list, and state plainly what remains unfinished.", semanticToolsSearchName, limit)
	}
	return semanticToolsSearchBudgetExhausted()
}

func (c *sharedAgentLoopCallbacks) semanticToolsSearchClosedMessage() string {
	if c != nil && len(c.semanticToolsSearchDirectives) > 0 {
		return semanticToolsSearchDirectedExhausted
	}
	if c != nil && semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return semanticToolsSearchDiscoveryRepeatExhausted
	}
	return semanticToolsSearchRepeatExhausted
}

// strictManagedSearchNeedsEnabled reports that this non-discovery managed turn
// runs on a model server whose tool parser rejects calls absent from tools
// (llama.cpp PEG). On those servers a direct unlisted petition call never
// reaches PetitionToolCall — the server returns 500 first. tools_search needs
// gives the model a listed function through which to reach the very same
// PetitionToolCall funnel and its per-class budget.
func (c *sharedAgentLoopCallbacks) strictManagedSearchNeedsEnabled() bool {
	return c != nil && c.semanticSurface != nil && !semanticSurfaceIsModelDiscovery(c.semanticSurface) && c.strictToolListModelParser()
}

func (c *sharedAgentLoopCallbacks) admitStrictManagedSearchNeeds(names []string) (string, bool, bool) {
	if c == nil || len(names) == 0 {
		return "", false, false
	}
	seen := map[string]bool{}
	sorted := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	var notes, notLoaded []string
	toldSkillSubstitute := false
	admitted, held := false, false
	for _, name := range sorted {
		if blocked, reason := c.skillSubstituteBlocked(name); blocked {
			if !toldSkillSubstitute && strings.TrimSpace(reason) != "" {
				notes = append(notes, strings.TrimSpace(reason))
				toldSkillSubstitute = true
			}
			continue
		}
		if c.discoverySearchNeedCallable(name) {
			admitted = true
			continue
		}
		if !c.discoverySearchNeedLoadable(name) {
			if spec, ok := lookupSemanticHostBuiltin(name); ok {
				if r := c.evaluateHostBuiltinReadiness(spec); !r.Ready() && strings.TrimSpace(r.Detail) != "" {
					notes = append(notes, strings.TrimSpace(r.Detail))
				}
			}
			notLoaded = append(notLoaded, name)
			continue
		}
		granted, message := c.PetitionToolCall(name)
		if granted || c.discoverySearchNeedCallable(name) || c.semanticGrantNamed(name) {
			admitted = true
			if text := strings.TrimSpace(message); text != "" {
				notes = append(notes, text)
			}
			continue
		}
		if discoveryPetitionWaitingInPlan(c, name) {
			held = true
			continue
		}
		notLoaded = append(notLoaded, name)
	}
	if len(notLoaded) > 0 {
		notes = append(notes, "未装载："+strings.Join(notLoaded, "、")+"。这些名字本轮未获授权，不要再用 needs 重试，也不要直接调用未列出的名字。")
	}
	return strings.Join(notes, "\n"), admitted, held
}

// admitDiscoverySearchNeeds loads the tools a discovery tools_search needs
// list selected. The function list of the request that searched does not
// contain those names, so the provider keeps emitting tools_search: the
// 2026-11-05 journal turn wrote web_search in needs and in its reasoning,
// and every emitted call was tools_search. A capability id selects the
// same rows as the tool name. An installed skill or MCP name is the same
// petition PetitionToolCall already grants when the model emits it. The
// next request lists a loaded function. A guided skill has no function;
// its instruction body is the tool result, and this call returns that text.
func (c *sharedAgentLoopCallbacks) admitDiscoverySearchNeeds(names []string) (string, bool, string, bool) {
	if c == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) || len(names) == 0 {
		return "", false, "", false
	}
	cleaned := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" {
			cleaned = append(cleaned, name)
		}
	}
	sole := len(cleaned) == 1
	var notes []string
	toldDesktopDoor := false
	toldSkillSubstitute := false
	// failed counts a petition that left the name neither callable nor
	// granted, and whose capability is still absent from the plan. A
	// desktop-door refusal or an exclusive-family skip is not a petition.
	// admitted is a name that became callable, or a guided skill whose body
	// is the result. The 2026-11-05 picture turn named browser, then bash
	// and download_file: each name is in the directory, parent authority
	// refused the expansion, and the capability never entered the plan.
	// Dispatch still started the worker that downloaded the book. That list
	// is the same miss as a name the directory does not have. A selection
	// the plan already holds is not that failure. PetitionToolCall returns
	// granted=false while generate_pdf is held for the next request, or
	// while a predecessor has not finished. Counting that wait as "loaded
	// nothing" closed the PDF tool for the rest of the turn. A list that
	// loads one real tool is a match, even when another name in it does not.
	failed := 0
	admitted := false
	loadedNew := false
	held := false
	var skippedExclusive []string
	// substitutedURLFetch is the one web_fetch grant that stands in for
	// every page-reader substitute in this needs list.
	substitutedURLFetch := false
	// notLoaded names the petitions this list did not admit. The page must
	// say so: without the line a refused name still renders 「可请愿」,
	// identical to a name never asked for, and the model petitions it
	// again (production 2026-11-11: memory stayed petitionable on every
	// page while the turn never admitted it).
	var notLoaded []string
	for _, name := range cleaned {
		// The main conversation is not the desktop operator. Naming
		// computer_use here used to look like a catalog miss and close
		// every other tool. Say so once and keep loading the rest.
		if isRefComputerUseToolName(name) && discoveryComputerUsePetitionBlocked(c) {
			if !toldDesktopDoor {
				notes = append(notes, discoveryComputerUseRefusalNote(c))
				toldDesktopDoor = true
			}
			log.Printf("[semantic-routing] discovery tools_search did not load %q: %s", name, discoveryComputerUseRefusalNote(c))
			continue
		}
		if blocked, reason := c.skillSubstituteBlocked(name); blocked {
			if !toldSkillSubstitute && strings.TrimSpace(reason) != "" {
				notes = append(notes, strings.TrimSpace(reason))
				toldSkillSubstitute = true
			}
			log.Printf("[semantic-routing] discovery tools_search did not load %q: blocked by active skill procedure", name)
			continue
		}
		// ssh, browser, delete, microphone, and desktop control each open a
		// separate family. They load only when the needs list names that one
		// family. Workspace tools in the same list still load.
		if discoveryNeedIsExclusive(name) && !sole {
			// A skip is not a failed petition. Opening the catalog miss
			// here would refuse the same name when it is later the only
			// needs entry. The page still has to say so: otherwise the
			// plan's 「现在调用」 is the last line.
			skippedExclusive = append(skippedExclusive, name)
			log.Printf("[semantic-routing] discovery tools_search skipped fail-closed %q because the needs list names more than that family", name)
			continue
		}
		// A group retrieval name is already on this request. An empty
		// knowledge base makes knowledge_search unloadable, and that mark
		// would say 未装载 for the tool the model can call now.
		if c.groupDiscoveryRetrievalListed(name) {
			admitted = true
			continue
		}
		if !c.discoverySearchNeedLoadable(name) {
			if spec, ok := lookupSemanticHostBuiltin(name); ok {
				if r := c.evaluateHostBuiltinReadiness(spec); !r.Ready() && strings.TrimSpace(r.Detail) != "" {
					notes = append(notes, strings.TrimSpace(r.Detail))
				}
			}
			notLoaded = append(notLoaded, name)
			continue
		}
		if c.discoverySearchNeedCallable(name) {
			admitted = true
			continue
		}
		// A picture request has no image tool. web_search and the other
		// substitutes are real directory names, so loading one used to count
		// as a match and the catalog miss never opened (2026-11-06 生成老鼠戏猫图).
		// Leave them unloaded. A local name in the same list, such as bash,
		// still petitions. A list that loads nothing is the miss.
		if discoveryPictureCreationUtterance(c.userText) && discoverySubstituteTool(name) {
			failed++
			notLoaded = append(notLoaded, name)
			log.Printf("[semantic-routing] discovery tools_search did not load %q: picture request does not use a substitute", name)
			continue
		}
		// A supplied public URL is web_fetch's read. Petitioning the
		// substitute must not record that name as loaded: the page would
		// say bash is on the surface and close the directory. One web_fetch
		// grant covers every substitute in this list.
		if c.discoverySuppliedURLFetchPending() && discoveryURLReadSubstitute(name) {
			if !substitutedURLFetch {
				granted, message := c.PetitionToolCall("web_fetch")
				if c.discoverySearchNeedCallable("web_fetch") || granted || c.semanticGrantNamed("web_fetch") {
					admitted = true
					if granted {
						loadedNew = true
					}
					if text := strings.TrimSpace(message); text != "" {
						notes = append(notes, text)
					}
				} else {
					failed++
					notLoaded = append(notLoaded, "web_fetch")
				}
				substitutedURLFetch = true
			}
			log.Printf("[semantic-routing] discovery tools_search did not load %q: a supplied public URL is web_fetch", name)
			continue
		}
		granted, message := c.PetitionToolCall(name)
		if c.discoverySearchNeedCallable(name) || granted {
			admitted = true
			if granted {
				loadedNew = true
				if text := strings.TrimSpace(message); text != "" {
					notes = append(notes, text)
					if c.discoverySearchBodies == nil {
						c.discoverySearchBodies = map[string]struct{}{}
					}
					c.discoverySearchBodies[name] = struct{}{}
				}
			}
			continue
		}
		if code, ok := c.petitionInputUnbound[name]; ok && strings.TrimSpace(message) == c.discoveryTrustedInputUnboundNote(name, code) {
			// The name is in the directory. This plan's delivery template
			// did not bind. Leaving it in failed opened the catalog miss
			// and the page's last line became search_and_install_skill.
			// A different message, such as a miss that is already open,
			// still counts. The note stays on this search so the page can
			// use it as the action without parsing the sentence.
			note := c.discoveryTrustedInputUnboundNote(name, code)
			notes = append(notes, note)
			c.discoveryAdmitUnbound = append(c.discoveryAdmitUnbound, note)
			continue
		}
		if discoveryRetiredAwaitingConfirmation(c, name) {
			// A mailbox draft waiting for the user is not a catalog miss
			// and not the hold that keeps a predecessor call. A plain
			// spent grant still counts as a failed load below.
			continue
		}
		if discoveryPetitionWaitingInPlan(c, name) {
			held = true
			continue
		}
		// A session family (a remote command) keeps its session when the
		// invocation is spent. The capability is present and the turn may
		// continue on it; only this turn's invocation is gone. Counting
		// that refusal as a failed load opened the catalog
		// miss, and the miss page told the model the capability does not
		// exist and prescribed search_and_install_skill and craft_tool
		// (production 2026-12-14 15:26: the model replaced the governed ssh
		// tool with a paramiko script). A session family refusal is a turn
		// fact, not a catalog fact.
		if semanticRetiredSessionFamily(c.semanticSurface, name) {
			unsettled := semanticRetiredOutcomeUnsettled(c.semanticSurface, name)
			notes = append(notes, semanticSpentSessionFamilyNote(name, unsettled))
			if unsettled {
				log.Printf("[semantic-routing] discovery tools_search did not load %q: the session family's outcome is unsettled", name)
			} else {
				log.Printf("[semantic-routing] discovery tools_search did not load %q: the session family is held", name)
			}
			continue
		}
		failed++
		notLoaded = append(notLoaded, name)
		log.Printf("[semantic-routing] discovery tools_search did not load %q: granted=%v message=%q", name, granted, message)
	}
	// A requested name that is already a plan selection keeps this turn
	// open. generate_pdf can be waiting on web_search while download_file
	// in the same list never enters the plan. The miss would refuse the
	// PDF and replace that predecessor call with the skill step. A list
	// whose petitioned names are all absent from the plan still misses.
	// A selection this list did not name does not keep the turn open.
	if failed > 0 && !admitted && !held {
		c.noteDiscoveryCatalogMiss()
	}
	if len(notLoaded) > 0 {
		sorted := append([]string(nil), notLoaded...)
		sort.Strings(sorted)
		notes = append(notes, "未装载："+strings.Join(sorted, "、")+"。这些名字本轮请愿不通过，不要用同一个 needs 重试。")
	}
	if loadedNew {
		c.semanticToolsSearchLastLoaded = true
	}
	return strings.Join(notes, "\n"), admitted, discoveryExclusiveRetryNote(skippedExclusive), held
}

// discoveryPetitionWaitingInPlan reports that this name is a selection the
// plan is still holding. The function may be off this request: it is held
// until the next request, or a predecessor has not finished.
// PetitionToolCall returns granted=false for that wait. An authority
// failure never installs the selection, so this stays false and the load
// counts as missed. A spent grant is not that hold. The host keys it by
// the adapter (host_document_generate_file) while the model names
// generate_pdf; the directory already records both spellings. A skill or
// MCP name has no capability in this map.
func discoveryPetitionWaitingInPlan(c *sharedAgentLoopCallbacks, name string) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	// Same spellings as the directory. A model-name lookup misses a grant
	// stored under the host adapter, and the selection that remains then
	// looks like the live wait.
	if semanticSurfaceRetiredNames(c.semanticSurface)[name] {
		return false
	}
	// Match the adapter the plan selected. Capability equality treats
	// list_directory as the read_file row and turns a failed alias into a hold.
	return semanticSurfacePlansTool(c.semanticSurface, name)
}

// discoveryRetiredAwaitingConfirmation reports a retired grant whose effect
// is a mailbox draft waiting for the user. The table key may be the host
// adapter. That wait is not a failed catalog load.
func discoveryRetiredAwaitingConfirmation(c *sharedAgentLoopCallbacks, name string) bool {
	if c == nil || c.semanticSurface == nil {
		return false
	}
	grant, ok := semanticRetiredGrantForName(c.semanticSurface, name)
	if !ok {
		return false
	}
	awaiting, reason := semanticRetiredAwaitingReceipt(c.semanticSurface, grant.SelectionID)
	return awaiting && mailboxDraftAwaitingConfirmation(reason)
}

// semanticSpentSessionFamilyNote is the model-visible truth for a session
// family whose invocation is spent and whose next command is not listed yet.
// The capability is present and the turn may continue on it. The sentence
// also closes the bypass: a script that opens its own connection leaves the
// governed surface, its session binding and its budget behind.
func semanticSpentSessionFamilyNote(name string, unsettledOutcome bool) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if unsettledOutcome {
		return fmt.Sprintf("%s 上一步的调用结果未定，命令可能还在远端运行：这一回合不要再发新的 %s 命令，也不要重复刚才那一条。这个能力仍在目录里；需要继续时开新一轮，或请用户确认远端状态。不要为它安装 Skill，也不要用 craft_tool 或脚本自己连 %s。", name, name, name)
	}
	return fmt.Sprintf("%s 上一步的调用已经用完，这个能力仍在目录里，但本回合暂时没有新的 %s 调用可以执行。不要为它安装 Skill，也不要用 craft_tool 或脚本自己连 %s；请用当前已列出的工具完成，或向用户说明需要新的一轮。", name, name, name)
}

// discoveryExclusiveRetryNote is the action when a needs list names more
// than one fail-closed family. Those names load from a later search that
// names one of them and nothing else. An empty slice means this search
// did not skip any.
func discoveryExclusiveRetryNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	return strings.Join(sorted, "、") + " 只有单独写进 needs 时才会加载。要加载其中一个，再调用 tools_search，needs 里只写那个名字。"
}

// discoveryNeedIsExclusive is a family that must be the only name in a
// discovery needs list. A mixed list still loads the workspace names and
// skips these. Mailbox stays with the workspace names: send and delete
// already wait for the user before anything leaves the machine.
func discoveryNeedIsExclusive(name string) bool {
	switch strings.TrimSpace(name) {
	case "ssh", "browser", "delete_file", "record_audio":
		return true
	default:
		return isRefComputerUseToolName(name)
	}
}

// discoverySearchNeedLoadable is a name this discovery search may load.
// The clock stand-in and the preset discovery functions are not petitions.
// A builtin loads only when this turn's directory admits it. An installed
// skill or MCP row loads under the name the catalog published.
func (c *sharedAgentLoopCallbacks) discoverySearchNeedLoadable(name string) bool {
	name = strings.TrimSpace(name)
	if c == nil || name == "" || modelDiscoveryHidesGrant(name) || name == semanticToolsSearchName || modelDiscoveryExtensionName(name) {
		return false
	}
	if !c.workflowVisiblePolicyAdmits(name) {
		return false
	}
	if blocked, _ := c.discoveryPetitionBlocked(name); blocked {
		return false
	}
	// An empty or unopened local knowledge base cannot serve a search. The
	// row stays in the directory with its unavailable mark; loading the
	// name would only produce a dead petition.
	if name == "knowledge_search" && c.semanticKnowledgeBaseUnavailable() {
		return false
	}
	if _, ok := lookupSemanticHostBuiltin(name); ok {
		return c.hostBuiltinLoadable(name)
	}
	if _, ok := semanticPetitionableCapabilities[name]; ok {
		return c.semanticTurnAdmits(name)
	}
	return c.discoveryCatalogHas(name)
}

// discoverySearchNeedCallable is a name the next request can execute.
// A guided skill is not one of these: its body is the search result.
func (c *sharedAgentLoopCallbacks) discoverySearchNeedCallable(name string) bool {
	if c == nil {
		return false
	}
	name = strings.TrimSpace(name)
	// Already on the group function list. Petitioning it asks for
	// memory.manage or a knowledge grant the legacy handler will not use.
	if c.groupDiscoveryRetrievalListed(name) {
		return true
	}
	if c.groupDiscoveryRecallStripped(name) {
		return false
	}
	if c.semanticGrantNamed(name) || c.liveInstalledMCPSidecarGrant(name) || c.legacyPetitionAllows(name) {
		return true
	}
	_, ok := c.admittedSkillBindings[name]
	return ok
}

func semanticToolsSearchTailKey(result string) string {
	result = strings.TrimRight(result, "\n")
	if result == "" {
		return ""
	}
	if i := strings.LastIndex(result, "\n"); i >= 0 {
		return strings.TrimSpace(result[i+1:])
	}
	return strings.TrimSpace(result)
}

func semanticToolsSearchDirectiveKey(result string) (string, bool) {
	idx := strings.Index(result, semanticToolsSearchListedDirectivePrefix)
	if idx < 0 {
		return "", false
	}
	line := result[idx:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}
	return line, true
}

// semanticToolsSearchNeedsKey is the canonical identity of one needs
// petition: the sorted raw tokens exactly as sent. It keys
// semanticToolsSearchPetitions, so only a verbatim repeat is refused — a
// different subset is a different petition with its own outcome page.
func semanticToolsSearchNeedsKey(argsJSON string) string {
	var probe struct {
		Needs []interface{} `json:"needs"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &probe); err != nil || len(probe.Needs) == 0 {
		return ""
	}
	tokens := make([]string, 0, len(probe.Needs))
	for _, raw := range probe.Needs {
		token, ok := raw.(string)
		if !ok {
			return ""
		}
		token = strings.TrimSpace(token)
		if token == "" {
			return ""
		}
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	return strings.Join(tokens, "\x00")
}

func semanticToolsSearchDirectoryLines(result string) []string {
	var lines []string
	for _, line := range strings.Split(result, "\n") {
		if key, ok := semanticToolsSearchRowKey(line); ok {
			lines = append(lines, key)
		}
	}
	return lines
}

// semanticToolsSearchRowKey identifies a directory row by name and status.
// Summary text is not part of the key: a wording change is not new
// information, and a status change (可请愿 to 已在当前工具面) is.
func semanticToolsSearchRowKey(line string) (string, bool) {
	if !strings.HasPrefix(line, "- ") {
		return "", false
	}
	body := strings.TrimPrefix(line, "- ")
	name, rest, ok := strings.Cut(body, " — ")
	name = strings.TrimSpace(name)
	// A markdown list inside a skill body is not a directory row.
	// Treating it as one makes a later page look already shown.
	if !ok || name == "" {
		return "", false
	}
	status := ""
	if i := strings.LastIndex(rest, "["); i >= 0 {
		status = rest[i:]
	}
	return name + "\x00" + status, true
}

func semanticToolsSearchLinesSeen(shown map[string]struct{}, lines []string) bool {
	if len(shown) == 0 || len(lines) == 0 {
		return false
	}
	for _, line := range lines {
		if _, ok := shown[line]; !ok {
			return false
		}
	}
	return true
}

// executeDiscoveryExtension runs a discovery preset that is listed but is not
// a semantic grant. search_and_install_skill and craft_tool are host tools,
// the same as tools_search. The grant map rejects a call this turn already
// admitted. The stale-epoch fence stays in ExecuteToolCallWithContext.
func (c *sharedAgentLoopCallbacks) executeDiscoveryExtension(functionName, argsJSON string) (string, bool) {
	if c == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) || !modelDiscoveryExtensionName(functionName) {
		return "", false
	}
	if rejected := c.workflowSemanticExecutionRejection(functionName, argsJSON); rejected != "" {
		return rejected, true
	}
	c.extensionHostSeen = false
	c.extensionHostOK = false
	result := c.executeToolWithoutSemanticSurface(functionName, argsJSON)
	if c.extensionHostSeen {
		c.noteDiscoveryExtensionHost(functionName, result, c.extensionHostOK)
	}
	c.extensionHostSeen = false
	return result, true
}

// executeSemanticTool resolves the opaque function name only through this
// turn's signed grant. In particular, it does not accept provider, skill, MCP
// server, implementation, or selection identity from model arguments.
func (c *sharedAgentLoopCallbacks) executeSemanticTool(functionName, argsJSON string) string {
	if text, handled := c.executeContentRetrievalCall(functionName, argsJSON); handled {
		return text
	}
	if handled, allowed, reason := c.contentRetrievalGateCall(functionName, argsJSON); handled && !allowed {
		return "[system rejected] " + reason
	}
	if text, handled := c.executeGroupDiscoveryRetrieval(functionName, argsJSON); handled {
		return text
	}
	if rejected := c.discoveryDispatchRejection(functionName); rejected != "" {
		return rejected
	}
	if c != nil && c.chatTaskHostTool(functionName) {
		if rejected := c.workflowSemanticExecutionRejection(functionName, argsJSON); rejected != "" {
			return rejected
		}
		return c.executeToolWithoutSemanticSurface(functionName, argsJSON)
	}
	if c == nil || c.handler == nil || c.semanticSurface == nil || c.semanticSurface.issuer == nil || c.semanticSurface.executor == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	functionName = c.bindSemanticFunctionName(functionName, argsJSON)
	if functionName == semanticToolsSearchName {
		c.emitUserFacingToolProgress(functionName, argsJSON)
		return c.runSemanticToolsSearch(argsJSON)
	}
	if result, handled := c.executeDiscoveryExtension(functionName, argsJSON); handled {
		return result
	}
	grant, ok := c.semanticSurface.grants[functionName]
	if !ok {
		grant, ok = c.semanticSurface.retiredGrants[functionName]
	}
	if !ok {
		return semanticGrantRejectMessage("selection_not_authorized")
	}
	if rejected := c.workflowSemanticExecutionRejection(functionName, argsJSON); rejected != "" {
		return rejected
	}
	if reason := c.semanticIntakeRejectReason(functionName, argsJSON); reason != "" {
		return "[system rejected] " + reason
	}
	if reason := c.semanticReceiptIntakeRejection(functionName); reason != "" {
		return reason
	}
	// Knowledge ingest's source check used to run inside the adapter, after
	// the one-shot grant was admitted, so a correctable text+path call closed
	// the tool. Refuse it here, before admission, matching the coordinated path.
	if selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID); ok && selection.FitProof.MatchedCapability == tool.CapabilityKnowledgeIngestLocal {
		if _, err := c.semanticCanonicalArguments(selection, argsJSON); err != nil {
			return semanticModelParameterRejection(semanticCanonicalRejectionText(err))
		}
	}
	// Bad MCP arguments are refused before the question, matching the
	// coordinated path. A call that cannot run must not ask for a server
	// grant, and neither the question nor a catalog refusal may reach
	// Execute: Execute consumes the one-shot grant.
	if selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID); ok {
		if strings.EqualFold(strings.TrimSpace(selection.Provider.Kind), "mcp") && tool.SelectionRequiresExternalReceipt(selection) {
			if _, err := c.semanticCanonicalArguments(selection, argsJSON); err != nil {
				return semanticModelParameterRejection(semanticCanonicalRejectionText(err))
			}
		}
		if gated, handled := c.pauseUnconfirmedMCPServerWrite(selection); handled {
			return gated.Result
		}
	}
	// The executor admits the signed grant, loads durable predecessor facts,
	// acquires a conditional selection run record, then invokes the immutable
	// adapter. No callback-local completion map may manufacture DAG progress.
	invoke := func(active tool.InvocationGrant) (tool.SelectionExecutionResult, tool.PlannedSelection, error) {
		return c.semanticSurface.executor.Execute(active, semanticGrantValidateScope(c.semanticSurface.scope, active.Scope), c.semanticSurface.plan, c.semanticSurface.completed, func(selection tool.PlannedSelection) tool.SelectionExecutionResult {
			return c.executeBoundSemanticSelection(selection, argsJSON)
		})
	}
	if renewed, renewErr := c.renewExpiredGrantIfClock(functionName, grant); renewErr != nil {
		return c.semanticRouteAuthorityLossResult(renewErr, semanticGrantRejectMessage(renewErr.Error()))
	} else {
		grant = renewed
	}
	execResult, selection, err := invoke(grant)
	if invocationGrantExpired(err) {
		renewed, renewErr := c.renewExpiredLiveGrant(functionName, grant)
		if renewErr != nil {
			log.Printf("[semantic-routing] expired grant for tool %s selection %s stayed expired: %v", functionName, grant.SelectionID, renewErr)
			return c.semanticRouteAuthorityLossResult(renewErr, semanticGrantRejectMessage(err.Error()))
		}
		execResult, selection, err = invoke(renewed)
	}
	if err != nil {
		return c.semanticRouteAuthorityLossResult(err, semanticGrantRejectMessage(err.Error()))
	}
	result := execResult.Result
	// A paused user interaction is not an outcome: the gate that emitted the
	// ask marker (e.g. the unreviewed-MCP write confirmation) executed
	// nothing, so the one-shot grant must survive for the model to re-issue
	// the paused call after the user's answer. Retiring here would strand
	// every approved call behind a token the surface no longer carries.
	// Paused is the signal — an __ASK_USER__ payload alone is not: a mailbox
	// send confirmation DID execute (it froze a draft) and its grant must
	// retire so a second call cannot freeze another message.
	if execResult.Paused {
		return result
	}
	// An awaiting-receipt selection has consumed its one-time grant and must
	// immediately disappear from the model surface.  It has not completed its
	// effect, however, so it must not be passed to advanceSemanticCallSurface:
	// that function records DAG completion and could expose dependants before a
	// trusted transport receipt settles the operation.
	if execResult.AwaitingReceipt {
		if err := c.retireSemanticToolSurface(functionName, selection.ID); err != nil {
			return "[system rejected] semantic_plan_retire_failed"
		}
		return result
	}
	if !execResult.Succeeded || semanticSelectionFailed(result) {
		delete(c.semanticSurface.pendingArtifacts, selection.ID)
		// A refusal decided before any effect (argument rejections, a delivery
		// whose produced artifact is missing) must not retire the one-shot
		// grant: the documented contract of retireRejectedSemanticTool keeps
		// pre-execution refusals live for a corrected retry. The coordinated
		// path retracts such admissions; this completion path honors the same
		// class instead of burning the grant on a retryable state.
		if tool.ArgumentRejectionWithoutEffect(execResult) {
			return semanticUnexecutedModelRejection(result)
		}
		return c.retireRejectedSemanticTool(functionName, selection.ID, result, execResult.ReasonCode)
	}
	if err := c.registerSemanticArtifacts(selection.ID); err != nil {
		return "[system rejected] artifact_route_state_record_failed"
	}
	note, err := c.advanceSemanticToolSurface(selection.ID)
	if err != nil {
		return semanticAdvanceAfterSuccess(withSemanticSelectionProvenance(result, selection), err)
	}
	return withSemanticSelectionProvenance(result, selection) + note
}

// executeSemanticToolCall persists the model call identity before grant
// consumption. The journal is deliberately in front of PlanExecutor: retrying
// the same host call returns its terminal projection rather than consuming a
// fresh grant or invoking the adapter twice.
func (c *sharedAgentLoopCallbacks) executeSemanticToolCall(functionName, argsJSON, callID string) string {
	return c.executeSemanticToolCallWithEpoch(functionName, argsJSON, callID, "")
}

func hostCallAcquireModelText(result tool.SelectionExecutionResult) string {
	if result.Unknown && result.ReasonCode == "host_call_unknown" {
		return "[system unknown] host_call_unknown"
	}
	if strings.TrimSpace(result.Result) != "" {
		return result.Result
	}
	if reason := strings.TrimSpace(result.ReasonCode); reason != "" {
		return "[system rejected] " + reason
	}
	return "[system rejected] host_call_unavailable"
}

func (c *sharedAgentLoopCallbacks) executeSemanticToolCallWithEpoch(functionName, argsJSON, callID, surfaceEpoch string) string {
	if c != nil {
		// Only the adapter executed below may report a goal closeout for this
		// call; a signal from an earlier call must never leak into it.
		c.semanticGoalClosedTurn = false
	}
	if text, handled := c.executeContentRetrievalCall(functionName, argsJSON); handled {
		return text
	}
	if handled, allowed, reason := c.contentRetrievalGateCall(functionName, argsJSON); handled && !allowed {
		return "[system rejected] " + reason
	}
	if text, handled := c.executeGroupDiscoveryRetrieval(functionName, argsJSON); handled {
		return text
	}
	if rejected := c.discoveryDispatchRejection(functionName); rejected != "" {
		return rejected
	}
	if c != nil && c.chatTaskHostTool(functionName) {
		if rejected := c.workflowSemanticExecutionRejection(functionName, argsJSON); rejected != "" {
			return rejected
		}
		return c.executeToolWithoutSemanticSurface(functionName, argsJSON)
	}
	if c == nil || c.handler == nil || c.semanticSurface == nil || c.semanticSurface.issuer == nil || c.semanticSurface.executor == nil || c.semanticSurface.hostCalls == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	functionName = c.bindSemanticFunctionName(functionName, argsJSON)
	if functionName == semanticToolsSearchName {
		c.emitUserFacingToolProgress(functionName, argsJSON)
		return c.runSemanticToolsSearch(argsJSON)
	}
	if result, handled := c.executeDiscoveryExtension(functionName, argsJSON); handled {
		return result
	}
	grant, ok := c.semanticSurface.grants[functionName]
	if !ok {
		grant, ok = c.semanticSurface.retiredGrants[functionName]
	}
	if !ok {
		return semanticGrantRejectMessage("selection_not_authorized")
	}
	if rejected := c.workflowSemanticExecutionRejection(functionName, argsJSON); rejected != "" {
		return rejected
	}
	if reason := c.semanticIntakeRejectReason(functionName, argsJSON); reason != "" {
		return "[system rejected] " + reason
	}
	if reason := c.semanticReceiptIntakeRejection(functionName); reason != "" {
		return reason
	}
	if c.semanticSurface.coordinator != nil {
		return c.executeCoordinatedSemanticToolCall(functionName, argsJSON, callID, surfaceEpoch, grant)
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok {
		return semanticGrantRejectMessage("invocation_grant_selection_not_found")
	}
	canonicalArgs, err := c.semanticCanonicalArguments(selection, argsJSON)
	requestDigest := "invalid:" + tool.SchemaDigest([]byte(argsJSON))
	if err == nil {
		requestDigest = canonicalArgs.Digest
		// Match the coordinator path: a question or a catalog refusal is
		// not an execution. Renewing first rotates an expired grant and
		// then abandons the successor when the turn pauses on the question.
		if gated, handled := c.pauseUnconfirmedMCPServerWrite(selection); handled {
			return gated.Result
		}
		// Bind the journal to the successor. Renewing after MarkAdmitted
		// would record the revoked nonce while the executor consumes the new one.
		renewed, renewErr := c.renewExpiredGrantIfClock(functionName, grant)
		if renewErr != nil {
			return c.semanticRouteAuthorityLossResult(renewErr, semanticGrantRejectMessage(renewErr.Error()))
		}
		grant = renewed
	}
	identity := tool.HostCallIdentity{Protocol: "agent-loop/v1", ConnectionID: c.semanticHostConnectionID(), CallID: strings.TrimSpace(callID), SurfaceEpoch: strings.TrimSpace(surfaceEpoch)}
	fingerprint := c.semanticSurface.issuer.Fingerprint(grant)
	record, action, journalErr := c.semanticSurface.hostCalls.Acquire(identity, fingerprint, requestDigest, time.Now().UTC())
	if journalErr != nil {
		return semanticGrantRejectMessage(journalErr.Error())
	}
	acquired := action
	action = tool.ResolveHostCallAcquireAction(action, record, requestDigest)
	if result, done := tool.HostCallAcquireTerminal(acquired, action, record, nil, c.semanticSurface.scope, grant.SelectionID); done {
		return hostCallAcquireModelText(result)
	}
	if _, journalErr := c.semanticSurface.hostCalls.MarkAdmitted(identity, fingerprint, requestDigest, time.Now().UTC()); journalErr != nil {
		return "[system rejected] " + journalErr.Error()
	}
	// Parameter refusal happens BEFORE the adapter runs, so it consumes no
	// grant — identical to the coordinated path (see
	// executeCoordinatedSemanticToolCall). The journal still records the
	// terminal projection, keeping same-call replay stable without turning a
	// correctable slip into a burned one-shot grant. The fail-closed raw
	// digest keeps an invalid body distinguishable from any valid canonical
	// request under the same host call ID.
	if err != nil {
		// The arguments never reached an adapter. Do not tell observers that
		// a tool ran.
		_, _ = dispatchAdmittedJournalTool(err, functionName, func() tool.SelectionExecutionResult {
			return tool.SelectionExecutionResult{}
		})
		result := semanticModelParameterRejection(semanticCanonicalRejectionText(err))
		if _, journalErr := c.semanticSurface.hostCalls.Complete(identity, fingerprint, requestDigest, result, time.Now().UTC()); journalErr != nil {
			return "[system rejected] " + journalErr.Error()
		}
		return result
	}
	host, model, paused := c.executeSemanticToolWithCanonical(functionName, grant, canonicalArgs)
	if paused {
		// The adapter paused after admission. Completing that text would
		// make this call id replay a question. The MCP write question is
		// asked before Acquire, so this is only the backstop.
		return model
	}
	if _, journalErr := c.semanticSurface.hostCalls.Complete(identity, fingerprint, requestDigest, host, time.Now().UTC()); journalErr != nil {
		// The adapter may have run, but a host cannot safely report a result that
		// it failed to durably correlate with the original model call.
		return "[system rejected] " + journalErr.Error()
	}
	return model
}

// executeCoordinatedSemanticToolCall is the App-hosted execution path. It
// makes host-call state and one-time grant consumption one atomic commit for
// both valid and invalid requests. The adapter runs only after valid admission
// and completion is persisted with the route projection in a second
// transaction.
func (c *sharedAgentLoopCallbacks) executeCoordinatedSemanticToolCall(functionName, argsJSON, callID, surfaceEpoch string, grant tool.InvocationGrant) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.coordinator == nil || c.semanticSurface.issuer == nil || c.semanticSurface.executor == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !ok {
		return semanticGrantRejectMessage("invocation_grant_selection_not_found")
	}
	identity := tool.HostCallIdentity{Protocol: "agent-loop/v1", ConnectionID: c.semanticHostConnectionID(), CallID: strings.TrimSpace(callID), SurfaceEpoch: strings.TrimSpace(surfaceEpoch)}
	canonical, err := c.semanticCanonicalArguments(selection, argsJSON)
	if err != nil {
		// Validation refused admission BEFORE anything executed: no adapter ran,
		// no effect is possible, so there is nothing to journal or recover.
		// Consuming the one-shot grant here bought nothing — the model already
		// sees the full rendered schema, so rejection detail is no oracle — and
		// in production it burned grants on correctable slips faster than the
		// wash layer could absorb them (stringified slides with malformed inner
		// JSON, 2026-08-26 birthday-deck turn, the fourth incident of its
		// class). The grant therefore stays live and the tool stays rendered;
		// the model corrects the arguments and calls again. Identical arguments
		// fail validation deterministically, so same-call replay needs no
		// durable record. Blind retry storms stay bounded by the loop's
		// same-tool failure counter and the no-progress breaker.
		return semanticModelParameterRejection(semanticCanonicalRejectionText(err))
	}
	// Ask, or refuse an incomplete catalog, before Admit. Admit consumes the
	// one-shot grant and records a running execution. Neither outcome ran the
	// tool. A retry of that same grant would already be consumed.
	if gated, handled := c.pauseUnconfirmedMCPServerWrite(selection); handled {
		return gated.Result
	}
	if _, err := c.semanticSurface.issuer.ValidateWithCanonicalScope(grant, semanticGrantValidateScope(c.semanticSurface.scope, grant.Scope), c.semanticSurface.plan, c.semanticSurface.completed); err != nil {
		if !invocationGrantExpired(err) {
			return semanticGrantRejectMessage(err.Error())
		}
		renewed, renewErr := c.renewExpiredLiveGrant(functionName, grant)
		if renewErr != nil {
			log.Printf("[semantic-routing] expired grant for tool %s selection %s stayed expired: %v", functionName, grant.SelectionID, renewErr)
			return c.semanticRouteAuthorityLossResult(renewErr, semanticGrantRejectMessage(err.Error()))
		}
		grant = renewed
	}
	// A prepared delivery intent is scoped to exactly one adapter invocation.
	// Never let a prior selection's transient projection influence a later
	// receipt-bound external effect in the same callback instance.
	c.semanticPreparedDelivery = nil
	admission := tool.SemanticExecutionAdmission{Identity: identity, Grant: grant, RequestDigest: canonical.Digest, Scope: c.semanticSurface.scope, Selection: selection, Now: time.Now().UTC()}
	record, action, err := c.semanticSurface.coordinator.Admit(admission)
	if err != nil {
		return c.semanticRouteAuthorityLossResult(err, semanticGrantRejectMessage(err.Error()))
	}
	acquired := action
	action = tool.ResolveHostCallAcquireAction(action, record, admission.RequestDigest)
	var store tool.PlanExecutionStore
	if c.semanticSurface.coordinator != nil {
		store = c.semanticSurface.coordinator.Executions
	}
	if result, done := tool.HostCallAcquireTerminal(acquired, action, record, store, c.semanticSurface.scope, grant.SelectionID); done {
		return hostCallAcquireModelText(result)
	}
	// The adapter assigns semanticDelivery before PrepareDeliveryAndComplete
	// writes the outbox row. A later send_file that then fails leaves the
	// projection on an intent that was rolled back, and the receipt looks up
	// a row that was never inserted. Keep the committed attach unless this
	// call's own outbox commit succeeds.
	priorStaged := c.captureStagedCurrentChannelDelivery()
	keepStagedReplacement := false
	defer func() {
		if !keepStagedReplacement {
			c.restoreStagedCurrentChannelDelivery(priorStaged)
		}
	}()
	result, selected, err := c.semanticSurface.executor.ExecuteAdmitted(selection, c.semanticSurface.scope, c.semanticSurface.plan, func(selection tool.PlannedSelection) tool.SelectionExecutionResult {
		ctx, cancel := c.semanticDynamicExecutionContext()
		defer cancel()
		// Refusals that have not started the adapter return before
		// runAdmittedHostTool notifies. The receipt digest stays on the
		// executed original; rewrite happens only on the model string.
		prev := c.boundHostRefusal
		c.boundHostRefusal = func(next tool.CanonicalRequest) (tool.SelectionExecutionResult, bool) {
			return c.refuseBoundHostBeforeStart(selection, next)
		}
		defer func() { c.boundHostRefusal = prev }()
		return c.runAdmittedHostTool(functionName, canonical, func(next tool.CanonicalRequest) tool.SelectionExecutionResult {
			return c.executeBoundSemanticSelectionCanonicalWithContext(agentservice.WithDynamicSemanticAdmission(ctx, admission), selection, next, true)
		})
	})
	if err != nil {
		// ExecuteAdmitted reports only preconditions. The adapter has not run,
		// so a running admission here would become an unknown outcome and a
		// later real effect could not close it.
		if retractErr := c.semanticSurface.coordinator.RetractUnexecuted(admission); retractErr != nil {
			log.Printf("[semantic-routing] executor error for %s left the admission: %v", selection.ID, retractErr)
		}
		return c.semanticRouteAuthorityLossResult(err, "[system rejected] "+err.Error())
	}
	if result.Paused {
		// Backstop for a pause that still reached an admitted call. Admit has
		// already consumed the grant and left a running execution. Completing
		// the pause, or leaving that row in place, burns the admission: the
		// question cannot be re-issued. Retract restores the grant. A prepared
		// delivery, a stored artifact, or a dynamic coordinator that already
		// owns the row stays on the ordinary path. The ask marker text alone
		// is not the signal: a confirmation that already executed an effect
		// (a frozen mailbox draft) settles through the ordinary outcome path.
		if !c.usesUnifiedDynamicEffectCoordinator(selected) && c.semanticPreparedDelivery == nil && len(c.semanticSurface.pendingArtifacts[selected.ID]) == 0 {
			if retractErr := c.semanticSurface.coordinator.RetractUnexecuted(admission); retractErr != nil {
				log.Printf("[semantic-routing] paused admission for %s stayed admitted: %v", selected.ID, retractErr)
			}
		}
		return result.Result
	}
	// A plugin deny or a rewritten path that never started is Unexecuted even
	// when the dynamic coordinator owns the row. Retract before the finished
	// dispatch path, which does not match Unexecuted and must not record
	// plugin_tool_error or Unknown.
	if result.Unexecuted && c.semanticPreparedDelivery == nil && len(c.semanticSurface.pendingArtifacts[selected.ID]) == 0 && tool.ArgumentRejectionWithoutEffect(result) {
		if err := c.semanticSurface.coordinator.RetractUnexecuted(admission); err != nil {
			log.Printf("[semantic-routing] unexecuted plugin refusal for %s stayed admitted: %v", selected.ID, err)
		} else {
			delete(c.semanticSurface.pendingArtifacts, selected.ID)
			return semanticUnexecutedModelRejection(result.Result)
		}
	}
	// An argument refusal that the adapter still evaluates after Admit never
	// produced an effect. Completing it as failed would make the selection an
	// outcome, and settlement will not overwrite a failed record with the file
	// or command that later does the work. Retract leaves the need unstarted
	// and the grant live. A recorded effect, a prepared delivery, or a dynamic
	// coordinator that already owns the row stays on the ordinary completion
	// path. If the retract cannot prove the admission is still unexecuted, the
	// failure is recorded as before.
	if !c.usesUnifiedDynamicEffectCoordinator(selected) && c.semanticPreparedDelivery == nil && len(c.semanticSurface.pendingArtifacts[selected.ID]) == 0 && tool.ArgumentRejectionWithoutEffect(result) {
		if err := c.semanticSurface.coordinator.RetractUnexecuted(admission); err != nil {
			log.Printf("[semantic-routing] unexecuted argument rejection for %s stayed admitted: %v", selected.ID, err)
		} else {
			delete(c.semanticSurface.pendingArtifacts, selected.ID)
			return semanticUnexecutedModelRejection(result.Result)
		}
	}
	if c.usesUnifiedDynamicEffectCoordinator(selected) && (result.AwaitingReceipt || result.Unknown || result.Succeeded || coordinatedDynamicDispatchReason(result.ReasonCode)) {
		// The dynamic external-effect coordinator committed the host call and
		// plan execution atomically with the operation state. Completing it
		// again through the generic path would corrupt the one-way state
		// transition or turn an awaiting receipt into a false success.
		return c.finishCoordinatedDynamicDispatch(functionName, selected, result)
	}
	state, result := tool.PlanExecutionStateFromResult(result)
	if strings.TrimSpace(result.ReasonCode) == "" {
		switch state {
		case tool.PlanExecutionUnknown:
			result.ReasonCode = "selection_execution_unknown"
		case tool.PlanExecutionAwaitingReceipt:
			result.ReasonCode = "selection_awaiting_receipt"
		case tool.PlanExecutionFailed:
			result.ReasonCode = "selection_execution_failed"
		}
	}
	artifacts := []tool.ArtifactRef(nil)
	payloads := []tool.ArtifactPayload(nil)
	if state == tool.PlanExecutionSucceeded {
		payloads = append(payloads, c.semanticSurface.pendingArtifacts[selected.ID]...)
		for _, payload := range payloads {
			artifacts = append(artifacts, payload.Ref)
		}
	}
	if state == tool.PlanExecutionAwaitingReceipt && c.semanticPreparedDelivery != nil {
		record, _, err := c.semanticSurface.coordinator.PrepareDeliveryAndComplete(admission, *c.semanticPreparedDelivery, result.Result, result.ReasonCode, time.Now().UTC())
		if err != nil {
			return c.semanticRouteAuthorityLossResult(err, "[system rejected] "+err.Error())
		}
		if c.semanticDelivery != nil {
			c.semanticDelivery.Scope = record.Scope
			c.semanticDelivery.SelectionID = record.SelectionID
			c.semanticDelivery.ChannelScope = record.ChannelScope
			c.semanticDelivery.DestinationID = record.DestinationID
		}
		if semanticCurrentChannelArtifactDelivery(selected) && c.currentChannelBytesStaged() {
			c.commitStagedCurrentChannelDelivery(selected)
		} else if c.stagedCurrentChannelNoted && !c.currentChannelPayloadHeld() {
			// This commit belongs to another delivery and replaced the chat
			// file. The earlier capability is no longer on the response.
			c.clearStagedCurrentChannelDelivery()
		}
		keepStagedReplacement = true
	} else if len(payloads) > 0 {
		if _, err := c.semanticSurface.coordinator.CompleteWithArtifactPayloads(admission, state, result.Result, result.ReasonCode, payloads, time.Now().UTC()); err != nil {
			return c.semanticRouteAuthorityLossResult(err, "[system rejected] "+err.Error())
		}
	} else if _, err := c.semanticSurface.coordinator.CompleteWithArtifacts(admission, state, result.Result, result.ReasonCode, artifacts, time.Now().UTC()); err != nil {
		return c.semanticRouteAuthorityLossResult(err, "[system rejected] "+err.Error())
	}
	if result.AwaitingReceipt {
		if err := c.retireSemanticToolSurface(functionName, selected.ID); err != nil {
			return "[system rejected] semantic_plan_retire_failed"
		}
		return pluginModelText(functionName, result.Result, result)
	}
	if !result.Succeeded || semanticSelectionFailed(result.Result) {
		delete(c.semanticSurface.pendingArtifacts, selected.ID)
		// Read-only dynamic bindings use the generic completion transaction,
		// unlike receipt-bound dynamic effects above. Once that terminal failure
		// is durable, a confirmed binding invalidation may publish one constrained
		// child revision. Do not apply this to builtin/channel failures: only a
		// selected dynamic binding can be refreshed without changing the need.
		if semanticSelectionIsDynamic(selected) && semanticReplanFailureEligible(result.ReasonCode) && c.replanAfterSemanticLifecycleFailure(result.ReasonCode) {
			return pluginModelText(functionName, result.Result, result)
		}
		return c.retireRejectedSemanticTool(functionName, selected.ID, result.Result, result.ReasonCode)
	}
	// CompleteWithArtifacts made the immutable route projection visible in the
	// same transaction as selection success. The callback-local list is now
	// merely transient bookkeeping and must not write a second store.
	delete(c.semanticSurface.pendingArtifacts, selected.ID)
	note, err := c.advanceSemanticToolSurface(selected.ID)
	if err != nil {
		return semanticAdvanceAfterSuccess(pluginModelText(functionName, result.Result, result), err)
	}
	return pluginModelText(functionName, result.Result, result) + note
}

// replanAfterSemanticLifecycleFailure advances only a binding-invalidated
// dynamic selection to one child revision. The child is built exclusively
// from trusted route input captured before the original plan was materialized;
// old grants, host calls and model arguments never enter the new surface.
//
// Unknown and awaiting-receipt outcomes are intentionally ineligible: their
// recovery path is receipt reconciliation, never a second dispatch.
func (c *sharedAgentLoopCallbacks) replanAfterSemanticLifecycleFailure(reasonCode string) bool {
	if c == nil || c.handler == nil || c.semanticSurface == nil || !semanticReplanFailureEligible(reasonCode) {
		return false
	}
	// A failure replan is planning, not dynamic dispatch: it must inherit the
	// same trusted routing facts as the parent turn. In particular the workflow
	// bit and policy owner decide whether a coding implementation child remains
	// delegate-only; the bare cancellation context drops both and the subset
	// validator then either fails closed or, worse, plans against the wrong owner.
	ctx, cancel := semanticRoutingContext(c.loopCtx)
	defer cancel()
	child, definitions, err := c.handler.replanSemanticCallSurfaceWithContext(ctx, c.semanticSurface, reasonCode)
	if err != nil {
		return false
	}
	c.semanticSurface = child
	c.setVisibleToolDefinitions(definitions)
	return true
}

// semanticModelParameterRejection appends recovery guidance to parameter
// refusals at the model-host protocol boundary. It deliberately leaves direct
// local adapter execution unchanged for operator diagnostics and tests; those
// calls do not carry a host call ID and are never replayed as model tool calls.
//
// A refusal that already localizes the failure (unknown field path, type
// mismatch, missing required key — all against the fully rendered schema, so
// no oracle) keeps its detail and only gains the guidance; withholding the
// path forced the model to guess which field offended and burned the turn's
// failure budget on blind retries (2026-08-27 birthday-deck turn: three
// rejections on a slide-level subtitle the model never suspected). Only the
// bare generic code — authorization-closure or internal failures — is
// replaced by the fixed text. Blindly replaying identical arguments stays
// bounded by the loop's same-tool failure counter.
func semanticModelParameterRejection(result string) string {
	return agentruntime.ParameterRejectionGuidance(result)
}

func (c *sharedAgentLoopCallbacks) semanticHostConnectionID() string {
	if c != nil && c.semanticSurface != nil {
		return strings.TrimSpace(c.semanticSurface.hostConnectionID)
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) bindSemanticFunctionName(functionName, argsJSON string) string {
	if c == nil || c.semanticSurface == nil {
		return strings.TrimSpace(functionName)
	}
	resolved := c.semanticSurface.resolveFunctionName(functionName)
	_ = argsJSON
	if resolved == strings.TrimSpace(functionName) {
		return resolved
	}
	return resolved
}

func semanticSelectionByID(plan tool.ToolPlan, selectionID string) (tool.PlannedSelection, bool) {
	return tool.PlanSelectionByID(plan, selectionID)
}

func (c *sharedAgentLoopCallbacks) executeSemanticToolWithCanonical(functionName string, grant tool.InvocationGrant, canonicalArgs tool.CanonicalRequest) (string, string, bool) {
	// The journal caller asks before Acquire. Execute still consumes the
	// grant before the adapter, so a pause that reaches this function must
	// not be recorded as a finished host call.
	invoke := func(active tool.InvocationGrant) (tool.SelectionExecutionResult, tool.PlannedSelection, error) {
		return c.semanticSurface.executor.Execute(active, semanticGrantValidateScope(c.semanticSurface.scope, active.Scope), c.semanticSurface.plan, c.semanticSurface.completed, func(selection tool.PlannedSelection) tool.SelectionExecutionResult {
			observed, _ := dispatchAdmittedJournalTool(nil, functionName, func() tool.SelectionExecutionResult {
				prev := c.boundHostRefusal
				c.boundHostRefusal = func(next tool.CanonicalRequest) (tool.SelectionExecutionResult, bool) {
					return c.refuseBoundHostBeforeStart(selection, next)
				}
				defer func() { c.boundHostRefusal = prev }()
				return c.runAdmittedHostTool(functionName, canonicalArgs, func(next tool.CanonicalRequest) tool.SelectionExecutionResult {
					return c.executeBoundSemanticSelectionCanonical(selection, next)
				})
			})
			return observed
		})
	}
	// The journal path renews before Acquire. A second renewal here would
	// consume a successor the host-call row does not name.
	execResult, selection, err := invoke(grant)
	if err != nil {
		text := c.semanticRouteAuthorityLossResult(err, "[system rejected] "+err.Error())
		return text, text, false
	}
	return c.journalPluginTexts(functionName, selection, execResult)
}

// journalPluginTexts splits one executed result. The first string is stored
// by the host-call journal. The second is what the model reads. A rewrite
// touches only the second string.
func (c *sharedAgentLoopCallbacks) journalPluginTexts(functionName string, selection tool.PlannedSelection, execResult tool.SelectionExecutionResult) (string, string, bool) {
	result := execResult.Result
	host := result
	paused := false
	switch {
	case execResult.Paused:
		paused = true
	case execResult.Unexecuted:
		host = semanticUnexecutedModelRejection(result)
	case tool.ArgumentRejectionWithoutEffect(execResult):
		// A string-coded refusal decided before any effect (the executor does
		// not promote those to Unexecuted) gets the same treatment as the
		// Unexecuted case: the grant stays live and the model reads that the
		// tool remains available. Retiring here would spend the one-shot grant
		// on a host-side gap the model can still recover from.
		host = semanticUnexecutedModelRejection(result)
	case execResult.AwaitingReceipt:
		// See executeSemanticTool. The canonical path retires the current
		// opaque function without projecting a successful plan dependency.
		if err := c.retireSemanticToolSurface(functionName, selection.ID); err != nil {
			host = "[system rejected] semantic_plan_retire_failed"
		}
	case !execResult.Succeeded || semanticSelectionFailed(result):
		delete(c.semanticSurface.pendingArtifacts, selection.ID)
		host = c.retireRejectedSemanticTool(functionName, selection.ID, result, execResult.ReasonCode)
	default:
		if err := c.registerSemanticArtifacts(selection.ID); err != nil {
			host = "[system rejected] artifact_route_state_record_failed"
			break
		}
		note, err := c.advanceSemanticToolSurface(selection.ID)
		if err != nil {
			host = semanticAdvanceAfterSuccess(withSemanticSelectionProvenance(result, selection), err)
			break
		}
		host = withSemanticSelectionProvenance(result, selection) + note
	}
	return host, pluginModelText(functionName, host, execResult), paused
}

func removeToolDefinitionByName(definitions []map[string]interface{}, functionName string) []map[string]interface{} {
	return agentruntime.FilterToolDefinitionsByName(definitions, functionName)
}

// finishCoordinatedDynamicDispatch closes a dynamic dispatch the coordinator
// already committed. A finished tools/call error lists the next installed
// call before the grant is retired, so a later call in this same response
// can correct the arguments. Success still advances. An awaiting or unknown
// effect stays retire-only: that call may still be in flight.
func (c *sharedAgentLoopCallbacks) finishCoordinatedDynamicDispatch(functionName string, selected tool.PlannedSelection, result tool.SelectionExecutionResult) string {
	if c == nil || c.semanticSurface == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	delete(c.semanticSurface.pendingArtifacts, selected.ID)
	// The dynamic coordinator already digested result.Result into the
	// receipt. visible is only the model copy.
	visible := pluginModelText(functionName, result.Result, result)
	if c.replanAfterSemanticLifecycleFailure(result.ReasonCode) {
		return visible
	}
	if result.Succeeded && !result.AwaitingReceipt && !result.Unknown {
		// A synchronous MCP or Skill observation is already succeeded.
		// Advance the local closure so a dependant can run. Retire-only
		// would leave the DAG waiting for a receipt that was just settled.
		note, err := c.advanceSemanticToolSurface(selected.ID)
		if err != nil {
			return semanticAdvanceAfterSuccess(visible, err)
		}
		return visible + note
	}
	if settledInstalledMCPToolRejection(result) {
		text := c.retireRejectedSemanticTool(functionName, selected.ID, result.Result, result.ReasonCode)
		if _, live := c.semanticSurface.grants[strings.TrimSpace(functionName)]; live {
			text = installedMCPRejectedCallStillListed(text)
		}
		return text
	}
	if err := c.retireSemanticToolSurface(functionName, selected.ID); err != nil {
		return "[system rejected] semantic_plan_retire_failed"
	}
	return visible
}

// settledInstalledMCPToolRejection reports a tools/call the server finished
// by refusing it. The attempt is spent. The effect did not stay in flight.
func settledInstalledMCPToolRejection(result tool.SelectionExecutionResult) bool {
	if result.Succeeded || result.AwaitingReceipt || result.Unknown {
		return false
	}
	reason := strings.TrimSpace(result.ReasonCode)
	return reason == "mcp_tool_error" || reason == "plugin_tool_error"
}

func installedMCPRejectedCallStillListed(result string) string {
	const note = " The server rejected this call. This tool is still listed: call it again with corrected arguments."
	if strings.Contains(result, note) {
		return result
	}
	return result + note
}

// retireRejectedSemanticTool closes a terminal model invocation without
// projecting plan success. It serves adapter-failure paths only: the grant
// was admitted and the adapter ran, so the attempt had observable I/O and
// must own exactly one durable execution record. Pre-execution validation
// refusals never reach here — they leave the grant live for a corrected
// retry (see executeCoordinatedSemanticToolCall). The retired lookup remains
// solely for durable same-host-call replay.
func (c *sharedAgentLoopCallbacks) retireRejectedSemanticTool(functionName, selectionID, result, reasonCode string) string {
	if c == nil || c.semanticSurface == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	// A settled file write or remote command spent its node. List the next
	// call before the refresh below, so the following request still has it.
	// An unsettled attempt must not grow the plan: the command may still be
	// running. Binding recovery and cancellation are not a finished command.
	// noteSpentRemoteCommand must not list again. Refresh marks the new
	// node issued, and a second ensure would append another call that no
	// grant has been given yet.
	if repeatSelectionSpent(c.semanticSurface, selectionID) && tool.SettledIterativeListingAllowed(tool.SelectionExecutionResult{ReasonCode: reasonCode}) {
		c.ensureNextContinuableWork(selectionID)
	}
	if err := c.retireSemanticToolSurface(functionName, selectionID); err != nil {
		return "[system rejected] semantic_plan_retire_failed"
	}
	return c.noteSpentRemoteCommand(selectionID, result)
}

// noteSpentRemoteCommand keeps a settled remote failure from narrating a
// turn limit. The next command was listed once, before refresh. This
// function does not append another node: after refresh that node is
// issued, and appending here would queue a second unissued command.
// An unsettled attempt stays silent so the same command is not run twice.
func (c *sharedAgentLoopCallbacks) noteSpentRemoteCommand(selectionID, result string) string {
	if c == nil || c.semanticSurface == nil || strings.Contains(result, tool.RepeatWaveListedMarker) {
		return result
	}
	selection, ok := semanticSelectionByID(c.semanticSurface.plan, selectionID)
	if !ok || selection.FitProof.MatchedCapability != tool.CapabilityShellExecuteRemoteHost {
		return result
	}
	if !repeatSelectionSpent(c.semanticSurface, selectionID) {
		return result
	}
	// The next command is a plan node. A prose promise here is what the model
	// repeated as "稍后自动继续" after the host then refused the call.
	note := semanticSpentBudgetNote(c.semanticSurface, selectionID)
	if note == "" {
		return result
	}
	return result + note
}

// retireSemanticToolSurface removes one consumed adapter from the transient
// host list, durably retires its materialization, then replaces the entire
// model-visible list from the remaining active grants. The last step prevents
// branch-local append/remove code from accidentally retaining a stale opaque
// function or omitting another still-ready selection.
func (c *sharedAgentLoopCallbacks) retireSemanticToolSurface(functionName, selectionID string) error {
	if c == nil || c.semanticSurface == nil {
		return fmt.Errorf("semantic tool surface is unavailable")
	}
	// Hide immediately even if the durable write fails. The grant has already
	// been consumed, so re-exposure would create a stale retry authority.
	// A retired attempt spends one session invocation, including failures and
	// awaiting-receipt calls. Success is counted on advance instead.
	if c.loopCtx != nil {
		if selection, ok := semanticSelectionByID(c.semanticSurface.plan, selectionID); ok {
			c.loopCtx.noteSemanticResidueUse(selection.FitProof.MatchedCapability)
		}
	}
	c.tools = removeToolDefinitionByName(c.tools, functionName)
	_, err := retireSemanticCallSurfaceSelection(c.semanticSurface, selectionID)
	// Record the name even when refresh fails. The grant may already have
	// left the live map, and the sidecar must not run it in this request.
	c.noteManagedInstalledMCPSpent(functionName)
	if err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		log.Printf("[semantic-routing] retire selection %q failed: %v", selectionID, err)
		return err
	}
	return c.syncSemanticToolSurface()
}

// advanceSemanticToolSurface commits trusted selection completion and derives
// the next complete exposure closure. It intentionally does not union a
// branch-local set of newly rendered tools with the old callback list.
// It returns the note, if any, that the caller must append to the result of
// the call it just completed. Returning it rather than exposing a separate
// lookup keeps a future execution path from silently omitting it.
func (c *sharedAgentLoopCallbacks) advanceSemanticToolSurface(selectionID string) (string, error) {
	if c == nil || c.semanticSurface == nil {
		return "", fmt.Errorf("semantic tool surface is unavailable")
	}
	// A schedule list is an observation. When the utterance still owes a
	// change, the host that saw the list mints one write. That follow-up
	// is not a published budget.
	c.ensureScheduleObservationFollowUp(selectionID)
	// A successful file edit leaves the next write on the following request.
	// A settled remote command or installed MCP call leaves the next call the
	// same way. Waiting for the model to call a name that has already left
	// the surface is the usage-limit denial: the tool vanished, the model
	// called it, and the reply said this turn was finished.
	c.ensureNextContinuableWork(selectionID)
	var err error
	if c.semanticHoldDependantIssue {
		// Hold only the host-owned generate unlock. Same-family repeats
		// (second web_search / next edit) must still issue in this batch.
		err = completeSemanticCallSurfaceSelection(c.semanticSurface, selectionID)
		if err == nil {
			_, err = refreshSemanticCallSurfaceSkipping(c.semanticSurface, hostOwnedGenerateSelection)
			if semanticHasUnissuedReadyGenerate(c.semanticSurface) {
				c.semanticNeedDependantIssue = true
			}
		}
	} else {
		_, err = advanceSemanticCallSurface(c.semanticSurface, selectionID)
	}
	// A sibling reissued under the same name clears the mark. A retirement
	// that leaves the name off the managed surface keeps the sidecar from
	// running a second tools/call in this request.
	c.noteManagedInstalledMCPSpent(c.renderedNameForSelection(selectionID))
	if err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		log.Printf("[semantic] plan advance failed selection=%q err=%v", selectionID, err)
		return "", err
	}
	if err := c.syncSemanticToolSurface(); err != nil {
		log.Printf("[semantic] plan surface sync failed selection=%q err=%v", selectionID, err)
		return "", err
	}
	if selection, ok := semanticSelectionByID(c.semanticSurface.plan, selectionID); ok && c.loopCtx != nil {
		c.loopCtx.noteSemanticResidueUse(selection.FitProof.MatchedCapability)
	}
	return semanticSpentBudgetNote(c.semanticSurface, selectionID), nil
}

// ensureScheduleObservationFollowUp appends one schedule.administer.local
// sibling after a successful list, and only when the utterance still asks
// for a change. The sibling is minted here, by the host that saw the list,
// not by a published invocation budget. A mutation, a list-only utterance,
// and a family that already has an unissued sibling do not grow. An
// advance of any other capability leaves the list flag untouched.
func (c *sharedAgentLoopCallbacks) ensureScheduleObservationFollowUp(selectionID string) {
	if c == nil || c.semanticSurface == nil {
		return
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, selectionID)
	if !found || selection.FitProof.MatchedCapability != tool.CapabilityScheduleAdministerLocal {
		return
	}
	listed := c.scheduleAdministerListed
	c.scheduleAdministerListed = false
	if !listed || !scheduleUtteranceObligesMutation(c.userText) {
		return
	}
	if familyHasUnissuedSibling(c.semanticSurface, selection, selectionID) {
		return
	}
	updated, err := c.storeNextRepeatSibling(selectionID, true)
	if err != nil {
		log.Printf("[semantic] schedule observation follow-up was not listed: %v", err)
		return
	}
	c.semanticSurface.plan = updated
}

// ensureNextContinuableWork lists the next call of a task-owned work tool
// after the one that just settled. A call count is not a quota. One-shot
// sends, companion floors, and unsettled attempts are not listed here.
func (c *sharedAgentLoopCallbacks) ensureNextContinuableWork(selectionID string) {
	c.ensureNextIterativeSibling(selectionID, obligationContinuableWork, "work call")
}

// ensureNextObligationFileWrite appends one fs.write.local sibling when the
// call that just succeeded spent the published wave. The following refresh
// lists it. A baseline or archetype companion stays at the wave it was given.
// An unissued sibling already in the plan is left to that refresh.

func obligationContinuableWork(plan tool.ToolPlan, selection tool.PlannedSelection) bool {
	return obligationIterativeFamily(plan, selection, tool.IterativeRepeatCapability(selection))
}

func (c *sharedAgentLoopCallbacks) ensureNextObligationFileWrite(selectionID string) {
	c.ensureNextIterativeSibling(selectionID, obligationLocalFileWrite, "file write")
}

// ensureNextIterativeRemoteCommand appends one shell.execute.remote_host
// sibling when the call that just settled spent the published wave. The
// following refresh lists it. Stopping after one extra call and reporting a
// turn usage limit is what ended the unfinished file-cn install.
func (c *sharedAgentLoopCallbacks) ensureNextIterativeRemoteCommand(selectionID string) {
	c.ensureNextIterativeSibling(selectionID, obligationRemoteCommand, "remote command")
}

// ensureNextIterativeInstalledMCP appends one sibling of the same installed
// MCP tool when the call that just settled spent the published wave. The
// token changes; the previous grant is not re-armed. A record edit needs the
// next call — query, change, check, retry — still on this turn.
func (c *sharedAgentLoopCallbacks) ensureNextIterativeInstalledMCP(selectionID string) {
	c.ensureNextIterativeSibling(selectionID, obligationInstalledMCP, "installed MCP")
}

func (c *sharedAgentLoopCallbacks) ensureNextIterativeSibling(selectionID string, owns func(tool.ToolPlan, tool.PlannedSelection) bool, kind string) {
	if c == nil || c.semanticSurface == nil || owns == nil {
		return
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, selectionID)
	if !found || !owns(c.semanticSurface.plan, selection) {
		return
	}
	if familyHasUnissuedSibling(c.semanticSurface, selection, selectionID) {
		return
	}
	updated, err := c.storeNextRepeatSibling(selectionID, false)
	if err != nil {
		log.Printf("[semantic] next %s was not listed: %v", kind, err)
		return
	}
	c.semanticSurface.plan = updated
}

func obligationLocalFileWrite(plan tool.ToolPlan, selection tool.PlannedSelection) bool {
	return obligationIterativeFamily(plan, selection, tool.IterativeLocalFileWrite(selection))
}

func obligationRemoteCommand(plan tool.ToolPlan, selection tool.PlannedSelection) bool {
	return obligationIterativeFamily(plan, selection, tool.IterativeRemoteCommand(selection))
}

func obligationInstalledMCP(plan tool.ToolPlan, selection tool.PlannedSelection) bool {
	return obligationIterativeFamily(plan, selection, tool.IterativeInstalledMCP(selection))
}

// obligationIterativeFamily is true when selection is the iterative capability
// and the family still contains the task's own need. A family made only of
// baseline or archetype companions keeps the wave it was given.
func obligationIterativeFamily(plan tool.ToolPlan, selection tool.PlannedSelection, iterative bool) bool {
	if !iterative {
		return false
	}
	family := tool.SelectionRepeatFamily(selection)
	if family == "" {
		return false
	}
	for _, other := range plan.Selections {
		if !tool.SelectionInRepeatFamily(other, family) {
			continue
		}
		if !companionPlannedSelection(other) {
			return true
		}
	}
	return false
}

func companionPlannedSelection(selection tool.PlannedSelection) bool {
	return tool.RepeatSelectionIsCompanion(selection)
}

func familyHasUnissuedSibling(surface *semanticCallSurface, prototype tool.PlannedSelection, exceptID string) bool {
	if surface == nil {
		return false
	}
	return tool.RepeatFamilyHasUnissuedSibling(surface.plan, prototype, exceptID, func(id string) bool {
		return selectionIssuedOrSpent(surface, id)
	})
}

func hostOwnedGenerateSelection(selection tool.PlannedSelection) bool {
	return tool.DocumentGenerateSelection(selection)
}

func semanticHasUnissuedReadyGenerate(surface *semanticCallSurface) bool {
	if surface == nil {
		return false
	}
	return tool.HasUnissuedReadyDocumentGenerate(surface.plan, surface.completed, surface.materialized)
}

func (c *sharedAgentLoopCallbacks) releaseSemanticDependantIssue() {
	if c == nil {
		return
	}
	// A complete tool batch may already have advanced the in-memory semantic
	// plan before its paired history reaches durable storage.  Final-response
	// projection is deliberately allowed to retry a previously failed release,
	// but it must never turn an outstanding pre-tool checkpoint into a new
	// authority boundary.  In particular, attachment flushing can run on
	// terminal/error paths, so keep the dependant held until the batch is
	// committed (or an interactive pause has atomically paired it).
	if c.hasPendingToolBatch || c.semanticDurabilityBlocked {
		return
	}
	c.semanticHoldDependantIssue = false
	if c.semanticSurface == nil || !c.semanticNeedDependantIssue {
		return
	}
	if _, err := refreshSemanticCallSurface(c.semanticSurface); err != nil {
		log.Printf("[semantic] delayed dependant issue failed: %v", err)
		return
	}
	if semanticHasUnissuedReadyGenerate(c.semanticSurface) {
		log.Printf("[semantic] delayed generate still unissued after refresh")
		return
	}
	c.semanticNeedDependantIssue = false
	if err := c.syncSemanticToolSurface(); err != nil {
		log.Printf("[semantic] delayed dependant sync failed: %v", err)
	}
}

func semanticRetiredGeneratePDF(surface *semanticCallSurface) bool {
	if surface == nil {
		return false
	}
	return tool.HasRetiredGrantByAdapter(surface.retiredGrants, "generate_pdf") ||
		tool.HasRetiredGrantByAdapter(surface.retiredGrants, "host_document_generate_file")
}

// semanticAdvanceAfterSuccess keeps a trusted adapter result when the next
// exposure closure cannot be derived. Replacing success with a generic reject
// made the model treat a published PDF as unauthorized and retry the spent
// grant. The host still logs the real advance error for operators.
func semanticAdvanceAfterSuccess(result string, err error) string {
	if err != nil {
		log.Printf("[semantic] keep successful result after plan advance failure err=%v", err)
	}
	return agentruntime.AdvanceAfterSuccess(result)
}

func (c *sharedAgentLoopCallbacks) syncSemanticToolSurface() error {
	if c == nil || c.semanticSurface == nil {
		return fmt.Errorf("semantic tool surface is unavailable")
	}
	definitions, err := visibleSemanticCallSurfaceDefinitions(c.semanticSurface)
	if err != nil {
		c.noteSemanticRouteAuthorityLoss(err)
		return err
	}
	c.setVisibleToolDefinitions(definitions)
	// The next request reads this prompt. A successor that just became listed
	// must not keep the "do not call" line written while it was held.
	c.projectSemanticDirectoryPrompt()
	return nil
}

func semanticSelectionFailed(result string) bool {
	return agentruntime.SelectionFailed(result)
}

// semanticUnexecutedRejection marks a refusal that returned before the adapter
// ran. Recording that call as a failed execution would freeze the selection:
// settlement will not overwrite a failed record, so the turn stays incomplete
// after the work is produced another way. The marker keeps the original
// reason and is what the coordinated caller retracts instead of completing.
func semanticUnexecutedRejection(err error) string {
	text := "arguments_rejected"
	if err != nil {
		text = strings.TrimSpace(err.Error())
	}
	text = strings.TrimSpace(strings.TrimPrefix(text, "[system rejected]"))
	if text == "" {
		text = "arguments_rejected"
	}
	// The refusal code has to be the first token. A detail that merely
	// mentions arguments_rejected must not hide a code the retract path
	// would otherwise fail to recognize, or the admission is stored as failed.
	wrapped := "[system rejected] " + text
	if !tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: wrapped}) {
		wrapped = "[system rejected] arguments_rejected: " + text
	}
	return wrapped
}

// semanticEffectNotStarted marks a handler error decided before any effect.
// The adapter retracts it, so a later real effect can still close the
// selection. A write, command, fetch, build, or push that already started is
// not this type, and a shell guard is not either: that denial stays recorded
// so the forbidden command is not offered again as a fresh call.
type semanticEffectNotStarted struct{ error }

func (e semanticEffectNotStarted) Unwrap() error { return e.error }

func effectNotStarted(err error) error {
	if err == nil {
		return nil
	}
	return semanticEffectNotStarted{err}
}

// semanticHandlerRejection turns a handler error into the model-facing text.
// A not-started error retracts. Anything else keeps the recorded-outcome
// wording, including a guard line that already carries the rejection prefix.
func semanticHandlerRejection(err error) string {
	if err == nil {
		return semanticUnexecutedRejection(nil)
	}
	var idle semanticEffectNotStarted
	var office semanticOfficeWriteBeforeEffect
	var file semanticFileWriteBeforeEffect
	if errors.As(err, &idle) || errors.As(err, &office) || errors.As(err, &file) {
		return semanticUnexecutedRejection(err)
	}
	return withSystemRejectedPrefix(err.Error())
}

// semanticUnexecutedModelRejection is the model-facing form of a refusal that
// was retracted. The grant is live again. Without that sentence the model
// treats the rejection as a spent tool and leaves the need open.
func semanticUnexecutedModelRejection(result string) string {
	result = strings.TrimSpace(result)
	// Match the guidance itself. A detail that only says "refused before
	// execution" (a path, a jail message) must not hide the fact that the
	// tool can be called again.
	const available = "so the tool remains available"
	if !strings.Contains(result, available) {
		if !strings.HasSuffix(result, ".") {
			result += "."
		}
		result += " The call was refused before execution, so the tool remains available."
	}
	return semanticModelParameterRejection(result)
}

// semanticSelectionOutcomeUnknown recognises the marker a trusted host adapter
// emits when its effect may or may not have landed: an SSH session that
// vanished after the command was written, a browser or desktop host that
// vanished, a delegate whose child receipt never arrived, a push whose remote
// could not be read back. A wait timeout is not in this set: the session is
// still bound, and the next command in the same turn must stay available.
//
// This is deliberately not a failure. A failure says the effect did not happen
// and may be retried; an unknown says nobody can tell, so the plan must record
// PlanExecutionUnknown and consume the grant rather than invite a retry that
// could commit the same effect twice.
func semanticSelectionOutcomeUnknown(result string) bool {
	return agentruntime.SelectionOutcomeUnknown(result)
}

// semanticGrantRejectMessage keeps the machine-readable grant code so tests and
// telemetry still match, but tells the model to answer instead of asking the
// user to re-authorize tools that this turn cannot run.
func semanticGrantRejectMessage(code string) string {
	return agentruntime.GrantRejectMessage(code)
}

// invocationGrantExpired reports the wall-clock failure exactly. A longer code
// such as invocation_grant_not_expired must not take the renewal path.
func invocationGrantExpired(err error) bool {
	return err != nil && err.Error() == "invocation_grant_expired"
}

// semanticGrantWindowPassed reports that the wall clock is at or past the
// signed expiry. A zero expiry stays on the admission path.
func semanticGrantWindowPassed(expiresAt time.Time) bool {
	expiresAt = expiresAt.UTC()
	return !expiresAt.IsZero() && !time.Now().UTC().Before(expiresAt)
}

// semanticGrantValidateScope is the scope a signed grant is checked against.
// Compatibility already binds the turn. The signed scope is then used so a
// route snapshot filled in at renewal still matches the signature. Two
// different turns keep the host scope and fail that check.
func semanticGrantValidateScope(host, signed tool.InvocationScope) tool.InvocationScope {
	if tool.InvocationScopesCompatible(host, signed) {
		return signed
	}
	return host
}

// renewExpiredGrantIfClock renews a live grant once its signed window has
// passed, before a host-call journal is bound to the fingerprint. A grant
// still inside its window is returned unchanged. Any other validation
// failure is left for admission.
func (c *sharedAgentLoopCallbacks) renewExpiredGrantIfClock(functionName string, grant tool.InvocationGrant) (tool.InvocationGrant, error) {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.issuer == nil || !semanticGrantWindowPassed(grant.ExpiresAt) {
		return grant, nil
	}
	_, err := c.semanticSurface.issuer.ValidateWithCanonicalScope(grant, semanticGrantValidateScope(c.semanticSurface.scope, grant.Scope), c.semanticSurface.plan, c.semanticSurface.completed)
	if err == nil || !invocationGrantExpired(err) {
		return grant, nil
	}
	renewed, renewErr := c.renewExpiredLiveGrant(functionName, grant)
	if renewErr != nil {
		log.Printf("[semantic-routing] expired grant for tool %s selection %s stayed expired: %v", functionName, grant.SelectionID, renewErr)
		return tool.InvocationGrant{}, err
	}
	return renewed, nil
}

// renewExpiredLiveGrant mints a successor for the live map's current unconsumed
// grant after its signed window has passed, then continues this same call.
// A retired, consumed, revoked, completed, or cancelled turn is left unchanged.
// One attempt: the caller does not loop.
func (c *sharedAgentLoopCallbacks) renewExpiredLiveGrant(functionName string, previous tool.InvocationGrant) (tool.InvocationGrant, error) {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.issuer == nil {
		return tool.InvocationGrant{}, fmt.Errorf("invocation_grant_expired")
	}
	if c.loopCtx != nil && c.loopCtx.IsCancelled() {
		return tool.InvocationGrant{}, fmt.Errorf("invocation_grant_expired")
	}
	surface := c.semanticSurface
	live, ok := surface.grants[functionName]
	if !ok || live.Nonce != previous.Nonce || live.Token != previous.Token {
		return tool.InvocationGrant{}, fmt.Errorf("invocation_grant_not_live")
	}
	if surface.completed[previous.SelectionID] {
		return tool.InvocationGrant{}, fmt.Errorf("invocation_grant_replayed")
	}
	now := time.Now().UTC()
	var successor tool.InvocationGrant
	var err error
	if surface.coordinator != nil {
		successor, err = surface.coordinator.CommitExpiredRenewal(surface.issuer, surface.scope, previous, semanticInvocationGrantTTL, now, surface.completed)
	} else {
		successor, err = surface.issuer.RenewExpired(previous, surface.scope, surface.plan, semanticInvocationGrantTTL, now, surface.completed)
		if err == nil && surface.routeState != nil {
			if _, retireErr := surface.routeState.RetireMaterialization(surface.scope, surface.plan.ID, previous.Token, now); retireErr != nil {
				log.Printf("[semantic-routing] retire expired materialization for %s selection %s: %v", functionName, previous.SelectionID, retireErr)
			}
			if _, recordErr := surface.routeState.RecordMaterialization(surface.scope, surface.plan.ID, tool.RouteMaterialization{
				FunctionName: successor.Token, Grant: successor, State: tool.RouteMaterializationExposed,
			}, now); recordErr != nil {
				log.Printf("[semantic-routing] record renewed materialization for %s selection %s: %v", functionName, previous.SelectionID, recordErr)
			}
		}
	}
	if err != nil {
		return tool.InvocationGrant{}, err
	}
	if !tool.InvocationScopesCompatible(surface.scope, successor.Scope) {
		return tool.InvocationGrant{}, fmt.Errorf("invocation_grant_scope_mismatch")
	}
	if err := tool.InstallRenewedGrant(surface.grants, functionName, previous, successor); err != nil {
		return tool.InvocationGrant{}, err
	}
	if _, err := surface.issuer.ValidateWithCanonicalScope(successor, successor.Scope, surface.plan, surface.completed); err != nil {
		return tool.InvocationGrant{}, err
	}
	// Stable names (bash, read_file, write_file, build_verify) keep the same
	// model function. Re-rendering the catalog would only repeat the list
	// the current request already holds. A token-named tool changes key.
	if tool.RenderedSemanticFunctionName(successor.AdapterName, successor.Token) != functionName {
		if syncErr := c.syncSemanticToolSurface(); syncErr != nil {
			log.Printf("[semantic-routing] sync after grant renewal for %s selection %s: %v", functionName, previous.SelectionID, syncErr)
		}
	}
	log.Printf("[semantic-routing] renewed unconsumed grant for tool %s selection %s", functionName, previous.SelectionID)
	return successor, nil
}

// semanticSelectionRequiresReceipt is derived from the immutable planned
// effect class, not a provider/tool name. An adapter that cannot supply the
// appropriate trusted receipt boundary is not executable for such a selection.
func semanticSelectionRequiresReceipt(selection tool.PlannedSelection) bool {
	return tool.SelectionRequiresReceipt(selection)
}

// semanticBuiltinLocalMutationSelection identifies a host-owned builtin
// provider whose declared effects are local mutations with no external effect.
// The mutation is performed by the same host process that observes the
// outcome, so the legacy handler result classified by semanticSelectionFailed
// is the authoritative local completion receipt: a rejected/error projection
// is a failure, anything else is a committed local mutation. This boundary is
// deliberately unavailable to external effects, whose transport outcome the
// host cannot authoritatively observe from a synchronous text return.
func semanticBuiltinLocalMutationSelection(selection tool.PlannedSelection) bool {
	return tool.HostLocalMutationSelection(selection, "builtin")
}

// semanticHostObservedExternalSelection identifies a host-owned trusted adapter
// whose external effect this same process observes before it returns: the SSH,
// browser, or desktop session it waits on, or the git ref it reads back after a
// commit or push. The handler result is therefore the observation receipt, in
// the same sense that a builtin local mutation's result is one.
//
// This is deliberately an allow-list of adapters rather than a test on the
// effect class. "External effect" alone says nothing about whether anyone
// watched the outcome, so a selection that merely declares it must keep failing
// closed; only these four carry a host that did the watching.
//
// Unlike a channel send, none of these hand work to a transport whose outcome
// arrives later, so they must not enter the delivery coordinator. Schedule
// dispatch and message.send.im stay on that path.
func semanticHostObservedExternalSelection(selection tool.PlannedSelection) bool {
	return tool.HostObservedExternalSelection(selection, "builtin",
		semanticTrustedSSHAdapter, semanticTrustedBrowserAdapter,
		semanticTrustedComputerUseAdapter, semanticTrustedRepoMutateAdapter)
}

// semanticReceiptBoundaryMissing reports an external or sensitive selection
// whose outcome nobody observes. Mailbox send has its own receipt: the
// confirmation is not completion, and Approve settles the SMTP result.
// semanticReceiptIntakeRejection refuses an unexecutable external selection
// before PlanExecutor admits the grant. The inner gate remains for callers
// that invoke the adapter directly.
//
// A dynamic MCP or Skill selection is not missing that boundary. Its receipt
// is the dynamic effect coordinator inside executeSemanticDynamicProvider.
// An installed MCP write is not a chat confirmation.
// Applying the legacy host allow-list here rejected the call before either
// could run, so an installed external-effect tool never executed.
func (c *sharedAgentLoopCallbacks) semanticReceiptIntakeRejection(functionName string) string {
	if c == nil || c.semanticSurface == nil {
		return ""
	}
	grant, ok := c.semanticSurface.grants[functionName]
	if !ok {
		return ""
	}
	selection, found := semanticSelectionByID(c.semanticSurface.plan, grant.SelectionID)
	if !found || !semanticReceiptBoundaryMissing(selection) || tool.SelectionIsDynamic(selection) {
		return ""
	}
	return "[system rejected] external_effect_receipt_boundary_missing"
}

func semanticReceiptBoundaryMissing(selection tool.PlannedSelection) bool {
	return semanticSelectionRequiresReceipt(selection) &&
		!semanticCurrentChannelArtifactDelivery(selection) &&
		!semanticScheduleChannelDispatch(selection) &&
		!semanticSpecifiedTargetArtifactDelivery(selection) &&
		!semanticBuiltinLocalMutationSelection(selection) &&
		!semanticHostObservedExternalSelection(selection) &&
		!semanticMailboxSendReceiptSelection(selection) &&
		!semanticMailboxDeleteReceiptSelection(selection)
}

// semanticSelectionAwaitsReceipt identifies a local, host-owned receipt-aware
// adapter that has prepared an operation but whose trusted transport outcome
// is still pending. It keeps the generic PlanExecutor state machine
// independent of IM text, while ensuring that a prepared external hand-off can
// never be mistaken for a successful selection merely because the adapter
// returned a friendly status string.
func semanticSelectionAwaitsReceipt(selection tool.PlannedSelection) bool {
	return semanticSelectionRequiresReceipt(selection) && (semanticCurrentChannelArtifactDelivery(selection) || semanticScheduleChannelDispatch(selection))
}

// executeBoundSemanticSelection is the one host projection from an immutable
// adapter outcome to PlanExecutor state. Dynamic providers already return a
// structured, receipt-aware result from their common catalog: reducing that to
// text here would incorrectly mark awaiting/unknown effects as selection
// success. Builtin/channel adapters retain the legacy text projection until
// their own execution families move to the same typed boundary.
func (c *sharedAgentLoopCallbacks) executeBoundSemanticSelection(selection tool.PlannedSelection, argsJSON string) tool.SelectionExecutionResult {
	if c == nil || c.semanticSurface == nil {
		return tool.SelectionExecutionResult{Result: "[system rejected] semantic tool surface is unavailable", ReasonCode: "semantic_surface_unavailable"}
	}
	canonicalArgs, err := c.semanticCanonicalArguments(selection, argsJSON)
	if err != nil {
		return tool.SelectionExecutionResult{Result: "[system rejected] " + err.Error(), ReasonCode: err.Error()}
	}
	return c.executeBoundSemanticSelectionCanonical(selection, canonicalArgs)
}

func (c *sharedAgentLoopCallbacks) executeBoundSemanticSelectionCanonical(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) tool.SelectionExecutionResult {
	return c.executeBoundSemanticSelectionCanonicalWithContext(context.Background(), selection, canonicalArgs, false)
}

// executeBoundSemanticSelectionCanonicalWithContext carries the already
// admitted host call only across the trusted dynamic execution boundary. It
// is never derived from a model argument or forwarded to a provider.
func (c *sharedAgentLoopCallbacks) executeBoundSemanticSelectionCanonicalWithContext(ctx context.Context, selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest, coordinated bool) tool.SelectionExecutionResult {
	if c == nil || c.semanticSurface == nil {
		return tool.SelectionExecutionResult{Result: "[system rejected] semantic tool surface is unavailable", ReasonCode: "semantic_surface_unavailable"}
	}
	if result, handled := c.executeSemanticDynamicProviderWithContext(ctx, selection, string(canonicalArgs.CanonicalJSON)); handled {
		c.recordCompletedSemanticLookupEvidence(selection, result)
		return result
	}
	// Mailbox send and configure return a typed result. A confirmation card
	// and a class error must not fall through to the plain-string success
	// projection.
	if semanticMailboxSendReceiptSelection(selection) {
		c.emitSemanticSelectionProgress(selection, string(canonicalArgs.CanonicalJSON))
		return c.executeTrustedMailboxSend(ctx, canonicalArgs)
	}
	if semanticMailboxDeleteReceiptSelection(selection) {
		c.emitSemanticSelectionProgress(selection, string(canonicalArgs.CanonicalJSON))
		return c.executeTrustedMailboxDelete(ctx, canonicalArgs)
	}
	if semanticMailboxConfigureSelection(selection) {
		c.emitSemanticSelectionProgress(selection, string(canonicalArgs.CanonicalJSON))
		return c.executeTrustedMailboxConfigure(ctx, canonicalArgs)
	}
	// An external/sensitive selection may never pass through the legacy text
	// dispatcher unless its provider family exposes a trusted receipt boundary.
	// Otherwise a friendly local return could be mistaken for delivery, write,
	// or publication success. Dynamic providers have already taken their typed
	// coordinator path above; current-channel delivery is the host-owned
	// receipt-aware channel adapter below; a builtin sensitive-only selection is
	// a host-local mutation whose host-owned handler outcome is the
	// authoritative local completion receipt; a host-observed external adapter
	// watched its own effect land before returning. Every other such selection
	// fails closed before its legacy handler can produce an untracked side
	// effect.
	if semanticReceiptBoundaryMissing(selection) {
		return tool.SelectionExecutionResult{Result: "[system rejected] external_effect_receipt_boundary_missing", ReasonCode: "external_effect_receipt_boundary_missing"}
	}
	// A legacy multiplexer reached through a managed grant is bounded by the
	// capability, not by the breadth of its own schema. This refuses before the
	// adapter runs, so an out-of-bound action never becomes an effect.
	if reason, refused := semanticManagedInvocationRefusal(selection, canonicalArgs); refused {
		// The multiplexer has not run. Recording the refusal as a failed
		// execution would burn the one-shot grant, so the model could not
		// call an allowed action and the need would stay incomplete.
		return tool.SelectionExecutionResult{Result: semanticManagedMISRefusalText(selection.AdapterName, reason), Succeeded: false, ReasonCode: reason, Unexecuted: true}
	}
	// Trusted adapters (web_search, web_fetch, clock, shell, …) never reach
	// the legacy executor that already publishes a tool card. Publish the
	// same card here, once, before the adapter runs. The legacy fallthrough
	// suppresses its own copy so generate_pdf is not announced twice.
	c.emitSemanticSelectionProgress(selection, string(canonicalArgs.CanonicalJSON))
	result := c.executeBoundSemanticAdapterCanonical(selection, canonicalArgs, coordinated)
	// A legacy-bound adapter already produced a structured executor outcome
	// inside executeToolWithoutSemanticSurface; the string-only boundary
	// drops it. When the projected text is still the executor's own return,
	// that outcome is the authority over prose classification: a failed
	// delegate whose child report reads like success must not complete the
	// mutation need, and a succeeded executor quoting failure wording must
	// not burn the grant as a failure. Post-processed text (artifact
	// materialization, delivery rewriting) keeps the text classifier because
	// the executor's bit no longer describes it.
	executorOutcome, executorText, outcomeCaptured := c.peekLegacyToolExecutionOutcome(selection.AdapterName)
	structured := outcomeCaptured && result == executorText
	if structured && executorOutcome == toolOutcomeFailed {
		return tool.SelectionExecutionResult{Result: result, Succeeded: false, ReasonCode: "selection_execution_failed"}
	}
	if !(structured && executorOutcome == toolOutcomeSucceeded) && semanticSelectionFailed(result) {
		return tool.SelectionExecutionResult{Result: result, Succeeded: false, ReasonCode: "selection_execution_failed"}
	}
	// Checked before the awaiting-receipt branch on purpose: an adapter that
	// reports an indeterminate outcome must not have that answer upgraded into
	// "a receipt is still coming", which would leave the plan waiting for
	// evidence no one is going to produce.
	if !(structured && executorOutcome == toolOutcomeSucceeded) && semanticSelectionOutcomeUnknown(result) {
		return tool.SelectionExecutionResult{Result: result, Succeeded: false, Unknown: true, ReasonCode: "selection_execution_unknown"}
	}
	if semanticSelectionAwaitsReceipt(selection) || semanticSpecifiedTargetAwaitsGateway(selection, c.effectivePlatform()) {
		return tool.SelectionExecutionResult{Result: result, AwaitingReceipt: true, ReasonCode: "selection_awaiting_receipt"}
	}
	completed := tool.SelectionExecutionResult{Result: result, Succeeded: true}
	c.recordCompletedSemanticLookupEvidence(selection, completed)
	return completed
}

func (c *sharedAgentLoopCallbacks) usesUnifiedDynamicEffectCoordinator(selection tool.PlannedSelection) bool {
	if c == nil || c.handler == nil || !semanticSelectionIsDynamic(selection) || !semanticDynamicSelectionRequiresReceipt(selection) {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(selection.Provider.Kind))
	if kind != "mcp" && kind != "skill" && kind != "plugin" {
		return false
	}
	coordinator, err := c.handler.semanticDynamicEffectCoordinator()
	if err != nil {
		return false
	}
	unified, ok := coordinator.(agentservice.UnifiedSemanticEffectCoordinator)
	return ok && unified.UsesSemanticExecutionCoordinator()
}

func semanticSelectionIsDynamic(selection tool.PlannedSelection) bool {
	return tool.SelectionIsDynamic(selection)
}

func (c *sharedAgentLoopCallbacks) executeBoundSemanticAdapter(selection tool.PlannedSelection, argsJSON string) string {
	if c == nil || c.semanticSurface == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	canonicalArgs, err := c.semanticCanonicalArguments(selection, argsJSON)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return c.executeBoundSemanticAdapterCanonical(selection, canonicalArgs, false)
}

func (c *sharedAgentLoopCallbacks) executeBoundSemanticAdapterCanonical(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest, coordinated bool) string {
	if c == nil || c.semanticSurface == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	// Dynamic providers are never sent through the legacy registry dispatcher:
	// that dispatcher resolves mutable names and would turn a semantic selection
	// back into a free gateway. The bound catalog revalidates the immutable
	// Skill/MCP identity immediately before transport.
	// Dynamic MCP/Skill execution is dispatched by
	// executeBoundSemanticSelectionCanonical so its structured unknown/receipt
	// state reaches PlanExecutor intact. Never re-enter the legacy text path.
	if kind := strings.ToLower(strings.TrimSpace(selection.Provider.Kind)); kind == "mcp" || kind == "skill" {
		return "[system rejected] dynamic_selection_dispatch_boundary_missing"
	}
	if semanticScheduleChannelDispatch(selection) {
		target := trustedLoopDeliveryTarget(c.loopCtx)
		if target == nil {
			return "[system rejected] trusted_delivery_target_missing"
		}
		if !strings.EqualFold(strings.TrimSpace(selection.Provider.ProviderID), strings.TrimSpace(target.ChannelScope)) {
			return "[system rejected] trusted_delivery_channel_mismatch"
		}
		record, err := c.semanticSurface.artifacts.prepareScheduleDispatchIntent(selection, target.ChannelScope, target.DestinationID)
		if err != nil {
			return "[system rejected] " + err.Error()
		}
		if c.handler != nil {
			if taskID := c.handler.takeAdministeredTaskID(); taskID != "" {
				principal := c.userID
				if c.semanticSurface != nil {
					principal = c.semanticSurface.scope.PrincipalID
				}
				if bindErr := c.handler.bindScheduleDispatch(taskID, target.ChannelScope, target.DestinationID, principal); bindErr != nil {
					return "[system rejected] " + bindErr.Error()
				}
			}
		}
		c.semanticDelivery = &semanticDeliveryProjection{Scope: record.Scope, SelectionID: record.SelectionID, Kind: "document", Store: c.semanticSurface.artifacts.store, Executor: c.semanticSurface.executor, Coordinator: c.semanticSurface.coordinator, ChannelScope: record.ChannelScope, DestinationID: record.DestinationID}
		if c.semanticSurface.coordinator != nil {
			c.semanticPreparedDelivery = &tool.DeliveryRecord{Scope: c.semanticSurface.scope, SelectionID: selection.ID, ArtifactID: record.ArtifactID, ArtifactSourceScope: record.ArtifactSourceScope, ChannelScope: target.ChannelScope, DestinationID: target.DestinationID, State: tool.DeliveryPrepared}
		}
		return "Scheduled channel dispatch prepared (delivery record " + record.SelectionID + "). This is not a send."
	}
	if semanticMessageSendIM(selection) {
		target := trustedLoopDeliveryTarget(c.loopCtx)
		if target == nil {
			return "[system rejected] trusted_delivery_target_missing"
		}
		if !strings.EqualFold(strings.TrimSpace(selection.Provider.ProviderID), strings.TrimSpace(target.ChannelScope)) {
			return "[system rejected] trusted_delivery_channel_mismatch"
		}
		var args map[string]interface{}
		if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
			return "[system rejected] canonical_message_send_arguments_invalid"
		}
		text, err := semanticTrustedMessageSendArgsAllowed(args)
		if err != nil {
			return semanticUnexecutedRejection(err)
		}
		record, err := c.semanticSurface.artifacts.prepareTrustedMessageSend(selection, target.ChannelScope, target.DestinationID, text)
		if err != nil {
			return "[system rejected] " + err.Error()
		}
		c.semanticDelivery = &semanticDeliveryProjection{Scope: record.Scope, SelectionID: record.SelectionID, Kind: "document", Store: c.semanticSurface.artifacts.store, Executor: c.semanticSurface.executor, Coordinator: c.semanticSurface.coordinator, ChannelScope: record.ChannelScope, DestinationID: record.DestinationID}
		if c.semanticSurface.coordinator != nil {
			c.semanticPreparedDelivery = &tool.DeliveryRecord{Scope: c.semanticSurface.scope, SelectionID: selection.ID, ArtifactID: record.ArtifactID, ArtifactSourceScope: record.ArtifactSourceScope, ChannelScope: target.ChannelScope, DestinationID: target.DestinationID, State: tool.DeliveryPrepared}
		}
		return "IM message prepared for the trusted destination (delivery record " + record.SelectionID + "). This is not a send."
	}
	if semanticCurrentChannelArtifactDelivery(selection) || semanticSpecifiedTargetArtifactDelivery(selection) {
		target := trustedLoopDeliveryTarget(c.loopCtx)
		if target == nil {
			return "[system rejected] trusted_delivery_target_missing"
		}
		if !strings.EqualFold(strings.TrimSpace(selection.Provider.ProviderID), strings.TrimSpace(target.ChannelScope)) {
			return "[system rejected] trusted_delivery_channel_mismatch"
		}
		artifact, record, err := c.semanticSurface.artifacts.prepareCurrentChannelDelivery(selection, target.ChannelScope, target.DestinationID, firstRequiredArtifactContract(selection.Consumes))
		if err != nil {
			return "[system rejected] " + err.Error()
		}
		// Accept the kind before any desktop send. An unsupported kind must
		// not already have left through imFileSender, and a failed send must
		// not leave the bytes attached to this reply.
		var attachKind func()
		switch strings.ToLower(strings.TrimSpace(artifact.Ref.Kind)) {
		case "image":
			attachKind = func() {
				c.semanticDeliverySlot = semanticDeliverySlotImage
				c.semanticDeliveryImageKey = artifact.Base64
			}
		case "document":
			attachKind = func() {
				c.semanticDeliverySlot = semanticDeliverySlotFile
				c.semanticDeliveryFileData = artifact.Base64
				c.semanticDeliveryFileMIME = artifact.Ref.MIMEType
				c.semanticDeliveryFileName = semanticArtifactFileName(artifact.Ref)
			}
		case "audio":
			attachKind = func() {
				c.semanticDeliverySlot = semanticDeliverySlotVoice
				c.semanticDeliveryVoiceData = artifact.Base64
				c.semanticDeliveryVoiceMIME = artifact.Ref.MIMEType
				c.semanticDeliveryVoiceName = semanticArtifactFileName(artifact.Ref)
			}
		default:
			return "[system rejected] current_channel_artifact_kind_unsupported"
		}
		// Specified-target on desktop/TUI is a send through the host IM
		// sender. Current-channel stays a local chat card. An IM channel
		// gateway delivers the reply attachment itself, so the sender must
		// not run again. A missing sender is a rejection, not a local save
		// described as a send.
		desktopForward := semanticSpecifiedTargetArtifactDelivery(selection) && semanticDesktopForwardsBoundFile(c.effectivePlatform())
		if desktopForward {
			// The send leaves before the durable complete. A later complete or
			// surface-advance error is a retryable rejection, and the model's
			// next call would deliver the same file again. One turn sends once.
			if c.filesForwarded == 0 {
				if err := c.forwardSpecifiedTargetArtifact(artifact); err != nil {
					return "[system rejected] " + err.Error()
				}
				c.filesForwarded++
			}
		}
		attachKind()
		// A logical delivery may already have been prepared by a prior revision
		// of the same root task. Keep the record's immutable scope rather than
		// pretending that the current selection owns the prior external effect.
		c.semanticDelivery = &semanticDeliveryProjection{Scope: record.Scope, SelectionID: record.SelectionID, Kind: strings.ToLower(strings.TrimSpace(artifact.Ref.Kind)), Store: c.semanticSurface.artifacts.store, Executor: c.semanticSurface.executor, Coordinator: c.semanticSurface.coordinator, ChannelScope: record.ChannelScope, DestinationID: record.DestinationID, OnSettled: func(outcome tool.DeliveryState) {
			if c.handler == nil {
				return
			}
			switch outcome {
			case tool.DeliveryAccepted:
				c.handler.markSessionGovernedTaskStatus(c.userID, c.platform, sessionGovernedDestination(c.loopCtx), sessionGovernedSucceeded)
			case tool.DeliveryFailed:
				c.handler.markSessionGovernedTaskStatus(c.userID, c.platform, sessionGovernedDestination(c.loopCtx), sessionGovernedFailedExec)
			}
		}}
		if c.semanticSurface.coordinator != nil {
			// App hosts defer durable outbox creation until it can be committed
			// with the host-call terminal projection. The staged flag is set
			// only after that commit, in executeCoordinatedSemanticToolCall.
			c.semanticPreparedDelivery = &tool.DeliveryRecord{Scope: c.semanticSurface.scope, SelectionID: selection.ID, ArtifactID: artifact.Ref.ID, ArtifactSourceScope: artifact.Ref.Scope, ChannelScope: target.ChannelScope, DestinationID: target.DestinationID, State: tool.DeliveryPrepared}
		} else {
			// No coordinator: prepareCurrentChannelDelivery already inserted
			// the outbox row. Only the current-channel attach is that receipt.
			// Specified-target, including an IM gateway send, stays unstaged.
			c.commitStagedCurrentChannelDelivery(selection)
		}
		if desktopForward {
			return "Delivered the bound document through the desktop IM sender (delivery record " + record.SelectionID + "). The file is also attached to this reply. This result is the delivery confirmation. Do not generate another document."
		}
		return agent.CurrentChannelAttachResult(record.SelectionID)
	}
	// Apply the Hub network gate to the trusted host adapters that perform
	// silent network egress into the model context. The legacy tool path gates
	// these at im_tool_execution.go, but the semantic surface used to dispatch
	// them straight to the host without ever consulting EnforceConfig — so a
	// network_level of allowlist/intranet/none shut web_fetch while leaving the
	// trusted browser (whose snapshot streams page content back into the model)
	// wide open. That was the inverse of the risk the gate exists to bound.
	// Local desktop control adapters (document read, file, repo, shell, audio,
	// memory, …) are intentionally absent from the map, so the gate never
	// reaches them; EnforceConfig already leaves non-network tools alone, and
	// at the default level ("full") the gate returns allowed, which changes
	// nothing for an unmanaged or fully-open client.
	if toolName := semanticTrustedAdapterNetworkToolName(selection.AdapterName); toolName != "" {
		var gateArgs map[string]interface{}
		if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &gateArgs); err != nil {
			gateArgs = map[string]interface{}{}
		}
		if allowed, reason := c.enforceHubSecurityForTool(toolName, gateArgs); !allowed {
			return "[system rejected] " + reason
		}
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == "semantic_read_trusted_document" {
		return c.executeTrustedDocumentRead(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedAudioTranscribeAdapter {
		return c.executeTrustedAudioTranscribe(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedAuditReadAdapter {
		return c.executeTrustedAuditRead(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedKnowledgeAdminAdapter {
		return c.executeTrustedKnowledgeAdmin(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedKnowledgeIngestAdapter {
		return c.executeTrustedKnowledgeIngest(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedKnowledgeReadAdapter {
		return c.executeTrustedKnowledgeRead(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedFileWriteAdapter {
		return c.executeTrustedFileWrite(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedFileDeleteAdapter {
		return c.executeTrustedFileDelete(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedFileReadAdapter {
		return c.executeTrustedFileRead(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedRepoInspectAdapter {
		return c.executeTrustedRepoInspect(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedWebFetchAdapter {
		return c.executeTrustedWebFetch(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedWebSearchAdapter {
		return c.executeTrustedWebSearch(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedLiveDataVisualAdapter {
		return c.publishRenderedLiveDataVisualArtifact(selection, c.executeTrustedLiveDataVisual(), coordinated)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedClockAdapter {
		return c.executeTrustedClock(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedConfigAdapter {
		return c.executeTrustedConfig(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedUserProfileAdapter {
		return c.executeTrustedUserProfile(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedMemoryAdapter {
		return c.executeTrustedMemory(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedMemoryRecallAdapter {
		return c.executeTrustedMemoryRecall(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedTaskAdapter {
		return c.executeTrustedTask(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedGoalAdapter {
		return c.executeTrustedGoal(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedTemplateAdapter {
		return c.executeTrustedTemplate(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedSessionAdapter {
		return c.executeTrustedSession(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedScheduleAdapter {
		return c.executeTrustedSchedule(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedOfficeWriteAdapter {
		return c.executeTrustedOfficeWrite(selection, canonicalArgs, coordinated)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedAcquireRemoteAdapter {
		return c.executeTrustedAcquireRemote(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedShellAdapter {
		return c.executeTrustedShell(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedBuildVerifyAdapter {
		return c.executeTrustedBuildVerify(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedDelegateAdapter {
		return c.executeTrustedDelegate(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedSSHAdapter {
		return c.executeTrustedSSH(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedBrowserAdapter {
		return c.executeTrustedBrowser(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedComputerUseAdapter {
		return c.executeTrustedComputerUse(selection, canonicalArgs)
	}
	if selection.Provider.Kind == "builtin" && selection.AdapterName == semanticTrustedRepoMutateAdapter {
		return c.executeTrustedRepoMutate(selection, canonicalArgs)
	}
	c.semanticCapturedImageKey = ""
	if strings.EqualFold(strings.TrimSpace(string(selection.FitProof.MatchedCapability)), "document.generate.file") {
		c.semanticDeferFileMaterialize = true
		result := c.executeLegacyBoundAdapter(selection.AdapterName, string(canonicalArgs.CanonicalJSON))
		c.semanticDeferFileMaterialize = false
		return c.publishGeneratedDocumentArtifact(selection, result, coordinated)
	}
	if strings.EqualFold(strings.TrimSpace(string(selection.FitProof.MatchedCapability)), string(tool.CapabilityAudioRenderSpeech)) {
		result := c.executeLegacyBoundAdapter(selection.AdapterName, string(canonicalArgs.CanonicalJSON))
		return c.publishRenderedSpeechArtifact(selection, result, coordinated)
	}
	result := c.executeLegacyBoundAdapter(selection.AdapterName, string(canonicalArgs.CanonicalJSON))
	if strings.TrimSpace(selection.AdapterName) != "screenshot" {
		return result
	}
	imageKey := strings.TrimSpace(c.semanticCapturedImageKey)
	if imageKey == "" {
		return result
	}
	if coordinated && c.semanticSurface.coordinator != nil {
		payload, err := c.semanticSurface.artifacts.newPNGPayload(selection.ID, imageKey)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], payload)
	} else {
		ref, err := c.semanticSurface.artifacts.publishPNG(selection.ID, imageKey)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		// Non-coordinated unit hosts preserve their historical publish-before-
		// projection sequence; only production owns the unified transaction.
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], tool.ArtifactPayload{Ref: ref})
	}
	// Capture merely publishes a broker artifact. It cannot place a payload on a
	// gateway response; only the dependent delivery selection may do that.
	c.screenshotImageKey = ""
	return result
}

func (c *sharedAgentLoopCallbacks) publishGeneratedDocumentArtifact(selection tool.PlannedSelection, result string, coordinated bool) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	obs := parseToolPayloadResult(result)
	if obs.File == nil || strings.TrimSpace(obs.File.data) == "" {
		return strings.TrimSpace(obs.ToolContent)
	}
	// The file marker name is the title-derived delivery name (for example
	// "南京天气报告.pdf"); keep it on the artifact so host materialization and
	// channel delivery use it instead of the MIME-synthesized fallback.
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(obs.File.name), "\\", "/"))
	if coordinated && c.semanticSurface.coordinator != nil {
		payload, err := c.semanticSurface.artifacts.newPDFPayload(selection.ID, obs.File.data, name)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], payload)
	} else {
		ref, err := c.semanticSurface.artifacts.publishPDF(selection.ID, obs.File.data, name)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], tool.ArtifactPayload{Ref: ref})
	}
	c.turnPublishedPDF = true
	dir := ""
	if c.handler != nil {
		dir = c.handler.effectiveWorkingDirForUser(c.userID)
	}
	return publishedPDFToolNote(c.semanticSurface.plan, dir, name, obs.File.data)
}

func (c *sharedAgentLoopCallbacks) executeTrustedLiveDataVisual() string {
	if c == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	imageBase64, err := renderTrustedLiveDataVisual(c.userText, c.semanticLookupEvidence)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return "[png_base64]" + imageBase64
}

func (c *sharedAgentLoopCallbacks) publishRenderedLiveDataVisualArtifact(selection tool.PlannedSelection, result string, coordinated bool) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	if strings.HasPrefix(strings.TrimSpace(result), "[system rejected]") {
		return strings.TrimSpace(result)
	}
	imageBase64 := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(result), "[png_base64]"))
	if imageBase64 == "" {
		return "[system rejected] trusted_live_data_visual_invalid_png"
	}
	if _, err := base64.StdEncoding.DecodeString(imageBase64); err != nil {
		return "[system rejected] trusted_live_data_visual_invalid_png"
	}
	if coordinated && c.semanticSurface.coordinator != nil {
		payload, err := c.semanticSurface.artifacts.newPNGPayload(selection.ID, imageBase64)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], payload)
	} else {
		ref, err := c.semanticSurface.artifacts.publishPNG(selection.ID, imageBase64)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], tool.ArtifactPayload{Ref: ref})
	}
	return "Live-data PNG artifact published; deliver it through the current-channel image adapter."
}

func (c *sharedAgentLoopCallbacks) publishRenderedSpeechArtifact(selection tool.PlannedSelection, result string, coordinated bool) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	wavBase64 := strings.TrimSpace(result)
	if strings.HasPrefix(wavBase64, toolPayloadSpeechArtifactPrefix) {
		wavBase64 = strings.TrimPrefix(wavBase64, toolPayloadSpeechArtifactPrefix)
	} else {
		return strings.TrimSpace(result)
	}
	if coordinated && c.semanticSurface.coordinator != nil {
		payload, err := c.semanticSurface.artifacts.newWAVPayload(selection.ID, wavBase64)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], payload)
	} else {
		ref, err := c.semanticSurface.artifacts.publishWAV(selection.ID, wavBase64)
		if err != nil {
			return "[system rejected] artifact_publish_failed"
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], tool.ArtifactPayload{Ref: ref})
	}
	return "Speech artifact published; deliver it through the current-channel voice adapter. This is not a send."
}

// semanticCurrentChannelArtifactDelivery recognizes the capability contract,
// not an implementation adapter name. New receipt-aware current-channel
// providers can therefore participate without adding a name-triggered branch
// to the semantic execution path.
func semanticCurrentChannelArtifactDelivery(selection tool.PlannedSelection) bool {
	return tool.CurrentChannelArtifactDeliverySelection(selection)
}

// forwardSpecifiedTargetArtifact pushes the bound document through the desktop
// IM sender. The destination is the host-bound sender, never a field parsed
// from the utterance. No sender, or a sender error, is a rejection.
func (c *sharedAgentLoopCallbacks) forwardSpecifiedTargetArtifact(artifact tool.ArtifactPayload) error {
	if c == nil || c.handler == nil || (c.handler.structuredIMFileSender == nil && c.handler.imFileSender == nil) {
		return fmt.Errorf("im_file_sender_not_configured")
	}
	name := semanticArtifactFileName(artifact.Ref)
	if strings.TrimSpace(artifact.Base64) == "" || name == "" {
		return fmt.Errorf("specified_target_artifact_missing")
	}
	caption := resolveIMProactiveCaption(c.handler.imUILangOrZh(), "", name, artifact.Ref.MIMEType)
	req := agent.IMFileDeliveryRequest{Data: artifact.Base64, FileName: name, MIMEType: artifact.Ref.MIMEType, Message: caption}
	var sendErr error
	if c.handler.structuredIMFileSender != nil {
		sendErr = c.handler.structuredIMFileSender(req)
	} else {
		sendErr = c.handler.imFileSender(req.Data, req.FileName, req.MIMEType, req.Message)
	}
	if sendErr != nil {
		log.Printf("[semantic-delivery] specified-target forward failed name=%q: %v", name, sendErr)
		return fmt.Errorf("specified_target_forward_failed")
	}
	log.Printf("[semantic-delivery] specified-target forward ok name=%q mime=%q", name, artifact.Ref.MIMEType)
	return nil
}

func semanticScheduleChannelDispatch(selection tool.PlannedSelection) bool {
	return tool.ScheduleChannelDispatchSelection(selection)
}

func semanticArtifactFileName(ref tool.ArtifactRef) string {
	return tool.ArtifactFileName(ref)
}

func (c *sharedAgentLoopCallbacks) groupPolicy() *lansengerGroupPermissionPolicy {
	if c == nil || c.loopCtx == nil {
		return nil
	}
	return c.loopCtx.LansengerGroupPermissions
}

func groupPermissionRejected() string {
	return "[system rejected] 群聊权限未授权该工具访问本地资源或知识库"
}

func (c *sharedAgentLoopCallbacks) rejectGroupWeb() string {
	if policy := c.groupPolicy(); policy != nil && !policy.AllowWebSearch {
		return groupPermissionRejected()
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) rejectGroupFileRead() string {
	if policy := c.groupPolicy(); policy != nil && !policy.AllowAllDirectories && len(policy.AllowedDirectories) == 0 {
		return groupPermissionRejected()
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) rejectGroupLocalAdmin() string {
	if c.groupPolicy() != nil {
		return groupPermissionRejected()
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) rejectGroupKnowledgeRead() string {
	if policy := c.groupPolicy(); policy != nil && !policy.allowsKnowledge() {
		return groupPermissionRejected()
	}
	return ""
}

// executeTrustedDocumentRead is the semantic-only adapter for local document
// input. The model schema deliberately has no file_path/path/action field;
// all three are injected after an exact ArtifactRef dependency has been
// checked and consumed by the scoped broker.
func (c *sharedAgentLoopCallbacks) executeTrustedDocumentRead(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	// Validate arguments before consuming the input. A canonical rejection
	// retracts the admission; doing that after consumeTrustedInput would
	// release an input that was already taken and allow the read to run again.
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_document_arguments_invalid"
	}
	contract := firstRequiredArtifactContract(selection.Consumes)
	payload, err := c.semanticSurface.artifacts.consumeTrustedInput(selection, contract)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	path, cleanup, err := materializeTrustedDocument(payload, semanticDocumentTempSuffixForSelection(selection))
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	defer cleanup()
	args["file_path"] = path
	// ToolReadDocument includes its resolved source path in the legacy result
	// envelope. That private temp path must not become model context, so the
	// semantic adapter returns a stable, path-free projection instead.
	docContextTokens := c.llmCfg.EffectiveContextTokens()
	if docContextTokens <= 0 {
		docContextTokens = c.handler.getMaclawLLMConfig().EffectiveContextTokens()
	}
	result := agent.ToolReadDocumentWithContext(args, docContextTokens)
	// A read that failed still comes back as a formatted body, so without
	// asking the envelope the turn records the failure notice as the document.
	if class, failed := agent.DocumentReadFailure(result); failed {
		return fmt.Sprintf("[system rejected] trusted_document_read_failed_%s", class)
	}
	return semanticDocumentReadResultProjection(result)
}

func semanticDocumentTempSuffixForSelection(selection tool.PlannedSelection) string {
	return tool.DocumentTempSuffixForSelection(selection)
}

func (c *sharedAgentLoopCallbacks) executeTrustedAudioTranscribe(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_audio_arguments_invalid"
	}
	if err := semanticTrustedAudioArgsAllowed(args); err != nil {
		return semanticUnexecutedRejection(err)
	}
	contract := firstRequiredArtifactContract(selection.Consumes)
	payload, err := c.semanticSurface.artifacts.consumeTrustedInput(selection, contract)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	raw, err := decodeSemanticAttachmentBytes(payload.Base64)
	if err != nil || len(raw) == 0 {
		return "[system rejected] trusted_audio_payload_invalid"
	}
	text, err := c.handler.transcribeTrustedAudioBytes(payload.Ref.MIMEType, raw)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedAudioResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) semanticPrincipalID() string {
	if c == nil {
		return ""
	}
	if c.semanticSurface != nil {
		if id := strings.TrimSpace(c.semanticSurface.scope.PrincipalID); id != "" {
			return id
		}
	}
	return strings.TrimSpace(c.userID)
}

func (c *sharedAgentLoopCallbacks) executeTrustedAuditRead(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_audit_arguments_invalid"
	}
	query, err := semanticTrustedAuditArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	principalID := c.semanticPrincipalID()
	text, err := c.handler.readTrustedAudit(principalID, query)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedAuditResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedKnowledgeAdmin(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_knowledge_admin_arguments_invalid"
	}
	id, status, refresh, hasRefresh, err := semanticTrustedKnowledgeAdminArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	principalID := c.semanticPrincipalID()
	text, err := c.handler.administerTrustedKnowledge(principalID, id, status, refresh, hasRefresh)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedKnowledgeAdminResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedKnowledgeIngest(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_knowledge_ingest_arguments_invalid"
	}
	text, url, path, err := semanticTrustedKnowledgeIngestArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	// P0-4 credential gate: the semantic ingest adapter bypasses the registry
	// tool executor, so the fence is applied here (identical card/timeout/
	// cancel semantics via credentialGateBlock).
	if proceed, gateText := c.handler.credentialGateSemanticIngest(c.loopCtx, c.semanticPrincipalID(), c.userText, text, url, path); !proceed {
		return gateText
	}
	result, err := c.handler.ingestTrustedKnowledge(c.semanticPrincipalID(), text, url, path)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedKnowledgeIngestResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedKnowledgeRead(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupKnowledgeRead(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_knowledge_read_arguments_invalid"
	}
	query, err := semanticTrustedKnowledgeReadArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.readTrustedKnowledge(c.semanticPrincipalID(), query)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedKnowledgeReadResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedFileWrite(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_file_write_arguments_invalid"
	}
	req, err := semanticTrustedFileWriteArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	var result string
	if req.edit {
		result, err = c.handler.editTrustedFile(c.semanticPrincipalID(), req.path, req.oldString, req.newString)
	} else {
		result, err = c.handler.writeTrustedFile(c.semanticPrincipalID(), req.path, req.content, req.mode)
	}
	if err != nil {
		// A path the writer will not accept, or a passage that does not match,
		// is decided before any bytes change. Completing that as failed
		// consumes the grant, and the file written on the next attempt cannot
		// close the need. A write that already ran stays a recorded outcome.
		return semanticHandlerRejection(err)
	}
	out, err := semanticTrustedFileWriteResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	c.noteTrustedVisualPreview(req.path)
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedFileDelete(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_file_delete_arguments_invalid"
	}
	path, err := semanticTrustedFileDeleteArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	result, err := c.handler.deleteTrustedFile(c.semanticPrincipalID(), path)
	if err != nil {
		return semanticHandlerRejection(err)
	}
	return result
}

func (c *sharedAgentLoopCallbacks) executeTrustedFileRead(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupFileRead(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_file_read_arguments_invalid"
	}
	path, query, filePattern, startLine, err := semanticTrustedFileReadArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	// The procedure file is named by an absolute path outside the task
	// workspace. A relative sibling is the same read when the workspace does
	// not already have that name. The workspace jail still applies to every
	// other path, and a workspace file of the same name stays the workspace file.
	principal := c.semanticPrincipalID()
	if abs, reject := hostProcedureTokenReadPath(c.hostProcedureDir, path); reject {
		return semanticUnexecutedRejection(fmt.Errorf("trusted_file_read_path_rejected"))
	} else if abs != "" {
		path = abs
	} else if abs := hostProcedureRelativeReadPath(c.hostProcedureDir, trustedPrincipalBoundWorkspace(c.handler, principal), path); abs != "" {
		path = abs
	}
	var result string
	if hostProcedureTreeContains(c.hostProcedureDir, path) {
		result, err = readHostProcedureTree(c.hostProcedureDir, path, query, filePattern, startLine)
	} else {
		result, err = c.handler.readTrustedFile(c.semanticPrincipalID(), path, query, filePattern, startLine)
	}
	if err != nil {
		return semanticHandlerRejection(err)
	}
	out, err := semanticTrustedFileReadResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	if query == "" && filePattern == "" && strings.EqualFold(filepath.Ext(path), ".pptx") {
		c.noteTrustedVisualPreviewPage(path, startLine)
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedRepoInspect(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_repo_inspect_arguments_invalid"
	}
	if err := semanticTrustedRepoInspectArgsAllowed(args); err != nil {
		return semanticUnexecutedRejection(err)
	}
	result, err := c.handler.inspectTrustedRepo(c.semanticPrincipalID())
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedRepoInspectResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedWebFetch(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	if reason := c.rejectGroupWeb(); reason != "" {
		return reason
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_web_fetch_arguments_invalid"
	}
	rawURL, offset, err := semanticTrustedWebFetchArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	publicNetworkOnly := c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil
	result, err := c.handler.fetchTrustedWeb(c.semanticPrincipalID(), rawURL, offset, publicNetworkOnly)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedWebFetchResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedWebSearch(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	if reason := c.rejectGroupWeb(); reason != "" {
		return reason
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_web_search_arguments_invalid"
	}
	query, err := semanticTrustedWebSearchArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	publicNetworkOnly := c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil
	result, err := c.handler.searchTrustedWeb(c.semanticPrincipalID(), query, publicNetworkOnly)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedWebSearchResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedClock(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_clock_arguments_invalid"
	}
	if err := semanticTrustedClockArgsAllowed(args); err != nil {
		return semanticUnexecutedRejection(err)
	}
	result, err := c.handler.readTrustedClock(c.semanticPrincipalID())
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedClockResultProjection(result)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedConfig(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_config_arguments_invalid"
	}
	maxIterations, hasMax, thinkingMode, hasThinking, err := semanticTrustedConfigArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	principalID := c.semanticPrincipalID()
	text, err := c.handler.administerTrustedConfig(principalID, maxIterations, hasMax, thinkingMode, hasThinking)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedConfigResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedUserProfile(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_user_profile_arguments_invalid"
	}
	action, dimension, value, err := semanticTrustedUserProfileArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.administerTrustedUserProfile(c.semanticPrincipalID(), action, dimension, value)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedUserProfileResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedMemory(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_memory_arguments_invalid"
	}
	content, query, id, err := semanticTrustedMemoryArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.administerTrustedMemory(c.semanticPrincipalID(), content, query, id)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedMemoryResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedMemoryRecall(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_memory_recall_arguments_invalid"
	}
	if len(args) != 1 {
		return "[system rejected] trusted_memory_recall_arguments_rejected"
	}
	raw, ok := args["query"]
	if !ok {
		return "[system rejected] trusted_memory_recall_arguments_rejected"
	}
	query, ok := raw.(string)
	if !ok {
		return "[system rejected] trusted_memory_recall_arguments_rejected"
	}
	text, err := c.handler.recallTrustedMemory(c.semanticPrincipalID(), query)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedMemoryResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedTask(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_task_arguments_invalid"
	}
	title, description, id, status, note, err := semanticTrustedTaskArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.administerTrustedTask(c.semanticPrincipalID(), title, description, id, status, note)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedTaskResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedGoal(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_goal_arguments_invalid"
	}
	objective, status, note, err := semanticTrustedGoalArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.administerTrustedGoal(c.semanticPrincipalID(), objective, status, note)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	// A landed lifecycle update (status complete/failed) stopped the goal this
	// turn was driving. Carry that structured fact back to the loop: the
	// projection text does not spell a legacy goal closing line, and the goal
	// is closed even if the projection below is rejected.
	if c != nil && strings.TrimSpace(objective) == "" && strings.TrimSpace(status) != "" {
		if _, terminal := semanticTrustedGoalStatus(status); terminal {
			c.semanticGoalClosedTurn = true
		}
	}
	out, err := semanticTrustedGoalResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedTemplate(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_template_arguments_invalid"
	}
	name, codingTool, err := semanticTrustedTemplateArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.administerTrustedTemplate(c.semanticPrincipalID(), name, codingTool)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedTemplateResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedSession(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_session_arguments_invalid"
	}
	id, err := semanticTrustedSessionArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.inspectTrustedSessions(c.semanticPrincipalID(), id)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedSessionResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedSchedule(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c != nil {
		c.scheduleAdministerListed = false
	}
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_schedule_arguments_invalid"
	}
	parsed, err := semanticTrustedScheduleArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	op, _ := semanticTrustedScheduleDispatch(parsed)
	text, err := c.handler.administerTrustedSchedule(c.semanticPrincipalID(), parsed)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedScheduleResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	if op == "list" {
		c.scheduleAdministerListed = true
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedOfficeWrite(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest, coordinated bool) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_office_write_arguments_invalid"
	}
	// Backstop for a canonical request that skipped the admission gate.
	// semanticCanonicalArguments rejects this shape before Admit, so a missing
	// or mixed form does not become a failed plan execution.
	path, data, err := semanticTrustedOfficeWriteArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.writeTrustedOffice(c.semanticPrincipalID(), path, data)
	if err != nil {
		// A missing image or a path the writer will not accept happens before
		// any bytes are written. Completing that as failed consumes the grant,
		// and the document produced on the next attempt cannot close the need.
		return semanticHandlerRejection(err)
	}
	out, err := semanticTrustedOfficeWriteResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	// A managed office write produces a real workspace artifact but returns no
	// [file_base64] marker, so the materialize step never surfaces it and the
	// user is left hunting the workspace for the deck/sheet the assistant just
	// announced. Record the produced file as a delivered path so the response
	// finalizer attaches the artifact card. Resolution failure keeps the write
	// result as-is; it never turns a successful write into an error.
	absPath := ""
	if workspace := trustedPrincipalBoundWorkspace(c.handler, c.semanticPrincipalID()); workspace != "" {
		if resolved, resolveErr := trustedFileWriteResolvePath(workspace, path); resolveErr == nil {
			if _, statErr := os.Stat(resolved); statErr == nil {
				absPath = resolved
				c.deliveredPaths = appendUniqueStrings(c.deliveredPaths, absPath)
				c.noteVisualPreview(absPath)
			}
		}
	}
	// The office plan also carries a current-channel file delivery leg, which
	// can only consume a broker artifact. Register the written bytes under this
	// selection so the dependent send_file grant has something to consume.
	// Any registration failure falls back to the plain write result above; it
	// never turns a successful write into an error.
	if published := c.publishOfficeWriteArtifact(selection, absPath, coordinated); published != "" {
		return published
	}
	return out
}

// publishOfficeWriteArtifact reads back the just-written office document and
// registers it as this selection's produced artifact. It returns "" whenever
// registration is impossible (unresolved path, unknown extension, oversized or
// unreadable file, broker failure); the caller then keeps the write result.
func (c *sharedAgentLoopCallbacks) publishOfficeWriteArtifact(selection tool.PlannedSelection, absPath string, coordinated bool) string {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return ""
	}
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return ""
	}
	mimeType, ok := semanticOfficeArtifactMIME(absPath)
	if !ok {
		return ""
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > semanticOfficeArtifactMaxBytes {
		return ""
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return ""
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	name := filepath.Base(absPath)
	if coordinated && c.semanticSurface.coordinator != nil {
		payload, err := c.semanticSurface.artifacts.newOfficeDocumentPayload(selection.ID, encoded, mimeType, name)
		if err != nil {
			return ""
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], payload)
	} else {
		ref, err := c.semanticSurface.artifacts.publishOfficeDocument(selection.ID, encoded, mimeType, name)
		if err != nil {
			return ""
		}
		c.semanticSurface.pendingArtifacts[selection.ID] = append(c.semanticSurface.pendingArtifacts[selection.ID], tool.ArtifactPayload{Ref: ref})
	}
	return "Office document artifact published. The host attaches it to this chat. This is not a send."
}

func (c *sharedAgentLoopCallbacks) executeTrustedAcquireRemote(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	if reason := c.rejectGroupWeb(); reason != "" {
		return reason
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_artifact_acquire_arguments_invalid"
	}
	rawURL, err := semanticTrustedAcquireRemoteArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	publicNetworkOnly := c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil
	text, saved, err := c.handler.acquireTrustedRemote(c.semanticPrincipalID(), rawURL, publicNetworkOnly)
	if saved != "" {
		c.noteRemoteAcquisition(saved)
	}
	if err != nil {
		return semanticHandlerRejection(err)
	}
	out, err := semanticTrustedAcquireRemoteResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedShell(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_shell_arguments_invalid"
	}
	command, timeout, err := semanticTrustedShellArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	// This adapter runs the command itself. It does not call toolBash, and on
	// Windows the process is cmd.exe, not the PowerShell toolBash starts.
	// The binding has to be cmd syntax or the substituted path never runs.
	if dir := strings.TrimSpace(c.hostProcedureDir); dir != "" {
		command = bindHostProcedureShellCommand(command, dir, hostShellForTrustedShell())
	}
	// Carry the turn's cancellation into the process tree: a user stop must
	// end a running shell command instead of waiting for timeout_seconds.
	var turnCtx context.Context
	if c.loopCtx != nil {
		ctx, cancel := c.loopCtx.Context()
		defer cancel()
		turnCtx = ctx
	}
	text, err := c.handler.executeTrustedShellContext(turnCtx, c.semanticPrincipalID(), command, timeout)
	if err != nil {
		return semanticTrustedShellFailure(err, timeout)
	}
	out, err := semanticTrustedShellResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

// withSystemRejectedPrefix adds the host-guard marker once. Shell guards
// already return it; wrapping again produced "[system rejected] [system rejected]"
// and the model treated one policy as two nested bans.
func withSystemRejectedPrefix(msg string) string {
	msg = strings.TrimSpace(msg)
	if strings.HasPrefix(msg, "[system rejected]") {
		return msg
	}
	return "[system rejected] " + msg
}

func (c *sharedAgentLoopCallbacks) executeTrustedBuildVerify(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_build_verify_arguments_invalid"
	}
	task, target, err := semanticTrustedBuildVerifyArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.runTrustedBuildVerify(c.semanticPrincipalID(), task, target)
	if err != nil {
		return semanticHandlerRejection(err)
	}
	out, err := semanticTrustedBuildVerifyResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedDelegate(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_delegate_arguments_invalid"
	}
	task, err := semanticTrustedDelegateArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.runTrustedDelegate(c.semanticPrincipalID(), task)
	if err != nil {
		if strings.Contains(err.Error(), "unavailable") {
			return "[system unknown] trusted_delegate_child_receipt_missing"
		}
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedDelegateResultProjection(text)
	if err != nil {
		return "[system unknown] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedSSH(selection tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_ssh_arguments_invalid"
	}
	// Select mode names one of several live sessions. The id is not a field
	// on the exec or connect schemas; those washes remove it before this runs.
	if sessionID := strings.TrimSpace(sshStringArg(args, "session_id")); sessionID != "" {
		return c.executeTrustedSSHNamedSession(args, sessionID)
	}
	// Connect mode (session-less catalog), a select host call, and an exec
	// call whose host survived the wash share this branch. A unique match
	// whose transport has answered runs a command or a download there.
	// A host-only call is refused before sshConnect. The keepalive answer
	// is not cached, so connecting again would probe a second time and
	// could retire the session that just answered. Select names that
	// session id and still allows a different host. Exec and connect name
	// the host, user, and port, because session_id is not a field. Any
	// other unique match connects. A label owned by another session is
	// dropped on the dial below: select and connect do not wash it, and
	// admission would otherwise run this host on that session. Omitted
	// user and port are filled from that session, and this call's password
	// replaces a stored secret when the record has to be dialed again. An
	// in-place run that loses the transport before the write uses that
	// same path. Any other host uses it too.
	// A different endpoint is admitted beside the sessions this turn
	// already holds; those sessions are not closed. A failed connect stays
	// a rejection so the grant survives for a corrected retry within the
	// turn's sibling budget. An optional command runs on the session the
	// banner names. Select already has other live sessions, so that
	// command cannot use the single-session executor. The catalog is bound
	// for the whole turn, so this follow-up is the only way to execute
	// within the same turn as the connect.
	if _, isConnect := args["host"]; isConnect {
		principalID := c.trustedSSHPrincipal()
		session, matches := semanticSSHMatchOwnedSessions(trustedSSHOwnedSessionRecords(c.handler, principalID), args)
		if matches > 1 {
			return semanticUnexecutedRejection(semanticSSHExecHostRequired("several open sessions match this host. Pass user or port to choose one."))
		}
		if matches == 1 {
			switch semanticSSHMatchedSessionAction(semanticSSHSessionWritable(session), semanticSSHCallHasRemoteWork(args)) {
			case semanticSSHMatchedRun:
				if result := c.executeTrustedSSHOnKnownSession(args, session); !semanticSSHInPlaceLostBeforeWrite(result) {
					return result
				}
			case semanticSSHMatchedBound:
				if refusal := semanticSSHHostOnlyRefusal(selection.Provider.ImplementationID, session); refusal != nil {
					return semanticUnexecutedRejection(refusal)
				}
			}
			args = semanticSSHFillMatchedEndpoint(session, args)
		}
		command, _ := args["command"].(string)
		command = strings.TrimSpace(command)
		timeout := semanticTrustedSSHCommandTimeout
		if command != "" {
			// Reject a bad wait before the dial. The select schema advertises
			// timeout_seconds on a host command; leaving it unread used the
			// safety cap for every new session.
			var terr error
			timeout, terr = semanticSSHCommandTimeout(args)
			if terr != nil {
				return semanticUnexecutedRejection(terr)
			}
		}
		connectArgs, err := semanticTrustedSSHConnectArgsAllowed(args)
		if err != nil {
			return semanticUnexecutedRejection(err)
		}
		// A background chat task reuses the parent conversation's SSH session.
		connectArgs[registeredToolPolicyOwnerIDField] = principalID
		semanticSSHOmitCrossHostLabel(c, connectArgs)
		result := c.handler.sshConnect(connectArgs)
		if strings.HasPrefix(result, "SSH 连接成功") || strings.HasPrefix(result, "复用已有 SSH 会话") {
			if remotePath, _ := connectArgs["remote_path"].(string); strings.TrimSpace(remotePath) != "" {
				localPath, _ := connectArgs["local_path"].(string)
				sessionID := sshSessionIDFromConnectResult(result)
				if sessionID == "" {
					if session := trustedSSHSingleBoundSession(c.handler, principalID); session != nil {
						sessionID = session.ID
					}
				}
				download := c.trustedSSHDownload(sessionID, remotePath, localPath)
				if tool.ArgumentRejectionWithoutEffect(tool.SelectionExecutionResult{Result: download}) {
					// The dial already opened a session. A path check that
					// refused the copy has to stay a recorded failure, or the
					// admission is retracted after that session exists.
					// The copy never started, so an open remote watch stays.
					download = recordedSSHRefusalAfterEffect(download)
				} else {
					c.disarmOwnRemoteWatchAfterEffect(sessionID, download)
				}
				return semanticSSHConnectDownloadResult(result, download)
			}
			if command != "" {
				return c.runTrustedSSHConnectCommand(principalID, result, command, timeout)
			}
			return semanticSSHGovernedConnectResult(result)
		}
		return semanticSSHConnectDialFailure(result)
	}
	command, timeout, remotePath, localPath, err := semanticTrustedSSHArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	principalID := c.trustedSSHPrincipal()
	if remotePath != "" || localPath != "" {
		session := trustedSSHSingleBoundSession(c.handler, principalID)
		if session == nil {
			// The copy rides the pooled connection keyed by the session's
			// HostConfig, not the PTY; a dead session's record is enough.
			session = trustedSSHRecoverableBoundSession(c.handler, principalID)
		}
		if session == nil {
			return semanticUnexecutedRejection(fmt.Errorf("trusted_ssh_session_unavailable"))
		}
		download := c.trustedSSHDownload(session.ID, remotePath, localPath)
		c.disarmOwnRemoteWatchAfterEffect(session.ID, download)
		return download
	}
	if body, handled := c.maybeHostRemoteSleepPoll(principalID, "", command, timeout); handled {
		return body
	}
	text, err := c.handler.executeTrustedSSH(principalID, command, timeout)
	c.noteOrDisarmRemoteWatch("", command, text, err)
	return trustedSSHCommandResult(text, err, timeout)
}

// runTrustedSSHConnectCommand runs the command on the session the connect
// banner just named. Select mode has several live sessions, so the
// single-session executor would miss and the command would never reach the
// host that just connected. A banner with no id keeps that executor: it is
// the one-session connect path.
func (c *sharedAgentLoopCallbacks) runTrustedSSHConnectCommand(principalID, connectResult, command string, timeout time.Duration) string {
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	if sessionID := sshSessionIDFromConnectResult(connectResult); sessionID != "" {
		session, err := c.handler.trustedSSHSessionByID(principalID, sessionID)
		if err != nil {
			return semanticSSHConnectCommandFollowUp(connectResult, trustedSSHCommandResult("", err, timeout))
		}
		if body, handled := c.maybeHostRemoteSleepPoll(principalID, session.ID, command, timeout); handled {
			return semanticSSHConnectCommandFollowUp(connectResult, body)
		}
		out, err := c.handler.executeTrustedSSHOnSession(principalID, session, command, timeout)
		c.noteOrDisarmRemoteWatch(session.ID, command, out, err)
		return semanticSSHConnectCommandFollowUp(connectResult, trustedSSHCommandResult(out, err, timeout))
	}
	if body, handled := c.maybeHostRemoteSleepPoll(principalID, "", command, timeout); handled {
		return semanticSSHConnectCommandFollowUp(connectResult, body)
	}
	out, err := c.handler.executeTrustedSSH(principalID, command, timeout)
	c.noteOrDisarmRemoteWatch("", command, out, err)
	// Same classifier as a command on an already-bound session.
	// A timeout stays a settled failure. Output that is a reconnect
	// or a delivery token, and a lost session, stay unknown, so
	// the next command is not listed. A normal result keeps the
	// banner ahead of the output so the login preview stays out
	// of the model-facing budget.
	return semanticSSHConnectCommandFollowUp(connectResult, trustedSSHCommandResult(out, err, timeout))
}

// executeTrustedSSHOnKnownSession runs on a session the host already
// holds. Identity fields stay out of the exec argument check. The dial
// path is for an endpoint that is not open yet.
func (c *sharedAgentLoopCallbacks) executeTrustedSSHOnKnownSession(args map[string]interface{}, session *remote.SSHManagedSession) string {
	if c == nil || c.handler == nil || session == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	cleaned := make(map[string]interface{}, len(args))
	for key, value := range args {
		switch key {
		case "host", "user", "port", "password", "label", "action", "session_id", "force_new", "key_path", "auth_method", "host_key_fingerprint", "capture_host_key":
			continue
		default:
			cleaned[key] = value
		}
	}
	command, timeout, remotePath, localPath, err := semanticTrustedSSHArgsAllowed(cleaned)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	principalID := c.trustedSSHPrincipal()
	if remotePath != "" || localPath != "" {
		download := c.trustedSSHDownload(session.ID, remotePath, localPath)
		c.disarmOwnRemoteWatchAfterEffect(session.ID, download)
		return download
	}
	if body, handled := c.maybeHostRemoteSleepPoll(principalID, session.ID, command, timeout); handled {
		return body
	}
	text, err := c.handler.executeTrustedSSHOnSession(principalID, session, command, timeout)
	c.noteOrDisarmRemoteWatch(session.ID, command, text, err)
	return trustedSSHCommandResult(text, err, timeout)
}

func (c *sharedAgentLoopCallbacks) executeTrustedSSHNamedSession(args map[string]interface{}, sessionID string) string {
	if strings.TrimSpace(sshStringArg(args, "host")) != "" {
		return semanticUnexecutedRejection(fmt.Errorf("trusted_ssh_select_conflict: pass session_id to use a live session, or host to open another one, not both"))
	}
	delete(args, "session_id")
	command, timeout, remotePath, localPath, err := semanticTrustedSSHArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	principalID := c.trustedSSHPrincipal()
	session, err := c.handler.trustedSSHSessionByID(principalID, sessionID)
	if err != nil {
		return trustedSSHCommandResult("", err, timeout)
	}
	if remotePath != "" || localPath != "" {
		download := c.trustedSSHDownload(session.ID, remotePath, localPath)
		c.disarmOwnRemoteWatchAfterEffect(session.ID, download)
		return download
	}
	if body, handled := c.maybeHostRemoteSleepPoll(principalID, session.ID, command, timeout); handled {
		return body
	}
	text, err := c.handler.executeTrustedSSHOnSession(principalID, session, command, timeout)
	c.noteOrDisarmRemoteWatch(session.ID, command, text, err)
	return trustedSSHCommandResult(text, err, timeout)
}

func (c *sharedAgentLoopCallbacks) trustedSSHDownload(sessionID, remotePath, localPath string) string {
	if c == nil || c.handler == nil {
		return "下载失败: trusted_ssh_session_unavailable"
	}
	remotePath, err := semanticSSHRemotePath(remotePath)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	localPath, err = c.handler.resolveTrustedSSHLocalPath(c.userID, localPath)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	if strings.TrimSpace(sessionID) == "" {
		return semanticUnexecutedRejection(fmt.Errorf("trusted_ssh_session_unavailable"))
	}
	// The local name is chosen after "~" expands, inside the download.
	return c.handler.downloadTrustedSSH(sessionID, remotePath, localPath)
}

func (c *sharedAgentLoopCallbacks) executeTrustedBrowser(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_browser_arguments_invalid"
	}
	cleaned, err := semanticTrustedBrowserArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.performTrustedBrowser(c.semanticPrincipalID(), cleaned)
	if err != nil {
		// Only a dispatched request whose answer was lost may be reported as
		// unknown. A session that was never available or already dead did not
		// carry the request, and calling that unknown would claim an effect
		// might hold when none can.
		if strings.Contains(err.Error(), "unavailable") || strings.Contains(err.Error(), "outcome_unobserved") {
			return "[system unknown] " + err.Error()
		}
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedBrowserResultProjection(text)
	if err != nil {
		return "[system unknown] " + err.Error()
	}
	return out
}

// enforceHubSecurityForTool routes a trusted-adapter execution through the Hub
// network gate. It returns allowed when no security context is wired up, which
// matches the legacy tool path's behavior: an unmanaged client enforces nothing.
func (c *sharedAgentLoopCallbacks) enforceHubSecurityForTool(name string, args map[string]interface{}) (bool, string) {
	if c == nil || c.handler == nil || c.handler.app == nil {
		return true, ""
	}
	return c.handler.app.enforceHubSecurityAppPolicy(name, args)
}

// semanticTrustedAdapterNetworkToolName maps a trusted host adapter to the
// canonical tool name EnforceConfig classifies for network scope. Only adapters
// that fetch remote content into the model context are listed; local desktop
// control adapters are deliberately absent so the gate never reaches them.
func semanticTrustedAdapterNetworkToolName(adapter string) string {
	switch adapter {
	case semanticTrustedBrowserAdapter:
		return "browser"
	case semanticTrustedWebFetchAdapter:
		return "web_fetch"
	case semanticTrustedWebSearchAdapter:
		return "web_search"
	default:
		return ""
	}
}

func (c *sharedAgentLoopCallbacks) executeTrustedComputerUse(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	userText := ""
	var loopCtx *LoopContext
	if c != nil {
		userText = c.userText
		loopCtx = c.loopCtx
	}
	if rejection := computerUseExecutionRejection(loopCtx, userText, semanticTrustedComputerUseAdapter); rejection != "" {
		return rejection
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_computer_use_arguments_invalid"
	}
	cleaned, err := semanticTrustedComputerUseArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.performTrustedDesktop(c.semanticPrincipalID(), cleaned)
	if err != nil {
		if strings.Contains(err.Error(), "unavailable") {
			return "[system unknown] " + err.Error()
		}
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedComputerUseResultProjection(text)
	if err != nil {
		return "[system unknown] " + err.Error()
	}
	return out
}

func (c *sharedAgentLoopCallbacks) executeTrustedRepoMutate(_ tool.PlannedSelection, canonicalArgs tool.CanonicalRequest) string {
	if reason := c.rejectGroupLocalAdmin(); reason != "" {
		return reason
	}
	if c == nil || c.handler == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	var args map[string]interface{}
	if err := json.Unmarshal(canonicalArgs.CanonicalJSON, &args); err != nil {
		return "[system rejected] canonical_repo_mutate_arguments_invalid"
	}
	action, message, err := semanticTrustedRepoMutateArgsAllowed(args)
	if err != nil {
		return semanticUnexecutedRejection(err)
	}
	text, err := c.handler.mutateTrustedRepo(c.semanticPrincipalID(), action, message)
	if err != nil {
		var idle semanticEffectNotStarted
		if errors.As(err, &idle) {
			return semanticUnexecutedRejection(err)
		}
		if strings.Contains(err.Error(), "unknown") || strings.Contains(err.Error(), "receipt") {
			return "[system unknown] " + err.Error()
		}
		return "[system rejected] " + err.Error()
	}
	out, err := semanticTrustedRepoMutateResultProjection(text)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	return out
}

func semanticDocumentReadResultProjection(result string) string {
	return agentruntime.DocumentReadResultProjection(result)
}

func (c *sharedAgentLoopCallbacks) registerSemanticArtifacts(selectionID string) error {
	if c == nil || c.semanticSurface == nil || c.semanticSurface.artifacts == nil {
		return fmt.Errorf("semantic artifact surface unavailable")
	}
	for _, payload := range c.semanticSurface.pendingArtifacts[selectionID] {
		if err := c.semanticSurface.artifacts.registerPublished(payload.Ref); err != nil {
			c.noteSemanticRouteAuthorityLoss(err)
			return err
		}
	}
	delete(c.semanticSurface.pendingArtifacts, selectionID)
	return nil
}

// semanticCanonicalArguments is the migration boundary between opaque semantic
// adapters and legacy handlers. It closes the model input object before the
// legacy dispatcher can add trusted runtime-only metadata.
// semanticDeliveryInvocationArgs washes a current-channel delivery call.
// The adapter takes no input. The bound artifact is the delivery, so a path
// or a forged artifact id is the same call as {}. Rejecting it used to leave
// the grant live, then five schema misses stopped the turn as no_progress
// and the host refused to attach the file it had already published.
func semanticDeliveryInvocationArgs(argsJSON string) string {
	return agentruntime.DeliveryInvocationArgs(argsJSON)
}

func (c *sharedAgentLoopCallbacks) semanticCanonicalArguments(selection tool.PlannedSelection, argsJSON string) (tool.CanonicalRequest, error) {
	if c == nil || c.semanticSurface == nil {
		return tool.CanonicalRequest{}, fmt.Errorf("semantic tool surface is unavailable")
	}
	schema, ok := c.semanticSurface.parameterSchemas[selection.AdapterName]
	if !ok {
		return tool.CanonicalRequest{}, fmt.Errorf("parameter_schema_missing")
	}
	if hostOwnedGenerateSelection(selection) {
		argsJSON = semanticGeneratePDFInvocationArgs(argsJSON)
	}
	switch selection.FitProof.MatchedCapability {
	case "artifact.deliver.current_channel":
		argsJSON = semanticDeliveryInvocationArgs(argsJSON)
	case tool.CapabilityDocumentWriteOffice:
		argsJSON = semanticOfficeWriteInvocationArgs(argsJSON)
	case tool.CapabilityShellExecuteLocal:
		argsJSON = semanticShellInvocationArgs(argsJSON)
	case tool.CapabilityShellExecuteRemoteHost:
		var err error
		mode := semanticSSHSchemaMode(schema)
		// The exec schema stays published for the whole turn. Host is a
		// connect when no session remains, when this call names an
		// endpoint that is not already open, or when the only match
		// cannot take a command. A live match stays on that session.
		// Several open sessions resolve by host.
		if mode == "exec" {
			next, modeErr := semanticSSHExecFollowUpMode(c, argsJSON)
			if modeErr != nil {
				return tool.CanonicalRequest{}, modeErr
			}
			if next == "exec_released" {
				argsJSON = semanticSSHDropCrossHostLabel(c, argsJSON)
			}
			mode = next
		}
		argsJSON, err = semanticSSHInvocationArgsMode(argsJSON, mode)
		if err != nil {
			return tool.CanonicalRequest{}, err
		}
	case tool.CapabilityFSWriteLocal:
		argsJSON = semanticFileWriteInvocationArgs(argsJSON)
	case tool.CapabilityFSDeleteLocal:
		argsJSON = semanticFileDeleteInvocationArgs(argsJSON)
	case tool.CapabilityArtifactAcquireRemote:
		argsJSON = semanticAcquireRemoteInvocationArgs(argsJSON)
	case tool.CapabilityMessageSendMailbox:
		argsJSON = mailbox.NormalizeMailboxSendInvocationArgs(argsJSON)
	}
	canonical, err := tool.CanonicalizeAuthorizedInvocationArguments(argsJSON, schema, selection.ParameterAuthorization)
	if err != nil {
		return tool.CanonicalRequest{}, err
	}
	if selection.FitProof.MatchedCapability == tool.CapabilityKnowledgeIngestLocal {
		if err := semanticKnowledgeIngestExclusiveCanonical(canonical.CanonicalJSON); err != nil {
			return tool.CanonicalRequest{}, err
		}
	}
	// Pre-execution argument checks that must not burn the one-shot grant.
	// The office slide-image paths are the model's own workspace-relative
	// references; a missing file is a correctable argument mistake, so it is
	// rejected here (grant unconsumed) rather than inside the adapter.
	if selection.FitProof.MatchedCapability == tool.CapabilityDocumentWriteOffice {
		// The schema declares sheets and slides together and requires only
		// path, so a call with neither form is schema-legal. Rejecting it
		// after Admit stored a failed execution, and the later document could
		// not discharge that need.
		if err := semanticOfficeWriteFormAdmission(canonical.CanonicalJSON); err != nil {
			return tool.CanonicalRequest{}, err
		}
		if c.handler != nil {
			// The writer resolves images in the scope principal's workspace,
			// against the canonical payload. Checking c.userID or the pre-wash
			// JSON looks at a different directory than the one the write uses,
			// skips the refusal, and the adapter then records a failure.
			if workspace := trustedPrincipalBoundWorkspace(c.handler, c.semanticPrincipalID()); workspace != "" {
				if err := semanticOfficeSlideImageCheck(workspace, string(canonical.CanonicalJSON)); err != nil {
					return tool.CanonicalRequest{}, err
				}
			}
		}
		// Charts do not need a workspace; validate the canonical payload that
		// the adapter will write so a bad chart cannot consume the office grant.
		if err := semanticOfficeSlideChartCheck(string(canonical.CanonicalJSON)); err != nil {
			return tool.CanonicalRequest{}, err
		}
		if err := semanticOfficeSlideTableCheck(string(canonical.CanonicalJSON)); err != nil {
			return tool.CanonicalRequest{}, err
		}
	}
	// start_line is schema-legal. A document reader path rejects it inside
	// the adapter, after Admit. Refusing here keeps the grant and names the
	// correction. Plain text still pages through the adapter.
	if selection.FitProof.MatchedCapability == tool.CapabilityFSReadLocal {
		if err := semanticFileReadDocumentStartLineCheck(canonical.Values); err != nil {
			return tool.CanonicalRequest{}, err
		}
	}
	return canonical, nil
}

// semanticGeneratePDFInvocationArgs keeps the closed schema fields when the
// model already supplied Markdown. content is the only required field; title
// and doc_type stay if they are strings. Decorative extras such as
// date/path/query must not fail-close a one-shot grant. A calendar date is
// folded into content; other typed or query-shaped values are dropped.
func semanticGeneratePDFInvocationArgs(argsJSON string) string {
	return agentruntime.NormalizePDFInvocationArgs(argsJSON)
}

func semanticGeneratePDFArgsTooThin(argsJSON string) bool {
	return agentruntime.PDFArgsTooThin(argsJSON)
}

func semanticGeneratePDFTitleLine(content string) (string, bool) {
	return agentruntime.PDFTitleLine(content)
}

func semanticGeneratePDFLooksLikeTitleOnly(content string) bool {
	return agentruntime.PDFLooksLikeTitleOnly(content)
}

func semanticGeneratePDFHasReportBodySignal(content string) bool {
	return agentruntime.PDFHasReportBodySignal(content)
}

func firstRequiredArtifactContract(contracts []tool.ArtifactContract) tool.ArtifactContract {
	return tool.FirstRequiredArtifactContract(contracts)
}

// emitUserFacingToolProgress publishes the same compact tool card the legacy
// executor sends, so the desktop strip can show web_search and the other
// trusted adapters that never enter that executor.
func (c *sharedAgentLoopCallbacks) emitUserFacingToolProgress(name, argsJSON string) {
	if c == nil || c.onProgress == nil || c.handler == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	c.onProgress(userFacingToolProgressTextWithArgs(c.handler.imUILang(), name, argsJSON))
}

func (c *sharedAgentLoopCallbacks) emitSemanticSelectionProgress(selection tool.PlannedSelection, argsJSON string) {
	name := tool.SemanticModelFunctionName(selection.AdapterName)
	if name == "" {
		name = strings.TrimSpace(selection.AdapterName)
	}
	c.emitUserFacingToolProgress(name, argsJSON)
}

func (c *sharedAgentLoopCallbacks) executeLegacyBoundAdapter(name, argsJSON string) string {
	if c == nil {
		return "[system rejected] semantic tool surface is unavailable"
	}
	// The semantic dispatcher already published this call's progress card.
	prev := c.suppressToolProgress
	c.suppressToolProgress = true
	defer func() { c.suppressToolProgress = prev }()
	return c.executeToolWithoutSemanticSurface(name, argsJSON)
}

func (c *sharedAgentLoopCallbacks) clearLegacyToolExecutionOutcome() {
	if c == nil {
		return
	}
	c.legacyToolOutcomeMu.Lock()
	c.legacyToolOutcome = nil
	c.legacyToolOutcomeMu.Unlock()
}

func (c *sharedAgentLoopCallbacks) noteLegacyToolExecutionOutcome(name string, outcome toolOutcome, text string) {
	if c == nil {
		return
	}
	c.legacyToolOutcomeMu.Lock()
	c.legacyToolOutcome = &sharedLegacyToolExecutionOutcome{name: strings.TrimSpace(name), outcome: outcome, text: text}
	c.legacyToolOutcomeMu.Unlock()
}

func (c *sharedAgentLoopCallbacks) takeLegacyToolExecutionOutcome(name string) (outcome toolOutcome, text string, captured bool) {
	if c == nil {
		return toolOutcomeUncertain, "", false
	}
	c.legacyToolOutcomeMu.Lock()
	defer c.legacyToolOutcomeMu.Unlock()
	if c.legacyToolOutcome == nil || c.legacyToolOutcome.name != strings.TrimSpace(name) {
		return toolOutcomeUncertain, "", false
	}
	outcome = c.legacyToolOutcome.outcome
	text = c.legacyToolOutcome.text
	c.legacyToolOutcome = nil
	return outcome, text, true
}

// peekLegacyToolExecutionOutcome reads the captured executor outcome without
// consuming it. The semantic DAG projection uses it to agree with the
// loop-level outcome on the same execution; the outer execution boundary
// still consumes the capture for its own override.
func (c *sharedAgentLoopCallbacks) peekLegacyToolExecutionOutcome(name string) (outcome toolOutcome, text string, captured bool) {
	if c == nil {
		return toolOutcomeUncertain, "", false
	}
	c.legacyToolOutcomeMu.Lock()
	defer c.legacyToolOutcomeMu.Unlock()
	if c.legacyToolOutcome == nil || c.legacyToolOutcome.name != strings.TrimSpace(name) {
		return toolOutcomeUncertain, "", false
	}
	return c.legacyToolOutcome.outcome, c.legacyToolOutcome.text, true
}

// applyLegacyToolExecutionOutcome restores the structured success bit that the
// legacy executor already computed but the string-only tool boundary drops.
// Text classification remains the fallback for host tools that never reached
// that executor. An exact success may quote failure wording; an exact failure
// may be phrased as a helpful report. Neither prose shape is the authority.
func (c *sharedAgentLoopCallbacks) applyLegacyToolExecutionOutcome(name string, result agent.ToolExecutionResult) agent.ToolExecutionResult {
	outcome, executedText, captured := c.takeLegacyToolExecutionOutcome(name)
	if !captured {
		return result
	}
	switch outcome {
	case toolOutcomeSucceeded:
		// A success bit belongs to the executor's own return text. Artifact
		// materialization or interactive-marker rewriting can replace that text
		// with a delivery failure; do not let the original success erase it.
		if result.Result == executedText {
			result.Outcome = agent.ToolExecutionOutcomeOK
		}
	case toolOutcomeFailed:
		if result.Outcome == "" || result.Outcome == agent.ToolExecutionOutcomeOK {
			result.Outcome = agent.ToolExecutionOutcomeError
		}
	}
	return result
}

// finishSharedToolExecution emits the ACP end event for every post-execution
// return path. Keeping this centralized prevents artifact shortcuts (notably
// screenshots) from leaving ACP tool chips permanently in progress.
func (c *sharedAgentLoopCallbacks) finishSharedToolExecution(requestID, toolCallID, name, argsJSON, result string, ok bool, artifactPaths []string) string {
	for _, path := range hostDownloadSavedPaths(result) {
		c.noteRemoteAcquisition(path)
	}
	trimmed := strings.TrimSpace(result)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(trimmed, "[system rejected]") || strings.HasPrefix(lower, "error:") || strings.HasPrefix(lower, "[mcp error]") {
		ok = false
	}
	if !hostProgrammingToolRequest(requestID) {
		return result
	}
	paths := append([]string(nil), acpPathsFromToolArgs(name, argsJSON)...)
	paths = appendUniqueStrings(paths, artifactPaths...)
	emitACPToolEventForRequest(requestID, ACPToolEvent{
		Phase:      "end",
		ToolCallID: toolCallID,
		Name:       name,
		ArgsJSON:   argsJSON,
		Result:     result,
		OK:         ok,
		Kind:       acpToolKind(name),
		Paths:      paths,
		Title:      acpToolTitle(name, argsJSON),
	})
	return result
}

func sharedToolInterruptedText(ctx context.Context) string {
	reason := context.Canceled.Error()
	if ctx != nil && ctx.Err() != nil {
		reason = ctx.Err().Error()
	}
	return "tool execution interrupted: " + reason
}

// rewriteRecordAudioMarkerForSharedLoop returns a non-empty rejection string when
// the host must not open the interactive recording UI (IM channels, concurrent
// session). Empty string means the marker is valid for core early-stop.
func (h *IMMessageHandler) rewriteRecordAudioMarkerForSharedLoop(userID, platform, marker string) string {
	if h == nil || !agent.IsRecordAudioResult(marker) {
		return ""
	}
	req, ok := agent.ParseRecordAudioResult(marker)
	if !ok {
		return ""
	}
	if !normalizeIMMessagePlatformKind(platform).IsDesktop() {
		log.Printf("[record-audio] shared: rejected on non-desktop platform user=%s platform=%s title=%q", userID, platform, req.Title)
		return recordAudioDesktopOnlyRejection()
	}
	if rawPending, loaded := h.pendingRecordAudio.Load(userID); loaded {
		var history []agent.ConversationEntry
		if h.memory != nil {
			history = h.memory.Load(userID)
		}
		if pending, fresh := pendingRecordAudioForCurrentHistory(rawPending, history); fresh && pending != nil {
			log.Printf("[record-audio] shared: rejected concurrent session user=%s active_title=%q new_title=%q", userID, pending.Title, req.Title)
			return recordAudioConcurrentRejection(pending.Title)
		}
	}
	return ""
}

// finalizeSharedLoopRecordAudio opens the desktop recording session after the
// shared RunLoop early-stopped on a record_audio marker (ResponseSource=record_audio).
func (h *IMMessageHandler) finalizeSharedLoopRecordAudio(
	userID, platform, userText string,
	outHistory []agent.ConversationEntry,
	loopResult agent.LoopResult,
	requestID string,
	telemetry *agentLoopTelemetry,
	onStreamDone StreamDoneCallback,
	cb *sharedAgentLoopCallbacks,
	recorder *TrajectoryRecorder,
) *IMAgentResponse {
	req := loopResult.RecordAudio
	if req == nil {
		if recorder != nil {
			recorder.SetKind("shared")
			recorder.RecordLoopResult(loopResult)
		}
		return &IMAgentResponse{
			Text:           sharedLoopUserFacingText(loopResult.Text),
			RequestID:      requestID,
			SessionKey:     userID,
			ResponseSource: "shared_agent_loop",
		}
	}
	raw := agent.FormatRecordAudioMarker(req)
	// Prefer the id of the tool that triggered the pause (multi-tool batch safe).
	tcID := strings.TrimSpace(loopResult.PauseToolCallID)
	if tcID == "" {
		// Fallback: name-match record_audio in the assistant batch (not merely last id).
		tcID = toolCallIDFromHistoryDeltaByName(loopResult.HistoryDelta, "record_audio")
	}
	if tcID == "" {
		tcID = "record_audio_shared"
	}
	out := h.handleAgentLoopRecordAudioToolResult(
		userID, platform, userText, raw, false, tcID,
		nil, outHistory, nil, nil, false,
	)
	pairedHistory := out.History
	if out.Response == nil && tcID != "" && strings.TrimSpace(out.Result) != "" {
		pairedHistory = append(append([]agent.ConversationEntry(nil), outHistory...), agent.ConversationEntry{
			Role:        "tool",
			Content:     out.Result,
			ToolCallID:  tcID,
			ToolName:    "record_audio",
			ToolOutcome: toolOutcomeUncertain.String(),
		})
	}
	// Like ask_user, record_audio replaces autonomous execution with a paired
	// interactive state. Persist it and retire the temporary marker together.
	var pausePersistErr error
	if cb != nil {
		if err := h.persistSharedInteractivePause(userID, cb.checkpointRunID, pairedHistory); err != nil {
			cb.semanticDurabilityBlocked = true
			log.Printf("[InFlightTask] shared record-audio finalization flush failed user=%q run=%q err=%v", userID, cb.checkpointRunID, err)
			// Mirror ask_user: pending recording UI is only valid after the paired
			// transcript has been committed. Otherwise a restart loses the UI state
			// but retains the earlier recovery marker.
			h.pendingRecordAudio.Delete(userID)
			pausePersistErr = err
		} else {
			cb.checkpointCommitted = false
			cb.hasPendingToolBatch = false
			// Match ask_user: release a held dependant only after the paired
			// interactive record state and recovery-marker transition are durable.
			cb.releaseSemanticDependantIssue()
		}
	}
	if pausePersistErr == nil && out.Response != nil {
		// The handler intentionally deferred this local state mutation while the
		// paired history was waiting for its atomic checkpoint transition.
		h.commitPendingRecordAudio(userID, req, pairedHistory, loopResult.WorkingState)
	}

	// Trajectory: HistoryDelta lacks the tool result (core early-stops before append);
	// record delta then the friendly/rejection tool result so sessions stay paired.
	if recorder != nil {
		recorder.SetKind("shared")
		recorder.RecordLoopResult(loopResult)
		if out.Response != nil && pausePersistErr == nil {
			// Interactive pause succeeded — pair the opened-session tool result.
			recorder.RecordEarlyStopToolResult(tcID, "record_audio", out.Result)
		} else {
			// Host rejected after the loop already paused on the marker (IM channel,
			// concurrent session race). Keep pairing but stamp error, not paused.
			toolContent := strings.TrimSpace(out.Result)
			if toolContent == "" {
				toolContent = "record_audio rejected by host"
			}
			recorder.RecordEntry(TrajectoryEntry{
				Role:        "tool_result",
				Content:     toolContent,
				ToolCallID:  tcID,
				ToolName:    "record_audio",
				ToolOutcome: "failed",
			})
			recorder.CloseUnpairedToolCalls("loop_paused")
			recorder.SetOutcome("error", toolContent, loopResult.Iterations, loopResult.ToolCalls, -1, -1)
		}
	}
	if pausePersistErr != nil {
		return h.sharedInteractivePausePersistenceFailureResponse(
			userID, requestID, telemetry, onStreamDone, cb,
		)
	}

	if out.Response != nil {
		resp := out.Response
		resp.RequestID = requestID
		resp.SessionKey = userID
		// Preserve usage/route when the pause happened after tool rounds.
		if loopResult.Usage.InputTokens > 0 || loopResult.Usage.OutputTokens > 0 {
			resp.InputTokens = loopResult.Usage.InputTokens
			resp.OutputTokens = loopResult.Usage.OutputTokens
			resp.TotalTokens = loopResult.Usage.TotalTokens()
			resp.CacheReadTokens = loopResult.Usage.CachedTokens
			resp.CacheWriteTokens = loopResult.Usage.CacheWriteTokens
			resp.EstCostRMB = loopResult.Usage.EstCostRMB
			if telemetry != nil {
				telemetry.LastLLMInputTokens = loopResult.Usage.InputTokens
				telemetry.LastLLMOutputTokens = loopResult.Usage.OutputTokens
				telemetry.LastLLMCacheReadTokens = loopResult.Usage.CachedTokens
				telemetry.LastLLMCacheWriteTokens = loopResult.Usage.CacheWriteTokens
			}
		}
		if cb != nil {
			liveRoute := cb.currentRouteDecision()
			if liveRoute.Task != "" || liveRoute.Model != "" {
				if telemetry != nil {
					telemetry.Route = liveRoute
				}
			}
		}
		if telemetry != nil {
			attachSharedLoopTurn(telemetry, cb, loopResult.Usage, resp)
		}
		if onStreamDone != nil {
			onStreamDone()
		}
		log.Printf("[record-audio] shared: session UI opened user=%s platform=%s title=%q tc=%s source=record_audio",
			userID, platform, req.Title, tcID)
		return resp
	}
	// Unexpected rejection after ExecuteTool precheck (race on concurrent session).
	text := recordAudioUserFacingRejectText(out.Result, loopResult.Text, h.skillConfirmLang())
	// Keep tool-call/result pairing when we have a rewritten rejection.
	if cb == nil && tcID != "" && strings.TrimSpace(out.Result) != "" {
		h.saveConversationHistoryTimed(userID, pairedHistory, nil)
	} else if cb == nil && len(loopResult.HistoryDelta) > 0 {
		h.saveConversationHistoryTimed(userID, outHistory, nil)
	}
	resp := &IMAgentResponse{
		Text:           text,
		RequestID:      requestID,
		SessionKey:     userID,
		ResponseSource: "shared_agent_loop",
	}
	if telemetry != nil {
		attachSharedLoopTurn(telemetry, cb, loopResult.Usage, resp)
	}
	if onStreamDone != nil {
		onStreamDone()
	}
	return resp
}

// shouldSaveSharedLoopTerminalHistory rejects the generic terminal save when
// the shared core stopped mid-batch. In that state HistoryDelta includes an
// assistant tool-call declaration without every matching tool result; the
// pre-tool checkpoint is the only durable provider-valid representation.
func shouldSaveSharedLoopTerminalHistory(loopResult agent.LoopResult, cb *sharedAgentLoopCallbacks) bool {
	if len(loopResult.HistoryDelta) == 0 || loopResult.Error == "recovery_checkpoint_failed" {
		return false
	}
	return cb == nil || !cb.hasPendingToolBatch
}

// sharedLoopCheckpointIsFinishedWork reports that this turn's in-flight
// marker is not a crash. An empty error is a normal finish. A no-progress
// hard exit is a failed finish: the loop committed the paired batch before
// stopping, and the next message must not be offered as crash recovery.
// A declared deliverable that stayed empty is the same kind of finish: the
// turn ended incomplete on purpose. Ask-user and record-audio pauses are
// still open. required_effect_unsettled is not a finished plan. It is the
// end of this run, and sharedLoopRequiredEffectRunEnded retires the marker
// unless an external send is still unreviewed. Any other error keeps the marker.
func sharedLoopCheckpointIsFinishedWork(result agent.LoopResult) bool {
	if result.AskUser != nil || result.RecordAudio != nil {
		return false
	}
	return result.Error == "" || result.Error == agent.ErrNoProgress || result.Error == agent.ErrDeliverableUnassigned
}

// completeSharedInFlightIfSettled retires this turn's recovery marker when
// the host has settled the work, or when the loop returned on an open
// required effect and this run left no unreviewed external send. Conversation
// memory is optional on a handler; persistRecoveryCheckpoint treats a missing
// store as success, so the committed bit must be ignored unless the store is
// actually there.
func completeSharedInFlightIfSettled(h *IMMessageHandler, cb *sharedAgentLoopCallbacks, userID, runID string, loopResult agent.LoopResult, resp *IMAgentResponse, turnDelta, history []agent.ConversationEntry) {
	if h == nil || h.memory == nil || cb == nil || !cb.checkpointCommitted {
		return
	}
	settled := sharedLoopTurnSettled(loopResult, resp, cb) || sharedLoopMayCompleteMailboxMarker(loopResult, turnDelta, history) || sharedLoopHostSettledStaleModelError(loopResult, resp, cb, turnDelta)
	// A required effect still open is the end of this run, not the end of the
	// task. Release the lock only. Complete would also drop a same-run
	// recovery slot, and that slot is what the next turn resumes.
	if !settled && sharedLoopRequiredEffectRunEnded(loopResult, cb, turnDelta) {
		if err := h.memory.ReleaseInFlightRunLock(userID, runID); err != nil {
			log.Printf("[InFlightTask] shared required-effect lock release failed user=%q run=%q err=%v", userID, runID, err)
		}
		return
	}
	if !settled {
		return
	}
	if err := h.memory.CompleteInFlightCheckpointForRun(userID, runID); err != nil {
		log.Printf("[InFlightTask] shared normal cleanup flush failed user=%q run=%q err=%v", userID, runID, err)
	}
}

// sharedLoopRequiredEffectRunEnded reports a loop that returned because a
// required effect was still open. The plan is unfinished. The run is not.
// The marker is cleared with the run. An ask-user pause, a batch that never
// committed, and an unreviewed external send in this turn stay open. An
// older mailbox row in the saved history does not keep this run's lock; the
// marker latch still does. A turn with no mailbox tool is not a mailbox
// settlement; that case is decided here.
func sharedLoopRequiredEffectRunEnded(result agent.LoopResult, cb *sharedAgentLoopCallbacks, turnDelta []agent.ConversationEntry) bool {
	if result.AskUser != nil || result.RecordAudio != nil || cb == nil {
		return false
	}
	if result.Error != "required_effect_unsettled" {
		return false
	}
	if cb.hasPendingToolBatch || cb.semanticDurabilityBlocked {
		return false
	}
	if turnLeavesExternalSendUnreviewed(turnDelta) {
		return false
	}
	return true
}

// sharedLoopTurnSettled decides whether this turn's durable recovery marker may
// be retired. It is evaluated after the response projection so that a loop stop
// the host itself resolved is not left behind as unfinished work.
//
// sharedLoopCheckpointIsFinishedWork keeps its meaning. The additional case is
// the required-effect hard exit the artifact-attach policy already declares
// stale: the host attached the file (the response error was cleared by that
// policy) and the plan no longer holds required work the turn never dispatched.
// The marker must follow that same outcome; otherwise the settled turn is
// recovered on the next message as an interrupted external send and refused.
// A cleared model-stream failure is not this function. It needs this turn's
// tool delta, and sharedLoopHostSettledStaleModelError decides it. The
// trajectory is not rewritten to success.
func sharedLoopTurnSettled(result agent.LoopResult, resp *IMAgentResponse, cb *sharedAgentLoopCallbacks) bool {
	if sharedLoopCheckpointIsFinishedWork(result) {
		return true
	}
	return result.AskUser == nil && result.RecordAudio == nil &&
		result.Error == "required_effect_unsettled" &&
		resp != nil && strings.TrimSpace(resp.Error) == "" &&
		!cb.RequiredEffectUnsettled()
}

// sharedLoopHostSettledStaleModelError reports a turn the host has already
// settled in the reply the user sees. The loop stopped on a model error, the
// artifact-attach policy cleared that error because the file is on the
// response, and the plan has no required effect left. Crash recovery must
// match that settled turn. The marker stays when the response still shows
// the error, when nothing was attached, when required work is open, or when
// this turn's own tool delta still has an external send whose result is not
// known. The trajectory keeps the model error.
func sharedLoopHostSettledStaleModelError(result agent.LoopResult, resp *IMAgentResponse, cb *sharedAgentLoopCallbacks, turnDelta []agent.ConversationEntry) bool {
	if result.AskUser != nil || result.RecordAudio != nil || resp == nil || cb == nil {
		return false
	}
	// A pending batch has an assistant tool call without its result. Artifact
	// projection refuses that state, so the host has not settled the reply.
	// Completing the marker here would drop a send that has not reported.
	if cb.hasPendingToolBatch || cb.semanticDurabilityBlocked {
		return false
	}
	if strings.TrimSpace(resp.Error) != "" || cb.RequiredEffectUnsettled() {
		return false
	}
	if !agentruntime.ShouldClearStaleErrorAfterArtifactAttach(result.Error) {
		return false
	}
	if !hostResponseCarriesProjectedArtifact(resp) {
		return false
	}
	return !turnLeavesExternalSendUnreviewed(turnDelta)
}

// turnLeavesExternalSendUnreviewed reports an external send in this turn's
// delta whose result is still unknown. A current-channel send_file commit is
// the file on this chat, so it does not keep the marker. An older turn's
// tools are not in this delta and do not settle or block this decision.
func turnLeavesExternalSendUnreviewed(entries []agent.ConversationEntry) bool {
	sawCurrentChannelCommit := false
	sawSendFileReplay := false
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		text := contentString(entry.Content)
		switch strings.ToLower(strings.TrimSpace(entry.ToolName)) {
		case "im_message", "send_to_im":
			return true
		case "send_file":
			if agent.CurrentChannelAttachCommitted(text) {
				sawCurrentChannelCommit = true
				continue
			}
			// The host refused to run send_file again. That refusal is not a
			// send. It leaves the turn only when a current-channel commit is
			// already in this delta. A denial alone can follow an external
			// send whose result is not the commit sentence.
			if agent.SendFileConsumedGrantDenial(text) {
				sawSendFileReplay = true
				continue
			}
			return true
		case "mailbox_send", "mailbox_delete":
			if !mailbox.ExternalMutationKnown(text) {
				return true
			}
		}
	}
	if sawSendFileReplay && !sawCurrentChannelCommit {
		return true
	}
	return false
}

// sharedLoopMayCompleteMailboxMarker is the mailbox half of turn-end cleanup.
// This turn's own mailbox results must be known, and the saved history must
// not still contain a transport-uncertain mailbox delivery. An earlier known
// refusal does not settle the marker. An earlier confirmation card does not
// keep it. An earlier transport-uncertain result does.
func sharedLoopMayCompleteMailboxMarker(result agent.LoopResult, turnDelta, history []agent.ConversationEntry) bool {
	if !mailboxRequiredSendResolvedLocally(result, turnDelta) {
		return false
	}
	return !mailboxUncertainMutationInHistory(history)
}

// mailboxUncertainMutationInHistory reports a mailbox_send or mailbox_delete
// result that may already have reached the server. A confirmation card is
// not that class.
func mailboxUncertainMutationInHistory(entries []agent.ConversationEntry) bool {
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(entry.ToolName)) {
		case "mailbox_send", "mailbox_delete":
			if mailbox.ExternalMutationUncertain(contentString(entry.Content)) {
				return true
			}
		}
	}
	return false
}

// mailboxRequiredSendResolvedLocally reports a required-effect stop whose
// mailbox_send and mailbox_delete results in this turn are all known.
// history is this turn's delta. A known refusal from an earlier turn does not
// settle a marker this turn still holds. The plan still failed, but nothing
// new was left in an unknown server state, so the in-flight marker must not
// become an interrupted review slot. A missing mailbox result, an uncertain
// result, an open confirmation, or any im_message / send_file / send_to_im
// result keeps the marker.
func mailboxRequiredSendResolvedLocally(result agent.LoopResult, history []agent.ConversationEntry) bool {
	if result.AskUser != nil || result.RecordAudio != nil || result.Error != "required_effect_unsettled" {
		return false
	}
	saw := false
	for _, entry := range history {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(entry.ToolName)) {
		case "im_message", "send_file", "send_to_im":
			return false
		case "mailbox_send", "mailbox_delete":
			saw = true
			if !mailbox.ExternalMutationKnown(contentString(entry.Content)) {
				return false
			}
		}
	}
	return saw
}

// interruptedSharedLoopResultResponse keeps the UI outcome aligned with the
// durable state for non-cancel terminal exits (argument validation, policy
// failures, hard-stop guards, and max rounds) that happen after a pre-tool
// checkpoint but before a complete batch commit. Returning the raw loop error
// would suggest ordinary retry even though recovery must begin from the saved
// provider-valid prefix and explicit review marker.
func (h *IMMessageHandler) interruptedSharedLoopResultResponse(
	userText string,
	loopResult agent.LoopResult,
	requestID string,
	telemetry *agentLoopTelemetry,
	onStreamDone StreamDoneCallback,
	cb *sharedAgentLoopCallbacks,
) *IMAgentResponse {
	resp := h.interruptedSharedLoopExitResponse(userText)
	resp.RequestID = requestID
	if cb != nil {
		resp.SessionKey = cb.userID
	}
	resp.ResponseSource = "shared_agent_loop"
	resp.HardExit = true
	if loopResult.Usage.InputTokens > 0 || loopResult.Usage.OutputTokens > 0 {
		resp.InputTokens = loopResult.Usage.InputTokens
		resp.OutputTokens = loopResult.Usage.OutputTokens
		resp.TotalTokens = loopResult.Usage.TotalTokens()
		resp.CacheReadTokens = loopResult.Usage.CachedTokens
		resp.CacheWriteTokens = loopResult.Usage.CacheWriteTokens
		resp.EstCostRMB = loopResult.Usage.EstCostRMB
	}
	if telemetry != nil {
		if cb != nil {
			if route := cb.currentRouteDecision(); route.Task != "" || route.Model != "" {
				telemetry.Route = route
			}
		}
		attachSharedLoopTurn(telemetry, cb, loopResult.Usage, resp)
	}
	if onStreamDone != nil {
		onStreamDone()
	}
	return resp
}

// sharedInteractivePausePersistenceFailureResponse fails closed when the
// paired interactive history cannot be committed with the run-owned recovery
// marker. Showing a card here would invite a reply that the process cannot
// safely associate with durable history after a restart.
func (h *IMMessageHandler) sharedInteractivePausePersistenceFailureResponse(
	userID, requestID string,
	telemetry *agentLoopTelemetry,
	onStreamDone StreamDoneCallback,
	cb *sharedAgentLoopCallbacks,
) *IMAgentResponse {
	resp := &IMAgentResponse{
		Text:           "无法安全保存本次交互进度，已停止打开交互卡片。请重试；若应用已退出，请重启后从恢复任务继续。",
		Error:          "recovery_checkpoint_failed",
		RequestID:      requestID,
		SessionKey:     userID,
		ResponseSource: "shared_agent_loop",
	}
	if cb != nil && telemetry != nil {
		if route := cb.currentRouteDecision(); route.Task != "" || route.Model != "" {
			telemetry.Route = route
		}
	}
	if telemetry != nil {
		telemetry.Attach(resp)
	}
	if onStreamDone != nil {
		onStreamDone()
	}
	return resp
}

// finalizeSharedLoopAskUser records the shared loop's interactive question as
// a terminal UI response. The core loop deliberately returns before appending
// a synthetic tool result, so this helper must not turn the pause into a
// recoverable in-flight task or ask the model to replay it.
func (h *IMMessageHandler) finalizeSharedLoopAskUser(
	userID string,
	loopResult agent.LoopResult,
	requestID string,
	telemetry *agentLoopTelemetry,
	onStreamDone StreamDoneCallback,
	cb *sharedAgentLoopCallbacks,
	recorder *TrajectoryRecorder,
	baseResponse *IMAgentResponse,
) *IMAgentResponse {
	if recorder != nil {
		recorder.SetKind("shared")
		recorder.RecordLoopResult(loopResult)
		tcID := strings.TrimSpace(loopResult.PauseToolCallID)
		if tcID == "" {
			tcID = toolCallIDFromHistoryDeltaByName(loopResult.HistoryDelta, "ask_user")
		}
		content := strings.TrimSpace(sharedLoopUserFacingText(loopResult.Text))
		if content == "" {
			content = agent.FormatAskUserForDisplayLang(loopResult.AskUser, h.skillConfirmLang())
		}
		recorder.RecordEarlyStopToolResult(tcID, "ask_user", content)
	}
	resp := baseResponse
	if resp == nil {
		resp = &IMAgentResponse{Text: sharedLoopUserFacingText(loopResult.Text), ResponseSource: imResponseSourceAskUser.String()}
	}
	if strings.TrimSpace(resp.Text) == "" {
		resp.Text = sharedLoopUserFacingText(loopResult.Text)
	}
	resp.Reasoning = sharedLoopDisplayReasoning(loopResult)
	resp.RequestID = requestID
	resp.SessionKey = userID
	resp.ResponseSource = imResponseSourceAskUser.String()
	if loopResult.Usage.InputTokens > 0 || loopResult.Usage.OutputTokens > 0 {
		resp.InputTokens = loopResult.Usage.InputTokens
		resp.OutputTokens = loopResult.Usage.OutputTokens
		resp.TotalTokens = loopResult.Usage.TotalTokens()
		resp.CacheReadTokens = loopResult.Usage.CachedTokens
		resp.CacheWriteTokens = loopResult.Usage.CacheWriteTokens
		resp.EstCostRMB = loopResult.Usage.EstCostRMB
		if telemetry != nil {
			telemetry.LastLLMInputTokens = loopResult.Usage.InputTokens
			telemetry.LastLLMOutputTokens = loopResult.Usage.OutputTokens
			telemetry.LastLLMCacheReadTokens = loopResult.Usage.CachedTokens
			telemetry.LastLLMCacheWriteTokens = loopResult.Usage.CacheWriteTokens
		}
	}
	if cb != nil && telemetry != nil {
		if route := cb.currentRouteDecision(); route.Task != "" || route.Model != "" {
			telemetry.Route = route
		}
	}
	if telemetry != nil {
		attachSharedLoopTurn(telemetry, cb, loopResult.Usage, resp)
	}
	if onStreamDone != nil {
		onStreamDone()
	}
	return resp
}

// toolCallIDFromHistoryDeltaByName finds the last assistant tool_call whose
// function name matches (case-insensitive). Safer multi-tool fallback than
// "last id in batch" when PauseToolCallID is missing.
func toolCallIDFromHistoryDeltaByName(delta []agent.ConversationEntry, toolName string) string {
	want := strings.ToLower(strings.TrimSpace(toolName))
	if want == "" {
		return ""
	}
	for i := len(delta) - 1; i >= 0; i-- {
		if delta[i].Role != "assistant" || delta[i].ToolCalls == nil {
			continue
		}
		found := ""
		for _, tc := range extractNamedToolCallsForShared(delta[i].ToolCalls) {
			if strings.ToLower(tc.Name) == want && tc.ID != "" {
				found = tc.ID // prefer last match within the batch
			}
		}
		if found != "" {
			return found
		}
	}
	return ""
}

type namedToolCallID struct {
	ID   string
	Name string
}

// extractNamedToolCallsForShared extracts id+name pairs from assistant ToolCalls.
func extractNamedToolCallsForShared(toolCalls interface{}) []namedToolCallID {
	if arr, ok := toolCalls.([]interface{}); ok {
		out := make([]namedToolCallID, 0, len(arr))
		for _, item := range arr {
			m, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			id, _ := m["id"].(string)
			name := ""
			if fn, ok := m["function"].(map[string]interface{}); ok {
				name, _ = fn["name"].(string)
			}
			if id != "" || name != "" {
				out = append(out, namedToolCallID{ID: id, Name: name})
			}
		}
		return out
	}
	// Typed slice (e.g. []llm.ToolCall) — JSON round-trip.
	type fn struct {
		Name string `json:"name"`
	}
	type call struct {
		ID       string `json:"id"`
		Function fn     `json:"function"`
	}
	data, err := json.Marshal(toolCalls)
	if err != nil {
		return nil
	}
	var calls []call
	if json.Unmarshal(data, &calls) != nil {
		return nil
	}
	out := make([]namedToolCallID, 0, len(calls))
	for _, c := range calls {
		if c.ID != "" || c.Function.Name != "" {
			out = append(out, namedToolCallID{ID: c.ID, Name: c.Function.Name})
		}
	}
	return out
}

// appendUniqueStrings appends values not already present (order-preserving).
func appendUniqueStrings(dst []string, values ...string) []string {
	return agentruntime.AppendUniqueStrings(dst, values...)
}

func (c *sharedAgentLoopCallbacks) ExecuteToolStructured(name, argsJSON string) agent.ToolExecutionResult {
	if c != nil {
		setComputerUseTurnVision(c.llmCfg.SupportsVision)
		owner := computerUseOwnerFromLoop(c.loopCtx, c.userID)
		setComputerUseOwner(owner)
		pushComputerUseCallOwner(owner)
		defer popComputerUseCallOwner()
	}
	text := c.ExecuteTool(name, argsJSON)
	result := attachPendingComputerUseModelImage(classifySharedLoopToolResult(name, text))
	return c.applyLegacyToolExecutionOutcome(name, result)
}

func classifySharedLoopToolText(text string) agent.ToolExecutionResult {
	return classifySharedLoopToolResult("", text)
}

// classifySharedLoopToolResult keeps a landed goal result successful when the
// body quotes 执行失败 or an approval sentence. System rejections and
// unknown-tool text still use the generic classifier. The approval check stays
// behind the goal name so a saved plan can quote that sentence.
func classifySharedLoopToolResult(name, text string) agent.ToolExecutionResult {
	if strings.EqualFold(strings.TrimSpace(name), "goal") {
		return agentruntime.GoalToolExecutionResult(text)
	}
	if isRegisteredToolApprovalWaitText(text) {
		return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeError}
	}
	// A query payload is one JSON line. The generic classifier treats "失败:"
	// anywhere on that line as a failed tool, so a cell burns the no-progress
	// stop. A returned row count is a successful read. Adapter rejections
	// never carry one, and an approval wait was already handled above.
	if legacySQLDatabaseToolName(name) && legacySQLReadBodySucceeded(text) {
		return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK}
	}
	return agentruntime.ToolTextResult(text)
}

func (c *sharedAgentLoopCallbacks) RepairStoredToolCallArguments(argsJSON string) (string, string, bool) {
	if c == nil {
		return "", "", false
	}
	reader, legacy := c.argumentSpillSessions()
	return recoverStoredArgumentHandle(argsJSON, reader, legacy)
}

// argumentSpillSessions is the directory read_tool_result opens, then the
// conversation user id. Result spills already use the policy owner. Argument
// spills written before that alignment used the user id.
func (c *sharedAgentLoopCallbacks) argumentSpillSessions() (reader, legacy string) {
	if c == nil {
		return "", ""
	}
	legacy = c.userID
	reader = c.userID
	if c.handler != nil {
		reader = c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	}
	return reader, legacy
}

func (c *sharedAgentLoopCallbacks) ToolCallArgumentNote(callID string) string {
	if c == nil {
		return ""
	}
	return c.argumentSpills.get(callID)
}

func (c *sharedAgentLoopCallbacks) ProjectToolCallArguments(conversation []interface{}, history []agent.ConversationEntry, call llm.ToolCall) ([]interface{}, []agent.ConversationEntry) {
	if c == nil || c.handler == nil {
		return conversation, history
	}
	var note string
	reader, legacy := c.argumentSpillSessions()
	conversation, history, note = c.handler.projectOversizedToolCallArguments(conversation, history, call, reader, legacy, call.ID, nil)
	c.argumentSpills.remember(call.ID, note)
	return conversation, history
}

// ProjectToolResult implements agent.ToolResultProjector. It uses the shared
// surface-aware projector so closed tool surfaces never emit read_tool_result
// instructions when read_tool_result is not exposed.
func (c *sharedAgentLoopCallbacks) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	sessionKey := ""
	contextTokens := 0
	var exposedTools []map[string]interface{}
	if c != nil {
		sessionKey = c.userID
		contextTokens = c.llmCfg.EffectiveContextTokens()
		exposedTools = c.tools
		if c.handler != nil {
			sessionKey = c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
		}
	}
	return projectAgentLoopToolResult(name, sessionKey, result.Result, contextTokens, exposedTools)
}

// runtimeEventsLive reports a sink that can accept Emit. A nil pointer stored
// in the interface is absent. The answer is fixed for this callback, so the
// token path does not repeat the check.
func (c *sharedAgentLoopCallbacks) runtimeEventsLive() bool {
	c.eventsOnce.Do(func() {
		c.eventsLive = !agentruntime.EventSinkAbsent(c.events)
	})
	return c.eventsLive
}

func (c *sharedAgentLoopCallbacks) emitRuntimeEvent(eventType string, payload map[string]any) {
	if c == nil || !c.runtimeEventsLive() {
		return
	}
	ordinal := c.nextEventSequence()
	event := agentruntime.Event{
		SchemaVersion: agentruntime.ContractVersion,
		EventID:       fmt.Sprintf("%s:%s:%d", c.eventScope.RunID, eventType, ordinal),
		Type:          eventType,
		Scope:         c.eventScope,
		RunID:         c.eventScope.RunID,
		Sequence:      ordinal,
		Payload:       payload,
	}
	if err := c.events.Emit(context.Background(), event); err != nil {
		c.recordRuntimeEventError(err)
		log.Printf("[agent-loop] runtime event sink type=%s run=%s: %v", eventType, c.eventScope.RunID, err)
	}
}

func (c *sharedAgentLoopCallbacks) recordRuntimeEventError(err error) {
	if c == nil || err == nil {
		return
	}
	c.eventErrMu.Lock()
	if c.eventErr == nil {
		c.eventErr = err
	}
	c.eventErrMu.Unlock()
}

func (c *sharedAgentLoopCallbacks) runtimeEventError() error {
	if c == nil {
		return nil
	}
	c.eventErrMu.Lock()
	defer c.eventErrMu.Unlock()
	return c.eventErr
}

func (c *sharedAgentLoopCallbacks) nextEventSequence() uint64 {
	if c == nil {
		return 0
	}
	if c.eventSequence != nil {
		return c.eventSequence.Add(1)
	}
	return c.eventOrdinal.Add(1)
}

func emitRuntimeEventToSink(sink agentruntime.EventSink, scope agentruntime.Scope, eventType string, payload map[string]any, sequence ...*atomic.Uint64) error {
	if agentruntime.EventSinkAbsent(sink) {
		return nil
	}
	sequenceNumber := nextEventSequenceValue(sequence)
	event := agentruntime.Event{
		SchemaVersion: agentruntime.ContractVersion,
		EventID:       fmt.Sprintf("%s:%s:%d", scope.RunID, eventType, sequenceNumber),
		Type:          eventType,
		Scope:         scope,
		RunID:         scope.RunID,
		Sequence:      sequenceNumber,
		Payload:       payload,
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		// Legacy GUI callbacks are fire-and-forget. Preserve that contract while
		// making sink failures visible to the host logger for diagnostics.
		log.Printf("[agent-loop] runtime event sink type=%s run=%s: %v", eventType, scope.RunID, err)
		return err
	}
	return nil
}

func nextEventSequenceValue(sequence []*atomic.Uint64) uint64 {
	if len(sequence) == 0 || sequence[0] == nil {
		return 0
	}
	return sequence[0].Add(1)
}

func (c *sharedAgentLoopCallbacks) OnToken(delta string) {
	if c == nil {
		return
	}
	// A desktop turn with no host sink stores only the chat projection. Building
	// an event for each delta, then unwrapping that same string, is the whole
	// cost of the token path. A host sink still receives the event.
	if sink, ok := c.events.(*runtimeEventProjectionSink); ok {
		if sink != nil && sink.onToken != nil && delta != "" {
			sink.onToken(delta)
		}
		return
	}
	c.emitRuntimeEvent(agentruntime.EventAssistantDelta, map[string]any{"delta": delta})
}

// OnAssistantResponse implements agent.AssistantResponseObserver. Legacy
// workflow turns accumulate every no-tool assistant response into
// LoopContext.WorkflowDocBuffer before post-loop capture records it and the V2
// machine emits the resulting phase/progress transition. Tool-call rounds are
// process narration and stay out of the phase output.
func (c *sharedAgentLoopCallbacks) OnAssistantResponse(content string, hasToolCalls bool, iteration int) {
	_ = iteration
	if c == nil || c.loopCtx == nil || !c.loopCtx.WorkflowAgentLoop || hasToolCalls {
		return
	}
	cleaned := stripThinkingTags(content)
	if c.loopCtx.WorkflowDocPhase {
		cleaned = v2.SanitizePhaseOutput(c.loopCtx.WorkflowPhaseID, content)
		c.workflowDocLastLen = len([]rune(strings.TrimSpace(cleaned)))
		c.workflowDocLastComplete = workflowDocTextLooksComplete(c.loopCtx.WorkflowPhaseID, strings.TrimSpace(cleaned))
		if !c.workflowDocLastComplete {
			cleaned = ""
		}
	}
	if cleaned == "" {
		return
	}
	if c.loopCtx.WorkflowDocBuffer.Len() > 0 {
		c.loopCtx.WorkflowDocBuffer.WriteString("\n\n")
	}
	c.loopCtx.WorkflowDocBuffer.WriteString(cleaned)
}

// ensureInFlightLeaseRefresh starts one background refresh for this turn.
// It runs off the token path so a long model call or a silent tool still
// counts as the owner being alive, without taking the conversation lock on
// every delta.
func (c *sharedAgentLoopCallbacks) ensureInFlightLeaseRefresh() {
	if c == nil || c.leaseStop == nil || c.handler == nil || c.handler.memory == nil {
		return
	}
	runID := strings.TrimSpace(c.checkpointRunID)
	if runID == "" {
		return
	}
	memory := c.handler.memory
	userID := c.userID
	stop := c.leaseStop
	c.leaseOnce.Do(func() {
		startInFlightLeaseRefresh(stop, memory, userID, runID)
	})
}

// OnLLMNewRound implements agent.LLMRoundNotifier. A live-steer replacement
// uses the same stream-generation boundary as an ordinary next tool round.
func (c *sharedAgentLoopCallbacks) OnLLMNewRound() {
	if c == nil {
		return
	}
	if c.runtimeEventsLive() {
		c.emitRuntimeEvent(agentruntime.EventTurnStarted, nil)
		return
	}
	if c.onNewRound != nil {
		c.onNewRound()
	}
}

func (c *sharedAgentLoopCallbacks) OnProgress(text string) {
	if c != nil && c.runtimeEventsLive() {
		c.emitRuntimeEvent(agentruntime.EventProgress, map[string]any{"text": text})
		return
	}
	if c == nil {
		return
	}
	if c.onProgress != nil {
		c.onProgress(text)
	}
}

func (c *sharedAgentLoopCallbacks) OnToolCall(name string) {
	// Keep the existing UI behavior (no textual progress) while publishing the
	// transport-neutral event for hosts that opt into the shared sink.
	c.emitRuntimeEvent(agentruntime.EventToolCall, map[string]any{"name": name})
}

func (c *sharedAgentLoopCallbacks) OnToolResult(name string) {
	// Result payloads are emitted from OnToolExecuted, which is the callback
	// carrying the canonical result and success flag. Keep this hook silent to
	// avoid duplicate events on loop implementations that invoke both hooks.
	_ = name
}

// OnToolExecuted implements agent.LoopHooks for mid-loop model escalation.
func (c *sharedAgentLoopCallbacks) OnToolExecuted(name, argsJSON, result string, success bool) {
	c.emitRuntimeEvent(agentruntime.EventToolResult, map[string]any{"name": name, "result": result, "success": success})
	if c == nil {
		return
	}
	c.toolCalls++
	// A call that reached the engine, including a failed one, is not run
	// again by the host ladder. memory_recall and knowledge_search are the
	// library reads and do not count as the network or the PDF.
	switch strings.TrimSpace(name) {
	case "web_search":
		c.contentRetrievalWebSearchTried = true
	case "generate_pdf":
		c.contentRetrievalPDFTried = true
	}
	if c.codingWorkflowImplementationConstraintActive() && classifyAgentToolKind(name) == agentToolKindDelegateTask {
		var args struct {
			Agent string `json:"agent"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err == nil && strings.TrimSpace(args.Agent) == "coding_workflow" {
			if success {
				c.codingWorkflowDelegateDone = true
			} else {
				// A terminally failed handoff is still the handoff attempt this
				// phase exists to make. Legacy lets the failure report finalize;
				// the semantic one-shot grant is already consumed, so nudging
				// the model to delegate again would demand an impossible call
				// and replace the honest failure with a wrong tooling error.
				c.codingWorkflowDelegateFailed = true
			}
		}
	}
	// Mirror processSkillPreferenceToolExecutions's release conditions on the
	// shared loop: a required market-search call, or a failed run_skill/
	// get_skill_run/search_and_install_skill, discharges this turn's forced
	// skill preference. The latch lives on the loop context so the next
	// request-boundary posture recompute honors it instead of re-narrowing
	// the surface.
	if c.loopCtx != nil && c.phase.ForceSkillPreference {
		kind := classifyAgentToolKind(name)
		searchAttempted := c.phase.SkillMode == skillPreferenceRemoteRequired && kind.IsSkillSearchTool()
		skillToolFailed := !success && (kind == agentToolKindRunSkill || kind == agentToolKindGetSkillRun || kind == agentToolKindSearchAndInstallSkill)
		if searchAttempted || skillToolFailed {
			c.loopCtx.noteSkillPreferenceReleased()
		}
	}
	c.maybeEscalateAfterTools()
}

// OnToolBatchStarting implements agent.ToolBatchStarter. It durably records
// the last provider-valid history prefix before a tool begins. The supplied
// delta intentionally contains an unpaired assistant declaration, so it is
// evidence only and must not be persisted as conversation history. The core
// loop labels a mutating or unknown batch external_uncertain because a process
// crash may occur after the tool has changed state but before a result can be
// paired. A batch of known read-only tools is labeled none.
func (c *sharedAgentLoopCallbacks) OnToolBatchStarting(delta []agent.ConversationEntry, meta agent.ToolBatchMetadata) error {
	if c != nil && len(delta) > 0 {
		c.semanticHoldDependantIssue = true
	}
	if c != nil {
		c.noteDiscoveryBatchProbe(delta)
	}
	if c == nil || c.handler == nil || len(delta) == 0 {
		return nil
	}
	// Do not persist delta here. At this point it contains an assistant
	// tool_calls message without matching tool results and would make the
	// restored provider conversation invalid. LastToolName records the first
	// possible action without granting permission to replay it.
	entries := c.trimCheckpointHistory()
	err := c.handler.persistRecoveryCheckpoint(
		c.userID,
		c.userText,
		c.checkpointProject,
		c.checkpointRunID,
		entries,
		agent.InFlightCheckpoint{
			Sequence:        meta.Sequence,
			LastToolName:    meta.LastToolName,
			SideEffectState: meta.SideEffectState,
		},
	)
	if err != nil {
		c.semanticDurabilityBlocked = true
		log.Printf("[InFlightTask] shared pre-tool checkpoint failed user=%q run=%q seq=%d err=%v", c.userID, c.checkpointRunID, meta.Sequence, err)
		return err
	}
	// persistRecoveryCheckpoint returns nil when memory is missing. That is
	// not a commit: marking it committed made the turn-end flush call a nil
	// ConversationMemory and panic the shared loop.
	if c.handler.memory != nil {
		c.checkpointCommitted = true
	}
	c.hasPendingToolBatch = true
	c.ensureInFlightLeaseRefresh()
	return nil
}

// OnToolBatchAbandoned records that execution stopped before this batch was
// durably committed. It deliberately does not release a held semantic
// dependant: cancellation, validation failure and hard stops retain the
// recoverable pre-tool checkpoint, while interactive pauses release only after
// their paired history and marker transition have committed in the host.
func (c *sharedAgentLoopCallbacks) OnToolBatchAbandoned(meta agent.ToolBatchMetadata) {
	_ = meta
	if c != nil && c.loopCtx != nil {
		c.loopCtx.setDiscoveryBatchPendingSearch(0)
	}
}

// noteDiscoveryBatchProbe records tools_search calls this assistant message
// declared and has not run. A dispatch ordered ahead of them must not start
// the worker: the handoff fence would drop the search, and the miss would
// never close that worker.
func (c *sharedAgentLoopCallbacks) noteDiscoveryBatchProbe(delta []agent.ConversationEntry) {
	if c == nil || c.loopCtx == nil {
		return
	}
	if !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		c.loopCtx.setDiscoveryBatchPendingSearch(0)
		return
	}
	n := 0
	for _, entry := range delta {
		n += countToolCallsByName(entry.ToolCalls, semanticToolsSearchName)
	}
	c.loopCtx.setDiscoveryBatchPendingSearch(n)
}

func countToolCallsByName(calls interface{}, name string) int {
	name = strings.TrimSpace(name)
	if name == "" || calls == nil {
		return 0
	}
	n := 0
	switch arr := calls.(type) {
	case []llm.ToolCall:
		for _, call := range arr {
			if strings.TrimSpace(call.Function.Name) == name {
				n++
			}
		}
	case []interface{}:
		for _, item := range arr {
			call, ok := item.(llm.ToolCall)
			if ok && strings.TrimSpace(call.Function.Name) == name {
				n++
			}
		}
	}
	return n
}

// OnToolBatchCommitted implements agent.ToolBatchCommitter. RunLoop invokes it
// after the entire assistant tool-call batch and every paired tool result have
// been appended to HistoryDelta. A persistence error is returned to RunLoop so
// it stops before executing a following batch with further side effects.
func (c *sharedAgentLoopCallbacks) OnToolBatchCommitted(delta []agent.ConversationEntry, meta agent.ToolBatchMetadata) error {
	if c != nil && c.loopCtx != nil {
		c.loopCtx.setDiscoveryBatchPendingSearch(0)
	}
	if c == nil || c.handler == nil || len(delta) == 0 {
		// No persisted complete batch exists on this path, so it cannot publish
		// authority derived from the batch. The optional callback remains a no-op
		// for compatibility, but semantic dependant issuance stays fail-closed.
		return nil
	}
	c.checkpointHistory = append(c.checkpointHistory, delta...)
	entries := c.trimCheckpointHistory()
	err := c.handler.persistRecoveryCheckpoint(
		c.userID,
		c.userText,
		c.checkpointProject,
		c.checkpointRunID,
		entries,
		agent.InFlightCheckpoint{
			Sequence:        meta.Sequence,
			LastToolName:    meta.LastToolName,
			SideEffectState: meta.SideEffectState,
		},
	)
	if err != nil {
		c.semanticDurabilityBlocked = true
		log.Printf("[InFlightTask] shared checkpoint failed user=%q run=%q seq=%d err=%v", c.userID, c.checkpointRunID, meta.Sequence, err)
		return err
	}
	// A nil memory store reports success without writing. Do not retire a
	// marker that was never stored; the flush below would nil-deref.
	if c.handler.memory != nil {
		c.checkpointCommitted = true
	}
	c.hasPendingToolBatch = false
	c.ensureInFlightLeaseRefresh()
	// A dependant becomes model-visible only after the complete paired batch is
	// durably checkpointed. Releasing before persistRecoveryCheckpoint succeeds
	// would expose authority derived from a batch that recovery still treats as
	// externally uncertain.
	c.releaseSemanticDependantIssue()
	return nil
}

// trimCheckpointHistory bounds synchronous checkpoint files during long tool
// loops. The kept tail is still group-aligned, and dropped work is replaced
// with a provider-valid handoff instead of disappearing. The handoff is
// deterministic: checkpoint writes stay on the tool path and do not call a model.
func (c *sharedAgentLoopCallbacks) trimCheckpointHistory() []agent.ConversationEntry {
	if c == nil {
		return nil
	}
	maxEntries := agent.MaxConversationTurns
	if historyHasSubstantialToolLoop(c.checkpointHistory) {
		maxEntries = 180
	}
	trimmed := trimHistoryWithSummaryPrecomputed(
		c.checkpointHistory, nil, nil,
		maxEntries, agent.MaxMemoryTokenEstimate, 0,
		confirmationOriginalTexts(c.handler, c.userID),
	)
	c.checkpointHistory = providerValidCheckpointHistory(trimmed)
	return c.checkpointHistory
}

func providerValidCheckpointHistory(entries []agent.ConversationEntry) []agent.ConversationEntry {
	if len(entries) == 0 {
		return entries
	}
	out := make([]agent.ConversationEntry, 0, len(entries)+1)
	for i, entry := range entries {
		if !isCompactionSeparator(entry) {
			out = append(out, entry)
			continue
		}
		if agent.HandoffMemoAll() {
			text, _ := entry.Content.(string)
			if strings.Contains(text, "<handoff-memo>") {
				entry.Role = "user"
				entry.Content = text
				out = append(out, entry)
				continue
			}
		}
		entry.Role = "user"
		entry.Content = visibleCheckpointHandoff(entry)
		out = append(out, entry)
		nextRole := ""
		if i+1 < len(entries) {
			nextRole = entries[i+1].Role
		}
		if nextRole != "assistant" && nextRole != "tool" {
			out = append(out, agent.ConversationEntry{
				Role:    "assistant",
				Content: "好的，我已了解之前的工作摘要。",
			})
		}
	}
	return out
}

func isCompactionSeparator(entry agent.ConversationEntry) bool {
	if entry.CompactionID != "" {
		return true
	}
	text, ok := entry.Content.(string)
	return ok && entry.Role == "system" && strings.Contains(text, compactionPlaceholder)
}

func visibleCheckpointHandoff(entry agent.ConversationEntry) string {
	const maxVisibleCheckpointRunes = 4000
	text, _ := entry.Content.(string)
	// Include the carried previous summary as well as the newly dropped
	// section. The previous part is otherwise only in CompactionSource,
	// which is not sent to the model. Checkpoint saves run on every tool
	// batch, so the same source must not be appended twice and must remain
	// strictly bounded so raw un-summarized dumps never bloat the prompt.
	extra := pendingCompactionMaterial(entry.CompactionSource)
	if extra == "" || strings.Contains(text, extra) {
		return capCompactionText(text, maxVisibleCheckpointRunes)
	}
	if strings.TrimSpace(text) == "" {
		return capCompactionText(extra, maxVisibleCheckpointRunes)
	}
	return capCompactionText(text+"\n\n"+extra, maxVisibleCheckpointRunes)
}

func (c *sharedAgentLoopCallbacks) OnEmptyResponse(iteration int) bool {
	_ = iteration
	return false
}

func (c *sharedAgentLoopCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if c == nil || c.handler == nil {
		return nil
	}
	// Snapshot before draining. If steering lands at any point after this read
	// (including while the pending bag is being drained), its newer revision
	// remains visible to LLMReplanRequested and cannot be mistaken for content
	// already incorporated into this request.
	processedRevision := int64(0)
	processedSteerRevision := int64(0)
	if c.loopCtx != nil {
		processedRevision, processedSteerRevision = c.loopCtx.SteerSnapshot()
	}
	next, injected, guide := c.handler.appendPendingSteerInjections(c.userID, conversation, 0)
	if c.loopCtx != nil {
		c.llmReplanRevision.Store(processedRevision)
		c.llmSteerRevision.Store(processedSteerRevision)
	}
	if injected == "" {
		next = conversation
	} else if guide != "" {
		// Only the user's own steer is a new classification input. A host
		// supplement in the same drain must not widen the grant.
		c.admitLiveSteerIntoPlan(guide)
		if prompt := c.PetitionSystemPrompt(); prompt != "" {
			replaceConversationSystemMessage(next, prompt)
		}
	}
	effectiveLimit := c.llmCfg.EffectiveContextTokens()
	if !c.firstRequestBudgetApplied {
		c.firstRequestBudgetApplied = true
		toolsTokens := agent.EstimateToolsTokens(c.tools)
		beforeTokens := estimateConversationTokens(next) + toolsTokens
		// The latency budget exists to keep an over-window turn's first request
		// small. A conversation that already fits the provider window keeps the
		// normal limit: it must not lose middle history (e.g. the user's earlier
		// requirements) to the latency cap, and trimConversation leaves it
		// untouched, so no checkpoint spill I/O is paid either. The estimate
		// matches trimConversation's own arithmetic (Σ estimateSingleMsgTokens),
		// so the guard and the trim cannot disagree.
		limit, budgeted := firstRequestCompactionLimit(effectiveLimit, beforeTokens, next, c.tools)
		compacted := c.handler.compactAgentLoopConversation(c.loopCtx, c.userID, next, c.tools, limit, toolsTokens)
		c.noteContextCheckpointReader(compacted)
		if budgeted {
			afterTokens := estimateConversationTokens(compacted) + toolsTokens
			if afterTokens < beforeTokens {
				loopID := ""
				if c.loopCtx != nil {
					loopID = c.loopCtx.ID
				}
				log.Printf("[first-request-budget] loop=%q before~=%d after~=%d limit=%d normal_limit=%d tools=%d",
					loopID, beforeTokens, afterTokens, limit, effectiveLimit, len(c.tools))
			}
		}
		if injected == "" && sameConversationElements(compacted, conversation) {
			return nil
		}
		return compacted
	}
	compacted := c.handler.compactAgentLoopConversation(c.loopCtx, c.userID, next, c.tools, effectiveLimit, agent.EstimateToolsTokens(c.tools))
	c.noteContextCheckpointReader(compacted)
	if injected == "" && sameConversationElements(compacted, conversation) {
		return nil
	}
	return compacted
}

func sameConversationElements(a, b []interface{}) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameConversationElement(a[i], b[i]) {
			return false
		}
	}
	return true
}

func sameConversationElement(a, b interface{}) bool {
	switch av := a.(type) {
	case map[string]interface{}:
		bv, ok := b.(map[string]interface{})
		return ok && reflect.ValueOf(av).Pointer() == reflect.ValueOf(bv).Pointer()
	case map[string]string:
		bv, ok := b.(map[string]string)
		return ok && reflect.ValueOf(av).Pointer() == reflect.ValueOf(bv).Pointer()
	default:
		return reflect.DeepEqual(a, b)
	}
}

// LLMReplanRequested implements agent.LLMReplanAware. RequestReplan cancels
// only the current model operation; corelib then starts another iteration and
// TransformConversation injects the user's live steering.
func (c *sharedAgentLoopCallbacks) LLMReplanRequested() bool {
	return c != nil && c.loopCtx != nil && c.loopCtx.ReplanRequestedSince(c.llmReplanRevision.Load())
}

// TryFinalizeLLMResponse implements agent.LLMFinalizationGuard. The same lock
// used by InjectGuideReference decides whether the final answer or the user's
// interruption wins; accepted steering can no longer be stranded after commit.
// The seal covers additive supplements as well as interruptive replans.
func (c *sharedAgentLoopCallbacks) TryFinalizeLLMResponse() bool {
	return c == nil || c.loopCtx == nil || c.loopCtx.TrySealReplans(c.llmSteerRevision.Load())
}

func (c *sharedAgentLoopCallbacks) maybeEscalateAfterTools() {
	if c == nil || c.escalated || c.handler == nil || c.toolCalls == 0 {
		return
	}
	// A governed light lookup must stay on its grant-bound surface and light
	// fence. Promoting to the reasoning model after web_search caused the
	// full-agent prompt to be swapped in, and the model then asked the user
	// to re-authorize write_file/web_fetch that this turn cannot run.
	if c.semanticLightLookup() {
		return
	}
	// Only escalate light initial routes.
	light := c.route.Task == string(llm.TaskFast) ||
		c.route.Task == string(llm.TaskSummary) ||
		c.route.Task == string(llm.TaskIntent) ||
		c.route.Source == "aux"
	if !light {
		return
	}
	before := c.llmCfg
	upgraded := c.handler.escalateRoleConfig(c.roleBase, c.llmCfg)
	if !llmRoleEscalationChanged(before, upgraded) {
		return
	}
	c.llmCfg = upgraded
	c.route.Task = string(llm.TaskReasoning)
	c.route.Source = "escalate"
	c.route.Model = upgraded.Model
	c.route.Provider = upgraded.ProviderName
	c.route.Reason = "tools requested after light turn (shared loop)"
	c.route.Escalated = true
	c.escalated = true
	// Rebuilding the system prompt on a hint-only Hub upgrade swapped the
	// full-agent prompt into a turn that was still on the same endpoint.
	if llmRoleRequestIdentityChanged(before, upgraded) {
		c.surfaceRefreshPending = true
	}
	if c.handler.app != nil {
		c.handler.app.recordLastModelRoute(c.route)
	}
	log.Printf("[model-route] shared escalate provider=%s model=%s→%s hint=%s→%s",
		upgraded.ProviderName, before.Model, upgraded.Model, before.TaskTypeHint, upgraded.TaskTypeHint)
}

// RefreshAfterToolExecution records that the next request must observe updated
// policy/grant state. It may update the non-executable system prompt, but never
// renders definitions itself: BuildToolsForModelRequest is the only legacy
// renderer and runs at a real request boundary.
func (c *sharedAgentLoopCallbacks) RefreshAfterToolExecution(name string) bool {
	_ = name
	if c == nil {
		return false
	}
	if c.semanticSurface != nil {
		pending := c.surfaceRefreshPending
		c.surfaceRefreshPending = false
		// A semantic family owns its current exposure closure. Escalation may
		// refresh the prompt; light lookup must keep its fence. Either way the
		// loop must re-read BuildTools so consumed grants disappear.
		if pending && c.handler != nil && !c.semanticLightLookup() {
			intentText := semanticUserIntentText(c.userText)
			c.systemPrompt = ensureTurnGrantPromptFence(c.systemPromptWithTaskAnchor(c.refreshedSystemPrompt(agent.CompactQueryForEmbedding(intentText))), turnGrantClassification(c.semanticSurface))
			c.systemPrompt = ensureContentRetrievalOrderPrompt(c.systemPrompt, c.userText, semanticSurfaceIsModelDiscovery(c.semanticSurface), c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil)
			c.projectSemanticDirectoryPrompt()
			c.notePluginPromptGrants()
		}
		return true
	}
	if !c.surfaceRefreshPending || c.handler == nil {
		return false
	}
	c.surfaceRefreshPending = false
	c.systemPrompt = c.systemPromptWithTaskAnchor(c.refreshedSystemPrompt(agent.CompactQueryForEmbedding(semanticUserIntentText(c.userText))))
	c.notePluginPromptGrants()
	return true
}

// refreshedSystemPrompt rebuilds the full assistant prompt for a later round.
// A share discussion keeps the minimal prompt built for its turn: the host's
// memory, tasks, skills, and rules must not enter an answer readers receive.
func (c *sharedAgentLoopCallbacks) refreshedSystemPrompt(query string) string {
	if c == nil {
		return ""
	}
	if fileCompanionShareDiscussionUserID(c.userID) {
		return c.systemPrompt
	}
	return c.handler.buildSystemPromptWithMemory(query, false, c.loopCtx)
}

func (c *sharedAgentLoopCallbacks) systemPromptWithTaskAnchor(systemPrompt string) string {
	if c == nil {
		return systemPrompt
	}
	// A share discussion answer is published to readers. Host goal phases,
	// task anchors, and capability-extension paths belong to other work.
	if fileCompanionShareDiscussionUserID(c.userID) {
		return systemPrompt
	}
	// The host phase outranks the chat prompt. A continuation that only
	// appears in the user message is easy to answer in prose.
	if section := goalContinuationPhaseSection(c.userText); section != "" {
		systemPrompt = section + systemPrompt
	}
	if c.loopCtx != nil && strings.TrimSpace(c.loopCtx.capabilityExtensionReason) != "" {
		systemPrompt += "\n\n" + capabilityExtensionPrompt(c.loopCtx.capabilityExtensionReason, c.loopCtx.capabilityExtensionPaths, capabilityExtensionToolDefs(c.handler))
	}
	if !strings.Contains(systemPrompt, visualPreviewPromptSentence) {
		systemPrompt += "\n\n" + visualPreviewPromptSentence
	}
	return appendTaskIdentityAnchorPrompt(systemPrompt, c.taskAnchor)
}

func (c *sharedAgentLoopCallbacks) currentRouteDecision() modelRouteDecision {
	if c == nil {
		return modelRouteDecision{}
	}
	return c.route
}

func (c *sharedAgentLoopCallbacks) ShouldStop() bool {
	if c == nil || c.loopCtx == nil {
		return false
	}
	return c.loopCtx.IsCancelled()
}

// codingWorkflowImplementationConstraintActive mirrors
// shouldUseCodingWorkflowImplementationNoToolRecovery for the shared loop.
func (c *sharedAgentLoopCallbacks) codingWorkflowImplementationConstraintActive() bool {
	if c == nil || c.handler == nil || c.loopCtx == nil || !c.loopCtx.WorkflowAgentLoop || c.loopCtx.WorkflowDocPhase {
		return false
	}
	owner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
	if owner == "" {
		owner = c.userID
	}
	return c.handler.shouldConstrainCodingWorkflowImplementationMainLoop(owner)
}

// RoutedWorkStopNudge implements agent.RoutedWorkStopGuard. The coding
// workflow implementation phase still has to delegate: the main workflow
// agent is not a coding executor, so a tool-less close-out is redirected
// to the internal CodingSubAgent handoff. Any other turn stays quiet.
func (c *sharedAgentLoopCallbacks) RoutedWorkStopNudge() string {
	if c.codingWorkflowImplementationConstraintActive() {
		if c.codingWorkflowDelegateDone || c.codingWorkflowDelegateFailed {
			return ""
		}
		if c.codingWorkflowNoToolNudges >= maxConsecutiveNoTool {
			return ""
		}
		c.codingWorkflowNoToolNudges++
		if c.codingWorkflowNoToolNudges == 1 {
			return buildCodingWorkflowImplementationNoToolActionPrompt()
		}
		return buildCodingWorkflowImplementationNoToolStallRecoverPrompt(c.codingWorkflowNoToolNudges)
	}
	return ""
}

// UnresolvedRoutedWork implements agent.RoutedWorkStopOutcome. After the
// legacy-equivalent reminder budget is spent, a coding-workflow phase must
// end as a workflow tooling error rather than as direct main-agent
// implementation prose. Any other turn stays quiet.
func (c *sharedAgentLoopCallbacks) UnresolvedRoutedWork() string {
	if c.codingWorkflowImplementationConstraintActive() {
		if c.codingWorkflowDelegateDone || c.codingWorkflowDelegateFailed {
			return ""
		}
		// The nudge count is deliberately not a precondition. corelib stops
		// consulting the guard once the iteration or loop-nudge budget is spent,
		// so a turn that burned its iterations on read-only exploration and then
		// closed with prose reaches this outcome with zero nudges injected. That
		// turn still never delegated, and ending it as ordinary implementation
		// prose is exactly the false close-out this guard exists to reject.
		taskHint := ""
		if c.loopCtx != nil {
			taskHint = c.handler.pendingBackgroundTaskHint(c.loopCtx.StartedAt)
		}
		return buildCodingWorkflowImplementationToolingFailureText("the model repeatedly responded without calling delegate_task(agent=\"coding_workflow\")", taskHint)
	}
	return ""
}

// UnassignedDeliverables reports required outputs this turn has not finished.
// That is a bound skill's declared captures, and required file producers on
// the semantic plan. A document the host can already write from gathered
// evidence is assigned here, before the prose is allowed to count as
// completion. A skill with no declared capture is not a deliverable. A turn
// that is still inside a tool batch, a durability block, or an ask-user pause
// is not finishing, so both lists stay empty. A file plan whose optionality
// cannot be proved keeps its base file requirements closed; skill captures
// still count independently.
func (c *sharedAgentLoopCallbacks) UnassignedDeliverables(answer string) []string {
	return c.deliverableGapNames(true, answer)
}

// deliverableGapNames lists the same gaps as UnassignedDeliverables.
// flushGenerate writes a host-owned PDF when that file is the gap. The
// per-iteration reminder lists names and must not write.
func (c *sharedAgentLoopCallbacks) deliverableGapNames(flushGenerate bool, answer string) []string {
	if c == nil || c.hasPendingToolBatch || c.semanticDurabilityBlocked || c.skipHostAutoFileDelivery {
		return nil
	}
	skillMissing := c.unassignedSkillCaptures()
	if c.semanticSurface == nil || !planHasFileDeliverable(c.semanticSurface.plan) {
		return skillMissing
	}
	completed := completedWithSatisfiedFamilies(c.semanticSurface)
	var optional map[string]bool
	ok := c.semanticSurface.plan.ObligationsRecorded
	if !ok {
		optional, ok = semanticSurfaceOptionalNeeds(c.semanticSurface)
	}
	if !ok {
		missing := unassignedFileDeliverableNames(c.semanticSurface.plan, completed, nil)
		return mergeDeliverableNames(skillMissing, missing)
	}
	missing := unassignedFileDeliverableNames(c.semanticSurface.plan, completed, optional)
	if len(missing) == 0 {
		return skillMissing
	}
	if flushGenerate && fileDeliverableOpen(missing, "document.generate.file") {
		c.flushHostOwnedDocumentGenerate(&IMAgentResponse{Text: answer})
		missing = unassignedFileDeliverableNames(c.semanticSurface.plan, completed, optional)
	}
	return mergeDeliverableNames(skillMissing, missing)
}

func mergeDeliverableNames(first, second []string) []string {
	if len(first) == 0 {
		return second
	}
	if len(second) == 0 {
		return first
	}
	seen := make(map[string]bool, len(first)+len(second))
	out := make([]string, 0, len(first)+len(second))
	for _, name := range append(append([]string{}, first...), second...) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func fileDeliverableOpen(names []string, capability string) bool {
	for _, name := range names {
		if name == capability {
			return true
		}
	}
	return false
}

// RequiredEffectUnsettled reports required plan work this turn never
// dispatched. Prose is not execution evidence. Every unsettled state keeps the
// run open — pending, failed, running without a receipt, unmet, unknown —
// except a current-channel delivery whose receipt this turn's own response
// projection owns (see requiredEffectUnsettled). Optional selections never
// block completion.
func (c *sharedAgentLoopCallbacks) RequiredEffectUnsettled() bool {
	if c != nil && c.codingWorkflowImplementationConstraintActive() {
		// The closed implementation contract admits exactly one required
		// effect — the coding_workflow handoff — and legacy owns its stop
		// semantics end to end: the routed-work ladder corrects a model that
		// never delegates, and a terminally failed handoff finalizes as the
		// model's honest failure report (the failure itself is already
		// durable in the outcome record and the DAG). The generic unsettled
		// guard is consulted before that ladder and continues the loop
		// without injecting anything: before delegation it would burn the
		// model's prose stops in silence without ever delivering the
		// delegate_task prompt, and after a terminal failure it would
		// swallow the honest report twice and hard-exit with
		// required_effect_unsettled — a deviation from legacy in both
		// directions. Stop decisions in this phase belong to the ladder.
		return false
	}
	return requiredEffectUnsettled(c.hopRunSnapshot())
}

// EarlyStop implements agent.EarlyStopper. Two stop shapes: the daily LLM
// budget is an error stop; a semantic turn whose delivery completed with the
// plan exhausted is a clean, code-less stop that skips the closing LLM round
// trip (its only product is summary text; production 2026-08-26 burned ~65s
// retrying a 502 on that call after the PPT had already been delivered).
func (c *sharedAgentLoopCallbacks) EarlyStop() (stop bool, errCode, userText string) {
	if c == nil || c.handler == nil {
		return false, "", ""
	}
	blocked, msg := c.handler.checkDailyBudgetGate()
	if blocked {
		return true, "daily_llm_budget_exceeded", msg
	}
	// Workflow doc phases converge on document output, not on another tool
	// round. The observer above has captured the last committed response; stop
	// before paying for one more LLM request under the same two legacy
	// convergence conditions. Post-loop capture then records the accumulated
	// buffer and the workflow machine emits its normal phase transition events.
	if c.loopCtx != nil && c.loopCtx.WorkflowAgentLoop && c.loopCtx.WorkflowDocPhase {
		bufferText := strings.TrimSpace(c.loopCtx.WorkflowDocBuffer.String())
		bufferLen := len([]rune(bufferText))
		currentComplete := c.workflowDocLastLen >= 200 && c.workflowDocLastComplete
		accumulatedComplete := bufferLen >= 500 && workflowDocTextLooksComplete(c.loopCtx.WorkflowPhaseID, bufferText)
		if (currentComplete || accumulatedComplete) && bufferText != "" {
			return true, "", bufferText
		}
	}
	// A workflow review barrier is entry routing in the normal path, but the
	// state can also become WaitingConfirm while an already-running workflow
	// turn is iterating. Legacy stops feeding work tools in that state; the
	// shared loop must close the turn with the same barrier instead of letting
	// the model produce implementation prose outside the review gate.
	if c.loopCtx != nil && c.loopCtx.WorkflowAgentLoop {
		owner := c.handler.workflowPolicyOwnerID(c.userID, c.loopCtx)
		if owner == "" {
			owner = c.userID
		}
		if c.handler.workflowReviewPending(owner, c.loopCtx.Kind == LoopKindBackground) {
			text := ""
			if wf := c.handler.getWorkflowV2(); wf != nil && wf.machine != nil {
				if state := wf.machine.GetActive(owner); state != nil {
					if resp := c.handler.workflowReviewBarrierFromState(state); resp != nil {
						text = resp.Text
					}
				}
			}
			if text == "" {
				if resp := c.handler.workflowReviewBarrierFromState(nil); resp != nil {
					text = resp.Text
				}
			}
			return true, "", text
		}
	}
	if semanticTurnDeliveryComplete(c.semanticSurface) {
		return true, "", ""
	}
	return false, "", ""
}

// OnLLMUsage implements agent.LLMUsageRecorder so CostTracker updates each round
// (shared path previously only accumulated tokens at loop end).
func (c *sharedAgentLoopCallbacks) OnLLMUsage(model string, inputTokens, outputTokens int) {
	if c == nil || c.handler == nil {
		return
	}
	if model == "" {
		model = c.llmCfg.Model
	}
	c.handler.recordLLMCost(model, inputTokens, outputTokens)
	fill, sampleMax, fromEstimate := c.contextMeter.providerFill(inputTokens)
	if fill > 0 {
		window := c.llmCfg.EffectiveContextTokens()
		if sampleMax > 0 {
			window = sampleMax
		}
		c.handler.publishContextWindowUsageEstimate(c.userID, fill, window, fromEstimate)
	}
}

func (c *sharedAgentLoopCallbacks) ReportContextWindowUsage(usedTokens, maxTokens int, estimated bool) {
	if c == nil || c.handler == nil {
		return
	}
	if estimated {
		c.contextMeter.observeEstimate(usedTokens, maxTokens)
	}
	c.handler.publishContextWindowUsageEstimate(c.userID, usedTokens, maxTokens, estimated)
}

func (c *sharedAgentLoopCallbacks) LLMRequestContext(iteration int) (context.Context, func(error), error) {
	if c != nil && c.loopCtx != nil {
		ctx, end, _ := c.loopCtx.BeginReplannableOperation(context.Background())
		caller := "shared_agent_loop"
		if strings.TrimSpace(c.loopCtx.LLMCaller) != "" {
			caller = strings.TrimSpace(c.loopCtx.LLMCaller)
		}
		trace := llm.RequestTrace{
			Caller:    caller,
			OwnerID:   c.userID,
			RequestID: c.loopCtx.Runtime.RequestID,
			LoopID:    c.loopCtx.ID,
			Iteration: iteration,
		}
		ctx = llm.WithRequestTrace(ctx, trace)
		return ctx, func(error) { end() }, nil
	}
	return nil, nil, fmt.Errorf("no loop context")
}

func rewriteExpiredSemanticGrantNames(history []agent.ConversationEntry, live map[string]bool) []agent.ConversationEntry {
	return agentruntime.RewriteExpiredSemanticGrantNames(history, live)
}
