import * as AppBindings from "../../../wailsjs/go/main/App";

/**
 * Versioned incremental conversation sync for project/expert tabs.
 *
 * The backend owns the canonical conversation version. The client keeps the
 * last acknowledged snapshot and sends an ordered manifest of message ids plus
 * only the payloads that changed since that snapshot. On a version conflict
 * (or when the deployed desktop build has no versioned binding) it falls back
 * to the legacy full-snapshot binding so older backends keep working.
 */

type ShallowMessage = Record<string, unknown>;

interface TabSyncState {
    version: number;
    last: Map<string, ShallowMessage>;
}

const syncStates = new Map<string, TabSyncState>();
const syncQueues = new Map<string, Promise<void>>();
const SNAPSHOT_ARRAY_FIELDS = ["fields", "actions", "codingTimeline", "pendingCodingThoughts"] as const;
const SNAPSHOT_ARRAY_FIELD_SET: ReadonlySet<string> = new Set(SNAPSHOT_ARRAY_FIELDS);

export function resetProjectTabConversationSyncForTest(): void {
    syncStates.clear();
    syncQueues.clear();
}

export function forgetProjectTabConversationSyncState(tabID: string): void {
    const key = String(tabID || "").trim();
    if (!key) return;
    syncStates.delete(key);
    // Keep an in-flight queue entry so a tab id reused by a later task chains
    // behind any save still talking to the backend for the old tab.
}

function versionedBindings(): {
    load: (tabID: string) => Promise<Record<string, unknown>>;
    sync: (
        tabID: string,
        baseVersion: number,
        manifest: string[],
        upserts: unknown[],
        clear: boolean,
    ) => Promise<Record<string, unknown>>;
} | null {
    try {
        const load = (AppBindings as unknown as Record<string, unknown>).LoadProjectTabConversationVersioned;
        const sync = (AppBindings as unknown as Record<string, unknown>).SyncProjectTabConversation;
        if (typeof load === "function" && typeof sync === "function") {
            return {
                load: load as (tabID: string) => Promise<Record<string, unknown>>,
                sync: sync as (
                    tabID: string,
                    baseVersion: number,
                    manifest: string[],
                    upserts: unknown[],
                    clear: boolean,
                ) => Promise<Record<string, unknown>>,
            };
        }
    } catch {
        // Test mocks or older generated bindings may not expose the new exports.
    }
    return null;
}

function cloneMessageForSync(message: unknown): ShallowMessage | null {
    if (!message || typeof message !== "object" || Array.isArray(message)) return null;
    const copy: ShallowMessage = { ...(message as ShallowMessage) };
    for (const field of SNAPSHOT_ARRAY_FIELDS) {
        const value = copy[field];
        if (Array.isArray(value)) copy[field] = value.slice();
    }
    return copy;
}

function snapshotMessageMap(messages: unknown[]): Map<string, ShallowMessage> {
    const map = new Map<string, ShallowMessage>();
    for (const message of messages) {
        const id = messageIdOf(message);
        const copy = cloneMessageForSync(message);
        if (id && copy) map.set(id, copy);
    }
    return map;
}

function messageIdOf(message: unknown): string {
    if (!message || typeof message !== "object") return "";
    const id = (message as { id?: unknown }).id;
    return typeof id === "string" ? id.trim() : "";
}

function snapshotMessagesValid(messages: unknown[]): string[] | null {
    const ids: string[] = [];
    const seen = new Set<string>();
    for (const message of messages) {
        const id = messageIdOf(message);
        if (!id || seen.has(id)) return null;
        seen.add(id);
        ids.push(id);
    }
    return ids;
}

function sameSnapshotArray(previous: unknown, current: unknown): boolean {
    if (previous === current) return true;
    if (!Array.isArray(previous) || !Array.isArray(current)) return false;
    if (previous.length !== current.length) return false;
    for (let i = 0; i < previous.length; i += 1) {
        if (previous[i] !== current[i]) return false;
    }
    return true;
}

function sameSnapshotMessage(previous: ShallowMessage, current: unknown): boolean {
    if (!current || typeof current !== "object" || Array.isArray(current)) return false;
    const next = current as ShallowMessage;
    const previousKeys = Object.keys(previous);
    const nextKeys = Object.keys(next);
    if (previousKeys.length !== nextKeys.length) return false;
    for (const key of previousKeys) {
        if (!Object.prototype.hasOwnProperty.call(next, key)) return false;
        const oldValue = previous[key];
        const newValue = next[key];
        if (SNAPSHOT_ARRAY_FIELD_SET.has(key)) {
            if (!sameSnapshotArray(oldValue, newValue)) return false;
        } else if (!Object.is(oldValue, newValue)) {
            return false;
        }
    }
    return true;
}

async function refreshVersionedState(tabID: string): Promise<unknown[] | null> {
    const bindings = versionedBindings();
    if (!bindings) return null;
    try {
        const response = await bindings.load(tabID);
        if (!response || !Array.isArray(response.messages)) return null;
        const version = Number(response.version);
        const messages = response.messages as unknown[];
        syncStates.set(tabID, {
            version: Number.isFinite(version) ? version : 0,
            last: snapshotMessageMap(messages),
        });
        return messages;
    } catch {
        syncStates.delete(tabID);
        return null;
    }
}

async function fallbackSnapshotSave(tabID: string, snapshot: unknown[]): Promise<void> {
    await AppBindings.SaveProjectTabConversation(tabID, snapshot as any[]);
    syncStates.delete(tabID);
    // Re-read the canonical version/manifest when the backend supports it so
    // the next save starts from the version the fallback write committed.
    await refreshVersionedState(tabID);
}

async function saveVersioned(tabID: string, snapshot: unknown[]): Promise<void> {
    const bindings = versionedBindings();
    if (!bindings) {
        await AppBindings.SaveProjectTabConversation(tabID, snapshot as any[]);
        return;
    }
    let state = syncStates.get(tabID);
    if (!state && snapshot.length > 0) {
        await refreshVersionedState(tabID);
        state = syncStates.get(tabID);
    }
    if (snapshot.length === 0) {
        try {
            const response = await bindings.sync(tabID, state?.version ?? 0, [], [], true);
            if (response && !response.error) {
                const version = Number(response.version);
                syncStates.set(tabID, {
                    version: Number.isFinite(version) ? version : (state?.version ?? 0),
                    last: new Map(),
                });
                return;
            }
        } catch {
            // Fall through to the legacy clear binding.
        }
        await AppBindings.SaveProjectTabConversation(tabID, []);
        syncStates.delete(tabID);
        return;
    }
    const manifest = snapshotMessagesValid(snapshot);
    if (!manifest) {
        await fallbackSnapshotSave(tabID, snapshot);
        return;
    }
    const previous = state?.last ?? new Map<string, ShallowMessage>();
    const upserts: unknown[] = [];
    const nextLast = new Map<string, ShallowMessage>();
    for (let i = 0; i < snapshot.length; i += 1) {
        const id = manifest[i];
        const message = snapshot[i];
        const previousMessage = previous.get(id);
        if (previousMessage && sameSnapshotMessage(previousMessage, message)) {
            nextLast.set(id, previousMessage);
            continue;
        }
        upserts.push(message);
        const copy = cloneMessageForSync(message);
        if (copy) nextLast.set(id, copy);
    }
    let response: Record<string, unknown> | null = null;
    try {
        response = await bindings.sync(tabID, state?.version ?? 0, manifest, upserts, false);
    } catch {
        response = null;
    }
    if (response && response.ok && !response.conflict) {
        const version = Number(response.version);
        syncStates.set(tabID, {
            version: Number.isFinite(version) ? version : (state?.version ?? 0) + 1,
            last: nextLast,
        });
        return;
    }
    await fallbackSnapshotSave(tabID, snapshot);
}

function enqueueTabTask<T>(tabID: string, job: () => Promise<T>): Promise<T> {
    const previous = syncQueues.get(tabID) ?? Promise.resolve();
    const next = previous.catch(() => undefined).then(job);
    const settled = next.then(() => undefined, () => undefined);
    syncQueues.set(tabID, settled);
    void settled.finally(() => {
        if (syncQueues.get(tabID) === settled) syncQueues.delete(tabID);
    });
    return next;
}

function enqueueTabSync(tabID: string, job: () => Promise<void>): Promise<void> {
    return enqueueTabTask(tabID, job);
}

/** Load a tab transcript through the versioned binding when available. */
export function loadProjectTabConversation(tabID: string): Promise<unknown[]> {
    const bindings = versionedBindings();
    if (!bindings) {
        syncStates.delete(tabID);
        return Promise.resolve(AppBindings.LoadProjectTabConversation(tabID) as Promise<unknown[]>);
    }
    // Loads join the same per-tab queue as saves so a pending close flush
    // cannot race a reopen load and overwrite the acknowledged version.
    return enqueueTabTask(tabID, async () => {
        const messages = await refreshVersionedState(tabID);
        if (messages !== null) return messages;
        syncStates.delete(tabID);
        return await (AppBindings.LoadProjectTabConversation(tabID) as Promise<unknown[]>);
    });
}

/** Persist a tab transcript snapshot, sending only message deltas when supported. */
export function saveProjectTabConversation(tabID: string, history: unknown[]): Promise<void> {
    const snapshot = Array.isArray(history) ? history : [];
    const bindings = versionedBindings();
    if (!bindings) {
        // Keep the legacy path synchronous so existing timer-driven callers and
        // older generated runtimes see the same binding invocation shape.
        return AppBindings.SaveProjectTabConversation(tabID, snapshot as any[]);
    }
    return enqueueTabSync(tabID, () => saveVersioned(tabID, snapshot));
}
