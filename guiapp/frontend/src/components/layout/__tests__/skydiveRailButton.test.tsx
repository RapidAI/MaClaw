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
        SkydiveArm: vi.fn(),
        SkydiveDisarm: vi.fn(),
        SkydiveMicFailed: vi.fn(),
        SkydivePrewarmWorkWindow: vi.fn(),
        SkydiveSetWorkCardPositionMode: vi.fn(),
        SkydiveSetWorkCardCompact: vi.fn(),
        LoadConfigForUI: vi.fn(),
        PatchConfigFields: vi.fn(),
        SkydiveResetMemory: vi.fn(),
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
    SkydiveArm: mockState.SkydiveArm,
    SkydiveDisarm: mockState.SkydiveDisarm,
    SkydiveMicFailed: mockState.SkydiveMicFailed,
    SkydivePrewarmWorkWindow: mockState.SkydivePrewarmWorkWindow,
    SkydiveSetWorkCardPositionMode: mockState.SkydiveSetWorkCardPositionMode,
    SkydiveSetWorkCardCompact: mockState.SkydiveSetWorkCardCompact,
    LoadConfigForUI: mockState.LoadConfigForUI,
    PatchConfigFields: mockState.PatchConfigFields,
    SkydiveResetMemory: mockState.SkydiveResetMemory,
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

beforeEach(() => {
    mockState.handlers.length = 0;
    mockState.byName.clear();
    mockState.EventsOn.mockClear();
    mockState.SkydiveArm.mockReset().mockResolvedValue({
        seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydiveDisarm.mockReset().mockResolvedValue({
        seq: 2, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydiveMicFailed.mockReset().mockResolvedValue({
        seq: 3, armed: false, phase: 'off', reason: 'mic_failed', pending_wake: false, session_key: 'sess-1',
    });
    mockState.SkydivePrewarmWorkWindow.mockReset().mockResolvedValue(undefined);
    mockState.SkydiveSetWorkCardPositionMode.mockReset().mockResolvedValue(undefined);
    mockState.SkydiveSetWorkCardCompact.mockReset().mockResolvedValue(undefined);
    mockState.LoadConfigForUI.mockReset().mockResolvedValue({});
    mockState.PatchConfigFields.mockReset().mockImplementation(async (patch: Record<string, unknown>) => patch);
    mockState.SkydiveResetMemory.mockReset().mockResolvedValue(undefined);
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

    it('warms the hidden work card when the panel opens', async () => {
        render(<SkydiveRailButton />);
        expect(mockState.SkydivePrewarmWorkWindow).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        expect(mockState.SkydivePrewarmWorkWindow).toHaveBeenCalledTimes(1);
        // Closing the panel must not fire another warm-up (a warm window is a
        // no-op anyway, but the click path should not spam the binding).
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
        expect(mockState.SkydivePrewarmWorkWindow).toHaveBeenCalledTimes(1);
    });

    it('pushes the G3 work-card position choice to the native side', async () => {
        localStorage.setItem('maclaw:skydive-consent', 'yes');
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        // Mount pushes the stored default.
        expect(mockState.SkydiveSetWorkCardPositionMode).toHaveBeenCalledWith('center');
        fireEvent.click(screen.getByRole('radio', { name: '跟随前台窗口' }));
        await waitFor(() => expect(mockState.SkydiveSetWorkCardPositionMode).toHaveBeenCalledWith('follow'));
        expect(localStorage.getItem('maclaw:skydive-work-position')).toBe('follow');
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

    it('keeps keyboard focus inside the panel while arming, then hands over to the work card', async () => {
        let resolveArm: (value: unknown) => void = () => {};
        mockState.SkydiveArm.mockImplementation(() => new Promise(resolve => { resolveArm = resolve; }));
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        const panel = await screen.findByTestId('skydive-rail-panel');
        // Open focus lands on the card.
        await waitFor(() => expect(document.activeElement).toBe(panel));

        // 同意并开启 replaces the consent content and the panel swaps to the
        // arming state; the focused button is removed, so the card must
        // re-anchor focus onto itself while the panel is still on screen.
        fireEvent.click(screen.getByRole('button', { name: '同意并开启' }));
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalled());
        await waitFor(() => {
            const live = screen.getByTestId('skydive-rail-panel');
            expect(document.activeElement).toBe(live);
            expect(live.getAttribute('data-state')).toBe('arming');
        });

        // Once the session starts working, the panel closes and the
        // always-on-top work card window becomes the single working interface.
        await act(async () => {
            resolveArm({ seq: 1, armed: true, phase: 'on', reason: '', pending_wake: false, session_key: 'sess-1' });
        });
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
    });

    it('a second rail click while armed stops Skydive and keeps the panel', async () => {
        const button = await armViaPanel();
        expect(button.getAttribute('data-state')).toBe('on');

        fireEvent.click(button);
        await waitFor(() => expect(mockState.SkydiveDisarm).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('false'));
        expect(screen.getByTestId('skydive-rail-panel')).toBeTruthy();
    });

    it('closes the rail panel once Skydive starts working — the work card is the single interface', async () => {
        // While arming, the panel is still open: it owns the consent/arm
        // surface. Once the session is working, the always-on-top work card
        // is the interface and the two must never show at once.
        grantConsent();
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        screen.getByTestId('skydive-rail-panel');
        fireEvent.click(screen.getByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('true'));
        await waitFor(() => expect(screen.queryByTestId('skydive-rail-panel')).toBeNull());
        // The capture is keyed on the working phase, not the panel: closing
        // the panel never stops the microphone.
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        // Acting keeps the panel closed — the card shows the acting state.
        act(() => {
            statusHandler()!({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(screen.queryByTestId('skydive-rail-panel')).toBeNull();
    });

    it('yields mic capture to a claimed work card and resumes it when ownership returns to rail', async () => {
        const button = await armViaPanel();
        await waitFor(() => expect(mockState.startCapture).toHaveBeenCalledTimes(1));
        act(() => {
            statusHandler()!({ seq: 2, armed: true, phase: 'on', mic_owner: 'work_card', work_card_shown: true });
        });
        expect(mockState.captureCleanup).toHaveBeenCalledTimes(1);
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        act(() => {
            statusHandler()!({ seq: 3, armed: true, phase: 'acting', mic_owner: 'work_card', work_card_shown: true });
        });
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        act(() => {
            statusHandler()!({ seq: 4, armed: true, phase: 'on', mic_owner: 'rail', work_card_shown: true });
        });
        expect(mockState.startCapture).toHaveBeenCalledTimes(2);
        expect(button.getAttribute('aria-pressed')).toBe('true');
    });

    it('surfaces a work-card mic failure from status on the persistent panel strip', async () => {
        const button = await armViaPanel();
        act(() => {
            statusHandler()!({
                seq: 9, armed: false, phase: 'off', reason: 'mic_failed',
                mic_owner: 'rail', mic_error: '麦克风已断开，Skydive 已关闭',
            });
        });
        await waitFor(() => expect(button.getAttribute('aria-pressed')).toBe('false'));
        expect(screen.getByTestId('skydive-rail-panel')).toBeTruthy();
        expect(screen.getByTestId('skydive-panel-last-error').textContent).toContain('麦克风已断开');
        expect(screen.getAllByRole('alert')).toHaveLength(1);
    });

    it('broadcasts mic levels for the work card and keeps the capture across acting', async () => {
        const button = await armViaPanel();
        expect(screen.queryByTestId('skydive-rail-panel')).toBeNull();

        act(() => {
            mockState.lastOptions?.onLevel?.(0.5);
        });
        // Until the shown work card claims the mic (default micOwner='rail'),
        // the rail's fallback capture mirrors levels on the shared bus.
        expect(mockState.EventsEmit).toHaveBeenCalledWith('skydive:levels', 0.5);

        // The mic stays open across on→acting: same capture, no restart.
        act(() => {
            statusHandler()!({
                seq: 2, armed: true, phase: 'acting', reason: '', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(button.getAttribute('data-state')).toBe('acting');
        expect(mockState.startCapture).toHaveBeenCalledTimes(1);
        expect(mockState.captureCleanup).not.toHaveBeenCalled();

        // Stopping closes the capture.
        act(() => {
            statusHandler()!({
                seq: 3, armed: false, phase: 'off', reason: 'disarmed', pending_wake: false, session_key: 'sess-1',
            });
        });
        expect(mockState.captureCleanup).toHaveBeenCalledTimes(1);
    });
});

describe('SkydiveRailButton arm and capture', () => {
    // The old contract (IsASRReady=false →「语音识别还没准备好」, no arm
    // call) is gone on purpose: the backend arm ESTABLISHES its ASR
    // prerequisite — it re-enables the switch and provisions a missing
    // model — so a frontend readiness pre-check could only dead-end an arm
    // the backend was about to make succeed.
    it('arms without an ASR readiness pre-check and passes voiceInputBusy', async () => {
        grantConsent();
        mockState.voiceBusy.mockReturnValue(true);
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        fireEvent.click(await screen.findByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(mockState.SkydiveArm).toHaveBeenCalledWith('sess-1', true));
        expect(button.getAttribute('aria-pressed')).toBe('true');
    });

    it('surfaces a backend arm refusal with its own actionable reason', async () => {
        grantConsent();
        mockState.SkydiveArm.mockReset().mockRejectedValue(
            new Error('语音识别模型下载失败：默认下载地址不可用，且 Hub URL 未配置'),
        );
        render(<SkydiveRailButton />);
        const button = screen.getByTestId('sidebar-skydive-nav');
        fireEvent.click(button);
        fireEvent.click(await screen.findByRole('button', { name: '开启 Skydive' }));
        await waitFor(() => expect(screen.getByTestId('skydive-panel-last-error').textContent).toContain('语音识别模型下载失败'));
        expect(screen.getByTestId('skydive-panel-last-error').textContent).toContain('Hub URL 未配置');
        expect(button.getAttribute('aria-pressed')).toBe('false');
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

    it('hydrates and patches the G7 settings and resets memory', async () => {
        mockState.LoadConfigForUI.mockResolvedValue({
            skydive_model_speed: 'slow',
            skydive_mouse_speed: 'fast',
            skydive_custom_instructions: '先看再点',
        });
        grantConsent();
        render(<SkydiveRailButton />);
        fireEvent.click(screen.getByTestId('sidebar-skydive-nav'));
        await screen.findByTestId('skydive-rail-panel');
        await waitFor(() => expect((screen.getByLabelText('模型速度') as HTMLSelectElement).value).toBe('slow'));
        expect((screen.getByLabelText('鼠标速度') as HTMLSelectElement).value).toBe('fast');
        expect((screen.getByLabelText('自定义指令') as HTMLTextAreaElement).value).toBe('先看再点');
        fireEvent.change(screen.getByLabelText('模型速度'), { target: { value: 'fast' } });
        await waitFor(() => expect(mockState.PatchConfigFields).toHaveBeenCalledWith({ skydive_model_speed: 'fast' }));
        fireEvent.change(screen.getByLabelText('自定义指令'), { target: { value: '优先用菜单' } });
        fireEvent.blur(screen.getByLabelText('自定义指令'));
        await waitFor(() => expect(mockState.PatchConfigFields).toHaveBeenCalledWith({ skydive_custom_instructions: '优先用菜单' }));
        fireEvent.click(screen.getByRole('button', { name: '重置记忆' }));
        await waitFor(() => expect(mockState.SkydiveResetMemory).toHaveBeenCalledTimes(1));
    });
});
