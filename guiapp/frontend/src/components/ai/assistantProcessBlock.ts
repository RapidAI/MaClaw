import { localizeText } from "../../i18n";
import { sessionToolIconKind, splitAssistantToolCallContent, type AssistantToolCall } from "./assistantToolCall";
import { codingTrailPathLooksLikeFile } from "./CodingAgentProgressStatus";

/**
 * The session agent's turn, the way a reader wants to meet it: the model's
 * purpose first, then the thinking behind it, then the tool calls, and a
 * closing line that names what the turn did.
 *
 * The coding trail has its own shape (rounds, each with an aggregate line).
 * This is the ordinary-chat counterpart: one turn, one purpose, one count.
 */

/** What a session turn did, counted for the closing line. */
export interface SessionProcessCounts {
    /** Tool calls the turn made, in total. */
    calls: number;
    /** Distinct files the turn read. */
    viewed: number;
    /** Distinct files the turn changed. */
    modified: number;
    /** Commands the turn ran. */
    commands: number;
    /** Searches the turn ran. */
    searches: number;
    /** Everything else the turn called. */
    tools: number;
}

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
 * The counts of a session turn.
 *
 * Files are counted once: three reads of the same file are one file the turn
 * looked at. The buckets match the coding trail's, so the two surfaces read
 * the same way.
 */
export function sessionProcessCounts(calls: AssistantToolCall[] | undefined): SessionProcessCounts {
    const viewed = new Set<string>();
    const modified = new Set<string>();
    let commands = 0;
    let searches = 0;
    let tools = 0;
    let total = 0;
    for (const call of calls || []) {
        total += 1;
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
        calls: total,
        viewed: viewed.size,
        modified: modified.size,
        commands,
        searches,
        tools,
    };
}

/**
 * The closing line of a session turn: what it did, in one line.
 *
 * The wording follows the coding trail's aggregate line ("查看 3 个文件,
 * 执行 2 条命令"), so the two surfaces speak the same language.
 */
export function sessionProcessSummaryText(counts: SessionProcessCounts, lang: string): string {
    const parts: string[] = [];
    if (counts.calls > 0) {
        parts.push(localizeText(
            lang,
            `made ${counts.calls} tool ${counts.calls === 1 ? "call" : "calls"}`,
            `工具调用 ${counts.calls} 次`,
            `工具呼叫 ${counts.calls} 次`,
        ));
    }
    if (counts.viewed > 0) {
        parts.push(localizeText(
            lang,
            `viewed ${counts.viewed} ${counts.viewed === 1 ? "file" : "files"}`,
            `查看 ${counts.viewed} 个文件`,
            `查看 ${counts.viewed} 個檔案`,
        ));
    }
    if (counts.modified > 0) {
        parts.push(localizeText(
            lang,
            `modified ${counts.modified} ${counts.modified === 1 ? "file" : "files"}`,
            `修改 ${counts.modified} 个文件`,
            `修改 ${counts.modified} 個檔案`,
        ));
    }
    if (counts.commands > 0) {
        parts.push(localizeText(
            lang,
            `ran ${counts.commands} ${counts.commands === 1 ? "command" : "commands"}`,
            `执行 ${counts.commands} 条命令`,
            `執行 ${counts.commands} 條命令`,
        ));
    }
    if (counts.searches > 0) {
        parts.push(localizeText(
            lang,
            `searched ${counts.searches} ${counts.searches === 1 ? "time" : "times"}`,
            `搜索 ${counts.searches} 次`,
            `搜尋 ${counts.searches} 次`,
        ));
    }
    if (counts.tools > 0) {
        parts.push(localizeText(
            lang,
            `used ${counts.tools} other ${counts.tools === 1 ? "tool" : "tools"}`,
            `其他工具 ${counts.tools} 个`,
            `其他工具 ${counts.tools} 個`,
        ));
    }
    return parts.join(", ");
}
