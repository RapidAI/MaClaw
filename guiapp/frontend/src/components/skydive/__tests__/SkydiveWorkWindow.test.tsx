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
        SkydiveDisarm: vi.fn(),
    };
});

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SkydiveStatus: mockState.SkydiveStatus,
    SkydiveDisarm: mockState.SkydiveDisarm,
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
});

afterEach(() => {
    cleanup();
    Reflect.deleteProperty(window, 'go');
});

function installDisarmBinding() {
    const disarm = vi.fn().mockResolvedValue({ armed: false, phase: 'off' });
    Object.defineProperty(window, 'go', {
        configurable: true,
        value: { main: { App: { SkydiveDisarm: disarm } } },
    });
    return disarm;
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

    it('renders a clickable stop button and teaches the stop gestures on the full card', async () => {
        const disarm = installDisarmBinding();
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
        });
        const stopBtn = screen.getByTestId('skydive-work-stop-btn');
        expect(stopBtn.textContent).toContain('停止');
        act(() => {
            stopBtn.click();
        });
        expect(disarm).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('「停止」');
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('Ctrl+Shift+M');
        expect(screen.getByTestId('skydive-work-hint').textContent).not.toContain('回布宝侧栏');
        act(() => {
            emit('skydive:status', { seq: 3, armed: true, phase: 'on', stop_shortcut_available: false, stop_shortcut: 'Ctrl+Shift+M' });
        });
        expect(screen.getByTestId('skydive-work-hint').textContent).toContain('点击「停止」');
    });

    it('mini-bar stop button calls SkydiveDisarm without starting a drag', async () => {
        const disarm = installDisarmBinding();
        const move = vi.fn();
        (window as unknown as { go: { main: { App: Record<string, unknown> } } }).go.main.App.SkydiveMoveWorkCard = move;
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on', work_card_compact: true });
        });
        const stopBtn = screen.getByTestId('skydive-work-stop-btn');
        act(() => {
            stopBtn.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0 }));
            stopBtn.click();
        });
        expect(disarm).toHaveBeenCalledTimes(1);
        expect(move).not.toHaveBeenCalled();
    });

    it('mini-bar shows friendly LLM error on the error lane and clears on recovery', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', {
                seq: 2,
                armed: true,
                phase: 'on',
                work_card_compact: true,
                last_error: 'LLM额度不足',
                last_error_detail: '模型服务额度已耗尽，请在设置中切换 Skydive 模型或充值后重试。',
            });
        });
        const text = screen.getByTestId('skydive-work-compact-text');
        expect(text.getAttribute('data-tone')).toBe('error');
        expect(text.textContent).toBe('LLM额度不足');
        const chip = document.querySelector('.skydive-work__card--compact .skydive-panel__chip') as HTMLElement | null;
        expect(chip?.getAttribute('data-error')).toBe('true');
        expect(chip?.textContent).toBe('异常');
        act(() => {
            emit('skydive:status', {
                seq: 3,
                armed: true,
                phase: 'on',
                work_card_compact: true,
                last_error: '',
                last_error_detail: '',
            });
        });
        expect(screen.getByTestId('skydive-work-compact-text').getAttribute('data-tone')).toBe('normal');
        expect(chip?.textContent).toBe('聆听中');
    });

    it('full card shows friendly LLM error banner and clears on recovery', async () => {
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', {
                seq: 2,
                armed: true,
                phase: 'on',
                work_card_compact: false,
                last_error: 'LLM额度不足',
                last_error_detail: '模型服务额度已耗尽，请在设置中切换 Skydive 模型或充值后重试。',
            });
        });
        const alert = screen.getByTestId('skydive-work-error');
        expect(alert.getAttribute('role')).toBe('alert');
        expect(alert.textContent).toContain('LLM额度不足');
        expect(alert.textContent).toContain('模型服务额度已耗尽');
        act(() => {
            emit('skydive:status', {
                seq: 3,
                armed: true,
                phase: 'on',
                work_card_compact: false,
                last_error: '',
                last_error_detail: '',
            });
        });
        expect(screen.queryByTestId('skydive-work-error')).toBeNull();
    });

    it('surfaces an explicit error when clicking Stop fails instead of failing silently', async () => {
        const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
        mockState.SkydiveDisarm.mockRejectedValueOnce(new Error('ipc disconnected'));
        render(<StrictMode><SkydiveWorkWindow /></StrictMode>);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            emit('skydive:status', { seq: 2, armed: true, phase: 'on' });
        });
        await act(async () => {
            screen.getByTestId('skydive-work-stop-btn').click();
        });
        await waitFor(() => {
            const errEl = screen.getByTestId('skydive-work-error');
            expect(errEl.textContent).toContain('停止失败');
            expect(errEl.textContent).toContain('ipc disconnected');
        });
        expect(errSpy).toHaveBeenCalled();
        errSpy.mockRestore();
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

    it('stops Skydive on Escape keydown on the card window and ignores other keys', async () => {
        const disarm = installDisarmBinding();
        render(<SkydiveWorkWindow />);
        await waitFor(() => expect(mockState.SkydiveStatus).toHaveBeenCalled());
        act(() => {
            window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
            window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', repeat: true }));
        });
        expect(disarm).not.toHaveBeenCalled();
        act(() => {
            window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
        });
        expect(disarm).toHaveBeenCalledTimes(1);
    });

    it('keeps the work card free of blinking chip and fade-in stage animations', () => {
        const css = readFileSync('src/styles/partials/110-mc-app-shell.css', 'utf8');
        expect(css).toContain(".skydive-work__card .skydive-panel__chip[data-state='on']::before {\n  animation: none;\n}");
        expect(css).toContain('.skydive-work__card .skydive-panel__stage > * {\n  animation: none;\n}');
    });
});
