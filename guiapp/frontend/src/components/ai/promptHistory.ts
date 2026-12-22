/** How many submitted inputs the assistant keeps for history recall. */
export const PROMPT_HISTORY_LIMIT = 100;

const IMAGE_FILE_EXTENSIONS = new Set([".png", ".jpg", ".jpeg", ".gif", ".webp"]);

export interface PromptHistoryAttachment {
    filePath: string;
    fileName: string;
    extension: string;
    isImage: boolean;
}

export interface PromptHistoryEntry {
    text: string;
    attachments: PromptHistoryAttachment[];
}

function extensionOf(filePath: string): string {
    const normalized = filePath.trim().toLowerCase();
    if (!normalized) return "";
    const queryIndex = normalized.search(/[?#]/);
    const pathname = queryIndex >= 0 ? normalized.slice(0, queryIndex) : normalized;
    const slash = Math.max(pathname.lastIndexOf("/"), pathname.lastIndexOf("\\"));
    const base = slash >= 0 ? pathname.slice(slash + 1) : pathname;
    const dot = base.lastIndexOf(".");
    if (dot <= 0) return "";
    return base.slice(dot);
}

function isHistoryImagePath(filePath: string): boolean {
    return IMAGE_FILE_EXTENSIONS.has(extensionOf(filePath));
}

function fileNameOf(filePath: string): string {
    return filePath.split(/[/\\]/).pop() || filePath;
}

function sameAttachments(left: readonly PromptHistoryAttachment[], right: readonly PromptHistoryAttachment[]): boolean {
    if (left.length !== right.length) return false;
    return left.every((item, index) => item.filePath === right[index]?.filePath);
}

/**
 * Keep file identity for history restore. Thumbnails are omitted so prompt
 * history stays small; the attachment strip reloads a preview from the path.
 */
export function historyAttachmentsFromSources(
    pending: ReadonlyArray<{ filePath?: string; fileName?: string; extension?: string; isImage?: boolean } | null | undefined>,
    selectedFilePaths: readonly string[] = [],
): PromptHistoryAttachment[] {
    if (pending.length === 0 && selectedFilePaths.length === 0) return [];
    const out: PromptHistoryAttachment[] = [];
    const seen = new Set<string>();
    const push = (filePath: string, fileName?: string, extension?: string) => {
        const path = filePath.trim();
        if (!path || seen.has(path)) return;
        seen.add(path);
        const name = (fileName || "").trim() || fileNameOf(path);
        const ext = (extension || "").trim() || extensionOf(path);
        out.push({ filePath: path, fileName: name, extension: ext, isImage: isHistoryImagePath(path) });
    };
    for (const item of pending) {
        if (!item) continue;
        push(item.filePath || "", item.fileName, item.extension);
    }
    for (const filePath of selectedFilePaths) push(filePath);
    return out;
}

export function normalizePromptHistory(entries: readonly PromptHistoryEntry[]): PromptHistoryEntry[] {
    const out: PromptHistoryEntry[] = [];
    for (const entry of entries) {
        const text = typeof entry?.text === "string" ? entry.text.trim() : "";
        const attachments = historyAttachmentsFromSources(entry?.attachments || [], []);
        if (!text && attachments.length === 0) continue;
        out.push({ text, attachments });
    }
    return out.slice(-PROMPT_HISTORY_LIMIT);
}

export function appendPromptHistory(
    entries: readonly PromptHistoryEntry[],
    text: string,
    attachments?: ReadonlyArray<{ filePath?: string; fileName?: string; extension?: string; isImage?: boolean } | null | undefined>,
): PromptHistoryEntry[] {
    const normalizedText = typeof text === "string" ? text.trim() : "";
    const normalizedAttachments = historyAttachmentsFromSources(attachments || [], []);
    if (!normalizedText && normalizedAttachments.length === 0) return entries as PromptHistoryEntry[];
    const last = entries[entries.length - 1];
    if (last && last.text === normalizedText && sameAttachments(last.attachments, normalizedAttachments)) {
        return entries as PromptHistoryEntry[];
    }
    return [...entries, { text: normalizedText, attachments: normalizedAttachments }].slice(-PROMPT_HISTORY_LIMIT);
}

/** Rebuild history saved as parallel prompt text and attachment rows. */
export function promptHistoryFromPersisted(prompts: unknown, attachments: unknown): PromptHistoryEntry[] {
    if (!Array.isArray(prompts)) return [];
    const rows = Array.isArray(attachments) ? attachments : [];
    const out: PromptHistoryEntry[] = [];
    for (let index = 0; index < prompts.length; index += 1) {
        const rawText = prompts[index];
        const text = typeof rawText === "string" ? rawText.trim() : "";
        const rawRow = rows[index];
        const normalizedAttachments = Array.isArray(rawRow) && rawRow.length > 0
            ? historyAttachmentsFromSources(rawRow, [])
            : [];
        if (!text && normalizedAttachments.length === 0) continue;
        out.push({ text, attachments: normalizedAttachments });
    }
    return out.length > PROMPT_HISTORY_LIMIT ? out.slice(-PROMPT_HISTORY_LIMIT) : out;
}

/** Newest history row with this exact text, or null when the text was never submitted.
 * Attachment rows may have holes (an entry without files) — missing rows mean none. */
export function findNewestHistoryAttachments(
    prompts: readonly string[],
    attachments: ReadonlyArray<PromptHistoryAttachment[] | undefined> | undefined,
    text: string,
): PromptHistoryAttachment[] | null {
    const rows = attachments || [];
    for (let index = prompts.length - 1; index >= 0; index -= 1) {
        if (prompts[index] !== text) continue;
        return (rows[index] || []).map(item => ({ ...item }));
    }
    return null;
}

/**
 * Exact text -> number of image attachments in the newest row with that text.
 *
 * The autocomplete shows an image badge per suggestion. Resolving the badge by
 * scanning the history backwards for every suggestion is quadratic in the
 * history size, so the counts are resolved once per history version and the
 * per-keystroke lookup becomes a map hit.
 */
export function buildHistoryImageCountIndex(
    prompts: readonly string[],
    attachments: ReadonlyArray<PromptHistoryAttachment[] | undefined> | undefined,
): Map<string, number> {
    const counts = new Map<string, number>();
    const rows = attachments || [];
    for (let index = prompts.length - 1; index >= 0; index -= 1) {
        const text = prompts[index];
        if (typeof text !== "string" || counts.has(text)) continue;
        const row = rows[index] || [];
        let images = 0;
        for (const item of row) {
            if (item && item.isImage) images += 1;
        }
        counts.set(text, images);
    }
    return counts;
}

/** Image badge counts for the given suggestions, resolved through the index. */
export function imageCountsForMatches(
    matches: readonly string[],
    imageCountByText: ReadonlyMap<string, number>,
): number[] {
    return matches.map(text => imageCountByText.get(text) ?? 0);
}
