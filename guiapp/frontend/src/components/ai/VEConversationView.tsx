import { forwardRef, memo, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent, type WheelEvent as ReactWheelEvent } from "react";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import {
    ChatBubbleFrame,
    CHAT_SPEAKER_LABEL_GAP,
    localIntroChatBubbleBackground,
    userChatBubbleBackground,
} from "./ChatBubbleFrame";
import { MessageContentRenderer } from "./MessageContentRenderer";
import type { Theme } from "./aiAssistantPanelTheme";
import { AssistantInputStack } from "./AssistantInputStack";
import { AssistantReplyCopyButton } from "./AssistantReplyCopyButton";
import { AssistantReasoningPanel } from "./AssistantReasoningPanel";
import { AssistantReasoningText } from "./AssistantReasoningText";
import { MentionPopover, useMentionKeyboard, type MentionParticipant } from "./MentionPopover";
import { getParticipantColor } from "./VEGroupChat";
import { LEGACY_LOCAL_AI_PARTICIPANT_ID, LOCAL_AI_DISPLAY_NAME_EN, LOCAL_AI_DISPLAY_NAME_ZH_HANS, LOCAL_AI_DISPLAY_NAME_ZH_HANT, isLocalAIName, looksLikeRawParticipantId, normalizeParticipantId } from "./localAIIdentity";
import { participantIdentityKeys, participantIdentityMatches } from "./participantIdentity";
import { veStatusEventInfo } from "./veStatusEvent";
import { useAssistantInputHistory } from "./useAssistantInputHistory";
import { usePastedImageAttachments } from "./usePastedImageAttachments";
import { useNativeFileDropTarget } from "../../utils/nativeFileDrop";
import { useConversationRenderWindow } from "./useConversationRenderWindow";
import { TRANSCRIPT_WINDOW_ADJUSTING_ATTR } from "./conversationRenderWindow";
import { useResizableAssistantInput } from "./useResizableAssistantInput";
import type { AttachmentInfo } from "./useBufferQueue";
import type { UseVoiceInputResult } from "./useVoiceInput";
import { classifyDisplayAttachmentType, isBinaryDocumentAttachment } from "./attachmentClassification";
import { safeAvatarDataURL } from "./virtualEmployeeAvatar";
import { getWailsAppModule as loadWailsAppModule, type WailsAppModule } from "../../utils/wailsAppModule";
import { firstVEStreamText, projectAnswerSlices, sanitizeVisibleChatText, visibleHistoryMessageContent, visibleVEStreamContent } from "./visibleChatText";
import { applyUserScrollFollow, isAwayFromBottom, tryPinAssistantOutput } from "./assistantOutputScrollLogic";
import { localizeAIAssistantError } from "./aiAssistantI18n";
import { createStreamCoalescer, type StreamCoalescer } from "./streamCoalescer";
import { tailText } from "../../i18n/mnTail"
import { normalizeLang } from "../../i18n/langSelect"

export { firstVEStreamText, sanitizeVisibleVEText, visibleHistoryMessageContent, visibleVEStreamContent } from "./visibleChatText";

const VE_TOOL_ACTIVITY_LABELS: Record<string, [string, string]> = {
    knowledge_search: ["正在查阅资料", "Looking up knowledge"],
    web_search: ["正在搜索", "Searching"],
    web_fetch: ["正在打开网页", "Opening a page"],
    file_read: ["正在读取文件", "Reading a file"],
    read_file: ["正在读取文件", "Reading a file"],
    bash: ["正在执行命令", "Running a command"],
    shell: ["正在执行命令", "Running a command"],
};

export function veActivityToolName(name: unknown): string {
    const trimmed = typeof name === "string" ? name.trim() : "";
    if (!trimmed || trimmed.length > 64 || !/^[A-Za-z0-9_.:-]+$/.test(trimmed)) return "";
    return trimmed;
}

export function veLiveActivityLabel(phase: string, name: string, isZh: boolean | string): string {
    switch (phase) {
        case "routing":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Connecting", "正在接通");
        case "accepted":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Preparing a reply", "正在准备回复");
        case "tool_done":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Composing the reply", "正在整理回复");
        case "tool_start": {
            const known = VE_TOOL_ACTIVITY_LABELS[name];
            if (known) return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), known[1], known[0]);
            const readable = name.replace(/[_:.-]+/g, " ").trim();
            return readable ? tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), `Working on ${readable}`, `正在处理 ${readable}`) : tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Working", "正在处理");
        }
        default:
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Thinking", "思考中");
    }
}

let wailsAppModulePromise: Promise<WailsAppModule> | null = null;
let virtualEmployeeDirectoryInFlight: Promise<unknown> | null = null;

function getWailsAppModule(): Promise<WailsAppModule> {
    if (!wailsAppModulePromise) {
        wailsAppModulePromise = loadWailsAppModule();
    }
    return wailsAppModulePromise;
}

function loadVirtualEmployeeDirectory(listFn: (() => Promise<unknown>) | undefined): Promise<unknown> {
    if (typeof listFn !== "function") return Promise.resolve([]);
    if (virtualEmployeeDirectoryInFlight) return virtualEmployeeDirectoryInFlight;
    virtualEmployeeDirectoryInFlight = Promise.resolve()
        .then(() => listFn())
        .finally(() => {
            virtualEmployeeDirectoryInFlight = null;
        });
    return virtualEmployeeDirectoryInFlight;
}

function logVEFrontendDiagnostic(payload: Record<string, unknown>): void {
    void getWailsAppModule()
        .then((mod) => {
            const fn = (mod as any).LogFrontendDiagnostic;
            if (typeof fn === "function") return fn({ ...payload, tag: "ve-conversation" });
            return undefined;
        })
        .catch(() => { });
}

// --- Types ---

export interface VEMessage {
    id: string;
    role: "user" | "assistant";
    content: string;
    timestamp: number;
    fromId?: string;
    fromName?: string;
    /** Marks a message as failed to send */
    sendFailed?: boolean;
    /** Attachment metadata for display */
    attachments?: VEMessageAttachment[];
    /** Local-only UI helper message, never sent to a digital employee. */
    localOnly?: boolean;
    /** Synthetic local message kind for rendering or filtering. */
    messageKind?: "employee_intro";
    /** Private thought shown above the answer. Not part of the reply text. */
    reasoning?: string;
    /** This turn's answer is still open. History rows leave it unset. */
    pendingAnswer?: boolean;
}

/** Thought parked for a speaker who is not the one currently on screen. */
interface HeldVEReasoning {
    fromId: string;
    text: string;
}

export interface VEMessageAttachment {
    type: "text" | "image" | "file";
    filename: string;
    mimeType?: string;
    /** For images: URL to display */
    fileUrl?: string;
    /** Downloaded local path, when available */
    localPath?: string;
    /** For files: size in bytes */
    sizeBytes?: number;
}

type QueuedVEMessage = {
    id: string;
    content: string;
    message: VEMessage;
    filePaths?: string[];
    attachments?: AttachmentInfo[];
};

type VEHistoryAttachment = {
    filename?: string;
    Filename?: string;
    mime_type?: string;
    mimeType?: string;
    MimeType?: string;
    file_url?: string;
    fileUrl?: string;
    FileURL?: string;
    local_path?: string;
    localPath?: string;
    LocalPath?: string;
    size_bytes?: number | string;
    sizeBytes?: number | string;
    SizeBytes?: number | string;
};

type VEHistoryMessage = {
    id?: string;
    ID?: string;
    from_id?: string;
    fromId?: string;
    FromID?: string;
    from_name?: string;
    fromName?: string;
    FromName?: string;
    kind?: string;
    Kind?: string;
    content?: string;
    Content?: string;
    created_at?: string;
    createdAt?: string;
    CreatedAt?: string;
    attachments?: unknown;
    Attachments?: unknown;
    text_attachments?: VEHistoryAttachment[];
    textAttachments?: VEHistoryAttachment[];
    TextAttachments?: VEHistoryAttachment[];
    image_attachments?: VEHistoryAttachment[];
    imageAttachments?: VEHistoryAttachment[];
    ImageAttachments?: VEHistoryAttachment[];
    file_attachments?: VEHistoryAttachment[];
    fileAttachments?: VEHistoryAttachment[];
    FileAttachments?: VEHistoryAttachment[];
};

type VEHistoryDetail = {
    discussion?: {
        local_relation?: string;
    };
    session?: {
        participants?: Array<{ id?: string; ID?: string; role_code?: string; roleCode?: string; RoleCode?: string }>;
        messages?: VEHistoryMessage[];
        Messages?: VEHistoryMessage[];
    };
    messages?: VEHistoryMessage[];
    Messages?: VEHistoryMessage[];
};

export interface VEConversationState {
    sessionId: string | null;
    messages: VEMessage[];
    streaming: boolean;
    streamContent: string;
    streamReasoning: string;
    /** Speaker of streamReasoning. Empty while the thought has no from id yet. */
    streamReasoningFromId: string;
    /** Thoughts from other speakers, kept out of the live panel until they answer. */
    heldReasoning: HeldVEReasoning[];
    streamFromId: string;
    streamFromName: string;
    streamAttachments: VEMessageAttachment[];
    /** Speakers who have started an answer in this turn and have not finished. */
    unfinishedAnswerIds: string[];
    activityPhase: string;
    activityName: string;
    error: VEConversationError | null;
    connectionState: "connected" | "disconnected" | "reconnecting";
    reconnectAttempt: number;
}

export type VEConversationError =
    | { type: "hub_disconnected"; message: string }
    | { type: "ve_offline"; message: string }
    | { type: "auth_pending"; message: string }
    | { type: "auth_timeout"; message: string }
    | { type: "access_denied"; message: string }
    | { type: "send_failed"; message: string }
    | { type: "session_timeout"; message: string }
    | { type: "response_timeout"; message: string };

export interface VEConversationViewProps {
    veId: string;
    veName: string;
    avatarDataURL?: string;
    veSkillDescription?: string;
    theme: Theme;
    lang?: string;
    /** Initial online status of the VE. Defaults to true (optimistic). Updated via ve:status_change events. */
    initialOnlineStatus?: "online" | "offline";
    /** Pre-existing session ID to resume (sticky session). Skips initiation if provided. */
    existingSessionId?: string;
    /** Pre-existing messages to restore on remount (tab switch). */
    initialMessages?: VEMessage[];
    /** Pre-existing input text to restore on remount (tab switch). */
    initialInputText?: string;
    /** Whether this tab is currently visible; re-focus retries failed history loads. */
    active?: boolean;
    /** View-only mode: history/invited sessions can render messages without allowing edits. */
    readOnly?: boolean;
    /** Incrementing signal from the tab manager to clear the current transcript and start fresh. */
    clearSignal?: number;
    /** Override for testing Wails bindings. */
    initiateConversation?: (veId: string) => Promise<{ session_id: string; ve_id: string; ve_name: string }>;
    initiateGroupConversation?: (veIds: string[]) => Promise<{ session_id: string; ve_id: string; ve_name: string }>;
    registerLocalExecutorInGroup?: (sessionId: string) => Promise<unknown>;
    sendMessage?: (sessionId: string, content: string) => Promise<void>;
    sendGroupMessage?: (sessionId: string, content: string, mentionedIds: string[]) => Promise<void>;
    sendMessageWithAttachments?: (sessionId: string, content: string, filePaths: string[]) => Promise<void>;
    sendGroupMessageWithAttachments?: (sessionId: string, content: string, mentionedIds: string[], filePaths: string[]) => Promise<void>;
    closeSession?: (sessionId: string) => Promise<void>;
    /** Group chat participants for @mention (empty array = no mention support) */
    participants?: MentionParticipant[];
    /** External @mention insert trigger (from right-click "Talk to" in participant panel) */
    externalMentionInsert?: { name: string; timestamp: number } | null;
    /** Notifies the parent as soon as a backend session is known. */
    onSessionIdChange?: (sessionId: string) => void;
    /** Notifies the parent that the visible transcript and cached session were explicitly cleared. */
    onConversationCleared?: () => void;
}

/**
 * Imperative handle exposed by VEConversationView via useImperativeHandle.
 * Used by the parent to snapshot conversation state on tab switch (unmount).
 */
export interface VEConversationHandle {
    getState: () => { messages: VEMessage[]; sessionId: string | null; inputText: string };
}

// --- Constants ---

const SESSION_TIMEOUT_MS = 15000;
const MIN_AGENT_TIMEOUT_SEC = 240;
const DEFAULT_AGENT_TIMEOUT_SEC = 600;
const MAX_AGENT_TIMEOUT_SEC = 600;
const LOCAL_CONFIG_CHANGED_EVENT = "maclaw-config-changed";

/**
 * Inactivity silence timeout (seconds). If the remote agent sends no activity
 * signal (stream chunk, reasoning, stream end, disconnect) within this window after the
 * last activity, the response gate is released and input is unlocked.
 *
 * This is distinct from `agent_response_timeout_sec` (max total time).
 * The silence timeout is a *sliding window* — refreshed on every activity
 * signal from the remote. Only triggers when the remote goes truly silent.
 */
const SILENCE_TIMEOUT_SEC = 90;
const RECONNECT_DELAYS = [2000, 4000, 8000, 16000, 30000]; // exponential backoff
const MAX_RECONNECT_RETRIES = 5;
const MENTION_TRIGGER_PATTERN = /(^|[^A-Za-z0-9_.-])@([^\s@]*)$/;
const VE_PROMPT_HISTORY_STORAGE_PREFIX = "ve-conversation-prompt-history:";
const MAX_VE_PROMPT_HISTORY = 100;
const DEFAULT_AUTH_PENDING_TIMEOUT_MS = 5 * 60 * 1000;

// --- Helpers ---

function extractAuthPendingExpiryMs(err: unknown): number | null {
    const message = extractErrorMessage(err) || String((err as any)?.message || err || "");
    const match = message.match(/"?(expires_at|expiresAt|expiry|retry_after_ms|retryAfterMs)"?\s*[:=]\s*"?([^",\s}]+)"?/i);
    if (!match) return null;
    const key = match[1].toLowerCase();
    const value = match[2];
    const numeric = Number(value);
    if (Number.isFinite(numeric)) {
        if (key.includes("retry")) return Date.now() + Math.max(0, numeric);
        if (numeric > 10_000_000_000) return numeric;
        if (numeric > 1_000_000_000) return numeric * 1000;
        return Date.now() + numeric;
    }
    const parsed = Date.parse(value);
    return Number.isFinite(parsed) ? parsed : Date.now() + DEFAULT_AUTH_PENDING_TIMEOUT_MS;
}

/** Generate a unique message ID */
function generateMsgId(): string {
    return `msg-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
}

interface VEStreamChunkEntry {
    content: string;
    senderId: string;
    senderName: string;
    attachments: VEMessageAttachment[];
}

interface VEReasoningEntry {
    text: string;
    fromId: string;
}

function clearedLiveReasoning(): Pick<VEConversationState, "streamReasoning" | "streamReasoningFromId" | "heldReasoning"> {
    return { streamReasoning: "", streamReasoningFromId: "", heldReasoning: [] };
}

/** The speaker who just became active moves to the end, so ending one resumes whoever was interrupted last. */
function rememberUnfinishedAnswer(ids: string[] | undefined, id: string): string[] {
    const list = ids ?? [];
    if (!id) return list;
    const rest = list.filter((item) => !participantIdentityMatches(item, id));
    return [...rest, id];
}

function forgetUnfinishedAnswer(ids: string[] | undefined, id: string): string[] {
    const list = ids ?? [];
    if (!id) return list;
    return list.filter((item) => !participantIdentityMatches(item, id));
}

function latestUserMessageIndex(messages: VEMessage[]): number {
    for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i].role === "user") return i;
    }
    return -1;
}

/** Latest answer from this speaker after the latest user message. Without one, only a fragment parked in this turn matches. */
function latestCurrentTurnAssistantIndex(messages: VEMessage[], fromId: string): number {
    if (!fromId) return -1;
    const userAt = latestUserMessageIndex(messages);
    for (let i = messages.length - 1; i >= 0; i--) {
        const message = messages[i];
        if (message.role === "user") break;
        if (userAt < 0 && !message.pendingAnswer) continue;
        if (message.role === "assistant" && message.fromId && participantIdentityMatches(message.fromId, fromId)) return i;
    }
    return -1;
}

/** A fragment parked in this turn, still waiting for the rest of that employee's answer. */
function latestPendingAnswerIndex(messages: VEMessage[], fromId: string): number {
    if (!fromId) return -1;
    for (let i = messages.length - 1; i >= 0; i--) {
        const message = messages[i];
        if (message.role === "user") break;
        if (message.pendingAnswer && message.role === "assistant" && message.fromId && participantIdentityMatches(message.fromId, fromId)) {
            return i;
        }
    }
    return -1;
}

function pendingSpeakerIds(messages: VEMessage[]): string[] {
    const ids: string[] = [];
    const start = latestUserMessageIndex(messages) + 1;
    for (let i = start; i < messages.length; i++) {
        const message = messages[i];
        const fromId = message.fromId || "";
        if (!message.pendingAnswer || message.role !== "assistant" || !fromId) continue;
        if (ids.some((id) => participantIdentityMatches(id, fromId))) continue;
        ids.push(fromId);
    }
    return ids;
}

/** Drop the employee who just finished, and keep any parked fragment whose id was no longer in the list. */
function speakersStillAnswering(ids: string[] | undefined, messages: VEMessage[], endedSpeaker: string): string[] {
    let next = forgetUnfinishedAnswer(ids, endedSpeaker);
    for (const id of pendingSpeakerIds(messages)) {
        if (endedSpeaker && participantIdentityMatches(id, endedSpeaker)) continue;
        if (next.some((item) => participantIdentityMatches(item, id))) continue;
        next = [...next, id];
    }
    return next;
}

function answerOpening(existing: string, stream: string): string {
    if (!existing) return stream;
    if (!stream) return existing;
    if (stream.startsWith(existing) || existing.startsWith(stream)) {
        return stream.length >= existing.length ? stream : existing;
    }
    return existing + stream;
}

/**
 * The ended employee's answer already on screen is one bubble.
 * A parked fragment and the live buffer fold together, then the settled ending lands on that opening.
 */
function commitSpeakerAnswer(
    messages: VEMessage[],
    speakerId: string,
    streamContent: string,
    terminalContent: string,
    attachments: VEMessageAttachment[],
    reasoning: string,
    fromName: string,
): { messages: VEMessage[]; placed: boolean } {
    const start = latestUserMessageIndex(messages) + 1;
    const indexes: number[] = [];
    if (speakerId) {
        messages.forEach((message, index) => {
            if (
                index >= start
                && message.pendingAnswer
                && message.role === "assistant"
                && message.fromId
                && participantIdentityMatches(message.fromId, speakerId)
            ) indexes.push(index);
        });
    }
    let opening = "";
    let mergedAttachments: VEMessageAttachment[] = [];
    let mergedReasoning: string | undefined;
    let fragmentName = "";
    let fragmentId = speakerId;
    for (const index of indexes) {
        const fragment = messages[index];
        opening = answerOpening(opening, fragment.content);
        if (fragment.attachments?.length) mergedAttachments = mergeVEMessageAttachments(mergedAttachments, fragment.attachments);
        mergedReasoning = joinVEReasoning(mergedReasoning, fragment.reasoning || "");
        fragmentName = fragment.fromName || fragmentName;
        fragmentId = fragment.fromId || fragmentId;
    }
    opening = answerOpening(opening, streamContent);
    if (attachments.length) mergedAttachments = mergeVEMessageAttachments(mergedAttachments, attachments);
    mergedReasoning = joinVEReasoning(mergedReasoning, reasoning);
    const content = projectAnswerSlices(opening, terminalContent);
    const last = indexes.length ? messages[indexes[indexes.length - 1]] : undefined;
    if (!content && mergedAttachments.length === 0 && !mergedReasoning) {
        if (indexes.length === 0) return { messages, placed: false };
        const next = messages.slice();
        for (let i = indexes.length - 1; i >= 0; i--) next.splice(indexes[i], 1);
        return { messages: next, placed: true };
    }
    const answer: VEMessage = {
        id: last?.id || generateMsgId(),
        role: "assistant",
        content,
        timestamp: last?.timestamp || Date.now(),
        fromId: fragmentId || speakerId || undefined,
        fromName: fromName || fragmentName || last?.fromName || undefined,
        attachments: mergedAttachments.length ? mergedAttachments : undefined,
        reasoning: mergedReasoning,
        pendingAnswer: undefined,
    };
    if (indexes.length === 0) return { messages: [...messages, answer], placed: true };
    const next = messages.slice();
    for (let i = indexes.length - 2; i >= 0; i--) next.splice(indexes[i], 1);
    next[indexes[indexes.length - 1] - (indexes.length - 1)] = answer;
    return { messages: next, placed: true };
}

function parkStreamOntoCurrentTurn(prev: VEConversationState, reasoning: string): VEMessage[] {
    const fromId = prev.streamFromId;
    const parked: VEMessage = {
        id: generateMsgId(),
        role: "assistant",
        content: prev.streamContent,
        timestamp: Date.now(),
        fromId: fromId || undefined,
        fromName: prev.streamFromName || undefined,
        attachments: prev.streamAttachments.length ? prev.streamAttachments : undefined,
        reasoning: reasoning || undefined,
        pendingAnswer: true,
    };
    const index = latestCurrentTurnAssistantIndex(prev.messages, fromId);
    if (index < 0) return [...prev.messages, parked];
    const existing = prev.messages[index];
    const attachments = prev.streamAttachments.length
        ? mergeVEMessageAttachments(existing.attachments ?? [], prev.streamAttachments)
        : (existing.attachments ?? []);
    const next = prev.messages.slice();
    next[index] = {
        ...existing,
        content: existing.content + prev.streamContent,
        fromName: prev.streamFromName || existing.fromName,
        attachments: attachments.length ? attachments : undefined,
        reasoning: joinVEReasoning(existing.reasoning, reasoning),
        pendingAnswer: true,
    };
    return next;
}

/** Put a parked answer back on the live buffer so later tokens continue it. */
function liftCurrentTurnAnswer(prev: VEConversationState, speakerId: string): VEConversationState {
    const index = latestCurrentTurnAssistantIndex(prev.messages, speakerId);
    if (index < 0) return prev;
    const message = prev.messages[index];
    const messages = prev.messages.slice();
    messages.splice(index, 1);
    const taken = takeHeldReasoning(prev.heldReasoning, speakerId);
    const reasoning = joinVEReasoning(message.reasoning, taken.text) || "";
    return {
        ...prev,
        messages,
        streaming: true,
        streamContent: message.content,
        streamReasoning: reasoning,
        streamReasoningFromId: reasoning ? (message.fromId || speakerId) : "",
        heldReasoning: taken.rest,
        streamFromId: message.fromId || speakerId,
        streamFromName: message.fromName || "",
        streamAttachments: message.attachments ? message.attachments.slice() : [],
    };
}

function takeHeldReasoning(held: HeldVEReasoning[], fromId: string): { text: string; rest: HeldVEReasoning[] } {
    if (!fromId || held.length === 0) return { text: "", rest: held };
    const index = held.findIndex((item) => participantIdentityMatches(item.fromId, fromId));
    if (index < 0) return { text: "", rest: held };
    return { text: held[index].text, rest: held.filter((_, itemIndex) => itemIndex !== index) };
}

function parkHeldReasoning(held: HeldVEReasoning[], fromId: string, text: string): HeldVEReasoning[] {
    const index = held.findIndex((item) => participantIdentityMatches(item.fromId, fromId));
    if (index < 0) return [...held, { fromId, text }];
    const next = held.slice();
    next[index] = { fromId: next[index].fromId, text: next[index].text + text };
    return next;
}

function reasoningOnlyMessage(fromId: string, text: string): VEMessage {
    return {
        id: generateMsgId(),
        role: "assistant",
        content: "",
        timestamp: Date.now(),
        fromId: fromId || undefined,
        reasoning: text,
    };
}

/** Fold unspoken thoughts into the transcript once the turn is over. */
function settleParkedReasoning(prev: VEConversationState): VEMessage[] {
    if (prev.streaming) return prev.messages;
    const extra: VEMessage[] = [];
    const live = prev.streamReasoning.trim();
    if (live) extra.push(reasoningOnlyMessage(prev.streamReasoningFromId, live));
    for (const item of prev.heldReasoning) {
        const text = item.text.trim();
        if (text) extra.push(reasoningOnlyMessage(item.fromId, text));
    }
    return extra.length ? [...prev.messages, ...extra] : prev.messages;
}

/**
 * Fold one stream chunk into the conversation state — exactly the update
 * handleStreamChunk applied per event. Extracted so both the immediate
 * first-chunk paint and the 33ms coalesced flush run the identical logic,
 * keeping message order, sender switches, and attachment merges unchanged.
 * A thought stays with the speaker who produced it.
 */
function applyVEStreamChunkEntry(prev: VEConversationState, entry: VEStreamChunkEntry): VEConversationState {
    const hasPendingStream = !!prev.streamContent || prev.streamAttachments.length > 0;
    const error = prev.error?.type === "response_timeout" ? null : prev.error;
    if (prev.streaming && hasPendingStream && entry.senderId && prev.streamFromId && !participantIdentityMatches(entry.senderId, prev.streamFromId)) {
        const taken = takeHeldReasoning(prev.heldReasoning, entry.senderId);
        const liveBelongsToNext = !!prev.streamReasoningFromId && participantIdentityMatches(prev.streamReasoningFromId, entry.senderId);
        const completedReasoning = liveBelongsToNext ? "" : prev.streamReasoning.trim();
        let messages = parkStreamOntoCurrentTurn(prev, completedReasoning);
        let baseContent = "";
        let baseReasoning = liveBelongsToNext ? prev.streamReasoning : "";
        let baseAttachments: VEMessageAttachment[] = [];
        let baseName = entry.senderName;
        const liftIndex = latestCurrentTurnAssistantIndex(messages, entry.senderId);
        if (liftIndex >= 0) {
            const lifted = messages[liftIndex];
            baseContent = lifted.content;
            baseReasoning = joinVEReasoning(lifted.reasoning, baseReasoning) || "";
            baseAttachments = lifted.attachments ?? [];
            baseName = entry.senderName || lifted.fromName || "";
            messages = messages.slice();
            messages.splice(liftIndex, 1);
        }
        return {
            ...prev,
            streaming: true,
            streamContent: baseContent + entry.content,
            streamReasoning: joinVEReasoning(baseReasoning, taken.text) || "",
            streamReasoningFromId: entry.senderId,
            heldReasoning: taken.rest,
            streamFromId: entry.senderId,
            streamFromName: baseName,
            streamAttachments: entry.attachments.length ? mergeVEMessageAttachments(baseAttachments, entry.attachments) : baseAttachments,
            messages,
            unfinishedAnswerIds: rememberUnfinishedAnswer(rememberUnfinishedAnswer(prev.unfinishedAnswerIds, prev.streamFromId), entry.senderId),
            error,
        };
    }
    const aligned = alignReasoningWithChunkSender(prev, entry.senderId);
    const senderId = entry.senderId || prev.streamFromId;
    const continuing = prev.streaming && hasPendingStream && (!entry.senderId || !prev.streamFromId || participantIdentityMatches(entry.senderId, prev.streamFromId));
    let messages = aligned.messages;
    let streamContent = prev.streamContent;
    let streamReasoning = aligned.streamReasoning;
    let streamReasoningFromId = aligned.streamReasoningFromId;
    let heldReasoning = aligned.heldReasoning;
    let streamAttachments = entry.attachments.length ? mergeVEMessageAttachments(prev.streamAttachments, entry.attachments) : prev.streamAttachments;
    let streamFromName = entry.senderName || prev.streamFromName;
    const alreadyUnfinished = !!senderId && (
        (prev.unfinishedAnswerIds ?? []).some((id) => participantIdentityMatches(id, senderId))
        || latestPendingAnswerIndex(prev.messages, senderId) >= 0
    );
    if (!continuing && alreadyUnfinished) {
        const liftIndex = latestCurrentTurnAssistantIndex(messages, senderId);
        if (liftIndex >= 0) {
            const lifted = messages[liftIndex];
            messages = messages.slice();
            messages.splice(liftIndex, 1);
            streamContent = lifted.content + streamContent;
            streamReasoning = joinVEReasoning(lifted.reasoning, streamReasoning) || "";
            if (streamReasoning) streamReasoningFromId = senderId;
            if (lifted.attachments?.length) streamAttachments = mergeVEMessageAttachments(lifted.attachments, streamAttachments);
            streamFromName = entry.senderName || lifted.fromName || streamFromName;
        }
    }
    return {
        ...prev,
        streaming: true,
        streamContent: streamContent + entry.content,
        streamReasoning,
        streamReasoningFromId,
        heldReasoning,
        streamFromId: entry.senderId || prev.streamFromId,
        streamFromName,
        streamAttachments,
        messages,
        unfinishedAnswerIds: rememberUnfinishedAnswer(prev.unfinishedAnswerIds, senderId),
        error,
    };
}

/** Keep the open thought with its speaker when an answer chunk arrives. */
function alignReasoningWithChunkSender(prev: VEConversationState, senderId: string): Pick<VEConversationState, "messages" | "streamReasoning" | "streamReasoningFromId" | "heldReasoning"> {
    let messages = prev.messages;
    let streamReasoning = prev.streamReasoning;
    let streamReasoningFromId = prev.streamReasoningFromId;
    let heldReasoning = prev.heldReasoning;
    if (
        senderId
        && streamReasoning.trim()
        && streamReasoningFromId
        && !participantIdentityMatches(senderId, streamReasoningFromId)
    ) {
        messages = [...messages, reasoningOnlyMessage(streamReasoningFromId, streamReasoning.trim())];
        streamReasoning = "";
        streamReasoningFromId = "";
    }
    if (senderId) {
        const taken = takeHeldReasoning(heldReasoning, senderId);
        if (taken.text) {
            streamReasoning += taken.text;
            streamReasoningFromId = senderId;
            heldReasoning = taken.rest;
        } else if (!streamReasoningFromId && streamReasoning) {
            streamReasoningFromId = senderId;
        }
    }
    return { messages, streamReasoning, streamReasoningFromId, heldReasoning };
}

/**
 * Fold one reasoning delta. The same speaker appends. A different speaker
 * with an open answer is parked; with no open answer the previous thought
 * settles on its own so the two thoughts never concatenate.
 */
function applyVEReasoningEntry(prev: VEConversationState, entry: VEReasoningEntry): VEConversationState {
    const text = entry.text;
    if (!text) return prev;
    const fromId = entry.fromId;
    const error = prev.error?.type === "response_timeout" ? null : prev.error;
    const activeFrom = prev.streamReasoningFromId || (prev.streaming ? prev.streamFromId : "");
    const sameSpeaker = !fromId || !activeFrom || participantIdentityMatches(fromId, activeFrom);
    if (sameSpeaker) {
        return {
            ...prev,
            streamReasoning: prev.streamReasoning + text,
            streamReasoningFromId: fromId || activeFrom,
            error,
        };
    }
    const openStream = !!prev.streamContent || prev.streamAttachments.length > 0;
    if (openStream) {
        return {
            ...prev,
            heldReasoning: parkHeldReasoning(prev.heldReasoning, fromId, text),
            error,
        };
    }
    const settled = prev.streamReasoning.trim();
    return {
        ...prev,
        messages: settled ? [...prev.messages, reasoningOnlyMessage(prev.streamReasoningFromId || activeFrom, settled)] : prev.messages,
        streamReasoning: text,
        streamReasoningFromId: fromId,
        error,
    };
}

function veEventSpeakerId(data: { from_id?: unknown; fromId?: unknown; sender_id?: unknown; senderId?: unknown } | null | undefined): string {
    return String(data?.from_id || data?.fromId || data?.sender_id || data?.senderId || "");
}

/** Speaker who currently owns the open answer or the live thought. */
function openVEStreamSpeaker(prev: VEConversationState): string {
    if (prev.streaming) return prev.streamFromId;
    if (prev.streamReasoning.trim() || prev.streamContent || prev.streamAttachments.length > 0) {
        return prev.streamReasoningFromId || prev.streamFromId;
    }
    return "";
}

function joinVEReasoning(existing: string | undefined, extra: string): string | undefined {
    const base = (existing || "").trim();
    const next = extra.trim();
    if (!next) return base || undefined;
    if (!base || base === next || base.endsWith(next)) return base || next;
    return base + next;
}

/**
 * The conversation keeps one tool hold. An unnamed start is that hold.
 * A named start belongs to that employee and ends when that employee ends.
 */
function veSpeakerEndsTool(owner: string, speaker: string): boolean {
    if (!owner) return true;
    return !!speaker && participantIdentityMatches(owner, speaker);
}

/** An unnamed tool_done is the global hold finishing. Another employee's done leaves the hold. */
function veToolDoneEndsHold(owner: string, speaker: string): boolean {
    if (!speaker) return true;
    return veSpeakerEndsTool(owner, speaker);
}

/**
 * A stream_end from someone other than the open speaker. Concurrent employees
 * each finish on their own; folding that ending onto the live buffer would
 * cut off whoever is still talking and release the turn.
 */
function applyForeignVEStreamEnd(
    prev: VEConversationState,
    endFrom: string,
    endName: string,
    terminalContent: string,
    endAttachments: VEMessageAttachment[],
): VEConversationState {
    const taken = takeHeldReasoning(prev.heldReasoning, endFrom);
    let extraReasoning = taken.text.trim();
    let streamReasoning = prev.streamReasoning;
    let streamReasoningFromId = prev.streamReasoningFromId;
    if (streamReasoningFromId && participantIdentityMatches(streamReasoningFromId, endFrom)) {
        const live = streamReasoning.trim();
        if (live) extraReasoning = extraReasoning ? extraReasoning + live : live;
        streamReasoning = "";
        streamReasoningFromId = "";
    }
    const kept = {
        heldReasoning: taken.rest,
        streamReasoning,
        streamReasoningFromId,
    };
    if (!terminalContent && endAttachments.length === 0 && !extraReasoning) {
        if (taken.rest === prev.heldReasoning && streamReasoning === prev.streamReasoning) return prev;
        return { ...prev, ...kept };
    }
    for (let i = prev.messages.length - 1; i >= 0; i--) {
        const message = prev.messages[i];
        // This turn starts at the latest user message. An earlier answer stays as it was.
        if (message.role === "user") break;
        if (message.role !== "assistant" || !message.fromId || !participantIdentityMatches(message.fromId, endFrom)) continue;
        const content = projectAnswerSlices(message.content, terminalContent);
        const attachments = endAttachments.length
            ? mergeVEMessageAttachments(message.attachments ?? [], endAttachments)
            : (message.attachments ?? []);
        const reasoning = joinVEReasoning(message.reasoning, extraReasoning);
        const unchanged = content === message.content
            && (reasoning || undefined) === (message.reasoning || undefined)
            && endAttachments.length === 0
            && taken.rest === prev.heldReasoning
            && streamReasoning === prev.streamReasoning;
        if (unchanged) return prev;
        const messages = prev.messages.slice();
        messages[i] = {
            ...message,
            content,
            attachments: attachments.length ? attachments : undefined,
            reasoning,
            pendingAnswer: undefined,
        };
        return { ...prev, ...kept, messages };
    }
    const created: VEMessage = {
        id: generateMsgId(),
        role: "assistant",
        content: terminalContent,
        timestamp: Date.now(),
        fromId: endFrom,
        fromName: endName || undefined,
        attachments: endAttachments.length ? endAttachments : undefined,
        reasoning: extraReasoning || undefined,
    };
    return { ...prev, ...kept, messages: [...prev.messages, created] };
}

function veMessagesForSnapshot(state: VEConversationState): VEMessage[] {
    const heldMessages = state.heldReasoning.flatMap((item) => {
        const text = item.text.trim();
        if (!text) return [];
        const message: VEMessage = {
            id: `held-snapshot-${state.sessionId || "active"}-${item.fromId || "assistant"}`,
            role: "assistant",
            content: "",
            timestamp: Date.now(),
            fromId: item.fromId || undefined,
            reasoning: text,
        };
        return [message];
    });
    const messages = heldMessages.length ? [...state.messages, ...heldMessages] : state.messages;
    const reasoning = state.streamReasoning.trim();
    if (!state.streamContent && state.streamAttachments.length === 0 && !reasoning) return messages;
    return [...messages, {
        id: `stream-snapshot-${state.sessionId || "active"}-${state.streamFromId || state.streamReasoningFromId || "assistant"}`,
        role: "assistant",
        content: state.streamContent,
        timestamp: Date.now(),
        fromId: state.streamFromId || state.streamReasoningFromId || undefined,
        fromName: state.streamFromName || undefined,
        attachments: state.streamAttachments.length ? state.streamAttachments : undefined,
        reasoning: reasoning || undefined,
        pendingAnswer: (state.streamContent || state.streamAttachments.length > 0) ? true : undefined,
    }];
}

function veReasoningPanelLabel(lang: string | undefined, live: boolean): string {
    return live
        ? tailText(lang ?? "", "Thinking...", "正在思考")
        : tailText(lang ?? "", "Thinking process", "思考过程");
}

/** Create a session with timeout */
function createSessionWithTimeout<T>(
    promise: Promise<T>,
    timeoutMs: number
): Promise<T> {
    return new Promise<T>((resolve, reject) => {
        const timeout = setTimeout(() => reject(new Error("session_timeout")), timeoutMs);
        promise.then(
            (value) => {
                clearTimeout(timeout);
                resolve(value);
            },
            (error) => {
                clearTimeout(timeout);
                reject(error);
            }
        );
    });
}

function normalizeMentionParticipantId(value: string | undefined): string {
    return normalizeParticipantId(value);
}

function participantNameById(participants: MentionParticipant[] | undefined, id?: string): string {
    const normalized = normalizeMentionParticipantId(id);
    if (!normalized || !participants?.length) return "";
    return participants.find((p) => participantIdentityMatches(p.id, normalized))?.name || "";
}


function readableSpeakerName(
    candidate: string | undefined,
    fromId: string | undefined,
    participants: MentionParticipant[] | undefined,
    fallback: string,
): string {
    const name = String(candidate || "").trim();
    const id = String(fromId || "").trim();
    const participantName = participantNameById(participants, id);
    if (name && name !== id && !looksLikeRawParticipantId(name)) return name;
    return participantName || fallback;
}

function readableConversationPartnerName(name: string, id: string, isZh: boolean | string): string {
    const candidate = String(name || "").trim();
    const normalizedId = String(id || "").trim();
    if (candidate && candidate !== normalizedId && !looksLikeRawParticipantId(candidate)) return candidate;
    return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Digital employee", "\u6570\u5b57\u5458\u5de5");
}

function participantColorById(participants: MentionParticipant[] | undefined, id: string | undefined, fallback: string): string {
    const normalized = normalizeMentionParticipantId(id);
    const index = participants?.findIndex((p) => participantIdentityMatches(p.id, normalized)) ?? -1;
    return index >= 0 ? getParticipantColor(index) : fallback;
}

function veLang(isZh: boolean | string): string {
    return typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en");
}

function veChinese(isZh: boolean | string): boolean {
    if (typeof isZh !== "string") return !!isZh;
    const normalized = normalizeLang(isZh);
    return normalized === "zh-Hans" || normalized === "zh-Hant";
}

function buildLocalEmployeeIntro(
    veName: string,
    veId: string,
    veSkillDescription: string | undefined,
    isZh: boolean | string,
): string {
    const lang = veLang(isZh);
    const displayName = readableConversationPartnerName(veName, veId, lang);
    const skillDescription = String(veSkillDescription || "").trim();
    if (veChinese(isZh)) {
        const lines = [`你好，我是${displayName}。`];
        if (skillDescription) {
            lines.push(`我擅长：${skillDescription}。`);
        }
        lines.push("你可以直接告诉我任务目标、背景材料或期望输出，我会尽快开始处理。");
        return lines.join("\n");
    }
    const lines = [tailText(lang, `Hi, I am ${displayName}.`, `你好，我是${displayName}。`)];
    if (skillDescription) {
        lines.push(tailText(lang, `I am good at: ${skillDescription}.`, `我擅长：${skillDescription}。`));
    }
    lines.push(tailText(lang, "You can tell me the goal, context, or expected output and I will get started.", "你可以直接告诉我任务目标、背景材料或期望输出，我会尽快开始处理。"));
    return lines.join("\n");
}

function buildLocalEmployeeIntroMessage(
    veId: string,
    veName: string,
    veSkillDescription: string | undefined,
    isZh: boolean | string,
): VEMessage {
    return {
        id: `local-intro:${normalizeMentionParticipantId(veId) || "ve"}`,
        role: "assistant",
        content: buildLocalEmployeeIntro(veName, veId, veSkillDescription, isZh),
        timestamp: Date.now(),
        fromId: veId,
        fromName: readableConversationPartnerName(veName, veId, isZh),
        localOnly: true,
        messageKind: "employee_intro",
    };
}

function escapeRegExp(value: string): string {
    return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function isExplicitVEHistoryResetCommand(content: string): boolean {
    const trimmed = String(content || "").trim().toLowerCase();
    return trimmed === "/new" || trimmed === "/reset" || trimmed === "/clear";
}

function hasMention(content: string, label: string): boolean {
    const escaped = escapeRegExp(label);
    return new RegExp(`(^|[^A-Za-z0-9_.-])@${escaped}(?=$|[^A-Za-z0-9_.-])`).test(content);
}

function mentionLabelsForParticipant(participant: MentionParticipant): string[] {
    const labels = new Set<string>();
    const name = String(participant.name || "").trim();
    if (name) labels.add(name);
    if (participantIdentityMatches(participant.id, LEGACY_LOCAL_AI_PARTICIPANT_ID) || isLocalAIName(name)) {
        labels.add(LOCAL_AI_DISPLAY_NAME_EN);
        labels.add(LOCAL_AI_DISPLAY_NAME_ZH_HANS);
        labels.add(LOCAL_AI_DISPLAY_NAME_ZH_HANT);
        labels.add("\u672c\u5730AI");
        labels.add("\u672c\u5730 AI");
        labels.add("\u672c\u673aAI");
        labels.add("\u672c\u673a AI");
        labels.add("\u672c\u6a5f AI");
        labels.add("\u672c\u5730\u667a\u80fd\u4f53");
        labels.add("\u672c\u673a\u667a\u80fd\u4f53");
    }
    return [...labels];
}

function mentionedParticipantIds(content: string, participants: MentionParticipant[] | undefined): string[] {
    if (!participants?.length) return [];
    const mentioned = new Set<string>();
    for (const participant of participants) {
        if (mentionLabelsForParticipant(participant).some((label) => hasMention(content, label))) {
            const id = String(participant.id || "").trim();
            if (id) mentioned.add(id);
        }
    }
    return [...mentioned];
}

function hasUnresolvedMentionTrigger(content: string): boolean {
    return /(^|[^A-Za-z0-9_.-])@[^\s@]+/.test(content);
}

function outgoingTargetParticipantIds(content: string, participants: MentionParticipant[] | undefined): string[] {
    const mentioned = mentionedParticipantIds(content, participants);
    if (mentioned.length > 0 || hasUnresolvedMentionTrigger(content)) return mentioned;
    return [];
}

function isLocalGroupParticipant(participant: MentionParticipant): boolean {
    const id = normalizeMentionParticipantId(participant.id);
    return participantIdentityMatches(id, LEGACY_LOCAL_AI_PARTICIPANT_ID) || isLocalAIName(participant.name);
}

function groupSessionVEIds(primaryVEId: string, participants: MentionParticipant[] | undefined): string[] {
    const ids: string[] = [];
    const add = (value: string | undefined) => {
        const id = String(value || "").trim();
        if (!id) return;
        const normalized = normalizeMentionParticipantId(id);
        if (ids.some(existing => participantIdentityMatches(existing, normalized))) return;
        ids.push(id);
    };
    add(primaryVEId);
    for (const participant of participants || []) {
        if (isLocalGroupParticipant(participant)) continue;
        add(participant.id);
    }
    return ids;
}

// --- Component ---

export const VEConversationView = forwardRef<VEConversationHandle, VEConversationViewProps>(function VEConversationView({
    veId,
    veName,
    avatarDataURL,
    veSkillDescription,
    theme,
    lang,
    initialOnlineStatus,
    existingSessionId,
    initialMessages,
    initialInputText,
    active = true,
    readOnly = false,
    clearSignal = 0,
    initiateConversation,
    initiateGroupConversation,
    registerLocalExecutorInGroup,
    sendMessage,
    sendGroupMessage,
    sendMessageWithAttachments,
    sendGroupMessageWithAttachments,
    closeSession,
    participants,
    externalMentionInsert,
    onSessionIdChange,
    onConversationCleared,
}, ref) {
    const [state, setState] = useState<VEConversationState>({
        sessionId: existingSessionId || null,
        messages: initialMessages || [],
        streaming: false,
        streamContent: "",
        streamReasoning: "",
        streamReasoningFromId: "",
        heldReasoning: [],
        streamFromId: "",
        streamFromName: "",
        streamAttachments: [],
        unfinishedAnswerIds: pendingSpeakerIds(initialMessages || []),
        activityPhase: "",
        activityName: "",
        error: null,
        connectionState: existingSessionId ? "connected" : "connected",
        reconnectAttempt: 0,
    });
    const [inputText, setInputText] = useState(initialInputText || "");
    const [mentionOpen, setMentionOpen] = useState(false);
    const [mentionQuery, setMentionQuery] = useState("");
    const [mentionStart, setMentionStart] = useState(-1);
    const [mentionSelectedIndex, setMentionSelectedIndex] = useState(0);
    const [sending, setSending] = useState(false);
    const [awaitingReplyVisible, setAwaitingReplyVisible] = useState(false);
    const [visibleQueue, setVisibleQueue] = useState<QueuedVEMessage[]>([]);
    const [queuedEditingEntryId, setQueuedEditingEntryId] = useState<string | null>(null);
    const [promptHistoryState, setPromptHistoryState] = useState(() => ({ veId, history: loadVEPromptHistory(veId) }));
    // Track VE online status; input is disabled when offline.
    const [veOnline, setVeOnline] = useState(initialOnlineStatus !== "offline");
    const veCanAcceptFileDrop = veOnline && !readOnly && !sending;
    const { handlePaste, handleDragOver, handleDrop, attachFilePaths, pendingAttachments, setPendingAttachments } = usePastedImageAttachments(undefined, { disabled: !veCanAcceptFileDrop });
    const veContainerRef = useRef<HTMLDivElement | null>(null);
    useNativeFileDropTarget(veContainerRef, attachFilePaths, { enabled: veCanAcceptFileDrop, targetId: "ve-conversation" });
    const [responseWatchdogTimeoutSec, setResponseWatchdogTimeoutSec] = useState(DEFAULT_AGENT_TIMEOUT_SEC);
    const [historyLoadSettledSessionId, setHistoryLoadSettledSessionId] = useState("");
    const [historyLoadSucceededSessionId, setHistoryLoadSucceededSessionId] = useState("");
    const [historyLoadFailedSessionId, setHistoryLoadFailedSessionId] = useState("");

    // Refs for imperative state access (avoids stale closure in useImperativeHandle)
    const stateRef = useRef(state);
    stateRef.current = state;
    const inputTextRef = useRef(inputText);
    inputTextRef.current = inputText;

    // Expose getState() to parent via ref; parent calls this before unmount to snapshot state
    useImperativeHandle(ref, () => ({
        getState: () => {
            streamChunkCoalescerRef.current?.flush("ve");
            reasoningCoalescerRef.current?.flush("ve");
            return {
                messages: veMessagesForSnapshot(stateRef.current),
                sessionId: stateRef.current.sessionId,
                inputText: inputTextRef.current,
            };
        },
    }), []);

    const mountedRef = useRef(true);
    const messagesEndRef = useRef<HTMLDivElement>(null);
    const messageListRef = useRef<HTMLDivElement | null>(null);
    // Screen-based DOM window for long VE transcripts. The full message array
    // stays in memory for scroll/queue logic; only the rows near the viewport
    // own DOM nodes, with a spacer preserving scrollbar geometry.
    const messageRenderWindow = useConversationRenderWindow({
        containerRef: messageListRef,
        messages: state.messages,
        conversationKey: `ve-render:${state.sessionId || "new"}:${veId}`,
        enabled: active,
        bodySelector: ".vecv-message-body",
    });
    const followTailRef = useRef(true);
    const scrollIntentRef = useRef(false);
    const pinningTailRef = useRef(false);
    const lastFollowedUserIdRef = useRef("");
    const tailResizeObserverRef = useRef<ResizeObserver | null>(null);
    const inputRef = useRef<HTMLTextAreaElement | null>(null);
    const focusTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const queuedMessagesRef = useRef<QueuedVEMessage[]>([]);
    const sessionIdRef = useRef<string | null>(existingSessionId || null);
    const reconnectAttemptRef = useRef(0);
    const sendingRef = useRef(false);
    const awaitingReplyRef = useRef(false);
    const activityArmedRef = useRef(false);
    const toolInProgressRef = useRef(false);
    const toolOwnerRef = useRef("");
    const queueDrainRunningRef = useRef(false);
    const responseWatchdogRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const silenceTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    // 33ms coalescer for ve:stream_chunk updates. The first chunk of a burst
    // paints immediately; later chunks fold into one state update per flush
    // (terminal events flush eagerly). Created once — the flush callback only
    // uses stable refs and setState, so it survives effect re-subscription.
    const publishStreamChunks = useCallback((entries: VEStreamChunkEntry[]) => {
        if (entries.length === 0) return;
        const apply = (prev: VEConversationState) => {
            let next = prev;
            for (const entry of entries) next = applyVEStreamChunkEntry(next, entry);
            return next;
        };
        stateRef.current = apply(stateRef.current);
        setState(prev => apply(prev));
    }, []);
    const publishReasoning = useCallback((entries: VEReasoningEntry[]) => {
        if (entries.length === 0) return;
        const apply = (prev: VEConversationState) => {
            let next = prev;
            for (const entry of entries) next = applyVEReasoningEntry(next, entry);
            return next;
        };
        stateRef.current = apply(stateRef.current);
        setState(prev => apply(prev));
    }, []);
    const streamChunkCoalescerRef = useRef<StreamCoalescer<string, VEStreamChunkEntry> | null>(null);
    if (streamChunkCoalescerRef.current === null) {
        streamChunkCoalescerRef.current = createStreamCoalescer<string, VEStreamChunkEntry>({
            onFlush: (_key, entries) => publishStreamChunks(entries),
        });
    }
    const reasoningCoalescerRef = useRef<StreamCoalescer<string, VEReasoningEntry> | null>(null);
    if (reasoningCoalescerRef.current === null) {
        reasoningCoalescerRef.current = createStreamCoalescer<string, VEReasoningEntry>({
            onFlush: (_key, entries) => publishReasoning(entries),
        });
    }
    const authPendingTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const loadedHistorySessionRef = useRef<string>("");
    const wasActiveRef = useRef(active);
    const skipHistoryLoadSessionIdsRef = useRef<Set<string>>(new Set());
    const showLocalIntroAfterClearRef = useRef(false);
    const sessionInitInFlightRef = useRef<Promise<boolean> | null>(null);
    const sessionInitGenerationRef = useRef(0);
    const lastVEIdRef = useRef(veId);
    const [queueDrainSignal, setQueueDrainSignal] = useState(0);

    sendingRef.current = sending;

    const isZh = !!lang?.startsWith("zh");
    const localSpeakerName = tailText(lang ?? "", "Me", "\u6211");
    const assistantDisplayName = useMemo(() => readableConversationPartnerName(veName, veId, lang ?? ""), [lang, veId, veName]);
    const safeAssistantAvatar = useMemo(() => safeAvatarDataURL(avatarDataURL), [avatarDataURL]);
    const [loadedAssistantAvatar, setLoadedAssistantAvatar] = useState("");
    const assistantAvatar = safeAssistantAvatar || loadedAssistantAvatar;
    const streamingFromPrimaryAssistant = !participants?.length ||
        !state.streamFromId ||
        participantIdentityMatches(state.streamFromId, veId);
    const canSend = veOnline && !readOnly && !sending && (!!inputText.trim() || pendingAttachments.length > 0);

    // VE tab metadata deliberately excludes base64 avatars from localStorage.
    // Restore the image from the current employee directory when a reopened tab
    // does not already have one, so message labels retain the employee identity.
    useEffect(() => {
        if (safeAssistantAvatar) {
            setLoadedAssistantAvatar("");
            return;
        }
        let cancelled = false;
        setLoadedAssistantAvatar("");
        void getWailsAppModule()
            .then(async (mod) => {
                const listFn = (mod as any).ListVirtualEmployees;
                return loadVirtualEmployeeDirectory(listFn);
            })
            .then((employees: unknown) => {
                if (cancelled || !Array.isArray(employees)) return;
                const employee = employees.find((item: any) =>
                    participantIdentityMatches(item?.id, veId) ||
                    participantIdentityMatches(item?.machine_id, veId)
                );
                setLoadedAssistantAvatar(safeAvatarDataURL(employee?.avatar_data_url));
            })
            .catch(() => {
                if (!cancelled) setLoadedAssistantAvatar("");
            });
        return () => { cancelled = true; };
    }, [safeAssistantAvatar, veId]);

    useEffect(() => {
        const veChanged = lastVEIdRef.current !== veId;
        lastVEIdRef.current = veId;
        if (initialOnlineStatus === "offline") setVeOnline(false);
        else if (initialOnlineStatus === "online" || veChanged) setVeOnline(true);
    }, [initialOnlineStatus, veId]);

    const clearAuthPendingTimer = useCallback(() => {
        if (authPendingTimerRef.current) {
            clearTimeout(authPendingTimerRef.current);
            authPendingTimerRef.current = null;
        }
    }, []);

    const scheduleAuthPendingTimeout = useCallback((err: unknown) => {
        clearAuthPendingTimer();
        const expiresAt = extractAuthPendingExpiryMs(err);
        if (!expiresAt) return;
        const delay = expiresAt - Date.now();
        authPendingTimerRef.current = setTimeout(() => {
            authPendingTimerRef.current = null;
            sessionInitGenerationRef.current += 1;
            sessionInitInFlightRef.current = null;
            if (!mountedRef.current || sessionIdRef.current) return;
            setState((prev) => prev.sessionId ? prev : {
                ...prev,
                connectionState: "disconnected",
                error: { type: "auth_timeout", message: "expired" } as VEConversationError,
            });
        }, Math.max(0, delay));
    }, [clearAuthPendingTimer]);
    const inputReady = veOnline && !readOnly;
    const inputThemeMode: "light" | "dark" = isDarkHexColor(theme.bg) ? "dark" : "light";
    const voiceInputDisabledRef = useRef<((level: number) => void) | null>(null);
    const disabledVoiceInput = useMemo<UseVoiceInputResult>(() => ({
        state: "idle",
        asrReady: false,
        toggle: async () => {},
        startHold: async () => {},
        stopHold: () => {},
        holdRecording: false,
        duration: 0,
        isSpeaking: false,
        segmentCount: 0,
        error: null,
        onAudioLevelRef: voiceInputDisabledRef,
    }), []);

    const closeMentionPopover = useCallback(() => {
        setMentionOpen(false);
        setMentionQuery("");
        setMentionStart(-1);
        setMentionSelectedIndex(0);
    }, []);

    const showAwaitingReply = useCallback(() => {
        activityArmedRef.current = false;
        toolInProgressRef.current = false;
        toolOwnerRef.current = "";
        if (!mountedRef.current) return;
        setAwaitingReplyVisible(true);
        setState((prev) => {
            const clearActivity = !!(prev.activityPhase || prev.activityName);
            const clearPending = prev.unfinishedAnswerIds.length > 0;
            if (!clearActivity && !clearPending) return prev;
            return { ...prev, activityPhase: "", activityName: "", unfinishedAnswerIds: [] };
        });
    }, []);

    const hideAwaitingReply = useCallback(() => {
        if (mountedRef.current) setAwaitingReplyVisible(false);
    }, []);

    const releaseResponseGate = useCallback((timeoutReason?: "silence" | "total", timeoutSeconds?: number) => {
        if (!awaitingReplyRef.current) return; // already released — idempotent guard
        awaitingReplyRef.current = false;
        activityArmedRef.current = false;
        toolInProgressRef.current = false;
        toolOwnerRef.current = "";
        hideAwaitingReply();
        if (responseWatchdogRef.current) {
            clearTimeout(responseWatchdogRef.current);
            responseWatchdogRef.current = null;
        }
        if (silenceTimerRef.current) {
            clearTimeout(silenceTimerRef.current);
            silenceTimerRef.current = null;
        }
        if (!mountedRef.current) return;
        if (timeoutReason) {
            const timeoutMessage = timeoutReason === "silence"
                ? "response_silence"
                : `response_total:${Math.max(1, Math.round(timeoutSeconds || DEFAULT_AGENT_TIMEOUT_SEC))}`;
            // The wait is over. A thought that never became an answer is a
            // finished 思考过程, not a live 正在思考 beside 暂无响应. A partial
            // answer already on screen keeps its thought.
            setState((prev) => {
                const base = {
                    activityPhase: "",
                    activityName: "",
                    unfinishedAnswerIds: [] as string[],
                    error: { type: "response_timeout" as const, message: timeoutMessage },
                };
                if (prev.streaming) return { ...prev, ...base };
                return {
                    ...prev,
                    ...base,
                    ...clearedLiveReasoning(),
                    messages: settleParkedReasoning(prev),
                };
            });
            // Keep a durable, privacy-safe breadcrumb for support diagnosis. The
            // backend sanitizes the payload and writes it under ~/.maclaw.
            logVEFrontendDiagnostic({
                event: "response-timeout",
                reason: timeoutReason,
                session_id_present: !!sessionIdRef.current,
            });
        }
        setQueueDrainSignal((value) => value + 1);
    }, [hideAwaitingReply]);

    /**
     * Refresh the silence timer — called on every activity signal from the
     * remote (stream chunk, stream end, tool status). Implements a sliding window: as long
     * as the remote keeps sending signals, the silence timer never fires.
     * Only when the remote goes truly silent for SILENCE_TIMEOUT_SEC does the
     * gate release.
     */
    const refreshSilenceTimer = useCallback(() => {
        if (silenceTimerRef.current) clearTimeout(silenceTimerRef.current);
        silenceTimerRef.current = null;
        // A running tool may stay quiet longer than the idle window. The total
        // watchdog still ends a turn that never comes back.
        if (!awaitingReplyRef.current || toolInProgressRef.current) return;
        silenceTimerRef.current = setTimeout(() => {
            silenceTimerRef.current = null;
            releaseResponseGate("silence");
        }, SILENCE_TIMEOUT_SEC * 1000);
    }, [releaseResponseGate]);

    /**
     * Arm the response watchdog — dual-layer timeout:
     * 1. Silence timer (sliding window, SILENCE_TIMEOUT_SEC): refreshed on
     *    every activity signal. Fires when remote goes truly silent.
     * 2. Max total timer (responseWatchdogTimeoutSec): absolute upper bound.
     *    Fires regardless of activity — prevents infinite wait.
     */
    const armResponseWatchdog = useCallback(() => {
        // Layer 1: silence timer (sliding window)
        refreshSilenceTimer();
        // Layer 2: max total timeout (one-shot absolute upper bound)
        if (responseWatchdogRef.current) clearTimeout(responseWatchdogRef.current);
        responseWatchdogRef.current = setTimeout(() => {
            responseWatchdogRef.current = null;
            releaseResponseGate("total", responseWatchdogTimeoutSec);
        }, responseWatchdogTimeoutSec * 1000);
    }, [refreshSilenceTimer, releaseResponseGate, responseWatchdogTimeoutSec]);

    const scheduleInputFocus = useCallback((position?: number) => {
        if (focusTimerRef.current) clearTimeout(focusTimerRef.current);
        focusTimerRef.current = setTimeout(() => {
            focusTimerRef.current = null;
            const target = position ?? inputRef.current?.value.length ?? 0;
            inputRef.current?.focus();
            inputRef.current?.setSelectionRange(target, target);
        }, 0);
    }, []);

    const { inputAreaHeight, resizeInput, startInputResize } = useResizableAssistantInput(inputRef);

    const applyInputValue = useCallback((nextValue: string) => {
        setInputText(nextValue);
        requestAnimationFrame(() => {
            resizeInput();
            scheduleInputFocus(nextValue.length);
        });
    }, [resizeInput, scheduleInputFocus]);

    const { exitHistoryBrowsing, isSelectionCollapsedAtBoundary, recallHistory, rememberHistoryEdit, resetHistoryBrowsing } = useAssistantInputHistory({ applyInputValue, inputRef, inputValue: inputText, submittedPrompts: participantIdentityMatches(promptHistoryState.veId, veId) ? promptHistoryState.history : [] });
    const handleClearInput = useCallback(() => {
        if (!inputText) return;
        resetHistoryBrowsing();
        setInputText("");
        closeMentionPopover();
        if (inputRef.current) inputRef.current.style.height = "auto";
        requestAnimationFrame(() => inputRef.current?.focus());
    }, [closeMentionPopover, inputText, resetHistoryBrowsing]);

    const recordSubmittedPrompt = useCallback((prompt: string) => {
        setPromptHistoryState(prev => {
            const history = participantIdentityMatches(prev.veId, veId) ? prev.history : loadVEPromptHistory(veId);
            return { veId, history: appendVEPromptHistory(history, prompt) };
        });
    }, [veId]);

    const updateMentionState = useCallback((value: string, caret: number | null | undefined) => {
        if (readOnly || !participants?.length || caret == null) {
            closeMentionPopover();
            return;
        }
        const beforeCaret = value.slice(0, caret);
        const match = beforeCaret.match(MENTION_TRIGGER_PATTERN);
        if (!match) {
            closeMentionPopover();
            return;
        }
        const query = match[2] || "";
        const normalizedQuery = query.trim().toLowerCase();
        const hasMatches = !normalizedQuery || participants.some((p) =>
            p.name.toLowerCase().includes(normalizedQuery)
        );
        if (!hasMatches) {
            closeMentionPopover();
            return;
        }
        const atIndex = beforeCaret.length - query.length - 1;
        setMentionStart(atIndex);
        setMentionQuery(query);
        setMentionSelectedIndex(0);
        setMentionOpen(true);
    }, [closeMentionPopover, participants, readOnly]);

    const mentionFiltered = useMemo(() => {
        if (!participants?.length) return [];
        const query = mentionQuery.trim().toLowerCase();
        if (!query) return participants;
        return participants.filter((p) =>
            p.name.toLowerCase().includes(query)
        );
    }, [mentionQuery, participants]);

    const insertMentionParticipant = useCallback((participant: MentionParticipant) => {
        if (readOnly) return;
        const textarea = inputRef.current;
        const caret = textarea?.selectionStart ?? inputText.length;
        const start = mentionStart >= 0 ? mentionStart : caret;
        const mention = `@${participant.name} `;
        const next = `${inputText.slice(0, start)}${mention}${inputText.slice(caret)}`;
        const nextCaret = start + mention.length;
        setInputText(next);
        closeMentionPopover();
        scheduleInputFocus(nextCaret);
    }, [closeMentionPopover, inputText, mentionStart, readOnly, scheduleInputFocus]);

    const mentionKeyDown = useMentionKeyboard(mentionOpen, mentionFiltered, mentionSelectedIndex, setMentionSelectedIndex, insertMentionParticipant, closeMentionPopover);

    useEffect(() => {
        if (readOnly) closeMentionPopover();
    }, [closeMentionPopover, readOnly]);

    useEffect(() => {
        if (!readOnly) return;
        queuedMessagesRef.current = [];
        setVisibleQueue([]);
        sendingRef.current = false;
        awaitingReplyRef.current = false;
        toolInProgressRef.current = false;
        toolOwnerRef.current = "";
        queueDrainRunningRef.current = false;
        if (responseWatchdogRef.current) {
            clearTimeout(responseWatchdogRef.current);
            responseWatchdogRef.current = null;
        }
        setSending(false);
        hideAwaitingReply();
    }, [hideAwaitingReply, readOnly]);

    useEffect(() => {
        if (readOnly || !externalMentionInsert?.name) return;
        const mention = `@${externalMentionInsert.name} `;
        const textarea = inputRef.current;
        closeMentionPopover();
        setInputText((prev) => {
            const caret = textarea?.selectionStart ?? prev.length;
            const prefix = prev.slice(0, caret);
            const suffix = prev.slice(caret).replace(/^\s+/, "");
            const spacer = prefix && !prefix.endsWith(" ") ? " " : "";
            const next = `${prefix}${spacer}${mention}${suffix}`;
            scheduleInputFocus(prefix.length + spacer.length + mention.length);
            return next;
        });
    }, [closeMentionPopover, externalMentionInsert, readOnly, scheduleInputFocus]);

    // Keep sessionIdRef in sync
    useEffect(() => {
        sessionIdRef.current = state.sessionId;
        if (state.sessionId) onSessionIdChange?.(state.sessionId);
    }, [onSessionIdChange, state.sessionId]);

    useEffect(() => {
        setPromptHistoryState({ veId, history: loadVEPromptHistory(veId) });
    }, [veId]);

    useEffect(() => {
        persistVEPromptHistory(promptHistoryState.veId, promptHistoryState.history);
    }, [promptHistoryState]);

    useEffect(() => {
        const becameActive = active && !wasActiveRef.current;
        wasActiveRef.current = active;
        if (!becameActive || !historyLoadFailedSessionId) return;
        // A transient Hub/network failure must not permanently poison this
        // mounted tab. Re-focusing it starts a fresh authoritative lookup.
        loadedHistorySessionRef.current = "";
        setHistoryLoadSettledSessionId("");
        setHistoryLoadSucceededSessionId("");
        setHistoryLoadFailedSessionId("");
    }, [active, historyLoadFailedSessionId]);

    useEffect(() => {
        const sessionId = String(state.sessionId || "").trim();
        const resumedExistingSessionId = String(existingSessionId || "").trim();
        // Allow history loading when:
        // 1. We have an existingSessionId (tab reopened with cached session), OR
        // 2. We have participants (group chat), OR
        // 3. We have a sessionId from initSession() that was NOT explicitly skipped
        //    (initSession may reuse a sticky session that already has history)
        if (!resumedExistingSessionId && (participants?.length || 0) === 0 && !sessionId) return;
        if (skipHistoryLoadSessionIdsRef.current.has(sessionId)) return;
        // A synthetic local intro is rendered while the first lookup is in
        // flight. It must not block a later retry after a transient Hub
        // failure, and a successful lookup must be allowed to replace it.
        const onlyLocalIntro = state.messages.length === 1
            && state.messages[0]?.localOnly === true
            && state.messages[0]?.messageKind === "employee_intro";
        if (!sessionId || loadedHistorySessionRef.current === sessionId || (state.messages.length > 0 && !onlyLocalIntro)) return;
        loadedHistorySessionRef.current = sessionId;
        setHistoryLoadSettledSessionId("");
        setHistoryLoadSucceededSessionId("");
        let cancelled = false;
        void getWailsAppModule()
            .then((mod) => (mod as any).GroupDiscussionGetConsultationDetail?.(sessionId))
            .then((detail: VEHistoryDetail | undefined) => {
                if (cancelled) return;
                if (!detail) {
                    setHistoryLoadSucceededSessionId("");
                    // Treat an unavailable/empty response as a recoverable
                    // lookup failure. Re-focusing the tab will retry instead
                    // of permanently accepting the synthetic intro.
                    setHistoryLoadFailedSessionId(sessionId);
                    return;
                }
                const history = veMessagesFromHistoryDetail(detail, veId, assistantDisplayName, localSpeakerName);
                if (!history.length) {
                    setHistoryLoadSucceededSessionId("");
                    // An empty payload can be returned while Hub is still
                    // catching up. Keep the intro visible, but mark the
                    // lookup recoverable so focusing the tab retries it.
                    setHistoryLoadFailedSessionId(sessionId);
                    return;
                }
                setHistoryLoadFailedSessionId("");
                setHistoryLoadSucceededSessionId(sessionId);
                setState((prev) => {
                    const canReplaceIntro = prev.messages.length === 1
                        && prev.messages[0]?.localOnly === true
                        && prev.messages[0]?.messageKind === "employee_intro";
                    if (prev.sessionId !== sessionId || (prev.messages.length > 0 && !canReplaceIntro)) return prev;
                    return { ...prev, messages: history };
                });
            })
            .catch(() => {
                if (!cancelled) {
                    setHistoryLoadSucceededSessionId("");
                    setHistoryLoadFailedSessionId(sessionId);
                }
            })
            .finally(() => {
                if (!cancelled) setHistoryLoadSettledSessionId(sessionId);
            });
        return () => { cancelled = true; };
    }, [active, assistantDisplayName, existingSessionId, localSpeakerName, participants?.length, state.messages.length, state.sessionId, veId]);

    useEffect(() => {
        const sessionId = String(state.sessionId || "").trim();
        if (!sessionId) return;
        if ((participants?.length || 0) > 0) return;
        const resumedExistingSessionId = String(existingSessionId || "").trim();
        if (resumedExistingSessionId && resumedExistingSessionId === sessionId) return;
        if ((initialMessages?.length || 0) > 0) return;
        if (state.messages.length > 0) return;
        // If history loading has been initiated for this session (loadedHistorySessionRef
        // is set synchronously before async fetch), wait for it to settle before showing
        // the intro message. This prevents the intro from racing with history load.
        if (loadedHistorySessionRef.current === sessionId && historyLoadSettledSessionId !== sessionId) return;
        // If history was successfully loaded (even if messages were set by the history
        // effect's setState), don't show the intro.
        if (historyLoadSucceededSessionId === sessionId) return;
        const introMessage = buildLocalEmployeeIntroMessage(veId, veName, veSkillDescription, lang ?? "");
        setState((prev) => {
            if (String(prev.sessionId || "").trim() !== sessionId || prev.messages.length > 0) return prev;
            return { ...prev, messages: [introMessage] };
        });
    }, [existingSessionId, historyLoadSettledSessionId, historyLoadSucceededSessionId, initialMessages, lang, participants?.length, state.messages.length, state.sessionId, veId, veName, veSkillDescription]);


    // Keep reconnectAttemptRef in sync with state resets (e.g. successful session init)
    useEffect(() => {
        reconnectAttemptRef.current = state.reconnectAttempt;
    }, [state.reconnectAttempt]);

    const pinConversationTail = useCallback((force: boolean) => {
        const container = messageListRef.current;
        if (!container) return;
        if (force) {
            followTailRef.current = true;
            scrollIntentRef.current = false;
        }
        if (!followTailRef.current) return;
        pinningTailRef.current = true;
        try {
            // Pin this list only. scrollIntoView would also move outer panes,
            // and a smooth animation lags behind each streamed token.
            const result = tryPinAssistantOutput(container, null, "auto", scrollIntentRef.current);
            if (result === "abandoned") followTailRef.current = false;
            else scrollIntentRef.current = false;
        } finally {
            pinningTailRef.current = false;
        }
    }, []);

    const noteConversationWheel = useCallback((event: ReactWheelEvent<HTMLDivElement>) => {
        if (event.deltaY < 0) scrollIntentRef.current = true;
    }, []);

    const noteConversationPointerDown = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
        if (event.currentTarget === event.target) scrollIntentRef.current = true;
    }, []);

    const handleConversationScroll = useCallback(() => {
        const container = messageListRef.current;
        if (!container || pinningTailRef.current) return;
        // Window trim/load corrections mutate rows and the spacer across two
        // commits; a scroll observed mid-correction is not a reader gesture.
        if (container.hasAttribute(TRANSCRIPT_WINDOW_ADJUSTING_ATTR)) return;
        const next = applyUserScrollFollow(scrollIntentRef.current, isAwayFromBottom(container), !followTailRef.current);
        followTailRef.current = !next.userScrolledUp;
        scrollIntentRef.current = next.userIntent;
    }, []);

    // Keep the latest reply in view while the reader is already at the tail.
    useEffect(() => {
        let lastUserId = "";
        for (let i = state.messages.length - 1; i >= 0; i--) {
            if (state.messages[i]?.role === "user") {
                lastUserId = state.messages[i].id;
                break;
            }
        }
        const force = lastUserId !== "" && lastUserId !== lastFollowedUserIdRef.current;
        if (lastUserId) lastFollowedUserIdRef.current = lastUserId;
        pinConversationTail(force);
        const container = messageListRef.current;
        const tail = container?.lastElementChild;
        if (tail) tailResizeObserverRef.current?.observe(tail);
    }, [awaitingReplyVisible, pinConversationTail, state.activityPhase, state.messages, state.streamContent, state.streamReasoning]);

    useEffect(() => {
        if (typeof ResizeObserver !== "function") return;
        let frame = 0;
        const observer = new ResizeObserver(() => {
            if (!followTailRef.current || frame !== 0) return;
            frame = requestAnimationFrame(() => {
                frame = 0;
                if (followTailRef.current) pinConversationTail(false);
            });
        });
        tailResizeObserverRef.current = observer;
        const container = messageListRef.current;
        if (container) observer.observe(container);
        return () => {
            observer.disconnect();
            tailResizeObserverRef.current = null;
            if (frame !== 0) cancelAnimationFrame(frame);
        };
    }, [pinConversationTail]);

    // Track VE online/offline status via events
    useEffect(() => {
        const unsub = EventsOn("ve:status_change", (data: any) => {
            if (!data) return;
            const { ids, status } = veStatusEventInfo(data);
            if (!ids.some((id) => participantIdentityMatches(id, veId))) return;
            if (status === "online") setVeOnline(true);
            else if (status === "offline") setVeOnline(false);
        });
        return () => {
            if (typeof unsub === "function") unsub();
            else EventsOff("ve:status_change");
        };
    }, [veId]);

    useEffect(() => {
        let cancelled = false;
        getWailsAppModule()
            .then((mod) => (mod as any).LoadConfig?.())
            .then((cfg) => {
                if (!cancelled) setResponseWatchdogTimeoutSec(normalizeAgentTimeoutSeconds(cfg?.agent_response_timeout_sec));
            })
            .catch(() => {
                if (!cancelled) setResponseWatchdogTimeoutSec(DEFAULT_AGENT_TIMEOUT_SEC);
            });
        const handleConfigChanged = (cfg?: any) => {
            setResponseWatchdogTimeoutSec(normalizeAgentTimeoutSeconds(cfg?.agent_response_timeout_sec));
        };
        const unsub = EventsOn("config-changed", handleConfigChanged);
        const handleLocalConfigChanged = (event: Event) => handleConfigChanged((event as CustomEvent).detail);
        window.addEventListener(LOCAL_CONFIG_CHANGED_EVENT, handleLocalConfigChanged);
        return () => {
            cancelled = true;
            if (typeof unsub === "function") unsub();
            else EventsOff("config-changed");
            window.removeEventListener(LOCAL_CONFIG_CHANGED_EVENT, handleLocalConfigChanged);
        };
    }, []);

    // --- Session Management ---

    const initSession = useCallback(async () => {
        if (sessionInitInFlightRef.current) return sessionInitInFlightRef.current;
        const initGeneration = sessionInitGenerationRef.current;
        const veIds = participants?.length ? groupSessionVEIds(veId, participants) : [veId];
        const shouldRegisterLocalExecutor = !!participants?.some(isLocalGroupParticipant);
        const startSession = async () => {
            if (initiateGroupConversation && participants?.length) {
                return initiateGroupConversation(veIds);
            }
            if (initiateConversation) {
                return initiateConversation(veId);
            }
            const mod = await getWailsAppModule();
            if (participants?.length && typeof (mod as any).InitiateGroupConversation === "function") {
                return (mod as any).InitiateGroupConversation(veIds);
            }
            return (mod as any).InitiateVEConversation(veId);
        };

        const run = (async () => {
            try {
                const result = await createSessionWithTimeout<{ session_id: string; ve_id: string; ve_name: string }>(
                    startSession(),
                    SESSION_TIMEOUT_MS
                );
                const sessionId = String(result?.session_id || "").trim();
                let localRegistrationError: VEConversationError | null = null;
                if (sessionInitGenerationRef.current !== initGeneration) return false;
                if (shouldRegisterLocalExecutor && sessionId) {
                    try {
                        if (registerLocalExecutorInGroup) {
                            await registerLocalExecutorInGroup(sessionId);
                        } else {
                            const mod = await getWailsAppModule();
                            if (typeof (mod as any).RegisterLocalExecutorInGroup === "function") {
                                await (mod as any).RegisterLocalExecutorInGroup(sessionId);
                            }
                        }
                    } catch (err: any) {
                        localRegistrationError = {
                            type: "send_failed",
                            message: err?.message || "Local AI registration failed",
                        } as VEConversationError;
                    }
                }
                if (sessionInitGenerationRef.current !== initGeneration) return false;
                if (sessionId) {
                    sessionIdRef.current = sessionId;
                    clearAuthPendingTimer();
                    // A newly initiated conversation starts with a local intro,
                    // even when the backend returns a reused sticky session ID.
                    if ((participants?.length || 0) === 0) {
                        skipHistoryLoadSessionIdsRef.current.add(sessionId);
                    }
                }
                let localIntroAfterClear: VEMessage | null = null;
                if (showLocalIntroAfterClearRef.current) {
                    showLocalIntroAfterClearRef.current = false;
                    if ((participants?.length || 0) === 0 && sessionId) {
                        skipHistoryLoadSessionIdsRef.current.add(sessionId);
                        localIntroAfterClear = buildLocalEmployeeIntroMessage(veId, veName, veSkillDescription, lang ?? "");
                    }
                }
                if (mountedRef.current) {
                    setState((prev) => ({
                        ...prev,
                        sessionId,
                        messages: localIntroAfterClear && prev.messages.length === 0 ? [localIntroAfterClear] : prev.messages,
                        error: localRegistrationError,
                        connectionState: "connected",
                        reconnectAttempt: 0,
                    }));
                }
                return true;
            } catch (err: any) {
                if (sessionInitGenerationRef.current !== initGeneration) return false;
                if (mountedRef.current) {
                    const errorType = classifySessionInitError(err);
                    logVEFrontendDiagnostic({
                        event: "session-init-error",
                        error_type: errorType,
                        error: extractErrorMessage(err) || "Connection failed",
                    });
                    if (errorType === "auth_pending") scheduleAuthPendingTimeout(err);
                    else clearAuthPendingTimer();
                    setState((prev) => ({
                        ...prev,
                        error: {
                            type: errorType,
                            message: err?.message || "Connection failed",
                        } as VEConversationError,
                    }));
                }
                return false;
            }
        })();
        sessionInitInFlightRef.current = run;
        try {
            return await run;
        } finally {
            if (sessionInitInFlightRef.current === run) sessionInitInFlightRef.current = null;
        }
    }, [clearAuthPendingTimer, initiateConversation, initiateGroupConversation, lang, participants, registerLocalExecutorInGroup, scheduleAuthPendingTimeout, veId, veName, veSkillDescription]);

    useEffect(() => {
        const nextSessionId = existingSessionId || null;
        if (!nextSessionId || sessionIdRef.current === nextSessionId) return;
        if (sessionIdRef.current) return;
        sessionIdRef.current = nextSessionId;
        setState((prev) => prev.sessionId ? prev : {
            ...prev,
            sessionId: nextSessionId,
            error: null,
            connectionState: "connected",
        });
    }, [existingSessionId]);

    // Initialize session on mount (skip if resuming an existing sticky session or VE is offline)
    useEffect(() => {
        mountedRef.current = true;
        if (!existingSessionId && initialOnlineStatus !== "offline") {
            initSession();
        }
        return () => {
            mountedRef.current = false;
            if (reconnectTimerRef.current) {
                clearTimeout(reconnectTimerRef.current);
            }
            if (focusTimerRef.current) {
                clearTimeout(focusTimerRef.current);
            }
            if (responseWatchdogRef.current) {
                clearTimeout(responseWatchdogRef.current);
            }
            if (silenceTimerRef.current) {
                clearTimeout(silenceTimerRef.current);
            }
            clearAuthPendingTimer();
        };
    // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    // When VE comes online and we don't have a session yet, initiate one automatically.
    // Skip the initial render; mount effect handles the online-at-mount case.
    const didMountForAutoConnect = useRef(false);
    useEffect(() => {
        if (!didMountForAutoConnect.current) {
            didMountForAutoConnect.current = true;
            return;
        }
        if (veOnline && !sessionIdRef.current) {
            initSession();
        }
    }, [veOnline, initSession]);

    useEffect(() => {
        const handleAuthResult = (data: any) => {
            const payload = data?.payload && typeof data.payload === "object" ? data.payload : data;
            const normalizedVEIds = authResultCandidateIds(veId);
            const targetIds = [payload?.target_ve_id, payload?.ve_id, payload?.target_machine_id]
                .flatMap((value) => authResultCandidateIds(value));
            if (!targetIds.some((id) => normalizedVEIds.some((veID) => participantIdentityMatches(id, veID)))) return;
            const decision = String(payload?.decision || "").trim();
            const status = String(payload?.status || "").trim();
            if (status === "allowed" || decision === "allow_once" || decision === "allow_long" || decision === "allow") {
                clearAuthPendingTimer();
                const hasSession = !!sessionIdRef.current;
                setState((prev) => ({ ...prev, error: null, connectionState: hasSession || prev.sessionId ? "connected" : "reconnecting" }));
                if (!hasSession) void initSession();
                return;
            }
            clearAuthPendingTimer();
            const expired = status === "expired" || decision === "timeout";
            const blocked = status === "blocked" || decision === "block";
            sessionInitGenerationRef.current += 1;
            sessionInitInFlightRef.current = null;
            setState((prev) => ({
                ...prev,
                connectionState: "disconnected",
                error: {
                    type: expired ? "auth_timeout" : "access_denied",
                    message: expired ? "expired" : (blocked ? "blocked" : "denied"),
                } as VEConversationError,
            }));
        };
        const unsub = EventsOn("ve:auth_result", handleAuthResult);
        return () => {
            if (typeof unsub === "function") unsub();
            else EventsOff("ve:auth_result");
        };
    }, [clearAuthPendingTimer, initSession, veId]);

    const clearConversation = useCallback(async () => {
        if (readOnly) return;
        const oldSessionId = sessionIdRef.current;
        sessionInitGenerationRef.current += 1;
        sessionInitInFlightRef.current = null;
            queuedMessagesRef.current = [];
            setVisibleQueue([]);
        if (reconnectTimerRef.current) {
            clearTimeout(reconnectTimerRef.current);
            reconnectTimerRef.current = null;
        }
        if (responseWatchdogRef.current) {
            clearTimeout(responseWatchdogRef.current);
            responseWatchdogRef.current = null;
        }
        awaitingReplyRef.current = false;
        hideAwaitingReply();
        queueDrainRunningRef.current = false;
        setPendingAttachments([]);
        setInputText("");
        resetHistoryBrowsing();
        setPromptHistoryState({ veId, history: [] });
        closeMentionPopover();
        loadedHistorySessionRef.current = "";
        setHistoryLoadSettledSessionId("");
        setHistoryLoadSucceededSessionId("");
        setHistoryLoadFailedSessionId("");
        showLocalIntroAfterClearRef.current = true;
        sessionIdRef.current = null;
        streamChunkCoalescerRef.current?.flush("ve");
        reasoningCoalescerRef.current?.flush("ve");
        setState((prev) => ({
            ...prev,
            sessionId: null,
            messages: [],
            streaming: false,
            streamContent: "",
            ...clearedLiveReasoning(),
            streamFromId: "",
            streamFromName: "",
            streamAttachments: [],
            unfinishedAnswerIds: [],
            activityPhase: "",
            activityName: "",
            error: null,
            connectionState: "connected",
            reconnectAttempt: 0,
        }));
        onConversationCleared?.();
        if (oldSessionId) {
            try {
                if (closeSession) {
                    await closeSession(oldSessionId);
                } else {
                    const mod = await getWailsAppModule();
                    if (typeof (mod as any).CloseVESession === "function") {
                        await (mod as any).CloseVESession(oldSessionId);
                    }
                }
            } catch {
                // Clearing the local UI should not be blocked by a stale Hub session.
            }
        }
        if (veOnline) void initSession();
    }, [closeMentionPopover, closeSession, hideAwaitingReply, initSession, onConversationCleared, readOnly, resetHistoryBrowsing, veOnline]);

    const lastClearSignalRef = useRef(clearSignal);
    useEffect(() => {
        if (clearSignal === lastClearSignalRef.current) return;
        lastClearSignalRef.current = clearSignal;
        void clearConversation();
    }, [clearConversation, clearSignal]);


    // --- Reconnection Logic ---

    const attemptReconnect = useCallback(() => {
        if (reconnectTimerRef.current) return;
        const currentAttempt = reconnectAttemptRef.current;

        if (currentAttempt >= MAX_RECONNECT_RETRIES) {
            setState((prev) => ({
                ...prev,
                connectionState: "disconnected",
                error: {
                    type: "hub_disconnected",
                    message: tailText(lang ?? "", "Reconnection failed after max retries", "\u91cd\u8fde\u5931\u8d25\uff0c\u5df2\u8fbe\u6700\u5927\u91cd\u8bd5\u6b21\u6570"),
                },
            }));
            return;
        }

        const nextAttempt = currentAttempt + 1;
        reconnectAttemptRef.current = nextAttempt;

        setState((prev) => ({
            ...prev,
            connectionState: "reconnecting",
            reconnectAttempt: nextAttempt,
        }));

        const delay = RECONNECT_DELAYS[Math.min(currentAttempt, RECONNECT_DELAYS.length - 1)];
        reconnectTimerRef.current = setTimeout(async () => {
            reconnectTimerRef.current = null;
            const connected = await initSession();
            if (!connected && mountedRef.current) {
                attemptReconnect();
            }
        }, delay);
    // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [initSession, lang]);

    // --- Streaming Event Listeners ---

    useEffect(() => {
        const handleStreamChunk = (data: any) => {
            const sessionId = data?.session_id || data?.sessionId;
            // Some older Hub payloads send an empty `content` plus the actual
            // delta in `chunk`; retain that compatibility while sanitizing.
            const content = visibleVEStreamContent(firstVEStreamText(data?.content, data?.chunk));
            if (sessionId && sessionId !== sessionIdRef.current) return;
            if (!mountedRef.current) return;
            const attachments = normalizeVEMessageAttachments(data?.attachments);
            hideAwaitingReply();
            refreshSilenceTimer();
            const senderId = String(data?.from_id || data?.fromId || data?.sender_id || data?.senderId || "");
            const senderName = String(data?.from_name || data?.fromName || data?.sender_name || data?.senderName || "");
            // First chunk of a burst paints immediately (no added first-token
            // latency); later chunks in the same burst are folded into one
            // state update per 33ms flush so a fast SSE burst does not
            // re-render per chunk. End/disconnect/clear flush the tail first,
            // so the transcript stays byte-identical to per-chunk writes.
            const entry: VEStreamChunkEntry = { content, senderId, senderName, attachments };
            if (streamChunkCoalescerRef.current?.push("ve", entry)) {
                publishStreamChunks([entry]);
            }
        };

        const handleStreamEnd = (data: any) => {
            const sessionId = data?.session_id || data?.sessionId;
            if (sessionId && sessionId !== sessionIdRef.current) return;
            if (!mountedRef.current) return;
            streamChunkCoalescerRef.current?.flush("ve");
            reasoningCoalescerRef.current?.flush("ve");
            // Each employee finishes on their own stream_end. An ending from
            // someone who does not own the open buffer must not close it.
            const endFrom = veEventSpeakerId(data);
            const openSpeaker = openVEStreamSpeaker(stateRef.current);
            if (endFrom && openSpeaker && !participantIdentityMatches(endFrom, openSpeaker)) {
                const terminalContent = visibleVEStreamContent(firstVEStreamText(data?.content, data?.chunk));
                const endAttachments = normalizeVEMessageAttachments(data?.attachments);
                const endName = String(data?.from_name || data?.fromName || data?.sender_name || data?.senderName || "");
                const releaseTool = !!toolOwnerRef.current && veSpeakerEndsTool(toolOwnerRef.current, endFrom);
                if (releaseTool) {
                    toolInProgressRef.current = false;
                    toolOwnerRef.current = "";
                }
                setState((prev) => {
                    const next = applyForeignVEStreamEnd(prev, endFrom, endName, terminalContent, endAttachments);
                    const unfinishedAnswerIds = forgetUnfinishedAnswer(next.unfinishedAnswerIds, endFrom);
                    const clearActivity = releaseTool && !!(next.activityPhase || next.activityName);
                    return {
                        ...next,
                        unfinishedAnswerIds,
                        activityPhase: clearActivity ? "" : next.activityPhase,
                        activityName: clearActivity ? "" : next.activityName,
                    };
                });
                refreshSilenceTimer();
                return;
            }
            // One other employee still thinking: this speaker's stream_end is
            // not the end of the user turn. Releasing the gate here would
            // drain the queue and freeze that thought before they answer.
            // A late end after the gate already fired must not re-lock it.
            const heldNow = stateRef.current.heldReasoning.filter((item) => item.text.trim());
            const endedId = endFrom || openSpeaker;
            const unfinishedAfter = speakersStillAnswering(stateRef.current.unfinishedAnswerIds, stateRef.current.messages, endedId);
            // Another employee already has answer text in this turn. Their
            // stream_end has not arrived, so the user turn stays open.
            const stayForAnswer = awaitingReplyRef.current && unfinishedAfter.length > 0;
            const keepWaiting = awaitingReplyRef.current && !stayForAnswer && heldNow.length === 1;
            const releaseTool = veSpeakerEndsTool(toolOwnerRef.current, openSpeaker || endFrom);
            if (!keepWaiting && !stayForAnswer) hideAwaitingReply();
            setState((prev) => {
                // stream_end carries the settled ending. Fold it onto the opening
                // already on screen. A delivery failure stays a separate notice.
                // Flush the reasoning coalescer first so the tail is on prev.
                // One parked thought stays live for that speaker. Any other
                // parked thoughts become their own 思考过程 messages.
                const terminalContent = visibleVEStreamContent(firstVEStreamText(data?.content, data?.chunk));
                const endAttachments = normalizeVEMessageAttachments(data?.attachments);
                const attachments = endAttachments.length ? mergeVEMessageAttachments(prev.streamAttachments, endAttachments) : prev.streamAttachments;
                const reasoning = prev.streamReasoning.trim();
                const held = prev.heldReasoning.filter((item) => item.text.trim());
                const endedSpeaker = endFrom || openVEStreamSpeaker(prev) || prev.streamFromId;
                const speakerFromId = prev.streamFromId || prev.streamReasoningFromId || endedSpeaker;
                const committed = commitSpeakerAnswer(
                    prev.messages,
                    endedSpeaker || speakerFromId,
                    prev.streamContent,
                    terminalContent,
                    attachments,
                    reasoning,
                    prev.streamFromName,
                );
                const unfinished = speakersStillAnswering(prev.unfinishedAnswerIds, committed.messages, endedSpeaker);
                if (awaitingReplyRef.current && unfinished.length > 0) {
                    const parked: VEConversationState = {
                        ...prev,
                        messages: committed.messages,
                        unfinishedAnswerIds: unfinished,
                        streaming: false,
                        streamContent: "",
                        streamReasoning: "",
                        streamReasoningFromId: "",
                        streamFromId: "",
                        streamFromName: "",
                        streamAttachments: [],
                        activityPhase: releaseTool ? "" : prev.activityPhase,
                        activityName: releaseTool ? "" : prev.activityName,
                    };
                    return liftCurrentTurnAnswer(parked, unfinished[unfinished.length - 1]);
                }
                const surfaceLive = keepWaiting && held.length === 1;
                const extra: VEMessage[] = surfaceLive ? [] : held.flatMap((item) => {
                    const text = item.text.trim();
                    return text ? [reasoningOnlyMessage(item.fromId, text)] : [];
                });
                const settled = {
                    ...prev,
                    messages: extra.length ? [...committed.messages, ...extra] : committed.messages,
                    streaming: false,
                    streamContent: "",
                    streamReasoning: surfaceLive ? held[0].text : "",
                    streamReasoningFromId: surfaceLive ? held[0].fromId : "",
                    heldReasoning: [],
                    streamFromId: "",
                    streamFromName: "",
                    streamAttachments: [],
                    unfinishedAnswerIds: [],
                    activityPhase: keepWaiting && !releaseTool ? prev.activityPhase : "",
                    activityName: keepWaiting && !releaseTool ? prev.activityName : "",
                };
                return settled;
            });
            if (keepWaiting || stayForAnswer) {
                // A tool owned by the employee who just finished no longer blocks
                // the silence window. A tool owned by someone still in this turn stays.
                if (releaseTool) {
                    toolInProgressRef.current = false;
                    toolOwnerRef.current = "";
                }
                if (keepWaiting) setAwaitingReplyVisible(true);
                refreshSilenceTimer();
            } else {
                releaseResponseGate();
            }
        };

        const handleDisconnect = (data: any) => {
            const sessionId = data?.session_id || data?.sessionId;
            if (sessionId && sessionId !== sessionIdRef.current) return;
            if (!mountedRef.current) return;
            if (reconnectTimerRef.current) return;
            hideAwaitingReply();
            releaseResponseGate();
            streamChunkCoalescerRef.current?.flush("ve");
            reasoningCoalescerRef.current?.flush("ve");
            setState((prev) => ({
                ...prev,
                streaming: false,
                streamContent: "",
                ...clearedLiveReasoning(),
                streamFromId: "",
                streamFromName: "",
                streamAttachments: [],
                unfinishedAnswerIds: [],
                activityPhase: "",
                activityName: "",
                connectionState: "disconnected",
            }));
            attemptReconnect();
        };

        const handleReasoning = (data: any) => {
            const sessionId = data?.session_id || data?.sessionId;
            if (sessionId && sessionId !== sessionIdRef.current) return;
            if (!mountedRef.current) return;
            const text = sanitizeVisibleChatText(data?.text);
            if (!text.trim()) return;
            // Refresh on the event, including a delta that only joins the
            // 33ms burst, so a fast thought cannot trip the silence gate.
            refreshSilenceTimer();
            const fromId = String(data?.from_id || data?.fromId || "");
            const entry: VEReasoningEntry = { text, fromId };
            if (reasoningCoalescerRef.current?.push("ve", entry)) {
                publishReasoning([entry]);
            }
        };

        const handleActivity = (data: any) => {
            const sessionId = data?.session_id || data?.sessionId;
            if (sessionId && sessionId !== sessionIdRef.current) return;
            if (!mountedRef.current) return;
            const phase = String(data?.phase || "").trim();
            if (!["routing", "accepted", "tool_start", "tool_done"].includes(phase)) return;
            if (!awaitingReplyRef.current) return;
            if (phase === "tool_start" || phase === "tool_done") {
                if (!activityArmedRef.current) return;
            } else {
                activityArmedRef.current = true;
            }
            // A later "accepted" from someone else must not hide the tool that
            // is still keeping the silence window disarmed.
            if ((phase === "routing" || phase === "accepted") && toolInProgressRef.current) {
                refreshSilenceTimer();
                return;
            }
            const name = veActivityToolName(data?.name);
            const speaker = veEventSpeakerId(data);
            if (phase === "tool_start") {
                toolInProgressRef.current = true;
                toolOwnerRef.current = speaker;
            } else if (phase === "tool_done") {
                if (!veToolDoneEndsHold(toolOwnerRef.current, speaker)) return;
                toolInProgressRef.current = false;
                toolOwnerRef.current = "";
            }
            refreshSilenceTimer();
            setState((prev) => {
                if (!prev.streaming && !awaitingReplyRef.current) return prev;
                return {
                    ...prev,
                    activityPhase: phase,
                    activityName: name,
                    error: prev.error?.type === "response_timeout" ? null : prev.error,
                };
            });
        };

        const unsub1 = EventsOn("ve:stream_chunk", handleStreamChunk);
        const unsubReasoning = EventsOn("ve:reasoning", handleReasoning);
        const unsubActivity = EventsOn("ve:activity", handleActivity);
        const unsub2 = EventsOn("ve:stream_end", handleStreamEnd);
        const unsub3 = EventsOn("ve:disconnected", handleDisconnect);
        const unsub4 = EventsOn("ve:session_renewed", (data: any) => {
            const oldId = data?.old_session_id || data?.oldSessionId;
            const newId = data?.new_session_id || data?.newSessionId;
            if (!oldId || !newId || !mountedRef.current) return;
            // Only update if this component is bound to the old session.
            if (sessionIdRef.current !== oldId) return;
            sessionIdRef.current = newId;
            // setState triggers the [onSessionIdChange, state.sessionId] useEffect
            // which persists the new ID via saveTabState — no direct call needed.
            setState((prev) => ({ ...prev, sessionId: newId }));
        });

        return () => {
            streamChunkCoalescerRef.current?.dispose();
            reasoningCoalescerRef.current?.dispose();
            if (typeof unsub1 === "function") unsub1();
            else EventsOff("ve:stream_chunk");
            if (typeof unsubReasoning === "function") unsubReasoning();
            else EventsOff("ve:reasoning");
            if (typeof unsubActivity === "function") unsubActivity();
            else EventsOff("ve:activity");
            if (typeof unsub2 === "function") unsub2();
            else EventsOff("ve:stream_end");
            if (typeof unsub3 === "function") unsub3();
            else EventsOff("ve:disconnected");
            if (typeof unsub4 === "function") unsub4();
            else EventsOff("ve:session_renewed");
        };
    }, [attemptReconnect, hideAwaitingReply, publishReasoning, publishStreamChunks, refreshSilenceTimer, releaseResponseGate]);

    // --- Message Sending ---

    const doSendMessage = useCallback(
        async (content: string, filePaths?: string[], messageId?: string): Promise<boolean> => {
            const sid = sessionIdRef.current;
            if (!sid) return false;

            try {
                const targetParticipantIds = outgoingTargetParticipantIds(content, participants);
                if (filePaths && filePaths.length > 0 && participants?.length && sendGroupMessageWithAttachments) {
                    await sendGroupMessageWithAttachments(sid, content, targetParticipantIds, filePaths);
                } else if (filePaths && filePaths.length > 0 && sendMessageWithAttachments) {
                    await sendMessageWithAttachments(sid, content, filePaths);
                } else if (sendGroupMessage && participants?.length) {
                    await sendGroupMessage(sid, content, targetParticipantIds);
                } else if (sendMessage) {
                    await sendMessage(sid, content);
                } else {
                    const mod = await getWailsAppModule();
                    if (filePaths && filePaths.length > 0) {
                        if (participants?.length && typeof (mod as any).SendVEGroupMessageWithAttachments === "function") {
                            await (mod as any).SendVEGroupMessageWithAttachments(sid, content, targetParticipantIds, filePaths);
                        } else {
                            await (mod as any).SendVEMessageWithAttachments(sid, content, filePaths);
                        }
                    } else if (participants?.length && typeof (mod as any).SendVEGroupMessage === "function") {
                        await (mod as any).SendVEGroupMessage(sid, content, targetParticipantIds);
                    } else {
                        await (mod as any).SendVEMessage(sid, content);
                    }
                }
                return true;
            } catch (err: any) {
                if (mountedRef.current) {
                    const errorMessage = extractErrorMessage(err) || "Send failed";
                    const errorType = classifySendError(err);
                    logVEFrontendDiagnostic({
                        event: "send-error",
                        error_type: errorType,
                        error: errorMessage,
                    });
                    const recoverable = isRecoverableVESendError(err, errorType);
                    setState((prev) => {
                        const msgs = [...prev.messages];
                        const failedIdx = messageId
                            ? msgs.findIndex((m) => m.id === messageId)
                            : msgs.findLastIndex((m) => m.role === "user");
                        const failedMessage = failedIdx >= 0 ? msgs[failedIdx] : null;
                        if (recoverable && failedMessage) {
                            const queued: QueuedVEMessage = {
                                id: failedMessage.id,
                                content,
                                message: { ...failedMessage, sendFailed: false },
                                filePaths,
                                attachments: queuedAttachmentsFromFailedMessage(failedMessage, filePaths),
                            };
                            if (!queuedMessagesRef.current.some((item) => item.id === queued.id)) {
                                queuedMessagesRef.current.unshift(queued);
                                setVisibleQueue((prevQueue) => prevQueue.some((item) => item.id === queued.id) ? prevQueue : [queued, ...prevQueue]);
                            }
                            msgs.splice(failedIdx, 1);
                        } else if (failedIdx >= 0) {
                            msgs[failedIdx] = { ...msgs[failedIdx], sendFailed: true };
                        }
                        return {
                            ...prev,
                            messages: msgs,
                            connectionState: recoverable ? "disconnected" : prev.connectionState,
                            error: {
                                type: errorType,
                                message: errorMessage,
                            },
                        };
                    });
                    if (recoverable) attemptReconnect();
                }
                return false;
            }
        },
        [attemptReconnect, participants, sendGroupMessage, sendGroupMessageWithAttachments, sendMessage, sendMessageWithAttachments, veId]
    );

    const drainQueuedMessages = useCallback(async () => {
        if (queueDrainRunningRef.current || awaitingReplyRef.current || !sessionIdRef.current || queuedMessagesRef.current.length === 0) return;
        const msg = queuedMessagesRef.current.shift();
        if (!msg) return;
        setVisibleQueue((prev) => prev.filter((item) => item.id !== msg.id));
        queueDrainRunningRef.current = true;
        awaitingReplyRef.current = true;
        showAwaitingReply();
        setState((prev) => {
            const settled = settleParkedReasoning(prev);
            return {
                ...prev,
                ...clearedLiveReasoning(),
                messages: settled.some((item) => item.id === msg.message.id)
                    ? settled
                    : [...settled, msg.message],
                error: null,
            };
        });
        const sent = await doSendMessage(msg.content, msg.filePaths, msg.id);
        queueDrainRunningRef.current = false;
        if (sent) recordSubmittedPrompt(msg.content);
        if (sent && awaitingReplyRef.current) {
            armResponseWatchdog();
        } else {
            releaseResponseGate();
        }
    }, [armResponseWatchdog, doSendMessage, recordSubmittedPrompt, releaseResponseGate, showAwaitingReply]);

    useEffect(() => {
        if (readOnly || state.connectionState !== "connected" || !state.sessionId || state.streaming) return;
        void drainQueuedMessages();
    }, [drainQueuedMessages, queueDrainSignal, readOnly, state.connectionState, state.sessionId, state.streaming]);

    const handleSend = useCallback(async () => {
        const content = inputText.trim();
        if (readOnly) return;
        if (isExplicitVEHistoryResetCommand(content)) {
            void clearConversation();
            return;
        }
        if (!content && pendingAttachments.length === 0) return;
        if (sendingRef.current) return;
        sendingRef.current = true;

        const filePaths = pendingAttachments.length > 0
            ? pendingAttachments.map((f) => f.filePath || "").filter(Boolean)
            : undefined;

        const userMsg: VEMessage = {
            id: generateMsgId(),
            role: "user",
            content,
            timestamp: Date.now(),
            fromId: "user",
            fromName: localSpeakerName,
            attachments: pendingAttachments.map((f) => ({
                type: classifyAttachmentType(f.fileName),
                filename: f.fileName,
                localPath: f.filePath,
            })),
        };

        // If disconnected, still creating the session, or waiting for the prior
        // assistant turn to finish streaming, keep the draft in the visible
        // pre-input queue. It enters the transcript only when it is really sent.
        if (state.connectionState !== "connected" || !state.sessionId || state.streaming || awaitingReplyRef.current) {
            const queued = { id: userMsg.id, content, message: userMsg, filePaths, attachments: pendingAttachments };
            queuedMessagesRef.current.push(queued);
            setVisibleQueue((prev) => [...prev, queued]);
            setInputText("");
            setPendingAttachments([]);
            window.setTimeout(() => { sendingRef.current = false; }, 0);
            return;
        }

        setSending(true);

        setState((prev) => ({
            ...prev,
            ...clearedLiveReasoning(),
            messages: [...settleParkedReasoning(prev), userMsg],
            error: null,
        }));
        setInputText("");

        setPendingAttachments([]);

        try {
            awaitingReplyRef.current = true;
            showAwaitingReply();
            const sent = await doSendMessage(content, filePaths, userMsg.id);
            if (sent) recordSubmittedPrompt(content);
            if (sent && awaitingReplyRef.current) {
                armResponseWatchdog();
            } else {
                releaseResponseGate();
            }
        } finally {
            sendingRef.current = false;
            if (mountedRef.current) setSending(false);
        }
    }, [armResponseWatchdog, clearConversation, doSendMessage, inputText, localSpeakerName, pendingAttachments, readOnly, recordSubmittedPrompt, releaseResponseGate, showAwaitingReply, state.connectionState, state.sessionId, state.streaming]);

    // --- Attachment Handling ---

    const handleAttachmentSelect = useCallback(async () => {
        if (readOnly) return;
        try {
            const mod = await getWailsAppModule();
            const selected = await (mod as any).SelectAIAssistantFiles?.();
            if (Array.isArray(selected) && selected.length > 0) {
                setPendingAttachments((prev) => [
                    ...prev,
                    ...selected.map((filePath: string) => attachmentInfoFromPath(filePath)),
                ]);
                return;
            }
        } catch {
            // Fall through to browser file input for unit tests and non-Wails previews.
        }

        const input = document.createElement("input");
        input.type = "file";
        input.multiple = true;
        input.accept = ".txt,.md,.csv,.json,.xml,.yaml,.yml,.log,.go,.py,.js,.ts,.html,.css,.png,.jpg,.jpeg,.gif,.webp,.bmp,.pdf,.doc,.docx,.xls,.xlsx,.ppt,.pptx";
        input.onchange = () => {
            if (input.files) {
                setPendingAttachments((prev) => [
                    ...prev,
                    ...Array.from(input.files!).map((file) => ({
                        fileName: file.name,
                        filePath: (file as any).path || file.name,
                        extension: `.${(file.name.split(".").pop() || "").toLowerCase()}`,
                        isImage: classifyAttachmentType(file.name) === "image",
                    })),
                ]);
            }
        };
        input.click();
    }, [readOnly]);

    const visibleInputQueue = useMemo(() => visibleQueue.map((item) => ({
        id: item.id,
        text: item.content,
        attachments: item.attachments || [],
        createdAt: item.message.timestamp,
        autoDrain: true,
    })), [visibleQueue]);

    const updateQueuedMessage = useCallback((id: string, updater: (item: QueuedVEMessage) => QueuedVEMessage) => {
        queuedMessagesRef.current = queuedMessagesRef.current.map((item) => item.id === id ? updater(item) : item);
        setVisibleQueue((prev) => prev.map((item) => item.id === id ? updater(item) : item));
    }, []);

    const handleQueuedEdit = useCallback((id: string) => {
        setQueuedEditingEntryId(id);
    }, []);

    const handleQueuedCancelEdit = useCallback(() => {
        setQueuedEditingEntryId(null);
    }, []);

    const handleQueuedSaveEdit = useCallback((id: string, text: string, attachments: AttachmentInfo[]) => {
        const filePaths = attachments.map((att) => att.filePath || "").filter(Boolean);
        updateQueuedMessage(id, (item) => ({
            ...item,
            content: text,
            filePaths: filePaths.length ? filePaths : undefined,
            attachments,
            message: {
                ...item.message,
                content: text,
                attachments: attachments.map((att) => ({
                    type: classifyAttachmentType(att.fileName),
                    filename: att.fileName,
                    localPath: att.filePath,
                })),
            },
        }));
        setQueuedEditingEntryId(null);
    }, [updateQueuedMessage]);

    const handleQueuedDelete = useCallback((id: string) => {
        queuedMessagesRef.current = queuedMessagesRef.current.filter((item) => item.id !== id);
        setVisibleQueue((prev) => prev.filter((item) => item.id !== id));
        setQueuedEditingEntryId((current) => current === id ? null : current);
    }, []);

    const handleQueuedReorder = useCallback((fromIndex: number, toIndex: number) => {
        const reorder = (items: QueuedVEMessage[]) => {
            const next = [...items];
            if (fromIndex < 0 || fromIndex >= next.length || toIndex < 0 || toIndex > next.length) return next;
            const [moved] = next.splice(fromIndex, 1);
            next.splice(Math.min(toIndex, next.length), 0, moved);
            return next;
        };
        queuedMessagesRef.current = reorder(queuedMessagesRef.current);
        setVisibleQueue(reorder);
    }, []);

    const handleQueuedFire = useCallback((id: string) => {
        const promote = (items: QueuedVEMessage[]) => {
            const index = items.findIndex((item) => item.id === id);
            if (index <= 0) return items;
            const next = [...items];
            const [selected] = next.splice(index, 1);
            return [selected, ...next];
        };
        queuedMessagesRef.current = promote(queuedMessagesRef.current);
        setVisibleQueue(promote);
        setQueueDrainSignal((value) => value + 1);
    }, []);

    // --- Render ---

    // The live panel stays "正在思考" until the thought moves onto a message.
    // While the answer is streaming it sits under the speaker name, matching
    // the settled message, so stream_end does not jump the name.
    const liveReasoning = state.streamReasoning.trim() ? (
        <div className="vecv-live-reasoning" data-testid="ve-live-reasoning" style={{ maxWidth: "84%", width: "100%" }}>
            <AssistantReasoningPanel
                live
                label={veReasoningPanelLabel(lang, true)}
                theme={theme}
            >
                <AssistantReasoningText
                    id={`ve-live:${state.sessionId || ""}:${state.streamReasoningFromId || ""}`}
                    text={state.streamReasoning}
                    theme={theme}
                    live
                />
            </AssistantReasoningPanel>
        </div>
    ) : null;

    return (
        <div
            ref={veContainerRef}
            className="mc-ve-conversation"
            data-testid="ve-conversation-view"
            data-file-drop-target={veCanAcceptFileDrop ? "ve-conversation" : undefined}
            onDragOver={handleDragOver}
            onDrop={handleDrop}
            style={{
                display: "flex",
                flexDirection: "column",
                flex: "1 1 auto",
                minHeight: 0,
                height: "100%",
                background: theme.bg,
            }}
        >
            {/* Error / connection banner */}
            {(state.error || state.connectionState === "reconnecting") && (
                <div
                    data-testid="ve-error-banner"
                    style={{
                        padding: "8px 12px",
                        background: theme.errorBg || "#fbf1f0",
                        color: theme.errorText || "#c43d34",
                        borderBottom: `1px solid ${theme.errorBorder || "rgba(196, 61, 52, 0.24)"}`,
                        fontSize: 12,
                        display: "flex",
                        alignItems: "center",
                        gap: 6,
                    }}
                >
                    <span>!</span>
                    <span>{state.error ? formatError(state.error, lang ?? "") : (tailText(lang ?? "", "Connection lost, reconnecting", "\u8fde\u63a5\u5df2\u65ad\u5f00\uff0c\u6b63\u5728\u91cd\u8fde"))}</span>
                    {state.connectionState === "reconnecting" && (
                        <span className="vecv-reconnect-status">
                            {tailText(lang ?? "", `Reconnecting (${state.reconnectAttempt}/${MAX_RECONNECT_RETRIES})...`, `\u91cd\u8fde\u4e2d (${state.reconnectAttempt}/${MAX_RECONNECT_RETRIES})...`)}
                        </span>
                    )}
                </div>
            )}

            {/* Message List */}
            <div
                ref={messageListRef}
                className="vecv-message-list"
                data-testid="ve-message-list"
                onScroll={handleConversationScroll}
                onWheel={noteConversationWheel}
                onPointerDown={noteConversationPointerDown}
            >
                <div
                    ref={messageRenderWindow.spacerRef}
                    data-testid="ve-transcript-window-spacer"
                    aria-hidden="true"
                    style={{ height: messageRenderWindow.spacerPx, flexShrink: 0, pointerEvents: "none" }}
                />
                <div className="vecv-message-body">
                    {state.messages.slice(messageRenderWindow.windowStart).map((msg) => (
                        <MessageBubble
                            key={msg.id}
                            message={msg}
                            sessionId={state.sessionId || ""}
                            theme={theme}
                            isZh={isZh}
                            lang={lang}
                            assistantName={readableSpeakerName(msg.fromName, msg.fromId, participants, assistantDisplayName)}
                            userName={readableSpeakerName(msg.fromName, msg.fromId, participants, localSpeakerName)}
                            assistantAvatarDataURL={
                                !participants?.length ||
                                !msg.fromId ||
                                participantIdentityMatches(msg.fromId, veId)
                                    ? assistantAvatar
                                    : undefined
                            }
                        />
                    ))}
                </div>

                {!state.streaming && liveReasoning}

                {/* Awaiting visible response — status chip, no speaker name → no name tail */}
                {awaitingReplyVisible && !state.streaming && (
                    <div className="mc-ve-thinking vecv-thinking" data-testid="ve-thinking-indicator">
                        <ChatBubbleFrame
                            side="left"
                            background={theme.fieldBg}
                            borderColor={theme.fieldBorder}
                            showTail={false}
                            style={{ display: "inline-flex", alignItems: "center", gap: 6, fontSize: 13, color: theme.textMuted || theme.text }}
                        >
                            <span data-testid="ve-activity-status">{state.activityPhase ? veLiveActivityLabel(state.activityPhase, state.activityName, lang ?? "") : (tailText(lang ?? "", "Thinking", "思考中"))}</span>
                            <span className="ve-cursor-blink">...</span>
                        </ChatBubbleFrame>
                    </div>
                )}

                {/* Streaming — name above bubble; the corner tail points back at the speaker label */}
                {state.streaming && (
                    <div
                        data-testid="ve-streaming-indicator"
                        className="mc-ve-message mc-ve-message--streaming vecv-streaming"
                    >
                        <div
                            style={{
                                maxWidth: "84%",
                                marginBottom: CHAT_SPEAKER_LABEL_GAP,
                                padding: "0 4px",
                                fontSize: 11,
                                fontWeight: 600,
                                color: participantColorById(participants, state.streamFromId, theme.responseBorderLeft),
                                whiteSpace: "normal",
                                display: "flex",
                                alignItems: "center",
                                gap: 5,
                            }}
                        >
                            {streamingFromPrimaryAssistant && assistantAvatar && (
                                <img
                                    className="vecv-avatar"
                                    data-testid="ve-streaming-avatar"
                                    src={assistantAvatar}
                                    alt=""
                                />
                            )}
                            <span>{readableSpeakerName(state.streamFromName, state.streamFromId, participants, assistantDisplayName)}</span>
                        </div>
                        {liveReasoning}
                        <ChatBubbleFrame
                            side="left"
                            tailPlacement="side"
                            background={theme.fieldBg}
                            borderColor={theme.fieldBorder}
                            data-testid="ve-streaming-content"
                            className="mc-ve-message-bubble mc-ve-message-bubble--assistant"
                            style={{
                                maxWidth: "84%",
                                fontSize: 13,
                                color: theme.text,
                                wordBreak: "break-word",
                                overflowWrap: "anywhere",
                                whiteSpace: "pre-wrap",
                                padding: "9px 12px",
                                borderRadius: "6px 16px 16px 16px",
                            }}
                        >
                            {state.streamContent && <MessageContentRenderer content={state.streamContent} theme={theme} isStreaming messageId="ve-live-stream" />}
                            {state.activityPhase === "tool_start" && (
                                <div data-testid="ve-activity-status" style={{ marginTop: state.streamContent ? 6 : 0, fontSize: 12, color: theme.textMuted || theme.text }}>
                                    {veLiveActivityLabel(state.activityPhase, state.activityName, lang ?? "")}
                                </div>
                            )}
                            {state.streamAttachments.length > 0 && (
                                <div style={{ marginTop: state.streamContent ? 6 : 0, display: "flex", flexWrap: "wrap", gap: 4 }}>
                                    {state.streamAttachments.map((att, idx) => (
                                        <AttachmentDisplay key={`${att.type}-${att.filename}-${att.fileUrl || att.localPath || idx}`} attachment={att} sessionId={state.sessionId || sessionIdRef.current || ""} theme={theme} prefetchRemoteImage={false} />
                                    ))}
                                </div>
                            )}
                            <span className="ve-cursor-blink vecv-cursor">{"|"}</span>
                        </ChatBubbleFrame>
                    </div>
                )}

                <div ref={messagesEndRef} />
            </div>

            <AssistantInputStack
                allowInputOverflow={mentionOpen}
                attachButtonTestId="ve-attach-button"
                browseFile={handleAttachmentSelect}
                canSend={canSend}
                cancelPending={sending}
                clearSelectedFile={() => setPendingAttachments([])}
                editingEntryId={queuedEditingEntryId}
                exitHistoryBrowsing={exitHistoryBrowsing}
                finishVoicePointer={() => {}}
                handleCancel={() => {}}
                handleCancelEdit={handleQueuedCancelEdit}
                handleClearInput={handleClearInput}
                handleDragOver={handleDragOver}
                handleDrop={handleDrop}
                fileDropDisabled={!veCanAcceptFileDrop}
                handleEditEntry={handleQueuedEdit}
                handleFireEntry={handleQueuedFire}
                handlePaste={handlePaste}
                handleSaveEdit={handleQueuedSaveEdit}
                handleSend={handleSend}
                handleTextareaClick={(e) => updateMentionState(inputText, e.currentTarget.selectionStart)}
                handleTextareaKeyDownBefore={(e) => mentionKeyDown(e)}
                handleTextareaKeyUp={(e) => {
                    if (["ArrowDown", "ArrowUp", "Enter", "Escape"].includes(e.key)) return;
                    updateMentionState(e.currentTarget.value, e.currentTarget.selectionStart);
                }}
                handleVoiceClick={() => {}}
                handleVoicePointerDown={() => {}}
                handleVoicePointerLeave={() => {}}
                inputAreaHeight={inputAreaHeight}
                inputBarTestId="ve-input-area"
                inputLocked={!inputReady}
                inputOverlay={mentionOpen ? (
                    <MentionPopover
                        filtered={mentionFiltered}
                        selectedIndex={mentionSelectedIndex}
                        onSelect={insertMentionParticipant}
                        onHover={setMentionSelectedIndex}
                        onClose={closeMentionPopover}
                        anchorRef={inputRef}
                        theme={theme}
                        lang={lang}
                    />
                ) : null}
                inputRef={inputRef}
                inputRowTestId="ve-input-row"
                inputValue={inputText}
                inline={false}
                flushBottom
                isBusy={sending}
                isSelectionCollapsedAtBoundary={isSelectionCollapsedAtBoundary}
                lang={lang || "zh"}
                pendingAttachments={pendingAttachments}
                pendingAttachmentsTestId="ve-attachment-preview-bar"
                placeholderText={readOnly
                    ? (tailText(lang ?? "", "Read-only session", "\u53ea\u8bfb\u4f1a\u8bdd\uff0c\u4e0d\u80fd\u7ee7\u7eed\u53d1\u8a00"))
                    : !veOnline
                    ? (tailText(lang ?? "", `${assistantDisplayName} is offline`, `${assistantDisplayName} \u5f53\u524d\u79bb\u7ebf\uff0c\u4e0a\u7ebf\u540e\u53ef\u7ee7\u7eed\u5bf9\u8bdd`))
                    : (awaitingReplyVisible || state.streaming)
                    ? (tailText(lang ?? "", "Keep typing. It sends when this reply finishes.", "可以继续输入，本轮结束后自动发送"))
                    : (tailText(lang ?? "", `Message ${assistantDisplayName}...`, `\u53d1\u9001\u6d88\u606f\u7ed9 ${assistantDisplayName}...`))}
                textareaAriaLabel={tailText(lang ?? "", `Message ${assistantDisplayName}`, `\u53d1\u9001\u6d88\u606f\u7ed9 ${assistantDisplayName}`)}
                ready={inputReady}
                queuePanelTestId="ve-queued-message-panel"
                recallHistory={recallHistory}
                rememberHistoryEdit={rememberHistoryEdit}
                removeEntry={handleQueuedDelete}
                resizeInput={resizeInput}
                reorderEntry={handleQueuedReorder}
                selectedFilePaths={[]}
                sendButtonStyle={{ minWidth: 54, width: 54, flexShrink: 0 }}
                sendButtonTestId="ve-send-button"
                setPendingAttachments={setPendingAttachments}
                showBusySpinner={sending}
                showMemoryUsage={false}
                showPermissionMode={false}
                showResizeHandle={true}
                showVoiceInput={false}
                startInputResize={startInputResize}
                textareaTestId="ve-input-textarea"
                theme={theme}
                themeMode={inputThemeMode}
                toolbarTestId="ve-input-toolbar"
                queue={visibleInputQueue}
                updateInputValue={(value) => {
                    setInputText(value);
                    updateMentionState(value, inputRef.current?.selectionStart ?? value.length);
                }}
                voiceInput={disabledVoiceInput}
            />
        </div>
    );
});

// --- Sub-components ---

function vePromptHistoryKey(veId: string): string {
    return `${VE_PROMPT_HISTORY_STORAGE_PREFIX}${veId || "default"}`;
}

function loadVEPromptHistory(veId: string): string[] {
    try {
        const raw = localStorage.getItem(vePromptHistoryKey(veId));
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        if (!Array.isArray(parsed)) return [];
        return parsed.filter((value: unknown): value is string => typeof value === "string").map(value => value.trim()).filter(Boolean).slice(-MAX_VE_PROMPT_HISTORY);
    } catch {
        return [];
    }
}

function appendVEPromptHistory(history: string[], prompt: string): string[] {
    const trimmed = prompt.trim();
    if (!trimmed) return history;
    if (history[history.length - 1] === trimmed) return history;
    return [...history, trimmed].slice(-MAX_VE_PROMPT_HISTORY);
}

function persistVEPromptHistory(veId: string, history: string[]) {
    try {
        const normalized = history.map(item => item.trim()).filter(Boolean).slice(-MAX_VE_PROMPT_HISTORY);
        const key = vePromptHistoryKey(veId);
        if (normalized.length === 0) localStorage.removeItem(key);
        else localStorage.setItem(key, JSON.stringify(normalized));
    } catch {}
}

function attachmentInfoFromPath(filePath: string): AttachmentInfo {
    const fileName = fileNameFromPath(filePath);
    const extension = `.${(fileName.split(".").pop() || "").toLowerCase()}`;
    return { filePath, fileName, extension, isImage: classifyAttachmentType(fileName) === "image" };
}

function queuedAttachmentsFromFailedMessage(message: VEMessage, filePaths?: string[]): AttachmentInfo[] {
    if (message.attachments?.length) {
        return message.attachments
            .map((att) => {
                const filePath = String(att.localPath || "").trim();
                const fileName = String(att.filename || fileNameFromPath(filePath) || "").trim();
                if (!filePath && !fileName) return null;
                const sourcePath = filePath || fileName;
                const extension = `.${(fileName.split(".").pop() || "").toLowerCase()}`;
                return { filePath: sourcePath, fileName: fileName || fileNameFromPath(sourcePath), extension, isImage: att.type === "image" || classifyAttachmentType(fileName || sourcePath) === "image" } satisfies AttachmentInfo;
            })
            .filter((att): att is AttachmentInfo => att !== null);
    }
    return (filePaths || []).map(attachmentInfoFromPath);
}

function normalizeAgentTimeoutSeconds(value: unknown): number {
    const seconds = Number(value || 0);
    if (!Number.isFinite(seconds) || seconds <= 0) return DEFAULT_AGENT_TIMEOUT_SEC;
    return Math.min(MAX_AGENT_TIMEOUT_SEC, Math.max(MIN_AGENT_TIMEOUT_SEC, Math.floor(seconds)));
}

function AttachmentTypeBadge({ label, theme }: { label: string; theme: Theme }) {
    return (
        <span
            aria-hidden="true"
            style={{
                display: "inline-flex",
                alignItems: "center",
                justifyContent: "center",
                width: 34,
                height: 34,
                flexShrink: 0,
                borderRadius: 5,
                background: theme.codeBlockBorder || theme.divider,
                color: theme.pathColor || theme.text,
                fontSize: label.length > 3 ? 8 : 10,
                fontWeight: 800,
                letterSpacing: 0,
                lineHeight: 1,
                textTransform: "uppercase",
            }}
        >
            {label}
        </span>
    );
}

interface MessageBubbleProps {
    message: VEMessage;
    sessionId: string;
    theme: Theme;
    isZh: boolean;
    lang?: string;
    assistantName: string;
    userName: string;
    assistantAvatarDataURL?: string;
}

function classifySessionInitError(err: unknown): VEConversationError["type"] {
    const message = extractErrorMessage(err) || String((err as any)?.message || err || "");
    const lower = message.toLowerCase();
    if (
        lower.includes("pending_confirmation") ||
        lower.includes("waiting for digital employee owner confirmation") ||
        lower.includes("waiting for access confirmation") ||
        lower.includes("pending confirmation") ||
        lower.includes("hub returned 202")
    ) {
        return "auth_pending";
    }
    if (lower.includes("ve_access_denied") || lower.includes("ve_auth_blocked") || lower.includes("forbidden")) {
        return "access_denied";
    }
    if (lower.includes("session_timeout")) {
        return "session_timeout";
    }
    if (lower.includes("offline")) {
        return "ve_offline";
    }
    return "hub_disconnected";
}

function classifySendError(err: unknown): VEConversationError["type"] {
    const message = extractErrorMessage(err) || String((err as any)?.message || err || "");
    const lower = message.toLowerCase();
    if (lower.includes("offline") || lower.includes("ve_offline")) return "ve_offline";
    if (
        lower.includes("network") ||
        lower.includes("failed to fetch") ||
        lower.includes("timeout") ||
        lower.includes("deadline exceeded") ||
        lower.includes("connection reset") ||
        lower.includes("connection refused") ||
        lower.includes("bad gateway") ||
        lower.includes("service unavailable") ||
        lower.includes("gateway timeout") ||
        lower.includes("too many requests") ||
        /hub returned\s+(408|429|5\d\d)/.test(lower)
    ) {
        return "hub_disconnected";
    }
    return "send_failed";
}

function isRecoverableVESendError(err: unknown, type: VEConversationError["type"] = classifySendError(err)): boolean {
    if (type !== "hub_disconnected") return false;
    const message = extractErrorMessage(err) || String((err as any)?.message || err || "");
    const lower = message.toLowerCase();
    return !lower.includes("unauthorized") && !lower.includes("forbidden") && !lower.includes("access denied");
}

const MessageBubble = memo(function MessageBubble({ message, sessionId, theme, isZh, lang, assistantName, userName, assistantAvatarDataURL }: MessageBubbleProps) {
    const isUser = message.role === "user";
    const speakerName = isUser ? userName : assistantName;
    const hasAttachments = !!message.attachments?.length;
    const hasContent = message.content.trim().length > 0;
    const reasoningText = !isUser ? (message.reasoning || "").trim() : "";
    const shouldRenderContent = hasContent || !hasAttachments || !!message.sendFailed;
    const showBubble = shouldRenderContent && (hasContent || hasAttachments || !!message.sendFailed || !reasoningText);
    const isLocalIntro = !isUser && message.localOnly && message.messageKind === "employee_intro";

    return (
        <div
            className={`mc-ve-message ${isUser ? "mc-ve-message--user" : "mc-ve-message--assistant"}`}
            data-testid={`ve-msg-${message.id}`}
            style={{
                marginBottom: 10,
                display: "flex",
                flexDirection: "column",
                alignItems: isUser ? "flex-end" : "flex-start",
            }}
        >
            <div
                className="mc-ve-message-label"
                data-testid={`ve-msg-label-${message.id}`}
                style={{
                    maxWidth: "80%",
                    // Match AI assistant name→bubble gap so the corner tail points cleanly at the label.
                    marginBottom: CHAT_SPEAKER_LABEL_GAP,
                    padding: "0 4px",
                    color: theme.textMuted,
                    fontSize: 11,
                    fontWeight: 600,
                    display: "flex",
                    alignItems: "center",
                    gap: 5,
                    flexDirection: isUser ? "row-reverse" : "row",
                }}
            >
                {!isUser && assistantAvatarDataURL && (
                    <img
                        className="vecv-avatar"
                        data-testid={`ve-msg-avatar-${message.id}`}
                        src={assistantAvatarDataURL}
                        alt=""
                    />
                )}
                {isLocalIntro && (
                    <span
                        data-testid={`ve-local-intro-badge-${message.id}`}
                        style={{
                            display: "inline-flex",
                            alignItems: "center",
                            borderRadius: 999,
                            padding: "1px 6px",
                            fontSize: 10,
                            fontWeight: 700,
                            letterSpacing: 0.2,
                            color: theme.btnColor,
                            background: theme.sendBtnBg + "1A",
                            border: `1px solid ${theme.btnBorder}33`,
                        }}
                    >
                        {tailText((lang || (isZh ? "zh-Hans" : "en")), "Local intro", "本地欢迎")}
                    </span>
                )}
                <span>{speakerName}</span>
            </div>
            {reasoningText && (
                <div style={{ maxWidth: "84%", width: "100%" }}>
                    <AssistantReasoningPanel
                        live={false}
                        label={veReasoningPanelLabel(lang, false)}
                        theme={theme}
                    >
                        <AssistantReasoningText
                            id={message.id}
                            text={message.reasoning || ""}
                            theme={theme}
                        />
                    </AssistantReasoningPanel>
                </div>
            )}
            {showBubble && (
                <ChatBubbleFrame
                    side={isUser ? "right" : "left"}
                    tailPlacement="side"
                    background={
                        isUser
                            ? userChatBubbleBackground(theme.sendBtnBg, theme.fieldBg)
                            : isLocalIntro
                                ? localIntroChatBubbleBackground(theme.sendBtnBg, theme.fieldBg)
                                : theme.fieldBg
                    }
                    borderColor={isUser ? theme.sendBtnBorder : theme.fieldBorder}
                    className={`mc-ve-message-bubble ${isUser ? "mc-ve-message-bubble--user" : "mc-ve-message-bubble--assistant"}`}
                    data-testid={message.localOnly ? `ve-local-msg-content-${message.id}` : `ve-msg-content-${message.id}`}
                    topRight={
                        !isUser && hasContent ? (
                            <AssistantReplyCopyButton
                                text={message.content}
                                theme={theme}
                                lang={lang || (isZh ? "zh" : "en")}
                                messageId={message.id}
                            />
                        ) : undefined
                    }
                    style={{
                        maxWidth: isUser ? "76%" : "84%",
                        fontSize: 13,
                        color: theme.text,
                        wordBreak: "break-word",
                        overflowWrap: "anywhere",
                        whiteSpace: "pre-wrap",
                        // Extra right padding so the top-right copy control sits in
                        // the bubble corner instead of over the first line.
                        padding: isUser ? "8px 14px" : hasContent ? "9px 28px 9px 12px" : "9px 12px",
                        // Corner tail sits on the name-side top corner, so that
                        // corner stays tight (user: top-right, peer: top-left).
                        borderRadius: isUser ? "16px 6px 16px 16px" : "6px 16px 16px 16px",
                    }}
                >
                    {hasContent && <MessageContentRenderer content={message.content} theme={theme} isUser={isUser} />}
                    {message.sendFailed && (
                        <span
                            data-testid={`ve-msg-failed-${message.id}`}
                            style={{ color: theme.errorText || "#c43d34", fontSize: 11, marginLeft: hasContent ? 6 : 0 }}
                        >
                            {tailText((lang || (isZh ? "zh-Hans" : "en")), "Failed", "\u53d1\u9001\u5931\u8d25")}
                        </span>
                    )}
                </ChatBubbleFrame>
            )}

            {hasAttachments && (
                <div className="vecv-attachments">
                    {message.attachments?.map((att, idx) => (
                        <AttachmentDisplay key={`${att.type}-${att.filename}-${att.fileUrl || att.localPath || idx}`} attachment={att} sessionId={sessionId || ""} theme={theme} />
                    ))}
                </div>
            )}
        </div>
    );
});

interface AttachmentDisplayProps {
    attachment: VEMessageAttachment;
    sessionId: string;
    theme: Theme;
    prefetchRemoteImage?: boolean;
}

function AttachmentDisplay({ attachment, sessionId, theme, prefetchRemoteImage = true }: AttachmentDisplayProps) {
    const [localPath, setLocalPath] = useState(attachment.localPath || "");
    const [opening, setOpening] = useState(false);
    const [imageFailed, setImageFailed] = useState(false);
    const [previewDataUrl, setPreviewDataUrl] = useState("");
    const previewLocalPathRef = useRef(attachment.localPath || "");
    const canOpen = !!localPath || !!previewLocalPathRef.current || (!!sessionId && !!attachment.fileUrl);
    const imageSrc = isImageAttachment(attachment) ? previewDataUrl : "";
    const showThumbnail = !!imageSrc && !imageFailed;
    const typeLabel = attachmentKindLabel(attachment.filename, attachment.type);
    const attachmentTitle = localPath || attachment.filename;

    useEffect(() => {
        if (attachment.localPath) {
            previewLocalPathRef.current = attachment.localPath;
            setLocalPath(attachment.localPath);
        }
    }, [attachment.localPath]);

    useEffect(() => {
        let cancelled = false;
        setImageFailed(false);
        setPreviewDataUrl("");
        if (!isImageAttachment(attachment) || !sessionId) return () => { cancelled = true; };
        const loadPreview = async () => {
            const mod = await getWailsAppModule();
            let previewPath = localPath;
            if (!previewPath && prefetchRemoteImage && attachment.fileUrl) {
                const safeUrl = safeAttachmentFileURL(attachment.fileUrl);
                if (safeUrl) {
                    const result = await (mod as any).GroupDiscussionDownloadAttachment?.(sessionId, safeUrl, attachment.filename);
                    previewPath = result?.local_path || result?.LocalPath || result?.localPath || "";
                    if (!cancelled && previewPath) {
                        previewLocalPathRef.current = previewPath;
                    }
                }
            }
            if (!previewPath) return { dataUrl: "", previewPath: "" };
            const dataUrl = await (mod as any).GroupDiscussionAttachmentPreviewDataURL?.(sessionId, previewPath);
            return { dataUrl, previewPath };
        };
        void loadPreview()
            .then(({ dataUrl, previewPath }) => {
                if (!cancelled && typeof dataUrl === "string" && dataUrl.startsWith("data:image/")) {
                    if (previewPath) {
                        previewLocalPathRef.current = previewPath;
                    }
                    setPreviewDataUrl(dataUrl);
                }
            })
            .catch(() => {
                if (!cancelled) setPreviewDataUrl("");
            });
        return () => { cancelled = true; };
    }, [attachment.fileUrl, attachment.filename, attachment.mimeType, attachment.type, localPath, prefetchRemoteImage, sessionId]);

    const openAttachment = async () => {
        if (!canOpen || opening) return;
        setOpening(true);
        try {
            const cachedPath = localPath || previewLocalPathRef.current;
            if (cachedPath) {
                const mod = await getWailsAppModule();
                await (mod as any).OpenFileOrShowInFolder?.(cachedPath);
                return;
            }
            if (!sessionId || !attachment.fileUrl) return;
            const safeUrl = safeAttachmentFileURL(attachment.fileUrl);
            if (!safeUrl) return;
            const mod = await getWailsAppModule();
            const result = await (mod as any).GroupDiscussionDownloadAttachment?.(sessionId, safeUrl, attachment.filename);
            const downloadedPath = result?.local_path || result?.LocalPath || result?.localPath || "";
            if (downloadedPath) {
                setLocalPath(downloadedPath);
                await (mod as any).OpenFileOrShowInFolder?.(downloadedPath);
            }
        } catch (err) {
            console.warn("Failed to open VE attachment", err);
        } finally {
            setOpening(false);
        }
    };

    if (isImageAttachment(attachment)) {
        return (
            <button
                type="button"
                data-testid={`ve-att-chip-${attachment.filename}`}
                title={attachmentTitle}
                aria-label={attachment.filename}
                disabled={!canOpen || opening}
                style={{
                    display: "inline-flex",
                    flexDirection: "column",
                    alignItems: "stretch",
                    gap: 5,
                    width: 116,
                    padding: 5,
                    borderRadius: 7,
                    background: theme.fieldBg,
                    border: `1px solid ${theme.divider}`,
                    color: theme.text,
                    font: "inherit",
                    opacity: opening ? 0.65 : 1,
                    cursor: canOpen && !opening ? "pointer" : "default",
                }}
                onClick={openAttachment}
            >
                {showThumbnail ? (
                    <img
                        data-testid={`ve-att-image-thumb-${attachment.filename}`}
                        src={imageSrc}
                        alt={attachment.filename}
                        loading="lazy"
                        onError={() => setImageFailed(true)}
                        style={{ width: "100%", height: 76, objectFit: "cover", borderRadius: 5, background: theme.bg, flexShrink: 0 }}
                    />
                ) : (
                    <div style={{ width: "100%", height: 76, display: "flex", alignItems: "center", justifyContent: "center", borderRadius: 5, background: theme.codeBlockBg || theme.bg }}>
                        <AttachmentTypeBadge label="IMG" theme={theme} />
                    </div>
                )}
                <span className="vecv-file-name">
                    {attachment.filename}
                </span>
                {formatFileSize(attachment.sizeBytes ?? 0) && (
                    <span style={{ color: theme.textMuted, fontSize: 10 }}>{formatFileSize(attachment.sizeBytes ?? 0)}</span>
                )}
                {opening && <span style={{ color: theme.textMuted, fontSize: 10 }}>...</span>}
            </button>
        );
    }

    return (
        <button
            type="button"
            data-testid={`ve-att-chip-${attachment.filename}`}
            title={attachmentTitle}
            aria-label={attachment.filename}
            disabled={!canOpen || opening}
            style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 8,
                padding: "6px 8px",
                borderRadius: 7,
                background: theme.fieldBg,
                border: `1px solid ${theme.divider}`,
                fontSize: 11,
                color: theme.text,
                font: "inherit",
                maxWidth: 240,
                minWidth: 0,
                opacity: opening ? 0.65 : 1,
                cursor: canOpen && !opening ? "pointer" : "default",
            }}
            onClick={openAttachment}
        >
            <AttachmentTypeBadge label={typeLabel} theme={theme} />
            <span className="vecv-file-meta">
                <span className="vecv-file-title">
                    {attachment.filename}
                </span>
                <span style={{ color: theme.textMuted, fontSize: 10 }}>
                    {[typeLabel, formatFileSize(attachment.sizeBytes ?? 0)].filter(Boolean).join(" / ")}
                </span>
            </span>
            {opening && <span style={{ color: theme.textMuted }}>...</span>}
        </button>
    );
}

// --- Utility Functions ---

function authResultCandidateIds(value: unknown): string[] {
    return participantIdentityKeys(value);
}

function formatError(error: VEConversationError, isZh: boolean | string): string {
    switch (error.type) {
        case "hub_disconnected":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Hub disconnected", "Hub \u8fde\u63a5\u4e2d\u65ad");
        case "ve_offline":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Digital employee is offline", "\u8be5\u6570\u5b57\u5458\u5de5\u5f53\u524d\u4e0d\u5728\u7ebf");
        case "auth_pending":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Waiting for access confirmation", "\u6b63\u5728\u8bf7\u6c42\u8bbf\u95ee\uff0c\u7b49\u5f85\u5bf9\u65b9\u786e\u8ba4");
        case "auth_timeout":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Approval timed out. Try again later.", "\u5bf9\u65b9\u672a\u53ca\u65f6\u540c\u610f\uff0c\u8bf7\u7a0d\u540e\u91cd\u8bd5");
        case "access_denied":
            return error.message === "blocked"
                ? (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "This digital employee is unavailable", "\u5f53\u524d\u65e0\u6cd5\u8bbf\u95ee\u8be5\u6570\u5b57\u5458\u5de5"))
                : (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Access was not approved", "\u8bbf\u95ee\u672a\u901a\u8fc7\uff0c\u5bf9\u65b9\u6682\u672a\u5141\u8bb8\u672c\u6b21\u8bbf\u95ee"));
        case "send_failed":
            if (!error.message) return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Message send failed", "\u6d88\u606f\u53d1\u9001\u5931\u8d25");
            {
                const detail = localizeBackendErrorDetail(error.message, isZh);
                return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), `Message send failed: ${detail}`, `\u6d88\u606f\u53d1\u9001\u5931\u8d25\uff1a${detail}`);
            }
        case "session_timeout":
            return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), "Session creation timed out (15s)", "\u4f1a\u8bdd\u521b\u5efa\u8d85\u65f6\uff0815\u79d2\uff09");
        case "response_timeout":
            if (error.message === "response_silence") {
                return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), `Digital employee stopped responding (${SILENCE_TIMEOUT_SEC}s without activity)`, `\u6570\u5b57\u5458\u5de5\u6682\u65e0\u54cd\u5e94\uff08${SILENCE_TIMEOUT_SEC}\u79d2\u65e0\u6d3b\u52a8\uff09`);
            }
            {
                const match = String(error.message || "").match(/^response_total:(\d+)$/);
                const seconds = match ? Number(match[1]) : DEFAULT_AGENT_TIMEOUT_SEC;
                return tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), `Digital employee response timed out (${seconds}s)`, `\u6570\u5b57\u5458\u5de5\u54cd\u5e94\u8d85\u65f6\uff08${seconds}\u79d2\uff09`);
            }
        default:
            return (error as VEConversationError).message;
    }
}

function localizeBackendErrorDetail(message: string, isZh: boolean | string): string {
    const text = String(message || "").trim();
    if (text === "") return text;
    const lang = veLang(isZh);
    const localizedLLMError = localizeAIAssistantError(text, lang);
    if (localizedLLMError !== text) return localizedLLMError;
    if (!veChinese(isZh)) {
        if (normalizeLang(lang) !== "mn") return text;
        const lower = text.toLowerCase();
        if (lower === "send failed") return tailText(lang, "send failed", "发送失败");
        if (lower === "network error") return tailText(lang, "network error", "网络错误");
        if (lower === "failed to fetch") return tailText(lang, "failed to fetch", "网络请求失败");
        if (lower.includes("context deadline exceeded") || lower.includes("timeout") || lower.includes("timed out")) return tailText(lang, "Request timed out", "请求超时");
        if (lower.includes("machine is offline")) return tailText(lang, "The target machine is offline", "目标机器离线");
        if (lower.includes("digital employee is offline")) return tailText(lang, "Digital employee is offline", "数字员工已离线");
        return text;
    }
    const lower = text.toLowerCase();
    if (lower === "send failed") return "\u53d1\u9001\u5931\u8d25";
    if (lower === "network error") return "\u7f51\u7edc\u9519\u8bef";
    if (lower === "failed to fetch") return "\u7f51\u7edc\u8bf7\u6c42\u5931\u8d25";
    if (lower.includes("context deadline exceeded") || lower.includes("timeout") || lower.includes("timed out")) return "\u8bf7\u6c42\u8d85\u65f6";
    if (lower.includes("machine is offline")) return "\u76ee\u6807\u673a\u5668\u79bb\u7ebf";
    if (lower.includes("digital employee is offline")) return "\u6570\u5b57\u5458\u5de5\u5df2\u79bb\u7ebf";

    let localized = text
        .replace(/send digital employee message/gi, "\u53d1\u9001\u6570\u5b57\u5458\u5de5\u6d88\u606f")
        .replace(/message_delivery_failed/gi, "\u6d88\u606f\u6295\u9012\u5931\u8d25")
        .replace(/hub returned\s+(\d+)/gi, "Hub \u8fd4\u56de $1")
        .replace(/deliver discussion message to\s+([^:]+):/gi, "\u6295\u9012\u8ba8\u8bba\u6d88\u606f\u5230 $1\uff1a")
        .replace(/deliver discussion message/gi, "\u6295\u9012\u8ba8\u8bba\u6d88\u606f")
        .replace(/machine is offline/gi, "\u76ee\u6807\u673a\u5668\u79bb\u7ebf")
        .replace(/bad gateway/gi, "\u7f51\u5173\u9519\u8bef")
        .replace(/unauthorized/gi, "\u672a\u6388\u6743")
        .replace(/access denied/gi, "\u8bbf\u95ee\u88ab\u62d2\u7edd")
        .replace(/forbidden/gi, "\u65e0\u6743\u8bbf\u95ee")
        .replace(/not found/gi, "\u672a\u627e\u5230")
        .replace(/conflict/gi, "\u72b6\u6001\u51b2\u7a81");
    const translated = localized !== text;
    localized = localized.replace(/:\s*/g, "\uff1a").replace(/\uff1a\s+/g, "\uff1a");
    if (translated) return localized;
    return /[a-z]/i.test(text) ? "\u8bf7\u7a0d\u540e\u91cd\u8bd5" : text;
}

function extractErrorMessage(err: unknown): string {
    if (typeof err === "string") return err;
    if (!err || typeof err !== "object") return "";
    const rec = err as Record<string, unknown>;
    for (const key of ["message", "error", "detail", "details"]) {
        const value = rec[key];
        if (typeof value === "string" && value.trim()) return value.trim();
    }
    try {
        const json = JSON.stringify(err);
        return json && json !== "{}" ? json : "";
    } catch {
        return String(err || "");
    }
}

function classifyAttachmentType(filename: string | null | undefined): "text" | "image" | "file" {
    const ext = String(filename || "").toLowerCase().split(".").pop() || "";
    const imageExts = ["png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "avif"];
    const textExts = ["txt", "md", "csv", "json", "xml", "yaml", "yml", "log", "go", "py", "js", "ts", "html", "css"];
    if (imageExts.includes(ext)) return "image";
    if (textExts.includes(ext)) return "text";
    return "file";
}

function attachmentKindLabel(filename: string | null | undefined, type?: "text" | "image" | "file"): string {
    if (type === "image") return "IMG";
    const ext = String(filename || "").match(/\.([^./\\]+)$/)?.[1]?.trim();
    if (!ext) return type === "text" ? "TXT" : "FILE";
    return ext.slice(0, 4).toUpperCase();
}

function isImageAttachment(attachment: VEMessageAttachment): boolean {
    return !isBinaryDocumentAttachment(attachment.filename, attachment.mimeType) &&
        (attachment.type === "image" || String(attachment.mimeType || "").toLowerCase().startsWith("image/") || classifyAttachmentType(attachment.filename) === "image");
}

function safeAttachmentFileURL(value: string | undefined): string {
    const url = String(value || "").trim();
    return url.startsWith("http://") || url.startsWith("https://") || url.startsWith("/") ? url : "";
}

function isDarkHexColor(value: string): boolean {
    const hex = String(value || "").trim().replace(/^#/, "");
    if (!/^[0-9a-f]{3}([0-9a-f]{3})?$/i.test(hex)) return false;
    const full = hex.length === 3 ? hex.split("").map((char) => char + char).join("") : hex;
    const r = parseInt(full.slice(0, 2), 16);
    const g = parseInt(full.slice(2, 4), 16);
    const b = parseInt(full.slice(4, 6), 16);
    return (r * 299 + g * 587 + b * 114) / 1000 < 96;
}

function normalizeVEMessageAttachments(raw: unknown): VEMessageAttachment[] {
    if (!Array.isArray(raw)) return [];
    const out: VEMessageAttachment[] = [];
    for (const item of raw) {
        if (!item || typeof item !== "object") continue;
        const rec = item as Record<string, unknown>;
        const filename = attachmentStringField(rec.filename) || attachmentStringField(rec.Filename) || attachmentStringField(rec.name) || "attachment";
        const mimeType = attachmentStringField(rec.mimeType) || attachmentStringField(rec.mime_type) || attachmentStringField(rec.MimeType) || undefined;
        const rawType = attachmentStringField(rec.type) || classifyAttachmentType(filename);
        const type = classifyDisplayAttachmentType(filename, mimeType, rawType);
        const sizeRaw = rec.sizeBytes ?? rec.size_bytes ?? rec.SizeBytes;
        const sizeBytes = typeof sizeRaw === "number" ? sizeRaw : Number(sizeRaw || 0);
        out.push({
            type,
            filename,
            mimeType,
            fileUrl: attachmentStringField(rec.fileUrl) || attachmentStringField(rec.file_url) || attachmentStringField(rec.FileURL) || undefined,
            localPath: attachmentStringField(rec.localPath) || attachmentStringField(rec.local_path) || attachmentStringField(rec.LocalPath) || undefined,
            sizeBytes: Number.isFinite(sizeBytes) && sizeBytes > 0 ? sizeBytes : undefined,
        });
    }
    return out;
}

function sameHistorySender(left: string, right: string): boolean {
    const a = String(left || "").trim();
    const b = String(right || "").trim();
    if (!a || !b) return a === b;
    return participantIdentityMatches(a, b);
}

function veMessagesFromHistoryDetail(detail: VEHistoryDetail, veId: string, assistantName: string, userName: string): VEMessage[] {
    const messages = firstHistoryList(detail.messages, detail.Messages, detail.session?.messages, detail.session?.Messages);
    if (!messages.length) return [];
    const localIds = new Set(["initiator", "me", "user"]);
    for (const participant of detail.session?.participants || []) {
        const id = String(participant.id || participant.ID || "").trim();
        const role = String(participant.role_code || participant.roleCode || participant.RoleCode || "").trim().toLowerCase();
        if (id && role === "initiator") {
            participantIdentityKeys(id).forEach((key) => localIds.add(key));
        }
    }

    const normalizedVEId = normalizeParticipantId(veId);
    const out: VEMessage[] = [];
    let streamIndex = -1;
    let streamFromId = "";

    messages.forEach((message, index) => {
        const kind = String(message.kind || message.Kind || "").trim().toLowerCase();
        const fromId = String(message.from_id || message.fromId || message.FromID || "").trim();
        const attachments = normalizeVEHistoryAttachments(message);
        // Stream records may still contain raw reasoning-lane deltas. Drop those
        // whole chunks. Persisted answers are assembled text: strip tofu runes
        // but keep the reply even if a leftover U+0001 leads the string.
        const content = visibleHistoryMessageContent(kind, message.content, message.Content);
        if (kind === "stream_status") return;
        if (kind === "stream_end") {
            if (streamIndex >= 0 && (!fromId || sameHistorySender(streamFromId, fromId))) {
                const existing = out[streamIndex];
                if (content) existing.content = projectAnswerSlices(existing.content, content);
                existing.attachments = mergeVEMessageAttachments(existing.attachments || [], attachments);
                streamIndex = -1;
                streamFromId = "";
                return;
            }
            if (!content && attachments.length === 0) {
                streamIndex = -1;
                streamFromId = "";
                return;
            }
        }

        if (kind === "stream_chunk" && !content && attachments.length === 0) return;

        if (kind === "stream_chunk" && streamIndex >= 0 && sameHistorySender(streamFromId, fromId)) {
            const existing = out[streamIndex];
            existing.content += content;
            existing.attachments = mergeVEMessageAttachments(existing.attachments || [], attachments);
            return;
        }

        const normalizedFromId = normalizeParticipantId(fromId);
        const isLocalUser = participantIdentityKeys(fromId).some((key) => localIds.has(key));
        const isAssistant = participantIdentityMatches(fromId, normalizedVEId) || (!isLocalUser && normalizedFromId !== "");
        const fromName = String(message.from_name || message.fromName || message.FromName || "").trim();
        const createdAt = message.created_at || message.createdAt || message.CreatedAt;
        out.push({
            id: String(message.id || message.ID || `history-${index}`),
            role: isAssistant ? "assistant" : "user",
            content,
            timestamp: createdAt ? Date.parse(createdAt) || Date.now() : Date.now(),
            fromId,
            fromName: fromName || (isAssistant ? assistantName : userName),
            attachments,
        });

        if (kind === "stream_chunk") {
            streamIndex = out.length - 1;
            streamFromId = fromId;
        } else {
            streamIndex = -1;
            streamFromId = "";
        }
    });

    return out;
}

function normalizeVEHistoryAttachments(message: VEHistoryMessage): VEMessageAttachment[] {
    const attachments = normalizeVEMessageAttachments(message.attachments || message.Attachments);
    for (const att of [...historyAttachmentList(message.text_attachments), ...historyAttachmentList(message.textAttachments), ...historyAttachmentList(message.TextAttachments)]) {
        const rec = att as Record<string, unknown>;
        const filename = attachmentStringField(rec.filename) || attachmentStringField(rec.Filename) || "text";
        const mimeType = attachmentStringField(rec.mime_type) || attachmentStringField(rec.mimeType) || attachmentStringField(rec.MimeType) || undefined;
        attachments.push({
            type: classifyDisplayAttachmentType(filename, mimeType, "text"),
            filename,
            mimeType,
            localPath: attachmentStringField(rec.local_path) || attachmentStringField(rec.localPath) || attachmentStringField(rec.LocalPath) || undefined,
        });
    }
    for (const att of [...historyAttachmentList(message.image_attachments), ...historyAttachmentList(message.imageAttachments), ...historyAttachmentList(message.ImageAttachments)]) {
        const rec = att as Record<string, unknown>;
        const filename = attachmentStringField(rec.filename) || attachmentStringField(rec.Filename) || "image";
        const mimeType = attachmentStringField(rec.mime_type) || attachmentStringField(rec.mimeType) || attachmentStringField(rec.MimeType) || undefined;
        attachments.push({
            type: classifyDisplayAttachmentType(filename, mimeType, "image"),
            filename,
            mimeType,
            fileUrl: attachmentStringField(rec.file_url) || attachmentStringField(rec.fileUrl) || attachmentStringField(rec.FileURL) || undefined,
            localPath: attachmentStringField(rec.local_path) || attachmentStringField(rec.localPath) || attachmentStringField(rec.LocalPath) || undefined,
        });
    }
    for (const att of [...historyAttachmentList(message.file_attachments), ...historyAttachmentList(message.fileAttachments), ...historyAttachmentList(message.FileAttachments)]) {
        const rec = att as Record<string, unknown>;
        const sizeRaw = rec.size_bytes ?? rec.sizeBytes ?? rec.SizeBytes;
        const sizeBytes = typeof sizeRaw === "number" ? sizeRaw : Number(sizeRaw || 0);
        const filename = attachmentStringField(rec.filename) || attachmentStringField(rec.Filename) || "file";
        const mimeType = attachmentStringField(rec.mime_type) || attachmentStringField(rec.mimeType) || attachmentStringField(rec.MimeType) || undefined;
        attachments.push({
            type: classifyDisplayAttachmentType(filename, mimeType, "file"),
            filename,
            mimeType,
            fileUrl: attachmentStringField(rec.file_url) || attachmentStringField(rec.fileUrl) || attachmentStringField(rec.FileURL) || undefined,
            localPath: attachmentStringField(rec.local_path) || attachmentStringField(rec.localPath) || attachmentStringField(rec.LocalPath) || undefined,
            sizeBytes: Number.isFinite(sizeBytes) && sizeBytes > 0 ? sizeBytes : undefined,
        });
    }
    return mergeVEMessageAttachments([], attachments);
}

function historyAttachmentList<T>(value: T[] | undefined): T[] {
    return Array.isArray(value) ? value : [];
}

function firstHistoryList<T>(...values: Array<T[] | undefined>): T[] {
    for (const value of values) {
        if (Array.isArray(value) && value.length > 0) return value;
    }
    return [];
}

function attachmentStringField(value: unknown): string {
    if (typeof value !== "string") return "";
    return value.trim();
}

function mergeVEMessageAttachments(existing: VEMessageAttachment[], incoming: VEMessageAttachment[]): VEMessageAttachment[] {
    const out = [...existing];
    for (const att of incoming) {
        const existingIndex = out.findIndex((item) => sameVEMessageAttachment(item, att));
        if (existingIndex >= 0) {
            out[existingIndex] = {
                ...out[existingIndex],
                ...att,
                fileUrl: att.fileUrl || out[existingIndex].fileUrl,
                localPath: att.localPath || out[existingIndex].localPath,
                mimeType: att.mimeType || out[existingIndex].mimeType,
                sizeBytes: att.sizeBytes || out[existingIndex].sizeBytes,
            };
            continue;
        }
        out.push(att);
    }
    return out;
}

function sameVEMessageAttachment(a: VEMessageAttachment, b: VEMessageAttachment): boolean {
    if (a.type !== b.type || a.filename !== b.filename) return false;
    if ((a.sizeBytes || 0) > 0 && (b.sizeBytes || 0) > 0 && a.sizeBytes !== b.sizeBytes) return false;
    if (a.fileUrl && b.fileUrl) return a.fileUrl === b.fileUrl;
    if (a.localPath && b.localPath) return a.localPath === b.localPath;
    if (a.fileUrl || b.fileUrl || a.localPath || b.localPath) return true;
    return (a.sizeBytes || 0) > 0 && a.sizeBytes === b.sizeBytes;
}

function fileNameFromPath(filePath: string): string {
    const normalized = String(filePath || "").replace(/\\/g, "/");
    return normalized.split("/").filter(Boolean).pop() || String(filePath || "attachment");
}

function formatFileSize(bytes: number): string {
    if (!Number.isFinite(bytes) || bytes <= 0) return "";
    if (bytes < 1024) return `${bytes}B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)}KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)}MB`;
}

export { formatError, classifyAttachmentType, fileNameFromPath, formatFileSize, createSessionWithTimeout, classifySessionInitError, classifySendError, isBinaryDocumentAttachment, isImageAttachment, normalizeVEMessageAttachments };
