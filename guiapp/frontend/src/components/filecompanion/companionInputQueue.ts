import { useCallback, useRef, useState } from "react";

/**
 * Pre-input queue for the file companion.
 *
 * A reader can type the next question while the agent is still answering the
 * previous one. The line waits here and goes out as the next turn of the same
 * file. The queue is per file: a tab keeps its own waiting lines, exactly
 * like the tab keeps its own draft.
 */
export interface CompanionQueuedInput {
    id: string;
    /** The file this line belongs to. A web tab uses its url as the path. */
    path: string;
    text: string;
    createdAt: number;
    /**
     * The passage the reader had selected when the line was queued. The
     * question is about that passage, so a later selection in the document
     * must not rewrite what the line meant.
     */
    selection?: string;
    selectionStart?: number;
}

let queueCounter = 0;

/** Visible for testing — reset the counter between test runs. */
export function _resetCompanionInputQueueCounter(): void {
    queueCounter = 0;
}

export function nextCompanionQueueID(): string {
    queueCounter += 1;
    // A timestamp plus a counter can repeat after a renderer restart, and the
    // id is the row key. Add per-entry entropy and keep the readable prefix.
    const entropy = typeof crypto !== "undefined" && typeof crypto.randomUUID === "function"
        ? crypto.randomUUID()
        : Math.random().toString(36).slice(2);
    return `companion-q-${Date.now()}-${queueCounter}-${entropy}`;
}

/** A blank line is not a question. It is refused instead of queued. */
export function enqueueCompanionInput(
    queue: readonly CompanionQueuedInput[],
    path: string,
    text: string,
    options?: { now?: number; selection?: string; selectionStart?: number },
): { queue: CompanionQueuedInput[]; entry: CompanionQueuedInput | null } {
    const trimmed = (text ?? "").trim();
    const target = (path ?? "").trim();
    if (!trimmed || !target) return { queue: [...queue], entry: null };
    const entry: CompanionQueuedInput = {
        id: nextCompanionQueueID(),
        path: target,
        text: trimmed,
        createdAt: options?.now ?? Date.now(),
        selection: options?.selection,
        selectionStart: options?.selectionStart,
    };
    return { queue: [...queue, entry], entry };
}

export function removeCompanionQueuedInput(
    queue: readonly CompanionQueuedInput[],
    id: string,
): { queue: CompanionQueuedInput[]; removed: CompanionQueuedInput | null } {
    const removed = queue.find((entry) => entry.id === id) ?? null;
    if (!removed) return { queue: [...queue], removed: null };
    return { queue: queue.filter((entry) => entry.id !== id), removed };
}

/**
 * Reword one waiting line in place. The line keeps its id, its place in the
 * queue and the passage it was written about — only the words change. A blank
 * rewording is not an edit: the caller sees `null` and the line stands.
 */
export function updateCompanionQueuedInputText(
    queue: readonly CompanionQueuedInput[],
    id: string,
    text: string,
): { queue: CompanionQueuedInput[]; updated: CompanionQueuedInput | null } {
    const index = queue.findIndex((entry) => entry.id === id);
    if (index < 0) return { queue: [...queue], updated: null };
    const trimmed = (text ?? "").trim();
    if (!trimmed || trimmed === queue[index].text) return { queue: [...queue], updated: null };
    const next = [...queue];
    next[index] = { ...next[index], text: trimmed };
    return { queue: next, updated: next[index] };
}

/**
 * Take the oldest waiting line of one file. The line leaves the queue here:
 * a turn that is refused puts it back at the head.
 */
export function takeCompanionQueuedInput(
    queue: readonly CompanionQueuedInput[],
    path: string,
): { queue: CompanionQueuedInput[]; entry: CompanionQueuedInput | null } {
    const index = queue.findIndex((entry) => entry.path === path);
    if (index < 0) return { queue: [...queue], entry: null };
    const entry = queue[index];
    return { queue: queue.filter((item) => item.id !== entry.id), entry };
}

/** Put a taken line back at the head of its file. */
export function restoreCompanionQueuedInput(
    queue: readonly CompanionQueuedInput[],
    entry: CompanionQueuedInput,
): CompanionQueuedInput[] {
    const index = queue.findIndex((item) => item.path === entry.path);
    if (index < 0) return [entry, ...queue];
    const next = [...queue];
    next.splice(index, 0, entry);
    return next;
}

/** The waiting lines of one file, oldest first. */
export function companionQueuedInputsFor(
    queue: readonly CompanionQueuedInput[],
    path: string,
): CompanionQueuedInput[] {
    return queue.filter((entry) => entry.path === path);
}

/** A short preview for the queue row. */
export function companionQueuedInputPreview(text: string, limit = 80): string {
    const value = (text ?? "").trim();
    if (value.length <= limit) return value;
    return `${value.slice(0, limit)}…`;
}

export interface CompanionInputQueue {
    entries: readonly CompanionQueuedInput[];
    forPath: (path: string) => CompanionQueuedInput[];
    enqueue: (path: string, text: string, options?: { selection?: string; selectionStart?: number }) => CompanionQueuedInput | null;
    remove: (id: string) => boolean;
    updateText: (id: string, text: string) => boolean;
    takeHead: (path: string) => CompanionQueuedInput | null;
    restoreHead: (entry: CompanionQueuedInput) => void;
}

/**
 * The waiting lines of every open file. The state lives in this hook so the
 * window only has to hand a path and a line to it.
 */
export function useCompanionInputQueue(): CompanionInputQueue {
    const [entries, setEntries] = useState<CompanionQueuedInput[]>([]);
    const entriesRef = useRef<CompanionQueuedInput[]>(entries);
    const commit = useCallback((next: CompanionQueuedInput[]) => {
        entriesRef.current = next;
        setEntries(next);
    }, []);

    const forPath = useCallback((path: string) => companionQueuedInputsFor(entriesRef.current, path), []);

    const enqueue = useCallback((path: string, text: string, options?: { selection?: string; selectionStart?: number }) => {
        const result = enqueueCompanionInput(entriesRef.current, path, text, options);
        if (!result.entry) return null;
        commit(result.queue);
        return result.entry;
    }, [commit]);

    const remove = useCallback((id: string) => {
        const result = removeCompanionQueuedInput(entriesRef.current, id);
        if (!result.removed) return false;
        commit(result.queue);
        return true;
    }, [commit]);

    const updateText = useCallback((id: string, text: string) => {
        const result = updateCompanionQueuedInputText(entriesRef.current, id, text);
        if (!result.updated) return false;
        commit(result.queue);
        return true;
    }, [commit]);

    const takeHead = useCallback((path: string) => {
        const result = takeCompanionQueuedInput(entriesRef.current, path);
        if (!result.entry) return null;
        commit(result.queue);
        return result.entry;
    }, [commit]);

    const restoreHead = useCallback((entry: CompanionQueuedInput) => {
        commit(restoreCompanionQueuedInput(entriesRef.current, entry));
    }, [commit]);

    return { entries, forPath, enqueue, remove, updateText, takeHead, restoreHead };
}
