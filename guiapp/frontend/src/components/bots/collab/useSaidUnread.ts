import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { BotRef, SaidItem } from './botCollab';
import {
    loadSaidSeen,
    saidSeenAdvance,
    saidSeenEqual,
    saidUnread,
    saidUnreadCounts,
    saidUnreadNotice,
    saveSaidSeen,
    type SaidSeen,
} from './saidUnread';

/** Two toasts closer than this become one. */
export const SAID_UNREAD_TOAST_GAP_MS = 30_000;

/** How many said ids are remembered as already reported. */
const SAID_NOTIFIED_MAX = 500;

export type SaidUnreadState = {
    counts: Record<string, number>;
    total: number;
    unread: SaidItem[];
};

export type SaidUnreadParams = {
    items: SaidItem[];
    liveBots: string[];
    /** Ids of the says the open chat shows right now. */
    visibleIds: string[];
    /** The account the marks belong to. */
    scope: string;
    bots: BotRef[];
    lang: string;
    enabled: boolean;
    /** Called once per batch of newly unseen says. */
    onNotify?: (message: string) => void;
    /** Minimum gap between two toasts. */
    toastGapMs?: number;
};

/**
 * useSaidUnread keeps the "not looked at yet" state of the said channel.
 *
 * The marks live in localStorage, so a reminder that arrives while the app
 * is closed is still unseen on the next start. A profile that never had
 * marks takes its first batch as the baseline: without that, a fresh
 * install would shout about every note the Hub still keeps.
 *
 * The toast is merged, not repeated: the bots talk every few seconds and
 * the poll runs every five, so one toast per poll would be a wall of
 * noise — which is the same as having no outlet at all. The toast carries
 * the current unseen count, so it agrees with the badge on the row.
 */
export function useSaidUnread(params: SaidUnreadParams): SaidUnreadState {
    const { items, liveBots, visibleIds, scope, bots, lang, enabled, onNotify } = params;
    const toastGapMs = params.toastGapMs ?? SAID_UNREAD_TOAST_GAP_MS;

    const [seen, setSeen] = useState<SaidSeen>(() => loadSaidSeen(scope).seen);
    const seenRef = useRef(seen);
    const storedRef = useRef<boolean>(loadSaidSeen(scope).stored);
    const scopeRef = useRef(scope);
    const baselinedRef = useRef(false);
    const notifiedRef = useRef<Set<string>>(new Set());
    const pendingRef = useRef<SaidItem[]>([]);
    const lastToastRef = useRef(0);
    const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    const notifyRef = useRef(onNotify);
    notifyRef.current = onNotify;
    const botsRef = useRef(bots);
    botsRef.current = bots;
    const langRef = useRef(lang);
    langRef.current = lang;

    const visibleSet = useMemo(() => new Set(visibleIds), [visibleIds]);

    const unread = useMemo(() => {
        if (!enabled || !scope) return [] as SaidItem[];
        return saidUnread(items, seen, liveBots, visibleSet);
    }, [enabled, scope, items, seen, liveBots, visibleSet]);

    // The toast counts what is unseen right now, so it never says less
    // than the badge on the row says.
    const unreadRef = useRef(unread);
    useEffect(() => {
        unreadRef.current = unread;
    }, [unread]);

    // One toast carries everything that piled up since the last one.
    const flush = useCallback(() => {
        if (timerRef.current) {
            clearTimeout(timerRef.current);
            timerRef.current = undefined;
        }
        if (!pendingRef.current.length) return;
        pendingRef.current = [];
        lastToastRef.current = Date.now();
        const notice = saidUnreadNotice(unreadRef.current, botsRef.current, langRef.current);
        if (notice) notifyRef.current?.(notice);
    }, []);

    useEffect(() => () => {
        if (timerRef.current) clearTimeout(timerRef.current);
    }, []);

    useEffect(() => {
        if (!enabled || !scope) return;
        if (scopeRef.current !== scope) {
            scopeRef.current = scope;
            const loaded = loadSaidSeen(scope);
            seenRef.current = loaded.seen;
            storedRef.current = loaded.stored;
            baselinedRef.current = false;
            notifiedRef.current = new Set();
            pendingRef.current = [];
            setSeen(loaded.seen);
            return;
        }
        if (!items.length) return;
        // The first batch of a profile that never had marks cannot be told
        // apart from history: take it as the baseline, do not shout about it.
        if (!baselinedRef.current) {
            baselinedRef.current = true;
            if (!storedRef.current) {
                const baseline = saidSeenAdvance({}, items);
                seenRef.current = baseline;
                setSeen(baseline);
                saveSaidSeen(scope, baseline);
                rememberNotified(notifiedRef.current, items.map(item => item.id));
                return;
            }
        }
        // What is on screen is seen now.
        const visibleItems = items.filter(item => visibleSet.has(item.id));
        const advanced = saidSeenAdvance(seenRef.current, visibleItems);
        if (!saidSeenEqual(advanced, seenRef.current)) {
            seenRef.current = advanced;
            setSeen(advanced);
            saveSaidSeen(scope, advanced);
        }
        const fresh = saidUnread(items, seenRef.current, liveBots, visibleSet)
            .filter(item => !notifiedRef.current.has(item.id));
        if (!fresh.length) return;
        rememberNotified(notifiedRef.current, fresh.map(item => item.id));
        pendingRef.current = pendingRef.current.concat(fresh);
        const wait = toastGapMs - (Date.now() - lastToastRef.current);
        if (wait <= 0) {
            flush();
            return;
        }
        if (!timerRef.current) {
            timerRef.current = setTimeout(flush, wait);
        }
    }, [enabled, scope, items, liveBots, visibleSet, bots, lang, toastGapMs, flush]);

    return { counts: saidUnreadCounts(unread), total: unread.length, unread };
}

// rememberNotified keeps the ids that were already reported. The set is
// bounded: a session that runs for days would otherwise grow it without
// end, and an id that falls out cannot come back — a say stays below its
// bot's mark once it was reported.
function rememberNotified(set: Set<string>, ids: string[]): void {
    for (const id of ids) set.add(id);
    while (set.size > SAID_NOTIFIED_MAX) {
        const oldest = set.values().next();
        if (oldest.done) break;
        set.delete(oldest.value);
    }
}
