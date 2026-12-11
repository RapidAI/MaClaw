import { useCallback, useEffect, useRef, useState } from "react";

/** How long the owner waits before it publishes a typed draft. */
const DRAFT_PUBLISH_DELAY_MS = 150;

export interface ComposerDraft {
    /** The published draft — what the owner knows about right now. */
    value: string;
    /** Bumped whenever the owner replaced the draft from the outside. */
    epoch: number;
    /** Queue the draft for a trailing publish (typing). */
    schedule: (next: string) => void;
    /** Replace the draft now; the composer drops its own text and follows it. */
    replace: (next: string) => void;
    /** Adopt an owner-side value unless it is the echo of our own draft. */
    adopt: (next: string) => void;
    /** Publish a queued draft right away. */
    flush: () => void;
}

/**
 * A composer draft that its owner publishes on a trailing tick.
 *
 * Keeping the draft in the owner made every keystroke expensive twice over:
 * the owner re-rendered (the assistant panel body is large — one keystroke
 * measured 8 panel commits and ~56 ms of React work), and React wrote the
 * owner's published value back into the textarea. That write-back lands after
 * the next keystroke on a slow machine, so the field gets a stale value and
 * characters are eaten.
 *
 * So the draft is split in two:
 *
 *  - the composer owns the text while the user types;
 *  - the owner learns about it on a trailing tick, so a burst of keystrokes
 *    costs one owner render instead of one per character.
 *
 * The owner mirrors the draft back (it persists the snapshot it was handed,
 * and the persisted value comes back as a prop). That mirror lags: it can
 * carry a value from before the last keystrokes. The owner therefore says
 * where the value came from — an echo of our own text, or a write it made on
 * its own — and only the latter may take the field. A bare string cannot say
 * that, and guessing from the text is how a lagging echo rolled the field
 * back and dropped the characters typed since it.
 *
 * `epoch` marks the writes that came from the outside (template insert,
 * history recall, tab switch), so the composer knows when to drop the text it
 * owns and follow the owner's again.
 */
export function useComposerDraft(initial: string, publishDelayMs = DRAFT_PUBLISH_DELAY_MS): ComposerDraft {
    const [value, setValue] = useState(initial);
    const [epoch, setEpoch] = useState(0);
    const pendingRef = useRef<string | null>(null);
    const syncedRef = useRef<string | null>(null);
    const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const clearTimer = useCallback(() => {
        if (timerRef.current === null) return;
        clearTimeout(timerRef.current);
        timerRef.current = null;
    }, []);

    const flush = useCallback(() => {
        clearTimer();
        const pending = pendingRef.current;
        pendingRef.current = null;
        if (pending === null) return;
        setValue(pending);
    }, [clearTimer]);

    const schedule = useCallback((next: string) => {
        pendingRef.current = next;
        // The owner persists exactly this text, so its echo is not an external
        // write and must not make the composer drop what the user typed.
        syncedRef.current = next;
        clearTimer();
        timerRef.current = setTimeout(flush, publishDelayMs);
    }, [clearTimer, flush, publishDelayMs]);

    const replace = useCallback((next: string) => {
        clearTimer();
        pendingRef.current = null;
        syncedRef.current = next;
        setValue(next);
        setEpoch(current => current + 1);
    }, [clearTimer]);

    const adopt = useCallback((next: string) => {
        // Only a write from the outside reaches this, so it owns the field:
        // the composer drops the text it owns and follows the owner.
        if (next === syncedRef.current) return;
        replace(next);
    }, [replace]);

    useEffect(() => () => clearTimer(), [clearTimer]);

    return { value, epoch, schedule, replace, adopt, flush };
}

/**
 * Tracks whether a draft holds any text, flipping as soon as the user types.
 *
 * The draft is published on a trailing tick, so reading "does the draft hold
 * text" from the published value would keep the send button disabled until
 * the tick lands. The gate flips on the keystroke instead, which costs one
 * owner render per message instead of one per character.
 */
export function useDraftTextGate(initial = ""): { hasText: boolean; note: (text: string) => void } {
    const hasTextRef = useRef(initial.trim().length > 0);
    const [hasText, setHasText] = useState(initial.trim().length > 0);
    const note = useCallback((text: string) => {
        const next = text.trim().length > 0;
        if (next === hasTextRef.current) return;
        hasTextRef.current = next;
        setHasText(next);
    }, []);
    return { hasText, note };
}
