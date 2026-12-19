import { isTerminalClassCode, sanitizeAIAssistantStreamText, type ChatMessage } from "./useAIAssistant";
import { mergeProjectRoundHistory, withoutProjectContextMessages } from "./aiAssistantProjectTabState";
import { changedPreviewFilePath, cloneCodePreviewState, type CodeFile, type CodePreviewUIState } from "./useCodePreviewState";
import type { WorkflowUIState } from "./useWorkflowState";
import type { AITab } from "./AITabTypes";
import { normalizeProjectSessionPath, projectSessionKey } from "./aiAssistantPanelSessionUtils";
import { isCloudWorkspacePath } from "./codingTaskMode";
import { isLatexExpertId } from "../../utils/latexTemplates";
import { getWailsAppModule } from "../../utils/wailsAppModule";

export type ConversationBranchPointLike = {
    index?: number;
    entry_id?: string;
    role?: string;
    preview?: string;
    branches?: number;
    labels?: string[];
};

export function canShowAssistantCodingPreviewForTab(tab: Pick<AITab, "type"> | null | undefined): boolean { return tab?.type === "local" || tab?.type === "project" || tab?.type === "expert"; }

/** Source files are only evidence for a programming workflow, including its review state. */
export function shouldShowSourcePreviewForWorkflow(workflowType: string): boolean {
    const normalizedType = workflowType.trim().toLowerCase();
    return normalizedType === "coding";
}

/** Pure coding environments (local/remote agentMode) always allow the right-hand source panel. */
export function shouldShowSourcePreviewForAgentMode(agentMode?: string | null): boolean {
    return agentMode === "coding_dev" || agentMode === "remote_coding_dev";
}

export function codePreviewHasTaskResult(state: { files?: { values(): Iterable<{ taskResult?: boolean }> } } | null | undefined): boolean {
    const files = state?.files;
    if (!files) return false;
    for (const file of files.values()) {
        if (file?.taskResult) return true;
    }
    return false;
}

/** The preview toggle should bring back the task's files, not an empty workflow card. */
export function shouldReopenTaskResultPreview(state: { active?: boolean; files?: { values(): Iterable<{ taskResult?: boolean }> } } | null | undefined): boolean {
    return state?.active !== true && codePreviewHasTaskResult(state);
}

/**
 * Programming workflows already subscribe. Every other work task (an expert,
 * or a project task such as an office document) also has to receive the
 * create/modify event, or the result pane never opens.
 */
export function codePreviewEventsEnabled(sourcePreviewAllowed: boolean, expertId?: string | null, taskResultTab = false): boolean {
    return sourcePreviewAllowed || taskResultTab || isLatexExpertId(expertId);
}

/**
 * After tab switch / localStorage restore, keep the right-hand source panel open when
 * there is still open file content and the user did not manually close it.
 * Without this, a snapshot with active=false (or a restore race) leaves the panel
 * hidden until the next forceOpen code:file_update event.
 *
 * Identity-preserving: returns the same object when no change is needed.
 */
export function withCodePreviewVisibleIfContent(state: CodePreviewUIState): CodePreviewUIState {
    if (state.userClosed || state.active) return state;
    // Reads fill background tabs while the pane stays closed. Restoring those
    // tabs must not pop the directory over the chat. A real edit does, and the
    // body has to be that file rather than whichever read was last touched.
    const path = changedPreviewFilePath(state);
    if (!path) return state;
    if (path === state.activeFilePath) return { ...state, active: true };
    return { ...state, active: true, activeFilePath: path };
}

/** Preview mode label for persistence / tab snapshots. */
export function codePreviewModeFromState(state: Pick<CodePreviewUIState, "active" | "files" | "userClosed">): "workflow" | "code" {
    return state.active || (state.files.size > 0 && !state.userClosed) ? "code" : "workflow";
}

/**
 * Apply a saved code-preview snapshot: repair visibility, deep-clone into the live ref,
 * and push into React state. Returns the clone for optional map persistence.
 */
export function commitRestoredCodePreview(
    snapshot: CodePreviewUIState,
    restoreCodePreviewState: (state: CodePreviewUIState) => void,
    codePreviewStateRef: { current: CodePreviewUIState },
): CodePreviewUIState {
    const clone = cloneCodePreviewState(withCodePreviewVisibleIfContent(snapshot));
    codePreviewStateRef.current = clone;
    restoreCodePreviewState(clone);
    return clone;
}

/** Snapshot key for one expert task. Several tasks share a tab id, so the path is part of the key. */
export function expertTaskPreviewKey(tabId: string, projectPath?: string | null): string {
    const id = String(tabId || "").trim();
    const path = normalizeProjectSessionPath(projectPath);
    return path ? `${id}\0${path}` : id;
}

/** Drop per-tab preview snapshots whose tab no longer exists. */
export function prunePreviewStateMap<T>(map: Map<string, T>, liveTabIds: Set<string>): boolean {
    let changed = false;
    for (const key of Array.from(map.keys())) {
        if (liveTabIds.has(key)) continue;
        map.delete(key);
        changed = true;
    }
    return changed;
}

/** Upper bound for per-task preview snapshots kept for the same live expert tab. */
export const EXPERT_TASK_PREVIEW_LIMIT = 32;

/**
 * Store one expert-task snapshot and keep the map bounded. Re-inserting an
 * existing key refreshes it; the oldest entry is evicted once the map exceeds
 * the limit (a long-lived expert tab may open hundreds of tasks).
 */
export function rememberExpertTaskPreview<T>(map: Map<string, T>, key: string, value: T, limit = EXPERT_TASK_PREVIEW_LIMIT): void {
    map.delete(key);
    map.set(key, value);
    while (map.size > limit) {
        const oldest = map.keys().next().value;
        if (oldest === undefined || oldest === key) break;
        map.delete(oldest);
    }
}

/** expertTaskPreviewKey is `${tabId}\0${path}`; drop every entry of a closed tab. */
export function pruneExpertTaskPreviewMap<T>(map: Map<string, T>, liveTabIds: Set<string>): boolean {
    let changed = false;
    for (const key of Array.from(map.keys())) {
        const separator = key.indexOf("\0");
        const tabId = separator >= 0 ? key.slice(0, separator) : key;
        if (liveTabIds.has(tabId)) continue;
        map.delete(key);
        changed = true;
    }
    return changed;
}

/**
 * Whether a localStorage-restored source/workflow preview snapshot may be painted
 * onto the currently active tab.
 *
 * Tab switches reassign `previewOwnerTabRef` to the active tab *before* the
 * restore effect runs. Without project-path (or original tab-id) identity checks,
 * a pending snapshot from an old project would incorrectly fill a brand-new
 * remote/local coding tab that has no content yet.
 */
export function shouldApplyRestoredAssistantPreview(args: {
    restoredOwnerTabId: string;
    restoredOwnerProjectPath?: string;
    activeTabId: string;
    activeTabType?: string | null;
    activeTabProjectPath?: string | null;
}): boolean {
    const restoredPath = normalizeProjectSessionPath(args.restoredOwnerProjectPath);
    const activePath = normalizeProjectSessionPath(args.activeTabProjectPath);
    if (restoredPath) {
        // Snapshot belongs to a specific project — only apply when that project is active.
        if (args.activeTabType !== "project") return false;
        return activePath === restoredPath && activePath !== "";
    }
    // No project path: only apply to the original tab id (typically "local").
    // Never paint onto a newly created project tab that merely claimed ownership.
    return args.activeTabId === args.restoredOwnerTabId;
}

const ASSISTANT_PREVIEW_STATE_KEY = "ai_assistant_preview_state_v1";
const ASSISTANT_PREVIEW_STATE_MAX_BYTES = 900_000;

export type StoredAssistantPreviewState = {
    ownerTabId: string;
    ownerProjectPath?: string;
    previewMode: "workflow" | "code";
    workflow: WorkflowUIState;
    code: CodePreviewUIState;
};

function encodeWorkflowStateForStorage(state: WorkflowUIState) {
    return {
        ...state,
        phaseDocuments: Array.from(state.phaseDocuments.entries()),
        gateResults: Array.from(state.gateResults.entries()),
        docUpdatePhaseIDs: Array.from(state.docUpdatePhaseIDs),
    };
}

function decodeWorkflowStateFromStorage(raw: any): WorkflowUIState | null {
    if (!raw || typeof raw !== "object") return null;
    return {
        active: raw.active === true,
        splitMode: raw.splitMode === true,
        splitRatio: typeof raw.splitRatio === "number" ? raw.splitRatio : 0.6,
        workflowType: typeof raw.workflowType === "string" ? raw.workflowType : "",
        currentPhaseID: typeof raw.currentPhaseID === "string" ? raw.currentPhaseID : "",
        latestDocumentPhaseID: typeof raw.latestDocumentPhaseID === "string" ? raw.latestDocumentPhaseID : "",
        phaseDocuments: new Map(Array.isArray(raw.phaseDocuments) ? raw.phaseDocuments : []),
        gateResults: new Map(Array.isArray(raw.gateResults) ? raw.gateResults : []),
        phases: Array.isArray(raw.phases) ? raw.phases : [],
        suggestMaximize: raw.suggestMaximize === true,
        suggestMaximizeType: typeof raw.suggestMaximizeType === "string" ? raw.suggestMaximizeType : "",
        awaitingForm: raw.awaitingForm === true,
        transientText: typeof raw.transientText === "string" ? raw.transientText : "",
        workingDir: typeof raw.workingDir === "string" ? raw.workingDir : "",
        workflowID: typeof raw.workflowID === "string" ? raw.workflowID : "",
        docUpdatePhaseIDs: new Set(Array.isArray(raw.docUpdatePhaseIDs) ? raw.docUpdatePhaseIDs : []),
    };
}

function encodeCodeStateForStorage(state: CodePreviewUIState) {
    return {
        ...state,
        files: Array.from(state.files.entries()).map(([path, file]) => [
            path,
            isCloudWorkspacePath(file.absPath) ? { ...file, absPath: undefined } : file,
        ]),
    };
}

function decodeCodeStateFromStorage(raw: any): CodePreviewUIState | null {
    if (!raw || typeof raw !== "object") return null;
    const files = new Map<string, CodeFile>();
    if (Array.isArray(raw.files)) {
        for (const entry of raw.files) {
            if (!Array.isArray(entry) || typeof entry[0] !== "string" || !entry[1] || typeof entry[1] !== "object") continue;
            const file = entry[1] as CodeFile;
            // The pending-plan document is rebuilt from the live workbench
            // status; a restored copy can be stale and must not come back.
            if (file.planDocument) continue;
            files.set(entry[0], isCloudWorkspacePath(file.absPath) ? { ...file, absPath: undefined } : file);
        }
    }
    let activeFilePath = typeof raw.activeFilePath === "string" ? raw.activeFilePath : "";
    if (activeFilePath && !files.has(activeFilePath)) {
        activeFilePath = files.keys().next().value || "";
    }
    const kept = (value: unknown): string[] => (
        Array.isArray(value) ? value.map(String).filter((item) => files.has(item)) : []
    );
    return {
        active: raw.active === true,
        files,
        activeFilePath,
        sessionID: typeof raw.sessionID === "string" ? raw.sessionID : "",
        sessionActive: raw.sessionActive === true,
        userClosed: raw.userClosed === true,
        pinnedPaths: kept(raw.pinnedPaths),
        mruOrder: kept(raw.mruOrder),
    };
}

export function readStoredAssistantPreviewState(): StoredAssistantPreviewState | null {
    try {
        const raw = localStorage.getItem(ASSISTANT_PREVIEW_STATE_KEY);
        if (!raw) return null;
        const parsed = JSON.parse(raw);
        const workflow = decodeWorkflowStateFromStorage(parsed?.workflow);
        const code = decodeCodeStateFromStorage(parsed?.code);
        if (!workflow || !code) return null;
        return {
            ownerTabId: typeof parsed.ownerTabId === "string" ? parsed.ownerTabId : "local",
            ownerProjectPath: typeof parsed.ownerProjectPath === "string" ? parsed.ownerProjectPath : undefined,
            previewMode: parsed.previewMode === "code" ? "code" : "workflow",
            workflow,
            code,
        };
    } catch {
        return null;
    }
}

export function writeStoredAssistantPreviewState(state: StoredAssistantPreviewState) {
    try {
        const hasWorkflowPreview = state.workflow.splitMode || state.workflow.phaseDocuments.size > 0 || state.workflow.active;
        const hasCodePreview = state.code.active || state.code.files.size > 0;
        if (!hasWorkflowPreview && !hasCodePreview) {
            localStorage.removeItem(ASSISTANT_PREVIEW_STATE_KEY);
            return;
        }
        const payload = {
            ownerTabId: state.ownerTabId,
            ownerProjectPath: state.ownerProjectPath,
            previewMode: state.previewMode,
            workflow: encodeWorkflowStateForStorage(state.workflow),
            code: encodeCodeStateForStorage(state.code),
        };
        let serialized = JSON.stringify(payload);
        if (serialized.length > ASSISTANT_PREVIEW_STATE_MAX_BYTES && hasCodePreview) {
            if (!hasWorkflowPreview) {
                localStorage.removeItem(ASSISTANT_PREVIEW_STATE_KEY);
                return;
            }
            const codeDroppedPayload = {
                ...payload,
                previewMode: "workflow" as const,
                code: encodeCodeStateForStorage({
                    active: false,
                    files: new Map(),
                    activeFilePath: "",
                    sessionID: "",
                    sessionActive: false,
                    userClosed: false,
                    pinnedPaths: [],
                    mruOrder: [],
                }),
            };
            serialized = JSON.stringify(codeDroppedPayload);
        }
        if (serialized.length > ASSISTANT_PREVIEW_STATE_MAX_BYTES && state.workflow.phaseDocuments.size > 0) {
            const workflowWithoutDocsPayload = {
                ...payload,
                previewMode: "workflow" as const,
                workflow: encodeWorkflowStateForStorage({
                    ...state.workflow,
                    phaseDocuments: new Map(),
                    gateResults: new Map(),
                    docUpdatePhaseIDs: new Set(),
                    transientText: "",
                }),
                code: encodeCodeStateForStorage({
                    active: false,
                    files: new Map(),
                    activeFilePath: "",
                    sessionID: "",
                    sessionActive: false,
                    userClosed: false,
                    pinnedPaths: [],
                    mruOrder: [],
                }),
            };
            serialized = JSON.stringify(workflowWithoutDocsPayload);
        }
        if (serialized.length <= ASSISTANT_PREVIEW_STATE_MAX_BYTES) {
            localStorage.setItem(ASSISTANT_PREVIEW_STATE_KEY, serialized);
        } else {
            localStorage.removeItem(ASSISTANT_PREVIEW_STATE_KEY);
        }
    } catch {
        try { localStorage.removeItem(ASSISTANT_PREVIEW_STATE_KEY); } catch { /* ignore storage failures */ }
    }
}

export function normalizeWorkflowPhaseStatus(status: unknown): string {
    return String(status || "").trim().toLowerCase();
}

export function isWorkflowPhaseRunningStatus(status: unknown): boolean {
    const normalized = normalizeWorkflowPhaseStatus(status);
    return normalized === "running" || normalized === "executing" || normalized === "active";
}

export function isWorkflowPhaseTerminalStatus(status: unknown): boolean {
    const normalized = normalizeWorkflowPhaseStatus(status);
    return normalized === "completed" || normalized === "skipped" || normalized === "cancelled" || normalized === "canceled";
}

export function agentViewHiddenFieldValue(view: unknown, fieldName: string): string {
    const fields = (view as any)?.fields;
    if (!Array.isArray(fields)) return "";
    const field = fields.find((item: any) => item && item.name === fieldName);
    const value = field?.value;
    return typeof value === "string" ? value.trim() : "";
}

export function hasRestorableProjectConversation(history: unknown[] | undefined): boolean {
    if (!Array.isArray(history)) return false;
    return history.some((message) => {
        if (!message || typeof message !== "object") return false;
        const role = typeof (message as ChatMessage).role === "string" ? (message as ChatMessage).role : "";
        return role === "user" || role === "assistant";
    });
}

function chatRows(history: unknown[] | undefined): ChatMessage[] {
    if (!Array.isArray(history)) return [];
    return history.filter((message): message is ChatMessage => !!message && typeof message === "object");
}

function restoredPlaceholderId(id: unknown): boolean {
    return typeof id === "string" && id.startsWith("restored-");
}

/** A user or assistant turn that came from the session file, not project-memory ids. */
function ownTranscriptTurn(message: ChatMessage): boolean {
    if (message.isProjectContext) return false;
    if (message.role !== "user" && message.role !== "assistant") return false;
    return !restoredPlaceholderId(message.id);
}

/**
 * The open view is a snapshot. A stored turn the snapshot never painted has
 * to survive a tab switch, including when the snapshot already holds the new
 * live row. A restored-* id is a placeholder only when the stored transcript
 * also brings a real turn the view has not shown. Project memory uses those
 * ids as the conversation itself.
 */
export function retainStoredTranscript(visible: unknown[] | undefined, stored: unknown[] | undefined): ChatMessage[] {
    const visibleList = chatRows(visible);
    const storedList = chatRows(stored);
    if (!hasRestorableProjectConversation(withoutProjectContextMessages(storedList))) return visibleList;
    if (!hasRestorableProjectConversation(withoutProjectContextMessages(visibleList))) {
        return mergeProjectRoundHistory(storedList, storedList, visibleList);
    }
    const visibleIds = new Set(visibleList.map(message => message.id).filter((id): id is string => typeof id === "string" && id.length > 0));
    const storedIntroducesOwnTurn = storedList.some(message => {
        if (!ownTranscriptTurn(message)) return false;
        const id = message.id;
        return !(typeof id === "string" && id.length > 0 && visibleIds.has(id));
    });
    const base = storedList.filter(message => {
        const id = message.id;
        return !(storedIntroducesOwnTurn && restoredPlaceholderId(id) && !visibleIds.has(id));
    });
    const storedIds = new Set(base.map(message => message.id).filter((id): id is string => typeof id === "string" && id.length > 0));
    // A placeholder painted while the session file was missing must leave once
    // that file arrives. A live row the cache does not have yet stays.
    const visibleKept = visibleList.filter(message => {
        const id = message.id;
        return !(typeof id === "string" && id.startsWith("restored-") && !storedIds.has(id));
    });
    return mergeProjectRoundHistory(base, base, visibleKept);
}

/**
 * A held stream is the live tail. It must not hide a restored transcript that
 * landed underneath it. While the session is still sending, the live row keeps
 * its own coding trail.
 */
export function projectTranscriptBase(saved: ChatMessage[] | undefined, held: ChatMessage[] | undefined, trustMissingTimeline = false): ChatMessage[] {
    const savedList = Array.isArray(saved) ? saved : [];
    const heldList = Array.isArray(held) ? held : [];
    if (!hasRestorableProjectConversation(withoutProjectContextMessages(heldList))) return savedList;
    if (!hasRestorableProjectConversation(withoutProjectContextMessages(savedList))) return heldList;
    return mergeProjectRoundHistory(savedList, savedList, heldList, undefined, trustMissingTimeline);
}

/**
 * Sending stopped, so the stream snapshot has to become the view.
 * That snapshot is only the live tail when the session file arrived later.
 * Committing it alone hides the restored turns until the next tab switch.
 */
export function commitHeldProjectTranscript(visible: unknown[] | undefined, stored: unknown[] | undefined, held: unknown[] | undefined): ChatMessage[] {
    return projectTranscriptBase(retainStoredTranscript(visible, stored), chatRows(held));
}

/** The outcome stored with a reopened turn. A class code is incomplete. A sentence is not. */
export function restoredProjectHistoryResultStatus(entry: {
    result_status?: unknown;
    resultStatus?: unknown;
    terminal_class?: unknown;
    terminalClass?: unknown;
} | null | undefined): ChatMessage["resultStatus"] {
    const status = firstRestoredHistoryStatus(entry?.result_status, entry?.resultStatus);
    if (status) return status;
    const code = firstRestoredHistoryString(entry?.terminal_class, entry?.terminalClass);
    if (isTerminalClassCode(code)) return "incomplete";
    return undefined;
}

function firstRestoredHistoryStatus(...values: unknown[]): ChatMessage["resultStatus"] {
    for (const value of values) {
        if (value === "incomplete" || value === "completed") return value;
    }
    return undefined;
}

function firstRestoredHistoryString(...values: unknown[]): string {
    for (const value of values) {
        if (typeof value === "string" && value.trim()) return value.trim();
    }
    return "";
}

export function normalizeRestoredProjectHistoryContent(value: unknown): string {
    if (typeof value === "string") return sanitizeAIAssistantStreamText(value).replace(/^\x01/, '').trim();
    if (value == null) return "";
    try {
        const serialized = JSON.stringify(value);
        return typeof serialized === "string" ? sanitizeAIAssistantStreamText(serialized) : "";
    } catch {
        return sanitizeAIAssistantStreamText(String(value));
    }
}

export function suppressWorkflowReviewActions(message: ChatMessage): ChatMessage {
    if (!Array.isArray(message.actions) || message.actions.length === 0) return message;
    const actions = message.actions.filter(action => !String(action?.command || "").startsWith("__wf_review__"));
    return actions.length === message.actions.length ? message : { ...message, actions: actions.length > 0 ? actions : undefined };
}

export async function loadRestoredProjectConversationHistory(projectPath: string): Promise<ChatMessage[]> {
    const { LoadProjectConversationHistory } = await getWailsAppModule();
    if (typeof LoadProjectConversationHistory !== "function") return [];
    const sessionKey = projectSessionKey(projectPath);
    const restored = await LoadProjectConversationHistory(projectPath);
    if (!Array.isArray(restored) || restored.length === 0) return [];
    const baseTimestamp = Date.now();
    const pathToken = projectPath.replace(/[^a-zA-Z0-9]+/g, "-").slice(-24) || "project";
    return restored
        .map((entry: any, index: number): ChatMessage | null => {
            const role = typeof entry?.role === "string" ? entry.role.trim() : "";
            if (role !== "user" && role !== "assistant" && role !== "system" && role !== "error") return null;
            const content = normalizeRestoredProjectHistoryContent(entry?.content);
            const reasoning = normalizeRestoredProjectHistoryContent(entry?.reasoning_content ?? entry?.reasoningContent);
            const hasRichPayload = !!(entry?.attachments?.length || entry?.codingTimeline?.length || entry?.coding_timeline?.length || entry?.toolCalls?.length || entry?.tool_calls?.length || entry?.unfinishedSlot || entry?.unfinished_slot || entry?.recoverableSession || entry?.recoverable_session || entry?.confirmation);
            if (!content && !reasoning && !hasRichPayload) return null;
            return {
                id: `restored-${pathToken}-${index}`,
                role,
                content,
                reasoning: reasoning || undefined,
                resultStatus: restoredProjectHistoryResultStatus(entry),
                cancelSource: firstRestoredHistoryString(entry?.cancel_source, entry?.cancelSource) || undefined,
                attachments: entry.attachments,
                codingTimeline: entry.codingTimeline ?? entry.coding_timeline,
                toolCalls: entry.toolCalls ?? entry.tool_calls,
                unfinishedSlot: entry.unfinishedSlot ?? entry.unfinished_slot,
                recoverableSession: entry.recoverableSession ?? entry.recoverable_session,
                confirmation: entry.confirmation,
                localFilePath: entry.localFilePath ?? entry.local_file_path,
                localFilePaths: entry.localFilePaths ?? entry.local_file_paths,
                actions: entry.actions,
                // The host marks say what a restored row is: a request the
                // person typed, a row the host opened, a row that opens a
                // task of its own. Without them a host row (a deploy, an
                // MCP round) reads as a person request and becomes the goal
                // of the round that follows.
                hostInitiated: entry.hostInitiated ?? entry.host_initiated ?? entry.hostTask ?? entry.host_task,
                hostAuthored: entry.hostAuthored ?? entry.host_authored,
                hostOpensOwnTask: entry.hostOpensOwnTask ?? entry.host_opens_own_task,
                sessionKey,
                timestamp: baseTimestamp + index,
            };
        })
        .filter((message): message is ChatMessage => message !== null);
}
