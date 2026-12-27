/**
 * A provider reasoning channel that is the reply is copied into content once,
 * at the producer. Display lifts a long non-monologue trail only when the
 * body already holds a short follow-up. An empty body stays empty. A think
 * block peeled out of the content lane stays on the reasoning lane.
 */

import {
    appendCodingAuditStrip,
    createCodingAuditCursor,
    stripCodingAgentAuditSections,
    stripCodingWorkbenchStatusReasoning,
    stripLeadingCodingWorkbenchStatus,
    type CodingAuditCursor,
} from "./codingAgentUserFinish";
import { repairReasoningLineBreaks } from "./reasoningLineBreaks";
import {
    appendRolePrefixStrip,
    createRolePrefixStreamCursor,
    truncateRolePrefixForDisplay,
    type RolePrefixStreamCursor,
} from "./rolePrefixDisplay";
import { createReasoningTrailCleanCache, rememberReasoningTrailClean } from "./reasoningTrailCleanCache";
import { omitGoalContinuationHeader, sanitizeVisibleChatText } from "./visibleChatText";

export const REASONING_BODY_MIN_CHARS = 600;
export const REASONING_BODY_MIN_RATIO = 3;
/** A body this long is already the user-facing answer, not a stub follow-up. */
export const REASONING_FOLLOWUP_MAX_CHARS = 80;

/**
 * Upper bound on the reasoning text kept for display.
 *
 * Reasoning is a thinking model's scratch pad and is display-only: it never
 * re-enters the model context, which lives in the backend conversation store.
 * Single trails of a megabyte have been observed in real transcripts, and that
 * size is paid repeatedly — the transcript sanitizer runs several regex passes
 * over it, the render cache key concatenates it, and the whole string is
 * re-serialized on every save. Capping it bounds all three.
 */
export const REASONING_DISPLAY_MAX_CHARS = 16_000;

/**
 * Share of the budget the head keeps.
 *
 * The head of a thought states the plan — the part the user re-reads when
 * they open a finished 思考过程 — and the tail carries the conclusion and,
 * while the thought still streams, the newest tokens. Dropping the head
 * left a long thought showing only its ending, which reads as a conclusion
 * with no reasoning behind it.
 */
export const REASONING_DISPLAY_HEAD_RATIO = 0.25;

/**
 * A head cut inside a code fence would swallow the kept tail into that
 * block, so the tail would render as code. Drop the unfinished fence.
 */
function trimDanglingFence(head: string): string {
    const fences = head.match(/```/g);
    if (!fences || fences.length % 2 === 0) return head;
    const at = head.lastIndexOf("```");
    return at < 0 ? head : head.slice(0, at);
}

/**
 * An unterminated fence at the tail runs to the end of the text, so the
 * conclusion after it renders as code instead of prose. The kept tail is a
 * cut of the original trail, so it can carry one fence too many: the block
 * it closes opened before the cut. Drop the lone marker and keep the words.
 */
function dropUnbalancedFence(tail: string): string {
    const fences = tail.match(/```/g);
    if (!fences || fences.length % 2 === 0) return tail;
    const at = tail.lastIndexOf("```");
    return at < 0 ? tail : tail.slice(0, at) + tail.slice(at + 3);
}

/**
 * A cut that lands between the two code units of a surrogate pair (an emoji,
 * a rare ideograph) leaves half a character at the seam, which renders as a
 * replacement glyph. Extend the cut by one code unit so the pair stays whole
 * — the budget is a display bound, not an exact count, and one extra unit
 * cannot matter.
 */
function sliceHeadAtCharBoundary(source: string, cut: number): string {
    if (cut <= 0 || cut >= source.length) return source.slice(0, cut);
    const code = source.charCodeAt(cut - 1);
    if (code >= 0xd800 && code <= 0xdbff) return source.slice(0, cut + 1);
    return source.slice(0, cut);
}

function sliceTailAtCharBoundary(source: string, length: number): string {
    const start = source.length - length;
    if (start <= 0) return source;
    const code = source.charCodeAt(start);
    if (code >= 0xdc00 && code <= 0xdfff) return source.slice(start - 1);
    return source.slice(start);
}

/**
 * Truncates an over-long reasoning trail, keeping its head and its tail.
 * The middle is dropped and marked, so the reader sees the plan and the
 * conclusion and knows something was left out.
 */
export function capReasoningForDisplay(reasoning: string): string {
    if (!reasoning || reasoning.length <= REASONING_DISPLAY_MAX_CHARS) return reasoning;
    const headLength = Math.floor(REASONING_DISPLAY_MAX_CHARS * REASONING_DISPLAY_HEAD_RATIO);
    const tailLength = REASONING_DISPLAY_MAX_CHARS - headLength;
    const head = trimDanglingFence(sliceHeadAtCharBoundary(reasoning, headLength));
    const tail = dropUnbalancedFence(sliceTailAtCharBoundary(reasoning, tailLength));
    return head + "\n…\n" + tail;
}

const TRAIL_TAIL_MIN_BODY_CHARS = 24;
/** Prefix still looks like English CoT when CJK share is at or below this. */
const CJK_PREFIX_MAX = 0.35;
/** Suffix looks like a Chinese deliverable when CJK share is at least this. */
const CJK_SUFFIX_MIN = 0.45;

const LIST_MARK = "(?:[-*+\u2022]|\\d+\\.)[ \\t]+";

/** Inline reasoning wrappers. A gateway may HTML-escape the brackets; markdown then shows the tag as text. */
const THINK_OPEN_MARKERS = ["<think>", "&lt;think&gt;"];
const THINK_CLOSE_MARKERS = ["</think>", "&lt;/think&gt;"];

function asciiLowerCode(code: number): number {
    return code >= 65 && code <= 90 ? code + 32 : code;
}

function matchASCIIFoldAt(source: string, at: number, tag: string): boolean {
    if (at < 0 || at + tag.length > source.length) return false;
    for (let j = 0; j < tag.length; j++) {
        if (asciiLowerCode(source.charCodeAt(at + j)) !== tag.charCodeAt(j)) return false;
    }
    return true;
}

/** True when text begins with a literal or escaped think open, ASCII case folded. */
export function startsWithInlineThinkOpen(text: string): boolean {
    for (const tag of THINK_OPEN_MARKERS) {
        if (matchASCIIFoldAt(text, 0, tag)) return true;
    }
    return false;
}

function thinkMarkerAt(source: string, from: number, markers: string[]): { at: number; len: number } | null {
    let best: { at: number; len: number } | null = null;
    for (const tag of markers) {
        // Markers start with "<" or "&", which do not fold. Skip to that byte
        // instead of comparing the tag at every character of a code reply.
        const first = tag[0];
        let at = from;
        const last = source.length - tag.length;
        while (at <= last) {
            const found = source.indexOf(first, at);
            if (found < 0 || found > last) break;
            if (matchASCIIFoldAt(source, found, tag)) {
                if (!best || found < best.at || (found === best.at && tag.length > best.len)) {
                    best = { at: found, len: tag.length };
                }
                break;
            }
            at = found + 1;
        }
    }
    return best;
}

function partialThinkSuffixLen(source: string, markers: string[]): number {
    let best = 0;
    for (const tag of markers) {
        const max = Math.min(tag.length - 1, source.length);
        for (let n = max; n > best; n--) {
            if (matchASCIIFoldAt(source, source.length - n, tag.slice(0, n))) {
                best = n;
                break;
            }
        }
    }
    // The whole reply is already here. A lone "&" is not yet an escaped tag,
    // and hiding it drops a trailing ampersand for the rest of the live turn.
    if (best === 1 && source.endsWith("&")) return 0;
    return best;
}

function isBlankLineBreakAt(source: string, at: number): boolean {
    if (at < 0 || at >= source.length) return false;
    let j = at;
    if (source.charCodeAt(j) === 13 /* \r */) j++;
    if (j >= source.length || source.charCodeAt(j) !== 10 /* \n */) return false;
    j++;
    while (j < source.length) {
        const c = source.charCodeAt(j);
        if (c === 32 /* ' ' */ || c === 9 /* \t */ || c === 13 /* \r */) {
            j++;
            continue;
        }
        return c === 10 /* \n */;
    }
    return false;
}

/**
 * If a CommonMark fenced code block opens at lineStart, return the index right
 * after its closing fence line (or source.length if unclosed). Otherwise -1.
 */
function skipFencedCodeBlock(source: string, lineStart: number): number {
    let p = lineStart;
    while (p < source.length && (source.charCodeAt(p) === 32 /* ' ' */ || source.charCodeAt(p) === 9 /* \t */)) {
        p++;
    }
    if (p >= source.length) return -1;
    const ch = source.charCodeAt(p);
    if (ch !== 96 /* ` */ && ch !== 126 /* ~ */) return -1;
    let fenceLen = 0;
    while (p + fenceLen < source.length && source.charCodeAt(p + fenceLen) === ch) {
        fenceLen++;
    }
    if (fenceLen < 3) return -1;
    let nl = source.indexOf("\n", p + fenceLen);
    if (nl < 0) nl = source.length;
    if (ch === 96 /* ` */) {
        // CommonMark: backtick fence info strings cannot contain backticks.
        for (let k = p + fenceLen; k < nl; k++) {
            if (source.charCodeAt(k) === 96 /* ` */) return -1;
        }
    }
    let line = nl < source.length ? nl + 1 : source.length;
    while (line < source.length) {
        let nextNl = source.indexOf("\n", line);
        if (nextNl < 0) nextNl = source.length;
        let q = line;
        while (q < nextNl && (source.charCodeAt(q) === 32 /* ' ' */ || source.charCodeAt(q) === 9 /* \t */)) {
            q++;
        }
        let closeLen = 0;
        while (q + closeLen < nextNl && source.charCodeAt(q + closeLen) === ch) {
            closeLen++;
        }
        if (closeLen >= fenceLen) {
            let tail = q + closeLen;
            while (tail < nextNl) {
                const tc = source.charCodeAt(tail);
                if (tc !== 32 && tc !== 9 && tc !== 13) break;
                tail++;
            }
            if (tail === nextNl) {
                return nextNl < source.length ? nextNl + 1 : source.length;
            }
        }
        line = nextNl < source.length ? nextNl + 1 : source.length;
    }
    return source.length;
}

function matchThinkMarkerAt(source: string, at: number, markers: string[]): number {
    let bestLen = 0;
    for (const tag of markers) {
        if (tag.length > bestLen && matchASCIIFoldAt(source, at, tag)) {
            bestLen = tag.length;
        }
    }
    return bestLen;
}

/**
 * Find the earliest think open (and optionally close) marker at or after `from`
 * that is NOT inside a Markdown fenced code block or inline code span.
 * When `holdPartial` is true, an unclosed backtick span in the trailing
 * paragraph (no blank line after it) is treated as an in-progress code span.
 */
function findThinkMarkerOutsideCode(
    source: string,
    from: number,
    includeClose: boolean,
    holdPartial: boolean,
): { at: number; len: number; kind: "open" | "close" } | null | { insideCodeAtEnd: true } {
    // Fast path: if there are no backticks or tildes from `from` onward, fall
    // back directly to the jump-scan.
    if (source.indexOf("`", from) < 0 && source.indexOf("~", from) < 0) {
        const open = thinkMarkerAt(source, from, THINK_OPEN_MARKERS);
        const close = includeClose ? thinkMarkerAt(source, from, THINK_CLOSE_MARKERS) : null;
        if (close && (!open || close.at < open.at)) {
            return { at: close.at, len: close.len, kind: "close" };
        }
        if (open) {
            return { at: open.at, len: open.len, kind: "open" };
        }
        return null;
    }

    // Memoize failed inline-code searches per backtick count to guarantee O(N)
    // worst-case time even on input with many unclosed backticks.
    const failedInlineUntil = new Map<number, number>();
    let pos = from;
    while (pos < source.length) {
        if (pos === 0 || source.charCodeAt(pos - 1) === 10 /* \n */) {
            const fenceEnd = skipFencedCodeBlock(source, pos);
            if (fenceEnd >= 0) {
                if (fenceEnd >= source.length) return { insideCodeAtEnd: true };
                pos = fenceEnd;
                continue;
            }
        }
        const ch = source.charCodeAt(pos);
        if (ch === 96 /* ` */) {
            let ticks = 1;
            while (pos + ticks < source.length && source.charCodeAt(pos + ticks) === 96 /* ` */) {
                ticks++;
            }
            const knownFailEnd = failedInlineUntil.get(ticks);
            if (knownFailEnd !== undefined && pos < knownFailEnd) {
                if (holdPartial && knownFailEnd === source.length) {
                    return { insideCodeAtEnd: true };
                }
                pos += ticks;
                continue;
            }
            let j = pos + ticks;
            let closedAt = -1;
            let hitBlank = false;
            while (j < source.length) {
                const jc = source.charCodeAt(j);
                if (jc === 10 /* \n */ || jc === 13 /* \r */) {
                    if (isBlankLineBreakAt(source, j)) {
                        hitBlank = true;
                        break;
                    }
                    j++;
                    continue;
                }
                if (jc === 96 /* ` */) {
                    let closeTicks = 1;
                    while (j + closeTicks < source.length && source.charCodeAt(j + closeTicks) === 96 /* ` */) {
                        closeTicks++;
                    }
                    if (closeTicks === ticks) {
                        closedAt = j + closeTicks;
                        break;
                    }
                    j += closeTicks;
                    continue;
                }
                j++;
            }
            if (closedAt >= 0) {
                pos = closedAt;
                continue;
            }
            failedInlineUntil.set(ticks, j);
            if (holdPartial && !hitBlank) {
                return { insideCodeAtEnd: true };
            }
            pos += ticks;
            continue;
        }
        if (ch === 60 /* < */ || ch === 38 /* & */) {
            const openLen = matchThinkMarkerAt(source, pos, THINK_OPEN_MARKERS);
            const closeLen = includeClose ? matchThinkMarkerAt(source, pos, THINK_CLOSE_MARKERS) : 0;
            if (closeLen > 0 && openLen === 0) {
                return { at: pos, len: closeLen, kind: "close" };
            }
            if (openLen > 0) {
                return { at: pos, len: openLen, kind: "open" };
            }
        }
        pos++;
    }
    return null;
}

/**
 * Move inline think blocks out of a visible reply. The inside is reasoning.
 * A close with no earlier open is the vLLM prefill shape: the prefix is
 * reasoning and only the text after that closer stays in the bubble. One
 * such close is consumed; a later close stays visible. While live, a
 * trailing fragment of a tag stays out of the bubble until the next chunk
 * shows whether it is a tag. Matching folds ASCII only, so a character
 * whose lowercase form grows cannot shift the cut. Markers inside Markdown
 * fenced code blocks or inline code spans are literal code and stay visible.
 */
export function splitInlineThinkTags(text: string, holdPartial = false): { content: string; reasoning: string } {
    const source = text || "";
    if (!source) return { content: "", reasoning: "" };
    if (!source.includes("<") && !source.includes("&")) return { content: source, reasoning: "" };
    let content = "";
    let reasoning = "";
    let i = 0;
    let inside = false;
    let implicitClosed = false;
    let sawExplicitOpen = false;
    const pushThought = (thought: string) => {
        const trimmed = thought.trim();
        if (!trimmed) return;
        reasoning = reasoning ? `${reasoning}\n${trimmed}` : trimmed;
    };
    while (i < source.length) {
        if (!inside) {
            const includeClose = !implicitClosed && !sawExplicitOpen;
            const found = findThinkMarkerOutsideCode(source, i, includeClose, holdPartial);
            if (!found || "insideCodeAtEnd" in found) {
                let rest = source.slice(i);
                if (holdPartial && !found) {
                    let n = partialThinkSuffixLen(rest, THINK_OPEN_MARKERS);
                    if (includeClose) {
                        const c = partialThinkSuffixLen(rest, THINK_CLOSE_MARKERS);
                        if (c > n) n = c;
                    }
                    if (n > 0) rest = rest.slice(0, -n);
                }
                content += rest;
                break;
            }
            if (found.kind === "close") {
                pushThought(source.slice(i, found.at));
                i = found.at + found.len;
                implicitClosed = true;
                continue;
            }
            content += source.slice(i, found.at);
            i = found.at + found.len;
            inside = true;
            sawExplicitOpen = true;
            continue;
        }
        const close = thinkMarkerAt(source, i, THINK_CLOSE_MARKERS);
        if (!close) {
            let rest = source.slice(i);
            if (holdPartial) {
                const n = partialThinkSuffixLen(rest, THINK_CLOSE_MARKERS);
                if (n > 0) rest = rest.slice(0, -n);
            }
            pushThought(rest);
            break;
        }
        pushThought(source.slice(i, close.at));
        i = close.at + close.len;
        inside = false;
    }
    return { content, reasoning };
}

/**
 * Strip closed <think>...</think> blocks that appear outside Markdown fenced
 * code blocks and inline code spans, leaving unclosed tags and code examples
 * intact.
 */
export function stripClosedThinkTagsOutsideCode(text: string): string {
    const source = text || "";
    if (!source || !source.includes("<")) return source;
    let out = "";
    let i = 0;
    while (i < source.length) {
        const found = findThinkMarkerOutsideCode(source, i, false, false);
        if (!found || "insideCodeAtEnd" in found) {
            if (i === 0) return source;
            out += source.slice(i);
            break;
        }
        if (source.charCodeAt(found.at) !== 60 /* < */) {
            out += source.slice(i, found.at + found.len);
            i = found.at + found.len;
            continue;
        }
        const close = thinkMarkerAt(source, found.at + found.len, ["</think>"]);
        if (!close) {
            if (i === 0) return source;
            out += source.slice(i);
            break;
        }
        out += source.slice(i, found.at);
        i = close.at + close.len;
    }
    return out;
}

const INTERNAL_MONOLOGUE_RE = new RegExp(
    `(?:^|\\n)\\s*(?:${LIST_MARK})?(?:The user is asking\\b|The user wants\\b|The user asked\\b|The user said\\b|User asks\\b|Let me think\\b|The system prompt\\b|System Prompt Instructions\\b|No tools needed\\b|Keep it reasonably concise\\b|Attached file:|Specific constraint:|\\u7528\\u6237(?:\\u5728\\u95ee|\\u95ee\\u7684\\u662f|\\u8981\\u7684\\u662f)|\\u8ba9\\u6211\\u60f3\\u60f3|\\u6211\\u6765\\u601d\\u8003|\\u4e0d\\u9700\\u8981\\u5de5\\u5177)`,
    "i",
);

/** A cited path or media name is not prose. It must not dilute a Chinese answer. */
const CITED_FILE_TOKEN_RE = /\S+\.(?:mp4|m4v|webm|mov|avi|mkv|mp3|wav|ogg|oga|m4a|aac|flac|pdf|docx|pptx|xlsx|png|jpe?g|gif|txt|md|html)\b/gi;

const MONOLOGUE_COMMIT_RE =
    /(?:I should answer[^\n]*|I(?:'ll| will) answer[^\n]*|Let me (?:now )?answer[^\n]*|\u76f4\u63a5(?:\u7528[^\n]{0,12})?\u56de\u7b54[^\n]*|\u4e0b\u9762(?:\u7ed9\u51fa|\u56de\u7b54)[^\n]*)\n+/gi;

/** Same trail cleaning as the thinking panel, so persist and render agree. */
export function cleanReasoningTrailForBody(reasoning: string): string {
    return omitGoalContinuationHeader(repairReasoningLineBreaks(stripCodingAgentAuditSections(stripCodingWorkbenchStatusReasoning(
        truncateRolePrefixForDisplay(sanitizeVisibleChatText(reasoning || "")),
    ))));
}

const replyTrailClean = createReasoningTrailCleanCache();
const contentAuditSlot = { id: "\u0000", cursor: createCodingAuditCursor() };
const displayAuditSlot = { id: "\u0000", cursor: createCodingAuditCursor() };
const displayRoleSlot: { id: string; cursor: RolePrefixStreamCursor } = {
    id: "\u0000",
    cursor: createRolePrefixStreamCursor("keep-body"),
};

/**
 * The reply bubble cleans one thought on every answer flush. Streaming only
 * appends, so the prefix already cleaned is reused. A different message or a
 * rewrite runs the full clean once.
 *
 * The trail is capped first: the clean pipeline runs several regex passes, and
 * a megabyte trail made this the dominant cost when restoring a transcript.
 */
export function reasoningCleanedForMessage(messageId: string, reasoning: string): string {
    return rememberReasoningTrailClean(replyTrailClean, messageId || "", capReasoningForDisplay(reasoning || ""));
}

/** Audit strip of one reply. A growing answer does not rescan the stable prefix. */
export function contentAuditForMessage(messageId: string, content: string): string {
    return auditCached(contentAuditSlot, messageId, content);
}

/** Display text of one reply: audit cut, then the Browser/Tool prefix cut. */
export function replyBodyForDisplay(messageId: string, prepared: string): { audited: string; visible: string } {
    const key = messageId || "";
    const audited = auditCached(displayAuditSlot, key, prepared);
    if (displayRoleSlot.id !== key) {
        displayRoleSlot.id = key;
        displayRoleSlot.cursor = createRolePrefixStreamCursor("keep-body");
    }
    return { audited, visible: appendRolePrefixStrip(displayRoleSlot.cursor, audited) };
}

function auditCached(slot: { id: string; cursor: CodingAuditCursor }, messageId: string, text: string): string {
    const key = messageId || "";
    if (slot.id !== key) {
        slot.id = key;
        slot.cursor = createCodingAuditCursor();
    }
    return appendCodingAuditStrip(slot.cursor, text || "");
}

/** Same reply split as visibleAssistantReplyForMessage, without recleaning a settled thought. */
export function visibleReplyForAssistantMessage(
    messageId: string,
    content: string,
    reasoning: string,
    opts?: { live?: boolean; coding?: boolean; toolCalls?: boolean },
): { content: string; reasoning: string } {
    return visibleAssistantReplyForMessage(content, reasoningCleanedForMessage(messageId, reasoning), opts);
}

export function looksLikeInternalMonologue(text: string): boolean {
    const head = (text || "").slice(0, 1600);
    return INTERNAL_MONOLOGUE_RE.test(head);
}

export function shouldPromoteReasoningToBody(content: string, reasoning: string): boolean {
    const body = (content || "").trim();
    const think = (reasoning || "").trim();
    if (!think) return false;
    if (think.length < REASONING_BODY_MIN_CHARS) return false;
    // The reasoning lane is not a fallback answer. A provider channel that
    // really is the reply is copied into content once, at the producer.
    // Display must not guess it back from an empty body.
    if (!body) return false;
    // Verbose CoT beside a real answer stays in 思考过程. Do not glue it in
    // front of the official reply just because the trail is longer.
    if (looksLikeInternalMonologue(think)) return false;
    if (body.length >= REASONING_FOLLOWUP_MAX_CHARS) return false;
    return think.length >= body.length * REASONING_BODY_MIN_RATIO;
}

export function bodyAlreadyHasReasoning(content: string, reasoning: string): boolean {
    const body = content || "";
    const think = (reasoning || "").trim();
    if (think.length < REASONING_BODY_MIN_CHARS) return false;
    if (body.length < think.length) return false;
    // Lifted bodies start with the trail. A mid-body quote of CoT must not
    // hide the thinking panel.
    return body.startsWith(think) || body.trimStart().startsWith(think);
}

export function mergeReasoningIntoBody(content: string, reasoning: string): string {
    const body = (content || "").trim();
    const think = (reasoning || "").trim();
    if (!think) return body;
    if (!body) return think;
    if (bodyAlreadyHasReasoning(body, think)) return body;
    // Only treat the follow-up as already present when it is the trail's tail.
    // A short phrase appearing earlier in CoT must not drop the polished body.
    if (think.endsWith(body) || trailTailContainsBody(think, body)) return think;
    return `${think}\n\n${body}`;
}

export function liftReasoningIntoBody(content: string, reasoning: string): string {
    const body = content || "";
    const think = (reasoning || "").trim();
    if (!think) return body;
    if (!shouldPromoteReasoningToBody(body, think) && !bodyAlreadyHasReasoning(body, think)) {
        return body;
    }
    return mergeReasoningIntoBody(body, think);
}

/**
 * Drop host status bullets and peel a CoT prefix off a mixed body. An empty
 * body still splits a monologue that already contains its answer; ordinary
 * chat uses that. A coding turn passes only a non-empty body here, because
 * an empty coding answer must stay empty.
 */
export function separateReasoningFromBody(
    content: string,
    reasoning: string,
): { content: string; reasoning: string } {
    const tagged = splitInlineThinkTags(content || "");
    const think = stripCodingWorkbenchStatusReasoning(mergeParkedThought(reasoning || "", tagged.reasoning)).trim();
    const body = stripLeadingCodingWorkbenchStatus(tagged.content || "");
    if (!think) {
        return splitMonologueFromDeliverable(body) || { content: body, reasoning: "" };
    }
    const peeled = peelTrailPrefix(body, think);
    if (peeled !== null) {
        return { content: peeled, reasoning: think };
    }
    if (!body.trim()) {
        return splitMonologueFromDeliverable(think) || { content: "", reasoning: think };
    }
    const split = splitMonologueFromDeliverable(body);
    if (split) {
        return {
            content: split.content,
            reasoning: think.length >= split.reasoning.length ? think : split.reasoning,
        };
    }
    return { content: body, reasoning: think };
}

/** A tool-call turn's empty content means the draft was rejected, not that the answer lives in reasoning. */
export function visibleAssistantReplyForMessage(
    content: string,
    reasoning: string,
    opts?: { live?: boolean; coding?: boolean; toolCalls?: boolean },
): { content: string; reasoning: string } {
    // Stored bubbles can still carry a U+0001 between tokens. Strip it before
    // the monologue check, or "The user wants" never matches and the squares paint.
    content = omitGoalContinuationHeader(sanitizeVisibleChatText(content || ""));
    reasoning = omitGoalContinuationHeader(sanitizeVisibleChatText(reasoning || ""));
    // A think block that arrived on the content lane is still reasoning. A
    // coding timeline hides the thinking panel, so leaving the block in the
    // body is what painted the scratchpad as the assistant answer.
    const tagged = splitInlineThinkTags(content, !!opts?.live);
    content = tagged.content;
    if (tagged.reasoning) reasoning = mergeParkedThought(reasoning, tagged.reasoning);
    if (!content.trim() && tagged.reasoning) {
        // The content lane was a think block, so it is not an answer. The
        // prior lane stays reasoning. Splitting a deliverable out of that
        // lane painted the next scratch paragraph as the reply.
        return { content: "", reasoning: reasoning.trim() };
    }
    if (opts?.coding) {
        // Host status lines are not an answer. After they drop, an empty
        // body must not be filled from the reasoning lane, or a Chinese
        // plan inside that lane becomes the bubble.
        if (!stripLeadingCodingWorkbenchStatus(content || "").trim()) {
            return { content: "", reasoning: stripCodingWorkbenchStatusReasoning(reasoning || "").trim() };
        }
        return separateReasoningFromBody(content, reasoning);
    }
    if (opts?.toolCalls) return { content: content || "", reasoning: (reasoning || "").trim() };
    return resolveVisibleAssistantReply(content, reasoning, { live: opts?.live });
}

export function resolveVisibleAssistantReply(
    content: string,
    reasoning: string,
    opts?: { live?: boolean },
): { content: string; reasoning: string } {
    const body = content || "";
    const think = (reasoning || "").trim();
    if (opts?.live) {
        const visibleBody = stripLeadingCodingWorkbenchStatus(body);
        // A thinking-model often streams its plan as ordinary content. Keep that
        // plan inside 思考过程 while the round is live. A deliverable that
        // already follows the plan stays in the bubble, so the result is not
        // hidden until the stream ends.
        const split = splitLiveMonologue(visibleBody);
        if (split) {
            return {
                content: split.content,
                reasoning: mergeParkedThought(think, split.reasoning),
            };
        }
        if (!visibleBody.includes("<!--maclaw-tool:") && looksLikeInternalMonologue(visibleBody) && visibleBody.trim().length >= REASONING_FOLLOWUP_MAX_CHARS) {
            return { content: "", reasoning: mergeParkedThought(think, visibleBody.trim()) };
        }
        return {
            content: visibleBody,
            reasoning: think,
        };
    }
    const separated = separateReasoningFromBody(body, think);
    if (shouldPromoteReasoningToBody(separated.content, separated.reasoning)
        || bodyAlreadyHasReasoning(separated.content, separated.reasoning)) {
        return { content: liftReasoningIntoBody(separated.content, separated.reasoning), reasoning: "" };
    }
    return separated;
}

/**
 * When the finished reply replaces text that was streaming in the bubble,
 * keep that displaced text in 思考过程. It was the thinking the user already
 * saw, and dropping it makes the thought vanish as the result appears.
 */
export function parkReplacedStreamInReasoning(streamed: string, finalBody: string, reasoning: string): string {
    const prior = (reasoning || "").trim();
    const stream = stripLeadingCodingWorkbenchStatus(streamed || "").trim();
    const final = (finalBody || "").trim();
    if (!stream || stream === final) return prior;
    let displaced = "";
    if (final && stream.endsWith(final) && stream.length > final.length + 20) {
        // The bubble already kept this prefix when it was the answer. This
        // branch only runs after the bubble has shrunk to the tail, so the
        // displaced lead-in is the note the user already saw.
        displaced = stream.slice(0, stream.length - final.length).trim();
    } else if (
        final
        && stream.length >= REASONING_FOLLOWUP_MAX_CHARS
        && !final.startsWith(stream)
        && !stream.startsWith(final)
        && looksLikeInternalMonologue(stream)
        && !stream.startsWith("根据公开检索")
        && !stream.startsWith("Public web results for ")
    ) {
        displaced = stream;
    }
    if (displaced.length < 40) return prior;
    if (prior.includes(displaced)) return prior;
    if (!prior) return displaced;
    return `${prior}\n\n${displaced}`;
}

const TOOL_CALL_MARKER_AT = /<!--maclaw-tool:/;

/** A tool-call marker stays with the answer. Monologue peeling must not carry it into 思考过程. */
function preserveToolCallSuffix(body: string): { head: string; tail: string } {
    const at = body.search(TOOL_CALL_MARKER_AT);
    if (at < 0) return { head: body, tail: "" };
    return { head: body.slice(0, at), tail: body.slice(at) };
}

function reattachToolCallSuffix(content: string, tail: string): string {
    const suffix = tail.trim();
    if (!suffix) return content;
    const body = (content || "").trim();
    if (!body) return suffix;
    return `${body}\n\n${suffix}`;
}

function splitLiveMonologue(body: string): { content: string; reasoning: string } | null {
    const { head, tail } = preserveToolCallSuffix(body);
    const split = splitLiveMonologueUnchecked(head);
    if (split) {
        return { content: reattachToolCallSuffix(split.content, tail), reasoning: split.reasoning };
    }
    // The call arrived before the Chinese answer. Keep the marker in the bubble
    // and park only the English plan that came before it.
    if (tail && looksLikeInternalMonologue(head) && head.trim().length >= REASONING_FOLLOWUP_MAX_CHARS) {
        return { content: tail.trim(), reasoning: head.trim() };
    }
    return null;
}

function splitLiveMonologueUnchecked(body: string): { content: string; reasoning: string } | null {
    const strict = splitMonologueFromDeliverable(body);
    if (strict) return strict;
    if (!looksLikeInternalMonologue(body)) return null;
    const source = body.trim();
    const gap = source.search(/\n\n(?=[\u4e00-\u9fff])/);
    if (gap < 40) return null;
    const think = source.slice(0, gap).trim();
    const answer = source.slice(gap).trim();
    if (answer.length < 24 || deliverableCjkRatio(answer) < CJK_SUFFIX_MIN) return null;
    if (!looksLikeInternalMonologue(think)) return null;
    return { content: answer, reasoning: think };
}

function mergeParkedThought(existing: string, parked: string): string {
    const prior = (existing || "").trim();
    const next = (parked || "").trim();
    if (!next) return prior;
    if (!prior) return next;
    if (prior.includes(next)) return prior;
    return `${prior}\n\n${next}`;
}

function peelTrailPrefix(body: string, think: string): string | null {
    const prefix = (think || "").trim();
    if (!prefix) return null;
    const trimmed = body.trimStart();
    if (!trimmed.startsWith(prefix) && !body.startsWith(prefix)) return null;
    const rest = (trimmed.startsWith(prefix) ? trimmed.slice(prefix.length) : body.slice(prefix.length)).trim();
    // A short stub after the trail is still the same deliverable. A real
    // answer after CoT belongs in the body with the trail in 思考过程.
    if (rest.length < REASONING_FOLLOWUP_MAX_CHARS) return null;
    // A short shared opening sentence of the answer must not move into 思考过程.
    if (prefix.length < REASONING_BODY_MIN_CHARS && !looksLikeInternalMonologue(prefix)) return null;
    return rest;
}

function splitMonologueFromDeliverable(text: string): { content: string; reasoning: string } | null {
    const { head, tail } = preserveToolCallSuffix(text);
    const split = splitMonologueFromDeliverableUnchecked(head);
    if (split) {
        return { content: reattachToolCallSuffix(split.content, tail), reasoning: split.reasoning };
    }
    if (!tail || !looksLikeInternalMonologue(head) || head.trim().length < REASONING_FOLLOWUP_MAX_CHARS) return null;
    const answer = tail.replace(/<!--maclaw-tool:[A-Za-z0-9_-]+-->/g, "").trim();
    if (answer.length < REASONING_FOLLOWUP_MAX_CHARS && cjkRatio(answer) < CJK_SUFFIX_MIN) return null;
    return { content: tail.trim(), reasoning: head.trim() };
}

function splitMonologueFromDeliverableUnchecked(text: string): { content: string; reasoning: string } | null {
    const source = (text || "").trim();
    if (!looksLikeInternalMonologue(source)) return null;
    let cut = lastCommitCut(source);
    if (cut < 0) cut = firstLanguageShiftCut(source);
    if (cut < 0) return null;
    const think = source.slice(0, cut).trim();
    const body = source.slice(cut).trim();
    if (think.length < REASONING_FOLLOWUP_MAX_CHARS) return null;
    // A one-line Chinese conclusion is still the answer. The 80-character
    // floor is for English prose, which is too short to tell from a stub.
    if (body.length < REASONING_FOLLOWUP_MAX_CHARS && !cjkDeliverable(body)) return null;
    return { content: body, reasoning: think };
}

function lastCommitCut(source: string): number {
    MONOLOGUE_COMMIT_RE.lastIndex = 0;
    let cut = -1;
    for (const match of source.matchAll(MONOLOGUE_COMMIT_RE)) {
        const at = (match.index ?? 0) + match[0].length;
        const remainder = source.slice(at).trim();
        if (remainder.length < REASONING_FOLLOWUP_MAX_CHARS) continue;
        // An early "I'll answer after I think" still leaves CoT in the remainder.
        if (looksLikeInternalMonologue(remainder)) continue;
        // "下面给出" inside an already-Chinese answer must not steal the opening.
        if (cjkRatio(source.slice(0, at)) > CJK_PREFIX_MAX && cjkRatio(remainder) >= CJK_SUFFIX_MIN) continue;
        cut = at;
    }
    return cut;
}

function firstLanguageShiftCut(source: string): number {
    // First CJK block whose tail is the deliverable. Later headings inside that
    // answer (流派归属) must not move the opening paragraph into 思考过程.
    // Keep markdown/list markers with the body so "## 泸州菜" still splits.
    // Build the regex per call so a leftover lastIndex cannot skip matches.
    for (const match of source.matchAll(/\n\n(?:#{1,6}[ \t]+|(?:[-*\u2022]|\d+\.)[ \t]+)?[\u4e00-\u9fff]/g)) {
        const at = (match.index ?? 0) + 2;
        if (at <= REASONING_FOLLOWUP_MAX_CHARS) continue;
        const suffix = source.slice(at).trim();
        if (suffix.length < REASONING_FOLLOWUP_MAX_CHARS && !cjkDeliverable(suffix)) continue;
        if (cjkRatio(source.slice(0, at)) > CJK_PREFIX_MAX) continue;
        if (deliverableCjkRatio(suffix) < CJK_SUFFIX_MIN) continue;
        return at;
    }
    // "Figure 3 是…" is a Chinese answer that does not start on a CJK character.
    // The last such paragraph is the conclusion; an earlier break still has
    // the rest of the plan in its tail.
    let cut = -1;
    for (const match of source.matchAll(/\n\n/g)) {
        const at = (match.index ?? 0) + 2;
        if (at <= REASONING_FOLLOWUP_MAX_CHARS) continue;
        const suffix = source.slice(at).trim();
        if (!cjkDeliverable(suffix)) continue;
        if (cjkRatio(source.slice(0, at)) > CJK_PREFIX_MAX) continue;
        cut = at;
    }
    return cut;
}

function cjkDeliverable(text: string): boolean {
    const body = (text || "").trim();
    if (body.length < 12) return false;
    if (looksLikeInternalMonologue(body)) return false;
    return deliverableCjkRatio(body) >= CJK_SUFFIX_MIN;
}

function deliverableCjkRatio(text: string): number {
    CITED_FILE_TOKEN_RE.lastIndex = 0;
    return cjkRatio(String(text || "").replace(CITED_FILE_TOKEN_RE, " "));
}

function cjkRatio(text: string): number {
    let cjk = 0;
    let total = 0;
    for (const ch of text) {
        if (ch === " " || ch === "\n" || ch === "\t" || ch === "\r") continue;
        if (ch >= "\u4e00" && ch <= "\u9fff") {
            cjk += 1;
            total += 1;
            continue;
        }
        // Skip punctuation/symbols so "：。，" does not dilute a Chinese answer.
        if ((ch >= "!" && ch <= "/") || (ch >= ":" && ch <= "@") || (ch >= "[" && ch <= "`") || (ch >= "{" && ch <= "~")) continue;
        if (ch >= "\u3000" && ch <= "\u303f") continue;
        if (ch >= "\uff00" && ch <= "\uffef") continue;
        total += 1;
    }
    return total === 0 ? 0 : cjk / total;
}

function trailTailContainsBody(think: string, body: string): boolean {
    if (body.length < TRAIL_TAIL_MIN_BODY_CHARS) return false;
    const tailLen = Math.min(think.length, Math.max(body.length * 2, 400));
    return think.slice(think.length - tailLen).includes(body);
}
