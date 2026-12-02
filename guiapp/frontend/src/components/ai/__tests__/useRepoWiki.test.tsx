import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({
    GetRepoWiki: vi.fn(),
    GetRepoWikiPage: vi.fn(),
    RefreshRepoWiki: vi.fn(),
    ScheduleRepoWikiMaintenance: vi.fn(),
    SetRepoWikiEnabled: vi.fn(),
    EventsOn: vi.fn(),
}));

vi.mock('../../../../wailsjs/runtime', () => ({ EventsOn: api.EventsOn }));
vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetRepoWiki: api.GetRepoWiki,
    GetRepoWikiPage: api.GetRepoWikiPage,
    RefreshRepoWiki: api.RefreshRepoWiki,
    ScheduleRepoWikiMaintenance: api.ScheduleRepoWikiMaintenance,
    SetRepoWikiEnabled: api.SetRepoWikiEnabled,
}));

import { useRepoWiki } from '../useRepoWiki';

function status(enabled: boolean) {
    return { enabled, generating: false, ready: enabled, pages: enabled ? [{ path: '.repowiki/index.md', title: '项目介绍' }] : [], updated_at: 't0' };
}

describe('useRepoWiki', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        api.EventsOn.mockReturnValue(() => {});
        api.GetRepoWiki.mockResolvedValue(status(false));
        api.RefreshRepoWiki.mockResolvedValue(status(true));
        api.ScheduleRepoWikiMaintenance.mockResolvedValue(undefined);
        api.SetRepoWikiEnabled.mockResolvedValue(status(true));
        api.GetRepoWikiPage.mockResolvedValue({ path: '.repowiki/index.md', title: '项目介绍', content: '# Wiki\n' });
    });

    it('matches backend status events through normalized project paths', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        renderHook(() => useRepoWiki({
            projectPath: '/repo/',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(handler).toBeTypeOf('function'));

        act(() => { handler?.({ project_path: '/other' }); });
        expect(api.GetRepoWiki).toHaveBeenCalledTimes(1);

        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));
    });

    it('requests one merged maintenance pass after each completed execution', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        const { rerender } = renderHook(
            ({ completed }) => useRepoWiki({
                projectPath: '/repo/',
                available: true,
                activeFilePath: '',
                adoptFile: vi.fn(),
                onOpened: vi.fn(),
                executionSettled: completed,
            }),
            { initialProps: { completed: false } },
        );
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        expect(api.ScheduleRepoWikiMaintenance).not.toHaveBeenCalled();

        rerender({ completed: true });
        await waitFor(() => expect(api.ScheduleRepoWikiMaintenance).toHaveBeenCalledWith('/repo/'));
        rerender({ completed: true });
        expect(api.ScheduleRepoWikiMaintenance).toHaveBeenCalledTimes(1);

        rerender({ completed: false });
        rerender({ completed: true });
        await waitFor(() => expect(api.ScheduleRepoWikiMaintenance).toHaveBeenCalledTimes(2));
    });

    it('reloads an open wiki page only after the snapshot timestamp changes', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), updated_at: 't1' });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '.repowiki/index.md',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(handler).toBeTypeOf('function'));
        await waitFor(() => expect(result.current.status.updated_at).toBe('t1'));

        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();

        api.GetRepoWiki.mockResolvedValue({ ...status(true), updated_at: 't2' });
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledWith('/repo', '.repowiki/index.md'));
    });

    it('opens settings instead of a page while disabled', async () => {
        const adoptFile = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledWith('/repo'));

        await act(async () => { result.current.open(); });

        await waitFor(() => expect(result.current.settingsOpen).toBe(true));
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();
        expect(adoptFile).not.toHaveBeenCalled();
    });

    it('opens the index as a read-only Wiki file and requests a refresh', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        const adoptFile = vi.fn();
        const onOpened = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened,
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));

        await act(async () => { result.current.open(); });

        await waitFor(() => expect(adoptFile).toHaveBeenCalledWith(expect.objectContaining({
            filePath: '.repowiki/index.md',
            projectPath: '/repo',
            repoWiki: true,
            language: 'markdown',
        })));
        expect(onOpened).toHaveBeenCalledTimes(1);
        expect(api.RefreshRepoWiki).toHaveBeenCalledWith('/repo');
    });

    it('ignores a page response after the active project changes', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let resolvePage!: (page: { path: string; title: string; content: string }) => void;
        api.GetRepoWikiPage.mockReturnValue(new Promise((resolve) => { resolvePage = resolve; }));
        const adoptFile = vi.fn();
        const { result, rerender } = renderHook(
            ({ projectPath }) => useRepoWiki({ projectPath, available: true, activeFilePath: '', adoptFile, onOpened: vi.fn() }),
            { initialProps: { projectPath: '/repo-a' } },
        );
        await waitFor(() => expect(result.current.status.enabled).toBe(true));
        await act(async () => { result.current.open(); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledWith('/repo-a', '.repowiki/index.md'));

        rerender({ projectPath: '/repo-b' });
        await act(async () => {
            resolvePage({ path: '.repowiki/index.md', title: '项目介绍', content: '# A\n' });
            await Promise.resolve();
        });

        expect(adoptFile).not.toHaveBeenCalled();
    });

    it('ignores a page response after the user selects a source file', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let resolvePage!: (page: { path: string; title: string; content: string }) => void;
        api.GetRepoWikiPage.mockReturnValue(new Promise((resolve) => { resolvePage = resolve; }));
        const adoptFile = vi.fn();
        const onOpened = vi.fn();
        const { result, rerender } = renderHook(
            ({ activeFilePath }) => useRepoWiki({ projectPath: '/repo', available: true, activeFilePath, adoptFile, onOpened }),
            { initialProps: { activeFilePath: 'main.go' } },
        );
        await waitFor(() => expect(result.current.status.enabled).toBe(true));
        act(() => { result.current.openPage('.repowiki/index.md'); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        rerender({ activeFilePath: 'other.go' });
        await act(async () => {
            resolvePage({ path: '.repowiki/index.md', title: '项目介绍', content: '# Index\n' });
            await Promise.resolve();
        });

        expect(adoptFile).not.toHaveBeenCalled();
        expect(onOpened).not.toHaveBeenCalled();
    });

    it('marks oversized pages as truncated in the preview', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        api.GetRepoWikiPage.mockResolvedValue({ path: '.repowiki/index.md', title: '项目介绍', content: '# Index\n', truncated: true });
        const adoptFile = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));

        await act(async () => { result.current.openPage('.repowiki/index.md'); });

        await waitFor(() => expect(adoptFile).toHaveBeenCalledWith(expect.objectContaining({ previewTruncated: true })));
    });

    it('keeps the newest page when responses finish out of order', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        const pending = new Map<string, (page: { path: string; title: string; content: string }) => void>();
        api.GetRepoWikiPage.mockImplementation((_project: string, pagePath: string) => new Promise((resolve) => {
            pending.set(pagePath, resolve);
        }));
        const adoptFile = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));

        act(() => {
            result.current.openPage('.repowiki/index.md');
            result.current.openPage('.repowiki/architecture.md');
        });
        await waitFor(() => expect(pending.size).toBe(2));
        await act(async () => {
            pending.get('.repowiki/architecture.md')?.({ path: '.repowiki/architecture.md', title: '技术架构', content: '# Architecture\n' });
            await Promise.resolve();
        });
        await waitFor(() => expect(adoptFile).toHaveBeenCalledTimes(1));
        await act(async () => {
            pending.get('.repowiki/index.md')?.({ path: '.repowiki/index.md', title: '项目介绍', content: '# Index\n' });
            await Promise.resolve();
        });

        expect(adoptFile).toHaveBeenCalledTimes(1);
        expect(adoptFile.mock.calls[0][0].filePath).toBe('.repowiki/architecture.md');
    });

    it('reads the directory again when enabling is rejected', async () => {
        api.GetRepoWiki
            .mockResolvedValueOnce(status(false))
            .mockResolvedValueOnce(status(false))
            .mockResolvedValueOnce({ ...status(true), revision: 4, error: 'placeholder failed' });
        api.SetRepoWikiEnabled.mockRejectedValue(new Error('write failed'));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        await act(async () => { result.current.open(); });
        await waitFor(() => expect(result.current.settingsOpen).toBe(true));

        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(result.current.status.error).toBe('placeholder failed'));
        expect(result.current.status.enabled).toBe(true);
        expect(result.current.settingsOpen).toBe(true);
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();
    });

    it('opens the wiki when enabling succeeded but its response was lost', async () => {
        api.GetRepoWiki
            .mockResolvedValueOnce(status(false))
            .mockResolvedValueOnce(status(false))
            .mockResolvedValueOnce({ ...status(true), revision: 2 });
        api.SetRepoWikiEnabled.mockRejectedValue(new Error('response lost'));
        const adoptFile = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        await act(async () => { result.current.open(); });
        await waitFor(() => expect(result.current.settingsOpen).toBe(true));

        await act(async () => { result.current.setEnabled(true); });

        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledWith('/repo', '.repowiki/index.md'));
        expect(result.current.status.enabled).toBe(true);
        expect(result.current.status.error).toBeUndefined();
        expect(result.current.settingsOpen).toBe(false);
        expect(adoptFile).toHaveBeenCalledTimes(1);
    });

    it('keeps Repo Wiki off without an error when disabling succeeded but its response was lost', async () => {
        api.GetRepoWiki
            .mockResolvedValueOnce({ ...status(true), revision: 1 })
            .mockResolvedValueOnce({ ...status(false), revision: 2 });
        api.SetRepoWikiEnabled.mockRejectedValue(new Error('response lost'));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '.repowiki/index.md',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));

        await act(async () => { result.current.setEnabled(false); });

        await waitFor(() => expect(result.current.status.enabled).toBe(false));
        expect(result.current.status.revision).toBe(2);
        expect(result.current.status.error).toBeUndefined();
    });

    it('keeps Repo Wiki off when enabling is rejected and the directory is absent', async () => {
        api.GetRepoWiki.mockResolvedValue(status(false));
        api.SetRepoWikiEnabled.mockRejectedValue(new Error('disk full'));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(false));
        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(result.current.status.error).toBe('disk full'));
        expect(result.current.status.enabled).toBe(false);
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();
    });

    it('does not let an older status response overwrite an enable result', async () => {
        let resolveStatus!: (value: ReturnType<typeof status>) => void;
        api.GetRepoWiki.mockReturnValue(new Promise((resolve) => { resolveStatus = resolve; }));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));

        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(result.current.status.enabled).toBe(true));
        await act(async () => {
            resolveStatus(status(false));
            await Promise.resolve();
        });

        expect(result.current.status.enabled).toBe(true);
    });

    it('does not open the wiki when an older enable response loses to a newer status', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(false), revision: 0 });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        let resolveEnable!: (value: ReturnType<typeof status> & { revision: number }) => void;
        api.SetRepoWikiEnabled.mockReturnValue(new Promise((resolve) => { resolveEnable = resolve; }));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        act(() => { result.current.open(); });
        await waitFor(() => expect(result.current.settingsOpen).toBe(true));

        act(() => { result.current.setEnabled(true); });
        await waitFor(() => expect(api.SetRepoWikiEnabled).toHaveBeenCalledWith('/repo', true));
        api.GetRepoWiki.mockResolvedValue({ ...status(false), revision: 2 });
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(result.current.status.revision).toBe(2));

        await act(async () => {
            resolveEnable({ ...status(true), revision: 1 });
            await Promise.resolve();
        });

        expect(result.current.status.enabled).toBe(false);
        expect(result.current.status.revision).toBe(2);
        expect(result.current.settingsOpen).toBe(true);
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();
    });

    it('keeps a newer generation status when enable returns an older snapshot', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), updated_at: 't0', generating: false });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        let resolveEnable!: (value: ReturnType<typeof status>) => void;
        api.SetRepoWikiEnabled.mockReturnValue(new Promise((resolve) => { resolveEnable = resolve; }));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '.repowiki/index.md',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.updated_at).toBe('t0'));

        let resolveDuring!: (value: ReturnType<typeof status>) => void;
        api.GetRepoWiki.mockReturnValue(new Promise((resolve) => { resolveDuring = resolve; }));
        act(() => { result.current.setEnabled(true); });
        await waitFor(() => expect(api.SetRepoWikiEnabled).toHaveBeenCalled());

        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));
        await act(async () => {
            resolveDuring({ ...status(true), updated_at: 't2', generating: false });
            await Promise.resolve();
        });
        await waitFor(() => expect(result.current.status.updated_at).toBe('t2'));

        await act(async () => {
            resolveEnable({ ...status(true), updated_at: 't0', generating: true });
            await Promise.resolve();
        });

        expect(result.current.status.updated_at).toBe('t2');
        expect(result.current.status.generating).toBe(false);
        expect(api.RefreshRepoWiki).not.toHaveBeenCalled();
    });

    it('reads status again when a safety refresh fails', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let interval: (() => void) | undefined;
        const realSetInterval = window.setInterval.bind(window);
        const spy = vi.spyOn(window, 'setInterval').mockImplementation(((handler: TimerHandler, timeout?: number, ...args: unknown[]) => {
            if (timeout === 10 * 60 * 1000) {
                interval = handler as () => void;
                return 0;
            }
            return realSetInterval(handler, timeout, ...args);
        }) as typeof window.setInterval);
        try {
            const { result } = renderHook(() => useRepoWiki({
                projectPath: '/repo',
                available: true,
                activeFilePath: '',
                adoptFile: vi.fn(),
                onOpened: vi.fn(),
            }));
            await waitFor(() => expect(result.current.status.enabled).toBe(true));
            api.RefreshRepoWiki.mockRejectedValue(new Error('offline'));

            act(() => { interval?.(); });

            await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));
            expect(result.current.status.enabled).toBe(true);
        } finally {
            spy.mockRestore();
        }
    });

    it('does not apply a refresh that started before disable', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let interval: (() => void) | undefined;
        const realSetInterval = window.setInterval.bind(window);
        const spy = vi.spyOn(window, 'setInterval').mockImplementation(((handler: TimerHandler, timeout?: number, ...args: unknown[]) => {
            if (timeout === 10 * 60 * 1000) {
                interval = handler as () => void;
                return 0;
            }
            return realSetInterval(handler, timeout, ...args);
        }) as typeof window.setInterval);
        let resolveRefresh!: (value: ReturnType<typeof status>) => void;
        api.RefreshRepoWiki.mockReturnValue(new Promise((resolve) => { resolveRefresh = resolve; }));
        api.SetRepoWikiEnabled.mockResolvedValue(status(false));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));
        expect(interval).toBeTypeOf('function');

        act(() => { interval?.(); });
        await waitFor(() => expect(api.RefreshRepoWiki).toHaveBeenCalledTimes(1));
        await act(async () => { result.current.setEnabled(false); });
        await waitFor(() => expect(result.current.status.enabled).toBe(false));

        await act(async () => {
            resolveRefresh({ ...status(true), generating: true });
            await Promise.resolve();
        });

        expect(result.current.status.enabled).toBe(false);
        spy.mockRestore();
    });

    it('does not let a status read that still saw the wiki undo disable', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), revision: 1 });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        let resolveDisable!: (value: ReturnType<typeof status> & { revision: number }) => void;
        api.SetRepoWikiEnabled.mockReturnValue(new Promise((resolve) => { resolveDisable = resolve; }));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.revision).toBe(1));

        let resolveRead!: (value: ReturnType<typeof status> & { revision: number }) => void;
        api.GetRepoWiki.mockReturnValue(new Promise((resolve) => { resolveRead = resolve; }));
        act(() => { result.current.setEnabled(false); });
        await waitFor(() => expect(api.SetRepoWikiEnabled).toHaveBeenCalledWith('/repo', false));
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));

        await act(async () => {
            resolveDisable({ ...status(false), revision: 3 });
            await Promise.resolve();
        });
        expect(result.current.status.enabled).toBe(false);

        await act(async () => {
            resolveRead({ ...status(true), generating: true, revision: 2 });
            await Promise.resolve();
        });
        expect(result.current.status.enabled).toBe(false);
        expect(result.current.status.generating).toBe(false);
    });

    it('lets a later disable replace a status read that arrived first', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), revision: 1 });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        let resolveDisable!: (value: ReturnType<typeof status> & { revision: number }) => void;
        api.SetRepoWikiEnabled.mockReturnValue(new Promise((resolve) => { resolveDisable = resolve; }));
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.revision).toBe(1));

        let resolveRead!: (value: ReturnType<typeof status> & { revision: number }) => void;
        api.GetRepoWiki.mockReturnValue(new Promise((resolve) => { resolveRead = resolve; }));
        act(() => { result.current.setEnabled(false); });
        await waitFor(() => expect(api.SetRepoWikiEnabled).toHaveBeenCalled());
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));

        await act(async () => {
            resolveRead({ ...status(true), generating: true, revision: 2 });
            await Promise.resolve();
        });
        expect(result.current.status.enabled).toBe(true);
        expect(result.current.status.generating).toBe(true);

        await act(async () => {
            resolveDisable({ ...status(false), revision: 3 });
            await Promise.resolve();
        });
        expect(result.current.status.enabled).toBe(false);
        expect(result.current.status.generating).toBe(false);
    });

    it('accepts a new project whose revision is lower than the previous project', async () => {
        api.GetRepoWiki.mockImplementation(async (project: string) => (
            project === '/other'
                ? { ...status(true), revision: 1, updated_at: 'other' }
                : { ...status(true), revision: 5, updated_at: 'repo' }
        ));
        const { result, rerender } = renderHook(
            (path: string) => useRepoWiki({
                projectPath: path,
                available: true,
                activeFilePath: '',
                adoptFile: vi.fn(),
                onOpened: vi.fn(),
            }),
            { initialProps: '/repo' },
        );
        await waitFor(() => expect(result.current.status.updated_at).toBe('repo'));

        rerender('/other');
        await waitFor(() => expect(result.current.status.updated_at).toBe('other'));
        expect(result.current.status.revision).toBe(1);
    });

    it('opens the wiki when a newer status refresh finishes first', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), revision: 1 });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.revision).toBe(1));

        const pending: Array<(value: ReturnType<typeof status> & { revision: number }) => void> = [];
        api.GetRepoWiki.mockImplementation(() => new Promise((resolve) => { pending.push(resolve); }));
        act(() => { result.current.open(); });
        await waitFor(() => expect(pending).toHaveLength(1));
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(pending).toHaveLength(2));

        await act(async () => {
            pending[1]({ ...status(true), revision: 2 });
            await Promise.resolve();
        });
        await act(async () => {
            pending[0]({ ...status(true), revision: 1 });
            await Promise.resolve();
        });

        expect(result.current.settingsOpen).toBe(false);
        expect(api.GetRepoWikiPage).toHaveBeenCalledWith('/repo', '.repowiki/index.md');
    });

    it('reloads the open page when a refresh commits a newer snapshot before the status read', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), revision: 1, updated_at: 't1' });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        let interval: (() => void) | undefined;
        const realSetInterval = window.setInterval.bind(window);
        const spy = vi.spyOn(window, 'setInterval').mockImplementation(((fn: TimerHandler, timeout?: number, ...args: unknown[]) => {
            if (timeout === 10 * 60 * 1000) {
                interval = fn as () => void;
                return 0;
            }
            return realSetInterval(fn, timeout, ...args);
        }) as typeof window.setInterval);
        try {
            const { result } = renderHook(() => useRepoWiki({
                projectPath: '/repo',
                available: true,
                activeFilePath: '.repowiki/architecture.md',
                adoptFile: vi.fn(),
                onOpened: vi.fn(),
            }));
            await waitFor(() => expect(result.current.status.updated_at).toBe('t1'));
            expect(interval).toBeTypeOf('function');

            let resolveRefresh!: (value: ReturnType<typeof status> & { revision: number; updated_at: string }) => void;
            api.RefreshRepoWiki.mockReturnValue(new Promise((resolve) => { resolveRefresh = resolve; }));
            let resolveRead!: (value: ReturnType<typeof status> & { revision: number; updated_at: string }) => void;
            api.GetRepoWiki.mockReturnValue(new Promise((resolve) => { resolveRead = resolve; }));

            act(() => { interval?.(); });
            await waitFor(() => expect(api.RefreshRepoWiki).toHaveBeenCalledTimes(1));
            act(() => { handler?.({ project_path: '/repo' }); });
            await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(2));

            await act(async () => {
                resolveRefresh({ ...status(true), revision: 3, updated_at: 't2' });
                await Promise.resolve();
            });
            await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledWith('/repo', '.repowiki/architecture.md'));
            const reloads = api.GetRepoWikiPage.mock.calls.length;

            await act(async () => {
                resolveRead({ ...status(true), revision: 2, updated_at: 't1' });
                await Promise.resolve();
            });
            expect(api.GetRepoWikiPage.mock.calls.length).toBe(reloads);
            expect(result.current.status.updated_at).toBe('t2');
            expect(result.current.status.revision).toBe(3);
        } finally {
            spy.mockRestore();
        }
    });

    it('reloads the placeholder once the first snapshot is written', async () => {
        const disabled = { enabled: false, generating: false, ready: false, pages: [] };
        api.GetRepoWiki.mockResolvedValue(disabled);
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '.repowiki/index.md',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(api.GetRepoWiki).toHaveBeenCalledTimes(1));
        expect(api.GetRepoWikiPage).not.toHaveBeenCalled();

        api.SetRepoWikiEnabled.mockResolvedValue({
            enabled: true,
            generating: true,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 2,
        });
        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        api.GetRepoWiki.mockResolvedValue({
            enabled: true,
            generating: false,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 3,
            updated_at: 't1',
        });
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(2));
        expect(api.GetRepoWikiPage).toHaveBeenLastCalledWith('/repo', '.repowiki/index.md');
    });

    it('reloads the page opened at enable before the preview path catches up', async () => {
        api.GetRepoWiki.mockResolvedValue({ enabled: false, generating: false, ready: false, pages: [] });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: 'main.go',
            adoptFile: vi.fn(),
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(handler).toBeTypeOf('function'));

        api.SetRepoWikiEnabled.mockResolvedValue({
            enabled: true,
            generating: true,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 2,
        });
        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        api.GetRepoWiki.mockResolvedValue({
            enabled: true,
            generating: false,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 3,
            updated_at: 't1',
        });
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(2));
        expect(api.GetRepoWikiPage).toHaveBeenLastCalledWith('/repo', '.repowiki/index.md');
    });

    it('does not adopt a pending page after the hook unmounts', async () => {
        api.GetRepoWiki.mockResolvedValue(status(true));
        let resolvePage!: (page: { path: string; title: string; content: string }) => void;
        api.GetRepoWikiPage.mockReturnValue(new Promise((resolve) => { resolvePage = resolve; }));
        const adoptFile = vi.fn();
        const onOpened = vi.fn();
        const { result, unmount } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened,
        }));
        await waitFor(() => expect(result.current.status.enabled).toBe(true));
        act(() => { result.current.openPage('.repowiki/index.md'); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        unmount();
        await act(async () => {
            resolvePage({ path: '.repowiki/index.md', title: '项目介绍', content: '# Index\n' });
            await Promise.resolve();
        });

        expect(adoptFile).not.toHaveBeenCalled();
        expect(onOpened).not.toHaveBeenCalled();
    });

    it('retires a pending page when the wiki is disabled', async () => {
        api.GetRepoWiki.mockResolvedValue({ ...status(true), revision: 1 });
        api.SetRepoWikiEnabled.mockResolvedValue({ ...status(false), revision: 2 });
        let resolvePage!: (page: { path: string; title: string; content: string }) => void;
        api.GetRepoWikiPage.mockReturnValue(new Promise((resolve) => { resolvePage = resolve; }));
        const adoptFile = vi.fn();
        const { result } = renderHook(() => useRepoWiki({
            projectPath: '/repo',
            available: true,
            activeFilePath: '',
            adoptFile,
            onOpened: vi.fn(),
        }));
        await waitFor(() => expect(result.current.status.revision).toBe(1));
        act(() => { result.current.openPage('.repowiki/index.md'); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        await act(async () => { result.current.setEnabled(false); });
        await waitFor(() => expect(result.current.status.enabled).toBe(false));
        await act(async () => {
            resolvePage({ path: '.repowiki/index.md', title: '项目介绍', content: '# Old index\n' });
            await Promise.resolve();
        });

        expect(adoptFile).not.toHaveBeenCalled();
    });

    it('does not pull the preview back after it leaves the wiki', async () => {
        api.GetRepoWiki.mockResolvedValue({ enabled: false, generating: false, ready: false, pages: [] });
        let handler: ((payload: unknown) => void) | undefined;
        api.EventsOn.mockImplementation((_name: string, next: (payload: unknown) => void) => {
            handler = next;
            return () => {};
        });
        const { result, rerender } = renderHook(
            ({ file }: { file: string }) => useRepoWiki({
                projectPath: '/repo',
                available: true,
                activeFilePath: file,
                adoptFile: vi.fn(),
                onOpened: vi.fn(),
            }),
            { initialProps: { file: 'main.go' } },
        );
        await waitFor(() => expect(handler).toBeTypeOf('function'));

        api.SetRepoWikiEnabled.mockResolvedValue({
            enabled: true,
            generating: true,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 2,
        });
        await act(async () => { result.current.setEnabled(true); });
        await waitFor(() => expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1));

        rerender({ file: 'other.go' });
        api.GetRepoWiki.mockResolvedValue({
            enabled: true,
            generating: false,
            ready: true,
            pages: [{ path: '.repowiki/index.md', title: '项目介绍' }],
            revision: 3,
            updated_at: 't1',
        });
        act(() => { handler?.({ project_path: '/repo' }); });
        await waitFor(() => expect(result.current.status.updated_at).toBe('t1'));
        expect(api.GetRepoWikiPage).toHaveBeenCalledTimes(1);
    });
});
