/** Headings the coding agent must not show in the user-visible answer. */
const CODING_AGENT_AUDIT_HEADINGS = [
    "## \u8d28\u91cf\u5ba1\u8ba1",
    "## \u9a8c\u8bc1\u72b6\u6001",
    "## \u63a2\u7d22\u72b6\u6001",
    "## Diff \u81ea\u68c0",
    "## \u6587\u4ef6\u53d8\u66f4",
    "## \u5b89\u5168\u8fb9\u754c",
    "## \u547d\u4ee4\u9a8c\u8bc1",
    "## \u52a8\u6001\u5de5\u5177",
    "## \u6b65\u9aa4\u6e05\u5355",
    "## \u8fdc\u7a0b Diff \u81ea\u68c0",
    "## \u786e\u8ba4\u72b6\u6001",
    "## \u547d\u4ee4\u72b6\u6001",
    "## \u65e0\u6539\u52a8\u8bc1\u636e",
    "## \u9a8c\u8bc1\u7ed3\u679c",
    "## \u6d89\u53ca\u6587\u4ef6",
    "## \u9a8c\u8bc1\u547d\u4ee4",
    "**\u9a8c\u8bc1\u7ed3\u679c**",
    "**\u6d89\u53ca\u6587\u4ef6**",
    "## Execution report",
    "## \u6267\u884c\u62a5\u544a",
    "## \u57f7\u884c\u5831\u544a",
    "## Coding Task Execution Report",
    "## Coding Execution Report",
    "## Execution Stats",
    "### Failed Tasks",
    "### \u8ba1\u5212\u6267\u884c\u7ed3\u679c",
    "## \u6309\u5df2\u6279\u51c6\u8ba1\u5212\u6267\u884c",
    "\u6267\u884c\u6b65\u9aa4\uff1a",
    "## Involved files",
    "## Files involved",
];

const GENERIC_AUDIT_HEADINGS = ["## Summary", "## \u6458\u8981", "## Verification"];

const PLAN_STEP_HEADING = /(?:^|\n)### T\d+/;

const BOARD_PROGRESS =
    /\u5168\u529f\u80fd\u7f16\u7a0b|\u5168\u529f\u80fd\u8fdc\u7a0b|\u4ed3\u5e93\u5206\u6790\uff1a\u6b63\u5728|\u6267\u884c\u5df2\u6279\u51c6\u8ba1\u5212|\u6267\u884c\u6b65\u9aa4[\uff1a:]|\u8ba1\u5212\u6267\u884c\u7ed3\u679c|\u8fdc\u7a0b\u9879\u76ee\u76ee\u5f55|SSH \u4f1a\u8bdd[\uff1a:]|\u6b65\u7ea7\u9a8c\u8bc1|\u6309\u5df2\u6279\u51c6\u8ba1\u5212|Local coding execution|Remote task \d|Workflow (?:local|remote) execution|Stats:\s*passed|\u7edf\u8ba1\uff1a\u901a\u8fc7|^[\u2460\u2461\u2462\u2463\u2464\u2705\u26a0\u23f9]|^(?:T\d+\/\d+:|[\u2611\u2610\u2717\u2013] T\d+)/;

export function isCodingAgentPlanApprovalText(text: string): boolean {
    const next = text || "";
    return next.includes("## \u9700\u8981\u786e\u8ba4\u6267\u884c\u8ba1\u5212") || next.includes("## \u9700\u6c42\u7406\u89e3") || next.includes("/plan approve");
}

/**
 * Drop leftover coding-agent audit / plan-board sections from streamed or
 * stored assistant text. Generic "## Summary" is only cut when another
 * coding-audit heading is already present. Plan-approval cards keep their
 * ### T steps.
 */
export function stripCodingAgentAuditSections(text: string): string {
    let next = (text || "").trimEnd();
    if (!next) return text || "";
    if (isCodingAgentPlanApprovalText(next)) return next;
    const hasSpecific = CODING_AGENT_AUDIT_HEADINGS.some((heading) => next.includes(heading));
    const headings = hasSpecific ? [...CODING_AGENT_AUDIT_HEADINGS, ...GENERIC_AUDIT_HEADINGS] : CODING_AGENT_AUDIT_HEADINGS;
    for (const heading of headings) {
        const idx = next.indexOf(heading);
        if (idx >= 0) {
            next = next.slice(0, idx).trimEnd();
        }
    }
    const step = next.search(PLAN_STEP_HEADING);
    if (step >= 0) {
        next = next.slice(0, step).trimEnd();
    }
    return next;
}

// Anchored: each alternative is a whole milestone line. Keep every superseded
// wording (old builds persist transcripts; history must still classify) and add
// the current corelib/i18n en sentences when they change — they read "A — B",
// which the comma-split fallback below cannot break apart.
const CODING_WORKBENCH_STATUS_MILESTONE =
    /^(?:Task received(?: \u2014 preparing the execution path)?|Preparing the execution(?: path)?|Execution environment is ready|Synchronizing conversation context|Syncing conversation context|Analyzing the task(?: and starting work)?|Building the request|Session checked \u2014 preparing context|Session ready \u2014 choosing how to run|Context ready \u2014 starting the task|Matched a direct action \u2014 working on it|Taking the (?:fast|full) path \u2014 building the request|Preparing the model request|Model request sent \u2014 waiting for the response|Step complete|Received, (?:now )?processing|\u6536\u5230\uff0c\u6b63\u5728\u5904\u7406|\u5df2\u63a5\u6536\u4efb\u52a1|\u6b63\u5728\u51c6\u5907\u6267\u884c\u8def\u5f84|\u6267\u884c\u73af\u5883\u5df2\u5c31\u7eea|\u6b63\u5728\u540c\u6b65\u4f1a\u8bdd\u4e0a\u4e0b\u6587|\u6b63\u5728\u5206\u6790\u4efb\u52a1(?:\u5e76\u5f00\u59cb\u5904\u7406)?|\u4f1a\u8bdd\u9884\u68c0\u5b8c\u6210|\u4f1a\u8bdd\u5df2\u5c31\u7eea|\u4e0a\u4e0b\u6587\u5df2\u51c6\u5907|\u6b63\u5728\u6574\u7406\u4e0a\u4e0b\u6587|\u6a21\u578b\u8bf7\u6c42\u5df2\u53d1\u9001|\u5df2\u5339\u914d\u76f4\u63a5\u6267\u884c|\u5df2\u9009\u62e9\u5feb\u901f\u6267\u884c|\u5df2\u9009\u62e9\u5b8c\u6574\u6267\u884c|\u6b63\u5728\u542f\u52a8\u4efb\u52a1)$/i;

export function isCodingWorkbenchStatusLine(line: string): boolean {
    const trimmed = (line || "").trim();
    if (!trimmed) return false;
    let body = trimmed;
    if (body.startsWith("\u2022 ")) body = body.slice(2).trim();
    else if (/^\[Status\]/i.test(body)) body = body.replace(/^\[Status\]\s*/i, "").trim();
    if (CODING_WORKBENCH_STATUS_MILESTONE.test(body)) return true;
    // Host sometimes joins two milestones on one line ("已接收任务，正在准备执行路径").
    const parts = body.split(/[，,、]/).map((part) => part.trim()).filter(Boolean);
    return parts.length >= 2 && parts.every((part) => CODING_WORKBENCH_STATUS_MILESTONE.test(part));
}

/** True when reasoning still contains chat [Status] milestones. */
export function reasoningHasCodingStatusMilestone(reasoning: string): boolean {
    return (reasoning || "").split(/\r?\n/).some((line) => isCodingWorkbenchStatusLine(line));
}

let statusStripMemoIn: string | undefined;
let statusStripMemoOut = "";

/**
 * Drop chat [Status] bullets so the coding trail is not a thinking pane.
 * The same thought is stripped again on every answer flush; an unchanged
 * string returns the previous result without splitting it.
 */
export function stripCodingWorkbenchStatusReasoning(reasoning: string): string {
    const source = reasoning || "";
    if (source === statusStripMemoIn) return statusStripMemoOut;
    const out = stripStatusLines(source);
    statusStripMemoIn = source;
    statusStripMemoOut = out;
    return out;
}

function stripStatusLines(source: string): string {
    if (!source) return source;
    if (!source.includes("\n") && !source.includes("\r")) {
        return isCodingWorkbenchStatusLine(source) ? "" : source;
    }
    const lines = source.split(/\r?\n/);
    for (let i = 0; i < lines.length; i += 1) {
        if (!isCodingWorkbenchStatusLine(lines[i])) continue;
        return lines.filter((line) => !isCodingWorkbenchStatusLine(line)).join("\n").replace(/^\n+|\n+$/g, "");
    }
    if (!source.includes("\r")) return trimEdgeNewlines(source);
    return lines.join("\n").replace(/^\n+|\n+$/g, "");
}

function trimEdgeNewlines(source: string): string {
    let start = 0;
    let end = source.length;
    while (start < end && source[start] === "\n") start += 1;
    while (end > start && source[end - 1] === "\n") end -= 1;
    if (start === 0 && end === source.length) return source;
    return source.slice(start, end);
}

/**
 * Drop only a leading run of host status lines from a chat body. Mid-body
 * quotes stay. A body whose first line is already prose is returned as-is,
 * so an answer flush does not split the whole reply into lines.
 */
export function stripLeadingCodingWorkbenchStatus(text: string): string {
    const source = text || "";
    if (!source) return source;
    let start = 0;
    while (start <= source.length) {
        const nl = source.indexOf("\n", start);
        const lineEnd = nl < 0 ? source.length : (nl > start && source[nl - 1] === "\r" ? nl - 1 : nl);
        const line = source.slice(start, lineEnd);
        if (line.trim() && !isCodingWorkbenchStatusLine(line)) break;
        if (nl < 0) return "";
        start = nl + 1;
    }
    let end = source.length;
    while (end > start && source[end - 1] === "\n") {
        end -= 1;
        if (end > start && source[end - 1] === "\r") end -= 1;
    }
    if (start === 0 && end === source.length && !source.includes("\r")) return source;
    const body = source.slice(start, end);
    return body.includes("\r\n") ? body.replace(/\r\n/g, "\n") : body;
}

/** Workbench / workflow board banners that are not Coding Agent Event lines. */
export function isCodingAgentBoardProgressContent(content: string): boolean {
    const trimmed = (content || "").trim();
    if (!trimmed) return false;
    if (trimmed.startsWith("Coding Agent Event:") || /^Coding Agent:\s*[a-z]+(?:\s+T\d+)?(?:\s+-|\s*$)/i.test(trimmed)) {
        return false;
    }
    return BOARD_PROGRESS.test(trimmed);
}

const AUDIT_HOLD = Math.max(
    ...CODING_AGENT_AUDIT_HEADINGS.map((heading) => heading.length),
    ...GENERIC_AUDIT_HEADINGS.map((heading) => heading.length),
    "## 需要确认执行计划".length,
    "## 需求理解".length,
    "/plan approve".length,
    "\n### T".length,
);

export type CodingAuditCursor = {
    input: string;
    output: string;
    trailingWs: string;
    held: string;
    cut: boolean;
};

export function createCodingAuditCursor(): CodingAuditCursor {
    return { input: "", output: "", trailingWs: "", held: "", cut: false };
}

/** Same cuts as stripCodingAgentAuditSections. A finished heading freezes the prefix; later approval text opens it again. */
export function appendCodingAuditStrip(cursor: CodingAuditCursor, text: string): string {
    const input = text || "";
    if (input === cursor.input) return cursor.output;
    if (cursor.input && !input.startsWith(cursor.input)) return resetCodingAudit(cursor, input);
    if (cursor.cut) {
        const delta = input.slice(cursor.input.length);
        const window = cursor.held + delta;
        cursor.input = input;
        cursor.held = input.slice(Math.max(0, input.length - AUDIT_HOLD));
        if (isCodingAgentPlanApprovalText(window)) return resetCodingAudit(cursor, input);
        return cursor.output;
    }
    const delta = input.slice(cursor.input.length);
    const window = cursor.held + delta;
    if (auditWindowCuts(window)) return resetCodingAudit(cursor, input);
    const core = delta.trimEnd();
    if (!core) {
        cursor.trailingWs += delta;
        cursor.input = input;
        cursor.held = input.slice(Math.max(0, input.length - AUDIT_HOLD));
        return cursor.output;
    }
    const wsLen = delta.length - core.length;
    cursor.output += cursor.trailingWs + (wsLen > 0 ? delta.slice(0, delta.length - wsLen) : delta);
    cursor.trailingWs = wsLen > 0 ? delta.slice(delta.length - wsLen) : "";
    cursor.input = input;
    cursor.held = input.slice(Math.max(0, input.length - AUDIT_HOLD));
    return cursor.output;
}

function auditWindowCuts(window: string): boolean {
    const trimmed = window.trimEnd();
    if (!trimmed || isCodingAgentPlanApprovalText(trimmed)) return false;
    return stripCodingAgentAuditSections(window) !== trimmed;
}

function resetCodingAudit(cursor: CodingAuditCursor, input: string): string {
    const output = stripCodingAgentAuditSections(input);
    cursor.input = input;
    cursor.output = output;
    cursor.cut = output !== input.trimEnd();
    const end = input.length - (input.length - input.trimEnd().length);
    cursor.trailingWs = input.slice(end);
    cursor.held = input.slice(Math.max(0, input.length - AUDIT_HOLD));
    return output;
}
