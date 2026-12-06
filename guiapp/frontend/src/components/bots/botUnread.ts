// Which bot replies this person has already seen. A reply counts once it
// has landed in the transcript. The person is looking when this bot's
// conversation is on screen and the window is in front; those replies are
// already seen. Opening that conversation later subtracts only its replies.
// The Windows taskbar badge is the in-progress task count, not this total.
import {
    BOT_TRANSCRIPT_EVENT,
    desktopUserKey,
    eachDesktopBotTranscript,
    type DesktopBotMessage,
} from './desktopBots';
import { pushDesktopBotSeenToStore, setDesktopBotSeedHandlers, type DesktopBotSeenSeedRow } from './desktopBotLocalStore';

const UNREAD_KEY = 'maclaw.desktopBotUnread.v1';

type SeenBots = Record<string, string[]>;

type UnreadFile = {
    adopted?: boolean;
    seen?: Record<string, SeenBots>;
};

type Watch = { userKey: string; botId: string };

// Every user, every bot: how many replies nobody has looked at yet. The
// count comes out of the same transcript read that the mark does, so one
// arriving reply does not parse the store twice.
export type UnreadSnapshot = Record<string, Record<string, number>>;

let watch: Watch | null = null;
const listeners = new Set<(snapshot: UnreadSnapshot) => void>();

type TranscriptRow = { userKey: string; botId: string; messages: DesktopBotMessage[] };

// One read of the transcript, shared by the mark and the count that the
// same write wakes up. Screenshot saves parse a multi-megabyte store; a
// second walk in that handler was the same bytes again.
let scanRows: TranscriptRow[] | null = null;

function transcriptRows(): TranscriptRow[] {
    if (scanRows) return scanRows;
    const rows: TranscriptRow[] = [];
    eachDesktopBotTranscript((userKey, botId, messages) => {
        rows.push({ userKey, botId, messages });
    });
    return rows;
}

function withTranscript<T>(run: () => T): T {
    if (scanRows) return run();
    const rows: TranscriptRow[] = [];
    eachDesktopBotTranscript((userKey, botId, messages) => {
        rows.push({ userKey, botId, messages });
    });
    scanRows = rows;
    try {
        return run();
    } finally {
        scanRows = null;
    }
}

// Owned by window focus and blur, not by document.hasFocus(). A noVNC frame
// is a different document, so hasFocus() is false while that frame has the
// keyboard even though this window is still the one in front. The page can
// raise the flag when hasFocus() is true; it must not lower the flag that way.
let windowForeground = typeof document !== 'undefined' && typeof document.hasFocus === 'function' && document.hasFocus();

export function setBotWindowForeground(focused: boolean) {
    windowForeground = focused;
}

export function botWindowIsForeground(): boolean {
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return false;
    return windowForeground;
}

function browserStorage(): Storage | null {
    try {
        return window.localStorage;
    } catch {
        return null;
    }
}

// A failed setItem keeps the in-memory copy and retries it on the next
// transcript write, so a reply the person is looking at stays seen. Tests
// that wipe localStorage call discardBotUnreadMemory; a missing key alone is
// also how the first save fails.
let memory: UnreadFile | null = null;
let memoryStamp = '';
let memoryDirty = false;

// The seen-marks write used to fail in silence: the origin's localStorage
// quota was pinned by an unrelated oversized key, the badge cleared from
// memory only, and every restart counted the same replies as unread again
// (2026-12-06). Report the first failure once, so the next storage breakdown
// is diagnosable from the bot pipeline log instead of hiding for weeks.
let unreadWriteFailureReported = false;

function noteUnreadWriteFailure() {
    if (unreadWriteFailureReported) return;
    unreadWriteFailureReported = true;
    const log = typeof window !== 'undefined'
        ? (window as unknown as { go?: { main?: { App?: { LogFrontendDiagnostic?: (payload: Record<string, unknown>) => void } } } })?.go?.main?.App?.LogFrontendDiagnostic
        : undefined;
    if (typeof log !== 'function') return;
    try {
        void Promise.resolve(log({ tag: 'desktop-bot-storage', ev: 'unread-write-failed', context: 'seen-marks' })).catch(() => undefined);
    } catch {
        // Reporting must never add a failure on top of the one it reports.
    }
}

function storedUnreadText(): string {
    const store = browserStorage();
    if (!store) return '';
    try {
        return store.getItem(UNREAD_KEY) || '';
    } catch {
        return '';
    }
}

function loadUnread(): UnreadFile {
    if (memoryDirty && memory) return memory;
    const text = storedUnreadText();
    if (memory && text === memoryStamp) return memory;
    if (!text) {
        memory = {};
        memoryStamp = '';
        return memory;
    }
    try {
        const parsed = JSON.parse(text) as UnreadFile;
        memory = parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch {
        memory = {};
    }
    memoryStamp = text;
    return memory;
}

function saveUnread(file: UnreadFile) {
    memory = file;
    const store = browserStorage();
    if (!store) {
        memoryDirty = true;
        return;
    }
    const text = JSON.stringify(file);
    try {
        store.setItem(UNREAD_KEY, text);
        memoryStamp = text;
        memoryDirty = false;
    } catch {
        memoryDirty = true;
        noteUnreadWriteFailure();
    }
}

export function discardBotUnreadMemory() {
    memory = null;
    memoryStamp = '';
    memoryDirty = false;
}

// A settled assistant reply. A pending bubble and the reading that the
// arrangement replaces are not replies yet. The settled bubble keeps its id,
// so it is counted once.
function isBotReply(message: DesktopBotMessage): boolean {
    return message.role === 'assistant' && !message.pending && !message.understood;
}

function replyIds(messages: DesktopBotMessage[]): string[] {
    const ids: string[] = [];
    for (const message of messages) {
        if (isBotReply(message)) ids.push(message.id);
    }
    return ids;
}

function seenIdList(value: unknown): string[] {
    if (!Array.isArray(value)) return [];
    const ids: string[] = [];
    for (const id of value) {
        if (typeof id === 'string') ids.push(id);
    }
    return ids;
}

function sameIds(left: unknown, right: string[]): boolean {
    const list = seenIdList(left);
    if (list.length !== right.length) return false;
    for (let i = 0; i < right.length; i++) {
        if (list[i] !== right[i]) return false;
    }
    return true;
}

// adoptExistingBotReplies marks every reply already in the transcript as
// seen. Later replies are the ones the badge counts. A second call keeps
// the replies that arrived after the first.
export function adoptExistingBotReplies() {
    const file = loadUnread();
    if (file.adopted) return;
    const seen: Record<string, SeenBots> = {};
    for (const row of transcriptRows()) {
        if (!seen[row.userKey]) seen[row.userKey] = {};
        seen[row.userKey][row.botId] = replyIds(row.messages);
    }
    saveUnread({ adopted: true, seen });
    for (const [userKey, bots] of Object.entries(seen)) {
        for (const [botId, ids] of Object.entries(bots)) {
            pushDesktopBotSeenToStore(userKey, botId, ids);
        }
    }
}

// botUnreadFileRaw hands the raw unread document to the local store's legacy
// import. A stored row wins; this document only fills rows the database has
// never heard of.
function botUnreadFileRaw(): string {
    return storedUnreadText();
}

// mergeBotSeenMarks unions the local store's seen rows into the unread file.
// Marks only ever grow, and a mark for a reply that is no longer in the
// transcript is harmless.
export function mergeBotSeenMarks(rows: DesktopBotSeenSeedRow[]) {
    let changed = false;
    const file = loadUnread();
    const seen = { ...(file.seen || {}) };
    for (const row of rows) {
        if (!Array.isArray(row.ids) || row.ids.length === 0) continue;
        const key = desktopUserKey(row.user_id);
        const bots = { ...(seen[key] || {}) };
        const known = new Set(bots[row.bot_id] || []);
        const merged = [...(bots[row.bot_id] || [])];
        let added = false;
        for (const id of row.ids) {
            if (typeof id !== 'string' || known.has(id)) continue;
            known.add(id);
            merged.push(id);
            added = true;
        }
        if (!added) continue;
        bots[row.bot_id] = merged;
        seen[key] = bots;
        changed = true;
    }
    if (!changed) return;
    saveUnread({ ...file, seen });
    notifyUnread();
}

// adoptBotRepliesIfUnmarked seeds the seen marks of a bot the database knows
// but this unread file has never tracked: the seeded transcript is history,
// not new messages. A bot with any seen entry keeps its own counts.
function adoptBotRepliesIfUnmarked(userId: string, botId: string): boolean {
    const key = desktopUserKey(userId);
    const seen = loadUnread().seen || {};
    if (Array.isArray(seen[key]?.[botId])) return false;
    return markBotSeen(userId, botId);
}

setDesktopBotSeedHandlers({
    legacyUnreadFileRaw: botUnreadFileRaw,
    mergeSeenMarks: mergeBotSeenMarks,
    adoptBotRepliesIfUnmarked,
});

function currentReplyIds(userId: string, botId: string): string[] {
    const key = desktopUserKey(userId);
    for (const row of transcriptRows()) {
        if (row.userKey === key && row.botId === botId) return replyIds(row.messages);
    }
    return [];
}

function markBotSeen(userId: string, botId: string): boolean {
    const key = desktopUserKey(userId);
    const ids = currentReplyIds(userId, botId);
    const file = loadUnread();
    const seen = file.seen || {};
    const bots = seen[key] || {};
    if (sameIds(bots[botId], ids)) return false;
    bots[botId] = ids;
    seen[key] = bots;
    saveUnread({ ...file, seen });
    // The database copy is the durable one: a cache write that lost to the
    // origin quota used to erase the read marks on every restart.
    pushDesktopBotSeenToStore(userId, botId, ids);
    return true;
}

function unreadSnapshot(): UnreadSnapshot {
    const seen = loadUnread().seen || {};
    const snapshot: UnreadSnapshot = {};
    for (const row of transcriptRows()) {
        const known = new Set(seenIdList(seen[row.userKey]?.[row.botId]));
        let total = 0;
        for (const message of row.messages) {
            if (isBotReply(message) && !known.has(message.id)) total += 1;
        }
        if (total === 0) continue;
        if (!snapshot[row.userKey]) snapshot[row.userKey] = {};
        snapshot[row.userKey][row.botId] = total;
    }
    return snapshot;
}

// The snapshot comes out of the transcript read this handler already made,
// so a reply arriving costs one parse, not two. Nobody listening (the bots
// page is closed) means nobody needs the count at all.
function notifyUnread() {
    if (!listeners.size) return;
    const snapshot = unreadSnapshot();
    for (const listener of listeners) listener(snapshot);
}

function onTranscript(event: Event) {
    withTranscript(() => {
        if (memoryDirty && memory) saveUnread(memory);
        const detail = (event as CustomEvent<{ userId?: string; botId?: string }>).detail;
        const userId = detail?.userId || '';
        const botId = detail?.botId || '';
        if (watch && userId && botId && desktopUserKey(userId) === watch.userKey && botId === watch.botId) {
            markBotSeen(userId, botId);
        }
        notifyUnread();
    });
}

// watchBotReplies is the conversation on screen. A bot id marks that bot's
// current replies seen. Null means the person is on another page, another
// bot, or the window is in the background.
export function watchBotReplies(userId: string, botId: string | null) {
    if (!botId) {
        watch = null;
        return;
    }
    withTranscript(() => {
        watch = { userKey: desktopUserKey(userId), botId };
        if (markBotSeen(userId, botId)) notifyUnread();
    });
}

// Per bot: how many replies this person has not looked at yet. The list row
// dot uses this; the taskbar badge uses the total.
export function unreadBotReplyCounts(userId: string): Record<string, number> {
    return unreadSnapshot()[desktopUserKey(userId)] || {};
}

// The same counts, taken from a snapshot the module already pushed.
export function unreadSnapshotFor(userId: string, snapshot: UnreadSnapshot): Record<string, number> {
    return snapshot[desktopUserKey(userId)] || {};
}

export function unreadBotReplyCount(userId: string): number {
    const counts = unreadBotReplyCounts(userId);
    let total = 0;
    for (const botId of Object.keys(counts)) total += counts[botId];
    return total;
}

export function subscribeBotUnread(listener: (snapshot: UnreadSnapshot) => void): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

adoptExistingBotReplies();
if (typeof window !== 'undefined') {
    window.addEventListener(BOT_TRANSCRIPT_EVENT, onTranscript);
}
