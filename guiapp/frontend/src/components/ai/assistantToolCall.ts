import type { CodingAgentProcessKind } from "./CodingAgentProcessIcon";
import { omitGoalContinuationHeader } from "./visibleChatText";

/** One tool invocation kept in the assistant transcript, not the 3-line progress tray. */
export interface AssistantToolCall {
    id: string;
    /** Raw tool name when the progress card includes one, otherwise the action label. */
    name: string;
    /** Localized action, e.g. "执行命令". Empty when it repeats the name. */
    action: string;
    /** Arguments or command text. */
    detail: string;
}

const TOOL_STATUS_LINE = /^(?:工具|Tool)\s*·\s*(.+)$/i;
const TOOL_NAME_IN_PARENS = /^(.*?)\s*\(([A-Za-z][A-Za-z0-9_.:-]*)\)\s*$/;
const PROGRESS_ONLY_ACTION = /^(?:命令进度|脚本进度|技能进度|command progress|script progress|skill progress)$/i;

/**
 * The marker the host writes into the transcript where a call happened.
 * Exported: the rules that read the transcript (which text is the answer,
 * for one) must not carry a second copy of the format that writes it — a
 * copy that drifts reads a marker that is not there and answers nothing.
 */
export function toolMarkerPattern(): RegExp {
    return /<!--maclaw-tool:([A-Za-z0-9_-]+)-->/g;
}

export function assistantToolCallMarker(id: string): string {
    return `<!--maclaw-tool:${id}-->`;
}

export function stripAssistantToolCallMarkers(text: string): string {
    if (!text || !text.includes("maclaw-tool:")) return text;
    return text.replace(toolMarkerPattern(), "").replace(/\n{3,}/g, "\n\n");
}

export function appendToolCallMarker(content: string, id: string): string {
    const marker = assistantToolCallMarker(id);
    if (!content) return `\n\n${marker}\n\n`;
    const gap = content.endsWith("\n\n") ? "" : content.endsWith("\n") ? "\n" : "\n\n";
    return `${content}${gap}${marker}\n\n`;
}

export function contentHasAssistantToolCall(text: string | undefined): boolean {
    return !!text && text.includes("maclaw-tool:");
}

/**
 * The terminal answer the host filed for a tool-using turn: the model's
 * last message, with the transport markers and the host continuation header
 * taken out. One rule, so the bubble and the session process block cannot
 * disagree about what the answer is.
 */
export function assistantToolCallTerminalAnswer(resultText: string | undefined): string {
    return omitGoalContinuationHeader(stripAssistantToolCallMarkers(resultText || "").trim());
}

/**
 * Completed body for a tool-using turn.
 * The terminal answer is the model's final message, stored separately from
 * the live transcript. Older history has no such answer: show the prose
 * after the last call, and if the transcript ends on a call, show the prose
 * that remains so the bubble is not blank.
 */
export function completedAssistantSummary(content: string, resultText?: string): string {
    // A settled turn shows resultText, not the live transcript. The host
    // continuation header can land there and would otherwise skip the bubble filter.
    const answer = assistantToolCallTerminalAnswer(resultText);
    if (answer) return answer;
    const source = omitGoalContinuationHeader(content || "");
    if (!source.includes("maclaw-tool:")) return source.trim();
    const parts = source
        .split(/<!--maclaw-tool:[A-Za-z0-9_-]+-->/g)
        .map((part) => part.trim())
        .filter(Boolean);
    if (!parts.length) return "";
    if (/<!--maclaw-tool:[A-Za-z0-9_-]+-->\s*$/.test(source)) return parts.join("\n\n");
    return parts[parts.length - 1];
}

const ASSISTANT_TASK_CANCELED_LINE = "任务已经应用户要求取消";
/** Host preview is truncateRunes(userText, 30). A longer first line is the model's own sentence. */
const HOST_CANCEL_PREVIEW_RUNES = 40;

/**
 * The host cancel exit is the whole reply: "Task cancelled." or
 * "Task cancelled: " plus the short preview the host itself truncated.
 * A later paragraph that only quotes that sentence, or a long first line
 * that merely starts with the prefix, is a finished answer.
 */
export function assistantHostCancelReply(text: string | undefined): boolean {
    const trimmed = (text || "").trim();
    if (!trimmed) return false;
    const first = trimmed.split(/\n/, 1)[0].trim();
    const exact = first === "Task cancelled.";
    let previewOk = false;
    if (first.startsWith("Task cancelled:")) {
        const preview = first.slice("Task cancelled:".length).trim();
        previewOk = preview.length > 0 && Array.from(preview).length <= HOST_CANCEL_PREVIEW_RUNES;
    }
    if (!exact && !previewOk) return false;
    const rest = trimmed.slice(first.length).trim();
    return rest === "" || rest === ASSISTANT_TASK_CANCELED_LINE;
}

/** A stored completed status is the terminal class. The host sentence fills in only when that status was never stored. */
export function assistantTaskSettledIncomplete(resultStatus: string | undefined, summary: string): boolean {
    if (resultStatus === "incomplete") return true;
    if (resultStatus === "completed") return false;
    if (assistantHostCancelReply(summary)) return true;
    return (summary || "").includes(ASSISTANT_TASK_CANCELED_LINE);
}

/** Progress ticks ("命令进度") stay in the live tray. The call itself belongs in the transcript. */
export function isProgressOnlyToolAction(action: string): boolean {
    return PROGRESS_ONLY_ACTION.test(action.trim());
}

const TOOL_FLIP_ARG_LIMIT = 42;
const TOOL_FLIP_ARG_KEYS = ["query", "q", "search", "keyword", "command", "cmd", "url", "uri", "path", "file", "file_path", "pattern", "name", "text", "message", "prompt"];

const SESSION_ICON_BY_TOOL: Record<string, CodingAgentProcessKind> = {
    bash: "run",
    run_terminal: "run",
    shell: "run",
    powershell: "run",
    ssh: "run",
    read_file: "read",
    read_files: "read",
    read_code: "read",
    read: "read",
    write_file: "write",
    write: "write",
    create_file: "write",
    edit_file: "edit",
    edit_lines: "edit",
    edit: "edit",
    str_replace: "edit",
    apply_patch: "edit",
    git_diff: "edit",
    list_directory: "find",
    list_dir: "find",
    search_files: "find",
    search: "find",
    glob: "find",
    ripgrep: "search",
    code_search: "search",
    grep_search: "search",
    grep: "search",
    web_search: "search",
    session_search: "search",
    search_code: "search",
    web_fetch: "web",
    fetch_url: "web",
    fetch_page: "web",
    open_page: "web",
    browse_page: "web",
    http_get: "web",
    browser: "web",
    computer_use: "web",
    computer_click: "web",
    code_navigation: "explore",
    todo_write: "todo",
    delegate_task: "agent",
    spawn_coding_agent: "agent",
};

const SESSION_ICON_PHRASES: Array<[RegExp, CodingAgentProcessKind]> = [
    [/执行命令|run command/i, "run"],
    [/读取文件|read file/i, "read"],
    [/写入文件|write file/i, "write"],
    [/编辑文件|edit file/i, "edit"],
    [/列出目录|搜索文件|查找文件|(?:^|\s)查找(?:\s|$)|list directory|search files/i, "find"],
    [/探索源码|探索代码|explore source/i, "explore"],
    [/检索内容|搜索网页|搜索网络|search content|web search/i, "search"],
    [/提取网页|访问网页|fetch(?:ing)? pages?|open page|browse page/i, "web"],
    [/委派任务|delegate task/i, "agent"],
    [/待办|(?:^|[^a-z0-9_])todo(?:[^a-z0-9_]|$)/i, "todo"],
];

/**
 * Status icon for a session-agent tool row. Names that have no matching
 * status stay unset so the row keeps its generic mark.
 */
export function sessionToolIconKind(call: { name?: string; action?: string }): CodingAgentProcessKind | null {
    const raw = (call.name || "").trim().toLowerCase();
    const bare = raw.startsWith("ssh_") ? raw.slice(4) : raw;
    const named = SESSION_ICON_BY_TOOL[bare] || SESSION_ICON_BY_TOOL[raw];
    if (named) return named;
    const phrase = `${call.action || ""} ${call.name || ""}`.trim();
    if (!phrase) return null;
    for (const [pattern, kind] of SESSION_ICON_PHRASES) {
        if (pattern.test(phrase)) return kind;
    }
    return null;
}

/** One-line label for the live tool strip: `web_search (北京天气)`. */
export function formatAssistantToolFlip(call: Pick<AssistantToolCall, "name" | "action" | "detail">): { name: string; arg: string; text: string } {
    const name = (call.name || call.action || "tool").trim() || "tool";
    const arg = compactToolFlipArg(call.detail || "");
    if (arg && arg.toLowerCase() === name.toLowerCase()) return { name, arg: "", text: name };
    return { name, arg, text: arg ? `${name} (${arg})` : name };
}

function compactToolFlipArg(detail: string): string {
    let line = detail.replace(/\s+/g, " ").trim();
    if (!line) return "";
    // Tool details are already a short operand. Only a small JSON blob is worth parsing.
    if (line.length <= 512 && ((line.startsWith("{") && line.endsWith("}")) || (line.startsWith("[") && line.endsWith("]")))) {
        try {
            line = pickToolFlipArg(JSON.parse(line)).replace(/\s+/g, " ").trim();
        } catch {
            // A half-written argument stream stays as the compact line.
        }
    }
    const chars = Array.from(line);
    if (chars.length <= TOOL_FLIP_ARG_LIMIT) return line;
    return `${chars.slice(0, TOOL_FLIP_ARG_LIMIT - 1).join("").trimEnd()}…`;
}

function pickToolFlipArg(value: unknown): string {
    if (typeof value === "string") return value.trim();
    if (Array.isArray(value)) {
        for (const item of value) {
            const picked = pickToolFlipArg(item);
            if (picked) return picked;
        }
        return "";
    }
    if (!value || typeof value !== "object") return "";
    const record = value as Record<string, unknown>;
    for (const key of TOOL_FLIP_ARG_KEYS) {
        const picked = pickToolFlipArg(record[key]);
        if (picked) return picked;
    }
    for (const item of Object.values(record)) {
        const picked = pickToolFlipArg(item);
        if (picked) return picked;
    }
    return "";
}

export function parseAssistantToolStatus(text: string): Omit<AssistantToolCall, "id"> | null {
    const trimmed = text.trim();
    if (!trimmed) return null;
    const lines = trimmed.split(/\r?\n/);
    const headerMatch = lines[0].trim().match(TOOL_STATUS_LINE);
    if (!headerMatch) return null;
    let header = headerMatch[1].trim();
    let name = "";
    const paren = header.match(TOOL_NAME_IN_PARENS);
    if (paren) {
        header = paren[1].trim();
        name = paren[2].trim();
    }
    const action = header;
    if (!name) name = action;
    const detail = lines.slice(1).join("\n").trim();
    if (!name && !detail) return null;
    return { name, action, detail };
}

/**
 * Identity of one tool call. The process trail lists a tool as a styled row
 * and the transcript keeps it as a call record; this key is what tells the
 * two apart, so a row is never painted twice.
 */
export function assistantToolCallKey(call: { name?: string; action?: string; detail?: string }): string {
    return [
        (call.name || "").trim(),
        (call.action || "").trim(),
        (call.detail || "").trim(),
    ].join("\u0000");
}

export function isTranscriptToolCallText(text: string): boolean {
    const parsed = parseAssistantToolStatus(text);
    return !!parsed && !isProgressOnlyToolAction(parsed.action);
}

export function transcriptAlreadyShowsToolCall(
    messages: Array<{ role?: string; toolCalls?: AssistantToolCall[] }>,
    progressText: string,
): boolean {
    const parsed = parseAssistantToolStatus(progressText);
    if (!parsed || isProgressOnlyToolAction(parsed.action)) return false;
    // Only the reply that is still being written can own the live tray line.
    // An older identical call must not hide a new one.
    for (let i = messages.length - 1; i >= 0; i--) {
        const message = messages[i];
        if (message.role !== "assistant") continue;
        return !!message.toolCalls?.some((call) =>
            call.name === parsed.name && call.action === parsed.action && call.detail === parsed.detail);
    }
    return false;
}

export interface AssistantToolCallSegment {
    kind: "text" | "tool";
    text?: string;
    call?: AssistantToolCall;
}

/** Split display text around embedded tool markers. Unknown markers are dropped. */
export function splitAssistantToolCallContent(content: string, calls: AssistantToolCall[] | undefined): AssistantToolCallSegment[] {
    const byId = new Map((calls || []).map((call) => [call.id, call]));
    const seen = new Set<string>();
    const segments: AssistantToolCallSegment[] = [];
    const source = content || "";
    const marker = toolMarkerPattern();
    let cursor = 0;
    let match: RegExpExecArray | null;
    while ((match = marker.exec(source))) {
        const chunk = source.slice(cursor, match.index);
        if (chunk.trim()) segments.push({ kind: "text", text: chunk.trim() });
        const call = byId.get(match[1]);
        if (call) {
            seen.add(call.id);
            segments.push({ kind: "tool", call });
        }
        cursor = match.index + match[0].length;
    }
    const tail = source.slice(cursor);
    if (tail.trim()) segments.push({ kind: "text", text: tail.trim() });
    for (const call of calls || []) {
        if (!seen.has(call.id)) segments.push({ kind: "tool", call });
    }
    // A body that is only anchors has nothing left to show. Putting the raw
    // source back would paint <!--maclaw-tool:…--> under the live tool strip.
    return segments;
}
