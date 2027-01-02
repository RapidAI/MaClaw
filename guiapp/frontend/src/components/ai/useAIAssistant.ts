import { CancelAIAssistantSessionForSession, CancelAIAssistantTask, ClearAIAssistantHistoryForSession, ClearAIAssistantUIState, DismissAgentView, FetchNews, GetAIAssistantInitStatus, GetAIAssistantTrace, GetTrialReflectEnabled, HasAIAssistantGuideReferenceForSessionWithID, InjectAIAssistantGuideReferenceForSession, InjectAIAssistantGuideReferenceForSessionWithID, InjectAIAssistantSupplementaryForSession, IsAIAssistantReady, ListRemoteSessionSummaries, LoadAIAssistantUIState, LoadConfig, ResolveCriticalConfirm, SaveAIAssistantUIState, SelectAIAssistantFiles, SendAIAssistantMessage, SendBtwQuery, SetDesktopPetState, StartAIAssistantBackgroundTask, SubmitAgentView } from '../../../wailsjs/go/main/App';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { corelib, main } from '../../../wailsjs/go/models';
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import type { AgentView } from "./agentViewTypes";
import { appendPromptHistory, normalizePromptHistory, promptHistoryFromPersisted, PROMPT_HISTORY_LIMIT, type PromptHistoryAttachment, type PromptHistoryEntry } from "./promptHistory";
import type { AIAssistantPanelHookState, AIAssistantPanelHookActions } from "./aiAssistantPanelTypes";
import { localizeText } from "./aiAssistantI18n";
import { normalizeAssistantSessionKey, normalizeProjectSessionPath, projectPathFromSessionKey as normalizedProjectPathFromSessionKey, projectSessionKey, expertIdFromSessionKey, expertTaskSessionKey, sessionKeysForExpert, isHostGoalChecklistText, formatGoalChecklistFromRecord, goalChecklistMessageId, messageBelongsToSession, upsertGoalChecklistInHistory, fileTerminalResponseWithoutRound, logAIPanelDiagnostic, type GoalChecklistRecord } from "./aiAssistantPanelSessionUtils";
import { noteAIScrollStreamFlush, noteAIScrollStreamRoundEnd, noteAIScrollStreamToken } from "./assistantScrollDiag";
import { appendRolePrefixStrip, createRolePrefixStreamCursor, findRolePrefixForDisplay, isBrowserEchoFieldLabel, stripRolePrefixForDisplay, truncateRolePrefixForDisplay, type RolePrefixStreamCursor } from "./rolePrefixDisplay";
import { isConversationBranchRewindCommand, isHistoryResetCommandText } from "./composeAction";
import { isCodingAgentChatHiddenEvent, isCodingAgentProgressContent, parseCodingAgentProgress } from "./CodingAgentProgressStatus";
import { codingRowStartedAt, codingTimelineSequenceIsTaken, insertCodingTimelineItem, mergeCodingToolProgress, nextCodingTimelineSequence, normalizeCodingTimelineSequence, replaceLateCodingToolStart, replaceMatchingCodingToolStart } from "./codingAgentTimeline";
import { liveStatusProgress } from "./aiAssistantProgressUtils";
import { reasoningHasCodingStatusMilestone, stripCodingWorkbenchStatusReasoning } from "./codingAgentUserFinish";
import { ROUND_PROSE_PRESERVE_MIN_CHARS, clearAssistantRoundProse, isRejectedRoundContentToken, rejectStreamedAssistantContent, rejectedRoundContentToken } from "./assistantRoundProse";
import { appendToolCallMarker, assistantHostCancelReply, contentHasAssistantToolCall, isProgressOnlyToolAction, isTranscriptToolCallText, parseAssistantToolStatus, stripAssistantToolCallMarkers, type AssistantToolCall } from "./assistantToolCall";
import { compactSettledTurnHistory } from "./assistantHistoryCompaction";
import { goalStageCommandFromRound, goalStageHasReport } from "./goalStagePresentation";
import { capReasoningForDisplay, cleanReasoningTrailForBody, parkReplacedStreamInReasoning, stripClosedThinkTagsOutsideCode } from "./assistantReasoningBody";
import { answerDesktopChatTask, appendChatTaskResultMessage, cancelDesktopChatTask, chatTaskCardMessage, chatTaskEventName, chatTasksToRestore, dispatchDesktopChatTask, isChatTaskResultResponse, listDesktopChatTasks, parseChatTaskEvent, resumeDesktopChatTask, steerDesktopChatTask, upsertChatTaskCard, upsertChatTaskList, type ChatTaskView } from "./chatTaskModel";
import { takeAssistantStreamToken } from "../bots/visibleDesktopTurn";
import { createTeammateWakeRequestID, isTeammateWakeRequestID, publishTeammateWakeReply } from "../bots/teammateWakeInbox";
import { codingThoughtDeltaIsChrome, codingThoughtHasOpenFence, codingThoughtTextIsBlank } from "./assistantLiveActivity";
import { createStreamCoalescer } from "./streamCoalescer";
import { conversationViewCut } from "./conversationViewWindow";
import { markStreamTextReplacement, noteNonAppendStreamText } from "./streamTextRevision";
import { isViewerReducerEnabled, viewerOwnsRaw } from "./viewerReducerFlag";
import { acceptViewerEventForPanel, legacyFromViewerEvent, parseViewerEvent } from "./reduceViewerEvent";
import { chatTextHasTofu, stripChatTofu } from "./visibleChatText";
import { startVisibleInterval } from "../../utils/visibleInterval";

export interface CancelAIAssistantResult {
    canceledText: string;
}

export interface StartAIAssistantBackgroundTaskResult {
    accepted?: boolean;
    mode?: string;
    session_id?: string;
    sessionID?: string;
    job_id?: string;
    jobID?: string;
    run_id?: string;
    runID?: string;
    error?: string;
}

export interface AIAssistantBackgroundLaunchResult {
    sessionID: string;
    jobID?: string;
    runID?: string;
}

interface AIAssistantSendResult {
    text?: string;
    Text?: string;
    error?: string;
    Error?: string;
    deferred?: boolean;
    Deferred?: boolean;
    keep_panel?: boolean;
    KeepPanel?: boolean;
    clear_ui?: boolean;
    ClearUI?: boolean;
    confirmed_resume?: boolean;
    ConfirmedResume?: boolean;
    fields?: any;
    Fields?: any;
    actions?: any;
    Actions?: any;
    confirmation?: AIAssistantResponseConfirmation;
    Confirmation?: AIAssistantResponseConfirmation;
    unfinished_task?: AIAssistantResponseUnfinishedSlot;
    UnfinishedTask?: AIAssistantResponseUnfinishedSlot;
    unfinished_slot?: AIAssistantResponseUnfinishedSlot;
    UnfinishedSlot?: AIAssistantResponseUnfinishedSlot;
    recoverable_session?: AIAssistantResponseRecoverableSession;
    RecoverableSession?: AIAssistantResponseRecoverableSession;
    local_file_path?: string;
    LocalFilePath?: string;
    local_file_paths?: string[];
    LocalFilePaths?: string[];
    thumbnail_base64?: string;
    ThumbnailBase64?: string;
    image_key?: string;
    ImageKey?: string;
    request_id?: string;
    RequestID?: string;
    session_key?: string;
    SessionKey?: string;
    response_source?: string;
    ResponseSource?: string;
    cancel_source?: string;
    CancelSource?: string;
    trace_status?: string;
    TraceStatus?: string;
    trace_summary?: string;
    TraceSummary?: string;
    trace_event_count?: number;
    TraceEventCount?: number;
    evidence_count?: number;
    EvidenceCount?: number;
    trial_reflect_summary?: string;
    TrialReflectSummary?: string;
    trial_reflect_status?: string;
    TrialReflectStatus?: string;
    trial_reflect_failures?: number;
    TrialReflectFailures?: number;
    job_id?: string;
    JobID?: string;
    run_id?: string;
    RunID?: string;
    input_tokens?: number;
    InputTokens?: number;
    output_tokens?: number;
    OutputTokens?: number;
    total_tokens?: number;
    TotalTokens?: number;
    cache_read_tokens?: number;
    CacheReadTokens?: number;
    cache_write_tokens?: number;
    CacheWriteTokens?: number;
    est_cost_rmb?: number;
    EstCostRMB?: number;
    route_task?: string;
    RouteTask?: string;
    route_source?: string;
    RouteSource?: string;
    route_model?: string;
    RouteModel?: string;
    route_reason?: string;
    RouteReason?: string;
    route_escalated?: boolean;
    RouteEscalated?: boolean;
    prompt_profile?: string;
    PromptProfile?: string;
    prompt_full_tokens?: number;
    PromptFullTokens?: number;
    prompt_light_tokens?: number;
    PromptLightTokens?: number;
    prompt_saved_tokens?: number;
    PromptSavedTokens?: number;
    prompt_upgraded?: boolean;
    PromptUpgraded?: boolean;
    prompt_ab_sample?: boolean;
    PromptABSample?: boolean;
    prompt_soft_full?: boolean;
    PromptSoftFull?: boolean;
    credits_deducted?: number;
    CreditsDeducted?: number;
    reasoning?: string;
    Reasoning?: string;
}

export interface AIAssistantContextMessage {
    role: 'user' | 'assistant';
    content: string;
}

interface SendMessageOptions {
    resumeSlotID?: string;
    startNewTask?: boolean;
    dismissSlotID?: string;
    resumeSessionID?: string;
    dismissRecoverableSessionID?: string;
    lang?: string;
    uiAction?: boolean;
    /**
     * Mark the outgoing row as host-written text. Used by commands the host
     * sends on the person's behalf (a plan-gate /plan approve) whose label
     * is not something the person typed.
     */
    hostAuthored?: boolean;
    displayText?: string;
    /** Attachment metadata for the UI only; the original paths stay in text. */
    displayAttachments?: ChatAttachment[];
    markConfirmationRunning?: boolean;
    /** Project path to include when sending from a Project Tab */
    project_path?: string;
    /** Expert ID to include when sending from an Expert Tab (routes to the expert persona session). */
    expert_id?: string;
    /** Tab ID (informational, not used for routing) */
    tabId?: string;
    /** Explicit context window for non-local tabs. Prevents local history bleed. */
    recentMessages?: AIAssistantContextMessage[];
	/** Original IM route for a one-off /startmenu completion notification. */
	 im_platform?: string;
	 im_target_uid?: string;
	 im_task_title?: string;
    /** Group-chat flag for the IM completion route (backend im_is_group). */
    im_is_group?: boolean;
    /**
     * Wizard「无工作流」handoff: let this message bypass workflow semantic
     * interception/starts (additive; messages without the flag are unchanged).
     */
    no_workflow_interception?: boolean;
    /** Optional MCP resource references attached to this turn. */
    mcp_resources?: Array<{ server_id: string; uri: string; name?: string; mime_type?: string }>;
}

/** Explicit session context for an action-button dispatch. */
export type AIAssistantActionRouteOptions = Pick<SendMessageOptions, 'project_path' | 'expert_id' | 'tabId' | 'recentMessages'>;

type ShowConfirm = (
    message: string,
    title?: string,
    options?: { confirmText?: string; cancelText?: string; confirmVariant?: 'primary' | 'danger'; dialogKey?: string },
) => Promise<boolean>;

interface UseAIAssistantOptions {
    refreshSessionsOnly?: () => Promise<void>;
    activeSessionKey?: string;
    lang?: string;
    showConfirm?: ShowConfirm;
}

// App always supplies DialogProvider's confirm function. Keep hook consumers
// safe during isolated rendering without reintroducing a browser-native modal.
const nativeShowConfirm: ShowConfirm = async () => false;

function projectPathFromSessionKey(sessionKey?: string): string {
    return normalizedProjectPathFromSessionKey(sessionKey);
}

function deriveSendSessionKey(options?: SendMessageOptions): string {
    // The task record is the session. An expert id only selects the persona,
    // and the working directory is not an identity: two tasks may share both.
    const sessionKey = projectSessionKey(options?.project_path);
    if (sessionKey) return sessionKey;
    const expertKey = expertTaskSessionKey(options?.expert_id, '');
    if (expertKey) return expertKey;
    return 'desktop-user';
}

interface AIAssistantRemoteSessionView {
    id?: string;
    launch_source?: string;
    job_id?: string;
    run_id?: string;
    status?: string;
}

interface AIAssistantPendingTask {
    requestId: string;
    sessionKey?: string;
    sessionID?: string;
    jobID?: string;
    runID?: string;
}

interface AIAssistantStreamEvent {
    request_id?: string;
    text?: string;
    session_key?: string;
    display_text?: string;
    event_scope_id?: string;
    /**
     * Monotonic transport order within a request. Present on newer desktop
     * transports; older hosts fall back to receive order.
     */
    sequence?: number;
    /**
     * Original pieces when text joins two or more deltas. The desktop path
     * normalizes each piece. Callers that only concatenate keep using text.
     */
    deltas?: string[];
    /**
     * The round belongs to a task left running in the background (布宝's
     * workbench created or commanded it). It must never paint into the
     * visible transcript unless its own session is the visible one.
     */
    background?: boolean;
}

export function sanitizeAIAssistantStreamText(value: string): string {
    // \x01 is the reasoning lane. \x02 is the content-lane reset that drops a
    // draft the parser rejected. Preserve either only when it leads the delta.
    // Other controls and Private Use Area tokens have no glyph in the panel
    // fonts and render as tofu squares.
    const reasoning = value.startsWith('\x01');
    const rejected = !reasoning && value.startsWith('\x02');
    const start = reasoning || rejected ? 1 : 0;
    // Clean tokens are the common case. The scan matches the tofu class
    // (controls except tab/LF/CR, U+25A1, BMP private use, U+FFF0–U+FFFF).
    if (!chatTextHasTofu(value, start)) return value;
    // Transport markers and replacement/object characters have no glyph.
    // Some providers put the reasoning marker before every token, so filter
    // controls throughout the body. Keep full-width punctuation (FF01–FFEF).
    // U+25A1 ("□") is a decode stand-in and paints as a square.
    const visible = stripChatTofu(value.slice(start));
    if (reasoning) return `\x01${visible}`;
    if (rejected) return `\x02${visible}`;
    return visible;
}

function sanitizeAIAssistantFinalText(value: string): string {
    return stripLeakedReasoningProtocol(sanitizeAIAssistantStreamText(value).replace(/^[\x01\x02]/, ''));
}

/** Visible body of one delta about to be concatenated into chat text.
 * A leading U+0001/U+0002 is only a lane signal. Markers glued between
 * tokens have no glyph and paint as hollow squares. */
export function visibleAppendedChatText(value: string): string {
    if (!value) return "";
    const cleaned = sanitizeAIAssistantStreamText(value);
    if (!cleaned) return "";
    const lead = cleaned.charCodeAt(0);
    if (lead === 1 || lead === 2) return cleaned.slice(1);
    return cleaned;
}

// Gateways that already parsed a structured tool call still leave the model's
// private closers in the thinking text. Drop the tags and the tool payload.
// Prose that only mentions the words stays.
const LEAKED_PROTOCOL_NAMES = ["thinking", "tool_value", "tool_name"];

function hasLeakedReasoningProtocol(text: string): boolean {
    if (!text || !text.includes("<")) return false;
    const lower = text.toLowerCase();
    let from = 0;
    while (from < lower.length) {
        const lt = lower.indexOf("<", from);
        if (lt < 0) return false;
        let rest = lower.slice(lt + 1);
        if (rest.startsWith("/")) rest = rest.slice(1);
        for (const name of LEAKED_PROTOCOL_NAMES) {
            if (rest.startsWith(name)) {
                const next = rest.charCodeAt(name.length);
                // 62 '>', 32 space, 47 '/', 9 tab, 10 LF, 13 CR. End of string
                // is an unfinished tag and still counts.
                if (Number.isNaN(next) || next === 62 || next === 32 || next === 9 || next === 10 || next === 13 || next === 47) {
                    return true;
                }
            } else if (name.startsWith(rest) && rest.length > 0) {
                return true;
            }
        }
        from = lt + 1;
    }
    return false;
}

function stripLeakedReasoningProtocol(text: string): string {
    if (!hasLeakedReasoningProtocol(text)) return text;
    const stripped = text
        .replace(/<tool_value\b[^>]*>[\s\S]*?<\/tool_value>\s*/gi, '')
        .replace(/<tool_name\b[^>]*>[\s\S]*?<\/tool_name>\s*/gi, '')
        .replace(/<tool_value\b[^>]*>[\s\S]*$/gi, '')
        .replace(/<tool_name\b[^>]*>[\s\S]*$/gi, '')
        .replace(/<thinking\b[^>]*>([\s\S]*?)<\/thinking>/gi, '$1')
        .replace(/<thinking\b[^>]*>([\s\S]*)$/gi, '$1')
        .replace(/<\/?(?:thinking|tool_value|tool_name)\b[^>]*>/gi, '');
    if (stripped === text) return text;
    // Keep a leading indent. The leaked tags are a tail, so only that side
    // is trimmed. A reply that is itself a <thinking> wrapper still sheds
    // the newline the wrapper added.
    let next = stripped.replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').replace(/[ \t\n]+$/, '');
    if (/^\s*</.test(text)) next = next.replace(/^(?:\r\n|\n|\r)/, '');
    return next;
}

const AGENT_VIEW_EVENT = "agent-view";
const AGENT_VIEW_CLEAR_EVENT = "agent-view-clear";
const AGENT_VIEW_LIFECYCLE_EVENT = "agent-view:lifecycle";

type AgentViewLifecycleAction = "open" | "update" | "submit" | "dismiss" | "error" | "complete";

interface AgentViewLifecyclePayload {
    action: AgentViewLifecycleAction;
    view?: AgentView;
    view_id?: string;
    seq?: number;
    workflow_id?: string;
    workflow_phase?: string;
    workflow_user_id?: string;
    error?: string;
}

type DesktopPetState = 'idle' | 'listening' | 'thinking' | 'speaking' | 'done' | 'alert';

export function emitDesktopPetState(state: DesktopPetState, source: string, ttlMs?: number) {
    // Companion, microphone, and the sensitive-request alert still use this.
    // Task duty and rearing are applied by the host. Chat tokens must not.
    try {
        void SetDesktopPetState(state, typeof ttlMs === 'number' ? ttlMs : 0);
    } catch {
        // Native pet may be unavailable; ignore.
    }
}

export interface NewsCardData {
    articleId: string;
    category: NewsCategory;
    title: string;
    body: string;
    icon: string;
}

export type NewsCategory = 'notice' | 'update' | 'tip' | 'alert' | '';
export type AIAssistantInitStatus = 'connecting' | 'loading' | 'warming' | 'ready' | 'degraded';

export type ChatActionStyle = 'default' | 'primary' | 'secondary' | 'danger';

export interface ChatAction {
    label: string;
    command: string;
    style: ChatActionStyle;
}

export interface ChatConfirmation {
    id: string;
    summary: string;
    taskType?: string;
    targetPaths?: string[];
    plannedActions?: string[];
    riskFlags?: string[];
    revisionHints?: string[];
    status?: string;
    labels?: ChatConfirmationLabels;
}

export interface ChatConfirmationLabels {
    title?: string;
    status?: string;
    target_paths?: string;
    planned_actions?: string;
    risk_flags?: string;
    revision_hints?: string;
}

export interface ChatUnfinishedSlot {
    slotID?: string;
    title?: string;
    summary?: string;
    projectPath?: string;
    status?: string;
    lastToolName?: string;
    sideEffectState?: string;
    recoveryMode?: string;
    actions?: ChatAction[];
}

export interface ChatRecoverableSession {
    sessionID?: string;
    tool?: string;
    title?: string;
    summary?: string;
    projectPath?: string;
    status?: string;
    exitReason?: string;
    resumeSessionID?: string;
    resumeCount?: number;
    lastProgress?: string;
    actions?: ChatAction[];
}

interface AIAssistantTraceView {
    job_id?: string;
    run_id?: string;
    status?: string;
    summary?: string;
    event_count?: number;
    evidence_count?: number;
    trial_reflect_summary?: {
        attempt_count?: number;
        attempted_tools?: string[];
        failure_count?: number;
        failure_categories?: string[];
        recovered?: boolean;
        final_outcome?: string;
        strategy_note?: string;
    };
    events?: Array<{ kind?: string; summary?: string }>;
    evidence?: Array<{ source_kind?: string; category?: string; summary?: string }>;
}

interface AIAssistantResponseConfirmation {
    id?: string;
    ID?: string;
    summary?: string;
    Summary?: string;
    task_type?: string;
    TaskType?: string;
    target_paths?: string[];
    TargetPaths?: string[];
    planned_actions?: string[];
    PlannedActions?: string[];
    risk_flags?: string[];
    RiskFlags?: string[];
    revision_hints?: string[];
    RevisionHints?: string[];
    status?: string;
    Status?: string;
    labels?: AIAssistantResponseConfirmationLabels;
    Labels?: AIAssistantResponseConfirmationLabels;
}

interface AIAssistantResponseConfirmationLabels {
    title?: string;
    Title?: string;
    status?: string;
    Status?: string;
    target_paths?: string;
    TargetPaths?: string;
    planned_actions?: string;
    PlannedActions?: string;
    risk_flags?: string;
    RiskFlags?: string;
    revision_hints?: string;
    RevisionHints?: string;
}

interface AIAssistantResponseUnfinishedSlot {
    slot_id?: string;
    SlotID?: string;
    title?: string;
    Title?: string;
    summary?: string;
    Summary?: string;
    project_path?: string;
    ProjectPath?: string;
    status?: string;
    Status?: string;
    last_tool_name?: string;
    LastToolName?: string;
    side_effect_state?: string;
    SideEffectState?: string;
    recovery_mode?: string;
    RecoveryMode?: string;
    actions?: ChatAction[];
    Actions?: ChatAction[];
}

interface AIAssistantResponseRecoverableSession {
    session_id?: string;
    SessionID?: string;
    tool?: string;
    Tool?: string;
    title?: string;
    Title?: string;
    summary?: string;
    Summary?: string;
    project_path?: string;
    ProjectPath?: string;
    status?: string;
    Status?: string;
    exit_reason?: string;
    ExitReason?: string;
    resume_session_id?: string;
    ResumeSessionID?: string;
    resume_count?: number;
    ResumeCount?: number;
    last_progress?: string;
    LastProgress?: string;
    actions?: ChatAction[];
    Actions?: ChatAction[];
}

interface AIAssistantPreferences {
    showTraceEntry: boolean;
    /** Gates the compact Turn chip, verbose token counters and session_tokens. */
    showTokenUsage: boolean;
}

/** Interactive long-form recording session opened via record_audio. */
export interface ChatRecordingSession {
    title: string;
    purpose?: string;
    /** True while the mic UI is live for this message. */
    active: boolean;
}

/**
 * One visible item in a coding turn.  Coding models alternate between reasoning
 * and tool calls; retaining that arrival order lets the workbench render a
 * Codex-style transcript instead of collecting all thought above all actions.
 */
export interface CodingAgentTimelineItem {
    id: string;
    /** Monotonic within one assistant turn; never sort this UI by wall clock. */
    sequence: number;
    /** Last backend event included in this item when adjacent thought tokens merge. */
    lastSequence?: number;
    /**
     * Transport sequences represented by a lifecycle row. A completed tool can
     * replace its earlier start row without making the interval between them
     * unavailable to late-arriving thought/tool events.
     */
    eventSequences?: number[];
    kind: 'thinking' | 'progress';
    content: string;
    /** Last activity on this row. Tool finish and thought tokens move it. */
    timestamp: number;
    /** When the row began. Later tokens and a tool finish must not move it. */
    startedAt?: number;
}

export interface ChatMessage {
    id: string;
    role: 'user' | 'assistant' | 'progress' | 'error' | 'system';
    // Legacy receipt kinds remain parseable so stale local history does not
    // break after upgrade. guideInjection marks a user bubble that steered the
    // running turn rather than starting an independent turn.
    kind?: 'news' | 'trace' | 'taskContext' | 'guideReceipt' | 'guideRejection' | 'guideInjection' | 'chatTask' | 'goalChecklist' | 'btwQuery';
    /** Background chat task card. The foreground turn stays free while this runs. */
    chatTask?: import("./chatTaskModel").ChatTaskView;
    content: string;
    /** Live status row id. A later event with the same slot replaces this line. */
    progressSlot?: string;
    /** Local attachment metadata used only for compact user-bubble rendering. */
    attachments?: ChatAttachment[];
    /** Reasoning/thinking content from reasoning models. The panel stays open while that thought is in progress, then folds. */
    reasoning?: string;
    /** True only while reasoning tokens are the latest stream. Answer text clears it so the thought folds. */
    reasoningLive?: boolean;
    /** Ordered reasoning/tool trail for a coding-agent turn (transient UI state). */
    codingTimeline?: CodingAgentTimelineItem[];
    /** Tool calls kept in this reply so name and arguments stay visible after the live tray moves on. */
    toolCalls?: AssistantToolCall[];
    /** Terminal assistant text for a tool-using turn. The live transcript stays in content. */
    resultText?: string;
    /** Set when a tool-using turn ends. Failed, timed out, or cancelled turns are incomplete. */
    resultStatus?: 'completed' | 'incomplete';
    /**
     * Process detail (transcript, thinking, timeline, full tool arguments,
     * inline screenshot) was retired to the archive: this row carries only its
     * terminal answer. The full body is re-fetchable through
     * LoadAIAssistantUIMessageDetail; the backend keeps the fuller archived
     * copy when this row is saved over it.
     */
    compactedToolTurn?: boolean;
    /** Loop cancellation source (cancel_source) when the turn was stopped. */
    cancelSource?: string;
    /**
     * Individual streamed reasoning deltas, retained only until we know whether
     * this turn is a coding-agent turn.  A tool event can be delivered after a
     * later thought event, so a single `reasoning` string is not sufficient to
     * reconstruct the original thought/tool order at that point.
     */
    pendingCodingThoughts?: CodingAgentTimelineItem[];
    /** Sequence of the first unmaterialized reasoning token before a coding tool arrives. */
    reasoningStartSequence?: number;
    news?: NewsCardData;
    fields?: Array<{ label: string; value: string }>;
    actions?: ChatAction[];
    confirmation?: ChatConfirmation;
    unfinishedSlot?: ChatUnfinishedSlot;
    recoverableSession?: ChatRecoverableSession;
    /** Interactive recording card (record_audio tool). */
    recordingSession?: ChatRecordingSession;
    localFilePath?: string;
    localFilePaths?: string[];
    /**
     * Remote-control transcript: localFilePaths live on the controlled
     * machine, so opening one fetches the bytes through this callback
     * instead of touching the local filesystem. Resolves to the saved
     * local path on this computer.
     */
    remoteFileFetch?: (filePath: string) => Promise<string>;
    /** Cloud-transcript artifacts download to Downloads as soon as they are listed. */
    remoteArtifactsAutoFetch?: boolean;
    /**
     * Cloud task only: packs the whole instance workspace into "<name>.tar.gz"
     * — the card-head 导出, same as the task list's 打包下载. Resolves to the
     * saved path, or "" when the save dialog was cancelled.
     */
    remoteWorkspaceDownload?: () => Promise<string>;
    thumbnailBase64?: string;
    imageKey?: string;
    /**
     * Round id. The assistant placeholder of a turn carries it. A user row
     * with the same id was steered into that round and is not a new turn.
     */
    requestId?: string;
    /**
     * The row was written by a backend-initiated turn (event-driven round
     * started by goal/session continuation, remote control, ACP, horizon),
     * not typed in the composer. The scroll follow uses it to skip the
     * fresh-user-message force re-pin: a new host round must not yank a
     * scrolled-up reader back to the tail.
     */
    hostInitiated?: boolean;
    /**
     * The words in this row are the host's, not a person's request: a card
     * action label, a machine payload, a plan-gate command. Separate from
     * hostInitiated, which only says the reader did not type the row here.
     * The goal row reads this one: a host label is never the round's goal.
     */
    hostAuthored?: boolean;
    /**
     * The row opens a task of its own: the reader chose "start a new task",
     * so the backend fences the old task and the round it opens is about
     * something else. The request in progress ends there.
     */
    hostOpensOwnTask?: boolean;
    /** A remote/cloud user row parked in the send queue; cleared when its turn starts. */
    queued?: boolean;
    /** Host assignment for one goal stage, shown above that stage's process and report. */
    goalStageCommand?: string;
    /** The goal stage filed its report. Its process list stays folded while the goal continues. */
    goalStageSettled?: boolean;
    /** Runtime owner. Project-tab messages must never be treated as local chat context. */
    sessionKey?: string;
    /** UI tab that initiated the round, used only for tab-local recovery/display. */
    tabId?: string;
    /** Project-memory context row pinned by the loader. It stays out of transcript restore gates. */
    isProjectContext?: boolean;
    timestamp: number;
    /** Workflow document link - phase ID for opening doc preview. */
    workflowPhaseID?: string;
    /** Workflow document link label. */
    workflowDocLabel?: string;
}

export interface ChatAttachment {
    filePath: string;
    fileName: string;
    extension: string;
    isImage: boolean;
    thumbnailDataUrl?: string;
}

// Auto-incrementing ID to avoid collisions from rapid messages / progress events.
let _nextMsgId = 1;
function nextId(): string {
    return `msg-${Date.now()}-${_nextMsgId++}`;
}

const STREAM_TOKEN_EVENT = "ai-assistant-token";
const NEW_ROUND_EVENT = "ai-assistant-new-round";
const STREAM_DONE_EVENT = "ai-assistant-stream-done";
const INIT_PROGRESS_EVENT = "ai-assistant-init-progress";
const PROGRESS_EVENT = "ai-assistant-progress";
const HORIZON_PROJECTION_EVENT = "horizon:projection";
const FOREGROUND_ROUND_STARTED_EVENT = "ai-assistant-foreground-round-started";

function isSkydiveRequestID(requestId?: string | null): boolean {
    return typeof requestId === 'string' && requestId.trim().startsWith('skydive-');
}
const RESPONSE_EVENT = "ai-assistant-response";
const LOCAL_FORGET_SESSION_ROUNDS_EVENT = "ai-assistant:forget-session-rounds";
const LOCAL_ACTIVE_SESSION_CHANGED_EVENT = "ai-assistant:active-session-changed";
const MIN_REASONING_DEDUP_OVERLAP = 8;
const FORGOTTEN_EVENT_SESSION_TTL_MS = 30_000;

// Module-level active session key. Updated by AIAssistantPanel when the active
// tab changes. The useAIAssistant hook reads this to filter events by session.
// This avoids prop-drilling through App.tsx -> AIAssistantPanel -> useAIAssistant.
let _activeSessionKey = '';
export function setActiveSessionKey(key: string) {
    const normalizedKey = String(key || '').trim();
    if (_activeSessionKey === normalizedKey) return;
    _activeSessionKey = normalizedKey;
    if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent(LOCAL_ACTIVE_SESSION_CHANGED_EVENT, { detail: { sessionKey: normalizedKey } }));
    }
}
export function getActiveSessionKey(): string { return _activeSessionKey; }
export function forgetAIAssistantSessionRounds(sessionKey: string) {
    const normalizedSessionKey = String(sessionKey || '').trim();
    if (!normalizedSessionKey) return;
    window.dispatchEvent(new CustomEvent(LOCAL_FORGET_SESSION_ROUNDS_EVENT, { detail: { sessionKey: normalizedSessionKey } }));
}

// ---------------------------------------------------------------------------
// localStorage persistence for chat history across app restarts
// ---------------------------------------------------------------------------
export const AI_ASSISTANT_HISTORY_STORAGE_KEY = "ai-assistant-history";
export const AI_ASSISTANT_PROMPT_HISTORY_STORAGE_KEY = "ai-assistant-prompt-history";
const AI_ASSISTANT_CONTEXT_BOUNDARY_STORAGE_KEY = "ai-assistant-context-boundary-message-id";
const AI_ASSISTANT_CONTEXT_BOUNDARY_END = "__maclaw_context_boundary_end__";
const AI_ASSISTANT_CONTEXT_BOUNDARY_AFTER_PREFIX = "__maclaw_context_boundary_after__:";
const MAX_PERSISTED_MESSAGES = 200;
const MAX_CONTEXT_MESSAGES_TO_SEND = 80;
const FILE_PATH_PROMPT_PREFIX = "[用户选择的本地文件路径]";
// These are the raster formats the desktop host validates and can forward as
// direct vision input. Other image-like files remain ordinary local files.
const IMAGE_FILE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".gif", ".webp"]);
// Generic progress stays short. Coding-agent tool trails keep a longer window
// so Read / Edit / $ lines can look like a programming log, not three chips.
const MAX_LIVE_PROGRESS_MESSAGES = 3;
const MAX_LIVE_CODING_PROGRESS_MESSAGES = 20;
// Status milestones are rendered in the answer's reasoning panel. Keep their
// independent cap so reducing the tool tray does not hide useful milestones.
const MAX_REASONING_STATUS_MESSAGES = 30;
const HEARTBEAT_PROGRESS_TEXT = "__heartbeat__";
const GENERIC_ACKNOWLEDGEMENT_PROGRESS_TEXTS = new Set([
    "收到，正在处理",
    "Got it, working on it...",
    "Хүлээн авлаа, боловсруулж байна...",
]);

function isHeartbeatProgressText(progressText: unknown): boolean {
    return String(progressText || '').trim() === HEARTBEAT_PROGRESS_TEXT;
}

function stripProgressStatusLabel(text: string): string {
    return text
        .replace(/^\[Status\]\s*/i, "")
        .replace(/^\[Төлөв\]\s*/u, "")
        .replace(/^(?:\[|〔|【)\s*(?:进度|progress)\s*(?:\]|〕|】)\s*/i, "");
}

function shouldHideProgressText(progressText: string): boolean {
    const trimmed = progressText.trim();
    if (!trimmed) return true;
    // A bare acknowledgement adds no task detail; retain meaningful milestones instead.
    const withoutStatusLabel = stripProgressStatusLabel(trimmed);
    if (GENERIC_ACKNOWLEDGEMENT_PROGRESS_TEXTS.has(withoutStatusLabel)) return true;
    if (trimmed.includes("命令仍在执行中")) return true;
    return isHeartbeatProgressText(trimmed);
}

function removeMessageAtIndex(messages: ChatMessage[], index: number): ChatMessage[] {
    if (index < 0 || index >= messages.length) return messages;
    if (index === messages.length - 1) return messages.slice(0, -1);
    return [...messages.slice(0, index), ...messages.slice(index + 1)];
}

function isLLMRetryProgressRow(message: ChatMessage): boolean {
    return message.progressSlot === "llm-retry" || liveStatusProgress(message.content || "").slot === "llm-retry";
}

function appendProgressText(messages: ChatMessage[], progressText: string): ChatMessage[] {
    const incoming = liveStatusProgress(progressText);
    const visible = incoming.text;
    if (!visible) return messages;
    const lastMessage = messages[messages.length - 1];
    if (lastMessage?.content === visible && (!incoming.slot || lastMessage.progressSlot === incoming.slot)) {
        return messages;
    }
    // One row for the model wait. The countdown, the in-flight request, and
    // the later 第 N 次 all carry LiveStatus:llm-retry, so the three-line cap
    // cannot keep a finished "32 秒后继续" beside the next phase. The next
    // milestone retires that row. An identical sentence is dropped above.
    if (incoming.slot === "llm-retry") {
        let kept: ChatMessage | undefined;
        const rest: ChatMessage[] = [];
        for (const message of messages) {
            if (isLLMRetryProgressRow(message)) {
                kept = message;
                continue;
            }
            rest.push(message);
        }
        if (kept) {
            rest.push({ ...kept, content: visible, progressSlot: "llm-retry", timestamp: Date.now() });
            return rest;
        }
    } else {
        const withoutRetry = messages.filter((message) => !isLLMRetryProgressRow(message));
        if (withoutRetry.length !== messages.length) messages = withoutRetry;
    }
    const tail = messages[messages.length - 1];
    if (tail && progressSemanticKey(tail.content) === progressSemanticKey(visible)) {
        return messages;
    }
    const next = [...messages, {
        id: nextId(),
        role: 'progress' as const,
        content: visible,
        progressSlot: incoming.slot || undefined,
        timestamp: Date.now(),
    }];
    return capLiveProgressMessages(next);
}

function capLiveProgressMessages(messages: ChatMessage[]): ChatMessage[] {
    const codingIndexes: number[] = [];
    const otherIndexes: number[] = [];
    messages.forEach((message, index) => {
        if (isCodingAgentProgressContent(message.content || "")) {
            codingIndexes.push(index);
        } else {
            otherIndexes.push(index);
        }
    });
    const drop = new Set<number>();
    if (codingIndexes.length > MAX_LIVE_CODING_PROGRESS_MESSAGES) {
        codingIndexes.slice(0, codingIndexes.length - MAX_LIVE_CODING_PROGRESS_MESSAGES).forEach((index) => drop.add(index));
    }
    if (otherIndexes.length > MAX_LIVE_PROGRESS_MESSAGES) {
        otherIndexes.slice(0, otherIndexes.length - MAX_LIVE_PROGRESS_MESSAGES).forEach((index) => drop.add(index));
    }
    if (drop.size === 0) return messages;
    return messages.filter((_, index) => !drop.has(index));
}

function isThinkingStatusProgress(progressText: string): boolean {
    return progressText.trim().startsWith('[Status]');
}

const MAX_ASSISTANT_TOOL_CALLS = 40;
// One hidden deploy turn can stream for minutes before its tab is opened.
// Keep the prose and command cards that already arrived, and drop the oldest
// prefix once the buffer would outgrow a single chat bubble.
const OFFSCREEN_ROUND_TEXT_CAP = 256 * 1024;

interface OffscreenRoundPart {
    kind: 'text' | 'tool';
    text: string;
    // Model round that wrote this piece. A rejected draft drops only its own round.
    round: number;
}

interface OffscreenLiveRound {
    sessionKey: string;
    lastSeenAt: number;
    displayText: string;
    // Computed while the start event still has the continuation prompt.
    // Adopting or settling the round later only has the checklist text.
    goalStageCommand?: string;
    parts: OffscreenRoundPart[];
    // Dropped prefix stays in the array until a compact, so trim is not a shift per token.
    start: number;
    chars: number;
    // Same dedup state the visible stream uses. A later snapshot must not be
    // concatenated onto the text it already contains.
    append?: StreamAppendState;
    // ai-assistant-new-round arrived. The next piece applies the same prose
    // replacement the visible stream applies on its first token of that round.
    pendingRoundBoundary?: boolean;
    // Incremented when a new model round's first piece is accepted. Parts from
    // an earlier round stay, so a rejected draft cannot clear them.
    contentRound: number;
}

function emptyOffscreenLiveRound(sessionKey: string, displayText: string, goalStageCommand = ""): OffscreenLiveRound {
    return {
        sessionKey,
        lastSeenAt: Date.now(),
        displayText,
        ...(goalStageCommand ? { goalStageCommand } : {}),
        parts: [],
        start: 0,
        chars: 0,
        contentRound: 0,
    };
}

function ensureOffscreenAppend(entry: OffscreenLiveRound): StreamAppendState {
    if (!entry.append) {
        entry.append = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
    }
    return entry.append;
}

function offscreenTail(text: string, cap: number): string {
    if (text.length <= cap) return text;
    let start = text.length - cap;
    // A slice on a raw UTF-16 index can cut a surrogate pair in half.
    const code = text.charCodeAt(start);
    if (code >= 0xDC00 && code <= 0xDFFF && text.charCodeAt(start - 1) >= 0xD800 && text.charCodeAt(start - 1) <= 0xDBFF) {
        start += 1;
    }
    return text.slice(start);
}

function trimOffscreenLiveRound(entry: OffscreenLiveRound) {
    while (entry.chars > OFFSCREEN_ROUND_TEXT_CAP && entry.start < entry.parts.length - 1) {
        const dropped = entry.parts[entry.start];
        entry.chars -= dropped.text.length;
        // Drop the string now. The slot stays until a later compact so trim
        // does not shift the array on every token.
        dropped.text = '';
        entry.start += 1;
    }
    if (entry.start > 32) {
        entry.parts.splice(0, entry.start);
        entry.start = 0;
    }
    const only = entry.parts[entry.start];
    const single = !!only && entry.start === entry.parts.length - 1;
    if (!single || only.kind !== 'text' || entry.chars <= OFFSCREEN_ROUND_TEXT_CAP) return;
    if (only.text.startsWith('\x01')) {
        const body = offscreenTail(only.text.slice(1), OFFSCREEN_ROUND_TEXT_CAP - 1);
        only.text = `\x01${body}`;
    } else {
        only.text = offscreenTail(only.text, OFFSCREEN_ROUND_TEXT_CAP);
    }
    entry.chars = only.text.length;
}

const OFFSCREEN_TEXT_CHUNK = 4096;

function offscreenTextCanExtend(last: OffscreenRoundPart | undefined, delta: string): boolean {
    if (!last || last.kind !== 'text' || last.text.length >= OFFSCREEN_TEXT_CHUNK) return false;
    if (isRejectedRoundContentToken(delta) || isRejectedRoundContentToken(last.text)) return false;
    const lastReasoning = last.text.startsWith('\x01');
    const nextReasoning = delta.startsWith('\x01');
    if (lastReasoning !== nextReasoning) return false;
    // A status bullet stays on its own line. Gluing the next thought onto it
    // is what the live writer avoids with a boundary.
    if (nextReasoning && lastReasoningLineIsStatusBullet(last.text.slice(1)) && !delta.slice(1).startsWith('\n')) return false;
    return true;
}

function offscreenContentEndsWithBlankLine(parts: readonly OffscreenRoundPart[]): boolean {
    for (let i = parts.length - 1; i >= 0; i--) {
        const part = parts[i];
        // A tool marker already ends the transcript with a blank line.
        if (part.kind === 'tool') return true;
        if (part.kind !== 'text' || part.text.startsWith('\x01') || isRejectedRoundContentToken(part.text)) continue;
        return part.text.endsWith('\n\n');
    }
    return true;
}

function applyOffscreenRoundBoundary(entry: OffscreenLiveRound) {
    entry.pendingRoundBoundary = false;
    const visible = entry.parts.slice(entry.start);
    let contentLen = 0;
    let hasTool = false;
    for (const part of visible) {
        if (part.kind === 'tool' || (part.kind === 'text' && contentHasAssistantToolCall(part.text))) {
            hasTool = true;
            continue;
        }
        if (part.kind !== 'text' || part.text.startsWith('\x01') || isRejectedRoundContentToken(part.text)) continue;
        contentLen += part.text.length;
    }
    const preserve = hasTool || contentLen >= ROUND_PROSE_PRESERVE_MIN_CHARS;
    const kept: OffscreenRoundPart[] = [];
    for (const part of visible) {
        const content = part.kind === 'text' && !part.text.startsWith('\x01') && !isRejectedRoundContentToken(part.text);
        if (!preserve && content) continue;
        kept.push(part);
    }
    if (preserve && !offscreenContentEndsWithBlankLine(kept)) {
        for (let i = kept.length - 1; i >= 0; i--) {
            const part = kept[i];
            if (part.kind === 'text' && !part.text.startsWith('\x01') && !isRejectedRoundContentToken(part.text)) {
                part.text += '\n\n';
                break;
            }
        }
    }
    for (let i = kept.length - 1; i >= 0; i--) {
        const part = kept[i];
        if (part.kind === 'text' && part.text.startsWith('\x01') && !part.text.endsWith('\n')) {
            part.text += '\n';
            break;
        }
    }
    let chars = 0;
    for (const part of kept) chars += part.text.length;
    entry.parts = kept;
    entry.start = 0;
    entry.chars = chars;
    entry.contentRound += 1;
}

function rejectOffscreenRoundDraft(entry: OffscreenLiveRound) {
    // \x02 drops this round's answer draft. Earlier rounds stay, including a
    // report that was long enough to keep. The visible stream restores that
    // same baseline instead of clearing the bubble.
    const round = entry.contentRound;
    const kept: OffscreenRoundPart[] = [];
    for (let i = entry.start; i < entry.parts.length; i++) {
        const part = entry.parts[i];
        const draft = part.round === round && part.kind === 'text' && !part.text.startsWith('\x01');
        if (draft) continue;
        kept.push(part);
    }
    entry.parts = kept;
    entry.start = 0;
    let chars = 0;
    for (const part of kept) chars += part.text.length;
    entry.chars = chars;
    const append = entry.append;
    if (!append) return;
    append.content = '';
    append.contentSnapshotMode = false;
    append.contentBaseline = undefined;
    append.contentRole = createRolePrefixStreamCursor('keep-body');
}

function pushOffscreenLiveRoundText(entry: OffscreenLiveRound, pieces: readonly string[]) {
    const append = ensureOffscreenAppend(entry);
    for (const piece of pieces) {
        if (!piece) continue;
        if (isRejectedRoundContentToken(piece)) {
            // A new round can be rejected before any of its text lands. Apply
            // the boundary first so the previous report is the baseline.
            if (entry.pendingRoundBoundary) applyOffscreenRoundBoundary(entry);
            rejectOffscreenRoundDraft(entry);
            continue;
        }
        const delta = applyIncomingStreamDelta(append, piece);
        if (!delta) continue;
        // A new model round resets the backend normalizer. Drop the previous
        // short draft here, before this piece joins the hidden buffer.
        if (entry.pendingRoundBoundary) applyOffscreenRoundBoundary(entry);
        const last = entry.parts[entry.parts.length - 1];
        // Do not glue this round onto the previous one. A later rejection has
        // to be able to drop this round without taking the report with it.
        if (last && last.round === entry.contentRound && offscreenTextCanExtend(last, delta)) {
            const extra = visibleAppendedChatText(delta.startsWith('\x01') ? delta.slice(1) : delta);
            if (!extra) continue;
            last.text += extra;
            entry.chars += extra.length;
            continue;
        }
        entry.parts.push({ kind: 'text', text: delta, round: entry.contentRound });
        entry.chars += delta.length;
    }
    trimOffscreenLiveRound(entry);
}

function offscreenToolLinesMatch(left: string, right: string): boolean {
    if (left === right) return true;
    const a = parseAssistantToolStatus(left);
    const b = parseAssistantToolStatus(right);
    return !!a && !!b && a.name === b.name && a.action === b.action && a.detail === b.detail;
}

function pushOffscreenLiveRoundTool(entry: OffscreenLiveRound, text: string) {
    const line = text.trim();
    if (!line || !isTranscriptToolCallText(line)) return;
    // The visible writer collapses a repeat of the latest call even when prose
    // arrived between the two progress lines. Match that, or one ssh command
    // becomes two cards once the tab opens.
    for (let i = entry.parts.length - 1; i >= entry.start; i--) {
        const part = entry.parts[i];
        if (part.kind !== 'tool' || !part.text) continue;
        if (offscreenToolLinesMatch(part.text, line)) return;
        break;
    }
    entry.parts.push({ kind: 'tool', text: line, round: entry.contentRound });
    entry.chars += line.length;
    trimOffscreenLiveRound(entry);
}

function replayOffscreenRoundOntoMessage(message: ChatMessage, parts: readonly OffscreenRoundPart[]): ChatMessage {
    // The pieces were already deduped. Join a run of them and write once, so
    // opening the tab does not copy the whole answer on every token.
    let next = message;
    let content: string[] = [];
    // The replay has no transport sequences: hand out local ones so the
    // thinking phases survive the replay. A tool part consumes a number —
    // the gap splits the phases exactly where the call sat — and the
    // thinking pieces after it open a new phase instead of merging across
    // the call.
    let sequence = 0;
    const flushContent = () => {
        if (content.length === 0) return;
        next = appendTokenToMessage(next, content.join(''));
        content = [];
    };
    for (const part of parts) {
        if (part.kind === 'tool') {
            flushContent();
            sequence += 1;
            next = appendAssistantToolCall(next, part.text);
            continue;
        }
        // A rejected draft must clear the bubble on its own. Joining it into
        // the surrounding prose would keep the draft and the rewrite together.
        if (isRejectedRoundContentToken(part.text)) {
            flushContent();
            next = appendTokenToMessage(next, part.text);
            continue;
        }
        if (part.text.startsWith('\x01')) {
            flushContent();
            // One thinking piece at a time. A joined block would paste the next
            // sentence onto a status bullet.
            sequence += 1;
            next = appendTokenToMessage(next, part.text, sequence);
            continue;
        }
        content.push(part.text);
    }
    flushContent();
    return next;
}

function settleOffscreenTerminalMessages(
    messages: ChatMessage[],
    entry: OffscreenLiveRound,
    requestId: string,
    response: any,
    preferences: AIAssistantPreferences,
): ChatMessage[] {
    const sessionKey = entry.sessionKey;
    const silent = offscreenRoundIsContinuation(requestId) || !entry.displayText;
    const assistantMessageId = nextId();
    const assistant = replayOffscreenRoundOntoMessage({
        id: assistantMessageId,
        role: 'assistant',
        content: '',
        requestId,
        sessionKey,
        timestamp: Date.now(),
    }, entry.parts.slice(entry.start));
    if (requestId.startsWith('goal-cont-') && !assistant.goalStageCommand) {
        const stageCommand = entry.goalStageCommand || goalStageCommandFromRound('', entry.displayText);
        if (stageCommand) assistant.goalStageCommand = stageCommand;
    }
    const withRows = silent
        ? [...messages, assistant]
        : [...messages, {
            id: nextId(),
            role: 'user' as const,
            content: entry.displayText,
            sessionKey,
            hostInitiated: true,
            timestamp: Date.now(),
        }, assistant];
    return resolveSendResult(withRows, assistantMessageId, requestId, response, preferences);
}

function offscreenRoundIsContinuation(requestId: string): boolean {
    return requestId.startsWith('session-round-') || requestId.startsWith('goal-cont-');
}

function offscreenEntryHasTranscript(entry: OffscreenLiveRound): boolean {
    for (let i = entry.start; i < entry.parts.length; i++) {
        if (entry.parts[i].text) return true;
    }
    return false;
}

function appendAssistantToolCall(message: ChatMessage, progressText: string): ChatMessage {
    if (message.role !== 'assistant' || message.codingTimeline?.length) return message;
    const parsed = parseAssistantToolStatus(progressText);
    if (!parsed || isProgressOnlyToolAction(parsed.action)) return message;
    const calls = message.toolCalls || [];
    const last = calls[calls.length - 1];
    if (last && last.name === parsed.name && last.action === parsed.action && last.detail === parsed.detail) {
        return message;
    }
    const id = nextId().replace(/[^A-Za-z0-9_-]/g, '');
    const nextCalls = [...calls, { id, ...parsed }].slice(-MAX_ASSISTANT_TOOL_CALLS);
    const dropped = new Set(
        (calls.length >= MAX_ASSISTANT_TOOL_CALLS ? calls.slice(0, calls.length - MAX_ASSISTANT_TOOL_CALLS + 1) : [])
            .map((call) => call.id),
    );
    let content = message.content || '';
    if (dropped.size > 0) {
        content = content.replace(new RegExp(`<!--maclaw-tool:(?:${[...dropped].join('|')})-->`, 'g'), '');
    }
    const nextContent = appendToolCallMarker(content, id);
    noteNonAppendStreamText(message, { content: nextContent });
    return { ...message, content: nextContent, toolCalls: nextCalls };
}

function appendProgressToReasoning(message: ChatMessage, progressText: string): ChatMessage {
    const cleanProgress = sanitizeAIAssistantFinalText(progressText);
    if (message.role !== 'assistant' || !isThinkingStatusProgress(cleanProgress)) return message;
    const statusText = cleanProgress.trim().replace(/^\[Status\]\s*/, '').trim();
    if (!statusText) return message;
    const nextLine = `• ${statusText}`;
    const existing = message.reasoning || '';
    const lines = existing ? existing.split(/\r?\n/) : [];
    if (lines.some(line => line.trim() === nextLine)) return message;
    // A status update can arrive after the model has already started
    // reasoning. Preserve the reasoning text and append a new bullet on its
    // own line; the cap applies only to consecutive status history, never to
    // the model's thinking.
    const firstModelLine = lines.findIndex(line => !line.trim().startsWith('• '));
    // Before the model starts, the entire reasoning area is status history and
    // can safely use its compact cap. Once model text exists, line provenance
    // is intentionally not inferred from its content: a model may legitimately
    // write bullets, so trimming by appearance could delete its thinking.
    if (firstModelLine < 0) {
        const reasoning = [...lines, nextLine].slice(-MAX_REASONING_STATUS_MESSAGES).join('\n');
        noteNonAppendStreamText(message, { reasoning });
        return { ...message, reasoning };
    }
    return { ...message, reasoning: [...lines, nextLine].join('\n') };
}

function progressSemanticKey(progressText: string): string {
    const trimmed = progressText.trim();
    const prefix = "Coding Agent Event:";
    if (!trimmed.startsWith(prefix)) return trimmed;
    try {
        const raw = JSON.parse(trimmed.slice(prefix.length).trim()) as Record<string, unknown>;
        if (raw.agent !== "coding") return trimmed;
        const stable = {
            agent: raw.agent,
            count: raw.count,
            detail: raw.detail,
            duration_ms: raw.duration_ms,
            event: raw.event,
            files: raw.files,
            outcome: raw.outcome,
            phase: raw.phase,
            run_id: raw.run_id,
            summary: raw.summary,
            task_id: raw.task_id,
            title: raw.title,
            turn_id: raw.turn_id,
            version: raw.version,
        };
        return `${prefix} ${JSON.stringify(stable)}`;
    } catch {
        return trimmed;
    }
}

function normalizeLocalFilePaths(localFilePath: unknown, localFilePaths: unknown): string[] | undefined {
    const normalized = new Set<string>();
    if (typeof localFilePath === 'string' && localFilePath.trim()) {
        normalized.add(localFilePath.trim());
    }
    if (Array.isArray(localFilePaths)) {
        for (const entry of localFilePaths) {
            if (typeof entry !== 'string') continue;
            const trimmed = entry.trim();
            if (!trimmed) continue;
            normalized.add(trimmed);
        }
    }
    return normalized.size > 0 ? Array.from(normalized) : undefined;
}

function firstStringValue(...values: unknown[]): string {
    for (const value of values) {
        if (typeof value !== 'string') continue;
        const trimmed = value.trim();
        if (trimmed) return trimmed;
    }
    return '';
}

function firstStringArrayValue(...values: unknown[]): string[] | undefined {
    for (const value of values) {
        if (Array.isArray(value)) return value;
    }
    return undefined;
}

function responseArtifactPayload(response: any): { localFilePath: string; localFilePaths?: string[]; thumbnailBase64: string; imageKey: string } {
    const localFilePath = firstStringValue(response?.local_file_path, response?.LocalFilePath);
    const localFilePaths = normalizeLocalFilePaths(
        localFilePath,
        firstStringArrayValue(response?.local_file_paths, response?.LocalFilePaths),
    );
    const thumbnailBase64 = firstStringValue(response?.thumbnail_base64, response?.ThumbnailBase64);
    const imageKey = firstStringValue(response?.image_key, response?.ImageKey);
    return { localFilePath, localFilePaths, thumbnailBase64, imageKey };
}

const DOCUMENT_FILE_EXTENSIONS = new Set([
    ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".csv", ".ppt", ".pptx", ".txt", ".md", ".markdown",
]);

function filePathExtname(filePath: string): string {
    const normalized = filePath.trim().toLowerCase();
    if (!normalized) return "";
    const queryIndex = normalized.search(/[?#]/);
    const pathname = queryIndex >= 0 ? normalized.slice(0, queryIndex) : normalized;
    const slash = Math.max(pathname.lastIndexOf("/"), pathname.lastIndexOf("\\"));
    const base = slash >= 0 ? pathname.slice(slash + 1) : pathname;
    const dot = base.lastIndexOf(".");
    if (dot <= 0) return "";
    return base.slice(dot);
}

export function isImageFilePath(filePath: string): boolean {
    return IMAGE_FILE_EXTENSIONS.has(filePathExtname(filePath));
}

export function isDocumentFilePath(filePath: string): boolean {
    return DOCUMENT_FILE_EXTENSIONS.has(filePathExtname(filePath));
}

function filePathInspectionInstructions(filePaths: string[]): string {
    // Backend auto-extracts document text (bounded) when the path marker is present.
    // Keep path-side notes minimal — host injects bodies + paging guidance.
    const hasImages = filePaths.some(isImageFilePath);
    if (hasImages) {
        return "For image files, the host sends them directly to a vision-capable model when available. Analyze attached images first; do not re-capture them or use read_file on image bytes. Use OCR only for exact text when needed.";
    }
    // Documents: no long tool-routing prompt — host expands via ExpandUserSelectedFilePaths.
    return "";
}

export function attachmentInfoFromFilePath(filePath: string): ChatAttachment {
    const trimmedPath = filePath.trim();
    const fileName = trimmedPath.split(/[/\\]/).pop() || trimmedPath;
    const extension = filePathExtname(trimmedPath);
    return { filePath: trimmedPath, fileName, extension, isImage: isImageFilePath(trimmedPath) };
}

export function buildAttachmentDisplayText(text: string, attachments: ChatAttachment[]): string {
    const trimmedText = text.trim();
    return trimmedText || (attachments.length > 0 ? "" : trimmedText);
}

export function buildOutgoingMessage(text: string, selectedFilePath: string): string {
    const trimmedText = text.trim();
    const trimmedPath = selectedFilePath.trim();
    if (!trimmedPath) return trimmedText;
    const pathInstructions = filePathInspectionInstructions([trimmedPath]);
    const fileBlockLines = [FILE_PATH_PROMPT_PREFIX, trimmedPath];
    if (pathInstructions) fileBlockLines.push(pathInstructions);
    const fileBlock = fileBlockLines.join("\n");
    return trimmedText ? `${trimmedText}\n\n${fileBlock}` : fileBlock;
}

export function buildOutgoingMessageMulti(text: string, filePaths: string[]): string {
    const trimmedText = text.trim();
    const validPaths = filePaths.map(p => p.trim()).filter(Boolean);
    if (validPaths.length === 0) return trimmedText;

    const pathInstructions = filePathInspectionInstructions(validPaths);
    const fileBlockLines = [FILE_PATH_PROMPT_PREFIX, ...validPaths];
    if (pathInstructions) fileBlockLines.push(pathInstructions);
    const fileBlock = fileBlockLines.join("\n");

    return trimmedText ? `${trimmedText}\n\n${fileBlock}` : fileBlock;
}

function normalizeSelectedFilePath(filePath: string): string {
    return filePath.trim();
}

function loadPersistedMessages(): ChatMessage[] {
    try {
        const raw = localStorage.getItem(AI_ASSISTANT_HISTORY_STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        if (!Array.isArray(parsed)) return [];
        // Only restore user / assistant / error messages
        // Skip transient progress and system (news) messages
        return parsed.filter(
            (m: any) => m && m.id && m.role && m.role !== 'progress' && m.role !== 'system'
        ).map(sanitizeChatMessageForDisplay) as ChatMessage[];
    } catch {
        return [];
    }
}

function stripRolePrefixReasoning(text: string): string {
    return truncateRolePrefixForDisplay(text);
}

const growingContentRole = new Map<string, RolePrefixStreamCursor>();
const growingReasoningRole = new Map<string, RolePrefixStreamCursor>();

/** Message text is the previous display plus this delta. Rescan only when the tail can change. */
function stripGrowingRolePrefix(kind: "keep-body" | "truncate", messageId: string, text: string): string {
    const bucket = kind === "keep-body" ? growingContentRole : growingReasoningRole;
    let cursor = bucket.get(messageId);
    if (!cursor) {
        cursor = createRolePrefixStreamCursor(kind);
        bucket.set(messageId, cursor);
        if (bucket.size > 8) {
            const oldest = bucket.keys().next().value;
            if (oldest && oldest !== messageId) bucket.delete(oldest);
        }
    }
    return appendRolePrefixStrip(cursor, text);
}

function sanitizeChatMessageForDisplay(message: ChatMessage): ChatMessage {
    if (message.role !== 'assistant') return message;
    // Persisted/project history can predate stream sanitization. Normalize it
    // here as well so reopening a task cannot reintroduce tofu squares (□) or
    // private-use/replacement characters that the active stream would remove.
    const nextContent = stripRolePrefixFrontend(stripAssistantProtocolArtifactsFrontend(
        sanitizeAIAssistantFinalText(message.content || ''),
    ));
    // Cap before sanitizing: the sanitizer runs multiple regex passes, and a
    // single megabyte reasoning trail made history hydration block the main
    // thread for seconds.
    const nextReasoning = message.reasoning
        ? stripRolePrefixReasoning(sanitizeAIAssistantFinalText(capReasoningForDisplay(message.reasoning)))
        : message.reasoning;
    const nextTimeline = message.codingTimeline?.map(sanitizeCodingThoughtItem);
    const nextPending = message.pendingCodingThoughts?.map(sanitizeCodingThoughtItem);
    const timelineChanged = !!nextTimeline?.some((item, index) => item !== message.codingTimeline?.[index]);
    const pendingChanged = !!nextPending?.some((item, index) => item !== message.pendingCodingThoughts?.[index]);
    const nextFields = withoutSuppressedEchoFields(message.fields);
    if (nextContent === message.content && nextReasoning === message.reasoning && nextFields === message.fields && !timelineChanged && !pendingChanged) return message;
    return {
        ...message,
        content: nextContent,
        reasoning: nextReasoning || undefined,
        codingTimeline: nextTimeline,
        pendingCodingThoughts: nextPending,
        fields: nextFields,
    };
}

function withoutSuppressedEchoFields(fields: ChatMessage["fields"]): ChatMessage["fields"] {
    if (!fields?.length) return fields;
    const next = fields.filter(field => !isBrowserEchoFieldLabel(field.label));
    if (next.length === fields.length) return fields;
    return next.length > 0 ? next : undefined;
}

function sanitizeCodingThoughtItem(item: CodingAgentTimelineItem): CodingAgentTimelineItem {
    if (item.kind !== 'thinking') return item;
    const content = sanitizeAIAssistantFinalText(item.content || '');
    return content === item.content ? item : { ...item, content };
}

function stripAssistantProtocolArtifactsFrontend(text: string): string {
    if (!text) return text;
    let out = stripClosedThinkTagsOutsideCode(text
        .replace(/<details\b[\s\S]*?<\/details>/gi, ''))
        .replace(/<\|FunctionCallBegin\|>[\s\S]*?(?:<\|FunctionCallEnd\|>|$)/g, '')
        .replace(/<turn:\s*tool_call\b[\s\S]*?(?:<\/turn>|$)/gi, '');

    const lower = out.toLowerCase();
    const markers = ['<tool_call', '<functioncall', '<|functioncallbegin|>'];
    let cut = -1;
    for (const marker of markers) {
        const idx = lower.indexOf(marker);
        if (idx >= 0 && (cut < 0 || idx < cut)) cut = idx;
    }
    if (cut >= 0) {
        out = out.slice(0, cut);
    }

    const trimmed = out.trim();
    if (looksLikeStandaloneToolCallJSON(trimmed)) {
        return '';
    }
    return trimmed;
}

function looksLikeStandaloneToolCallJSON(text: string): boolean {
    if (!text || text[0] !== '{') return false;
    if (!/"(?:name|tool_name|function)"\s*:/.test(text)) return false;
    if (!/"(?:arguments|args|input)"\s*:/.test(text)) return false;
    try {
        const parsed = JSON.parse(text);
        return !!parsed && typeof parsed === 'object' && !Array.isArray(parsed);
    } catch {
        return false;
    }
}

function loadPersistedPrompts(): string[] {
    try {
        const raw = localStorage.getItem(AI_ASSISTANT_PROMPT_HISTORY_STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        if (!Array.isArray(parsed)) return [];
        return parsed
            .filter((value: unknown): value is string => typeof value === 'string')
            .map(value => value.trim())
            .filter(Boolean)
            .slice(-PROMPT_HISTORY_LIMIT);
    } catch {
        return [];
    }
}

function loadPersistedPromptHistory(): PromptHistoryEntry[] {
    return loadPersistedPrompts().map(text => ({ text, attachments: [] }));
}

function loadPersistedContextBoundaryMessageID(): string | null {
    try {
        const value = localStorage.getItem(AI_ASSISTANT_CONTEXT_BOUNDARY_STORAGE_KEY);
        return value && value.trim() ? value : null;
    } catch {
        return null;
    }
}

function persistContextBoundaryMessageID(messageID: string | null) {
    try {
        if (!messageID || !messageID.trim()) {
            localStorage.removeItem(AI_ASSISTANT_CONTEXT_BOUNDARY_STORAGE_KEY);
        }
    } catch {
        // localStorage full or unavailable - silently ignore
    }
}

function resolveContextStartIndex(messages: ChatMessage[], boundaryMessageID: string | null): number {
    if (!boundaryMessageID) return 0;
    if (boundaryMessageID === AI_ASSISTANT_CONTEXT_BOUNDARY_END) return messages.length;
    const afterPrefix = AI_ASSISTANT_CONTEXT_BOUNDARY_AFTER_PREFIX;
    const startAfterBoundary = boundaryMessageID.startsWith(afterPrefix);
    const targetMessageID = startAfterBoundary ? boundaryMessageID.slice(afterPrefix.length) : boundaryMessageID;
    const index = messages.findIndex(message => message.id === targetMessageID);
    if (index < 0) return 0;
    return startAfterBoundary ? index + 1 : index;
}

function isExplicitHistoryResetCommand(text: string): boolean {
    // /branch N clears the transcript after the backend rewinds. Bare /branch only lists points.
    return isHistoryResetCommandText(text) || isConversationBranchRewindCommand(text);
}


function preparePersistedMessages(msgs: ChatMessage[]): ChatMessage[] {
    // Only persist meaningful messages; skip progress/system and blank shells.
    // Strip image payloads to avoid blowing up localStorage (5MB limit).
    return msgs
        .filter(hasPersistableMessageContent)
        .filter(isLocalChatMessage)
        .slice(-MAX_PERSISTED_MESSAGES)
        .map(sanitizeChatMessageForDisplay)
        .map(m => {
            // Timeline items are live-only presentation state. The durable reply
            // still stores its final prose/reasoning without replaying stale tools.
            const {
                thumbnailBase64: _,
                imageKey: __,
                codingTimeline: ___timeline,
                pendingCodingThoughts: ____pendingCodingThoughts,
                reasoningStartSequence: _____reasoningSequence,
                ...rest
            } = m;
            if (!rest.attachments?.length) return rest;
            return {
                ...rest,
                attachments: rest.attachments.map(({ thumbnailDataUrl: ___, ...attachment }) => attachment),
            };
        });
}

function serializePersistedMessages(msgs: ChatMessage[]): string | null {
    const toSave = preparePersistedMessages(msgs);
    return toSave.length === 0 ? null : JSON.stringify(toSave);
}

function isLocalChatMessage(message: ChatMessage): boolean {
    const sessionKey = typeof message.sessionKey === 'string' ? message.sessionKey.trim() : '';
    return !sessionKey || sessionKey === 'desktop-user';
}

function hasPersistableMessageContent(message: ChatMessage): boolean {
    if (message.role === 'progress') return false;
    // The goal checklist card is the floating overlay's data source. Coding
    // tabs keep theirs in tab-state localStorage; the chat session has no
    // tab state, so the card must persist here or a paused goal loses its
    // float across a reload.
    if (message.role === 'system') return message.kind === 'goalChecklist' && !!message.content.trim();
    if (message.content.trim() !== '') return true;
    // A compacted settled turn has no content: its terminal answer lives in
    // resultText and its call list in toolCalls.
    if (message.resultText?.trim()) return true;
    if (message.toolCalls?.length) return true;
    if (message.reasoning?.trim()) return true;
    if (message.fields?.length) return true;
    if (message.actions?.length) return true;
    if (message.confirmation) return true;
    if (message.unfinishedSlot) return true;
    if (message.recoverableSession) return true;
    if (message.localFilePath || message.localFilePaths?.length || message.thumbnailBase64 || message.imageKey) return true;
    if (message.attachments?.length) return true;
    return false;
}

function buildClientContextMessages(messages: ChatMessage[], startIndex = 0): AIAssistantContextMessage[] {
    return messages
        .slice(Math.max(0, startIndex))
        .filter(isLocalChatMessage)
        .map(message => {
            if (message.role !== 'user' && message.role !== 'assistant') return null;
            // A guide-injection bubble is visual audit evidence for steering that
            // was already consumed by the running loop. Re-sending it later as an
            // ordinary user turn would duplicate and misrepresent that steering.
            if (message.kind === 'guideInjection') return null;
            // Host continuations were stored as user text. They are the checklist,
            // not a later instruction from the user.
            if (message.role === 'user' && isHostGoalChecklistText(message.content || '')) return null;
            const content = buildClientContextContent(message);
            if (!content) return null;
            return { role: message.role, content };
        })
        .filter((message): message is AIAssistantContextMessage => message !== null)
        .slice(-MAX_CONTEXT_MESSAGES_TO_SEND)
}

function buildClientContextContent(message: ChatMessage): string {
    const parts: string[] = [];
    const text = stripAssistantToolCallMarkers(message.resultText || message.content || "").trim();
    if (text) parts.push(text);
    if (message.role === 'user' && message.attachments?.length) {
        const attachmentPaths = message.attachments.map(attachment => attachment.filePath).filter(Boolean);
        const agentAttachmentContext = buildOutgoingMessageMulti('', attachmentPaths);
        if (agentAttachmentContext) parts.push(agentAttachmentContext);
    }
    if (message.unfinishedSlot) {
        const slot = message.unfinishedSlot;
        const detail = [
            slot.title ? `title=${slot.title}` : '',
            slot.status ? `status=${slot.status}` : '',
            slot.summary ? `summary=${slot.summary}` : '',
            slot.projectPath ? `project=${slot.projectPath}` : '',
        ].filter(Boolean).join('; ');
        parts.push(`Assistant showed unfinished task card${detail ? `: ${detail}` : '.'}`);
    }
    if (message.recoverableSession) {
        const session = message.recoverableSession;
        const progress = session.summary || session.lastProgress || '';
        const detail = [
            session.title ? `title=${session.title}` : '',
            session.status ? `status=${session.status}` : '',
            progress ? `progress=${progress}` : '',
            session.projectPath ? `project=${session.projectPath}` : '',
        ].filter(Boolean).join('; ');
        parts.push(`Assistant showed recoverable session card${detail ? `: ${detail}` : '.'}`);
    }
    return parts.join('\n').trim();
}

function buildAIAssistantSendPayload(
    outgoingText: string,
    requestId: string,
    recentMessages: AIAssistantContextMessage[],
    options?: SendMessageOptions,
) {
    const payload: Record<string, unknown> = {
        text: outgoingText,
        request_id: requestId,
    };
    if (recentMessages.length > 0) payload.recent_messages = recentMessages;
    if (options?.resumeSlotID) payload.resume_slot_id = options.resumeSlotID;
    if (options?.startNewTask !== undefined) payload.start_new_task = options.startNewTask;
    if (options?.dismissSlotID) payload.dismiss_slot_id = options.dismissSlotID;
    if (options?.resumeSessionID) payload.resume_session_id = options.resumeSessionID;
    if (options?.dismissRecoverableSessionID) payload.dismiss_recoverable_session_id = options.dismissRecoverableSessionID;
    if (options?.lang) payload.lang = options.lang;
    if (options?.uiAction !== undefined) payload.ui_action = options.uiAction;
    // The host sends some commands on the person's behalf (a plan-gate
    // /plan approve) without the UI-action signal. The backend needs the
    // mark too, or the stored row comes back as a request they typed.
    if (options?.hostAuthored === true) payload.host_authored = true;
    if (options?.project_path) payload.project_path = normalizeProjectSessionPath(options.project_path);
    if (options?.expert_id) payload.expert_id = String(options.expert_id).trim();
    if (options?.tabId) payload.event_scope_id = options.tabId;
	if (options?.im_platform) payload.im_platform = String(options.im_platform).trim();
	if (options?.im_target_uid) payload.im_target_uid = String(options.im_target_uid).trim();
	if (options?.im_task_title) payload.im_task_title = String(options.im_task_title).trim();
	if (options?.im_is_group !== undefined) payload.im_is_group = options.im_is_group === true;
    if (options?.no_workflow_interception) payload.no_workflow_interception = true;
    if (options?.mcp_resources && options.mcp_resources.length > 0) payload.mcp_resources = options.mcp_resources;
    return payload;
}

function backendStatePromptHistory(state: any): PromptHistoryEntry[] {
    return promptHistoryFromPersisted(
        state?.prompts ?? state?.Prompts,
        state?.prompt_attachments ?? state?.PromptAttachments,
    );
}

function parseSerializedMessages(serialized: string | null): ChatMessage[] {
    if (!serialized) return [];
    try {
        const parsed = JSON.parse(serialized);
        return Array.isArray(parsed) ? parsed.map(sanitizeChatMessageForDisplay) as ChatMessage[] : [];
    } catch {
        return [];
    }
}

function legacyClearAIAssistantUIState() {
    try {
        localStorage.removeItem(AI_ASSISTANT_HISTORY_STORAGE_KEY);
        localStorage.removeItem(AI_ASSISTANT_PROMPT_HISTORY_STORAGE_KEY);
        localStorage.removeItem(AI_ASSISTANT_CONTEXT_BOUNDARY_STORAGE_KEY);
    } catch {
        // localStorage unavailable - ignore
    }
}

function backendStateMessages(state: any): ChatMessage[] {
    const raw = state?.messages || state?.Messages || [];
    if (!Array.isArray(raw)) return [];
    return raw
        // The persisted goal checklist card rides along (it feeds the float
        // after a reload; coding tabs keep theirs in tab state instead).
        .filter((m: any) => m && m.id && m.role && m.role !== 'progress' && (m.role !== 'system' || (m.kind === 'goalChecklist' && !!String(m.content || '').trim())))
        .map(sanitizeChatMessageForDisplay) as ChatMessage[];
}

function backendStateBoundary(state: any): string | null {
    const value = String(state?.context_boundary_message_id || state?.ContextBoundaryMessageID || '').trim();
    return value || null;
}

interface ActiveRound {
    generation: number;
    phase: 'idle' | 'requesting' | 'streaming';
    assistantMessageId: string | null;
    requestId: string;
    sessionKey?: string;
    /** Original user text, used by the response event handler for clear_ui decisions. */
    userText?: string;
}

interface StreamTokenBuffer {
    requestId: string;
    assistantMessageId: string;
    // Normalized pieces waiting for one paint. They stay separate so a role
    // prefix that closes on one piece does not strip the pieces after it.
    parts: string[];
    /** Transport sequence for each part. Reasoning tokens own a timeline row by it. */
    sequences: Array<number | undefined>;
    flushTimer: ReturnType<typeof setTimeout> | null;
    hasRenderedFirstToken: boolean;
}

const STREAM_SNAPSHOT_DEDUP_MIN_CHARS = 16;
const STREAM_SNAPSHOT_OVERLAP_MIN_CHARS = 24;

interface StreamAppendResult {
    delta: string;
    snapshotMode: boolean;
}

/**
 * Transcript store living outside React state. The hook used to hold
 * `messages` in useState inside App, so every 80ms stream flush re-rendered
 * the entire application tree (~25k DOM nodes) — the render churn behind the
 * WebView renderer OOM. With an external store, only the panel subscribing
 * via useSyncExternalStore re-renders per flush.
 */
export interface AssistantMessagesStore {
    get: () => ChatMessage[];
    set: (next: ChatMessage[] | ((prev: ChatMessage[]) => ChatMessage[])) => void;
    subscribe: (listener: () => void) => () => void;
}

function createAssistantMessagesStore(initial: ChatMessage[]): AssistantMessagesStore {
    let value = initial;
    const listeners = new Set<() => void>();
    return {
        get: () => value,
        set(next) {
            const resolved = typeof next === 'function' ? (next as (prev: ChatMessage[]) => ChatMessage[])(value) : next;
            if (resolved === value) return;
            value = resolved;
            for (const listener of [...listeners]) listener();
        },
        subscribe(listener) {
            listeners.add(listener);
            return () => { listeners.delete(listener); };
        },
    };
}

/**
 * Progress store, same shape as the transcript store. The progress list used
 * to live in useState inside App, so every 250ms progress flush re-rendered
 * the entire application root — App carries 119 typed useState and renders
 * the panel, the sidebar and the task list under it. Progress arrives in
 * bursts during a coding turn, so that was four full root renders a second
 * while the agent was working. The store keeps the value outside React
 * state; only the panel subscribed to it re-renders.
 */
export interface AssistantProgressStore {
    get: () => ChatMessage[];
    set: (next: ChatMessage[] | ((prev: ChatMessage[]) => ChatMessage[])) => void;
    subscribe: (listener: () => void) => () => void;
}

function createAssistantProgressStore(initial: ChatMessage[]): AssistantProgressStore {
    let value = initial;
    const listeners = new Set<() => void>();
    return {
        get: () => value,
        set(next) {
            const resolved = typeof next === 'function' ? (next as (prev: ChatMessage[]) => ChatMessage[])(value) : next;
            if (resolved === value) return;
            value = resolved;
            for (const listener of [...listeners]) listener();
        },
        subscribe(listener) {
            listeners.add(listener);
            return () => { listeners.delete(listener); };
        },
    };
}

interface StreamAppendState {
    content: string;
    reasoning: string;
    contentSnapshotMode: boolean;
    reasoningSnapshotMode: boolean;
    contentRole?: RolePrefixStreamCursor;
    reasoningRole?: RolePrefixStreamCursor;
    contentLane?: StreamLane;
    reasoningLane?: StreamLane;
    /**
     * Bubble text after this round's prose clear and before its content
     * tokens. Undefined until that first content token. "" is a real baseline.
     */
    contentBaseline?: string;
}

/**
 * Dedup bookkeeping for one stream lane (content or reasoning). The previous
 * implementation folded every token through the role-prefix cursor into one
 * ever-growing string — `content + delta` plus a full `startsWith` rescan,
 * O(n) allocation per token and O(n²) over a long stream. That sustained
 * multi-MB/s churn is what starved the WebView renderer into the OOM crash.
 *
 * Accepted pieces sit in `pending` instead. `folded` only catches up when a
 * compare genuinely needs the materialized text: a Browser/Tool marker inside
 * pending (a strip could change lengths), a snapshot candidate as long as the
 * accumulated text, or an incoming piece longer than the suffix window.
 * Ordinary delta tokens cost O(1) plus an O(delta) regex.
 */
interface StreamLane {
    folded: string;
    pending: string[];
    pendingLen: number;
    pendingRoleWord: boolean;
    tail: string;
}

const STREAM_LANE_TAIL_CHARS = 8192;
const STREAM_LANE_ROLE_WORD = /Browser|Tool/;
// "Browser"/"Tool" are ≤7 chars; an 8-char edge catches a marker split
// across two pieces ("Brow" + "ser: ...").
const STREAM_LANE_EDGE_CHARS = 8;

function freshStreamLane(folded: string): StreamLane {
    return {
        folded,
        pending: [],
        pendingLen: 0,
        pendingRoleWord: false,
        tail: folded.length > STREAM_LANE_TAIL_CHARS ? folded.slice(-STREAM_LANE_TAIL_CHARS) : folded,
    };
}

function streamLaneFor(state: StreamAppendState, kind: 'content' | 'reasoning'): StreamLane {
    const field = kind === 'content' ? 'contentLane' : 'reasoningLane';
    let lane = state[field];
    if (lane) return lane;
    const initial = typeof state[kind] === 'string' ? state[kind] : '';
    lane = freshStreamLane(initial);
    state[field] = lane;
    // Keep `state.content`/`state.reasoning` reading the materialized text so
    // callers holding the old shape see identical values. Writes rebuild the
    // lane — the reject path resets by assigning "".
    Object.defineProperty(state, kind, {
        configurable: true,
        enumerable: true,
        get: () => {
            materializeStreamLane(state, kind);
            return state[field]!.folded;
        },
        set: (value: string) => {
            state[field] = freshStreamLane(value || '');
        },
    });
    return lane;
}

function materializeStreamLane(state: StreamAppendState, kind: 'content' | 'reasoning'): void {
    const lane = state[kind === 'content' ? 'contentLane' : 'reasoningLane'];
    if (!lane || lane.pending.length === 0) return;
    // Fold piece by piece, not the joined chunk: a prefix that closes inside
    // pending resets the fed stream and post-strip pieces recover onto the
    // stripped text ("Hello\n" + "Brow" + "ser: " + " kept" folds to "Hello
    // kept", while the joined chunk truncates at the prefix to "Hello").
    const pieces = lane.pending;
    const cursor = streamRoleCursor(state, kind);
    for (const piece of pieces) {
        lane.folded = appendRolePrefixStrip(cursor, lane.folded + piece);
    }
    lane.tail = lane.folded.length > STREAM_LANE_TAIL_CHARS ? lane.folded.slice(-STREAM_LANE_TAIL_CHARS) : lane.folded;
    lane.pending = [];
    lane.pendingLen = 0;
    lane.pendingRoleWord = false;
}

// The suffix of fed (folded + pending) text, at least minChars when available.
// Dedup compares only ever need the last |incoming| characters.
function streamLaneFedSuffix(lane: StreamLane, minChars: number): string {
    let suffix = '';
    for (let i = lane.pending.length - 1; i >= 0 && suffix.length < minChars; i -= 1) {
        suffix = lane.pending[i] + suffix;
    }
    if (suffix.length < minChars) {
        const needed = Math.min(minChars - suffix.length, lane.tail.length);
        if (needed > 0) suffix = lane.tail.slice(-needed) + suffix;
    }
    return suffix;
}

function streamLanePush(state: StreamAppendState, kind: 'content' | 'reasoning', piece: string): void {
    const lane = streamLaneFor(state, kind);
    lane.pending.push(piece);
    lane.pendingLen += piece.length;
    if (!lane.pendingRoleWord && STREAM_LANE_ROLE_WORD.test(streamLaneFedSuffix(lane, STREAM_LANE_EDGE_CHARS) + piece)) {
        lane.pendingRoleWord = true;
    }
}

/**
 * streamAppendDelta on lazily-folded text. Without a role marker in pending,
 * folded + pending IS the folded text (a strip needs a Browser/Tool match),
 * so `fedLen` is the exact existing length and the dedup branches reduce to
 * length gates and a bounded suffix compare. Anything ambiguous materializes
 * and runs the original function verbatim.
 */
function streamAppendDeltaLazy(state: StreamAppendState, kind: 'content' | 'reasoning', incoming: string, snapshotMode = false): StreamAppendResult {
    const lane = streamLaneFor(state, kind);
    const fedLen = lane.folded.length + lane.pendingLen;
    if (!fedLen || !incoming) return { delta: incoming, snapshotMode: false };
    // Under DEDUP_MIN no branch can fire; under OVERLAP_MIN only the
    // equality/prefix branches can, and both require |incoming| >= |existing|.
    if (incoming.length < STREAM_SNAPSHOT_DEDUP_MIN_CHARS) return { delta: incoming, snapshotMode: false };
    const materialized = (): StreamAppendResult => {
        materializeStreamLane(state, kind);
        return streamAppendDelta(lane.folded, incoming, snapshotMode);
    };
    if (lane.pendingRoleWord || incoming.length >= fedLen) return materialized();
    if (incoming.length < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) return { delta: incoming, snapshotMode: false };
    if (incoming.length > STREAM_LANE_TAIL_CHARS) return materialized();
    const existingSuffix = streamLaneFedSuffix(lane, incoming.length);
    if (
        existingSuffix.endsWith(incoming)
        && codePointLength(incoming.trim(), STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) >= STREAM_SNAPSHOT_OVERLAP_MIN_CHARS
    ) {
        return snapshotMode ? { delta: '', snapshotMode: true } : { delta: incoming, snapshotMode: false };
    }
    if (codePointLength(incoming, STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) {
        return { delta: incoming, snapshotMode: false };
    }
    const overlapUnits = longestAlignedOverlapUnits(existingSuffix, incoming);
    if (overlapUnits < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) return { delta: incoming, snapshotMode: false };
    if (codePointLengthUntil(incoming, overlapUnits) < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) {
        return { delta: incoming, snapshotMode: false };
    }
    return { delta: incoming.slice(overlapUnits), snapshotMode: true };
}

interface ResponseTimeoutController {
    generation: number;
    requestId: string;
    assistantMessageId: string;
    reset: () => void;
    stop: () => void;
}

// ~12fps for streamed text is visually indistinguishable from 30fps, and each
// flush is a full App-render + transcript pass. The previous 80ms cadence paid
// that cost three times as often — sustained multi-MB/s churn during a long
// coding turn is what pushed the WebView renderer into the OOM crash.
const STREAM_TOKEN_FLUSH_MS = 80;
/** Leading+trailing window for progress-message renders in App. */
const PROGRESS_MESSAGE_FLUSH_MS = 250;
// Hidden pages cannot paint, so the per-frame cadence is pure churn: the same
// bytes land via the stream-done flush or when the window comes back. A slow
// timer keeps the pending-parts buffer bounded without paying a render each
// 80ms — the failure mode that drove the renderer's memory into OOM while a
// long coding-agent turn streamed behind an occluded window.
const STREAM_TOKEN_FLUSH_HIDDEN_MS = 500;
// Every flush copies the accumulated tail once (content + delta). At 12fps a
// 256KB response rewrites ~3MB/s of string churn on its own — the OOM profile.
// Back off as the tail grows: a long answer appearing in slightly larger
// chunks beats the renderer dying mid-stream.
const STREAM_TOKEN_FLUSH_TAIL_MID_MS = 160;
const STREAM_TOKEN_FLUSH_TAIL_MID_CHARS = 64 * 1024;
const STREAM_TOKEN_FLUSH_TAIL_SLOW_MS = 320;
const STREAM_TOKEN_FLUSH_TAIL_SLOW_CHARS = 256 * 1024;

function streamTokenFlushDelay(tailChars: number, hidden: boolean): number {
    if (hidden) return STREAM_TOKEN_FLUSH_HIDDEN_MS;
    if (tailChars >= STREAM_TOKEN_FLUSH_TAIL_SLOW_CHARS) return STREAM_TOKEN_FLUSH_TAIL_SLOW_MS;
    if (tailChars >= STREAM_TOKEN_FLUSH_TAIL_MID_CHARS) return STREAM_TOKEN_FLUSH_TAIL_MID_MS;
    return STREAM_TOKEN_FLUSH_MS;
}

function createIdleRound(generation: number): ActiveRound {
    return {
        generation,
        phase: 'idle',
        assistantMessageId: null,
        requestId: '',
    };
}

function isRoundIdle(round: ActiveRound): boolean {
    return round.phase === 'idle' && round.assistantMessageId === null;
}

function sameActiveRound(left: ActiveRound, right: ActiveRound): boolean {
    return left.generation === right.generation
        && left.phase === right.phase
        && left.assistantMessageId === right.assistantMessageId
        && left.requestId === right.requestId
        && (left.sessionKey || '') === (right.sessionKey || '');
}

const IDLE_ROUND: ActiveRound = createIdleRound(0);

function isAssistantPlaceholder(msg: ChatMessage): boolean {
    return msg.role === 'assistant' && msg.content === '' && !msg.reasoning && !msg.fields?.length && !msg.thumbnailBase64 && !msg.localFilePaths?.length && !msg.localFilePath;
}



function appendAssistantPlaceholder(messages: ChatMessage[], assistantMessageId: string, requestId = '', sessionKey?: string): ChatMessage[] {
    const index = messages.findIndex(msg => msg.id === assistantMessageId);
    if (index >= 0) return messages;
    const ownerSessionKey = normalizeRuntimeSessionKey(sessionKey || getActiveSessionKey() || 'desktop-user');
    return [...messages, {
        id: assistantMessageId,
        role: 'assistant',
        content: '',
        requestId: requestId || undefined,
        sessionKey: ownerSessionKey,
        timestamp: Date.now(),
    }];
}

function updateTailMessage(messages: ChatMessage[], messageId: string | null, updater: (message: ChatMessage) => ChatMessage | null): ChatMessage[] | null {
    if (!messageId || messages.length === 0) return null;
    const lastIndex = messages.length - 1;
    if (messages[lastIndex].id !== messageId) return null;
    const updated = updater(messages[lastIndex]);
    if (updated === messages[lastIndex]) return messages;
    if (updated === null) {
        return messages.slice(0, -1);
    }
    const next = [...messages];
    next[lastIndex] = updated;
    return next;
}

function updateMessageById(messages: ChatMessage[], messageId: string | null, updater: (message: ChatMessage) => ChatMessage | null): ChatMessage[] {
    if (!messageId) return messages;
    const index = findLastIndex(messages, msg => msg.id === messageId);
    if (index < 0) return messages;
    const updated = updater(messages[index]);
    if (updated === messages[index]) return messages;
    if (updated === null) {
        return removeMessageAtIndex(messages, index);
    }
    const next = [...messages];
    next[index] = updated;
    return next;
}

export function applyBufferedStreamParts(
    messages: ChatMessage[],
    assistantMessageId: string,
    parts: string[],
    sequences: Array<number | undefined>,
): ChatMessage[] {
    if (!assistantMessageId || parts.length === 0 || messages.length === 0) return messages;
    const lastIndex = messages.length - 1;
    const index = messages[lastIndex].id === assistantMessageId
        ? lastIndex
        : findLastIndex(messages, message => message.id === assistantMessageId);
    if (index < 0) return messages;
    const original = messages[index];
    let updated = original;
    for (let i = 0; i < parts.length; i++) {
        const part = parts[i];
        const sequence = sequences[i];
        const reasoning = part.startsWith("\x01");
        const current = updated;
        updated = appendTokenToMessage(
            current,
            part,
            reasoning ? sequence : undefined,
            reasoning && !!sequence && messageOwnsCodingSequence(current, sequence),
        );
    }
    if (updated === original) return messages;
    const next = [...messages];
    next[index] = updated;
    return next;
}

// One round has one id. When the backend replaces the id, every row already
// stamped with the old one moves with it, including a steer that landed first.
function reassignRoundRequestId(messages: ChatMessage[], oldRequestId: string, nextRequestId: string): ChatMessage[] {
    const previous = oldRequestId.trim();
    const next = nextRequestId.trim();
    if (!previous || !next || previous === next) return messages;
    let changed = false;
    const updated = messages.map((message) => {
        if ((message.requestId || '').trim() !== previous) return message;
        changed = true;
        return { ...message, requestId: next };
    });
    return changed ? updated : messages;
}

// Put a steer inside its own round: copy that assistant row's id, and insert
// after the row (and after steers already in the round). Appending at the tail
// once a later turn exists makes that later user row end the new turn.
function insertRoundSteer(
    messages: ChatMessage[],
    assistantMessageId: string,
    fallbackRequestId: string,
    create: (requestId: string) => ChatMessage,
): ChatMessage[] {
    const hostId = assistantMessageId.trim();
    let hostIndex = -1;
    if (hostId) {
        for (let i = messages.length - 1; i >= 0; i--) {
            if (messages[i]?.id === hostId && messages[i]?.role === 'assistant') {
                hostIndex = i;
                break;
            }
        }
    }
    const requestId = (hostIndex >= 0 ? messages[hostIndex]?.requestId || '' : fallbackRequestId).trim();
    const steer = create(requestId);
    if (hostIndex < 0) return [...messages, steer];
    let insertAt = hostIndex + 1;
    while (insertAt < messages.length) {
        const message = messages[insertAt];
        if (message?.role === 'assistant') break;
        if (message?.role === 'user') {
            const laterRound = (message.requestId || '').trim();
            if (!requestId || laterRound !== requestId) break;
        }
        insertAt += 1;
    }
    if (insertAt >= messages.length) return [...messages, steer];
    const next = messages.slice();
    next.splice(insertAt, 0, steer);
    return next;
}

function updateMessageByRequestId(messages: ChatMessage[], requestId: string | null, updater: (message: ChatMessage) => ChatMessage | null): ChatMessage[] {
    const normalizedRequestId = typeof requestId === 'string' ? requestId.trim() : '';
    if (!normalizedRequestId) return messages;
    const index = findLastIndex(messages, msg => msg.role === 'assistant' && msg.requestId === normalizedRequestId);
    if (index < 0) return messages;
    const updated = updater(messages[index]);
    if (updated === messages[index]) return messages;
    if (updated === null) {
        return removeMessageAtIndex(messages, index);
    }
    const next = [...messages];
    next[index] = updated;
    return next;
}

function hasRoundMessage(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null): boolean {
    if (assistantMessageId && findLastIndex(messages, msg => msg.id === assistantMessageId) >= 0) {
        return true;
    }
    const normalizedRequestId = typeof requestId === 'string' ? requestId.trim() : '';
    return !!normalizedRequestId && findLastIndex(messages, msg => msg.role === 'assistant' && msg.requestId === normalizedRequestId) >= 0;
}

function updateRoundMessage(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null, updater: (message: ChatMessage) => ChatMessage | null): ChatMessage[] {
    const updatedTail = updateTailMessage(messages, assistantMessageId, updater);
    if (updatedTail) return updatedTail;
    const updatedById = updateMessageById(messages, assistantMessageId, updater);
    if (updatedById !== messages) return updatedById;
    return updateMessageByRequestId(messages, requestId, updater);
}

function markLatestConfirmationAsRunning(messages: ChatMessage[]): ChatMessage[] {
    const index = findLastIndex(messages, message => message.role === 'assistant' && !!message.confirmation);
    if (index < 0) return messages;
    const target = messages[index];
    const confirmation = target.confirmation;
    if (!confirmation) return messages;
    const nextStatus = 'running';
    if (confirmation.status === nextStatus) return messages;
    const next = [...messages];
    next[index] = {
        ...target,
        confirmation: {
            ...confirmation,
            status: nextStatus,
        },
    };
    return next;
}

// P0-4 credential gate: terminal statuses a credential card can end in.
// 'running' is NOT terminal — the confirm click marks it while the fenced
// tool call executes, and the terminal update lands afterwards.
const credentialCardTerminalStatuses = new Set(['cancelled', 'canceled', 'expired', 'confirmed', 'void']);

// credentialCardIdleBypassWindowMs bounds how long a pending credential card
// keeps bypassing the wait-for-idle send discipline. Must stay longer than
// the 2-minute backend fence so a genuinely pending card always qualifies.
const credentialCardIdleBypassWindowMs = 3 * 60 * 1000;

// setCredentialCardStatusInMessages moves credential cards (taskType
// 'credential') to a terminal status. Every channel that can resolve a card
// MUST do this: a resolved card left 'pending' in the persisted message list
// keeps hasPendingCredentialCard latched forever and silently disables the
// wait-for-idle send discipline for the rest of the session. Only credential
// cards are touched — plan confirmations manage their own status lifecycle.
// When cardId is omitted, all non-terminal credential cards are updated (the
// free-text void path, which deterministically voids every pending card).
function setCredentialCardStatusInMessages(messages: ChatMessage[], status: string, cardId?: string): ChatMessage[] {
    let changed = false;
    const next = messages.map(message => {
        const card = message.confirmation;
        if (!card || card.taskType !== 'credential') return message;
        if (cardId && card.id !== cardId) return message;
        const current = (card.status || '').trim().toLowerCase();
        if (credentialCardTerminalStatuses.has(current)) return message; // already terminal
        if (current === status.trim().toLowerCase()) return message;
        changed = true;
        return { ...message, confirmation: { ...card, status } };
    });
    return changed ? next : messages;
}

function findLatestConfirmationAction(messages: ChatMessage[], command: string): ChatAction | undefined {
    const index = findLastIndex(messages, message => message.role === 'assistant' && !!message.confirmation);
    if (index < 0) return undefined;
    return messages[index].actions?.find(action => action.command === command);
}

function isConfirmationApprovalAction(action: ChatAction | undefined): boolean {
    if (!action) return false;
    const text = `${action.label} ${action.command}`.toLocaleLowerCase();
    if (text.includes('cancel') || text.includes('reject')) return false;
    return true;
}

function localizedExecutionActionText(command: string, label: string | undefined, lang: string): string | undefined {
    const normalizedLabel = (label || '').trim().toLowerCase();
    if (/^__confirm_execution__\s+\S+$/.test(command)) {
        if (!normalizedLabel || normalizedLabel === 'confirm and start') {
            return localizeText(lang, "Confirm and start", "\u786e\u8ba4\u5e76\u5f00\u59cb", "\u78ba\u8a8d\u4e26\u958b\u59cb");
        }
        return label;
    }
    if (/^__cancel_execution__\s+\S+$/.test(command)) {
        if (!normalizedLabel || normalizedLabel === 'cancel') {
            return localizeText(lang, "Cancel", "\u53d6\u6d88", "\u53d6\u6d88");
        }
        return label;
    }
    return label;
}

// nextCodingTimelineSequence / normalizeCodingTimelineSequence /
// codingTimelineSequenceIsTaken / codingRowStartedAt / insertCodingTimelineItem
// and the tool lifecycle merges live in codingAgentTimeline.ts — shared with
// the mirrored cloud/remote trail builders.

/**
 * Live transcript ceiling. The rendered window is already the last
 * ~CONVERSATION_VIEW_HOT_MESSAGES rows and deep history is served by the
 * server-side archive dialog, so keeping the whole session in memory only
 * grows every per-flush scan and the retained set. The cut reuses
 * conversationViewCut so it lands on a turn boundary, never mid-round.
 */
const MAX_LIVE_TRANSCRIPT_MESSAGES = 500;

/**
 * A markdown rule or step banner must not open its own 思考过程. When it
 * arrives next to the current thought, keep the sequence so the following
 * prose stays on that thought. The banner text itself is discarded.
 */
function noteBlankCodingThought(
    timeline: CodingAgentTimelineItem[],
    sequence: number,
): CodingAgentTimelineItem[] | undefined {
    const last = timeline[timeline.length - 1];
    const lastSequence = last?.lastSequence || last?.sequence || 0;
    if (last?.kind !== 'thinking' || lastSequence + 1 !== sequence) return undefined;
    if ((last.lastSequence || last.sequence) === sequence) return timeline;
    const content = last.content.endsWith('\n') ? last.content : `${last.content}\n`;
    return [...timeline.slice(0, -1), { ...last, content, lastSequence: sequence }];
}

function reasoningKeepingBreak(reasoning: string | undefined): string | undefined {
    if (!reasoning || reasoning.endsWith('\n')) return reasoning;
    return `${reasoning}\n`;
}

/**
 * A finished rule or step banner is dropped, except when it continues a thought
 * that still has an open code fence. An unfinished "-" stays; it may be a sign
 * or the start of a list.
 */
function codingReasoningDeltaIsBanner(
    timeline: CodingAgentTimelineItem[] | undefined,
    delta: string,
    sequence: number,
    continueOwned: boolean,
): boolean {
    if (!codingThoughtDeltaIsChrome(delta)) return false;
    return !codingThoughtHasOpenFence(codingFenceHostContent(timeline, sequence, continueOwned));
}

function codingFenceHostContent(
    timeline: CodingAgentTimelineItem[] | undefined,
    sequence: number,
    continueOwned: boolean,
): string {
    if (!timeline?.length) return '';
    if (continueOwned && sequence > 0) {
        for (let i = timeline.length - 1; i >= 0; i--) {
            const item = timeline[i];
            if (item.kind !== 'thinking') continue;
            const end = item.lastSequence || item.sequence;
            if (sequence >= item.sequence && sequence <= end) return item.content || '';
        }
    }
    const last = timeline[timeline.length - 1];
    if (last?.kind !== 'thinking') return '';
    const lastSequence = last.lastSequence || last.sequence || 0;
    if (lastSequence + 1 === sequence) return last.content || '';
    return '';
}

function appendAdjacentCodingThought(
    timeline: CodingAgentTimelineItem[],
    content: string,
    sequence: number,
    timestamp: number,
): CodingAgentTimelineItem[] | null {
    const last = timeline[timeline.length - 1];
    const lastSequence = last?.lastSequence || last?.sequence || 0;
    if (last?.kind !== 'thinking' || lastSequence + 1 !== sequence) return null;
    return [...timeline.slice(0, -1), {
        ...last,
        content: `${last.content}${content}`,
        lastSequence: sequence,
        timestamp,
        startedAt: codingRowStartedAt(last, timestamp),
    }];
}

// A coalesced reasoning payload has one transport sequence. Pieces after the
// first extend the thought that already owns it. Widening lastSequence would
// occupy the next event's number and that event would be dropped.
function extendOwnedCodingThought(
    timeline: CodingAgentTimelineItem[],
    content: string,
    sequence: number,
): CodingAgentTimelineItem[] | null {
    const index = timeline.findIndex((item) =>
        item.kind === 'thinking'
        && sequence >= item.sequence
        && sequence <= (item.lastSequence || item.sequence),
    );
    if (index < 0) return null;
    const next = timeline.slice();
    const item = next[index];
    const timestamp = Date.now();
    next[index] = {
        ...item,
        content: `${item.content}${content}`,
        timestamp,
        startedAt: codingRowStartedAt(item, timestamp),
    };
    return next;
}

function messageOwnsCodingSequence(message: ChatMessage, sequence?: number): boolean {
    const preferred = normalizeCodingTimelineSequence(sequence);
    if (!preferred) return false;
    if (codingTimelineSequenceIsTaken(message.pendingCodingThoughts || [], preferred)) return true;
    return !!message.codingTimeline?.length && codingTimelineSequenceIsTaken(message.codingTimeline, preferred);
}

function applyStreamPartsToMessages(messages: ChatMessage[], assistantMessageId: string, parts: string[], eventSequence?: number): ChatMessage[] {
    const apply = (message: ChatMessage) => applyNormalizedStreamParts(message, parts, eventSequence);
    return updateTailMessage(messages, assistantMessageId, apply)
        ?? updateMessageById(messages, assistantMessageId, apply);
}

function applyNormalizedStreamParts(message: ChatMessage, parts: string[], eventSequence?: number): ChatMessage {
    if (parts[0]?.startsWith('\x01') && messageOwnsCodingSequence(message, eventSequence)) {
        return message;
    }
    let current = message;
    let claimedReasoning = false;
    for (const part of parts) {
        if (!part) continue;
        const reasoning = part.startsWith('\x01');
        const next = appendTokenToMessage(
            current,
            part,
            reasoning ? eventSequence : undefined,
            reasoning && claimedReasoning,
        );
        if (next === current) continue;
        current = next;
        if (reasoning) claimedReasoning = true;
    }
    return current;
}

// codingToolLifecycleMatches / replaceMatchingCodingToolStart /
// mergeCodingToolProgress / replaceLateCodingToolStart live in
// codingAgentTimeline.ts, shared with the mirrored remote/cloud trails.

/** True when the last reasoning line is a status bullet. Does not copy the line. */
function lastReasoningLineIsStatusBullet(existing: string): boolean {
    if (!existing) return false;
    const nl = existing.lastIndexOf("\n");
    let i = nl < 0 ? 0 : nl + 1;
    const n = existing.length;
    while (i < n) {
        const code = existing.charCodeAt(i);
        if (code === 32 || code === 9 || code === 13 || code === 11 || code === 12 || code === 160) {
            i++;
            continue;
        }
        break;
    }
    return i + 1 < n && existing.charCodeAt(i) === 0x2022 && existing.charCodeAt(i + 1) === 32;
}

function appendTokenToMessage(message: ChatMessage, delta: string, eventSequence?: number, continueOwnedSequence = false): ChatMessage {
    if (isRejectedRoundContentToken(delta)) {
        return rejectStreamedAssistantContent(message);
    }
    // Reasoning tokens are prefixed with \x01 by the backend to distinguish
    // them from content tokens. They represent the model's thinking phase.
    if (delta.startsWith('\x01')) {
        const reasoningDelta = sanitizeAIAssistantFinalText(delta.slice(1));
        const existingReasoning = message.reasoning || '';
        // A closer can finish a tag that started in the previous delta. An
        // empty delta is still worth a pass when that fragment is already shown.
        if (!reasoningDelta && !hasLeakedReasoningProtocol(existingReasoning)) return message;
        // Status milestones are rendered as bullet lines in the same reasoning
        // panel. When the model begins streaming after one, keep the two sources
        // on separate lines instead of merging the first token into the status.
        const needsStatusBoundary = lastReasoningLineIsStatusBullet(existingReasoning) && !reasoningDelta.startsWith('\n');
        const rawNextReasoning = !reasoningDelta
            ? existingReasoning
            : (existingReasoning
                ? `${existingReasoning}${needsStatusBoundary ? '\n' : ''}${reasoningDelta}`
                : reasoningDelta);
        const reasoningWindow = `${existingReasoning.slice(-24)}${reasoningDelta}`;
        const nextReasoning = stripGrowingRolePrefix(
            "truncate",
            message.id,
            hasLeakedReasoningProtocol(reasoningWindow) ? stripLeakedReasoningProtocol(rawNextReasoning) : rawNextReasoning,
        );
        if (nextReasoning !== rawNextReasoning) markStreamTextReplacement(message.id);
        if (!reasoningDelta) {
            if (nextReasoning === (message.reasoning || '')) return message;
            return { ...message, reasoning: nextReasoning || undefined };
        }
        if (nextReasoning === message.reasoning) return message;
        // A turn becomes a coding timeline only after its first structured tool
        // event. Until then it remains an ordinary assistant reasoning stream.
        const timeline = message.codingTimeline;
        if (!timeline?.length) {
            const pendingCodingThoughts = message.pendingCodingThoughts || [];
            const preferredSequence = normalizeCodingTimelineSequence(eventSequence);
            if (preferredSequence && codingTimelineSequenceIsTaken(pendingCodingThoughts, preferredSequence)) {
                if (!continueOwnedSequence || codingReasoningDeltaIsBanner(pendingCodingThoughts, reasoningDelta, preferredSequence, true)) return message;
                const extended = extendOwnedCodingThought(pendingCodingThoughts, reasoningDelta, preferredSequence);
                return {
                    ...message,
                    reasoning: nextReasoning || undefined,
                    reasoningLive: true,
                    ...(extended ? {
                        pendingCodingThoughts: extended,
                        reasoningStartSequence: message.reasoning?.trim()
                            ? message.reasoningStartSequence
                            : eventSequence,
                    } : {}),
                };
            }
            const sequence = nextCodingTimelineSequence(pendingCodingThoughts, eventSequence);
            if (codingReasoningDeltaIsBanner(pendingCodingThoughts, reasoningDelta, sequence, false)) {
                const noted = noteBlankCodingThought(pendingCodingThoughts, sequence);
                if (!noted) return message;
                return {
                    ...message,
                    reasoning: noted === pendingCodingThoughts ? message.reasoning : reasoningKeepingBreak(message.reasoning),
                    reasoningLive: true,
                    pendingCodingThoughts: noted,
                };
            }
            const thoughtAt = Date.now();
            const adjacentThoughts = appendAdjacentCodingThought(pendingCodingThoughts, reasoningDelta, sequence, thoughtAt);
            const thought: CodingAgentTimelineItem = {
                id: nextId(),
                sequence,
                kind: 'thinking',
                content: reasoningDelta,
                timestamp: thoughtAt,
                startedAt: thoughtAt,
            };
            return {
                ...message,
                reasoning: nextReasoning || undefined,
                reasoningLive: true,
                pendingCodingThoughts: adjacentThoughts || insertCodingTimelineItem(pendingCodingThoughts, thought),
                reasoningStartSequence: message.reasoning?.trim()
                    ? message.reasoningStartSequence
                    : eventSequence,
            };
        }
        const baseTimeline = timeline;
        const preferredSequence = normalizeCodingTimelineSequence(eventSequence);
        if (preferredSequence && codingTimelineSequenceIsTaken(baseTimeline, preferredSequence)) {
            if (!continueOwnedSequence || codingReasoningDeltaIsBanner(baseTimeline, reasoningDelta, preferredSequence, true)) return message;
            const extended = extendOwnedCodingThought(baseTimeline, reasoningDelta, preferredSequence);
            return {
                ...message,
                reasoning: nextReasoning || undefined,
                reasoningLive: true,
                ...(extended ? { codingTimeline: extended } : {}),
            };
        }
        const sequence = nextCodingTimelineSequence(baseTimeline, eventSequence);
        if (codingReasoningDeltaIsBanner(baseTimeline, reasoningDelta, sequence, false)) {
            const noted = noteBlankCodingThought(baseTimeline, sequence);
            if (!noted) return message;
            return {
                ...message,
                reasoning: noted === baseTimeline ? message.reasoning : reasoningKeepingBreak(message.reasoning),
                reasoningLive: true,
                codingTimeline: noted,
            };
        }
        const thoughtAt = Date.now();
        const nextTimeline = appendAdjacentCodingThought(baseTimeline, reasoningDelta, sequence, thoughtAt) || insertCodingTimelineItem(baseTimeline, {
            id: nextId(),
            sequence,
            kind: 'thinking',
            content: reasoningDelta,
            timestamp: thoughtAt,
            startedAt: thoughtAt,
        });
        return { ...message, reasoning: nextReasoning || undefined, reasoningLive: true, codingTimeline: nextTimeline };
    }

    const contentDelta = visibleAppendedChatText(delta);
    if (!contentDelta) return message;
    const rawNextContent = message.content ? message.content + contentDelta : contentDelta;
    // Tags are short. Scan the new delta plus the previous tail instead of
    // lowercasing the whole answer on every token.
    const protocolWindow = `${(message.content || "").slice(-24)}${contentDelta}`;
    const nextContent = stripGrowingRolePrefix(
        "keep-body",
        message.id,
        hasLeakedReasoningProtocol(protocolWindow) ? stripLeakedReasoningProtocol(rawNextContent) : rawNextContent,
    );
    if (nextContent !== rawNextContent) {
        markStreamTextReplacement(message.id);
        logRolePrefixDiagnostic('append-token', rawNextContent, nextContent, {
            messageId: message.id,
            requestId: message.requestId,
            deltaLen: contentDelta.length,
        });
    }
    if (nextContent === message.content) return message;
    return {
        ...message,
        content: nextContent,
        reasoningLive: false,
    };
}

function nextCodePointIndex(value: string, index: number): number {
    const code = value.charCodeAt(index);
    if (code >= 0xD800 && code <= 0xDBFF && index + 1 < value.length) {
        const next = value.charCodeAt(index + 1);
        if (next >= 0xDC00 && next <= 0xDFFF) return index + 2;
    }
    return index + 1;
}

/** Code-point length, stopping once `cap` is reached. Matches `Array.from(value).length`. */
function codePointLength(value: string, cap = Number.POSITIVE_INFINITY): number {
    let count = 0;
    for (let index = 0; index < value.length && count < cap; count++) {
        index = nextCodePointIndex(value, index);
    }
    return count;
}

function codePointLengthUntil(value: string, unitEnd: number): number {
    let count = 0;
    for (let index = 0; index < unitEnd; count++) {
        index = nextCodePointIndex(value, index);
    }
    return count;
}

/** True when `index` is strictly inside one surrogate pair. */
function overlapSplitsCodePoint(value: string, index: number): boolean {
    if (index <= 0 || index >= value.length) return false;
    const prev = value.charCodeAt(index - 1);
    const next = value.charCodeAt(index);
    return prev >= 0xD800 && prev <= 0xDBFF && next >= 0xDC00 && next <= 0xDFFF;
}

/**
 * Longest code-point-aligned length L such that incoming[0, L) is a suffix of
 * existing. A longer prefix can match when a shorter one does not (the cut
 * falls inside an emoji, or the shorter slice is not itself a suffix), so this
 * cannot be a binary search. KMP reads the incoming token and only the tail of
 * the answer.
 */
function longestAlignedOverlapUnits(existing: string, incoming: string): number {
    const patternLength = incoming.length;
    if (patternLength === 0 || existing.length === 0) return 0;
    const border = new Array<number>(patternLength);
    border[0] = 0;
    for (let i = 1, matched = 0; i < patternLength; i++) {
        while (matched > 0 && incoming.charCodeAt(i) !== incoming.charCodeAt(matched)) {
            matched = border[matched - 1];
        }
        if (incoming.charCodeAt(i) === incoming.charCodeAt(matched)) matched++;
        border[i] = matched;
    }
    let matched = 0;
    // A suffix longer than the token cannot equal a prefix of the token.
    const start = existing.length > patternLength ? existing.length - patternLength : 0;
    for (let i = start; i < existing.length; i++) {
        const code = existing.charCodeAt(i);
        while (matched > 0 && code !== incoming.charCodeAt(matched)) {
            matched = border[matched - 1];
        }
        if (code === incoming.charCodeAt(matched)) matched++;
    }
    while (matched > 0 && overlapSplitsCodePoint(incoming, matched)) {
        matched = border[matched - 1];
    }
    return matched;
}

function streamAppendDelta(existing: string, incoming: string, snapshotMode = false): StreamAppendResult {
    if (!existing || !incoming) return { delta: incoming, snapshotMode: false };
    // Thresholds use trimmed code points. A short token cannot be a snapshot,
    // and counting the whole answer here allocated one string per code point.
    if (incoming === existing && codePointLength(incoming.trim(), STREAM_SNAPSHOT_DEDUP_MIN_CHARS) >= STREAM_SNAPSHOT_DEDUP_MIN_CHARS) {
        return snapshotMode ? { delta: '', snapshotMode: true } : { delta: incoming, snapshotMode: false };
    }
    if (incoming.startsWith(existing) && codePointLength(existing.trim(), STREAM_SNAPSHOT_DEDUP_MIN_CHARS) >= STREAM_SNAPSHOT_DEDUP_MIN_CHARS) {
        return { delta: incoming.slice(existing.length), snapshotMode: true };
    }
    if (
        incoming.length >= STREAM_SNAPSHOT_OVERLAP_MIN_CHARS
        && existing.endsWith(incoming)
        && codePointLength(incoming.trim(), STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) >= STREAM_SNAPSHOT_OVERLAP_MIN_CHARS
    ) {
        return snapshotMode ? { delta: '', snapshotMode: true } : { delta: incoming, snapshotMode: false };
    }
    // UTF-16 length is an upper bound on code-point length. Ordinary tokens
    // are shorter than the overlap floor and must not walk the accumulated text.
    if (incoming.length < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS || existing.length < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) {
        return { delta: incoming, snapshotMode: false };
    }
    if (codePointLength(incoming, STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) {
        return { delta: incoming, snapshotMode: false };
    }
    const overlapUnits = longestAlignedOverlapUnits(existing, incoming);
    if (overlapUnits < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) return { delta: incoming, snapshotMode: false };
    if (codePointLengthUntil(incoming, overlapUnits) < STREAM_SNAPSHOT_OVERLAP_MIN_CHARS) {
        return { delta: incoming, snapshotMode: false };
    }
    return { delta: incoming.slice(overlapUnits), snapshotMode: true };
}

function streamRoleCursor(state: StreamAppendState, kind: "content" | "reasoning"): RolePrefixStreamCursor {
    if (kind === "content") {
        if (!state.contentRole) state.contentRole = createRolePrefixStreamCursor("keep-body");
        return state.contentRole;
    }
    if (!state.reasoningRole) state.reasoningRole = createRolePrefixStreamCursor("truncate");
    return state.reasoningRole;
}

function normalizeStreamDeltaWithState(streamState: StreamAppendState, incoming: string): string {
    if (!incoming) return '';
    // The rejected-round token is exactly a leading U+0002. Sanitizing it
    // first would turn the reset into ordinary prose.
    if (isRejectedRoundContentToken(incoming)) return incoming;
    // Keep one leading U+0001 so the reasoning lane still splits. Strip every
    // sentinel inside the body before role-prefix and snapshot matching.
    const cleaned = sanitizeAIAssistantStreamText(incoming);
    if (!cleaned || cleaned === '\x01') return '';
    if (cleaned.startsWith('\x01')) {
        const incomingReasoning = stripRolePrefixReasoning(cleaned.slice(1));
        const result = streamAppendDeltaLazy(streamState, 'reasoning', incomingReasoning, streamState.reasoningSnapshotMode);
        if (result.snapshotMode) streamState.reasoningSnapshotMode = true;
        if (!result.delta) return '';
        streamLanePush(streamState, 'reasoning', result.delta);
        return `\x01${result.delta}`;
    }
    const incomingContent = stripRolePrefixFrontend(cleaned);
    const result = streamAppendDeltaLazy(streamState, 'content', incomingContent, streamState.contentSnapshotMode);
    if (result.snapshotMode) streamState.contentSnapshotMode = true;
    if (!result.delta) return '';
    // The body above already dropped lane sentinels. Return this piece, not a
    // joined snapshot: "Brow" + "ser: ..." need the second raw piece so the
    // message write can strip the reconstructed prefix.
    streamLanePush(streamState, 'content', result.delta);
    return result.delta;
}

// applyIncomingStreamDelta is the desktop token write. Each call is one
// original delta, including one piece of a coalesced burst. Snapshot overlap
// and role-prefix stripping stay on that piece, not on the joined payload.
export function applyIncomingStreamDelta(streamState: StreamAppendState, incoming: string): string {
    return normalizeStreamDeltaWithState(streamState, incoming);
}

function appendTokenToRound(messages: ChatMessage[], assistantMessageId: string | null, delta: string, eventSequence?: number): ChatMessage[] {
    if (!assistantMessageId || !delta || messages.length === 0) return messages;
    const lastIndex = messages.length - 1;
    const tail = messages[lastIndex];
    if (tail.id === assistantMessageId) {
        const updatedTail = appendTokenToMessage(tail, delta, eventSequence);
        if (updatedTail === tail) return messages;
        const next = [...messages];
        next[lastIndex] = updatedTail;
        return next;
    }
    const index = findLastIndex(messages, message => message.id === assistantMessageId);
    if (index < 0) return messages;
    const updatedMessage = appendTokenToMessage(messages[index], delta, eventSequence);
    if (updatedMessage === messages[index]) return messages;
    const next = [...messages];
    next[index] = updatedMessage;
    return next;
}

function checkInitReadiness(): Promise<{ ready: boolean; status: AIAssistantInitStatus }> {
    return Promise.allSettled([IsAIAssistantReady(), GetAIAssistantInitStatus()]).then(([readyResult, statusResult]) => ({
        ready: readyResult.status === 'fulfilled' && !!readyResult.value,
        status: statusResult.status === 'fulfilled' ? normalizeInitStatus(statusResult.value) : 'connecting',
    }));
}

function replaceNewsMessages(messages: ChatMessage[], newsMessages: ChatMessage[]): ChatMessage[] {
    const existingNews = messages.filter(isPinnedNewsMessage);
    if (existingNews.length === newsMessages.length && existingNews.every((msg, idx) => samePinnedNews(msg, newsMessages[idx]))) {
        return messages;
    }
    const filtered = messages.filter(message => !isPinnedNewsMessage(message));
    return [...newsMessages, ...filtered];
}

function serializeNewsMessages(newsMessages: ChatMessage[]): string {
    return JSON.stringify(newsMessages.map(message => ({
        id: message.id,
        content: message.content,
        news: message.news,
    })));
}

function normalizeTraceFields(response: any, showTraceEntry: boolean): Array<{ label: string; value: string }> {
    if (!showTraceEntry) return [];
    const fields: Array<{ label: string; value: string }> = [];
    const traceSummary = typeof response?.trace_summary === 'string' ? response.trace_summary.trim() : '';
    const trialReflectSummary = typeof response?.trial_reflect_summary === 'string' ? response.trial_reflect_summary.trim() : '';
    const trialReflectStatus = typeof response?.trial_reflect_status === 'string' ? response.trial_reflect_status.trim() : '';
    const trialReflectFailures = typeof response?.trial_reflect_failures === 'number' ? response.trial_reflect_failures : 0;
    const traceEventCount = typeof response?.trace_event_count === 'number' ? response.trace_event_count : 0;
    const evidenceCount = typeof response?.evidence_count === 'number' ? response.evidence_count : 0;
    const runID = typeof response?.run_id === 'string' ? response.run_id.trim() : '';
    const jobID = typeof response?.job_id === 'string' ? response.job_id.trim() : '';
    if (traceSummary) {
        fields.push({ label: 'Trace', value: traceSummary });
    }
    if (trialReflectStatus) {
        fields.push({ label: 'Recovery', value: formatRecoveryStatus(trialReflectStatus) });
    }
    if (trialReflectFailures > 0) {
        fields.push({ label: 'Failures', value: String(trialReflectFailures) });
    }
    if (trialReflectSummary) {
        fields.push({ label: 'Trial reflect', value: trialReflectSummary });
    }
    if (traceEventCount > 0) {
        fields.push({ label: 'Trace events', value: String(traceEventCount) });
    }
    if (evidenceCount > 0) {
        fields.push({ label: 'Evidence', value: String(evidenceCount) });
    }
    if (runID) {
        fields.push({ label: 'Run ID', value: runID });
    }
    if (jobID) {
        fields.push({ label: 'Job ID', value: jobID });
    }
    return fields;
}

function isTokenFieldLabel(label: string): boolean {
    const normalized = label.trim().toLowerCase();
    return normalized === 'input tokens'
        || normalized === 'output tokens'
        || normalized === 'total tokens'
        || normalized === 'cache read tokens'
        || normalized === 'cache write tokens';
}

function isVerboseRouteFieldLabel(label: string): boolean {
    const normalized = label.trim().toLowerCase();
    return normalized === 'route task'
        || normalized === 'route source'
        || normalized === 'route model'
        || normalized === 'route reason'
        || normalized === 'route escalated';
}

function isTurnMetaFieldLabel(label: string): boolean {
    return label.trim().toLowerCase() === 'turn';
}

// Backend attaches raw session token sums for observability (Internal: true);
// the chat renders them only when the operator enables token usage.
function isSessionTokenFieldLabel(label: string): boolean {
    return label.trim().toLowerCase() === 'session_tokens';
}

// Backend attaches raw cost fields for observability (Internal: true); the
// chat UI must never render money amounts.
function isInternalCostFieldLabel(label: string): boolean {
    const normalized = label.trim().toLowerCase();
    return normalized === 'session_est_cost_rmb'
        || normalized === 'est_cost_rmb'
        || normalized === 'est_cost_usd'
        || normalized === 'session_est_cost_usd';
}

function formatDeductedCredits(n: number): string {
    if (!Number.isFinite(n) || n < 0) return '0';
    const rounded = Math.round(n * 1000) / 1000;
    const fixed = rounded.toFixed(3);
    const trimmed = fixed.replace(/0+$/, '').replace(/\.$/, '');
    return trimmed === '' ? '0' : trimmed;
}

function deductedCreditsValue(...values: unknown[]): number | null {
    for (const value of values) {
        if (typeof value === 'number' && Number.isFinite(value) && value >= 0) return value;
    }
    return null;
}

function formatCompactTokenCount(n: number): string {
    if (!Number.isFinite(n) || n < 0) return '0';
    if (n < 1000) return String(Math.round(n));
    if (n < 10000) return `${(n / 1000).toFixed(1)}k`;
    return `${Math.round(n / 1000)}k`;
}

/** Compact turn chip: route + model + tokens (no cost display). The caller
 * renders it only when the token-usage preference (show_token_usage) is on. */
function turnMetaCounterFields(
    raw: AIAssistantSendResult,
    existingFields?: Array<{ label: string; value: string }>,
): Array<{ label: string; value: string }> {
    // The caller gates this on the token-usage preference; an existing Turn
    // field (deduped here) would only come from a backend-provided label.
    if ((existingFields || []).some(field => isTurnMetaFieldLabel(field.label))) {
        return [];
    }
    const parts: string[] = [];
    const task = optionalTrimmedString(raw.route_task ?? raw.RouteTask);
    const source = optionalTrimmedString(raw.route_source ?? raw.RouteSource);
    const model = optionalTrimmedString(raw.route_model ?? raw.RouteModel);
    if (task) parts.push(task);
    if (source) parts.push(source);
    if (model) parts.push(model);
    const input = numericTokenFieldValue(raw.input_tokens, raw.InputTokens);
    const output = numericTokenFieldValue(raw.output_tokens, raw.OutputTokens);
    if (input || output) {
        parts.push(`in=${formatCompactTokenCount(input || 0)} out=${formatCompactTokenCount(output || 0)}`);
    }
    const cache = numericTokenFieldValue(raw.cache_read_tokens, raw.CacheReadTokens);
    if (cache) parts.push(`cache=${formatCompactTokenCount(cache)}`);
    const promptUpgraded = Boolean(raw.prompt_upgraded ?? raw.PromptUpgraded);
    const promptABSample = Boolean(raw.prompt_ab_sample ?? raw.PromptABSample);
    const promptSoftFull = Boolean(raw.prompt_soft_full ?? raw.PromptSoftFull);
    const promptProfile = optionalTrimmedString(raw.prompt_profile ?? raw.PromptProfile);
    if (promptUpgraded) {
        // Mid-loop light→full recovery takes precedence over A/B/soft/light tags.
        parts.push('prompt=full(upgraded)');
    } else if (promptABSample) {
        parts.push('prompt=full(ab)');
    } else if (promptSoftFull) {
        parts.push('prompt=full(soft)');
    } else if (promptProfile && promptProfile.toLowerCase() === 'light') {
        const saved = numericTokenFieldValue(
            raw.prompt_saved_tokens,
            raw.PromptSavedTokens,
        );
        if (saved) {
            parts.push(`prompt=light(-${formatCompactTokenCount(saved)})`);
        } else {
            // Derive from full/light dual-build fields when savings not precomputed.
            const full = Number(raw.prompt_full_tokens ?? raw.PromptFullTokens ?? 0);
            const light = Number(raw.prompt_light_tokens ?? raw.PromptLightTokens ?? 0);
            if (full > light && light > 0) {
                parts.push(`prompt=light(-${formatCompactTokenCount(full - light)})`);
            } else {
                parts.push('prompt=light');
            }
        }
    }
    if (raw.route_escalated || raw.RouteEscalated) {
        if ((source || '').toLowerCase() !== 'escalate') parts.push('escalated');
    }
    const credits = deductedCreditsValue(raw.credits_deducted, raw.CreditsDeducted);
    if (credits != null) {
        parts.push(`credits=${formatDeductedCredits(credits)}`);
    }
    if (parts.length === 0) return [];
    return [{ label: 'Turn', value: parts.join(' · ') }];
}

function numericTokenFieldValue(...values: unknown[]): number | undefined {
    for (const value of values) {
        if (typeof value === 'number' && Number.isFinite(value) && value > 0) return value;
    }
    return undefined;
}

function tokenUsageCounterFields(raw: AIAssistantSendResult, showTokenUsage: boolean, existingFields?: Array<{ label: string; value: string }>): Array<{ label: string; value: string }> {
    if (!showTokenUsage) return [];
    const existingLabels = new Set((existingFields || []).map(field => field.label.trim().toLowerCase()));
    const fields: Array<{ label: string; value: string }> = [];
    const add = (label: string, value?: number) => {
        if (!value || existingLabels.has(label.toLowerCase())) return;
        fields.push({ label, value: String(value) });
    };
    const input = numericTokenFieldValue(raw.input_tokens, raw.InputTokens);
    const output = numericTokenFieldValue(raw.output_tokens, raw.OutputTokens);
    const total = numericTokenFieldValue(raw.total_tokens, raw.TotalTokens) ?? ((input || output) ? (input || 0) + (output || 0) : undefined);
    add('Input tokens', input);
    add('Output tokens', output);
    add('Total tokens', total);
    add('Cache read tokens', numericTokenFieldValue(raw.cache_read_tokens, raw.CacheReadTokens));
    add('Cache write tokens', numericTokenFieldValue(raw.cache_write_tokens, raw.CacheWriteTokens));
    return fields;
}
function normalizeResponseFields(
    fields: any,
    options: { showTraceEntry?: boolean; showTokenUsage?: boolean } = {},
): Array<{ label: string; value: string }> | undefined {
    if (!Array.isArray(fields) || fields.length === 0) return undefined;
    const showTraceEntry = !!options.showTraceEntry;
    const showTokenUsage = !!options.showTokenUsage;
    const normalized = fields
        .filter(field => field && typeof field === 'object')
        .map(field => ({
            label: typeof field.label === 'string' ? field.label : (typeof field.Label === 'string' ? field.Label : ''),
            value: typeof field.value === 'string' ? field.value : (typeof field.Value === 'string' ? field.Value : ''),
        }))
        .filter(field => field.label && field.value)
        .filter(field => !isBrowserEchoFieldLabel(field.label))
        .filter(field => {
            // Money never renders. Token usage (session sums, verbose counters,
            // the Turn chip) follows show_token_usage; verbose route labels are
            // run details and follow show_ai_trace_entry.
            if (isInternalCostFieldLabel(field.label)) return false;
            if (isSessionTokenFieldLabel(field.label) || isTokenFieldLabel(field.label) || isTurnMetaFieldLabel(field.label)) return showTokenUsage;
            if (isVerboseRouteFieldLabel(field.label)) return showTraceEntry;
            return true;
        });
    return normalized.length > 0 ? normalized : undefined;
}

function normalizeStringArray(values: unknown): string[] | undefined {
    if (!Array.isArray(values)) return undefined;
    const normalized = values
        .filter((value): value is string => typeof value === 'string')
        .map(value => value.trim())
        .filter(Boolean);
    return normalized.length > 0 ? normalized : undefined;
}

function optionalTrimmedString(value: unknown): string | undefined {
    if (typeof value !== 'string') return undefined;
    const trimmed = value.trim();
    return trimmed || undefined;
}

function normalizeConfirmationLabels(raw: unknown): ChatConfirmationLabels | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const labels = raw as Record<string, unknown>;
    const normalized: ChatConfirmationLabels = {
        title: optionalTrimmedString(labels.title ?? labels.Title),
        status: optionalTrimmedString(labels.status ?? labels.Status),
        target_paths: optionalTrimmedString(labels.target_paths ?? labels.TargetPaths),
        planned_actions: optionalTrimmedString(labels.planned_actions ?? labels.PlannedActions),
        risk_flags: optionalTrimmedString(labels.risk_flags ?? labels.RiskFlags),
        revision_hints: optionalTrimmedString(labels.revision_hints ?? labels.RevisionHints),
    };
    return Object.values(normalized).some(Boolean) ? normalized : undefined;
}

function normalizeConfirmation(raw: AIAssistantResponseConfirmation | null | undefined): ChatConfirmation | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const id = typeof raw.id === 'string' ? raw.id.trim() : (typeof raw.ID === 'string' ? raw.ID.trim() : '');
    const summary = typeof raw.summary === 'string' ? raw.summary.trim() : (typeof raw.Summary === 'string' ? raw.Summary.trim() : '');
    if (!summary) return undefined;
    const taskType = typeof raw.task_type === 'string' ? raw.task_type.trim() : (typeof raw.TaskType === 'string' ? raw.TaskType.trim() : '');
    const status = typeof raw.status === 'string' ? raw.status.trim() : (typeof raw.Status === 'string' ? raw.Status.trim() : '');
    const labels = normalizeConfirmationLabels(raw.labels ?? raw.Labels);
    return {
        id,
        summary,
        taskType: taskType || undefined,
        targetPaths: normalizeStringArray(raw.target_paths ?? raw.TargetPaths),
        plannedActions: normalizeStringArray(raw.planned_actions ?? raw.PlannedActions),
        riskFlags: normalizeStringArray(raw.risk_flags ?? raw.RiskFlags),
        revisionHints: normalizeStringArray(raw.revision_hints ?? raw.RevisionHints),
        status: status || undefined,
        labels,
    };
}

function normalizeUnfinishedSlot(raw: AIAssistantResponseUnfinishedSlot | null | undefined): ChatUnfinishedSlot | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const slotID = typeof raw.slot_id === 'string' ? raw.slot_id.trim() : (typeof raw.SlotID === 'string' ? raw.SlotID.trim() : '');
    const title = typeof raw.title === 'string' ? raw.title.trim() : (typeof raw.Title === 'string' ? raw.Title.trim() : '');
    const summary = typeof raw.summary === 'string' ? raw.summary.trim() : (typeof raw.Summary === 'string' ? raw.Summary.trim() : '');
    const projectPath = typeof raw.project_path === 'string' ? raw.project_path.trim() : (typeof raw.ProjectPath === 'string' ? raw.ProjectPath.trim() : '');
    const status = typeof raw.status === 'string' ? raw.status.trim() : (typeof raw.Status === 'string' ? raw.Status.trim() : '');
    const lastToolName = typeof raw.last_tool_name === 'string' ? raw.last_tool_name.trim() : (typeof raw.LastToolName === 'string' ? raw.LastToolName.trim() : '');
    const sideEffectState = typeof raw.side_effect_state === 'string' ? raw.side_effect_state.trim() : (typeof raw.SideEffectState === 'string' ? raw.SideEffectState.trim() : '');
    const recoveryMode = typeof raw.recovery_mode === 'string' ? raw.recovery_mode.trim() : (typeof raw.RecoveryMode === 'string' ? raw.RecoveryMode.trim() : '');
    const actions = normalizeActions(raw.actions ?? raw.Actions);
    if (!slotID && !title && !summary) return undefined;
    return {
        slotID: slotID || undefined,
        title: title || undefined,
        summary: summary || undefined,
        projectPath: projectPath || undefined,
        status: status || undefined,
        lastToolName: lastToolName || undefined,
        sideEffectState: sideEffectState || undefined,
        recoveryMode: recoveryMode || undefined,
        actions,
    };
}

function normalizeRecoverableSession(raw: AIAssistantResponseRecoverableSession | null | undefined): ChatRecoverableSession | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const sessionID = typeof raw.session_id === 'string' ? raw.session_id.trim() : (typeof raw.SessionID === 'string' ? raw.SessionID.trim() : '');
    const tool = typeof raw.tool === 'string' ? raw.tool.trim() : (typeof raw.Tool === 'string' ? raw.Tool.trim() : '');
    const title = typeof raw.title === 'string' ? raw.title.trim() : (typeof raw.Title === 'string' ? raw.Title.trim() : '');
    const summary = typeof raw.summary === 'string' ? raw.summary.trim() : (typeof raw.Summary === 'string' ? raw.Summary.trim() : '');
    const projectPath = typeof raw.project_path === 'string' ? raw.project_path.trim() : (typeof raw.ProjectPath === 'string' ? raw.ProjectPath.trim() : '');
    const status = typeof raw.status === 'string' ? raw.status.trim() : (typeof raw.Status === 'string' ? raw.Status.trim() : '');
    const exitReason = typeof raw.exit_reason === 'string' ? raw.exit_reason.trim() : (typeof raw.ExitReason === 'string' ? raw.ExitReason.trim() : '');
    const resumeSessionID = typeof raw.resume_session_id === 'string' ? raw.resume_session_id.trim() : (typeof raw.ResumeSessionID === 'string' ? raw.ResumeSessionID.trim() : '');
    const resumeCount = typeof raw.resume_count === 'number' ? raw.resume_count : (typeof raw.ResumeCount === 'number' ? raw.ResumeCount : undefined);
    const lastProgress = typeof raw.last_progress === 'string' ? raw.last_progress.trim() : (typeof raw.LastProgress === 'string' ? raw.LastProgress.trim() : '');
    const actions = normalizeActions(raw.actions ?? raw.Actions);
    if (!sessionID && !title && !summary && !lastProgress) return undefined;
    return {
        sessionID: sessionID || undefined,
        tool: tool || undefined,
        title: title || undefined,
        summary: summary || undefined,
        projectPath: projectPath || undefined,
        status: status || undefined,
        exitReason: exitReason || undefined,
        resumeSessionID: resumeSessionID || undefined,
        resumeCount,
        lastProgress: lastProgress || undefined,
        actions,
    };
}

function normalizeSendResponse(
    response: AIAssistantSendResult | null | undefined,
    preferences?: { showTraceEntry?: boolean; showTokenUsage?: boolean },
): AIAssistantSendResult {
    const showTraceEntry = !!preferences?.showTraceEntry;
    const showTokenUsage = !!preferences?.showTokenUsage;
    const raw = response || {};
    const normalizedFields = normalizeResponseFields(raw.fields ?? raw.Fields, { showTraceEntry, showTokenUsage });
    const counterFields = tokenUsageCounterFields(raw, showTokenUsage, normalizedFields);
    const turnFields = showTokenUsage ? turnMetaCounterFields(raw, mergeResponseFields(normalizedFields, counterFields)) : [];
    return {
        ...raw,
        text: sanitizeAIAssistantFinalText(typeof raw.text === 'string' ? raw.text : (typeof raw.Text === 'string' ? raw.Text : '')),
        reasoning: sanitizeAIAssistantFinalText(typeof raw.reasoning === 'string' ? raw.reasoning : (typeof raw.Reasoning === 'string' ? raw.Reasoning : '')),
        error: sanitizeAIAssistantFinalText(typeof raw.error === 'string' ? raw.error : (typeof raw.Error === 'string' ? raw.Error : '')),
        fields: mergeResponseFields(mergeResponseFields(normalizedFields, counterFields), turnFields),
        actions: raw.actions ?? raw.Actions,
        confirmation: normalizeConfirmation(raw.confirmation ?? raw.Confirmation),
        unfinished_slot: normalizeUnfinishedSlot((raw as any).unfinished_slot ?? (raw as any).UnfinishedSlot ?? (raw as any).unfinished_task ?? (raw as any).UnfinishedTask),
        recoverable_session: normalizeRecoverableSession((raw as any).recoverable_session ?? (raw as any).RecoverableSession),
        local_file_path: typeof raw.local_file_path === 'string' ? raw.local_file_path : (typeof raw.LocalFilePath === 'string' ? raw.LocalFilePath : ''),
        local_file_paths: Array.isArray(raw.local_file_paths) ? raw.local_file_paths : (Array.isArray(raw.LocalFilePaths) ? raw.LocalFilePaths : undefined),
        thumbnail_base64: typeof raw.thumbnail_base64 === 'string' ? raw.thumbnail_base64 : (typeof raw.ThumbnailBase64 === 'string' ? raw.ThumbnailBase64 : ''),
        image_key: typeof raw.image_key === 'string' ? raw.image_key : (typeof raw.ImageKey === 'string' ? raw.ImageKey : ''),
        request_id: typeof raw.request_id === 'string' ? raw.request_id : (typeof raw.RequestID === 'string' ? raw.RequestID : ''),
        session_key: typeof raw.session_key === 'string' ? raw.session_key : (typeof raw.SessionKey === 'string' ? raw.SessionKey : ''),
        response_source: typeof raw.response_source === 'string' ? raw.response_source : (typeof raw.ResponseSource === 'string' ? raw.ResponseSource : ''),
        cancel_source: typeof raw.cancel_source === 'string' ? raw.cancel_source : (typeof raw.CancelSource === 'string' ? raw.CancelSource : ''),
        trace_status: typeof raw.trace_status === 'string' ? raw.trace_status : (typeof raw.TraceStatus === 'string' ? raw.TraceStatus : ''),
        trace_summary: typeof raw.trace_summary === 'string' ? raw.trace_summary : (typeof raw.TraceSummary === 'string' ? raw.TraceSummary : ''),
        trace_event_count: typeof raw.trace_event_count === 'number' ? raw.trace_event_count : (typeof raw.TraceEventCount === 'number' ? raw.TraceEventCount : undefined),
        evidence_count: typeof raw.evidence_count === 'number' ? raw.evidence_count : (typeof raw.EvidenceCount === 'number' ? raw.EvidenceCount : undefined),
        deferred: typeof raw.deferred === 'boolean' ? raw.deferred : (typeof raw.Deferred === 'boolean' ? raw.Deferred : false),
        keep_panel: typeof raw.keep_panel === 'boolean' ? raw.keep_panel : (typeof raw.KeepPanel === 'boolean' ? raw.KeepPanel : false),
        clear_ui: typeof raw.clear_ui === 'boolean' ? raw.clear_ui : (typeof raw.ClearUI === 'boolean' ? raw.ClearUI : false),
        confirmed_resume: typeof raw.confirmed_resume === 'boolean' ? raw.confirmed_resume : (typeof raw.ConfirmedResume === 'boolean' ? raw.ConfirmedResume : false),
        trial_reflect_summary: typeof raw.trial_reflect_summary === 'string' ? raw.trial_reflect_summary : (typeof raw.TrialReflectSummary === 'string' ? raw.TrialReflectSummary : ''),
        trial_reflect_status: typeof raw.trial_reflect_status === 'string' ? raw.trial_reflect_status : (typeof raw.TrialReflectStatus === 'string' ? raw.TrialReflectStatus : ''),
        trial_reflect_failures: typeof raw.trial_reflect_failures === 'number' ? raw.trial_reflect_failures : (typeof raw.TrialReflectFailures === 'number' ? raw.TrialReflectFailures : undefined),
        job_id: typeof raw.job_id === 'string' ? raw.job_id : (typeof raw.JobID === 'string' ? raw.JobID : ''),
        run_id: typeof raw.run_id === 'string' ? raw.run_id : (typeof raw.RunID === 'string' ? raw.RunID : ''),
    };
}

function formatRecoveryStatus(status: string): string {
    const normalized = status.trim().toLowerCase();
    switch (normalized) {
        case 'recovered_success':
            return 'Recovered after retry';
        case 'partial_success':
            return 'Partial success';
        case 'success':
            return 'Success';
        case 'failed':
            return 'Failed';
        default:
            return status.trim();
    }
}

function mergeResponseFields(responseFields: any, traceFields: Array<{ label: string; value: string }>): Array<{ label: string; value: string }> | undefined {
    const baseFields = Array.isArray(responseFields) ? responseFields : [];
    const merged = [...baseFields, ...traceFields];
    return merged.length > 0 ? merged : undefined;
}

function buildTraceDetailCommand(runID: string): string {
    return `__view_trace__ ${runID}`;
}

function buildTraceDetailFields(view: AIAssistantTraceView, runID: string): Array<{ label: string; value: string }> {
    const fields: Array<{ label: string; value: string }> = [
        { label: 'Run ID', value: runID },
    ];
    const jobID = typeof view.job_id === 'string' ? view.job_id.trim() : '';
    const status = typeof view.status === 'string' ? view.status.trim() : '';
    const trialReflect = view.trial_reflect_summary;
    if (trialReflect?.final_outcome) {
        fields.push({ label: 'Recovery', value: formatRecoveryStatus(trialReflect.final_outcome) });
    }
    if (typeof trialReflect?.failure_count === 'number' && trialReflect.failure_count > 0) {
        fields.push({ label: 'Failures', value: String(trialReflect.failure_count) });
    }
    if (jobID) {
        fields.push({ label: 'Job ID', value: jobID });
    }
    if (typeof view.event_count === 'number' && view.event_count > 0) {
        fields.push({ label: 'Trace events', value: String(view.event_count) });
    }
    if (typeof view.evidence_count === 'number' && view.evidence_count > 0) {
        fields.push({ label: 'Evidence', value: String(view.evidence_count) });
    }
    if (status) {
        fields.push({ label: 'Status', value: status });
    }
    return fields;
}

function buildTraceDetailMessage(view: AIAssistantTraceView, runID: string): string {
    const lines: string[] = [`Trace details for ${runID}`];
    if (typeof view.summary === 'string' && view.summary.trim()) {
        lines.push(`Summary: ${view.summary.trim()}`);
    }
    const trialReflect = view.trial_reflect_summary;
    if (typeof trialReflect?.final_outcome === 'string' && trialReflect.final_outcome.trim()) {
        lines.push(`Recovery status: ${formatRecoveryStatus(trialReflect.final_outcome)}`);
    }
    if (typeof trialReflect?.strategy_note === 'string' && trialReflect.strategy_note.trim()) {
        lines.push(`Trial-reflect: ${trialReflect.strategy_note.trim()}`);
    }
    if (typeof trialReflect?.final_outcome === 'string' && trialReflect.final_outcome.trim()) {
        lines.push(`Recovery: ${trialReflect.final_outcome.trim()}`);
    }
    if (Array.isArray(trialReflect?.failure_categories) && trialReflect.failure_categories.length > 0) {
        lines.push(`Failure categories: ${trialReflect.failure_categories.join(', ')}`);
    }
    if (typeof view.event_count === 'number' && view.event_count > 0) {
        lines.push(`Events: ${view.event_count}`);
    }
    if (typeof view.evidence_count === 'number' && view.evidence_count > 0) {
        lines.push(`Evidence: ${view.evidence_count}`);
    }
    const eventKinds = Array.isArray(view.events)
        ? view.events.map(event => String(event?.kind || '').trim()).filter(Boolean).slice(0, 4)
        : [];
    if (eventKinds.length > 0) {
        lines.push(`Event kinds: ${eventKinds.join(', ')}`);
    }
    const evidenceKinds = Array.isArray(view.evidence)
        ? view.evidence
            .map(item => {
                const source = String(item?.source_kind || '').trim();
                const category = String(item?.category || '').trim();
                return [source, category].filter(Boolean).join('/');
            })
            .filter(Boolean)
            .slice(0, 4)
        : [];
    if (evidenceKinds.length > 0) {
        lines.push(`Evidence kinds: ${evidenceKinds.join(', ')}`);
    }
    return lines.join('\n');
}

function isTraceDetailCommand(command: string): boolean {
    return /^__view_trace__\s+\S+$/.test(command.trim());
}

// The install default hides the run-details entry. Drop the product's own
// "see Trace" invite so a closed setting does not point at a missing control.
function omitHiddenTraceInvite(text: string, showTraceEntry: boolean): string {
    if (showTraceEntry || !text) return text;
    return text
        .replace(/[ \t]*可查看 Trace[^。]*。/g, '')
        .replace(/[ \t]*详情看 Trace。/g, '')
        .replace(/[ \t]*Details are in Trace\.?/g, '')
        .replace(/[ \t]{2,}/g, ' ')
        .replace(/\n{3,}/g, '\n\n')
        .trim();
}

function buildTraceDetailAction(response: any, showTraceEntry: boolean): ChatAction[] | undefined {
    if (!showTraceEntry) return undefined;
    const runID = typeof response?.run_id === 'string' ? response.run_id.trim() : '';
    if (!runID) return undefined;
    return [{ label: 'View trace', command: buildTraceDetailCommand(runID), style: 'default' }];
}

const shortChitChatEdgePunctuationPattern = /^[\s"'`()[\]{}<>.,!?;:，。！？；：、-]+|[\s"'`()[\]{}<>.,!?;:，。！？；：、-]+$/g;
const shortChitChatChineseIdlePattern = /^(没事|没有|不用|无)$/;
const shortChitChatChineseThanksPattern = /^(谢谢|谢了|多谢)$/;
const shortChitChatChineseGreetingPattern = /^(你好|您好|hello|hi)$/;

function normalizeShortChitChatToken(text: string): string {
    let cleaned = text.trim().toLowerCase();
    if (!cleaned) return '';
    while (true) {
        const next = cleaned.replace(shortChitChatEdgePunctuationPattern, '').trim();
        if (next === cleaned) break;
        cleaned = next;
    }
    cleaned = cleaned.split(/\s+/).filter(Boolean).join(' ');
    if (!cleaned) return '';
    if (shortChitChatChineseIdlePattern.test(cleaned)) return '没事';
    if (shortChitChatChineseThanksPattern.test(cleaned)) return '谢谢';
    if (shortChitChatChineseGreetingPattern.test(cleaned)) return '你好';
    return new Set([
        '没事',
        'nothing',
        'none',
        'hi',
        'hello',
        'ok',
        'okay',
        'thanks',
        'thank you',
        '谢谢',
    ]).has(cleaned) ? cleaned : '';
}

function selectVisibleEmptyResultSummary(response: any): string {
    const candidates = [response?.trace_summary, response?.trial_reflect_summary]
        .filter((value): value is string => typeof value === 'string')
        .map(value => value.trim())
        .filter(Boolean);
    return candidates.find(isVisibleEmptyResultSummary) || '';
}

function isVisibleEmptyResultSummary(summary: string): boolean {
    const trimmed = summary.trim();
    if (!trimmed) return false;

    const normalized = trimmed.toLowerCase();
    const normalizedEcho = normalizeShortChitChatToken(normalized.replace(/^(summary|result|trace summary|结果|摘要)\s*[:：-]?\s*/i, '').trim());
    if (normalizedEcho) {
        return false;
    }

    const promptLikeMarkers = [
        '当前工作目录',
        'primary working directory',
        'current working directory',
        'project directory',
        'default directory',
        'continue the conversation',
        'resume directly',
        'user:',
        'assistant:',
        'task:',
        '任务',
        '请帮我',
        '帮我',
        '请实现',
        '请修复',
        '请重构',
        'you are',
    ];
    if (promptLikeMarkers.some(marker => normalized.includes(marker))) {
        return false;
    }

    const executionSignals = [
        'failed',
        'failure',
        'error',
        'stopped',
        'timeout',
        'cancel',
        'killed',
        'retry',
        'recovered',
        'generated',
        'created',
        'saved',
        'wrote',
        'written',
        'exported',
        'uploaded',
        'downloaded',
        'prepared',
        'delivered',
        'found',
        'produced',
        '执行',
        '失败',
        '错误',
        '超时',
        '取消',
        '停止',
        '重试',
        '恢复',
        '生成',
        '创建',
        '保存',
        '写入',
        '导出',
        '上传',
        '下载',
        '准备',
        '找到',
        '文件',
    ];
    return executionSignals.some(signal => normalized.includes(signal));
}

function buildEmptyTerminalFallback(response: any): string {
    const traceStatus = typeof response?.trace_status === 'string' ? response.trace_status.trim().toLowerCase() : '';
    const fallback = selectVisibleEmptyResultSummary(response);
    if (traceStatus === 'failed' || traceStatus === 'timeout' || traceStatus === 'cancelled' || traceStatus === 'stopped') {
        return fallback ? `任务未完成可交付结果。${fallback}` : '任务未完成可交付结果。可查看 Trace 了解失败位置。';
    }
    return fallback ? `任务已结束，但没有生成可展示的结果。${fallback}` : '任务已结束，但没有生成可展示的结果。可查看 Trace 了解详情。';
}

function isFailedTerminalTraceStatus(status: unknown): boolean {
    const normalized = typeof status === 'string' ? status.trim().toLowerCase() : '';
    return normalized === 'failed' || normalized === 'timeout' || normalized === 'cancelled' || normalized === 'stopped';
}

function isSuccessfulTerminalTraceStatus(status: unknown): boolean {
    const normalized = typeof status === 'string' ? status.trim().toLowerCase() : '';
    return normalized === 'completed' || normalized === 'ok' || normalized === 'success' || normalized === 'succeeded';
}

function hasVisibleTerminalPayload(response: any): boolean {
    const text = typeof response?.text === 'string' ? response.text.trim() : '';
    const { localFilePaths, thumbnailBase64, imageKey } = responseArtifactPayload(response);
    return !!text || !!thumbnailBase64 || !!imageKey || !!localFilePaths?.length;
}

function hasRenderableTerminalPayload(response: any): boolean {
    if (!response || typeof response !== 'object') return false;
    if (typeof response.error === 'string' && response.error.trim()) return true;
    if (hasVisibleTerminalPayload(response)) return true;
    if (hasStructuredResponsePayload(response)) return true;
    const fields = Array.isArray(response.fields) ? response.fields : [];
    if (fields.length > 0) return true;
    return isFailedTerminalTraceStatus(response.trace_status);
}

/** Sources whose response.text is semantically unrelated to streamed content. */
const SPECIAL_RESPONSE_SOURCES: ReadonlySet<string> = new Set([
    'ask_user', 'record_audio', 'cancel', 'file_delivery', 'screenshot',
    'chat_task_handoff',
]);

function canonicalResponseSource(source: unknown): string {
    if (typeof source !== 'string') return '';
    const trimmed = source.trim();
    if (!trimmed) return '';
    const token = trimmed.toLowerCase().replace(/[_\-\s]/g, '');
    switch (token) {
        case 'filedelivery':
            return 'file_delivery';
        case 'screenshot':
        case 'screenshotcapture':
            return 'screenshot';
        case 'askuser':
            return 'ask_user';
        case 'recordaudio':
        case 'recordingsession':
            return 'record_audio';
        case 'cancel':
        case 'cancelled':
        case 'canceled':
            return 'cancel';
        case 'agentloop':
        case 'sharedagentloop':
            // Desktop chat reports shared_agent_loop. Same fragment guard as
            // agent_loop, so a short later receipt cannot hide the streamed answer.
            return 'agent_loop';
        case 'agentviewsubmit':
            return 'agent_view_submit';
        case 'agentviewdismiss':
            return 'agent_view_dismiss';
        case 'chattaskhandoff':
            return 'chat_task_handoff';
        default:
            return trimmed.toLowerCase();
    }
}

function extractRecordingSessionFromResponse(response: any): ChatRecordingSession | undefined {
    const source = resolveResponseSource(response);
    if (source !== 'record_audio') return undefined;
    const fields = Array.isArray(response?.fields) ? response.fields : (Array.isArray(response?.Fields) ? response.Fields : []);
    let title = '';
    let purpose = '';
    for (const field of fields) {
        const label = String(field?.label ?? field?.Label ?? '').trim().toLowerCase();
        const value = String(field?.value ?? field?.Value ?? '').trim();
        if (!value) continue;
        if (label === 'recording_title' || label === 'title') title = value;
        if (label === 'recording_purpose' || label === 'purpose') purpose = value;
    }
    if (!title) {
        const text = typeof response?.text === 'string' ? response.text : (typeof response?.Text === 'string' ? response.Text : '');
        const match = text.match(/录音中[：:]\s*(.+)/) || text.match(/Recording[:：]\s*(.+)/i);
        if (match?.[1]) title = match[1].split('\n')[0].trim();
    }
    if (!title) title = '录音';
    return { title, purpose: purpose || undefined, active: true };
}

function resolveResponseSource(response: any): string {
    const explicitSource = canonicalResponseSource(response?.response_source || response?.ResponseSource);
    const { localFilePaths, thumbnailBase64, imageKey } = responseArtifactPayload(response);
    if (!explicitSource || explicitSource === 'agent_loop') {
        if (thumbnailBase64 || imageKey) return 'screenshot';
        if (localFilePaths?.length) return 'file_delivery';
    }
    if (explicitSource) return explicitSource;
    return '';
}

type RolePrefixDiagnosticMeta = Record<string, string | number | boolean | null | undefined>;
type RolePrefixDiagnosticInfo = {
    hasRolePrefix: boolean;
    rolePrefixKind?: string;
    rolePrefixIndex?: number;
    rolePrefixAtStart?: boolean;
};

function hasRolePrefixLeakCandidate(text: string): boolean {
    return !!findRolePrefixForDisplay(text);
}

function rolePrefixDiagnosticInfo(text: string): RolePrefixDiagnosticInfo {
    const match = findRolePrefixForDisplay(text);
    if (!match) {
        return { hasRolePrefix: false };
    }
    return {
        hasRolePrefix: true,
        rolePrefixKind: match.kind,
        rolePrefixIndex: match.index,
        rolePrefixAtStart: match.atStart,
    };
}

function logRolePrefixDiagnostic(stage: string, before: string, after?: string, meta: RolePrefixDiagnosticMeta = {}): void {
    const beforeText = before || '';
    const afterText = after ?? beforeText;
    const stripped = after !== undefined && afterText !== beforeText;
    if (!stripped && !hasRolePrefixLeakCandidate(beforeText) && !hasRolePrefixLeakCandidate(afterText)) {
        return;
    }
    const beforeInfo = rolePrefixDiagnosticInfo(beforeText);
    const afterInfo = rolePrefixDiagnosticInfo(afterText);
    const payload: RolePrefixDiagnosticMeta & {
        stage: string;
        stripped: boolean;
        beforeLen: number;
        afterLen: number;
        beforeHasRolePrefix: boolean;
        beforeRolePrefixKind?: string;
        beforeRolePrefixIndex?: number;
        beforeRolePrefixAtStart?: boolean;
        afterHasRolePrefix: boolean;
        afterRolePrefixKind?: string;
        afterRolePrefixIndex?: number;
        afterRolePrefixAtStart?: boolean;
    } = {
        stage,
        stripped,
        beforeLen: beforeText.length,
        afterLen: afterText.length,
        beforeHasRolePrefix: beforeInfo.hasRolePrefix,
        afterHasRolePrefix: afterInfo.hasRolePrefix,
        ...meta,
    };
    if (beforeInfo.hasRolePrefix) {
        payload.beforeRolePrefixKind = beforeInfo.rolePrefixKind;
        payload.beforeRolePrefixIndex = beforeInfo.rolePrefixIndex;
        payload.beforeRolePrefixAtStart = beforeInfo.rolePrefixAtStart;
    }
    if (afterInfo.hasRolePrefix) {
        payload.afterRolePrefixKind = afterInfo.rolePrefixKind;
        payload.afterRolePrefixIndex = afterInfo.rolePrefixIndex;
        payload.afterRolePrefixAtStart = afterInfo.rolePrefixAtStart;
    }
    // Diagnostic only: catches display-layer role prefix leaks without logging
    // assistant/user content.
    console.warn('[ai-role-prefix]', payload);
    const logFrontendDiagnostic = typeof window !== 'undefined'
        ? (window as any).go?.main?.App?.LogFrontendDiagnostic
        : undefined;
    if (typeof logFrontendDiagnostic === 'function') {
        try {
            void Promise.resolve(logFrontendDiagnostic({
                tag: 'ai-role-prefix',
                ...payload,
            })).catch(() => { });
        } catch {
            // Diagnostics must never affect chat rendering.
        }
    }
}

/**
 * Strip hallucinated role prefixes from LLM output text.
 * Frontend safety net - catches anything the backend streaming filter missed.
 *
 * Case 1: Prefix at the start of text -> strip prefix, keep content after it.
 * Case 2: Prefix in the middle -> truncate at the role-prefixed tail.
 *         This mirrors the backend post-processor and the stream filter:
 *         once valid content has been emitted, a later Browser:/Tool: line is
 *         treated as hallucinated continuation output, not user-facing text.
 *
 * Code blocks (``` fenced) are excluded to avoid false positives.
 */
function stripRolePrefixFrontend(text: string): string {
    return stripRolePrefixForDisplay(text);
}

/** A coding timeline owns the bubble. Pending thoughts are the chat reasoning buffer. */
function codingTimelineOwnsFinalBody(message: ChatMessage): boolean {
    return (message.codingTimeline?.length ?? 0) > 0;
}

/** Keep tool-call markers when the completed answer replaces the running transcript. */
function preserveEmbeddedToolCalls(chosen: string, streamed: string): string {
    if (!contentHasAssistantToolCall(streamed)) return chosen;
    if (contentHasAssistantToolCall(chosen)) return chosen;
    const answer = chosen.trim();
    if (!answer) return streamed;
    const plain = stripAssistantToolCallMarkers(streamed).trim();
    if (plain.includes(answer)) return streamed;
    const gap = streamed.endsWith("\n\n") ? "" : streamed.endsWith("\n") ? "\n" : "\n\n";
    return `${streamed}${gap}${answer}`;
}

export function resolveFinalRoundContent(message: ChatMessage, response: any): string {
    // The host replaced this turn's reply. The streamed sentence is not a
    // fragment of that reply, and tool-call markers must not glue it back on.
    if (resolveResponseSource(response) === 'chat_task_handoff') {
        const raw = typeof response?.text === 'string' ? response.text : '';
        return stripRolePrefixFrontend(raw);
    }
    const chosen = selectFinalRoundContent(message, response);
    const rawFinal = typeof response?.text === "string" ? response.text.trim() : "";
    // The coding finish is the stage report. Do not glue the working stream back on.
    if (rawFinal && codingTimelineOwnsFinalBody(message)) {
        return chosen;
    }
    return preserveEmbeddedToolCalls(chosen, message.content || "");
}

// A restored deliverable is a prefix of the bubble. The next round appends
// the lookup acknowledgement after it. That tail must not become the answer,
// including when it is long enough to trip the 2× fragment guard.
function storedFactReceiptTail(stream: string, finalText: string): boolean {
    const final = finalText.trim();
    if (!final || stream.length <= final.length) return false;
    const trimmed = stream.trimStart();
    if (!trimmed.startsWith(final)) return false;
    const tail = trimmed.slice(final.length).trim();
    if (!tail) return false;
    // Only the opening of the appended round is the acknowledgement. A later
    // mention inside a real continuation stays with that continuation.
    const head = Array.from(tail).slice(0, 80).join('');
    if (head.includes('查询优先级')) return true;
    return head.includes('先查记忆') && head.includes('knowledge_search');
}

/** A loop terminal class, such as no_progress. It names the turn. It is not the sentence. */
export function isTerminalClassCode(error: string): boolean {
    return /^[a-z][a-z0-9_]*$/.test(error);
}

/** The model's final message. Independent of the live tool transcript in content. */
export function terminalAssistantResult(message: ChatMessage, response: any): string | undefined {
    if (!message.toolCalls?.length) return undefined;
    if (resolveResponseSource(response) === 'session_round_continuation') return undefined;
    const raw = visibleAppendedChatText(typeof response?.text === "string" ? response.text : "");
    let text = stripAssistantToolCallMarkers(stripRolePrefixFrontend(raw)).trim();
    const err = typeof response?.error === "string" ? response.error.trim() : "";
    // A status code is the turn's terminal class. It is not a second paragraph.
    // A sentence, including a tool error the host wants shown, still is.
    if (err && !isTerminalClassCode(err) && !text.includes(err)) text = text ? `${text}\n\n${err}` : err;
    if (!text) return undefined;
    if ((message.content || "").includes(CANCELED_BY_USER_LINE) && !text.includes(CANCELED_BY_USER_LINE)) {
        return `${text}\n\n${CANCELED_BY_USER_LINE}`;
    }
    return text;
}

export function terminalAssistantResultStatus(message: ChatMessage, response: any): 'completed' | 'incomplete' | undefined {
    const responseText = typeof response?.text === "string" ? response.text : (typeof response?.Text === "string" ? response.Text : "");
    // A quiet continuation is not this turn's finish, even when its trace
    // already says failed. The trace class applies to every other reply.
    if (resolveResponseSource(response) === 'session_round_continuation') return undefined;
    if (isFailedTerminalTraceStatus(response?.trace_status)) return "incomplete";
    // The host sentence fills in only while the trace is still running or
    // missing. An explicit success trace is the terminal class.
    const hostCancel = assistantHostCancelReply(responseText) || assistantHostCancelReply(message.resultText);
    const traceSettled = isSuccessfulTerminalTraceStatus(response?.trace_status);
    if (!traceSettled && hostCancel) return "incomplete";
    if (!message.toolCalls?.length) {
        if (traceSettled && hostCancel) return "completed";
        return undefined;
    }
    if ((message.content || "").includes(CANCELED_BY_USER_LINE) || (message.resultText || "").includes(CANCELED_BY_USER_LINE)) {
        return "incomplete";
    }
    if (typeof response?.error === "string" && response.error.trim()) return "incomplete";
    return "completed";
}

/** A queued next round. Empty reply or the short "接着做" note is not a finish. */
export function responseIsQuietContinuation(response: any): boolean {
    if (resolveResponseSource(response) !== 'session_round_continuation') return false;
    const err = String(response?.error || response?.Error || '').trim();
    if (err) return false;
    const text = String(response?.text || response?.Text || '').trim();
    return text === '' || text === '接着做。' || text === 'Continuing.';
}

// How long the composer stays busy after a quiet handoff. The next wave waits
// out the cooldown and the previous turn's lock; idling in that gap looks stopped.
const QUIET_CONTINUATION_HOLD_MS = 4000;

function selectFinalRoundContent(message: ChatMessage, response: any): string {
    const rawFinalText = visibleAppendedChatText(typeof response?.text === 'string' ? response.text : '');
    const rawStreamedContent = visibleAppendedChatText(message.content || '');
    const finalText = stripRolePrefixFrontend(rawFinalText);
    const streamedContent = stripRolePrefixFrontend(rawStreamedContent);
    const responseSource = resolveResponseSource(response);
    logRolePrefixDiagnostic('final-response:text', rawFinalText, finalText, {
        messageId: message.id,
        requestId: message.requestId || response?.request_id,
        responseSource,
    });
    logRolePrefixDiagnostic('final-response:streamed', rawStreamedContent, streamedContent, {
        messageId: message.id,
        requestId: message.requestId || response?.request_id,
        responseSource,
    });

    // --- Layer 1: Source check ---
    // Special handler paths produce text semantically unrelated to streamed
    // content (e.g. ask_user structured questions, cancel messages, file
    // delivery notices, screenshot captions). Always use finalText for these.
    if (SPECIAL_RESPONSE_SOURCES.has(responseSource)) {
        return finalText;
    }
    const { localFilePaths } = responseArtifactPayload(response);
    if (!finalText && localFilePaths?.length) {
        return '';
    }
    if (!finalText && !streamedContent && hasStructuredResponsePayload(response)) {
        return '';
    }

    // A coding stage already keeps its working trail on the timeline.
    // The bubble is the official finish report, even when the stream is longer.
    if (finalText && codingTimelineOwnsFinalBody(message)) {
        return finalText;
    }

    // An automatic next round is not a finished answer. Keep the working
    // trail and do not invent "任务已结束" or "任务未完成".
    if (resolveResponseSource(response) === 'session_round_continuation' && !finalText) {
        return streamedContent ? stripRolePrefixFrontend(streamedContent) : '';
    }

    // --- Layer 2: Length comparison ---
    // When streamed content is significantly longer than finalText (>= 2x),
    // the response text is just the last iteration's fragment from a
    // multi-round agent loop. Preserve the complete accumulated output.
    const finalTextLen = finalText.trim().length;
    const reasoningText = cleanReasoningTrailForBody(
        message.reasoning || (typeof response?.reasoning === 'string' ? response.reasoning : ''),
    );
    // Host status bullets are not a model reasoning trail. Counting them as
    // one skipped Layer 3 and dropped accumulated streamed prose.
    const hasReasoningTrail = Boolean(reasoningText);
    const agentLoopSource = !responseSource || responseSource === 'agent_loop';
    let chosen = '';
    if (agentLoopSource && storedFactReceiptTail(streamedContent, finalText)) {
        chosen = finalText;
    } else if (streamedContent && finalText && finalTextLen > 0
        && streamedContent.length >= finalTextLen * 2
        && agentLoopSource) {
        // Apply role prefix stripping - streamedContent bypasses backend
        // post-processing (stripRolePrefixHallucination) because it comes
        // from the streaming token path, not from resp.Text.
        chosen = stripRolePrefixFrontend(streamedContent);
    } else {
        // --- Layer 3: endsWith fallback ---
        // Original improvement #19: if streamed content ends with the response
        // text, the response text is the final iteration's tail - keep the full
        // streamed content.
        // Exception: when the turn carries a reasoning trail (the collapsible
        // "思考过程" panel), the multi-round working narrative belongs to that
        // panel. Piling intermediate round texts into the completed body showed
        // up as widely-spaced stale paragraphs, so collapse to the clean final
        // answer instead. Layer 2's 2x fragment guard above still applies.
        if (!hasReasoningTrail && streamedContent && finalText && streamedContent.length > finalText.length
            && streamedContent.endsWith(finalText)) {
            chosen = stripRolePrefixFrontend(streamedContent);
        } else if (finalText) {
            chosen = finalText;
        } else if (hasVisibleTerminalPayload(response)) {
            chosen = stripRolePrefixFrontend(streamedContent);
        } else if (isFailedTerminalTraceStatus(response?.trace_status)) {
            chosen = buildEmptyTerminalFallback(response);
        } else if (streamedContent) {
            chosen = stripRolePrefixFrontend(streamedContent);
        } else if (reasoningText) {
            chosen = '';
        } else {
            chosen = buildEmptyTerminalFallback(response);
        }
    }
    return chosen;
}

function hasStructuredResponsePayload(response: any): boolean {
    if (!response || typeof response !== 'object') return false;
    if (response.confirmation || response.unfinished_slot || response.unfinished_task || response.recoverable_session) return true;
    if (response.Confirmation || response.UnfinishedSlot || response.UnfinishedTask || response.RecoverableSession) return true;
    if (Array.isArray(response.actions) && response.actions.length > 0) return true;
    if (Array.isArray(response.Actions) && response.Actions.length > 0) return true;
    if (resolveResponseSource(response) === 'record_audio') return true;
    return false;
}

function resolveFinalRoundReasoning(message: ChatMessage, response: any): string | undefined {
    const rawFinalReasoning = visibleAppendedChatText(typeof response?.reasoning === 'string' ? response.reasoning : '');
    const finalReasoning = stripRolePrefixReasoning(rawFinalReasoning);
    const streamedReasoning = stripRolePrefixReasoning(visibleAppendedChatText(message.reasoning || ''));
    if (streamedReasoning && finalReasoning) {
        return mergeReasoningText(streamedReasoning, finalReasoning) || undefined;
    }
    return (streamedReasoning || finalReasoning || '').trim() || undefined;
}

export function mergeReasoningText(streamedReasoning: string, finalReasoning: string): string {
    const streamed = streamedReasoning.trim();
    const final = finalReasoning.trim();
    if (!streamed) return final;
    if (!final) return streamed;
    if (streamed === final) return streamed;
    // Each tool round streams its own thought. The completed turn then sends
    // the same thoughts joined with blank lines. A raw prefix check misses
    // that join, so compare the documents with whitespace removed. If either
    // document already contains the other, keep that one copy.
    const compactStreamed = streamed.replace(/\s+/g, '');
    const compactFinal = final.replace(/\s+/g, '');
    if (compactStreamed.length >= MIN_REASONING_DEDUP_OVERLAP && compactFinal.length >= MIN_REASONING_DEDUP_OVERLAP) {
        if (compactStreamed === compactFinal || compactFinal.includes(compactStreamed)) return final;
        if (compactStreamed.includes(compactFinal)) return streamed;
    }
    if (streamed.length >= MIN_REASONING_DEDUP_OVERLAP && final.startsWith(streamed)) return final;
    if (final.length >= MIN_REASONING_DEDUP_OVERLAP && (streamed.startsWith(final) || streamed.endsWith(final))) return streamed;
    const maxOverlap = Math.min(streamed.length, final.length);
    if (maxOverlap < MIN_REASONING_DEDUP_OVERLAP) {
        return `${streamed}${streamed.endsWith('\n') || final.startsWith('\n') ? '' : '\n'}${final}`.trim();
    }
    for (let size = maxOverlap; size >= MIN_REASONING_DEDUP_OVERLAP; size--) {
        if (streamed.endsWith(final.slice(0, size))) {
            return `${streamed}${final.slice(size)}`.trim();
        }
    }
    return `${streamed}${streamed.endsWith('\n') || final.startsWith('\n') ? '' : '\n'}${final}`.trim();
}

/**
 * The terminal response can carry a final reasoning fragment after the last
 * streamed token/tool event. Keep it on a coding turn's trail so hiding the
 * aggregate reasoning panel never hides that fragment.
 */
function appendFinalReasoningToCodingTimeline(message: ChatMessage, response: any): CodingAgentTimelineItem[] | undefined {
    const timeline = message.codingTimeline;
    if (!timeline?.length) return timeline;

    const finalReasoning = stripRolePrefixReasoning(typeof response?.reasoning === 'string' ? response.reasoning : '').trim();
    if (!finalReasoning) return timeline;
    const streamedReasoning = stripRolePrefixReasoning(message.reasoning || '').trim();
    let trailingReasoning = finalReasoning;
    if (streamedReasoning) {
        if (finalReasoning === streamedReasoning || (finalReasoning.length >= MIN_REASONING_DEDUP_OVERLAP && streamedReasoning.endsWith(finalReasoning))) {
            return timeline;
        }
        if (finalReasoning.startsWith(streamedReasoning)) {
            trailingReasoning = finalReasoning.slice(streamedReasoning.length).trim();
        }
    }
    if (!trailingReasoning) return timeline;
    const last = timeline[timeline.length - 1];
    const thoughtAt = Date.now();
    if (last?.kind === 'thinking') {
        return [...timeline.slice(0, -1), {
            ...last,
            content: `${last.content}${last.content.endsWith('\n') ? '' : '\n'}${trailingReasoning}`,
            timestamp: thoughtAt,
            startedAt: codingRowStartedAt(last, thoughtAt),
        }];
    }
    return [...timeline, {
        id: nextId(),
        sequence: nextCodingTimelineSequence(timeline),
        kind: 'thinking',
        content: trailingReasoning,
        timestamp: thoughtAt,
        startedAt: thoughtAt,
    }];
}

function finalizeRoundMessage(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null, response: any, preferences: AIAssistantPreferences): ChatMessage[] {
    const finalizeMessage = (message: ChatMessage): ChatMessage | null => {
        const nextContent = omitHiddenTraceInvite(resolveFinalRoundContent(message, response), preferences.showTraceEntry);
        const resultText = omitHiddenTraceInvite(terminalAssistantResult(message, response) || '', preferences.showTraceEntry) || undefined;
        const resultStatus = terminalAssistantResultStatus(message, response);
        const cancelSource = String(response?.cancel_source ?? response?.CancelSource ?? '').trim() || message.cancelSource;
        // The transcript still shows each call. Don't also file that same
        // text under 思考过程 when the official answer arrives.
        const streamedForPark = contentHasAssistantToolCall(message.content) && contentHasAssistantToolCall(nextContent)
            ? nextContent
            : (message.content || "");
        // Settle-time display cap. The merge and park reads above consume the
        // full streamed trail — mergeReasoningText compares startsWith/endsWith
        // against the streamed text, so capping before them would corrupt the
        // merge — and appendFinalReasoningToCodingTimeline below reads the
        // original message.reasoning. After settle the panel can never show
        // more than this: sanitizeChatMessageForDisplay applies the same cap
        // when history loads, so a finished turn stops holding megabytes of
        // reasoning the hot window can never render again.
        const nextReasoning = capReasoningForDisplay(parkReplacedStreamInReasoning(
            streamedForPark,
            nextContent,
            resolveFinalRoundReasoning(message, response) || "",
        ) || "") || undefined;
        const nextFields = mergeResponseFields(response.fields, normalizeTraceFields(response, preferences.showTraceEntry));
        const responseActions = (normalizeActions(response.actions) || []).filter(action => !isTraceDetailCommand(action.command));
        const traceActions = buildTraceDetailAction(response, preferences.showTraceEntry) || [];
        const nextActions = [...responseActions, ...traceActions];
        const {
            localFilePath: nextLocalFilePath,
            localFilePaths: nextLocalFilePaths,
            thumbnailBase64: nextThumbnailBase64,
            imageKey: nextImageKey,
        } = responseArtifactPayload(response);
        const nextUnfinishedSlot = (response as any).unfinished_slot;
        const nextRecoverableSession = (response as any).recoverable_session;
        const nextRecordingSession = extractRecordingSessionFromResponse(response);
        if (!nextContent && !resultText && !nextReasoning && !nextFields?.length && !nextActions?.length && !nextUnfinishedSlot && !nextRecoverableSession && !nextRecordingSession && !nextThumbnailBase64 && !nextImageKey && !nextLocalFilePaths?.length && !message.codingTimeline?.length) {
            return null;
        }
        noteNonAppendStreamText(message, { content: nextContent, resultText, reasoning: nextReasoning });
        const goalStageSettled = goalStageHasReport(message.requestId, nextContent) || message.goalStageSettled;
        return {
            ...message,
            content: nextContent,
            ...(goalStageSettled ? { goalStageSettled: true } : {}),
            resultText,
            resultStatus,
            cancelSource,
            reasoning: nextReasoning,
            codingTimeline: appendFinalReasoningToCodingTimeline(message, response),
            pendingCodingThoughts: undefined,
            reasoningStartSequence: undefined,
            fields: nextFields,
            actions: nextActions.length > 0 ? nextActions : undefined,
            confirmation: response.confirmation,
            unfinishedSlot: nextUnfinishedSlot,
            recoverableSession: nextRecoverableSession,
            recordingSession: nextRecordingSession || message.recordingSession,
            localFilePath: nextLocalFilePath || undefined,
            localFilePaths: nextLocalFilePaths,
            thumbnailBase64: nextThumbnailBase64,
            imageKey: nextImageKey || undefined,
        };
    };
    return compactSettledTurnHistory(updateRoundMessage(messages, assistantMessageId, requestId, finalizeMessage));
}

function removeActionCommandFromMessage(message: ChatMessage, command: string): ChatMessage {
    let changed = false;
    const filterActions = (actions: ChatAction[] | undefined): ChatAction[] | undefined => {
        if (!actions?.length) return actions;
        const next = actions.filter(action => action.command !== command);
        if (next.length === actions.length) return actions;
        changed = true;
        return next.length > 0 ? next : undefined;
    };
    const nextActions = filterActions(message.actions);
    const nextUnfinishedActions = filterActions(message.unfinishedSlot?.actions);
    const nextRecoverableActions = filterActions(message.recoverableSession?.actions);
    if (!changed) return message;
    return {
        ...message,
        actions: nextActions,
        unfinishedSlot: message.unfinishedSlot ? { ...message.unfinishedSlot, actions: nextUnfinishedActions } : message.unfinishedSlot,
        recoverableSession: message.recoverableSession ? { ...message.recoverableSession, actions: nextRecoverableActions } : message.recoverableSession,
    };
}

function removeActionCommandFromMessages(messages: ChatMessage[], command: string): ChatMessage[] {
    return messages.map(message => removeActionCommandFromMessage(message, command));
}

function isRecoveryChoiceNotice(content: string): boolean {
    const trimmed = content.trim();
    if (!trimmed || trimmed.length > 180) return false;
    return /^(检测到未完成任务|偵測到未完成任務|Detected an unfinished task:)/.test(trimmed);
}

function settleUnfinishedSlotMessage(message: ChatMessage, status: 'resumed' | 'dismissed'): ChatMessage {
    const slot = message.unfinishedSlot;
    if (!slot) return message;
    const content = isRecoveryChoiceNotice(message.content || '') ? '' : message.content;
    noteNonAppendStreamText(message, { content });
    return {
        ...message,
        content,
        unfinishedSlot: {
            ...slot,
            status,
            actions: [],
        },
    };
}

function markUnfinishedSlotResumed(messages: ChatMessage[], slotID: string): ChatMessage[] {
    return messages.map(message => {
        if (message.unfinishedSlot?.slotID !== slotID) return message;
        return settleUnfinishedSlotMessage(message, 'resumed');
    });
}

function markUnfinishedSlotDismissed(messages: ChatMessage[], slotID: string): ChatMessage[] {
    const target = slotID.trim();
    let changed = false;
    const next = messages.map(message => {
        const slot = message.unfinishedSlot;
        if (!slot) return message;
        if (target) {
            if (slot.slotID !== target) return message;
        } else {
            const status = String(slot.status || '').trim().toLowerCase();
            if (status === 'resumed' || status === 'completed' || status === 'dismissed') return message;
            if (!(slot.actions?.length)) return message;
        }
        changed = true;
        return settleUnfinishedSlotMessage(message, 'dismissed');
    });
    return changed ? next : messages;
}

/**
 * Remove ALL actions from the message that contains the given command.
 * Used for one-shot, mutually exclusive button groups (ask_user choices,
 * workflow choice panels) where clicking any button should disable the
 * entire group — not just the clicked button.
 */
function disableActionsForCommand(messages: ChatMessage[], command: string): ChatMessage[] {
    return messages.map(message => {
        if (!message.actions?.some(a => a.command === command)) return message;
        return { ...message, actions: undefined };
    });
}

function replaceRoundWithError(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null, errorText: string, preserveExistingContent = false): ChatMessage[] {
    if (!assistantMessageId && !requestId) {
        return [...messages, {
            id: nextId(),
            role: 'error',
            content: errorText,
            timestamp: Date.now(),
        }];
    }
    const index = findLastIndex(messages, msg =>
        (assistantMessageId && msg.id === assistantMessageId)
        || (!!requestId && msg.role === 'assistant' && msg.requestId === requestId)
    );
    if (preserveExistingContent && index >= 0 && messages[index].content.trim()) {
        return [...messages, {
            id: nextId(),
            role: 'error',
            content: errorText,
            timestamp: Date.now(),
        }];
    }
    const replaceWithError = (message: ChatMessage): ChatMessage => {
        noteNonAppendStreamText(message, { content: errorText });
        return {
            ...message,
            role: 'error',
            content: errorText,
            codingTimeline: undefined,
            pendingCodingThoughts: undefined,
            reasoningStartSequence: undefined,
            timestamp: Date.now(),
        };
    };
    const nextMessages = updateRoundMessage(messages, assistantMessageId, requestId, replaceWithError);
    return hasRoundMessage(messages, assistantMessageId, requestId)
        ? nextMessages
        : [...messages, {
            id: nextId(),
            role: 'error',
            content: errorText,
            timestamp: Date.now(),
        }];
}

function isTimeoutErrorText(errorText: unknown): boolean {
    const normalized = String(errorText || '').toLowerCase();
    return normalized.includes('timeout')
        || normalized.includes('timed out')
        || normalized.includes('time out')
        || normalized.includes('deadline exceeded')
        || normalized.includes('\u8bf7\u6c42\u8d85\u65f6')
        || normalized.includes('\u8d85\u65f6');
}

export const CANCELED_BY_USER_LINE = "任务已经应用户要求取消";

export function markRoundCancelled(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null): ChatMessage[] {
    const markCancelled = (message: ChatMessage): ChatMessage => {
        const content = message.content || "";
        if (content.includes(CANCELED_BY_USER_LINE)) {
            if (!message.toolCalls?.length || message.resultStatus === "incomplete") return message;
            const answer = (message.resultText || "").trim();
            const resultText = answer && !answer.includes(CANCELED_BY_USER_LINE)
                ? `${answer}\n\n${CANCELED_BY_USER_LINE}`
                : message.resultText;
            noteNonAppendStreamText(message, { resultText });
            return {
                ...message,
                resultText,
                resultStatus: "incomplete",
            };
        }
        const nextContent = content.trimEnd()
            ? `${content.trimEnd()}\n${CANCELED_BY_USER_LINE}`
            : CANCELED_BY_USER_LINE;
        const answer = (message.resultText || "").trim();
        const resultText = message.toolCalls?.length && answer
            ? (answer.includes(CANCELED_BY_USER_LINE) ? answer : `${answer}\n\n${CANCELED_BY_USER_LINE}`)
            : message.resultText;
        noteNonAppendStreamText(message, { content: nextContent, resultText });
        return {
            ...message,
            content: nextContent,
            resultText,
            resultStatus: message.toolCalls?.length ? "incomplete" : message.resultStatus,
            pendingCodingThoughts: undefined,
            reasoningStartSequence: undefined,
            timestamp: Date.now(),
        };
    };
    return updateRoundMessage(messages, assistantMessageId, requestId, markCancelled);
}

function resolveSendResult(messages: ChatMessage[], assistantMessageId: string | null, requestId: string | null, response: any, preferences: AIAssistantPreferences, errorText?: string): ChatMessage[] {
    if (errorText) {
        return replaceRoundWithError(messages, assistantMessageId, requestId, errorText, isTimeoutErrorText(errorText));
    }
    const responseError = typeof response?.error === 'string' ? response.error.trim() : '';
    const { localFilePaths, thumbnailBase64, imageKey } = responseArtifactPayload(response);
    const hasArtifact = !!thumbnailBase64 || !!imageKey || !!localFilePaths?.length;
    if (responseError && !hasArtifact) {
        // An external-delivery review is a host decision with a dismiss control.
        // Replacing the round with an error bubble drops that action, so the
        // same continuation has no way out.
        if (semanticHostRejectKeepsDismiss(response)) {
            return finalizeRoundMessage(messages, assistantMessageId, requestId, response, preferences);
        }
        // A host reject already has its sentence. That row stays an error.
        // The class code must not turn it into a finished assistant reply.
        const hostReject = semanticHostRejectDisplayText(response);
        if (hostReject) {
            return replaceRoundWithError(messages, assistantMessageId, requestId, hostReject, isTimeoutErrorText(hostReject));
        }
        // The loop already put the utterance in text. A class code only
        // classifies that turn, so the header can read incomplete. Putting
        // the code in the bubble drops the sentence. A failure sentence
        // still replaces the round.
        if (isTerminalClassCode(responseError) && hasVisibleTerminalPayload(response)) {
            return finalizeRoundMessage(messages, assistantMessageId, requestId, response, preferences);
        }
        // A hard exit whose sentence is already the reply is the same shape
        // as a class code: the bubble keeps the sentence and the turn stays
        // incomplete. Any other failure sentence still replaces the round.
        // An empty text does not match, so a bare provider error stays an
        // error bubble.
        const responseText = typeof response?.text === 'string' ? response.text : '';
        if (isFailedTerminalTraceStatus(response?.trace_status) && responseText.includes(responseError) && hasVisibleTerminalPayload(response)) {
            return finalizeRoundMessage(messages, assistantMessageId, requestId, response, preferences);
        }
        return replaceRoundWithError(messages, assistantMessageId, requestId, responseError, isTimeoutErrorText(responseError));
    }
    return finalizeRoundMessage(messages, assistantMessageId, requestId, response, preferences);
}

function semanticHostRejectKeepsDismiss(response: any): boolean {
    const source = String(response?.response_source || response?.ResponseSource || '').trim().toLowerCase();
    if (source !== 'semantic_host_reject') return false;
    const actions = normalizeActions(response?.actions ?? response?.Actions);
    return !!actions?.some(action => /^__dismiss_unfinished__\s+\S+$/.test(action.command));
}

function semanticHostRejectDisplayText(response: any): string {
    const source = String(response?.response_source || response?.ResponseSource || '').trim().toLowerCase();
    if (source !== 'semantic_host_reject') return '';
    const text = firstStringValue(response?.text, response?.Text);
    return text.trim();
}

function normalizeActionStyle(style: unknown): ChatActionStyle {
    return style === 'primary' || style === 'secondary' || style === 'danger' ? style : 'default';
}

function normalizeInitStatus(status: unknown): AIAssistantInitStatus {
    return status === 'loading' || status === 'warming' || status === 'ready' || status === 'degraded' ? status : 'connecting';
}

function normalizeActions(actions: any): ChatAction[] | undefined {
    if (!Array.isArray(actions) || actions.length === 0) return undefined;
    const normalized = actions
        .map(action => {
            if (!action || typeof action !== 'object') return null;
            const raw = action as Record<string, unknown>;
            const label = optionalTrimmedString(raw.label ?? raw.Label);
            const command = optionalTrimmedString(raw.command ?? raw.Command);
            if (!label || !command) return null;
            return {
                label,
                command,
                style: normalizeActionStyle(raw.style ?? raw.Style),
            };
        })
        .filter((action): action is ChatAction => action !== null);
    return normalized.length > 0 ? normalized : undefined;
}

function normalizeNewsCategory(category: unknown): NewsCategory {
    return category === 'notice' || category === 'update' || category === 'tip' || category === 'alert' ? category : '';
}

function normalizeStreamEvent(raw: unknown): AIAssistantStreamEvent {
    if (raw && typeof raw === 'object') {
        const event = raw as Record<string, unknown>;
        const stringField = (...keys: string[]) => {
            for (const key of keys) {
                const value = event[key];
                if (typeof value === 'string') return value;
            }
            return '';
        };
        const numberField = (...keys: string[]) => {
            for (const key of keys) {
                const value = event[key];
                if (typeof value === 'number' && Number.isFinite(value)) return Math.trunc(value);
            }
            return undefined;
        };
        const deltaListField = (...keys: string[]): string[] | undefined => {
            for (const key of keys) {
                const value = event[key];
                if (!Array.isArray(value) || value.length === 0) continue;
                const pieces: string[] = [];
                for (const item of value) {
                    if (typeof item !== 'string') continue;
                    const cleaned = sanitizeAIAssistantStreamText(item);
                    if (cleaned) pieces.push(cleaned);
                }
                return pieces.length > 0 ? pieces : undefined;
            }
            return undefined;
        };
        const deltas = deltaListField('deltas', 'Deltas');
        const background = event.background === true || event.Background === true;
        return {
            request_id: stringField('request_id', 'requestId', 'RequestID'),
            text: sanitizeAIAssistantStreamText(stringField('text', 'Text')),
            session_key: stringField('session_key', 'sessionKey', 'SessionKey'),
            display_text: stringField('display_text', 'displayText', 'DisplayText'),
            event_scope_id: stringField('event_scope_id', 'eventScopeId', 'EventScopeID'),
            sequence: numberField('sequence', 'seq', 'Sequence', 'Seq'),
            ...(deltas ? { deltas } : {}),
            ...(background ? { background: true } : {}),
        };
    }
    if (typeof raw === 'string') {
        const trimmed = raw.trim();
        if (!trimmed) return { request_id: '', text: '', session_key: '' };
        if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
            try {
                return normalizeStreamEvent(JSON.parse(trimmed));
            } catch {
                return { request_id: '', text: sanitizeAIAssistantStreamText(raw), session_key: '' };
            }
        }
        return { request_id: '', text: sanitizeAIAssistantStreamText(raw), session_key: '' };
    }
    return { request_id: '', text: '', session_key: '' };
}

/** Returns true if the event belongs to the local (main) session.
 * Local session events have session_key="" or "desktop-user" (no project path suffix). */
function isLocalSessionEvent(event: AIAssistantStreamEvent): boolean {
    const key = event.session_key || '';
    if (!key) return true;
    if (key === 'desktop-user') return true;
    return false;
}

/** Returns true if the event belongs to the given active session key.
 * Used when the hook is serving a project tab; accepts events matching that session. */
function isMatchingSessionEvent(event: AIAssistantStreamEvent, activeSessionKey: string): boolean {
    // Task owners arrive as Windows paths (`C:\...`) while the open tab key is
    // already normalized (`C:/...`). A raw compare drops a goal continuation
    // whose foreground-start event was missed, so that step never appears.
    const activeKey = normalizeRuntimeSessionKey(activeSessionKey);
    if (!activeSessionKey || activeKey === 'desktop-user') {
        return isLocalSessionEvent(event);
    }
    return normalizeRuntimeSessionKey(event.session_key || '') === activeKey;
}

function matchesActiveRequest(round: ActiveRound, event: AIAssistantStreamEvent): boolean {
    if (!round.requestId || round.generation === 0) return false;
    return !event.request_id || event.request_id === round.requestId;
}

function matchesActiveResponseRequest(round: ActiveRound, requestId: string): boolean {
    if (!round.requestId || round.generation === 0 || round.phase === 'idle') return false;
    return !!requestId && requestId === round.requestId;
}

function matchesActiveProgressRequest(round: ActiveRound, event: AIAssistantStreamEvent): boolean {
    if (!round.requestId || round.generation === 0 || round.phase === 'idle') return false;
    return !!event.request_id && event.request_id === round.requestId;
}

/** Ask the backend whether a live agent loop still runs for the session.
 * null = probe unavailable (older backend) or the call failed: the caller
 * falls back to the pre-probe behavior instead of trusting a guess. */
function probeBackendTurnActive(sessionKey: string | undefined): Promise<boolean | null> {
    const probe = typeof window !== "undefined"
        ? (window as any)?.go?.main?.App?.IsAIAssistantSessionTurnActive
        : undefined;
    if (typeof probe !== "function") return Promise.resolve(null);
    try {
        return Promise.resolve(probe(sessionKey || 'desktop-user'))
            .then(value => typeof value === 'boolean' ? value : null)
            .catch(() => null);
    } catch {
        return Promise.resolve(null);
    }
}

function matchesActiveProgressActivity(round: ActiveRound, event: AIAssistantStreamEvent, activeSessionKey: string): boolean {
    if (matchesActiveProgressRequest(round, event)) return true;
    if (event.request_id) return false;
    if (!isHeartbeatProgressText(event.text)) return false;
    return isMatchingSessionEvent(event, activeSessionKey);
}

function isLocalRoundSession(round: ActiveRound | { sessionKey?: string } | null | undefined): boolean {
    const sessionKey = round?.sessionKey || 'desktop-user';
    return sessionKey === 'desktop-user';
}

function isMatchingSessionOrActiveRequest(event: AIAssistantStreamEvent, round: ActiveRound, activeSessionKey: string): boolean {
    if (matchesActiveProgressRequest(round, event)) return true;
    return isMatchingSessionEvent(event, activeSessionKey);
}

function normalizeAgentView(raw: unknown): AgentView | null {
    if (!raw || typeof raw !== 'object') return null;
    const data = raw as Record<string, unknown>;
    const candidate = data.view && typeof data.view === 'object'
        ? data.view as Record<string, unknown>
        : data;
    if (typeof candidate.type !== 'string' || typeof candidate.title !== 'string') {
        return null;
    }
    return candidate as unknown as AgentView;
}

function normalizeAgentViewLifecycle(raw: unknown): AgentViewLifecyclePayload | null {
    if (!raw || typeof raw !== 'object') return null;
    const data = raw as Record<string, unknown>;
    const action = typeof data.action === 'string' ? data.action.trim() : '';
    if (!["open", "update", "submit", "dismiss", "error", "complete"].includes(action)) {
        return null;
    }
    return {
        action: action as AgentViewLifecycleAction,
        view: normalizeAgentView(data) || undefined,
        view_id: typeof data.view_id === 'string' ? data.view_id : undefined,
        seq: typeof data.seq === 'number' ? data.seq : (typeof data.sequence === 'number' ? data.sequence : undefined),
        workflow_id: typeof data.workflow_id === 'string' ? data.workflow_id : undefined,
        workflow_phase: typeof data.workflow_phase === 'string' ? data.workflow_phase : undefined,
        workflow_user_id: typeof data.workflow_user_id === 'string' ? data.workflow_user_id : undefined,
        error: typeof data.error === 'string' ? data.error : undefined,
    };
}

/** Pull viewRevision / schemaVersion from meta or hidden fields for stale-submit protection. */
function extractAgentViewRevisionTokens(
    view: AgentView | null | undefined,
    data?: Record<string, unknown>,
): { viewRevision?: number; schemaVersion?: string } {
    const out: { viewRevision?: number; schemaVersion?: string } = {};
    const meta = view && typeof (view as any).meta === 'object' && (view as any).meta
        ? (view as any).meta as Record<string, unknown>
        : null;
    const topRev = view && typeof (view as any).viewRevision === 'number' ? (view as any).viewRevision : undefined;
    const revFromMeta = topRev ?? meta?.viewRevision;
    if (typeof revFromMeta === 'number' && Number.isFinite(revFromMeta) && revFromMeta > 0) {
        out.viewRevision = Math.trunc(revFromMeta);
    } else if (typeof revFromMeta === 'string' && revFromMeta.trim()) {
        const n = Number(revFromMeta);
        if (Number.isFinite(n) && n > 0) out.viewRevision = Math.trunc(n);
    }
    const schemaFromMeta = meta?.schemaVersion;
    if (typeof schemaFromMeta === 'string' && schemaFromMeta.trim()) {
        out.schemaVersion = schemaFromMeta.trim();
    }
    const revField = agentViewFieldValue(view, '_agent_view_revision')
        || (data && data._agent_view_revision != null ? String(data._agent_view_revision) : '');
    if (out.viewRevision == null && revField) {
        const n = Number(revField);
        if (Number.isFinite(n) && n > 0) out.viewRevision = Math.trunc(n);
    }
    const schemaField = agentViewFieldValue(view, '_agent_view_schema_version')
        || (data && typeof data._agent_view_schema_version === 'string' ? data._agent_view_schema_version : '');
    if (!out.schemaVersion && schemaField.trim()) {
        out.schemaVersion = schemaField.trim();
    }
    return out;
}

function agentViewFieldValue(view: AgentView | null | undefined, fieldName: string): string {
    if (!view || !('fields' in view) || !Array.isArray((view as any).fields)) return '';
    const field = (view as any).fields.find((item: any) => item && item.name === fieldName);
    const value = field?.value;
    return typeof value === 'string' ? value.trim() : '';
}

function agentViewMatchesLifecycle(current: AgentView | null, event: AgentViewLifecyclePayload): boolean {
    if (!current) return true;
    if (event.view_id && current.id !== event.view_id) return false;
    const currentWorkflowID = agentViewFieldValue(current, '_workflow_id');
    const currentWorkflowPhase = agentViewFieldValue(current, '_workflow_phase');
    const currentWorkflowUserID = agentViewFieldValue(current, '_workflow_user_id');
    const currentViewID = current.id || '';
    const currentIsWorkflowForm = currentViewID.startsWith('workflow:form:') || !!currentWorkflowID || !!currentWorkflowPhase || !!currentWorkflowUserID;
    const workflowID = event.workflow_id?.trim() || '';
    if (currentIsWorkflowForm && currentWorkflowID && !workflowID) return false;
    if (workflowID) {
        if (currentWorkflowID && currentWorkflowID !== workflowID) return false;
    }
    const workflowPhase = event.workflow_phase?.trim() || '';
    if (currentIsWorkflowForm && currentWorkflowPhase && !workflowPhase) return false;
    if (workflowPhase) {
        if (currentWorkflowPhase && currentWorkflowPhase !== workflowPhase) return false;
    }
    const workflowUserID = event.workflow_user_id?.trim() || '';
    if (currentIsWorkflowForm && currentWorkflowUserID && !workflowUserID) return false;
    if (workflowUserID) {
        if (currentWorkflowUserID && currentWorkflowUserID !== workflowUserID) return false;
    }
    return true;
}

function normalizeRuntimeSessionKey(sessionKey?: string): string {
    return normalizeAssistantSessionKey(sessionKey) || 'desktop-user';
}

function isTaskManagedSessionKey(sessionKey: string): boolean {
    return normalizeRuntimeSessionKey(sessionKey).replace(/\\/g, '/').toLowerCase().includes('/.maclaw/data/tasks/');
}

function workflowFormNamesAnotherTask(ownerSessionKey: string, activeSessionKey: string): boolean {
    const ownerPath = normalizedProjectPathFromSessionKey(ownerSessionKey);
    const activePath = normalizedProjectPathFromSessionKey(activeSessionKey);
    if (!ownerPath || !activePath || ownerPath === activePath) return false;
    if (expertIdFromSessionKey(ownerSessionKey) || expertIdFromSessionKey(activeSessionKey)) return true;
    return isTaskManagedSessionKey(ownerSessionKey) && isTaskManagedSessionKey(activeSessionKey);
}

function agentViewSessionKey(view: AgentView | null | undefined, fallbackSessionKey = 'desktop-user'): string {
    return normalizeRuntimeSessionKey(agentViewFieldValue(view, '_workflow_user_id') || fallbackSessionKey);
}

function agentViewLifecycleSessionKey(event: AgentViewLifecyclePayload, fallbackSessionKey = 'desktop-user'): string {
    return normalizeRuntimeSessionKey(event.workflow_user_id || agentViewSessionKey(event.view, fallbackSessionKey));
}

function eventSequenceValue(payload: unknown): number | undefined {
    if (!payload || typeof payload !== 'object') return undefined;
    const data = payload as Record<string, unknown>;
    return typeof data.seq === 'number' ? data.seq : (typeof data.sequence === 'number' ? data.sequence : undefined);
}

function subscribeEvent(eventName: string, handler: (...args: any[]) => void): () => void {
    const unsubscribe = EventsOn(eventName, handler);
    return typeof unsubscribe === 'function' ? unsubscribe : () => EventsOff(eventName);
}

function logAIAssistantDiagnostic(payload: Record<string, unknown>) {
    const logFrontendDiagnostic = typeof window !== 'undefined'
        ? (window as any).go?.main?.App?.LogFrontendDiagnostic
        : undefined;
    if (typeof logFrontendDiagnostic !== 'function') return;
    try {
        void Promise.resolve(logFrontendDiagnostic({ tag: 'ai-assistant', ...payload })).catch(() => {});
    } catch {
        // diagnostics only
    }
}

function resolveSendRequestID(response: AIAssistantSendResult | null | undefined): string {
    return typeof response?.request_id === 'string' ? response.request_id.trim() : '';
}

function createForegroundRequestID(): string {
    return `desktop-ai-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

function resolveBackgroundSessionID(result: StartAIAssistantBackgroundTaskResult | null | undefined): string {
    return String(result?.session_id || result?.sessionID || "").trim();
}

function resolveBackgroundJobID(result: StartAIAssistantBackgroundTaskResult | null | undefined): string {
    return String(result?.job_id || result?.jobID || "").trim();
}

function resolveBackgroundRunID(result: StartAIAssistantBackgroundTaskResult | null | undefined): string {
    return String(result?.run_id || result?.runID || "").trim();
}

function normalizeSessionID(value: unknown): string {
    return typeof value === 'string' ? value.trim() : '';
}

function normalizeStatusKey(value: unknown): string {
    return typeof value === 'string' ? value.trim().toLowerCase() : '';
}

function normalizeLaunchSource(value: unknown): string {
    return typeof value === 'string' ? value.trim().toLowerCase() : '';
}

function isTerminalRemoteStatus(status: unknown): boolean {
    const key = normalizeStatusKey(status);
    return key === 'stopped'
        || key === 'finished'
        || key === 'failed'
        || key === 'killed'
        || key === 'exited'
        || key === 'closed'
        || key === 'done'
        || key === 'error'
        || key === 'completed'
        || key === 'terminated';
}

function matchesPendingTaskSession(session: AIAssistantRemoteSessionView, pendingTask: AIAssistantPendingTask | null): boolean {
    if (!pendingTask) return false;
    const sessionID = normalizeSessionID(session?.id);
    const jobID = normalizeSessionID(session?.job_id);
    const runID = normalizeSessionID(session?.run_id);
    if (pendingTask.sessionID && sessionID === pendingTask.sessionID) return true;
    if (pendingTask.jobID && jobID === pendingTask.jobID) return true;
    if (pendingTask.runID && runID === pendingTask.runID) return true;
    return false;
}

async function resolvePendingAITask(requestId: string, response: AIAssistantSendResult | null | undefined): Promise<AIAssistantPendingTask | null> {
    const runID = normalizeSessionID(response?.run_id);
    const jobID = normalizeSessionID(response?.job_id);
    if (!response?.deferred && !runID && !jobID) {
        return null;
    }
    try {
        const sessions = await ListRemoteSessionSummaries() as AIAssistantRemoteSessionView[];
        for (const session of Array.isArray(sessions) ? sessions : []) {
            if (normalizeLaunchSource(session?.launch_source) !== 'ai') continue;
            if (isTerminalRemoteStatus(session?.status)) continue;
            const sessionRunID = normalizeSessionID(session?.run_id);
            const sessionJobID = normalizeSessionID(session?.job_id);
            if (runID && sessionRunID && sessionRunID === runID) {
                return {
                    requestId,
                    sessionID: normalizeSessionID(session?.id) || undefined,
                    jobID: sessionJobID || jobID || undefined,
                    runID: sessionRunID || runID || undefined,
                };
            }
            if (jobID && sessionJobID && sessionJobID === jobID) {
                return {
                    requestId,
                    sessionID: normalizeSessionID(session?.id) || undefined,
                    jobID: sessionJobID || jobID || undefined,
                    runID: sessionRunID || runID || undefined,
                };
            }
        }
    } catch {
        return null;
    }
    return null;
}

function buildBackgroundLaunchNotice(result: AIAssistantBackgroundLaunchResult): string {
    const detailLines = [
        "已转到后台运行。",
        "任务会显示在“任务管理”里的后台列表。",
        `session_id: ${result.sessionID}`,
    ];
    if (result.jobID) detailLines.push(`job_id: ${result.jobID}`);
    if (result.runID) detailLines.push(`run_id: ${result.runID}`);
    return detailLines.join("\n");
}

function formatGuideReferenceQuote(text: string): string {
    return text
        .trim()
        .split(/\r?\n/)
        .map(line => `> ${line}`)
        .join("\n");
}

export function buildGuideReferenceRejectedNotice(text: string, lang: string): string {
    const quoted = formatGuideReferenceQuote(text);
    return `${localizeText(
        lang,
        "The running step ended before this interjection could be delivered:",
        "当前步骤已先结束，这条插话未能发出：",
        "目前步驟已先結束，這條插話未能送出：",
    )}\n${quoted}\n\n${localizeText(
        lang,
        "It remains queued and will be sent automatically as the next turn.",
        "它仍在待执行队列中，将自动作为下一轮指令发送。",
        "它仍在待執行佇列中，將自動作為下一輪指令傳送。",
    )}`;
}

function createSystemMessage(content: string, sessionKey?: string, kind?: ChatMessage['kind']): ChatMessage {
    const ownerSessionKey = normalizeRuntimeSessionKey(sessionKey || getActiveSessionKey() || 'desktop-user');
    return {
        id: nextId(),
        role: 'system',
        kind,
        content,
        sessionKey: ownerSessionKey,
        timestamp: Date.now(),
    };
}

function createTraceMessage(content: string, fields: Array<{ label: string; value: string }>, sessionKey?: string): ChatMessage {
    const ownerSessionKey = normalizeRuntimeSessionKey(sessionKey || getActiveSessionKey() || 'desktop-user');
    return {
        id: nextId(),
        role: 'system',
        kind: 'trace',
        content,
        fields,
        sessionKey: ownerSessionKey,
        timestamp: Date.now(),
    };
}

const GOAL_CHECKLIST_PLACEHOLDERS = new Set([
    "Goal checklist\nContinuing the current step",
    "目标清单\n正在继续当前步骤",
    "目標清單\n正在繼續目前步驟",
]);

function goalChecklistRecord(payload: unknown): GoalChecklistRecord | null {
    if (!payload || typeof payload !== "object") return null;
    return payload as GoalChecklistRecord;
}

function upsertGoalChecklistMessage(prev: ChatMessage[], sessionKey: string, content: string): ChatMessage[] {
    const id = goalChecklistMessageId(sessionKey);
    const existing = prev.find(message => message.id === id);
    // A recovered round has no step list. Keep the checklist the host already published.
    if (existing && GOAL_CHECKLIST_PLACEHOLDERS.has(content.trim())) {
        return prev;
    }
    return upsertGoalChecklistInHistory(prev, sessionKey, content);
}

function createUserMessage(content: string, sessionKey?: string): ChatMessage {
    const ownerSessionKey = normalizeRuntimeSessionKey(sessionKey || getActiveSessionKey() || 'desktop-user');
    return {
        id: nextId(),
        role: 'user',
        content,
        sessionKey: ownerSessionKey,
        timestamp: Date.now(),
    };
}

function createGuideInjectionMessage(content: string, sessionKey?: string, requestId?: string): ChatMessage {
    const roundId = requestId?.trim() || '';
    return {
        ...createUserMessage(content, sessionKey),
        kind: 'guideInjection',
        requestId: roundId || undefined,
    };
}

function createErrorMessage(content: string, sessionKey?: string): ChatMessage {
    const ownerSessionKey = normalizeRuntimeSessionKey(sessionKey || getActiveSessionKey() || 'desktop-user');
    return {
        id: nextId(),
        role: 'error',
        content,
        sessionKey: ownerSessionKey,
        timestamp: Date.now(),
    };
}

function appendBackgroundLaunchMessages(messages: ChatMessage[], outgoingText: string, result: AIAssistantBackgroundLaunchResult, sessionKey?: string): ChatMessage[] {
    return [
        ...messages,
        createUserMessage(outgoingText, sessionKey),
        createSystemMessage(buildBackgroundLaunchNotice(result), sessionKey),
    ];
}

function createNewsMessage(article: any): ChatMessage {
    const iconByCategory: Record<Exclude<NewsCategory, ''>, string> = { notice: 'INFO', update: 'NEW', tip: 'TIP', alert: 'ALERT' };
    const category = normalizeNewsCategory(article?.category);
    const title = typeof article?.title === 'string' ? article.title : '';
    const body = typeof article?.content === 'string' ? article.content : '';
    const articleId = String(article?.id ?? nextId());
    return {
        id: `news-${articleId}`,
        role: 'system',
        kind: 'news',
        content: body,
        news: {
            articleId,
            category,
            title,
            body,
            icon: category ? iconByCategory[category] : 'INFO',
        },
        timestamp: Date.now(),
    };
}

export function isPinnedNewsMessage(message: ChatMessage): boolean {
    return message.kind === 'news' && !!message.news;
}

function samePinnedNews(left: ChatMessage, right: ChatMessage): boolean {
    if (!isPinnedNewsMessage(left) || !isPinnedNewsMessage(right)) return false;
    const leftNews = left.news;
    const rightNews = right.news;
    if (!leftNews || !rightNews) return false;
    return leftNews.articleId === rightNews.articleId
        && leftNews.category === rightNews.category
        && leftNews.title === rightNews.title
        && leftNews.body === rightNews.body
        && leftNews.icon === rightNews.icon;
}

function isTraditionalSkillConfirmLang(lang: string): boolean {
    const normalized = lang.trim().toLowerCase();
    return normalized.startsWith('zh-hant') || normalized.startsWith('zh-tw') || normalized.startsWith('zh-hk');
}

function criticalConfirmFeedback(lang: string, confirmed: boolean): string {
    const normalized = lang.trim().toLowerCase();
    if (normalized === 'en' || normalized.startsWith('en-')) {
        return confirmed ? '\n\nConfirmed. Installing...' : '\n\nInstallation rejected.';
    }
    if (isTraditionalSkillConfirmLang(normalized)) {
        return confirmed ? '\n\nConfirmed. Installing...' : '\n\nInstallation rejected.';
    }
    return confirmed ? '\n\nConfirmed. Installing...' : '\n\nInstallation rejected.';
}

function inferCriticalConfirmLangFromMessage(message: ChatMessage): string {
    const content = message.content || '';
    if (content.includes('Security warning') || content.includes('Risk factors')) return 'en';
    if (content.includes('風險') || content.includes('確認安裝') || content.includes('拒絕安裝')) return 'zh-Hant';
    return 'zh-Hans';
}

const MIN_AGENT_TIMEOUT_SEC = 240;
const DEFAULT_AGENT_TIMEOUT_SEC = 600;
const MAX_AGENT_TIMEOUT_SEC = 600;
// A workbench wave can run a hundred minutes of tool calls with the panel
// silent; the 600s activity window killed two of them mid-run. Project-tab
// rounds get a longer floor; desktop chat keeps the configured window.
const WORKBENCH_RESPONSE_TIMEOUT_FLOOR_SEC = 1800;

function workbenchResponseTimeoutFloorForSession(sessionKey: string | undefined): number {
    const key = normalizeRuntimeSessionKey(sessionKey || '');
    // Session keys carry the project path (desktop-user:<path>); the proj-<hash>
    // form is the tab id, never a session key. Project-tab and task-managed
    // sessions get the floor; the bare desktop-user chat, a pathless expert
    // session and ACP sessions keep the configured window.
    return projectPathFromSessionKey(key) ? WORKBENCH_RESPONSE_TIMEOUT_FLOOR_SEC : 0;
}
const LOCAL_CONFIG_CHANGED_EVENT = 'maclaw-config-changed';

function normalizeAgentTimeoutSeconds(value: unknown): number {
    const seconds = Number(value || 0);
    if (!Number.isFinite(seconds) || seconds <= 0) return DEFAULT_AGENT_TIMEOUT_SEC;
    return Math.min(MAX_AGENT_TIMEOUT_SEC, Math.max(MIN_AGENT_TIMEOUT_SEC, Math.floor(seconds)));
}

export function useAIAssistant(options?: UseAIAssistantOptions) {
    const uiLang = options?.lang || "en";
    const showConfirm = options?.showConfirm || nativeShowConfirm;
    const activeSessionKeyForEvents = useCallback(() => options?.activeSessionKey || getActiveSessionKey(), [options?.activeSessionKey]);
    const messagesStoreRef = useRef<AssistantMessagesStore | null>(null);
    if (!messagesStoreRef.current) {
        messagesStoreRef.current = createAssistantMessagesStore(loadPersistedMessages());
    }
    const messagesStore = messagesStoreRef.current;
    // Same contract as the useState setter; applies through the external
    // store so a token flush no longer re-renders App — subscribers (the
    // panel's transcript) update on their own. The ref mirror stays
    // synchronous for persist/unmount reads.
    const setMessages = useCallback((next: ChatMessage[] | ((prev: ChatMessage[]) => ChatMessage[])) => {
        messagesStore.set((prev) => {
            const resolved = typeof next === 'function' ? next(prev) : next;
            return resolved.length > MAX_LIVE_TRANSCRIPT_MESSAGES
                ? resolved.slice(conversationViewCut(resolved, MAX_LIVE_TRANSCRIPT_MESSAGES))
                : resolved;
        });
        latestMessagesRef.current = messagesStore.get();
    }, [messagesStore]);
    const latestMessagesRef = useRef<ChatMessage[]>(messagesStore.get());
    const [chatTasks, setChatTasks] = useState<ChatTaskView[]>([]);
    const messagesRef = latestMessagesRef;
    const [promptHistory, setPromptHistory] = useState<PromptHistoryEntry[]>(loadPersistedPromptHistory);
    const submittedPrompts = useMemo(() => promptHistory.map(entry => entry.text), [promptHistory]);
    const submittedPromptAttachments = useMemo(() => promptHistory.map(entry => entry.attachments), [promptHistory]);
    // The composer owns the text while the user types and hands the owner a
    // snapshot of it. The owner mirrors that snapshot back, and the mirror
    // lags: it can carry a value from before the last keystrokes. The panel
    // has to tell the two apart — an echo of our own text (which must never
    // roll the field back) and a write the owner made on its own (which owns
    // the field) — so the value travels with its origin.
    const [draftInput, setDraftInput] = useState(() => {
        try { return { value: localStorage.getItem("ai_assistant_local_draft") || "", external: false }; } catch { return { value: "", external: false }; }
    });
    const draftInputValue = draftInput.value;
    const latestDraftInputRef = useRef(draftInputValue);
    latestDraftInputRef.current = draftInputValue;
    const lastSavedDraftRef = useRef(draftInputValue);
    useEffect(() => {
        if (draftInputValue === lastSavedDraftRef.current) return;
        const flush = (val: string) => {
            lastSavedDraftRef.current = val;
            try { localStorage.setItem("ai_assistant_local_draft", val); } catch { }
        };
        if (draftInputValue === "") {
            flush("");
            return;
        }
        const timer = setTimeout(() => flush(draftInputValue), 300);
        return () => clearTimeout(timer);
    }, [draftInputValue]);
    useEffect(() => () => {
        const val = latestDraftInputRef.current;
        if (val !== lastSavedDraftRef.current) {
            lastSavedDraftRef.current = val;
            try { localStorage.setItem("ai_assistant_local_draft", val); } catch { }
        }
    }, []);
    // The composer's own publish: the owner mirrors what we handed it. The
    // composer still owns the text, so this is not a write from the outside.
    const publishDraftInputValue = useCallback((text: string) => {
        setDraftInput(current => (current.value === text && !current.external ? current : { value: text, external: false }));
    }, []);
    // A write from the outside (clear, restore). The field follows it.
    const setDraftInputValue = useCallback((text: string) => {
        setDraftInput({ value: text, external: true });
    }, []);
    // Progress events arrive in bursts during a coding turn (tool calls,
    // thoughts, phase changes). The value lives in an external store, so a
    // progress flush re-renders only the panel subscribed to it instead of
    // the whole application root. Leading+trailing coalescing still caps the
    // publish rate at one per PROGRESS_MESSAGE_FLUSH_MS while keeping the
    // latest value visible.
    const progressStoreRef = useRef<AssistantProgressStore | null>(null);
    if (!progressStoreRef.current) {
        progressStoreRef.current = createAssistantProgressStore([]);
    }
    const progressStore = progressStoreRef.current;
    const latestProgressMessagesRef = useRef<ChatMessage[]>([]);
    const pendingProgressMessagesRef = useRef<ChatMessage[] | null>(null);
    const progressFlushTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const setProgressMessages = useCallback((next: ChatMessage[] | ((prev: ChatMessage[]) => ChatMessage[])) => {
        const resolved = typeof next === 'function' ? next(latestProgressMessagesRef.current) : next;
        latestProgressMessagesRef.current = resolved;
        pendingProgressMessagesRef.current = resolved;
        if (progressFlushTimerRef.current !== null) return;
        progressStore.set(resolved);
        pendingProgressMessagesRef.current = null;
        progressFlushTimerRef.current = setTimeout(() => {
            progressFlushTimerRef.current = null;
            const pending = pendingProgressMessagesRef.current;
            pendingProgressMessagesRef.current = null;
            if (pending !== null) progressStore.set(pending);
        }, PROGRESS_MESSAGE_FLUSH_MS);
    }, [progressStore]);
    useEffect(() => () => {
        if (progressFlushTimerRef.current !== null) clearTimeout(progressFlushTimerRef.current);
    }, []);
    const [selectedFilePaths, setSelectedFilePaths] = useState<string[]>([]);
    const [trialReflectEnabled, setTrialReflectEnabled] = useState(false);
    const [preferences, setPreferences] = useState<AIAssistantPreferences>({ showTraceEntry: false, showTokenUsage: false });
    const [responseActivityTimeoutSec, setResponseActivityTimeoutSec] = useState(DEFAULT_AGENT_TIMEOUT_SEC);
    const [initStatus, setInitStatus] = useState<AIAssistantInitStatus>("connecting");
    const [scrollToTopSeq, setScrollToTopSeq] = useState(0);
    const [liveRoundSeq, setLiveRoundSeq] = useState(0);
    const [activeRound, setActiveRound] = useState<ActiveRound>(IDLE_ROUND);
    const [pendingTask, setPendingTask] = useState<AIAssistantPendingTask | null>(null);
    const [inFlightRoundVersion, setInFlightRoundVersion] = useState(0);
    const [pendingTaskVersion, setPendingTaskVersion] = useState(0);
    /** Bumped when a backend round for a session that is not on screen starts or ends. */
    const [offscreenLiveRoundVersion, setOffscreenLiveRoundVersion] = useState(0);
    // Production switches tabs through setActiveSessionKey, not the hook option.
    // The adoption effect has to re-run on that event or a deploy that started
    // before its tab existed stays on the welcome screen.
    const [visibleSessionEpoch, setVisibleSessionEpoch] = useState(0);
    const [agentView, setAgentView] = useState<AgentView | null>(null);
    const activeRoundRef = useRef<ActiveRound>(IDLE_ROUND);
    const pendingTaskRef = useRef<AIAssistantPendingTask | null>(null);
    const pendingTasksByRequestRef = useRef<Map<string, AIAssistantPendingTask>>(new Map());
    const foregroundSendTailRef = useRef<Promise<boolean>>(Promise.resolve(true));
    const foregroundSendTailsBySessionRef = useRef<Map<string, Promise<boolean>>>(new Map());
    const inFlightRoundsByRequestRef = useRef<Map<string, ActiveRound>>(new Map());
    const quietContinuationHoldTimersRef = useRef<number[]>([]);
    /** Request ids whose composer hold ends when the next round of that session starts. */
    const quietHeldRequestIdsRef = useRef<Set<string>>(new Set());
    /** Hidden sessions kept on the sidebar until the next wave or the hold expires. */
    const quietOffscreenHoldUntilRef = useRef<Map<string, number>>(new Map());
    const quietHoldReleaseRef = useRef<(sessionKey: string, exceptRequestId: string) => void>(() => {});
    useEffect(() => () => {
        for (const timer of quietContinuationHoldTimersRef.current) window.clearTimeout(timer);
        quietContinuationHoldTimersRef.current = [];
    }, []);
    /**
     * Backend-started rounds of sessions that are not on screen (goal and
     * session-round continuations). They keep running without owning the
     * visible transcript, but the sidebar still has to know the task is busy:
     * the durable task row keeps the stale pause/pending snapshot the round
     * was resumed from. Keyed by request id, refreshed by every event of the
     * round, and removed when its final response lands.
     */
    const offscreenLiveRoundsByRequestRef = useRef<Map<string, OffscreenLiveRound>>(new Map());
    const idleWaitersBySessionRef = useRef<Map<string, Set<() => void>>>(new Map());
    const expertIdleWaitersRef = useRef<Map<string, Set<() => void>>>(new Map());
    const notifyExpertIdleRef = useRef<() => void>(() => {});
    const initStatusRef = useRef<AIAssistantInitStatus>("connecting");
    const latestNewsPayloadRef = useRef<string>("[]");
    const progressMessagesBySessionRef = useRef<Map<string, ChatMessage[]>>(new Map());
    const progressTailBySessionRef = useRef<Map<string, string>>(new Map());
    const strippedCodingStatusReasoningRef = useRef<Set<string>>(new Set());
    const activeProgressSessionKeyRef = useRef(normalizeRuntimeSessionKey(options?.activeSessionKey || getActiveSessionKey()));
    const selectedFilePathsBySessionRef = useRef<Map<string, string[]>>(new Map());
    // File selection is asynchronous. Track explicit attachment mutations so a
    // picker result that returns after clear/forget cannot restore stale files.
    const selectedFilesRevisionBySessionRef = useRef<Map<string, number>>(new Map());
    const activeSelectedFilesSessionKeyRef = useRef(normalizeRuntimeSessionKey(options?.activeSessionKey || getActiveSessionKey()));
    const streamTokenBuffersByRequestRef = useRef<Map<string, StreamTokenBuffer>>(new Map());
    const streamAppendStatesByMessageRef = useRef<Map<string, StreamAppendState>>(new Map());
    // A round replaces the previous prose only when its first token arrives;
    // this prevents the assistant bubble from flashing empty during tool work.
    const replaceRoundProseOnFirstTokenRef = useRef<Set<string>>(new Set());
    const responseTimeoutControllersByRequestRef = useRef<Map<string, ResponseTimeoutController>>(new Map());
    const agentViewLifecycleSeqBySessionRef = useRef<Map<string, number>>(new Map());
    const agentViewsBySessionRef = useRef<Map<string, AgentView>>(new Map());
    const forgottenEventSessionsRef = useRef<Map<string, number>>(new Map());
    useEffect(() => {
        const off = subscribeEvent("goal-state-changed", (payload: unknown) => {
            const record = goalChecklistRecord(payload);
            const userID = String(record?.user_id || "").trim();
            if (!userID) return;
            const sessionKey = normalizeRuntimeSessionKey(userID);
            const status = String((record as { status?: string } | null)?.status || "").trim().toLowerCase();
            // A deleted goal (goal-cleared) retires its checklist card: the
            // float reads that card, and a goal that no longer exists must not
            // keep floating. Completion keeps the card in history — the float
            // hides on the card's 已完成 body instead.
            if (status === "cleared") {
                setMessages(prev => {
                    const ownsSession = prev.some(message => messageBelongsToSession(message, sessionKey));
                    const activeKey = normalizeRuntimeSessionKey(options?.activeSessionKey || getActiveSessionKey());
                    if (!ownsSession && activeKey !== sessionKey) return prev;
                    const cardId = goalChecklistMessageId(sessionKey);
                    if (!prev.some(message => message.id === cardId)) return prev;
                    return prev.filter(message => message.id !== cardId);
                });
                return;
            }
            const content = formatGoalChecklistFromRecord(record);
            if (!content) return;
            const forgottenAt = forgottenEventSessionsRef.current.get(sessionKey);
            if (forgottenAt && Date.now() - forgottenAt < FORGOTTEN_EVENT_SESSION_TTL_MS) return;
            setMessages(prev => {
                const ownsSession = prev.some(message => messageBelongsToSession(message, sessionKey));
                const activeKey = normalizeRuntimeSessionKey(options?.activeSessionKey || getActiveSessionKey());
                if (!ownsSession && activeKey !== sessionKey) return prev;
                return upsertGoalChecklistMessage(prev, sessionKey, content);
            });
        });
        return () => off();
    }, [options?.activeSessionKey]);
	// Fences async work that began before a session clear/forget. A late backend
	// acceptance must not resurrect conversation UI the user explicitly cleared.
	const sessionResetEpochsRef = useRef<Map<string, number>>(new Map());
    // A durable queue item may retry the same accepted steer after a caller
    // times out or remounts. Backend idempotency prevents a second injection;
    // mirror that guarantee in chat history so the user's interjection appears
    // exactly once as well.
    const displayedGuideLaunchIdsRef = useRef<Set<string>>(new Set());
    const initialActiveSessionKey = options?.activeSessionKey || getActiveSessionKey();
    const activeAgentViewSessionKeyRef = useRef(normalizeRuntimeSessionKey(initialActiveSessionKey));
    const hasExplicitAgentViewSessionRef = useRef(!!String(initialActiveSessionKey || '').trim());
    const scrollOnNextNewsRef = useRef(true);
    const refreshSessionsOnlyRef = useRef(options?.refreshSessionsOnly);

    const stopResponseTimeout = useCallback((requestId?: string) => {
        const normalizedRequestId = typeof requestId === 'string' ? requestId.trim() : '';
        if (normalizedRequestId) {
            const controller = responseTimeoutControllersByRequestRef.current.get(normalizedRequestId);
            responseTimeoutControllersByRequestRef.current.delete(normalizedRequestId);
            controller?.stop();
            return;
        }
        const activeRequestId = activeRoundRef.current.requestId;
        if (activeRequestId) {
            const controller = responseTimeoutControllersByRequestRef.current.get(activeRequestId);
            responseTimeoutControllersByRequestRef.current.delete(activeRequestId);
            controller?.stop();
        }
    }, []);

	const bumpSessionResetEpoch = useCallback((sessionKey: string) => {
		const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
		sessionResetEpochsRef.current.set(
			normalizedSessionKey,
			(sessionResetEpochsRef.current.get(normalizedSessionKey) || 0) + 1,
		);
	}, []);

    const stopAllResponseTimeouts = useCallback(() => {
        for (const controller of responseTimeoutControllersByRequestRef.current.values()) {
            controller.stop();
        }
        responseTimeoutControllersByRequestRef.current.clear();
    }, []);

    useEffect(() => {
        refreshSessionsOnlyRef.current = options?.refreshSessionsOnly;
    }, [options?.refreshSessionsOnly]);

    const updateVisibleAgentViewForSession = useCallback((sessionKey: string, updater: AgentView | null | ((current: AgentView | null) => AgentView | null)) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey);
        const current = agentViewsBySessionRef.current.get(normalizedSessionKey) || null;
        const next = typeof updater === 'function' ? updater(current) : updater;
        if (next) {
            agentViewsBySessionRef.current.set(normalizedSessionKey, next);
        } else {
            agentViewsBySessionRef.current.delete(normalizedSessionKey);
        }
        if (activeAgentViewSessionKeyRef.current === normalizedSessionKey) {
            setAgentView(next || null);
        }
    }, []);

    const workflowFormAliasSessionKey = useCallback((ownerSessionKey: string, view: AgentView | null | undefined): string => {
        if (!view?.id?.startsWith('workflow:form:')) return '';
        const normalizedOwnerSessionKey = normalizeRuntimeSessionKey(ownerSessionKey);
        const activeSessionKey = activeAgentViewSessionKeyRef.current;
        if (!activeSessionKey || activeSessionKey === normalizedOwnerSessionKey) return '';
        // A form addressed to another task stays there. The alias below only
        // covers one task whose workflow owner is its working directory while
        // the open tab is that task's record.
        if (workflowFormNamesAnotherTask(normalizedOwnerSessionKey, activeSessionKey)) return '';
        if (isTaskManagedSessionKey(activeSessionKey)) return activeSessionKey;
        const currentRound = activeRoundRef.current;
        if (currentRound.phase !== 'idle' && normalizeRuntimeSessionKey(currentRound.sessionKey || 'desktop-user') === activeSessionKey) {
            return activeSessionKey;
        }
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase !== 'idle' && normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user') === activeSessionKey) {
                return activeSessionKey;
            }
        }
        for (const task of pendingTasksByRequestRef.current.values()) {
            if (normalizeRuntimeSessionKey(task.sessionKey || 'desktop-user') === activeSessionKey) {
                return activeSessionKey;
            }
        }
        return '';
    }, []);

    const updateWorkflowFormViewForSession = useCallback((sessionKey: string, view: AgentView | null) => {
        updateVisibleAgentViewForSession(sessionKey, view);
        const aliasSessionKey = workflowFormAliasSessionKey(sessionKey, view);
        if (aliasSessionKey) {
            updateVisibleAgentViewForSession(aliasSessionKey, view);
            logAIAssistantDiagnostic({
                event: 'agentview_workflow_form_alias_bound',
                ownerSessionKey: normalizeRuntimeSessionKey(sessionKey),
                aliasSessionKey,
                viewId: view?.id || '',
            });
        }
    }, [updateVisibleAgentViewForSession, workflowFormAliasSessionKey]);

    const clearWorkflowFormAliasForView = useCallback((viewId: string | undefined, ownerSessionKey: string) => {
        const normalizedOwnerSessionKey = normalizeRuntimeSessionKey(ownerSessionKey);
        for (const [sessionKey, view] of agentViewsBySessionRef.current) {
            if (sessionKey === normalizedOwnerSessionKey) continue;
            if (!view?.id?.startsWith('workflow:form:')) continue;
            if (viewId && view.id !== viewId) continue;
            const ownerFromView = agentViewFieldValue(view, '_workflow_user_id');
            if (ownerFromView && normalizeRuntimeSessionKey(ownerFromView) !== normalizedOwnerSessionKey) continue;
            updateVisibleAgentViewForSession(sessionKey, null);
        }
    }, [updateVisibleAgentViewForSession]);

    /** Force-reset agentView for the active session — used by session clear and /clear, /new, /reset.
     *  Advances lifecycle seq to reject in-flight stale events from before the reset. */
    const forceResetAgentViewForActiveSession = useCallback(() => {
        const key = activeAgentViewSessionKeyRef.current;
        agentViewsBySessionRef.current.delete(key);
        const prevSeq = agentViewLifecycleSeqBySessionRef.current.get(key) || 0;
        agentViewLifecycleSeqBySessionRef.current.set(key, prevSeq + 1);
        setAgentView(null);
    }, []);

    useEffect(() => {
        if (options?.activeSessionKey) {
            const normalizedSessionKey = normalizeRuntimeSessionKey(options.activeSessionKey);
            activeAgentViewSessionKeyRef.current = normalizedSessionKey;
            activeProgressSessionKeyRef.current = normalizedSessionKey;
            activeSelectedFilesSessionKeyRef.current = normalizedSessionKey;
            hasExplicitAgentViewSessionRef.current = true;
            setAgentView(agentViewsBySessionRef.current.get(normalizedSessionKey) || null);
            setProgressMessages(progressMessagesBySessionRef.current.get(normalizedSessionKey) || []);
            setSelectedFilePaths(selectedFilePathsBySessionRef.current.get(normalizedSessionKey) || []);
            return;
        }
        const handler = (event: Event) => {
            const rawSessionKey = String((event as CustomEvent)?.detail?.sessionKey || '').trim();
            const normalizedSessionKey = normalizeRuntimeSessionKey(rawSessionKey);
            activeAgentViewSessionKeyRef.current = normalizedSessionKey;
            activeProgressSessionKeyRef.current = normalizedSessionKey;
            activeSelectedFilesSessionKeyRef.current = normalizedSessionKey;
            hasExplicitAgentViewSessionRef.current = !!rawSessionKey;
            setAgentView(agentViewsBySessionRef.current.get(normalizedSessionKey) || null);
            setProgressMessages(progressMessagesBySessionRef.current.get(normalizedSessionKey) || []);
            setSelectedFilePaths(selectedFilePathsBySessionRef.current.get(normalizedSessionKey) || []);
            setVisibleSessionEpoch(epoch => epoch + 1);
        };
        window.addEventListener(LOCAL_ACTIVE_SESSION_CHANGED_EVENT, handler);
        return () => window.removeEventListener(LOCAL_ACTIVE_SESSION_CHANGED_EVENT, handler);
    }, [options?.activeSessionKey]);

    const adoptAgentViewSessionIfUnbound = useCallback((sessionKey: string) => {
        if (hasExplicitAgentViewSessionRef.current) return;
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey);
        activeAgentViewSessionKeyRef.current = normalizedSessionKey;
        hasExplicitAgentViewSessionRef.current = true;
    }, []);

    const isSessionIdle = useCallback((sessionKey = 'desktop-user') => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
        const currentRound = activeRoundRef.current;
        const currentSessionKey = normalizeRuntimeSessionKey(currentRound.sessionKey || 'desktop-user');
        if (currentRound.phase !== 'idle' && currentSessionKey === normalizedSessionKey) return false;
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase === 'idle') continue;
            if (normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user') === normalizedSessionKey) return false;
        }
        for (const task of pendingTasksByRequestRef.current.values()) {
            if (normalizeRuntimeSessionKey(task.sessionKey || currentSessionKey || 'desktop-user') === normalizedSessionKey) return false;
        }
        return true;
    }, []);

    const notifyForegroundIdle = useCallback(() => {
        for (const [sessionKey, waitersForSession] of idleWaitersBySessionRef.current) {
            if (!isSessionIdle(sessionKey)) continue;
            idleWaitersBySessionRef.current.delete(sessionKey);
            for (const resolve of Array.from(waitersForSession)) resolve();
        }
        notifyExpertIdleRef.current();
    }, [isSessionIdle]);

    const waitForForegroundIdle = useCallback((sessionKey = 'desktop-user') => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
        if (isSessionIdle(normalizedSessionKey)) return Promise.resolve();
        return new Promise<void>(resolve => {
            const waitersForSession = idleWaitersBySessionRef.current.get(normalizedSessionKey) || new Set<() => void>();
            waitersForSession.add(resolve);
            idleWaitersBySessionRef.current.set(normalizedSessionKey, waitersForSession);
        });
    }, [isSessionIdle]);

    // A running book is keyed by its task path. Asking only the unscoped
    // expert id reports idle, and the next scheduled book then resets the
    // shared tab while that turn is still writing.
    const liveExpertSessionKeys = useCallback((expertId: string): string[] => {
        const currentRound = activeRoundRef.current;
        const currentSessionKey = currentRound.sessionKey || 'desktop-user';
        const candidates: string[] = [];
        if (currentRound.phase !== 'idle') candidates.push(currentRound.sessionKey || 'desktop-user');
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase === 'idle') continue;
            candidates.push(round.sessionKey || 'desktop-user');
        }
        for (const task of pendingTasksByRequestRef.current.values()) {
            candidates.push(task.sessionKey || currentSessionKey || 'desktop-user');
        }
        // A continuation that started while another tab was visible never
        // enters the in-flight list. It is still this expert's live turn.
        const now = Date.now();
        const offscreenTtlMs = Math.max(responseActivityTimeoutSec, 60) * 1000 * 4;
        for (const round of offscreenLiveRoundsByRequestRef.current.values()) {
            if (now - round.lastSeenAt > offscreenTtlMs) continue;
            candidates.push(round.sessionKey);
        }
        for (const [sessionKey, expiresAt] of quietOffscreenHoldUntilRef.current) {
            if (expiresAt > now) candidates.push(sessionKey);
        }
        return sessionKeysForExpert(expertId, candidates);
    }, [responseActivityTimeoutSec]);

    const isExpertSessionIdle = useCallback((expertId: string) => liveExpertSessionKeys(expertId).length === 0, [liveExpertSessionKeys]);

    const notifyExpertIdle = useCallback(() => {
        for (const [expertId, waiters] of Array.from(expertIdleWaitersRef.current)) {
            if (liveExpertSessionKeys(expertId).length > 0) continue;
            expertIdleWaitersRef.current.delete(expertId);
            for (const resolve of Array.from(waiters)) resolve();
        }
    }, [liveExpertSessionKeys]);
    notifyExpertIdleRef.current = notifyExpertIdle;

    const waitForExpertSessionIdle = useCallback((expertId: string) => {
        const id = String(expertId || '').trim();
        if (!id || liveExpertSessionKeys(id).length === 0) return Promise.resolve();
        return new Promise<void>(resolve => {
            const waiters = expertIdleWaitersRef.current.get(id) || new Set<() => void>();
            waiters.add(resolve);
            expertIdleWaitersRef.current.set(id, waiters);
        });
    }, [liveExpertSessionKeys]);

    const setPendingTaskState = useCallback((nextTask: AIAssistantPendingTask | null) => {
        const currentTask = pendingTaskRef.current;
        let changed = false;
        if (nextTask?.requestId) {
            const previous = pendingTasksByRequestRef.current.get(nextTask.requestId);
            const same = previous?.requestId === nextTask.requestId
                && previous?.sessionKey === nextTask.sessionKey
                && previous?.sessionID === nextTask.sessionID
                && previous?.jobID === nextTask.jobID
                && previous?.runID === nextTask.runID;
            pendingTasksByRequestRef.current.set(nextTask.requestId, nextTask);
            changed = !same;
        } else if (currentTask?.requestId && pendingTasksByRequestRef.current.delete(currentTask.requestId)) {
            changed = true;
        }
        pendingTaskRef.current = nextTask;
        setPendingTask(current => {
            const same = current?.requestId === nextTask?.requestId
                && current?.sessionKey === nextTask?.sessionKey
                && current?.sessionID === nextTask?.sessionID
                && current?.jobID === nextTask?.jobID
                && current?.runID === nextTask?.runID;
            return same ? current : nextTask;
        });
        if (changed) setPendingTaskVersion(version => version + 1);
        if (!nextTask && pendingTasksByRequestRef.current.size === 0) notifyForegroundIdle();
    }, [notifyForegroundIdle]);

    useEffect(() => {
        let cancelled = false;
        GetTrialReflectEnabled()
            .then(enabled => {
                if (!cancelled) setTrialReflectEnabled(!!enabled);
            })
            .catch(() => {
                if (!cancelled) setTrialReflectEnabled(false);
            });
        LoadConfig()
            .then(config => {
                if (!cancelled) {
                    const appConfig = new corelib.AppConfig(config || {});
                    setPreferences({
                        showTraceEntry: !!appConfig?.show_ai_trace_entry,
                        showTokenUsage: !!appConfig?.show_token_usage,
                    });
                    setTrialReflectEnabled(!!appConfig?.trial_reflect_enabled);
                    setResponseActivityTimeoutSec(normalizeAgentTimeoutSeconds(appConfig?.agent_response_timeout_sec));
                }
            })
            .catch(() => {
                if (!cancelled) {
                    setPreferences({ showTraceEntry: false, showTokenUsage: false });
                    setResponseActivityTimeoutSec(DEFAULT_AGENT_TIMEOUT_SEC);
                }
            });
        const handleConfigChanged = (cfg?: unknown) => {
            if (cancelled) return;
            const appConfig = new corelib.AppConfig(cfg || {});
            setPreferences({
                showTraceEntry: !!appConfig?.show_ai_trace_entry,
                showTokenUsage: !!appConfig?.show_token_usage,
            });
            setTrialReflectEnabled(!!appConfig?.trial_reflect_enabled);
            setResponseActivityTimeoutSec(normalizeAgentTimeoutSeconds(appConfig?.agent_response_timeout_sec));
        };
        const cleanup = subscribeEvent("config-changed", handleConfigChanged);
        const handleLocalConfigChanged = (event: Event) => handleConfigChanged((event as CustomEvent).detail);
        window.addEventListener(LOCAL_CONFIG_CHANGED_EVENT, handleLocalConfigChanged);
        return () => {
            cancelled = true;
            cleanup();
            window.removeEventListener(LOCAL_CONFIG_CHANGED_EVENT, handleLocalConfigChanged);
        };
    }, []);

    const busySessionKeys = useMemo(() => {
        const keys = new Set<string>();
        if (activeRound.phase !== 'idle') keys.add(normalizeRuntimeSessionKey(activeRound.sessionKey || 'desktop-user'));
        for (const task of pendingTasksByRequestRef.current.values()) {
            keys.add(normalizeRuntimeSessionKey(task.sessionKey || activeRound.sessionKey || 'desktop-user'));
        }
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase !== 'idle') keys.add(normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user'));
        }
        return Array.from(keys);
    }, [activeRound, inFlightRoundVersion, pendingTaskVersion]);
    // A backend round always ends with a final response, which clears its
    // entry. The bound only decides when a lost terminal event stops holding
    // the row in 进行中; it is four activity windows, refreshed by every event.
    const offscreenLiveRoundTtlMs = Math.max(responseActivityTimeoutSec, 60) * 1000 * 4;
    /**
     * Sessions running a backend round that is not the visible transcript.
     * They must not drive this tab's composer, but the sidebar still needs
     * their identity so a resumed task does not keep its stale pause glyph.
     */
    const offscreenLiveSessionKeys = useMemo(() => {
        const now = Date.now();
        const keys = new Set<string>();
        for (const round of offscreenLiveRoundsByRequestRef.current.values()) {
            if (now - round.lastSeenAt > offscreenLiveRoundTtlMs) continue;
            keys.add(round.sessionKey);
        }
        for (const [sessionKey, expiresAt] of quietOffscreenHoldUntilRef.current) {
            if (expiresAt > now) keys.add(sessionKey);
        }
        return Array.from(keys).sort();
    }, [offscreenLiveRoundVersion, offscreenLiveRoundTtlMs]);
    // Expiry needs a deadline of its own: an idle round emits no event, so a
    // memo alone would keep a missed terminal response in the busy set.
    useEffect(() => {
        if (offscreenLiveRoundsByRequestRef.current.size === 0) return;
        let timer: ReturnType<typeof setTimeout> | null = null;
        const pruneExpired = () => {
            timer = null;
            const now = Date.now();
            let changed = false;
            let nextExpiry = Number.POSITIVE_INFINITY;
            for (const [requestId, round] of offscreenLiveRoundsByRequestRef.current) {
                const expiresAt = round.lastSeenAt + offscreenLiveRoundTtlMs;
                if (expiresAt <= now) {
                    offscreenLiveRoundsByRequestRef.current.delete(requestId);
                    changed = true;
                    continue;
                }
                nextExpiry = Math.min(nextExpiry, expiresAt);
            }
            if (changed) {
                setOffscreenLiveRoundVersion(version => version + 1);
                notifyExpertIdleRef.current();
            }
            if (Number.isFinite(nextExpiry)) {
                timer = setTimeout(pruneExpired, Math.max(1000, nextExpiry - Date.now()));
            }
        };
        pruneExpired();
        return () => {
            if (timer) clearTimeout(timer);
        };
    }, [offscreenLiveRoundVersion, offscreenLiveRoundTtlMs]);
    const streamingSessionKeys = useMemo(() => {
        const keys = new Set<string>();
        if (activeRound.phase === 'streaming') keys.add(normalizeRuntimeSessionKey(activeRound.sessionKey || 'desktop-user'));
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase === 'streaming') keys.add(normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user'));
        }
        return Array.from(keys);
    }, [activeRound, inFlightRoundVersion]);
    const sending = busySessionKeys.length > 0;
    const streaming = streamingSessionKeys.length > 0;
    const sendingSessionKey = normalizeRuntimeSessionKey((activeRound.phase !== 'idle' ? activeRound.sessionKey : pendingTask?.sessionKey) || busySessionKeys[0] || 'desktop-user');
    const streamingSessionKey = normalizeRuntimeSessionKey((activeRound.phase === 'streaming' ? activeRound.sessionKey : streamingSessionKeys[0]) || 'desktop-user');
    const visualBusy = streaming;
    const ready = initStatus === 'ready' || initStatus === 'degraded';

    const setInitStatusState = useCallback((nextStatus: AIAssistantInitStatus) => {
        if (initStatusRef.current === nextStatus) {
            return nextStatus;
        }
        initStatusRef.current = nextStatus;
        setInitStatus(current => current === nextStatus ? current : nextStatus);
        return nextStatus;
    }, []);

    useEffect(() => {
        let cancelled = false;
        let pollTimer: ReturnType<typeof setTimeout> | null = null;

        const clearPollTimer = () => {
            if (pollTimer) {
                clearTimeout(pollTimer);
                pollTimer = null;
            }
        };

        const scheduleCheck = () => {
            if (cancelled || initStatusRef.current === 'ready' || initStatusRef.current === 'degraded' || pollTimer) return;
            pollTimer = setTimeout(() => {
                pollTimer = null;
                void check();
            }, 1500);
        };

        const check = async () => {
            try {
                const { ready: isReady, status } = await checkInitReadiness();
                if (cancelled || initStatusRef.current === 'ready' || initStatusRef.current === 'degraded') return;
                if (isReady) {
                    clearPollTimer();
                    setInitStatusState('ready');
                    return;
                }
                setInitStatusState(status);
                scheduleCheck();
            } catch {
                if (!cancelled && initStatusRef.current !== 'ready' && initStatusRef.current !== 'degraded') {
                    scheduleCheck();
                }
            }
        };

        void check();

        const progressHandler = (status: string) => {
            const nextStatus = normalizeInitStatus(status);
            if (nextStatus === 'ready' || nextStatus === 'degraded') {
                clearPollTimer();
            }
            setInitStatusState(nextStatus);
        };
        const offInitProgress = subscribeEvent(INIT_PROGRESS_EVENT, progressHandler);

        return () => {
            cancelled = true;
            clearPollTimer();
            offInitProgress();
        };
    }, [setInitStatusState]);

    const selectedFilesRevision = useCallback((sessionKey: string) => (
        selectedFilesRevisionBySessionRef.current.get(normalizeRuntimeSessionKey(sessionKey)) || 0
    ), []);

    const bumpSelectedFilesRevision = useCallback((sessionKey: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey);
        selectedFilesRevisionBySessionRef.current.set(
            normalizedSessionKey,
            selectedFilesRevision(normalizedSessionKey) + 1,
        );
    }, [selectedFilesRevision]);

    const setSelectedFiles = useCallback((nextPaths: string[], sessionKey?: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || activeSelectedFilesSessionKeyRef.current);
        const normalized = nextPaths.map(normalizeSelectedFilePath).filter(Boolean);
        bumpSelectedFilesRevision(normalizedSessionKey);
        if (normalized.length > 0) {
            selectedFilePathsBySessionRef.current.set(normalizedSessionKey, normalized);
        } else {
            selectedFilePathsBySessionRef.current.delete(normalizedSessionKey);
        }
        if (activeSelectedFilesSessionKeyRef.current === normalizedSessionKey) {
            setSelectedFilePaths(normalized);
        }
        return normalized;
    }, [bumpSelectedFilesRevision]);

    const addSelectedFiles = useCallback((newPaths: string[], sessionKey?: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || activeSelectedFilesSessionKeyRef.current);
        const normalized = newPaths.map(normalizeSelectedFilePath).filter(Boolean);
        if (normalized.length === 0) return;
        bumpSelectedFilesRevision(normalizedSessionKey);
        const current = selectedFilePathsBySessionRef.current.get(normalizedSessionKey) || [];
        const existing = new Set(current);
        const next = [...current, ...normalized.filter(p => !existing.has(p))];
        selectedFilePathsBySessionRef.current.set(normalizedSessionKey, next);
        if (activeSelectedFilesSessionKeyRef.current === normalizedSessionKey) {
            setSelectedFilePaths(next);
        }
    }, [bumpSelectedFilesRevision]);

    const removeSelectedFile = useCallback((filePath: string) => {
        const normalizedSessionKey = activeSelectedFilesSessionKeyRef.current;
        bumpSelectedFilesRevision(normalizedSessionKey);
        const current = selectedFilePathsBySessionRef.current.get(normalizedSessionKey) || [];
        const next = current.filter(path => path !== filePath);
        if (next.length > 0) {
            selectedFilePathsBySessionRef.current.set(normalizedSessionKey, next);
        } else {
            selectedFilePathsBySessionRef.current.delete(normalizedSessionKey);
        }
        setSelectedFilePaths(next);
    }, [bumpSelectedFilesRevision]);

    const setRoundState = useCallback((next: ActiveRound) => {
        const current = activeRoundRef.current;
        if (sameActiveRound(current, next)) {
            return current;
        }
        activeRoundRef.current = next;
        setActiveRound(prev => sameActiveRound(prev, next) ? prev : next);
        if (next.phase === 'idle') notifyForegroundIdle();
        return next;
    }, [notifyForegroundIdle]);

    const rememberInFlightRound = useCallback((round: ActiveRound) => {
        if (!round.requestId) return;
        inFlightRoundsByRequestRef.current.set(round.requestId, round);
        // Record this round before dropping the previous handoff. Idle waiters
        // must not see a gap between the two.
        quietHoldReleaseRef.current(round.sessionKey || '', round.requestId);
        setInFlightRoundVersion(version => version + 1);
    }, []);

    const forgetInFlightRound = useCallback((requestId: string) => {
        if (!requestId) return;
        if (inFlightRoundsByRequestRef.current.delete(requestId)) {
            setInFlightRoundVersion(version => version + 1);
            notifyForegroundIdle();
        }
    }, [notifyForegroundIdle]);

    /** Remember a backend round whose session is not the visible transcript. */
    const rememberOffscreenLiveRound = useCallback((requestId: string, sessionKey: string, displayText = '', goalStageCommand = '') => {
        const id = String(requestId || '').trim();
        const owner = normalizeRuntimeSessionKey(sessionKey || '');
        // The local assistant owns no task row, and an anonymous event names no
        // task the sidebar could mark.
        if (!id || !owner || owner === 'desktop-user') return;
        // A cleared session ignores residual events from its old run; the same
        // fence must keep a hidden continuation from resurrecting the row.
        const forgottenAt = forgottenEventSessionsRef.current.get(owner);
        if (forgottenAt && Date.now() - forgottenAt < FORGOTTEN_EVENT_SESSION_TTL_MS) return;
        const announced = displayText.trim();
        const stageCommand = goalStageCommand.trim();
        const existing = offscreenLiveRoundsByRequestRef.current.get(id);
        if (existing && existing.sessionKey === owner) {
            existing.lastSeenAt = Date.now();
            if (announced && !existing.displayText) existing.displayText = announced;
            if (stageCommand && !existing.goalStageCommand) existing.goalStageCommand = stageCommand;
            return;
        }
        // This wave owns the sidebar row. The previous handoff's hold would
        // otherwise keep the row running after this wave finishes.
        quietHoldReleaseRef.current(owner, id);
        offscreenLiveRoundsByRequestRef.current.set(id, emptyOffscreenLiveRound(owner, announced, stageCommand));
        setOffscreenLiveRoundVersion(version => version + 1);
    }, []);

    const noteOffscreenLiveRoundText = useCallback((requestId: string | undefined, pieces: readonly string[]): boolean => {
        const entry = offscreenLiveRoundsByRequestRef.current.get(String(requestId || '').trim());
        if (!entry) return false;
        entry.lastSeenAt = Date.now();
        if (pieces.length > 0) pushOffscreenLiveRoundText(entry, pieces);
        return true;
    }, []);

    const noteOffscreenLiveRoundTool = useCallback((requestId: string | undefined, text: string) => {
        const entry = offscreenLiveRoundsByRequestRef.current.get(String(requestId || '').trim());
        if (!entry || !text) return;
        entry.lastSeenAt = Date.now();
        pushOffscreenLiveRoundTool(entry, text);
    }, []);

    /** A hidden model round ended. The next piece replaces a short draft. */
    const markOffscreenLiveRoundBoundary = useCallback((requestId: string | undefined): boolean => {
        const id = String(requestId || '').trim();
        if (!id) return false;
        const entry = offscreenLiveRoundsByRequestRef.current.get(id);
        if (!entry) return false;
        entry.lastSeenAt = Date.now();
        entry.pendingRoundBoundary = true;
        // The backend reset its stream normalizer. A snapshot of the new round
        // must not be deduped against the previous round's text.
        entry.append = undefined;
        return true;
    }, []);

    /** Keep a remembered offscreen round from expiring while it still streams. */
    const touchOffscreenLiveRound = useCallback((requestId: string | undefined) => {
        const id = String(requestId || '').trim();
        if (!id) return;
        const existing = offscreenLiveRoundsByRequestRef.current.get(id);
        if (existing) existing.lastSeenAt = Date.now();
    }, []);

    const forgetOffscreenLiveRound = useCallback((requestId: string | undefined): boolean => {
        const id = String(requestId || '').trim();
        if (!id) return false;
        if (!offscreenLiveRoundsByRequestRef.current.delete(id)) return false;
        setOffscreenLiveRoundVersion(version => version + 1);
        notifyExpertIdleRef.current();
        return true;
    }, []);

    const forgetOffscreenLiveRoundsForSession = useCallback((sessionKey: string): boolean => {
        const normalized = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
        let changed = false;
        if (quietOffscreenHoldUntilRef.current.delete(normalized)) changed = true;
        for (const [requestId, round] of offscreenLiveRoundsByRequestRef.current) {
            if (normalizeRuntimeSessionKey(round.sessionKey) !== normalized) continue;
            offscreenLiveRoundsByRequestRef.current.delete(requestId);
            changed = true;
        }
        if (changed) {
            setOffscreenLiveRoundVersion(version => version + 1);
            notifyExpertIdleRef.current();
        }
        return changed;
    }, []);

    const releaseQuietOffscreenHold = useCallback((sessionKey: string | undefined) => {
        const owner = normalizeRuntimeSessionKey(sessionKey || '');
        if (!owner || !quietOffscreenHoldUntilRef.current.delete(owner)) return;
        setOffscreenLiveRoundVersion(version => version + 1);
        notifyExpertIdleRef.current();
    }, []);

    const holdQuietOffscreenSession = useCallback((sessionKey: string | undefined) => {
        const owner = normalizeRuntimeSessionKey(sessionKey || '');
        if (!owner || owner === 'desktop-user') return;
        const expiresAt = Date.now() + QUIET_CONTINUATION_HOLD_MS;
        quietOffscreenHoldUntilRef.current.set(owner, expiresAt);
        setOffscreenLiveRoundVersion(version => version + 1);
        const timer = window.setTimeout(() => {
            if (quietOffscreenHoldUntilRef.current.get(owner) !== expiresAt) return;
            quietOffscreenHoldUntilRef.current.delete(owner);
            setOffscreenLiveRoundVersion(version => version + 1);
            notifyExpertIdleRef.current();
        }, QUIET_CONTINUATION_HOLD_MS);
        quietContinuationHoldTimersRef.current.push(timer);
    }, []);

    const releaseQuietHeldRequests = useCallback((sessionKey: string | undefined, exceptRequestId?: string) => {
        const owner = normalizeRuntimeSessionKey(sessionKey || '');
        if (!owner) return;
        for (const heldId of Array.from(quietHeldRequestIdsRef.current)) {
            if (exceptRequestId && heldId === exceptRequestId) continue;
            const held = inFlightRoundsByRequestRef.current.get(heldId);
            if (!held) {
                quietHeldRequestIdsRef.current.delete(heldId);
                continue;
            }
            if (normalizeRuntimeSessionKey(held.sessionKey || 'desktop-user') !== owner) continue;
            quietHeldRequestIdsRef.current.delete(heldId);
            forgetInFlightRound(heldId);
        }
    }, [forgetInFlightRound]);

    quietHoldReleaseRef.current = (sessionKey, exceptRequestId) => {
        releaseQuietOffscreenHold(sessionKey);
        releaseQuietHeldRequests(sessionKey, exceptRequestId);
    };

    const replaceRuntimeRequestId = useCallback((oldRequestId: string, nextRequestId: string) => {
        if (!oldRequestId || !nextRequestId || oldRequestId === nextRequestId) return;
        const controller = responseTimeoutControllersByRequestRef.current.get(oldRequestId);
        if (controller) {
            responseTimeoutControllersByRequestRef.current.delete(oldRequestId);
            controller.stop();
        }
        const buffer = streamTokenBuffersByRequestRef.current.get(oldRequestId);
        if (buffer) {
            // The flush timer reads this object's request id when it fires.
            // A copy would leave that callback on the old key and keep the
            // timer handle set, so later pieces never arm another flush.
            buffer.requestId = nextRequestId;
            streamTokenBuffersByRequestRef.current.delete(oldRequestId);
            streamTokenBuffersByRequestRef.current.set(nextRequestId, buffer);
        }
        if (replaceRoundProseOnFirstTokenRef.current.delete(oldRequestId)) {
            replaceRoundProseOnFirstTokenRef.current.add(nextRequestId);
        }
        const pendingTaskForOldRequest = pendingTasksByRequestRef.current.get(oldRequestId);
        if (pendingTaskForOldRequest) {
            pendingTasksByRequestRef.current.delete(oldRequestId);
            pendingTasksByRequestRef.current.set(nextRequestId, { ...pendingTaskForOldRequest, requestId: nextRequestId });
            if (pendingTaskRef.current?.requestId === oldRequestId) {
                const nextTask = { ...pendingTaskForOldRequest, requestId: nextRequestId };
                pendingTaskRef.current = nextTask;
                setPendingTask(nextTask);
            }
            setPendingTaskVersion(version => version + 1);
        }
    }, []);

    const replaceInFlightRoundRequestId = useCallback((oldRequestId: string, nextRound: ActiveRound) => {
        if (oldRequestId && oldRequestId !== nextRound.requestId) {
            inFlightRoundsByRequestRef.current.delete(oldRequestId);
            replaceRuntimeRequestId(oldRequestId, nextRound.requestId);
        }
        rememberInFlightRound(nextRound);
    }, [rememberInFlightRound, replaceRuntimeRequestId]);

    const updateInFlightRound = useCallback((requestId: string, updater: (round: ActiveRound) => ActiveRound) => {
        if (!requestId) return null;
        const current = inFlightRoundsByRequestRef.current.get(requestId);
        if (!current) return null;
        const next = updater(current);
        inFlightRoundsByRequestRef.current.set(requestId, next);
        if (!sameActiveRound(current, next)) {
            setInFlightRoundVersion(version => version + 1);
        }
        return next;
    }, []);

    const clearPendingTaskForRequest = useCallback((requestId: string) => {
        if (!requestId) return;
        let removed = false;
        if (pendingTasksByRequestRef.current.delete(requestId)) {
            removed = true;
            setPendingTaskVersion(version => version + 1);
        }
        if (pendingTaskRef.current?.requestId === requestId) {
            const nextTask = Array.from(pendingTasksByRequestRef.current.values()).at(-1) || null;
            pendingTaskRef.current = nextTask;
            setPendingTask(nextTask);
        }
        if (removed) notifyForegroundIdle();
    }, [notifyForegroundIdle]);

    const findInFlightRoundBySession = useCallback((sessionKey: string) => {
        // Normalize both sides: an agent-view round keeps the module key as
        // written, while an event or transcript key is already normalized.
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
        for (const round of inFlightRoundsByRequestRef.current.values()) {
            if (round.phase === 'idle') continue;
            if (normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user') === normalizedSessionKey) return round;
        }
        return null;
    }, []);

    const findPendingTaskBySession = useCallback((sessionKey: string, fallbackSessionKey = 'desktop-user') => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || fallbackSessionKey || 'desktop-user');
        for (const task of pendingTasksByRequestRef.current.values()) {
            if (normalizeRuntimeSessionKey(task.sessionKey || fallbackSessionKey || 'desktop-user') === normalizedSessionKey) return task;
        }
        return null;
    }, []);

    const transitionRound = useCallback((updater: (current: ActiveRound) => ActiveRound) => {
        const next = updater(activeRoundRef.current);
        if (next === activeRoundRef.current || sameActiveRound(next, activeRoundRef.current)) {
            return activeRoundRef.current;
        }
        return setRoundState(next);
    }, [setRoundState]);

    const resetActiveRound = useCallback((generation?: number) => {
        const current = activeRoundRef.current;
        const next = generation === undefined
            ? (current.generation === 0 ? IDLE_ROUND : createIdleRound(current.generation))
            : (generation === 0 ? IDLE_ROUND : createIdleRound(generation));
        if (sameActiveRound(current, next)) {
            return current;
        }
        if (current.requestId && inFlightRoundsByRequestRef.current.delete(current.requestId)) {
            setInFlightRoundVersion(version => version + 1);
        }
        return setRoundState(next);
    }, [setRoundState]);

    const goalContinuationDisplayText = useCallback((event: AIAssistantStreamEvent) => {
        const explicitDisplayText = event.display_text?.trim();
        if (explicitDisplayText) return explicitDisplayText;
        return localizeText(uiLang, "Goal checklist\nContinuing the current step", "目标清单\n正在继续当前步骤", "目標清單\n正在繼續目前步驟");
    }, [uiLang]);

    const ensureRoundPlaceholder = useCallback((generation: number) => {
        const current = activeRoundRef.current;
        if (current.generation !== generation) {
            return null;
        }
        const assistantMessageId = current.assistantMessageId || nextId();
        if (current.phase !== 'streaming' || current.assistantMessageId !== assistantMessageId) {
            setRoundState({
                generation,
                phase: 'streaming',
                assistantMessageId,
                requestId: current.requestId,
                sessionKey: current.sessionKey,
                userText: current.userText,
            });
        }
        setMessages(prev => appendAssistantPlaceholder(prev, assistantMessageId, current.requestId, current.sessionKey));
        return assistantMessageId;
    }, [setRoundState]);

    const clearTransientProgress = useCallback((sessionKey?: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || activeRoundRef.current.sessionKey || activeProgressSessionKeyRef.current);
        progressTailBySessionRef.current.delete(normalizedSessionKey);
        progressMessagesBySessionRef.current.delete(normalizedSessionKey);
        if (activeProgressSessionKeyRef.current === normalizedSessionKey) {
            setProgressMessages([]);
        }
    }, []);

    const appendProgressForSession = useCallback((sessionKey: string, progressText: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey);
        if (progressTailBySessionRef.current.get(normalizedSessionKey) === progressText) {
            return;
        }
        progressTailBySessionRef.current.set(normalizedSessionKey, progressText);
        const nextMessages = appendProgressText(progressMessagesBySessionRef.current.get(normalizedSessionKey) || [], progressText);
        progressMessagesBySessionRef.current.set(normalizedSessionKey, nextMessages);
        if (activeProgressSessionKeyRef.current === normalizedSessionKey) {
            setProgressMessages(nextMessages);
        }
    }, []);

    const appendProgressToRoundReasoning = useCallback((round: ActiveRound | undefined, progressText: string) => {
        if (!round?.assistantMessageId || !isThinkingStatusProgress(progressText)) return;
        setMessages(prev => updateMessageById(prev, round.assistantMessageId, message => appendProgressToReasoning(message, progressText)));
    }, []);

    const appendCodingProgressToRound = useCallback((round: ActiveRound | undefined, progressText: string, eventSequence?: number) => {
        if (!round?.assistantMessageId || !isCodingAgentProgressContent(progressText)) return;
        setMessages(prev => updateMessageById(prev, round.assistantMessageId, message => {
            if (message.role !== 'assistant') return message;
            const timeline = message.codingTimeline || [];
            const last = timeline[timeline.length - 1];
            // Ignore a duplicated progress delivery without collapsing distinct
            // tool calls that happen to share the same display label.
            const preferredSequence = normalizeCodingTimelineSequence(eventSequence);
            if (!preferredSequence && last?.kind === 'progress' && last.content === progressText) return message;
            const openingReasoning = timeline.length === 0 && message.pendingCodingThoughts?.length
                ? message.pendingCodingThoughts
                : timeline.length === 0 && message.reasoning?.trim() && !codingThoughtTextIsBlank(message.reasoning)
                    ? [{
                    id: nextId(),
                    sequence: nextCodingTimelineSequence(timeline, message.reasoningStartSequence),
                    kind: 'thinking' as const,
                    content: message.reasoning,
                    timestamp: message.timestamp,
                    startedAt: message.timestamp,
                }]
                : timeline;
            const toolProgress = parseCodingAgentProgress(progressText);
            // Audit rollups and leaked reasoning-lane notes already have a home
            // (sidebar / thinking panel). Inserting them here left empty feed
            // slots and □-filled truncated dumps between real thoughts.
            if (toolProgress && isCodingAgentChatHiddenEvent(toolProgress)) {
                if (timeline.length > 0 || openingReasoning === timeline || openingReasoning.length === 0) return message;
                return {
                    ...message,
                    pendingCodingThoughts: undefined,
                    reasoningStartSequence: undefined,
                    codingTimeline: openingReasoning,
                };
            }
            if (preferredSequence && codingTimelineSequenceIsTaken(openingReasoning, preferredSequence)) return message;
            const sequence = nextCodingTimelineSequence(openingReasoning, eventSequence);
            const completedAt = Date.now();
            if (toolProgress?.event === 'tool_finished') {
                const replacedTimeline = replaceMatchingCodingToolStart(openingReasoning, progressText, sequence, completedAt);
                if (replacedTimeline) {
                    return {
                        ...message,
                        pendingCodingThoughts: undefined,
                        reasoningStartSequence: undefined,
                        codingTimeline: replacedTimeline,
                    };
                }
            }
            if (toolProgress?.event === 'tool_started') {
                const replacedTimeline = replaceLateCodingToolStart(openingReasoning, progressText, sequence, completedAt);
                if (replacedTimeline) {
                    return {
                        ...message,
                        pendingCodingThoughts: undefined,
                        reasoningStartSequence: undefined,
                        codingTimeline: replacedTimeline,
                    };
                }
            }
            if (toolProgress?.event === 'tool_progress') {
                const replacedTimeline = mergeCodingToolProgress(openingReasoning, progressText, sequence, completedAt);
                if (replacedTimeline) {
                    return {
                        ...message,
                        pendingCodingThoughts: undefined,
                        reasoningStartSequence: undefined,
                        codingTimeline: replacedTimeline,
                    };
                }
                // No open row owns this catch-up. Drop the event, but still
                // publish a thought that was waiting for the first timeline row.
                if (timeline.length > 0 || openingReasoning === timeline || openingReasoning.length === 0) return message;
                return {
                    ...message,
                    pendingCodingThoughts: undefined,
                    reasoningStartSequence: undefined,
                    codingTimeline: openingReasoning,
                };
            }
            return {
                ...message,
                pendingCodingThoughts: undefined,
                reasoningStartSequence: undefined,
                codingTimeline: insertCodingTimelineItem(openingReasoning, {
                    id: nextId(),
                    sequence,
                    kind: 'progress',
                    content: progressText,
                    timestamp: completedAt,
                    startedAt: completedAt,
                }),
            };
        }));
    }, []);

    const finalizeRound = useCallback((generation: number) => {
        if (activeRoundRef.current.generation !== generation) return;
        clearTransientProgress();
        resetActiveRound();
    }, [clearTransientProgress, resetActiveRound]);

    const startResponseTimeout = useCallback((round: { generation: number; assistantMessageId: string; requestId: string; source: string; sessionKey?: string }) => {
        stopResponseTimeout(round.requestId);
        const activityTimeoutSec = Math.max(
            responseActivityTimeoutSec,
            workbenchResponseTimeoutFloorForSession(round.sessionKey),
        );
        const activityTimeoutMs = activityTimeoutSec * 1000;
        let activityTimer: ReturnType<typeof setTimeout> | null = null;

        const stopController = () => {
            if (activityTimer) {
                clearTimeout(activityTimer);
                activityTimer = null;
            }
        };

        const fireActivityTimeout = () => {
            activityTimer = null;
            if (responseTimeoutControllersByRequestRef.current.get(round.requestId) !== controller) return;
            const currentRound = activeRoundRef.current.requestId === round.requestId
                ? activeRoundRef.current
                : inFlightRoundsByRequestRef.current.get(round.requestId);
            if (!currentRound || currentRound.generation !== round.generation) return;
            if (currentRound.phase === 'idle') return;
            if (currentRound.phase === 'streaming') return;
            const activeRequestId = currentRound.requestId || round.requestId;
            if (pendingTasksByRequestRef.current.has(activeRequestId)) return;
            // The window lapsed without a single matching event — but silence
            // here means "nothing reached this panel", not "the turn died".
            // A starved renderer or a wedged event bridge drops every token,
            // progress, and heartbeat while the backend keeps iterating (the
            // 2026-12-21 report: a two-hour coding loop under the error
            // bubble). Ask the backend whether the loop is still live and
            // only a confirmed-dead turn (or an unavailable probe) kills.
            void probeBackendTurnActive(currentRound.sessionKey || round.sessionKey).then(active => {
                if (responseTimeoutControllersByRequestRef.current.get(round.requestId) !== controller) return;
                // The probe is async: events may have arrived, or the round
                // may have settled, while it was in flight. Re-read the round
                // and apply the same guards the synchronous fire applied.
                const nowRound = activeRoundRef.current.requestId === round.requestId
                    ? activeRoundRef.current
                    : inFlightRoundsByRequestRef.current.get(round.requestId);
                if (!nowRound || nowRound.generation !== round.generation) return;
                if (nowRound.phase === 'idle' || nowRound.phase === 'streaming') return;
                const activeRequestId = nowRound.requestId || round.requestId;
                if (pendingTasksByRequestRef.current.has(activeRequestId)) return;
                if (active === true) {
                    logAIPanelDiagnostic({
                        ev: "watchdog-live-rearm",
                        request_id: activeRequestId,
                        session_key: nowRound.sessionKey || round.sessionKey || '',
                        timeout_sec: activityTimeoutSec,
                    });
                    controller.reset();
                    return;
                }
                responseTimeoutControllersByRequestRef.current.delete(round.requestId);
                setMessages(prev => replaceRoundWithError(prev, round.assistantMessageId, activeRequestId,
                    `请求超时（${activityTimeoutSec}秒无响应），请重试。`, true));
                clearTransientProgress(nowRound.sessionKey || 'desktop-user');
                if (activeRoundRef.current.requestId === activeRequestId) resetActiveRound(round.generation);
                else forgetInFlightRound(activeRequestId);
            });
        };

        const resetController = () => {
            if (responseTimeoutControllersByRequestRef.current.get(round.requestId) !== controller) return;
            stopController();
            activityTimer = setTimeout(fireActivityTimeout, activityTimeoutMs);
        };

        const controller: ResponseTimeoutController = {
            generation: round.generation,
            requestId: round.requestId,
            assistantMessageId: round.assistantMessageId,
            reset: resetController,
            stop: stopController,
        };
        responseTimeoutControllersByRequestRef.current.set(round.requestId, controller);
        controller.reset();
        return controller;
    }, [clearTransientProgress, forgetInFlightRound, resetActiveRound, responseActivityTimeoutSec, stopResponseTimeout]);

    const replayOffscreenLiveRound = useCallback((requestId: string, assistantMessageId: string) => {
        const entry = offscreenLiveRoundsByRequestRef.current.get(requestId);
        if (!entry) return;
        const parts = entry.parts.slice(entry.start);
        const append = entry.append;
        if (!assistantMessageId || parts.length === 0) {
            forgetOffscreenLiveRound(requestId);
            return;
        }
        let placed = false;
        setMessages(prev => updateMessageById(prev, assistantMessageId, message => {
            // A round that already shows text owns those tokens. Appending the
            // hidden buffer again would paint the same answer twice.
            if (message.content || message.reasoning || message.toolCalls?.length) {
                placed = true;
                return message;
            }
            placed = true;
            if (append) streamAppendStatesByMessageRef.current.set(assistantMessageId, append);
            if (entry.pendingRoundBoundary) replaceRoundProseOnFirstTokenRef.current.add(requestId);
            return replayOffscreenRoundOntoMessage(message, parts);
        }));
        // The row is not in the transcript yet. Keep the buffer for the adopt
        // that creates it, instead of dropping the prose here.
        if (placed) forgetOffscreenLiveRound(requestId);
    }, [forgetOffscreenLiveRound, setMessages]);

    const startEventDrivenForegroundRound = useCallback((event: AIAssistantStreamEvent, startOptions?: { silent?: boolean }) => {
        const requestId = event.request_id?.trim();
        if (!requestId) return null;
        if (activeRoundRef.current.requestId === requestId || inFlightRoundsByRequestRef.current.has(requestId)) {
            // The visible transcript owns this round now. Flush anything that
            // arrived while it was still hidden, then drop the buffer.
            const owner = activeRoundRef.current.requestId === requestId
                ? activeRoundRef.current
                : inFlightRoundsByRequestRef.current.get(requestId);
            replayOffscreenLiveRound(requestId, owner?.assistantMessageId || '');
            return null;
        }
        const explicitSession = String(event.session_key || '').trim();
        const activeKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user');
        // An event that names no session belongs to the local transcript only.
        // Stamping it with the tab in front made that tab continue another task.
        if (!explicitSession && activeKey !== 'desktop-user') return null;
        const sessionKey = normalizeRuntimeSessionKey(explicitSession || 'desktop-user');
        // ACP Mode B (programming agent): accept rounds even if another tab is
        // active so request_id-matched tokens still stream into the chat. A
        // background round is the opposite: it belongs to a task whose tab is
        // intentionally not open, so it must stay offscreen until adopted.
        const isDetachedBackendRound = !event.background && (
            requestId.startsWith('acp-')
            || requestId.startsWith('horizon-')
            || requestId.startsWith('mcp-')
        );
        if (!isDetachedBackendRound && !isMatchingSessionEvent({ ...event, session_key: sessionKey }, activeSessionKeyForEvents())) {
            // Goal and session-round continuations keep running in the backend
            // while the user looks at another task. Their tokens stay out of the
            // visible transcript, but the task is genuinely busy: publish the
            // identity so the sidebar stops showing the stale pause snapshot.
            rememberOffscreenLiveRound(
                requestId,
                sessionKey,
                event.display_text?.trim() || '',
                requestId.startsWith('goal-cont-') ? goalStageCommandFromRound(event.text || '', event.display_text || '') : '',
            );
            return null;
        }
        forgottenEventSessionsRef.current.delete(sessionKey);
        const generation = activeRoundRef.current.generation + 1;
        const assistantMessageId = nextId();
        const displayText = goalContinuationDisplayText(event);
        const nextRound = {
            generation,
            phase: 'requesting',
            assistantMessageId,
            requestId,
            sessionKey,
            userText: displayText,
        } as ActiveRound;

        const sessionRound = requestId.startsWith('session-round-');
        // The previous round's trail is still this task. Wiping it makes the
        // handoff look like the work stopped.
        if (!sessionRound) clearTransientProgress(sessionKey);
        rememberInFlightRound(nextRound);
        const buffered = offscreenLiveRoundsByRequestRef.current.get(requestId);
        const bufferedParts = buffered ? buffered.parts.slice(buffered.start) : [];
        const bufferedAppend = buffered?.append;
        const bufferedBoundary = !!buffered?.pendingRoundBoundary;
        const bufferedStageCommand = buffered?.goalStageCommand || '';
        forgetOffscreenLiveRound(requestId);
        setRoundState(nextRound);
        // Install dedup state before the panel hears about the row. A snapshot
        // that arrives in that notification must still see the hidden prose.
        if (bufferedAppend) streamAppendStatesByMessageRef.current.set(assistantMessageId, bufferedAppend);
        // The new round's first token has not arrived yet. Keep the previous
        // draft visible, and let that token apply the same replacement.
        if (bufferedBoundary) replaceRoundProseOnFirstTokenRef.current.add(requestId);
        const goalRound = requestId.startsWith('goal-cont-');
        // A later adopt has no prompt. Keep the command taken from the start event.
        const stageCommand = !goalRound
            ? ''
            : (event.text || '').trim()
                ? goalStageCommandFromRound(event.text || '', displayText)
                : (bufferedStageCommand || goalStageCommandFromRound('', displayText));
        // One write. A first pass that inserts an empty bubble notifies the
        // panel before the hidden prose is attached.
        const assistantSeed: ChatMessage = bufferedParts.length > 0
            ? replayOffscreenRoundOntoMessage({
                id: assistantMessageId,
                role: 'assistant',
                content: '',
                requestId,
                sessionKey,
                timestamp: Date.now(),
            }, bufferedParts)
            : {
                id: assistantMessageId,
                role: 'assistant',
                content: '',
                requestId,
                sessionKey,
                timestamp: Date.now(),
            };
        if (stageCommand) assistantSeed.goalStageCommand = stageCommand;
        setMessages(prev => {
            // An adopted offscreen round already passed its start event. It has
            // no display row to add now; only the placeholder its tokens need.
            // A session-round is the same task continuing. It does not insert
            // a user line the person did not send.
            if (startOptions?.silent || sessionRound) return [...prev, assistantSeed];
            const base = goalRound
                ? upsertGoalChecklistMessage(prev, sessionKey, displayText)
                : [...prev, {
                    id: nextId(),
                    role: 'user' as const,
                    content: displayText,
                    sessionKey,
                    hostInitiated: true,
                    timestamp: Date.now(),
                }];
            return [...base, assistantSeed];
        });
        startResponseTimeout({ generation, assistantMessageId, requestId, source: 'ai:event-round', sessionKey });
        return nextRound;
    }, [activeSessionKeyForEvents, clearTransientProgress, forgetOffscreenLiveRound, goalContinuationDisplayText, rememberInFlightRound, rememberOffscreenLiveRound, replayOffscreenLiveRound, setMessages, setRoundState, startResponseTimeout]);

    // A continuation that started while another tab was visible is not a round
    // yet, so its tokens and final response would be dropped after the user
    // opens that task. Adopt it the moment its session becomes the visible one.
    // Continuations stay silent (the user row is already in the transcript).
    // A backend-started turn such as desktop deploy kept its display text and
    // the prose/commands that arrived before the tab existed, and paints those
    // now. visibleSessionEpoch covers setActiveSessionKey, which is how the
    // desktop switches tabs; the hook option is not passed in production.
    // The version dependency also covers an event that is classified as
    // offscreen before the tab switch reaches this hook.
    useEffect(() => {
        const activeKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user');
        if (!activeKey || activeKey === 'desktop-user') return;
        const now = Date.now();
        for (const [requestId, entry] of Array.from(offscreenLiveRoundsByRequestRef.current.entries())) {
            // A stale entry is a round whose terminal event never arrived: it
            // would only paint a placeholder that has to time out later.
            if (now - entry.lastSeenAt > offscreenLiveRoundTtlMs) {
                forgetOffscreenLiveRound(requestId);
                continue;
            }
            if (normalizeRuntimeSessionKey(entry.sessionKey) !== activeKey) continue;
            const continuation = offscreenRoundIsContinuation(requestId);
            // start paints the buffered prose and drops the entry. A declined
            // start (session no longer matches) leaves the buffer in place.
            startEventDrivenForegroundRound(
                { request_id: requestId, session_key: entry.sessionKey, text: '', display_text: entry.displayText },
                { silent: continuation || !entry.displayText },
            );
        }
    }, [activeSessionKeyForEvents, forgetOffscreenLiveRound, offscreenLiveRoundTtlMs, offscreenLiveRoundVersion, startEventDrivenForegroundRound, visibleSessionEpoch]);

    const recoverGoalContinuationRound = useCallback((event: AIAssistantStreamEvent) => {
        const requestId = event.request_id?.trim() || '';
        if (!requestId.startsWith('goal-cont-')) return null;
        if (activeRoundRef.current.requestId === requestId) return activeRoundRef.current;
        const existingRound = inFlightRoundsByRequestRef.current.get(requestId);
        if (existingRound) return existingRound;
        // The hidden buffer already owns this round. Starting here would insert
        // a checklist row; the tab switch adopts it without that row.
        if (offscreenLiveRoundsByRequestRef.current.has(requestId)) return null;
        if (!isMatchingSessionEvent(event, activeSessionKeyForEvents())) return null;
        const sessionKey = normalizeRuntimeSessionKey(event.session_key || activeSessionKeyForEvents() || 'desktop-user');
        const forgottenAt = forgottenEventSessionsRef.current.get(sessionKey);
        if (forgottenAt && Date.now() - forgottenAt < FORGOTTEN_EVENT_SESSION_TTL_MS) return null;
        if (forgottenAt) forgottenEventSessionsRef.current.delete(sessionKey);
        return startEventDrivenForegroundRound({
            ...event,
            session_key: sessionKey,
            text: '',
            display_text: localizeText(uiLang, "Goal checklist\nContinuing the current step", "目标清单\n正在继续当前步骤", "目標清單\n正在繼續目前步驟"),
        });
    }, [activeSessionKeyForEvents, startEventDrivenForegroundRound, uiLang]);

    const resetResponseTimeoutForRound = useCallback((round: ActiveRound | null | undefined) => {
        if (!round?.requestId) return;
        const controller = responseTimeoutControllersByRequestRef.current.get(round.requestId);
        if (!controller) return;
        if (round.generation !== controller.generation) return;
        controller.reset();
    }, []);

    const resetResponseTimeoutForActiveRound = useCallback(() => {
        resetResponseTimeoutForRound(activeRoundRef.current);
    }, [resetResponseTimeoutForRound]);

    const streamAppendStateForMessage = useCallback((assistantMessageId: string): StreamAppendState => {
        let state = streamAppendStatesByMessageRef.current.get(assistantMessageId);
        if (!state) {
            state = { content: '', reasoning: '', contentSnapshotMode: false, reasoningSnapshotMode: false };
            streamAppendStatesByMessageRef.current.set(assistantMessageId, state);
        }
        return state;
    }, []);

    const resetStreamAppendStateForMessage = useCallback((assistantMessageId: string | null | undefined) => {
        if (assistantMessageId) streamAppendStatesByMessageRef.current.delete(assistantMessageId);
    }, []);

    const consumeRoundProseReplacement = useCallback((requestId: string) => {
        return !!requestId && replaceRoundProseOnFirstTokenRef.current.delete(requestId);
    }, []);

    // Snapshot inside the message updater, after prose clear and before the
    // content delta. state.content already includes the delta, and messagesRef
    // is still the previous render, so neither is this round's baseline.
    const rememberRoundContentBaseline = useCallback((assistantMessageId: string, messages: ChatMessage[], delta: string) => {
        if (!assistantMessageId || !delta || delta.startsWith('\x01') || isRejectedRoundContentToken(delta)) return;
        const state = streamAppendStatesByMessageRef.current.get(assistantMessageId);
        if (!state || state.contentBaseline !== undefined) return;
        const index = findLastIndex(messages, message => message.id === assistantMessageId);
        if (index < 0) return;
        state.contentBaseline = messages[index].content ?? "";
    }, []);

    const appendTokenToAssistantMessage = useCallback((assistantMessageId: string, text: string, eventSequence?: number, replaceRoundProse = false) => {
        if (!assistantMessageId || !text) return;
        const rejected = isRejectedRoundContentToken(text);
        // The updater can run twice on the same prev. Read the baseline once
        // so the second run does not see the reset and clear an earlier round.
        let rejectedBaseline: string | null | undefined;
        setMessages(prev => {
            const base = replaceRoundProse ? updateMessageById(prev, assistantMessageId, clearAssistantRoundProse) : prev;
            if (!rejected) {
                rememberRoundContentBaseline(assistantMessageId, base, text);
            } else if (rejectedBaseline === undefined) {
                const state = streamAppendStatesByMessageRef.current.get(assistantMessageId);
                rejectedBaseline = state?.contentBaseline === undefined ? null : state.contentBaseline;
                if (state) {
                    state.content = "";
                    state.contentSnapshotMode = false;
                    state.contentBaseline = undefined;
                    state.contentRole = createRolePrefixStreamCursor("keep-body");
                }
            }
            const apply = (message: ChatMessage) => rejected
                ? rejectStreamedAssistantContent(message, rejectedBaseline ?? null)
                : appendTokenToMessage(message, text, eventSequence);
            return updateTailMessage(base, assistantMessageId, apply)
                ?? updateMessageById(base, assistantMessageId, apply);
        });
    }, [rememberRoundContentBaseline]);

    const clearStreamTokenFlushTimer = useCallback((buffer: StreamTokenBuffer | null | undefined) => {
        if (!buffer?.flushTimer) return;
        clearTimeout(buffer.flushTimer);
        buffer.flushTimer = null;
    }, []);

    const dropRejectedRoundContent = useCallback((requestId: string, assistantMessageId: string) => {
        const buffer = streamTokenBuffersByRequestRef.current.get(requestId);
        if (buffer) {
            clearStreamTokenFlushTimer(buffer);
            buffer.parts = [];
            buffer.sequences = [];
        }
        appendTokenToAssistantMessage(assistantMessageId, rejectedRoundContentToken);
    }, [appendTokenToAssistantMessage, clearStreamTokenFlushTimer]);

    const flushStreamTokenBuffer = useCallback((requestId?: string) => {
        const normalizedRequestId = typeof requestId === 'string' ? requestId.trim() : '';
        const buffer = streamTokenBuffersByRequestRef.current.get(normalizedRequestId || activeRoundRef.current.requestId);
        if (!buffer) return;
        clearStreamTokenFlushTimer(buffer);
        const parts = buffer.parts.splice(0, buffer.parts.length);
        const sequences = buffer.sequences.splice(0, buffer.sequences.length);
        if (parts.length === 0) return;
        const assistantMessageId = buffer.assistantMessageId;
        // Persist and unmount read the ref. A setState started while the
        // subscription effect is cleaning up does not commit, so the ref has
        // to carry the same pieces or the tail is saved as the painted prefix.
        const applyBuffered = (messages: ChatMessage[]): ChatMessage[] => (
            applyBufferedStreamParts(messages, assistantMessageId, parts, sequences)
        );
        if (parts.length === 1 && !parts[0].startsWith("\x01")) {
            // One tail concat, shared by the ref and the state write: applying
            // on the ref first and reusing `next` halves the O(len) string
            // copy this path used to pay twice per flush.
            const part = parts[0];
            const applyBuffered = (messages: ChatMessage[]): ChatMessage[] => {
                rememberRoundContentBaseline(assistantMessageId, messages, part);
                const apply = (message: ChatMessage) => appendTokenToMessage(message, part);
                return updateTailMessage(messages, assistantMessageId, apply)
                    ?? updateMessageById(messages, assistantMessageId, apply)
                    ?? messages;
            };
            const previous = latestMessagesRef.current;
            const next = applyBuffered(previous);
            latestMessagesRef.current = next;
            setMessages(prev => prev === previous ? next : applyBuffered(prev));
            noteAIScrollStreamFlush(part.length);
            return;
        }
        const previous = latestMessagesRef.current;
        const next = applyBuffered(previous);
        latestMessagesRef.current = next;
        setMessages(prev => prev === previous ? next : applyBuffered(prev));
        noteAIScrollStreamFlush(parts.reduce((sum, part) => sum + part.length, 0));
    }, [appendTokenToAssistantMessage, clearStreamTokenFlushTimer, rememberRoundContentBaseline]);

    // One coalesced payload is one transport sequence. Normalize each original
    // piece on its own. Joining those raw pieces before the message write strips
    // a role prefix and the text that follows it in the same burst.
    const normalizeStreamPieces = useCallback((assistantMessageId: string, pieces: string[]): { parts: string[]; rejected: boolean } => {
        const parts: string[] = [];
        let lane = '';
        for (const piece of pieces) {
            if (!piece) continue;
            if (isRejectedRoundContentToken(piece)) {
                return { parts: [], rejected: true };
            }
            const part = applyIncomingStreamDelta(streamAppendStateForMessage(assistantMessageId), piece);
            if (!part) continue;
            const reasoning = part.startsWith('\x01');
            const partLane = reasoning ? 'reasoning' : 'content';
            if (lane && lane !== partLane) continue;
            lane = partLane;
            parts.push(part);
        }
        return { parts, rejected: false };
    }, [streamAppendStateForMessage]);

    const commitNormalizedStreamParts = useCallback((
        round: ActiveRound,
        parts: string[],
        eventSequence: number | undefined,
        ensurePlaceholder: boolean,
    ) => {
        const assistantMessageId = round.assistantMessageId;
        if (!assistantMessageId || parts.length === 0) return;
        // A burst paints in this turn. Tokens already accepted for the request
        // are earlier in the transport. Flush them first, including a pending
        // reasoning piece: skipping that used to append the thought after the burst.
        flushStreamTokenBuffer(round.requestId);
        let buffer = streamTokenBuffersByRequestRef.current.get(round.requestId);
        if (!buffer || buffer.requestId !== round.requestId || buffer.assistantMessageId !== assistantMessageId) {
            clearStreamTokenFlushTimer(buffer);
            buffer = {
                requestId: round.requestId,
                assistantMessageId,
                parts: [],
                sequences: [],
                flushTimer: null,
                hasRenderedFirstToken: false,
            };
            streamTokenBuffersByRequestRef.current.set(round.requestId, buffer);
        }
        buffer.hasRenderedFirstToken = true;
        const replacePreviousRound = consumeRoundProseReplacement(round.requestId);
        const firstContent = parts.find(part => !part.startsWith('\x01'));
        setMessages(prev => {
            const withPlaceholder = ensurePlaceholder
                ? appendAssistantPlaceholder(prev, assistantMessageId, round.requestId, round.sessionKey)
                : prev;
            const located = findLastIndex(withPlaceholder, message => message.id === assistantMessageId);
            if (
                located >= 0
                && parts[0].startsWith('\x01')
                && messageOwnsCodingSequence(withPlaceholder[located], eventSequence)
            ) {
                return prev;
            }
            const base = replacePreviousRound
                ? updateMessageById(withPlaceholder, assistantMessageId, clearAssistantRoundProse)
                : withPlaceholder;
            if (firstContent) rememberRoundContentBaseline(assistantMessageId, base, firstContent);
            return applyStreamPartsToMessages(base, assistantMessageId, parts, eventSequence);
        });
    }, [clearStreamTokenFlushTimer, consumeRoundProseReplacement, flushStreamTokenBuffer, rememberRoundContentBaseline]);

    const appendTokenToDetachedRound = useCallback((round: ActiveRound, text: string, eventSequence?: number, pieces?: string[]) => {
        const incoming = pieces && pieces.length > 0 ? pieces : (text ? [text] : []);
        if (!round.requestId || !round.assistantMessageId || incoming.length === 0) return;
        const normalized = normalizeStreamPieces(round.assistantMessageId, incoming);
        if (normalized.rejected) {
            dropRejectedRoundContent(round.requestId, round.assistantMessageId);
            return;
        }
        const parts = normalized.parts;
        if (parts.length === 0) return;
        updateInFlightRound(round.requestId, current => ({ ...current, phase: 'streaming' }));
        if (parts.length === 1) {
            const normalizedText = parts[0];
            // Buffered pieces were normalized against the text this write will
            // append to. Paint them first. A later detached token, reasoning
            // included, otherwise lands in front of them.
            flushStreamTokenBuffer(round.requestId);
            const replacePreviousRound = consumeRoundProseReplacement(round.requestId);
            setMessages(prev => {
                const withPlaceholder = appendAssistantPlaceholder(prev, round.assistantMessageId || '', round.requestId, round.sessionKey);
                const base = replacePreviousRound ? updateMessageById(withPlaceholder, round.assistantMessageId, clearAssistantRoundProse) : withPlaceholder;
                if (round.assistantMessageId) rememberRoundContentBaseline(round.assistantMessageId, base, normalizedText);
                return appendTokenToRound(
                    base,
                    round.assistantMessageId,
                    normalizedText,
                    eventSequence,
                );
            });
            return;
        }
        commitNormalizedStreamParts(round, parts, eventSequence, true);
    }, [commitNormalizedStreamParts, consumeRoundProseReplacement, dropRejectedRoundContent, flushStreamTokenBuffer, normalizeStreamPieces, rememberRoundContentBaseline, updateInFlightRound]);

    const resetStreamTokenBuffer = useCallback((requestId?: string) => {
        const normalizedRequestId = typeof requestId === 'string' ? requestId.trim() : '';
        const key = normalizedRequestId || activeRoundRef.current.requestId;
        if (!key) return;
        // Pieces in the 80ms buffer already arrived. Reset is how a failed or
        // abandoned send drops that buffer, so publish them before the delete.
        // Callers that flushed before choosing final text see an empty buffer.
        flushStreamTokenBuffer(key);
        noteAIScrollStreamRoundEnd("reset-buffer");
        const buffer = streamTokenBuffersByRequestRef.current.get(key);
        clearStreamTokenFlushTimer(buffer);
        const round = activeRoundRef.current.requestId === key
            ? activeRoundRef.current
            : inFlightRoundsByRequestRef.current.get(key);
        resetStreamAppendStateForMessage(buffer?.assistantMessageId || round?.assistantMessageId);
        replaceRoundProseOnFirstTokenRef.current.delete(key);
        streamTokenBuffersByRequestRef.current.delete(key);
    }, [clearStreamTokenFlushTimer, flushStreamTokenBuffer, resetStreamAppendStateForMessage]);

    const resetAllStreamTokenBuffers = useCallback(() => {
        // The stream subscription effect cleans this up when the active
        // session changes, and again on unmount. Dropping the map without
        // publishing leaves the bubble on the last painted prefix.
        const requestIds = Array.from(streamTokenBuffersByRequestRef.current.keys());
        for (const requestId of requestIds) {
            flushStreamTokenBuffer(requestId);
        }
        for (const buffer of streamTokenBuffersByRequestRef.current.values()) {
            clearStreamTokenFlushTimer(buffer);
        }
        streamTokenBuffersByRequestRef.current.clear();
        streamAppendStatesByMessageRef.current.clear();
        replaceRoundProseOnFirstTokenRef.current.clear();
    }, [clearStreamTokenFlushTimer, flushStreamTokenBuffer]);

    const forgetInFlightRoundsForSession = useCallback((sessionKey: string) => {
        const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey || 'desktop-user');
		bumpSessionResetEpoch(normalizedSessionKey);
        forgottenEventSessionsRef.current.set(normalizedSessionKey, Date.now());
        const displayedGuidePrefix = `${normalizedSessionKey}\u0000`;
        for (const launchKey of displayedGuideLaunchIdsRef.current) {
            if (launchKey.startsWith(displayedGuidePrefix)) {
                displayedGuideLaunchIdsRef.current.delete(launchKey);
            }
        }
        let changed = false;
        for (const [requestId, round] of inFlightRoundsByRequestRef.current) {
            if (normalizeRuntimeSessionKey(round.sessionKey || 'desktop-user') === normalizedSessionKey) {
                stopResponseTimeout(requestId);
                resetStreamTokenBuffer(requestId);
                inFlightRoundsByRequestRef.current.delete(requestId);
                changed = true;
            }
        }
        for (const [requestId, task] of pendingTasksByRequestRef.current) {
            if (normalizeRuntimeSessionKey(task.sessionKey || 'desktop-user') === normalizedSessionKey) {
                stopResponseTimeout(requestId);
                resetStreamTokenBuffer(requestId);
                pendingTasksByRequestRef.current.delete(requestId);
                changed = true;
            }
        }
        // A hidden continuation of this session is stale too: the reset drops
        // its work, so it must stop marking the task as running.
        if (forgetOffscreenLiveRoundsForSession(normalizedSessionKey)) changed = true;
        if (normalizeRuntimeSessionKey(pendingTaskRef.current?.sessionKey || 'desktop-user') === normalizedSessionKey) {
            const nextTask = Array.from(pendingTasksByRequestRef.current.values()).at(-1) || null;
            pendingTaskRef.current = nextTask;
            setPendingTask(nextTask);
        }
        clearTransientProgress(normalizedSessionKey);
        bumpSelectedFilesRevision(normalizedSessionKey);
        selectedFilePathsBySessionRef.current.delete(normalizedSessionKey);
        if (activeSelectedFilesSessionKeyRef.current === normalizedSessionKey) {
            setSelectedFilePaths([]);
        }
        agentViewsBySessionRef.current.delete(normalizedSessionKey);
        agentViewLifecycleSeqBySessionRef.current.delete(normalizedSessionKey);
        if (activeAgentViewSessionKeyRef.current === normalizedSessionKey) {
            setAgentView(null);
        }
        if (changed) {
            setInFlightRoundVersion(version => version + 1);
            setPendingTaskVersion(version => version + 1);
            notifyForegroundIdle();
        }
        const currentRound = activeRoundRef.current;
        if (normalizeRuntimeSessionKey(currentRound.sessionKey || 'desktop-user') === normalizedSessionKey && currentRound.phase !== 'idle') {
            stopResponseTimeout(currentRound.requestId);
            resetStreamTokenBuffer(currentRound.requestId);
            resetActiveRound(currentRound.generation + 1);
        }
    }, [bumpSelectedFilesRevision, bumpSessionResetEpoch, clearTransientProgress, forgetOffscreenLiveRoundsForSession, notifyForegroundIdle, resetActiveRound, resetStreamTokenBuffer, stopResponseTimeout]);

    const queueStreamToken = useCallback((round: ActiveRound, text: string, eventSequence?: number, pieces?: string[]) => {
        const incoming = pieces && pieces.length > 0 ? pieces : (text ? [text] : []);
        if (!round.assistantMessageId || incoming.length === 0) return;
        for (const piece of incoming) {
            if (piece) noteAIScrollStreamToken(piece.length);
        }
        const normalized = normalizeStreamPieces(round.assistantMessageId, incoming);
        if (normalized.rejected) {
            dropRejectedRoundContent(round.requestId, round.assistantMessageId);
            return;
        }
        const parts = normalized.parts;
        if (parts.length === 0) return;
        if (parts.length > 1) {
            commitNormalizedStreamParts(round, parts, eventSequence, false);
            return;
        }
        const normalizedText = parts[0];
        const reasoning = normalizedText.startsWith('\x01');

        let buffer = streamTokenBuffersByRequestRef.current.get(round.requestId);
        if (!buffer || buffer.requestId !== round.requestId || buffer.assistantMessageId !== round.assistantMessageId) {
            clearStreamTokenFlushTimer(buffer);
            buffer = {
                requestId: round.requestId,
                assistantMessageId: round.assistantMessageId,
                parts: [],
                sequences: [],
                flushTimer: null,
                hasRenderedFirstToken: false,
            };
            streamTokenBuffersByRequestRef.current.set(round.requestId, buffer);
        }

        // The first token still paints now so the thinking row appears.
        // Later tokens, including reasoning, share the 80ms prose flush.
        // An open coding thought is on screen: one setState per token rebuilds
        // that timeline and reads layout, so a click cannot run until the burst ends.
        if (!buffer.hasRenderedFirstToken) {
            buffer.hasRenderedFirstToken = true;
            appendTokenToAssistantMessage(
                round.assistantMessageId,
                normalizedText,
                reasoning ? eventSequence : undefined,
                consumeRoundProseReplacement(round.requestId),
            );
            return;
        }
        if (buffer.parts.length > 0 && buffer.parts[0].startsWith('\x01') !== reasoning) {
            flushStreamTokenBuffer(round.requestId);
        }
        buffer.parts.push(normalizedText);
        buffer.sequences.push(reasoning ? eventSequence : undefined);
        if (!buffer.flushTimer) {
            const streamState = streamAppendStatesByMessageRef.current.get(buffer.assistantMessageId);
            const tailChars = Math.max(
                streamState?.contentLane ? streamState.contentLane.folded.length + streamState.contentLane.pendingLen : 0,
                streamState?.reasoningLane ? streamState.reasoningLane.folded.length + streamState.reasoningLane.pendingLen : 0,
            );
            const hidden = typeof document !== 'undefined' && document.visibilityState === 'hidden';
            buffer.flushTimer = setTimeout(() => flushStreamTokenBuffer(buffer.requestId), streamTokenFlushDelay(tailChars, hidden));
        }
    }, [appendTokenToAssistantMessage, clearStreamTokenFlushTimer, commitNormalizedStreamParts, consumeRoundProseReplacement, dropRejectedRoundContent, flushStreamTokenBuffer, normalizeStreamPieces]);

    const persistTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const latestPromptsRef = useRef(promptHistory);
    const lastPersistedPayloadRef = useRef<string | null>(null);
    const lastPersistedPromptsPayloadRef = useRef<string | null>(null);
    const persistOnUnmountRef = useRef(true);
    const contextBoundaryMessageIDRef = useRef<string | null>(loadPersistedContextBoundaryMessageID());
    const uiStateLoadedRef = useRef(false);
    const persistQueueRef = useRef<Promise<boolean>>(Promise.resolve(true));
    const sideStreamCoalescersRef = useRef<Set<{ dispose: () => void }>>(new Set());

    const persistUIState = useCallback((
        nextMessages: ChatMessage[],
        nextHistory: PromptHistoryEntry[],
        nextBoundary: string | null,
        preparedMessages?: ChatMessage[],
    ): Promise<boolean> => {
        const messagesToSave = preparedMessages ?? preparePersistedMessages(nextMessages);
        const historyToSave = normalizePromptHistory(nextHistory);
        const promptAttachments = historyToSave.map(entry => entry.attachments);
        const payload = {
            messages: messagesToSave,
            prompts: historyToSave.map(entry => entry.text),
            ...(promptAttachments.some(row => row.length > 0) ? { prompt_attachments: promptAttachments } : {}),
            context_boundary_message_id: nextBoundary || '',
        };
        const save = () => SaveAIAssistantUIState(payload).then(() => true).catch((err) => {
            console.error('Failed to save AI assistant UI state:', err);
            return false;
        });
        const queued = persistQueueRef.current.then(save, save);
        persistQueueRef.current = queued;
        return queued;
    }, []);

    const lastCheckedMessagesRef = useRef<ChatMessage[] | null>(null);

    useEffect(() => () => {
        for (const coalescer of sideStreamCoalescersRef.current) coalescer.dispose();
        sideStreamCoalescersRef.current.clear();
    }, []);

    useEffect(() => {
        let cancelled = false;
        void LoadAIAssistantUIState().then((state) => {
            if (cancelled) return;
            const loadedMessages = backendStateMessages(state);
            const loadedHistory = backendStatePromptHistory(state);
            const loadedBoundary = backendStateBoundary(state);
            const legacyMessages = latestMessagesRef.current;
            const legacyHistory = latestPromptsRef.current;
            const legacyBoundary = contextBoundaryMessageIDRef.current;
            const hasBackendState = loadedMessages.length > 0 || loadedHistory.length > 0 || !!loadedBoundary;
            const hasLegacyState = legacyMessages.length > 0 || legacyHistory.length > 0 || !!legacyBoundary;
            if (hasBackendState) {
                const mergedMessages = loadedMessages.length > 0 ? loadedMessages : legacyMessages;
                const mergedHistory = loadedHistory.length > 0 ? loadedHistory : legacyHistory;
                const mergedBoundary = loadedBoundary || legacyBoundary;
                latestMessagesRef.current = mergedMessages;
                latestPromptsRef.current = mergedHistory;
                contextBoundaryMessageIDRef.current = mergedBoundary;
                lastCheckedMessagesRef.current = mergedMessages;
                lastPersistedPayloadRef.current = serializePersistedMessages(mergedMessages);
                lastPersistedPromptsPayloadRef.current = JSON.stringify(mergedHistory);
                setMessages(mergedMessages);
                setPromptHistory(mergedHistory);
                if (hasLegacyState && (loadedMessages.length === 0 || loadedHistory.length === 0 || !loadedBoundary)) {
                    void persistUIState(mergedMessages, mergedHistory, mergedBoundary)
                        .then((saved) => { if (saved) legacyClearAIAssistantUIState(); });
                } else {
                    legacyClearAIAssistantUIState();
                }
            } else if (hasLegacyState) {
                void persistUIState(legacyMessages, legacyHistory, contextBoundaryMessageIDRef.current)
                    .then((saved) => { if (saved) legacyClearAIAssistantUIState(); });
            }
            uiStateLoadedRef.current = true;
        }).catch((err) => {
            console.error('Failed to load AI assistant UI state:', err);
            uiStateLoadedRef.current = true;
        });
        return () => {
            cancelled = true;
        };
    }, [persistUIState]);

    useEffect(() => {
        latestMessagesRef.current = messagesStore.get();
        return messagesStore.subscribe(() => {
            latestMessagesRef.current = messagesStore.get();
            if (!uiStateLoadedRef.current) return;
            // Streaming replaces the tail every 80ms. Stringifying the transcript
            // here only to see that it changed copies the whole thought on the
            // same turn as the paint. The quiet-period save below is the one copy.
            if (persistTimerRef.current) clearTimeout(persistTimerRef.current);
            persistTimerRef.current = setTimeout(() => {
                persistTimerRef.current = null;
                const currentMessages = latestMessagesRef.current;
                if (currentMessages === lastCheckedMessagesRef.current) return;
                const prepared = preparePersistedMessages(currentMessages);
                const payload = prepared.length === 0 ? null : JSON.stringify(prepared);
                if (payload === lastPersistedPayloadRef.current) {
                    lastCheckedMessagesRef.current = currentMessages;
                    return;
                }
                const promptPayload = JSON.stringify(latestPromptsRef.current);
                void persistUIState(currentMessages, latestPromptsRef.current, contextBoundaryMessageIDRef.current, prepared)
                    .then((saved) => {
                        if (!saved) return;
                        lastCheckedMessagesRef.current = currentMessages;
                        lastPersistedPayloadRef.current = payload;
                        lastPersistedPromptsPayloadRef.current = promptPayload;
                    });
            }, 300);
        });
    }, [messagesStore, persistUIState]);
    useEffect(() => {
        latestPromptsRef.current = promptHistory;
        if (!uiStateLoadedRef.current) return;
        const nextPayload = JSON.stringify(promptHistory);
        if (nextPayload === lastPersistedPromptsPayloadRef.current) {
            return;
        }
        const currentMessages = latestMessagesRef.current;
        const preparedMessages = preparePersistedMessages(currentMessages);
        const messagePayload = preparedMessages.length === 0 ? null : JSON.stringify(preparedMessages);
        void persistUIState(currentMessages, promptHistory, contextBoundaryMessageIDRef.current, preparedMessages)
            .then((saved) => {
                if (!saved) return;
                lastCheckedMessagesRef.current = currentMessages;
                lastPersistedPayloadRef.current = messagePayload;
                lastPersistedPromptsPayloadRef.current = nextPayload;
            });
    }, [promptHistory, persistUIState]);
    useEffect(() => {
        lastPersistedPayloadRef.current = serializePersistedMessages(latestMessagesRef.current);
        lastPersistedPromptsPayloadRef.current = JSON.stringify(latestPromptsRef.current);
        return () => {
            if (persistTimerRef.current) {
                clearTimeout(persistTimerRef.current);
                persistTimerRef.current = null;
            }
            if (!persistOnUnmountRef.current) {
                return;
            }
            const payload = serializePersistedMessages(latestMessagesRef.current);
            const promptPayload = JSON.stringify(latestPromptsRef.current);
            if (payload !== lastPersistedPayloadRef.current || promptPayload !== lastPersistedPromptsPayloadRef.current) {
                void persistUIState(latestMessagesRef.current, latestPromptsRef.current, contextBoundaryMessageIDRef.current)
                    .then((saved) => {
                        if (!saved) return;
                        lastPersistedPayloadRef.current = payload;
                        lastPersistedPromptsPayloadRef.current = promptPayload;
                    });
            }
        };
    }, [persistUIState]);

    useEffect(() => {
        const handler = (event: Event) => {
            const sessionKey = String((event as CustomEvent)?.detail?.sessionKey || '').trim();
            if (!sessionKey) return;
            console.info('[useAIAssistant] forget in-flight rounds for session', { sessionKey });
            forgetInFlightRoundsForSession(sessionKey);
        };
        window.addEventListener(LOCAL_FORGET_SESSION_ROUNDS_EVENT, handler);
        return () => window.removeEventListener(LOCAL_FORGET_SESSION_ROUNDS_EVENT, handler);
    }, [forgetInFlightRoundsForSession]);

    // Fetch latest news from Hub Center and prepend as system messages.
    const doFetchNews = useCallback(() => {
        FetchNews().then((articles: any[]) => {
            const newsMessages = Array.isArray(articles) ? articles.map(createNewsMessage) : [];
            const nextPayload = serializeNewsMessages(newsMessages);
            if (nextPayload === latestNewsPayloadRef.current) {
                return;
            }
            latestNewsPayloadRef.current = nextPayload;
            setMessages(prev => replaceNewsMessages(prev, newsMessages));
            if (scrollOnNextNewsRef.current && newsMessages.length > 0) {
                scrollOnNextNewsRef.current = false;
                setScrollToTopSeq(s => s + 1);
            }
        }).catch(() => { /* silently ignore news fetch failures */ });
    }, []);

    // Fetch on mount + refresh every 6 hours.
    const newsFetchedRef = useRef(false);
    useEffect(() => {
        if (!newsFetchedRef.current) {
            newsFetchedRef.current = true;
            doFetchNews();
        }
        const SIX_HOURS = 6 * 60 * 60 * 1000;
        const timer = setInterval(doFetchNews, SIX_HOURS);
        return () => clearInterval(timer);
    }, [doFetchNews]);

    useEffect(() => {
        const refreshPendingTask = async () => {
            const pendingTasks = Array.from(pendingTasksByRequestRef.current.values());
            if (pendingTasks.length === 0) return;
            try {
                const sessions = await ListRemoteSessionSummaries() as AIAssistantRemoteSessionView[];
                const activeSessions = (Array.isArray(sessions) ? sessions : []).filter(session => normalizeLaunchSource(session?.launch_source) === 'ai' && !isTerminalRemoteStatus(session?.status));
                for (const currentTask of pendingTasks) {
                    if (!pendingTasksByRequestRef.current.has(currentTask.requestId)) continue;
                    const stillActive = activeSessions.some(session => matchesPendingTaskSession(session, currentTask));
                    if (stillActive) continue;
                    clearPendingTaskForRequest(currentTask.requestId);
                    const currentRound = activeRoundRef.current;
                    if (currentRound.requestId === currentTask.requestId) {
                        stopResponseTimeout(currentTask.requestId);
                        clearTransientProgress(currentTask.sessionKey || 'desktop-user');
                        resetActiveRound(currentRound.generation);
                    } else {
                        stopResponseTimeout(currentTask.requestId);
                        resetStreamTokenBuffer(currentTask.requestId);
                        forgetInFlightRound(currentTask.requestId);
                        clearTransientProgress(currentTask.sessionKey || 'desktop-user');
                    }
                }
            } catch {
            }
        };

        void refreshPendingTask();
        if (pendingTasksByRequestRef.current.size === 0) return;

        const handleRemoteStateChanged = () => {
            void refreshPendingTask();
        };
        const offRemoteStateChanged = subscribeEvent('remote-state-changed', handleRemoteStateChanged);
        const offRemoteSessionChanged = subscribeEvent('remote-session-changed', handleRemoteStateChanged);
        const stopPoll = startVisibleInterval(() => {
            void refreshPendingTask();
        }, 2000);

        return () => {
            stopPoll();
            offRemoteStateChanged();
            offRemoteSessionChanged();
        };
    }, [clearPendingTaskForRequest, clearTransientProgress, forgetInFlightRound, pendingTaskVersion, resetActiveRound, stopResponseTimeout]);

    const viewerPaintRef = useRef<{
        round?: (payload: unknown) => void;
        token?: (payload: unknown) => void;
        newRound?: (payload: unknown) => void;
        streamDone?: (payload: unknown) => void;
        response?: (payload: unknown) => void;
        card?: (payload: unknown) => void;
        progress?: (payload: unknown) => void;
    }>({});

    useEffect(() => {
        const foregroundRoundStartedHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            // A teammate wake is the main bot answering another bot. It must
            // not open a workbench round on the new-task guide, even if a
            // later sender announces one.
            if (!event.request_id || isTeammateWakeRequestID(event.request_id) || isSkydiveRequestID(event.request_id)) return;
            startEventDrivenForegroundRound(event);
        };

        const tokenHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (isTeammateWakeRequestID(event.request_id) || isSkydiveRequestID(event.request_id)) return;
            touchOffscreenLiveRound(event.request_id);
            const pieces = event.deltas && event.deltas.length > 0 ? event.deltas : (event.text ? [event.text] : []);
            const loggedText = event.text || pieces.join('');
            // A desktop-bot run does not stream prose or thinking into a bubble
            // or a thinking panel. The sentence arrives later, from send_to_user.
            if (takeAssistantStreamToken(event.request_id || '', loggedText) == null) return;
            // Still hidden: keep the piece in the offscreen buffer and do not
            // also start a round. Starting here would drop the buffer, and
            // applying the same piece again would paint it twice.
            const acceptedPieces = pieces.length > 0 ? pieces : (loggedText ? [loggedText] : []);
            if (noteOffscreenLiveRoundText(event.request_id, acceptedPieces)) return;
            let currentRound = activeRoundRef.current;
            const recoveredRound = recoverGoalContinuationRound(event);
            if (recoveredRound && activeRoundRef.current.requestId === recoveredRound.requestId) {
                currentRound = recoveredRound;
            }
            if (event.request_id && matchesActiveRequest(currentRound, event)) {
                resetResponseTimeoutForActiveRound();
            }
            const detachedRound = event.request_id ? inFlightRoundsByRequestRef.current.get(event.request_id) : undefined;
            if (detachedRound && !matchesActiveRequest(currentRound, event)) {
                resetResponseTimeoutForRound(detachedRound);
                logRolePrefixDiagnostic('stream-event-received', loggedText, undefined, {
                    requestId: event.request_id,
                    activeRequestId: currentRound.requestId,
                    messageId: detachedRound.assistantMessageId,
                    matchedDetachedRequest: true,
                });
                appendTokenToDetachedRound(detachedRound, event.text || '', event.sequence, pieces);
                return;
            }
            if (!isMatchingSessionOrActiveRequest(event, currentRound, activeSessionKeyForEvents())) return;
            const isActiveRequest = matchesActiveRequest(currentRound, event);
            logRolePrefixDiagnostic('stream-event-received', loggedText, undefined, {
                requestId: event.request_id,
                activeRequestId: currentRound.requestId,
                messageId: currentRound.assistantMessageId,
                matchedActiveRequest: isActiveRequest,
            });
            if (!isActiveRequest) return;
            if (!currentRound.assistantMessageId || pieces.length === 0) return;
            resetResponseTimeoutForActiveRound();
            queueStreamToken(currentRound, event.text || '', event.sequence, pieces);
        };

        const newRoundHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (isTeammateWakeRequestID(event.request_id)) return;
            if (markOffscreenLiveRoundBoundary(event.request_id)) return;
            touchOffscreenLiveRound(event.request_id);
            let currentRound = activeRoundRef.current;
            const recoveredRound = recoverGoalContinuationRound(event);
            if (recoveredRound && activeRoundRef.current.requestId === recoveredRound.requestId) {
                currentRound = recoveredRound;
            }
            const beginRoundStream = (round: { requestId: string; assistantMessageId?: string | null; sessionKey?: string }) => {
                const previousBuffer = streamTokenBuffersByRequestRef.current.get(round.requestId);
                flushStreamTokenBuffer(round.requestId);
                // `flushStreamTokenBuffer` intentionally leaves the buffer in
                // the map. Remove that flushed buffer so the next round gets a
                // fresh first-token boundary (without dropping its text).
                clearStreamTokenFlushTimer(previousBuffer);
                streamTokenBuffersByRequestRef.current.delete(round.requestId);
                resetStreamAppendStateForMessage(previousBuffer?.assistantMessageId || round.assistantMessageId);
                replaceRoundProseOnFirstTokenRef.current.add(round.requestId);
                if (!round.assistantMessageId) return;
                setMessages(prev => {
                    const withPlaceholder = appendAssistantPlaceholder(prev, round.assistantMessageId || '', round.requestId, round.sessionKey);
                    return withPlaceholder;
                });
            };
            const detachedRound = event.request_id ? inFlightRoundsByRequestRef.current.get(event.request_id) : undefined;
            if (detachedRound && !matchesActiveRequest(currentRound, event)) {
                resetResponseTimeoutForRound(detachedRound);
                updateInFlightRound(event.request_id || '', current => ({ ...current, phase: 'streaming' }));
                beginRoundStream(detachedRound);
                return;
            }
            if (!isMatchingSessionOrActiveRequest(event, currentRound, activeSessionKeyForEvents())) return;
            if (!matchesActiveRequest(currentRound, event)) return;
            setLiveRoundSeq(seq => seq + 1);
            resetResponseTimeoutForActiveRound();
            beginRoundStream(currentRound);
            ensureRoundPlaceholder(currentRound.generation);
        };

        const streamDoneHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (isTeammateWakeRequestID(event.request_id)) return;
            touchOffscreenLiveRound(event.request_id);
            let currentRound = activeRoundRef.current;
            const recoveredRound = recoverGoalContinuationRound(event);
            if (recoveredRound && activeRoundRef.current.requestId === recoveredRound.requestId) {
                currentRound = recoveredRound;
            }
            const detachedRound = event.request_id ? inFlightRoundsByRequestRef.current.get(event.request_id) : undefined;
            if (detachedRound && !matchesActiveRequest(currentRound, event)) {
                resetResponseTimeoutForRound(detachedRound);
                // The 80ms content buffer is keyed by request, not by which
                // session is on screen. Stream-done is the settle point, so the
                // tail is written here even after a newer foreground send has
                // taken the active round.
                flushStreamTokenBuffer(detachedRound.requestId);
                resetStreamAppendStateForMessage(detachedRound.assistantMessageId);
                updateInFlightRound(event.request_id || '', current => ({ ...current, phase: 'requesting' }));
                return;
            }
            if (!isMatchingSessionOrActiveRequest(event, currentRound, activeSessionKeyForEvents())) return;
            if (!matchesActiveRequest(currentRound, event)) return;
            resetResponseTimeoutForActiveRound();
            flushStreamTokenBuffer(currentRound.requestId);
            resetStreamAppendStateForMessage(currentRound.assistantMessageId);
            transitionRound(current => {
                if (current.phase !== 'streaming') return current;
                return { ...current, phase: 'requesting' };
            });
        };

        viewerPaintRef.current.round = foregroundRoundStartedHandler;
        viewerPaintRef.current.token = tokenHandler;
        viewerPaintRef.current.newRound = newRoundHandler;
        viewerPaintRef.current.streamDone = streamDoneHandler;
        const guardRaw = (handler: (payload: unknown) => void) => (payload: unknown) => {
            if (viewerOwnsRaw(payload)) return;
            handler(payload);
        };
        const offForegroundRoundStarted = subscribeEvent(FOREGROUND_ROUND_STARTED_EVENT, guardRaw(foregroundRoundStartedHandler));
        const offStreamToken = subscribeEvent(STREAM_TOKEN_EVENT, guardRaw(tokenHandler));
        const offNewRound = subscribeEvent(NEW_ROUND_EVENT, guardRaw(newRoundHandler));
        const offStreamDone = subscribeEvent(STREAM_DONE_EVENT, guardRaw(streamDoneHandler));
        return () => {
            offForegroundRoundStarted();
            offStreamToken();
            offNewRound();
            offStreamDone();
            resetAllStreamTokenBuffers();
        };
    }, [activeSessionKeyForEvents, appendTokenToDetachedRound, clearStreamTokenFlushTimer, ensureRoundPlaceholder, flushStreamTokenBuffer, markOffscreenLiveRoundBoundary, noteOffscreenLiveRoundText, queueStreamToken, recoverGoalContinuationRound, resetAllStreamTokenBuffers, resetResponseTimeoutForActiveRound, resetResponseTimeoutForRound, resetStreamAppendStateForMessage, startEventDrivenForegroundRound, touchOffscreenLiveRound, transitionRound, updateInFlightRound]);

    // Listen for the async response event. When SendAIAssistantMessage returns
    // {deferred: true} (non-blocking mode), the actual response arrives here.
    // This is the single source of truth for final response processing -
    // all messages (including /new, /reset, normal chat) are handled here.
    useEffect(() => {
        const handler = (payload: any) => {
            let resp: AIAssistantSendResult;
            try {
                resp = typeof payload === 'string' ? JSON.parse(payload) : payload;
            } catch {
                return;
            }
            // Response events are NOT filtered by session_key. The requestId
            // match (matchesActiveRequest below) is sufficient to ensure we only
            // process our own response. Filtering by session_key here would cause
            // the round to never finalize if the user switches tabs mid-stream,
            // permanently locking the input box.
            const normalized = normalizeSendResponse(resp, preferences);
            const responseRequestId = resolveSendRequestID(normalized) || '';
            if (isSkydiveRequestID(responseRequestId)) {
                return;
            }
            if (isTeammateWakeRequestID(responseRequestId)) {
                const text = String(normalized.text || '').trim();
                if (text && normalized.deferred !== true) {
                    publishTeammateWakeReply({ requestId: responseRequestId, text });
                }
                return;
            }
            const quietContinuation = responseIsQuietContinuation(normalized);
            const hidden = offscreenLiveRoundsByRequestRef.current.get(responseRequestId);
            // A hidden handoff has no transcript round. Keep the sidebar row
            // through the gap, without a request id the tab could adopt.
            if (quietContinuation) {
                if (hidden) holdQuietOffscreenSession(hidden.sessionKey);
            } else if (hidden && (hasRenderableTerminalPayload(normalized) || offscreenEntryHasTranscript(hidden))) {
                const activeKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user');
                const hiddenKey = normalizeRuntimeSessionKey(hidden.sessionKey);
                if (hiddenKey && hiddenKey === activeKey) {
                    // The tab is already open and the buffer has not been
                    // adopted yet. Start the round so the reply below lands
                    // on the prose and commands that already arrived.
                    startEventDrivenForegroundRound(
                        { request_id: responseRequestId, session_key: hidden.sessionKey, text: '', display_text: hidden.displayText },
                        { silent: offscreenRoundIsContinuation(responseRequestId) || !hidden.displayText },
                    );
                } else {
                    // The turn finished before its tab existed. Keep the
                    // finished rows under that session. Forgetting the buffer
                    // here used to leave the tab on the welcome screen.
                    const entry = hidden;
                    forgetOffscreenLiveRound(responseRequestId);
                    setMessages(prev => settleOffscreenTerminalMessages(prev, entry, responseRequestId, normalized, preferences));
                    if (responseRequestId) {
                        clearPendingTaskForRequest(responseRequestId);
                        stopResponseTimeout(responseRequestId);
                        resetStreamTokenBuffer(responseRequestId);
                    }
                    clearTransientProgress(hiddenKey || entry.sessionKey);
                    return;
                }
            }
            // The round ended, whichever transcript it was writing. A hidden
            // continuation must stop marking its task as running here.
            forgetOffscreenLiveRound(responseRequestId);
            if (isChatTaskResultResponse(normalized)) {
                setMessages(prev => appendChatTaskResultMessage(prev, normalized) as ChatMessage[]);
                return;
            }
            if (responseRequestId.startsWith('goal-cont-')) {
                recoverGoalContinuationRound({
                    request_id: responseRequestId,
                    session_key: normalized.session_key || '',
                    text: '',
                });
            }
            if (responseRequestId.startsWith('horizon-')) {
                startEventDrivenForegroundRound({
                    request_id: responseRequestId,
                    session_key: normalized.session_key || '',
                    text: '',
                    display_text: '\u3010Horizon\u3011',
                });
            }
            const currentRound = activeRoundRef.current;
            // Final responses must carry the request id returned by SendAIAssistantMessage.
            // Treat missing ids as malformed terminal events instead of unlocking the wrong round.
            const activeMatch = matchesActiveResponseRequest(currentRound, responseRequestId);
            const round = activeMatch
                ? currentRound
                : inFlightRoundsByRequestRef.current.get(responseRequestId);
            const eventSessionKey = normalizeRuntimeSessionKey(normalized.session_key || '');
            const renderableTerminal = hasRenderableTerminalPayload(normalized);
            if (!round || round.phase === 'idle') {
                // The live placeholder is gone. The payload is still this
                // session's turn record, and this request has ended. Filed
                // only when it belongs to the transcript being written:
                // another task's outcome must not surface here (it shows in
                // its own tab instead, same rule as the recovery path).
                if (!round
                    && isMatchingSessionEvent(normalized, activeSessionKeyForEvents())
                    && fileTerminalResponseWithoutRound({
                        hasRound: false,
                        sessionKey: eventSessionKey,
                        renderable: renderableTerminal,
                    })) {
                    const assistantMessageId = nextId();
                    setMessages(prev => {
                        if (responseRequestId && hasRoundMessage(prev, '', responseRequestId)) {
                            return resolveSendResult(prev, null, responseRequestId, normalized, preferences);
                        }
                        return resolveSendResult(
                            appendAssistantPlaceholder(prev, assistantMessageId, responseRequestId, eventSessionKey),
                            assistantMessageId,
                            responseRequestId,
                            normalized,
                            preferences,
                        );
                    });
                    if (responseRequestId) {
                        clearPendingTaskForRequest(responseRequestId);
                        stopResponseTimeout(responseRequestId);
                        resetStreamTokenBuffer(responseRequestId);
                    }
                    clearTransientProgress(eventSessionKey);
                    logAIAssistantDiagnostic({
                        event: 'response_filed_without_round',
                        requestId: responseRequestId || '',
                        sessionKey: eventSessionKey,
                        hasRenderablePayload: true,
                    });
                    return;
                }
                console.info('[useAIAssistant] response ignored without active round', {
                    requestId: responseRequestId || undefined,
                    sessionKey: normalized.session_key || undefined,
                    hasRenderablePayload: renderableTerminal,
                });
                logAIAssistantDiagnostic({
                    event: 'response_ignored_no_round',
                    requestId: responseRequestId || '',
                    sessionKey: normalized.session_key || '',
                    hasRenderablePayload: renderableTerminal,
                });
                return;
            }
            if (!hasRoundMessage(latestMessagesRef.current, round.assistantMessageId, responseRequestId)) {
                if (!hasRenderableTerminalPayload(normalized)) {
                    stopResponseTimeout(responseRequestId);
                    resetStreamTokenBuffer(responseRequestId);
                    forgetInFlightRound(responseRequestId);
                    return;
                }
                const ownerSessionKey = normalizeRuntimeSessionKey(round.sessionKey || normalized.session_key || 'desktop-user');
                console.warn('[useAIAssistant] response round message missing; recreating terminal placeholder', {
                    requestId: responseRequestId || undefined,
                    roundSessionKey: round.sessionKey || undefined,
                    eventSessionKey: normalized.session_key || undefined,
                    active: activeMatch,
                });
                logAIAssistantDiagnostic({
                    event: 'response_recreate_placeholder',
                    requestId: responseRequestId || '',
                    roundSessionKey: round.sessionKey || '',
                    eventSessionKey: normalized.session_key || '',
                    active: activeMatch,
                });
                setMessages(prev => appendAssistantPlaceholder(prev, round.assistantMessageId || nextId(), responseRequestId || round.requestId, ownerSessionKey));
            }
            flushStreamTokenBuffer(responseRequestId);
            const assistantMessageId = round.assistantMessageId || '';
            const effectiveRequestId = responseRequestId || round.requestId;
            const userText = round.userText || '';
            console.info('[useAIAssistant] response matched foreground round', {
                requestId: effectiveRequestId,
                sessionKey: round.sessionKey || 'desktop-user',
                eventSessionKey,
                active: activeMatch,
            });
            logAIAssistantDiagnostic({
                event: 'response_matched_round',
                requestId: effectiveRequestId,
                sessionKey: round.sessionKey || 'desktop-user',
                eventSessionKey,
                active: activeMatch,
            });

            // Handle explicit history reset (/new, /reset, /clear)
            const canMutateLocalHistory = activeMatch && isLocalRoundSession(round);
            const explicitReset = canMutateLocalHistory && normalized.clear_ui && isExplicitHistoryResetCommand(userText);
            if (explicitReset) {
                // Clear messages completely (same as the clear button) so the
                // welcome/guide page reappears after /clear, /new, /reset.
                const nextBoundary = AI_ASSISTANT_CONTEXT_BOUNDARY_END;
                if (persistTimerRef.current) {
                    clearTimeout(persistTimerRef.current);
                    persistTimerRef.current = null;
                }
                latestMessagesRef.current = [];
                lastPersistedPayloadRef.current = null;
                contextBoundaryMessageIDRef.current = nextBoundary;
                persistContextBoundaryMessageID(nextBoundary);
                persistUIState([], latestPromptsRef.current, nextBoundary);
                legacyClearAIAssistantUIState();
                clearTransientProgress();
                setMessages([]);
                // Dismiss any visible agent view (including workflow forms).
                forceResetAgentViewForActiveSession();
            } else {
                setMessages(prev => resolveSendResult(prev, assistantMessageId, effectiveRequestId, normalized, preferences));
                if (canMutateLocalHistory && normalized.clear_ui) {
                    contextBoundaryMessageIDRef.current = '';
                    persistContextBoundaryMessageID('');
                    clearTransientProgress();
                }
            }
            clearPendingTaskForRequest(effectiveRequestId);
            stopResponseTimeout(effectiveRequestId);
            resetStreamTokenBuffer(effectiveRequestId);
            if (quietContinuation && round) {
                // Stay busy until the next wave owns the session. If it never
                // starts, drop back to idle without an error.
                const generation = round.generation;
                const requestId = effectiveRequestId;
                if (requestId) quietHeldRequestIdsRef.current.add(requestId);
                const timer = window.setTimeout(() => {
                    const idx = quietContinuationHoldTimersRef.current.indexOf(timer);
                    if (idx >= 0) quietContinuationHoldTimersRef.current.splice(idx, 1);
                    quietHeldRequestIdsRef.current.delete(requestId);
                    forgetInFlightRound(requestId);
                    const current = activeRoundRef.current;
                    if (current.generation === generation && current.requestId === requestId) {
                        resetActiveRound();
                    }
                }, QUIET_CONTINUATION_HOLD_MS);
                quietContinuationHoldTimersRef.current.push(timer);
            } else {
                if (!quietContinuation) clearTransientProgress(round.sessionKey || 'desktop-user');
                forgetInFlightRound(effectiveRequestId);
                if (activeMatch) finalizeRound(round.generation);
            }
        };
        viewerPaintRef.current.response = handler;
        const off = subscribeEvent(RESPONSE_EVENT, (payload: unknown) => {
            if (viewerOwnsRaw(payload)) return;
            handler(payload);
        });
        return () => { off(); };
    }, [clearPendingTaskForRequest, clearTransientProgress, finalizeRound, flushStreamTokenBuffer, forgetInFlightRound, forgetOffscreenLiveRound, holdQuietOffscreenSession, preferences, recoverGoalContinuationRound, resetActiveRound, resetStreamTokenBuffer, startEventDrivenForegroundRound, stopResponseTimeout]);

    // P0-1 (0b-i) degraded-turn recovery channel. When a degraded write turn
    // self-recovers, the backend re-runs it and streams the result on
    // "ai-continuation" — never via RESPONSE_EVENT, because no round owns a
    // continuation and the round-bound handler drops unknown request ids.
    // "notice" renders a standalone assistant message (e.g. the explicit
    // "分类服务暂时不可用，请稍后重发" hint); "token"/"final" maintain one
    // appended assistant message keyed by the continuation request id.
    useEffect(() => {
        // Tokens paint their first delta immediately and coalesce the rest
        // into one 80ms flush per request (same cadence as the main chat
        // loop). "final" flushes the pending tail before replacing content,
        // so the transcript stays byte-identical to per-token writes.
        const appendContinuationToken = (messages: ChatMessage[], requestId: string, delta: string, sessionKey?: string): ChatMessage[] => {
            const idx = messages.findIndex(m => m.requestId === requestId && m.role === 'assistant');
            if (idx < 0) {
                return [...messages, {
                    id: nextId(),
                    role: 'assistant' as const,
                    content: delta,
                    requestId,
                    sessionKey: sessionKey || normalizeRuntimeSessionKey('desktop-user'),
                    timestamp: Date.now(),
                }];
            }
            const updated = { ...messages[idx], content: (messages[idx].content || '') + delta };
            return [...messages.slice(0, idx), updated, ...messages.slice(idx + 1)];
        };
        const publishContinuationToken = (requestId: string, delta: string, sessionKey?: string) => {
            latestMessagesRef.current = appendContinuationToken(latestMessagesRef.current, requestId, delta, sessionKey);
            setMessages(prev => appendContinuationToken(prev, requestId, delta, sessionKey));
        };
        const tokenCoalescer = createStreamCoalescer<string, { delta: string; sessionKey: string }>({
            onFlush: (requestId, items) => {
                const joined = visibleAppendedChatText(items.map(item => item.delta).join(''));
                if (!joined) return;
                publishContinuationToken(requestId, joined, items[0]?.sessionKey);
            },
        });
        sideStreamCoalescersRef.current.add(tokenCoalescer);
        const handler = (payload: any) => {
            let event: { request_id?: string; session_key?: string; kind?: string; text?: string; as_error?: boolean };
            try {
                event = typeof payload === 'string' ? JSON.parse(payload) : payload;
            } catch {
                return;
            }
            if (!event || !event.request_id || !event.kind) {
                return;
            }
            const requestId = event.request_id;
            const sessionKey = normalizeRuntimeSessionKey(event.session_key || 'desktop-user');
            if (event.kind === 'notice') {
                const text = visibleAppendedChatText(String(event.text || '')).trim();
                // P0-4 credential gate: timeout / loop-cancel notices carry
                // request_id "credential-card-<id>". Move that card to a
                // terminal status so the idle-wait bypass cannot outlive the
                // fence (the card copy stays honest and the persisted
                // message list never keeps a zombie 'pending' card).
                const cardNoticeMatch = typeof requestId === 'string'
                    ? requestId.match(/^credential-card-(.+)$/)
                    : null;
                if (cardNoticeMatch) {
                    setMessages(prev => setCredentialCardStatusInMessages(prev, 'expired', cardNoticeMatch[1]));
                }
                if (!text) return;
                // as_error is a host failure (goal stop, missed plan). It stays
                // an error row. A notice must not open a user bubble.
                setMessages(prev => [...prev, {
                    id: nextId(),
                    role: (event.as_error ? 'error' : 'assistant') as 'error' | 'assistant',
                    content: text,
                    sessionKey,
                    timestamp: Date.now(),
                }]);
                return;
            }
            // P0-4 credential gate: a mid-loop confirmation card (sensitive
            // knowledge write). Rendered exactly like a pre-execution
            // confirmation card — the action buttons send the structured
            // __confirm_execution__ / __cancel_execution__ commands back
            // through the normal pipeline, where preflight resolves the
            // fenced tool call.
            if (event.kind === 'confirmation') {
                const rawEvent = event as { confirmation?: unknown; actions?: unknown; text?: string };
                const confirmation = normalizeConfirmation(rawEvent.confirmation as any);
                if (!confirmation) return;
                const actions = normalizeActions(rawEvent.actions);
                setMessages(prev => [...prev, {
                    id: nextId(),
                    role: 'assistant' as const,
                    content: visibleAppendedChatText(String(rawEvent.text || '')).trim(),
                    confirmation,
                    actions,
                    requestId,
                    sessionKey,
                    timestamp: Date.now(),
                }]);
                return;
            }
            if (event.kind === 'token') {
                const delta = visibleAppendedChatText(String(event.text || ''));
                if (!delta) return;
                if (tokenCoalescer.push(requestId, { delta, sessionKey })) {
                    publishContinuationToken(requestId, delta, sessionKey);
                }
                return;
            }
            if (event.kind === 'final') {
                const text = visibleAppendedChatText(String(event.text || ''));
                tokenCoalescer.flush(requestId);
                const applyFinal = (messages: ChatMessage[]): ChatMessage[] => {
                    const idx = messages.findIndex(m => m.requestId === requestId && m.role === 'assistant');
                    if (idx < 0) {
                        return [...messages, {
                            id: nextId(),
                            role: 'assistant' as const,
                            content: text,
                            requestId,
                            sessionKey,
                            timestamp: Date.now(),
                        }];
                    }
                    noteNonAppendStreamText(messages[idx], { content: text });
                    const updated = { ...messages[idx], content: text };
                    return [...messages.slice(0, idx), updated, ...messages.slice(idx + 1)];
                };
                latestMessagesRef.current = applyFinal(latestMessagesRef.current);
                setMessages(prev => applyFinal(prev));
            }
        };
        viewerPaintRef.current.card = handler;
        const off = subscribeEvent('ai-continuation', (payload: unknown) => {
            if (viewerOwnsRaw(payload)) return;
            handler(payload);
        });
        return () => {
            tokenCoalescer.dispose();
            sideStreamCoalescersRef.current.delete(tokenCoalescer);
            off();
        };
    }, []);

    const sendMessageNow = useCallback(async (text: string, options?: SendMessageOptions): Promise<boolean> => {
        // Callers (e.g. handleSend in AIAssistantPanel) are responsible for
        // embedding file paths into `text` via buildOutgoingMessageMulti before calling here.
        const outgoingText = text.trim();
        if (outgoingText === "") return false;
        const sessionKey = deriveSendSessionKey(options);
        const currentRoundBeforeWait = activeRoundRef.current;
        const currentSessionKeyBeforeWait = currentRoundBeforeWait.sessionKey || 'desktop-user';
        if (currentRoundBeforeWait.phase !== 'idle' && currentSessionKeyBeforeWait !== sessionKey) {
            console.info('[useAIAssistant] starting independent foreground send while another session is active', {
                sessionKey,
                activeSessionKey: currentSessionKeyBeforeWait,
                activeRequestId: currentRoundBeforeWait.requestId,
                activePhase: currentRoundBeforeWait.phase,
                projectPath: options?.project_path || '',
            });
        }
        // Confirmation action commands (__confirm_execution__ /
        // __cancel_execution__) must NOT wait for the session to go idle: a
        // P0-4 credential card is pushed MID-LOOP while the fenced tool call
        // still owns the active round, and the backend answers these commands
        // in preflight before the session lock. Waiting for idle here would
        // deadlock the card button against the very tool call it resolves.
        // The in-flight round map keeps the fenced round's final response
        // matched by request id, so an independent foreground send is safe.
        const isConfirmationActionCommand =
            options?.uiAction === true
            && /^__(?:confirm|cancel)_execution__\s+\S+$/.test(outgoingText);
        // A normal free-text send must also skip the idle wait when a
        // credential card is pending: the card copy tells the user that
        // typing voids the confirmation, and the backend voids it in
        // preflight without touching the session lock — so there is no
        // deadlock, but waiting for idle would hold the message until the
        // 2-minute fence timeout for nothing. Restricted to CREDENTIAL
        // cards: a pending plan confirmation keeps the original
        // wait-for-idle behavior.
        //
        // Belt and braces: only cards created within the last
        // credentialCardIdleBypassWindowMs count. Terminal-status updates
        // cover every known resolution path, but any missed path must not
        // be able to disable the wait-for-idle discipline forever — the
        // window is longer than the 2-minute fence, so a genuinely pending
        // card always still qualifies.
        const hasPendingCredentialCard = ((): boolean => {
            const messages = latestMessagesRef.current;
            const now = Date.now();
            for (let i = messages.length - 1; i >= 0; i--) {
                const message = messages[i];
                if (message.role !== 'assistant') continue;
                const card = message.confirmation;
                if (!card) continue;
                if (card.taskType !== 'credential') continue;
                if (card.status && card.status !== 'pending') continue;
                const createdAt = typeof message.timestamp === 'number' ? message.timestamp : 0;
                if (createdAt <= 0 || now - createdAt > credentialCardIdleBypassWindowMs) continue;
                return true;
            }
            return false;
        })();
        if (hasPendingCredentialCard && !isConfirmationActionCommand) {
            // Free text deterministically voids every pending credential
            // card on the backend (handleCredentialCardAction); mark them
            // void up front so the idle-wait bypass cannot outlive this send
            // even if the void response is lost.
            setMessages(prev => setCredentialCardStatusInMessages(prev, 'void'));
        }
        const skipIdleWait = isConfirmationActionCommand || hasPendingCredentialCard;
        const userMsg: ChatMessage = {
            id: nextId(),
            role: 'user',
            content: options?.displayText !== undefined ? options.displayText : outgoingText,
            attachments: options?.displayAttachments,
            sessionKey,
            tabId: options?.tabId,
            timestamp: Date.now(),
            // A card action sends a command with the host's own label ("确认并
            // 开始", "提交结构化数据"). The person clicked a button; the words
            // are the host's, so this row is not a request they typed and it
            // must not become the goal of the round it opens. It stays a
            // plain user row otherwise: the reader did act, so the scroll
            // follow still treats it as a new turn.
            ...(options?.uiAction === true || options?.hostAuthored === true ? { hostAuthored: true } : {}),
            // "Start a new task" ends the task in progress: the backend
            // fences the old task relation, so the round it opens must not
            // inherit the request that was in progress when it started.
            ...(options?.startNewTask === true ? { hostOpensOwnTask: true } : {}),
        };
        // A busy foreground used to hide the submitted text until the wait
        // resolved — behind goal continuation rounds that can run for many
        // minutes, the composer sat empty with no user row while the step
        // list kept moving. Echo the command now; the backend send below
        // still waits for the session to settle. The context snapshot is
        // taken before the echo lands so the echoed row is not replayed to
        // the backend beside the turn text.
        const foregroundBusyAtSubmit = !skipIdleWait && !isSessionIdle(sessionKey);
        const approvalMessage = options?.markConfirmationRunning === true;
        const contextStartIndex = resolveContextStartIndex(latestMessagesRef.current, contextBoundaryMessageIDRef.current);
        // The hook-level transcript belongs only to the local session. A project
        // or expert send must provide its own scoped context; falling back to the
        // local transcript here would let an action button import another
        // session's attached-file paths into this session.
        const recentMessages = Array.isArray(options?.recentMessages)
            ? options.recentMessages
            : sessionKey === 'desktop-user'
                ? buildClientContextMessages(latestMessagesRef.current, contextStartIndex)
                : [];
        if (foregroundBusyAtSubmit) {
            setMessages(prev => [...prev, userMsg]);
        }
        if (!skipIdleWait) {
            await waitForForegroundIdle(sessionKey);
        } else if (currentRoundBeforeWait.phase !== 'idle' && currentRoundBeforeWait.requestId) {
            // Stash the still-running round (the fenced loop) so its final
            // response stays matched by request id after the active round is
            // replaced below.
            rememberInFlightRound(currentRoundBeforeWait);
        }

        const generation = activeRoundRef.current.generation + 1;
        const assistantMessageId = nextId();
        const requestId = createForegroundRequestID();
        const placeholderMsg: ChatMessage = {
            id: assistantMessageId,
            role: 'assistant',
            content: '',
            requestId,
            sessionKey,
            tabId: options?.tabId,
            timestamp: Date.now(),
        };

        clearTransientProgress(sessionKey);
        const nextRound = {
            generation,
            phase: 'requesting',
            assistantMessageId,
            requestId,
            sessionKey,
            userText: outgoingText,
        } as ActiveRound;
        rememberInFlightRound(nextRound);
        setRoundState(nextRound);
        setMessages(prev => {
            const nextMessages = approvalMessage ? markLatestConfirmationAsRunning(prev) : prev;
            if (!foregroundBusyAtSubmit) return [...nextMessages, userMsg, placeholderMsg];
            // The busy-submit echo already placed the user row. Rows of this
            // session can have landed while the idle wait ran (a goal round's
            // checklist or reply), so the placeholder goes beside its echo
            // instead of appending past them.
            const echoIndex = findLastIndex(nextMessages, message => message.id === userMsg.id);
            if (echoIndex < 0) return [...nextMessages, placeholderMsg];
            const next = nextMessages.slice();
            next.splice(echoIndex + 1, 0, placeholderMsg);
            return next;
        });

        // Sliding-window activity timeout: reset whenever the backend shows signs
        // of life (token, progress, new-round). Only fires when the backend is
        // completely silent for the configured timeout window - not from the initial send time.
        const responseTimeoutController = startResponseTimeout({ generation, assistantMessageId, requestId, source: 'ai', sessionKey });
        const clearResponseTimeout = () => {
            if (responseTimeoutControllersByRequestRef.current.get(requestId) !== responseTimeoutController) return;
            responseTimeoutControllersByRequestRef.current.delete(requestId);
            responseTimeoutController.stop();
        };

        let deferredAsync = false;
        let cleanupRequestId = requestId;
        try {
            // All messages go through the async path - the binding returns
            // immediately with {deferred: true}. The actual response arrives
            // via the "ai-assistant-response" event and is processed by the
            // event handler above.
            const rawResponse = await SendAIAssistantMessage(
                buildAIAssistantSendPayload(outgoingText, requestId, recentMessages, { ...options, lang: options?.lang || uiLang }) as unknown as main.AIAssistantSendRequest
            ) as AIAssistantSendResult;
            const response = normalizeSendResponse(rawResponse, preferences);
            const responseRequestId = resolveSendRequestID(response);
            const effectiveRequestId = responseRequestId || requestId;
            cleanupRequestId = effectiveRequestId;
            const currentRound = activeRoundRef.current;
            const activeStillMatches = currentRound.generation === generation && currentRound.phase !== 'idle';
            // Update requestId if the backend assigned a different one.
            if (responseRequestId && responseRequestId !== requestId) {
                const reassignedRound = {
                    generation,
                    phase: activeStillMatches ? activeRoundRef.current.phase : 'requesting',
                    assistantMessageId,
                    requestId: responseRequestId,
                    sessionKey,
                    userText: outgoingText,
                } as ActiveRound;
                replaceInFlightRoundRequestId(requestId, reassignedRound);
                setMessages(prev => reassignRoundRequestId(prev, requestId, responseRequestId));
                if (response.deferred) {
                    startResponseTimeout({ generation, assistantMessageId, requestId: responseRequestId, source: 'ai', sessionKey });
                }
                if (activeStillMatches) setRoundState(reassignedRound);
            }
            if (!activeStillMatches) {
                const detachedRound = inFlightRoundsByRequestRef.current.get(effectiveRequestId);
                if (!detachedRound || !hasRoundMessage(latestMessagesRef.current, assistantMessageId, effectiveRequestId)) {
                    stopResponseTimeout(effectiveRequestId);
                    resetStreamTokenBuffer(effectiveRequestId);
                    forgetInFlightRound(effectiveRequestId);
                    return true;
                }
                if (response.deferred) {
                    deferredAsync = true;
                    return true;
                }
                // Same order as the foreground path: the final text is chosen
                // from the message, so buffered pieces have to land first.
                flushStreamTokenBuffer(effectiveRequestId);
                setMessages(prev => resolveSendResult(prev, assistantMessageId, effectiveRequestId, response, preferences));
                stopResponseTimeout(effectiveRequestId);
                resetStreamTokenBuffer(effectiveRequestId);
                clearPendingTaskForRequest(effectiveRequestId);
                clearTransientProgress(detachedRound.sessionKey || 'desktop-user');
                forgetInFlightRound(effectiveRequestId);
                return true;
            }
            if (response.deferred) {
                // Async mode: response will arrive via event. If there's a
                // live run_id/job_id, track that remote coding session. When
                // the backend reports deferred but the session already ended,
                // finalize this foreground round instead of leaving the input locked.
                if (response.run_id || response.job_id) {
                    const pending = await resolvePendingAITask(effectiveRequestId, response);
                    if (pending) {
                        setPendingTaskState({ ...pending, sessionKey });
                        deferredAsync = true;
                    } else {
                        clearPendingTaskForRequest(effectiveRequestId);
                        deferredAsync = false;
                    }
                } else {
                    deferredAsync = true;
                }
            } else {
                // Synchronous response (e.g. handleAgentViewControlMessage,
                // TryHandlePassthroughSlashCommand). Process immediately.
                clearResponseTimeout();
                flushStreamTokenBuffer(effectiveRequestId);
                const canMutateLocalHistory = isLocalRoundSession({ sessionKey });
                const explicitReset = canMutateLocalHistory && response.clear_ui && isExplicitHistoryResetCommand(outgoingText);
                if (explicitReset) {
                    // Clear messages completely (same as the clear button) so the
                    // welcome/guide page reappears after /clear, /new, /reset.
                    const nextBoundary = AI_ASSISTANT_CONTEXT_BOUNDARY_END;
                    if (persistTimerRef.current) {
                        clearTimeout(persistTimerRef.current);
                        persistTimerRef.current = null;
                    }
                    latestMessagesRef.current = [];
                    lastPersistedPayloadRef.current = null;
                    contextBoundaryMessageIDRef.current = nextBoundary;
                    persistContextBoundaryMessageID(nextBoundary);
                    persistUIState([], latestPromptsRef.current, nextBoundary);
                    legacyClearAIAssistantUIState();
                    clearTransientProgress();
                    setMessages([]);
                    // Dismiss any visible agent view (including workflow forms).
                    forceResetAgentViewForActiveSession();
                } else {
                    setMessages(prev => resolveSendResult(prev, assistantMessageId, effectiveRequestId, response, preferences));
                    if (canMutateLocalHistory && response.clear_ui) {
                        contextBoundaryMessageIDRef.current = userMsg.id;
                        persistContextBoundaryMessageID(userMsg.id);
                        clearTransientProgress();
                    }
                }
                clearPendingTaskForRequest(effectiveRequestId);
            }
        } catch (err: any) {
            clearResponseTimeout();
            resetStreamTokenBuffer(requestId);
            const currentRound = activeRoundRef.current;
            if (currentRound.generation !== generation || currentRound.phase === 'idle') {
                forgetInFlightRound(requestId);
                return true;
            }
            setMessages(prev => resolveSendResult(prev, assistantMessageId, requestId, null, preferences, err?.message || String(err)));
            clearPendingTaskForRequest(requestId);
        } finally {
            if (!deferredAsync) {
                clearResponseTimeout();
                resetStreamTokenBuffer(cleanupRequestId);
                forgetInFlightRound(cleanupRequestId);
                finalizeRound(generation);
            }
        }
        return true;
    }, [clearPendingTaskForRequest, clearTransientProgress, finalizeRound, flushStreamTokenBuffer, forgetInFlightRound, preferences, rememberInFlightRound, replaceInFlightRoundRequestId, resetActiveRound, resetStreamTokenBuffer, setRoundState, startResponseTimeout, stopResponseTimeout, uiLang, waitForForegroundIdle]);

    const optionsForActiveSession = useCallback((options?: SendMessageOptions): SendMessageOptions | undefined => {
        const explicitProjectPath = typeof options?.project_path === 'string' ? options.project_path.trim() : '';
        if (explicitProjectPath) return options;
        const explicitExpertId = typeof options?.expert_id === 'string' ? options.expert_id.trim() : '';
        if (explicitExpertId) return options;
        const isSessionScopedAction = !!options && (
            options.uiAction === true
            || !!options.resumeSlotID
            || options.startNewTask === true
            || !!options.dismissSlotID
            || !!options.resumeSessionID
            || !!options.dismissRecoverableSessionID
            || options.markConfirmationRunning === true
        );
        if (!isSessionScopedAction) return options;
        const activeSessionKey = activeSessionKeyForEvents();
        const activeExpertId = expertIdFromSessionKey(activeSessionKey);
        if (activeExpertId) {
            const taskPath = projectPathFromSessionKey(activeSessionKey);
            const routed: SendMessageOptions = { ...(options || {}), expert_id: activeExpertId };
            if (taskPath) routed.project_path = taskPath;
            return routed;
        }
        const activeProjectPath = projectPathFromSessionKey(activeSessionKey);
        if (!activeProjectPath) return options;
        return { ...(options || {}), project_path: activeProjectPath };
    }, [activeSessionKeyForEvents]);

    const sendMessage = useCallback((text: string, options?: SendMessageOptions): Promise<boolean> => {
        const outgoingText = text.trim();
        if (outgoingText === "") return Promise.resolve(false);
        const routedOptions = optionsForActiveSession(options);
        const sessionKey = deriveSendSessionKey(routedOptions);
        const previousTail = foregroundSendTailsBySessionRef.current.get(sessionKey) || Promise.resolve(true);
        const run = previousTail
            .catch(() => true)
            .then(() => sendMessageNow(outgoingText, routedOptions));
        foregroundSendTailsBySessionRef.current.set(sessionKey, run.catch(() => false));
        foregroundSendTailRef.current = run.catch(() => false);
        return run;
    }, [optionsForActiveSession, sendMessageNow]);

    // Teammate bots report through the Go multibot inbox. An idle main bot
    // still answers, but that turn is not a workbench send: no transcript
    // row, no local round, and no recent_messages from the guide. The person
    // reads the report in the primary bot chat.
    useEffect(() => {
        const off = subscribeEvent('multibot-wake', (payload: unknown) => {
            const wake = (payload || {}) as { prompt?: string };
            const prompt = typeof wake.prompt === 'string' ? wake.prompt.trim() : '';
            if (!prompt) return;
            const requestId = createTeammateWakeRequestID();
            void SendAIAssistantMessage({ text: prompt, request_id: requestId } as main.AIAssistantSendRequest).catch(() => {});
        });
        return off;
    }, []);

    const sendMessageInBackground = useCallback(async (text: string) => {
        // Callers are responsible for embedding file paths into `text` before calling here.
        const outgoingText = text.trim();
        const sessionKey = 'desktop-user';
        if (outgoingText === "" || !isSessionIdle(sessionKey)) return;

        const generation = activeRoundRef.current.generation + 1;
        setRoundState({
            generation,
            phase: 'requesting',
            assistantMessageId: null,
            requestId: '',
            sessionKey,
        });

        try {
            const response = await StartAIAssistantBackgroundTask({
                text: outgoingText,
                force_background: true,
            }) as StartAIAssistantBackgroundTaskResult;
            const sessionID = resolveBackgroundSessionID(response);
            if (!response?.accepted || !sessionID) {
                throw new Error(response?.error || 'failed to start background task');
            }
            const launchResult: AIAssistantBackgroundLaunchResult = {
                sessionID,
                jobID: resolveBackgroundJobID(response) || undefined,
                runID: resolveBackgroundRunID(response) || undefined,
            };
            setMessages(prev => appendBackgroundLaunchMessages(prev, outgoingText, launchResult, sessionKey));
            await refreshSessionsOnlyRef.current?.();
        } catch (err: any) {
            setMessages(prev => [...prev, createUserMessage(outgoingText, sessionKey), createErrorMessage(err?.message || String(err), sessionKey)]);
        } finally {
            finalizeRound(generation);
        }
    }, [finalizeRound, isSessionIdle, setRoundState]);

    // sendBtwMessage sends a /btw side query via a dedicated backend binding.
    // Unlike sendMessage, this does NOT check activeRound.phase - it can run
    // while the main agent loop is active. It does NOT affect activeRound state,
    // so the main loop's streaming/progress continues uninterrupted.
    //
    // The result is appended as a pair of user+assistant messages to the chat.
    // Streaming tokens arrive on "ai-btw-token" events (separate from the main
    // "ai-assistant-token" channel).
    const sendBtwMessage = useCallback(async (query: string) => {
        const trimmedQuery = query.trim();
        const sessionKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user');
        if (!trimmedQuery) {
            // Show usage help as a local message - no backend call needed.
            setMessages(prev => [...prev,
                { id: nextId(), role: 'user' as const, kind: 'btwQuery' as const, content: '/btw', sessionKey, timestamp: Date.now() },
                { id: nextId(), role: 'assistant' as const, content: 'Usage: /btw <query>\n\nExamples:\n  /btw latest Go changes\n  /btw React 19 major changes\n  /btw what framework does this project use?', sessionKey, timestamp: Date.now() },
            ]);
            return;
        }

        const requestId = `btw-${Date.now()}`;
        const userMsgId = nextId();
        const assistantMsgId = nextId();

        // Add user message and placeholder immediately.
        const userMsg: ChatMessage = {
            id: userMsgId,
            role: 'user',
            // A side query beside the work, not the round's request. The kind
            // is what keeps it out of the goal row — the text alone cannot
            // tell it apart from a /btw the person sent as a real request.
            kind: 'btwQuery',
            content: '/btw ' + trimmedQuery,
            sessionKey,
            timestamp: Date.now(),
        };
        const placeholderMsg: ChatMessage = {
            id: assistantMsgId,
            role: 'assistant',
            content: '',
            requestId,
            sessionKey,
            timestamp: Date.now(),
        };
        latestMessagesRef.current = [...latestMessagesRef.current, userMsg, placeholderMsg];
        setMessages(prev => [...prev, userMsg, placeholderMsg]);

        // Listen for streaming tokens on the /btw-specific channel. The first
        // token still paints immediately; later tokens share a 80ms coalesced
        // flush (same cadence as the main chat loop) so a fast burst does not
        // re-render per event. The final/error writes flush the tail first,
        // so message order and text stay byte-identical.
        const appendBtwToken = (messages: ChatMessage[], delta: string): ChatMessage[] => messages.map(m =>
            m.id === assistantMsgId ? { ...m, content: m.content + delta } : m
        );
        const publishBtwToken = (delta: string) => {
            latestMessagesRef.current = appendBtwToken(latestMessagesRef.current, delta);
            setMessages(prev => appendBtwToken(prev, delta));
        };
        const replaceBtwContent = (content: string) => {
            const apply = (messages: ChatMessage[]): ChatMessage[] => messages.map(m => {
                if (m.id !== assistantMsgId) return m;
                noteNonAppendStreamText(m, { content });
                return { ...m, content };
            });
            latestMessagesRef.current = apply(latestMessagesRef.current);
            setMessages(prev => apply(prev));
        };
        const tokenCoalescer = createStreamCoalescer<string, string>({
            onFlush: (_key, deltas) => {
                const joined = visibleAppendedChatText(deltas.join(''));
                if (joined) publishBtwToken(joined);
            },
        });
        sideStreamCoalescersRef.current.add(tokenCoalescer);
        const tokenHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (event?.request_id !== requestId) return;
            const delta = visibleAppendedChatText(event?.text || '');
            if (!delta) return;
            if (tokenCoalescer.push(requestId, delta)) publishBtwToken(delta);
        };
        const progressHandler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (event?.request_id !== requestId) return;
            // Progress is informational; the streaming tokens provide real-time feedback.
        };

        const offBtwToken = subscribeEvent("ai-btw-token", tokenHandler);
        const offBtwProgress = subscribeEvent("ai-btw-progress", progressHandler);

        try {
            const response = await SendBtwQuery(trimmedQuery, requestId) as any;
            const finalText = visibleAppendedChatText(String(response?.text || ''))
                || visibleAppendedChatText(String(response?.error || ''))
                || '查询失败';
            // Replace placeholder content with the final result.
            // If streaming already populated content, the final text is authoritative.
            tokenCoalescer.flush(requestId);
            replaceBtwContent(finalText);
        } catch (err: any) {
            tokenCoalescer.flush(requestId);
            replaceBtwContent(`ERROR /btw 查询失败: ${err?.message || String(err)}`);
        } finally {
            offBtwToken();
            offBtwProgress();
            tokenCoalescer.dispose();
            sideStreamCoalescersRef.current.delete(tokenCoalescer);
        }
    }, [activeSessionKeyForEvents]);

    const browseFile = useCallback(async () => {
        const sessionKey = activeSelectedFilesSessionKeyRef.current;
        const revision = selectedFilesRevision(sessionKey);
        try {
            const selected = await SelectAIAssistantFiles();
            if (!selected || selected.length === 0) return; // User cancelled or no files selected
            const validPaths = selected.filter(p => p && p.trim());
            // Do not resurrect a picker result after its originating session was
            // cleared or forgotten while the native dialog was open.
            if (validPaths.length > 0 && selectedFilesRevision(sessionKey) === revision) {
                addSelectedFiles(validPaths, sessionKey);
            }
        } catch (err) {
            console.error('Failed to select files:', err);
        }
    }, [addSelectedFiles, selectedFilesRevision]);

    const clearSelectedFile = useCallback(() => {
        setSelectedFiles([]);
    }, [setSelectedFiles]);

    const clearHistory = useCallback(async () => {
		bumpSessionResetEpoch(activeSessionKeyForEvents() || 'desktop-user');
        stopAllResponseTimeouts();
        resetAllStreamTokenBuffers();
        resetActiveRound();
        setPendingTaskState(null);
        pendingTasksByRequestRef.current.clear();
        setPendingTaskVersion(version => version + 1);
        setSelectedFiles([]);
        // Unconditionally dismiss any visible agent view (including workflow forms)
        // so the right-side panel does not survive a session clear.
        // Only clear the active session's agentView — other tabs retain theirs.
        // Advance the lifecycle sequence so any in-flight stale events from
        // before the clear are rejected by acceptAgentViewSequence.
        forceResetAgentViewForActiveSession();
        if (persistTimerRef.current) {
            clearTimeout(persistTimerRef.current);
            persistTimerRef.current = null;
        }
        latestMessagesRef.current = [];
        lastPersistedPayloadRef.current = null;
        persistOnUnmountRef.current = false;
        forgottenEventSessionsRef.current.set(normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user'), Date.now());
        foregroundSendTailRef.current = Promise.resolve(true);
        foregroundSendTailsBySessionRef.current.clear();
        inFlightRoundsByRequestRef.current.clear();
        // Only this clear's session stops being busy. Another task's hidden
        // continuation is still running and must keep its row in 进行中.
        forgetOffscreenLiveRoundsForSession(activeSessionKeyForEvents() || 'desktop-user');
        contextBoundaryMessageIDRef.current = null;
        persistContextBoundaryMessageID(null);
        legacyClearAIAssistantUIState();
        setMessages([]);
        strippedCodingStatusReasoningRef.current.clear();
        setDraftInputValue("");
        clearTransientProgress();
        latestNewsPayloadRef.current = '[]';
        scrollOnNextNewsRef.current = true;
        doFetchNews();
        try {
            await ClearAIAssistantUIState();
            // Use session-aware clear so that project tab workflows (V1/V2)
            // are properly cancelled. The backend resolves the session key to
            // the correct per-user owner ID and cancels the active agent loop,
            // clears conversation memory, and resets all session state including
            // active workflows.
            const sessionKey = activeSessionKeyForEvents() || 'desktop-user';
            await ClearAIAssistantHistoryForSession(sessionKey);
            const saved = await persistUIState([], latestPromptsRef.current, null);
            if (saved) {
                lastPersistedPayloadRef.current = serializePersistedMessages([]);
                lastPersistedPromptsPayloadRef.current = JSON.stringify(latestPromptsRef.current);
            }
        } catch (_) {
        } finally {
            persistOnUnmountRef.current = true;
        }
    }, [activeSessionKeyForEvents, bumpSessionResetEpoch, clearTransientProgress, doFetchNews, forgetOffscreenLiveRoundsForSession, persistUIState, resetActiveRound, resetAllStreamTokenBuffers, setSelectedFiles, stopAllResponseTimeouts]);

    const recordSubmittedPrompt = useCallback((prompt: string, attachments?: PromptHistoryAttachment[]) => {
        setPromptHistory(prev => appendPromptHistory(prev, prompt, attachments));
    }, []);

    const executeAction = useCallback(async (
        command: string,
        routeOptions?: AIAssistantActionRouteOptions,
    ) => {
        const sendActionMessage = (text: string, options: SendMessageOptions): Promise<boolean> =>
            sendMessage(text, { ...options, ...routeOptions });
        // Handle critical-risk skill installation confirmation responses.
        const criticalConfirmMatch = command.match(/^__resolve_critical_confirm__\s+(\S+)\s+(confirm|reject)(?:\s+(\S+))?$/);
        if (criticalConfirmMatch) {
            const confirmID = criticalConfirmMatch[1] || '';
            const confirmed = criticalConfirmMatch[2] === 'confirm';
            const commandLang = criticalConfirmMatch[3] || '';
            // Remove buttons from the confirmation message immediately so the
            // user sees their click was registered. This is the standard UI
            // pattern for one-shot action buttons.
            setMessages(prev => prev.map(m => {
                if (!m.actions?.some(a => a.command.includes(confirmID))) return m;
                const feedbackLang = commandLang || inferCriticalConfirmLangFromMessage(m);
                return { ...m, actions: undefined, content: m.content + criticalConfirmFeedback(feedbackLang, confirmed) };
            }));
            try {
                await ResolveCriticalConfirm(confirmID, confirmed);
            } catch (err: any) {
                // Backend returned an error (e.g. confirmation expired).
                // Show the error to the user.
                setMessages(prev => [...prev, createErrorMessage(err?.message || String(err), activeSessionKeyForEvents() || 'desktop-user')]);
            }
            return;
        }
        const executionConfirmMatch = command.match(/^__confirm_execution__\s+(\S+)$/);
        if (executionConfirmMatch) {
            const cardId = executionConfirmMatch[1] || '';
            const action = findLatestConfirmationAction(latestMessagesRef.current, command);
            const sent = await sendActionMessage(command, {
                uiAction: true,
                displayText: localizedExecutionActionText(command, action?.label, uiLang),
                markConfirmationRunning: true,
            });
            if (sent) {
                // Terminal status for credential cards ('running' from
                // markConfirmationRunning is only intermediate). Plan
                // confirmations are untouched — the helper filters by
                // taskType. A backend "expired" reply still renders its own
                // text; only the card badge is optimistic here.
                setMessages(prev => setCredentialCardStatusInMessages(prev, 'confirmed', cardId));
            }
            return sent;
        }
        const executionCancelMatch = command.match(/^__cancel_execution__\s+(\S+)$/);
        if (executionCancelMatch) {
            const cardId = executionCancelMatch[1] || '';
            const action = findLatestConfirmationAction(latestMessagesRef.current, command);
            const sent = await sendActionMessage(command, {
                uiAction: true,
                displayText: localizedExecutionActionText(command, action?.label, uiLang),
            });
            if (sent) {
                // Terminal status: without this the card stayed 'pending'
                // forever and hasPendingCredentialCard kept skipping the
                // wait-for-idle discipline for the rest of the session.
                setMessages(prev => setCredentialCardStatusInMessages(prev, 'cancelled', cardId));
            }
            return sent;
        }
        const legacyConfirmationAction = findLatestConfirmationAction(latestMessagesRef.current, command);
        if (isConfirmationApprovalAction(legacyConfirmationAction)) {
            return sendActionMessage(command, { uiAction: true, displayText: legacyConfirmationAction?.label || command, markConfirmationRunning: true });
        }
        const traceMatch = command.match(/^__view_trace__\s+(\S+)$/);
        if (traceMatch) {
            const runID = traceMatch[1]?.trim() || '';
            if (!runID) return;
            try {
                const view = await GetAIAssistantTrace(runID) as AIAssistantTraceView;
                setMessages(prev => [...prev, createTraceMessage(buildTraceDetailMessage(view, runID), buildTraceDetailFields(view, runID), activeSessionKeyForEvents() || 'desktop-user')]);
            } catch (err: any) {
                setMessages(prev => [...prev, createErrorMessage(err?.message || String(err), activeSessionKeyForEvents() || 'desktop-user')]);
            }
            return;
        }
        const resumeMatch = command.match(/^__resume_unfinished__\s+(\S+)$/);
        if (resumeMatch) {
            const slotID = resumeMatch[1]?.trim() || '';
            setMessages(prev => markUnfinishedSlotResumed(removeActionCommandFromMessages(prev, command), slotID));
            const resumeText = localizeText(uiLang, "Continue previous unfinished task", "\u7ee7\u7eed\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1", "\u7e7c\u7e8c\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52d9");
            return sendActionMessage(resumeText, {
                resumeSlotID: slotID,
                uiAction: true,
                displayText: resumeText,
            });
        }
        // Backward compat: __start_new_task__ is no longer emitted by the
        // backend (merged into __dismiss_unfinished__), but keep the handler
        // in case older backend versions are still in use.
        if (command === '__start_new_task__') {
            setMessages(prev => markUnfinishedSlotDismissed(prev, ''));
            const startNewText = localizeText(uiLang, "Start a new task", "\u5f00\u59cb\u4e00\u4e2a\u65b0\u4efb\u52a1", "\u958b\u59cb\u4e00\u500b\u65b0\u4efb\u52d9");
            return sendActionMessage(startNewText, {
                startNewTask: true,
                uiAction: true,
                displayText: startNewText,
            });
        }
        const dismissMatch = command.match(/^__dismiss_unfinished__\s+(\S+)$/);
        if (dismissMatch) {
            // The external-delivery review puts this command on the assistant
            // bubble, not on a slot card. Leave it in place and a later click
            // starts another new task and clears the conversation that followed.
            setMessages(prev => markUnfinishedSlotDismissed(removeActionCommandFromMessages(prev, command), dismissMatch[1]?.trim() || ''));
            const dismissText = localizeText(uiLang, "Dismiss previous unfinished task", "\u5ffd\u7565\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1", "\u5ffd\u7565\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52d9");
            return sendActionMessage(dismissText, {
                dismissSlotID: dismissMatch[1]?.trim() || '',
                startNewTask: true,
                uiAction: true,
                displayText: dismissText,
            });
        }
        const resumeSessionMatch = command.match(/^__resume_session__\s+(\S+)$/);
        if (resumeSessionMatch) {
            setMessages(prev => removeActionCommandFromMessages(prev, command));
            const resumeSessionText = localizeText(uiLang, "Resume session", "\u6062\u590d\u4f1a\u8bdd", "\u6062\u5fa9\u6703\u8a71");
            return sendActionMessage(resumeSessionText, {
                resumeSessionID: resumeSessionMatch[1]?.trim() || '',
                uiAction: true,
                displayText: resumeSessionText,
            });
        }
        const dismissSessionMatch = command.match(/^__dismiss_recoverable_session__\s+(\S+)$/);
        if (dismissSessionMatch) {
            setMessages(prev => removeActionCommandFromMessages(prev, command));
            const dismissSessionText = localizeText(uiLang, "Dismiss session", "\u5ffd\u7565\u4f1a\u8bdd", "\u5ffd\u7565\u6703\u8a71");
            return sendActionMessage(dismissSessionText, {
                dismissRecoverableSessionID: dismissSessionMatch[1]?.trim() || '',
                uiAction: true,
                displayText: dismissSessionText,
            });
        }
        const recordPostMatch = command.match(/^__record_post__\s+(\S+)$/);
        if (recordPostMatch) {
            const action = recordPostMatch[1];
            const displayLabels: Record<string, string> = {
                minutes: localizeText(uiLang, "Transcribe + meeting minutes", "转写并生成会议纪要", "轉寫並生成會議紀要"),
                transcribe: localizeText(uiLang, "Transcribe only", "仅转写文字", "僅轉寫文字"),
                keep_only: localizeText(uiLang, "Keep audio only", "不做处理", "不做處理"),
            };
            setMessages(prev => disableActionsForCommand(prev, command));
            return sendActionMessage(command, { uiAction: true, displayText: displayLabels[action] || command });
        }
        const workflowReviewMatch = command.match(/^__wf_review__\s+(\S+)$/);
        if (workflowReviewMatch) {
            const action = workflowReviewMatch[1];

            // "补充修改意见": pure frontend action — focus input box, don't send message
            if (action === 'supplement_focus') {
                setMessages(prev => disableActionsForCommand(prev, command));
                return;
            }

            // "中止": requires user confirmation before sending
            if (action === 'abort') {
                const confirmTitle = localizeText(uiLang,
                    "Abort current workflow?",
                    "\u4e2d\u6b62\u5f53\u524d\u5de5\u4f5c\u6d41\uff1f",
                    "\u4e2d\u6b62\u7576\u524d\u5de5\u4f5c\u6d41\uff1f",
                );
                const confirmMsg = localizeText(uiLang,
                    "Are you sure you want to abort the current workflow?\n\nAll progress will be lost and you'll need to start over.",
                    "\u786e\u5b9a\u8981\u4e2d\u6b62\u5f53\u524d\u5de5\u4f5c\u6d41\u5417\uff1f\n\n\u4e2d\u6b62\u540e\u5f53\u524d\u8fdb\u5ea6\u5c06\u88ab\u6e05\u9664\uff0c\u65e0\u6cd5\u7ee7\u7eed\uff0c\u53ea\u80fd\u91cd\u65b0\u53d1\u8d77\u3002",
                    "\u78ba\u5b9a\u8981\u4e2d\u6b62\u7576\u524d\u5de5\u4f5c\u6d41\u55ce\uff1f\n\n\u4e2d\u6b62\u5f8c\u7576\u524d\u9032\u5ea6\u5c07\u88ab\u6e05\u9664\uff0c\u7121\u6cd5\u7e7c\u7e8c\uff0c\u53ea\u80fd\u91cd\u65b0\u767c\u8d77\u3002",
                );
                const confirmed = await showConfirm(confirmMsg, confirmTitle, {
                    confirmText: localizeText(uiLang, "Abort", "\u4e2d\u6b62", "\u4e2d\u6b62"),
                    cancelText: localizeText(uiLang, "Cancel", "\u53d6\u6d88", "\u53d6\u6d88"),
                    confirmVariant: 'danger',
                });
                if (!confirmed) {
                    return; // user cancelled — buttons stay clickable
                }
                setMessages(prev => disableActionsForCommand(prev, command));
                const displayText = localizeText(uiLang, "Abort workflow", "中止工作流", "中止工作流");
                return sendActionMessage(command, { uiAction: true, displayText });
            }

            // "confirm": send to backend for fast-path processing
            const displayLabels: Record<string, string> = {
                confirm: localizeText(uiLang, "Confirm and proceed", "确认并推进", "確認並推進"),
            };
            setMessages(prev => disableActionsForCommand(prev, command));
            return sendActionMessage(command, { uiAction: true, displayText: displayLabels[action] || command });
        }
        const workflowChoiceMatch = command.match(/^__workflow_choice__\s+(complex|simple|coding_subagent|remote_coding_subagent|skip|direct|alt_\S+)\s+(\S+)$/);
        if (workflowChoiceMatch) {
            const choice = workflowChoiceMatch[1];
            const choiceLabels: Record<string, string> = {
                complex: localizeText(uiLang, "Enter workflow", "\u8fdb\u5165\u5de5\u4f5c\u6d41", "\u9032\u5165\u5de5\u4f5c\u6d41"),
                // Legacy labels for historical choice buttons (templates removed).
                simple: localizeText(uiLang, "Simple coding (legacy)", "\u7b80\u5355\u7f16\u7a0b\uff08\u5df2\u4e0b\u7ebf\uff09", "\u7c21\u55ae\u7de8\u7a0b\uff08\u5df2\u4e0b\u7dda\uff09"),
                coding_subagent: localizeText(uiLang, "Quick coding (legacy)", "\u7b80\u5316\u7f16\u7a0b\uff08\u5df2\u4e0b\u7ebf\uff09", "\u7c21\u5316\u7a0b\u5f0f\uff08\u5df2\u4e0b\u7dda\uff09"),
                remote_coding_subagent: localizeText(uiLang, "Remote coding (legacy)", "\u8fdc\u7a0b\u7f16\u7a0b\uff08\u5df2\u4e0b\u7ebf\uff09", "\u9060\u7aef\u7a0b\u5f0f\uff08\u5df2\u4e0b\u7dda\uff09"),
                skip: localizeText(uiLang, "Direct processing", "\u76f4\u63a5\u5904\u7406", "\u76f4\u63a5\u8655\u7406"),
                direct: localizeText(uiLang, "Direct processing", "\u76f4\u63a5\u5904\u7406", "\u76f4\u63a5\u8655\u7406"),
            };
            // alt_<type> choices from disambiguation panel: display as "进入工作流"
            const displayText = choice.startsWith('alt_')
                ? localizeText(uiLang, "Enter workflow", "\u8fdb\u5165\u5de5\u4f5c\u6d41", "\u9032\u5165\u5de5\u4f5c\u6d41")
                : (choiceLabels[choice] || command);
            // Persistently disable buttons so they stay grey across re-renders.
            // Remove ALL actions from the message (not just the clicked one)
            // because these are mutually exclusive choice buttons.
            setMessages(prev => disableActionsForCommand(prev, command));
            return sendActionMessage(command, { uiAction: true, displayText });
        }
        // Persistently disable action buttons after click. Component-local
        // firedIndex state may be lost on re-render; removing actions from the
        // message ensures buttons remain disabled even if React re-mounts the
        // ActionButtons component.
        // Remove ALL actions from the containing message — action buttons are
        // one-shot (mutually exclusive choices or single confirm/cancel).
        setMessages(prev => disableActionsForCommand(prev, command));
        if (command === "confirm" || command === "cancel") {
            const displayText = command === "confirm"
                ? localizeText(uiLang, "Confirm", "\u786e\u8ba4", "\u78ba\u8a8d")
                : localizeText(uiLang, "Cancel", "\u53d6\u6d88", "\u53d6\u6d88");
            return sendActionMessage(command, { uiAction: true, displayText });
        }
        return sendActionMessage(command, { uiAction: true });
    }, [activeSessionKeyForEvents, sendMessage, showConfirm, uiLang]);

    useEffect(() => {
        const handler = (payload: unknown) => {
            const event = normalizeStreamEvent(payload);
            if (isTeammateWakeRequestID(event.request_id)) return;
            touchOffscreenLiveRound(event.request_id);
            let currentRound = activeRoundRef.current;
            const recoveredRound = recoverGoalContinuationRound(event);
            if (recoveredRound && activeRoundRef.current.requestId === recoveredRound.requestId) {
                currentRound = recoveredRound;
            }
            const activeSessionKey = activeSessionKeyForEvents();
            const progressText = event.text || (typeof payload === 'string' ? payload : '');
            if (!progressText) return;
            const progressEvent = event.text === progressText ? event : { ...event, text: progressText };
            const detachedRound = event.request_id ? inFlightRoundsByRequestRef.current.get(event.request_id) : undefined;
            const matchesActiveRound = matchesActiveProgressRequest(currentRound, progressEvent);
            const matchesDetachedRound = !!detachedRound && !matchesActiveRound && matchesActiveProgressRequest(detachedRound, progressEvent);
            const eventSessionKey = normalizeRuntimeSessionKey(event.session_key || '');
            const hasExplicitEventSession = !!String(event.session_key || '').trim();
            const eventTargetsActiveRound = hasExplicitEventSession && normalizeRuntimeSessionKey(currentRound.sessionKey || 'desktop-user') === eventSessionKey;
            const sessionRound = hasExplicitEventSession
                ? (eventTargetsActiveRound ? null : findInFlightRoundBySession(eventSessionKey))
                : null;
            const matchesSessionRound = !!sessionRound && sessionRound.phase !== 'idle' && !event.request_id;
            const matchesPendingSession = hasExplicitEventSession && !event.request_id && !eventTargetsActiveRound && !!findPendingTaskBySession(eventSessionKey, currentRound.sessionKey || 'desktop-user');
            if (!matchesDetachedRound && !matchesSessionRound && !matchesPendingSession && !matchesActiveProgressActivity(currentRound, progressEvent, activeSessionKey)) {
                noteOffscreenLiveRoundTool(event.request_id, progressText);
                return;
            }
            // Reset the sliding-window activity timeout - backend is alive.
            if (matchesDetachedRound) resetResponseTimeoutForRound(detachedRound);
            else if (matchesSessionRound) resetResponseTimeoutForRound(sessionRound);
            else resetResponseTimeoutForActiveRound();
            if (shouldHideProgressText(progressText)) {
                return;
            }
            const progressSessionKey = normalizeRuntimeSessionKey(
                (matchesDetachedRound ? detachedRound?.sessionKey : undefined)
                || (matchesSessionRound ? sessionRound?.sessionKey : undefined)
                || (matchesPendingSession ? eventSessionKey : undefined)
                || currentRound.sessionKey
                || activeSessionKey,
            );
            // Status milestones belong to the answer's thinking panel, not the
            // separate transient activity feed. Other agent/tool events retain
            // their existing activity-feed behaviour.
            const isStatusProgress = isThinkingStatusProgress(progressText);
            const isCodingProgress = isCodingAgentProgressContent(progressText);
            const progressRound = matchesDetachedRound ? detachedRound : (matchesSessionRound ? sessionRound || undefined : currentRound);
            // A tool or status line is a later transport event. Publish tokens
            // that already arrived so the thought owns its sequence before the
            // duplicate check, and the tool is not painted in front of that thought.
            if (progressRound?.requestId) flushStreamTokenBuffer(progressRound.requestId);
            const sessionHasCodingTrail = isCodingProgress
                || (progressMessagesBySessionRef.current.get(progressSessionKey) || [])
                    .some((message) => isCodingAgentProgressContent(message.content || ''));
            const assistantId = progressRound?.assistantMessageId || '';
            const knownAssistant = assistantId
                ? messagesRef.current.find((message) => message.id === assistantId)
                : undefined;
            const tryEmbedToolCall = !isStatusProgress && !isCodingProgress && !sessionHasCodingTrail
                && !!assistantId && isTranscriptToolCallText(progressText);
            // Once the call is on the assistant message, keeping a tray copy
            // spends one of the three live slots on a row the transcript already shows.
            const embedWillLand = tryEmbedToolCall
                && !!knownAssistant
                && knownAssistant.role === 'assistant'
                && !knownAssistant.codingTimeline?.length;
            if (embedWillLand) {
                // The tool card lands on the assistant message, so this line
                // never enters the tray. The model-wait row still has to leave:
                // appendProgressText is what retires it, and this path skips that.
                const current = progressMessagesBySessionRef.current.get(progressSessionKey) || [];
                const withoutRetry = current.filter((message) => !isLLMRetryProgressRow(message));
                if (withoutRetry.length !== current.length) {
                    progressMessagesBySessionRef.current.set(progressSessionKey, withoutRetry);
                    progressTailBySessionRef.current.delete(progressSessionKey);
                    if (activeProgressSessionKeyRef.current === progressSessionKey) {
                        setProgressMessages(withoutRetry);
                    }
                }
            } else if (!isStatusProgress) {
                appendProgressForSession(progressSessionKey, progressText);
            }
            if (tryEmbedToolCall) {
                // Flush text that already arrived so the call sits after that sentence,
                // not in the middle of a token batch that has not been painted yet.
                if (progressRound?.requestId) flushStreamTokenBuffer(progressRound.requestId);
                setMessages(prev => updateMessageById(prev, assistantId, message => appendAssistantToolCall(message, progressText)));
            }
            if (isCodingProgress && assistantId && !strippedCodingStatusReasoningRef.current.has(assistantId)) {
                setMessages(prev => updateMessageById(prev, assistantId, message => {
                    strippedCodingStatusReasoningRef.current.add(assistantId);
                    if (message.role !== 'assistant' || !reasoningHasCodingStatusMilestone(message.reasoning || '')) return message;
                    const nextReasoning = stripCodingWorkbenchStatusReasoning(message.reasoning || '');
                    if (nextReasoning === (message.reasoning || '')) return message;
                    return { ...message, reasoning: nextReasoning };
                }));
            }
            if (!(isStatusProgress && sessionHasCodingTrail)) {
                appendProgressToRoundReasoning(progressRound, progressText);
            }
            if (isCodingProgress) {
                appendCodingProgressToRound(progressRound, progressText, event.sequence);
            }
        };
        viewerPaintRef.current.progress = handler;
        const offProgress = subscribeEvent(PROGRESS_EVENT, (payload: unknown) => {
            if (viewerOwnsRaw(payload)) return;
            handler(payload);
        });
        return () => {
            offProgress();
        };
    }, [activeSessionKeyForEvents, appendCodingProgressToRound, appendProgressForSession, appendProgressToRoundReasoning, findInFlightRoundBySession, findPendingTaskBySession, flushStreamTokenBuffer, noteOffscreenLiveRoundTool, recoverGoalContinuationRound, resetResponseTimeoutForActiveRound, resetResponseTimeoutForRound, touchOffscreenLiveRound]);

    useEffect(() => {
        const off = subscribeEvent('viewer-event', (payload: unknown) => {
            if (!isViewerReducerEnabled()) return;
            const event = parseViewerEvent(payload);
            if (!event || !acceptViewerEventForPanel(event)) return;
            const legacy = legacyFromViewerEvent(event);
            if (!legacy || legacy.kind === 'workbench') return;
            const paint = viewerPaintRef.current;
            if (legacy.kind === 'token') {
                const requestId = String(legacy.payload.request_id || '');
                const activeId = activeRoundRef.current.requestId;
                const detached = !!requestId && inFlightRoundsByRequestRef.current.has(requestId);
                if (requestId && requestId !== activeId && !detached && paint.card) {
                    const kind = event.replace === true ? 'final' : 'token';
                    const pieceText = typeof legacy.payload.text === 'string' ? legacy.payload.text : '';
                    paint.card({ ...legacy.payload, kind, text: pieceText });
                    return;
                }
                paint.token?.(legacy.payload);
                return;
            }
            if (legacy.kind === 'round') paint.round?.(legacy.payload);
            else if (legacy.kind === 'new_round') paint.newRound?.(legacy.payload);
            else if (legacy.kind === 'stream_done') paint.streamDone?.(legacy.payload);
            else if (legacy.kind === 'progress') paint.progress?.(legacy.payload);
            else if (legacy.kind === 'response') paint.response?.(legacy.payload);
            else if (legacy.kind === 'card') paint.card?.(legacy.payload);
        });
        return () => off();
    }, []);

    useEffect(() => {
        const handler = (payload: unknown) => {
            const data = typeof payload === 'string' ? (() => {
                try { return JSON.parse(payload) as Record<string, unknown>; } catch { return null; }
            })() : (payload && typeof payload === 'object' ? payload as Record<string, unknown> : null);
            if (!data) return;
            const sessionKey = normalizeRuntimeSessionKey(String(data.session_key || data.owner_id || ''));
            const activeKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents());
            if (!isMatchingSessionEvent({ session_key: sessionKey }, activeKey || 'desktop-user')) {
                return;
            }
            const status = String(data.status || '').trim();
            const roundIndex = typeof data.round_index === 'number' ? data.round_index : 0;
            const maxRounds = typeof data.max_rounds === 'number' ? data.max_rounds : 0;
            const next = String(data.manager_next || '').trim();
            const text = `[Horizon] ${status || 'running'} ${roundIndex}/${maxRounds}${next ? ` next=${next}` : ''}`;
            appendProgressForSession(sessionKey || activeKey, text);
        };
        const offProjection = subscribeEvent(HORIZON_PROJECTION_EVENT, handler);
        return () => {
            offProjection();
        };
    }, [activeSessionKeyForEvents, appendProgressForSession]);

    useEffect(() => {
        // agent-view:lifecycle is the single source of truth for view state.
        // The legacy "agent-view" / "agent-view-clear" events are ignored when
        // lifecycle events are available, preventing double-setState on the same
        // render cycle. Legacy events are retained only for external consumers
        // that haven't migrated to the lifecycle protocol.
        let lifecycleActive = false;
        const acceptAgentViewSequence = (sessionKey: string, payload: unknown): boolean => {
            const normalizedSessionKey = normalizeRuntimeSessionKey(sessionKey);
            const seq = eventSequenceValue(payload);
            if (typeof seq !== 'number' || seq <= 0) return true;
            const currentSeq = agentViewLifecycleSeqBySessionRef.current.get(normalizedSessionKey) || 0;
            if (seq < currentSeq) {
                // Detect backend restart epoch jump. After restart, the backend
                // initializes seq from Unix seconds (~1.7B+). Normal stale events
                // have a gap of at most a few dozen (events emitted in one interaction).
                // A gap > 100 between cached seq and incoming seq is impossible in
                // normal operation — it indicates the sequences belong to different
                // epoch series (old frontend cache vs new backend epoch, or vice versa).
                const gap = currentSeq - seq;
                if (gap > 100) {
                    // Large gap — backend restarted with a new epoch. Reset cache.
                    logAIAssistantDiagnostic({ event: 'agentview_seq_epoch_reset', seq, currentSeq, gap, sessionKey: normalizedSessionKey });
                    agentViewLifecycleSeqBySessionRef.current.set(normalizedSessionKey, seq);
                    return true;
                }
                logAIAssistantDiagnostic({ event: 'agentview_seq_rejected_stale', seq, currentSeq, gap, sessionKey: normalizedSessionKey });
                return false;
            }
            agentViewLifecycleSeqBySessionRef.current.set(normalizedSessionKey, seq);
            return true;
        };
        const offView = subscribeEvent(AGENT_VIEW_EVENT, (payload: unknown) => {
            if (lifecycleActive) return; // lifecycle is authoritative
            const nextView = normalizeAgentView(payload);
            const sessionKey = agentViewSessionKey(nextView, activeSessionKeyForEvents());
            if (!acceptAgentViewSequence(sessionKey, payload)) return;
            adoptAgentViewSessionIfUnbound(sessionKey);
            if (nextView) {
                if (nextView.id?.startsWith('workflow:form:')) updateWorkflowFormViewForSession(sessionKey, nextView);
                else updateVisibleAgentViewForSession(sessionKey, nextView);
            }
        });
        const offClear = subscribeEvent(AGENT_VIEW_CLEAR_EVENT, (payload: unknown) => {
            if (lifecycleActive) return;
            const data = payload && typeof payload === 'object' ? payload as Record<string, unknown> : {};
            const event: AgentViewLifecyclePayload = {
                action: 'dismiss',
                view_id: typeof data.view_id === 'string' ? data.view_id : undefined,
                workflow_id: typeof data.workflow_id === 'string' ? data.workflow_id : undefined,
                workflow_phase: typeof data.workflow_phase === 'string' ? data.workflow_phase : undefined,
                workflow_user_id: typeof data.workflow_user_id === 'string' ? data.workflow_user_id : undefined,
            };
            const sessionKey = agentViewLifecycleSessionKey(event, activeSessionKeyForEvents());
            if (!acceptAgentViewSequence(sessionKey, payload)) return;
            adoptAgentViewSessionIfUnbound(sessionKey);
            updateVisibleAgentViewForSession(sessionKey, current => agentViewMatchesLifecycle(current, event) ? null : current);
            clearWorkflowFormAliasForView(event.view_id, sessionKey);
        });
        const offLifecycle = subscribeEvent(AGENT_VIEW_LIFECYCLE_EVENT, (payload: unknown) => {
            const event = normalizeAgentViewLifecycle(payload);
            if (!event) return;
            const sessionKey = agentViewLifecycleSessionKey(event, activeSessionKeyForEvents());
            if (!acceptAgentViewSequence(sessionKey, payload)) return;
            adoptAgentViewSessionIfUnbound(sessionKey);
            lifecycleActive = true;
            switch (event.action) {
                case "open":
                case "update":
                    if (event.view) {
                        if (event.view.id?.startsWith('workflow:form:')) updateWorkflowFormViewForSession(sessionKey, event.view);
                        else updateVisibleAgentViewForSession(sessionKey, event.view);
                    }
                    break;
                case "dismiss":
                    updateVisibleAgentViewForSession(sessionKey, current => agentViewMatchesLifecycle(current, event) ? null : current);
                    clearWorkflowFormAliasForView(event.view_id, sessionKey);
                    break;
                case "complete":
                    if (event.view) {
                        if (event.view.id?.startsWith('workflow:form:')) updateWorkflowFormViewForSession(sessionKey, event.view);
                        else updateVisibleAgentViewForSession(sessionKey, event.view);
                    } else {
                        updateVisibleAgentViewForSession(sessionKey, current => agentViewMatchesLifecycle(current, event) ? null : current);
                        clearWorkflowFormAliasForView(event.view_id, sessionKey);
                    }
                    break;
                case "error":
                    if (event.error) {
                        setMessages(prev => [...prev, createErrorMessage(event.error || "Task panel error", sessionKey)]);
                    }
                    break;
                case "submit":
                    break;
            }
        });
        return () => {
            offView();
            offClear();
            offLifecycle();
        };
    }, [activeSessionKeyForEvents, adoptAgentViewSessionIfUnbound, clearWorkflowFormAliasForView, updateVisibleAgentViewForSession, updateWorkflowFormViewForSession]);

    // Listen for critical-risk skill installation confirmation events from the backend.
    useEffect(() => {
        const handler = async (payload: unknown) => {
            if (!payload || typeof payload !== 'object') return;
            const data = payload as Record<string, unknown>;
            const confirmID = typeof data.confirm_id === 'string' ? data.confirm_id : '';
            const summary = typeof data.summary === 'string' ? data.summary : '';
            const eventLang = typeof data.lang === 'string' ? data.lang : '';
            const normalizedEventLang = eventLang.trim().toLowerCase();
            const actionPayload = Array.isArray(data.actions) ? data.actions as Array<Record<string, unknown>> : [];
            const eventIsHant = normalizedEventLang === 'zh-hant' || normalizedEventLang.startsWith('zh-hant-') || normalizedEventLang === 'zh-tw' || normalizedEventLang.startsWith('zh-tw-') || normalizedEventLang === 'zh-hk' || normalizedEventLang.startsWith('zh-hk-') || normalizedEventLang === 'zh-mo' || normalizedEventLang.startsWith('zh-mo-');
            const eventIsHans = normalizedEventLang === 'zh' || normalizedEventLang === 'zh-hans' || normalizedEventLang.startsWith('zh-hans-') || normalizedEventLang === 'zh-cn' || normalizedEventLang.startsWith('zh-cn-') || normalizedEventLang === 'zh-sg' || normalizedEventLang.startsWith('zh-sg-') || normalizedEventLang === 'chinese' || normalizedEventLang === 'cn';
            const fallbackConfirmLabel = eventIsHant ? '確認安裝' : eventIsHans ? '确认安装' : 'Confirm install';
            const fallbackRejectLabel = eventIsHant ? '拒絕安裝' : eventIsHans ? '拒绝安装' : 'Reject install';
            const fallbackEventLang = eventIsHant ? 'zh-Hant' : eventIsHans ? 'zh-Hans' : 'en';
            const confirmLabel = typeof actionPayload[0]?.label === 'string' ? actionPayload[0].label : fallbackConfirmLabel;
            const rejectLabel = typeof actionPayload[1]?.label === 'string' ? actionPayload[1].label : fallbackRejectLabel;
            if (!confirmID) return;
            // A chat card on desktop-user never appears on the task tab, so the
            // only outcome used to be a timeout and a rejected install.
            const title = eventIsHant ? '安全風險' : eventIsHans ? '安全风险' : 'Security risk';
            const confirmed = await showConfirm(summary || title, title, { confirmText: confirmLabel, cancelText: rejectLabel, dialogKey: confirmID });
            try {
                await ResolveCriticalConfirm(confirmID, confirmed);
            } catch {
                // The prompt timed out or was already answered.
            }
        };
        const offCriticalConfirm = subscribeEvent('critical-risk-confirm', handler);
        return () => {
            offCriticalConfirm();
        };
    }, [showConfirm]);

    // Listen for skill installation result events (success/failure feedback after
    // the user confirms or the async install completes).
    useEffect(() => {
        const handler = (payload: unknown) => {
            if (!payload || typeof payload !== 'object') return;
            const data = payload as Record<string, unknown>;
            const message = typeof data.message === 'string' ? data.message : '';
            if (!message) return;
            const msg: ChatMessage = {
                id: nextId(),
                role: 'assistant',
                content: message,
                sessionKey: 'desktop-user',
                timestamp: Date.now(),
            };
            setMessages(prev => [...prev, msg]);
        };
        const offSkillResult = subscribeEvent('skill-install-result', handler);
        return () => {
            offSkillResult();
        };
    }, []);

    // requestedSessionKey lets the panel stop the round that paints the open
    // transcript when it owns another key than the tab (goal stages and the
    // coding workbench keep the task-folder key while the tab may use the
    // workspace path). Without it, the stop control was dead for that round:
    // the lookup under the tab key found nothing and left the work running.
    // forceBackend also settles a durable running snapshot left by a finished
    // or restored task after its foreground round has disappeared.
    const cancelSession = useCallback(async (requestedSessionKey?: string, forceBackend = false): Promise<CancelAIAssistantResult> => {
        const explicitSessionKey = String(requestedSessionKey || '').trim();
        const sessionKeyAtCancel = explicitSessionKey || activeSessionKeyForEvents() || 'desktop-user';
        const lookupSessionKey = normalizeRuntimeSessionKey(sessionKeyAtCancel);
        const activeRoundAtCancel = activeRoundRef.current;
        const activeRoundSessionKey = activeRoundAtCancel.sessionKey || 'desktop-user';
        const activeRoundOwnsSession = normalizeRuntimeSessionKey(activeRoundSessionKey) === lookupSessionKey;
        const detachedRoundAtCancel = activeRoundOwnsSession
            ? null
            : findInFlightRoundBySession(lookupSessionKey);
        // An explicit owner must never cancel a round parked under another
        // session. Without one, keep the old fallback to whichever round the
        // panel still tracks.
        const fallbackRound = explicitSessionKey && !activeRoundOwnsSession ? null : activeRoundAtCancel;
        const canceledRound = detachedRoundAtCancel || fallbackRound;
        const cancelingDetachedRound = !!detachedRoundAtCancel;
        const pendingTaskAtCancel = findPendingTaskBySession(sessionKeyAtCancel, activeRoundSessionKey);
        const nextGeneration = (canceledRound?.generation ?? activeRoundAtCancel.generation) + 1;
        if (!forceBackend && !canceledRound?.assistantMessageId && (!canceledRound || isRoundIdle(canceledRound)) && !pendingTaskAtCancel) {
            return { canceledText: "" };
        }
        console.info('[useAIAssistant] cancel foreground session', {
            sessionKey: sessionKeyAtCancel || 'desktop-user',
            requestId: canceledRound?.requestId || '',
            detached: cancelingDetachedRound,
            hasPendingTask: !!pendingTaskAtCancel,
        });
        // A stop can be a button click, a keyboard path, or a host/UI flow.
        // Log the trigger and its call site so a cancelled task is attributable
        // in the desktop log, not only in the WebView console.
        let cancelStack = '';
        try {
            cancelStack = String(new Error().stack || '').split('\n').slice(1, 6).join(' | ').slice(0, 400);
        } catch {
            cancelStack = '';
        }
        logAIPanelDiagnostic({
            tag: 'ai-assistant',
            event: 'cancel_session_requested',
            sessionKey: sessionKeyAtCancel || 'desktop-user',
            requestId: canceledRound?.requestId || '',
            forceBackend: !!forceBackend,
            detached: cancelingDetachedRound,
            hasPendingTask: !!pendingTaskAtCancel,
            stack: cancelStack,
        });
        if (canceledRound?.assistantMessageId) {
            flushStreamTokenBuffer(canceledRound.requestId);
            resetStreamTokenBuffer(canceledRound.requestId);
            setMessages(prev => markRoundCancelled(prev, canceledRound.assistantMessageId, canceledRound.requestId));
        }
        // Do NOT resetActiveRound here — keep the spinner/lock visible until
        // the backend confirms the loop has fully exited (state.mu released).
        // Otherwise the user sees an unlocked input box but state.mu is still
        // held by the dying goroutine, causing "系统正在恢复中" on next send.
        if (canceledRound) {
            stopResponseTimeout(canceledRound.requestId);
            forgetInFlightRound(canceledRound.requestId);
        }
        if (pendingTaskAtCancel) {
            clearPendingTaskForRequest(pendingTaskAtCancel.requestId);
        }
        const cancelBackend = (async (): Promise<CancelAIAssistantResult> => {
            try {
                if (pendingTaskAtCancel?.sessionID) {
                    await CancelAIAssistantTask(pendingTaskAtCancel.sessionID);
                    return { canceledText: "" };
                }
                if (!canceledRound?.assistantMessageId) {
                    const lastSessionMessage = [...latestMessagesRef.current]
                        .reverse()
                        .find((message) => message.role === 'system' && /session_id:\s*/i.test(message.content));
                    const sessionIDMatch = lastSessionMessage?.content.match(/session_id:\s*(\S+)/i);
                    const sessionID = sessionIDMatch?.[1]?.trim() || "";
                    if (sessionID) {
                        await CancelAIAssistantTask(sessionID);
                        return { canceledText: "" };
                    }
                }
                return {
                    canceledText: (await CancelAIAssistantSessionForSession(sessionKeyAtCancel || 'desktop-user')) || "",
                };
            } catch {
                return { canceledText: "" };
            }
        })();
        const cancelTail = cancelBackend.then(() => true).catch(() => true);
        foregroundSendTailRef.current = cancelTail;
        foregroundSendTailsBySessionRef.current.set(sessionKeyAtCancel || 'desktop-user', cancelTail);
        const result = await cancelBackend;
        // Backend confirmed loop exit — NOW it's safe to reset the round
        // (stop spinner, unlock input box). The state.mu is released.
        if (canceledRound === activeRoundAtCancel) {
            resetActiveRound(nextGeneration);
            clearTransientProgress();
        }
        return result;
    }, [activeSessionKeyForEvents, clearPendingTaskForRequest, clearTransientProgress, findInFlightRoundBySession, findPendingTaskBySession, flushStreamTokenBuffer, forgetInFlightRound, resetActiveRound, resetStreamTokenBuffer, stopResponseTimeout]);

    // The round still writing this session. A steer belongs to that round.
    const inFlightRoundForSession = (sessionKey: string): ActiveRound | undefined => {
        const targetSessionKey = normalizeRuntimeSessionKey(sessionKey);
        const activeCandidate = activeRoundRef.current;
        let expectedRound = activeCandidate.phase !== 'idle'
            && normalizeRuntimeSessionKey(activeCandidate.sessionKey || 'desktop-user') === targetSessionKey
            ? activeCandidate
            : undefined;
        for (const candidate of inFlightRoundsByRequestRef.current.values()) {
            if (candidate.phase === 'idle' || !candidate.requestId.trim()) continue;
            if (normalizeRuntimeSessionKey(candidate.sessionKey || 'desktop-user') !== targetSessionKey) continue;
            if (!expectedRound || candidate.generation > expectedRound.generation) {
                expectedRound = candidate;
            }
        }
        return expectedRound;
    };
    // injectSupplementary sends a supplementary message into the running
    // agent loop without cancelling it. An explicit session owner prevents
    // async callers from following a later tab switch into the wrong loop.
    const injectSupplementary = useCallback(async (text: string, sessionKey?: string, options?: { hostAuthored?: boolean }): Promise<boolean> => {
        try {
            const normalizedSessionKey = sessionKey?.trim() || activeSessionKeyForEvents().trim() || 'desktop-user';
            const accepted = await InjectAIAssistantSupplementaryForSession(text, normalizedSessionKey);
            if (accepted) {
                // Same round as the assistant still writing. Copy that row's id
                // inside the update, after any reassignment already queued.
                const round = inFlightRoundForSession(normalizedSessionKey);
                const assistantMessageId = round?.assistantMessageId || '';
                const fallbackRequestId = round?.requestId.trim() || '';
                setMessages(prev => insertRoundSteer(prev, assistantMessageId, fallbackRequestId, requestId => ({
                    ...createUserMessage(text, normalizedSessionKey),
                    // A host-written payload (a structured-form submit, a task
                    // panel dismiss, a backend continuation) is not something
                    // the person typed. The flags keep it out of the goal row
                    // and out of the session's user turns. A steer the person
                    // typed keeps the default and stays a request.
                    ...(options?.hostAuthored ? { hostInitiated: true, hostAuthored: true } : {}),
                    requestId: requestId || undefined,
                })));
            }
            return accepted;
        } catch {
            return false;
        }
    }, [activeSessionKeyForEvents]);

    const guideLaunchReference = useCallback(async (text: string, sessionKey?: string, launchId?: string): Promise<boolean> => {
        const normalizedSessionKey = sessionKey?.trim() || 'desktop-user';
		const normalizedOwnerSessionKey = normalizeRuntimeSessionKey(normalizedSessionKey);
		const startedAtResetEpoch = sessionResetEpochsRef.current.get(normalizedOwnerSessionKey) || 0;
        const normalizedLaunchId = launchId?.trim() || '';
		const targetSessionKey = normalizeRuntimeSessionKey(normalizedSessionKey);
		// Same round the assistant is still writing, including a detached
		// project tab whose round is not the visible one. The transport id is
		// fixed here so a retry stays the same operation. The transcript row
		// copies the assistant message at insertion, which is the id the live
		// title compares.
		const round = inFlightRoundForSession(targetSessionKey);
		const expectedRequestId = round?.requestId.trim() || '';
		const assistantMessageId = round?.assistantMessageId || '';
		const displayedLaunchKey = normalizedLaunchId
			? `${normalizedSessionKey}\u0000${normalizedLaunchId}`
			: '';
		const showAcceptedInjection = () => {
			if ((sessionResetEpochsRef.current.get(normalizedOwnerSessionKey) || 0) !== startedAtResetEpoch) return;
			if (displayedLaunchKey) {
				if (displayedGuideLaunchIdsRef.current.has(displayedLaunchKey)) return;
				displayedGuideLaunchIdsRef.current.add(displayedLaunchKey);
			}
			setMessages(prev => insertRoundSteer(
				prev,
				assistantMessageId,
				expectedRequestId,
				requestId => createGuideInjectionMessage(text, normalizedSessionKey, requestId),
			));
		};
        const inject = () => normalizedLaunchId
			? InjectAIAssistantGuideReferenceForSessionWithID(text, normalizedSessionKey, normalizedLaunchId, expectedRequestId)
            : InjectAIAssistantGuideReferenceForSession(text, normalizedSessionKey);
        try {
            const accepted = await inject();
            if (accepted) {
				// Keep the interjection visible, but explicitly distinguish it from
				// an independent user turn in the bubble chrome.
				showAcceptedInjection();
            }
            return accepted;
        } catch {
            // A Wails response can be lost after the backend accepted the text.
            // Retry once with the same durable queue ID; the backend returns the
            // first result without injecting a duplicate.
            if (!normalizedLaunchId) return false;
            try {
                const accepted = await inject();
				if (accepted) showAcceptedInjection();
                return accepted;
            } catch {
                try {
                    const accepted = await HasAIAssistantGuideReferenceForSessionWithID(
                        text,
                        normalizedSessionKey,
                        normalizedLaunchId,
						expectedRequestId,
                    );
					if (accepted) showAcceptedInjection();
                    return accepted;
                } catch {
                    return false;
                }
            }
        }
    }, []);

    const submitAgentView = useCallback(async (viewId: string | undefined, data: Record<string, unknown>) => {
        const isWorkflowFormSubmit = typeof viewId === 'string' && viewId.startsWith('workflow:form:');
        const activeSubmitSessionKey = normalizeRuntimeSessionKey(activeSessionKeyForEvents() || 'desktop-user');
        const workflowOwnerFromPayload = typeof data._workflow_user_id === 'string' ? data._workflow_user_id : '';
        // Prefer the session-scoped visible view for revision tokens (AppView phase 0).
        const visibleAgentView =
            agentViewsBySessionRef.current.get(activeAgentViewSessionKeyRef.current)
            || agentViewsBySessionRef.current.get(activeSubmitSessionKey)
            || null;
        const workflowOwnerFromVisibleView = visibleAgentView?.id === viewId ? agentViewFieldValue(visibleAgentView, '_workflow_user_id') : '';
        const workflowSubmitSessionKey = normalizeRuntimeSessionKey(workflowOwnerFromPayload || workflowOwnerFromVisibleView || activeSubmitSessionKey);
        const submitRoundSessionKey = isWorkflowFormSubmit ? workflowSubmitSessionKey : activeSubmitSessionKey;
        const submitView = visibleAgentView?.id === viewId ? visibleAgentView : null;
        const revisionTokens = extractAgentViewRevisionTokens(submitView, data);
        if (revisionTokens.viewRevision != null && data._agent_view_revision == null) {
            data = { ...data, _agent_view_revision: revisionTokens.viewRevision };
        }
        if (revisionTokens.schemaVersion && data._agent_view_schema_version == null) {
            data = { ...data, _agent_view_schema_version: revisionTokens.schemaVersion };
        }
        if (!isWorkflowFormSubmit) updateVisibleAgentViewForSession(activeSubmitSessionKey, null);
        const payload = JSON.stringify({ view_id: viewId || "", data });
        let workflowSubmitRound: { generation: number; assistantMessageId: string; requestId: string } | null = null;
        const startAgentViewSubmitRound = (requestId: string) => {
            const generation = activeRoundRef.current.generation + 1;
            const assistantMessageId = nextId();
            const sessionKey = submitRoundSessionKey;
            clearTransientProgress(sessionKey);
            const nextRound = { generation, phase: 'requesting' as const, assistantMessageId, requestId, sessionKey, userText: '' };
            rememberInFlightRound(nextRound);
            setRoundState(nextRound);
            setMessages(prev => appendAssistantPlaceholder(prev, assistantMessageId, requestId, sessionKey));

            startResponseTimeout({ generation, assistantMessageId, requestId, source: 'agent-view', sessionKey });
            return { generation, assistantMessageId, requestId };
        };
        try {
            if (isWorkflowFormSubmit) {
                workflowSubmitRound = startAgentViewSubmitRound(createForegroundRequestID());
            }
            const appId =
                (typeof data._app_id === "string" && data._app_id.trim()) ||
                (submitView && (submitView as any).appId) ||
                (submitView && typeof (submitView as any).meta?.appId === "string" ? (submitView as any).meta.appId : undefined);
            const sessionId =
                (typeof data._session_id === "string" && data._session_id.trim()) ||
                (submitView && (submitView as any).sessionId) ||
                undefined;
            const rawResponse = await SubmitAgentView({
                view_id: viewId || "",
                data,
                request_id: workflowSubmitRound?.requestId || undefined,
                view_revision: revisionTokens.viewRevision,
                schema_version: revisionTokens.schemaVersion,
                app_id: typeof appId === "string" ? appId : undefined,
                session_id: typeof sessionId === "string" ? sessionId : undefined,
            }) as AIAssistantSendResult | null | undefined;
            const response = normalizeSendResponse(rawResponse, preferences);
            const workflowSubmitAccepted = isWorkflowFormSubmit && !response.error;
            if (workflowSubmitAccepted && !response.keep_panel) {
                updateVisibleAgentViewForSession(workflowSubmitSessionKey, current => current?.id === viewId ? null : current);
                clearWorkflowFormAliasForView(viewId, workflowSubmitSessionKey);
            }
            if (response?.deferred && !workflowSubmitRound) {
                const requestId = resolveSendRequestID(response) || createForegroundRequestID();
                startAgentViewSubmitRound(requestId);
            }
            if (workflowSubmitRound && !response?.deferred) {
                const round = workflowSubmitRound;
                stopResponseTimeout(round.requestId);
                flushStreamTokenBuffer(round.requestId);
                setMessages(prev => resolveSendResult(prev, round.assistantMessageId, round.requestId, response, preferences));
                forgetInFlightRound(round.requestId);
                if (activeRoundRef.current.requestId === round.requestId) {
                    resetActiveRound(round.generation);
                }
            }
            const toolArgs = data._tool_args;
            const databaseAction = String(
                data.action
                || (toolArgs && typeof toolArgs === 'object' && !Array.isArray(toolArgs) ? (toolArgs as Record<string, unknown>).action : '')
                || ''
            ).toLowerCase();
            if (
                !isWorkflowFormSubmit
                && viewId === 'tool:run:database'
                && databaseAction === 'propose_profile'
                && response?.text
                && !response.error
            ) {
                const continuation = response.text;
                const injected = await injectSupplementary(continuation, submitRoundSessionKey, { hostAuthored: true });
                if (!injected) {
                    await sendMessage(continuation, {
                        uiAction: true,
                        displayText: localizeText(uiLang, 'Data source saved, continue querying', '数据源已保存，继续查询'),
                    });
                }
            }
            return;
        } catch (err: any) {
            if (workflowSubmitRound) {
                const round = workflowSubmitRound;
                stopResponseTimeout(round.requestId);
                resetStreamTokenBuffer(round.requestId);
                setMessages(prev => resolveSendResult(prev, round.assistantMessageId, round.requestId, null, preferences, err?.message || String(err)));
                forgetInFlightRound(round.requestId);
                if (activeRoundRef.current.requestId === round.requestId) {
                    resetActiveRound(round.generation);
                }
            }
            if (isWorkflowFormSubmit) return;
            // Older desktop bindings may not expose the structured task-panel API yet.
        }
        const message = `__agent_view_submit__ ${payload}`;
        const injected = await injectSupplementary(message, undefined, { hostAuthored: true });
        if (!injected) {
            await sendMessage(message, {
                uiAction: true,
                displayText: localizeText(uiLang, "Submit structured data", "\u63d0\u4ea4\u7ed3\u6784\u5316\u6570\u636e", "\u63d0\u4ea4\u7d50\u69cb\u5316\u8cc7\u6599"),
            });
        }
    }, [activeSessionKeyForEvents, clearTransientProgress, clearWorkflowFormAliasForView, flushStreamTokenBuffer, forgetInFlightRound, injectSupplementary, preferences, rememberInFlightRound, resetActiveRound, resetStreamTokenBuffer, sendMessage, setRoundState, startResponseTimeout, stopResponseTimeout, uiLang, updateVisibleAgentViewForSession]);

    const dismissAgentView = useCallback(async (viewId: string | undefined, data?: Record<string, unknown>, options?: { force?: boolean }) => {
        // force: unconditionally clear frontend UI (even for workflow forms that
        // normally wait for backend lifecycle confirmation), swallow backend errors,
        // and skip the legacy sendMessage fallback. Used by session clear / /new / /reset.
        const isWorkflowFormDismiss = typeof viewId === 'string' && viewId.startsWith('workflow:form:');
        const isCancelWorkflow = !!(data && data.__cancel_workflow);
        if (!isWorkflowFormDismiss || options?.force || isCancelWorkflow) {
            updateVisibleAgentViewForSession(activeSessionKeyForEvents() || 'desktop-user', null);
        }
        const payload = JSON.stringify({ view_id: viewId || "", data: data || {} });
        try {
            const result = await DismissAgentView({ view_id: viewId || "", data: data || {} });
            if (isCancelWorkflow) {
                const sessionKey = activeSessionKeyForEvents() || 'desktop-user';
                const workflowOwnerSessionKey = typeof data?._workflow_user_id === 'string' && data._workflow_user_id.trim()
                    ? data._workflow_user_id.trim()
                    : sessionKey;
                clearWorkflowFormAliasForView(viewId, workflowOwnerSessionKey);
                updateVisibleAgentViewForSession(workflowOwnerSessionKey, null);
                // When cancelling a workflow, show the confirmation message to the user if the backend provides one.
                if (result?.text) {
                    setMessages(prev => [...prev, { id: `wf-cancel-${Date.now()}`, role: 'assistant' as const, content: result.text, sessionKey, timestamp: Date.now() }]);
                }
            }
            return;
        } catch (err: any) {
            if (options?.force) return; // Session clear — don't surface backend errors.
            if (isWorkflowFormDismiss) {
                setMessages(prev => [...prev, createErrorMessage(err?.message || String(err), activeSessionKeyForEvents() || 'desktop-user')]);
                return;
            }
            // Older desktop bindings may not expose the structured task-panel API yet.
        }
        const message = `__agent_view_dismiss__ ${payload}`;
        const injected = await injectSupplementary(message, undefined, { hostAuthored: true });
        if (!injected) {
            await sendMessage(message, {
                uiAction: true,
                displayText: localizeText(uiLang, "Close task panel", "\u5173\u95ed\u4efb\u52a1\u9762\u677f", "\u95dc\u9589\u4efb\u52d9\u9762\u677f"),
            });
        }
    }, [activeSessionKeyForEvents, clearWorkflowFormAliasForView, injectSupplementary, sendMessage, uiLang, updateVisibleAgentViewForSession]);

    // panelState / panelActions: pre-built objects matching AIAssistantPanelStateProps
    // and AIAssistantPanelActionProps. App.tsx spreads these directly into
    // <AIAssistantPanel state={...panelState} actions={...panelActions} />,
    // eliminating the manual field-by-field mapping that caused #agentView-missing.
    // When useAIAssistant adds a new field, it flows through automatically.
    const dispatchChatTask = useCallback(async (text: string, options?: { session_key?: string; project_path?: string }) => {
        const prompt = String(text || "").trim();
        if (!prompt) return false;
        const sessionKey = String(options?.session_key || activeSessionKeyForEvents() || "desktop-user");
        try {
            const task = await dispatchDesktopChatTask({ text: prompt, sessionKey, projectPath: options?.project_path, lang: uiLang });
            if (!task) {
                setMessages(prev => [...prev, createErrorMessage(localizeText(uiLang, "Longer work is unavailable in this build.", "这个版本还不能把比较长的工作先做着。", "這個版本還不能把比較長的工作先做著。"), sessionKey)]);
                return false;
            }
            const now = Date.now();
            setChatTasks(prev => upsertChatTaskList(prev, task));
            setMessages(prev => [...prev, {
                id: `chat-task-user-${task.id}`,
                role: "user",
                content: prompt,
                sessionKey: task.sessionKey || sessionKey,
                timestamp: now,
            }, chatTaskCardMessage(task, now + 1) as ChatMessage]);
            return true;
        } catch (err: any) {
            setMessages(prev => [...prev, createErrorMessage(err?.message || String(err), sessionKey)]);
            return false;
        }
    }, [activeSessionKeyForEvents, uiLang]);

    const resumeChatTask = useCallback(async (taskID: string, text = "") => {
        const task = await resumeDesktopChatTask(taskID, text);
        if (task) {
            setChatTasks(prev => upsertChatTaskList(prev, task));
            setMessages(prev => upsertChatTaskCard(prev, task) as ChatMessage[]);
        }
    }, []);
    const cancelChatTask = useCallback(async (taskID: string) => {
        await cancelDesktopChatTask(taskID);
    }, []);
    const steerChatTask = useCallback(async (taskID: string, text: string) => {
        await steerDesktopChatTask(taskID, text);
    }, []);
    const answerChatTask = useCallback(async (taskID: string, text: string) => {
        await answerDesktopChatTask(taskID, text);
    }, []);

    useEffect(() => {
        if (!ready) return;
        let cancelled = false;
        void listDesktopChatTasks("").then(tasks => {
            if (cancelled || tasks.length === 0) return;
            setChatTasks(tasks);
            const visible = chatTasksToRestore(tasks);
            setMessages(prev => visible.reduce((messages, task) => upsertChatTaskCard(messages, task) as ChatMessage[], prev));
        }).catch(() => {});
        const unsubscribe = subscribeEvent(chatTaskEventName(), (payload: unknown) => {
            const task = parseChatTaskEvent(payload);
            if (!task) return;
            setChatTasks(prev => upsertChatTaskList(prev, task));
            setMessages(prev => upsertChatTaskCard(prev, task) as ChatMessage[]);
        });
        return () => {
            cancelled = true;
            unsubscribe();
        };
    }, [ready]);

    const panelState: AIAssistantPanelHookState = useMemo(() => ({
        messagesStore,
        // The progress list lives in its own store for the same reason the
        // transcript does: a progress flush must not re-render App.
        progressStore,
        // Getter, not the coalesced state value: consumers/tests always read
        // the latest progress even between the 250ms render flushes.
        get progressMessages() { return latestProgressMessagesRef.current; },
        sending,
        sendingSessionKey,
        busySessionKeys,
        offscreenLiveSessionKeys,
        streaming,
        streamingSessionKey,
        streamingSessionKeys,
        visualBusy,
        ready,
        initStatus,
        selectedFilePaths,
        submittedPrompts,
        submittedPromptAttachments,
        draftInputValue,
        // True when the owner wrote the draft itself. Our own echo lags and
        // must not be read as an outside write.
        draftInputExternal: draftInput.external,
        trialReflectEnabled,
        scrollToTopSeq,
        liveRoundSeq,
        agentView,
        chatTasks,
    }), [messagesStore, progressStore, sending, sendingSessionKey, busySessionKeys, offscreenLiveSessionKeys, streaming, streamingSessionKey, streamingSessionKeys, visualBusy, ready, initStatus, selectedFilePaths, submittedPrompts, submittedPromptAttachments, draftInputValue, draftInput.external, trialReflectEnabled, scrollToTopSeq, liveRoundSeq, agentView, chatTasks]);

    const deactivateRecordingSession = useCallback((messageId: string) => {
        const id = String(messageId || "").trim();
        if (!id) return;
        setMessages(prev =>
            prev.map((m) =>
                m.id === id && m.recordingSession
                    ? { ...m, recordingSession: { ...m.recordingSession, active: false } }
                    : m,
            ),
        );
    }, []);

    const panelActions: AIAssistantPanelHookActions = useMemo(() => ({
        browseFile,
        clearSelectedFile,
        setSelectedFilePaths: setSelectedFiles,
        removeSelectedFile,
        sendMessage,
        sendBtwMessage,
        sendMessageInBackground,
        injectSupplementary,
        guideLaunchReference,
        clearHistory,
        recordSubmittedPrompt,
        setDraftInputValue,
        publishDraftInputValue,
        executeAction,
        refreshNews: doFetchNews,
        cancelSession,
        submitAgentView,
        dismissAgentView,
        deactivateRecordingSession,
        dispatchChatTask,
        resumeChatTask,
        cancelChatTask,
        steerChatTask,
        answerChatTask,
        isSessionIdle,
        waitForForegroundIdle,
        isExpertSessionIdle,
        waitForExpertSessionIdle,
    }), [browseFile, clearSelectedFile, setSelectedFiles, removeSelectedFile, sendMessage, sendBtwMessage, sendMessageInBackground, injectSupplementary, guideLaunchReference, clearHistory, recordSubmittedPrompt, setDraftInputValue, publishDraftInputValue, executeAction, doFetchNews, cancelSession, submitAgentView, dismissAgentView, deactivateRecordingSession, dispatchChatTask, resumeChatTask, cancelChatTask, steerChatTask, answerChatTask, isSessionIdle, waitForForegroundIdle, isExpertSessionIdle, waitForExpertSessionIdle]);

    return { get messages() { return messagesStore.get(); }, messagesStore, progressStore, submittedPrompts, submittedPromptAttachments, draftInputValue, get progressMessages() { return latestProgressMessagesRef.current; }, sending, sendingSessionKey, busySessionKeys, offscreenLiveSessionKeys, streaming, streamingSessionKey, streamingSessionKeys, visualBusy, ready, initStatus, selectedFilePaths, trialReflectEnabled, agentView, browseFile, clearSelectedFile, removeSelectedFile, sendMessage, sendBtwMessage, sendMessageInBackground, clearHistory, recordSubmittedPrompt, setDraftInputValue, publishDraftInputValue, executeAction, refreshNews: doFetchNews, scrollToTopSeq, liveRoundSeq, cancelSession, injectSupplementary, guideLaunchReference, submitAgentView, dismissAgentView, panelState, panelActions };
}

// Polyfill for Array.findLastIndex (not available in all environments)
export function findLastIndex<T>(arr: T[], predicate: (item: T) => boolean): number {
    for (let i = arr.length - 1; i >= 0; i--) {
        if (predicate(arr[i])) return i;
    }
    return -1;
}
