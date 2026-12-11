import { describe, expect, it, vi, beforeEach } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import type { SaidItem } from './botCollab';
import {
    loadSaidSeen,
    saidSeenAdvance,
    saidSeenEqual,
    saidUnread,
    saidUnreadCounts,
    saidUnreadNotice,
    saveSaidSeen,
    SAID_UNREAD_STORAGE_KEY,
} from './saidUnread';
import { useSaidUnread } from './useSaidUnread';

const bots = [{ id: 'm', title: '主管', primary: true }, { id: 'a', title: '小A' }];

// The stamps are taken once: a say that moves with every render would make
// the "already seen" mark chase its own tail.
const T_OLD = Date.now() - 600_000;
const T_NEW = Date.now() - 60_000;
const T_STALE = Date.now() - 8 * 24 * 3600 * 1000;

const say = (id: string, from: string, at: number, extra: Partial<SaidItem> = {}): SaidItem =>
    ({ id, from, target: 'human', kind: 'say', text: '提醒', created_at: new Date(at).toISOString(), ...extra } as SaidItem);

const OLD = say('n1', 'a', T_OLD);
const NEW = say('n2', 'a', T_NEW);

describe('saidUnread', () => {
    it('keeps out a say the open chat already shows', () => {
        const open = saidUnread([NEW], {}, ['m', 'a'], new Set([NEW.id]));
        expect(open).toEqual([]);
        const closed = saidUnread([NEW], {}, ['m', 'a'], new Set());
        expect(closed.map(i => i.id)).toEqual([NEW.id]);
    });

    it('keeps out a say the bot already showed before', () => {
        const seen = { a: T_NEW };
        expect(saidUnread([NEW], seen, ['m', 'a'], new Set())).toEqual([]);
    });

    it('drops a say from a bot that no longer exists', () => {
        const gone = say('n3', 'gone', T_NEW);
        expect(saidUnread([gone], {}, ['m', 'a'], new Set())).toEqual([]);
    });

    it('drops a say that is not addressed to the person', () => {
        const room = say('n4', 'a', T_NEW, { kind: 'room' });
        const toBot = say('n5', 'a', T_NEW, { target: 'm' });
        expect(saidUnread([room, toBot], {}, ['m', 'a'], new Set())).toEqual([]);
    });

    it('does not count a process note as something to read', () => {
        // A bot working emits a process note every few seconds. They are
        // narration, not messages: counting them turns the badge and the
        // toast into a wall of progress lines.
        const process = say('n7', 'a', T_NEW, { message_kind: 'process' });
        expect(saidUnread([process], {}, ['m', 'a'], new Set())).toEqual([]);
        // A real message from the same bot still counts.
        const real = say('n8', 'a', T_NEW);
        expect(saidUnread([real], {}, ['m', 'a'], new Set()).map(i => i.id)).toEqual([real.id]);
    });

    it('drops a say older than a week', () => {
        const old = say('n6', 'a', T_STALE);
        expect(saidUnread([old], {}, ['m', 'a'], new Set())).toEqual([]);
    });

    it('counts the unseen says per bot', () => {
        const items = [say('a1', 'a', T_NEW), say('a2', 'a', T_OLD), say('m1', 'm', T_OLD)];
        const open = saidUnread(items, {}, ['m', 'a'], new Set());
        expect(saidUnreadCounts(open)).toEqual({ a: 2, m: 1 });
    });

    it('names the bot and the count in the notice', () => {
        const items = [say('a1', 'a', T_NEW), say('a2', 'a', T_OLD)];
        const open = saidUnread(items, {}, ['m', 'a'], new Set());
        expect(saidUnreadNotice(open, bots, 'zh-Hans')).toContain('小A');
        expect(saidUnreadNotice(open, bots, 'zh-Hans')).toContain('2');
        expect(saidUnreadNotice(open, bots, 'en')).toContain('2 new messages');
        expect(saidUnreadNotice([], bots, 'zh-Hans')).toBe('');
    });

    it('says when one of the new messages waits for the person', () => {
        const item = say('a1', 'a', T_NEW, { message_kind: 'needs_user' });
        const open = saidUnread([item], {}, ['m', 'a'], new Set());
        expect(saidUnreadNotice(open, bots, 'zh-Hans')).toContain('等你回复');
    });

    it('a mark only moves forward', () => {
        const ahead = saidSeenAdvance({}, [OLD]);
        expect(ahead.a).toBe(T_OLD);
        const behind = saidSeenAdvance(ahead, [say('x', 'a', T_OLD - 1000)]);
        expect(behind.a).toBe(T_OLD);
        expect(saidSeenEqual(ahead, behind)).toBe(true);
        expect(saidSeenEqual(ahead, { a: T_OLD + 1 })).toBe(false);
    });

    it('the marks survive a reload', () => {
        const store = new Map<string, string>();
        const fake = {
            getItem: (key: string) => store.get(key) ?? null,
            setItem: (key: string, value: string) => { store.set(key, value); },
            removeItem: (key: string) => { store.delete(key); },
            clear: () => { store.clear(); },
            key: (index: number) => Array.from(store.keys())[index] ?? null,
            get length() { return store.size; },
        } as unknown as Storage;
        expect(loadSaidSeen('u1', fake)).toEqual({ seen: {}, stored: false });
        saveSaidSeen('u1', { a: 1234 }, fake);
        expect(loadSaidSeen('u1', fake)).toEqual({ seen: { a: 1234 }, stored: true });
        expect(store.has(`${SAID_UNREAD_STORAGE_KEY}:u1`)).toBe(true);
        // Another account keeps its own marks.
        expect(loadSaidSeen('u2', fake)).toEqual({ seen: {}, stored: false });
    });
});

describe('useSaidUnread', () => {
    beforeEach(() => {
        localStorage.clear();
    });

    it('takes the first batch of a fresh profile as the baseline and stays quiet', () => {
        const notify = vi.fn();
        const { result } = renderHook(() => useSaidUnread({
            items: [OLD],
            liveBots: ['m', 'a'],
            visibleIds: [],
            scope: 'u1',
            bots,
            lang: 'zh-Hans',
            enabled: true,
            onNotify: notify,
        }));
        expect(notify).not.toHaveBeenCalled();
        expect(result.current.total).toBe(0);
    });

    it('raises one toast for a say that arrives after the baseline', () => {
        const notify = vi.fn();
        const props = {
            liveBots: ['m', 'a'],
            visibleIds: [] as string[],
            scope: 'u1',
            bots,
            lang: 'zh-Hans',
            enabled: true,
            onNotify: notify,
        };
        const { result, rerender } = renderHook(
            ({ items }: { items: SaidItem[] }) => useSaidUnread({ ...props, items }),
            { initialProps: { items: [OLD] as SaidItem[] } },
        );
        expect(notify).not.toHaveBeenCalled();
        act(() => {
            rerender({ items: [OLD, NEW] });
        });
        expect(notify).toHaveBeenCalledTimes(1);
        expect(String(notify.mock.calls[0]?.[0] || '')).toContain('小A');
        expect(result.current.counts.a).toBe(1);
    });

    it('does not shout again about a say the open chat already shows', () => {
        const notify = vi.fn();
        const props = {
            liveBots: ['m', 'a'],
            scope: 'u1',
            bots,
            lang: 'zh-Hans',
            enabled: true,
            onNotify: notify,
        };
        const { rerender } = renderHook(
            ({ items, visibleIds }: { items: SaidItem[]; visibleIds: string[] }) => useSaidUnread({ ...props, items, visibleIds }),
            { initialProps: { items: [OLD] as SaidItem[], visibleIds: [] as string[] } },
        );
        act(() => {
            rerender({ items: [OLD, NEW], visibleIds: [NEW.id] });
        });
        expect(notify).not.toHaveBeenCalled();
    });

    it('a say that arrived while the app was closed is unseen on the next start', () => {
        // The previous session read the old say and closed the app.
        saveSaidSeen('u1', { a: T_OLD });
        const notify = vi.fn();
        const { result } = renderHook(() => useSaidUnread({
            items: [OLD, NEW],
            liveBots: ['m', 'a'],
            visibleIds: [],
            scope: 'u1',
            bots,
            lang: 'zh-Hans',
            enabled: true,
            onNotify: notify,
        }));
        expect(notify).toHaveBeenCalledTimes(1);
        expect(result.current.counts.a).toBe(1);
    });

    it('merges two batches into one toast', async () => {
        const notify = vi.fn();
        const props = {
            liveBots: ['m', 'a'],
            visibleIds: [] as string[],
            scope: 'u1',
            bots,
            lang: 'zh-Hans',
            enabled: true,
            onNotify: notify,
            toastGapMs: 30,
        };
        const { rerender } = renderHook(
            ({ items }: { items: SaidItem[] }) => useSaidUnread({ ...props, items }),
            { initialProps: { items: [OLD] as SaidItem[] } },
        );
        act(() => { rerender({ items: [OLD, NEW] }); });
        expect(notify).toHaveBeenCalledTimes(1);

        // The next batch lands inside the gap: no second toast yet.
        const newer = say('n3', 'a', T_NEW + 1000);
        act(() => { rerender({ items: [OLD, NEW, newer] }); });
        expect(notify).toHaveBeenCalledTimes(1);

        // After the gap the toast carries what piled up, and its count is
        // the one the row badge shows.
        await act(async () => { await new Promise(resolve => setTimeout(resolve, 90)); });
        expect(notify).toHaveBeenCalledTimes(2);
        expect(String(notify.mock.calls[1]?.[0] || '')).toContain('2');
    });
});
