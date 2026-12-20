import { StrictMode } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mockState = vi.hoisted(() => {
    const handlers: Array<(payload: unknown) => void> = [];
    const byName = new Map<string, Array<(payload: unknown) => void>>();
    return {
        handlers,
        byName,
        EventsOn: vi.fn((name: string, cb: (payload: unknown) => void) => {
            handlers.push(cb);
            const list = byName.get(name) ?? [];
            list.push(cb);
            byName.set(name, list);
            return () => {
                const index = handlers.indexOf(cb);
                if (index >= 0) handlers.splice(index, 1);
                const named = byName.get(name);
                if (named) {
                    const i = named.indexOf(cb);
                    if (i >= 0) named.splice(i, 1);
                }
            };
        }),
        IsASRReady: vi.fn(),
        SkydiveArm: vi.fn(),
        SkydiveDisarm: vi.fn(),
        SkydiveMicFailed: vi.fn(),
        SkydiveStatus: vi.fn(),
        EventsEmit: vi.fn(),
        startCapture: vi.fn(),
        setHolds: vi.fn(),
        voiceBusy: vi.fn(),
        lastOptions: null as null | {
            onPartial?: (text: string) => void;
            onCancelMark?: () => void;
            onLevel?: (rms: number) => void;
            onError?: (err: unknown) => void;
            onFatal?: (err: unknown) => void;
        },
        captureCleanup: vi.fn(),
    };
});

vi.mock('../../../../wailsjs/go/main/App', () => ({
    IsASRReady: mockState.IsASRReady,
    SkydiveArm: mockState.SkydiveArm,
    SkydiveDisarm: mockState.SkydiveDisarm,
    SkydiveMicFailed: mockState.SkydiveMicFailed,
    SkydiveStatus: mockState.SkydiveStatus,
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: mockState.EventsOn,
    EventsEmit: mockState.EventsEmit,
}));

vi.mock('../../ai/useAIAssistant', () => ({
    getActiveSessionKey: () => 'sess-1',
}));

vi.mock('../../ai/useVoiceInput', () => ({
    setSkydiveHoldsMicrophone: mockState.setHolds,
    voiceInputBusy: mockState.voiceBusy,
}));

vi.mock('../../ai/skydivePartialClock', () => ({
    startSkydivePartialCapture: mockState.startCapture,
}));

import { SkydiveRailButton } from '../SkydiveRailButton';

function statusHandler(): ((payload: unknown) => void) | undefined {
    return mockState.byName.get('skydive:status')?.[0];
}

function tokenHandler(): ((payload: unknown) => void) | undefined {
    return mockState.byName.get('ai-assistant-token')?.[0];
}

beforeEach(() => {
    mockState.handlers.length = 0;
    mockState.byName.clear();
    mockState.EventsOn.mockClear();
    mockState.IsASRReady.mockReset().mockResolvedValue(true);
    mockState.SkydiveArm.mockReset().mockResolvedValue({
        seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydiveDisarm.mockReset().mockResolvedValue({
        seq: 2, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydiveMicFailed.mockReset().mockResolvedValue({
        seq: 3, armed: false, phase: 'off', reason: 'mic_failed', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydiveStatus.mockReset().mockResolvedValue({
        seq: 0, armed: false, phase: 'off', reason: '', pending_wake: false, session_key: '',
    });
    mockState.EventsEmit.mockReset();
    mockState.voiceBusy.mockReset().mockReturnValue(false);
    mockState.setHolds.mockReset();
    mockState.captureCleanup = vi.fn();
    mockState.lastOptions = null;
    mockState.startCapture.mockReset().mockImplementation((options: unknown) => {
        mockState.lastOptions = options as typeof mockState.lastOptions;
        return mockState.captureCleanup;
    });
    localStorage.removeItem('maclaw:skydive-consent');
});

afterEach(() => {
    cleanup();
});

function grantConsent() {
    localStorage.setItem('maclaw:skydive-consent', 'yes');
}

/** Opens the panel from the rail button, then arms from the panel button.
 *  Consent is granted up front so the panel shows the arm action directly;
 *  the consent-card flow is covered by its own tests below. */
async function armViaPanel() {
    grantConsent();
    render(<SkydiveRailButton />);
    const button = screen.getByTestId('sidebar-skydive-nav');
    fireEvent.click(button);
    // The panel mounts synchronously with the rail click.
    screen.getByTestId('skydive-rail-panel');
    fireEvent.click(screen.getByRole('button', { name: '开启 Skydive' }));
    await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
    await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
    return button;
}

async function flushTimers() {
    await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 0));
    });
}

describe('SkydiveRailButton status subscription', () => {
    it('keeps one subscription in StrictMode and accepts only newer seq', async () => {
        const { unmount } = render(<StrictMode><SkydiveRailButton /></StrictMode>);
        expect(mockState.byName.get('skydive:status')?.length ?? 0).toBe(1);
        expect(mockState.byName.get('ai-assistant-token')?.length ?? 0).toBe(1);
        const button = screen.getByTestId('sidebar-skydive-nav');

        act(() => {
            statusHandler()!({
                seq: 5, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');
        expect(button.getAttribute('data-state')).toBe('acting');

        act(() => {
            statusHandler()!({ seq: 4, armed: false, phase: 'off', reason: 'disarmed' });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');

        act(() => {
            statusHandler()!({ seq: 5, armed: false, phase: 'off', reason: 'disarmed' });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');

        act(() => {
            statusHandler()!({
                seq: 6, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('aria-pressed')).toBe('false');
        expect(button.getAttribute('data-state')).toBe('off');

        unmount();
        expect(mockState.handlers.length).toBe(0);
        expect(mockState.byName.get('skydive:status')?.length ?? 0).toBe(0);
        expect(mockState.byName.get('ai-assistant-token')?.length ?? 0).toBe(0);
    });
});

describe('SkydiveRailButton action caption', () => {
    it('shows skydive token captions and ignores ordinary assistant tokens', async () => {
        const button = await armViaPanel();
        act(() => {
            tokenHandler()?.({ request_id: 'chat-1', text: '普通回答' });
        });
        expect(screen.queryByTestId('skydive-panel-caption')).toBeNull();

        act(() => {
            tokenHandler()?.({ request_id: 'skydive-42', text: '点击 保存' });
        });
        expect(screen.getByTestId('skydive-panel-caption').textContent).toBe('点击 保存');

        act(() => {
            statusHandler()?.({ seq: 2, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1' });
        });
        expect(screen.queryByTestId('skydive-panel-caption')).toBeNull();
        expect(button.getAttribute('aria-pressed')).toBe('false');
    });

    it('clears the caption when a cancel-mark phrase is recognized', async () => {
        await armViaPanel();
        act(() => {
            tokenHandler()?.({ request_id: 'skydive-42', text: '点击 保存' });
        });
        expect(screen.getByTestId('skydive-panel-caption').textContent).toBe('点击 保存');
        act(() => {
            mockState.lastOptions?.onCancelMark?.();
        });
        expect(screen.queryByTestId('skydive-panel-caption')).toBeNull();
    });
});

describe('SkydiveRailButton consent panel', () => {
    it('explains that the foreground screen and window text are uploaded', async () => {
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        const dialog = await screen.findByRole('dialog', { name: '开启 Skydive' });
        expect(dialog.textContent).toContain('前台画面和窗口文本');
        expect(dialog.textContent).toContain('模型服务');
        expect(dialog.textContent).toContain('密码和付款不会代填');
        expect(mockState.SkydiveArm).not.toHaveBeenCalled();
    });

    it('stores consent and arms from the consent card 同意并开启 button', async () => {
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        const dialog = await screen.findByRole('dialog', { name: '开启 Skydive' });
        fireEvent.click(screen.getByRole('button', { name: '同意并开启' }));
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalledWith('sess-1', false));
        expect(localStorage.getItem('maclaw:skydive-consent')).toBe('yes');
        await waitFor(() => expect(dialog.getAttribute('aria-label')).toBe('Skydive'));
    });

    it('closes on Escape and on an outside mousedown', async () => {
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        await flushTimers();

        fireEvent.keyDown(document, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());

        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        await flushTimers();
        fireEvent.mouseDown(document.body);
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
    });

    it('closes when the nav rail scrolls the anchor away', async () => {
        render(
            <div className="mc-nav-rail">
                <div className="mc-nav-rail__scroll">
                    <SkydiveRailButton />
                </div>
            </div>,
        );
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        fireEvent.scroll(document.querySelector('.mc-nav-rail__scroll') as Element);
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
    });

    it('keeps keyboard focus inside the panel across state swaps', async () => {
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        const panel = await screen.findByTestId('skydive-rail-panel');
        // Open focus lands on the card.
        await waitFor(() => expect(document.activeElement).toBe(panel));

        // 同意并开启 replaces the consent content; the focused button is
        // removed, so the card must re-anchor focus onto itself.
        fireEvent.click(screen.getByRole('button', { name: '同意并开启' }));
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalled());
        await waitFor(() => {
            const live = screen.getByTestId('skydive-rail-panel');
            expect(document.activeElement).toBe(live);
            expect(live.getAttribute('data-state')).toBe('on');
        });
    });

    it('a second rail click while armed stops Skydive and keeps the panel', async () => {
        const button = await armViaPanel();
        expect(button.getAttribute('data-state')).toBe('on');

        fireEvent.click(button);
        await waitFor(() => expect(mockState.SkydiveDisarm).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('false'));
        expect(screen.getByTestId('skydive-rail-panel')).toBeTruthy();
    });

    it('shows the live partial transcript while listening and clears it on acting', async () => {
        const button = await armViaPanel();
        // The transcript area exists from the first listening moment, showing
        // the ellipsis until a partial lands.
        expect(screen.getByTestId('skydive-panel-partial').textContent).toContain('…');

        act(() => {
            mockState.lastOptions?.onPartial?.('打开天气');
        });
        const partial = screen.getByTestId('skydive-panel-partial');
        expect(partial.textContent).toContain('你说的：');
        expect(partial.textContent).toContain('打开天气');

        act(() => {
            statusHandler()!({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(screen.getByTestId('skydive-panel-partial').textContent).not.toContain('打开天气');
        expect(button.getAttribute('data-state')).toBe('acting');
        expect(screen.getByRole('button', { name: '停止 Skydive' })).toBeTruthy();
    });

    it('drives the waveform from mic loudness and keeps history across acting', async () => {
        const button = await armViaPanel();
        // Baseline before any audio: every bar sits at the floor height.
        const bars = () => document.querySelectorAll<HTMLElement>('.skydive-wave__bar');
        expect(bars().length).toBe(36);
        const firstHeight = bars()[bars().length - 1].style.height;
        expect(firstHeight).toBe('14%');

        act(() => {
            mockState.lastOptions?.onLevel?.(0.5);
        });
        expect(bars()[bars().length - 1].style.height).toBe('100%');
        expect(bars()[bars().length - 2].style.height).toBe('14%');
        // The work-card window draws its own trace from this broadcast: it
        // owns no microphone, the main window's capture is the one source.
        expect(mockState.EventsEmit).toHaveBeenCalledWith('skydive:levels', 0.5);

        // The waveform survives the on→acting transition (mic stays open).
        act(() => {
            statusHandler()!({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('data-state')).toBe('acting');
        expect(bars()[bars().length - 1].style.height).toBe('100%');

        // Stopping resets the trace.
        act(() => {
            statusHandler()!({
                seq: 3, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(screen.queryByTestId('skydive-panel-partial')).toBeNull();
    });
});

describe('SkydiveRailButton arm and capture', () => {
    it('refuses to arm when ASR is not ready and passes voiceInputBusy', async () => {
        grantConsent();
        mockState.IsASRReady.mockResolvedValue(false);
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        fireEvent.click(await screen.findByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('语音识别还没准备好'));
        expect(mockState.SkydiveArm).not.toHaveBeenCalled();
        expect(button.getAttribute('aria-pressed')).toBe('false');

        cleanup();
        mockState.IsASRReady.mockResolvedValue(true);
        mockState.voiceBusy.mockReturnValue(true);
        render(<SkydiveRailButton />);
        const secondButton = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(secondButton);
        fireEvent.click(await screen.findByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalledWith('sess-1', true));
    });

    it('does not restart capture when the phase moves from on to acting', async () => {
        grantConsent();
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        fireEvent.click(await screen.findByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));

        act(() => {
            statusHandler()!({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        expect(mockState.captureCleanup).not.toHaveBeenCalled();

        act(() => {
            statusHandler()!({
                seq: 3, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(mockState.captureCleanup).toHaveBeenCalledTimes(1);
    });

    it('reports mic fatal errors through SkydiveMicFailed and ignores skydive is off', async () => {
        const button = await armViaPanel();
        expect(mockState.lastOptions).not.toBeNull();

        act(() => {
            mockState.lastOptions?.onError?.(new Error('skydive is off'));
        });
        expect(screen.queryByRole('alert')).toBeNull();

        act(() => {
            mockState.lastOptions?.onError?.(new Error('Skydive 没能识别这句话'));
        });
        expect(screen.getByRole('alert').textContent).toContain('Skydive 没能识别这句话');

        act(() => {
            mockState.lastOptions?.onFatal?.(new Error('麦克风已断开，Skydive 已关闭'));
        });
        await waitFor(() => expect(mockState.SkydiveMicFailed).toHaveBeenCalledTimes(1));
        expect(button.getAttribute('aria-pressed')).toBe('false');
        expect(screen.getByRole('alert').textContent).toContain('麦克风已断开');
    });

    it('keeps the fatal reason visible in the panel after the session auto-stopped', async () => {
        const button = await armViaPanel();
        // The mic pipeline died: the capture reports fatal, the backend is
        // told, the session ends. The toast lives in the main window — which
        // sits behind the operated app for the whole session — so the panel
        // must keep the reason until the next arm.
        act(() => {
            mockState.lastOptions?.onFatal?.(new Error('麦克风没有音频数据，请检查输入设备，Skydive 已关闭'));
        });
        await waitFor(() => expect(mockState.SkydiveMicFailed).toHaveBeenCalledTimes(1));
        expect(button.getAttribute('aria-pressed')).toBe('false');
        // The panel is still open: the strip is there now and the transient
        // strip does not duplicate it.
        expect(screen.queryByTestId('skydive-panel-last-error')).not.toBeNull();
        expect(screen.getByTestId('skydive-panel-last-error').textContent).toContain('没有音频数据');
        // Exactly one alert: the persistent strip, not the strip plus a copy
        // of the transient toast.
        expect(screen.getAllByRole('alert')).toHaveLength(1);
        // Close and reopen the panel: the reason survives.
        fireEvent.click(button);
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
        fireEvent.click(button);
        screen.getByTestId('skydive-rail-panel');
        expect(screen.getByTestId('skydive-panel-last-error').textContent).toContain('没有音频数据');
        // The next successful arm clears it. The backend answers a fresh arm
        // with a fresh seq — the canned seq:1 from the first arm reads as
        // older than the seq:3 mic-failed status above and would be dropped
        // by the newer-seq gate, leaving the session disarmed on screen.
        mockState.SkydiveArm.mockResolvedValue({
            seq: 4, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess-1',
        });
        fireEvent.click(screen.getByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
        fireEvent.click(button); // pressed click opens the panel over the stop
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).not.toBeNull());
        expect(screen.queryByTestId('skydive-panel-last-error')).toBeNull();
    });
});
