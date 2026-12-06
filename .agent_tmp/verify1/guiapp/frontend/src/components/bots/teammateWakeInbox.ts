const TEAMMATE_WAKE_PREFIX = "teammate-wake-";
const STORAGE_KEY = "maclaw.teammateWakeReplies.v1";
const CAP = 40;

export interface TeammateWakeReply {
    requestId: string;
    text: string;
}

type Listener = () => void;
const listeners = new Set<Listener>();

export function isTeammateWakeRequestID(requestId: string | undefined | null): boolean {
    return typeof requestId === "string" && requestId.startsWith(TEAMMATE_WAKE_PREFIX);
}

export function createTeammateWakeRequestID(): string {
    return `${TEAMMATE_WAKE_PREFIX}${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function readReplies(): TeammateWakeReply[] {
    if (typeof localStorage === "undefined") return [];
    try {
        const raw = localStorage.getItem(STORAGE_KEY);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        if (!Array.isArray(parsed)) return [];
        return parsed.flatMap((item) => {
            if (!item || typeof item !== "object") return [];
            const requestId = String((item as { requestId?: unknown }).requestId || "").trim();
            const text = String((item as { text?: unknown }).text || "").trim();
            if (!requestId || !text) return [];
            return [{ requestId, text }];
        });
    } catch {
        return [];
    }
}

function writeReplies(items: TeammateWakeReply[]): void {
    if (typeof localStorage === "undefined") return;
    try {
        localStorage.setItem(STORAGE_KEY, JSON.stringify(items.slice(-CAP)));
    } catch {
        // private mode
    }
}

function notify(): void {
    for (const listener of listeners) listener();
}

/** Keep the main bot's short reply until the bot workspace can show it. */
export function publishTeammateWakeReply(item: TeammateWakeReply): void {
    const requestId = item.requestId.trim();
    const text = item.text.trim();
    if (!requestId || !text) return;
    const next = readReplies().filter((row) => row.requestId !== requestId);
    next.push({ requestId, text });
    writeReplies(next);
    notify();
}

/** Drain replies once. A second call is empty until another reply arrives. */
export function takeTeammateWakeReplies(): TeammateWakeReply[] {
    const items = readReplies();
    writeReplies([]);
    return items;
}

export function subscribeTeammateWakeReplies(listener: Listener): () => void {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}
