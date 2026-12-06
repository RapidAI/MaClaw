import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { RemoteAssistantSession, RemoteLivePart } from '../../layout/remoteAssistantSession';

const previewMock = vi.hoisted(() => vi.fn());

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
    EventsOff: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetCodingWorkbenchFilePreview: previewMock,
}));

import { notePreviewAutoOpenGate, resetPreviewAutoOpenGateForTests } from '../previewAutoOpenSetting';
import { useCloudAgentPreview } from '../useCloudAgentPreview';

function event(body: Record<string, unknown>): string {
    return `Coding Agent Event: ${JSON.stringify({ version: 1, agent: 'coding', phase: 'running', ...body })}`;
}

function progress(text: string, seq = 1): RemoteLivePart {
    return { kind: 'progress', seq, text };
}

function session(kind: string, parts: RemoteLivePart[] = [], projectPath = 'cloud-agent:inst-1'): RemoteAssistantSession {
    return {
        grantId: 'g',
        machineName: '云端',
        projectPath,
        taskName: 'snake',
        cloud: true,
        cloudKind: kind,
        canSend: true,
        offline: false,
        error: '',
        messages: [],
        live: {
            requestId: 'req-1',
            displayText: '做游戏',
            parts,
            streamDone: false,
            responded: false,
            baseline: 0,
            lastEventAt: 1,
        },
    };
}

describe('useCloudAgentPreview', () => {
    beforeEach(() => {
        previewMock.mockReset();
        resetPreviewAutoOpenGateForTests();
    });

    it('adopts a created write and focuses the file', async () => {
        previewMock.mockResolvedValue({
            path: 'src/snake.cpp',
            content: 'int main(){}\n',
            language: 'cpp',
            original: 'should-not-attach',
        });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 12,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => {
            expect(result.current.state.files.get('src/snake.cpp')?.opType).toBe('create');
        });
        const file = result.current.state.files.get('src/snake.cpp');
        expect(file?.original).toBeUndefined();
        expect(file?.content).toBe('int main(){}\n');
        expect(file?.forceOpen).toBe(true);
        expect(file?.projectPath).toBe('cloud-agent:inst-1');
        expect(result.current.active).toBe(true);
        expect(focus.current).toHaveBeenCalled();
        expect(previewMock).toHaveBeenCalledWith('cloud-agent:inst-1', 'src/snake.cpp');
    });

    it('diffs a modify against the returned baseline', async () => {
        previewMock.mockResolvedValue({
            path: 'src/snake.cpp',
            content: 'after\n',
            language: 'cpp',
            original: 'before\n',
        });
        const focus = { current: null as (() => void) | null };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => {
            expect(result.current.state.files.get('src/snake.cpp')?.opType).toBe('modify');
        });
        expect(result.current.state.files.get('src/snake.cpp')?.original).toBe('before\n');
    });

    it('does not fetch for a session task, a deleted path, or a repeated identical part', async () => {
        previewMock.mockResolvedValue({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp', original: 'old\n' });
        const focus = { current: null as (() => void) | null };
        const write = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: session('session', [write]) } },
        );
        await act(async () => { await Promise.resolve(); });
        expect(previewMock).not.toHaveBeenCalled();
        expect(result.current.active).toBe(false);

        rerender({ current: session('coding', [progress(event({
            event: 'diff_summary',
            phase: 'result',
            file_changes: [{ path: 'src/gone.cpp', added: 0, removed: 2, deleted: true }],
        }))]) });
        await act(async () => { await Promise.resolve(); });
        expect(previewMock).not.toHaveBeenCalled();

        rerender({ current: session('coding', [write]) });
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(1));
        const calls = previewMock.mock.calls.length;
        rerender({ current: session('coding', [{ ...write, seq: 2 }]) });
        await act(async () => { await Promise.resolve(); });
        expect(previewMock).toHaveBeenCalledTimes(calls);
    });

    it('refetches when a later event reports different counts, and does not open a binary', async () => {
        previewMock
            .mockResolvedValueOnce({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp', original: 'old\n' })
            .mockRejectedValueOnce(new Error('binary'));
        const focus = { current: vi.fn() };
        const first = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 1,
            removed: 1,
        }));
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: session('coding', [first]) } },
        );
        await waitFor(() => expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('v1\n'));

        rerender({ current: session('coding', [first, progress(event({
            event: 'diff_summary',
            phase: 'result',
            file_changes: [{ path: 'src/bin.dat', added: 4, removed: 0, created: true }],
        }), 2)]) });
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(2));
        await waitFor(() => expect(result.current.refreshToken).toBeGreaterThan(1));
        expect(result.current.state.files.has('src/bin.dat')).toBe(false);
        expect(result.current.state.files.get('src/snake.cpp')?.opType).toBe('modify');
    });

    it('reloads the directory once when one update writes several files', async () => {
        previewMock.mockImplementation(async (_project: string, path: string) => ({
            path,
            content: `${path}\n`,
            language: 'cpp',
        }));
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'diff_summary',
            phase: 'result',
            file_changes: [
                { path: 'Makefile', added: 3, removed: 0, created: true },
                { path: 'snake.cpp', added: 20, removed: 0, created: true },
            ],
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => {
            expect(result.current.state.files.has('snake.cpp')).toBe(true);
            expect(result.current.refreshToken).toBe(1);
        });
        expect(result.current.state.files.has('Makefile')).toBe(true);
        expect(focus.current).toHaveBeenCalledTimes(1);
        expect(previewMock).toHaveBeenCalledTimes(2);
    });

    it('reloads the directory before a file preview returns', async () => {
        let release: () => void = () => {};
        previewMock.mockImplementation((_project: string, path: string) => new Promise((resolve) => {
            release = () => resolve({ path, content: `${path}\n`, language: 'cpp' });
        }));
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.refreshToken).toBe(1));
        expect(result.current.state.files.size).toBe(0);
        expect(focus.current).not.toHaveBeenCalled();
        expect(previewMock).toHaveBeenCalledTimes(1);
        await act(async () => { release(); });
        await waitFor(() => expect(result.current.state.files.has('snake.cpp')).toBe(true));
        expect(result.current.refreshToken).toBe(1);
        expect(focus.current).toHaveBeenCalledTimes(1);
    });

    it('reloads the directory when a file is deleted and refetches a later rewrite', async () => {
        previewMock.mockResolvedValue({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp', original: 'old\n' });
        const focus = { current: vi.fn() };
        const write = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: session('coding', [write]) } },
        );
        await waitFor(() => {
            expect(result.current.refreshToken).toBe(1);
            expect(result.current.state.files.has('src/snake.cpp')).toBe(true);
        });
        const calls = previewMock.mock.calls.length;
        const focuses = focus.current.mock.calls.length;
        rerender({ current: session('coding', [write, progress(event({
            event: 'diff_summary',
            phase: 'result',
            file_changes: [{ path: 'src/snake.cpp', added: 0, removed: 3, deleted: true }],
        }), 2)]) });
        await waitFor(() => expect(result.current.refreshToken).toBe(2));
        expect(previewMock).toHaveBeenCalledTimes(calls);
        expect(focus.current).toHaveBeenCalledTimes(focuses);
        expect(result.current.state.files.has('src/snake.cpp')).toBe(true);

        rerender({ current: session('coding', [write]) });
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(calls + 1));
        expect(result.current.refreshToken).toBe(3);
    });

    it('does not reload the directory when only line counts change', async () => {
        previewMock.mockImplementation(async (_project: string, path: string) => ({
            path,
            content: `${previewMock.mock.calls.length}\n`,
            language: 'cpp',
            original: 'old\n',
        }));
        const focus = { current: vi.fn() };
        const first = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: session('coding', [first]) } },
        );
        await waitFor(() => {
            expect(result.current.refreshToken).toBe(1);
            expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('1\n');
        });
        rerender({ current: session('coding', [first, progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 8,
            removed: 2,
        }), 2)]) });
        await waitFor(() => expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('2\n'));
        expect(result.current.refreshToken).toBe(1);
        expect(previewMock).toHaveBeenCalledTimes(2);
    });

    it('replays a finished turn, and still fetches a later live edit', async () => {
        previewMock.mockImplementation(async (_project: string, path: string) => ({
            path,
            content: 'v1\n',
            language: 'cpp',
            original: 'old\n',
        }));
        const focus = { current: vi.fn() };
        const write = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const finished = session('coding', [write]);
        finished.live = { ...finished.live!, responded: true, streamDone: true };
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: finished } },
        );
        await waitFor(() => expect(result.current.state.files.has('src/snake.cpp')).toBe(true));
        expect(previewMock).toHaveBeenCalledTimes(1);
        expect(previewMock).toHaveBeenCalledWith('cloud-agent:inst-1', 'src/snake.cpp');

        const live = session('coding', [write, progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/board.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }), 2)]);
        rerender({ current: live });
        await waitFor(() => expect(result.current.state.files.has('src/board.cpp')).toBe(true));
        expect(previewMock).toHaveBeenCalledTimes(2);
        expect(previewMock).toHaveBeenLastCalledWith('cloud-agent:inst-1', 'src/board.cpp');
        expect(result.current.state.files.has('src/snake.cpp')).toBe(true);
    });

    it('replays a write stored on the transcript after the live round is gone', async () => {
        previewMock.mockResolvedValue({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp', original: 'old\n' });
        const focus = { current: vi.fn() };
        const finished = session('coding', []);
        finished.live = null;
        finished.messages = [{
            role: 'assistant',
            content: '写好了',
            codingTimeline: [{
                id: 'p1',
                sequence: 1,
                kind: 'progress',
                timestamp: 1,
                content: event({
                    event: 'tool_finished',
                    detail: 'write_file',
                    outcome: 'success',
                    files: ['src/snake.cpp'],
                    added: 3,
                    removed: 1,
                }),
            }],
        }];
        const { result } = renderHook(() => useCloudAgentPreview(finished, focus));
        await waitFor(() => expect(result.current.state.files.has('src/snake.cpp')).toBe(true));
        expect(previewMock).toHaveBeenCalledWith('cloud-agent:inst-1', 'src/snake.cpp');
        expect(result.current.state.files.get('src/snake.cpp')?.opType).toBe('modify');
    });

    it('fetches again when the same coding task is opened again', async () => {
        previewMock.mockResolvedValue({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp', original: 'old\n' });
        const focus = { current: vi.fn() };
        const write = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const finished = session('coding', [write]);
        finished.live = { ...finished.live!, responded: true, streamDone: true };
        const { rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession | null }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: finished as RemoteAssistantSession | null } },
        );
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(1));
        rerender({ current: null });
        await act(async () => { await Promise.resolve(); });
        rerender({ current: finished });
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(2));
    });

    it('does not let a late chip fetch replace the file picked next', async () => {
        const pending: Record<string, (value: unknown) => void> = {};
        previewMock.mockImplementation((_project: string, path: string) => new Promise((resolve) => {
            pending[path] = resolve;
        }));
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(typeof pending['src/snake.cpp']).toBe('function'));
        await act(async () => {
            pending['src/snake.cpp']({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp' });
        });
        await waitFor(() => expect(result.current.state.files.has('src/snake.cpp')).toBe(true));
        act(() => { result.current.focusPath('src/late.cpp'); });
        await waitFor(() => expect(typeof pending['src/late.cpp']).toBe('function'));
        act(() => { result.current.focusPath('src/snake.cpp'); });
        await act(async () => {
            pending['src/late.cpp']({ path: 'src/late.cpp', content: 'late\n', language: 'cpp' });
        });
        expect(result.current.state.files.has('src/late.cpp')).toBe(false);
        expect(result.current.state.activeFilePath).toBe('src/snake.cpp');
    });

    it('does not reopen the pane when a chip fetch returns after close', async () => {
        const pending: Record<string, (value: unknown) => void> = {};
        previewMock.mockImplementation((_project: string, path: string) => new Promise((resolve) => {
            pending[path] = resolve;
        }));
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(typeof pending['src/snake.cpp']).toBe('function'));
        await act(async () => {
            pending['src/snake.cpp']({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp' });
        });
        await waitFor(() => expect(result.current.active).toBe(true));
        act(() => { result.current.focusPath('src/late.cpp'); });
        await waitFor(() => expect(typeof pending['src/late.cpp']).toBe('function'));
        act(() => { result.current.closePanel(); });
        expect(result.current.active).toBe(false);
        await act(async () => {
            pending['src/late.cpp']({ path: 'src/late.cpp', content: 'late\n', language: 'cpp' });
        });
        expect(result.current.active).toBe(false);
        expect(result.current.state.files.has('src/late.cpp')).toBe(false);
    });

    it('focuses an adopted file without reading it again', async () => {
        previewMock.mockResolvedValue({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp' });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.state.files.has('src/snake.cpp')).toBe(true));
        act(() => { result.current.focusPath('src/snake.cpp'); });
        expect(previewMock).toHaveBeenCalledTimes(1);
        expect(focus.current).toHaveBeenCalled();
        expect(result.current.state.activeFilePath).toBe('src/snake.cpp');
    });

    it('keeps a live fetch when the round finishes while the preview is in flight', async () => {
        let release: () => void = () => {};
        previewMock.mockImplementation((_project: string, path: string) => new Promise((resolve) => {
            release = () => resolve({ path, content: 'v1\n', language: 'cpp', original: 'old\n' });
        }));
        const focus = { current: vi.fn() };
        const write = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            added: 3,
            removed: 1,
        }));
        const { result, rerender } = renderHook(
            ({ current }: { current: RemoteAssistantSession }) => useCloudAgentPreview(current, focus),
            { initialProps: { current: session('coding', [write]) } },
        );
        await waitFor(() => expect(previewMock).toHaveBeenCalledTimes(1));
        const finished = session('coding', [write]);
        finished.live = { ...finished.live!, responded: true, streamDone: true };
        rerender({ current: finished });
        await act(async () => { release(); });
        await waitFor(() => expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('v1\n'));
        expect(previewMock).toHaveBeenCalledTimes(1);
    });

    it('retries a transient read once', async () => {
        previewMock
            .mockRejectedValueOnce(new Error('这个文件暂时读取失败'))
            .mockResolvedValueOnce({ path: 'src/snake.cpp', content: 'v1\n', language: 'cpp' });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('v1\n'));
        expect(previewMock).toHaveBeenCalledTimes(2);
        expect(result.current.refreshToken).toBe(1);
    });

    it('opens the pane from the files control without a write', () => {
        const focus = { current: null as (() => void) | null };
        const { result } = renderHook(() => useCloudAgentPreview(session('session'), focus));
        expect(result.current.active).toBe(false);
        act(() => { result.current.openFiles(); });
        expect(result.current.active).toBe(true);
        expect(previewMock).not.toHaveBeenCalled();
    });

    it('with preview auto-open off, a web page still opens and a source write does not', async () => {
        notePreviewAutoOpenGate(false);
        previewMock.mockImplementation(async (_project: string, path: string) => {
            if (path !== 'web/index.html') throw new Error(`unexpected fetch ${path}`);
            return { path, content: '<h1>Hi</h1>\n', language: 'html' };
        });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'diff_summary',
            files: ['src/snake.cpp', 'web/index.html'],
            file_changes: [
                { path: 'src/snake.cpp', created: true, added: 4, removed: 0 },
                { path: 'web/index.html', created: true, added: 1, removed: 0 },
            ],
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.state.files.get('web/index.html')?.content).toBe('<h1>Hi</h1>\n'));
        expect(result.current.active).toBe(true);
        expect(result.current.state.files.has('src/snake.cpp')).toBe(false);
        expect(previewMock).toHaveBeenCalledTimes(1);
        expect(focus.current).toHaveBeenCalled();
    });

    it('with preview auto-open off, an image still opens and a source write does not', async () => {
        notePreviewAutoOpenGate(false);
        const materialize = vi.fn(async () => 'C:/temp/shot.png');
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        previewMock.mockImplementation(async (_project: string, path: string) => {
            throw new Error(`unexpected text fetch ${path}`);
        });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'diff_summary',
            files: ['src/snake.cpp', 'assets/shot.png'],
            file_changes: [
                { path: 'src/snake.cpp', created: true, added: 4, removed: 0 },
                { path: 'assets/shot.png', created: true, added: 0, removed: 0 },
            ],
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.state.files.get('assets/shot.png')?.absPath).toBe('C:/temp/shot.png'));
        expect(result.current.active).toBe(true);
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(result.current.state.files.get('assets/shot.png')?.language).toBe('image');
        expect(result.current.state.files.has('src/snake.cpp')).toBe(false);
        expect(previewMock).not.toHaveBeenCalled();
        expect(materialize).toHaveBeenCalledTimes(1);
        expect(focus.current).toHaveBeenCalled();
    });

    it('with preview auto-open off, a later image save replaces the cached picture', async () => {
        notePreviewAutoOpenGate(false);
        const materialize = vi.fn()
            .mockResolvedValueOnce('C:/temp/shot-a.png')
            .mockResolvedValueOnce('C:/temp/shot-b.png');
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        previewMock.mockImplementation(async () => {
            throw new Error('unexpected text fetch');
        });
        const focus = { current: vi.fn() };
        const imageEvent = (revision: string) => progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['assets/shot.png'],
            created: true,
            revision,
        }), revision === '100:6' ? 1 : 2);
        const { result, rerender } = renderHook(
            ({ parts }: { parts: RemoteLivePart[] }) => useCloudAgentPreview(session('coding', parts), focus),
            { initialProps: { parts: [imageEvent('100:6')] } },
        );
        await waitFor(() => expect(result.current.state.files.get('assets/shot.png')?.absPath).toBe('C:/temp/shot-a.png'));
        expect(materialize).toHaveBeenCalledTimes(1);

        rerender({ parts: [imageEvent('100:6')] });
        await act(async () => { await Promise.resolve(); });
        expect(materialize).toHaveBeenCalledTimes(1);

        rerender({ parts: [imageEvent('100:6'), imageEvent('200:8')] });
        await waitFor(() => expect(result.current.state.files.get('assets/shot.png')?.absPath).toBe('C:/temp/shot-b.png'));
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(materialize).toHaveBeenCalledTimes(2);
        expect(previewMock).not.toHaveBeenCalled();
    });

    it('with preview auto-open on, an image still opens beside a source diff', async () => {
        const materialize = vi.fn(async () => 'C:/temp/shot.png');
        (window as unknown as { go: unknown }).go = { main: { App: { MaterializeCloudAgentPreviewFile: materialize } } };
        previewMock.mockImplementation(async (_project: string, path: string) => {
            if (path !== 'src/snake.cpp') throw new Error(`unexpected text fetch ${path}`);
            return { path, content: 'int main(){}\n', language: 'cpp' };
        });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'diff_summary',
            files: ['src/snake.cpp', 'assets/shot.png'],
            file_changes: [
                { path: 'src/snake.cpp', created: true, added: 4, removed: 0 },
                { path: 'assets/shot.png', created: true, added: 0, removed: 0 },
            ],
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => expect(result.current.state.files.get('assets/shot.png')?.absPath).toBe('C:/temp/shot.png'));
        expect(result.current.state.files.get('src/snake.cpp')?.content).toBe('int main(){}\n');
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(previewMock).toHaveBeenCalledTimes(1);
        expect(materialize).toHaveBeenCalledTimes(1);
    });

    it('with preview auto-open off, a remote write must not adopt or pop the pane', async () => {
        notePreviewAutoOpenGate(false);
        previewMock.mockResolvedValue({
            path: 'src/snake.cpp',
            content: 'int main(){}\n',
            language: 'cpp',
        });
        const focus = { current: vi.fn() };
        const parts = [progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 12,
            removed: 0,
        }))];
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', parts), focus));
        await waitFor(() => {
            // The tree listing still tracks the change (the directory stays current
            // for a manual open), but no fetch and no adoption: the pane stays closed.
            expect(result.current.refreshToken).toBe(1);
        });
        expect(previewMock).not.toHaveBeenCalled();
        expect(result.current.state.files.size).toBe(0);
        expect(result.current.active).toBe(false);
        expect(focus.current).not.toHaveBeenCalled();
    });

    it('with preview auto-open off, manual openFiles still opens the pane', () => {
        notePreviewAutoOpenGate(false);
        const focus = { current: null as (() => void) | null };
        const { result } = renderHook(() => useCloudAgentPreview(session('session'), focus));
        act(() => { result.current.openFiles(); });
        expect(result.current.active).toBe(true);
    });

    it('with preview auto-open off, a page shot opens after the html and a css write opens only the picture', async () => {
        notePreviewAutoOpenGate(false);
        const fetchPreview = vi.fn(async () => 'C:/temp/visual-page.png');
        (window as unknown as { go: unknown }).go = {
            main: { App: { FetchCloudAgentVisualPreview: fetchPreview } },
        };
        previewMock.mockImplementation(async (_project: string, path: string) => {
            if (path !== 'web/index.html') throw new Error(`unexpected text fetch ${path}`);
            return { path, content: '<h1>Hi</h1>\n', language: 'html' };
        });
        const focus = { current: vi.fn() };
        const html = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            created: true,
            added: 1,
            removed: 0,
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        }));
        const { result } = renderHook(() => useCloudAgentPreview(session('coding', [html]), focus));
        await waitFor(() => expect(result.current.state.files.get('web/index.html.preview.png')?.absPath).toBe('C:/temp/visual-page.png'));
        expect(result.current.state.files.get('web/index.html')?.content).toBe('<h1>Hi</h1>\n');
        expect(result.current.state.files.get('web/index.html.preview.png')?.language).toBe('image');
        expect(result.current.state.activeFilePath).toBe('web/index.html.preview.png');
        expect(fetchPreview).toHaveBeenCalledWith('cloud-agent:inst-1', '0123456789abcdef');
        expect(previewMock).toHaveBeenCalledTimes(1);

        previewMock.mockClear();
        previewMock.mockImplementation(async () => {
            throw new Error('unexpected text fetch');
        });
        const css = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/app.css'],
            added: 1,
            removed: 0,
            visual_preview: { id: 'fedcba9876543210', page: 'web/index.html' },
        }), 2);
        const cssHook = renderHook(() => useCloudAgentPreview(session('coding', [css]), focus));
        await waitFor(() => expect(cssHook.result.current.state.files.get('web/index.html.preview.png')?.absPath).toBe('C:/temp/visual-page.png'));
        expect(cssHook.result.current.state.files.has('web/app.css')).toBe(false);
        expect(cssHook.result.current.state.activeFilePath).toBe('web/index.html.preview.png');
        expect(previewMock).not.toHaveBeenCalled();
    });

    it('fetches a new page shot when the write counts stay the same and remembers a failed fetch', async () => {
        notePreviewAutoOpenGate(false);
        const fetchPreview = vi.fn(async (_project: string, id: string) => {
            if (id === '0123456789abcdef') throw new Error('down');
            return 'C:/temp/visual-next.png';
        });
        (window as unknown as { go: unknown }).go = {
            main: { App: { FetchCloudAgentVisualPreview: fetchPreview } },
        };
        previewMock.mockImplementation(async () => {
            throw new Error('unexpected text fetch');
        });
        const focus = { current: vi.fn() };
        const shot = (id: string, seq: number) => progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/app.css'],
            added: 1,
            removed: 0,
            visual_preview: { id, page: 'web/index.html' },
        }), seq);
        const { result, rerender } = renderHook(
            ({ parts }: { parts: RemoteLivePart[] }) => useCloudAgentPreview(session('coding', parts), focus),
            { initialProps: { parts: [shot('0123456789abcdef', 1)] } },
        );
        await waitFor(() => expect(fetchPreview).toHaveBeenCalledTimes(2));
        expect(result.current.state.files.size).toBe(0);
        const token = result.current.refreshToken;

        rerender({ parts: [shot('0123456789abcdef', 1), progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 4,
            removed: 0,
        }), 2)] });
        await waitFor(() => expect(result.current.refreshToken).toBe(token + 1));
        expect(fetchPreview).toHaveBeenCalledTimes(2);
        expect(result.current.state.files.size).toBe(0);

        rerender({ parts: [shot('0123456789abcdef', 1), shot('fedcba9876543210', 3)] });
        await waitFor(() => expect(result.current.state.files.get('web/index.html.preview.png')?.absPath).toBe('C:/temp/visual-next.png'));
        expect(fetchPreview).toHaveBeenCalledTimes(3);
        expect(result.current.state.activeFilePath).toBe('web/index.html.preview.png');
        expect(previewMock).not.toHaveBeenCalled();
    });

    it('does not fetch a rejected page shot again', async () => {
        notePreviewAutoOpenGate(false);
        const fetchPreview = vi.fn(async () => {
            throw new Error('没有找到这张预览图');
        });
        (window as unknown as { go: unknown }).go = {
            main: { App: { FetchCloudAgentVisualPreview: fetchPreview } },
        };
        previewMock.mockImplementation(async () => {
            throw new Error('unexpected text fetch');
        });
        const focus = { current: vi.fn() };
        const shot = progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['web/index.html'],
            visual_preview: { id: '0123456789abcdef', page: 'web/index.html' },
        }));
        const { result, rerender } = renderHook(
            ({ parts }: { parts: RemoteLivePart[] }) => useCloudAgentPreview(session('coding', parts), focus),
            { initialProps: { parts: [shot] } },
        );
        await waitFor(() => expect(fetchPreview).toHaveBeenCalledTimes(1));
        const token = result.current.refreshToken;
        rerender({ parts: [shot, progress(event({
            event: 'tool_finished',
            detail: 'write_file',
            outcome: 'success',
            files: ['src/snake.cpp'],
            created: true,
            added: 1,
            removed: 0,
        }), 2)] });
        await waitFor(() => expect(result.current.refreshToken).toBe(token + 1));
        expect(fetchPreview).toHaveBeenCalledTimes(1);
    });
});
