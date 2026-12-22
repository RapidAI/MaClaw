import { capReasoningForDisplay } from "./assistantReasoningBody";
import type { ChatMessage, CodingAgentTimelineItem } from "./useAIAssistant";

const resolvedUnfinishedSlotStatuses = new Set(["resumed", "completed", "dismissed"]);

/** A recovery card still waiting for resume or dismiss. Resolved slots stay in history. */
export function messageHasPendingUnfinishedSlot(message: ChatMessage): boolean {
    const slot = message.unfinishedSlot;
    if (!slot || (slot.actions?.length ?? 0) === 0) return false;
    const status = String(slot.status || "").trim().toLowerCase();
    return !resolvedUnfinishedSlotStatuses.has(status);
}

/** Slot id for a card that still needs a choice. Blank ids are not collapsed together. */
export function pendingUnfinishedSlotID(message: ChatMessage): string {
    if (!messageHasPendingUnfinishedSlot(message)) return "";
    return String(message.unfinishedSlot?.slotID || "").trim();
}

/** The latest assistant turn failed. A later prose or completed turn clears it. */
export function latestAssistantTurnIncomplete(messages: ChatMessage[]): boolean {
    for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i].role !== "assistant") continue;
        return messages[i].resultStatus === "incomplete";
    }
    return false;
}

/** Latest pending recovery status, or "" when every card is resolved. */
export function latestPendingUnfinishedStatus(messages: ChatMessage[]): string {
    let status = "";
    for (const message of messages) {
        if (!messageHasPendingUnfinishedSlot(message)) continue;
        status = String(message.unfinishedSlot?.status || "").trim().toLowerCase() || "unfinished";
    }
    return status;
}

function pendingSlotKeepRank(message: ChatMessage): number {
    if ((message.reasoning || "").trim() || (message.codingTimeline?.length ?? 0) > 0 || message.fields?.length || message.confirmation || message.localFilePath || (message.localFilePaths?.length ?? 0) > 0 || message.thumbnailBase64 || message.imageKey) {
        return 4;
    }
    const content = (message.content || "").trim();
    if (!content) return 0;
    if ((message.id || "").startsWith("startup-recovery-")) return 1;
    if (content.length <= 180 && /^(检测到未完成任务|偵測到未完成任務|Detected an unfinished task:)/.test(content)) return 2;
    return 3;
}

function keepPendingSlotIndex(messages: ChatMessage[], indexes: number[]): number {
    return indexes.reduce((best, index) => {
        const rank = pendingSlotKeepRank(messages[index]);
        const bestRank = pendingSlotKeepRank(messages[best]);
        if (rank !== bestRank) return rank > bestRank ? index : best;
        const leftTime = messages[index].timestamp || 0;
        const rightTime = messages[best].timestamp || 0;
        if (leftTime !== rightTime) return leftTime > rightTime ? index : best;
        return (messages[index].id || "") > (messages[best].id || "") ? index : best;
    });
}

/**
 * Startup recovery and the next user turn can each project the same slot.
 * Drop the extra notice and keep a reply that still has its own reasoning.
 */
function recoverySlotGroupID(message: ChatMessage): string {
    return String(message.unfinishedSlot?.slotID || "").trim();
}

export function collapseDuplicatePendingUnfinishedSlots(messages: ChatMessage[]): ChatMessage[] {
    let indexesBySlot: Map<string, number[]> | null = null;
    for (let index = 0; index < messages.length; index += 1) {
        const slotID = recoverySlotGroupID(messages[index]);
        if (!slotID) continue;
        if (!indexesBySlot) indexesBySlot = new Map();
        const indexes = indexesBySlot.get(slotID);
        if (indexes) indexes.push(index);
        else indexesBySlot.set(slotID, [index]);
    }
    if (!indexesBySlot) return messages;
    let drop: Set<number> | null = null;
    for (const indexes of indexesBySlot.values()) {
        if (indexes.length < 2) continue;
        const keep = keepPendingSlotIndex(messages, indexes);
        for (const index of indexes) {
            if (index !== keep) {
                if (!drop) drop = new Set();
                drop.add(index);
            }
        }
    }
    if (!drop || drop.size === 0) return messages;
    return messages.filter((_, index) => !drop!.has(index));
}

export const PROJECT_TAB_MSG_IDS_KEY = 'ai-assistant-project-tab-msg-ids';

export function loadProjectTabMsgIds(): Set<string> {
    try {
        const raw = localStorage.getItem(PROJECT_TAB_MSG_IDS_KEY);
        if (raw) {
            const arr = JSON.parse(raw);
            if (Array.isArray(arr)) return new Set(arr as string[]);
        }
    } catch { /* ignore */ }
    return new Set<string>();
}

export function mergeChatMessages(...groups: Array<unknown[] | undefined>): ChatMessage[] {
    // Linked list instead of array.splice: inserting a fresh row after the
    // previous row of its group must not shift every later row and renumber
    // the whole id index (O(n²) for steers/late rows inserted mid-transcript).
    const nodes: Array<{ message: ChatMessage; prev: number; next: number }> = [];
    const indexById = new Map<string, number>();
    let head = -1;
    let tail = -1;
    const appendNode = (message: ChatMessage, id: string): number => {
        const nodeIndex = nodes.length;
        nodes.push({ message, prev: tail, next: -1 });
        if (tail >= 0) nodes[tail].next = nodeIndex;
        else head = nodeIndex;
        tail = nodeIndex;
        if (id) indexById.set(id, nodeIndex);
        return nodeIndex;
    };
    const insertAfter = (anchorIndex: number, message: ChatMessage, id: string): number => {
        const nodeIndex = nodes.length;
        const nextIndex = nodes[anchorIndex].next;
        nodes.push({ message, prev: anchorIndex, next: nextIndex });
        nodes[anchorIndex].next = nodeIndex;
        if (nextIndex >= 0) nodes[nextIndex].prev = nodeIndex;
        else tail = nodeIndex;
        if (id) indexById.set(id, nodeIndex);
        return nodeIndex;
    };
    for (const group of groups) {
        if (!Array.isArray(group)) continue;
        // A new id belongs after the previous row of this same list. Appending
        // it past rows the list still has later would pull a steer out of its
        // round and onto the tail of the next turn.
        let anchor = -1;
        for (const message of group) {
            if (!message || typeof message !== "object") continue;
            const chatMessage = message as ChatMessage;
            const id = typeof chatMessage.id === "string" ? chatMessage.id : "";
            if (id) {
                const existingNodeIndex = indexById.get(id);
                if (existingNodeIndex !== undefined) {
                    const existingMessage = nodes[existingNodeIndex].message;
                    nodes[existingNodeIndex].message = withKeptGoalStageFields(existingMessage, chatMessage);
                    // A goal checklist card is a singleton updated in place before
                    // the goal continuation rounds. Reset the anchor so later user
                    // commands and replies append to the transcript tail instead of
                    // inserting after the card (or after the pre-goal turn before it).
                    anchor = (isGoalChecklistSingleton(existingMessage, id) || isGoalChecklistSingleton(chatMessage, id))
                        ? -1
                        : existingNodeIndex;
                    continue;
                }
            }
            const nodeIndex = anchor >= 0 ? insertAfter(anchor, chatMessage, id) : appendNode(chatMessage, id);
            anchor = isGoalChecklistSingleton(chatMessage, id) ? -1 : nodeIndex;
        }
    }
    const merged: ChatMessage[] = [];
    for (let nodeIndex = head; nodeIndex >= 0; nodeIndex = nodes[nodeIndex].next) {
        merged.push(nodes[nodeIndex].message);
    }
    return merged;
}

function isGoalChecklistSingleton(message: ChatMessage, id: string): boolean {
    return message.kind === "goalChecklist" || id.startsWith("goal-checklist:");
}

/** A thinner later row must not drop the stage command or the filed-report flag. */
function withKeptGoalStageFields(earlier: ChatMessage, later: ChatMessage): ChatMessage {
    const goalStageCommand = later.goalStageCommand || earlier.goalStageCommand;
    const goalStageSettled = !!(later.goalStageSettled || earlier.goalStageSettled);
    if ((goalStageCommand || undefined) === (later.goalStageCommand || undefined) && goalStageSettled === !!later.goalStageSettled) {
        return later;
    }
    return {
        ...later,
        ...(goalStageCommand ? { goalStageCommand } : {}),
        ...(goalStageSettled ? { goalStageSettled: true } : {}),
    };
}

type CodingTrail = NonNullable<ChatMessage["codingTimeline"]>;
type CodingTrailItem = CodingTrail[number];

/** Inclusive transport span. Sequence 0 is unset and must not overlap every row. */
function positiveSpan(item: CodingTrailItem): [number, number] | null {
    const start = item.sequence > 0 ? item.sequence : 0;
    if (start <= 0) return null;
    const last = item.lastSequence && item.lastSequence > start ? item.lastSequence : start;
    return [start, last];
}

function eventHitsSpan(events: number[] | undefined, span: [number, number] | null): boolean {
    if (!events || !span) return false;
    const [start, end] = span;
    for (const sequence of events) {
        if (sequence >= start && sequence <= end) return true;
    }
    return false;
}

function eventsIntersect(left: number[] | undefined, right: number[] | undefined): boolean {
    if (!left || !right) return false;
    for (const sequence of left) {
        if (sequence <= 0) continue;
        for (const other of right) {
            if (sequence === other) return true;
        }
    }
    return false;
}

/**
 * A finished tool keeps its start sequence and records the finish beside it.
 * Those two rows are one event. The same id is one row even when only the
 * later copy has a transport sequence: the list key is that id, so keeping
 * both paints the stale copy and drops the edit.
 */
function timelineItemsOverlap(earlier: CodingTrailItem, later: CodingTrailItem): boolean {
    if (!!earlier.id && earlier.id === later.id) return true;
    const left = positiveSpan(earlier);
    const right = positiveSpan(later);
    if (left && right && left[0] <= right[1] && right[0] <= left[1]) return true;
    if (eventHitsSpan(later.eventSequences, left) || eventHitsSpan(earlier.eventSequences, right)) return true;
    if (eventsIntersect(earlier.eventSequences, later.eventSequences)) return true;
    return false;
}

function mergeSortedSpans(spans: Array<[number, number]>): Array<[number, number]> {
    if (spans.length <= 1) return spans;
    spans.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
    const merged: Array<[number, number]> = [spans[0]];
    for (let i = 1; i < spans.length; i++) {
        const cur = spans[i];
        const last = merged[merged.length - 1];
        if (cur[0] <= last[1]) {
            if (cur[1] > last[1]) last[1] = cur[1];
        } else {
            merged.push([cur[0], cur[1]]);
        }
    }
    return merged;
}

function spanOverlapsMerged(merged: Array<[number, number]>, start: number, end: number): boolean {
    let lo = 0;
    let hi = merged.length - 1;
    while (lo <= hi) {
        const mid = (lo + hi) >> 1;
        const [s, e] = merged[mid];
        if (end < s) hi = mid - 1;
        else if (start > e) lo = mid + 1;
        else return true;
    }
    return false;
}

function pointInMergedSpans(merged: Array<[number, number]>, point: number): boolean {
    let lo = 0;
    let hi = merged.length - 1;
    while (lo <= hi) {
        const mid = (lo + hi) >> 1;
        const [s, e] = merged[mid];
        if (point < s) hi = mid - 1;
        else if (point > e) lo = mid + 1;
        else return true;
    }
    return false;
}

/**
 * Groups are older snapshot, then live message. The live copy replaces rows
 * it overlaps, including the same trail id. A row it never reached stays.
 * When nothing earlier survives, the live array is reused so an append-only
 * token does not allocate.
 */
function unionCodingTrails(earlier: CodingTrail, later: CodingTrail): CodingTrail {
    if (earlier.length === 0) return later;
    if (later.length === 0) return earlier;
    // Fast path for append-only streaming: every earlier item matches the
    // leading prefix of `later` by id, so nothing from `earlier` survives.
    if (later.length >= earlier.length) {
        let allPrefixMatched = true;
        for (let i = 0; i < earlier.length; i++) {
            const id = earlier[i].id;
            if (!id || id !== later[i].id) {
                allPrefixMatched = false;
                break;
            }
        }
        if (allPrefixMatched) return later;
    }
    // Small trails stay allocation-free with the direct scan.
    if (earlier.length * later.length <= 64) {
        const kept: CodingTrailItem[] = [];
        for (const item of earlier) {
            let overlaps = false;
            for (const next of later) {
                if (!timelineItemsOverlap(item, next)) continue;
                overlaps = true;
                break;
            }
            if (!overlaps) kept.push(item);
        }
        if (kept.length === 0) return later;
        const combined = kept.concat(later);
        combined.sort((left, right) => (left.sequence || 0) - (right.sequence || 0));
        return combined;
    }
    // Indexed O((E + L) log L) overlap check for long coding trails.
    const laterIds = new Set<string>();
    const laterEvents = new Set<number>();
    const rawSpans: Array<[number, number]> = [];
    for (const next of later) {
        if (next.id) laterIds.add(next.id);
        const span = positiveSpan(next);
        if (span) rawSpans.push(span);
        if (next.eventSequences) {
            for (const seq of next.eventSequences) {
                if (seq > 0) laterEvents.add(seq);
            }
        }
    }
    const mergedLaterSpans = mergeSortedSpans(rawSpans);
    const sortedLaterEvents = laterEvents.size > 0 ? Array.from(laterEvents).sort((a, b) => a - b) : null;
    const kept: CodingTrailItem[] = [];
    for (const item of earlier) {
        if (item.id && laterIds.has(item.id)) continue;
        const left = positiveSpan(item);
        if (left) {
            if (mergedLaterSpans.length > 0 && spanOverlapsMerged(mergedLaterSpans, left[0], left[1])) continue;
            if (sortedLaterEvents) {
                // Binary search for any later event inside [left[0], left[1]].
                let lo = 0;
                let hi = sortedLaterEvents.length;
                while (lo < hi) {
                    const mid = (lo + hi) >> 1;
                    if (sortedLaterEvents[mid] < left[0]) lo = mid + 1;
                    else hi = mid;
                }
                if (lo < sortedLaterEvents.length && sortedLaterEvents[lo] <= left[1]) continue;
            }
        }
        let hitEvent = false;
        if (item.eventSequences) {
            for (const seq of item.eventSequences) {
                if (seq <= 0) continue;
                if (laterEvents.has(seq) || (mergedLaterSpans.length > 0 && pointInMergedSpans(mergedLaterSpans, seq))) {
                    hitEvent = true;
                    break;
                }
            }
        }
        if (!hitEvent) kept.push(item);
    }
    if (kept.length === 0) return later;
    const combined = kept.concat(later);
    combined.sort((left, right) => (left.sequence || 0) - (right.sequence || 0));
    return combined;
}

function absorbCodingTrail(trails: Map<string, CodingTrail>, message: ChatMessage) {
    const trail = message.codingTimeline;
    if (!message.id || !trail?.length) return;
    const previous = trails.get(message.id);
    if (!previous) {
        trails.set(message.id, trail);
        return;
    }
    if (previous === trail) return;
    trails.set(message.id, unionCodingTrails(previous, trail));
}

/**
 * Finish a project round into one transcript.
 * A later row replaces the same id. Coding trails union by event span:
 * a later item replaces any earlier item it overlaps, and an earlier item
 * the later copy never reached stays. An error row clears that trail on purpose.
 */
export function mergeProjectRoundHistory(
    visible: ChatMessage[] | undefined,
    saved: ChatMessage[] | undefined,
    fresh: ChatMessage[] | undefined,
    held?: ChatMessage[] | undefined,
    // While this session is still sending, the live message is the authority.
    // A copy that left the coding trail must not have the saved trail painted
    // back beside 正在访问模型. Another session's busy flag does not count.
    // Settle still restores a thinner final row.
    trustMissingTimeline = false,
): ChatMessage[] {
    const groups = [visible, saved, held, fresh];
    const uniqueGroups: ChatMessage[][] = [];
    const seenGroups = new Set<ChatMessage[]>();
    for (const group of groups) {
        if (!Array.isArray(group) || seenGroups.has(group)) continue;
        seenGroups.add(group);
        uniqueGroups.push(group);
    }
    const merged = mergeChatMessages(...uniqueGroups);
    const trails = new Map<string, CodingTrail>();
    for (const group of uniqueGroups) {
        for (const message of group) {
            if (message && typeof message === "object") absorbCodingTrail(trails, message as ChatMessage);
        }
    }
    if (trails.size === 0) return merged;
    let changed = false;
    const next = merged.map(message => {
        if (message.role === "error") return message;
        const best = trails.get(message.id);
        if (!best || message.codingTimeline === best) return message;
        if (trustMissingTimeline && !(message.codingTimeline?.length)) return message;
        changed = true;
        return { ...message, codingTimeline: best };
    });
    return changed ? next : merged;
}

function assistantSubstantiveBody(message: ChatMessage): boolean {
    if ((message.content || "").trim()) return true;
    if ((message.fields?.length ?? 0) > 0) return true;
    if ((message.codingTimeline?.length ?? 0) > 0) return true;
    // A question/approval card can be the round's only body. Treating it as
    // empty kept the pre-card row in tab history and dropped its buttons.
    if ((message.actions?.length ?? 0) > 0) return true;
    if (message.confirmation || message.unfinishedSlot) return true;
    return (message.pendingCodingThoughts?.length ?? 0) > 0;
}

/** True when a tool row was added, removed, or replaced. Thought text does not count. */
function codingProgressRowsChanged(
    before: ChatMessage["codingTimeline"] | undefined,
    next: ChatMessage["codingTimeline"] | undefined,
): boolean {
    if (before === next) return false;
    let left = 0;
    let right = 0;
    const leftCount = before?.length ?? 0;
    const rightCount = next?.length ?? 0;
    while (left < leftCount || right < rightCount) {
        while (left < leftCount && before![left]?.kind !== "progress") left += 1;
        while (right < rightCount && next![right]?.kind !== "progress") right += 1;
        if (left >= leftCount || right >= rightCount) return left < leftCount || right < rightCount;
        const prevItem = before![left];
        const nextItem = next![right];
        if (prevItem !== nextItem && (prevItem.content || "") !== (nextItem.content || "")) return true;
        left += 1;
        right += 1;
    }
    return false;
}

/**
 * True when tab history should commit during a stream.
 * Token appends keep the previous prefix and stay on the stream ref.
 * A stage report, a field chip, a new or updated tool row, the first thought,
 * or an action/approval card commits.
 * A thought revision stays on the stream ref.
 */
export function projectHistorySubstantiveDelta(previous: ChatMessage[] | undefined, next: ChatMessage[]): boolean {
    const beforeById = new Map<string, ChatMessage>();
    for (const message of previous || []) {
        if (message?.id) beforeById.set(message.id, message);
    }
    for (const message of next) {
        if (!message?.id) continue;
        const before = beforeById.get(message.id);
        if (!before) {
            if (message.role !== "assistant" || assistantSubstantiveBody(message)) return true;
            continue;
        }
        if (message.role !== "assistant") {
            // The goal checklist card updates in place (same id, new body).
            // Its completion flip must reach the visible transcript even
            // mid-stream, or the float keeps a finished goal's stale card.
            if (message.kind === "goalChecklist" && (before.content || "") !== (message.content || "")) return true;
            continue;
        }
        const prevContent = before.content || "";
        const nextContent = message.content || "";
        if (nextContent !== prevContent) {
            if (!prevContent.trim() && nextContent.trim()) return true;
            if (nextContent && !nextContent.startsWith(prevContent)) return true;
        }
        if ((message.fields?.length ?? 0) > (before.fields?.length ?? 0)) return true;
        if ((message.codingTimeline?.length ?? 0) > (before.codingTimeline?.length ?? 0)) return true;
        if (codingProgressRowsChanged(before.codingTimeline, message.codingTimeline)) return true;
        if ((message.actions?.length ?? 0) > (before.actions?.length ?? 0)) return true;
        if (!before.confirmation && message.confirmation) return true;
        if (!before.unfinishedSlot && message.unfinishedSlot) return true;
        if ((before.pendingCodingThoughts?.length ?? 0) === 0 && (message.pendingCodingThoughts?.length ?? 0) > 0) return true;
    }
    return false;
}

const PROJECT_STREAM_TAIL_KEYS = new Set(["content", "reasoning", "pendingCodingThoughts"]);

function projectLiveTailShapeUnchanged(previous: ChatMessage, next: ChatMessage): boolean {
    if (!previous || !next || previous === next) return false;
    if (previous.id !== next.id || previous.role !== next.role) return false;
    const previousKeys = Object.keys(previous) as Array<keyof ChatMessage>;
    const nextKeys = Object.keys(next) as Array<keyof ChatMessage>;
    if (previousKeys.length !== nextKeys.length) return false;
    for (const key of previousKeys) {
        if (!Object.prototype.hasOwnProperty.call(next, key)) return false;
        // Token/reasoning/thought text may change in place; every other field
        // is compared by identity or value so structural changes fall back to
        // the full merge path.
        if (PROJECT_STREAM_TAIL_KEYS.has(key as string)) continue;
        if ((previous as unknown as Record<string, unknown>)[key as string] !== (next as unknown as Record<string, unknown>)[key as string]) return false;
    }
    return true;
}

/** True when every live row is the same object reference. */
export function sameProjectLiveMessages(previous: ChatMessage[] | undefined, next: ChatMessage[]): boolean {
    if (!Array.isArray(previous) || previous.length !== next.length) return false;
    for (let i = 0; i < previous.length; i += 1) {
        if (previous[i] !== next[i]) return false;
    }
    return true;
}

export interface ProjectLiveTailDelta {
    index: number;
    previous: ChatMessage;
    next: ChatMessage;
}

/**
 * Detect the common streaming update: same live rows in the same order, only
 * the final row replaced by a new object carrying appended content/reasoning.
 * Any structural or mid-list change returns null so callers run the full merge.
 */
export function projectLiveTailDelta(previous: ChatMessage[] | undefined, next: ChatMessage[]): ProjectLiveTailDelta | null {
    if (!Array.isArray(previous) || previous.length === 0 || previous.length !== next.length) return null;
    const last = next.length - 1;
    for (let i = 0; i < last; i += 1) {
        if (previous[i] !== next[i]) return null;
    }
    const previousTail = previous[last];
    const nextTail = next[last];
    if (!previousTail || !nextTail || !projectLiveTailShapeUnchanged(previousTail, nextTail)) return null;
    return { index: last, previous: previousTail, next: nextTail };
}

/** Find the merged-history index for a live row id; -1 when it is absent. */
export function projectHistoryIndexOfMessage(history: ChatMessage[], id: string | undefined): number {
    if (!id) return -1;
    for (let i = history.length - 1; i >= 0; i -= 1) {
        if (history[i]?.id === id) return i;
    }
    return -1;
}

export function withoutProjectContextMessages(history: unknown[] | undefined): ChatMessage[] {
    if (!Array.isArray(history)) return [];
    return history.filter((message): message is ChatMessage => {
        if (!message || typeof message !== "object") return false;
        return !(message as ChatMessage & { isProjectContext?: boolean }).isProjectContext;
    });
}

// ---- persisted reload-cache budget ----------------------------------------
//
// localStorage is a per-origin quota (~10MB of stored bytes). One coding
// turn's thinking trail plus process timeline reaches several hundred KB of
// text, so the 50-message cap alone does not bound the write: a real
// machine's `ai_assistant_project_tab_histories` grew past 10MB of stored
// bytes and pinned the whole origin at quota. Every OTHER key's writes then
// failed silently — the desktop-bot unread seen-marks most visibly: clicking
// a bot row cleared its badge in memory, and every restart counted the same
// replies as unread again. The persisted copy is only the reload cache (the
// backend session file from SaveProjectTabConversation is the durable copy),
// and the display already caps thinking at REASONING_DISPLAY_MAX_CHARS, so
// capping those fields here does not change what a reload renders.

/** Serialized coding-timeline rows a persisted message may carry. */
export const PERSISTED_PROJECT_TIMELINE_MAX_CHARS = 48_000;

/** Whole serialized map of tab histories this key aims to stay under. */
export const PERSISTED_PROJECT_HISTORIES_BUDGET_CHARS = 1_000_000;

// Thinking rows are the megabytes. Cap each row's thought first — the display
// cap makes that lossless — then drop the oldest rows while the serialized
// list is over budget. The newest rows carry the conclusion; the durable
// transcript keeps the full trail.
function timelineWithinChars(items: CodingAgentTimelineItem[], maxChars: number): CodingAgentTimelineItem[] {
    if (!Array.isArray(items) || items.length === 0) return items;
    let changed = false;
    const capped = items.map(item => {
        if (!item || typeof item !== "object") return item;
        if (typeof item.content !== "string" || item.content.length <= 16_000) return item;
        changed = true;
        return { ...item, content: capReasoningForDisplay(item.content) };
    });
    if (!changed) return items;
    let text = JSON.stringify(capped);
    let start = 0;
    while (text.length > maxChars && capped.length - start > 1) {
        start += 1;
        text = JSON.stringify(capped.slice(start));
    }
    return start > 0 ? capped.slice(start) : capped;
}

// capPersistedProjectMessage returns the same object when nothing had to be
// cut, so a caller that compares identities keeps its fast path.
export function capPersistedProjectMessage<T>(message: T): T {
    if (!message || typeof message !== "object") return message;
    const current = message as unknown as ChatMessage;
    let next = current;
    if (typeof current.reasoning === "string" && current.reasoning.length > 16_000) {
        next = { ...next, reasoning: capReasoningForDisplay(current.reasoning) };
    }
    if (Array.isArray(current.codingTimeline) && current.codingTimeline.length > 0) {
        const capped = timelineWithinChars(current.codingTimeline, PERSISTED_PROJECT_TIMELINE_MAX_CHARS);
        if (capped !== current.codingTimeline) next = { ...next, codingTimeline: capped };
    }
    if (Array.isArray(current.pendingCodingThoughts) && current.pendingCodingThoughts.length > 0) {
        const capped = timelineWithinChars(current.pendingCodingThoughts, PERSISTED_PROJECT_TIMELINE_MAX_CHARS);
        if (capped !== current.pendingCodingThoughts) next = { ...next, pendingCodingThoughts: capped };
    }
    return next === current ? message : (next as T);
}

// trimProjectTabHistoriesToBudget halves the biggest tab's history until the
// whole serialized map fits the budget. Each pass drops at least half of one
// tab, so the loop is bounded by the message count; a floor of one message per
// tab keeps every tab restorable. Messages should already be capped through
// capPersistedProjectMessage, so one capped message fits the budget alone and
// the floor is reachable.
export function trimProjectTabHistoriesToBudget<T>(serialized: Record<string, T[]>, budget = PERSISTED_PROJECT_HISTORIES_BUDGET_CHARS): Record<string, T[]> {
    const sizes = new Map<string, number>();
    let total = 0;
    for (const [tab, history] of Object.entries(serialized)) {
        const size = JSON.stringify(history ?? []).length;
        sizes.set(tab, size);
        total += size;
    }
    if (total <= budget) return serialized;
    const trimmed = { ...serialized };
    while (total > budget) {
        let biggest = "";
        let biggestSize = 0;
        for (const [tab, size] of sizes) {
            if (size > biggestSize) {
                biggest = tab;
                biggestSize = size;
            }
        }
        if (!biggest) break;
        const history = trimmed[biggest] ?? [];
        if (history.length <= 1) break;
        const kept = history.slice(-Math.max(1, Math.floor(history.length / 2)));
        const size = JSON.stringify(kept).length;
        total -= biggestSize - size;
        sizes.set(biggest, size);
        trimmed[biggest] = kept;
    }
    return trimmed;
}

// stringifyTrimmedProjectTabHistories combines budget trimming and final JSON
// serialization in a single pass so each tab's history is stringified once
// instead of once for sizing and a second time for localStorage.setItem.
export function stringifyTrimmedProjectTabHistories<T>(
    serialized: Record<string, T[]>,
    budget = PERSISTED_PROJECT_HISTORIES_BUDGET_CHARS,
    encodedCache?: WeakMap<object, string>,
): string {
    const entries = Object.entries(serialized);
    if (entries.length === 0) return "{}";
    const jsonByTab = new Map<string, string>();
    const histories = new Map<string, T[]>();
    let total = 0;
    for (const [tab, history] of entries) {
        const list = history ?? [];
        let encoded = encodedCache?.get(list as object);
        if (encoded === undefined) {
            encoded = JSON.stringify(list);
            encodedCache?.set(list as object, encoded);
        }
        jsonByTab.set(tab, encoded);
        histories.set(tab, list);
        total += encoded.length;
    }
    while (total > budget) {
        let biggest = "";
        let biggestSize = 0;
        for (const [tab, encoded] of jsonByTab) {
            if (encoded.length > biggestSize) {
                biggest = tab;
                biggestSize = encoded.length;
            }
        }
        if (!biggest) break;
        const history = histories.get(biggest) ?? [];
        if (history.length <= 1) break;
        const kept = history.slice(-Math.max(1, Math.floor(history.length / 2)));
        const encoded = JSON.stringify(kept);
        total -= biggestSize - encoded.length;
        jsonByTab.set(biggest, encoded);
        histories.set(biggest, kept);
    }
    const parts: string[] = [];
    for (const [tab, encoded] of jsonByTab) {
        parts.push(`${JSON.stringify(tab)}:${encoded}`);
    }
    return `{${parts.join(",")}}`;
}
