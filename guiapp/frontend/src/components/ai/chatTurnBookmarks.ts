/**
 * Locally bookmarked chat turns, keyed "<sessionKey>|<turnId>" so the same
 * message id in two sessions cannot collide. Persisted to localStorage so a
 * bookmark survives restarts. Same conventions as the cloud turn outcomes
 * store in components/layout/taskPlace.tsx: versioned key, cap, validated
 * loader, reload/reset test hooks, useSyncExternalStore subscribers.
 */

const BOOKMARKS_KEY = "maclaw:chat-turn-bookmarks.v1";
const BOOKMARKS_CAP = 300;

let bookmarks = loadChatTurnBookmarks();
let bookmarksVersion = 0;
const bookmarksListeners = new Set<() => void>();

function bookmarkKey(sessionKey: string, turnId: string): string {
    return `${sessionKey}|${turnId}`;
}

function loadChatTurnBookmarks(): Map<string, number> {
    const map = new Map<string, number>();
    if (typeof localStorage === "undefined") return map;
    try {
        const raw = localStorage.getItem(BOOKMARKS_KEY);
        if (!raw) return map;
        const rows = JSON.parse(raw) as Record<string, unknown>;
        if (!rows || typeof rows !== "object") return map;
        for (const [key, row] of Object.entries(rows)) {
            if (!key) continue;
            const at = typeof row === "number" && row > 0 ? row : 0;
            if (!at) continue;
            map.set(key, at);
        }
    } catch {
        // Corrupt state stays empty; toggling a bookmark refills it.
    }
    return map;
}

/** Test hook: re-read the persisted bookmarks the way an app restart would. */
export function reloadChatTurnBookmarksForTests(): void {
    bookmarks = loadChatTurnBookmarks();
    notifyBookmarks();
}

/** Test hook: wipe memory and storage. */
export function resetChatTurnBookmarksForTests(): void {
    bookmarks = new Map();
    if (typeof localStorage !== "undefined") {
        try {
            localStorage.removeItem(BOOKMARKS_KEY);
        } catch {
            // Storage unavailable: the in-memory wipe still applies.
        }
    }
    notifyBookmarks();
}

function notifyBookmarks(): void {
    bookmarksVersion += 1;
    bookmarksListeners.forEach((listener) => listener());
}

export function subscribeChatTurnBookmarks(listener: () => void): () => void {
    bookmarksListeners.add(listener);
    return () => bookmarksListeners.delete(listener);
}

/** Snapshot for useSyncExternalStore: the bumping version keeps reads fresh. */
export function chatTurnBookmarksVersion(): number {
    return bookmarksVersion;
}

export function isChatTurnBookmarked(sessionKey: string, turnId: string): boolean {
    return bookmarks.has(bookmarkKey(sessionKey, turnId));
}

function persistChatTurnBookmarks(): void {
    if (typeof localStorage === "undefined") return;
    try {
        while (bookmarks.size > BOOKMARKS_CAP) {
            let oldest = "";
            let oldestAt = Number.POSITIVE_INFINITY;
            for (const [key, at] of bookmarks) {
                if (at < oldestAt) {
                    oldestAt = at;
                    oldest = key;
                }
            }
            if (!oldest) break;
            bookmarks.delete(oldest);
        }
        const rows: Record<string, number> = {};
        for (const [key, at] of bookmarks) rows[key] = at;
        localStorage.setItem(BOOKMARKS_KEY, JSON.stringify(rows));
    } catch {
        // Quota or privacy mode: the in-memory map still carries this session.
    }
}

export function toggleChatTurnBookmark(sessionKey: string, turnId: string): void {
    const key = bookmarkKey(sessionKey, turnId);
    if (bookmarks.has(key)) bookmarks.delete(key);
    else bookmarks.set(key, Date.now());
    persistChatTurnBookmarks();
    notifyBookmarks();
}
