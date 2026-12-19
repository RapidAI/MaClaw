// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { FetchMaclawLLMProfileModels, GetTaskLLMChoice, SetTaskCodingLLMChoice, SetTaskLLMChoice } from '../../../../wailsjs/go/main/App';
import { EventsOn } from '../../../../wailsjs/runtime';
import { useOpenTaskModelChoice } from '../useOpenTaskModelChoice';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetTaskLLMChoice: vi.fn(),
    SetTaskLLMChoice: vi.fn(),
    SetTaskCodingLLMChoice: vi.fn(),
    FetchMaclawLLMProfileModels: vi.fn(),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => () => {}),
}));

const providers = [
    { id: 'local', name: 'Local', url: '', model: 'assistant-model', models: ['assistant-model'], configured: true, isHubService: false },
    { id: 'devin', name: 'Devin', url: '', model: 'swe-2-max', isHubService: true, configured: true },
];

/** followsAssignment is already true before the read returns. Wait for the loaded pair. */
async function waitForLoadedReview(result: { current: { settled: boolean; providerName: string; currentModel: string } | null }) {
    await waitFor(() => {
        expect(result.current?.settled).toBe(true);
        expect(result.current?.providerName).toBe('Devin');
        expect(result.current?.currentModel).toBe('swe-2-max');
    });
}

describe('useOpenTaskModelChoice', () => {
    afterEach(() => {
        cleanup();
        vi.clearAllMocks();
    });

    it('stays inactive without a task path', () => {
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: '',
            providers,
            lang: 'zh',
        }));
        expect(result.current).toBeNull();
        expect(GetTaskLLMChoice).not.toHaveBeenCalled();
    });

    it('follows the assignment and pins only this task', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        const showToast = vi.fn();
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
            showToast,
        }));
        expect(result.current?.onSwitchProvider).toEqual(expect.any(Function));
        await waitFor(() => {
            expect(result.current?.label).toContain('Devin');
            expect(result.current?.label).toContain('swe-2-max');
            expect(result.current?.label).not.toContain('本任务');
            expect(result.current?.providers[0]?.id).toBe('devin');
            expect(result.current?.followsAssignment).toBe(true);
        });

        await act(async () => {
            result.current?.onSwitchModel('other-model');
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'devin', 'other-model');
        expect(showToast).toHaveBeenCalled();

        await act(async () => {
            result.current?.onFollow();
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', '', '');
    });

    it('can pin before the first read returns', async () => {
        let resolveGet: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockReturnValue(new Promise((resolve) => { resolveGet = resolve; }));
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await act(async () => {
            result.current?.onSwitchProvider('local');
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'local', 'assistant-model');
        await act(async () => {
            resolveGet({ providerId: 'local', providerName: 'Local', model: 'assistant-model', followsAssignment: false });
        });
        expect(FetchMaclawLLMProfileModels).not.toHaveBeenCalled();
    });

    it('writes a later choice only after the earlier save finishes', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: false,
        });
        let releaseFirst: () => void = () => {};
        let calls = 0;
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => {
            calls += 1;
            if (calls === 1) return new Promise((resolve) => { releaseFirst = () => resolve(undefined); });
            return Promise.resolve();
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(false));
        await act(async () => {
            result.current?.onSwitchModel('first-model');
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
        await act(async () => {
            result.current?.onSwitchModel('second-model');
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
        await act(async () => { releaseFirst(); });
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenCalledTimes(2));
        expect(SetTaskLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', 'devin', 'second-model');
    });

    it('stores a queued choice on the task it was made for', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        let releaseFirst: () => void = () => {};
        let calls = 0;
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => {
            calls += 1;
            if (calls === 1) return new Promise((resolve) => { releaseFirst = () => resolve(undefined); });
            return Promise.resolve();
        });
        const showToast = vi.fn();
        const { result, rerender } = renderHook(
            ({ path }: { path: string }) => useOpenTaskModelChoice({
                projectPath: path,
                providers,
                lang: 'zh',
                showToast,
            }),
            { initialProps: { path: 'D:/tasks/one' } },
        );
        await waitForLoadedReview(result);
        await act(async () => { result.current?.onSwitchModel('first-model'); });
        await act(async () => { result.current?.onSwitchModel('second-model'); });
        rerender({ path: 'D:/tasks/two' });
        await act(async () => { releaseFirst(); });
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenCalledTimes(2));
        expect(SetTaskLLMChoice).toHaveBeenNthCalledWith(2, 'D:/tasks/one', 'devin', 'second-model');
        expect(showToast).not.toHaveBeenCalled();
    });

    it('drops the previous task pin while the next choice is unread', async () => {
        vi.mocked(GetTaskLLMChoice).mockImplementation((target: string) => {
            if (target.endsWith('one')) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: false,
                });
            }
            return new Promise(() => undefined);
        });
        const { result, rerender } = renderHook(
            ({ path }: { path: string }) => useOpenTaskModelChoice({
                projectPath: path,
                providers,
                lang: 'zh',
            }),
            { initialProps: { path: 'D:/tasks/one' } },
        );
        await waitFor(() => {
            expect(result.current?.settled).toBe(true);
            expect(result.current?.followsAssignment).toBe(false);
            expect(result.current?.providerName).toBe('Devin');
        });
        rerender({ path: 'D:/tasks/two' });
        expect(result.current?.settled).toBe(false);
        expect(result.current?.followsAssignment).toBe(true);
        expect(result.current?.providerName).toBe('');
        expect(result.current?.label).toBe('模型分配');
    });

    it('stays unread when the task choice cannot be loaded', async () => {
        vi.mocked(GetTaskLLMChoice).mockRejectedValue(new Error('offline'));
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(GetTaskLLMChoice).toHaveBeenCalled());
        await act(async () => { await Promise.resolve(); });
        expect(result.current?.settled).toBe(false);
        expect(result.current?.label).toBe('模型分配');
    });

    it('keeps the published pin when a later read fails', async () => {
        const pin = {
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: false,
        };
        const listeners: Array<() => void> = [];
        vi.mocked(EventsOn).mockImplementation((_event: string, cb: () => void) => {
            listeners.push(cb);
            return () => {};
        });
        let reads = 0;
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) return Promise.resolve(pin);
            return Promise.reject(new Error('offline'));
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.providerName).toBe('Devin'));
        await act(async () => {
            listeners.forEach((notify) => notify());
        });
        await waitFor(() => expect(reads).toBeGreaterThan(1));
        expect(result.current?.followsAssignment).toBe(false);
        expect(result.current?.providerName).toBe('Devin');
        expect(result.current?.currentModel).toBe('swe-2-max');
        vi.mocked(EventsOn).mockImplementation(() => () => {});
    });

    it('treats a slash change as the same task', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: false,
        });
        const { result, rerender } = renderHook(
            ({ path }: { path: string }) => useOpenTaskModelChoice({
                projectPath: path,
                providers,
                lang: 'zh',
            }),
            { initialProps: { path: 'D:/tasks/one' } },
        );
        await waitFor(() => expect(result.current?.settled).toBe(true));
        rerender({ path: 'D:\\tasks\\one' });
        expect(result.current?.settled).toBe(true);
        expect(result.current?.providerName).toBe('Devin');
        expect(GetTaskLLMChoice).toHaveBeenCalledTimes(1);
    });

    it('keeps a newer choice when the earlier save fails', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: false,
        });
        let rejectFirst: (err: Error) => void = () => {};
        let calls = 0;
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => {
            calls += 1;
            if (calls === 1) return new Promise((_, reject) => { rejectFirst = reject; });
            return Promise.resolve();
        });
        const showToast = vi.fn();
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
            showToast,
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(false));
        await act(async () => { result.current?.onSwitchModel('first-model'); });
        await act(async () => { result.current?.onSwitchModel('second-model'); });
        await act(async () => { rejectFirst(new Error('busy')); });
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenCalledTimes(2));
        expect(SetTaskLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', 'devin', 'second-model');
        await waitFor(() => expect(showToast).toHaveBeenCalled());
        expect(showToast.mock.calls.some((call) => String(call[0]).includes('没能记住'))).toBe(false);
    });

    it('does not announce a pin when the read-back is missing', async () => {
        let gets = 0;
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            gets += 1;
            if (gets === 1) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: true,
                });
            }
            return Promise.reject(new Error('read failed'));
        });
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        const showToast = vi.fn();
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
            showToast,
        }));
        await waitForLoadedReview(result);
        await act(async () => { result.current?.onSwitchModel('other-model'); });
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'devin', 'other-model'));
        expect(showToast).not.toHaveBeenCalled();
        expect(result.current?.currentModel).toBe('other-model');
    });

    it('keeps a newer choice while the previous read is still in flight', async () => {
        let gets = 0;
        let releaseGet: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            gets += 1;
            if (gets === 1) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: true,
                });
            }
            if (gets === 2) return new Promise((resolve) => { releaseGet = resolve; });
            return Promise.resolve({
                providerId: 'devin',
                providerName: 'Devin',
                model: 'second-model',
                followsAssignment: false,
            });
        });
        let releaseSet: () => void = () => {};
        let sets = 0;
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => {
            sets += 1;
            if (sets === 1) return new Promise((resolve) => { releaseSet = () => resolve(undefined); });
            return Promise.resolve();
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitForLoadedReview(result);
        await act(async () => { result.current?.onSwitchModel('first-model'); });
        await act(async () => { releaseSet(); });
        await waitFor(() => expect(result.current?.currentModel).toBe('first-model'));
        await act(async () => { result.current?.onSwitchModel('second-model'); });
        expect(result.current?.currentModel).toBe('second-model');
        await act(async () => {
            releaseGet({
                providerId: 'devin',
                providerName: 'Devin',
                model: 'first-model',
                followsAssignment: false,
            });
        });
        expect(result.current?.currentModel).toBe('second-model');
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', 'devin', 'second-model'));
    });

    it('lets the next send continue once the pin is stored', async () => {
        let reads = 0;
        let releaseRead: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: true,
                });
            }
            return new Promise((resolve) => { releaseRead = resolve; });
        });
        let releaseSet: () => void = () => {};
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => new Promise((resolve) => {
            releaseSet = () => resolve(undefined);
        }));
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        expect(result.current?.whenSaved()).toBeUndefined();
        await act(async () => { result.current?.onSwitchModel('pinned-coder'); });
        const gate = result.current?.whenSaved();
        expect(gate).toBeInstanceOf(Promise);
        let opened = false;
        const finished = gate?.then(() => { opened = true; });
        await Promise.resolve();
        expect(opened).toBe(false);
        await act(async () => { releaseSet(); });
        await finished;
        expect(opened).toBe(true);
        await act(async () => {
            releaseRead({
                providerId: 'devin',
                providerName: 'Devin',
                model: 'pinned-coder',
                followsAssignment: false,
            });
        });
    });

    it('holds the next send until a replacement pin is stored', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        let releaseFirst: () => void = () => {};
        let sets = 0;
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => {
            sets += 1;
            if (sets === 1) return new Promise((resolve) => { releaseFirst = () => resolve(undefined); });
            return Promise.resolve();
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitForLoadedReview(result);
        await act(async () => { result.current?.onSwitchModel('first-model'); });
        const gate = result.current?.whenSaved();
        await act(async () => { result.current?.onSwitchModel('second-model'); });
        let opened = false;
        const finished = gate?.then(() => { opened = true; });
        await Promise.resolve();
        expect(opened).toBe(false);
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
        await act(async () => { releaseFirst(); });
        await finished;
        expect(opened).toBe(true);
        expect(SetTaskLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', 'devin', 'second-model');
    });

    it('drops a provider choice that has no model yet when the menu closes', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        let releaseFetch: (value: any) => void = () => {};
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(() => new Promise((resolve) => {
            releaseFetch = resolve;
        }));
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        expect(result.current?.label).toContain('本任务');
        expect(result.current?.label).toContain('Bare');
        const gate = result.current?.whenSaved();
        expect(gate).toBeInstanceOf(Promise);
        let opened = false;
        const finished = gate?.then(() => { opened = true; });
        await act(async () => { result.current?.onDismissModelMenu(); });
        expect(result.current?.label).not.toContain('本任务');
        expect(SetTaskLLMChoice).not.toHaveBeenCalled();
        expect(opened).toBe(false);
        await act(async () => { releaseFetch([{ id: 'catalog-model' }]); });
        await finished;
        expect(opened).toBe(true);
        expect(SetTaskLLMChoice).not.toHaveBeenCalled();
    });

    it('stores the catalog model before the next send continues', async () => {
        let reads = 0;
        let releaseRead: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: true,
                });
            }
            return new Promise((resolve) => { releaseRead = resolve; });
        });
        vi.mocked(FetchMaclawLLMProfileModels).mockResolvedValue([{ id: 'catalog-model' } as any]);
        let releaseSet: () => void = () => {};
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => new Promise((resolve) => {
            releaseSet = () => resolve(undefined);
        }));
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        const gate = result.current?.whenSaved();
        await waitFor(() => expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'bare', 'catalog-model'));
        let opened = false;
        const finished = gate?.then(() => { opened = true; });
        await Promise.resolve();
        expect(opened).toBe(false);
        await act(async () => { releaseSet(); });
        await finished;
        expect(opened).toBe(true);
        await act(async () => {
            releaseRead({
                providerId: 'bare',
                providerName: 'Bare',
                model: 'catalog-model',
                followsAssignment: false,
            });
        });
    });

    it('returns to model assignment when the provider catalog is empty', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        vi.mocked(FetchMaclawLLMProfileModels).mockResolvedValue([]);
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        await waitFor(() => expect(result.current?.label).not.toContain('本任务'));
        expect(SetTaskLLMChoice).not.toHaveBeenCalled();
        expect(result.current?.whenSaved()).toBeUndefined();
    });

    it('shows the stored pin after a model-less browse is cancelled during read-back', async () => {
        const follow = {
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        };
        const pin = {
            providerId: 'devin',
            providerName: 'Devin',
            model: 'pinned-coder',
            followsAssignment: false,
        };
        let reads = 0;
        let releaseRead: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) return Promise.resolve(follow);
            if (reads === 2) return new Promise((resolve) => { releaseRead = resolve; });
            return Promise.resolve(pin);
        });
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        let releaseFetch: (value: any) => void = () => {};
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(() => new Promise((resolve) => {
            releaseFetch = resolve;
        }));
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        // followsAssignment is already true before the read returns. Wait until
        // Devin is the chip's provider, or the model click falls back to the
        // first catalog row.
        await waitFor(() => {
            expect(result.current?.settled).toBe(true);
            expect(result.current?.providerName).toBe('Devin');
            expect(result.current?.currentModel).toBe('swe-2-max');
        });
        await act(async () => { result.current?.onSwitchModel('pinned-coder'); });
        expect(result.current?.currentModel).toBe('pinned-coder');
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        expect(result.current?.label).toContain('Bare');
        await act(async () => { releaseRead(pin); });
        expect(result.current?.label).toContain('Bare');
        await act(async () => { result.current?.onDismissModelMenu(); });
        await waitFor(() => {
            expect(result.current?.label).toContain('本任务');
            expect(result.current?.label).toContain('pinned-coder');
        });
        expect(result.current?.followsAssignment).toBe(false);
        await act(async () => { releaseFetch([{ id: 'catalog-model' }]); });
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'devin', 'pinned-coder');
        expect(result.current?.label).toContain('pinned-coder');
        expect(result.current?.label).not.toContain('Bare');
    });

    it('shows the stored pin when a model-less provider catalog is empty', async () => {
        const follow = {
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        };
        const pin = {
            providerId: 'devin',
            providerName: 'Devin',
            model: 'pinned-coder',
            followsAssignment: false,
        };
        let reads = 0;
        let releaseRead: (value: any) => void = () => {};
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) return Promise.resolve(follow);
            if (reads === 2) return new Promise((resolve) => { releaseRead = resolve; });
            return Promise.resolve(pin);
        });
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        vi.mocked(FetchMaclawLLMProfileModels).mockResolvedValue([]);
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => {
            expect(result.current?.settled).toBe(true);
            expect(result.current?.providerName).toBe('Devin');
            expect(result.current?.currentModel).toBe('swe-2-max');
        });
        await act(async () => { result.current?.onSwitchModel('pinned-coder'); });
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        await waitFor(() => {
            expect(result.current?.label).toContain('本任务');
            expect(result.current?.label).toContain('pinned-coder');
        });
        await act(async () => { releaseRead(pin); });
        expect(result.current?.followsAssignment).toBe(false);
        expect(result.current?.label).not.toContain('Bare');
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
    });

    it('pins the model clicked as a model-less provider menu closes', async () => {
        let reads = 0;
        vi.mocked(GetTaskLLMChoice).mockImplementation(() => {
            reads += 1;
            if (reads === 1) {
                return Promise.resolve({
                    providerId: 'devin',
                    providerName: 'Devin',
                    model: 'swe-2-max',
                    followsAssignment: true,
                });
            }
            return new Promise(() => {});
        });
        vi.mocked(SetTaskLLMChoice).mockResolvedValue(undefined);
        let releaseFetch: (value: any) => void = () => {};
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(() => new Promise((resolve) => {
            releaseFetch = resolve;
        }));
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        await act(async () => {
            result.current?.onDismissModelMenu();
            result.current?.onSwitchModel('clicked-model');
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'bare', 'clicked-model');
        expect(result.current?.label).toContain('本任务');
        expect(result.current?.label).toContain('clicked-model');
        await act(async () => { releaseFetch([{ id: 'catalog-model' }]); });
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
    });

    it('keeps the send waiting when follow closes a model-less provider', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        let releaseSet: () => void = () => {};
        vi.mocked(SetTaskLLMChoice).mockImplementation(() => new Promise((resolve) => {
            releaseSet = () => resolve(undefined);
        }));
        let releaseFetch: (value: any) => void = () => {};
        vi.mocked(FetchMaclawLLMProfileModels).mockImplementation(() => new Promise((resolve) => {
            releaseFetch = resolve;
        }));
        const bareProviders = [
            ...providers,
            { id: 'bare', name: 'Bare', url: '', model: '', models: [], configured: true, isHubService: false },
        ];
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers: bareProviders,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        await act(async () => { result.current?.onSwitchProvider('bare'); });
        const gate = result.current?.whenSaved();
        let opened = false;
        const finished = gate?.then(() => { opened = true; });
        await act(async () => {
            result.current?.onDismissModelMenu();
            result.current?.onFollow();
        });
        expect(SetTaskLLMChoice).toHaveBeenCalledWith('D:/tasks/one', '', '');
        expect(opened).toBe(false);
        await act(async () => { releaseSet(); });
        await finished;
        expect(opened).toBe(true);
        await act(async () => { releaseFetch([]); });
        expect(SetTaskLLMChoice).toHaveBeenCalledTimes(1);
    });

    it('reloads when MCP changes the task model behind the chip', async () => {
        const listeners = new Map<string, (...args: unknown[]) => void>();
        vi.mocked(EventsOn).mockImplementation((event: string, cb: (...args: unknown[]) => void) => {
            listeners.set(event, cb);
            return () => {};
        });
        vi.mocked(GetTaskLLMChoice)
            .mockResolvedValueOnce({
                providerId: 'devin',
                providerName: 'Devin',
                model: 'swe-2-max',
                followsAssignment: true,
            })
            .mockResolvedValue({
                providerId: 'local',
                providerName: 'Local',
                model: 'mcp-chip-model',
                followsAssignment: false,
            });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.currentModel).toBe('swe-2-max'));

        // The Go side emits its own normalized path (backslashes on Windows);
        // the chip must fold the separator style before comparing.
        await act(async () => {
            listeners.get('task-llm-changed')?.({ projectPath: 'D:\\tasks\\one' });
        });
        await waitFor(() => expect(result.current?.currentModel).toBe('mcp-chip-model'));
        expect(result.current?.followsAssignment).toBe(false);
        expect(result.current?.providerName).toBe('Local');

        // A foreign path must not clobber this chip.
        await act(async () => {
            listeners.get('task-llm-changed')?.({ projectPath: 'D:\\tasks\\other' });
        });
        expect(result.current?.currentModel).toBe('mcp-chip-model');
        vi.mocked(EventsOn).mockImplementation(() => () => {});
    });

    it('keeps a chat task on one model', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        await waitFor(() => expect(result.current?.followsAssignment).toBe(true));
        expect(result.current?.coding).toBeUndefined();
        expect(result.current?.label).not.toContain('coder');
    });

    it('stores a coding pin on its own writer and never compares against the review pair', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
            codingFollows: true,
        });
        vi.mocked(SetTaskCodingLLMChoice).mockResolvedValue(undefined);
        const showToast = vi.fn();
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
            showToast,
        }));
        await waitFor(() => expect(result.current?.coding?.follows).toBe(true));
        expect(result.current?.label).toContain('Devin');
        expect(result.current?.label).not.toContain('本任务');

        await act(async () => {
            result.current?.coding?.onSwitchModel('coder-model');
        });
        expect(SetTaskCodingLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'devin', 'coder-model');
        expect(SetTaskLLMChoice).not.toHaveBeenCalled();

        // No coding pair was reported, so the effective coding model is
        // unknown: the pick is written as the explicit pin it is and the
        // backend normalizes a pair equal to the layers. The old review-pair
        // fallback here cleared a pick that pointed at the review model
        // instead of comparing it against coding (2026-12-19).
        await act(async () => {
            result.current?.coding?.onSwitchModel('swe-2-max');
        });
        expect(SetTaskCodingLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', 'devin', 'swe-2-max');
        expect(SetTaskCodingLLMChoice).not.toHaveBeenCalledWith('D:/tasks/one', '', '');
    });

    it('keeps the coding pin independent; its follow row clears to the assignment coding model', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: true,
            codingProviderId: 'devin',
            codingProviderName: 'Devin',
            codingModel: 'coder-model',
            codingFollows: false,
        });
        vi.mocked(SetTaskCodingLLMChoice).mockResolvedValue(undefined);
        const showToast = vi.fn();
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
            showToast,
        }));
        await waitFor(() => expect(result.current?.coding?.model).toBe('coder-model'));
        expect(result.current?.coding?.follows).toBe(false);
        // Coding leads the chip: the task's own turns run on it; review reads
        // second (2026-12-20 request).
        expect(result.current?.label).toBe('coder-model · Devin · swe-2-max');
        expect(result.current?.title).toContain('coder-model · Devin · swe-2-max');
        expect(result.current?.title).toContain('默认来自模型分配');

        await act(async () => {
            result.current?.coding?.onFollow();
        });
        // The coding level's follow row is 使用模型分配: clear the pin.
        expect(SetTaskCodingLLMChoice).toHaveBeenCalledWith('D:/tasks/one', '', '');

        await act(async () => {
            result.current?.coding?.onSwitchModel('swe-2-max');
        });
        expect(SetTaskCodingLLMChoice).toHaveBeenCalledWith('D:/tasks/one', 'devin', 'swe-2-max');

        await act(async () => {
            result.current?.coding?.onSwitchModel('coder-model');
        });
        expect(SetTaskCodingLLMChoice).toHaveBeenLastCalledWith('D:/tasks/one', '', '');
        expect(String(showToast.mock.calls.at(-1)?.[0] || '')).toContain('编码已改回模型分配里的编码模型');
    });

    it('keeps the 本任务 mark first when both slots are pinned: coding second, review third', async () => {
        vi.mocked(GetTaskLLMChoice).mockResolvedValue({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'swe-2-max',
            followsAssignment: false,
            codingProviderId: 'devin',
            codingProviderName: 'Devin',
            codingModel: 'coder-model',
            codingFollows: false,
        });
        const { result } = renderHook(() => useOpenTaskModelChoice({
            projectPath: 'D:/tasks/one',
            providers,
            lang: 'zh',
        }));
        // The status mark opens the string, the coding pair (the model the
        // task's own turns run on) reads second, review last.
        await waitFor(() => expect(result.current?.label).toBe('本任务 · coder-model · Devin · swe-2-max'));
        expect(result.current?.title).toContain('本任务 · coder-model · Devin · swe-2-max');
    });
});
