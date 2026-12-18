import {
    claimSerialAttempt,
    createSerialQueue,
    enqueueSerial,
    markSerialAttemptStarted,
    resetSerialQueue,
} from "../ai/assistantFonts";

/**
 * 设置 → UI 设置 →「启动界面」. Picks the surface the app opens on: the
 * new-task creation page (the default) or the Bubao workbench cover. The
 * config field (`startup_view`) is the durable source; unknown or missing
 * values keep the default, so an omitted field never flips a stored choice.
 */
export const STARTUP_VIEW_NEW_TASK = "new_task";
export const STARTUP_VIEW_BUBAO_WORKBENCH = "bubao_workbench";

/** One in-flight patch. Overlapping saves can commit in either order, so a
 * fast older click must not be written after the value now shown. */
export const startupViewSaveQueue = createSerialQueue();

export function resetStartupViewSaveQueue() {
    resetSerialQueue(startupViewSaveQueue);
}

/** Canonical id for a stored value; anything else keeps the default. */
export function normalizeStartupView(value: unknown): string {
    const id = String(value ?? "").trim().toLowerCase();
    if (id === STARTUP_VIEW_NEW_TASK) return STARTUP_VIEW_NEW_TASK;
    if (id === STARTUP_VIEW_BUBAO_WORKBENCH) return STARTUP_VIEW_BUBAO_WORKBENCH;
    return STARTUP_VIEW_NEW_TASK;
}

/**
 * A config snapshot applies only when it does not fight the value the card
 * has already shown. A matching draft is the save echoing back. Any other
 * snapshot while a draft is set is older and is ignored. A missing key is not
 * "reset to default": the stored choice must survive a snapshot that omits
 * the field.
 */
export function applyStartupViewSnapshot(
    incoming: unknown,
    draft: string | null,
): { view: string; clearDraft: boolean } | null {
    if (typeof incoming !== "string" || incoming.trim() === "") return null;
    const view = normalizeStartupView(incoming);
    if (draft != null && normalizeStartupView(draft) !== view) return null;
    return { view, clearDraft: draft != null };
}

/**
 * Drop the draft only for the echo of a save that has already been sent.
 * A matching snapshot that arrives before that send is still the previous value.
 */
function startupViewEchoClearsDraft(view: string, draft: string | null, newestHasStarted: boolean): boolean {
    return draft != null && normalizeStartupView(draft) === view && newestHasStarted;
}

/**
 * Apply one resolved value (startup payload, config echo, live snapshot):
 * clear a confirmed draft and move state. Returns whether the value was
 * adopted; the caller bumps its read epoch only then.
 */
export function adoptStartupViewValue(
    incoming: unknown,
    draftRef: { current: string | null },
    newestHasStarted: boolean,
    apply: (view: string) => void,
): boolean {
    const adopted = applyStartupViewSnapshot(incoming, draftRef.current);
    if (!adopted) return false;
    if (startupViewEchoClearsDraft(adopted.view, draftRef.current, newestHasStarted)) {
        draftRef.current = null;
    }
    apply(adopted.view);
    return true;
}

/**
 * Show the choice immediately and persist it after any save already in flight.
 * A queued attempt whose value is no longer the one on screen does not write.
 * The draft stays until the config echo of the save that was actually sent.
 */
export function publishStartupView(
    view: string,
    draftRef: { current: string | null } | undefined,
    setView: ((view: string) => void) | undefined,
    save: (view: string) => Promise<void>,
    readStored: () => Promise<string>,
): void {
    const canonical = normalizeStartupView(view);
    if (draftRef) draftRef.current = canonical;
    setView?.(canonical);
    const queue = startupViewSaveQueue;
    const attempt = claimSerialAttempt(queue);
    enqueueSerial(queue, () => {
        if (queue.attempt !== attempt) return;
        markSerialAttemptStarted(queue, attempt);
        return save(canonical).then(() => {
            if (queue.attempt !== attempt) return;
        }, () => {
            if (queue.attempt !== attempt) return;
            return readStored().then((stored) => {
                if (queue.attempt !== attempt) return;
                const resolved = normalizeStartupView(stored);
                if (draftRef && draftRef.current === canonical) draftRef.current = null;
                if (resolved !== canonical) setView?.(resolved);
            }, () => {
                if (queue.attempt !== attempt) return;
                if (draftRef?.current === canonical) draftRef.current = null;
            });
        });
    });
}
