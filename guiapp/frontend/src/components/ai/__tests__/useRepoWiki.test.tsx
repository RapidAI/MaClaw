import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({
    GetRepoWiki: vi.fn(),
    GetRepoWikiPage: vi.fn(),
    RefreshRepoWiki: vi.fn(),
    SetRepoWikiEnabled: vi.fn(),
    EventsOn: vi.fn(),
}));

vi.mock('../../../../wailsjs/runtime', () => ({ EventsOn: api.EventsOn }));
vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetRepoWiki: api.GetRepoWiki,
    GetRepoWikiPage: api.GetRepoWikiPage,
    RefreshRepoWiki: api.RefreshRepoWiki,
    SetRepoWikiEnabled: api.SetRepoWikiEnabled,
}));

import { useRepoWiki } from '../useRepoWiki';

function status(enabled: boolean) {
    return { enabled, generating: false, ready: enabled, pages: enabled ? [{ path: '.repowiki/index.md', title: '项目介绍' }] : [] };
}

describe('useRepoWiki', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        api.EventsOn.mockReturnValue(() => {});
        api.GetRepoWiki.mockResolvedValue(status(false));
        api.RefreshRepoWiki.mockResolvedValue(status(true));
        api.SetRepoWikiEnabled.mockResolvedValue(status(true));
        api.GetRepoWikiPage.mockResolvedValue({ path: '.repowiki/index.md', title: '项目介绍', content: '# Wiki\n' });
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
});
