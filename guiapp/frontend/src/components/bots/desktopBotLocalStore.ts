import { LoadDesktopBotLocalStore, SaveDesktopBotLocalStore } from '../../../wailsjs/go/main/App';
import {
    desktopBotTranscriptCacheRaw,
    desktopUserKey,
    noteDesktopBotTranscriptRefreshed,
    overlayDesktopBotTranscriptCache,
    type DesktopBotMessage,
} from './desktopBots';

// The durable local copy of the desktop-bot state that used to live only in
// the WebView's localStorage: per-bot transcripts, the unread reply
// seen-marks, and the /clear watermark. localStorage is a per-origin quota
// shared with every other key — one oversized key anywhere made these writes
// fail silently, the unread badge cleared from memory only, and every restart
// counted the same replies as unread again (2026-12-06). Every write is also
// pushed here, and the boot seeds the cache back from here, so a
// quota-starved cache can no longer lose read marks or transcripts.
//
// Go side: desktop_bot_local_store_sqlite.go (desktop_bot_local_store.db).

// Wire rows match the Go structs' json tags in BOTH directions (push and
// load), so a rename on either side breaks loudly in tests instead of
// silently dropping rows.
export interface DesktopBotTranscriptSeedRow { user_id: string; bot_id: string; messages: DesktopBotMessage[] }
export interface DesktopBotSeenSeedRow { user_id: string; bot_id: string; ids: string[] }
export interface DesktopBotClearedSeedRow { user_id: string; bot_id: string; before: number }

// The seed needs the unread file and the /clear watermark, and those belong
// to botUnread and desktopBotSync. Those modules import the push helpers from
// here, so this module cannot import them back — they register their merge
// handlers and raw sources instead, and the seed uses whatever registered.
export interface DesktopBotSeedHandlers {
    /** The raw maclaw.desktopBotUnread.v1 document, for the legacy import. */
    legacyUnreadFileRaw?: () => string;
    /** The raw maclaw.desktopBotSyncCleared.v1 document, for the legacy import. */
    legacySyncClearedRaw?: () => string;
    mergeSeenMarks?: (rows: DesktopBotSeenSeedRow[]) => void;
    // Seeded history must not count as unread: a bot with no seen entry
    // anywhere gets its seeded replies marked seen. True when it marked.
    adoptBotRepliesIfUnmarked?: (userId: string, botId: string) => boolean;
    mergeClearedMarks?: (rows: DesktopBotClearedSeedRow[]) => void;
}

let seedHandlers: DesktopBotSeedHandlers = {};

// Two modules register (botUnread.ts, desktopBotSync.ts) — merge, so one
// registration never erases the other's handlers.
export function setDesktopBotSeedHandlers(handlers: DesktopBotSeedHandlers) {
    seedHandlers = { ...seedHandlers, ...handlers };
}

// ---- pushes --------------------------------------------------------------

const FLUSH_MS = 300;
const RETRY_MS = 15_000;

const pendingTranscripts = new Map<string, DesktopBotTranscriptSeedRow>();
const pendingSeen = new Map<string, DesktopBotSeenSeedRow>();
const pendingCleared = new Map<string, DesktopBotClearedSeedRow>();
let flushTimer: ReturnType<typeof setTimeout> | null = null;

// Held while the boot seed is in flight. A result event arriving in that
// window would push the pre-seed (quota-frozen, possibly one-bubble)
// transcript over the fuller row the seed just read out of the database.
// startDesktopBotSync holds before the event bindings go on; the seed
// releases when it settles. Pushes keep queueing while held.
let holdFlushForSeed = false;

export function holdDesktopBotLocalStoreFlush() {
    holdFlushForSeed = true;
}

function rowKey(userId: string, botId: string): string {
    return `${desktopUserKey(userId)}\0${botId}`;
}

function scheduleFlush(delay: number) {
    if (flushTimer) return;
    flushTimer = setTimeout(() => { void flushDesktopBotLocalStore(); }, delay);
}

export function pushDesktopBotTranscriptToStore(userId: string, botId: string, messages: DesktopBotMessage[]) {
    if (!botId.trim()) return;
    pendingTranscripts.set(rowKey(userId, botId), { user_id: desktopUserKey(userId), bot_id: botId, messages });
    scheduleFlush(FLUSH_MS);
}

export function pushDesktopBotSeenToStore(userId: string, botId: string, ids: string[]) {
    if (!botId.trim()) return;
    pendingSeen.set(rowKey(userId, botId), { user_id: desktopUserKey(userId), bot_id: botId, ids });
    scheduleFlush(FLUSH_MS);
}

export function pushDesktopBotClearedToStore(userId: string, botId: string, before: number) {
    if (!botId.trim()) return;
    pendingCleared.set(rowKey(userId, botId), { user_id: desktopUserKey(userId), bot_id: botId, before });
    scheduleFlush(FLUSH_MS);
}

export async function flushDesktopBotLocalStore() {
    flushTimer = null;
    if (holdFlushForSeed) return;
    if (pendingTranscripts.size === 0 && pendingSeen.size === 0 && pendingCleared.size === 0) return;
    // Pending rows already carry the Go structs' wire shape.
    const payload = {
        transcripts: [...pendingTranscripts.values()],
        seen: [...pendingSeen.values()],
        cleared: [...pendingCleared.values()],
    };
    pendingTranscripts.clear();
    pendingSeen.clear();
    pendingCleared.clear();
    try {
        await saveFn(JSON.stringify(payload));
    } catch {
        // The rows go back on the queue; a later push (or the retry timer)
        // carries them again. The cache already holds this session's truth.
        for (const row of payload.transcripts) pendingTranscripts.set(rowKey(row.user_id, row.bot_id), row);
        for (const row of payload.seen) pendingSeen.set(rowKey(row.user_id, row.bot_id), row);
        for (const row of payload.cleared) pendingCleared.set(rowKey(row.user_id, row.bot_id), row);
        scheduleFlush(RETRY_MS);
    }
}

// ---- boot seed -----------------------------------------------------------

// After one successful load the legacy documents live in the database; later
// boots stop re-sending up to megabytes of cache JSON across the binding
// (same tradeoff as the appearance store's migrated marker).
const MIGRATED_KEY = 'maclaw.desktopBotLocalStoreMigrated.v1';

function migratedDesktopBotLocalStore(): boolean {
    try {
        return window.localStorage.getItem(MIGRATED_KEY) === '1';
    } catch {
        return false;
    }
}

function noteDesktopBotLocalStoreMigrated() {
    try {
        window.localStorage.setItem(MIGRATED_KEY, '1');
    } catch {
        // A full cache just re-sends the legacy documents next boot.
    }
}

export async function seedDesktopBotLocalStore(): Promise<boolean> {
    try {
        const skipLegacy = migratedDesktopBotLocalStore();
        const raw = await loadFn(
            skipLegacy ? '' : desktopBotTranscriptCacheRaw(),
            skipLegacy ? '' : seedHandlers?.legacyUnreadFileRaw?.() || '',
            skipLegacy ? '' : seedHandlers?.legacySyncClearedRaw?.() || '',
        );
        // The load binding commits the legacy import server-side before this
        // resolves; later boots can skip the documents.
        noteDesktopBotLocalStoreMigrated();
        return applyDesktopBotLocalStoreSnapshot(raw);
    } catch {
        // No runtime or a failed read: the cache stays as it is.
        return false;
    } finally {
        // Release the hold and DROP whatever queued while it was on. Those
        // rows are snapshots of the pre-seed cache — a result event that ran
        // before the overlay — and flushing them would replace the database's
        // fuller row (a short seen list here would bring the unread bug
        // right back). The next transcript write reads the rehydrated cache
        // and pushes the merged list.
        holdFlushForSeed = false;
        pendingTranscripts.clear();
        pendingSeen.clear();
        pendingCleared.clear();
    }
}

// applyDesktopBotLocalStoreSnapshot overlays a stored snapshot onto the
// reload cache. Per (account, bot): the transcript row lands only when it is
// fresher than the cache's, seen marks union in (marks only ever grow, and a
// stale id is harmless — it only matters while the reply is still in the
// transcript), and the /clear watermark keeps the maximum.
export function applyDesktopBotLocalStoreSnapshot(raw: string): boolean {
    raw = (raw || '').trim();
    if (!raw) return false;
    let file: { transcripts?: DesktopBotTranscriptSeedRow[]; seen?: DesktopBotSeenSeedRow[]; cleared?: DesktopBotClearedSeedRow[] };
    try {
        file = JSON.parse(raw);
    } catch {
        return false;
    }
    if (!file || typeof file !== 'object') return false;
    let changed = false;
    let refreshed = 0;
    const transcriptRows = (Array.isArray(file.transcripts) ? file.transcripts : []).filter(row => row && row.bot_id);
    for (const row of transcriptRows) {
        if (overlayDesktopBotTranscriptCache(row.user_id, row.bot_id, Array.isArray(row.messages) ? row.messages : [])) {
            changed = true;
            refreshed += 1;
        }
    }
    const seenRows = (Array.isArray(file.seen) ? file.seen : []).filter(row => row && row.bot_id);
    if (seenRows.length && seedHandlers?.mergeSeenMarks) {
        seedHandlers.mergeSeenMarks(seenRows);
        changed = true;
    }
    const clearedRows = (Array.isArray(file.cleared) ? file.cleared : []).filter(row => row && row.bot_id);
    if (clearedRows.length && seedHandlers?.mergeClearedMarks) {
        seedHandlers.mergeClearedMarks(clearedRows);
        changed = true;
    }
    if (seedHandlers?.adoptBotRepliesIfUnmarked) {
        // After the seen union: a seeded transcript whose bot has no seen
        // entry anywhere is history this person never had unread state for.
        for (const row of transcriptRows) {
            if (seedHandlers.adoptBotRepliesIfUnmarked(row.user_id, row.bot_id)) changed = true;
        }
    }
    // The unread merge already wakes its listeners; a transcript-only overlay
    // (the cache was quota-frozen while the database kept up) still has to
    // recompute the badges.
    if (refreshed > 0) {
        for (const row of transcriptRows) {
            noteDesktopBotTranscriptRefreshed(row.user_id, row.bot_id);
        }
    }
    return changed;
}

// ---- test seams ----------------------------------------------------------

let loadFn: (legacyTranscripts: string, legacySeen: string, legacyCleared: string) => Promise<string> =
    (legacyTranscripts, legacySeen, legacyCleared) => LoadDesktopBotLocalStore(legacyTranscripts, legacySeen, legacyCleared);
let saveFn: (payload: string) => Promise<void> = payload => SaveDesktopBotLocalStore(payload);

export function resetDesktopBotLocalStoreForTest(load?: (legacyTranscripts: string, legacySeen: string, legacyCleared: string) => Promise<string>, save?: (payload: string) => Promise<void>) {
    if (flushTimer) clearTimeout(flushTimer);
    flushTimer = null;
    holdFlushForSeed = false;
    pendingTranscripts.clear();
    pendingSeen.clear();
    pendingCleared.clear();
    if (load) loadFn = load;
    else loadFn = (a, b, c) => LoadDesktopBotLocalStore(a, b, c);
    if (save) saveFn = save;
    else saveFn = payload => SaveDesktopBotLocalStore(payload);
}
