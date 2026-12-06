// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const listPlugins = vi.hoisted(() => vi.fn());
const eventsOn = vi.hoisted(() => vi.fn());

vi.mock('../../../wailsjs/go/main/App', () => ({
    ListGoPlugins: (...args: unknown[]) => listPlugins(...args),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: (name: string, fn: () => void) => eventsOn(name, fn),
}));

import { useRunningPluginPreviews } from './pluginPreview';

const running = {
    name: 'hello',
    status: 'running',
    ui_enabled: true,
    ui_title: 'Hello',
    ui_port: 43124,
    pid: 7,
};

const mounted = [{ name: 'hello', title: 'Hello', port: 43124, pid: 7 }];

function deferred<T>() {
    let resolve: (value: T) => void = () => {};
    const promise = new Promise<T>(r => {
        resolve = r;
    });
    return { promise, resolve: (value: T) => resolve(value) };
}

beforeEach(() => {
    listPlugins.mockReset();
    eventsOn.mockReset();
    eventsOn.mockImplementation(() => () => {});
});

describe('useRunningPluginPreviews', () => {
    it('ignores an older list that finishes after a newer one', async () => {
        const older = deferred<unknown[]>();
        const newer = deferred<unknown[]>();
        listPlugins.mockImplementationOnce(() => older.promise);
        listPlugins.mockImplementationOnce(() => newer.promise);
        let notify: (() => void) | undefined;
        eventsOn.mockImplementation((_name: string, fn: () => void) => {
            notify = fn;
            return () => {};
        });

        const { result } = renderHook(() => useRunningPluginPreviews(''));
        await act(async () => {
            notify?.();
        });
        await act(async () => {
            newer.resolve([running]);
        });
        await waitFor(() => {
            expect(result.current).toEqual(mounted);
        });
        await act(async () => {
            older.resolve([]);
        });
        expect(result.current).toEqual(mounted);
    });

    it('drops the page when a newer list has no running UI', async () => {
        listPlugins.mockResolvedValueOnce([running]);
        let notify: (() => void) | undefined;
        eventsOn.mockImplementation((_name: string, fn: () => void) => {
            notify = fn;
            return () => {};
        });
        const { result } = renderHook(() => useRunningPluginPreviews(''));
        await waitFor(() => {
            expect(result.current).toEqual(mounted);
        });
        const next = deferred<unknown[]>();
        listPlugins.mockImplementationOnce(() => next.promise);
        await act(async () => {
            notify?.();
        });
        await act(async () => {
            next.resolve([]);
        });
        await waitFor(() => {
            expect(result.current).toEqual([]);
        });
    });
});
