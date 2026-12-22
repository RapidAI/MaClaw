import { StrictMode } from 'react';
import { readFileSync } from 'node:fs';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mockState = vi.hoisted(() => {
    const byName = new Map<string, Array<(payload: unknown) => void>>();
    return {
        byName,
        EventsOn: vi.fn((name: string, cb: (payload: unknown) => void) => {
            const list = byName.get(name) ?? [];
            list.push(cb);
            byName.set(name, list);
            return () => {
                const named = byName.get(name);
                if (!named) return;
                const i = named.indexOf(cb);
                if (i >= 0) named.splice(i, 1);
            };
        }),
        SkydiveStatus: vi.fn(),
        startCapture: vi.fn(),
        captureCleanup: vi.fn(),
        lastCaptureOptions: null as null | {
            onLevel?: (rms: number) => void;
            onPartial?: (text: string) => void;
            onCancelMark?: () => void;
            onError?: (err: unknown) => void;
            onFatal?: (err: unknown) => void;
            onReady?: () => void;
        },
    };
});

vi.mock('../../ai/skydivePartialClock', () => ({
    startSkydivePartialCapture: mockState.startCapture,
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SkydiveStatus: mockState.SkydiveStatus,
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: mockState.EventsOn,
}));

import SkydiveWorkWindow from '../SkydiveWorkWindow';
import { SKYDIVE_INITIAL_STATE } from '../../layout/skydiveStatus';

function emit(name: string, payload: unknown) {
    const handlers = mockState.byName.get(name) ?? [];
    for (const handler of handlers) handler(payload);
}

function card(): HTMLElement {
    return screen.getByTestId('skydive-work-card');
}

function workRoot(): HTMLElement {
    return document.querySelector('.skydive-work') as HTMLElement;
}

beforeEach(() => {
    mockState.byName.clear();
    mockState.EventsOn.mockClear();
    mockState.SkydiveStatus.mockReset();
    mockState.SkydiveStatus.mockResolvedValue({ ...SKYDIVE_INITIAL_STATE, seq: 1 });
    mockState.captureCleanup.mockReset();
    mockState.lastCaptureOptions = null;
    mockState.startCapture.mockReset().mockImplementation((options: unknown) => {
        mockState.lastCaptureOptions = options as typeof mockState.lastCaptureOptions;
        return mockState.captureCleanup;
    });
    Reflect.deleteProperty(window, 'go');
});

afterEach(() => {
    cleanup();
    Reflect.deleteProperty(window, 'go');
});

function installWorkMicBindings(app: Record<string, unknown>) {
    Object.defineProperty(window, 'go', {
        configurable: true,
        value: { main: { App: app } },
    });
}

describe('SkydiveWorkWindow', () => {
    it('renders the G5 mini-bar when work_card_compact is set', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_compact: true });
            emit('skydive:partial', { text: '把这份表格另存到桌面' });
        });
        expect(screen.getByTestId('skydive-work-card-compact')).toBeDefined();
        expect(screen.getByTestId('skydive-work-compact-hint').textContent).toContain('停止');
        // The compact fold keeps the operator informed: the heard sentence
        // renders on the live line, not only in the full card.
        expect(screen.getByTestId('skydive-work-compact-text').textContent).toContain('把这份表格另存到桌面');
        expect(screen.getByText('聆听中')).toBeDefined();
        // The full card markers (transcript block, caption) stay folded away.
        expect(screen.queryByTestId('skydive-work-partial')).toBeNull();
        expect(workRoot().classList.contains('skydive-work--compact')).toBe(true);
    });

    it('mini-bar live line carries the streamed caption while acting', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'acting', work_card_compact: true });
            emit('ai-assistant-token', { request_id: 'skydive-1', text: '正在点击导出按钮' });
        });
        expect(screen.getByTestId('skydive-work-compact-text').textContent).toContain('正在点击导出按钮');
        expect(screen.getByText('执行中')).toBeDefined();
    });

    it('mini-bar parks a confirm on the amber lane with a countdown chip', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', {
                seq: 2, armed: true, phase: 'on', work_card_compact: true,
                pending_confirm: { tool: 'computer_key', summary: '按 enter 键', expires_at: Math.floor(Date.now() / 1000) + 9 },
            });
        });
        const text = screen.getByTestId('skydive-work-compact-text');
        expect(text.getAttribute('data-tone')).toBe('confirm');
        expect(text.textContent).toContain('按 enter 键');
        expect(text.textContent).toContain('「确认」');
        expect(text.textContent).toContain('「算了」');
        const chip = document.querySelector('.skydive-work__card--compact .skydive-panel__chip') as HTMLElement | null;
        expect(chip?.getAttribute('data-confirm')).toBe('true');
        expect(chip?.textContent).toContain('待确认');
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on', work_card_compact: true });
        });
        // The bump clears the park; the live line returns to the transcript.
        expect(document.querySelector("[data-testid='skydive-work-compact-text']")?.getAttribute('data-tone')).toBe('normal');
    });

    it('mini-bar confirm chip omits the countdown when no expiry was sent', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            // Older payloads may carry pending_confirm without expires_at; a
            // bare 「待确认」 must not render as the dangling 「待确认 s」.
            emit('skydive:status', {
                seq: 2, armed: true, phase: 'on', work_card_compact: true,
                pending_confirm: { tool: 'computer_key', summary: '按 enter 键' },
            });
        });
        const chip = document.querySelector('.skydive-work__card--compact .skydive-panel__chip') as HTMLElement | null;
        expect(chip?.textContent).toBe('待确认');
        expect(screen.getByTestId('skydive-work-compact-text').textContent).toContain('按 enter 键');
    });

    it('renders the listening state with the partial text from events', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
            emit('skydive:partial', { text: '把这份表格另存到桌面' });
        });
        expect(screen.getByTestId('skydive-work-partial').textContent).toContain('把这份表格另存到桌面');
        expect(screen.getByText('聆听中')).toBeDefined();
        expect(workRoot().getAttribute('data-state')).toBe('on');
    });

    it('is a pure HUD: no interactive controls, the hint teaches the stop gestures', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
        });
        // The window is WS_EX_TRANSPARENT click-through — a rendered button
        // would be dead and a lie. The stop gestures live in the hint.
        expect(document.querySelectorAll('button').length).toBe(0);
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('「停止」');
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('Ctrl+Shift+M');
        expect(screen.getByTestId('skydive-work-hint').textContent).not.toContain('回布宝侧栏');
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on', stop_shortcut_available: false, stop_shortcut: 'Ctrl+Shift+M' });
        });
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('托盘恢复主窗口');
    });

    it('seeds the transcript line from the status utterance when it mounts mid-listening', async () => {
        mockState.SkydiveStatus.mockResolvedValue({
            seq: 3,
            armed: true,
            phase: 'on',
            utterance: '先点保存按钮',
        });
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => {
            expect(screen.getByTestId('skydive-work-partial').textContent).toContain('先点保存按钮');
        });
    });

    it('does not seed the transcript from a stale utterance on an off status', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
            emit('skydive:partial', { text: '当前的句子' });
            emit('skydive:status', { seq: 3, armed: false, phase: 'off', utterance: '上一轮的旧句子' });
        });
        const partial = screen.queryByTestId('skydive-work-partial');
        if (partial) {
            expect(partial.textContent).not.toContain('上一轮的旧句子');
        }
    });

    it('ignores a stale status for the transcript seed (seq gate)', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 5, armed: true, phase: 'on', utterance: '新的句子' });
        });
        expect(screen.getByTestId('skydive-work-partial').textContent).toContain('新的句子');
        act(() => {
            emit('skydive:status', { seq: 4, armed: true, phase: 'on', utterance: '旧句子' });
        });
        const partial = screen.getByTestId('skydive-work-partial').textContent ?? '';
        expect(partial).toContain('新的句子');
        expect(partial).not.toContain('旧句子');
    });

    it('clears transcript and caption when a listening status empties the utterance (cancel mark)', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
            emit('skydive:partial', { text: '关闭这个窗口' });
            emit('ai-assistant-token', { request_id: 'skydive-1', text: '正在点击关闭按钮' });
        });
        expect(screen.getByTestId('skydive-work-caption').textContent).toBe('正在点击关闭按钮');
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on', utterance: '' });
        });
        const partial = screen.getByTestId('skydive-work-partial').textContent ?? '';
        expect(partial).not.toContain('关闭这个窗口');
        expect(screen.queryByTestId('skydive-work-caption')).toBeNull();
    });

    it('switches to acting copy and clears the partial, keeping the caption', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
            emit('skydive:partial', { text: '关闭这个窗口' });
            emit('ai-assistant-token', { request_id: 'skydive-1', text: '正在点击关闭按钮' });
        });
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'acting' });
        });
        expect(workRoot().getAttribute('data-state')).toBe('acting');
        const partial = screen.getByTestId('skydive-work-partial').textContent ?? '';
        expect(partial).not.toContain('关闭这个窗口');
        expect(screen.getByTestId('skydive-work-caption').textContent).toBe('正在点击关闭按钮');
        expect(screen.getByText('执行中')).toBeDefined();
    });

    it('ignores assistant tokens that are not skydive captions', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
            emit('ai-assistant-token', { request_id: 'req-9', text: '普通聊天回复' });
        });
        expect(screen.queryByTestId('skydive-work-caption')).toBeNull();
    });

    it('draws the waveform from forwarded microphone levels', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
        });
        act(() => {
            for (let i = 0; i < 40; i++) emit('skydive:levels', 0.05 + (i % 5) * 0.05);
        });
        const bars = document.querySelectorAll('.skydive-wave__bar');
        expect(bars.length).toBeGreaterThan(0);
        // At least one bar must rise above the silence floor: the levels
        // arrived and mapped through the shared height curve.
        const rising = Array.from(bars).some((bar) => {
            const height = Number.parseFloat((bar as HTMLElement).style.height);
            return Number.isFinite(height) && height > 20;
        });
        expect(rising).toBe(true);
    });

    it('follows a theme change broadcast while the card stays mounted', async () => {
        const root = document.documentElement;
        const previous = {
            theme: root.getAttribute('data-ai-theme'),
            dark: root.getAttribute('data-ai-dark-scheme'),
            light: root.getAttribute('data-ai-light-scheme'),
            boot: root.getAttribute('data-boot-theme'),
            colorScheme: root.style.colorScheme,
        };
        const restore = (name: string, value: string | null) => {
            if (value !== null) root.setAttribute(name, value);
            else root.removeAttribute(name);
        };
        try {
            render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
            await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
            act(() => {
                emit('ui-appearance:changed', { themeMode: 'dark', darkScheme: 'onyx', lightScheme: 'paper' });
            });
            // The card re-stamps the shell theme on the document element — the
            // same attributes the boot script wrote and the theme CSS matches.
            expect(root.getAttribute('data-ai-theme')).toBe('dark');
            expect(root.getAttribute('data-ai-dark-scheme')).toBe('onyx');
            expect(root.getAttribute('data-ai-light-scheme')).toBeNull();
            expect(root.style.colorScheme).toBe('dark');
            act(() => {
                emit('ui-appearance:changed', { themeMode: 'light', darkScheme: 'onyx', lightScheme: 'paper' });
            });
            expect(root.getAttribute('data-ai-theme')).toBe('light');
            expect(root.getAttribute('data-ai-dark-scheme')).toBeNull();
            expect(root.getAttribute('data-ai-light-scheme')).toBe('paper');
        } finally {
            restore('data-ai-theme', previous.theme);
            restore('data-ai-dark-scheme', previous.dark);
            restore('data-ai-light-scheme', previous.light);
            restore('data-boot-theme', previous.boot);
            root.style.colorScheme = previous.colorScheme;
        }
    });

    it('ignores an appearance payload without a valid theme mode', async () => {
        const root = document.documentElement;
        const before = root.getAttribute('data-ai-theme');
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('ui-appearance:changed', { darkScheme: 'onyx' });
        });
        // A payload without a mode must not touch the shell theme.
        expect(root.getAttribute('data-ai-theme')).toBe(before);
    });

    it('shows the pending-confirm summary with a countdown while a key is parked', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', {
                seq: 2, armed: true, phase: 'on',
                pending_confirm: { tool: 'computer_key', summary: '按 enter 键', expires_at: Math.floor(Date.now() / 1000) + 9 },
            });
        });
        const row = screen.getByTestId('skydive-work-pending-confirm');
        expect(row.textContent).toContain('等待确认：按 enter 键');
        expect(row.textContent).toContain('说「确认」放行');
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on' });
        });
        expect(screen.queryByTestId('skydive-work-pending-confirm')).toBeNull();
    });

    it('claims the mic only once the native card is shown, reports live onReady and releases on stop', async () => {
        const claim = vi.fn().mockResolvedValue(31);
        const live = vi.fn().mockResolvedValue(true);
        const release = vi.fn().mockResolvedValue(undefined);
        installWorkMicBindings({
            SkydiveClaimWorkCardMic: claim,
            SkydiveWorkCardMicLive: live,
            SkydiveReleaseWorkCardMic: release,
            SkydiveWorkCardMicFailed: vi.fn(),
        });
        render(<SkydiveWorkWindow />);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_shown: false });
        });
        expect(claim).not.toHaveBeenCalled();
        expect(mockState.startCapture).not.toHaveBeenCalled();

        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on', work_card_shown: true });
        });
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
        expect(claim).toHaveBeenCalledTimes(1);
        expect(live).not.toHaveBeenCalled();

        act(() => { mockState.lastCaptureOptions?.onReady?.(); });
        await waitFor(() => expect(live).toHaveBeenCalledWith(31));

        // on→acting keeps the same capture stream open.
        act(() => {
            emit('skydive:status', { seq: 4, armed: true, phase: 'acting', work_card_shown: true });
        });
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        expect(mockState.captureCleanup).not.toHaveBeenCalled();
        expect(release).not.toHaveBeenCalled();

        act(() => {
            emit('skydive:status', { seq: 5, armed: false, phase: 'off', work_card_shown: false });
        });
        expect(mockState.captureCleanup).toHaveBeenCalledTimes(1);
        expect(release).toHaveBeenCalledWith(31);
    });

    it('a claim resolving after session stop releases its token without opening a mic', async () => {
        let resolveFirst: ((token: number) => void) | undefined;
        let resolveSecond: ((token: number) => void) | undefined;
        const claim = vi.fn()
            .mockImplementationOnce(() => new Promise<number>(r => { resolveFirst = r; }))
            .mockImplementationOnce(() => new Promise<number>(r => { resolveSecond = r; }));
        const release = vi.fn().mockResolvedValue(undefined);
        const live = vi.fn().mockResolvedValue(true);
        installWorkMicBindings({
            SkydiveClaimWorkCardMic: claim,
            SkydiveReleaseWorkCardMic: release,
            SkydiveWorkCardMicLive: live,
        });
        render(<SkydiveWorkWindow />);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_shown: true });
        });
        act(() => {
            emit('skydive:status', { seq: 3, armed: false, phase: 'off', work_card_shown: false });
        });
        act(() => {
            emit('skydive:status', { seq: 4, armed: true, phase: 'on', work_card_shown: true });
        });;
        expect(claim).toHaveBeenCalledTimes(2);
        // The newer claim resolves first and owns the capture; the stale one
        // resolves afterwards and releases its own (stale) token only.
        await act(async () => { resolveSecond?.(202); await Promise.resolve(); });
        await act(async () => { resolveFirst?.(201); await Promise.resolve(); });
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        expect(release).toHaveBeenCalledWith(201);
        expect(release).not.toHaveBeenCalledWith(202);
        act(() => { mockState.lastCaptureOptions?.onReady?.(); });
        await waitFor(() => expect(live).toHaveBeenCalledWith(202));
    });

    it('reports a fatal card mic failure once through SkydiveWorkCardMicFailed and shows non-fatal errors', async () => {
        const failed = vi.fn().mockResolvedValue({ armed: false, phase: 'off' });
        installWorkMicBindings({
            SkydiveClaimWorkCardMic: vi.fn().mockResolvedValue(77),
            SkydiveReleaseWorkCardMic: vi.fn(),
            SkydiveWorkCardMicLive: vi.fn(),
            SkydiveWorkCardMicFailed: failed,
        });
        render(<SkydiveWorkWindow />);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_shown: true });
        });
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
        act(() => { mockState.lastCaptureOptions?.onError?.(new Error('识别服务暂时抖动')); });
        expect(screen.getByTestId('skydive-work-capture-error').textContent).toContain('暂时抖动');
        expect(failed).not.toHaveBeenCalled();
        act(() => {
            mockState.lastCaptureOptions?.onFatal?.(new Error('麦克风没有音频数据'));
            mockState.lastCaptureOptions?.onFatal?.(new Error('麦克风没有音频数据'));
        });
        expect(failed).toHaveBeenCalledTimes(1);
        expect(failed).toHaveBeenCalledWith('麦克风没有音频数据');
        expect(screen.getByTestId('skydive-work-capture-error').textContent).toContain('没有音频数据');
    });

    it('falls back to SkydiveDisarm on fatal error when the reason-preserving binding is absent', async () => {
        const disarm = vi.fn().mockResolvedValue({ armed: false, phase: 'off' });
        installWorkMicBindings({
            SkydiveClaimWorkCardMic: vi.fn().mockResolvedValue(88),
            SkydiveReleaseWorkCardMic: vi.fn(),
            SkydiveWorkCardMicLive: vi.fn(),
            SkydiveDisarm: disarm,
        });
        render(<SkydiveWorkWindow />);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_shown: true });
        });
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
        act(() => { mockState.lastCaptureOptions?.onFatal?.(new Error('麦克风已断开')); });
        expect(disarm).toHaveBeenCalledTimes(1);
    });

    it('keeps the work card free of blinking chip and fade-in stage animations', () => {
        const css = readFileSync('src/styles/partials/110-mc-app-shell.css', 'utf8');
        expect(css).toContain(".skydive-work__card .skydive-panel__chip[data-state='on']::before {\n  animation: none;\n}");
        expect(css).toContain('.skydive-work__card .skydive-panel__stage > * {\n  animation: none;\n}');
    });
});
