import { useState, useCallback, useRef, useEffect } from "react";
import type { AIExecutionProfile, AITab, AITabType, AITabState, AIAssistantPanelTabState } from "./AITabTypes";
import { createInitialTabState, DEFAULT_MAX_VE_TABS } from "./AITabTypes";
import { LoadProjectTabIndex, CloseAssistantTabSession, CreateProjectTabSession, ClearAIAssistantHistoryForSession } from "../../../wailsjs/go/main/App";
import { forgetProjectTabConversationSyncState, loadProjectTabConversation, saveProjectTabConversation } from "./projectTabConversationSync";
import { EventsOn, EventsOff } from "../../../wailsjs/runtime";
import { EVENT_OPEN_NEW_TASK_WIZARD, EVENT_PROJECT_TASK_RENAMED } from "../../constants/events";
import { isLocalHumanParticipantId, normalizeParticipantId } from "./localAIIdentity";
import { addParticipantIdentityKeys, participantIdentityMatches } from "./participantIdentity";
import { veStatusEventInfo } from "./veStatusEvent";
import { safeAvatarDataURL } from "./virtualEmployeeAvatar";
import { archiveExpertTranscriptForProject, expertSessionKey, isACPAssistantSessionKey, normalizeProjectSessionPath, purgeDeletedExpertTabLocalCache } from "./aiAssistantPanelSessionUtils";
import { capPersistedProjectMessage, mergeProjectRoundHistory, stringifyTrimmedProjectTabHistories, trimProjectTabHistoriesToBudget, withoutProjectContextMessages } from "./aiAssistantProjectTabState";
import { hasRestorableProjectConversation, loadRestoredProjectConversationHistory } from "./assistantPreviewState";
import { splitConversationView } from "./conversationViewWindow";
import { cloudWorkspaceIdFromPath, cloudWorkspaceIdFromTaskFields, isExplicitTaskCopy } from "./codingTaskMode";
import type { TaskManagementItem } from "../layout/SidebarTaskManagement";
import type { ChatMessage } from "./useAIAssistant";
import { updateAssistantTabTaskSession } from "./aiAssistantPanelSessionUtils";
import type { ExpertDefinition } from "./expertTypes";
import { expertTabId } from "./expertTypes";

function isEmptyProjectTabSessionNotice(notice: unknown): boolean {
    return typeof notice === "string" && !notice.trim();
}

/** How long a project tab may stay unclaimed by any visible task row before the reconcile discards it. */
const ORPHAN_PROJECT_TAB_GRACE_MS = 15_000;

/**
 * Generate a deterministic hex hash from a string using a simple
 * non-cryptographic hash (FNV-1a inspired, 64-bit range).
 * Used for generating stable tab IDs from project paths.
 */
function simpleHash(input: string): string {
    let h1 = 0xdeadbeef;
    let h2 = 0x41c6ce57;
    for (let i = 0; i < input.length; i++) {
        const ch = input.charCodeAt(i);
        h1 = Math.imul(h1 ^ ch, 2654435761);
        h2 = Math.imul(h2 ^ ch, 1597334677);
    }
    h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507);
    h1 ^= Math.imul(h2 ^ (h2 >>> 13), 3266489909);
    h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507);
    h2 ^= Math.imul(h1 ^ (h1 >>> 13), 3266489909);
    const combined = (h2 >>> 0) * 0x100000000 + (h1 >>> 0);
    return combined.toString(16).padStart(12, "0").slice(0, 12);
}

export interface UseAITabManagerOptions {
    maxVETabs?: number;
    /** Deprecated compatibility option; closing VE tabs keeps sessions resumable. */
    onCloseVESession?: (sessionId: string) => Promise<void>;
}

export interface CreateGroupTabOptions {
    discussionId?: string;
    readOnly?: boolean;
    role?: string;
    participantNames?: Record<string, string>;
    groupTitle?: string;
}

export interface CreateProjectTabOptions {
    onSessionReady?: (tab: AITab) => void;
    prepareMode?: "restore-context" | "new-agent";
    /** UI handoff hint: existing tabs may be focused without transcript recovery. */
    openIntent?: "activate" | "restore";
    cloudWorkspaceId?: string;
    /** Files for an extra chat. Not a tab-collapse key. */
    fileWorkspaceId?: string;
    /** When set, stamp the project tab as a coding-development agent session. */
    agentMode?: "coding_dev" | "remote_coding_dev";
    remoteHost?: string;
    remoteSafety?: "diagnosis";
    /** Remote pure-coding: SSH session expired / not yet connected. */
    remoteNeedsReconnect?: boolean;
    /** External ACP session identity; switches project-path tab identity to this key. */
    sessionKey?: string;
    /** False leaves the current tab selected. Scheduled work uses this under the new-task cover. */
    focus?: boolean;
    /** Persona this task calls. The tab title stays the instruction. */
    expertId?: string;
    expertName?: string;
    expertIcon?: string;
}

function projectExpertStamp(options?: CreateProjectTabOptions): { expertId?: string; expertName?: string; expertIcon?: string } {
    const expertId = String(options?.expertId || "").trim();
    if (!expertId) return {};
    const expertName = String(options?.expertName || "").trim();
    const expertIcon = String(options?.expertIcon || "").trim();
    return {
        expertId,
        ...(expertName ? { expertName } : {}),
        ...(expertIcon ? { expertIcon } : {}),
    };
}

function mergeProjectExpert(existing: AITab, options?: CreateProjectTabOptions): { expertId?: string; expertName?: string; expertIcon?: string } {
    const incoming = projectExpertStamp(options);
    const expertId = incoming.expertId || String(existing.expertId || "").trim();
    if (!expertId) return {};
    // Reopening the same persona keeps a name the new open did not repeat.
    // A different expert must not keep the previous label.
    const samePersona = !incoming.expertId || incoming.expertId === String(existing.expertId || "").trim();
    const expertName = incoming.expertName || (samePersona ? String(existing.expertName || "").trim() : "");
    const expertIcon = incoming.expertIcon || (samePersona ? String(existing.expertIcon || "").trim() : "");
    // Explicit undefined clears a previous label. Omitting the key would
    // leave it in place when this object is spread over the old tab.
    return {
        expertId,
        expertName: expertName || undefined,
        expertIcon: expertIcon || undefined,
    };
}

function focusedTabId(currentId: string, nextId: string, focus?: boolean): string {
    return focus === false ? currentId : nextId;
}

export interface CreateVETabOptions {
    allowIdentityReuse?: boolean;
}

/** Tab index entry shape returned by the backend LoadProjectTabIndex binding. */
interface BackendTabIndexEntry {
    id: string;
    type: string;
    title: string;
    projectPath?: string;
    cloudWorkspaceId?: string;
    agentMode?: string;
    remoteHost?: string;
    remoteSafety?: string;
    executionProfile?: string;
    lastActiveAt?: number;
    archived?: boolean;
}

function executionProfileForProjectMode(agentMode?: string): AIExecutionProfile {
    return agentMode === "coding_dev" || agentMode === "remote_coding_dev" ? "coding" : "none";
}

function projectTaskRenameEventInfo(data: unknown): { projectPath: string; title: string } {
    const outer = (data && typeof data === "object" ? data : {}) as Record<string, unknown>;
    const payload = (outer.payload && typeof outer.payload === "object" ? outer.payload : outer) as Record<string, unknown>;
    return {
        projectPath: normalizeProjectSessionPath(String(payload.project_path || payload.projectPath || "")),
        title: String(payload.name || payload.title || "").trim(),
    };
}

function normalizeTabParticipantId(value: string | undefined): string {
    return normalizeParticipantId(value);
}

function canonicalVETabId(veId: string): string {
    return `ve-${normalizeTabParticipantId(veId).replace(/_+/g, "-")}`;
}

function sameTabParticipantId(a: string | undefined, b: string | undefined): boolean {
    return participantIdentityMatches(a, b);
}

function stringsOrUndefined(value: string | undefined): string | undefined {
    const text = String(value || "").trim();
    return text || undefined;
}

function discussionRenameEventInfo(data: any): { discussionId: string; topic: string } {
    const outer = data?.payload || data?.Payload || data || {};
    const payload = outer?.payload || outer?.Payload || outer;
    const envelope = payload?.envelope || payload?.Envelope || {};
    const discussionId = String(
        payload?.discussion_id ||
        payload?.discussionId ||
        payload?.session_id ||
        payload?.sessionId ||
        payload?.DiscussionID ||
        payload?.SessionID ||
        envelope?.session_id ||
        envelope?.SessionID ||
        data?.discussion_id ||
        data?.session_id ||
        ""
    ).trim();
    const topic = String(payload?.topic || payload?.title || payload?.Topic || payload?.Title || data?.topic || data?.title || "").trim();
    return { discussionId, topic };
}

function nonLocalHumanParticipantIds(ids: string[] | undefined): string[] {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const rawId of ids || []) {
        const id = String(rawId || "").trim();
        if (!id || isLocalHumanParticipantId(id)) continue;
        const aliases = new Set<string>();
        addParticipantIdentityKeys(aliases, id);
        let duplicate = false;
        for (const key of aliases) {
            if (seen.has(key)) {
                duplicate = true;
                break;
            }
        }
        if (duplicate) continue;
        aliases.forEach((key) => seen.add(key));
        out.push(id);
    }
    return out;
}

function isSingleParticipantGroupForVE(tab: AITab, veId: string): boolean {
    if (tab.type !== "group" || tab.veId) return false;
    const participants = nonLocalHumanParticipantIds(tab.participants);
    return participants.length === 1 && sameTabParticipantId(participants[0], veId);
}

function isVEIdentityTab(tab: AITab, veId: string): boolean {
    if ((tab.type === "ve" || tab.type === "group") && sameTabParticipantId(tab.veId, veId)) return true;
    return isSingleParticipantGroupForVE(tab, veId);
}

function isLiveVETab(tab: AITab): boolean {
    return tab.type === "ve" || (tab.type === "group" && !!tab.veId);
}

function evictClosedTabStates(states: Map<string, AITabState>, openTabIds: Set<string>, prefix: string, maxClosed: number) {
    const closedStates: [string, AITabState][] = [];
    for (const [id, state] of states.entries()) {
        if (id.startsWith(prefix) && !openTabIds.has(id)) {
            closedStates.push([id, state]);
        }
    }
    if (closedStates.length <= maxClosed) return;
    closedStates.sort((a, b) => (a[1].lastActiveAt || 0) - (b[1].lastActiveAt || 0));
    const toEvict = closedStates.length - maxClosed;
    for (let i = 0; i < toEvict; i++) {
        states.delete(closedStates[i][0]);
    }
}

function mergeTabStateForIdentity(target: AITabState, source: AITabState | undefined): AITabState {
    if (!source) return target;
    return {
        ...source,
        ...target,
        history: target.history?.length ? target.history : (source.history || []),
        scrollTop: target.scrollTop || source.scrollTop || 0,
        inputText: target.inputText || source.inputText || "",
        sessionId: target.sessionId || source.sessionId,
        discussionId: target.discussionId || source.discussionId,
        readOnly: target.readOnly ?? source.readOnly,
        projectPath: target.projectPath || source.projectPath,
        lastActiveAt: Math.max(target.lastActiveAt || 0, source.lastActiveAt || 0, Date.now()),
    };
}

export interface UseAITabManagerResult {
    tabState: AIAssistantPanelTabState;
    activeTab: AITab;
    /** Switch to a tab by ID */
    activateTab: (tabId: string) => void;
    /** Create a new VE conversation tab. Returns the tab or null if limit reached. */
    createVETab: (veId: string, veName: string, sessionId?: string, onlineStatus?: "online" | "offline", avatarDataURL?: string, veSkillDescription?: string, options?: CreateVETabOptions) => AITab | null;
    /** Create a new group chat tab */
    createGroupTab: (id: string, title: string, participants: string[], options?: CreateGroupTabOptions) => AITab | null;
    /** Create a new project tab. Returns the tab or null if limit reached. */
    createProjectTab: (projectPath: string, taskTitle: string, options?: CreateProjectTabOptions) => AITab | null;
    /** Resolves after CreateProjectTabSession for this tab (or immediately if none is in flight). */
    waitForProjectTabSession: (tabId: string) => Promise<void>;
    /** Create (or activate) an expert conversation tab. Returns the tab or null if limit reached. */
    createExpertTab: (expert: ExpertDefinition, task?: { projectPath?: string; relativePath?: string; title?: string }, options?: { focus?: boolean }) => AITab | null;
    /**
     * Close a tab by ID. An idle switch passes suppressNewTaskGuide because
     * the caller is about to focus another task; the guide would cover it.
     */
    closeTab: (tabId: string, options?: { suppressNewTaskGuide?: boolean }) => void;
    /** Remove a deleted project's tabs without persisting an archived session. */
    discardDeletedProjectTabs: (projectPath: string) => void;
    /** Remove a deleted expert's tab and history without re-persisting conversation. */
    discardDeletedExpertTabs: (expertId: string, options?: { keepBackendSession?: boolean }) => void;
    /** Seed a closed expert tab's cache from the backend session file. */
    hydrateClosedExpertTabHistory: (expertId: string) => void;
    /** Discard open project tabs that no visible task row claims (after a grace window). */
    discardOrphanProjectTabs: (tasks: TaskManagementItem[]) => void;
    /** Clear a VE/group conversation explicitly, resetting cached and visible state. */
    clearTabConversation: (tabId: string) => void;
    /** Persist a project tab's conversation history aside before a hard reset. */
    stashProjectTabHistory: (projectPath: string, history: unknown[]) => Promise<void>;
    /** Record the task's LaTeX entry on its tab without changing which tab is active. */
    setLatexRelativePath: (tabId: string, relativePath: string) => void;
    /** Record a lower bound (ms) for a tab's session start, used for history filtering. */
    markSessionFloor: (tabId: string, floorMs: number) => void;
    /** Save state for the current active tab before switching */
    saveTabState: (tabId: string, state: Partial<AITabState>) => void;
    /** Get saved state for a tab */
    getTabState: (tabId: string) => AITabState | undefined;
    /** Check whether a project tab with the given path already exists */
    hasProjectTab: (projectPath: string, cloudWorkspaceId?: string) => boolean;
    /** Get the current tab list (reads from ref, always fresh) */
    getTabs: () => AITab[];
    /** Upgrade a VE tab to a group tab when participants are added */
    upgradeVETabToGroup: (tabId: string, participants: string[], discussionId?: string, participantNames?: Record<string, string>, localParticipantIds?: string[]) => AITab | null;
    /** Rename a writable group tab locally. */
    renameGroupTab: (tabId: string, title: string) => AITab | null;
    /** Rename every open project tab associated with a task path. */
    renameProjectTabs: (projectPath: string, title: string) => void;
    /** Rename the fixed local AI assistant tab. Pass an empty value to restore its localized default. */
    renameLocalTab: (title: string) => AITab | null;
    /** Error message when max tabs exceeded (cleared after reading) */
    tabLimitError: string | null;
    /** Clear the tab limit error */
    clearTabLimitError: () => void;
    /**
     * Bumps when the active task's session file settles into the tab cache.
     * The open view paints from that cache when it is still empty.
     */
    landedTranscriptEpoch: number;
    /**
     * Merge a session-file transcript into the tab cache.
     * Null means a clear won while the read was in flight.
     */
    adoptBackendTranscript: (tabId: string, conversation: unknown, generationAtRequest: number) => ChatMessage[] | null;
    /** Generation to capture before an async session-file read. */
    backendTranscriptGeneration: (tabId: string) => number;
    /**
     * Project memory for a path whose tab session file is missing.
     * Callers that ask in the same turn share one read.
     */
    loadProjectMemoryFallback: (projectPath: string) => Promise<ChatMessage[]>;
}

const PROJECT_TABS_STORAGE_KEY = "ai_assistant_project_tabs";
const PROJECT_TAB_HISTORY_STORAGE_KEY = "ai_assistant_project_tab_histories";
const PROJECT_TAB_DRAFTS_STORAGE_KEY = "ai_assistant_project_tab_drafts";
const ACTIVE_TAB_STORAGE_KEY = "ai_assistant_active_tab_id";
const VE_TABS_STORAGE_KEY = "ai_assistant_ve_tabs";
const LOCAL_TAB_CUSTOM_TITLE_STORAGE_KEY = "ai_assistant_local_tab_custom_title";

function loadLocalTabCustomTitle(): string | undefined {
    try {
        const title = String(localStorage.getItem(LOCAL_TAB_CUSTOM_TITLE_STORAGE_KEY) || "").trim();
        return title ? title.slice(0, 60) : undefined;
    } catch {
        return undefined;
    }
}

function persistLocalTabCustomTitle(title: string | undefined) {
    try {
        if (title) localStorage.setItem(LOCAL_TAB_CUSTOM_TITLE_STORAGE_KEY, title);
        else localStorage.removeItem(LOCAL_TAB_CUSTOM_TITLE_STORAGE_KEY);
    } catch {
        // localStorage unavailable
    }
}

function isACPMirrorTab(tab: AITab): boolean {
    return typeof tab.sessionKey === "string" && tab.sessionKey.trim().startsWith("desktop-user:acp:");
}

/** Maximum number of messages to persist per tab (keep localStorage bounded). */
const MAX_PERSISTED_HISTORY_PER_TAB = 50;

function persistableProjectHistory(history: unknown[]): unknown[] {
    // Old receipt/rejection rows were generated UI acknowledgements and should
    // not reappear after an upgrade. A guideInjection, however, is deliberate
    // audit history for a successful live steer and must remain visible.
    return history
        .filter((message) => {
            if (!message || typeof message !== "object") return false;
            const kind = (message as { kind?: unknown }).kind;
            // Task-context cards are intentionally one-shot local UI. They
            // must not become agent context or reappear after a restart.
            return kind !== "guideReceipt" && kind !== "guideRejection" && kind !== "taskContext";
        })
        .slice(-MAX_PERSISTED_HISTORY_PER_TAB);
}

function cacheHasConversation(history: unknown[] | undefined): boolean {
    if (!Array.isArray(history)) return false;
    return history.some(message => {
        if (!message || typeof message !== "object") return false;
        if ((message as { isProjectContext?: boolean }).isProjectContext) return false;
        const role = (message as { role?: unknown }).role;
        return role === "user" || role === "assistant";
    });
}

function durableTranscriptMessages(history: unknown[]): ChatMessage[] {
    return history.filter((message): message is ChatMessage => {
        if (!message || typeof message !== "object") return false;
        const kind = (message as { kind?: unknown }).kind;
        return kind !== "guideReceipt" && kind !== "guideRejection" && kind !== "taskContext";
    });
}

/**
 * Merge a loaded transcript under the local tail.
 * Shared ids mean the load is already this cache: keep that order.
 * Disjoint ids are the older conversation, so they come first.
 * Placeholder ids in the cache yield. The caller decides whether the hot
 * window then drops the prefix. Project memory has no archive yet, so that
 * cut would delete turns the open view can still show.
 */
function mergeLoadedTranscript(existingHistory: unknown[] | undefined, conversation: unknown[]): ChatMessage[] {
    const transcript = durableTranscriptMessages(Array.isArray(conversation) ? conversation : []);
    const kept = ((Array.isArray(existingHistory) ? existingHistory : []) as ChatMessage[])
        .filter(entry => !(typeof entry?.id === "string" && entry.id.startsWith("restored-")));
    const keptIds = new Set(kept.map(message => message.id).filter((id): id is string => typeof id === "string" && id.length > 0));
    const sharesTurn = transcript.some(message => typeof message.id === "string" && message.id.length > 0 && keptIds.has(message.id));
    return sharesTurn
        ? mergeProjectRoundHistory(kept, kept, transcript)
        : mergeProjectRoundHistory(transcript, transcript, kept);
}

/** Session-file adopt. The backend already archived the prefix, so the cache keeps the hot suffix. */
function mergedBackendTranscript(existingHistory: unknown[] | undefined, conversation: unknown[]): ChatMessage[] {
    const history = persistableProjectHistory(Array.isArray(conversation) ? conversation : []);
    return splitConversationView(mergeLoadedTranscript(existingHistory, history)).visible;
}

type CachedPersistedHistory = { capped: unknown[]; encoded: string };
// Storage writes recur on every dirty tab or draft change, but most tabs keep
// the same immutable history array across those flushes. Cache the filtered and
// capped copy plus its JSON encoding by array identity so one changed tab does
// not re-serialize every other open/orphan transcript.
const persistedHistoryCache = new WeakMap<object, CachedPersistedHistory>();
const persistedHistoryEncodingCache = new WeakMap<object, string>();

function persistedHistoryForLocalStorage(history: unknown[]): CachedPersistedHistory {
    const cached = persistedHistoryCache.get(history);
    if (cached) return cached;
    const capped = persistableProjectHistory(history).map(capPersistedProjectMessage);
    const entry: CachedPersistedHistory = { capped, encoded: JSON.stringify(capped) };
    persistedHistoryCache.set(history, entry);
    persistedHistoryEncodingCache.set(capped, entry.encoded);
    return entry;
}

function invalidatePersistedHistoryCache(history: unknown[] | undefined) {
    if (!history) return;
    const cached = persistedHistoryCache.get(history);
    if (cached) persistedHistoryEncodingCache.delete(cached.capped);
    persistedHistoryCache.delete(history);
}

/** Persist project/expert tab conversation histories to localStorage. Debounced externally. */
function persistProjectTabHistories(tabStates: Map<string, AITabState>, tabs: AITab[]) {
    try {
        const projectTabs = tabs.filter(t => ((t.type === "project" && t.projectPath && !isACPMirrorTab(t)) || (t.type === "expert" && t.expertId)));
        const projectTabIds = new Set(projectTabs.map(t => t.id));
        const serialized: Record<string, unknown[]> = {};

        // Persist histories for all currently-open project tabs. Each message
        // is capped before it is counted: one coding turn's thinking trail and
        // process timeline alone used to outgrow the origin's whole localStorage
        // quota, and the failing write then took every other key down with it.
        for (const tab of projectTabs) {
            const state = tabStates.get(tab.id);
            if (state && Array.isArray(state.history) && state.history.length > 0) {
                const history = persistedHistoryForLocalStorage(state.history).capped;
                if (history.length > 0) serialized[tab.id] = history;
            }
        }

        // Also persist histories from tabStates that aren't in the current tab
        // list (hydrated from previous session, tab was reconciled away but may
        // be re-opened from task management later). Cap at 10 to prevent unbounded
        // localStorage growth from closed tabs. Keep the most recently active.
        const MAX_ORPHAN_HISTORIES = 10;
        const orphans: Array<[string, AITabState]> = [];
        for (const [tabId, state] of tabStates) {
            if (projectTabIds.has(tabId)) continue;
            if (!tabId.startsWith("proj-") && !tabId.startsWith("expert-")) continue;
            if (state && Array.isArray(state.history) && state.history.length > 0) {
                orphans.push([tabId, state]);
            }
        }
        // Sort by lastActiveAt descending — keep most recently used orphans
        orphans.sort((a, b) => (b[1].lastActiveAt ?? 0) - (a[1].lastActiveAt ?? 0));
        for (const [tabId, state] of orphans.slice(0, MAX_ORPHAN_HISTORIES)) {
            const history = persistedHistoryForLocalStorage(state.history).capped;
            if (history.length > 0) serialized[tabId] = history;
        }

        const drafts: Record<string, string> = {};
        for (const [tabId, state] of tabStates) {
            if ((tabId.startsWith("proj-") || tabId.startsWith("expert-")) && state.inputText) {
                drafts[tabId] = state.inputText;
            }
        }
        if (Object.keys(drafts).length === 0) {
            if (localStorage.getItem(PROJECT_TAB_DRAFTS_STORAGE_KEY) !== null) {
                localStorage.removeItem(PROJECT_TAB_DRAFTS_STORAGE_KEY);
            }
        } else {
            const nextDraftsRaw = JSON.stringify(drafts);
            if (localStorage.getItem(PROJECT_TAB_DRAFTS_STORAGE_KEY) !== nextDraftsRaw) {
                localStorage.setItem(PROJECT_TAB_DRAFTS_STORAGE_KEY, nextDraftsRaw);
            }
        }
        if (Object.keys(serialized).length === 0) {
            if (localStorage.getItem(PROJECT_TAB_HISTORY_STORAGE_KEY) !== null) {
                localStorage.removeItem(PROJECT_TAB_HISTORY_STORAGE_KEY);
            }
        } else {
            const nextHistoriesRaw = stringifyTrimmedProjectTabHistories(serialized, undefined, persistedHistoryEncodingCache);
            if (localStorage.getItem(PROJECT_TAB_HISTORY_STORAGE_KEY) !== nextHistoriesRaw) {
                localStorage.setItem(PROJECT_TAB_HISTORY_STORAGE_KEY, nextHistoriesRaw);
            }
        }
    } catch {
        // localStorage full or unavailable — silently skip
    }
}

/** Load persisted project tab conversation histories from localStorage. */
function loadPersistedProjectTabHistories(): Record<string, unknown[]> {
    try {
        const raw = localStorage.getItem(PROJECT_TAB_HISTORY_STORAGE_KEY);
        if (!raw) return {};
        const parsed = JSON.parse(raw);
        if (!parsed || typeof parsed !== "object") return {};
        const histories: Record<string, unknown[]> = {};
        for (const [tabId, history] of Object.entries(parsed as Record<string, unknown>)) {
            if (Array.isArray(history)) histories[tabId] = persistableProjectHistory(history);
        }
        return histories;
    } catch {
        return {};
    }
}

function loadPersistedProjectTabDrafts(): Record<string, string> {
    try {
        const parsed = JSON.parse(localStorage.getItem(PROJECT_TAB_DRAFTS_STORAGE_KEY) || "{}");
        if (!parsed || typeof parsed !== "object") return {};
        return Object.fromEntries(Object.entries(parsed).filter((entry): entry is [string, string] => typeof entry[1] === "string"));
    } catch {
        return {};
    }
}

function loadPersistedActiveTabId(): string {
    try {
        return String(localStorage.getItem(ACTIVE_TAB_STORAGE_KEY) || "").trim();
    } catch {
        return "";
    }
}

/** Persist project and expert tabs to localStorage for cross-session recovery. */
function persistProjectTabs(tabs: AITab[]) {
    try {
        const projectTabs = tabs.filter(t => ((t.type === "project" && t.projectPath && !isACPMirrorTab(t)) || (t.type === "expert" && t.expertId)));
        const serialized = projectTabs.map(t => t.type === "expert"
            ? {
                id: t.id,
                type: "expert" as const,
                title: t.title,
                expertId: t.expertId,
                expertName: t.expertName,
                expertIcon: t.expertIcon,
                expertDescription: t.expertDescription,
                executionProfile: t.executionProfile,
                projectPath: t.projectPath || undefined,
                latexRelativePath: t.latexRelativePath || undefined,
                sessionFloorMs: t.sessionFloorMs || undefined,
            }
            : {
                id: t.id,
                type: "project" as const,
                title: t.title,
                projectPath: t.projectPath,
                cloudWorkspaceId: t.cloudWorkspaceId,
                fileWorkspaceId: t.fileWorkspaceId,
                agentMode: t.agentMode,
                remoteHost: t.remoteHost,
                remoteSafety: t.remoteSafety,
                executionProfile: t.executionProfile,
                expertId: t.expertId,
                expertName: t.expertName,
                expertIcon: t.expertIcon,
            });
        if (serialized.length === 0) {
            localStorage.removeItem(PROJECT_TABS_STORAGE_KEY);
        } else {
            localStorage.setItem(PROJECT_TABS_STORAGE_KEY, JSON.stringify(serialized));
        }
    } catch {
        // localStorage full or unavailable
    }
}

/** Load persisted project tabs from localStorage.
 * Note: restored tabs may have empty conversation if the backend session was
 * evicted (30-day TTL). The user will see an empty chat area but can continue
 * working — the backend creates a fresh session on the next message.
 * Expert tabs ride the same storage slot (type field distinguishes them). */
function loadPersistedProjectTabs(): AITab[] {
    try {
        const raw = localStorage.getItem(PROJECT_TABS_STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw) as Array<{ id: string; type?: string; title: string; projectPath: string; latexRelativePath?: string; sessionFloorMs?: number; cloudWorkspaceId?: string; fileWorkspaceId?: string; agentMode?: string; remoteHost?: string; remoteSafety?: string; expertId?: string; expertName?: string; expertIcon?: string; expertDescription?: string; executionProfile?: string }>;
        if (!Array.isArray(parsed)) return [];
        const tabs = parsed
            .filter(t => t.id && !String(t.id).startsWith("acp-") && (t.projectPath || (t.type === "expert" && t.expertId)))
            .map(t => {
                if (t.type === "expert") {
                    const expertId = String(t.expertId || "").trim();
                    return {
                        id: t.id,
                        type: "expert" as AITabType,
                        title: String(t.title || "").trim() || expertId,
                        expertId,
                        expertName: String(t.expertName || "").trim() || undefined,
                        expertIcon: String(t.expertIcon || "").trim() || undefined,
                        expertDescription: String(t.expertDescription || "").trim() || undefined,
                        projectPath: normalizeProjectSessionPath(t.projectPath) || undefined,
                        latexRelativePath: String(t.latexRelativePath || "").trim() || undefined,
                        sessionFloorMs: Number(t.sessionFloorMs) > 0 ? Number(t.sessionFloorMs) : undefined,
                        executionProfile: t.executionProfile === "assistant" ? "assistant" as const : "none" as const,
                        closable: true,
                    };
                }
                const projectPath = normalizeProjectSessionPath(t.projectPath);
                const agentMode = t.agentMode === "remote_coding_dev"
                    ? "remote_coding_dev" as const
                    : (t.agentMode === "coding_dev" ? "coding_dev" as const : undefined);
                const remoteHost = String(t.remoteHost || "").trim() || undefined;
                const remoteSafety = agentMode === "remote_coding_dev" && t.remoteSafety === "diagnosis"
                    ? "diagnosis" as const
                    : undefined;
                return {
                    id: t.id,
                    type: "project" as AITabType,
                    title: sanitizeProjectTabTitle(t.title || projectPath, projectPath),
                    projectPath,
                    cloudWorkspaceId: String(t.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(projectPath) || undefined,
                    fileWorkspaceId: String(t.fileWorkspaceId || "").trim() || undefined,
                    agentMode,
                    remoteHost,
                    remoteSafety,
                    executionProfile: executionProfileForProjectMode(agentMode),
                    expertId: String(t.expertId || "").trim() || undefined,
                    expertName: String(t.expertName || "").trim() || undefined,
                    expertIcon: String(t.expertIcon || "").trim() || undefined,
                    closable: true,
                };
            })
            .filter(t => t.type === "expert" ? !!t.expertId : !!t.projectPath);
        const seenCloudWorkspaceIds = new Set<string>();
        return tabs.filter(tab => {
            if (tab.type !== "project") return true;
            // fileWorkspaceId is the shared file set for an extra chat. It must
            // not drop that tab when the transcript owner is already stored.
            const cloudWorkspaceId = String(tab.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(tab.projectPath);
            if (!cloudWorkspaceId) return true;
            if (seenCloudWorkspaceIds.has(cloudWorkspaceId)) return false;
            seenCloudWorkspaceIds.add(cloudWorkspaceId);
            return true;
        });
    } catch {
        return [];
    }
}

/** Persist VE (digital employee) tabs to localStorage for cross-session recovery.
 * Unlike project tabs which persist full conversation history, VE tabs only persist
 * the tab metadata and sessionId — conversation history lives on the Hub and is
 * loaded on-demand via GroupDiscussionGetConsultationDetail. */
function persistVETabs(tabs: AITab[], tabStates: Map<string, AITabState>) {
    try {
        // Only persist active (non-readOnly) VE/group tabs.
        // ReadOnly tabs are archived history views — they can be re-opened from
        // the "历史会话" list and should not pile up in the tab bar on restart.
        const veTabs = tabs.filter(t => (t.type === "ve" || t.type === "group") && t.veId && !t.readOnly);
        const serialized = veTabs.map(t => {
            const state = tabStates.get(t.id);
            return {
                id: t.id,
                type: t.type,
                title: t.title,
                veId: t.veId,
                sessionId: state?.sessionId || t.discussionId || undefined,
                onlineStatus: t.onlineStatus,
                // NOTE: avatarDataURL intentionally omitted — base64 images are
                // too large for localStorage (50KB+ per tab). Avatars are re-fetched
                // from Hub when the tab is opened after restart.
                veSkillDescription: t.veSkillDescription,
                participants: t.participants,
                participantNames: t.participantNames,
                discussionId: t.discussionId,
            };
        });
        if (serialized.length === 0) {
            localStorage.removeItem(VE_TABS_STORAGE_KEY);
        } else {
            localStorage.setItem(VE_TABS_STORAGE_KEY, JSON.stringify(serialized));
        }
    } catch {
        // localStorage full or unavailable
    }
}

/** Load persisted VE tabs from localStorage.
 * Restored tabs will have their sessionId available, allowing the history loading
 * effect to fetch conversation history from the Hub on activation. */
function loadPersistedVETabs(): Array<{ tab: AITab; sessionId?: string }> {
    try {
        const raw = localStorage.getItem(VE_TABS_STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw) as Array<{
            id: string; type: string; title: string; veId: string;
            sessionId?: string; onlineStatus?: string; avatarDataURL?: string;
            veSkillDescription?: string; participants?: string[];
            participantNames?: Record<string, string>;
            discussionId?: string; readOnly?: boolean;
        }>;
        if (!Array.isArray(parsed)) return [];
        return parsed
            .filter(t => t.id && t.veId && !t.readOnly)
            .map(t => ({
                tab: {
                    id: t.id,
                    type: (t.type === "group" ? "group" : "ve") as AITabType,
                    title: t.title || t.veId,
                    veId: t.veId,
                    onlineStatus: (t.onlineStatus === "offline" ? "offline" : "online") as "online" | "offline",
                    veSkillDescription: t.veSkillDescription,
                    participants: t.participants,
                    participantNames: t.participantNames,
                    discussionId: t.discussionId || t.sessionId,
                    executionProfile: "assistant" as const,
                    closable: true,
                },
                sessionId: t.sessionId,
            }));
    } catch {
        return [];
    }
}

/**
 * Strip the "-<UnixNano>" suffix that task directories get at creation time
 * (tasks/<slug>-<UnixNano>). Only strips when the suffix is a long digit run,
 * matching the Go-side stripTaskDirTimestampSuffix heuristic.
 */
function stripTaskDirTimestampSuffix(name: string): string {
    const i = name.lastIndexOf("-");
    if (i > 0) {
        const suffix = name.slice(i + 1);
        if (suffix.length >= 10 && /^\d+$/.test(suffix)) {
            return name.slice(0, i);
        }
    }
    return name;
}

function projectDirDisplayName(projectPath: string): string {
    return stripTaskDirTimestampSuffix((projectPath || "").replace(/\\/g, "/").split("/").filter(Boolean).pop() || "");
}

/** A filesystem path used as a title. A sentence that merely cites a URL is not one. */
function looksLikeBareFilesystemPath(title: string): boolean {
    const text = title.trim();
    if (/^[A-Za-z]:[\\/]/.test(text) || text.startsWith("\\\\")) return true;
    if (/\s/.test(text)) return false;
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(text)) return false;
    if (text.startsWith("/")) return true;
    return text.includes("/") || text.includes("\\");
}

function pathTail(value: string): string {
    const parts = value.trim().replace(/\\/g, "/").split("/").filter(Boolean);
    return parts[parts.length - 1] || "";
}

/** A sentence or a long name. A lone path segment such as "v1" is not one. */
function isRicherTaskTitle(title: string): boolean {
    const text = title.trim();
    if (!text || text === "Task") return false;
    if (/\s/.test(text) || /[^\u0000-\u007f]/.test(text)) return true;
    return [...text].length > 16;
}

/**
 * Replace a peeled URL tail ("v1") or a raw directory slug when the task is
 * opened again with its real name. A short chosen name such as "notes" stays.
 */
function shouldReplaceCollapsedProjectTabTitle(current: string, incoming: string, projectPath: string): boolean {
    const next = incoming.trim();
    const prev = current.trim();
    if (!next || next === prev || !isRicherTaskTitle(next)) return false;
    if (looksLikeBareFilesystemPath(next) && next.length > 30) return false;
    if (!prev || prev === "Task") return true;
    const dir = projectDirDisplayName(projectPath);
    if (dir && prev === dir) return true;
    return (next.includes("/") || next.includes("\\")) && pathTail(next) === prev;
}

/**
 * Sanitize a project tab title for display. If the title looks like a raw
 * file path or a long internal task ID, extract a friendlier short name.
 * Prose that contains a URL stays intact — peeling `https://host/v1` down to
 * `v1` is not a task name.
 */
export function sanitizeProjectTabTitle(title: string, projectPath?: string): string {
    if (!title) return projectPath ? sanitizeProjectTabTitle(projectPath) : "Task";
    // If title looks like a task ID (task-<digits>), shorten it
    if (/^task-\d{10,}$/.test(title)) {
        return "Task " + title.slice(5, 13) + "\u2026";
    }
    // Only a bare filesystem path loses everything but its last segment.
    if (looksLikeBareFilesystemPath(title) && title.length > 30) {
        const segments = title.replace(/\\/g, "/").split("/").filter(Boolean);
        const last = segments[segments.length - 1] || title;
        return stripTaskDirTimestampSuffix(last.replace(/\/$/, ""));
    }
    return stripTaskDirTimestampSuffix(title);
}

// resolvedBackendTabTitle returns the sanitized backend title, or "" when the
// backend didn't resolve a real name (empty title, or a title that is just the
// task dir basename) — callers then keep the tab's existing title instead of
// overwriting it with a raw directory fallback.
function resolvedBackendTabTitle(title: string | undefined, normalizedPath: string): string {
    const rawTitle = String(title || "").trim();
    if (!rawTitle) return "";
    const sanitized = sanitizeProjectTabTitle(rawTitle, normalizedPath);
    const dirName = projectDirDisplayName(normalizedPath);
    return dirName && sanitized === dirName ? "" : sanitized;
}

/**
 * Hook managing the AI Assistant Panel tab system.
 * Handles tab creation, switching, closing, duplicate detection, and max limit.
 *
 * On mount, calls LoadProjectTabIndex() to restore Tab bar state from the backend
 * (more reliable than localStorage alone). Conversation history is NOT loaded
 * immediately — it's loaded on-demand when a Tab is activated.
 */
export function useAITabManager(options: UseAITabManagerOptions = {}): UseAITabManagerResult {
    const { maxVETabs = DEFAULT_MAX_VE_TABS } = options;

    // Use a ref to track the current state synchronously for createVETab/createGroupTab
    const tabStateRef = useRef<AIAssistantPanelTabState>(createInitialTabState(maxVETabs));
    const restoredProjectPathsRef = useRef<Set<string>>(new Set());
    const pendingProjectTabCloseByIDRef = useRef<Map<string, Promise<void>>>(new Map());
    const projectTabSessionReadyByIDRef = useRef<Map<string, Promise<void>>>(new Map());
    const registeredProjectTabSessionIdsRef = useRef<Set<string>>(new Set());
    const trackProjectTabSessionReady = (tabId: string, ready: Promise<unknown>) => {
        registeredProjectTabSessionIdsRef.current.add(tabId);
        const tracked = Promise.resolve(ready).then(
            (notice) => {
                // Go returns "" when the task is closed/invalid; the Wails binding
                // still resolves, so treat empty notice as a failed registration.
                if (isEmptyProjectTabSessionNotice(notice)) {
                    registeredProjectTabSessionIdsRef.current.delete(tabId);
                }
            },
            () => {
                registeredProjectTabSessionIdsRef.current.delete(tabId);
            },
        );
        projectTabSessionReadyByIDRef.current.set(tabId, tracked);
        void tracked.finally(() => {
            if (projectTabSessionReadyByIDRef.current.get(tabId) === tracked) {
                projectTabSessionReadyByIDRef.current.delete(tabId);
            }
        });
    };

    const [tabState, setTabState] = useState<AIAssistantPanelTabState>(() => {
        // Restore persisted project tabs from localStorage on mount (synchronous).
        // Backend tabs will be merged asynchronously via useEffect below.
        // Limit to 5 tabs to prevent tab bar overflow on startup.
        const initial = createInitialTabState(maxVETabs);
        const localCustomTitle = loadLocalTabCustomTitle();
        if (localCustomTitle) initial.tabs[0] = { ...initial.tabs[0], customTitle: localCustomTitle };
        const restored = loadPersistedProjectTabs();
        restoredProjectPathsRef.current = new Set(restored.map(t => normalizeProjectSessionPath(t.projectPath)).filter(Boolean));
        if (restored.length > 0) {
            initial.tabs = [...initial.tabs, ...restored.slice(0, 5)];
        }
        // Restore persisted VE (digital employee) tabs.
        // Their sessionId is preserved so history can be loaded from Hub on activation.
        const restoredVE = loadPersistedVETabs();
        if (restoredVE.length > 0) {
            initial.tabs = [...initial.tabs, ...restoredVE.slice(0, maxVETabs).map(v => v.tab)];
        }
        const restoredActiveTabId = loadPersistedActiveTabId();
        if (initial.tabs.some(tab => tab.id === restoredActiveTabId)) initial.activeTabId = restoredActiveTabId;
        tabStateRef.current = initial;
        return initial;
    });
    const [tabLimitError, setTabLimitError] = useState<string | null>(null);
    const [landedTranscriptEpoch, setLandedTranscriptEpoch] = useState(0);
    // Session files are read only after this render commits the merged tab list.
    // Starting the read inside the index callback sees the pre-merge list, so a
    // tab that exists only on the backend never loads until the user switches.
    const [backendIndexSettled, setBackendIndexSettled] = useState(false);

    // On mount, call LoadProjectTabIndex() to restore Tab bar state from backend.
    // This provides more reliable persistence than localStorage alone (survives
    // localStorage clears, works across different browser contexts, etc.).
    useEffect(() => {
        let cancelled = false;
        Promise.resolve().then(() => LoadProjectTabIndex()).then((entries: BackendTabIndexEntry[]) => {
            if (cancelled) return;
            if (!entries || !Array.isArray(entries)) {
                setBackendIndexSettled(true);
                return;
            }

            const backendActiveProjectPaths = new Set(
                entries
                    .filter(entry => entry && !entry.archived && !!entry.projectPath)
                    .map(entry => normalizeProjectSessionPath(entry.projectPath as string))
            );

            setTabState(prev => {
                const reconciledTabs = prev.tabs.filter(t =>
                    t.type !== "project"
                    || isACPMirrorTab(t)
                    || !t.projectPath
                    || backendActiveProjectPaths.has(normalizeProjectSessionPath(t.projectPath))
                    || !restoredProjectPathsRef.current.has(normalizeProjectSessionPath(t.projectPath))
                );

                // Merge backend tabs with existing tabs (localStorage may have already restored some).
                // Collapse legacy duplicate cloud tabs before adding backend entries.
                const dedupedReconciledTabs: AITab[] = [];
                const dedupedCloudTabIndex = new Map<string, number>();
                for (const tab of reconciledTabs) {
                    const cloudWorkspaceId = tab.type === 'project' && !isACPMirrorTab(tab)
                        ? String(tab.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(tab.projectPath)
                        : '';
                    if (!cloudWorkspaceId) {
                        dedupedReconciledTabs.push(tab);
                        continue;
                    }
                    const previousIndex = dedupedCloudTabIndex.get(cloudWorkspaceId);
                    if (previousIndex === undefined) {
                        dedupedCloudTabIndex.set(cloudWorkspaceId, dedupedReconciledTabs.length);
                        dedupedReconciledTabs.push(tab);
                    } else if (tab.id === prev.activeTabId) {
                        dedupedReconciledTabs[previousIndex] = tab;
                    }
                }
                const existingIds = new Set(dedupedReconciledTabs.map(t => t.id));
                const existingPaths = new Set(
                    dedupedReconciledTabs.filter(t => t.type === "project" && !isACPMirrorTab(t) && t.projectPath).map(t => normalizeProjectSessionPath(t.projectPath))
                );
                const backendTitlesByPath = new Map<string, string>();
                const backendTitlesById = new Map<string, string>();
				const backendEntriesByPath = new Map<string, BackendTabIndexEntry>();
				const backendEntriesById = new Map<string, BackendTabIndexEntry>();
				const backendEntriesByCloudWorkspaceId = new Map<string, BackendTabIndexEntry>();
                for (const entry of entries) {
                    if (!entry || entry.archived || !entry.projectPath) continue;
                    const normalizedPath = normalizeProjectSessionPath(entry.projectPath);
                    const title = resolvedBackendTabTitle(entry.title, normalizedPath);
                    if (title) {
                        backendTitlesByPath.set(normalizedPath, title);
                        if (entry.id) backendTitlesById.set(entry.id, title);
                    }
					backendEntriesByPath.set(normalizedPath, entry);
					if (entry.id) backendEntriesById.set(entry.id, entry);
					const cloudWorkspaceId = String(entry.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(normalizedPath);
					if (cloudWorkspaceId) backendEntriesByCloudWorkspaceId.set(cloudWorkspaceId, entry);
                }
                let titleChanged = false;
                const updatedReconciledTabs = dedupedReconciledTabs.map(tab => {
                    if (tab.type !== "project" || isACPMirrorTab(tab) || !tab.projectPath) return tab;
                    const normalizedPath = normalizeProjectSessionPath(tab.projectPath);
                    const tabCloudWorkspaceId = String(tab.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(normalizedPath);
                    const backendEntry = backendEntriesByPath.get(normalizedPath) || backendEntriesById.get(tab.id) || (tabCloudWorkspaceId ? backendEntriesByCloudWorkspaceId.get(tabCloudWorkspaceId) : undefined);
                    const canonicalProjectPath = backendEntry?.projectPath
                        ? normalizeProjectSessionPath(backendEntry.projectPath) || tab.projectPath
                        : tab.projectPath;
                    const backendTitle = backendTitlesByPath.get(normalizedPath)
                        || backendTitlesById.get(tab.id)
                        || (backendEntry ? resolvedBackendTabTitle(backendEntry.title, canonicalProjectPath) : "");
                    const agentMode = backendEntry?.agentMode === "remote_coding_dev"
                        ? "remote_coding_dev" as const
                        : (backendEntry?.agentMode === "coding_dev" ? "coding_dev" as const : tab.agentMode);
                    const remoteHost = String(backendEntry?.remoteHost || "").trim() || tab.remoteHost;
                    const remoteSafety = agentMode === "remote_coding_dev" && backendEntry?.remoteSafety === "diagnosis"
                        ? "diagnosis" as const
                        : tab.remoteSafety;
                    const executionProfile = executionProfileForProjectMode(agentMode);
                    const cloudWorkspaceId = String(backendEntry?.cloudWorkspaceId || tab.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(normalizedPath) || undefined;
                    const nextTitle = backendTitle || tab.title;
                    if (canonicalProjectPath === tab.projectPath && nextTitle === tab.title && cloudWorkspaceId === tab.cloudWorkspaceId && agentMode === tab.agentMode && remoteHost === tab.remoteHost && remoteSafety === tab.remoteSafety && executionProfile === tab.executionProfile) return tab;
                    titleChanged = true;
                    return { ...tab, projectPath: canonicalProjectPath, title: nextTitle, cloudWorkspaceId, agentMode, remoteHost, remoteSafety, executionProfile };
                });

                const newTabs: AITab[] = [];
                const existingCloudWorkspaceIds = new Set(
                    dedupedReconciledTabs
                        .filter(t => t.type === 'project' && !isACPMirrorTab(t))
                        .map(t => String(t.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(t.projectPath))
                        .filter(Boolean),
                );
                const addedCloudWorkspaceIds = new Set<string>();
                for (const entry of entries) {
                    if (!entry.id || !entry.projectPath) continue;
                    const normalizedPath = normalizeProjectSessionPath(entry.projectPath);
                    if (!normalizedPath) continue;
                    if (entry.archived) continue; // Don't restore archived tabs
                    const cloudWorkspaceId = String(entry.cloudWorkspaceId || '').trim() || cloudWorkspaceIdFromPath(normalizedPath);
                    // Skip if already present (by ID or projectPath)
                    if (existingIds.has(entry.id) || existingPaths.has(normalizedPath) || (cloudWorkspaceId && (existingCloudWorkspaceIds.has(cloudWorkspaceId) || addedCloudWorkspaceIds.has(cloudWorkspaceId)))) continue;
                    const agentMode = entry.agentMode === "remote_coding_dev"
                        ? "remote_coding_dev" as const
                        : (entry.agentMode === "coding_dev" ? "coding_dev" as const : undefined);
                    const remoteHost = String(entry.remoteHost || "").trim() || undefined;
                    const remoteSafety = agentMode === "remote_coding_dev" && entry.remoteSafety === "diagnosis"
                        ? "diagnosis" as const
                        : undefined;
                    const normalizedCloudWorkspaceId = cloudWorkspaceId || undefined;

                    newTabs.push({
                        id: entry.id,
                        type: "project" as AITabType,
                        title: sanitizeProjectTabTitle(entry.title || normalizedPath, normalizedPath),
                        projectPath: normalizedPath,
                        cloudWorkspaceId: normalizedCloudWorkspaceId,
                        agentMode,
                        remoteHost,
                        remoteSafety,
                        executionProfile: executionProfileForProjectMode(agentMode),
                        closable: true,
                    });
                    if (cloudWorkspaceId) addedCloudWorkspaceIds.add(cloudWorkspaceId);
                }

                // Respect max tab limit: at most 5 project tabs total on startup.
                const MAX_RESTORED_PROJECT_TABS = 5;
                const projectCount = updatedReconciledTabs.filter(t => t.type === "project").length;
                const available = MAX_RESTORED_PROJECT_TABS - projectCount;
                const toAdd = newTabs.slice(0, Math.max(0, available));
                if (toAdd.length === 0 && dedupedReconciledTabs.length === prev.tabs.length && !titleChanged) return prev;

                const next = {
                    ...prev,
                    tabs: [...updatedReconciledTabs, ...toAdd],
                    activeTabId: updatedReconciledTabs.some(t => t.id === prev.activeTabId) ? prev.activeTabId : "local",
                };
                tabStateRef.current = next;
                persistProjectTabs(next.tabs);
                persistVETabs(next.tabs, tabStatesRef.current);
                return next;
            });
            setBackendIndexSettled(true);
        }).catch(() => {
            // Backend not available — still read session files for tabs we already have.
            if (cancelled) return;
            setBackendIndexSettled(true);
        });
        return () => { cancelled = true; };
    }, []);

    // Keep ref in sync with state
    const updateTabState = useCallback((updater: (prev: AIAssistantPanelTabState) => AIAssistantPanelTabState) => {
        setTabState(prev => {
            const next = updater(prev);
            tabStateRef.current = next;
            // Persist project tabs only when the tab list actually changes.
            if (next.tabs !== prev.tabs) {
                persistProjectTabs(next.tabs);
                persistVETabs(next.tabs, tabStatesRef.current);
            }
            return next;
        });
    }, []);
    const lastPersistedActiveTabIdRef = useRef(tabState.activeTabId);
    useEffect(() => {
        if (tabState.activeTabId === lastPersistedActiveTabIdRef.current) return;
        lastPersistedActiveTabIdRef.current = tabState.activeTabId;
        try { localStorage.setItem(ACTIVE_TAB_STORAGE_KEY, tabState.activeTabId); } catch { }
    }, [tabState.activeTabId]);

    // Listen for VE online status changes and update tab onlineStatus accordingly.
    useEffect(() => {
        const unsub = EventsOn("ve:status_change", (data: any) => {
            // data may be a flat event or a Hub admin event with payload.employee.
            if (!data) return;
            const { ids, status } = veStatusEventInfo(data);
            if (status !== "online" && status !== "offline") return;
            if (ids.length === 0 || !status) return;

            updateTabState(prev => {
                const hasMatch = prev.tabs.some(t => (t.type === "ve" || (t.type === "group" && !!t.veId)) && ids.some(id => sameTabParticipantId(t.veId, id)) && t.onlineStatus !== status);
                if (!hasMatch) return prev;
                return {
                    ...prev,
                    tabs: prev.tabs.map(t =>
                        (t.type === "ve" || (t.type === "group" && !!t.veId)) && ids.some(id => sameTabParticipantId(t.veId, id)) ? { ...t, onlineStatus: status } : t
                    ),
                };
            });
        });
        return () => {
            if (typeof unsub === "function") unsub();
            else EventsOff("ve:status_change");
        };
    }, [updateTabState]);

    useEffect(() => {
        const handleRename = (data: any) => {
            const eventType = String(data?.type || data?.Type || "").trim();
            if (eventType && eventType !== "ve:discussion_rename") return;
            const { discussionId, topic } = discussionRenameEventInfo(data);
            if (!discussionId || !topic) return;
            updateTabState(prev => {
                let changed = false;
                const tabs = prev.tabs.map(tab => {
                    if (tab.type !== "group") return tab;
                    const tabDiscussionId = String(tab.discussionId || tab.id.replace(/^history-/, "")).trim();
                    if (tabDiscussionId !== discussionId || tab.groupTitle === topic) return tab;
                    changed = true;
                    return { ...tab, groupTitle: topic };
                });
                return changed ? { ...prev, tabs } : prev;
            });
        };
        const offRename = EventsOn("ve:discussion_rename", handleRename);
        const offAny = EventsOn("ve-event", handleRename);
        return () => {
            if (typeof offRename === "function") offRename();
            else EventsOff("ve:discussion_rename");
            if (typeof offAny === "function") offAny();
            else EventsOff("ve-event");
        };
    }, [updateTabState]);

    useEffect(() => {
        const handleTaskRename = (data: unknown) => {
            const { projectPath, title } = projectTaskRenameEventInfo(data);
            if (!projectPath || !title) return;
            updateTabState(prev => {
                let changed = false;
                const tabs = prev.tabs.map(tab => {
                    if (tab.type !== "project" || normalizeProjectSessionPath(tab.projectPath) !== projectPath || tab.title === title) return tab;
                    changed = true;
                    return { ...tab, title };
                });
                return changed ? { ...prev, tabs } : prev;
            });
        };
        const off = EventsOn(EVENT_PROJECT_TASK_RENAMED, handleTaskRename);
        return () => {
            if (typeof off === "function") off();
            else EventsOff(EVENT_PROJECT_TASK_RENAMED);
        };
    }, [updateTabState]);

    // Store tab states (history, scroll, input) keyed by tab ID
    const tabStatesRef = useRef<Map<string, AITabState>>(new Map());
    const historyPersistTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
    const dirtyTabIdsRef = useRef<Set<string>>(new Set());
    // Incremented before a tab is cleared. A queued read or debounce captures
    // its generation and must not write a pre-clear transcript afterwards.
    const historyGenerationByTabIdRef = useRef<Map<string, number>>(new Map());

    // On mount, hydrate tabStatesRef with persisted conversation histories.
    const hydratedRef = useRef(false);
    if (!hydratedRef.current) {
        hydratedRef.current = true;
        const histories = loadPersistedProjectTabHistories();
        const drafts = loadPersistedProjectTabDrafts();
        const tabIds = new Set([...Object.keys(histories), ...Object.keys(drafts)]);
        for (const tabId of tabIds) {
            const history = histories[tabId] || [];
            tabStatesRef.current.set(tabId, { history, scrollTop: 0, inputText: drafts[tabId] || "", lastActiveAt: 1 });
        }
        // Hydrate VE tab states with persisted sessionIds from the tabs already
        // restored in the useState initializer above. Use the structured result
        // from loadPersistedVETabs (already parsed once in useState) to get the
        // sessionId. We call loadPersistedVETabs() again (cheap synchronous
        // localStorage read, same data) to pair each tab with its sessionId.
        const restoredVEForHydration = loadPersistedVETabs();
        for (const { tab, sessionId } of restoredVEForHydration) {
            if (!sessionId) continue;
            if (!tabStatesRef.current.has(tab.id)) {
                tabStatesRef.current.set(tab.id, { history: [], scrollTop: 0, inputText: "", sessionId, lastActiveAt: 1 });
            } else {
                const existing = tabStatesRef.current.get(tab.id)!;
                if (!existing.sessionId) {
                    tabStatesRef.current.set(tab.id, { ...existing, sessionId });
                }
            }
        }
    }

    // Flush pending history to localStorage on page unload (app closing/restarting).
    // Also flush on visibilitychange (hidden) as a backup — in Wails/Tauri desktop
    // apps, beforeunload may not fire reliably when the window is closed.
    useEffect(() => {
        const flush = () => {
            persistProjectTabHistories(tabStatesRef.current, tabStateRef.current.tabs);
            persistVETabs(tabStateRef.current.tabs, tabStatesRef.current);
            // Also flush to backend session files for reliability
            const projectTabs = tabStateRef.current.tabs.filter(t => (t.type === "project" && t.projectPath && !isACPMirrorTab(t)) || t.type === "expert");
            for (const tab of projectTabs) {
                const state = tabStatesRef.current.get(tab.id);
                if (state && Array.isArray(state.history) && state.history.length > 0) {
                    const history = persistableProjectHistory(state.history);
                    saveProjectTabConversation(tab.id, history).catch(() => {});
                }
            }
        };
        const onVisibilityChange = () => {
            if (document.visibilityState === "hidden") flush();
        };
        window.addEventListener("beforeunload", flush);
        document.addEventListener("visibilitychange", onVisibilityChange);
        return () => {
            window.removeEventListener("beforeunload", flush);
            document.removeEventListener("visibilitychange", onVisibilityChange);
        };
    }, []);

    // Async hydration from backend session files (authoritative source).
    // localStorage provides instant UI on startup; backend files fill in data
    // that may have been lost when the process was killed without flushing.
    // Triggered after LoadProjectTabIndex merge completes (event-driven, not timer).
    // Any tab's session file can land in the same turn a click selects it,
    // while activeTabId on the ref still names the previous tab. The panel
    // paints only the tab that is actually on screen, and merges stored turns
    // under a view that already holds the new row.
    const noteActiveTranscriptLanded = useCallback((tabId: string) => {
        if (!tabId) return;
        setLandedTranscriptEpoch(epoch => epoch + 1);
    }, []);

    const backendTranscriptGeneration = useCallback((tabId: string) => {
        return historyGenerationByTabIdRef.current.get(tabId) || 0;
    }, []);

    const adoptBackendTranscript = useCallback((tabId: string, conversation: unknown, generationAtRequest: number): ChatMessage[] | null => {
        if ((historyGenerationByTabIdRef.current.get(tabId) || 0) !== generationAtRequest) return null;
        // A load that resolves after the tab closed (or its id was reused by a
        // reopen) must not paint into a different tab instance.
        if (!tabStateRef.current.tabs.some(tab => tab.id === tabId)) return null;
        if (!Array.isArray(conversation) || conversation.length === 0) {
            if (cacheHasConversation(tabStatesRef.current.get(tabId)?.history)) noteActiveTranscriptLanded(tabId);
            return [];
        }
        const existing = tabStatesRef.current.get(tabId);
        const history = persistableProjectHistory(conversation);
        if (history.length !== conversation.length) {
            saveProjectTabConversation(tabId, history).catch(() => {});
        }
        const merged = mergedBackendTranscript(existing?.history, conversation);
        tabStatesRef.current.set(tabId, {
            ...(existing || { scrollTop: 0, inputText: "" }),
            history: merged,
            lastActiveAt: Date.now(),
        });
        if (cacheHasConversation(merged)) noteActiveTranscriptLanded(tabId);
        return merged;
    }, [noteActiveTranscriptLanded]);

    const backendHydrationDoneRef = useRef(false);
    // One project-memory read per path while it is in flight. A startup tab and
    // a reopen that asks in the same turn must not consume two results.
    const projectMemoryFallbackByPathRef = useRef<Map<string, Promise<ChatMessage[]>>>(new Map());
    const loadProjectMemoryFallback = useCallback((projectPath: string): Promise<ChatMessage[]> => {
        const key = normalizeProjectSessionPath(projectPath);
        if (!key) return Promise.resolve([]);
        const existing = projectMemoryFallbackByPathRef.current.get(key);
        if (existing) return existing;
        const job = loadRestoredProjectConversationHistory(key).catch(() => [] as ChatMessage[]);
        projectMemoryFallbackByPathRef.current.set(key, job);
        // Drop the shared read after this turn. A startup hydrate and the
        // reopen that follows the empty session file ask a few tasks apart,
        // and both must see one result. The next activation can read again.
        void job.finally(() => {
            window.setTimeout(() => {
                if (projectMemoryFallbackByPathRef.current.get(key) === job) {
                    projectMemoryFallbackByPathRef.current.delete(key);
                }
            }, 0);
        });
        return job;
    }, []);
    const hydrateHistoriesFromBackend = useCallback(() => {
        if (backendHydrationDoneRef.current) return;
        backendHydrationDoneRef.current = true;
        // Expert tabs share the backend session-file persistence (keyed by tab id;
        // SaveProjectTabConversation/LoadProjectTabConversation tolerate tab ids
        // that were never registered via CreateProjectTabSession).
        const projectTabs = tabStateRef.current.tabs.filter(t => (t.type === "project" && !isACPMirrorTab(t)) || t.type === "expert");
        for (const tab of projectTabs) {
            const generationAtRequest = historyGenerationByTabIdRef.current.get(tab.id) || 0;
            // A tab still registering its session — e.g. a copied task whose
            // transcript lands inside CreateProjectTabSession — must not be
            // read before that write, or this hydrate sees an empty file and
            // saves the slim memory copy back over the seed. Wait for the
            // registration like the open-flow restore does; the tracker
            // resolves on failure too.
            void (projectTabSessionReadyByIDRef.current.get(tab.id) || Promise.resolve()).then(() =>
            loadProjectTabConversation(tab.id).then(async (conversation) => {
                const adopted = adoptBackendTranscript(tab.id, conversation, generationAtRequest);
                if (adopted === null) return;
                // A session file that has turns wins. Receipts and context cards
                // do not. Reopening the task already reads project memory in
                // that case; the first focus has to as well.
                if (hasRestorableProjectConversation(withoutProjectContextMessages(adopted))) return;
                if (tab.type !== "project" || !tab.projectPath) return;
                if (cacheHasConversation(tabStatesRef.current.get(tab.id)?.history)) return;
                const restored = await loadProjectMemoryFallback(tab.projectPath);
                if ((historyGenerationByTabIdRef.current.get(tab.id) || 0) !== generationAtRequest) return;
                if (!tabStateRef.current.tabs.some(open => open.id === tab.id && open.type === "project")) return;
                if (restored.length === 0) {
                    if (cacheHasConversation(tabStatesRef.current.get(tab.id)?.history)) noteActiveTranscriptLanded(tab.id);
                    return;
                }
                // Keep every restored turn. The session-file adopt windows to
                // the hot suffix because those earlier turns are already archived.
                const existing = tabStatesRef.current.get(tab.id);
                const merged = mergeLoadedTranscript(existing?.history, restored);
                tabStatesRef.current.set(tab.id, {
                    ...(existing || { scrollTop: 0, inputText: "" }),
                    history: merged,
                    lastActiveAt: Date.now(),
                });
                if (cacheHasConversation(merged)) noteActiveTranscriptLanded(tab.id);
            }).catch(() => {}));
        }
    }, [adoptBackendTranscript, loadProjectMemoryFallback, noteActiveTranscriptLanded]);
    useEffect(() => {
        if (!backendIndexSettled) return;
        hydrateHistoriesFromBackend();
    }, [backendIndexSettled, hydrateHistoriesFromBackend]);

    const activeTab = tabState.tabs.find(t => t.id === tabState.activeTabId) || tabState.tabs[0];

    const activateTab = useCallback((tabId: string) => {
        updateTabState(prev => {
            if (!prev.tabs.some(t => t.id === tabId)) return prev;
            if (prev.activeTabId === tabId) return prev;
            return { ...prev, activeTabId: tabId };
        });
        // Track lastActiveAt for overflow sorting
        const existing = tabStatesRef.current.get(tabId);
        if (existing) {
            existing.lastActiveAt = Date.now();
        } else {
            tabStatesRef.current.set(tabId, { history: [], scrollTop: 0, inputText: "", lastActiveAt: Date.now() });
        }
    }, [updateTabState]);

    const createVETab = useCallback((veId: string, veName: string, sessionId?: string, onlineStatus?: "online" | "offline", avatarDataURL?: string, veSkillDescription?: string, options: CreateVETabOptions = {}): AITab | null => {
        const prev = tabStateRef.current;
        const canonicalVEId = String(veId || "").trim();
        if (!canonicalVEId) return null;
        const safeAvatar = safeAvatarDataURL(avatarDataURL);
        const normalizedSkillDescription = String(veSkillDescription || "").trim();

        const canonicalTabId = canonicalVETabId(canonicalVEId);

        // Check for duplicate: if a tab with same veId exists, activate it.
        // A VE tab may already have been upgraded to a live group tab, so include both.
        let existing = prev.tabs.find(t => t.id === canonicalTabId && isVEIdentityTab(t, canonicalVEId))
            || prev.tabs.find(t => isVEIdentityTab(t, canonicalVEId));
        if (existing) {
            const identityTabs = prev.tabs.filter(t => isVEIdentityTab(t, canonicalVEId));
            let existingTab = existing;
            if (options.allowIdentityReuse === false && sessionId) {
                const matchingSessionTab = identityTabs.find(t => {
                    const state = tabStatesRef.current.get(t.id);
                    return String(state?.sessionId || state?.discussionId || t.discussionId || "").trim() === sessionId;
                });
                if (!matchingSessionTab) return null;
                existingTab = matchingSessionTab;
            }
            const saved = tabStatesRef.current.get(existingTab.id) || { history: [], scrollTop: 0, inputText: "" };
            const shouldPromoteHistoryGroup = isSingleParticipantGroupForVE(existingTab, canonicalVEId);
            const targetTabId = shouldPromoteHistoryGroup ? canonicalTabId : existingTab.id;
            let nextSaved: AITabState = {
                ...saved,
                ...(sessionId ? { sessionId } : {}),
                lastActiveAt: Date.now(),
            };
            for (const duplicate of identityTabs) {
                if (duplicate.id === existingTab.id) continue;
                nextSaved = mergeTabStateForIdentity(nextSaved, tabStatesRef.current.get(duplicate.id));
                tabStatesRef.current.delete(duplicate.id);
            }
            tabStatesRef.current.set(targetTabId, nextSaved);
            if (targetTabId !== existingTab.id) tabStatesRef.current.delete(existingTab.id);
            const updated: AITab = shouldPromoteHistoryGroup
                ? {
                    ...existingTab,
                    id: targetTabId,
                    title: veName || existingTab.title,
                    veId: canonicalVEId,
                    participants: existingTab.participants?.length ? existingTab.participants : [canonicalVEId],
                    participantNames: veName ? { ...(existingTab.participantNames || {}), [canonicalVEId]: veName } : existingTab.participantNames,
                    onlineStatus: onlineStatus || existingTab.onlineStatus || "online",
                    avatarDataURL: safeAvatar || existingTab.avatarDataURL,
                    veSkillDescription: normalizedSkillDescription || existingTab.veSkillDescription,
                    readOnly: false,
                }
                : isLiveVETab(existingTab) && (onlineStatus || safeAvatar || normalizedSkillDescription)
                    ? {
                        ...existingTab,
                        ...(onlineStatus ? { onlineStatus } : {}),
                        ...(safeAvatar ? { avatarDataURL: safeAvatar } : {}),
                        ...(normalizedSkillDescription ? { veSkillDescription: normalizedSkillDescription } : {}),
                    }
                    : existingTab;
            updateTabState(() => ({
                ...prev,
                tabs: prev.tabs
                    .filter(t => t.id === existingTab.id || (t.id !== targetTabId && !identityTabs.some(duplicate => duplicate.id === t.id)))
                    .map(t => t.id === existingTab.id ? updated : t),
                activeTabId: targetTabId,
            }));
            return updated;
        }

        // Check max VE tab limit
        const veTabCount = prev.tabs.filter(isLiveVETab).length;
        if (veTabCount >= prev.maxVETabs) {
            setTabLimitError(`Digital employee tab limit reached (max ${prev.maxVETabs})`);
            return null;
        }

        // Create new tab
        const newTab: AITab = {
            id: canonicalTabId,
            type: "ve",
            title: veName,
            veId: canonicalVEId,
            onlineStatus: onlineStatus || "online",
            executionProfile: "assistant",
            avatarDataURL: safeAvatar,
            veSkillDescription: normalizedSkillDescription || undefined,
            closable: true,
        };
        const cachedState = tabStatesRef.current.get(newTab.id);
        tabStatesRef.current.set(newTab.id, {
            history: [],
            scrollTop: 0,
            inputText: "",
            ...cachedState,
            ...(sessionId ? { sessionId } : {}),
            lastActiveAt: Date.now(),
        });

        updateTabState(() => ({
            ...prev,
            tabs: [...prev.tabs, newTab],
            activeTabId: newTab.id,
        }));

        return newTab;
    }, [updateTabState]);

    const createGroupTab = useCallback((id: string, title: string, participants: string[], options: CreateGroupTabOptions = {}): AITab | null => {
        const prev = tabStateRef.current;

        // Check for duplicate and refresh authoritative metadata.
        const existing = prev.tabs.find(t => t.id === id);
        if (existing) {
            const requestedGroupTitle = stringsOrUndefined(options.groupTitle);
            const updated: AITab = {
                ...existing,
                title,
                groupTitle: requestedGroupTitle || existing.groupTitle,
                participants,
                discussionId: options.discussionId ?? existing.discussionId,
                readOnly: options.readOnly ?? existing.readOnly,
                role: options.role ?? existing.role,
                participantNames: options.participantNames
                    ? { ...(existing.participantNames || {}), ...options.participantNames }
                    : existing.participantNames,
            };
            updateTabState(() => ({
                ...prev,
                tabs: prev.tabs.map(t => t.id === id ? updated : t),
                activeTabId: existing.id,
            }));
            return updated;
        }

        const newTab: AITab = {
            id,
            type: "group",
            title,
            groupTitle: stringsOrUndefined(options.groupTitle),
            participants,
            discussionId: options.discussionId,
            readOnly: options.readOnly,
            role: options.role,
            participantNames: options.participantNames,
            executionProfile: "assistant",
            closable: true,
        };

        updateTabState(() => ({
            ...prev,
            tabs: [...prev.tabs, newTab],
            activeTabId: newTab.id,
        }));

        return newTab;
    }, [updateTabState]);

    const createProjectTab = useCallback((projectPath: string, taskTitle: string, options?: CreateProjectTabOptions): AITab | null => {
        projectPath = normalizeProjectSessionPath(projectPath);
        if (!projectPath) return null;
        const prev = tabStateRef.current;

        // Check for duplicate: if a tab with same projectPath exists, activate it.
        // When resuming a pure coding task, always re-apply agentMode/remoteHost from
        // the open request so a stale tab without coding mode is restored correctly.
        const sessionKey = String(options?.sessionKey || "").trim();
        // Derive the workspace identity from the cache path when the caller did
        // not pass one; otherwise the same workspace opened via a different path
        // (renamed/re-mounted cache) spawns duplicate tabs.
        const cloudWorkspaceId = String(options?.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(projectPath);
        const fileWorkspaceId = String(options?.fileWorkspaceId || "").trim();
        const existing = sessionKey
            ? prev.tabs.find(t => t.type === "project" && t.sessionKey === sessionKey)
            : cloudWorkspaceId
                ? prev.tabs.find(t => t.type === "project" && (String(t.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(t.projectPath)) === cloudWorkspaceId)
                    || prev.tabs.find(t => t.type === "project" && normalizeProjectSessionPath(t.projectPath) === projectPath)
            : prev.tabs.find(t => t.type === "project" && normalizeProjectSessionPath(t.projectPath) === projectPath);
        if (existing) {
            // Activation is a focus-only intent. A task row can still carry an
            // older cache path, so never rebind a live tab to that stale path
            // while merely switching focus.
            const effectiveProjectPath = options?.openIntent === "activate" ? (existing.projectPath || projectPath) : projectPath;
            if (!sessionKey && !registeredProjectTabSessionIdsRef.current.has(existing.id)) {
                trackProjectTabSessionReady(existing.id, CreateProjectTabSession(existing.id, effectiveProjectPath));
            }
            const nextAgentMode = options?.agentMode ?? existing.agentMode;
            const nextCloudWorkspaceId = cloudWorkspaceId || existing.cloudWorkspaceId;
            const nextFileWorkspaceId = fileWorkspaceId || existing.fileWorkspaceId;
            const nextRemoteHost = options?.remoteHost ?? existing.remoteHost;
            const nextRemoteSafety = options?.remoteSafety ?? existing.remoteSafety;
            const nextNeedsReconnect = options?.remoteNeedsReconnect ?? existing.remoteNeedsReconnect;
            const modeChanged = nextAgentMode !== existing.agentMode;
            const hostChanged = nextRemoteHost !== existing.remoteHost;
            const safetyChanged = nextRemoteSafety !== existing.remoteSafety;
            const reconnectChanged = nextNeedsReconnect !== existing.remoteNeedsReconnect;
            const cloudIdentityChanged = nextCloudWorkspaceId !== existing.cloudWorkspaceId;
            const fileWorkspaceChanged = nextFileWorkspaceId !== existing.fileWorkspaceId;
            const pathChanged = existing.projectPath !== effectiveProjectPath;
            const incomingTitle = String(taskTitle || "").trim() ? sanitizeProjectTabTitle(taskTitle, effectiveProjectPath) : "";
            const titleChanged = shouldReplaceCollapsedProjectTabTitle(existing.title, incomingTitle, effectiveProjectPath);
            const nextExpert = mergeProjectExpert(existing, options);
            const expertChanged = nextExpert.expertId !== existing.expertId
                || nextExpert.expertName !== existing.expertName
                || nextExpert.expertIcon !== existing.expertIcon;
            if (modeChanged || hostChanged || safetyChanged || reconnectChanged || cloudIdentityChanged || fileWorkspaceChanged || pathChanged || titleChanged || expertChanged) {
                const patched = { ...existing, projectPath: effectiveProjectPath, title: titleChanged ? incomingTitle : existing.title, cloudWorkspaceId: nextCloudWorkspaceId, fileWorkspaceId: nextFileWorkspaceId || undefined, agentMode: nextAgentMode, remoteHost: nextRemoteHost, remoteSafety: nextRemoteSafety, remoteNeedsReconnect: nextNeedsReconnect, executionProfile: executionProfileForProjectMode(nextAgentMode), ...nextExpert };
                const existingState = tabStatesRef.current.get(existing.id);
                if (existingState) existingState.projectPath = effectiveProjectPath;
                updateTabState(() => ({
                    ...prev,
                    activeTabId: focusedTabId(prev.activeTabId, existing.id, options?.focus),
                    tabs: prev.tabs.map(t => t.id === existing.id ? patched : t),
                }));
                return patched;
            }
            const nextActiveTabId = focusedTabId(prev.activeTabId, existing.id, options?.focus);
            if (nextActiveTabId !== prev.activeTabId) {
                updateTabState(() => ({ ...prev, activeTabId: nextActiveTabId }));
            }
            return existing;
        }

        // Check limit: project tab count ≤ maxVETabs
        const projectTabCount = prev.tabs.filter(t => t.type === "project").length;
        if (projectTabCount >= prev.maxVETabs) {
            setTabLimitError(`Project tab limit reached (max ${prev.maxVETabs})`);
            return null;
        }

        // Generate deterministic tab ID from projectPath
        const tabId = sessionKey ? `acp-${simpleHash(sessionKey)}` : cloudWorkspaceId ? `cws-${simpleHash(cloudWorkspaceId)}` : `proj-${simpleHash(projectPath)}`;

        // Create tab with type="project"
        const newTab: AITab = {
            id: tabId,
            type: "project",
            title: sanitizeProjectTabTitle(taskTitle, projectPath),
            projectPath,
            cloudWorkspaceId: cloudWorkspaceId || undefined,
            fileWorkspaceId: fileWorkspaceId || undefined,
            sessionKey: sessionKey || undefined,
            agentMode: options?.agentMode,
            remoteHost: options?.remoteHost,
            remoteSafety: options?.remoteSafety,
            remoteNeedsReconnect: options?.remoteNeedsReconnect,
            executionProfile: executionProfileForProjectMode(options?.agentMode),
            ...projectExpertStamp(options),
            closable: true,
        };
        restoredProjectPathsRef.current.delete(projectPath);

        // Initialize tab state — preserve any history already hydrated from
        // localStorage (e.g., the tab was persisted in a previous session but
        // removed from the tab list during backend reconciliation, and now is
        // being re-opened from task management). Only set empty history if there is
        // truly no prior state for this tabId.
        const existingHydratedState = sessionKey ? undefined : tabStatesRef.current.get(tabId);
        if (!existingHydratedState || !Array.isArray(existingHydratedState.history) || existingHydratedState.history.length === 0) {
            tabStatesRef.current.set(tabId, {
                history: [],
                scrollTop: 0,
                inputText: "",
                projectPath,
                lastActiveAt: Date.now(),
            });
        } else {
            // Keep existing history, just update metadata
            existingHydratedState.projectPath = projectPath;
            existingHydratedState.lastActiveAt = Date.now();
        }

        // Register the tab session with the backend. This is the SINGLE place
        // where tab→projectPath mapping is established. All code paths that
        // create a project tab (task management open, fork, pending open) go
        // through this function, so the backend always knows about the tab.
        // Fire-and-forget: session may already exist (idempotent on backend).
        // If this deterministic tab id was closed moments ago, serialize the
        // create after close so a late close cannot archive a reopened task.
        const pendingClose = pendingProjectTabCloseByIDRef.current.get(tabId);
        const register = () => {
            // ACP owns an isolated session. Registering that mirror as a
            // path-owned project session would share its history and
            // cancellation with the task. A path-owned key is the task
            // itself: the MCP host uses desktop-user:<task>. Registration
            // publishes that task's working_dir tag, which is the directory
            // the header reads.
            if (isACPAssistantSessionKey(sessionKey)) {
                options?.onSessionReady?.(newTab);
                return Promise.resolve();
            }
            return CreateProjectTabSession(tabId, projectPath).then((notice) => {
                if (!isEmptyProjectTabSessionNotice(notice)) options?.onSessionReady?.(newTab);
                // The tracker treats an empty notice as a failed registration.
                // Dropping it here made that failure look successful, so the
                // next open never tried again.
                return notice;
            });
        };
        trackProjectTabSessionReady(tabId, pendingClose ? pendingClose.catch(() => {}).then<unknown>(() => register()) : register());

        // Add tab and auto-activate
        updateTabState(() => ({
            ...prev,
            tabs: [...prev.tabs, newTab],
            activeTabId: focusedTabId(prev.activeTabId, newTab.id, options?.focus),
        }));

        return newTab;
    }, [updateTabState]);

    const waitForProjectTabSession = useCallback((tabId: string) => {
        return projectTabSessionReadyByIDRef.current.get(tabId) ?? Promise.resolve();
    }, []);

    const createExpertTab = useCallback((expert: ExpertDefinition, task?: { projectPath?: string; relativePath?: string; title?: string }, options?: { focus?: boolean }): AITab | null => {
        const expertId = String(expert?.id || "").trim();
        if (!expertId) return null;
        const projectPath = String(task?.projectPath || "").trim() || undefined;
        const latexRelativePath = String(task?.relativePath || "").trim() || undefined;
        const prev = tabStateRef.current;
        const tabId = expertTabId(expertId);
        // The tab title is the task's instruction. The expert name is the
        // persona, and using it as the title makes every task of that expert
        // look like the same row.
        const expertLabel = String(expert?.name || "").trim() || expertId;
        const instructionTitle = String(task?.title || "").trim();
        // An instruction title stays on a task-bound tab. A pure expert tab
        // still follows a rename of the expert itself.
        const titleFor = (current?: { title?: string; projectPath?: string }) => {
            if (instructionTitle) return instructionTitle;
            const currentTitle = String(current?.title || "").trim();
            const currentPath = String(current?.projectPath || "").trim();
            const sameTask = !projectPath || !currentPath
                || normalizeProjectSessionPath(projectPath) === normalizeProjectSessionPath(currentPath);
            const bound = String(projectPath || currentPath).trim();
            if (sameTask && bound && currentTitle && currentTitle !== expertId && currentTitle !== expertLabel) return currentTitle;
            return expertLabel;
        };
        const icon = String(expert?.icon || "").trim() || undefined;
        const description = String(expert?.description || "").trim() || undefined;

        // Deduplicate: an already-open expert tab is refreshed and activated.
        const existing = prev.tabs.find(t => t.id === tabId)
            || prev.tabs.find(t => t.type === "expert" && t.expertId === expertId);
        const title = titleFor(existing);
        if (existing) {
            const saved = tabStatesRef.current.get(existing.id);
            if (saved) {
                saved.lastActiveAt = Date.now();
            } else {
                tabStatesRef.current.set(existing.id, { history: [], scrollTop: 0, inputText: "", lastActiveAt: Date.now() });
            }
        } else {
            // Expert tabs count toward the same cap as project tabs (maxVETabs).
            const expertTabCount = prev.tabs.filter(t => t.type === "expert").length;
            if (expertTabCount >= prev.maxVETabs) {
                setTabLimitError(`Expert tab limit reached (max ${prev.maxVETabs})`);
                return null;
            }
            const cachedState = tabStatesRef.current.get(tabId);
            tabStatesRef.current.set(tabId, {
                history: [],
                scrollTop: 0,
                inputText: "",
                ...cachedState,
                lastActiveAt: Date.now(),
            });
        }

        const newTab: AITab = {
            id: tabId,
            type: "expert",
            title,
            expertId,
            expertName: expertLabel,
            expertIcon: icon,
            expertDescription: description,
            projectPath,
            latexRelativePath,
            executionProfile: "assistant",
            closable: true,
        };

        // Patch whatever state is current. A snapshot taken at the start of
        // this call drops a clear that was queued in the same turn (the
        // previous book's reset), and the first message then still sees that
        // book. The ref is written immediately because that message is sent
        // before React renders.
        const applyExpertTab = (state: AIAssistantPanelTabState): AIAssistantPanelTabState => {
            const current = state.tabs.find(t => t.id === tabId)
                || state.tabs.find(t => t.type === "expert" && t.expertId === expertId);
            const boundPath = projectPath || current?.projectPath;
            const boundLatex = latexRelativePath || current?.latexRelativePath;
            const nextTitle = titleFor(current);
            const nextTab: AITab = current
                ? {
                    ...current,
                    title: nextTitle,
                    expertId,
                    expertName: expertLabel || current.expertName,
                    expertIcon: icon || current.expertIcon,
                    expertDescription: description || current.expertDescription,
                    projectPath: boundPath,
                    latexRelativePath: boundLatex,
                }
                : { ...newTab, projectPath: boundPath, latexRelativePath: boundLatex };
            const tabs = current
                ? state.tabs.map(t => t.id === current.id ? nextTab : t)
                : [...state.tabs, nextTab];
            return {
                ...state,
                tabs,
                activeTabId: focusedTabId(state.activeTabId, nextTab.id, options?.focus),
            };
        };
        tabStateRef.current = applyExpertTab(tabStateRef.current);
        updateTabState(current => {
            const merged = applyExpertTab(current);
            tabStateRef.current = merged;
            return merged;
        });
        return tabStateRef.current.tabs.find(t => t.id === tabId) || newTab;
    }, [updateTabState]);

    // Flush a tab's pending conversation to the backend session file
    // immediately. closeTab uses this so a tab closed inside the 500ms
    // debounce window does not lose its unflushed tail — the debounced flush
    // only writes tabs that are still open.
    const flushDirtyTabConversationNow = useCallback((tabId: string) => {
        if (!dirtyTabIdsRef.current.has(tabId)) return;
        dirtyTabIdsRef.current.delete(tabId);
        const generation = historyGenerationByTabIdRef.current.get(tabId) || 0;
        const state = tabStatesRef.current.get(tabId);
        if (state && Array.isArray(state.history) && state.history.length > 0) {
            const history = persistableProjectHistory(state.history);
            if ((historyGenerationByTabIdRef.current.get(tabId) || 0) === generation) {
                saveProjectTabConversation(tabId, history).catch(() => {});
            }
        }
    }, []);

    const isSidebarTaskTab = (tab: AITab): boolean => (
        (tab.type === "project" && !!tab.projectPath && !isACPMirrorTab(tab))
        || (tab.type === "expert" && !!tab.expertId)
    );
    const mostRecentOpenTaskTabId = (tabs: AITab[], exclude: Set<string>): string | null => {
        const candidates = tabs.filter(tab => !exclude.has(tab.id) && tab.closable && isSidebarTaskTab(tab));
        if (candidates.length === 0) return null;
        return candidates.slice().sort((a, b) => {
            const delta = (tabStatesRef.current.get(b.id)?.lastActiveAt || 0) - (tabStatesRef.current.get(a.id)?.lastActiveAt || 0);
            if (delta !== 0) return delta;
            return tabs.indexOf(b) - tabs.indexOf(a);
        })[0].id;
    };
    const openNewTaskGuide = () => {
        window.dispatchEvent(new CustomEvent(EVENT_OPEN_NEW_TASK_WIZARD));
    };
    const closeTab = useCallback((tabId: string, options?: { suppressNewTaskGuide?: boolean }) => {
        const prev = tabStateRef.current;
        const tab = prev.tabs.find(t => t.id === tabId);
        if (!tab || !tab.closable) return;

        // Invalidate any in-flight transcript load for this tab instance so a
        // late response cannot adopt after close or into a reused tab id.
        historyGenerationByTabIdRef.current.set(tabId, (historyGenerationByTabIdRef.current.get(tabId) || 0) + 1);

        flushDirtyTabConversationNow(tabId);

        // Release a closed tab's runtime workdir. Project tabs also archive
        // their backend index entry; expert tabs only need the private
        // runtime binding cleared (their session file remains resumable).
        if ((tab.type === "project" && !tab.sessionKey) || tab.type === "expert") {
            registeredProjectTabSessionIdsRef.current.delete(tabId);
            projectTabSessionReadyByIDRef.current.delete(tabId);
            const closePromise = Promise.resolve()
                .then(() => CloseAssistantTabSession(tabId))
                .catch(() => {})
                .then(() => undefined);
            pendingProjectTabCloseByIDRef.current.set(tabId, closePromise);
            closePromise.finally(() => {
                if (pendingProjectTabCloseByIDRef.current.get(tabId) === closePromise) {
                    pendingProjectTabCloseByIDRef.current.delete(tabId);
                }
            });
        }

        const closedWasActive = prev.activeTabId === tabId;
        const nextActiveId = closedWasActive
            ? (mostRecentOpenTaskTabId(prev.tabs, new Set([tabId])) || "local")
            : prev.activeTabId;
        const next = {
            ...prev,
            tabs: prev.tabs.filter(t => t.id !== tabId),
            activeTabId: nextActiveId,
        };
        // Commit before the React update so a create in this same turn sees the freed slot.
        tabStateRef.current = next;
        updateTabState(() => next);
        // Only leaving a sidebar task with nothing else open should cover the
        // local page. Closing a chat tab still returns to whatever was there.
        // Idle switches close the covered task and then focus the destination.
        // Raising the guide here paints 新建任务 back over that destination.
        if (closedWasActive && nextActiveId === "local" && isSidebarTaskTab(tab) && !options?.suppressNewTaskGuide) openNewTaskGuide();
        // LRU eviction: prevent unbounded memory growth from cached closed tab states.
        const openTabIds = new Set(next.tabs.map(t => t.id));
        evictClosedTabStates(tabStatesRef.current, openTabIds, "proj-", 32);
        evictClosedTabStates(tabStatesRef.current, openTabIds, "cws-", 32);
        evictClosedTabStates(tabStatesRef.current, openTabIds, "ve-", 32);
        evictClosedTabStates(tabStatesRef.current, openTabIds, "history-", 32);
        evictClosedTabStates(tabStatesRef.current, openTabIds, "group-", 32);
        evictClosedTabStates(tabStatesRef.current, openTabIds, "expert-", 32);
    }, [flushDirtyTabConversationNow, updateTabState]);

    const discardProjectTabsById = useCallback((deletedIDs: Set<string>) => {
        if (deletedIDs.size === 0) return;
        const current = tabStateRef.current;
        for (const tabID of deletedIDs) {
            historyGenerationByTabIdRef.current.set(tabID, (historyGenerationByTabIdRef.current.get(tabID) || 0) + 1);
            tabStatesRef.current.delete(tabID);
            dirtyTabIdsRef.current.delete(tabID);
            pendingProjectTabCloseByIDRef.current.delete(tabID);
            registeredProjectTabSessionIdsRef.current.delete(tabID);
            projectTabSessionReadyByIDRef.current.delete(tabID);
            forgetProjectTabConversationSyncState(tabID);
        }
        const activeDeleted = deletedIDs.has(current.activeTabId);
        const nextActiveId = activeDeleted
            ? (mostRecentOpenTaskTabId(current.tabs, deletedIDs) || "local")
            : current.activeTabId;
        const next = {
            ...current,
            tabs: current.tabs.filter(tab => !deletedIDs.has(tab.id)),
            activeTabId: nextActiveId,
        };
        tabStateRef.current = next;
        updateTabState(() => next);
        if (activeDeleted && nextActiveId === "local") openNewTaskGuide();
        // Closed tabs normally retain a local history cache; deletion must not.
        persistProjectTabHistories(tabStatesRef.current, next.tabs);
    }, [updateTabState]);

    const discardDeletedProjectTabs = useCallback((projectPath: string) => {
        const normalizedPath = normalizeProjectSessionPath(projectPath);
        if (!normalizedPath) return;
        // Live cloud tabs may sit on a cache path; also match by workspace id.
        const wsId = cloudWorkspaceIdFromPath(normalizedPath);
        const current = tabStateRef.current;
        const deletedTabIDs = current.tabs
            .filter(tab => tab.type === "project" && (normalizeProjectSessionPath(tab.projectPath) === normalizedPath
                || (!!wsId && (String(tab.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(tab.projectPath)) === wsId)))
            .map(tab => tab.id);
        if (deletedTabIDs.length === 0) return;
        discardProjectTabsById(new Set(deletedTabIDs));
    }, [discardProjectTabsById]);

    // Orphan-tab reconcile: a project tab whose task row is gone (deleted or
    // hidden while the GUI was not listening, tag drift, etc.) must not linger
    // in the AI panel task switcher — otherwise it disagrees with the sidebar
    // task list. A tab is claimed by ANY task-list row (by path or cloud
    // workspace id), not only sidebar-visible ones: a row hidden by
    // has_output=false is a sidebar-view decision, not evidence of deletion.
    // Reaping uses closeTab semantics (backend session closed, history cache
    // retained and resumable) rather than deletion-grade cleanup, so a false
    // positive costs a closable tab, not the transcript. The caller re-runs
    // this whenever the task list or the tabs change; a tab is reaped only
    // after staying unclaimed for a grace window, so a freshly opened tab
    // whose task row has not landed in the list yet is never reaped early.
    const orphanProjectTabSinceRef = useRef(new Map<string, number>());
    const orphanProjectTabTimerRef = useRef(0);
    const orphanProjectTabTasksRef = useRef<TaskManagementItem[]>([]);
    const discardOrphanProjectTabs = useCallback((tasks: TaskManagementItem[]) => {
        orphanProjectTabTasksRef.current = tasks;
        const current = tabStateRef.current;
        const orphanIDs: string[] = [];
        for (const tab of current.tabs) {
            if (tab.type !== "project" || isACPMirrorTab(tab) || !tab.projectPath || !tab.closable) continue;
            const tabPath = normalizeProjectSessionPath(tab.projectPath);
            const tabWsId = String(tab.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(tab.projectPath);
            const claimed = tasks.some(task => {
                const taskPath = normalizeProjectSessionPath(String(task.project_path || ""));
                if (taskPath && taskPath === tabPath) return true;
                // A copy shares the workspace id but not the source chat tab.
                if (isExplicitTaskCopy(task.tags)) return false;
                const wsId = cloudWorkspaceIdFromTaskFields(task);
                return !!wsId && !!tabWsId && wsId === tabWsId;
            });
            if (!claimed) orphanIDs.push(tab.id);
        }
        const since = orphanProjectTabSinceRef.current;
        // Forget tabs that are claimed again or already gone.
        for (const id of Array.from(since.keys())) {
            if (!orphanIDs.includes(id)) since.delete(id);
        }
        const now = Date.now();
        const due: string[] = [];
        let nextDueIn = Infinity;
        for (const id of orphanIDs) {
            const first = since.get(id);
            if (first === undefined) {
                since.set(id, now);
                nextDueIn = Math.min(nextDueIn, ORPHAN_PROJECT_TAB_GRACE_MS);
                continue;
            }
            const elapsed = now - first;
            if (elapsed >= ORPHAN_PROJECT_TAB_GRACE_MS) due.push(id);
            else nextDueIn = Math.min(nextDueIn, ORPHAN_PROJECT_TAB_GRACE_MS - elapsed);
        }
        if (orphanProjectTabTimerRef.current) {
            window.clearTimeout(orphanProjectTabTimerRef.current);
            orphanProjectTabTimerRef.current = 0;
        }
        if (nextDueIn < Infinity) {
            orphanProjectTabTimerRef.current = window.setTimeout(() => {
                orphanProjectTabTimerRef.current = 0;
                discardOrphanProjectTabs(orphanProjectTabTasksRef.current);
            }, nextDueIn);
        }
        if (due.length > 0) {
            for (const id of due) since.delete(id);
            // Reap with close semantics, not deletion: the backend session is
            // released but the closed-tab history cache stays resumable, so a
            // false positive costs a tab the user can reopen, not a transcript.
            for (const id of due) closeTab(id);
        }
    }, [closeTab]);
    useEffect(() => () => {
        if (orphanProjectTabTimerRef.current) {
            window.clearTimeout(orphanProjectTabTimerRef.current);
            orphanProjectTabTimerRef.current = 0;
        }
    }, []);
    const discardDeletedExpertTabs = useCallback((expertId: string, options?: { keepBackendSession?: boolean }) => {
        const id = String(expertId || "").trim();
        if (!id) return;
        const tabId = expertTabId(id);
        const current = tabStateRef.current;
        // Open tabs matching this expert, plus the canonical closed-cache id.
        // Closing alone keeps orphan history for resume; deletion must wipe both.
        const openTabIDs = current.tabs
            .filter(tab => tab.type === "expert" && (tab.expertId === id || tab.id === tabId))
            .map(tab => tab.id);
        const deletedIDs = new Set<string>([tabId, ...openTabIDs]);
        for (const tabID of deletedIDs) {
            historyGenerationByTabIdRef.current.set(tabID, (historyGenerationByTabIdRef.current.get(tabID) || 0) + 1);
            tabStatesRef.current.delete(tabID);
            // Drop dirty flags so a pending debounced flush cannot re-save this expert.
            dirtyTabIdsRef.current.delete(tabID);
            pendingProjectTabCloseByIDRef.current.delete(tabID);
            registeredProjectTabSessionIdsRef.current.delete(tabID);
            projectTabSessionReadyByIDRef.current.delete(tabID);
            forgetProjectTabConversationSyncState(tabID);
        }
        const next = openTabIDs.length > 0
            ? {
                ...current,
                tabs: current.tabs.filter(tab => !deletedIDs.has(tab.id)),
                activeTabId: deletedIDs.has(current.activeTabId)
                    ? (mostRecentOpenTaskTabId(current.tabs, deletedIDs) || "local")
                    : current.activeTabId,
            }
            : current;
        if (openTabIDs.length > 0) {
            tabStateRef.current = next;
            updateTabState(() => next);
            if (deletedIDs.has(current.activeTabId) && next.activeTabId === "local") openNewTaskGuide();
        }
        // Self-contained localStorage purge (callers may also purge; idempotent).
        purgeDeletedExpertTabLocalCache(id);
        // Always rewrite history storage so a closed-tab orphan cannot resurrect.
        persistProjectTabHistories(tabStatesRef.current, next.tabs);
        if (options?.keepBackendSession) {
            // The backend retired this conversation to another task of the
            // same expert and promoted that task's transcript into this
            // session key. Reopening the expert must load it, so do not clear
            // the session file or agent memory here.
            return;
        }
        // Expert sessions use the same backend session-file API as project tabs.
        saveProjectTabConversation(tabId, []).catch(() => {});
        // Wipe agent conversation memory too. Task deletion already does this
        // server-side; definition-delete (maclaw:expert-deleted) relies on this.
        const sessionKey = expertSessionKey(id);
        if (sessionKey) ClearAIAssistantHistoryForSession(sessionKey).catch(() => {});
    }, [updateTabState]);

    /**
     * Seed a closed expert tab's cache from the backend session file. Used
     * after the backend retires a task but promotes another task's transcript
     * into the same session: the open tab must close, but reopening the expert
     * should show the promoted conversation instead of an empty page.
     */
    const hydrateClosedExpertTabHistory = useCallback((expertId: string) => {
        const id = String(expertId || "").trim();
        if (!id) return;
        const tabId = expertTabId(id);
        loadProjectTabConversation(tabId).then((conversation) => {
            const existing = tabStatesRef.current.get(tabId);
            const existingHistory = Array.isArray(existing?.history) ? existing.history : [];
            if (!Array.isArray(conversation) || conversation.length === 0) {
                if (cacheHasConversation(existingHistory)) noteActiveTranscriptLanded(tabId);
                return;
            }
            // A tab the user already reopened and used wins over this snapshot.
            if (existingHistory.length > 0) {
                if (cacheHasConversation(existingHistory)) noteActiveTranscriptLanded(tabId);
                return;
            }
            const history = persistableProjectHistory(conversation);
            if (history.length === 0) return;
            tabStatesRef.current.set(tabId, {
                ...(existing || { scrollTop: 0, inputText: "" }),
                history,
                lastActiveAt: Date.now(),
            });
            persistProjectTabHistories(tabStatesRef.current, tabStateRef.current.tabs);
            if (cacheHasConversation(history)) noteActiveTranscriptLanded(tabId);
        }).catch(() => {});
    }, [noteActiveTranscriptLanded]);

    // Sync open expert tabs with expert definition changes from the utilities page:
    // "maclaw:expert-deleted" discards tab + history; "maclaw:expert-updated" patches
    // title/icon/description in place (no foreground switch).
    useEffect(() => {
        const onDeleted = (e: Event) => {
            const expertId = String((e as CustomEvent)?.detail?.expertId || "").trim();
            if (!expertId) return;
            // Drop open tab, closed-tab cache, and session file — same as task delete.
            discardDeletedExpertTabs(expertId);
        };
        const onUpdated = (e: Event) => {
            const expert = (e as CustomEvent)?.detail?.expert;
            const expertId = String(expert?.id || "").trim();
            if (!expertId) return;
            const title = String(expert?.name || "").trim();
            const icon = String(expert?.icon || "").trim() || undefined;
            const description = String(expert?.description || "").trim() || undefined;
            updateTabState(prev => {
                if (!prev.tabs.some(t => t.expertId === expertId && (t.type === "expert" || t.type === "project"))) return prev;
                return {
                    ...prev,
                    tabs: prev.tabs.map(t => {
                        if (t.expertId !== expertId) return t;
                        if (t.type === "expert") {
                            const persona = String(t.expertName || "").trim();
                            const currentTitle = String(t.title || "").trim();
                            // Tabs saved before expertName existed keep the persona in
                            // the title. A stored persona that differs from the title
                            // means the title is the task instruction.
                            const titleIsPersona = !persona || !currentTitle || currentTitle === persona || currentTitle === expertId;
                            return {
                                ...t,
                                title: titleIsPersona ? (title || t.title) : t.title,
                                expertName: title || t.expertName,
                                expertIcon: icon || t.expertIcon,
                                expertDescription: description || t.expertDescription,
                            };
                        }
                        if (t.type === "project") {
                            return {
                                ...t,
                                expertName: title || t.expertName,
                                expertIcon: icon || t.expertIcon,
                            };
                        }
                        return t;
                    }),
                };
            });
        };
        window.addEventListener("maclaw:expert-deleted", onDeleted);
        window.addEventListener("maclaw:expert-updated", onUpdated);
        return () => {
            window.removeEventListener("maclaw:expert-deleted", onDeleted);
            window.removeEventListener("maclaw:expert-updated", onUpdated);
        };
    }, [discardDeletedExpertTabs, updateTabState]);

    const scheduleHistoryPersist = useCallback(() => {
        if (historyPersistTimerRef.current) clearTimeout(historyPersistTimerRef.current);
        historyPersistTimerRef.current = setTimeout(() => {
            // 1. localStorage (fast local cache)
            persistProjectTabHistories(tabStatesRef.current, tabStateRef.current.tabs);
            // 2. Backend session file (reliable, survives process kill) — only dirty tabs
            const dirtyIds = dirtyTabIdsRef.current;
            if (dirtyIds.size > 0) {
                const projectTabs = tabStateRef.current.tabs.filter(t => (((t.type === "project" && t.projectPath && !isACPMirrorTab(t)) || t.type === "expert") && dirtyIds.has(t.id)));
                for (const tab of projectTabs) {
                    const generation = historyGenerationByTabIdRef.current.get(tab.id) || 0;
                    const state = tabStatesRef.current.get(tab.id);
                    if (state && Array.isArray(state.history) && state.history.length > 0) {
                        const history = persistableProjectHistory(state.history);
                        // Re-check immediately before dispatch: clearing a tab
                        // while this debounce was queued invalidates the old
                        // snapshot rather than allowing it to resurrect.
                        if ((historyGenerationByTabIdRef.current.get(tab.id) || 0) === generation) {
                            saveProjectTabConversation(tab.id, history).catch(() => {});
                        }
                    }
                }
                dirtyTabIdsRef.current = new Set();
            }
        }, 500);
    }, []);

    const clearTabConversation = useCallback((tabId: string) => {
        historyGenerationByTabIdRef.current.set(tabId, (historyGenerationByTabIdRef.current.get(tabId) || 0) + 1);
        dirtyTabIdsRef.current.delete(tabId);
        tabStatesRef.current.set(tabId, {
            history: [],
            scrollTop: 0,
            inputText: "",
            lastActiveAt: Date.now(),
        });
        updateTabState(prev => ({
            ...prev,
            tabs: prev.tabs.map(t => t.id === tabId ? { ...t, discussionId: undefined, conversationResetSeq: (t.conversationResetSeq || 0) + 1 } : t),
        }));
        // Remove the local snapshot synchronously as well. A crash during the
        // former debounce window must not restore cleared history on startup.
        persistProjectTabHistories(tabStatesRef.current, tabStateRef.current.tabs);
        // Also clear backend session file immediately (don't wait for debounce).
        // ACP mirrors are not desktop-owned session files.
        const tab = tabStateRef.current.tabs.find(item => item.id === tabId);
        if (!tab || !isACPMirrorTab(tab)) saveProjectTabConversation(tabId, []).catch(() => {});
    }, [updateTabState]);

    const saveTabState = useCallback((tabId: string, state: Partial<AITabState>) => {
        const openTab = tabStateRef.current.tabs.find(t => t.id === tabId);
        const cachedState = tabStatesRef.current.get(tabId);
        if (!openTab && !cachedState) return;
        const existing = cachedState || {
            history: [],
            scrollTop: 0,
            inputText: "",
        };
        const hasHistory = state.history !== undefined;
        const inputChanged = typeof state.inputText === "string"
            && state.inputText !== (cachedState?.inputText ?? "");
        const changed = !cachedState || Object.keys(state).some((key) => {
            const k = key as keyof AITabState;
            return state[k] !== cachedState[k];
        });
        if (changed) {
            tabStatesRef.current.set(tabId, { ...existing, ...state });
        }
        // Debounce-persist history and unsent drafts for project/expert tabs.
        // Callers may mutate `state.history` in place before calling saveTabState,
        // so an explicit `history` field always invalidates its cache entry and
        // marks the tab dirty; callers that only update scrollTop/inputText omit
        // `history` to keep the cached encoding warm.
        if (openTab && ((openTab.type === "project" && !isACPMirrorTab(openTab)) || openTab.type === "expert") && (hasHistory || inputChanged)) {
            if (hasHistory) {
                invalidatePersistedHistoryCache(state.history);
                dirtyTabIdsRef.current.add(tabId);
            }
            scheduleHistoryPersist();
        }
        // Persist VE tabs when sessionId changes (critical for cross-restart recovery).
        // sessionId is set once after initSession and rarely changes, so no debounce needed.
        if (openTab && (openTab.type === "ve" || openTab.type === "group") && state.sessionId) {
            persistVETabs(tabStateRef.current.tabs, tabStatesRef.current);
            const identity = openTab.type === "group" ? (openTab.discussionId || openTab.veId) : openTab.veId;
            updateAssistantTabTaskSession(openTab.type, identity || "", state.sessionId);
        }
    }, [scheduleHistoryPersist]);

    const getTabState = useCallback((tabId: string): AITabState | undefined => {
        return tabStatesRef.current.get(tabId);
    }, []);

    const hasProjectTab = useCallback((projectPath: string, cloudWorkspaceId?: string): boolean => {
        const normalizedPath = normalizeProjectSessionPath(projectPath);
        const cloudId = String(cloudWorkspaceId || "").trim();
        return tabStateRef.current.tabs.some(t => t.type === "project" && (
            (!!cloudId && (t.cloudWorkspaceId === cloudId || cloudWorkspaceIdFromPath(t.projectPath) === cloudId))
            || (!!normalizedPath && normalizeProjectSessionPath(t.projectPath) === normalizedPath)
        ));
    }, []);

    /** Get the current tab list from the ref (always fresh, no stale closure). */
    const getTabs = useCallback((): AITab[] => {
        return tabStateRef.current.tabs;
    }, []);

    /** Upgrade a VE tab to a group tab (when participants are added).
     *  State is preserved because VEConversationView uses the same key (tab.id)
     *  and useVEStatePersistence saves state on unmount. The tab type change
     *  only affects the outer layout (participant panel visibility), not the
     *  VEConversationView instance itself — React reconciles by key, not by
     *  wrapper component type. However, to be safe against edge cases where
     *  React does remount, we explicitly snapshot the current tab state before
     *  changing the type.
     */
    const upgradeVETabToGroup = useCallback((tabId: string, participants: string[], discussionId?: string, participantNames?: Record<string, string>, localParticipantIds?: string[]): AITab | null => {
        const prev = tabStateRef.current;
        const tab = prev.tabs.find(t => t.id === tabId);
        if (!tab || (tab.type !== "ve" && tab.type !== "group")) return null;

        // Preserve existing tab state (messages, sessionId, inputText) across the type change.
        // If the VEConversationView is currently mounted, its useVEStatePersistence cleanup
        // will save state on unmount. But the cleanup runs asynchronously in React's commit
        // phase — by that time the new wrapper may already be mounting with empty state.
        // To prevent this race, we ensure the tabStatesRef already has the current state
        // before changing the tab type. The new wrapper reads from getTabState(tabId) on mount.
        // If tabStatesRef already has state for this tabId (saved by a previous unmount or
        // by the VEConversationView's periodic auto-save), it will be used. No data loss.

        const upgraded: AITab = {
            ...tab,
            type: "group",
            participants: participants,
            discussionId: discussionId || tab.discussionId,
            participantNames: participantNames ? { ...(tab.participantNames || {}), ...participantNames } : tab.participantNames,
            localParticipantIds: localParticipantIds ? Array.from(new Set([...(tab.localParticipantIds || []), ...localParticipantIds].map((id) => String(id || "").trim()).filter(Boolean))) : tab.localParticipantIds,
        };
        updateTabState(() => ({
            ...prev,
            tabs: prev.tabs.map(t => t.id === tabId ? upgraded : t),
        }));
        return upgraded;
    }, [updateTabState]);

    const renameGroupTab = useCallback((tabId: string, title: string): AITab | null => {
        const nextTitle = String(title || "").trim();
        if (!nextTitle) return null;
        const prev = tabStateRef.current;
        const tab = prev.tabs.find(t => t.id === tabId);
        if (!tab || tab.type !== "group" || tab.readOnly) return null;
        const renamed: AITab = { ...tab, groupTitle: nextTitle };
        updateTabState(() => ({
            ...prev,
            tabs: prev.tabs.map(t => t.id === tabId ? renamed : t),
        }));
        return renamed;
    }, [updateTabState]);

    const renameProjectTabs = useCallback((projectPath: string, title: string) => {
        const normalizedPath = normalizeProjectSessionPath(projectPath);
        const nextTitle = String(title || "").trim();
        if (!normalizedPath || !nextTitle) return;
        updateTabState(prev => {
            let changed = false;
            const tabs = prev.tabs.map(tab => {
                const bound = (tab.type === "project" || tab.type === "expert") && normalizeProjectSessionPath(tab.projectPath) === normalizedPath;
                if (!bound || tab.title === nextTitle) return tab;
                changed = true;
                return { ...tab, title: nextTitle };
            });
            return changed ? { ...prev, tabs } : prev;
        });
    }, [updateTabState]);

    const renameLocalTab = useCallback((title: string): AITab | null => {
        const customTitle = String(title || "").trim().slice(0, 60) || undefined;
        const prev = tabStateRef.current;
        const tab = prev.tabs.find(item => item.type === "local");
        if (!tab) return null;
        if (tab.customTitle === customTitle) return tab;
        const renamed: AITab = { ...tab, customTitle };
        updateTabState(() => ({
            ...prev,
            tabs: prev.tabs.map(item => item.id === tab.id ? renamed : item),
        }));
        persistLocalTabCustomTitle(customTitle);
        return renamed;
    }, [updateTabState]);

    const clearTabLimitError = useCallback(() => {
        setTabLimitError(null);
    }, []);

    /** Keep a cleared expert transcript on the paper's project tab so reopening that row still shows it. */
    const stashProjectTabHistory = useCallback((projectPath: string, history: unknown[]): Promise<void> => {
        const archived = archiveExpertTranscriptForProject(projectPath, history);
        if (!archived) return Promise.resolve();
        const tabId = `proj-${simpleHash(archived.projectPath)}`;
        tabStatesRef.current.set(tabId, {
            history: archived.history,
            scrollTop: 0,
            inputText: "",
            projectPath: archived.projectPath,
            lastActiveAt: Date.now(),
        });
        persistProjectTabHistories(tabStatesRef.current, tabStateRef.current.tabs);
        return saveProjectTabConversation(tabId, archived.history).then(() => undefined).catch(() => undefined);
    }, []);

    const setLatexRelativePath = useCallback((tabId: string, relativePath: string) => {
        const next = String(relativePath || "").trim();
        if (!tabId || !next) return;
        updateTabState(prev => {
            let changed = false;
            const tabs = prev.tabs.map(tab => {
                if (tab.id !== tabId || String(tab.latexRelativePath || "") === next) return tab;
                changed = true;
                return { ...tab, latexRelativePath: next };
            });
            return changed ? { ...prev, tabs } : prev;
        });
    }, [updateTabState]);

    const markSessionFloor = useCallback((tabId: string, floorMs: number) => {
        const floor = Number(floorMs || 0);
        if (!tabId || !Number.isFinite(floor) || floor <= 0) return;
        updateTabState(prev => {
            if (!prev.tabs.some(tab => tab.id === tabId)) return prev;
            return {
                ...prev,
                tabs: prev.tabs.map(tab => tab.id === tabId ? { ...tab, sessionFloorMs: floor } : tab),
            };
        });
    }, [updateTabState]);

    return {
        tabState,
        activeTab,
        activateTab,
        createVETab,
        createGroupTab,
        createProjectTab,
        waitForProjectTabSession,
        createExpertTab,
        closeTab,
        discardDeletedProjectTabs,
        discardDeletedExpertTabs,
        hydrateClosedExpertTabHistory,
        discardOrphanProjectTabs,
        clearTabConversation,
        stashProjectTabHistory,
        setLatexRelativePath,
        markSessionFloor,
        saveTabState,
        getTabState,
        getTabs,
        hasProjectTab,
        upgradeVETabToGroup,
        renameGroupTab,
        renameProjectTabs,
        renameLocalTab,
        tabLimitError,
        clearTabLimitError,
        landedTranscriptEpoch,
        adoptBackendTranscript,
        backendTranscriptGeneration,
        loadProjectMemoryFallback,
    };
}
