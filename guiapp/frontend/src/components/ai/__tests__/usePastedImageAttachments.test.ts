import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { usePastedImageAttachments } from '../usePastedImageAttachments';
import { forgetAIAssistantSessionRounds } from '../useAIAssistant';

describe('usePastedImageAttachments', () => {
    afterEach(() => {
        delete (window as any).go;
        vi.restoreAllMocks();
    });

    async function waitForCondition(condition: () => boolean) {
        for (let i = 0; i < 20; i += 1) {
            if (condition()) return;
            await new Promise(resolve => setTimeout(resolve, 0));
        }
        expect(condition()).toBe(true);
    }

    it('keeps pending pasted attachments scoped to the active session key', () => {
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey: 'desktop-user:D:/tasks/pasted-project' } },
        );

        act(() => {
            result.current.setPendingAttachments([{ filePath: '/tmp/project.png', isImage: true, fileName: 'project.png', extension: '.png' }]);
        });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['/tmp/project.png']);

        rerender({ sessionKey: 'desktop-user' });
        expect(result.current.pendingAttachments).toEqual([]);

        act(() => {
            result.current.setPendingAttachments([{ filePath: '/tmp/local.txt', isImage: false, fileName: 'local.txt', extension: '.txt' }]);
        });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['/tmp/local.txt']);

        rerender({ sessionKey: 'desktop-user:D:/tasks/pasted-project' });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['/tmp/project.png']);
    });

    it('drops pending attachments when a project session is forgotten', () => {
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey: 'desktop-user:D:/tasks/pasted-project' } },
        );

        act(() => {
            result.current.setPendingAttachments([{ filePath: '/tmp/project.png', isImage: true, fileName: 'project.png', extension: '.png' }]);
        });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['/tmp/project.png']);

        act(() => forgetAIAssistantSessionRounds('desktop-user:D:/tasks/pasted-project'));
        expect(result.current.pendingAttachments).toEqual([]);

        rerender({ sessionKey: 'desktop-user' });
        rerender({ sessionKey: 'desktop-user:D:/tasks/pasted-project' });
        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('attaches dropped files that expose a native file path', async () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['hello'], 'report.txt', { type: 'text/plain', lastModified: 123 });
        Object.defineProperty(file, 'path', { value: 'D:\\work\\report.txt' });
        const preventDefault = vi.fn();

        await act(async () => {
            result.current.handleDrop({
                preventDefault,
                dataTransfer: {
                    items: null,
                    files: [file],
                },
            } as any);
            await Promise.resolve();
        });

        expect(preventDefault).toHaveBeenCalled();
        expect(result.current.pendingAttachments).toEqual([{
            filePath: 'D:\\work\\report.txt',
            isImage: false,
            fileName: 'report.txt',
            extension: '.txt',
        }]);
    });

    it('keeps dropped files with identical metadata when their native paths differ', async () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const first = new File(['same'], 'report.txt', { type: 'text/plain', lastModified: 123 });
        const second = new File(['same'], 'report.txt', { type: 'text/plain', lastModified: 123 });
        Object.defineProperty(first, 'path', { value: 'D:\\work\\a\\report.txt' });
        Object.defineProperty(second, 'path', { value: 'D:\\work\\b\\report.txt' });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: {
                    items: null,
                    files: [first, second],
                },
            } as any);
            await Promise.resolve();
        });

        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual([
            'D:\\work\\a\\report.txt',
            'D:\\work\\b\\report.txt',
        ]);
    });

    it('allows file drops without navigating away', () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const preventDefault = vi.fn();
        const stopPropagation = vi.fn();
        const event = {
            preventDefault,
            stopPropagation,
            dataTransfer: {
                types: ['Files'],
                dropEffect: 'none',
            },
        } as any;

        act(() => result.current.handleDragOver(event));

        expect(preventDefault).toHaveBeenCalled();
        expect(stopPropagation).toHaveBeenCalled();
        expect(event.dataTransfer.dropEffect).toBe('copy');
    });

    it('stops file drops from bubbling into parent drop zones', async () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['hello'], 'report.txt', { type: 'text/plain', lastModified: 123 });
        Object.defineProperty(file, 'path', { value: 'D:\\\\work\\\\report.txt' });
        const stopPropagation = vi.fn();

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                stopPropagation,
                dataTransfer: {
                    types: ['Files'],
                    items: null,
                    files: [file],
                },
            } as any);
            await Promise.resolve();
        });

        expect(stopPropagation).toHaveBeenCalled();
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['D:\\\\work\\\\report.txt']);
    });

    it('prevents default file drops even when no file object is available', () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const preventDefault = vi.fn();
        const stopPropagation = vi.fn();

        act(() => result.current.handleDrop({
            preventDefault,
            stopPropagation,
            dataTransfer: {
                types: ['Files'],
                items: null,
                files: [],
            },
        } as any));

        expect(preventDefault).toHaveBeenCalled();
        expect(stopPropagation).toHaveBeenCalled();
        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('blocks attachments while disabled but still prevents file-drop navigation', async () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user', { disabled: true }));
        const file = new File(['hello'], 'blocked.txt', { type: 'text/plain', lastModified: 123 });
        Object.defineProperty(file, 'path', { value: 'D:\\work\\blocked.txt' });
        const preventDefault = vi.fn();
        const dragEvent = {
            preventDefault: vi.fn(),
            dataTransfer: {
                types: ['Files'],
                dropEffect: 'copy',
            },
        } as any;

        act(() => result.current.handleDragOver(dragEvent));
        expect(dragEvent.preventDefault).toHaveBeenCalled();
        expect(dragEvent.dataTransfer.dropEffect).toBe('none');

        await act(async () => {
            result.current.handleDrop({
                preventDefault,
                dataTransfer: {
                    types: ['Files'],
                    items: null,
                    files: [file],
                },
            } as any);
            await Promise.resolve();
        });

        expect(preventDefault).toHaveBeenCalled();
        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('keeps async pathless attachments scoped to the session where the drop started', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        (window as any).go = {
            main: {
                App: {
                    SavePastedFile: savePastedFile,
                },
            },
        };
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey: 'desktop-user:D:/project-a' } },
        );
        const file = new File(['slow'], 'slow.txt', { type: 'text/plain', lastModified: 456 });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: {
                    items: null,
                    files: [file],
                },
            } as any);
            await Promise.resolve();
        });

        await waitForCondition(() => savePastedFile.mock.calls.length === 1);
        rerender({ sessionKey: 'desktop-user:D:/project-b' });
        expect(result.current.pendingAttachments).toEqual([]);

        await act(async () => {
            resolveSave('D:\\tmp\\slow.txt');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(result.current.pendingAttachments).toEqual([]);
        rerender({ sessionKey: 'desktop-user:D:/project-a' });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['D:\\tmp\\slow.txt']);
    });

    it('does not resurrect async attachments after their session is forgotten', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        const sessionKey = 'desktop-user:D:/forgotten-project';
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey } },
        );
        const file = new File(['slow'], 'forgotten.txt', { type: 'text/plain', lastModified: 789 });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: { items: null, files: [file] },
            } as any);
            await Promise.resolve();
        });
        await waitForCondition(() => savePastedFile.mock.calls.length === 1);

        act(() => forgetAIAssistantSessionRounds(sessionKey));
        await act(async () => {
            resolveSave('D:\\tmp\\forgotten.txt');
            await Promise.resolve();
            await Promise.resolve();
        });

        rerender({ sessionKey });
        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('does not resurrect async attachments after the user clears the session attachments', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['slow'], 'cleared.txt', { type: 'text/plain', lastModified: 790 });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: { items: null, files: [file] },
            } as any);
            await Promise.resolve();
        });
        await waitForCondition(() => savePastedFile.mock.calls.length === 1);

        act(() => result.current.setPendingAttachments([]));
        await act(async () => {
            resolveSave('D:\\tmp\\cleared.txt');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('returns a pathless file once its save finishes', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        const { result } = renderHook(() => usePastedImageAttachments('new-task-guide'));
        const file = new File(['contract'], 'brief.pdf', { type: 'application/pdf' });
        let settled: string[] = [];

        act(() => {
            result.current.handlePaste({
                preventDefault: vi.fn(),
                clipboardData: { items: null, files: [file] },
            } as any);
        });
        const pending = result.current.settlePendingAttachments().then(paths => { settled = paths; });
        await waitForCondition(() => savePastedFile.mock.calls.length === 1);
        expect(settled).toEqual([]);

        await act(async () => {
            resolveSave('D:\\tmp\\maclaw-paste\\brief.pdf');
            await pending;
        });

        expect(settled).toEqual(['D:\\tmp\\maclaw-paste\\brief.pdf']);
    });

    it('does not append async attachments after the user replaces the session attachments', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['slow'], 'old.txt', { type: 'text/plain', lastModified: 791 });
        const replacement = { filePath: 'D:\\tmp\\replacement.txt', fileName: 'replacement.txt', extension: '.txt', isImage: false };

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: { items: null, files: [file] },
            } as any);
            await Promise.resolve();
        });
        await waitForCondition(() => savePastedFile.mock.calls.length === 1);

        act(() => result.current.setPendingAttachments([replacement]));
        await act(async () => {
            resolveSave('D:\\tmp\\old.txt');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['D:\\tmp\\replacement.txt']);
    });

    it('ignores async attachments that finish after the hook unmounts', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedFile = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        const { result, unmount } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['slow'], 'unmounted.txt', { type: 'text/plain', lastModified: 792 });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: { items: null, files: [file] },
            } as any);
            await Promise.resolve();
        });
        await waitForCondition(() => savePastedFile.mock.calls.length === 1);

        unmount();
        await act(async () => {
            resolveSave('D:\\tmp\\unmounted.txt');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(consoleError.mock.calls.some(call => String(call[0] || '').includes('unmounted component'))).toBe(false);
    });

    it('attaches a clipboard screenshot only once when items and files expose mismatched metadata', async () => {
        const savePastedImage = vi.fn().mockResolvedValue('D:\\tmp\\paste_meta.png');
        vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mismatched-shot');
        vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const fromItems = new File(['png-bytes'], 'image.png', { type: 'image/png', lastModified: 111 });
        const fromFiles = new File(['png-bytes'], 'screenshot.png', { type: 'image/png', lastModified: 222 });

        await act(async () => {
            result.current.handlePaste({
                preventDefault: vi.fn(),
                clipboardData: {
                    items: [{ kind: 'file', type: 'image/png', getAsFile: () => fromItems }],
                    files: [fromFiles],
                },
            } as any);
            await Promise.resolve();
        });

        await waitForCondition(() => result.current.pendingAttachments.length === 1);
        expect(savePastedImage).toHaveBeenCalledTimes(1);
    });

    it('suppresses the same clipboard image delivered by back-to-back paste events', async () => {
        const savePastedImage = vi.fn().mockResolvedValue('D:\\tmp\\paste_repeat.png');
        vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:repeated-shot');
        vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const first = new File(['png-bytes'], 'image.png', { type: 'image/png', lastModified: 333 });
        const second = new File(['png-bytes'], 'image.png', { type: 'image/png', lastModified: 444 });
        const pasteEvent = (file: File) => ({
            preventDefault: vi.fn(),
            clipboardData: {
                items: [{ kind: 'file', type: 'image/png', getAsFile: () => file }],
                files: [file],
            },
        }) as any;

        await act(async () => {
            result.current.handlePaste(pasteEvent(first));
            result.current.handlePaste(pasteEvent(second));
            await Promise.resolve();
        });

        await waitForCondition(() => result.current.pendingAttachments.length === 1);
        expect(savePastedImage).toHaveBeenCalledTimes(1);
    });

    it('allows the same image to be pasted into different sessions within the duplicate window', async () => {
        const savePastedImage = vi.fn()
            .mockResolvedValueOnce('D:\\tmp\\paste_sess_a.png')
            .mockResolvedValueOnce('D:\\tmp\\paste_sess_b.png');
        vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:cross-session-shot');
        vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey: 'desktop-user:D:/proj-a' } },
        );
        const makeFile = () => new File(['png-bytes'], 'image.png', { type: 'image/png' });
        const pasteEvent = (file: File) => ({
            preventDefault: vi.fn(),
            clipboardData: {
                items: [{ kind: 'file', type: 'image/png', getAsFile: () => file }],
                files: [file],
            },
        }) as any;

        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });
        await waitForCondition(() => result.current.pendingAttachments.length === 1);

        rerender({ sessionKey: 'desktop-user:D:/proj-b' });
        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });
        await waitForCondition(() => result.current.pendingAttachments.length === 1);

        expect(savePastedImage).toHaveBeenCalledTimes(2);
        rerender({ sessionKey: 'desktop-user:D:/proj-a' });
        expect(result.current.pendingAttachments.map(att => att.filePath)).toEqual(['D:\\tmp\\paste_sess_a.png']);
    });

    it('attaches the same image again when a repeat paste arrives after the duplicate window', async () => {
        const savePastedImage = vi.fn()
            .mockResolvedValueOnce('D:\\tmp\\paste_first.png')
            .mockResolvedValueOnce('D:\\tmp\\paste_second.png');
        vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:windowed-shot');
        vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const dateNow = vi.spyOn(Date, 'now').mockReturnValue(1_000_000);
        const makeFile = () => new File(['png-bytes'], 'image.png', { type: 'image/png' });
        const pasteEvent = (file: File) => ({
            preventDefault: vi.fn(),
            clipboardData: {
                items: [{ kind: 'file', type: 'image/png', getAsFile: () => file }],
                files: [file],
            },
        }) as any;

        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });
        await waitForCondition(() => result.current.pendingAttachments.length === 1);

        dateNow.mockReturnValue(1_000_000 + 1600);
        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });

        await waitForCondition(() => result.current.pendingAttachments.length === 2);
        expect(savePastedImage).toHaveBeenCalledTimes(2);
    });

    it('allows an immediate retry paste after a failed attach', async () => {
        const savePastedImage = vi.fn()
            .mockRejectedValueOnce(new Error('boom'))
            .mockResolvedValueOnce('D:\\tmp\\paste_retry.png');
        vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:retry-shot');
        vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const makeFile = () => new File(['png-bytes'], 'image.png', { type: 'image/png' });
        const pasteEvent = (file: File) => ({
            preventDefault: vi.fn(),
            clipboardData: {
                items: [{ kind: 'file', type: 'image/png', getAsFile: () => file }],
                files: [file],
            },
        }) as any;

        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });
        await waitForCondition(() => consoleError.mock.calls.length === 1);
        expect(result.current.pendingAttachments).toEqual([]);

        await act(async () => {
            result.current.handlePaste(pasteEvent(makeFile()));
            await Promise.resolve();
        });

        await waitForCondition(() => result.current.pendingAttachments.length === 1);
        expect(savePastedImage).toHaveBeenCalledTimes(2);
    });

    it('revokes image preview URLs when an async image attachment is rejected by a reset', async () => {
        let resolveSave!: (path: string) => void;
        const savePastedImage = vi.fn(() => new Promise<string>((resolve) => { resolveSave = resolve; }));
        const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:rejected-image');
        const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        (window as any).go = { main: { App: { SavePastedImage: savePastedImage } } };
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
        const file = new File(['png'], 'rejected.png', { type: 'image/png', lastModified: 793 });

        await act(async () => {
            result.current.handleDrop({
                preventDefault: vi.fn(),
                dataTransfer: { items: null, files: [file] },
            } as any);
            await Promise.resolve();
        });
        await waitForCondition(() => savePastedImage.mock.calls.length === 1);

        act(() => result.current.setPendingAttachments([]));
        await act(async () => {
            resolveSave('D:\\tmp\\rejected.png');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(createObjectURL).toHaveBeenCalledWith(file);
        expect(revokeObjectURL).toHaveBeenCalledWith('blob:rejected-image');
        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('keeps blob preview URLs alive across session switches and revokes them when removed', () => {
        const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
        const { result, rerender } = renderHook(
            ({ sessionKey }) => usePastedImageAttachments(sessionKey),
            { initialProps: { sessionKey: 'desktop-user:D:/project-a' } },
        );

        act(() => {
            result.current.setPendingAttachments([{
                filePath: 'D:\\work\\image.png',
                fileName: 'image.png',
                extension: '.png',
                isImage: true,
                thumbnailDataUrl: 'blob:preview-a',
            }]);
        });

        rerender({ sessionKey: 'desktop-user:D:/project-b' });
        expect(result.current.pendingAttachments).toEqual([]);
        expect(revokeObjectURL).not.toHaveBeenCalledWith('blob:preview-a');

        rerender({ sessionKey: 'desktop-user:D:/project-a' });
        expect(result.current.pendingAttachments.map(att => att.thumbnailDataUrl)).toEqual(['blob:preview-a']);

        act(() => result.current.setPendingAttachments([]));
        expect(revokeObjectURL).toHaveBeenCalledWith('blob:preview-a');
    });

    it('attaches native file paths directly (macOS/Linux/Windows) and classifies images', () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));

        act(() => {
            result.current.attachFilePaths([
                '/Users/alice/screenshot.png',
                ' /Users/alice/report.pdf ',
                '/Users/alice/screenshot.png',
                '',
            ]);
        });

        expect(result.current.pendingAttachments).toEqual([
            {
                filePath: '/Users/alice/screenshot.png',
                isImage: true,
                fileName: 'screenshot.png',
                extension: '.png',
            },
            {
                filePath: '/Users/alice/report.pdf',
                isImage: false,
                fileName: 'report.pdf',
                extension: '.pdf',
            },
        ]);
    });

    it('ignores native file path drops while disabled', () => {
        const { result } = renderHook(() => usePastedImageAttachments('desktop-user', { disabled: true }));

        act(() => {
            result.current.attachFilePaths(['/Users/alice/report.pdf']);
        });

        expect(result.current.pendingAttachments).toEqual([]);
    });

    it('prefers native file paths over HTML5 fallback on Windows WebView2 without duplicating', () => {
        vi.useFakeTimers();
        const savePastedFile = vi.fn(async () => 'C:\\temp\\copied.pdf');
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        (window as any).chrome = { webview: { postMessageWithAdditionalObjects: vi.fn() } };
        (window as any)._wails = { flags: { enableFileDrop: true } };

        const dropZone = document.createElement('div');
        dropZone.setAttribute('data-file-drop-target', 'ai-composer');
        document.body.appendChild(dropZone);

        try {
            const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
            const file = new File(['pdf-bytes'], 'report.pdf', { type: 'application/pdf', lastModified: 901 });

            act(() => {
                result.current.handleDrop({
                    target: dropZone,
                    preventDefault: vi.fn(),
                    stopPropagation: vi.fn(),
                    dataTransfer: { types: ['Files'], items: null, files: [file] },
                } as any);
            });

            // Native path drop arrives shortly after on Windows WebView2.
            act(() => {
                result.current.attachFilePaths(['C:\\Users\\alice\\Documents\\report.pdf']);
            });

            act(() => {
                vi.advanceTimersByTime(500);
            });

            expect(savePastedFile).not.toHaveBeenCalled();
            expect(result.current.pendingAttachments).toEqual([
                {
                    filePath: 'C:\\Users\\alice\\Documents\\report.pdf',
                    isImage: false,
                    fileName: 'report.pdf',
                    extension: '.pdf',
                },
            ]);
        } finally {
            dropZone.remove();
            delete (window as any).chrome;
            delete (window as any)._wails;
            vi.useRealTimers();
        }
    });

    it('falls back to HTML5 file save on Windows WebView2 if native path drop does not arrive', async () => {
        vi.useFakeTimers();
        const savePastedFile = vi.fn(async () => 'C:\\temp\\virtual.txt');
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        (window as any).chrome = { webview: { postMessageWithAdditionalObjects: vi.fn() } };
        (window as any)._wails = { flags: { enableFileDrop: true } };

        const dropZone = document.createElement('div');
        dropZone.setAttribute('data-file-drop-target', 'ai-composer');
        document.body.appendChild(dropZone);

        try {
            const { result } = renderHook(() => usePastedImageAttachments('desktop-user'));
            const file = new File(['hello'], 'virtual.txt', { type: 'text/plain', lastModified: 902 });

            act(() => {
                result.current.handleDrop({
                    target: dropZone,
                    preventDefault: vi.fn(),
                    stopPropagation: vi.fn(),
                    dataTransfer: { types: ['Files'], items: null, files: [file] },
                } as any);
            });

            expect(savePastedFile).not.toHaveBeenCalled();

            await act(async () => {
                vi.advanceTimersByTime(150);
            });

            vi.useRealTimers();
            await waitForCondition(() => result.current.pendingAttachments.length === 1);
            expect(savePastedFile).toHaveBeenCalledTimes(1);
            expect(result.current.pendingAttachments[0]?.filePath).toBe('C:\\temp\\virtual.txt');
        } finally {
            dropZone.remove();
            delete (window as any).chrome;
            delete (window as any)._wails;
            vi.useRealTimers();
        }
    });

    it('settlePendingAttachments waits for a deferred Windows WebView2 drop until native path arrives', async () => {
        vi.useFakeTimers();
        const savePastedFile = vi.fn(async () => 'C:\\temp\\copied.pdf');
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        (window as any).chrome = { webview: { postMessageWithAdditionalObjects: vi.fn() } };
        (window as any)._wails = { flags: { enableFileDrop: true } };

        const dropZone = document.createElement('div');
        dropZone.setAttribute('data-file-drop-target', 'ai-composer');
        document.body.appendChild(dropZone);

        try {
            const { result } = renderHook(() => usePastedImageAttachments('new-task-guide'));
            const file = new File(['pdf'], 'spec.pdf', { type: 'application/pdf', lastModified: 903 });

            act(() => {
                result.current.handleDrop({
                    target: dropZone,
                    preventDefault: vi.fn(),
                    stopPropagation: vi.fn(),
                    dataTransfer: { types: ['Files'], items: null, files: [file] },
                } as any);
            });

            let settled: string[] | null = null;
            const settlePromise = result.current.settlePendingAttachments().then((paths) => {
                settled = paths;
                return paths;
            });

            await act(async () => {
                await Promise.resolve();
            });
            expect(settled).toBeNull();

            act(() => {
                result.current.attachFilePaths(['C:\\Users\\alice\\spec.pdf']);
            });

            const resolvedPaths = await settlePromise;
            expect(resolvedPaths).toEqual(['C:\\Users\\alice\\spec.pdf']);
            expect(savePastedFile).not.toHaveBeenCalled();
        } finally {
            dropZone.remove();
            delete (window as any).chrome;
            delete (window as any)._wails;
            vi.useRealTimers();
        }
    });

    it('cancels a deferred Windows WebView2 fallback drop when attachments are cleared', () => {
        vi.useFakeTimers();
        const savePastedFile = vi.fn(async () => 'C:\\temp\\stale.txt');
        (window as any).go = { main: { App: { SavePastedFile: savePastedFile } } };
        (window as any).chrome = { webview: { postMessageWithAdditionalObjects: vi.fn() } };
        (window as any)._wails = { flags: { enableFileDrop: true } };

        const dropZone = document.createElement('div');
        dropZone.setAttribute('data-file-drop-target', 'ai-composer');
        document.body.appendChild(dropZone);

        try {
            const { result } = renderHook(() => usePastedImageAttachments('new-task-guide'));
            const file = new File(['stale'], 'stale.txt', { type: 'text/plain', lastModified: 904 });

            act(() => {
                result.current.handleDrop({
                    target: dropZone,
                    preventDefault: vi.fn(),
                    stopPropagation: vi.fn(),
                    dataTransfer: { types: ['Files'], items: null, files: [file] },
                } as any);
            });

            act(() => {
                result.current.setPendingAttachments([]);
            });

            act(() => {
                vi.advanceTimersByTime(250);
            });

            expect(savePastedFile).not.toHaveBeenCalled();
            expect(result.current.pendingAttachments).toEqual([]);
        } finally {
            dropZone.remove();
            delete (window as any).chrome;
            delete (window as any)._wails;
            vi.useRealTimers();
        }
    });
});
