import { isHostGoalChecklistText } from "./aiAssistantPanelSessionUtils";
import { isBtwCommandText } from "./composeAction";
import { stripUserTurnPromptArtifacts } from "./userTurnDisplay";

/**
 * The goal of a round is what the person asked for.
 *
 * The trail's task title is the engine's wording: a plan step, a rewritten
 * prompt, a task name the agent gave itself. The request the user typed is
 * the goal, so the goal row names the request and keeps the task title as
 * the fallback for a round that has no user row (a host continuation, an
 * adopted offscreen round).
 *
 * Engine rows are not requests: a guide injection steers the running turn,
 * a host continuation opens a turn nobody typed, and the goal checklist is
 * host state. Those never become the goal.
 */
export interface CodingRoundGoalMessage {
    id?: string;
    role?: string;
    content?: string;
    kind?: string;
    /** True for a row the host wrote (remote control, goal continuation). */
    hostInitiated?: boolean;
    /** Present only on a row that shows a process trail. */
    codingTimeline?: unknown[];
    /** Thoughts streamed before the first tool event; they are a trail too. */
    pendingCodingThoughts?: unknown[];
}

/** How many cleaned request texts are kept. A transcript has few requests. */
const REQUEST_CACHE_MAX = 64;
/** A request longer than this is not cached: a path dump can be huge. */
const REQUEST_CACHE_TEXT_MAX = 2000;
const requestTextCache = new Map<string, string>();

/**
 * The user's own words. The composer appends host blocks (the file-picker
 * block, routing notes) to the outgoing text, and the row in the transcript
 * can still carry them; the goal row must show what the person wrote.
 *
 * The transcript is rebuilt on every token flush, so the cleanup is cached
 * by content: the same request text is cleaned once, not once per flush.
 */
export function codingRoundRequestText(raw: string): string {
    const text = String(raw || "");
    if (!text.trim()) return "";
    const cached = requestTextCache.get(text);
    if (cached !== undefined) return cached;
    const cleaned = stripUserTurnPromptArtifacts(text);
    if (text.length > REQUEST_CACHE_TEXT_MAX) return cleaned;
    if (requestTextCache.size >= REQUEST_CACHE_MAX) {
        const oldest = requestTextCache.keys().next();
        if (!oldest.done) requestTextCache.delete(oldest.value);
    }
    requestTextCache.set(text, cleaned);
    return cleaned;
}

/**
 * Host-written row kinds. None of them is something the person typed, so
 * none of them may become the goal. Most of them are no longer produced,
 * but an older transcript can still carry one — a saved guide receipt is a
 * user-role row holding host text.
 */
const HOST_REQUEST_KINDS = new Set([
    "guideInjection",
    "goalChecklist",
    "guideReceipt",
    "guideRejection",
    "taskContext",
    "chatTask",
]);

/** True when the row is something the person typed. */
function isUserRequestRow(message: CodingRoundGoalMessage): boolean {
    if (message.role !== "user") return false;
    if (message.hostInitiated) return false;
    if (message.kind && HOST_REQUEST_KINDS.has(message.kind)) return false;
    if (isHostGoalChecklistText(message.content || "")) return false;
    // A /btw side query is not the round's goal. It is a question beside the
    // work, so the round it lands in keeps the request that came before it.
    if (isBtwCommandText(message.content || "")) return false;
    return true;
}

/**
 * Goal text per assistant row: the request that started that round.
 *
 * One pass over the transcript, and only the rows that show a trail get an
 * entry — a round without a trail has no goal row to fill.
 */
export function codingRoundGoalTexts(messages: readonly CodingRoundGoalMessage[]): Map<string, string> {
    const goals = new Map<string, string>();
    // The raw request is kept until a round needs it: cleaning a request is
    // a regex pass, and the transcript is rebuilt on every token flush.
    let request = "";
    for (const message of messages) {
        if (!message) continue;
        if (message.role === "user") {
            if (!isUserRequestRow(message)) continue;
            const raw = message.content || "";
            // A row with nothing but whitespace carries no request. It must
            // not wipe the previous goal either.
            if (!raw.trim()) continue;
            // A row with nothing but an attachment carries no typed request.
            // It ends the previous one, so the next round does not inherit a
            // goal that is not its own.
            request = raw;
            continue;
        }
        if (message.role !== "assistant") continue;
        const id = message.id || "";
        if (!id || !request) continue;
        // A round shows a trail when it has coding rows or the thoughts it
        // streamed before the first tool event. A round without either has no
        // goal row to fill.
        const hasTrail = (message.codingTimeline && message.codingTimeline.length > 0)
            || (message.pendingCodingThoughts && message.pendingCodingThoughts.length > 0);
        if (!hasTrail) continue;
        const text = codingRoundRequestText(request);
        if (text) goals.set(id, text);
    }
    return goals;
}
