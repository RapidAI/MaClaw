import { useEffect, useMemo, useRef, useState } from 'react';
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
};

/**
 * useSaidUnread keeps the "not looked at yet" state of the said channel.
 *
 * The marks live in localStorage, so a reminder that arrives while the app
 * is closed is still unseen on the next start. A profile that never had
 * marks takes its first batch as the baseline: without that, a fresh
 * install would shout about every note the Hub still keeps.
 */
export function useSaidUnread(params: SaidUnreadParams): SaidUnreadState {
    const { items, liveBots, visibleIds, scope, bots, lang, enabled, onNotify } = params;

    const [seen, setSeen] = useState<SaidSeen>(() => loadSaidSeen(scope).seen);
    const seenRef = useRef(seen);
    const storedRef = useRef<boolean>(loadSaidSeen(scope).stored);
    const scopeRef = useRef(scope);
    const baselinedRef = useRef(false);
    const notifiedRef = useRef<Set<string>>(new Set());
    const notifyRef = useRef(onNotify);
    notifyRef.current = onNotify;

    const visibleSet = useMemo(() => new Set(visibleIds), [visibleIds]);

    const unread = useMemo(() => {
        if (!enabled || !scope) return [] as SaidItem[];
        return saidUnread(items, seen, liveBots, visibleSet);
    }, [enabled, scope, items, seen, liveBots, visibleSet]);

    useEffect(() => {
        if (!enabled || !scope) return;
        if (scopeRef.current !== scope) {
            scopeRef.current = scope;
            const loaded = loadSaidSeen(scope);
            seenRef.current = loaded.seen;
            storedRef.current = loaded.stored;
            baselinedRef.current = false;
            notifiedRef.current = new Set();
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
                notifiedRef.current = new Set(items.map(item => item.id));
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
        if (fresh.length && notifyRef.current) {
            for (const item of fresh) notifiedRef.current.add(item.id);
            notifyRef.current(saidUnreadNotice(fresh, bots, lang));
        }
    }, [enabled, scope, items, liveBots, visibleSet, bots, lang]);

    return { counts: saidUnreadCounts(unread), total: unread.length, unread };
}
