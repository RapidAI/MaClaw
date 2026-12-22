import { useEffect, useMemo } from "react";
import { buildOutgoingMessageMulti, type ChatMessage } from "./useAIAssistant";
import { goalChecklistBodyFromText } from "./GoalChecklistCard";
import { expertTabId } from "./expertTypes";
import { cloudWorkspaceIdFromPath, isExplicitTaskCopy } from "./codingTaskMode";
import { normalizeProjectSessionPath } from "./assistantSessionPath";
import { mergeProjectRoundHistory } from "./aiAssistantProjectTabState";

export { normalizeProjectSessionPath };

/** Keep in sync with LATEX_EXPERT_ID. Local so this module does not import the template catalogue. */
const MAX_PROJECT_CONTEXT_MESSAGES_TO_SEND = 12;
const PROJECT_TABS_STORAGE_KEY = "ai_assistant_project_tabs";
const PROJECT_TAB_HISTORY_STORAGE_KEY = "ai_assistant_project_tab_histories";

const HOST_GOAL_CHECKLIST_PREFIX = /^(?:目标清单|目標清單|Goal checklist)/;
const HOST_GOAL_SLASH_PROMPT = /^\/goal\s+(执行步骤|继续步骤|分解目标|核对并完成|提交分解|继续推进目标|Continue goal)/;
const GENERIC_GOAL_CHECKLIST_PLACEHOLDERS = new Set([
    "Goal checklist\nContinuing the current step",
    "目标清单\n正在继续当前步骤",
    "目標清單\n正在繼續目前步驟",
]);

/** Leading whitespace is the only thing that can hide a ^-anchored prefix. */
const LEADING_WHITESPACE_RE = /^\s/;

export function isHostGoalChecklistText(content: string): boolean {
    // The two prefixes are ^-anchored, so trim can only change the verdict
    // when the row opens with whitespace. Testing the raw string first keeps
    // a megabyte path dump from paying a full string copy on every
    // transcript pass (this predicate runs per user row per flush).
    if (HOST_GOAL_CHECKLIST_PREFIX.test(content) || HOST_GOAL_SLASH_PROMPT.test(content)) return true;
    if (!content || !LEADING_WHITESPACE_RE.test(content)) return false;
    const text = content.trim();
    if (!text) return false;
    return HOST_GOAL_CHECKLIST_PREFIX.test(text) || HOST_GOAL_SLASH_PROMPT.test(text);
}

/**
 * Rows the goal-checklist surface owns: the system card and the legacy
 * host-authored user bubbles it replaced. The transcript filter must use
 * this same predicate so the collapse and the render path never disagree.
 */
export function isVisibleHostGoalChecklist(message: ChatMessage): boolean {
    if (message.kind === "goalChecklist") return true;
    return message.role === "user" && isHostGoalChecklistText(message.content || "");
}

type HostGoalStepSnap = { index: number; title: string };

function hostGoalText(content: string): { first: string; rest: string } {
    const text = String(content || "").replace(/\r\n/g, "\n").trim();
    const lines = text.split("\n");
    return { first: (lines[0] || "").trim(), rest: lines.slice(1).join("\n").trim() };
}

function hostGoalStepSnap(tail: string): HostGoalStepSnap | null {
    const step = tail.match(/^(\d+)\s*[/／]\s*\d+\s*[:：]\s*(.+)$/) || tail.match(/^(\d+)\s*[:：]\s*(.+)$/);
    if (!step) return null;
    const index = Number(step[1]);
    const title = step[2].trim();
    if (!Number.isFinite(index) || index <= 0 || !title) return null;
    return { index, title };
}

/** Turn a stored host continuation line into the checklist body. A published checklist is kept. */
export function rewriteHostGoalChecklistBody(content: string): string {
    const { first, rest } = hostGoalText(content);
    const text = rest ? `${first}\n${rest}` : first;
    if (!text) return "目标清单\n正在继续当前步骤";
    if (HOST_GOAL_CHECKLIST_PREFIX.test(text)) return text;
    const match = first.match(/^\/goal\s+(执行步骤|继续步骤|分解目标|核对并完成|提交分解|继续推进目标|Continue goal)\s*[:：]?\s*(.*)$/);
    let body = "目标清单\n正在继续当前步骤";
    if (match) {
        const verb = match[1];
        const tail = (match[2] || "").trim();
        if (verb === "Continue goal") {
            body = tail ? `Goal checklist\nContinuing: ${tail}` : "Goal checklist\nContinuing the current step";
        } else if (verb === "分解目标") {
            body = tail ? `目标清单\n正在分解：${tail}` : "目标清单\n正在分解";
        } else if (verb === "提交分解") {
            body = tail ? `目标清单\n正在补交分解：${tail}` : "目标清单\n正在补交分解";
        } else if (verb === "核对并完成") {
            body = "目标清单\n正在核对验收";
        } else if (verb === "继续推进目标") {
            body = tail ? `目标清单\n正在继续：${tail}` : "目标清单\n正在继续当前步骤";
        } else {
            const step = hostGoalStepSnap(tail);
            if (step) body = `目标清单\n→ ${step.index}. ${step.title}`;
            else if (tail) body = `目标清单\n→ ${tail}`;
        }
    }
    return rest ? `${body}\n${rest}` : body;
}

/**
 * Old continuations stored one slash line per turn, not the step list.
 * Fold those lines into one checklist. The line is the prompt that opened
 * the turn, so it has no step result: only the last announced step is
 * current. Earlier titles stay unmarked. Real ✓ / → / ○ / × come from the
 * goal record. A published checklist already has that list and is not rebuilt.
 */
function checklistFromHostSnapshots(messages: ChatMessage[]): string {
    const steps = new Map<number, string>();
    let current = 0;
    let progress = "";
    for (const message of messages) {
        if (!isVisibleHostGoalChecklist(message)) continue;
        const { first, rest } = hostGoalText(message.content || "");
        if (HOST_GOAL_CHECKLIST_PREFIX.test(first)) continue;
        const match = first.match(/^\/goal\s+(执行步骤|继续步骤)\s*[:：]?\s*(.*)$/);
        const step = match ? hostGoalStepSnap((match[2] || "").trim()) : null;
        if (!step) continue;
        steps.set(step.index, step.title);
        current = step.index;
        if (rest.includes("进度")) progress = rest;
    }
    if (steps.size === 0 || current <= 0) return "";
    const lines = ["目标清单"];
    for (const index of [...steps.keys()].sort((left, right) => left - right)) {
        const title = `${index}. ${steps.get(index)}`;
        lines.push(index === current ? `→ ${title}` : title);
    }
    if (progress) lines.push(progress);
    return lines.join("\n");
}

export type GoalChecklistRecord = {
    user_id?: string;
    objective?: string;
    phase?: string;
    status?: string;
    summary?: string;
    steps?: Array<{ index?: number; title?: string; status?: string } | null> | null;
    turns_used?: number;
    max_turns?: number;
    tokens_used?: number;
    token_budget?: number;
};

type GoalStepMark = "done" | "progress" | "failed" | "pending" | "other";

/** Closing line for a goal that is no longer advancing, empty while active. */
function goalChecklistStatusLine(input: GoalChecklistRecord): string {
    const status = String(input.status || "").trim().toLowerCase();
    if (!status || status === "active") return "";
    const reason = String(input.summary || "").trim().split(/\r?\n/).map((part) => part.trim()).find(Boolean) || "";
    switch (status) {
        case "complete":
            return "已完成";
        case "failed":
            return reason ? `目标失败：${reason}` : "目标失败";
        case "paused":
            return reason ? `目标已暂停：${reason}` : "目标已暂停";
        case "budget_limited":
            return reason ? `目标已停止：${reason}` : "目标已停止";
        default:
            return "";
    }
}

function goalRecordCount(value: unknown): number {
    const parsed = typeof value === "number" ? value : Number(String(value ?? "").trim());
    if (!Number.isFinite(parsed) || parsed < 0) return 0;
    return Math.trunc(parsed);
}

function goalStepMark(status: unknown): GoalStepMark {
    const key = String(status ?? "").trim().toLowerCase();
    if (key === "" || key === "pending") return "pending";
    if (key === "done" || key === "complete" || key === "completed") return "done";
    if (key === "progress" || key === "in_progress") return "progress";
    if (key === "failed" || key === "fail") return "failed";
    return "other";
}

/** Same checklist body as the host continuation display. Empty means "do not replace". */
export function formatGoalChecklistFromRecord(input: GoalChecklistRecord | null | undefined): string {
    if (!input || typeof input !== "object") return "";
    const phase = String(input.phase || "").trim().toLowerCase();
    const stepsMissing = input.steps == null;
    if (stepsMissing && phase === "execute") return "";
    if (stepsMissing && phase !== "plan") return "";
    const steps = Array.isArray(input.steps) ? input.steps.filter((step): step is NonNullable<typeof step> => !!step && typeof step === "object") : [];
    const lines = ["目标清单"];
    const statusLine = goalChecklistStatusLine(input);
    if (phase === "plan" || steps.length === 0) {
        const objective = String(input.objective || "").trim() || "当前目标";
        lines.push(`正在分解：${objective}`);
    } else {
        let current = 0;
        steps.forEach((step, position) => {
            if (current > 0) return;
            const mark = goalStepMark(step.status);
            if (mark === "pending" || mark === "progress") {
                const index = Number(step.index);
                current = Number.isFinite(index) && index > 0 ? Math.trunc(index) : position + 1;
            }
        });
        steps.forEach((step, position) => {
            const index = Number(step.index);
            const stepIndex = Number.isFinite(index) && index > 0 ? Math.trunc(index) : position + 1;
            const title = String(step.title || "").trim();
            const mark = goalStepMark(step.status);
            let glyph = "○";
            if (mark === "done") glyph = "✓";
            else if (mark === "failed") glyph = "×";
            else if (mark === "progress" || stepIndex === current) glyph = "→";
            lines.push(`${glyph} ${stepIndex}. ${title}`);
        });
        if (current <= 0 && !statusLine) lines.push("正在核对验收");
    }
    if (statusLine) lines.push(statusLine);
    const maxTurns = goalRecordCount(input.max_turns);
    if (maxTurns > 0) lines.push(`进度：第 ${goalRecordCount(input.turns_used) + 1}/${maxTurns} 轮`);
    const tokenBudget = goalRecordCount(input.token_budget);
    if (tokenBudget > 0) {
        const token = ` | Token: ${goalRecordCount(input.tokens_used)}/${tokenBudget}`;
        lines[lines.length - 1] += token;
    }
    return lines.join("\n");
}

export function goalChecklistMessageId(sessionKey?: string | null): string {
    return `goal-checklist:${normalizeAssistantSessionKey(sessionKey) || "desktop-user"}`;
}

export type ProjectTabLiveHistory = { tabId: string; messages: ChatMessage[] };

/**
 * The open tab's message state lags behind the active tab id.
 * The same array keeps its previous tab. The label moves only when this
 * render supplies a different list, so a repeated render cannot retag it.
 */
export function noteProjectTabLiveHistory(
    previous: ProjectTabLiveHistory,
    activeTabId: string,
    messages: ChatMessage[],
): ProjectTabLiveHistory {
    if (previous.tabId !== activeTabId && messages === previous.messages) return previous;
    return { tabId: activeTabId, messages };
}

/** Messages only while this list still belongs to the tab being updated. */
export function projectTabLiveMessages(live: ProjectTabLiveHistory, tabId: string): ChatMessage[] | undefined {
    return live.tabId === tabId ? live.messages : undefined;
}

/**
 * Put the goal record on the transcript the user is looking at.
 * An empty or cleared tab stays empty: one inserted card would turn history
 * non-empty and let the live sync copy residual messages back in.
 * The open list replaces the same id. A live subset must not drop a coding
 * trail that the snapshot already carried further.
 * Returns null when nothing should be written.
 */
export function nextGoalChecklistHistory(input: {
    history?: ChatMessage[] | null;
    liveHistory?: ChatMessage[] | null;
    cleared?: boolean;
    sessionKey: string;
    content: string;
}): ChatMessage[] | null {
    if (input.cleared) return null;
    const stored = Array.isArray(input.history) ? input.history : [];
    const live = Array.isArray(input.liveHistory) ? input.liveHistory : [];
    // The open list wins on the same id, but it lags the snapshot while a
    // continuation is streaming. A live subset must not drop that trail.
    const base = stored.length === 0 ? live : mergeProjectRoundHistory(stored, stored, live);
    if (base.length === 0) return null;
    const next = upsertGoalChecklistInHistory(base, input.sessionKey, input.content);
    return next === base ? null : next;
}

/** Replace the one checklist card for this session. Same content keeps the stored row. */
export function upsertGoalChecklistInHistory(history: ChatMessage[], sessionKey: string, content: string): ChatMessage[] {
    const text = String(content || "");
    if (!text.trim()) return history;
    const id = goalChecklistMessageId(sessionKey);
    const owner = normalizeAssistantSessionKey(sessionKey) || "desktop-user";
    const index = history.findIndex(message => message.id === id);
    const existing = index >= 0 ? history[index] : undefined;
    if (existing && existing.role === "system" && existing.kind === "goalChecklist" && existing.content === text && (normalizeAssistantSessionKey(existing.sessionKey) || "desktop-user") === owner) {
        return history;
    }
    const next: ChatMessage = {
        id,
        role: "system",
        kind: "goalChecklist",
        content: text,
        sessionKey: owner,
        timestamp: existing?.timestamp || Date.now(),
    };
    if (index < 0) return [...history, next];
    return history.map((message, at) => at === index ? { ...message, ...next } : message);
}

/**
 * The newest host checklist row, the way the transcript card would show it.
 * A stored host continuation kept as a user row is rewritten into the
 * checklist body. Empty when nothing qualifies.
 */
export function latestHostGoalChecklistText(messages: readonly ChatMessage[] | null | undefined): string {
    const rows = Array.isArray(messages) ? messages : [];
    for (let index = rows.length - 1; index >= 0; index -= 1) {
        const message = rows[index];
        if (!message || !isVisibleHostGoalChecklist(message)) continue;
        if (message.kind === "goalChecklist") return String(message.content || "");
        // Same conversion renderMessage applied inline: a host continuation
        // stored as a user row still feeds the float.
        return rewriteHostGoalChecklistBody(message.content || "");
    }
    return "";
}

/**
 * The float's body for one checklist text. Empty when nothing qualifies.
 * A finished goal (已完成 status line) also returns empty — the float retires
 * with the goal, the same rule the goal bar applies (visible=false on
 * complete); the transcript keeps the collapsed card for reference.
 */
export function goalChecklistOverlayBodyFromText(text: string): string {
    const body = String(text || "");
    if (!body.trim()) return "";
    if (goalChecklistBodyFromText(body)?.status === "complete") return "";
    return body;
}

/** Convenience form used by tests; the panel splits the two for cheaper renders. */
export function goalChecklistOverlayBodyFromMessages(messages: readonly ChatMessage[] | null | undefined): string {
    return goalChecklistOverlayBodyFromText(latestHostGoalChecklistText(messages));
}

/**
 * Sessions whose goal the backend reported terminal (complete/cleared).
 * The live status retires the float outright — belt and braces beside the
 * transcript card's 已完成 rule, so an event that arrives before the card
 * merges (or a card the display path drops) still ends the float. Any
 * non-terminal status — a new or resumed goal — clears the mark and the
 * float returns.
 */
export function goalTerminalSessionKeysNext(
    prev: ReadonlySet<string>,
    userID: unknown,
    status: unknown,
): Set<string> | null {
    const key = normalizeAssistantSessionKey(String(userID ?? "").trim());
    if (!key) return null;
    const normalizedStatus = String(status ?? "").trim().toLowerCase();
    const terminal = normalizedStatus === "complete" || normalizedStatus === "cleared";
    if (terminal === prev.has(key)) return null;
    const next = new Set(prev);
    if (terminal) next.add(key);
    else next.delete(key);
    return next;
}

/**
 * The goal owns one checklist. Historical "/goal 执行步骤" rows are earlier
 * snapshots of that card. Show it once, directly above the latest goal
 * continuation reply. A later message from the user does not take the card.
 */
export function collapseHostGoalChecklist(messages: ChatMessage[]): ChatMessage[] {
    if (!Array.isArray(messages) || messages.length === 0) return messages;
    let lastHost = -1;
    let lastSlash = -1;
    let lastPublished = -1;
    let hostCount = 0;
    for (let index = 0; index < messages.length; index++) {
        if (!isVisibleHostGoalChecklist(messages[index])) continue;
        hostCount++;
        lastHost = index;
        const content = String(messages[index].content || "").trim();
        if (HOST_GOAL_CHECKLIST_PREFIX.test(content) && !GENERIC_GOAL_CHECKLIST_PLACEHOLDERS.has(content)) {
            lastPublished = index;
        } else if (!HOST_GOAL_CHECKLIST_PREFIX.test(content)) {
            lastSlash = index;
        }
    }
    if (hostCount === 0 || lastHost < 0) return messages;
    const sourceIndex = lastPublished >= 0 ? lastPublished : (lastSlash >= 0 ? lastSlash : lastHost);
    const source = messages[sourceIndex];
    const content = (lastPublished >= 0 ? "" : checklistFromHostSnapshots(messages))
        || rewriteHostGoalChecklistBody(source.content || "");
    const card: ChatMessage = source.role === "system" && source.kind === "goalChecklist" && source.content === content
        ? source
        : { ...source, role: "system", kind: "goalChecklist", content };
    const anchor = goalChecklistAnchorIndex(messages);
    const parked = anchor < 0 ? sourceIndex === messages.length - 1 : sourceIndex === anchor - 1;
    if (hostCount === 1 && card === source && parked) return messages;
    const anchorMessage = anchor >= 0 ? messages[anchor] : null;
    const rest: ChatMessage[] = [];
    let placed = false;
    for (let index = 0; index < messages.length; index++) {
        const message = messages[index];
        if (index === sourceIndex || isVisibleHostGoalChecklist(message)) continue;
        if (!placed && anchorMessage && message === anchorMessage) {
            rest.push(card);
            placed = true;
        }
        rest.push(message);
    }
    if (!placed) rest.push(card);
    return rest;
}

/** Latest goal-continuation reply. Older transcripts with no request id use the last assistant. */
function goalChecklistAnchorIndex(messages: ChatMessage[]): number {
    let goalTurn = -1;
    let lastAssistant = -1;
    for (let index = 0; index < messages.length; index++) {
        if (messages[index].role !== "assistant") continue;
        lastAssistant = index;
        if (String(messages[index].requestId || "").startsWith("goal-cont-")) goalTurn = index;
    }
    return goalTurn >= 0 ? goalTurn : lastAssistant;
}

export function buildProjectTabRecentMessages(history: ChatMessage[] | undefined): Array<{ role: 'user' | 'assistant'; content: string }> {
    if (!Array.isArray(history) || history.length === 0) return [];
    return history
        .map(message => {
            if (message.role !== 'user' && message.role !== 'assistant') return null;
            if (message.role === 'user' && isHostGoalChecklistText(message.content || '')) return null;
            // A guide-injection bubble records steering that was consumed by the
            // active loop. Do not replay it as an ordinary historical user turn
            // when this project/expert tab starts a later request.
            if (message.kind === 'guideInjection') return null;
            const visibleContent = String(message.content || '').trim();
            const attachmentPaths = message.role === 'user'
                ? (message.attachments || []).map(attachment => attachment.filePath).filter(Boolean)
                : [];
            const content = attachmentPaths.length > 0
                ? [visibleContent, buildOutgoingMessageMulti('', attachmentPaths)].filter(Boolean).join('\n\n')
                : visibleContent;
            if (!content) return null;
            return { role: message.role, content };
        })
        .filter((message): message is { role: 'user' | 'assistant'; content: string } => message !== null)
        .slice(-MAX_PROJECT_CONTEXT_MESSAGES_TO_SEND);
}

export function sessionKeysMatch(left?: string | null, right?: string | null): boolean {
    const a = normalizeAssistantSessionKey(left);
    const b = normalizeAssistantSessionKey(right);
    return !!a && a === b;
}

/** Busy and streaming keys are normalized. The open tab key may still use Windows separators. */
export function sessionKeyListHas(keys: Iterable<string> | undefined | null, sessionKey: string): boolean {
    if (!keys || !sessionKey) return false;
    const normalized = normalizeAssistantSessionKey(sessionKey);
    for (const key of keys) {
        if (key === sessionKey || (normalized && normalizeAssistantSessionKey(key) === normalized)) return true;
    }
    return false;
}

/**
 * Normalized session key of a live round that paints the visible transcript tail.
 *
 * The open tab's key and the round's key can differ while both describe the
 * same task: goal stages and the coding workbench keep the task-folder key
 * while the tab may use the workspace path. Matching only the tab key left
 * the composer idle and the header badge on a stale interrupted snapshot
 * while the visible thought kept streaming. A steer injection or a later
 * follow-up user row can sit above that assistant row, so only assistant rows
 * count and the scan stays bounded. A busy key can only match a row of the
 * round that is writing it now; an older row with the same owner still names
 * the same work.
 */
export function transcriptLiveWorkSessionKey(
    messages: readonly { role?: string; sessionKey?: string | null }[] | null | undefined,
    busySessionKeys: readonly string[] | null | undefined,
): string {
    const busy = new Set<string>();
    for (const key of busySessionKeys || []) {
        const normalized = normalizeAssistantSessionKey(key);
        if (normalized) busy.add(normalized);
    }
    if (busy.size === 0) return "";
    const rows = Array.isArray(messages) ? messages : [];
    const floor = Math.max(0, rows.length - 24);
    for (let index = rows.length - 1; index >= floor; index -= 1) {
        const message = rows[index];
        if (!message || message.role !== "assistant") continue;
        const owner = normalizeAssistantSessionKey(message.sessionKey);
        if (owner && busy.has(owner)) return owner;
    }
    return "";
}

/**
 * Live-work state for the open transcript, including a round that owns another
 * session key. The panel used to read only the tab's own sending/streaming
 * flags, so such a round left the composer idle and the badge on a stale
 * interrupted snapshot while the visible thought kept streaming.
 * `sessionKey` is the busy round's normalized key (passed to cancel).
 */
export function useTranscriptLiveWork(input: {
    messages: readonly { role?: string; sessionKey?: string | null }[] | null | undefined;
    busySessionKeys?: readonly string[] | null;
    streamingSessionKeys?: readonly string[] | null;
    busy: boolean;
    streaming: boolean;
}): { sessionKey: string; active: boolean; streaming: boolean } {
    const { messages, busySessionKeys, streamingSessionKeys, busy, streaming } = input;
    const busyKey = useMemo(
        () => transcriptLiveWorkSessionKey(messages, busySessionKeys),
        [busySessionKeys, messages],
    );
    const streamingKey = useMemo(
        () => transcriptLiveWorkSessionKey(messages, streamingSessionKeys),
        [messages, streamingSessionKeys],
    );
    return useMemo(() => ({
        sessionKey: busyKey,
        active: busy || streaming || !!busyKey,
        streaming: streaming || !!streamingKey,
    }), [busy, busyKey, streaming, streamingKey]);
}

/**
 * True only when this tab's session is still sending.
 * A busy key on another session must not count: the open tab can already be
 * 已完成 while the global sending flag stays true.
 */
export function assistantSessionIsSending(input: {
    sessionKey: string;
    sending: boolean;
    sendingSessionKey?: string | null;
    busySessionKeys?: readonly string[] | null;
    panelInFlightKeys?: Iterable<string> | null;
    fallbackRoundActive?: boolean;
}): boolean {
    const sessionKey = String(input.sessionKey || "");
    if (sessionKeyListHas(input.panelInFlightKeys, sessionKey)) return true;
    if (Array.isArray(input.busySessionKeys)) {
        const busy: string[] = [];
        for (const key of input.busySessionKeys) {
            const text = String(key || "").trim();
            if (text) busy.push(text);
        }
        return sessionKeyListHas(busy, sessionKey);
    }
    if (!input.sending) return false;
    const sendingKey = String(input.sendingSessionKey || "").trim();
    if (sendingKey) return sessionKeysMatch(sendingKey, sessionKey);
    return !!input.fallbackRoundActive;
}

export function messageBelongsToSession(message: ChatMessage, sessionKey: string): boolean {
    const owner = normalizeAssistantSessionKey(message.sessionKey);
    return owner === normalizeAssistantSessionKey(sessionKey);
}

export function messageBelongsToSessionOrLegacy(message: ChatMessage, sessionKey: string): boolean {
    const owner = normalizeAssistantSessionKey(message.sessionKey);
    return !owner || owner === normalizeAssistantSessionKey(sessionKey);
}

/**
 * goal-cont-<goalId>-<unixms>-<seq> shares <goalId> across stages.
 * A single trailing number is part of the id. goal-cont-test-1 and
 * goal-cont-test-2 are different continuations.
 */
function goalContinuationFamily(requestId?: string | null): string {
    const id = typeof requestId === "string" ? requestId.trim() : "";
    if (!id.startsWith("goal-cont-")) return "";
    const body = id.slice("goal-cont-".length);
    return body.replace(/-\d+-\d+$/, "") || body;
}

/**
 * Live rows that belong on this tab's saved transcript.
 * They match the open tab, a session key already on a history row, or the
 * goal id already on a history request id. An empty owner never matches on
 * its own. The bare desktop-user key is not a union owner.
 */
export function filterLiveProjectTranscriptMessages(
    history: readonly ChatMessage[] | null | undefined,
    live: readonly ChatMessage[] | null | undefined,
    activeSessionKey?: string | null,
): ChatMessage[] {
    const rows = Array.isArray(live) ? live : [];
    const saved = Array.isArray(history) ? history : [];
    const owners = new Set<string>();
    const goalFamilies = new Set<string>();
    for (const message of saved) {
        const owner = normalizeAssistantSessionKey(message?.sessionKey);
        if (owner && owner !== "desktop-user") owners.add(owner);
        const family = goalContinuationFamily(message?.requestId);
        if (family) goalFamilies.add(family);
    }
    const active = normalizeAssistantSessionKey(activeSessionKey);
    const accepted: ChatMessage[] = [];
    for (const message of rows) {
        const owner = normalizeAssistantSessionKey(message?.sessionKey);
        const family = goalContinuationFamily(message?.requestId);
        if (owner && owner === active) {
            accepted.push(message);
            continue;
        }
        if (owner && owner !== "desktop-user" && owners.has(owner)) {
            accepted.push(message);
            continue;
        }
        if (family && goalFamilies.has(family)) accepted.push(message);
    }
    return accepted;
}

/**
 * Project transcript for one tab.
 * A later key change must not hide the stage. A cleared empty tab stays
 * empty. An uncleared empty tab shows the accepted live rows.
 */
export function visibleProjectTranscript(input: {
    history?: ChatMessage[] | null;
    live?: ChatMessage[] | null;
    activeSessionKey?: string | null;
    trustMissingTimeline?: boolean;
    cleared?: boolean;
}): ChatMessage[] {
    const saved = Array.isArray(input.history) ? input.history : [];
    if (input.cleared && saved.length === 0) return saved;
    const accepted = filterLiveProjectTranscriptMessages(saved, input.live, input.activeSessionKey);
    if (accepted.length === 0) return saved;
    if (saved.length === 0) return accepted;
    return mergeProjectRoundHistory(saved, saved, accepted, undefined, !!input.trustMissingTimeline);
}

/**
 * A terminal response whose live round is already gone still belongs to its
 * session. Filing it there is how that task shows its own outcome. An idle
 * round already settled, and the bare desktop-user key is not a task owner.
 */
export function fileTerminalResponseWithoutRound(input: {
    hasRound: boolean;
    sessionKey?: string | null;
    renderable: boolean;
}): boolean {
    if (input.hasRound || !input.renderable) return false;
    const owner = normalizeAssistantSessionKey(input.sessionKey);
    return !!owner && owner !== "desktop-user";
}

/** Drop transcript turns that belong to a conversation cleared at floorMs. */
export function messageAfterSessionFloor(message: { timestamp?: number } | null | undefined, floorMs?: number | null): boolean {
    const floor = Number(floorMs || 0);
    if (!Number.isFinite(floor) || floor <= 0) return true;
    const ts = Number(message?.timestamp || 0);
    return Number.isFinite(ts) && ts >= floor;
}

/**
 * Copy an expert transcript onto the project tab of the paper it belongs to.
 * Session keys are rewritten so the project view does not filter them out.
 * Returns null when there is no user turn worth keeping.
 */
export function archiveExpertTranscriptForProject(
    projectPath: string | null | undefined,
    history: unknown[] | null | undefined,
): { projectPath: string; history: ChatMessage[] } | null {
    const path = normalizeProjectSessionPath(projectPath);
    if (!path || !Array.isArray(history) || history.length === 0) return null;
    const sessionKey = projectSessionKey(path);
    const kept: ChatMessage[] = [];
    let hasUser = false;
    for (const item of history) {
        if (!item || typeof item !== "object") continue;
        const message = item as ChatMessage;
        if (message.role === "user") hasUser = true;
        kept.push({ ...message, sessionKey });
    }
    if (!hasUser || kept.length === 0) return null;
    return { projectPath: path, history: kept };
}

export function projectSessionKey(projectPath?: string | null): string {
    const path = normalizeProjectSessionPath(projectPath);
    return path ? `desktop-user:${path}` : "";
}

/** Session key prefix shared by all expert conversations: desktop-user:expert:<id>. */
const EXPERT_SESSION_KEY_PREFIX = "desktop-user:expert:";
const ACP_SESSION_KEY_PREFIX = "desktop-user:acp:";
/** Stable sidebar identity for VS Code Mode B. Session ids change on reconnect. */
export const ACP_ASSISTANT_TAB_IDENTITY = "acp";
/** Durable task-management tag that binds a workspace row to an expert id. */
const EXPERT_TASK_SOURCE_PREFIX = "source:expert:";
const ASSISTANT_TAB_TASK_SOURCE_PREFIX = "source:assistant_tab:";
const ASSISTANT_TAB_TASK_BINDINGS_KEY = "ai_assistant_task_bindings";

export type AssistantTabTaskBinding = { projectPath: string; tabType: string; tabIdentity: string; sessionId?: string; title?: string };

function readAssistantTabTaskBindings(): Record<string, AssistantTabTaskBinding> {
    if (typeof localStorage === "undefined") return {};
    try {
        const raw = localStorage.getItem(ASSISTANT_TAB_TASK_BINDINGS_KEY);
        const parsed = raw ? JSON.parse(raw) : {};
        return parsed && typeof parsed === "object" ? parsed : {};
    } catch { return {}; }
}

function writeAssistantTabTaskBindings(bindings: Record<string, AssistantTabTaskBinding>) {
    try { localStorage.setItem(ASSISTANT_TAB_TASK_BINDINGS_KEY, JSON.stringify(bindings)); } catch { /* unavailable */ }
}

export function rememberAssistantTabTaskBinding(binding: AssistantTabTaskBinding): void {
    const path = normalizeProjectSessionPath(binding.projectPath);
    const type = String(binding.tabType || "").trim().toLowerCase();
    const identity = String(binding.tabIdentity || "").trim();
    if (!path || !type || !identity) return;
    const bindings = readAssistantTabTaskBindings();
    bindings[path] = { ...bindings[path], ...binding, projectPath: path, tabType: type, tabIdentity: identity };
    writeAssistantTabTaskBindings(bindings);
}

export function updateAssistantTabTaskSession(tabType: string, tabIdentity: string, sessionId: string): void {
    const type = String(tabType || "").trim().toLowerCase();
    const identity = String(tabIdentity || "").trim();
    const session = String(sessionId || "").trim();
    if (!type || !identity || !session) return;
    const bindings = readAssistantTabTaskBindings();
    let changed = false;
    for (const [path, binding] of Object.entries(bindings)) {
        const sameType = binding.tabType === type
            || (type === "group" && (binding.tabType === "discussion" || binding.tabType === "ve"));
        if (sameType && binding.tabIdentity === identity && binding.sessionId !== session) {
            bindings[path] = { ...binding, sessionId: session };
            changed = true;
        }
    }
    if (changed) writeAssistantTabTaskBindings(bindings);
}

export function assistantTabTaskBinding(projectPath: string): AssistantTabTaskBinding | null {
    const path = normalizeProjectSessionPath(projectPath);
    if (!path) return null;
    return readAssistantTabTaskBindings()[path] || null;
}

/** Return the secondary assistant tab type encoded in a durable task row. */
export function assistantTabTypeFromTaskTags(tags?: string[] | null): string {
    for (const rawTag of tags || []) {
        const tag = String(rawTag || "").trim();
        if (!tag.startsWith(ASSISTANT_TAB_TASK_SOURCE_PREFIX)) continue;
        const type = tag.slice(ASSISTANT_TAB_TASK_SOURCE_PREFIX.length).split(":", 1)[0].trim().toLowerCase();
        if (/^[a-z0-9_-]+$/.test(type)) return type;
    }
    return "";
}

/** Sidebar rows minted for a digital-employee chat. Those chats are not local tasks. */
export function isVEAssistantTabTaskItem(item: { tags?: unknown } | null | undefined): boolean {
    if (!item || typeof item !== "object") return false;
    const tags = Array.isArray(item.tags) ? item.tags.map((tag) => String(tag)) : [];
    return assistantTabTypeFromTaskTags(tags) === "ve";
}

/** Sidebar snapshot/list rows created for VS Code Mode B. */
export function isAutoACPAssistantTabTaskItem(item: { project_path?: unknown; tags?: unknown; name?: unknown } | null | undefined): boolean {
    if (!item || typeof item !== "object") return false;
    const tags = Array.isArray(item.tags) ? item.tags.map((tag) => String(tag)) : [];
    if (assistantTabTypeFromTaskTags(tags) === "acp") return true;
    const path = normalizeProjectSessionPath(typeof item.project_path === "string" ? item.project_path : "");
    const base = path.split("/").filter(Boolean).pop() || "";
    const dash = base.lastIndexOf("-");
    const slug = dash > 0 && /^\d{10,}$/.test(base.slice(dash + 1)) ? base.slice(0, dash) : base;
    if (slug.toLowerCase() !== "vs-code-acp") return false;
    const name = typeof item.name === "string" ? item.name.trim().toLowerCase() : "";
    return name === "" || name === "vs code / acp";
}

/** Return the expert identity carried by a durable task-management row. */
export function expertIDFromTaskTags(tags?: readonly string[] | null): string {
    for (const rawTag of tags || []) {
        const tag = String(rawTag || "").trim();
        if (!tag.startsWith(EXPERT_TASK_SOURCE_PREFIX)) continue;
        const expertID = tag.slice(EXPERT_TASK_SOURCE_PREFIX.length).trim();
        if (expertID) return expertID;
    }
    return "";
}

/**
 * The durable task-list row that corresponds to the currently visible AI tab.
 * Local / VE / group tabs have no task-list row, so this is null and the
 * sidebar highlight must clear.
 */
export type ActiveAssistantTaskIdentity = {
    projectPath?: string;
    expertId?: string;
    cloudWorkspaceId?: string;
};

/** Collapse empty / mixed identities to null so the sidebar highlight can clear. */
export function coerceActiveAssistantTask(
    identity?: ActiveAssistantTaskIdentity | null,
): ActiveAssistantTaskIdentity | null {
    if (!identity) return null;
    const expertId = String(identity.expertId || "").trim();
    if (expertId) {
        // Each launch of an expert is its own task. The path is what separates
        // those rows: dropping it makes every book of this expert the open
        // one, so one running turn lights them all and a stop looks shared.
        // A tab that has not been bound to a task yet still matches by expert.
        const projectPath = normalizeProjectSessionPath(identity.projectPath);
        return projectPath ? { expertId, projectPath } : { expertId };
    }
    const projectPath = normalizeProjectSessionPath(identity.projectPath);
    if (!projectPath) return null;
    const cloudWorkspaceId = String(identity.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(projectPath);
    return cloudWorkspaceId ? { projectPath, cloudWorkspaceId } : { projectPath };
}

export function sameActiveAssistantTask(
    a?: ActiveAssistantTaskIdentity | null,
    b?: ActiveAssistantTaskIdentity | null,
): boolean {
    const left = coerceActiveAssistantTask(a);
    const right = coerceActiveAssistantTask(b);
    return (left?.expertId || "") === (right?.expertId || "")
        && (left?.projectPath || "") === (right?.projectPath || "")
        && (left?.cloudWorkspaceId || "") === (right?.cloudWorkspaceId || "");
}

export function activeAssistantTaskIdentity(tab: {
    type?: string;
    projectPath?: string;
    cloudWorkspaceId?: string;
    expertId?: string;
} | null | undefined, workingDir?: string | null): ActiveAssistantTaskIdentity | null {
    if (!tab) return null;
    if (tab.type === "expert") return coerceActiveAssistantTask({ expertId: tab.expertId, projectPath: tab.projectPath });
    if (tab.type === "project") {
        return coerceActiveAssistantTask({
            projectPath: tab.projectPath || workingDir || undefined,
            cloudWorkspaceId: String(tab.cloudWorkspaceId || "").trim() || cloudWorkspaceIdFromPath(tab.projectPath) || cloudWorkspaceIdFromPath(workingDir),
        });
    }
    return null;
}

/** Session key for an expert with no task path. Aligns with the backend userID. */
export function expertSessionKey(expertId?: string | null): string {
    const id = String(expertId || "").trim();
    return id ? `${EXPERT_SESSION_KEY_PREFIX}${id}` : "";
}

/** Separates the expert id from the task path. Expert ids cannot contain ":". */
const EXPERT_TASK_SESSION_MARK = ":task:";

/**
 * Agent session owned by one expert task. An empty path stays on the expert
 * key. The path is canonicalized so a Windows bind and a slash form name the
 * same session as the backend.
 */
export function expertTaskSessionKey(expertId?: string | null, projectPath?: string | null): string {
    const base = expertSessionKey(expertId);
    if (!base) return "";
    const path = normalizeProjectSessionPath(projectPath || "");
    if (!path) return base;
    return `${base}${EXPERT_TASK_SESSION_MARK}${path}`;
}

/**
 * Session of an expert task opened on its own project tab. The newest task
 * uses the expert tab. An older row keeps a project tab, and that tab has to
 * follow this session or a running turn never appears there. A copy keeps
 * the project-path session.
 */
export function expertSessionForProjectTask(
    _tasks: ReadonlyArray<{ project_path?: string | null; projectPath?: string | null; tags?: readonly string[] | null }> | null | undefined,
    _projectPath?: string | null,
): string {
    // A task that calls an expert keeps the task-record session. The expert
    // id is not a second session, including when several tasks share a directory.
    return "";
}

/**
 * A project tab for an older expert task queues on that task's session key.
 * Draining it through the expert tab would send the text as whichever task
 * the expert tab is showing now.
 */
export function projectTabOwnsExpertQueue(tabType?: string | null, queueSessionKey?: string | null): boolean {
    return tabType === "project" && isExpertSessionKey(queueSessionKey) && !!expertIdFromSessionKey(queueSessionKey);
}

export function isExpertSessionKey(sessionKey?: string | null): boolean {
    return typeof sessionKey === "string" && sessionKey.trim().startsWith(EXPERT_SESSION_KEY_PREFIX);
}

export function isACPAssistantSessionKey(sessionKey?: string | null): boolean {
    return typeof sessionKey === "string" && sessionKey.trim().startsWith(ACP_SESSION_KEY_PREFIX);
}

/**
 * Discussion tabs must not open if their sidebar row cannot be saved.
 * A digital-employee chat has no task-list row, so a missing registration must
 * not block the conversation. ACP is a VS Code connection: a dismissed or
 * missing sidebar row must not block the mirror tab, or a deleted
 * "VS Code / ACP" task would hide the chat.
 */
export function shouldBlockAssistantTabOpenOnTaskRegistration(tabType?: string | null): boolean {
    const type = String(tabType || "").trim().toLowerCase();
    return type !== "acp" && type !== "ve";
}

/** Reverse of expertSessionKey: extract the expert id, or "" for non-expert keys. */
export function expertIdFromSessionKey(sessionKey?: string | null): string {
    const key = typeof sessionKey === "string" ? sessionKey.trim() : "";
    if (!key.startsWith(EXPERT_SESSION_KEY_PREFIX)) return "";
    let rest = key.slice(EXPERT_SESSION_KEY_PREFIX.length).trim();
    const cut = rest.indexOf(EXPERT_TASK_SESSION_MARK);
    if (cut >= 0) rest = rest.slice(0, cut).trim();
    return rest;
}

/**
 * Identities the sidebar can mark as running. A task-scoped expert session
 * contributes its project path only: publishing the expert id as well would
 * mark every sibling row, and only the newest one would light up.
 */
export function busyTaskRunIdentities(busySessionKeys: string[]): { projectPaths: string[]; expertIds: string[] } {
    const projectPaths = Array.from(new Set(
        busySessionKeys.map(key => projectPathFromSessionKey(key)).filter(Boolean),
    )).sort();
    const expertIds = Array.from(new Set(
        busySessionKeys
            .filter(key => !projectPathFromSessionKey(key))
            .map(key => expertIdFromSessionKey(key))
            .filter(Boolean),
    )).sort();
    return { projectPaths, expertIds };
}

/**
 * Publishes every busy task identity (normalized project paths and expert
 * IDs, deduped and sorted for a stable payload) so the sidebar can mark all
 * concurrently running task rows as in progress — including runs that keep
 * executing as detached rounds after the user switches away from their tab.
 * Non-project sessions (local assistant, ACP) carry no identity and drop out.
 */
export function useBusyTaskRunsSignal(
    busySessionKeys: string[],
    onChange?: (runs: { projectPaths: string[]; expertIds: string[] }) => void,
) {
    useEffect(() => {
        if (typeof onChange !== "function") return;
        onChange(busyTaskRunIdentities(busySessionKeys));
    }, [busySessionKeys, onChange]);
}

export function projectPathFromSessionKey(sessionKey?: string | null): string {
    const key = typeof sessionKey === "string" ? sessionKey.trim() : "";
    const prefix = "desktop-user:";
    if (!key.startsWith(prefix)) return "";
    if (isACPAssistantSessionKey(key)) return "";
    // An expert key without a task path is an id, not a directory. A per-task
    // key carries the path after the first ":task:" mark.
    if (isExpertSessionKey(key)) {
        const rest = key.slice(EXPERT_SESSION_KEY_PREFIX.length);
        const cut = rest.indexOf(EXPERT_TASK_SESSION_MARK);
        if (cut < 0) return "";
        return normalizeProjectSessionPath(rest.slice(cut + EXPERT_TASK_SESSION_MARK.length));
    }
    let rest = key.slice(prefix.length);
    // A project-less background chat task is desktop-user:task:<id>. "task" is
    // not a directory (mirrors projectSessionOwnerID).
    if (rest.startsWith("task:")) return "";
    // A background chat task of a project runs as
    // desktop-user:<project>:task:<id>; its worker still belongs to that project.
    const taskCut = rest.lastIndexOf(":task:");
    if (taskCut > 0) rest = rest.slice(0, taskCut);
    return normalizeProjectSessionPath(rest);
}

/** Remove matching tab metadata and history blobs from localStorage. */
function purgeLocalTabCacheByIDs(deletedIDs: Set<string>): void {
    if (deletedIDs.size === 0 || typeof localStorage === "undefined") return;
    try {
        const rawTabs = localStorage.getItem(PROJECT_TABS_STORAGE_KEY);
        if (rawTabs) {
            const tabs = JSON.parse(rawTabs);
            if (Array.isArray(tabs)) {
                const keptTabs = tabs.filter(tab => !deletedIDs.has(String(tab?.id || "")));
                if (keptTabs.length === 0) localStorage.removeItem(PROJECT_TABS_STORAGE_KEY);
                else if (keptTabs.length !== tabs.length) {
                    localStorage.setItem(PROJECT_TABS_STORAGE_KEY, JSON.stringify(keptTabs));
                }
            }
        }

        const rawHistories = localStorage.getItem(PROJECT_TAB_HISTORY_STORAGE_KEY);
        if (!rawHistories) return;
        const histories = JSON.parse(rawHistories);
        if (!histories || typeof histories !== "object") return;
        let changed = false;
        for (const id of deletedIDs) {
            if (Object.prototype.hasOwnProperty.call(histories, id)) {
                delete histories[id];
                changed = true;
            }
        }
        if (!changed) return;
        if (Object.keys(histories).length === 0) localStorage.removeItem(PROJECT_TAB_HISTORY_STORAGE_KEY);
        else localStorage.setItem(PROJECT_TAB_HISTORY_STORAGE_KEY, JSON.stringify(histories));
    } catch {
        // A malformed or unavailable browser cache must not block task deletion.
    }
}

// A task deletion is stronger than closing a tab: no browser-side tab metadata
// or orphaned history for that project may survive to be restored later.
export function purgeDeletedProjectTabLocalCache(projectPath?: string | null): void {
    const normalizedPath = normalizeProjectSessionPath(projectPath);
    if (!normalizedPath || typeof localStorage === "undefined") return;
    // Cloud tasks persist tabs under the local cache path while the deletion
    // arrives with the durable list-row path; the workspace id embedded in the
    // path bridges the two so no orphaned cache entry survives.
    const workspaceId = cloudWorkspaceIdFromPath(normalizedPath);
    try {
        // Task aliases (VE/group tabs) keep their identity in a separate
        // binding map. Drop that entry together with the deleted task so a
        // future task reusing the path cannot inherit a stale session.
        const bindings = readAssistantTabTaskBindings();
        if (Object.prototype.hasOwnProperty.call(bindings, normalizedPath)) {
            delete bindings[normalizedPath];
            writeAssistantTabTaskBindings(bindings);
        }
        const rawTabs = localStorage.getItem(PROJECT_TABS_STORAGE_KEY);
        if (!rawTabs) return;
        const tabs = JSON.parse(rawTabs);
        if (!Array.isArray(tabs)) return;

        const deletedIDs = new Set(
            tabs
                .filter(tab => normalizeProjectSessionPath(tab?.projectPath) === normalizedPath
                    || (!!workspaceId && (String(tab?.cloudWorkspaceId || "") === workspaceId || cloudWorkspaceIdFromPath(tab?.projectPath) === workspaceId)))
                .map(tab => String(tab.id || ""))
                .filter(Boolean),
        );
        purgeLocalTabCacheByIDs(deletedIDs);
    } catch {
        // A malformed or unavailable browser cache must not block task deletion.
    }
}

/**
 * Expert tabs are keyed by expert id (tab id `expert-<id>`), not by the durable
 * task workspace path. Deleting an expert task must purge this separate cache or
 * the next open resurrects the closed conversation from localStorage.
 */
export function purgeDeletedExpertTabLocalCache(expertId?: string | null): void {
    const id = String(expertId || "").trim();
    if (!id || typeof localStorage === "undefined") return;
    const tabId = expertTabId(id);
    try {
        const rawTabs = localStorage.getItem(PROJECT_TABS_STORAGE_KEY);
        const deletedIDs = new Set<string>([tabId]);
        if (rawTabs) {
            const tabs = JSON.parse(rawTabs);
            if (Array.isArray(tabs)) {
                for (const tab of tabs) {
                    const tabExpertId = String(tab?.expertId || "").trim();
                    const storedId = String(tab?.id || "").trim();
                    if (tab?.type === "expert" && (tabExpertId === id || storedId === tabId)) {
                        if (storedId) deletedIDs.add(storedId);
                    }
                }
            }
        }
        purgeLocalTabCacheByIDs(deletedIDs);
    } catch {
        // A malformed or unavailable browser cache must not block task deletion.
    }
}

/**
 * Session keys that belong to this expert. A task key and the unscoped
 * expert key both count: the next scheduled launch of the same expert
 * resets the one shared tab, so it has to see every live turn.
 */
export function sessionKeysForExpert(
    expertId: string | null | undefined,
    sessionKeys: readonly (string | null | undefined)[],
): string[] {
    const id = String(expertId || "").trim();
    if (!id) return [];
    const seen = new Set<string>();
    const keys: string[] = [];
    for (const raw of sessionKeys) {
        const key = normalizeAssistantSessionKey(raw);
        if (!key || expertIdFromSessionKey(key) !== id || seen.has(key)) continue;
        seen.add(key);
        keys.push(key);
    }
    return keys;
}

export function normalizeAssistantSessionKey(sessionKey?: string | null): string {
    const key = typeof sessionKey === "string" ? sessionKey.trim() : "";
    if (!key) return "";
    const prefix = "desktop-user:";
    if (!key.startsWith(prefix)) return key;
    if (isACPAssistantSessionKey(key)) return key;
    // Rebuild an expert task key so slash and drive-letter forms match. An
    // expert id without a task path stays opaque.
    if (isExpertSessionKey(key)) {
        const id = expertIdFromSessionKey(key);
        if (!id) return key;
        const path = projectPathFromSessionKey(key);
        return path ? expertTaskSessionKey(id, path) : expertSessionKey(id);
    }
    const path = normalizeProjectSessionPath(key.slice(prefix.length));
    return path ? `${prefix}${path}` : "desktop-user";
}

export function logAIPanelDiagnostic(payload: Record<string, unknown>) {
    const logFrontendDiagnostic = typeof window !== "undefined"
        ? (window as any).go?.main?.App?.LogFrontendDiagnostic
        : undefined;
    if (typeof logFrontendDiagnostic !== "function") return;
    try {
        void Promise.resolve(logFrontendDiagnostic({ tag: "ai-panel", ...payload })).catch(() => {});
    } catch {
        // diagnostics only
    }
}

export function messageIsLocalSession(message: ChatMessage): boolean {
    const owner = normalizeAssistantSessionKey(message.sessionKey);
    return !owner || owner === "desktop-user";
}

function liveTimelineSame(left: ChatMessage["codingTimeline"], right: ChatMessage["codingTimeline"]): boolean {
    if (left === right) return true;
    if (!left || !right || left.length !== right.length) return false;
    for (let i = 0; i < left.length; i += 1) {
        if (left[i] !== right[i]) return false;
    }
    return true;
}

/** Timeline rows are compared by identity above. Stringifying them copies the whole thought. */
function messageWithoutLiveTimeline(message: ChatMessage): Omit<ChatMessage, "codingTimeline" | "pendingCodingThoughts"> {
    if (!message.codingTimeline && !message.pendingCodingThoughts) return message;
    const { codingTimeline: _timeline, pendingCodingThoughts: _pending, ...rest } = message;
    return rest;
}

export function chatHistoriesEquivalent(left: ChatMessage[] | undefined, right: ChatMessage[]): boolean {
    const a = Array.isArray(left) ? left : [];
    if (a.length !== right.length) return false;
    for (let i = 0; i < a.length; i += 1) {
        const leftMessage = a[i];
        const rightMessage = right[i];
        // The common live-sync path reuses message objects that did not change.
        // Avoid serializing large markdown/tool payloads for those entries.
        if (leftMessage === rightMessage) continue;
        if (leftMessage.id !== rightMessage.id || leftMessage.role !== rightMessage.role || leftMessage.timestamp !== rightMessage.timestamp) return false;
        // A streamed token appends. Length and direct string equality catch
        // text/reasoning changes without serializing the full message object.
        if ((leftMessage.content || "") !== (rightMessage.content || "")) return false;
        if ((leftMessage.reasoning || "") !== (rightMessage.reasoning || "")) return false;
        if (!liveTimelineSame(leftMessage.codingTimeline, rightMessage.codingTimeline)) return false;
        if (!liveTimelineSame(leftMessage.pendingCodingThoughts, rightMessage.pendingCodingThoughts)) return false;
        // This predicate guards a persistence write, not just a text rerender.
        // Comparing a selected subset silently loses later updates such as an
        // injection label, task actions, or file evidence after switching tabs.
        // ChatMessage is intentionally data-only, so a structural comparison is
        // safe and keeps saved history faithful to the bubble the user saw.
        if (JSON.stringify(messageWithoutLiveTimeline(leftMessage)) !== JSON.stringify(messageWithoutLiveTimeline(rightMessage))) return false;
    }
    return true;
}
