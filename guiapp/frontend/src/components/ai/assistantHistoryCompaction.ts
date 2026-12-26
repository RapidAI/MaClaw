import { completedAssistantSummary, contentHasAssistantToolCall } from "./assistantToolCall";
import type { ChatMessage } from "./useAIAssistant";

/**
 * Retire the process bulk of old settled tool turns from memory.
 *
 * A finished coding turn keeps its whole live transcript (`content`), its
 * reasoning trail, a 300-item timeline and up to 40 tool calls with full
 * argument text — megabytes per turn across a long session, none of it
 * re-rendered after the turn settles. Compaction keeps the newest few rounds
 * fully detailed and reduces every older settled tool turn to its terminal
 * answer (`resultText`), a one-line-per-call tool list and small metadata.
 *
 * Runs only at settle points (a round finalized, a tab switched away) — never
 * inside the token-flush path. Rows keep their identity and array position:
 * display indices, branch points and the conversation window cut are
 * position-stable, only the payload shrinks.
 */

/** Newest assistant rounds that keep full process detail. */
const FULL_DETAIL_RECENT_ROUNDS = 4;
/** Per-call argument text kept on a compacted row. */
const COMPACT_TOOL_DETAIL_CHARS = 200;
const COMPACT_TOOL_DETAIL_ELLIPSIS = "…";

function assistantRoundKey(message: ChatMessage): string {
    return (message.requestId || "").trim() || message.id;
}

// Card statuses that end a card's life. Empty or unknown statuses count as
// open, the same bias conversationViewStayHot (backend) and the
// pending-credential latch (frontend) apply.
const COMPACT_OPEN_CARD_STATUSES = new Set(["", "pending", "running"]);
const COMPACT_SLOT_TERMINAL_STATUSES = new Set(["completed", "resumed", "dismissed"]);

/**
 * A row carrying an open card is live UI state: a pending plan gate or
 * credential card waits on the person, and the wait-for-idle send discipline
 * latches on pending cards. Resolved cards (approved/expired/…) are inert and
 * compact like any other row — a settled coding turn always carries its
 * plan-gate card, so blocking on `confirmation` alone would exclude every
 * coding turn from compaction.
 */
function assistantRowHasOpenCard(message: ChatMessage): boolean {
    const confirmation = message.confirmation;
    if (confirmation && COMPACT_OPEN_CARD_STATUSES.has((confirmation.status || "").trim().toLowerCase())) return true;
    const slot = message.unfinishedSlot;
    if (slot && !COMPACT_SLOT_TERMINAL_STATUSES.has((slot.status || "").trim().toLowerCase())) return true;
    if (message.recoverableSession) return true;
    if (message.recordingSession?.active) return true;
    return false;
}

function truncateDetail(detail: string): string {
    if (detail.length <= COMPACT_TOOL_DETAIL_CHARS) return detail;
    return `${Array.from(detail).slice(0, COMPACT_TOOL_DETAIL_CHARS).join("")}${COMPACT_TOOL_DETAIL_ELLIPSIS}`;
}

/**
 * A row that holds process bulk and is done streaming. Rows with a `kind` are
 * cards (news, checklists, chat tasks) — their body is the payload. A live
 * row (`reasoningLive`) is still receiving tokens. A row whose body cannot be
 * materialized into a terminal answer (no resultText and no prose the summary
 * can lift out of the transcript) keeps its shape: dropping its content
 * would leave a blank bubble.
 */
function compactableAssistantMessage(message: ChatMessage): boolean {
    if (message.role !== "assistant" || message.kind || message.compactedToolTurn) return false;
    // An id-less row folds into its full copy by content on the backend
    // (conversationLooseKey). Clearing its content would change that key and
    // duplicate the row on the next merge.
    if (!message.id.trim()) return false;
    if (message.reasoningLive) return false;
    if (assistantRowHasOpenCard(message)) return false;
    const hasTrail = !!message.reasoning
        || !!message.codingTimeline?.length
        || !!message.pendingCodingThoughts?.length
        || !!message.toolCalls?.length
        || contentHasAssistantToolCall(message.content);
    if (!hasTrail) return false;
    if (message.resultText?.trim()) return true;
    return !!completedAssistantSummary(message.content || "", undefined).trim();
}

function compactSettledAssistantMessage(message: ChatMessage): ChatMessage {
    if (!compactableAssistantMessage(message)) return message;
    const resultText = (message.resultText || completedAssistantSummary(message.content || "", undefined)).trim() || undefined;
    const toolCalls = message.toolCalls?.map(call => {
        const detail = truncateDetail(call.detail || "");
        return detail === call.detail ? call : { ...call, detail };
    });
    return {
        ...message,
        // The terminal answer is the bubble now. The transcript, thinking
        // trail, timeline and inline screenshot bytes retire; the compacted
        // form is a summary the archive on disk can always expand.
        compactedToolTurn: true,
        content: "",
        resultText,
        reasoning: undefined,
        reasoningLive: undefined,
        codingTimeline: undefined,
        pendingCodingThoughts: undefined,
        reasoningStartSequence: undefined,
        toolCalls: toolCalls?.length ? toolCalls : undefined,
        thumbnailBase64: undefined,
        imageKey: undefined,
    };
}

/**
 * Compact every settled tool turn outside the newest
 * `FULL_DETAIL_RECENT_ROUNDS` assistant rounds. Returns the same array when
 * nothing changed, so callers keep reference equality on quiet histories.
 */
export function compactSettledTurnHistory(messages: ChatMessage[]): ChatMessage[] {
    if (messages.length <= FULL_DETAIL_RECENT_ROUNDS) return messages;
    const recentRounds = new Set<string>();
    let seen = 0;
    let scanEnd = 0;
    for (let i = messages.length - 1; i >= 0 && seen < FULL_DETAIL_RECENT_ROUNDS; i -= 1) {
        const message = messages[i];
        if (message?.role !== "assistant") continue;
        const key = assistantRoundKey(message);
        if (recentRounds.has(key)) continue;
        recentRounds.add(key);
        seen += 1;
        scanEnd = i;
    }
    if (seen < FULL_DETAIL_RECENT_ROUNDS || scanEnd === 0) return messages;
    let next: ChatMessage[] | null = null;
    for (let i = 0; i < scanEnd; i += 1) {
        const message = messages[i];
        if (message.role !== "assistant" || recentRounds.has(assistantRoundKey(message))) continue;
        const compacted = compactSettledAssistantMessage(message);
        if (compacted !== message) {
            if (!next) next = messages.slice();
            next[i] = compacted;
        }
    }
    return next ?? messages;
}
