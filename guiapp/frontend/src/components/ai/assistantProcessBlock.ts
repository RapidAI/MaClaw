import { localizeText } from "../../i18n";
import type { CodingAgentProcessKind } from "./CodingAgentProcessIcon";
import { sessionToolIconKind, splitAssistantToolCallContent, toolMarkerPattern, type AssistantToolCall } from "./assistantToolCall";
import { codingThoughtTextIsBlank } from "./assistantLiveActivity";
import { codingTrailPathLooksLikeFile } from "./CodingAgentProgressStatus";
import { codingAgentRoundDetailLabel, type CodingProcessRoundCounts } from "./codingProcessRounds";

/**
 * The session agent's turn, the way a reader wants to meet it: the goal
 * the model stated, the operations behind it (its thinking as one block,
 * every call on its own row), and a closing line that names what the turn
 * did.
 *
 * The coding trail has the same shape with its own rounds, so this is the
 * ordinary-chat counterpart: one turn, one goal, one set of operations,
 * one count. The words here are the coding trail's words, so the two
 * surfaces read the same.
 */

/**
 * The model's own words: the goal and the action direction it states.
 *
 * The session agent says what it is about to do before it acts, and keeps
 * saying where it is while it works. That text leads the block; the tool
 * markers inside it are taken out, because a call is not part of the
 * model's words.
 */
export function sessionProcessText(content: string, calls: AssistantToolCall[] | undefined): string {
    const segments = splitAssistantToolCallContent(content, calls);
    const parts: string[] = [];
    for (const segment of segments) {
        if (segment.kind !== "text") continue;
        const text = (segment.text || "").trim();
        if (text) parts.push(text);
    }
    return parts.join("\n\n");
}

/**
 * The model's words, split by the job they do.
 *
 * While the turn runs the first paragraph is the goal and the action
 * direction the model states; the paragraphs after it are the progress it
 * reports while it works. A settled turn has no goal line: its text is the
 * answer.
 *
 * A fenced code block is never split. A blank line inside one is source,
 * not a paragraph break, so the cut waits for the fence to close.
 */
export interface SessionProcessTextParts {
    /** The first paragraph: the goal the model states. */
    goal: string;
    /** Everything after the goal, in order. */
    rest: string;
}

export function sessionProcessTextParts(text: string): SessionProcessTextParts {
    const trimmed = (text || "").trim();
    if (!trimmed) return { goal: "", rest: "" };
    const lines = trimmed.split("\n");
    let fence = "";
    for (let index = 0; index < lines.length; index++) {
        const line = lines[index].trim();
        if (fence) {
            if (line.startsWith(fence)) fence = "";
            continue;
        }
        if (line.startsWith("```") || line.startsWith("~~~")) {
            fence = line.slice(0, 3);
            continue;
        }
        if (!line) {
            return {
                goal: lines.slice(0, index).join("\n").trim(),
                rest: lines.slice(index + 1).join("\n").trim(),
            };
        }
    }
    // One paragraph: the whole text is the goal.
    return { goal: trimmed, rest: "" };
}

/**
 * The goal line is one row, so it cannot carry a block. A heading, a
 * quote or a list marker would show its raw characters there, so the
 * marker is dropped and the words behind it stay.
 *
 * The coding trail's goal row is plain prose — a request, a task title —
 * so the session goal reads the same way.
 */
export function sessionProcessGoalText(text: string): string {
    return (text || "")
        // A heading.
        .replace(/^\s{0,3}#{1,6}(?:[ \t]*\n|[ \t]+|$)/u, "")
        // A quote. The space behind it is optional — ">引用" is a quote
        // too, and the marker must not stand on the goal row.
        .replace(/^\s{0,3}>[ \t]?/u, "")
        // A bullet.
        .replace(/^\s{0,3}(?:[-*+]|\u2022|\u00b7)(?:[ \t]*\n|[ \t]+|$)/u, "")
        // An ordered item.
        .replace(/^\s{0,3}\d+[.)](?:[ \t]*\n|[ \t]+|$)/u, "")
        .trim();
}

/**
 * The turn's thinking, split into paragraphs.
 *
 * The split is how the goal is found (the first thought that can carry it
 * becomes the goal line) and how blank thoughts — whitespace, a rule, a
 * step banner — are dropped so the count on the closing line matches what
 * is drawn. The block itself paints every remaining paragraph as ONE
 * thought block: the paragraphs had no call between them, so a stack of
 * identical 思考过程 rows only repeated the same label. A blank line ends a
 * paragraph; a fenced code block is never split.
 */
export function sessionProcessThinkingItems(reasoning: string): string[] {
    const text = (reasoning || "").trim();
    if (!text) return [];
    const blocks: string[] = [];
    let current: string[] = [];
    let fence = "";
    for (const line of text.split("\n")) {
        const trimmed = line.trim();
        if (fence) {
            if (trimmed.startsWith(fence)) fence = "";
            current.push(line);
            continue;
        }
        if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
            fence = trimmed.slice(0, 3);
            current.push(line);
            continue;
        }
        if (!trimmed) {
            if (current.length) blocks.push(current.join("\n").trim());
            current = [];
            continue;
        }
        current.push(line);
    }
    if (current.length) blocks.push(current.join("\n").trim());
    return blocks.filter((block) => block && !codingThoughtTextIsBlank(block));
}

/**
 * The goal of a session turn, and the rows behind it.
 *
 * The model states what it is about to do before it acts, and that sentence
 * is the goal of the turn. It arrives in one of two places: the model's
 * own words (the first paragraph) or its thinking. A turn that opens with
 * a tool call writes no words at all — the transcript of such a turn has
 * an empty body, thirty turns out of thirty in the stored sessions — so a
 * goal read from the words alone would be missing exactly when the reader
 * looks for it. The first thought that carries it is the goal then, and it
 * is not repeated as a thinking row: the count on the closing line has to
 * match the rows above it.
 */
export interface SessionProcessGoalParts {
    /** The goal line's text. Empty when the model has not said anything yet. */
    goal: string;
    /** The text after the goal. */
    rest: string;
    /** The thinking behind the goal, in order. */
    thoughts: string[];
    /**
     * Which thought became the goal: -1 when the goal came from the words
     * or when there is none. That thought is the goal, not a row, so it is
     * not drawn twice.
     */
    goalThoughtIndex: number;
}

/**
 * The prose in front of the first code fence, and the code behind it.
 *
 * The goal row is one line of prose: a code block would show its raw
 * fence markers there, and raw markers on the goal row are the worst
 * thing a goal row can show. So the goal is the prose, and the block
 * itself goes where it can be painted as code.
 */
function sessionProcessProseAndCode(text: string): { prose: string; code: string } {
    const lines = (text || "").split("\n");
    let fence = "";
    for (let index = 0; index < lines.length; index++) {
        const trimmed = lines[index].trim();
        if (fence) {
            if (trimmed.startsWith(fence)) fence = "";
            continue;
        }
        if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
            return {
                prose: lines.slice(0, index).join("\n").trim(),
                code: lines.slice(index).join("\n").trim(),
            };
        }
    }
    return { prose: (text || "").trim(), code: "" };
}

export function sessionProcessGoalParts(
    words: string,
    reasoning: string,
): SessionProcessGoalParts {
    const parts = sessionProcessTextParts(words);
    const thoughts = sessionProcessThinkingItems(reasoning);
    // The words: the first paragraph is the goal, the rest is the body.
    // A code block is not a goal and may not sit on the goal row, so the
    // goal is the prose in front of the first fence and the block itself
    // goes to the body, where it is painted as a code block.
    const written = sessionProcessProseAndCode(parts.goal);
    const fromWords = sessionProcessGoalText(written.prose);
    if (fromWords) {
        // The body keeps what the goal row cannot carry: the code that
        // came with it, and the paragraphs after it.
        const rest = [written.code, parts.rest]
            .filter((piece) => piece.trim())
            .join("\n\n");
        return { goal: fromWords, rest, thoughts, goalThoughtIndex: -1 };
    }
    // The words were all code (or there were none): the body keeps them
    // as they are, because the paragraphs after the fence are not the
    // body on their own.
    const rest = parts.goal.trim() ? words : parts.rest;
    // The model wrote nothing before it acted: its first thought is the
    // goal. The goal takes the same piece a thought's own words would: the
    // prose in front of the first fence — a fence that stayed on the goal
    // row would show its raw characters, but skipping the whole thought
    // made the goal fall through to a LATER thought, and the block then
    // read newest-first (the title above older rows). So the prose is
    // promoted and the fence with everything behind it stays on the row.
    // A thought that leaves nothing to read is not a goal either: it stays
    // a row, because a goal line that says nothing and a missing row are
    // the same loss. The first thought that can carry the goal is it.
    for (let index = 0; index < thoughts.length; index++) {
        const split = sessionProcessProseAndCode(thoughts[index]);
        const candidate = sessionProcessGoalText(split.prose);
        if (!candidate) continue;
        if (!split.code) {
            return { goal: candidate, rest, thoughts, goalThoughtIndex: index };
        }
        // The row keeps the remainder (the code and whatever follows it),
        // so the promoted prose is not duplicated and no thought is lost.
        const rows = thoughts.map((entry, at) => (at === index ? split.code : entry));
        return { goal: candidate, rest, thoughts: rows, goalThoughtIndex: -1 };
    }
    return { goal: "", rest, thoughts, goalThoughtIndex: -1 };
}

/**
 * The answer the model gave after its last call.
 *
 * The transcript of a tool-using turn holds what the model said while it
 * worked and, after the last call, what it finally answered. Only the
 * second part is the answer — the rest is the narration of the work, and
 * it goes away once the turn is over.
 *
 * The host writes a marker where a call happened, so the text after the
 * last marker is the answer. A transcript that ends on a call has no
 * answer of its own. The marker format comes from `assistantToolCall.ts`,
 * so this rule cannot drift from the format that writes the markers.
 */
export function sessionProcessAnswerText(content: string): string {
    const text = content || "";
    const marker = toolMarkerPattern();
    let end = -1;
    let match: RegExpExecArray | null;
    while ((match = marker.exec(text))) end = match.index + match[0].length;
    if (end < 0) return "";
    return text.slice(end).trim();
}

/**
 * The file a call touched, when the call names one.
 *
 * A call carries its arguments as text: a JSON blob with the path under one
 * of a few keys, or the plain path on its own.
 */
function sessionCallFile(call: AssistantToolCall): string {
    const detail = (call.detail || "").trim();
    if (!detail) return "";
    if (detail.startsWith("{")) {
        try {
            const parsed = JSON.parse(detail) as Record<string, unknown> | null;
            const value = parsed && typeof parsed === "object"
                ? parsed.path ?? parsed.file ?? parsed.file_path ?? parsed.filename
                : "";
            if (typeof value === "string" && value.trim()) return value.trim();
        } catch {
            // Not JSON: the detail is the plain path.
        }
    }
    const first = (detail.split(/\s+/)[0] || "").replace(/^["']|["']$/g, "");
    return first;
}

/**
 * The counts of a session turn, in the coding trail's own shape.
 *
 * Files are counted once: three reads of the same file are one file the
 * turn looked at. The buckets match the coding trail's, so the two surfaces
 * read the same way.
 */
export function sessionProcessCounts(
    calls: AssistantToolCall[] | undefined,
    thoughts: number,
): CodingProcessRoundCounts {
    const viewed = new Set<string>();
    const modified = new Set<string>();
    let commands = 0;
    let searches = 0;
    let tools = 0;
    for (const call of calls || []) {
        const kind = sessionToolIconKind(call);
        const file = sessionCallFile(call);
        switch (kind) {
            case "read":
                viewed.add(codingTrailPathLooksLikeFile(file) ? file : `view-${call.id}`);
                break;
            case "edit":
            case "write":
                modified.add(codingTrailPathLooksLikeFile(file) ? file : `edit-${call.id}`);
                break;
            case "run":
                commands += 1;
                break;
            case "search":
            case "find":
                searches += 1;
                break;
            default:
                tools += 1;
                break;
        }
    }
    return {
        thoughts,
        viewed: viewed.size,
        modified: modified.size,
        commands,
        searches,
        tools,
    };
}

/** One operation row of a session turn: a call the turn made. */
export interface SessionProcessCallRow {
    id: string;
    /** The mark the row carries, from the tool's own name. */
    kind: CodingAgentProcessKind | null;
    /** What the turn did: 已执行. The coding trail's own wording. */
    label: string;
    /** The tool behind the row, when the mark alone does not name it. */
    subject?: string;
    /** The operand: the file, the command, the pattern. */
    object?: string;
    /** The operand names a file, so it gets the file mark. */
    isFile?: boolean;
}

/**
 * The calls of a session turn, as the rows the coding trail paints.
 *
 * The call that runs now is not one of them: the live strip already shows
 * it, and one call must never appear twice.
 */
export function sessionProcessCallRows(
    calls: AssistantToolCall[] | undefined,
    lang: string,
    excludeId?: string,
): SessionProcessCallRow[] {
    const rows: SessionProcessCallRow[] = [];
    for (const call of calls || []) {
        if (excludeId && call.id === excludeId) continue;
        const kind = sessionToolIconKind(call);
        const name = (call.name || "").trim();
        const detail = (call.detail || "").trim();
        const file = sessionCallFile(call);
        // A file operation names the file it touched, not the JSON blob it
        // was called with.
        const fileKind = kind === "read" || kind === "edit" || kind === "write";
        const object = fileKind && file ? file : (detail || name);
        // An unknown tool has no mark of its own, so the row names it.
        const subject = !kind && name ? name : undefined;
        rows.push({
            id: call.id,
            kind,
            label: codingAgentRoundDetailLabel(kind || "other", lang),
            subject,
            // An operand that repeats the tool's own name says nothing: the
            // row already names the tool.
            object: object && object !== subject ? object : undefined,
            isFile: fileKind && codingTrailPathLooksLikeFile(object),
        });
    }
    return rows;
}
