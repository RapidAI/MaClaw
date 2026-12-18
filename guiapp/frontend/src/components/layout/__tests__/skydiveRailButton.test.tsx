import { StrictMode } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mockState = vi.hoisted(() => {
    const handlers: Array<(payload: unknown) => void> = [];
    return {
        handlers,
        EventsOn: vi.fn((_name: string, cb: (payload: unknown) => void) => {
            handlers.push(cb);
            return () => {
                const index = handlers.indexOf(cb);
                if (index >= 0) handlers.splice(index, 1);
            };
        }),
        IsASRReady: vi.fn(),
        SkydiveArm: vi.fn(),
        SkydiveDisarm: vi.fn(),
        SkydiveMicFailed: vi.fn(),
        SkydiveStatus: vi.fn(),
        startCapture: vi.fn(),
        setHolds: vi.fn(),
        voiceBusy: vi.fn(),
        lastOptions: null as null | {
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

beforeEach(() => {
    mockState.handlers.length = 0;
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

async function armViaClick() {
    render(<SkydiveRailButton />);
    const button = screen.getByTestId('sidebar-skydive-nav');
    fireEvent.click(button);
    await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
    await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
    return button;
}

describe('SkydiveRailButton status subscription', () => {
    it('keeps one subscription in StrictMode and accepts only newer seq', async () => {
        const { unmount } = render(<StrictMode><SkydiveRailButton /></StrictMode>);
        expect(mockState.handlers.length).toBe(1);
        const button = screen.getByTestId('sidebar-skydive-nav');

        act(() => {
            mockState.handlers[0]({
                seq: 5, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');
        expect(button.getAttribute('data-state')).toBe('acting');

        act(() => {
            mockState.handlers[0]({ seq: 4, armed: false, phase: 'off', reason: 'disarmed' });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');

        act(() => {
            mockState.handlers[0]({ seq: 5, armed: false, phase: 'off', reason: 'disarmed' });
        });
        expect(button.getAttribute('aria-pressed')).toBe('true');

        act(() => {
            mockState.handlers[0]({
                seq: 6, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('aria-pressed')).toBe('false');
        expect(button.getAttribute('data-state')).toBe('off');

        unmount();
        expect(mockState.handlers.length).toBe(0);
    });
});

describe('SkydiveRailButton arm and capture', () => {
    it('explains that the foreground screen and window text are uploaded', () => {
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        const dialog = screen.getByRole('dialog', { name: '开启 Skydive' });
        expect(dialog.textContent).toContain('前台画面和窗口文本');
        expect(dialog.textContent).toContain('模型服务');
        expect(dialog.textContent).toContain('密码和付款不会代填');
    });

    it('refuses to arm when ASR is not ready and passes voiceInputBusy', async () => {
        grantConsent();
        mockState.IsASRReady.mockResolvedValue(false);
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('语音识别还没准备好'));
        expect(mockState.SkydiveArm).not.toHaveBeenCalled();
        expect(button.getAttribute('aria-pressed')).toBe('false');

        cleanup();
        mockState.IsASRReady.mockResolvedValue(true);
        mockState.voiceBusy.mockReturnValue(true);
        render(<SkydiveRailButton />);
        const secondButton = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(secondButton);
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalledWith('sess-1', true));
    });

    it('does not restart capture when the phase moves from on to acting', async () => {
        grantConsent();
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));

        act(() => {
            mockState.handlers[0]({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        expect(mockState.captureCleanup).not.toHaveBeenCalled();

        act(() => {
            mockState.handlers[0]({
                seq: 3, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(mockState.captureCleanup).toHaveBeenCalledTimes(1);
    });

    it('reports mic fatal errors through SkydiveMicFailed and ignores skydive is off', async () => {
        grantConsent();
        const button = await armViaClick();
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
});
