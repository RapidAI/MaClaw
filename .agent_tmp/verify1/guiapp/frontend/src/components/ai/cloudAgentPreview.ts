import {
    codingAgentTurnFileChanges,
    parseCodingAgentEventProgress,
    type CodingAgentFileChange,
} from "./CodingAgentProgressStatus";
import type { CodeFile } from "./useCodePreviewState";

/** One workspace path a cloud coding turn created or modified. */
export type CloudAgentPreviewChange = {
    path: string;
    created: boolean;
    deleted?: boolean;
    added?: number;
    removed?: number;
    /** Byte stamp for a write with no line counts. Empty on text writes. */
    revision?: string;
};

/** One cloud page shot. The id fetches the PNG. The page names the tab. */
export type CloudAgentPreviewShot = {
    id: string;
    page: string;
};

export function cloudAgentPreviewPathKey(path: string): string {
    let next = (path || "").trim().replace(/\\/g, "/").replace(/\/+$/, "");
    while (next.startsWith("./")) next = next.slice(2);
    return next;
}

/** Coding instances open the preview on a write. Session instances stay manual. */
export function cloudAgentWritesOpenPreview(kind?: string): boolean {
    return (kind || "").trim() === "coding";
}

function changeFromRow(row: CodingAgentFileChange): CloudAgentPreviewChange | null {
    const path = cloudAgentPreviewPathKey(row.path);
    if (!path) return null;
    return {
        path,
        created: row.created === true,
        deleted: row.deleted === true,
        added: row.added,
        removed: row.removed,
    };
}

/**
 * Paths a single progress line reports. Reads and failed writes are
 * empty. A deleted row stays so the snapshot fold can drop that path.
 */
export function cloudAgentPreviewChangesFromText(text: string): CloudAgentPreviewChange[] {
    const parsed = parseCodingAgentEventProgress(text || "");
    if (!parsed) return [];
    const event = (parsed.event || "").trim();
    if (event === "tool_finished") {
        if ((parsed.detail || "").trim() !== "write_file") return [];
        if ((parsed.outcome || "").trim().toLowerCase() === "failed") return [];
        const path = cloudAgentPreviewPathKey((parsed.files || [])[0] || "");
        if (!path) return [];
        const row = parsed.fileChanges?.find((item) => cloudAgentPreviewPathKey(item.path) === path);
        return [{
            path,
            created: parsed.created === true || row?.created === true,
            added: parsed.added ?? row?.added,
            removed: parsed.removed ?? row?.removed,
            revision: parsed.revision,
        }];
    }
    if (event !== "diff_summary") return [];
    const rows = parsed.fileChanges?.length
        ? parsed.fileChanges
        : (parsed.files || []).map((path) => ({ path, added: 0, removed: 0 }));
    const changes: CloudAgentPreviewChange[] = [];
    for (const row of rows) {
        const change = changeFromRow(row);
        if (change) changes.push(change);
    }
    return changes;
}

type CloudAgentPreviewPart = { kind?: string; text?: string };

/**
 * Latest live change per path, plus paths whose latest event deleted them.
 * A later write puts the path back in the live list. First-seen order is kept.
 * created stays true across writes until a delete drops the path.
 */
function cloudAgentPreviewShotFromText(text: string): CloudAgentPreviewShot | null {
    const parsed = parseCodingAgentEventProgress(text || "");
    if (!parsed?.visualPreview) return null;
    if ((parsed.event || "").trim() !== "tool_finished") return null;
    if ((parsed.detail || "").trim() !== "write_file") return null;
    if ((parsed.outcome || "").trim().toLowerCase() === "failed") return null;
    const page = cloudAgentPreviewPathKey(parsed.visualPreview.page);
    if (!page || page.toLowerCase().endsWith(".preview.png")) return null;
    return { id: parsed.visualPreview.id, page };
}

/** One saved picture address. Invalid ids and pages are dropped. Later rows of the same page win. */
export function cloudAgentPreviewNormalizeShots(raw: unknown): CloudAgentPreviewShot[] {
    if (!Array.isArray(raw)) return [];
    const out: CloudAgentPreviewShot[] = [];
    for (const item of raw) {
        if (!item || typeof item !== "object") continue;
        const row = item as { id?: unknown; page?: unknown };
        const shot = cloudAgentPreviewShotFromText(cloudAgentPreviewShotLine({
            id: String(row.id ?? ""),
            page: String(row.page ?? ""),
        }));
        if (!shot) continue;
        const at = out.findIndex((existing) => existing.page === shot.page);
        if (at >= 0) out[at] = shot;
        else out.push(shot);
    }
    return out;
}

/**
 * The newest progress row of this page keeps the picture a caught-up watch
 * named. Null means this row is a different page. The same text means the
 * id is already that picture. Other fields on the row stay.
 */
export function cloudAgentPreviewRetargetShotText(text: string, page: string, id: string): string | null {
    const shot = cloudAgentPreviewShotFromText(text || "");
    const want = cloudAgentPreviewPathKey(page);
    if (!shot || shot.page !== want) return null;
    if (!id || shot.id === id) return text;
    const prefix = "Coding Agent Event:";
    const trimmed = text.trim();
    const at = trimmed.indexOf(prefix);
    if (at < 0) return text;
    let raw: Record<string, unknown>;
    try {
        raw = JSON.parse(trimmed.slice(at + prefix.length).trim()) as Record<string, unknown>;
    } catch {
        return text;
    }
    const visual = raw.visual_preview;
    if (!visual || typeof visual !== "object") return text;
    raw.visual_preview = { ...(visual as Record<string, unknown>), id };
    return `${text.slice(0, text.indexOf(prefix))}${prefix} ${JSON.stringify(raw)}`;
}

/** page + id pairs this history tail already parsed. */
function cloudAgentPreviewHistoryShotKeys(
    events: Array<{ text?: string } | null | undefined> | null | undefined,
): Set<string> {
    const keys = new Set<string>();
    for (const event of events || []) {
        const shot = cloudAgentPreviewShotFromText(String(event?.text || ""));
        if (shot) keys.add(`${shot.page}\0${shot.id}`);
    }
    return keys;
}

/**
 * Stop at the newest picture of this page. The same text means the row
 * already names it, or this history does not contain the row's id, so a
 * newer local frame and an aged-out picture both stay.
 */
function cloudAgentPreviewBookShotVisit(
    page: string,
    id: string,
    known: Set<string>,
): (text: string) => string | null {
    const want = cloudAgentPreviewPathKey(page);
    return (text: string) => {
        const shot = cloudAgentPreviewShotFromText(text || "");
        if (!shot || shot.page !== want) return null;
        if (!id || shot.id === id || !known.has(`${shot.page}\0${shot.id}`)) return text;
        return cloudAgentPreviewRetargetShotText(text, want, id) ?? text;
    };
}

/**
 * The booked picture replaces the newest row of that page when this history
 * already names the row's picture. A row whose id is absent stays. Other
 * fields on the row stay. The same array comes back when nothing changes.
 */
export function cloudAgentPreviewRetargetTrailToBook<T extends { kind?: string; content?: string }>(
    trail: T[],
    historyEvents: Array<{ text?: string } | null | undefined> | null | undefined,
    bookShots: CloudAgentPreviewShot[] | null | undefined,
): T[] {
    const books = cloudAgentPreviewNormalizeShots(bookShots);
    if (!trail.length || books.length === 0) return trail;
    const known = cloudAgentPreviewHistoryShotKeys(historyEvents);
    let next: T[] | null = null;
    for (const book of books) {
        const rows = next ?? trail;
        const visit = cloudAgentPreviewBookShotVisit(book.page, book.id, known);
        for (let i = rows.length - 1; i >= 0; i -= 1) {
            const item = rows[i];
            if (item?.kind !== "progress" || !item.content) continue;
            const content = visit(item.content);
            if (content === null) continue;
            if (content === item.content) break;
            if (!next) next = trail.slice();
            next[i] = { ...rows[i], content };
            break;
        }
    }
    return next ?? trail;
}

/**
 * The live shot list follows the same history guard as the progress row.
 * A page this list does not have is left absent. The same array comes back
 * when nothing changes.
 */
export function cloudAgentPreviewRetargetShotList(
    shots: CloudAgentPreviewShot[],
    historyEvents: Array<{ text?: string } | null | undefined> | null | undefined,
    bookShots: CloudAgentPreviewShot[] | null | undefined,
): CloudAgentPreviewShot[] {
    const books = cloudAgentPreviewNormalizeShots(bookShots);
    if (!shots.length || books.length === 0) return shots;
    const known = cloudAgentPreviewHistoryShotKeys(historyEvents);
    let next: CloudAgentPreviewShot[] | null = null;
    for (const book of books) {
        const rows = next ?? shots;
        const at = rows.findIndex((item) => item.page === book.page);
        if (at < 0) continue;
        const held = rows[at];
        if (held.id === book.id || !known.has(`${held.page}\0${held.id}`)) continue;
        if (!next) next = shots.slice();
        next[at] = { id: book.id, page: book.page };
    }
    return next ?? shots;
}

/**
 * Remove the picture address from one progress line. The write stays.
 * The caller does this when the trail or the live shot list already names
 * that page, so a viewer row left from the previous round cannot cover it.
 */
function cloudAgentPreviewDropShotText(text: string): string {
    if (!cloudAgentPreviewShotFromText(text || "")) return text;
    const prefix = "Coding Agent Event:";
    const trimmed = text.trim();
    const at = trimmed.indexOf(prefix);
    if (at < 0) return text;
    let raw: Record<string, unknown>;
    try {
        raw = JSON.parse(trimmed.slice(at + prefix.length).trim()) as Record<string, unknown>;
    } catch {
        return text;
    }
    if (!("visual_preview" in raw)) return text;
    delete raw.visual_preview;
    return `${text.slice(0, text.indexOf(prefix))}${prefix} ${JSON.stringify(raw)}`;
}

/** Record a progress line's picture. The list is not trimmed when progress rows age out. */
export function cloudAgentPreviewRememberShot(shots: CloudAgentPreviewShot[] | undefined, text: string): CloudAgentPreviewShot[] {
    const next = shots ? shots.slice() : [];
    const shot = cloudAgentPreviewShotFromText(text || "");
    if (!shot) return next;
    const at = next.findIndex((existing) => existing.page === shot.page);
    if (at >= 0) next[at] = shot;
    else next.push(shot);
    return next;
}

function cloudAgentPreviewShotLine(shot: CloudAgentPreviewShot): string {
    // parseCodingAgentEventProgress keeps only agent "coding". A files-less
    // line still names the picture and adds no file change.
    return `Coding Agent Event: ${JSON.stringify({
        agent: "coding",
        event: "tool_finished",
        detail: "write_file",
        outcome: "success",
        visual_preview: { id: shot.id, page: shot.page },
    })}`;
}

function foldCloudAgentPreviewParts(parts: CloudAgentPreviewPart[] | undefined): {
    changes: CloudAgentPreviewChange[];
    dropped: string[];
    shots: CloudAgentPreviewShot[];
} {
    const byPath = new Map<string, CloudAgentPreviewChange>();
    const order: string[] = [];
    const dropped: string[] = [];
    const shots = new Map<string, CloudAgentPreviewShot>();
    const shotOrder: string[] = [];
    for (const part of parts || []) {
        if (part?.kind !== "progress") continue;
        const shot = cloudAgentPreviewShotFromText(part.text || "");
        if (shot && !shotOrder.includes(shot.page)) shotOrder.push(shot.page);
        if (shot) shots.set(shot.page, shot);
        for (const change of cloudAgentPreviewChangesFromText(part.text || "")) {
            const key = cloudAgentPreviewPathKey(change.path);
            if (!key) continue;
            if (change.deleted) {
                byPath.delete(key);
                if (!dropped.includes(key)) dropped.push(key);
                continue;
            }
            const dropAt = dropped.indexOf(key);
            if (dropAt >= 0) dropped.splice(dropAt, 1);
            const prev = byPath.get(key);
            if (!order.includes(key)) order.push(key);
            byPath.set(key, {
                path: key,
                created: !!(prev?.created || change.created),
                added: change.added ?? prev?.added,
                removed: change.removed ?? prev?.removed,
                revision: change.revision || prev?.revision,
            });
        }
    }
    return {
        changes: order.flatMap((key) => {
            const change = byPath.get(key);
            return change ? [change] : [];
        }),
        dropped,
        shots: shotOrder.flatMap((page) => {
            const shot = shots.get(page);
            return shot ? [shot] : [];
        }),
    };
}

type CloudAgentTimelineProgress = { kind?: string; content?: string };

/**
 * Progress lines that can open a diff. Transcript rows come first. The live
 * round is appended because a later write of the same path replaces the fold.
 * A live part's picture is dropped only when that page is already named.
 * The viewer timeline outlives the round, so its old id must not cover the
 * trail. A part that is the only address still names the picture.
 */
export function cloudAgentPreviewPartsFromSession(session: {
    messages?: Array<{ content?: string; codingTimeline?: CloudAgentTimelineProgress[]; visualPreviews?: CloudAgentPreviewShot[] }>;
    live?: { parts?: CloudAgentPreviewPart[]; visualPreviews?: CloudAgentPreviewShot[] } | null;
} | null | undefined): CloudAgentPreviewPart[] {
    const parts: CloudAgentPreviewPart[] = [];
    const pushShots = (shots: CloudAgentPreviewShot[] | undefined) => {
        for (const shot of cloudAgentPreviewNormalizeShots(shots)) {
            parts.push({ kind: "progress", text: cloudAgentPreviewShotLine(shot) });
        }
    };
    for (const message of session?.messages || []) {
        // Booked picture ids sit in front of the capped progress tail.
        // A later row of the same page in that tail still wins.
        pushShots(message.visualPreviews);
        for (const item of message.codingTimeline || []) {
            if (item?.kind === "progress" && item.content) parts.push({ kind: "progress", text: item.content });
        }
    }
    // Pages already named by the booked trail or the live shot list. A
    // later live part is a newer write in this round, so it still counts.
    const namedPages = new Set<string>();
    for (const item of parts) {
        const shot = cloudAgentPreviewShotFromText(item.text || "");
        if (shot) namedPages.add(shot.page);
    }
    for (const shot of cloudAgentPreviewNormalizeShots(session?.live?.visualPreviews)) {
        namedPages.add(shot.page);
    }
    for (const part of session?.live?.parts || []) {
        if (part?.kind !== "progress") continue;
        const text = part.text || "";
        const shot = cloudAgentPreviewShotFromText(text);
        const named = !!shot && namedPages.has(shot.page);
        parts.push({ kind: "progress", text: named ? cloudAgentPreviewDropShotText(text) : text });
    }
    // The live list is the latest address, including a picture whose
    // progress frame never arrived. It follows the parts so that address
    // replaces an older line still sitting in the trail.
    pushShots(session?.live?.visualPreviews);
    return parts;
}

/**
 * Composer file chip for one cloud turn. A transcript timeline wins, so the
 * same live progress is not added a second time. With no timeline yet, the
 * live round is the chip.
 */
export function cloudAgentTurnFileChanges(session: {
    messages?: Array<{ content?: string; codingTimeline?: CloudAgentTimelineProgress[] }>;
    live?: { parts?: CloudAgentPreviewPart[] } | null;
} | null | undefined): CodingAgentFileChange[] {
    const fromTimeline: { content: string }[] = [];
    for (const message of session?.messages || []) {
        for (const item of message.codingTimeline || []) {
            if (item?.kind === "progress" && item.content) fromTimeline.push({ content: item.content });
        }
    }
    const source = fromTimeline.length > 0
        ? fromTimeline
        : (session?.live?.parts || [])
            .filter((part) => part?.kind === "progress" && part.text)
            .map((part) => ({ content: part.text || "" }));
    return codingAgentTurnFileChanges(source).files;
}

/** Latest live changes and the paths a later event deleted. */
export function cloudAgentPreviewSnapshot(parts: CloudAgentPreviewPart[] | undefined): {
    changes: CloudAgentPreviewChange[];
    dropped: string[];
    shots: CloudAgentPreviewShot[];
} {
    return foldCloudAgentPreviewParts(parts);
}

/** Latest change per path, in first-seen order. Deleted paths drop out. */
export function cloudAgentPreviewChangesFromParts(parts: CloudAgentPreviewPart[] | undefined): CloudAgentPreviewChange[] {
    return cloudAgentPreviewSnapshot(parts).changes;
}

/**
 * Paths whose latest event deleted them, in the order they were dropped.
 * A later write of the same path removes it. The directory watch uses this
 * so a deletion reloads the jail even though the path is no longer live.
 */
export function cloudAgentPreviewDroppedPaths(parts: CloudAgentPreviewPart[] | undefined): string[] {
    return cloudAgentPreviewSnapshot(parts).dropped;
}

/**
 * A missing or rejected picture will not succeed on a second fetch.
 * A transport failure can.
 */
export function cloudAgentVisualPreviewRetries(error: unknown): boolean {
    const text = (typeof error === "string"
        ? error
        : error && typeof error === "object" && "message" in error
            ? String((error as { message?: unknown }).message ?? "")
            : "");
    if (!text.trim()) return true;
    if (text.includes("预览图无效") || text.includes("没有找到这张预览图")) return false;
    return true;
}

/**
 * A binary, a directory, and a confirmed miss will not succeed on a second
 * read. A transport or decode failure can.
 */
export function cloudAgentPreviewReadRetries(error: unknown): boolean {
    const text = (typeof error === "string"
        ? error
        : error && typeof error === "object" && "message" in error
            ? String((error as { message?: unknown }).message ?? "")
            : "").toLowerCase();
    if (!text) return true;
    if (text.includes("binary")) return false;
    if (text.includes("directory") || text.includes("这是一个目录")) return false;
    if (text.includes("must be relative") || text.includes("outside the working directory")) return false;
    if (text.includes("已经不在了")) return false;
    return true;
}

export function cloudAgentPreviewDedupeKey(projectPath: string, change: CloudAgentPreviewChange): string {
    return [
        projectPath,
        cloudAgentPreviewPathKey(change.path),
        change.created ? "1" : "0",
        change.added === undefined ? "" : String(change.added),
        change.removed === undefined ? "" : String(change.removed),
        change.revision || "",
    ].join("\0");
}

/**
 * A preview tab for one fetched cloud file.
 * A known baseline is a modify diff. A known create, or a pure insertion
 * with no baseline, is a new file. Anything else shows the file without
 * inventing a full-file diff.
 */
export function cloudAgentPreviewCodeFile(input: {
    projectPath: string;
    path: string;
    content: string;
    language?: string;
    truncated?: boolean;
    original?: string;
    created: boolean;
    added?: number;
    removed?: number;
    updatedAt?: number;
    absPath?: string;
}): CodeFile {
    const path = cloudAgentPreviewPathKey(input.path);
    const fileName = path.split("/").pop() || path;
    const hasOriginal = typeof input.original === "string" && input.original.length > 0;
    const removed = input.removed ?? 0;
    const added = input.added ?? 0;
    let opType: CodeFile["opType"] = "modify";
    if (input.created || (!hasOriginal && removed === 0 && added > 0)) opType = "create";
    return {
        filePath: path,
        fileName,
        content: input.content,
        original: opType === "modify" && hasOriginal ? input.original : undefined,
        opType,
        language: input.language || "plaintext",
        updatedAt: input.updatedAt ?? Date.now(),
        forceOpen: true,
        previewTruncated: input.truncated === true,
        projectPath: input.projectPath,
        ...(input.absPath ? { absPath: input.absPath } : {}),
    };
}
