import type { ChatMessage } from "./useAIAssistant";
import { splitInlineThinkTags, startsWithInlineThinkOpen } from "./assistantReasoningBody";
import { omitGoalContinuationHeader, sanitizeVisibleChatText } from "./visibleChatText";
import { legacyMarkVisual } from "../remote/remoteStreamMarks";
import { displayMathAfterLine, markdownFenceAfterLine } from "./aiAssistantMarkdownNormalize";
import { isChineseLang, localizeText } from "../../i18n";


/**
 * Decorative pictograph ranges (no emoji literals in source).
 * Leading clusters may include ZWJ sequences; mid-label strip is single code points + VS16.
 */
// Regional indicators sit inside 1F300–1FAFF; listed ranges match corelib/textutil.
// U+2B50 (⭐) sits outside 2600–27BF; include explicitly for rating columns.
const PICTOGRAPH_UNIT = "[\\u{1F300}-\\u{1FAFF}\\u{2600}-\\u{27BF}\\u{2300}-\\u{23FF}\\u{2B50}]\\uFE0F?";
/** Precompiled /gu matcher; exec callers save/restore lastIndex for re-entrancy. */
const PICTOGRAPH_CLUSTER_RE = new RegExp(`${PICTOGRAPH_UNIT}(?:\\u200D${PICTOGRAPH_UNIT})*`, "gu");
const COLLAPSE_INLINE_SPACES_RE = /[ \t]{2,}/g;
const TRAILING_INLINE_SPACES_RE = /[ \t]+$/g;
const LEADING_EMOJI_CLUSTER = new RegExp(
    `^(?:${PICTOGRAPH_UNIT}(?:\\u200D${PICTOGRAPH_UNIT})*\\s*)+`,
    "u",
);

const STAR_MARK = "\u2B50";

/** Agent-loop backoff lines. They update one status row instead of stacking.
 * The in-flight sentence ends without a colon, so it gets its own branch —
 * the cloud mirror strips the [LiveStatus:…] marker before display, and the
 * plain sentence must still classify into the same slot. */
const LLM_RETRY_PROGRESS = /^(?:重试 \d+\/\d+|仍在重试，第 \d+ 次)：|^正在重新请求模型（第 \d+ 次）$/;
const LLM_RETRY_LIVE_STATUS = /^\[LiveStatus:([a-z0-9-]+)\]\s*/i;

export function isLLMRetryProgress(text: string): boolean {
    return LLM_RETRY_PROGRESS.test(text.trim());
}

/**
 * The agent loop marks one chat row with [LiveStatus:llm-retry].
 * The prefix is not shown. A later sentence for that same row replaces it,
 * including the in-flight line after the countdown ends.
 */
export function liveStatusProgress(text: string): { slot: string; text: string } {
    const trimmed = text.trim();
    const match = trimmed.match(LLM_RETRY_LIVE_STATUS);
    if (match) {
        return { slot: match[1].toLowerCase(), text: trimmed.slice(match[0].length).trim() };
    }
    if (isLLMRetryProgress(trimmed)) return { slot: "llm-retry", text: trimmed };
    return { slot: "", text: trimmed };
}

export type InlineMarkVisual =
    | { kind: "status"; status: "ok" | "error" | "pending" | "warn" | "tool" }
    | { kind: "bolt" }
    | { kind: "star" };

/** Map a single pictograph base (no FE0F) to an inline SVG visual, or null if decorative. */
export function inlineMarkVisual(base: string): InlineMarkVisual | null {
    if (base === STAR_MARK) return { kind: "star" };
    const legacy = legacyMarkVisual(base);
    if (!legacy) return null;
    if (legacy.kind === "bolt") return { kind: "bolt" };
    return { kind: "status", status: legacy.status };
}

/**
 * Resolve a matched pictograph cluster to a visual.
 * Multi-codepoint ZWJ sequences are always decorative (stripped).
 */
export function classifyPictographCluster(cluster: string): InlineMarkVisual | null {
    let singleBase: string | null = null;
    // Walk code points; collect pictograph bases (skip FE0F / ZWJ joiners).
    for (const ch of cluster) {
        const cp = ch.codePointAt(0)!;
        if (cp === 0xfe0f || cp === 0x200d) continue;
        if (singleBase !== null) return null;
        singleBase = ch;
    }
    if (singleBase === null) return null;
    return inlineMarkVisual(singleBase);
}

/** True when text may contain a pictograph cluster worth scanning at render time. */
export function textMayContainPictograph(text: string): boolean {
    return mayContainPictograph(text);
}

/**
 * Split plain text into string segments and pictograph clusters (for SVG swap).
 * Decorative clusters are omitted; callers map semantic clusters via classifyPictographCluster.
 */
export function splitTextByPictographClusters(text: string): Array<string | { cluster: string; visual: InlineMarkVisual }> {
    if (!text || !mayContainPictograph(text)) return text ? [text] : [];
    const parts: Array<string | { cluster: string; visual: InlineMarkVisual }> = [];
    const re = PICTOGRAPH_CLUSTER_RE;
    const savedLastIndex = re.lastIndex;
    re.lastIndex = 0;
    let lastIndex = 0;
    try {
        let match: RegExpExecArray | null;
        while ((match = re.exec(text)) !== null) {
            if (match.index > lastIndex) parts.push(text.slice(lastIndex, match.index));
            const cluster = match[0];
            const visual = classifyPictographCluster(cluster);
            if (visual) parts.push({ cluster, visual });
            // Decorative: omit from output.
            lastIndex = match.index + cluster.length;
        }
    } finally {
        re.lastIndex = savedLastIndex;
    }
    if (lastIndex < text.length) parts.push(text.slice(lastIndex));
    return parts;
}

export function stripLeadingEmojiCluster(text: string): string {
    return text.replace(LEADING_EMOJI_CLUSTER, "");
}

/** Markdown structural prefixes that may sit before a decorative line-start pictograph. */
const MD_LINE_PREFIX = /^(#{1,6}[ \t]+|[-*+][ \t]+|\d+\.[ \t]+|>[ \t]+)/;

/**
 * Strip decorative pictograph clusters on a single line (leading + mid-sentence),
 * after optional indentation and a markdown structural prefix.
 * Semantic status/star marks are kept for SVG substitution at render time.
 */
export function stripLineLeadingEmoji(line: string): string {
    return stripLineDecorativePictographs(line);
}

/**
 * Outside fenced code: remove chatbot-style decorative pictographs everywhere on
 * the line, keep status/star marks for StatusGlyph / IconStar rendering.
 */
export function stripLineDecorativePictographs(line: string): string {
    if (!line || !mayContainPictograph(line)) return line;

    let wsEnd = 0;
    while (wsEnd < line.length) {
        const ch = line.charCodeAt(wsEnd);
        if (ch === 0x20 || ch === 0x09) wsEnd++;
        else break;
    }
    const afterWs = line.slice(wsEnd);
    const mdMatch = afterWs.match(MD_LINE_PREFIX);
    const mdPrefix = mdMatch?.[0] ?? "";
    const rest = mdPrefix ? afterWs.slice(mdPrefix.length) : afterWs;

    // Walk clusters; drop trailing padding spaces with decorative marks only.
    // Do NOT strip FE0F/ZWJ globally afterward — that would mutilate kept status marks
    // (e.g. U+26A0 + VS16) when a decorative mark also appears on the same line.
    let changed = false;
    let lastIndex = 0;
    const chunks: string[] = [];
    const re = PICTOGRAPH_CLUSTER_RE;
    const savedLastIndex = re.lastIndex;
    re.lastIndex = 0;
    try {
        let match: RegExpExecArray | null;
        while ((match = re.exec(rest)) !== null) {
            if (match.index > lastIndex) chunks.push(rest.slice(lastIndex, match.index));
            const cluster = match[0];
            let end = match.index + cluster.length;
            if (classifyPictographCluster(cluster)) {
                chunks.push(cluster);
                lastIndex = end;
                continue;
            }
            changed = true;
            // Drop spaces/tabs that trailed the decorative cluster (AI-flavor padding).
            while (end < rest.length) {
                const ch = rest.charCodeAt(end);
                if (ch === 0x20 || ch === 0x09) end++;
                else break;
            }
            lastIndex = end;
        }
    } finally {
        re.lastIndex = savedLastIndex;
    }
    if (lastIndex < rest.length) chunks.push(rest.slice(lastIndex));

    if (!changed) return line;

    // Collapse residual double spaces introduced by mid-line removals only.
    const tidy = chunks
        .join("")
        .replace(COLLAPSE_INLINE_SPACES_RE, " ")
        .replace(TRAILING_INLINE_SPACES_RE, "");

    return line.slice(0, wsEnd) + mdPrefix + tidy;
}

/**
 * Line-array form of the chat-body display policy (avoids join/split when the
 * caller already has lines). Strips decorative pictographs outside fenced code
 * blocks; semantic status/star marks are preserved for SVG rendering.
 */
export function prepareChatBodyLines(lines: string[]): string[] {
    // Fence and formula state only decide which lines keep their pictographs.
    // A reply with none can return the same array. Streaming re-renders this
    // on every flush.
    let hasPictograph = false;
    for (let i = 0; i < lines.length; i++) {
        if (mayContainPictograph(lines[i])) {
            hasPictograph = true;
            break;
        }
    }
    if (!hasPictograph) return lines;

    let fenceMarker = "";
    let math: "$$" | "\\[" | "" = "";
    // Copy only once a line actually changes, so status-mark-only replies keep
    // the input array.
    let out: string[] | null = null;
    for (let i = 0; i < lines.length; i++) {
        const line = lines[i];
        let next = line;
        if (math) {
            // Backticks inside a formula are TeX, so the following prose is
            // still stripped. The formula lines themselves were stripped before.
            math = displayMathAfterLine(line, math);
            next = stripLineDecorativePictographs(line);
        } else {
            const nextFence = markdownFenceAfterLine(line, fenceMarker);
            // A marker glued to prose (`title``` `) opens the fence too, so the
            // following code body keeps its pictographs.
            if (fenceMarker || nextFence) {
                fenceMarker = nextFence;
            } else {
                math = displayMathAfterLine(line, "");
                next = stripLineDecorativePictographs(line);
            }
        }
        if (next !== line) {
            if (!out) out = lines.slice(0, i);
            out.push(next);
        } else if (out) {
            out.push(line);
        }
    }
    return out ?? lines;
}

/** True when text may contain decorative pictograph bases (fast reject for clean text). */
function mayContainPictograph(text: string): boolean {
    // BMP dingbats/misc symbols + star + any non-BMP code unit (surrogate) as a cheap filter.
    for (let i = 0; i < text.length; i++) {
        const c = text.charCodeAt(i);
        if (c >= 0x2300 && c <= 0x27bf) return true;
        if (c === 0x2b50) return true; // ⭐ rating star (outside 2600–27BF)
        if (c >= 0xd800 && c <= 0xdbff) return true; // high surrogate → non-BMP (emoji planes)
    }
    return false;
}

/**
 * Chat-body display policy: strip decorative pictographs (line-leading and
 * mid-sentence "AI flavor") outside fenced code blocks. Semantic status marks
 * (check / warn / cross / …) and stars are kept so the renderer can swap them
 * for SVG glyphs. Display-only — does not mutate storage.
 */
// stripInlineThinkTags hides a model's raw <think> block from the chat
// bubble. Official cloud turns speak the Responses API; an older server
// still forwards those tags as answer text. This is a drop, not a lane move:
// the inside is discarded here. visibleAssistantReplyForMessage is what parks
// it in reasoning. Either close ends either open, and matching folds ASCII
// only — a whole-string toLowerCase shifts the cut when İ grows, and a
// `<think>.*$` fallback drops the answer after an escaped close.
// Leading whitespace left by a prefix block is dropped. Other text is kept.
function stripInlineThinkTags(text: string): string {
    if (!text || (!text.includes("<") && !text.includes("&"))) return text;
    const split = splitInlineThinkTags(text);
    if (split.content === text) return text;
    if (startsWithInlineThinkOpen(text)) return split.content.replace(/^\s+/, "");
    return split.content;
}

function prepareChatBodyLinesWithState(
    lines: string[],
    startFence: string,
    startMath: "$$" | "\\[" | "",
): { lines: string[]; changed: boolean; fenceMarker: string; math: "$$" | "\\[" | "" } {
    let fenceMarker = startFence;
    let math: "$$" | "\\[" | "" = startMath;
    let out: string[] | null = null;
    for (let i = 0; i < lines.length; i++) {
        const line = lines[i];
        let next = line;
        if (math) {
            math = displayMathAfterLine(line, math);
            next = stripLineDecorativePictographs(line);
        } else {
            const nextFence = markdownFenceAfterLine(line, fenceMarker);
            if (fenceMarker || nextFence) {
                fenceMarker = nextFence;
            } else {
                math = displayMathAfterLine(line, "");
                next = stripLineDecorativePictographs(line);
            }
        }
        if (next !== line) {
            if (!out) out = lines.slice(0, i);
            out.push(next);
        } else if (out) {
            out.push(line);
        }
    }
    return { lines: out ?? lines, changed: out !== null, fenceMarker, math };
}

interface PreparedChatBodyCacheEntry {
    raw: string;
    out: string;
    // Incremental streaming cursor up to the last '\n' boundary when the raw
    // text has no inline <think> tags or goal continuation header and no
    // sanitized control characters changed byte offsets.
    canExtend: boolean;
    prefixEnd: number;
    prefixOut: string;
    fenceAtPrefix: string;
    mathAtPrefix: "$$" | "\\[" | "";
}

let lastPreparedChatBody: PreparedChatBodyCacheEntry | null = null;

export function prepareChatBodyForDisplay(text: string): string {
    if (!text) return "";
    if (lastPreparedChatBody && lastPreparedChatBody.raw === text) {
        return lastPreparedChatBody.out;
    }
    // Incremental append-only fast path for streaming replies: when the new
    // text extends the cached prefix and the appended tail contains no
    // inline-think/control/goal-header characters, only process the newly
    // appended tail lines using the saved fence/math state.
    if (
        lastPreparedChatBody
        && lastPreparedChatBody.canExtend
        && lastPreparedChatBody.prefixEnd > 0
        && text.length > lastPreparedChatBody.raw.length
        && text.startsWith(lastPreparedChatBody.raw.slice(0, lastPreparedChatBody.prefixEnd))
    ) {
        const tailRaw = text.slice(lastPreparedChatBody.prefixEnd);
        if (
            !tailRaw.includes("<")
            && !tailRaw.includes("&")
            && !tailRaw.includes("[系统续接]")
            && sanitizeVisibleChatText(tailRaw) === tailRaw
        ) {
            const tailLines = tailRaw.split("\n");
            let newPrefixEnd = lastPreparedChatBody.prefixEnd;
            let newPrefixOut = lastPreparedChatBody.prefixOut;
            let fenceAtNewPrefix = lastPreparedChatBody.fenceAtPrefix;
            let mathAtNewPrefix = lastPreparedChatBody.mathAtPrefix;
            const lastNl = tailRaw.lastIndexOf("\n");
            let fullOut: string;
            if (lastNl >= 0) {
                const completedLines = tailLines.slice(0, -1);
                const partialLine = tailLines[tailLines.length - 1];
                const completedRes = prepareChatBodyLinesWithState(completedLines, lastPreparedChatBody.fenceAtPrefix, lastPreparedChatBody.mathAtPrefix);
                const partialRes = prepareChatBodyLinesWithState([partialLine], completedRes.fenceMarker, completedRes.math);
                newPrefixEnd = lastPreparedChatBody.prefixEnd + lastNl + 1;
                newPrefixOut = lastPreparedChatBody.prefixOut + completedRes.lines.join("\n") + "\n";
                fenceAtNewPrefix = completedRes.fenceMarker;
                mathAtNewPrefix = completedRes.math;
                fullOut = newPrefixOut + partialRes.lines[0];
            } else {
                const partialRes = prepareChatBodyLinesWithState(tailLines, lastPreparedChatBody.fenceAtPrefix, lastPreparedChatBody.mathAtPrefix);
                fullOut = lastPreparedChatBody.prefixOut + partialRes.lines[0];
            }
            lastPreparedChatBody = {
                raw: text,
                out: fullOut,
                canExtend: true,
                prefixEnd: newPrefixEnd,
                prefixOut: newPrefixOut,
                fenceAtPrefix: fenceAtNewPrefix,
                mathAtPrefix: mathAtNewPrefix,
            };
            return fullOut;
        }
    }

    // Display only. Stored text keeps the phase line so a reopened task can
    // still hand the model the continuation contract. Strip lane sentinels
    // before the header check: a leading U+0001 is not whitespace, so the
    // line would no longer start with "[系统续接]" and the header would show.
    const sanitized = sanitizeVisibleChatText(text);
    const source = stripInlineThinkTags(sanitized);
    const withoutHeader = source.includes("[系统续接]") ? omitGoalContinuationHeader(source) : source;
    const identityPreserved = withoutHeader === text && !text.includes("<") && !text.includes("&");

    if (!withoutHeader || !mayContainPictograph(withoutHeader)) {
        lastPreparedChatBody = {
            raw: text,
            out: withoutHeader,
            canExtend: false,
            prefixEnd: 0,
            prefixOut: "",
            fenceAtPrefix: "",
            mathAtPrefix: "",
        };
        return withoutHeader;
    }

    const lines = withoutHeader.split("\n");
    let outStr = withoutHeader;
    let canExtend = false;
    let prefixEnd = 0;
    let prefixOut = "";
    let fenceAtPrefix = "";
    let mathAtPrefix: "$$" | "\\[" | "" = "";

    const lastNl = withoutHeader.lastIndexOf("\n");
    if (identityPreserved && lastNl >= 0 && withoutHeader.length >= 256) {
        const completedRes = prepareChatBodyLinesWithState(lines.slice(0, -1), "", "");
        const partialRes = prepareChatBodyLinesWithState([lines[lines.length - 1]], completedRes.fenceMarker, completedRes.math);
        prefixEnd = lastNl + 1;
        prefixOut = completedRes.lines.join("\n") + "\n";
        fenceAtPrefix = completedRes.fenceMarker;
        mathAtPrefix = completedRes.math;
        canExtend = true;
        outStr = (completedRes.changed || partialRes.changed)
            ? prefixOut + partialRes.lines[0]
            : withoutHeader;
    } else {
        const prepared = prepareChatBodyLines(lines);
        if (prepared !== lines) outStr = prepared.join("\n");
    }

    lastPreparedChatBody = {
        raw: text,
        out: outStr,
        canExtend,
        prefixEnd,
        prefixOut,
        fenceAtPrefix,
        mathAtPrefix,
    };
    return outStr;
}

/** Find the latest tool-specific progress message while the assistant is sending. */
export function findLatestToolProgressText(progressMessages: ChatMessage[], sending: boolean): string {
    if (!sending || progressMessages.length === 0) return "";
    for (let i = progressMessages.length - 1; i >= 0; i--) {
        const msg = progressMessages[i];
        // isToolProgressMessage already checks role/content/prefix.
        if (isToolProgressMessage(msg)) return msg.content || "";
    }
    return "";
}

export function isToolProgressMessage(msg: ChatMessage): boolean {
    if (msg.role !== "progress") return false;
    const content = msg.content?.trimStart() || "";
    if (!content) return false;
    const withoutPrefix = stripLeadingEmojiCluster(content).trim();
    return isRunningToolStatus(withoutPrefix);
}

/**
 * Strip residual pictographs inside a status label (skill names, etc.).
 * Removes ALL pictographs including status marks (progress labels are text-only).
 */
export function stripDecorativePictographs(text: string): string {
    // Fresh /gu each call — no shared lastIndex.
    return text
        .replace(new RegExp(PICTOGRAPH_UNIT, "gu"), "")
        // Drop orphaned ZWJ / VS16 left after removing multi-codepoint sequences.
        .replace(/[\u200D\uFE0F]/g, "")
        .replace(/\s{2,}/g, " ")
        .trim();
}

export function formatToolProgressStatus(text: string, lang: string): string {
    let cleaned = stripLeadingEmojiCluster(text.trim()).trim();
    cleaned = cleaned
        .replace(/\s*[（(](?:可继续输入|you can type ahead)[）)]\s*$/i, "")
        .replace(/\s*(?:\.\.\.|…)\s*$/, "")
        .trim();
    const runningAction = (localizeText(lang, "Running", "\u6b63\u5728\u6267\u884c"));
    const startingAction = (localizeText(lang, "Starting", "\u6b63\u5728\u542f\u52a8"));
    const skillMatch = cleaned.match(/(\u6b63\u5728\u6267\u884c|\u6b63\u5728\u542f\u52a8)\s*Skill[\u300c"]([^\u300d"]+)[\u300d"]?/);
    if (skillMatch?.[2]) {
        return `${isStartingToolAction(skillMatch[1]) ? startingAction : runningAction} ${stripDecorativePictographs(skillMatch[2])}`;
    }
    const toolPathMatch = cleaned.match(/^(\u6b63\u5728\u6267\u884c|\u6b63\u5728\u542f\u52a8|running|executing|starting|launching)\s+(?:Shell|Skill)\s*\/\s*([^/]+?)(?:\s*\/.*)?$/i);
    if (toolPathMatch?.[2]) {
        return `${isStartingToolAction(toolPathMatch[1]) ? startingAction : runningAction} ${stripDecorativePictographs(toolPathMatch[2])}`;
    }
    const englishSkillMatch = cleaned.match(/(running|executing|starting|launching)\s+Skill\s*["“]?([^"”]+)["”]?/i);
    if (englishSkillMatch?.[2]) {
        return `${isStartingToolAction(englishSkillMatch[1]) ? "Starting" : "Running"} ${stripDecorativePictographs(englishSkillMatch[2])}`;
    }
    return stripDecorativePictographs(cleaned) || ((localizeText(lang, "Working", "\u6b63\u5728\u6267\u884c")));
}

function isRunningToolStatus(text: string): boolean {
    return /^(?:\u6b63\u5728\u6267\u884c|\u6b63\u5728\u542f\u52a8)\s*(?:Skill[\u300c"]|(?:Shell|Skill)\s*\/)/.test(text)
        || /^(?:running|executing|starting|launching)\s+(?:Skill\b|(?:Shell|Skill)\s*\/)/i.test(text);
}

function isStartingToolAction(action: string): boolean {
    return /starting|launching|\u542f\u52a8/i.test(action);
}
