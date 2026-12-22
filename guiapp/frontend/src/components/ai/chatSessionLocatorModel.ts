import { isHostGoalChecklistText } from "./aiAssistantPanelSessionUtils";
import { DOCUMENT_FILE_EXTENSIONS, userTurnDisplayView, type UserTurnDisplayAttachment } from "./userTurnDisplay";
import { archiveMessageView } from "./assistantArchiveBody";
import { codingAgentTurnFileChanges } from "./CodingAgentProgressStatus";
import { intlLocale } from "../../i18n/langSelect";
import type { ChatMessage } from "./useAIAssistant";

/** One user command the chat rail can jump to. */
export interface ChatSessionLocatorTurn {
    id: string;
    /** Single line. The rail clips whatever still overflows. */
    label: string;
    /** User row send time (ms, seconds in restored history). Feeds the hover card's clock line. */
    timestamp?: number;
}

/** Hover-card material for one turn, computed on demand, never on the render path. */
export interface ChatSessionLocatorTurnDetails {
    /** Settled reply of the turn, whitespace-collapsed, head-clamped. */
    excerpt: string;
    /** The document this turn produced (first saved document path wins). */
    doc?: { path: string; name: string };
    /** Distinct files the turn's coding tools touched. */
    editedFiles?: number;
}

export interface ChatSessionLocatorMessage {
    id?: string;
    role?: string;
    content?: string;
    hostInitiated?: boolean;
    /** The words are the host's (a card action label, a machine payload). */
    hostAuthored?: boolean;
    kind?: string;
    timestamp?: number;
    attachments?: ReadonlyArray<{ fileName?: string; filePath?: string; extension?: string; isImage?: boolean }>;
}

const LOCATOR_SCROLL_GAP_PX = 12;

/** Collapse a user command onto one line. The rail ellipsizes whatever still overflows. */
export function chatSessionLocatorLabel(text: string): string {
    return text.replace(/\s+/g, " ").trim();
}

export function locatorCssEscape(value: string): string {
    if (typeof CSS !== "undefined" && typeof CSS.escape === "function") return CSS.escape(value);
    return value.replace(/[^a-zA-Z0-9_-]/g, (char) => `\\${char}`);
}

/** Scroll offset that puts the user row `gap` pixels under the transcript top. */
export function userTurnScrollTop(nodeTop: number, containerTop: number, containerScrollTop: number, gap = LOCATOR_SCROLL_GAP_PX): number {
    return Math.max(0, nodeTop - containerTop + containerScrollTop - gap);
}

/**
 * Width of the topic line. A wide column keeps the cap (240px chip, 320px
 * hover card). A narrow column stops the line at the transcript edge so it
 * does not cover the preview beside the chat. A hidden column (width 0)
 * keeps the cap until the rail is measured.
 */
export function locatorChipMaxWidth(columnWidth: number, navOffset: number, chipLeft: number, cap = 240): number {
    if (columnWidth <= 0) return cap;
    const room = columnWidth - navOffset - chipLeft - 12;
    return Math.max(32, Math.min(cap, Math.floor(room)));
}

/**
 * The open list scrolls itself. A wheel past either end, and any wheel on the
 * closed ticks, belongs to the transcript underneath.
 */
export function locatorWheelTargetsTranscript(open: boolean, scrollHeight: number, clientHeight: number, scrollTop: number, deltaY: number): boolean {
    if (!deltaY) return false;
    const canScroll = open && scrollHeight > clientHeight + 1;
    if (!canScroll) return true;
    if (deltaY < 0 && scrollTop > 0) return false;
    if (deltaY > 0 && scrollHeight - scrollTop - clientHeight > 1) return false;
    return true;
}

function attachmentFileName(attachment: { fileName?: string; filePath?: string }): string {
    const named = String(attachment.fileName || "").trim();
    if (named) return named;
    const path = String(attachment.filePath || "").trim();
    const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
    return cut >= 0 ? path.slice(cut + 1) : path;
}

function locatorUserId(message: ChatSessionLocatorMessage): string {
    return String(message?.id || "").trim();
}

/** Fields that change the rail line. Assistant body text is not one of them. */
function sameLocatorUser(prev: ChatSessionLocatorMessage, next: ChatSessionLocatorMessage): boolean {
    if (prev === next) return true;
    if (locatorUserId(prev) !== locatorUserId(next)) return false;
    if (!!prev.hostInitiated !== !!next.hostInitiated) return false;
    if (!!prev.hostAuthored !== !!next.hostAuthored) return false;
    if ((prev.kind || "") !== (next.kind || "")) return false;
    if ((prev.content || "") !== (next.content || "")) return false;
    const left = prev.attachments || [];
    const right = next.attachments || [];
    if (left.length !== right.length) return false;
    for (let index = 0; index < left.length; index += 1) {
        if ((left[index]?.fileName || "") !== (right[index]?.fileName || "")) return false;
        if ((left[index]?.filePath || "") !== (right[index]?.filePath || "")) return false;
    }
    return true;
}

function takeLocatorUsers<T extends ChatSessionLocatorMessage>(groups: readonly (readonly T[])[]): T[] {
    const seen = new Set<string>();
    const out: T[] = [];
    for (const group of groups) {
        for (const message of group) {
            const id = locatorUserId(message);
            if (!id || message?.role !== "user" || seen.has(id)) continue;
            seen.add(id);
            out.push(message);
        }
    }
    return out;
}

/**
 * User rows for the session locator, oldest first, first id wins.
 * A streaming reply rebuilds the transcript arrays without changing these
 * rows. Returning the previous array keeps the rail from re-labeling that flush.
 */
export function retainLocatorUserMessages<T extends ChatSessionLocatorMessage>(
    cached: readonly T[],
    groups: readonly (readonly T[])[],
): readonly T[] {
    const seen = new Set<string>();
    let index = 0;
    for (const group of groups) {
        for (const message of group) {
            const id = locatorUserId(message);
            if (!id || message?.role !== "user" || seen.has(id)) continue;
            seen.add(id);
            const prev = cached[index];
            if (!prev || !sameLocatorUser(prev, message)) return takeLocatorUsers(groups);
            index += 1;
        }
    }
    if (index !== cached.length) return takeLocatorUsers(groups);
    return cached;
}

function locatorAttachments(message: ChatSessionLocatorMessage): UserTurnDisplayAttachment[] | undefined {
    const out: UserTurnDisplayAttachment[] = [];
    for (const attachment of message.attachments || []) {
        const filePath = String(attachment?.filePath || "").trim();
        if (!filePath) continue;
        out.push({
            filePath,
            fileName: String(attachment?.fileName || "").trim(),
            extension: String(attachment?.extension || ""),
            isImage: !!attachment?.isImage,
        });
    }
    return out.length > 0 ? out : undefined;
}

/**
 * User commands in conversation order.
 * Host continuations and the goal checklist are engine rows, not something the person typed.
 * An attachment-only send uses the file name so the turn still has a line to click.
 */
export function chatSessionLocatorTurns(messages: readonly ChatSessionLocatorMessage[]): ChatSessionLocatorTurn[] {
    const turns: ChatSessionLocatorTurn[] = [];
    const seen = new Set<string>();
    for (const message of messages) {
        const id = String(message?.id || "").trim();
        if (!id || seen.has(id) || message?.role !== "user" || message.hostInitiated || message.hostAuthored) continue;
        if (message.kind === "goalChecklist" || isHostGoalChecklistText(message.content || "")) continue;
        const view = userTurnDisplayView(message.content || "", locatorAttachments(message));
        const typed = chatSessionLocatorLabel(view.text);
        const files = view.attachments.map(attachmentFileName).filter(Boolean);
        const label = typed || files.join("、");
        if (!label) continue;
        seen.add(id);
        turns.push({ id, label, timestamp: typeof message.timestamp === "number" && message.timestamp > 0 ? message.timestamp : undefined });
    }
    return turns;
}

const LOCATOR_EXCERPT_MAX = 160;
const LOCATOR_DOC_NAME_MAX = 28;

function clampLocatorExcerpt(text: string): string {
    const flat = text.replace(/\s+/g, " ").trim();
    const runes = [...flat];
    if (runes.length <= LOCATOR_EXCERPT_MAX) return flat;
    return `${runes.slice(0, LOCATOR_EXCERPT_MAX).join("")}…`;
}

/** One inline-markdown run of the hover-card excerpt. */
export type LocatorInlineSegment =
    | { kind: "text"; text: string }
    | { kind: "code"; text: string }
    | { kind: "link"; text: string; url: string }
    | { kind: "emphasis"; variant: "bold" | "italic"; children: LocatorInlineSegment[] };

// Same inline shapes the transcript body renders, nothing block-level: code
// spans first so `**` inside code stays literal, then bold, then italic, then
// links. The excerpt is whitespace-collapsed, so there are no fences here.
const LOCATOR_INLINE_RE = /(`[^`]+`)|(\*\*[^*]+\*\*)|(\*[^\s*][^*]*?\*)|(\[[^\]]*\]\([^)]*\))/g;

/**
 * Splits a collapsed excerpt into inline-markdown segments for the hover
 * card. The card is a preview, not a renderer: links keep only their visible
 * label (the jump shows the live link), and emphasis recurses into its
 * children (bold-wrapped code stays a code chip) up to a small depth so a
 * pathological marker run cannot nest unbounded. Unclosed and spaced
 * delimiters — a lone `*`, "3 * 4", "开头** 没有闭合" — stay literal; an
 * ambiguous run like "2**3*4**5" reads "*3*" as italic, the same reading
 * the transcript's line renderer gives it.
 */
export function locatorInlineSegments(text: string, depth = 0): LocatorInlineSegment[] {
    if (!text) return [];
    const out: LocatorInlineSegment[] = [];
    const pushText = (chunk: string) => {
        if (!chunk) return;
        const prev = out[out.length - 1];
        if (prev?.kind === "text") prev.text += chunk;
        else out.push({ kind: "text", text: chunk });
    };
    const re = LOCATOR_INLINE_RE;
    // pos is tracked by hand and re-anchored before every exec: the emphasis
    // recursion re-enters this function against the SAME module-level regex,
    // and a shared /g/ regex's lastIndex is clobbered by that inner scan.
    // Advancing pos from match.index + raw.length (never from re.lastIndex)
    // keeps the outer loop correct, and every alternative consumes 3+ chars
    // so pos always moves forward.
    let pos = 0;
    while (pos < text.length) {
        re.lastIndex = pos;
        const match = re.exec(text);
        if (!match) {
            pushText(text.slice(pos));
            break;
        }
        if (match.index > pos) pushText(text.slice(pos, match.index));
        const raw = match[0];
        if (match[1]) {
            out.push({ kind: "code", text: raw.slice(1, -1) });
        } else if (match[2] || match[3]) {
            const bold = Boolean(match[2]);
            const inner = bold ? raw.slice(2, -2) : raw.slice(1, -1);
            const children = depth >= 2
                ? [{ kind: "text", text: inner } as LocatorInlineSegment]
                : locatorInlineSegments(inner, depth + 1);
            out.push({ kind: "emphasis", variant: bold ? "bold" : "italic", children });
        } else {
            const cut = raw.indexOf("](");
            const label = cut > 0 ? raw.slice(1, cut) : raw.slice(1, -1);
            const url = cut > 0 ? raw.slice(cut + 2, -1).split(/\s+/)[0] || "" : "";
            out.push({ kind: "link", text: label, url });
        }
        pos = match.index + raw.length;
    }
    return out;
}

/** Saved paths of one reply, deduped case-insensitively in row order. */
function pushAssistantSavedPaths(message: ChatMessage, out: string[], seen: Set<string>): void {
    const push = (path: string | undefined) => {
        const trimmed = path?.trim();
        if (!trimmed) return;
        const key = trimmed.toLowerCase();
        if (seen.has(key)) return;
        seen.add(key);
        out.push(trimmed);
    };
    push(message.localFilePath);
    for (const path of message.localFilePaths || []) push(path);
}

function locatorSavedFileName(path: string): string {
    const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
    const name = cut >= 0 ? path.slice(cut + 1) : path;
    const runes = [...name];
    if (runes.length <= LOCATOR_DOC_NAME_MAX) return name;
    return `${runes.slice(0, LOCATOR_DOC_NAME_MAX).join("")}…`;
}

function locatorSavedDocument(paths: string[]): { path: string; name: string } | undefined {
    if (paths.length === 0) return undefined;
    const lowered = paths.map((path) => path.toLowerCase());
    const index = lowered.findIndex((path) => {
        const dot = path.lastIndexOf(".");
        return dot >= 0 && DOCUMENT_FILE_EXTENSIONS.has(path.slice(dot));
    });
    const picked = paths[index >= 0 ? index : 0];
    return { path: picked, name: locatorSavedFileName(picked) };
}

/**
 * Hover-card material for one turn. The segment is the assistant rows after
 * the user row; ANY later user row (host rows included) cuts it, so engine
 * rows never fold their output into a typed command's card. The excerpt is
 * the LAST assistant row with a settled body — coding turns land their
 * summary there. Archived rows not loaded yet leave the details undefined;
 * the rail warms the archive on hover and the next hover picks them up.
 */
export function chatSessionLocatorTurnDetails(turnId: string, source: readonly ChatMessage[]): ChatSessionLocatorTurnDetails | undefined {
    const wanted = turnId.trim();
    if (!wanted) return undefined;
    const index = source.findIndex((message) => message?.role === "user" && String(message?.id || "").trim() === wanted);
    if (index < 0) return undefined;
    const savedPaths: string[] = [];
    const seenPaths = new Set<string>();
    const timelineContents: Array<{ content?: string }> = [];
    let excerpt = "";
    for (let cursor = index + 1; cursor < source.length; cursor += 1) {
        const message = source[cursor];
        if (!message || message.role === "user") break;
        if (message.role !== "assistant") continue;
        pushAssistantSavedPaths(message, savedPaths, seenPaths);
        for (const item of message.codingTimeline || []) {
            if (item?.kind === "progress" && item?.content) timelineContents.push({ content: item.content });
        }
        const body = archiveMessageView(message).body;
        if (body) excerpt = clampLocatorExcerpt(body);
    }
    const details: ChatSessionLocatorTurnDetails = { excerpt };
    const doc = locatorSavedDocument(savedPaths);
    if (doc) details.doc = doc;
    if (timelineContents.length > 0) {
        const editedFiles = codingAgentTurnFileChanges(timelineContents).files.length;
        if (editedFiles > 0) details.editedFiles = editedFiles;
    }
    return details;
}

const LOCATOR_TIME_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

/** Clock line of the hover card. Today keeps HH:mm; older days add the date. */
export function locatorTurnTimeText(timestamp: number | undefined, lang: string): string {
    if (typeof timestamp !== "number" || !(timestamp > 0)) return "";
    const ms = timestamp < 1e12 ? timestamp * 1000 : timestamp;
    const date = new Date(ms);
    if (Number.isNaN(date.getTime())) return "";
    const locale = intlLocale(lang);
    const now = new Date();
    const sameDay = date.getFullYear() === now.getFullYear()
        && date.getMonth() === now.getMonth()
        && date.getDate() === now.getDate();
    const key = `${locale}:${sameDay ? "t" : "dt"}`;
    let formatter = LOCATOR_TIME_FORMATTERS.get(key);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, sameDay
            ? { hour: "2-digit", minute: "2-digit", hour12: false }
            : { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
        LOCATOR_TIME_FORMATTERS.set(key, formatter);
    }
    return formatter.format(date);
}
