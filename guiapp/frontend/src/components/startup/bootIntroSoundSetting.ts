import {
    claimSerialAttempt,
    createSerialQueue,
    enqueueSerial,
    markSerialAttemptStarted,
    resetSerialQueue,
} from "../ai/assistantFonts";

/**
 * 设置 → UI 设置 →「开机视频声音」. The startup brand clip plays its sound
 * by default; an explicit off starts every pass muted. The pre-React static
 * splash in index.html cannot await a binding call before the clip starts, so
 * the choice is mirrored to localStorage and the static script reads that.
 * The config field (`boot_intro_sound_enabled`) stays the durable source; the
 * mirror is a cache the splash can read synchronously.
 */
export const BOOT_INTRO_SOUND_STORAGE_KEY = "maclaw:boot-intro-sound";

/** One in-flight patch. Overlapping saves can commit in either order, so a
 * fast older click must not be written after the value now shown. */
export const bootIntroSoundSaveQueue = createSerialQueue();

export function resetBootIntroSoundSaveQueue() {
    resetSerialQueue(bootIntroSoundSaveQueue);
}

/** Sync read for the video start paths (React play + static-script parity). */
export function bootIntroSoundOff(): boolean {
    try {
        return window.localStorage.getItem(BOOT_INTRO_SOUND_STORAGE_KEY) === "off";
    } catch {
        return false;
    }
}

/** Mirror one resolved value for the static splash's synchronous read. */
export function mirrorBootIntroSoundToStorage(enabled: boolean): void {
    try {
        if (enabled) window.localStorage.removeItem(BOOT_INTRO_SOUND_STORAGE_KEY);
        else window.localStorage.setItem(BOOT_INTRO_SOUND_STORAGE_KEY, "off");
    } catch {
        // A blocked storage keeps the config field authoritative; the splash
        // falls back to the audible default.
    }
}

/**
 * A config snapshot applies only when it does not fight the value the switch
 * has already shown. A matching draft is the save echoing back. Any other
 * snapshot while a draft is set is older and is ignored. A missing key is not
 * "turn it back on": the stored default is on, and an omitted field must not
 * flip a switch the user just turned off.
 */
export function applyBootIntroSoundSnapshot(
    incoming: unknown,
    draft: boolean | null,
): { enabled: boolean; clearDraft: boolean } | null {
    if (typeof incoming !== "boolean") return null;
    if (draft != null && draft !== incoming) return null;
    return { enabled: incoming, clearDraft: draft === incoming };
}

/**
 * Drop the draft only for the echo of a save that has already been sent.
 * A matching snapshot that arrives before that send is still the previous value.
 */
function bootIntroSoundEchoClearsDraft(enabled: boolean, draft: boolean | null, newestHasStarted: boolean): boolean {
    return draft === enabled && newestHasStarted;
}

/**
 * Apply one resolved value (startup payload, config echo, live snapshot) to
 * the switch: clear a confirmed draft, move state, and mirror to localStorage
 * for the next boot's static splash. Returns whether the value was adopted;
 * the caller bumps its read epoch only then.
 */
export function adoptBootIntroSoundValue(
    incoming: unknown,
    draftRef: { current: boolean | null },
    newestHasStarted: boolean,
    apply: (enabled: boolean) => void,
): boolean {
    const adopted = applyBootIntroSoundSnapshot(incoming, draftRef.current);
    if (!adopted) return false;
    if (bootIntroSoundEchoClearsDraft(adopted.enabled, draftRef.current, newestHasStarted)) {
        draftRef.current = null;
    }
    mirrorBootIntroSoundToStorage(adopted.enabled);
    apply(adopted.enabled);
    return true;
}

/**
 * Show the choice immediately and persist it after any save already in flight.
 * A queued attempt whose value is no longer the one on screen does not write.
 * The draft stays until the config echo of the save that was actually sent.
 * The localStorage mirror follows the on-screen value at once: the next boot
 * must honor what the user sees, not what a debounced backend write reached.
 */
export function publishBootIntroSound(
    enabled: boolean,
    draftRef: { current: boolean | null } | undefined,
    setEnabled: ((enabled: boolean) => void) | undefined,
    save: (enabled: boolean) => Promise<void>,
    readStored: () => Promise<boolean>,
): void {
    if (draftRef) draftRef.current = enabled;
    setEnabled?.(enabled);
    mirrorBootIntroSoundToStorage(enabled);
    const queue = bootIntroSoundSaveQueue;
    const attempt = claimSerialAttempt(queue);
    enqueueSerial(queue, () => {
        if (queue.attempt !== attempt) return;
        markSerialAttemptStarted(queue, attempt);
        return save(enabled).then(() => {
            if (queue.attempt !== attempt) return;
        }, () => {
            if (queue.attempt !== attempt) return;
            return readStored().then((stored) => {
                if (queue.attempt !== attempt) return;
                const on = stored !== false;
                if (draftRef && draftRef.current === enabled) draftRef.current = null;
                mirrorBootIntroSoundToStorage(on);
                if (on !== enabled) setEnabled?.(on);
            }, () => {
                if (queue.attempt !== attempt) return;
                if (draftRef?.current === enabled) draftRef.current = null;
            });
        });
    });
}
