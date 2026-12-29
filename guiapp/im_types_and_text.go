package guiapp

import (
	"context"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/progress"
)

// imHeartbeatMsg is the sentinel value sent as a progress update to keep the
// Hub-side response timer alive. It must never be delivered to the end user.
const imHeartbeatMsg = "__heartbeat__"

// ---------------------------------------------------------------------------
// IMMessageHandler 鈥?handles IM messages forwarded from Hub via WebSocket
// ---------------------------------------------------------------------------

// MessageAttachment represents a file/image/audio attachment from IM.
// MessageAttachment is an alias for the corelib type.
// See corelib/agent/message.go for the canonical definition.
type MessageAttachment = agent.MessageAttachment

// IMUserMessage is the payload of an "im.user_message" from Hub.
// Core fields are defined in agent.UserMessage; GUI-specific fields are added here.
type IMUserMessage = agent.UserMessage

// IMVoicePart is one sequential speech segment for voice-first hardware clients.
// Long replies use multiple compressed parts so the complete answer can be
// spoken without exceeding a device's per-object download limit.
type IMVoicePart struct {
	Data     string `json:"data"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
}

// IMAgentResponse is the structured reply sent back to Hub.
type IMAgentResponse struct {
	Text string `json:"text"`
	// SendToUser is the only sentence a desktop-bot run shows. Text is the
	// assistant prose kept for the run; the desktop page does not draw it.
	SendToUser string `json:"send_to_user,omitempty"`
	// runWindowPaused tells follow-up schedulers not to start another model
	// request after the run window ends. It stays on the host.
	runWindowPaused bool `json:"-"`
	// userStopped is set when this turn's loop was stopped by the user.
	// The goal scheduler pauses on that stop unless continue already re-armed it.
	userStopped bool `json:"-"`
	// CancelSource names what stopped the turn (LoopContext.CancelSource).
	// The desktop surface renders it beside the incomplete status so a task
	// abandoned by a host request or remote stop says why instead of only
	// "Task cancelled".
	CancelSource string `json:"cancel_source,omitempty"`
	// trayTaskName is the short label for the completion balloon when the
	// session key is not a task directory. It stays on the host.
	trayTaskName   string                    `json:"-"`
	Reasoning      string                    `json:"reasoning,omitempty"`
	ClearUI        bool                      `json:"clear_ui,omitempty"`
	Fields         []IMResponseField         `json:"fields,omitempty"`
	Actions        []IMResponseAction        `json:"actions,omitempty"`
	Confirmation   *IMResponseConfirmation   `json:"confirmation,omitempty"`
	UnfinishedTask *IMResponseUnfinishedTask `json:"unfinished_task,omitempty"`
	UnfinishedSlot *IMResponseUnfinishedTask `json:"unfinished_slot,omitempty"`
	// CodingRuntimeRecovery is supplied only after the durable ledger has run
	// the mandatory read-only recovery probe. The client must send its opaque
	// review digest to ConfirmCodingRuntimeRecovery; it must not resume a prior
	// agent loop or replay its tool payload.
	CodingRuntimeRecovery *CodingRuntimeRecoveryReview  `json:"coding_runtime_recovery,omitempty"`
	RecoverableSession    *IMResponseRecoverableSession `json:"recoverable_session,omitempty"`
	ImageKey              string                        `json:"image_key,omitempty"`
	// SemanticDelivery is executor-private routing metadata for a prepared
	// artifact hand-off. Gateways use it to record their observed outcome after
	// sending ImageKey; it is never serialized to a client or model.
	SemanticDelivery *semanticDeliveryProjection `json:"-"`
	FileData         string                      `json:"file_data,omitempty"`
	FileName         string                      `json:"file_name,omitempty"`
	FileMimeType     string                      `json:"file_mime_type,omitempty"`
	VoiceData        string                      `json:"voice_data,omitempty"`      // Base64-encoded voice audio (OGG Opus or WAV)
	VoiceFileName    string                      `json:"voice_file_name,omitempty"` // e.g. "voice.ogg"
	VoiceMimeType    string                      `json:"voice_mime_type,omitempty"` // e.g. "audio/ogg"
	VoiceParts       []IMVoicePart               `json:"voice_parts,omitempty"`     // ordered long-form speech for hardware clients
	// PendingVoiceParts arms a hardware result transaction before deferred TTS
	// parts are synthesized. Unlike VoiceParts it carries no audio payload, so
	// the terminal result can cross Hub immediately without waiting for TTS.
	PendingVoiceParts int      `json:"pending_voice_parts,omitempty"`
	LocalFilePath     string   `json:"local_file_path,omitempty"`
	LocalFilePaths    []string `json:"local_file_paths,omitempty"`
	ThumbnailBase64   string   `json:"thumbnail_base64,omitempty"`
	Error             string   `json:"error,omitempty"`
	ResponseSource    string   `json:"response_source,omitempty"`
	// ChatTaskID / ChatTaskKind deliver a finished background chat task back
	// into the conversation without resolving the foreground round.
	ChatTaskID   string `json:"chat_task_id,omitempty"`
	ChatTaskKind string `json:"chat_task_kind,omitempty"`
	// FileCompanionFigures carries drawings from the open file that belong to
	// this answer. Only the desktop file-companion window reads it; ordinary
	// replies leave it empty, so it never reaches another client.
	FileCompanionFigures []FileCompanionFigure `json:"file_companion_figures,omitempty"`
	// FileCompanionFiles are the files this answer produced. Only the desktop
	// file-companion window reads it; ordinary replies leave it empty, so it
	// never reaches another client.
	FileCompanionFiles []FileCompanionFile `json:"file_companion_files,omitempty"`
	// NoteCardPath is the note PDF. It is not a paper resultPath.
	NoteCardPath string `json:"note_card_path,omitempty"`
	// WebNote marks a fullscreen web note whose timestamps do not seek.
	WebNote bool `json:"web_note,omitempty"`
	// ToolCallsInTurn is internal cache-safety metadata. It is never sent to
	// clients; answer caching must not replay responses produced via tools.
	ToolCallsInTurn int  `json:"-"`
	Deferred        bool `json:"deferred,omitempty"`
	KeepPanel       bool `json:"keep_panel,omitempty"` // when true, frontend should NOT dismiss the AG view panel after successful submit
	ConfirmedResume bool `json:"confirmed_resume,omitempty"`
	HardExit        bool `json:"-"` // set when agent loop exits due to consecutive empty responses; suppresses doc capture
	// CodingSteps is the per-step result of a coding turn. It stays on the
	// host so Hub and other clients do not grow a second task API. MCP reads
	// it when it seals the run.
	CodingSteps []CodingStepOutcome `json:"-"`
	// sessionRoundContinue tells the chat-task worker to run another wave.
	// The foreground scheduler reads the same flag so a finished wave does
	// not clear the continuation it just armed.
	sessionRoundContinue bool   `json:"-"`
	JobID                string `json:"job_id,omitempty"`
	RunID                string `json:"run_id,omitempty"`
	RequestID            string `json:"request_id,omitempty"`
	SessionKey           string `json:"session_key,omitempty"` // userID for per-tab event routing (desktop only)
	// Conversation is the srv conversation this desktop-bot turn ran in
	// (the bot id, or a per-run thread). The page sends it back as
	// continue_session when the person follows up in that task.
	Conversation string `json:"conversation,omitempty"`
	// RoutedVia/RoutedTitle: how the server picked Conversation when the
	// page named none ("sticky"/"content") and that task's title.
	RoutedVia    string `json:"routed_via,omitempty"`
	RoutedTitle  string `json:"routed_title,omitempty"`
	EventScopeID string `json:"event_scope_id,omitempty"`
	// DesktopHandoffURL is the noVNC page for this user's cloud desktop.
	DesktopHandoffURL string `json:"desktop_handoff_url,omitempty"`
	// DesktopUserControl is true when the bot paused and the person operates the desktop.
	DesktopUserControl bool `json:"desktop_user_control,omitempty"`
	// DesktopAttentionReason is why the desktop is being handed to a person.
	// A desktop address with an empty reason is not a handoff.
	DesktopAttentionReason string `json:"attention_reason,omitempty"`
	// DesktopAskUserTakeover says this turn needs a human to take over the
	// desktop. The client trusts this bit; the free-text wording is a
	// fallback for an older server.
	DesktopAskUserTakeover bool   `json:"desktop_ask_user_takeover,omitempty"`
	AskUserInputType       string `json:"ask_user_input_type,omitempty"`
	AskUserSecretName      string `json:"ask_user_secret_name,omitempty"`
	AskUserQuestion        string `json:"ask_user_question,omitempty"`
	AskUserOptionsJSON     string `json:"ask_user_options_json,omitempty"`
	// TaskOutcome is the measured task outcome of a cloud-desktop run (see
	// desktopBotRelayResult.TaskOutcome); a not-done outcome is never a
	// "task completed" notification.
	TaskOutcome string `json:"task_outcome,omitempty"`
	// DesktopImages are screenshots that could not be written on this machine.
	// A saved screenshot is DesktopShotPaths, and those bytes stay out of the transcript.
	DesktopImages []DesktopBotImage `json:"desktop_images,omitempty"`
	// DesktopShotPaths are screenshots written under the maclaw data directory.
	DesktopShotPaths []string `json:"desktop_shot_paths,omitempty"`
	// DesktopAttachmentIDs are server or volume ids. The bytes are not written
	// on this machine first. The next open fetches them.
	DesktopAttachmentIDs []string `json:"desktop_attachment_ids,omitempty"`
	// DesktopFiles are documents that could not be written locally. The bubble
	// still offers those bytes as a download. A saved document is LocalFilePaths.
	DesktopFiles []DesktopBotFile `json:"desktop_files,omitempty"`
	// CodingRuntimeTaskID / CodingRuntimeAttemptID are opaque ledger references
	// for hosts such as ACP. They are projection metadata only: clients cannot
	// use them to replay a prior model or tool invocation.
	CodingRuntimeTaskID    string `json:"coding_runtime_task_id,omitempty"`
	CodingRuntimeAttemptID string `json:"coding_runtime_attempt_id,omitempty"`
	TraceStatus            string `json:"trace_status,omitempty"`
	TraceSummary           string `json:"trace_summary,omitempty"`
	TraceEventCount        int    `json:"trace_event_count,omitempty"`
	EvidenceCount          int    `json:"evidence_count,omitempty"`
	TrialReflectSummary    string `json:"trial_reflect_summary,omitempty"`
	TrialReflectStatus     string `json:"trial_reflect_status,omitempty"`
	TrialReflectFailures   int    `json:"trial_reflect_failures,omitempty"`
	InputTokens            int    `json:"input_tokens,omitempty"`
	OutputTokens           int    `json:"output_tokens,omitempty"`
	TotalTokens            int    `json:"total_tokens,omitempty"`
	CacheReadTokens        int    `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens       int    `json:"cache_write_tokens,omitempty"`
	// ElapsedMS is the wall-clock duration of this turn in milliseconds:
	// from the host accepting the request to this terminal response settling.
	// The composer's last-turn readout shows it beside the turn's tokens.
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
	// EstCostRMB is a local default-price estimate for this turn (optional).
	EstCostRMB float64 `json:"est_cost_rmb,omitempty"`
	// CreditsDeducted is the Maclaw official grant debit for this turn.
	// Nil means the turn did not use that provider or settlement was not durable.
	CreditsDeducted *float64 `json:"credits_deducted,omitempty"`
	// PromptProfile is the adaptive system-prompt thickness (full|light).
	PromptProfile string `json:"prompt_profile,omitempty"`
	// PromptFullTokens / PromptLightTokens are dual-build estimates when light.
	PromptFullTokens  int `json:"prompt_full_tokens,omitempty"`
	PromptLightTokens int `json:"prompt_light_tokens,omitempty"`
	// PromptSavedTokens is max(0, full-light) system-prompt tokens avoided.
	PromptSavedTokens int `json:"prompt_saved_tokens,omitempty"`
	// PromptUpgraded is true when light→full recovery ran mid-turn.
	PromptUpgraded bool `json:"prompt_upgraded,omitempty"`
	// PromptABSample is true when quality A/B forced full on a light-eligible turn.
	PromptABSample bool `json:"prompt_ab_sample,omitempty"`
	// PromptSoftFull is true when SoftFullAgentIntent upgraded light→full.
	PromptSoftFull bool `json:"prompt_soft_full,omitempty"`
	// Model-route observability (rule-based turn routing).
	RouteTask                           string `json:"route_task,omitempty"`
	RouteSource                         string `json:"route_source,omitempty"`
	RouteModel                          string `json:"route_model,omitempty"`
	RouteReason                         string `json:"route_reason,omitempty"`
	RouteEscalated                      bool   `json:"route_escalated,omitempty"`
	HandlerTailNanos                    int64  `json:"-"`
	HandlerBlackholeAfterUsageNanos     int64  `json:"-"`
	HandlerBlackholeBeforeReturnNanos   int64  `json:"-"`
	HandlerPostStreamUsageNanos         int64  `json:"-"`
	HandlerPostStreamResponseNanos      int64  `json:"-"`
	HandlerPostStreamToolExecNanos      int64  `json:"-"`
	HandlerPostStreamChoiceNanos        int64  `json:"-"`
	HandlerPostStreamAssistantMsgNanos  int64  `json:"-"`
	HandlerPostStreamHistoryAppendNanos int64  `json:"-"`
	HandlerPostStreamNoToolBranchNanos  int64  `json:"-"`
	FinalizeTraceNanos                  int64  `json:"-"`
	MemorySaveNanos                     int64  `json:"-"`
	CapabilityGapNanos                  int64  `json:"-"`
	FileMaterializeNanos                int64  `json:"-"`
	PreLLMPrepNanos                     int64  `json:"-"`
	PreLLMConfigNanos                   int64  `json:"-"`
	PreLLMToolsNanos                    int64  `json:"-"`
	PreLLMConversationNanos             int64  `json:"-"`
	PreLLMIterationPrepNanos            int64  `json:"-"`
	FirstTokenWaitNanos                 int64  `json:"-"`
	LLMRequestBuildNanos                int64  `json:"-"`
	LLMHTTPDoNanos                      int64  `json:"-"`
	LLMFirstSSEWaitNanos                int64  `json:"-"`
	LLMRetryWaitNanos                   int64  `json:"-"`
	LLMStreamMaxTokenGapNanos           int64  `json:"-"`
	LLMRetryCount                       int    `json:"-"`
	LLMIdleTimeoutCount                 int    `json:"-"`
	LLMIdleTimeoutAfterToken            bool   `json:"-"`

	// Corrections provides one-click override options for the user when the
	// scheduler's automatic interrupt decision may not match their intent.
	// Populated only for interrupt responses (Merge/Queue). The Hub frontend
	// renders these as clickable buttons; IM gateways format them as text.
	Corrections []progress.CorrectionOption `json:"corrections,omitempty"`
}

const stalledNoToolRecoverThreshold = 2

// maxConsecutiveEmptyResponses is the hard limit for consecutive empty LLM
// responses. When the model returns empty content this many times in a row,
// the loop force-returns the best available result instead of injecting more
// Recover prompts (which inflate context and worsen the problem).
const maxConsecutiveEmptyResponses = 3

// maxTotalRecoverInjections caps the total number of Recover prompt injections
// per agent loop. This prevents context bloat when the model is stuck in a
// recover-empty-recover cycle.
const maxTotalRecoverInjections = 8

const minHeuristicTextContinuationRunes = 1200

func shouldContinueTextOutput(finishReason, content string) (bool, string) {
	reason := normalizeLLMFinishReason(finishReason)
	if reason == llmFinishReasonLength {
		return true, "finish_reason=length"
	}
	if reason == llmFinishReasonUnknown && strings.TrimSpace(finishReason) != "" {
		return false, ""
	}
	if reason != llmFinishReasonUnknown && reason != llmFinishReasonStop {
		return false, ""
	}
	if !looksStructurallyTruncatedText(content) {
		return false, ""
	}
	return true, "structural_heuristic"
}

func looksStructurallyTruncatedText(content string) bool {
	trimmed := strings.TrimRight(content, " \t\r\n")
	if trimmed == "" {
		return false
	}
	runes := []rune(trimmed)
	if len(runes) < minHeuristicTextContinuationRunes {
		return false
	}
	if strings.Count(trimmed, "```")%2 == 1 {
		return true
	}
	switch runes[len(runes)-1] {
	case ',', '\uFF0C', ':', '\uFF1A', ';', '\uFF1B', '\u3001', '-', '\u2014', '(', '\uFF08', '[', '\u3010', '{', '\u300A':
		return true
	default:
		return false
	}
}

func isPureScreenshotAction(totalNonScreenshotToolCalls int) bool {
	return totalNonScreenshotToolCalls == 0
}

// sessionStartLLMCaller adapts the GUI's LLM calling to memory.LLMChatCaller
// for the SessionStartExtractor. Same pattern as archiverLLMCaller.
type sessionStartLLMCaller struct {
	app *App
}

func (c *sessionStartLLMCaller) ChatCall(messages []map[string]string) (string, error) {
	return c.ChatCallContext(context.Background(), messages)
}

func (c *sessionStartLLMCaller) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	ctx = llm.WithRequestTraceIfMissing(ctx, "session-start-extraction")
	if c == nil || c.app == nil {
		return "", context.Canceled
	}
	ownerID := ""
	if trace, ok := llm.RequestTraceFromContext(ctx); ok {
		ownerID = trace.OwnerID
	}
	if !c.app.waitForForegroundAgentIdle(ctx, "session-start-extraction", ownerID) {
		return "", ctx.Err()
	}
	cfg := c.app.GetMaclawLLMConfig()
	iface := make([]interface{}, len(messages))
	for i, m := range messages {
		iface[i] = m
	}
	// No client-level Timeout: the helper enforces the budget per request and
	// a client Timeout would kill the connection at ~30s, truncating the P0-3
	// detached read before its grace window (adoption would always fail).
	result, err := doSimpleLLMRequest(ctx, attachLightweightHubHint(cfg, llm.TaskSummary), iface, nil, 30*time.Second)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

func (c *sessionStartLLMCaller) IsConfigured() bool {
	return c.app.isMaclawLLMConfigured()
}

// toolsCacheTTL is the maximum age of the cached tool definitions.
// When MCP_Registry changes, tools are regenerated within this window.
const toolsCacheTTL = 5 * time.Second

// IMMessageHandler processes IM messages using the local LLM Agent.
// It accesses mcpRegistry and skillExecutor via h.app at call time
// (not captured at construction) to handle late initialization.
//
// Direct fields (workflowEngine, unifiedClassifier, etc.) are extracted
// from App to enable standalone construction for TUI. GUI wires them
// from App at construction time; TUI wires them from its own components.
// See docs/agent-unification-design.md for the full plan.
