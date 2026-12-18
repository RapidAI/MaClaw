// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    STARTUP_VIEW_BUBAO_WORKBENCH,
    STARTUP_VIEW_NEW_TASK,
    adoptStartupViewValue,
    applyStartupViewSnapshot,
    normalizeStartupView,
    publishStartupView,
    resetStartupViewSaveQueue,
} from './startupViewSetting';

afterEach(() => {
    resetStartupViewSaveQueue();
});

const settle = async () => {
    for (let i = 0; i < 4; i++) await Promise.resolve();
};

describe('startupViewSetting', () => {
    it('normalizes unknown and empty values to the default (new task)', () => {
        expect(normalizeStartupView(undefined)).toBe(STARTUP_VIEW_NEW_TASK);
        expect(normalizeStartupView('')).toBe(STARTUP_VIEW_NEW_TASK);
        expect(normalizeStartupView('bogus')).toBe(STARTUP_VIEW_NEW_TASK);
        expect(normalizeStartupView(' bubao_workbench ')).toBe(STARTUP_VIEW_BUBAO_WORKBENCH);
        expect(normalizeStartupView('NEW_TASK')).toBe(STARTUP_VIEW_NEW_TASK);
    });

    it('ignores snapshots that omit the field instead of resetting to the default', () => {
        expect(applyStartupViewSnapshot(undefined, null)).toBeNull();
        expect(applyStartupViewSnapshot('', null)).toBeNull();
        expect(applyStartupViewSnapshot(42, null)).toBeNull();
    });

    it('lets a matching snapshot clear the draft and blocks a fighting one', () => {
        const echo = applyStartupViewSnapshot(STARTUP_VIEW_BUBAO_WORKBENCH, STARTUP_VIEW_BUBAO_WORKBENCH);
        expect(echo).toEqual({ view: STARTUP_VIEW_BUBAO_WORKBENCH, clearDraft: true });
        // A draft the snapshot does not match is newer than it: ignore.
        expect(applyStartupViewSnapshot(STARTUP_VIEW_NEW_TASK, STARTUP_VIEW_BUBAO_WORKBENCH)).toBeNull();
        // A fresh snapshot without a draft applies.
        expect(applyStartupViewSnapshot(STARTUP_VIEW_NEW_TASK, null)).toEqual({
            view: STARTUP_VIEW_NEW_TASK,
            clearDraft: false,
        });
    });

    it('adopts a resolved value and clears only a confirmed draft', () => {
        const draft = { current: STARTUP_VIEW_BUBAO_WORKBENCH as string | null };
        const applied: string[] = [];
        expect(adoptStartupViewValue(STARTUP_VIEW_BUBAO_WORKBENCH, draft, true, (v) => applied.push(v))).toBe(true);
        expect(applied).toEqual([STARTUP_VIEW_BUBAO_WORKBENCH]);
        expect(draft.current).toBeNull();
    });

    it('shows the choice at once and reverts to the stored value when the save failed', async () => {
        const setView = vi.fn();
        let rejectSave: ((err: unknown) => void) | undefined;
        const save = vi.fn(() => new Promise<void>((_resolve, reject) => {
            rejectSave = reject;
        }));
        const draft = { current: null as string | null };
        publishStartupView(STARTUP_VIEW_BUBAO_WORKBENCH, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        expect(setView).toHaveBeenCalledWith(STARTUP_VIEW_BUBAO_WORKBENCH);
        expect(save).toHaveBeenCalledWith(STARTUP_VIEW_BUBAO_WORKBENCH);
        expect(draft.current).toBe(STARTUP_VIEW_BUBAO_WORKBENCH);

        rejectSave!(new Error('offline'));
        await settle();

        expect(setView).toHaveBeenLastCalledWith(STARTUP_VIEW_NEW_TASK);
        expect(draft.current).toBeNull();
    });

    it('writes in click order and never reverts the card to an older value', async () => {
        const setView = vi.fn();
        const saves: string[] = [];
        let releaseFirst: (() => void) | undefined;
        const save = vi.fn((view: string) => new Promise<void>((resolve) => {
            saves.push(view);
            if (saves.length === 1) releaseFirst = resolve;
            else resolve();
        }));
        const draft = { current: null as string | null };
        publishStartupView(STARTUP_VIEW_BUBAO_WORKBENCH, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        publishStartupView(STARTUP_VIEW_NEW_TASK, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        releaseFirst?.();
        await settle();

        // Both writes land in click order, so the stored value ends on the
        // newest click; the card is never moved back to the older choice.
        // The draft survives a successful save — the config echo clears it.
        expect(saves).toEqual([STARTUP_VIEW_BUBAO_WORKBENCH, STARTUP_VIEW_NEW_TASK]);
        expect(setView).toHaveBeenLastCalledWith(STARTUP_VIEW_NEW_TASK);
        expect(draft.current).toBe(STARTUP_VIEW_NEW_TASK);
    });

    it('skips a queued click that a newer one superseded before its turn', async () => {
        const setView = vi.fn();
        const saves: string[] = [];
        let releaseHold: (() => void) | undefined;
        let releaseFirst: (() => void) | undefined;
        const save = vi.fn((view: string) => new Promise<void>((resolve) => {
            saves.push(view);
            if (saves.length === 1) releaseHold = resolve;
            else if (saves.length === 2) releaseFirst = resolve;
            else resolve();
        }));
        const draft = { current: null as string | null };
        // Click A occupies the queue; B queues behind it; C supersedes B
        // before B's turn, so B must not write.
        publishStartupView(STARTUP_VIEW_BUBAO_WORKBENCH, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        publishStartupView(STARTUP_VIEW_NEW_TASK, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        publishStartupView(STARTUP_VIEW_BUBAO_WORKBENCH, draft, setView, save, async () => STARTUP_VIEW_NEW_TASK);
        releaseHold?.();
        releaseFirst?.();
        // The queue drains across several promise hops (resolve → attempt
        // guard → next attempt). Wait until no new save starts.
        for (let round = 0; round < 20 && saves.length < 2; round++) {
            await settle();
        }
        await settle();

        // B never wrote: its turn saw C's newer attempt. The stored saves are
        // A and C; the draft follows the newest click until its config echo.
        expect(saves).toEqual([STARTUP_VIEW_BUBAO_WORKBENCH, STARTUP_VIEW_BUBAO_WORKBENCH]);
        expect(draft.current).toBe(STARTUP_VIEW_BUBAO_WORKBENCH);
    });
});
