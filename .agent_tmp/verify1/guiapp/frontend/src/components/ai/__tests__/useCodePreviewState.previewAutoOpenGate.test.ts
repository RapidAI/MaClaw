/**
 * 设置 → UI 设置 → 预览窗口自动弹出=off must stop file changes from popping
 * the preview pane open, while the changed files still land as tabs so a
 * manually opened pane shows them. The switch only gates diffs. A web
 * page or an image still opens and takes the view.
 *
 * The gate is a module flag (previewAutoOpenSetting) the code:file_update
 * handler reads at event time. With it off, force_open / auto_open_preview are
 * stripped AFTER the latex/task-result preparers (prepareLatexResultFile
 * re-adds forceOpen for result writes), so applyFileUpdate never sees an
 * open request and cannot set active=true or clear userClosed.
 * A later diff still lands as a tab, but it does not take the selection
 * away from the web page or image already on screen. An open pane does
 * not jump from one source file to another.
 */
import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';

const eventHandlers = new Map<string, (data: any) => void>();

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (name: string, cb: (data: any) => void) => {
        eventHandlers.set(name, cb);
        return () => { eventHandlers.delete(name); };
    },
    EventsOff: vi.fn(),
}));

import {
    notePreviewAutoOpenGate,
    previewAutoOpenGateOpen,
    previewAutoOpenHoldsSelection,
    previewAutoOpenKeepsImage,
    previewAutoOpenKeepsShownSurface,
    previewAutoOpenKeepsWebSurface,
    previewAutoOpenRasterImage,
    publishPreviewAutoOpen,
    resetPreviewAutoOpenGateForTests,
    resetPreviewAutoOpenSaveQueue,
} from '../previewAutoOpenSetting';
import { applyClosePanel, initialState, useCodePreviewState } from '../useCodePreviewState';

function emitFileUpdate(data: any) {
    const handler = eventHandlers.get('code:file_update');
    expect(handler).toBeTruthy();
    act(() => { handler?.(data); });
}

function modifyEvent(overrides: Record<string, unknown> = {}) {
    return {
        file_path: 'docs/plan.md',
        content: '# plan',
        op_type: 'create',
        project_path: 'D:/tasks/workflow',
        session_id: 'session-1',
        force_open: true,
        ...overrides,
    };
}

afterEach(() => {
    resetPreviewAutoOpenGateForTests();
    resetPreviewAutoOpenSaveQueue();
});

describe('preview auto-open gate', () => {
    it('defaults to open (today\'s behavior)', () => {
        expect(previewAutoOpenGateOpen()).toBe(true);
    });

    it('a force_open write opens the pane while the switch is on', () => {
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        emitFileUpdate(modifyEvent());
        expect(result.current.state.active).toBe(true);
        expect(result.current.state.files.has('docs/plan.md')).toBe(true);
    });

    it('keeps a web page and an image, and leaves diffs behind the switch', () => {
        expect(previewAutoOpenKeepsWebSurface({ filePath: 'web/index.html' })).toBe(true);
        expect(previewAutoOpenKeepsWebSurface({ fileName: 'icon.svg', language: 'image' })).toBe(true);
        expect(previewAutoOpenKeepsWebSurface({ filePath: 'src/main.go', language: 'go' })).toBe(false);
        expect(previewAutoOpenKeepsWebSurface({ filePath: 'docs/plan.md', content: 'https://example.com/a' } as { filePath: string })).toBe(false);
        expect(previewAutoOpenKeepsWebSurface({ filePath: 'notes.txt', content: '<!doctype html><h1>Hi</h1>' } as { filePath: string })).toBe(false);
        expect(previewAutoOpenKeepsWebSurface({ filePath: 'https://example.com/app' })).toBe(false);
        expect(previewAutoOpenKeepsImage({ filePath: 'assets/shot.png' })).toBe(true);
        expect(previewAutoOpenKeepsImage({ fileName: 'icon.svg' })).toBe(true);
        expect(previewAutoOpenKeepsImage({ filePath: 'src/main.go' })).toBe(false);
        expect(previewAutoOpenKeepsShownSurface({ filePath: 'assets/shot.png' })).toBe(true);
        expect(previewAutoOpenKeepsShownSurface({ filePath: 'docs/plan.md' })).toBe(false);
        expect(previewAutoOpenRasterImage({ filePath: 'assets/shot.png' })).toBe(true);
        expect(previewAutoOpenRasterImage({ fileName: 'icon.svg' })).toBe(false);
        expect(previewAutoOpenRasterImage({ filePath: 'web/index.html' })).toBe(false);
    });

    it('a diff does not cover a web page or an image while the switch is off', () => {
        const hold = (selected: { filePath: string }, incoming: { filePath: string }, paneOpen: boolean) => previewAutoOpenHoldsSelection({
            paneOpen,
            selectedPath: selected.filePath,
            selected,
            incoming,
        });
        expect(hold({ filePath: 'web/index.html' }, { filePath: 'src/main.go' }, true)).toBe(false);
        notePreviewAutoOpenGate(false);
        expect(hold({ filePath: 'web/index.html' }, { filePath: 'src/main.go' }, true)).toBe(true);
        expect(hold({ filePath: 'assets/shot.png' }, { filePath: 'src/main.go' }, true)).toBe(true);
        expect(hold({ filePath: 'web/index.html' }, { filePath: 'web/index.html' }, true)).toBe(false);
        expect(hold({ filePath: 'web/index.html' }, { filePath: 'assets/shot.png' }, true)).toBe(false);
        expect(hold({ filePath: 'web/index.html' }, { filePath: 'icon.svg' }, true)).toBe(false);
        expect(hold({ filePath: 'src/main.go' }, { filePath: 'src/other.go' }, true)).toBe(true);
        expect(hold({ filePath: 'src/main.go' }, { filePath: 'src/other.go' }, false)).toBe(false);
    });

    it('with the switch off, a web page still opens the pane', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));

        emitFileUpdate(modifyEvent({
            file_path: 'web/index.html',
            file_name: 'index.html',
            content: '<h1>Hi</h1>',
            language: 'html',
        }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.files.has('web/index.html')).toBe(true);
        expect(result.current.state.userClosed).toBe(false);
    });

    it('with the switch off, a web page reopens a pane the user closed', () => {
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        emitFileUpdate(modifyEvent());
        act(() => { result.current.closePanel(); });
        notePreviewAutoOpenGate(false);

        emitFileUpdate(modifyEvent({
            file_path: 'web/index.html',
            file_name: 'index.html',
            content: '<h1>Hi</h1>',
            language: 'html',
        }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.userClosed).toBe(false);
    });

    it('with the switch off, a later source write does not cover the open web page', () => {
        notePreviewAutoOpenGate(false);
        const onWrite = vi.fn();
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true, { onAgentFileWrite: onWrite }));

        emitFileUpdate(modifyEvent({
            file_path: 'web/index.html',
            file_name: 'index.html',
            content: '<h1>Hi</h1>',
            language: 'html',
        }));
        expect(result.current.state.activeFilePath).toBe('web/index.html');
        expect(onWrite).toHaveBeenCalledTimes(1);

        emitFileUpdate(modifyEvent({
            file_path: 'src/main.go',
            file_name: 'main.go',
            content: 'package main\n',
            language: 'go',
            op_type: 'modify',
        }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.activeFilePath).toBe('web/index.html');
        expect(result.current.state.files.has('src/main.go')).toBe(true);
        expect(result.current.state.files.get('web/index.html')?.content).toBe('<h1>Hi</h1>');
        expect(onWrite).toHaveBeenCalledTimes(1);

        emitFileUpdate(modifyEvent({
            file_path: 'web/index.html',
            file_name: 'index.html',
            content: '<h1>Next</h1>',
            language: 'html',
            op_type: 'modify',
        }));
        expect(result.current.state.activeFilePath).toBe('web/index.html');
        expect(result.current.state.files.get('web/index.html')?.content).toBe('<h1>Next</h1>');
        expect(onWrite).toHaveBeenCalledTimes(2);
    });

    it('with the switch off, an open pane does not jump to a later source file', () => {
        const onWrite = vi.fn();
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true, { onAgentFileWrite: onWrite }));
        emitFileUpdate(modifyEvent());
        expect(onWrite).toHaveBeenCalledTimes(1);
        notePreviewAutoOpenGate(false);

        emitFileUpdate(modifyEvent({ file_path: 'docs/other.md', content: '# other' }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.activeFilePath).toBe('docs/plan.md');
        expect(result.current.state.files.has('docs/other.md')).toBe(true);
        expect(onWrite).toHaveBeenCalledTimes(1);
    });

    it('with the switch off, a closed pane records the latest source file', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));

        emitFileUpdate(modifyEvent());
        emitFileUpdate(modifyEvent({ file_path: 'docs/other.md', content: '# other' }));

        expect(result.current.state.active).toBe(false);
        expect(result.current.state.activeFilePath).toBe('docs/other.md');
        expect(result.current.state.files.has('docs/plan.md')).toBe(true);
    });

    it('with the switch off, an image still opens and a later diff does not cover it', () => {
        notePreviewAutoOpenGate(false);
        const onWrite = vi.fn();
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true, { onAgentFileWrite: onWrite }));

        emitFileUpdate(modifyEvent({
            file_path: 'assets/shot.png',
            file_name: 'shot.png',
            abs_path: 'D:/tasks/workflow/assets/shot.png',
            content: '',
            language: 'image',
        }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(result.current.state.files.get('assets/shot.png')?.absPath).toBe('D:/tasks/workflow/assets/shot.png');
        expect(onWrite).toHaveBeenCalledTimes(1);

        emitFileUpdate(modifyEvent({
            file_path: 'src/main.go',
            file_name: 'main.go',
            content: 'package main\n',
            language: 'go',
            op_type: 'modify',
        }));

        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(result.current.state.files.has('src/main.go')).toBe(true);
        expect(onWrite).toHaveBeenCalledTimes(1);
    });

    it('with the switch off, an image takes the view from an open web page', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));

        emitFileUpdate(modifyEvent({
            file_path: 'web/index.html',
            file_name: 'index.html',
            content: '<h1>Hi</h1>',
            language: 'html',
        }));
        emitFileUpdate(modifyEvent({
            file_path: 'assets/shot.png',
            file_name: 'shot.png',
            abs_path: 'D:/tasks/workflow/assets/shot.png',
            content: '',
            language: 'image',
        }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(result.current.state.files.has('web/index.html')).toBe(true);
    });

    it('with the switch off, a rewritten image stores the new revision and stays selected', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        const image = {
            file_path: 'assets/shot.png',
            file_name: 'shot.png',
            abs_path: 'D:/tasks/workflow/assets/shot.png',
            content: '',
            language: 'image',
            preview_revision: '100:6',
        };

        emitFileUpdate(modifyEvent(image));
        const stored = result.current.state.files.get('assets/shot.png');
        expect(stored?.previewRevision).toBe('100:6');
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');

        emitFileUpdate(modifyEvent(image));
        expect(result.current.state.files.get('assets/shot.png')?.updatedAt).toBe(stored?.updatedAt);
        expect(result.current.state.files.get('assets/shot.png')?.previewRevision).toBe('100:6');

        emitFileUpdate(modifyEvent({ ...image, preview_revision: '200:8' }));
        expect(result.current.state.files.get('assets/shot.png')?.previewRevision).toBe('200:8');
        expect(result.current.state.activeFilePath).toBe('assets/shot.png');
        expect(result.current.state.active).toBe(true);
    });

    it('with the switch off, a write lands as a tab but never opens the pane', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));

        emitFileUpdate(modifyEvent());

        expect(result.current.state.active).toBe(false);
        expect(result.current.state.files.has('docs/plan.md')).toBe(true);

        // The user's closed state survives: a later auto_open_preview event
        // must not resurrect the pane either.
        emitFileUpdate(modifyEvent({ file_path: 'docs/other.md', auto_open_preview: true, force_open: false }));
        expect(result.current.state.active).toBe(false);
        expect(result.current.state.files.has('docs/other.md')).toBe(true);
    });

    it('with the switch off, a user-closed pane is not flagged reopened', () => {
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        emitFileUpdate(modifyEvent());
        act(() => { result.current.closePanel(); });
        expect(result.current.state.userClosed).toBe(true);

        notePreviewAutoOpenGate(false);
        emitFileUpdate(modifyEvent({ file_path: 'docs/next.md', content: '# next', op_type: 'create' }));

        expect(result.current.state.active).toBe(false);
        expect(result.current.state.userClosed).toBe(true);
        expect(result.current.state.files.has('docs/next.md')).toBe(true);
    });

    it('an already-open pane keeps following updates while the switch is off', () => {
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        emitFileUpdate(modifyEvent());
        expect(result.current.state.active).toBe(true);

        notePreviewAutoOpenGate(false);
        emitFileUpdate(modifyEvent({ file_path: 'docs/plan.md', content: '# plan v2', op_type: 'modify', original: '# plan' }));

        expect(result.current.state.active).toBe(true);
        expect(result.current.state.files.get('docs/plan.md')?.content).toBe('# plan v2');
    });

    it('publishPreviewAutoOpen moves the gate immediately, before the save resolves', async () => {
        const draft = { current: null as boolean | null };
        const shown: boolean[] = [];
        const done = { off: () => {}, on: () => {} };
        const save = (enabled: boolean) => new Promise<void>((resolve) => {
            done[enabled ? 'on' : 'off'] = resolve;
        });
        publishPreviewAutoOpen(false, draft, (value) => shown.push(value), save, async () => true);
        expect(shown).toEqual([false]);
        expect(previewAutoOpenGateOpen()).toBe(false);

        publishPreviewAutoOpen(true, draft, (value) => shown.push(value), save, async () => true);
        expect(previewAutoOpenGateOpen()).toBe(true);

        done.off();
        done.on();
        await new Promise((resolve) => setTimeout(resolve, 0));
        resetPreviewAutoOpenSaveQueue();
    });

    it('a failed save falls back to the stored value and moves the gate with it', async () => {
        const draft = { current: null as boolean | null };
        const shown: boolean[] = [];
        let release!: () => void;
        const save = () => new Promise<void>((_resolve, reject) => {
            release = () => reject(new Error('patch failed'));
        });
        // The read says the stored value stayed on: the shown off value must
        // revert, and the gate must follow so file events keep popping.
        publishPreviewAutoOpen(false, draft, (value) => shown.push(value), save, async () => true);
        expect(previewAutoOpenGateOpen()).toBe(false);
        release();
        await new Promise((resolve) => setTimeout(resolve, 0));
        expect(shown).toEqual([false, true]);
        expect(previewAutoOpenGateOpen()).toBe(true);
        expect(draft.current).toBeNull();
        resetPreviewAutoOpenSaveQueue();
    });

    it('a manually reopened pane shows the files recorded while the gate was closed', () => {
        notePreviewAutoOpenGate(false);
        const { result } = renderHook(() => useCodePreviewState('D:/tasks/workflow', true));
        emitFileUpdate(modifyEvent());
        expect(result.current.state.active).toBe(false);

        act(() => { result.current.reopenPanel(); });
        expect(result.current.state.active).toBe(true);
        expect(result.current.state.files.has('docs/plan.md')).toBe(true);
    });
});

describe('applyClosePanel with the gate', () => {
    it('closePanel still parks the pane as user-closed', () => {
        const state = applyClosePanel({ ...initialState(), active: true });
        expect(state.active).toBe(false);
        expect(state.userClosed).toBe(true);
    });
});
